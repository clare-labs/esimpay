package fulfil

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/support/render/problem"
	"github.com/stellar/go-stellar-sdk/txnbuild"

	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/supplier"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

// fakeSupplier keeps one order per reference, as a real supplier's idempotency does.
type fakeSupplier struct {
	errs            []error // returned by the next calls, in order
	placed          map[string]supplier.Order
	calls           int
	crashAfterPlace bool
}

func (f *fakeSupplier) Plans(context.Context) ([]supplier.Plan, error) { return nil, nil }

func (f *fakeSupplier) Order(_ context.Context, planID, ref string) (supplier.Order, error) {
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return supplier.Order{}, err
	}
	if o, ok := f.placed[ref]; ok {
		return o, nil
	}
	n := len(f.placed) + 1
	o := supplier.Order{ID: fmt.Sprintf("S%d", n), ICCID: fmt.Sprintf("890100000000000000%02d", n), LPA: fmt.Sprintf("LPA:1$smdp.test$CODE%d", n)}
	f.placed[ref] = o
	if f.crashAfterPlace {
		f.crashAfterPlace = false
		panic("crash after supplier call")
	}
	return o, nil
}

// fakeHorizon is a ledger for the merchant account: it applies a submitted transaction once,
// if its sequence and time bounds are valid.
type fakeHorizon struct {
	seq             int64
	closedAt        time.Time // of the latest ledger
	applied         map[string]bool
	txs             []*txnbuild.Transaction // applied, in order
	submits         int
	drop            bool // submissions time out without reaching the ledger
	noTrust         bool // the payer has no USDC trustline
	crashAfterApply bool
	onApply         func(tx *txnbuild.Transaction, hash string) // the balance contract's side of a transaction
}

func newHorizon() *fakeHorizon {
	return &fakeHorizon{seq: 100, closedAt: time.Now(), applied: map[string]bool{}}
}

func horizonError(title string, codes ...string) error {
	return &horizonclient.Error{Problem: problem.P{Title: title, Extras: map[string]any{
		"result_codes": map[string]any{"transaction": codes[0], "operations": codes[1:]}}}}
}

func (h *fakeHorizon) Root() (horizon.Root, error) {
	return horizon.Root{HorizonLatestClosedAt: h.closedAt}, nil
}

func (h *fakeHorizon) AccountDetail(r horizonclient.AccountRequest) (horizon.Account, error) {
	return horizon.Account{AccountID: r.AccountID, Sequence: h.seq}, nil
}

func (h *fakeHorizon) TransactionDetail(hash string) (horizon.Transaction, error) {
	ok, found := h.applied[hash]
	if !found {
		return horizon.Transaction{}, &horizonclient.Error{Problem: problem.P{Type: "https://stellar.org/horizon-errors/not_found", Status: 404}}
	}
	return horizon.Transaction{Hash: hash, Successful: ok}, nil
}

func (h *fakeHorizon) SubmitTransactionXDR(envelope string) (horizon.Transaction, error) {
	h.submits++
	gtx, err := txnbuild.TransactionFromXDR(envelope)
	if err != nil {
		return horizon.Transaction{}, err
	}
	tx, _ := gtx.Transaction()
	hash, _ := tx.HashHex(testnet.Passphrase)
	switch {
	case h.drop:
		return horizon.Transaction{}, errors.New("timeout")
	case tx.SequenceNumber() != h.seq+1:
		return horizon.Transaction{}, horizonError("Transaction Failed", "tx_bad_seq")
	case h.closedAt.Unix() > tx.Timebounds().MaxTime:
		return horizon.Transaction{}, horizonError("Transaction Failed", "tx_too_late")
	}
	h.seq++
	h.applied[hash] = !h.noTrust
	h.txs = append(h.txs, tx)
	if h.onApply != nil {
		h.onApply(tx, hash)
	}
	if h.crashAfterApply {
		h.crashAfterApply = false
		panic("crash after refund submit")
	}
	if h.noTrust {
		return horizon.Transaction{}, horizonError("Transaction Failed", "tx_failed", "op_no_trust")
	}
	return horizon.Transaction{Hash: hash, Successful: true}, nil
}

type env struct {
	store *orders.Store
	sup   *fakeSupplier
	hz    *fakeHorizon
	payer string
	order orders.Order
	n     int // payments applied

	// The refund under test: of the order if op is empty, else of the unmatched payment op.
	op         string
	wantAmount int64
	wantMemo   string
}

const minRefund = 1_000_000 // 0.10 USDC, the MIN_REFUND_USDC default

// newEnv stores one pending order.
func newEnv(t *testing.T) *env {
	t.Helper()
	store, err := orders.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	o, err := store.Create(context.Background(), "jp-1gb-7d", "", orders.Price(450, 15), 15*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return &env{store: store, sup: &fakeSupplier{placed: map[string]supplier.Order{}}, hz: newHorizon(),
		payer: keypair.MustRandom().Address(), order: o}
}

// pay applies a payment from payer for the order, 1 USDC more than the price, as changed by
// change, and returns the reason it did not confirm the order.
func (e *env) pay(t *testing.T, change func(*orders.Payment)) (*orders.Payment, string) {
	t.Helper()
	e.n++
	p := &orders.Payment{OperationID: fmt.Sprint("op", e.n), TxHash: fmt.Sprintf("%064x", e.n), Successful: true,
		From: e.payer, To: merchant.Address(), AssetCode: testnet.USDCCode, AssetIssuer: testnet.USDCIssuer,
		Amount: e.order.Amount + 10_000_000, MemoType: "text", Memo: e.order.Memo, ClosedAt: time.Now()}
	if change != nil {
		change(p)
	}
	_, reason, err := e.store.Apply(context.Background(), merchant.Address(), minRefund, p, fmt.Sprint(e.n))
	if err != nil {
		t.Fatal(err)
	}
	return p, reason
}

// payUnmatched applies a payment that must not confirm the order and makes its refund the one under test.
func (e *env) payUnmatched(t *testing.T, change func(*orders.Payment)) *orders.Payment {
	t.Helper()
	p, reason := e.pay(t, change)
	if reason == "" {
		t.Fatalf("payment %+v confirmed the order", p)
	}
	e.op, e.wantAmount, e.wantMemo = p.OperationID, p.Amount, "refund:"+p.TxHash[:21]
	return p
}

// setup stores one order paid by payer with 1 USDC more than the price.
func setup(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	if _, reason := e.pay(t, nil); reason != "" {
		t.Fatalf("Apply = %q", reason)
	}
	e.wantAmount, e.wantMemo = e.order.Amount+10_000_000, "refund:"+e.order.Memo
	return e
}

var merchant = keypair.MustRandom()

// worker is a fresh worker over the same store and fakes, as after a restart.
func (e *env) worker() *Worker {
	return &Worker{Store: e.store, Supplier: e.sup, Horizon: e.hz, Merchant: merchant, Backoff: time.Millisecond}
}

func (e *env) step(t *testing.T) orders.Order {
	t.Helper()
	if err := e.worker().Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e.get(t)
}

func (e *env) get(t *testing.T) orders.Order {
	t.Helper()
	o, err := e.store.Get(context.Background(), e.order.ID)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func (e *env) unmatched(t *testing.T, op string) orders.Unmatched {
	t.Helper()
	list, err := e.store.Unmatched(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range list {
		if u.OperationID == op {
			return u
		}
	}
	t.Fatalf("no unmatched payment %s in %+v", op, list)
	return orders.Unmatched{}
}

// stored is the refund under test as stored.
type stored struct {
	State, Tx, Reason string
	Expires           int64
	Attempts          int
}

func (e *env) refund(t *testing.T) stored {
	t.Helper()
	if e.op == "" {
		o := e.get(t)
		return stored{o.State, o.RefundTx, o.Reason, o.RefundExpires, o.RefundAttempts}
	}
	u := e.unmatched(t, e.op)
	return stored{u.RefundState, u.RefundTx, u.RefundReason, u.RefundExpires, u.RefundAttempts}
}

func (e *env) stepRefund(t *testing.T) stored {
	t.Helper()
	e.step(t)
	return e.refund(t)
}

// forKinds runs f on an order the supplier refuses and on a short payment: both are refunded
// by the same code.
func forKinds(t *testing.T, f func(t *testing.T, e *env)) {
	t.Run("order", func(t *testing.T) {
		e := setup(t)
		e.sup.errs = []error{supplier.ErrPermanent}
		f(t, e)
	})
	t.Run("unmatched_payment", func(t *testing.T) {
		e := newEnv(t)
		e.payUnmatched(t, func(p *orders.Payment) { p.Amount = e.order.Amount - 100_000 })
		f(t, e)
	})
}

func crash(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("did not crash")
		}
	}()
	f()
}

// checkRefund verifies that exactly one refund was applied and that it returns everything paid.
func (e *env) checkRefund(t *testing.T) {
	t.Helper()
	r := e.refund(t)
	if r.State != orders.StatusRefunded || len(e.hz.txs) != 1 {
		t.Fatalf("refund %+v, %d refunds applied", r, len(e.hz.txs))
	}
	tx := e.hz.txs[0]
	if hash, _ := tx.HashHex(testnet.Passphrase); hash != r.Tx {
		t.Errorf("stored refund_tx %s, applied %s", r.Tx, hash)
	}
	pay, ok := tx.Operations()[0].(*txnbuild.Payment)
	memo, _ := tx.Memo().(txnbuild.MemoText)
	if !ok || len(tx.Operations()) != 1 || tx.SourceAccount().AccountID != merchant.Address() ||
		pay.Destination != e.payer || pay.Amount != orders.FormatAmount(e.wantAmount) ||
		pay.Asset != (txnbuild.CreditAsset{Code: testnet.USDCCode, Issuer: testnet.USDCIssuer}) ||
		string(memo) != e.wantMemo || len(memo) > 28 {
		t.Errorf("refund tx = %+v, memo %q", pay, memo)
	}
	if o := e.get(t); o.SupplierOrderID != "" && o.State == orders.StatusRefunded {
		t.Errorf("refunded order has an eSIM: %+v", o)
	}
}

func TestFulfilSuccess(t *testing.T) {
	e := setup(t)
	o := e.step(t)
	if o.Status(time.Now()) != orders.StatusFulfilled || o.SupplierOrderID != "S1" || o.ICCID == "" || o.LPA != "LPA:1$smdp.test$CODE1" {
		t.Errorf("order = %+v", o)
	}
	if e.hz.submits != 0 {
		t.Error("refund submitted for a fulfilled order")
	}
}

func TestWorkerTwiceOneSupplierOrder(t *testing.T) {
	e := setup(t)
	first := e.step(t)
	second := e.step(t)
	if len(e.sup.placed) != 1 || e.sup.calls != 1 || first.SupplierOrderID != second.SupplierOrderID {
		t.Errorf("%d supplier orders in %d calls; %+v then %+v", len(e.sup.placed), e.sup.calls, first, second)
	}
}

func TestCrashAfterSupplierCallBeforeStateWrite(t *testing.T) {
	e := setup(t)
	e.sup.crashAfterPlace = true
	crash(t, func() { e.worker().Step(context.Background()) })
	if o := e.get(t); o.Status(time.Now()) != orders.StatusPaid {
		t.Fatalf("after crash: %+v", o)
	}
	o := e.step(t)
	if len(e.sup.placed) != 1 || o.Status(time.Now()) != orders.StatusFulfilled || o.SupplierOrderID != "S1" {
		t.Errorf("%d supplier orders; order %+v", len(e.sup.placed), o)
	}
}

func TestTemporaryErrorThenSuccess(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{errors.New("supplier 503")}
	o := e.step(t)
	if o.Status(time.Now()) != orders.StatusFulfilled || e.sup.calls != 2 || e.hz.submits != 0 {
		t.Errorf("order %+v after %d calls", o, e.sup.calls)
	}
}

func TestTemporaryErrorsBecomePermanent(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{errors.New("503"), errors.New("503"), errors.New("503"), errors.New("503")}
	e.step(t)
	e.checkRefund(t)
	if e.sup.calls != supplierAttempts {
		t.Errorf("%d supplier calls", e.sup.calls)
	}
}

func TestPermanentFailureRefunds(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{fmt.Errorf("%w: out of stock", supplier.ErrPermanent)}
	e.step(t)
	e.checkRefund(t)
	if e.sup.calls != 1 {
		t.Errorf("permanent error retried: %d calls", e.sup.calls)
	}
	e.step(t) // nothing left to do
	if e.hz.submits != 1 || e.sup.calls != 1 {
		t.Errorf("after another step: %d submits, %d supplier calls", e.hz.submits, e.sup.calls)
	}
}

func TestCrashAfterRefundSubmitBeforeRecord(t *testing.T) {
	forKinds(t, func(t *testing.T, e *env) {
		e.hz.crashAfterApply = true
		crash(t, func() { e.worker().Step(context.Background()) })
		if r := e.refund(t); r.State != orders.StateRefunding || r.Tx == "" {
			t.Fatalf("after crash: %+v", r)
		}
		e.step(t)
		e.checkRefund(t)
		e.step(t)
		if e.hz.submits != 1 {
			t.Errorf("%d submits", e.hz.submits)
		}
	})
}

func TestUnappliedRefundResubmittedThenRebuiltAfterExpiry(t *testing.T) {
	forKinds(t, func(t *testing.T, e *env) {
		e.hz.drop = true
		first := e.stepRefund(t)
		if first.State != orders.StateRefunding || first.Attempts != 1 || e.hz.submits != 1 {
			t.Fatalf("after dropped submit: %+v", first)
		}

		// Still within its time bounds: the same transaction is sent again, never a new one.
		if r := e.stepRefund(t); r.Tx != first.Tx || r.Attempts != 1 || e.hz.submits != 2 {
			t.Fatalf("before expiry: %+v, %d submits", r, e.hz.submits)
		}

		e.hz.drop = false
		e.hz.closedAt = time.Unix(first.Expires+1, 0)
		r := e.stepRefund(t)
		e.checkRefund(t)
		if r.Tx == first.Tx || r.Attempts != 2 {
			t.Errorf("not rebuilt: %+v", r)
		}
	})
}

func TestRefundCannotBeSentEndsRefundFailed(t *testing.T) {
	forKinds(t, func(t *testing.T, e *env) {
		e.hz.noTrust = true
		e.step(t)            // submitted, failed on the ledger
		r := e.stepRefund(t) // read back from Horizon
		if r.State != orders.StatusRefundFailed || !strings.Contains(r.Reason, "op_no_trust") {
			t.Fatalf("refund = %+v", r)
		}
		for range 3 {
			e.step(t)
		}
		if e.hz.submits != 1 {
			t.Errorf("refund retried: %d submits", e.hz.submits)
		}
	})
}

func TestRefundGivesUpAfterExpiredAttempts(t *testing.T) {
	forKinds(t, func(t *testing.T, e *env) {
		e.hz.drop = true
		var r stored
		for range 10 {
			r = e.stepRefund(t)
			e.hz.closedAt = time.Unix(r.Expires+1, 0)
		}
		if r.State != orders.StatusRefundFailed || r.Attempts != refundAttempts || !strings.Contains(r.Reason, "expired") {
			t.Errorf("refund = %+v", r)
		}
		if e.hz.submits != refundAttempts {
			t.Errorf("%d submits", e.hz.submits)
		}
	})
}

func TestUnmatchedPaymentRefunded(t *testing.T) {
	for _, c := range []struct {
		name   string
		paid   bool // the order is paid and fulfilled first
		change func(*env, *orders.Payment)
		want   string // order status afterwards, at its expiry
	}{
		{name: "short", want: orders.StatusExpired, change: func(e *env, p *orders.Payment) { p.Amount = e.order.Amount - 100_000 }},
		{name: "late", want: orders.StatusExpired, change: func(e *env, p *orders.Payment) { p.ClosedAt = e.order.ExpiresAt.Add(time.Second) }},
		{name: "wrong_memo", want: orders.StatusExpired, change: func(e *env, p *orders.Payment) { p.Memo = "wrongmemo" }},
		{name: "missing_memo", want: orders.StatusExpired, change: func(e *env, p *orders.Payment) { p.MemoType, p.Memo = "none", "" }},
		{name: "double_payment", paid: true, want: orders.StatusFulfilled, change: func(e *env, p *orders.Payment) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			if c.paid {
				e.pay(t, nil)
				e.step(t)
			}
			before := e.get(t)
			e.payUnmatched(t, func(p *orders.Payment) { c.change(e, p) })
			e.step(t)
			e.checkRefund(t)
			e.step(t)
			o := e.get(t)
			if o != before || o.Status(o.ExpiresAt) != c.want || o.RefundTx != "" {
				t.Errorf("order changed: %+v, was %+v", o, before)
			}
			if e.hz.submits != 1 {
				t.Errorf("%d submits", e.hz.submits)
			}
		})
	}
}

func TestUnmatchedPaymentNotRefunded(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*orders.Payment)
		want   string
	}{
		{"native_xlm", func(p *orders.Payment) { p.AssetCode, p.AssetIssuer = "", "" }, orders.ReasonWrongAsset},
		{"wrong_issuer_usdc", func(p *orders.Payment) { p.AssetIssuer = keypair.MustRandom().Address() }, orders.ReasonWrongAsset},
		{"failed_transaction", func(p *orders.Payment) { p.Successful = false }, orders.ReasonFailed},
		{"merchant_own_payment", func(p *orders.Payment) { p.From, p.Memo = merchant.Address(), "wrongmemo" }, orders.NoRefundMerchant},
		{"dust", func(p *orders.Payment) { p.Amount, p.Memo = 500_000, "wrongmemo" }, orders.NoRefundDust},
		{"refund_sent_back", func(p *orders.Payment) { p.Memo = "refund:" + strings.Repeat("a", 21) }, orders.NoRefundLoop},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.payUnmatched(t, c.change)
			e.step(t)
			e.step(t)
			if r := e.refund(t); r.State != orders.StateNotRefunded || r.Reason != c.want || r.Tx != "" || e.hz.submits != 0 {
				t.Errorf("refund = %+v, %d submits", r, e.hz.submits)
			}
		})
	}
}

// The refund appears on the merchant's payment list like any payment; it must not be refunded again.
func TestOwnRefundNotTreatedAsIncoming(t *testing.T) {
	e := newEnv(t)
	in := e.payUnmatched(t, func(p *orders.Payment) { p.Memo = "wrongmemo" })
	e.step(t)
	e.checkRefund(t)
	out, reason := e.pay(t, func(p *orders.Payment) {
		p.From, p.To, p.TxHash, p.Amount, p.Memo = merchant.Address(), in.From, e.refund(t).Tx, in.Amount, e.wantMemo
	})
	// The payer bounces it straight back with the same memo, as an auto-refunding wallet would.
	back, _ := e.pay(t, func(p *orders.Payment) { p.Amount, p.Memo = in.Amount, e.wantMemo })
	for range 3 {
		e.step(t)
	}
	list, _ := e.store.Unmatched(context.Background())
	if reason != "" || len(list) != 2 || list[1].OperationID != back.OperationID || list[1].RefundState != orders.StateNotRefunded {
		t.Errorf("refund %s recorded as %q; unmatched %+v", out.OperationID, reason, list)
	}
	if e.hz.submits != 1 {
		t.Errorf("%d submits", e.hz.submits)
	}
}

// Order and unmatched refunds share the merchant's sequence number, so while one transaction
// may still apply no other is built.
func TestRefundsTakeTurns(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{supplier.ErrPermanent}
	short := e.payUnmatched(t, func(p *orders.Payment) { p.Memo = "wrongmemo" })
	e.hz.drop = true
	e.step(t)
	if u := e.unmatched(t, short.OperationID); e.hz.submits != 1 || u.RefundEnvelope != "" {
		t.Fatalf("%d submits while one is in doubt; payment %+v", e.hz.submits, u)
	}
	e.hz.drop = false
	o := e.step(t)
	u := e.unmatched(t, short.OperationID)
	if o.State != orders.StatusRefunded || u.RefundState != orders.StatusRefunded || len(e.hz.txs) != 2 ||
		e.hz.txs[0].SequenceNumber() == e.hz.txs[1].SequenceNumber() {
		t.Errorf("order %+v, payment %+v, %d applied", o, u, len(e.hz.txs))
	}
}

// Unmatched payments recorded before automatic refunds existed stay as they are.
func TestOldUnmatchedRowsNotRefunded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// The unmatched_payments table as first released, with a short USDC payment.
	_, err = db.Exec(`CREATE TABLE unmatched_payments (operation_id TEXT PRIMARY KEY, tx_hash TEXT NOT NULL,
		from_account TEXT NOT NULL, asset TEXT NOT NULL, amount TEXT NOT NULL, memo TEXT NOT NULL,
		reason TEXT NOT NULL, seen_at INTEGER NOT NULL);
		INSERT INTO unmatched_payments VALUES ('op0', 'tx0', '` + keypair.MustRandom().Address() + `',
		'USDC:` + testnet.USDCIssuer + `', '5.1700000', 'memo', 'amount below order amount', 0)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	store, err := orders.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := &env{store: store, sup: &fakeSupplier{placed: map[string]supplier.Order{}}, hz: newHorizon(), op: "op0"}
	if err := e.worker().Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := e.refund(t); r.State != orders.StateNotRefunded || r.Reason != orders.NoRefundOld || e.hz.submits != 0 {
		t.Errorf("old row = %+v, %d submits", r, e.hz.submits)
	}
}
