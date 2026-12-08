package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	return &api{supplier: supplier.New(), store: store, markup: 15, ttl: 15 * time.Minute,
		merchant: merchant, now: func() time.Time { return now }}, &now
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
	if _, reason, err := a.store.Apply(context.Background(), merchant, p, "1"); err != nil || reason != "" {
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
