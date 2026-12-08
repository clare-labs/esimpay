package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/network"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/strkey"
	"github.com/stellar/go-stellar-sdk/support/render/problem"
	"github.com/stellar/go-stellar-sdk/txnbuild"
	"github.com/stellar/go-stellar-sdk/xdr"
)

const (
	passphrase = network.TestNetworkPassphrase
	domain     = "localhost:8080"
	issuer     = "http://localhost:8080/auth"
)

// fakeAccounts stands in for Horizon: accounts not in the map do not exist.
type fakeAccounts map[string]horizon.Account

func (f fakeAccounts) AccountDetail(r horizonclient.AccountRequest) (horizon.Account, error) {
	if a, ok := f[r.AccountID]; ok {
		return a, nil
	}
	return horizon.Account{}, &horizonclient.Error{Problem: problem.P{Type: "https://stellar.org/horizon-errors/not_found", Status: 404}}
}

func newServer() *Server {
	return &Server{Signer: keypair.MustRandom(), Passphrase: passphrase, HomeDomain: domain, WebAuthDomain: domain,
		Issuer: issuer, Secret: []byte("0123456789abcdef0123456789abcdef"), Accounts: fakeAccounts{},
		ChallengeTTL: ChallengeTTL, Now: time.Now}
}

func getChallenge(t *testing.T, s *Server, account string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Challenge(rec, httptest.NewRequest("GET", "/auth?account="+account, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /auth = %d %s", rec.Code, rec.Body)
	}
	var body struct{ Transaction, Network_passphrase string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Network_passphrase != passphrase {
		t.Errorf("network_passphrase = %q", body.Network_passphrase)
	}
	return body.Transaction
}

func sign(t *testing.T, challenge string, kps ...*keypair.Full) string {
	t.Helper()
	parsed, err := txnbuild.TransactionFromXDR(challenge)
	if err != nil {
		t.Fatal(err)
	}
	tx, _ := parsed.Transaction()
	if tx, err = tx.Sign(passphrase, kps...); err != nil {
		t.Fatal(err)
	}
	out, err := tx.Base64()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// postToken posts the signed challenge as JSON, or as a form if form is set.
func postToken(s *Server, signed string, form bool) (int, map[string]string) {
	var req *http.Request
	if form {
		req = httptest.NewRequest("POST", "/auth", strings.NewReader(url.Values{"transaction": {signed}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		b, _ := json.Marshal(map[string]string{"transaction": signed})
		req = httptest.NewRequest("POST", "/auth", strings.NewReader(string(b)))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.Token(rec, req)
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func wantRejected(t *testing.T, s *Server, signed, why string) {
	t.Helper()
	status, body := postToken(s, signed, false)
	if status != http.StatusBadRequest || body["token"] != "" || body["error"] == "" {
		t.Fatalf("%s: POST /auth = %d %v, want 400", why, status, body)
	}
}

func TestSEP10ValidNewAccount(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom() // not on the network: the master key must sign
	challenge := getChallenge(t, s, client.Address())

	// The challenge is the server's, as a wallet checks it.
	if _, account, _, _, err := txnbuild.ReadChallengeTx(challenge, s.Signer.Address(), passphrase, domain, []string{domain}); err != nil || account != client.Address() {
		t.Fatalf("ReadChallengeTx = %s, %v", account, err)
	}

	for _, form := range []bool{false, true} {
		status, body := postToken(s, sign(t, getChallenge(t, s, client.Address()), client), form)
		if status != http.StatusOK {
			t.Fatalf("form=%v: POST /auth = %d %v", form, status, body)
		}
		c, err := Verify(s.Secret, body["token"], time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if c.Subject != client.Address() || c.Issuer != issuer || c.Expires-c.IssuedAt != int64(TokenTTL/time.Second) {
			t.Errorf("claims = %+v", c)
		}
		req := httptest.NewRequest("GET", "/kyc/customer", nil)
		req.Header.Set("Authorization", "Bearer "+body["token"])
		if account, err := s.Account(req); err != nil || account != client.Address() {
			t.Errorf("Account = %q, %v", account, err)
		}
	}
}

func TestSEP10ReplayRejected(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom()
	signed := sign(t, getChallenge(t, s, client.Address()), client)
	if status, body := postToken(s, signed, false); status != http.StatusOK {
		t.Fatalf("first use = %d %v", status, body)
	}
	wantRejected(t, s, signed, "second use")
}

func TestSEP10WrongSigner(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom()
	wantRejected(t, s, sign(t, getChallenge(t, s, client.Address()), keypair.MustRandom()), "other key")
	wantRejected(t, s, sign(t, getChallenge(t, s, client.Address())), "server signature only")
	wantRejected(t, s, sign(t, getChallenge(t, s, client.Address()), client, keypair.MustRandom()), "extra signature")
}

func TestSEP10ExistingAccountThreshold(t *testing.T) {
	s := newServer()
	client, cosigner := keypair.MustRandom(), keypair.MustRandom()
	// Master key disabled (weight 0); the co-signer meets the medium threshold.
	s.Accounts = fakeAccounts{client.Address(): {
		Thresholds: horizon.AccountThresholds{LowThreshold: 1, MedThreshold: 5, HighThreshold: 10},
		Signers:    []horizon.Signer{{Key: client.Address(), Weight: 0}, {Key: cosigner.Address(), Weight: 5}},
	}}
	wantRejected(t, s, sign(t, getChallenge(t, s, client.Address()), client), "master key with weight 0")
	status, body := postToken(s, sign(t, getChallenge(t, s, client.Address()), cosigner), false)
	if status != http.StatusOK {
		t.Fatalf("co-signer = %d %v", status, body)
	}
	if c, _ := Verify(s.Secret, body["token"], time.Now()); c.Subject != client.Address() {
		t.Errorf("sub = %q", c.Subject)
	}
}

// serverChallenge builds and server-signs a challenge with chosen fields, as an attacker or a
// misconfigured server might.
func serverChallenge(t *testing.T, s *Server, client, homeDomain string, minTime, maxTime int64) string {
	t.Helper()
	tx, err := txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount: &txnbuild.SimpleAccount{AccountID: s.Signer.Address(), Sequence: 0},
		Operations: []txnbuild.Operation{
			&txnbuild.ManageData{SourceAccount: client, Name: homeDomain + " auth", Value: []byte(strings.Repeat("A", 64))},
			&txnbuild.ManageData{SourceAccount: s.Signer.Address(), Name: "web_auth_domain", Value: []byte(domain)},
		},
		BaseFee:       txnbuild.MinBaseFee,
		Preconditions: txnbuild.Preconditions{TimeBounds: txnbuild.NewTimebounds(minTime, maxTime)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tx, err = tx.Sign(passphrase, s.Signer); err != nil {
		t.Fatal(err)
	}
	out, err := tx.Base64()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSEP10Expired(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom()
	now := time.Now().Unix()
	valid := serverChallenge(t, s, client.Address(), domain, now, now+60)
	if status, body := postToken(s, sign(t, valid, client), false); status != http.StatusOK {
		t.Fatalf("control challenge = %d %v", status, body)
	}
	wantRejected(t, s, sign(t, serverChallenge(t, s, client.Address(), domain, now-1200, now-300), client), "expired")
}

func TestSEP10ReuseAfterExpiry(t *testing.T) {
	s := newServer()
	s.ChallengeTTL = 2 * time.Second
	client := keypair.MustRandom()
	signed := sign(t, getChallenge(t, s, client.Address()), client)
	if status, body := postToken(s, signed, false); status != http.StatusOK {
		t.Fatalf("first use = %d %v", status, body)
	}
	time.Sleep(3 * time.Second)
	_, body := postToken(s, signed, false)
	if !strings.Contains(body["error"], "timebounds") {
		t.Errorf("reuse after expiry = %v, want a time bounds error", body)
	}
}

func TestSEP10Tampered(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom()
	var env xdr.TransactionEnvelope
	if err := xdr.SafeUnmarshalBase64(getChallenge(t, s, client.Address()), &env); err != nil {
		t.Fatal(err)
	}
	env.V1.Tx.Cond.TimeBounds.MaxTime += 86400 // a longer-lived challenge than the server signed
	tampered, err := xdr.MarshalBase64(env)
	if err != nil {
		t.Fatal(err)
	}
	wantRejected(t, s, sign(t, tampered, client), "tampered")
}

func TestSEP10WrongHomeDomain(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom()
	now := time.Now().Unix()
	wantRejected(t, s, sign(t, serverChallenge(t, s, client.Address(), "evil.example", now, now+60), client), "home domain")

	tx, err := txnbuild.BuildChallengeTx(s.Signer.Seed(), client.Address(), "evil.example", domain, passphrase, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := tx.Base64()
	wantRejected(t, s, sign(t, other, client), "web auth domain")

	rec := httptest.NewRecorder()
	s.Challenge(rec, httptest.NewRequest("GET", "/auth?account="+client.Address()+"&home_domain=evil.example", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("GET with other home_domain = %d", rec.Code)
	}
}

func TestChallengeRejectsMuxedAndContractAccounts(t *testing.T) {
	s := newServer()
	key := keypair.MustRandom()
	raw, _ := strkey.Decode(strkey.VersionByteAccountID, key.Address())
	muxed, _ := strkey.Encode(strkey.VersionByteMuxedAccount, append(raw, 0, 0, 0, 0, 0, 0, 0, 7))
	contract, _ := strkey.Encode(strkey.VersionByteContract, raw)
	for account, want := range map[string]string{
		muxed: "muxed", contract: "contract", "": "required", "GNOTANACCOUNT": "not a valid", key.Seed(): "must be a Stellar account",
		key.Address() + "&memo=123": "memo",
	} {
		rec := httptest.NewRecorder()
		s.Challenge(rec, httptest.NewRequest("GET", "/auth?account="+account, nil))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("account %.8s...: %d %s", account, rec.Code, rec.Body)
		}
	}
}

func TestJWTRoundTrip(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	c := Claims{Issuer: issuer, Subject: "GABC", IssuedAt: now.Unix(), Expires: now.Add(time.Hour).Unix()}
	got, err := Verify(secret, Sign(secret, c), now)
	if err != nil || got != c {
		t.Errorf("Verify = %+v, %v", got, err)
	}
}

func TestJWTExpired(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	token := Sign(secret, Claims{Issuer: issuer, Subject: "GABC", IssuedAt: now.Add(-2 * time.Hour).Unix(), Expires: now.Add(-time.Hour).Unix()})
	if _, err := Verify(secret, token, now); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired token: %v", err)
	}
	if _, err := Verify(secret, Sign(secret, Claims{Subject: "GABC"}), now); err == nil {
		t.Error("token without exp accepted")
	}
}

func TestJWTWrongSignature(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	c := Claims{Issuer: issuer, Subject: "GABC", IssuedAt: now.Unix(), Expires: now.Add(time.Hour).Unix()}
	if _, err := Verify(secret, Sign([]byte("another secret of 32 characters!"), c), now); err == nil {
		t.Error("token signed with another secret accepted")
	}
	parts := strings.Split(Sign(secret, c), ".")
	c.Subject = "GOTHER"
	forged := Sign(secret, c)
	parts[1] = strings.Split(forged, ".")[1] // payload swapped, signature kept
	if _, err := Verify(secret, strings.Join(parts, "."), now); err == nil {
		t.Error("token with modified payload accepted")
	}
	if _, err := Verify(secret, "a.b", now); err == nil {
		t.Error("malformed token accepted")
	}
}

func TestJWTAlgNone(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	payload, _ := json.Marshal(Claims{Issuer: issuer, Subject: "GABC", IssuedAt: now.Unix(), Expires: now.Add(time.Hour).Unix()})
	p := b64.EncodeToString(payload)
	for _, header := range []string{`{"alg":"none","typ":"JWT"}`, `{"alg":"HS384","typ":"JWT"}`, `{"alg":"RS256"}`, `{}`} {
		h := b64.EncodeToString([]byte(header))
		for _, sig := range []string{"", b64.EncodeToString(mac(secret, h+"."+p))} {
			if _, err := Verify(secret, h+"."+p+"."+sig, now); err == nil {
				t.Errorf("header %s with signature %q accepted", header, sig)
			}
		}
	}
}

func TestAccountRequiresBearerFromThisIssuer(t *testing.T) {
	s := newServer()
	client := keypair.MustRandom()
	now := time.Now()
	for name, header := range map[string]string{
		"missing": "",
		"basic":   "Basic abc",
		"garbage": "Bearer abc",
		"other issuer": "Bearer " + Sign(s.Secret, Claims{Issuer: "https://other.example/auth", Subject: client.Address(),
			IssuedAt: now.Unix(), Expires: now.Add(time.Hour).Unix()}),
		"not an account": "Bearer " + Sign(s.Secret, Claims{Issuer: issuer, Subject: "GABC", IssuedAt: now.Unix(), Expires: now.Add(time.Hour).Unix()}),
	} {
		req := httptest.NewRequest("GET", "/", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		if _, err := s.Account(req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
