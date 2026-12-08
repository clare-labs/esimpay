package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/keypair"

	"github.com/clare-labs/esimpay/backend/internal/auth"
	"github.com/clare-labs/esimpay/backend/internal/kyc"
	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/supplier"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

const merchant = "GMERCHANTPUBLICKEY"

func newAPI(t *testing.T) (*api, *time.Time) {
	t.Helper()
	store, err := orders.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	kycStore, err := kyc.NewStore(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	signer := keypair.MustRandom()
	return &api{supplier: supplier.New(), store: store, markup: 15, ttl: 15 * time.Minute,
		merchant: merchant, now: clock, kyc: kycStore,
		auth: &auth.Server{Signer: signer, Passphrase: testnet.Passphrase, HomeDomain: "localhost:8080",
			WebAuthDomain: "localhost:8080", Issuer: "http://localhost:8080/auth", Secret: []byte("0123456789abcdef0123456789abcdef"),
			Accounts: noAccounts{}, ChallengeTTL: auth.ChallengeTTL, Now: clock},
		toml: stellarTOML("http://localhost:8080", signer.Address()),
	}, &now
}

func do(t *testing.T, a *api, method, path, body string, wantStatus int, out any) {
	t.Helper()
	rec := httptest.NewRecorder()
	a.handler().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != wantStatus {
		t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, wantStatus)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("content type = %q", got)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHealthz(t *testing.T) {
	a, _ := newAPI(t)
	var body map[string]string
	do(t, a, "GET", "/healthz", "", http.StatusOK, &body)
	if body["status"] != "ok" {
		t.Errorf("body = %v", body)
	}
}

func TestPlans(t *testing.T) {
	a, _ := newAPI(t)
	var all []map[string]any
	do(t, a, "GET", "/plans", "", http.StatusOK, &all)
	countries := map[any]bool{}
	for _, p := range all {
		countries[p["country"]] = true
		for key := range p {
			if strings.Contains(key, "wholesale") {
				t.Errorf("plan exposes %s", key)
			}
		}
	}
	if len(all) < 8 || len(countries) < 4 {
		t.Errorf("%d plans in %d countries", len(all), len(countries))
	}

	var jp []planJSON
	do(t, a, "GET", "/plans?country=jp", "", http.StatusOK, &jp)
	if len(jp) == 0 {
		t.Fatal("no Japan plans")
	}
	for _, p := range jp {
		if p.Country != "JP" {
			t.Errorf("country filter let %s through", p.ID)
		}
	}
	// jp-1gb-7d wholesale 4.50 USD + 15% = 5.175, rounded up to the cent.
	if jp[0].ID != "jp-1gb-7d" || jp[0].PriceUSDC != "5.1800000" {
		t.Errorf("first JP plan = %+v", jp[0])
	}

	var none []planJSON
	do(t, a, "GET", "/plans?country=ZZ", "", http.StatusOK, &none)
	if none == nil || len(none) != 0 {
		t.Errorf("unknown country = %v, want []", none)
	}
}

func TestOrderLifecycle(t *testing.T) {
	a, now := newAPI(t)
	var o orderJSON
	do(t, a, "POST", "/orders", `{"plan_id":"kr-3gb-10d"}`, http.StatusCreated, &o)
	if o.Status != "pending" || o.PlanID != "kr-3gb-10d" || o.AmountUSDC != "9.1900000" ||
		o.PayTo != merchant || o.AssetCode != "USDC" || o.AssetIssuer != testnet.USDCIssuer ||
		o.MemoType != "text" || o.Memo == "" || len(o.Memo) > 28 || !o.ExpiresAt.Equal(now.Add(15*time.Minute)) {
		t.Errorf("created = %+v", o)
	}

	var other orderJSON
	do(t, a, "POST", "/orders", `{"plan_id":"kr-3gb-10d"}`, http.StatusCreated, &other)
	if other.Memo == o.Memo || other.ID == o.ID {
		t.Error("two orders share a memo or id")
	}

	// Paid through the store, as the watcher does.
	stored, err := a.store.Get(context.Background(), o.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := &orders.Payment{OperationID: "op", TxHash: "tx", Successful: true, From: "GUSER", To: merchant,
		AssetCode: testnet.USDCCode, AssetIssuer: testnet.USDCIssuer, Amount: stored.Amount,
		MemoType: "text", Memo: o.Memo, ClosedAt: *now}
	if _, reason, err := a.store.Apply(context.Background(), merchant, 0, p, "1"); err != nil || reason != "" {
		t.Fatalf("Apply = %q, %v", reason, err)
	}
	var got orderJSON
	do(t, a, "GET", "/orders/"+o.ID, "", http.StatusOK, &got)
	if got.Status != "paid" || got.PaymentTx != "tx" || got.PaymentPayer != "GUSER" {
		t.Errorf("paid order = %+v", got)
	}

	*now = now.Add(15 * time.Minute)
	var expired orderJSON
	do(t, a, "GET", "/orders/"+other.ID, "", http.StatusOK, &expired)
	if expired.Status != "expired" || expired.PaymentTx != "" {
		t.Errorf("unpaid order after TTL = %+v", expired)
	}
	do(t, a, "GET", "/orders/"+o.ID, "", http.StatusOK, &got)
	if got.Status != "paid" {
		t.Errorf("paid order after TTL = %+v", got)
	}
}

func TestErrors(t *testing.T) {
	a, _ := newAPI(t)
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/orders", `{"plan_id":"nope"}`, http.StatusUnprocessableEntity},
		{"POST", "/orders", `{"plan_id":`, http.StatusBadRequest},
		{"POST", "/orders", `{}`, http.StatusBadRequest},
		{"POST", "/orders", `{"plan_id":"` + strings.Repeat("x", maxBody) + `"}`, http.StatusRequestEntityTooLarge},
		{"GET", "/orders/nope", "", http.StatusNotFound},
	} {
		var body map[string]string
		do(t, a, c.method, c.path, c.body, c.status, &body)
		if body["error"] == "" {
			t.Errorf("%s %s: no error message", c.method, c.path)
		}
	}
}

func TestOrderStatuses(t *testing.T) {
	a, now := newAPI(t)
	ctx := context.Background()
	oldFields := []string{"id", "plan_id", "amount_usdc", "asset_code", "asset_issuer", "pay_to", "memo_type", "memo",
		"status", "created_at", "expires_at", "payment_tx_hash", "payer"}
	// paid creates and pays an order, then moves it to state through the refunding state if needed.
	paid := func(n int, state string, set func(*orders.Order)) string {
		var created orderJSON
		do(t, a, "POST", "/orders", `{"plan_id":"jp-1gb-7d"}`, http.StatusCreated, &created)
		o, _ := a.store.Get(ctx, created.ID)
		p := &orders.Payment{OperationID: fmt.Sprint("op", n), TxHash: fmt.Sprint("tx", n), Successful: true, From: "GUSER", To: merchant,
			AssetCode: testnet.USDCCode, AssetIssuer: testnet.USDCIssuer, Amount: o.Amount, MemoType: "text", Memo: o.Memo, ClosedAt: *now}
		if _, reason, err := a.store.Apply(ctx, merchant, 0, p, fmt.Sprint(n)); err != nil || reason != "" {
			t.Fatalf("Apply = %q, %v", reason, err)
		}
		o, _ = a.store.Get(ctx, o.ID)
		from := ""
		if state == orders.StatusRefunded || state == orders.StatusRefundFailed {
			o.State = orders.StateRefunding
			if err := a.store.Update(ctx, o, ""); err != nil {
				t.Fatal(err)
			}
			from = orders.StateRefunding
		}
		if state != "" {
			o.State = state
			set(&o)
			if err := a.store.Update(ctx, o, from); err != nil {
				t.Fatal(err)
			}
		}
		return o.ID
	}
	ids := map[string]string{
		"paid": paid(1, "", nil),
		"refunding": paid(2, orders.StateRefunding, func(o *orders.Order) {
			o.RefundTx, o.Reason = "rtx-pending", "supplier: out of stock"
		}),
		"fulfilled": paid(3, orders.StatusFulfilled, func(o *orders.Order) {
			o.SupplierOrderID, o.ICCID, o.LPA = "S1", "89010000000000000001", "LPA:1$smdp.test$CODE"
		}),
		"refunded":      paid(4, orders.StatusRefunded, func(o *orders.Order) { o.RefundTx = "rtx" }),
		"refund_failed": paid(5, orders.StatusRefundFailed, func(o *orders.Order) { o.RefundTx, o.Reason = "rtx-failed", "op_no_trust" }),
	}
	for name, want := range map[string]struct {
		status string
		extra  map[string]any
	}{
		"paid":          {"paid", nil},
		"refunding":     {"paid", nil},
		"fulfilled":     {"fulfilled", map[string]any{"esim": map[string]any{"supplier_order_id": "S1", "iccid": "89010000000000000001", "lpa": "LPA:1$smdp.test$CODE"}}},
		"refunded":      {"refunded", map[string]any{"refund_tx_hash": "rtx"}},
		"refund_failed": {"refund_failed", map[string]any{"refund_error": "op_no_trust"}},
	} {
		var got map[string]any
		do(t, a, "GET", "/orders/"+ids[name], "", http.StatusOK, &got)
		if got["status"] != want.status || len(got) != len(oldFields)+len(want.extra) {
			t.Errorf("%s: %v", name, got)
		}
		for _, f := range oldFields {
			if _, ok := got[f]; !ok {
				t.Errorf("%s: no %s", name, f)
			}
		}
		for k, v := range want.extra {
			if !reflect.DeepEqual(got[k], v) {
				t.Errorf("%s: %s = %v, want %v", name, k, got[k], v)
			}
		}
	}
}
