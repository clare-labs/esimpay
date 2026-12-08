// Package auth implements SEP-10 web authentication for classic Stellar accounts (G...) and
// the HS256 session tokens it issues.
// https://github.com/stellar/stellar-protocol/blob/master/ecosystem/sep-0010.md
package auth

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/strkey"
	"github.com/stellar/go-stellar-sdk/txnbuild"
)

const (
	ChallengeTTL = 15 * time.Minute // what SEP-10 recommends
	TokenTTL     = time.Hour
	maxBody      = 8 << 10
)

// Accounts loads an account's signers and thresholds. *horizonclient.Client satisfies it.
type Accounts interface {
	AccountDetail(horizonclient.AccountRequest) (horizon.Account, error)
}

type Server struct {
	Signer        *keypair.Full
	Passphrase    string
	HomeDomain    string // the "<home domain> auth" key of the challenge
	WebAuthDomain string
	Issuer        string // the iss claim
	Secret        []byte // HS256 key
	Accounts      Accounts
	ChallengeTTL  time.Duration
	Now           func() time.Time

	mu   sync.Mutex
	used map[string]int64 // challenge hash -> its max time; one token per challenge
}

// Challenge serves GET /auth?account=G...
func (s *Server) Challenge(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	account := q.Get("account")
	if msg := classicAccount(account); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if q.Get("memo") != "" {
		writeError(w, http.StatusBadRequest, "memo is not supported: shared accounts cannot sign in")
		return
	}
	if d := q.Get("home_domain"); d != "" && d != s.HomeDomain {
		writeError(w, http.StatusBadRequest, "home_domain must be "+s.HomeDomain)
		return
	}
	// client_domain is ignored, as SEP-10 allows for servers that do not verify it.
	tx, err := txnbuild.BuildChallengeTx(s.Signer.Seed(), account, s.WebAuthDomain, s.HomeDomain, s.Passphrase, s.ChallengeTTL, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	xdr, err := tx.Base64()
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"transaction": xdr, "network_passphrase": s.Passphrase})
}

// Token serves POST /auth with the signed challenge as JSON or a form, and returns a JWT.
func (s *Server) Token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var challenge string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var req struct {
			Transaction string `json:"transaction"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, `request body must be JSON like {"transaction": "<signed XDR>"}`)
			return
		}
		challenge = req.Transaction
	} else {
		if err := r.ParseForm(); err != nil {
			writeError(w, http.StatusBadRequest, "request body must be a form with transaction=<signed XDR>")
			return
		}
		challenge = r.PostForm.Get("transaction")
	}
	if challenge == "" {
		writeError(w, http.StatusBadRequest, "transaction is required")
		return
	}
	account, status, err := s.verify(challenge)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	now := s.Now()
	token := Sign(s.Secret, Claims{Issuer: s.Issuer, Subject: account, IssuedAt: now.Unix(), Expires: now.Add(TokenTTL).Unix()})
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// verify checks a signed challenge as SEP-10 requires and returns the client account.
func (s *Server) verify(challenge string) (account string, status int, err error) {
	homeDomains := []string{s.HomeDomain}
	server := s.Signer.Address()
	// Checks the server signature, sequence 0, time bounds, home domain, web auth domain and
	// that every further operation is the server's.
	tx, account, _, memo, err := txnbuild.ReadChallengeTx(challenge, server, s.Passphrase, s.WebAuthDomain, homeDomains)
	if err != nil {
		return "", http.StatusBadRequest, err
	}
	if msg := classicAccount(account); msg != "" {
		return "", http.StatusBadRequest, errors.New(msg)
	}
	if memo != nil {
		return "", http.StatusBadRequest, errors.New("challenges with a memo are not supported")
	}

	detail, err := s.Accounts.AccountDetail(horizonclient.AccountRequest{AccountID: account})
	switch {
	case horizonclient.IsNotFoundError(err):
		// Not on the network: exactly one client signature, by the master key.
		_, err = txnbuild.VerifyChallengeTxSigners(challenge, server, s.Passphrase, s.WebAuthDomain, homeDomains, account)
	case err != nil:
		log.Printf("auth: load account %s: %v", account, err)
		return "", http.StatusServiceUnavailable, errors.New("could not load the account's signers from Horizon; try again")
	default:
		_, err = txnbuild.VerifyChallengeTxThreshold(challenge, server, s.Passphrase, s.WebAuthDomain, homeDomains,
			txnbuild.Threshold(detail.Thresholds.MedThreshold), detail.SignerSummary())
	}
	if err != nil {
		return "", http.StatusBadRequest, err
	}

	hash, err := tx.HashHex(s.Passphrase)
	if err != nil {
		return "", http.StatusInternalServerError, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now().Unix()
	for h, max := range s.used {
		if max < now {
			delete(s.used, h) // past its time bounds, ReadChallengeTx rejects it anyway
		}
	}
	if _, ok := s.used[hash]; ok {
		return "", http.StatusBadRequest, errors.New("challenge already used; request a new one")
	}
	if s.used == nil {
		s.used = map[string]int64{}
	}
	s.used[hash] = tx.Timebounds().MaxTime
	return account, 0, nil
}

// classicAccount returns why account is not a classic G... account, or "".
func classicAccount(account string) string {
	switch v, err := strkey.Version(account); {
	case account == "":
		return "account is required"
	case err != nil:
		return "account is not a valid Stellar address"
	case v == strkey.VersionByteMuxedAccount:
		return "muxed accounts (M...) are not supported; sign in with the G... account"
	case v == strkey.VersionByteContract:
		return "contract accounts (C...) are not supported; they need SEP-45, sign in with a G... account"
	case v != strkey.VersionByteAccountID:
		return "account must be a Stellar account (G...)"
	}
	return ""
}

// Account returns the account of the request's "Authorization: Bearer <JWT>", or an error
// to answer with 401.
func (s *Server) Account(r *http.Request) (string, error) {
	h := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || token == "" {
		return "", errors.New("missing Authorization: Bearer <SEP-10 token>")
	}
	c, err := Verify(s.Secret, token, s.Now())
	if err != nil {
		return "", err
	}
	if c.Issuer != s.Issuer {
		return "", errors.New("token was issued by another server")
	}
	if classicAccount(c.Subject) != "" {
		return "", errors.New("token subject is not a Stellar account")
	}
	return c.Subject, nil
}

// Unauthorized writes the 401 answer for an Account error.
func Unauthorized(w http.ResponseWriter, err error) {
	w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	writeError(w, http.StatusUnauthorized, err.Error())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func internalError(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}
