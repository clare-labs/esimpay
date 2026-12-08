package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/stellar/go-stellar-sdk/amount"
	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"

	"github.com/clare-labs/esimpay/backend/internal/auth"
	"github.com/clare-labs/esimpay/backend/internal/balance"
	"github.com/clare-labs/esimpay/backend/internal/fulfil"
	"github.com/clare-labs/esimpay/backend/internal/kyc"
	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/supplier"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
	"github.com/clare-labs/esimpay/backend/internal/watcher"
)

func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == "unmatched" {
		err = printUnmatched()
	} else {
		err = run()
	}
	if err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := testnet.LoadEnv(testnet.EnvFile); err != nil {
		return err
	}
	// The parse error is dropped so that no part of the secret reaches the log.
	secret := os.Getenv("MERCHANT_SECRET")
	if secret == "" {
		return errors.New("MERCHANT_SECRET is not set: run `make testnet-setup` to create backend/" + testnet.EnvFile + ", or export it")
	}
	merchant, err := keypair.ParseFull(secret)
	if err != nil {
		return errors.New("MERCHANT_SECRET is not a valid Stellar secret key")
	}
	markup, err := intEnv("MARKUP_PERCENT", 15)
	if err != nil {
		return err
	}
	ttl, err := intEnv("ORDER_TTL_MINUTES", 15)
	if err != nil {
		return err
	}
	if ttl == 0 {
		return errors.New("ORDER_TTL_MINUTES must be at least 1")
	}
	minRefund, err := usdcEnv("MIN_REFUND_USDC", "0.10")
	if err != nil {
		return err
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	signer, err := keypair.ParseFull(os.Getenv("SIGNING_SECRET"))
	if err != nil {
		return errors.New("SIGNING_SECRET is not a valid Stellar secret key: run `make testnet-setup` to add it to backend/" + testnet.EnvFile)
	}
	jwtSecret := os.Getenv("JWT_SECRET")
	if len(jwtSecret) < 32 {
		return errors.New("JWT_SECRET must be at least 32 characters: run `make testnet-setup` to add it to backend/" + testnet.EnvFile)
	}
	publicURL, err := parsePublicURL(os.Getenv("PUBLIC_URL"))
	if err != nil {
		return err
	}
	usageEvery, err := intEnv("USAGE_SIM_INTERVAL_SECONDS", 20)
	if err != nil {
		return err
	}
	usageMB, err := intEnv("USAGE_SIM_MB", 25)
	if err != nil {
		return err
	}
	if usageEvery == 0 || usageMB == 0 {
		return errors.New("USAGE_SIM_INTERVAL_SECONDS and USAGE_SIM_MB must be at least 1")
	}
	paygValidity, err := intEnv("PAYG_VALIDITY_SECONDS", 0)
	if err != nil {
		return err
	}
	rpcURL := os.Getenv("SOROBAN_RPC_URL")
	if rpcURL == "" {
		rpcURL = testnet.RPCURL
	}
	contract, paygCfg := loadPayg(rpcURL, merchant.Address())
	if paygCfg != nil {
		paygCfg.validity = time.Duration(paygValidity) * time.Second
	}

	store, err := openStore()
	if err != nil {
		return err
	}
	defer store.Close()
	kycStore, err := kyc.NewStore(store.DB())
	if err != nil {
		return err
	}

	sup := supplier.New()
	a := &api{
		supplier: sup,
		store:    store,
		markup:   markup,
		ttl:      time.Duration(ttl) * time.Minute,
		merchant: merchant.Address(),
		now:      time.Now,
		kyc:      kycStore,
		auth: &auth.Server{
			Signer:        signer,
			Passphrase:    testnet.Passphrase,
			HomeDomain:    publicURL.Host,
			WebAuthDomain: publicURL.Host,
			Issuer:        publicURL.String() + "/auth",
			Secret:        []byte(jwtSecret),
			Accounts:      &horizonclient.Client{HorizonURL: testnet.HorizonURL, HTTP: &http.Client{Timeout: 10 * time.Second}},
			ChallengeTTL:  auth.ChallengeTTL,
			Now:           time.Now,
		},
		toml: stellarTOML(publicURL.String(), signer.Address()),
		payg: paygCfg,
	}
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           a.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	w := &watcher.Watcher{
		Client:    &horizonclient.Client{HorizonURL: testnet.HorizonURL, HTTP: &http.Client{Timeout: 15 * time.Second}},
		Store:     store,
		Merchant:  merchant.Address(),
		MinRefund: minRefund,
		Poll:      5 * time.Second,
	}
	watched := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(watched)
	}()
	f := &fulfil.Worker{
		Store:    store,
		Supplier: sup,
		Horizon:  &horizonclient.Client{HorizonURL: testnet.HorizonURL, HTTP: &http.Client{Timeout: time.Minute}},
		Merchant: merchant,
		Poll:     3 * time.Second,
		Backoff:  time.Second,

		UsageEvery: time.Duration(usageEvery) * time.Second,
		UsageMB:    usageMB,
	}
	if paygCfg != nil {
		f.Balance, f.Contract = contract, contract.Contract
	}
	fulfilled := make(chan struct{})
	go func() {
		f.Run(ctx)
		close(fulfilled)
	}()

	done := make(chan error, 1)
	go func() {
		<-ctx.Done()
		stop() // a second signal kills immediately
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		done <- srv.Shutdown(shutdownCtx)
	}()

	log.Printf("merchant account %s, markup %d%%, order TTL %d min, minimum refund %s USDC",
		merchant.Address(), markup, ttl, orders.FormatAmount(minRefund))
	if plans := os.Getenv("FAKE_SUPPLIER_FAIL_PLANS"); plans != "" {
		log.Printf("fake supplier fails orders for plans %s", plans)
	}
	log.Printf("SEP-10 signing key %s, public URL %s", signer.Address(), publicURL)
	log.Printf("listening on %s", srv.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	if err := <-done; err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	<-watched // let in-flight confirmations and fulfilments commit before the store closes
	<-fulfilled
	return nil
}

// deploymentFile is where contracts/scripts/deploy-testnet.sh writes the balance contract, relative to backend/.
var deploymentFile = filepath.Join("..", "contracts", "deployments", "testnet.json")

// loadPayg finds the balance contract (BALANCE_CONTRACT_ID, else deploymentFile) and checks that
// the RPC server is on testnet and reachable and that the contract's operator is the merchant
// account. Otherwise it logs one line saying why and returns a nil *payg, which hides
// pay-as-you-go plans; everything else works as before.
func loadPayg(rpcURL, merchant string) (*balance.Client, *payg) {
	contract, from := os.Getenv("BALANCE_CONTRACT_ID"), "BALANCE_CONTRACT_ID"
	if contract == "" {
		from = deploymentFile
		var d struct {
			Network    string `json:"network"`
			ContractID string `json:"contract_id"`
		}
		data, err := os.ReadFile(deploymentFile)
		if err == nil {
			err = json.Unmarshal(data, &d)
		}
		if err == nil && d.Network != "testnet" {
			err = fmt.Errorf("network is %q, not testnet", d.Network)
		}
		if err != nil {
			log.Printf("pay-as-you-go plans hidden: BALANCE_CONTRACT_ID is not set and %s is unusable: %v", deploymentFile, err)
			return nil, nil
		}
		contract = d.ContractID
	}
	c := &balance.Client{URL: rpcURL, HTTP: &http.Client{Timeout: 20 * time.Second}, Contract: contract, Source: merchant}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	passphrase, err := c.Passphrase(ctx)
	var operator, token string
	if err == nil && passphrase != testnet.Passphrase {
		err = fmt.Errorf("RPC %s is not on Stellar testnet", rpcURL)
	}
	if err == nil {
		operator, token, err = c.Instance(ctx)
	}
	if err == nil && operator != merchant {
		err = fmt.Errorf("its operator is %s, not the merchant account %s; deploy your own with contracts/scripts/deploy-testnet.sh", operator, merchant)
	}
	if err != nil {
		log.Printf("pay-as-you-go plans hidden: balance contract %q (from %s): %v", contract, from, err)
		return nil, nil
	}
	log.Printf("pay-as-you-go plans on balance contract %s (from %s), token %s, RPC %s", contract, from, token, rpcURL)
	return c, &payg{contract: contract, token: token}
}

// parsePublicURL reads PUBLIC_URL, the base URL wallets reach this server at. Its host is the
// SEP-10 home domain and web auth domain.
func parsePublicURL(s string) (*url.URL, error) {
	if s == "" {
		s = "http://localhost:8080"
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.Fragment != "" || u.User != nil || len(u.Host)+len(" auth") > 64 {
		return nil, fmt.Errorf("PUBLIC_URL must be a base URL like https://pay.example.com, got %q", s)
	}
	u.Path = ""
	return u, nil
}

// stellarTOML is the SEP-1 file. SEP-1 asks for https URLs; plain http is for localhost only.
func stellarTOML(base, signingKey string) string {
	return fmt.Sprintf("NETWORK_PASSPHRASE=%q\nSIGNING_KEY=%q\nWEB_AUTH_ENDPOINT=%q\nKYC_SERVER=%q\n",
		testnet.Passphrase, signingKey, base+"/auth", base+"/kyc")
}

func openStore() (*orders.Store, error) {
	path := os.Getenv("DATABASE_PATH")
	if path == "" {
		path = filepath.Join("data", "esimpay.db") // backend/data when run from backend/
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return orders.Open(path)
}

// printUnmatched lists payments that confirmed no order and their refunds.
func printUnmatched() error {
	store, err := openStore()
	if err != nil {
		return err
	}
	defer store.Close()
	list, err := store.Unmatched(context.Background())
	if err != nil {
		return err
	}
	for _, u := range list {
		fmt.Printf("%s\ttx=%s\tfrom=%s\tasset=%s\tamount=%s\tmemo=%q\treason=%s\trefund=%s\trefund_tx=%s\trefund_reason=%q\n",
			u.OperationID, u.TxHash, u.From, u.Asset, u.Amount, u.Memo, u.Reason, u.RefundState, u.RefundTx, u.RefundReason)
	}
	fmt.Fprintf(os.Stderr, "%d unmatched payments\n", len(list))
	return nil
}

func intEnv(name string, def int64) (int64, error) {
	s := os.Getenv(name)
	if s == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || n > 1_000_000 {
		return 0, fmt.Errorf("%s must be a whole number from 0 to 1000000, got %q", name, s)
	}
	return n, nil
}

// usdcEnv reads a positive USDC amount with up to 7 decimals and returns it in stroops.
func usdcEnv(name, def string) (int64, error) {
	s := os.Getenv(name)
	if s == "" {
		s = def
	}
	n, err := amount.ParseInt64(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive USDC amount like 0.10, got %q", name, s)
	}
	return n, nil
}
