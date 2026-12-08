package fulfil

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/stellar/go-stellar-sdk/amount"
	"github.com/stellar/go-stellar-sdk/txnbuild"
	"github.com/stellar/go-stellar-sdk/xdr"

	"github.com/clare-labs/esimpay/backend/internal/balance"
	"github.com/clare-labs/esimpay/backend/internal/orders"
)

// Balance is the part of *balance.Client the worker uses.
type Balance interface {
	Plan(ctx context.Context, key balance.Key) (balance.Plan, error)
	OpenTx(ctx context.Context, key balance.Key, since int64) (string, time.Time, error)
	Invoke(ctx context.Context, source, fn string, args ...xdr.ScVal) (*txnbuild.InvokeHostFunction, error)
	Closed(ctx context.Context, hash string) (toOperator, toUser int64, err error)
}

const (
	// A deposit up to this long after its order expired is still found and returned at once.
	lateDeposits = time.Hour
	// No usage is reported this close to a plan's expiry, so every charge lands before it.
	usageMargin = 30 * time.Second
)

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// confirmDeposits reads the plan of every pay-as-you-go order still waiting for its deposit.
// The contract's own state decides: a plan opened by the order's account with exactly its
// deposit, price and expiry, before the order expired, confirms it. Any other plan under the
// order's key is closed at once so the deposit goes back, and the order is never activated.
func (w *Worker) confirmDeposits(ctx context.Context) {
	now := w.now()
	list, err := w.Store.PendingPayg(ctx, now.Add(-lateDeposits))
	if err != nil {
		log.Printf("fulfil: pending deposits: %v", err)
		return
	}
	for _, o := range list {
		if ctx.Err() != nil || o.Payg.Contract != w.Contract {
			continue
		}
		if err := w.confirmDeposit(ctx, o, now); err != nil && ctx.Err() == nil {
			log.Printf("fulfil: order %s: deposit: %v", o.ID, err)
		}
	}
}

func (w *Worker) confirmDeposit(ctx context.Context, o orders.Order, now time.Time) error {
	key, err := balance.ParseKey(o.Payg.Key)
	if err != nil {
		return err
	}
	plan, err := w.Balance.Plan(ctx, key)
	if errors.Is(err, balance.PlanNotFound) {
		return nil // not deposited yet
	}
	if err != nil {
		return err
	}
	hash, openedAt, err := w.Balance.OpenTx(ctx, key, int64(now.Sub(o.CreatedAt)/time.Second))
	if err != nil || hash == "" {
		return errors.Join(err, errors.New("plan is open but its open transaction was not found yet"))
	}
	state, why := "", depositMismatch(o, plan, openedAt)
	if why != "" {
		state, why = orders.StatusClosing, orders.CloseRejected+why
	}
	if err := w.Store.ConfirmDeposit(ctx, o.ID, hash, plan.User, plan.Deposit, state, why); err != nil {
		return err
	}
	if why != "" {
		log.Printf("fulfil: order %s: %s; returning it, tx %s", o.ID, why, hash)
	} else {
		log.Printf("fulfil: order %s: deposit of %s USDC confirmed, tx %s", o.ID, amount.StringFromInt64(plan.Deposit), hash)
	}
	return nil
}

// depositMismatch reports why plan, opened at openedAt, does not confirm order o, or "".
func depositMismatch(o orders.Order, plan balance.Plan, openedAt time.Time) string {
	p := o.Payg
	switch {
	case plan.User != p.Account:
		return fmt.Sprintf("opened by %s, the order is for %s", plan.User, p.Account)
	case plan.Deposit != p.Deposit:
		return fmt.Sprintf("deposit %s USDC, the order asks %s", amount.StringFromInt64(plan.Deposit), amount.StringFromInt64(p.Deposit))
	case plan.PricePerMB != p.PricePerMB:
		return fmt.Sprintf("price %s USDC per MB, the order says %s", amount.StringFromInt64(plan.PricePerMB), amount.StringFromInt64(p.PricePerMB))
	case plan.ExpiresAt != uint64(p.Until.Unix()):
		return fmt.Sprintf("expires_at %d, the order says %d", plan.ExpiresAt, p.Until.Unix())
	case !openedAt.Before(o.ExpiresAt):
		return "opened after the order expired"
	}
	return ""
}

// payg simulates usage of an active order and returns its next contract call: the oldest
// charge not settled, else, for a closing order, the close.
func (w *Worker) payg(ctx context.Context, o *orders.Order) (*merchantTx, error) {
	reports, err := w.Store.Reports(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	var charged int64
	for _, r := range reports {
		if r.State == orders.StateCharged {
			charged += r.Amount
		}
	}
	if n := len(reports); n > 0 && reports[n-1].State == orders.StateCharging {
		return w.charge(*o, reports[n-1]), nil
	}
	if o.State == orders.StatusActive {
		now := w.now()
		why := ""
		if !now.Before(o.Payg.Until) {
			why = orders.CloseExpired
		} else if charged >= o.Payg.Deposit {
			why = orders.CloseExhausted
		}
		if why == "" {
			last := o.CreatedAt
			if n := len(reports); n > 0 {
				last = reports[n-1].At
			}
			if w.UsageEvery <= 0 || now.Before(last.Add(w.UsageEvery)) || !now.Before(o.Payg.Until.Add(-usageMargin)) {
				return nil, nil
			}
			// Stored before it is charged; never more than what is left of the deposit.
			r, err := w.Store.AddReport(ctx, o.ID, w.UsageMB, min(w.UsageMB*o.Payg.PricePerMB, o.Payg.Deposit-charged), now)
			if err != nil {
				return nil, err
			}
			log.Printf("fulfil: order %s: simulated usage report %d: %d MB", o.ID, r.ID, r.MB)
			return w.charge(*o, r), nil
		}
		o.State, o.Payg.Close = orders.StatusClosing, why
		if err := w.Store.Update(ctx, *o, orders.StatusActive); err != nil {
			return nil, err
		}
		log.Printf("fulfil: order %s: closing, %s", o.ID, why)
	}
	return w.closePlan(*o), nil
}

func (w *Worker) charge(o orders.Order, r orders.Report) *merchantTx {
	key, _ := balance.ParseKey(o.Payg.Key)
	return &merchantTx{what: fmt.Sprintf("order %s charge %d (%d MB, %s USDC)", o.ID, r.ID, r.MB, amount.StringFromInt64(r.Amount)), amount: r.Amount,
		tx: r.Tx, envelope: r.Envelope, expires: r.Expires, attempts: r.Attempts, reason: r.Reason,
		call: func(ctx context.Context) (txnbuild.Operation, error) {
			return w.Balance.Invoke(ctx, w.Merchant.Address(), "charge",
				key.ScVal(), balance.U64(uint64(r.ID)), balance.U64(uint64(r.MB)), balance.I128(r.Amount))
		},
		rejected: func(ctx context.Context, m *merchantTx, err balance.Error) error {
			if err == balance.StaleReport {
				// The contract already holds this report: an earlier transaction for it was applied.
				return w.refunded(ctx, m)
			}
			return w.fail(ctx, m, "charge rejected: "+err.Error())
		},
		save: func(ctx context.Context, m *merchantTx, state string) error {
			r.Tx, r.Envelope, r.Expires, r.Attempts, r.Reason = m.tx, m.envelope, m.expires, m.attempts, m.reason
			switch state {
			case orders.StateRefunding:
				r.State = orders.StateCharging
			case orders.StatusRefunded:
				r.State = orders.StateCharged
			default:
				r.State = state
			}
			return w.Store.UpdateReport(ctx, r, orders.StateCharging)
		}}
}

// closePlan pays the charged total to the merchant and the rest of the deposit back to the user.
func (w *Worker) closePlan(o orders.Order) *merchantTx {
	key, _ := balance.ParseKey(o.Payg.Key)
	final := orders.StatusClosed
	if o.Payg.Close == orders.CloseSupplier || strings.HasPrefix(o.Payg.Close, orders.CloseRejected) {
		final = orders.StatusRefunded
	}
	finish := func(ctx context.Context, m *merchantTx, state string, charged, refunded int64) error {
		o.State, o.RefundTx, o.RefundEnvelope, o.RefundExpires, o.RefundAttempts, o.Reason = state, m.tx, m.envelope, m.expires, m.attempts, m.reason
		o.Payg.Charged, o.Payg.Refunded = charged, refunded
		if err := w.Store.Update(ctx, o, orders.StatusClosing); err != nil {
			return err
		}
		if state == final {
			log.Printf("fulfil: order %s %s: %s USDC charged, %s USDC returned to %s", o.ID, state,
				amount.StringFromInt64(charged), amount.StringFromInt64(refunded), o.PaidFrom)
		}
		return nil
	}
	return &merchantTx{what: "order " + o.ID + " close",
		tx: o.RefundTx, envelope: o.RefundEnvelope, expires: o.RefundExpires, attempts: o.RefundAttempts, reason: o.Reason,
		call: func(ctx context.Context) (txnbuild.Operation, error) {
			merchant, err := balance.Address(w.Merchant.Address())
			if err != nil {
				return nil, err
			}
			return w.Balance.Invoke(ctx, w.Merchant.Address(), "close", key.ScVal(), merchant)
		},
		rejected: func(ctx context.Context, m *merchantTx, err balance.Error) error {
			if err != balance.PlanClosed {
				return w.fail(ctx, m, "close rejected: "+err.Error())
			}
			// Closed without us, by the user after expiry: the plan's final state says what went where.
			plan, err2 := w.Balance.Plan(ctx, key)
			if err2 != nil {
				return err2
			}
			return finish(ctx, m, final, plan.Charged, plan.Deposit-plan.Charged)
		},
		save: func(ctx context.Context, m *merchantTx, state string) error {
			switch state {
			case orders.StateRefunding:
				return finish(ctx, m, orders.StatusClosing, 0, 0)
			case orders.StatusRefunded:
				charged, refunded, err := w.Balance.Closed(ctx, m.tx)
				if err != nil {
					return err
				}
				return finish(ctx, m, final, charged, refunded)
			}
			return finish(ctx, m, state, 0, 0)
		}}
}
