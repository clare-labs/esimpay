package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/strkey"
	"github.com/stellar/go-stellar-sdk/support/render/problem"
	"github.com/stellar/go-stellar-sdk/txnbuild"

	"github.com/clare-labs/esimpay/backend/internal/auth"
	"github.com/clare-labs/esimpay/backend/internal/kyc"
)

// noAccounts is a Horizon where no account exists, so the master key must sign.
type noAccounts struct{}

func (noAccounts) AccountDetail(horizonclient.AccountRequest) (horizon.Account, error) {
	return horizon.Account{}, &horizonclient.Error{Problem: problem.P{Type: "https://stellar.org/horizon-errors/not_found", Status: 404}}
}

const kycPlan = "jp-20gb-30d"

var identity = map[string]string{
	"first_name": "Test", "last_name": "Traveller", "birth_date": "1990-04-23", "email_address": "test@example.com",
	"address_country_code": "VNM", "id_type": "passport", "id_number": "TEST-0001",
}

func token(a *api, account string) string {
	now := a.now()
	return auth.Sign(a.auth.Secret, auth.Claims{Issuer: a.auth.Issuer, Subject: account, IssuedAt: now.Unix(), Expires: now.Add(time.Hour).Unix()})
}

func send(a *api, method, path, bearer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	a.handler().ServeHTTP(rec, req)
	return rec
}

func countOrders(t *testing.T, a *api) int {
	t.Helper()
	var n int
	if err := a.store.DB().QueryRow(`SELECT count(*) FROM orders`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantKYCRequired(t *testing.T, a *api, bearer string) {
	t.Helper()
	before := countOrders(t, a)
	rec := send(a, "POST", "/orders", bearer, `{"plan_id":"`+kycPlan+`"}`)
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusForbidden || body["code"] != "kyc_required" || body["error"] == "" {
		t.Errorf("POST /orders = %d %s, want 403 kyc_required", rec.Code, rec.Body)
	}
	if countOrders(t, a) != before {
		t.Error("an order was created")
	}
}

func TestOrderKYCNoToken(t *testing.T) {
	a, _ := newAPI(t)
	for _, bearer := range []string{"", "not-a-jwt", token(a, "GNOTANACCOUNT")} {
		rec := send(a, "POST", "/orders", bearer, `{"plan_id":"`+kycPlan+`"}`)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("bearer %.10q: %d %s, want 401", bearer, rec.Code, rec.Body)
		}
	}
	if countOrders(t, a) != 0 {
		t.Error("an order was created")
	}
}

func TestOrderKYCTokenWithoutKYC(t *testing.T) {
	a, _ := newAPI(t)
	wantKYCRequired(t, a, token(a, keypair.MustRandom().Address()))
}

func TestOrderKYCPartial(t *testing.T) {
	a, _ := newAPI(t)
	user := keypair.MustRandom().Address()
	partial := map[string]string{"first_name": "Test", "last_name": "Traveller"}
	if _, err := a.kyc.Merge(context.Background(), user, partial, a.now()); err != nil {
		t.Fatal(err)
	}
	wantKYCRequired(t, a, token(a, user))
}

func TestOrderKYCAccepted(t *testing.T) {
	a, _ := newAPI(t)
	user := keypair.MustRandom().Address()
	if _, err := a.kyc.Merge(context.Background(), user, identity, a.now()); err != nil {
		t.Fatal(err)
	}
	var o orderJSON
	rec := send(a, "POST", "/orders", token(a, user), `{"plan_id":"`+kycPlan+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /orders = %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &o)
	stored, err := a.store.Get(context.Background(), o.ID)
	if err != nil || stored.KYCAccount != user || stored.PlanID != kycPlan {
		t.Errorf("stored = %+v, %v", stored, err)
	}

	// Deleting the identity blocks the plan again.
	if err := a.kyc.Delete(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	wantKYCRequired(t, a, token(a, user))
}

func TestOrderNonKYCPlanUnaffected(t *testing.T) {
	a, _ := newAPI(t)
	for _, bearer := range []string{"", "garbage", token(a, keypair.MustRandom().Address())} {
		var o map[string]any
		rec := send(a, "POST", "/orders", bearer, `{"plan_id":"jp-1gb-7d"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("bearer %.10q: %d %s", bearer, rec.Code, rec.Body)
		}
		json.Unmarshal(rec.Body.Bytes(), &o)
		want := []string{"amount_usdc", "asset_code", "asset_issuer", "created_at", "expires_at", "id", "memo", "memo_type", "pay_to", "plan_id", "status"}
		var got []string
		for k := range o {
			got = append(got, k)
		}
		if len(got) != len(want) {
			t.Errorf("fields = %v, want %v", got, want)
		}
		stored, _ := a.store.Get(context.Background(), o["id"].(string))
		if stored.KYCAccount != "" {
			t.Errorf("KYC account stored on a plain order: %q", stored.KYCAccount)
		}
	}
}

func TestStellarTOML(t *testing.T) {
	a, _ := newAPI(t)
	rec := send(a, "GET", "/.well-known/stellar.toml", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("toml = %d %v", rec.Code, rec.Header())
	}
	want := map[string]string{
		"NETWORK_PASSPHRASE": "Test SDF Network ; September 2015",
		"SIGNING_KEY":        a.auth.Signer.Address(),
		"WEB_AUTH_ENDPOINT":  "http://localhost:8080/auth",
		"KYC_SERVER":         "http://localhost:8080/kyc",
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(rec.Body.String()), "\n") {
		k, v, _ := strings.Cut(line, "=")
		got[k] = strings.Trim(v, `"`)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("toml = %v", got)
	}
	if _, err := strkey.Decode(strkey.VersionByteAccountID, got["SIGNING_KEY"]); err != nil {
		t.Errorf("SIGNING_KEY: %v", err)
	}
}

func TestParsePublicURL(t *testing.T) {
	for in, want := range map[string]string{"": "http://localhost:8080", "https://pay.example.com/": "https://pay.example.com"} {
		if u, err := parsePublicURL(in); err != nil || u.String() != want {
			t.Errorf("%q = %v, %v", in, u, err)
		}
	}
	for _, bad := range []string{"localhost:8080", "ftp://x", "https://x/api", "https://x?a=1", "https://" + strings.Repeat("a", 60) + ".com"} {
		if _, err := parsePublicURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCORS(t *testing.T) {
	a, _ := newAPI(t)
	for _, path := range []string{"/kyc/customer", "/auth", "/kyc/customer/GABC", "/.well-known/stellar.toml"} {
		req := httptest.NewRequest("OPTIONS", path, nil)
		req.Header.Set("Origin", "http://localhost:5173")
		req.Header.Set("Access-Control-Request-Method", "PUT")
		req.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
		rec := httptest.NewRecorder()
		a.handler().ServeHTTP(rec, req)
		h := rec.Header()
		if rec.Code != http.StatusNoContent || h.Get("Access-Control-Allow-Origin") != "*" ||
			!strings.Contains(h.Get("Access-Control-Allow-Methods"), "PUT") ||
			!strings.Contains(strings.ToLower(h.Get("Access-Control-Allow-Headers")), "authorization") ||
			h.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s preflight = %d %v", path, rec.Code, h)
		}
	}
	if rec := send(a, "GET", "/kyc/customer", "", ""); rec.Header().Get("Access-Control-Allow-Origin") != "*" || rec.Code != http.StatusUnauthorized {
		t.Errorf("KYC error response = %d %v", rec.Code, rec.Header())
	}
	if rec := send(a, "GET", "/plans", "", ""); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("CORS added to /plans")
	}
}

// TestWalletFlow signs in with SEP-10, completes SEP-12 and buys a KYC plan through the routes.
func TestWalletFlow(t *testing.T) {
	a, _ := newAPI(t)
	user := keypair.MustRandom()
	rec := send(a, "GET", "/auth?account="+user.Address(), "", "")
	var challenge struct{ Transaction string }
	json.Unmarshal(rec.Body.Bytes(), &challenge)
	parsed, err := txnbuild.TransactionFromXDR(challenge.Transaction)
	if err != nil {
		t.Fatalf("GET /auth = %d %s: %v", rec.Code, rec.Body, err)
	}
	tx, _ := parsed.Transaction()
	tx, _ = tx.Sign(a.auth.Passphrase, user)
	signed, _ := tx.Base64()
	body, _ := json.Marshal(map[string]string{"transaction": signed})
	rec = send(a, "POST", "/auth", "", string(body))
	var tok struct{ Token string }
	json.Unmarshal(rec.Body.Bytes(), &tok)
	if rec.Code != http.StatusOK || tok.Token == "" {
		t.Fatalf("POST /auth = %d %s", rec.Code, rec.Body)
	}

	wantKYCRequired(t, a, tok.Token)
	body, _ = json.Marshal(identity)
	if rec = send(a, "PUT", "/kyc/customer", tok.Token, string(body)); rec.Code != http.StatusAccepted {
		t.Fatalf("PUT /kyc/customer = %d %s", rec.Code, rec.Body)
	}
	if c, _ := a.kyc.Get(context.Background(), user.Address()); c.Status() != kyc.StatusAccepted {
		t.Fatalf("status = %s", c.Status())
	}
	if rec = send(a, "POST", "/orders", tok.Token, `{"plan_id":"`+kycPlan+`"}`); rec.Code != http.StatusCreated {
		t.Errorf("POST /orders after KYC = %d %s", rec.Code, rec.Body)
	}
	if rec = send(a, "DELETE", "/kyc/customer/"+user.Address(), tok.Token, ""); rec.Code != http.StatusOK {
		t.Errorf("DELETE = %d %s", rec.Code, rec.Body)
	}
	wantKYCRequired(t, a, tok.Token)
}
