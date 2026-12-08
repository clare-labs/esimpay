// Package fulfil places the supplier order for every paid order and, when the supplier cannot
// deliver, sends the payer's USDC back from the merchant account.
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
}

// RefundMemo links a refund payment to its order.
func RefundMemo(o orders.Order) string { return "refund:" + o.Memo }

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

// Step works once on every paid order that is not fulfilled or finally refunded.
func (w *Worker) Step(ctx context.Context) error {
	list, err := w.Store.Unfinished(ctx)
	if err != nil {
		return err
	}
	for _, o := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := w.process(ctx, o); err != nil && ctx.Err() == nil {
			log.Printf("fulfil: order %s: %v", o.ID, err)
		}
	}
	return nil
}

func (w *Worker) process(ctx context.Context, o orders.Order) error {
	if o.State == "" {
		// The order id is the supplier's idempotency reference: after a crash the same call
		// returns the order already placed.
		res, err := w.place(ctx, o)
		if ctx.Err() != nil {
			return ctx.Err() // not the supplier's fault; try again after restart
		}
		if err == nil {
			o.State, o.SupplierOrderID, o.ICCID, o.LPA = orders.StatusFulfilled, res.ID, res.ICCID, res.LPA
			if err := w.Store.Update(ctx, o, ""); err != nil {
				return err
			}
			log.Printf("fulfil: order %s fulfilled, supplier order %s", o.ID, o.SupplierOrderID)
			return nil
		}
		log.Printf("fulfil: order %s: supplier failed, refunding: %v", o.ID, err)
		o.State, o.Reason = orders.StateRefunding, "supplier: "+err.Error()
		if err := w.Store.Update(ctx, o, ""); err != nil {
			return err
		}
	}
	return w.refund(ctx, o)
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

// refund moves a refunding order to refunded or refund_failed. Each refund transaction is
// stored before it is submitted and replaced only once Horizon proves it can never be
// applied, so at most one refund per order can succeed.
func (w *Worker) refund(ctx context.Context, o orders.Order) error {
	// Root before the lookup: every ledger up to the one it reports is then visible to the lookup.
	root, err := w.Horizon.Root()
	if err != nil {
		return err
	}
	if o.RefundEnvelope != "" {
		tx, err := w.Horizon.TransactionDetail(o.RefundTx)
		switch {
		case err == nil && tx.Successful:
			return w.refunded(ctx, o)
		case err == nil:
			return w.fail(ctx, o, fmt.Sprintf("refund transaction %s failed on the ledger; %s", o.RefundTx, o.Reason))
		case !horizonclient.IsNotFoundError(err):
			return err
		case root.HorizonLatestClosedAt.Unix() <= o.RefundExpires:
			return w.submit(ctx, o) // may still be applied; the same transaction can only apply once
		case o.RefundAttempts >= refundAttempts:
			return w.fail(ctx, o, fmt.Sprintf("%d refund transactions expired unapplied; %s", o.RefundAttempts, o.Reason))
		}
		log.Printf("fulfil: order %s: refund transaction %s expired unapplied; building another", o.ID, o.RefundTx)
	}

	account, err := w.Horizon.AccountDetail(horizonclient.AccountRequest{AccountID: w.Merchant.Address()})
	if err != nil {
		return err
	}
	paid := o.Paid
	if paid == 0 {
		paid = o.Amount // paid before the credited amount was stored; it was at least the price
	}
	// The later of both clocks, so neither a slow local clock nor a lagging Horizon cuts the window short.
	expires := max(time.Now().Unix(), root.HorizonLatestClosedAt.Unix()) + refundTimeout
	tx, err := txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount:        &account,
		IncrementSequenceNum: true,
		Operations: []txnbuild.Operation{&txnbuild.Payment{
			Destination: o.PaidFrom,
			Amount:      amount.StringFromInt64(paid),
			Asset:       txnbuild.CreditAsset{Code: testnet.USDCCode, Issuer: testnet.USDCIssuer},
		}},
		BaseFee:       10 * txnbuild.MinBaseFee,
		Memo:          txnbuild.MemoText(RefundMemo(o)),
		Preconditions: txnbuild.Preconditions{TimeBounds: txnbuild.NewTimebounds(0, expires)},
	})
	if err == nil {
		tx, err = tx.Sign(testnet.Passphrase, w.Merchant)
	}
	if err == nil {
		o.RefundTx, err = tx.HashHex(testnet.Passphrase)
	}
	if err == nil {
		o.RefundEnvelope, err = tx.Base64()
	}
	if err != nil {
		return fmt.Errorf("build refund: %w", err)
	}
	o.RefundExpires = tx.Timebounds().MaxTime
	o.RefundAttempts++
	if err := w.Store.Update(ctx, o, orders.StateRefunding); err != nil {
		return err
	}
	log.Printf("fulfil: order %s: refunding %s USDC to %s in tx %s", o.ID, amount.StringFromInt64(paid), o.PaidFrom, o.RefundTx)
	return w.submit(ctx, o)
}

func (w *Worker) submit(ctx context.Context, o orders.Order) error {
	_, err := w.Horizon.SubmitTransactionXDR(o.RefundEnvelope)
	if err == nil {
		return w.refunded(ctx, o)
	}
	// The outcome is read back from Horizon on the next step.
	o.Reason = "refund submit: " + err.Error()
	log.Printf("fulfil: order %s: %s", o.ID, o.Reason)
	return w.Store.Update(ctx, o, orders.StateRefunding)
}

func (w *Worker) refunded(ctx context.Context, o orders.Order) error {
	o.State = orders.StatusRefunded
	if err := w.Store.Update(ctx, o, orders.StateRefunding); err != nil {
		return err
	}
	log.Printf("fulfil: order %s refunded in tx %s", o.ID, o.RefundTx)
	return nil
}

func (w *Worker) fail(ctx context.Context, o orders.Order, reason string) error {
	o.State, o.Reason = orders.StatusRefundFailed, reason
	if err := w.Store.Update(ctx, o, orders.StateRefunding); err != nil {
		return err
	}
	log.Printf("fulfil: order %s refund_failed, needs a manual refund: %s", o.ID, reason)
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
