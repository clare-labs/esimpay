package fulfil

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/txnbuild"
	"github.com/stellar/go-stellar-sdk/xdr"

	"github.com/clare-labs/esimpay/backend/internal/balance"
	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/supplier"
)

const (
	contract   = "CBEZ65MNDA5MRDFLCWOXW2FCC57UUJRDKX67CKSPIMGKAPTFCEL3KL2B"
	deposit    = 10_000_000 // 1 USDC
	pricePerMB = 40_250     // 0.004025 USDC
	usageMB    = 25         // one report costs 1_006_250
	openTx     = "0000000000000000000000000000000000000000000000000000000000000abc"
)

// fakeContract is the balance contract: Invoke simulates a call against the current state,
// and a call changes the state only when its transaction is applied by the fake Horizon.
type fakeContract struct {
	plans    map[balance.Key]*balance.Plan
	openedAt time.Time
	closed   map[string][2]int64 // close tx hash -> to operator, to user
	invokes  []string
}

func (c *fakeContract) Plan(_ context.Context, key balance.Key) (balance.Plan, error) {
	p, ok := c.plans[key]
	if !ok {
		return balance.Plan{}, balance.PlanNotFound
	}
	return *p, nil
}

func (c *fakeContract) OpenTx(context.Context, balance.Key, int64) (string, time.Time, error) {
	return openTx, c.openedAt, nil
}

func (c *fakeContract) Closed(_ context.Context, hash string) (int64, int64, error) {
	r := c.closed[hash]
	return r[0], r[1], nil
}

func keyOf(args []xdr.ScVal) balance.Key {
	var k balance.Key
	copy(k[:], *args[0].Bytes)
	return k
}

func (c *fakeContract) Invoke(_ context.Context, source, fn string, args ...xdr.ScVal) (*txnbuild.InvokeHostFunction, error) {
	c.invokes = append(c.invokes, fn)
	p, ok := c.plans[keyOf(args)]
	switch {
	case !ok:
		return nil, balance.PlanNotFound
	case p.Closed:
		return nil, balance.PlanClosed
	case fn == "charge" && uint64(*args[1].U64) <= p.LastReportID:
		return nil, balance.StaleReport
	case fn == "charge" && p.Charged+int64(args[3].I128.Lo) > p.Deposit:
		return nil, balance.ExceedsDeposit
	}
	id := xdr.ContractId{1}
	return &txnbuild.InvokeHostFunction{SourceAccount: source, HostFunction: xdr.HostFunction{
		Type: xdr.HostFunctionTypeHostFunctionTypeInvokeContract,
		InvokeContract: &xdr.InvokeContractArgs{
			ContractAddress: xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: &id},
			FunctionName:    xdr.ScSymbol(fn), Args: args}}}, nil
}

func (c *fakeContract) apply(tx *txnbuild.Transaction, hash string) {
	op, ok := tx.Operations()[0].(*txnbuild.InvokeHostFunction)
	if !ok {
		return
	}
	call := op.HostFunction.InvokeContract
	p := c.plans[keyOf(call.Args)]
	switch call.FunctionName {
	case "charge":
		p.LastReportID = uint64(*call.Args[1].U64)
		p.Charged += int64(call.Args[3].I128.Lo)
	case "close":
		p.Closed = true
		c.closed[hash] = [2]int64{p.Charged, p.Deposit - p.Charged}
	}
}

type paygEnv struct {
	*env
	c   *fakeContract
	now time.Time
	key balance.Key
}

// newPayg stores a pending pay-as-you-go order for user with a 1 USDC deposit, valid 1 hour.
func newPayg(t *testing.T) *paygEnv {
	t.Helper()
	store, err := orders.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().Truncate(time.Second)
	o, err := store.CreatePayg(context.Background(), "jp-payg-30d", orders.Payg{Account: keypair.MustRandom().Address(),
		Contract: contract, Deposit: deposit, PricePerMB: pricePerMB, Until: now.Add(time.Hour)}, 15*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := balance.ParseKey(o.Payg.Key)
	e := &paygEnv{env: &env{store: store, sup: &fakeSupplier{placed: map[string]supplier.Order{}}, hz: newHorizon(), order: o},
		c: &fakeContract{plans: map[balance.Key]*balance.Plan{}, closed: map[string][2]int64{}}, now: now, key: key}
	e.hz.onApply = e.c.apply
	return e
}

// open opens the order's plan as the order asks, as changed by change, at the current time.
func (e *paygEnv) open(change func(*balance.Plan)) {
	p := e.order.Payg
	plan := &balance.Plan{User: p.Account, Deposit: p.Deposit, PricePerMB: p.PricePerMB, ExpiresAt: uint64(p.Until.Unix())}
	if change != nil {
		change(plan)
	}
	e.c.plans[e.key], e.c.openedAt = plan, e.now
}

func (e *paygEnv) step(t *testing.T) orders.Order {
	t.Helper()
	w := e.worker()
	w.Balance, w.Contract, w.UsageEvery, w.UsageMB, w.Now = e.c, contract, time.Minute, usageMB, func() time.Time { return e.now }
	if err := w.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e.get(t)
}

// active opens the plan and steps once: the deposit is confirmed and the eSIM placed.
func (e *paygEnv) active(t *testing.T) {
	t.Helper()
	e.open(nil)
	if o := e.step(t); o.State != orders.StatusActive || o.PaidTx != openTx || o.SupplierOrderID == "" {
		t.Fatalf("after deposit: %+v", o)
	}
}

func (e *paygEnv) reports(t *testing.T) []orders.Report {
	t.Helper()
	r, err := e.store.Reports(context.Background(), e.order.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *paygEnv) calls(fn string) (n int) {
	for _, tx := range e.hz.txs {
		if op, ok := tx.Operations()[0].(*txnbuild.InvokeHostFunction); ok && string(op.HostFunction.InvokeContract.FunctionName) == fn {
			n++
		}
	}
	return n
}

// wantClosed checks the order ended in state with the plan closed once, and what went where.
func (e *paygEnv) wantClosed(t *testing.T, o orders.Order, state, why string, charged int64) {
	t.Helper()
	if o.State != state || o.Payg.Close != why || o.Payg.Charged != charged || o.Payg.Refunded != deposit-charged ||
		o.RefundTx == "" || e.c.closed[o.RefundTx] != [2]int64{charged, deposit - charged} || e.calls("close") != 1 {
		t.Errorf("order %+v payg %+v; closes applied %d", o, *o.Payg, e.calls("close"))
	}
}

func TestDepositConfirmedOnlyWhenAllMatch(t *testing.T) {
	e := newPayg(t)
	if o := e.step(t); o.State != "" || o.PaidTx != "" || e.sup.calls != 0 {
		t.Fatalf("before any deposit: %+v", o)
	}
	e.active(t)
	if e.sup.calls != 1 || len(e.hz.txs) != 0 {
		t.Errorf("%d supplier calls, %d txs", e.sup.calls, len(e.hz.txs))
	}

	for name, change := range map[string]func(*balance.Plan){
		"user":    func(p *balance.Plan) { p.User = keypair.MustRandom().Address() },
		"deposit": func(p *balance.Plan) { p.Deposit-- },
		"price":   func(p *balance.Plan) { p.PricePerMB++ },
		"expiry":  func(p *balance.Plan) { p.ExpiresAt += 60 },
	} {
		t.Run(name, func(t *testing.T) {
			e := newPayg(t)
			e.open(change)
			o := e.step(t)
			// The plan is closed at once: a plan that was never charged returns its whole deposit.
			if o.PaidTx != openTx || e.sup.calls != 0 || !strings.HasPrefix(o.Payg.Close, orders.CloseRejected) ||
				o.State != orders.StatusRefunded || e.calls("close") != 1 || e.calls("charge") != 0 {
				t.Errorf("mismatched %s: order %+v payg %+v", name, o, *o.Payg)
			}
		})
	}

	t.Run("after_order_expiry", func(t *testing.T) {
		e := newPayg(t)
		e.now = e.now.Add(16 * time.Minute)
		e.open(nil)
		if o := e.step(t); o.State != orders.StatusRefunded || o.Payg.Close != orders.CloseRejected+"opened after the order expired" || e.sup.calls != 0 {
			t.Errorf("late deposit: %+v", o)
		}
	})
}

func TestPaygSupplierFailureClosesAndRefunds(t *testing.T) {
	e := newPayg(t)
	e.sup.errs = []error{supplier.ErrPermanent}
	e.open(nil)
	o := e.step(t)
	e.wantClosed(t, o, orders.StatusRefunded, orders.CloseSupplier, 0)
	if o.SupplierOrderID != "" || len(e.reports(t)) != 0 {
		t.Errorf("failed order %+v has usage", o)
	}
}

func TestUsageChargedEachInterval(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	e.now = e.now.Add(59 * time.Second)
	e.step(t)
	if n := len(e.reports(t)); n != 0 {
		t.Fatalf("%d reports before the interval", n)
	}
	for i := 1; i <= 2; i++ {
		e.now = e.now.Add(time.Minute)
		e.step(t)
	}
	r := e.reports(t)
	plan := e.c.plans[e.key]
	if len(r) != 2 || r[0].ID != 1 || r[1].ID != 2 || r[1].State != orders.StateCharged || r[1].MB != usageMB ||
		r[1].Amount != usageMB*pricePerMB || plan.Charged != 2*usageMB*pricePerMB || plan.LastReportID != 2 || e.calls("charge") != 2 {
		t.Errorf("reports %+v, plan %+v", r, plan)
	}
}

// A report's transaction is stored before it is submitted, so a crash between the ledger
// applying it and the worker recording that never charges the report twice.
func TestChargeOnceAcrossCrash(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	e.now = e.now.Add(time.Minute)
	e.hz.crashAfterApply = true
	crash(t, func() { e.step(t) })
	e.step(t) // a fresh worker, as after a restart
	if r := e.reports(t); len(r) != 1 || r[0].State != orders.StateCharged || e.calls("charge") != 1 || e.hz.submits != 1 {
		t.Fatalf("reports %+v, %d charges applied, %d submits", r, e.calls("charge"), e.hz.submits)
	}

	// Even if Horizon lost the applied transaction, the contract refuses the report again.
	e.now = e.now.Add(time.Minute)
	e.hz.crashAfterApply = true
	crash(t, func() { e.step(t) })
	for hash := range e.hz.applied {
		delete(e.hz.applied, hash)
	}
	e.hz.closedAt = e.hz.closedAt.Add(time.Hour) // the stored transaction looks expired unapplied
	e.step(t)
	r := e.reports(t)
	if len(r) != 2 || r[1].State != orders.StateCharged || e.calls("charge") != 2 || e.c.plans[e.key].Charged != 2*usageMB*pricePerMB {
		t.Errorf("reports %+v, %d charges applied", r, e.calls("charge"))
	}
}

// The last report is charged only what is left of the deposit, and the plan then closes.
func TestChargeNeverExceedsDepositAndExhaustedCloses(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	var o orders.Order
	for i := 0; i < 12 && o.State != orders.StatusClosed; i++ {
		e.now = e.now.Add(time.Minute)
		o = e.step(t)
	}
	r := e.reports(t)
	var sum int64
	for _, x := range r {
		sum += x.Amount
	}
	// 9 full reports of 1_006_250, then the remaining 943_750.
	if len(r) != 10 || r[9].Amount != deposit-9*usageMB*pricePerMB || sum != deposit {
		t.Errorf("reports %+v", r)
	}
	e.wantClosed(t, o, orders.StatusClosed, orders.CloseExhausted, deposit)
}

func TestExpiryCloses(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	e.now = e.now.Add(time.Minute)
	e.step(t)
	// No report within the last 30 seconds: it could land after the plan's expiry.
	e.now = e.order.Payg.Until.Add(-20 * time.Second)
	e.step(t)
	if n := len(e.reports(t)); n != 1 {
		t.Errorf("%d reports", n)
	}
	e.now = e.order.Payg.Until
	e.wantClosed(t, e.step(t), orders.StatusClosed, orders.CloseExpired, usageMB*pricePerMB)
}

func TestEndedByUser(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	e.now = e.now.Add(time.Minute)
	e.step(t)
	if ok, err := e.store.RequestClose(context.Background(), e.order.ID, orders.CloseUser); !ok || err != nil {
		t.Fatalf("RequestClose = %v, %v", ok, err)
	}
	e.now = e.now.Add(time.Minute) // a report would be due, but the plan is closing
	e.wantClosed(t, e.step(t), orders.StatusClosed, orders.CloseUser, usageMB*pricePerMB)
	if ok, _ := e.store.RequestClose(context.Background(), e.order.ID, orders.CloseUser); ok {
		t.Error("closed twice")
	}
}

// A plan the user closed after expiry: the close is refused and the plan's state is final.
func TestClosedOutsideWorker(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	e.c.plans[e.key].Closed = true
	e.now = e.order.Payg.Until
	o := e.step(t)
	if o.State != orders.StatusClosed || o.Payg.Refunded != deposit || e.calls("close") != 0 {
		t.Errorf("order %+v payg %+v", o, *o.Payg)
	}
}

// Charges and closes are signed by the merchant like refunds, so they share its sequence
// number: while one is in doubt nothing else is built.
func TestContractCallsAndRefundsTakeTurns(t *testing.T) {
	e := newPayg(t)
	e.active(t)
	e.payer = keypair.MustRandom().Address()
	short := e.payUnmatched(t, func(p *orders.Payment) { p.Memo = "wrongmemo"; p.Amount = 20_000_000 })
	e.now = e.now.Add(time.Minute)
	e.hz.drop = true
	e.step(t)
	if u := e.unmatched(t, short.OperationID); e.hz.submits != 1 || u.RefundEnvelope != "" {
		t.Fatalf("%d submits while one is in doubt; payment %+v", e.hz.submits, u)
	}
	e.hz.drop = false
	e.step(t)
	u := e.unmatched(t, short.OperationID)
	if r := e.reports(t); len(r) != 1 || r[0].State != orders.StateCharged || u.RefundState != orders.StatusRefunded ||
		len(e.hz.txs) != 2 || e.hz.txs[0].SequenceNumber() == e.hz.txs[1].SequenceNumber() {
		t.Errorf("reports %+v, payment %+v, %d applied", r, u, len(e.hz.txs))
	}
}

// A classic USDC payment with a pay-as-you-go order's memo pays nothing and is sent back.
func TestClassicPaymentToPaygOrderRefunded(t *testing.T) {
	e := newPayg(t)
	e.payer = keypair.MustRandom().Address()
	p, reason := e.pay(t, func(p *orders.Payment) { p.Amount = deposit })
	if reason != orders.ReasonPayg {
		t.Fatalf("reason = %q", reason)
	}
	e.step(t)
	if u := e.unmatched(t, p.OperationID); u.RefundState != orders.StatusRefunded {
		t.Errorf("payment %+v", u)
	}
	if o := e.get(t); o.PaidTx != "" || o.State != "" {
		t.Errorf("order %+v", o)
	}
}

// Without a balance contract, pay-as-you-go orders are left alone and other work goes on.
func TestPaygOrdersLeftAloneWithoutBalance(t *testing.T) {
	e := newPayg(t)
	e.open(nil)
	e.env.step(t)
	if o := e.get(t); o.State != "" || o.PaidTx != "" || len(e.c.invokes) != 0 {
		t.Errorf("order %+v", o)
	}
}
