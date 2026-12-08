package fulfil

import (
	"context"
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
}

// setup stores one order paid by payer with 1 USDC more than the price.
func setup(t *testing.T) *env {
	t.Helper()
	store, err := orders.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	o, err := store.Create(ctx, "jp-1gb-7d", "", orders.Price(450, 15), 15*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{store: store, sup: &fakeSupplier{placed: map[string]supplier.Order{}}, hz: newHorizon(), payer: keypair.MustRandom().Address()}
	p := &orders.Payment{OperationID: "op1", TxHash: "tx1", Successful: true, From: e.payer, To: "GMERCHANT",
		AssetCode: testnet.USDCCode, AssetIssuer: testnet.USDCIssuer, Amount: o.Amount + 10_000_000,
		MemoType: "text", Memo: o.Memo, ClosedAt: time.Now()}
	if _, reason, err := store.Apply(ctx, "GMERCHANT", p, "1"); err != nil || reason != "" {
		t.Fatalf("Apply = %q, %v", reason, err)
	}
	e.order = o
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
func (e *env) checkRefund(t *testing.T, o orders.Order) {
	t.Helper()
	if o.Status(time.Now()) != orders.StatusRefunded || len(e.hz.txs) != 1 {
		t.Fatalf("order %+v, %d refunds applied", o, len(e.hz.txs))
	}
	tx := e.hz.txs[0]
	if hash, _ := tx.HashHex(testnet.Passphrase); hash != o.RefundTx {
		t.Errorf("stored refund_tx %s, applied %s", o.RefundTx, hash)
	}
	pay, ok := tx.Operations()[0].(*txnbuild.Payment)
	memo, _ := tx.Memo().(txnbuild.MemoText)
	if !ok || len(tx.Operations()) != 1 || tx.SourceAccount().AccountID != merchant.Address() ||
		pay.Destination != e.payer || pay.Amount != orders.FormatAmount(e.order.Amount+10_000_000) ||
		pay.Asset != (txnbuild.CreditAsset{Code: testnet.USDCCode, Issuer: testnet.USDCIssuer}) ||
		string(memo) != "refund:"+e.order.Memo {
		t.Errorf("refund tx = %+v, memo %q", pay, memo)
	}
	if o.SupplierOrderID != "" || o.LPA != "" {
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
	e.checkRefund(t, e.step(t))
	if e.sup.calls != supplierAttempts {
		t.Errorf("%d supplier calls", e.sup.calls)
	}
}

func TestPermanentFailureRefunds(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{fmt.Errorf("%w: out of stock", supplier.ErrPermanent)}
	e.checkRefund(t, e.step(t))
	if e.sup.calls != 1 {
		t.Errorf("permanent error retried: %d calls", e.sup.calls)
	}
	e.step(t) // nothing left to do
	if e.hz.submits != 1 || e.sup.calls != 1 {
		t.Errorf("after another step: %d submits, %d supplier calls", e.hz.submits, e.sup.calls)
	}
}

func TestCrashAfterRefundSubmitBeforeRecord(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{supplier.ErrPermanent}
	e.hz.crashAfterApply = true
	crash(t, func() { e.worker().Step(context.Background()) })
	if o := e.get(t); o.State != orders.StateRefunding || o.RefundTx == "" {
		t.Fatalf("after crash: %+v", o)
	}
	e.checkRefund(t, e.step(t))
	if e.hz.submits != 1 {
		t.Errorf("%d submits", e.hz.submits)
	}
}

func TestUnappliedRefundResubmittedThenRebuiltAfterExpiry(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{supplier.ErrPermanent}
	e.hz.drop = true
	first := e.step(t)
	if first.State != orders.StateRefunding || first.RefundAttempts != 1 || e.hz.submits != 1 {
		t.Fatalf("after dropped submit: %+v", first)
	}

	// Still within its time bounds: the same transaction is sent again, never a new one.
	if o := e.step(t); o.RefundTx != first.RefundTx || o.RefundAttempts != 1 || e.hz.submits != 2 {
		t.Fatalf("before expiry: %+v, %d submits", o, e.hz.submits)
	}

	e.hz.drop = false
	e.hz.closedAt = time.Unix(first.RefundExpires+1, 0)
	o := e.step(t)
	e.checkRefund(t, o)
	if o.RefundTx == first.RefundTx || o.RefundAttempts != 2 {
		t.Errorf("not rebuilt: %+v", o)
	}
}

func TestRefundCannotBeSentEndsRefundFailed(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{supplier.ErrPermanent}
	e.hz.noTrust = true
	o := e.step(t) // submitted, failed on the ledger
	o = e.step(t)  // read back from Horizon
	if o.Status(time.Now()) != orders.StatusRefundFailed || !strings.Contains(o.Reason, "op_no_trust") {
		t.Fatalf("order = %+v", o)
	}
	for range 3 {
		e.step(t)
	}
	if e.hz.submits != 1 {
		t.Errorf("refund retried: %d submits", e.hz.submits)
	}
}

func TestRefundGivesUpAfterExpiredAttempts(t *testing.T) {
	e := setup(t)
	e.sup.errs = []error{supplier.ErrPermanent}
	e.hz.drop = true
	var o orders.Order
	for range 10 {
		o = e.step(t)
		e.hz.closedAt = time.Unix(o.RefundExpires+1, 0)
	}
	if o.Status(time.Now()) != orders.StatusRefundFailed || o.RefundAttempts != refundAttempts || !strings.Contains(o.Reason, "expired") {
		t.Errorf("order = %+v", o)
	}
	if e.hz.submits != refundAttempts {
		t.Errorf("%d submits", e.hz.submits)
	}
}
