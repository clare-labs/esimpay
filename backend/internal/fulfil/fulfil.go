// Package fulfil places the supplier order for every paid order and sends USDC back from the
// merchant account when the supplier cannot deliver or a payment confirmed no order. For
// pay-as-you-go orders it also confirms deposits and charges and closes their plans in the
// balance contract (payg.go).
package fulfil

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/stellar/go-stellar-sdk/amount"
	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/txnbuild"

	"github.com/clare-labs/esimpay/backend/internal/balance"
	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/supplier"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

const (
	supplierAttempts = 3   // per order and process; then a temporary error counts as permanent
	refundAttempts   = 3   // refund transactions built per order before it is refund_failed
	refundTimeout    = 120 // seconds a refund transaction can be applied
)

// Horizon is the part of *horizonclient.Client that refunds use.
type Horizon interface {
	Root() (horizon.Root, error)
	AccountDetail(horizonclient.AccountRequest) (horizon.Account, error)
	TransactionDetail(hash string) (horizon.Transaction, error)
	SubmitTransactionXDR(envelope string) (horizon.Transaction, error)
}

type Worker struct {
	Store    *orders.Store
	Supplier supplier.Supplier
	Horizon  Horizon
	Merchant *keypair.Full
	Poll     time.Duration
	Backoff  time.Duration // wait after the first temporary supplier error; doubles after each

	// Pay-as-you-go. Without Balance, pay-as-you-go orders are left alone.
	Balance    Balance
	Contract   string        // the balance contract Balance calls; orders of another one are left alone
	UsageEvery time.Duration // simulated usage: one report per interval while active
	UsageMB    int64         // MB per simulated report
	Now        func() time.Time
}

// RefundMemo links a refund payment to its order.
func RefundMemo(o orders.Order) string { return orders.RefundPrefix + o.Memo }

// UnmatchedRefundMemo links a refund to the payment it returns, by the start of its
// transaction hash (a text memo holds 28 bytes).
func UnmatchedRefundMemo(u orders.Unmatched) string {
	return orders.RefundPrefix + u.TxHash[:min(len(u.TxHash), 28-len(orders.RefundPrefix))]
}

func (w *Worker) Run(ctx context.Context) {
	for {
		if err := w.Step(ctx); err != nil && ctx.Err() == nil {
			log.Printf("fulfil: %v", err)
		}
		if !sleep(ctx, w.Poll) {
			return
		}
	}
}

// Step confirms pay-as-you-go deposits, works once on every paid order that is not fulfilled
// or finally refunded, then on every merchant transaction that is not done: refunds of orders
// and unmatched payments, and charges and closes of pay-as-you-go plans. All are signed by
// the merchant account, so they take turns in this one loop: a new transaction is built only
// after every stored one is settled, and two can never share a sequence number.
func (w *Worker) Step(ctx context.Context) error {
	if w.Balance != nil {
		w.confirmDeposits(ctx)
	}
	list, err := w.Store.Unfinished(ctx)
	if err != nil {
		return err
	}
	var refunds []*merchantTx
	for _, o := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if o.Payg != nil && (w.Balance == nil || o.Payg.Contract != w.Contract) {
			continue
		}
		if o.State == "" {
			if err := w.fulfil(ctx, &o); err != nil {
				if ctx.Err() == nil {
					log.Printf("fulfil: order %s: %v", o.ID, err)
				}
				continue
			}
		}
		if o.State == orders.StateRefunding {
			refunds = append(refunds, w.orderRefund(o))
		}
		if o.State == orders.StatusActive || o.State == orders.StatusClosing {
			r, err := w.payg(ctx, &o)
			if err != nil && ctx.Err() == nil {
				log.Printf("fulfil: order %s: %v", o.ID, err)
			}
			if r != nil {
				refunds = append(refunds, r)
			}
		}
	}
	unmatched, err := w.Store.Refunding(ctx)
	if err != nil {
		return err
	}
	for _, u := range unmatched {
		r, err := w.unmatchedRefund(u)
		if err != nil {
			log.Printf("fulfil: payment %s: %v", u.OperationID, err)
			continue
		}
		refunds = append(refunds, r)
	}

	// First settle the transactions already stored, then build new ones while none is in doubt.
	inDoubt := false
	advance := func(r *merchantTx, build bool) result {
		res, err := w.refund(ctx, r, build)
		if err != nil && ctx.Err() == nil {
			log.Printf("fulfil: %s: %v", r.what, err)
		}
		inDoubt = inDoubt || res == pending || err != nil
		return res
	}
	var unbuilt []*merchantTx
	for _, r := range refunds {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if advance(r, false) == waiting {
			unbuilt = append(unbuilt, r)
		}
	}
	for _, r := range unbuilt {
		if inDoubt || ctx.Err() != nil {
			break
		}
		advance(r, true)
	}
	return nil
}

// fulfil places the supplier order for o and leaves it fulfilled, or refunding if the
// supplier cannot deliver.
func (w *Worker) fulfil(ctx context.Context, o *orders.Order) error {
	// The order id is the supplier's idempotency reference: after a crash the same call
	// returns the order already placed.
	res, err := w.place(ctx, *o)
	if ctx.Err() != nil {
		return ctx.Err() // not the supplier's fault; try again after restart
	}
	if err == nil {
		o.State, o.SupplierOrderID, o.ICCID, o.LPA = orders.StatusFulfilled, res.ID, res.ICCID, res.LPA
		if o.Payg != nil {
			o.State = orders.StatusActive
		}
		if err := w.Store.Update(ctx, *o, ""); err != nil {
			return err
		}
		log.Printf("fulfil: order %s %s, supplier order %s", o.ID, o.State, o.SupplierOrderID)
		return nil
	}
	log.Printf("fulfil: order %s: supplier failed, refunding: %v", o.ID, err)
	o.State, o.Reason = orders.StateRefunding, "supplier: "+err.Error()
	if o.Payg != nil {
		o.State, o.Payg.Close = orders.StatusClosing, orders.CloseSupplier // closing returns the whole deposit
	}
	return w.Store.Update(ctx, *o, "")
}

func (w *Worker) place(ctx context.Context, o orders.Order) (supplier.Order, error) {
	delay := w.Backoff
	for attempt := 1; ; attempt++ {
		res, err := w.Supplier.Order(ctx, o.PlanID, o.ID)
		if err == nil || errors.Is(err, supplier.ErrPermanent) || attempt == supplierAttempts {
			return res, err
		}
		log.Printf("fulfil: order %s: temporary supplier error, retrying in %s: %v", o.ID, delay, err)
		if !sleep(ctx, delay) {
			return res, ctx.Err()
		}
		delay *= 2
	}
}

// merchantTx is one transaction from the merchant account: a USDC payment back to a payer, for
// an order or an unmatched payment, or, when call is set, a balance contract call.
type merchantTx struct {
	what   string // "order <id>" or "payment <operation id>", for the log
	to     string
	amount int64 // stroops
	memo   string
	// call returns the simulated contract call, signed only by the merchant as source. A
	// contract rejection (a balance.Error) goes to rejected instead of building a transaction.
	call     func(ctx context.Context) (txnbuild.Operation, error)
	rejected func(ctx context.Context, r *merchantTx, err balance.Error) error
	tx       string // hash of the current transaction, stored before it is submitted
	envelope string // its signed XDR
	expires  int64  // its max time, unix seconds
	attempts int    // transactions built so far
	reason   string // why the refund is needed or the last submit error; kept in a failure
	// save stores the fields above with state StateRefunding (in progress), StatusRefunded
	// (applied) or StatusRefundFailed, provided it is still in progress.
	save func(ctx context.Context, r *merchantTx, state string) error
}

func (w *Worker) orderRefund(o orders.Order) *merchantTx {
	paid := o.Paid
	if paid == 0 {
		paid = o.Amount // paid before the credited amount was stored; it was at least the price
	}
	return &merchantTx{what: "order " + o.ID, to: o.PaidFrom, amount: paid, memo: RefundMemo(o),
		tx: o.RefundTx, envelope: o.RefundEnvelope, expires: o.RefundExpires, attempts: o.RefundAttempts, reason: o.Reason,
		save: func(ctx context.Context, r *merchantTx, state string) error {
			o.State, o.RefundTx, o.RefundEnvelope, o.RefundExpires, o.RefundAttempts, o.Reason =
				state, r.tx, r.envelope, r.expires, r.attempts, r.reason
			return w.Store.Update(ctx, o, orders.StateRefunding)
		}}
}

func (w *Worker) unmatchedRefund(u orders.Unmatched) (*merchantTx, error) {
	credited, err := amount.ParseInt64(u.Amount)
	if err != nil {
		return nil, fmt.Errorf("amount %q: %w", u.Amount, err)
	}
	return &merchantTx{what: "payment " + u.OperationID, to: u.From, amount: credited, memo: UnmatchedRefundMemo(u),
		tx: u.RefundTx, envelope: u.RefundEnvelope, expires: u.RefundExpires, attempts: u.RefundAttempts, reason: u.RefundReason,
		save: func(ctx context.Context, r *merchantTx, state string) error {
			u.RefundState, u.RefundTx, u.RefundEnvelope, u.RefundExpires, u.RefundAttempts, u.RefundReason =
				state, r.tx, r.envelope, r.expires, r.attempts, r.reason
			return w.Store.UpdateRefund(ctx, u, orders.StateRefunding)
		}}, nil
}

type result int

const (
	settled result = iota // refunded, failed, or the step failed before anything was sent
	pending               // a stored transaction may still be applied
	waiting               // a new transaction must be built; only done if build is set
)

// refund moves r towards applied (refunded) or refund_failed. Each transaction is stored before
// it is submitted and replaced only once Horizon proves it can never be applied, so at most
// one per refund, charge or close can succeed.
func (w *Worker) refund(ctx context.Context, r *merchantTx, build bool) (result, error) {
	if r.envelope == "" && !build {
		return waiting, nil
	}
	// Root before the lookup: every ledger up to the one it reports is then visible to the lookup.
	root, err := w.Horizon.Root()
	if err != nil {
		return settled, err
	}
	if r.envelope != "" {
		tx, err := w.Horizon.TransactionDetail(r.tx)
		switch {
		case err == nil && tx.Successful:
			return settled, w.refunded(ctx, r)
		case err == nil:
			return settled, w.fail(ctx, r, fmt.Sprintf("transaction %s failed on the ledger", r.tx))
		case !horizonclient.IsNotFoundError(err):
			return pending, err
		case root.HorizonLatestClosedAt.Unix() <= r.expires:
			return w.submit(ctx, r) // may still be applied; the same transaction can only apply once
		case r.attempts >= refundAttempts:
			return settled, w.fail(ctx, r, fmt.Sprintf("%d transactions expired unapplied", r.attempts))
		case !build:
			return waiting, nil
		}
		log.Printf("fulfil: %s: transaction %s expired unapplied; building another", r.what, r.tx)
	}

	var op txnbuild.Operation = &txnbuild.Payment{
		Destination: r.to,
		Amount:      amount.StringFromInt64(r.amount),
		Asset:       txnbuild.CreditAsset{Code: testnet.USDCCode, Issuer: testnet.USDCIssuer},
	}
	var memo txnbuild.Memo = txnbuild.MemoText(r.memo)
	if r.call != nil {
		var rejected balance.Error
		if op, err = r.call(ctx); errors.As(err, &rejected) {
			return settled, r.rejected(ctx, r, rejected)
		} else if err != nil {
			return settled, err
		}
		memo = nil
	}
	account, err := w.Horizon.AccountDetail(horizonclient.AccountRequest{AccountID: w.Merchant.Address()})
	if err != nil {
		return settled, err
	}
	// The later of both clocks, so neither a slow local clock nor a lagging Horizon cuts the window short.
	expires := max(time.Now().Unix(), root.HorizonLatestClosedAt.Unix()) + refundTimeout
	tx, err := txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount:        &account,
		IncrementSequenceNum: true,
		Operations:           []txnbuild.Operation{op},
		BaseFee:              10 * txnbuild.MinBaseFee,
		Memo:                 memo,
		Preconditions:        txnbuild.Preconditions{TimeBounds: txnbuild.NewTimebounds(0, expires)},
	})
	if err == nil {
		tx, err = tx.Sign(testnet.Passphrase, w.Merchant)
	}
	next := *r
	if err == nil {
		next.tx, err = tx.HashHex(testnet.Passphrase)
	}
	if err == nil {
		next.envelope, err = tx.Base64()
	}
	if err != nil {
		return settled, fmt.Errorf("build transaction: %w", err)
	}
	next.expires = tx.Timebounds().MaxTime
	next.attempts++
	if err := r.save(ctx, &next, orders.StateRefunding); err != nil {
		return settled, err
	}
	*r = next
	if r.call != nil {
		log.Printf("fulfil: %s: submitting tx %s", r.what, r.tx)
	} else {
		log.Printf("fulfil: %s: refunding %s USDC to %s in tx %s", r.what, amount.StringFromInt64(r.amount), r.to, r.tx)
	}
	return w.submit(ctx, r)
}

func (w *Worker) submit(ctx context.Context, r *merchantTx) (result, error) {
	_, err := w.Horizon.SubmitTransactionXDR(r.envelope)
	if err == nil {
		return settled, w.refunded(ctx, r)
	}
	// The outcome is read back from Horizon on the next step.
	r.reason = "submit: " + err.Error()
	log.Printf("fulfil: %s: %s", r.what, r.reason)
	return pending, r.save(ctx, r, orders.StateRefunding)
}

func (w *Worker) refunded(ctx context.Context, r *merchantTx) error {
	if err := r.save(ctx, r, orders.StatusRefunded); err != nil {
		return err
	}
	if r.call != nil {
		log.Printf("fulfil: %s applied in tx %s", r.what, r.tx)
	} else {
		log.Printf("fulfil: %s refunded in tx %s", r.what, r.tx)
	}
	return nil
}

func (w *Worker) fail(ctx context.Context, r *merchantTx, why string) error {
	if r.reason != "" {
		why += "; " + r.reason
	}
	r.reason = why
	if err := r.save(ctx, r, orders.StatusRefundFailed); err != nil {
		return err
	}
	log.Printf("fulfil: %s failed, needs a manual fix: %s", r.what, why)
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
