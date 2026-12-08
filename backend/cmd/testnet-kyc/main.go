// Command testnet-kyc plays a wallet against the running API using only the standards: it
// reads stellar.toml (SEP-1), signs in as USER (SEP-10) and submits a fixed test identity
// (SEP-12). Each run starts by deleting USER's earlier test identity, so the output is the same.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/txnbuild"

	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

// identity is a made-up test person; never put real data here.
var identity = map[string]string{
	"first_name": "Test", "last_name": "Traveller", "email_address": "test.traveller@example.com",
	"birth_date": "1990-04-23", "address_country_code": "VNM", "id_type": "passport", "id_number": "TEST-0001",
}

var client = &http.Client{Timeout: 30 * time.Second}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "testnet-kyc:", err)
		os.Exit(1)
	}
}

func run() error {
	partial := flag.Bool("partial", false, "send only first_name, last_name and email_address")
	del := flag.Bool("delete", false, "only delete USER's stored identity")
	printToken := flag.Bool("print-token", false, "print the SEP-10 token")
	flag.Parse()

	if err := testnet.LoadEnv(testnet.EnvFile); err != nil {
		return err
	}
	user, err := keypair.ParseFull(os.Getenv("USER_SECRET"))
	if err != nil {
		return errors.New("USER_SECRET is not a valid secret key: run `make testnet-setup`")
	}
	base := os.Getenv("PUBLIC_URL")
	if base == "" {
		base = "http://localhost:8080"
	}
	base = strings.TrimSuffix(base, "/")

	// SEP-1
	toml, err := fetch("GET", base+"/.well-known/stellar.toml", "", nil, http.StatusOK)
	if err != nil {
		return err
	}
	info := parseTOML(string(toml))
	if info["NETWORK_PASSPHRASE"] != testnet.Passphrase {
		return fmt.Errorf("stellar.toml NETWORK_PASSPHRASE is %q, want testnet", info["NETWORK_PASSPHRASE"])
	}
	authURL, kycURL := info["WEB_AUTH_ENDPOINT"], info["KYC_SERVER"]
	fmt.Printf("stellar.toml: SIGNING_KEY %s\n  WEB_AUTH_ENDPOINT %s\n  KYC_SERVER %s\n", info["SIGNING_KEY"], authURL, kycURL)

	// SEP-10
	token, err := signIn(user, base, authURL, info["SIGNING_KEY"])
	if err != nil {
		return fmt.Errorf("SEP-10: %w", err)
	}
	fmt.Printf("signed in as USER %s\n", user.Address())
	if *printToken {
		fmt.Println("token:", token)
	}

	// SEP-12
	customerURL := kycURL + "/customer"
	switch _, err := fetch("DELETE", customerURL+"/"+user.Address(), token, nil, http.StatusOK); {
	case err == nil:
		fmt.Println("deleted USER's stored identity")
	case !strings.Contains(err.Error(), "404"):
		return err
	}
	if err := printStatus(customerURL, token); err != nil || *del {
		return err
	}
	fields := identity
	if *partial {
		fields = map[string]string{}
		for _, k := range []string{"first_name", "last_name", "email_address"} {
			fields[k] = identity[k]
		}
	}
	body, _ := json.Marshal(fields)
	if _, err := fetch("PUT", customerURL, token, body, http.StatusAccepted); err != nil {
		return err
	}
	fmt.Printf("PUT %d test fields\n", len(fields))
	return printStatus(customerURL, token)
}

func signIn(user *keypair.Full, base, authURL, signingKey string) (string, error) {
	home, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	endpoint, err := url.Parse(authURL)
	if err != nil {
		return "", err
	}
	data, err := fetch("GET", authURL+"?account="+user.Address(), "", nil, http.StatusOK)
	if err != nil {
		return "", err
	}
	var challenge struct {
		Transaction string `json:"transaction"`
	}
	if err := json.Unmarshal(data, &challenge); err != nil {
		return "", err
	}
	// Checks the server's signature with the toml's SIGNING_KEY, the domains and the time bounds.
	tx, account, _, _, err := txnbuild.ReadChallengeTx(challenge.Transaction, signingKey, testnet.Passphrase, endpoint.Host, []string{home.Host})
	if err != nil {
		return "", err
	}
	if account != user.Address() {
		return "", fmt.Errorf("challenge is for %s", account)
	}
	if tx, err = tx.Sign(testnet.Passphrase, user); err != nil {
		return "", err
	}
	signed, err := tx.Base64()
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]string{"transaction": signed})
	if data, err = fetch("POST", authURL, "", body, http.StatusOK); err != nil {
		return "", err
	}
	var resp struct {
		Token string `json:"token"`
	}
	return resp.Token, json.Unmarshal(data, &resp)
}

func printStatus(customerURL, token string) error {
	data, err := fetch("GET", customerURL, token, nil, http.StatusOK)
	if err != nil {
		return err
	}
	var c struct {
		Status         string                     `json:"status"`
		Fields         map[string]json.RawMessage `json:"fields"`
		ProvidedFields map[string]json.RawMessage `json:"provided_fields"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return err
	}
	fmt.Printf("status %s\n", c.Status)
	if len(c.Fields) > 0 {
		fmt.Printf("  needs %d fields: %s\n", len(c.Fields), sortedKeys(c.Fields))
	}
	if len(c.ProvidedFields) > 0 {
		fmt.Printf("  provided %d fields: %s\n", len(c.ProvidedFields), sortedKeys(c.ProvidedFields))
	}
	return nil
}

func sortedKeys(m map[string]json.RawMessage) string {
	var k []string
	for name := range m {
		k = append(k, name)
	}
	slices.Sort(k)
	return strings.Join(k, ", ")
}

// fetch sends a request and returns the body, or an error naming the status.
func fetch(method, u, token string, body []byte, want int) ([]byte, error) {
	req, err := http.NewRequest(method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err == nil && resp.StatusCode != want {
		err = fmt.Errorf("%s %s: %s %s", method, u, resp.Status, bytes.TrimSpace(data))
	}
	return data, err
}

// parseTOML reads the top-level KEY="value" lines of a stellar.toml.
// shortcut: no tables or arrays; enough for the keys read here. Use a TOML parser if more are needed.
func parseTOML(s string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return m
}
