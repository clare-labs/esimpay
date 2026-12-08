// Command testnet-pay pays an order of the local API from the USER testnet account.
// Flags override what is paid, for negative tests.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/txnbuild"

	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

func main() {
	if err := run(); err != nil {
		var herr *horizonclient.Error
		if errors.As(err, &herr) {
			if codes, e := herr.ResultCodes(); e == nil {
				err = fmt.Errorf("%w (result codes: %+v)", err, *codes)
			}
		}
		fmt.Fprintln(os.Stderr, "testnet-pay:", err)
		os.Exit(1)
	}
}

func run() error {
	orderID := flag.String("order", "", "order id (required)")
	api := flag.String("api", "http://localhost:8080", "eSIM Pay API")
	amount := flag.String("amount", "", "amount to send instead of the order amount, e.g. 5.17")
	asset := flag.String("asset", "USDC", "USDC or XLM")
	memo := flag.String("memo", "", "text memo to send instead of the order memo")
	flag.Parse()
	if *orderID == "" {
		return errors.New("-order is required (make testnet-pay ORDER=<id>)")
	}

	resp, err := http.Get(*api + "/orders/" + url.PathEscape(*orderID))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET order: %s", resp.Status)
	}
	var order struct {
		AmountUSDC string `json:"amount_usdc"`
		PayTo      string `json:"pay_to"`
		Memo       string `json:"memo"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&order); err != nil {
		return err
	}
	if *amount == "" {
		*amount = order.AmountUSDC
	}
	if *memo == "" {
		*memo = order.Memo
	}
	var payAsset txnbuild.Asset = txnbuild.CreditAsset{Code: testnet.USDCCode, Issuer: testnet.USDCIssuer}
	switch *asset {
	case "USDC":
	case "XLM":
		payAsset = txnbuild.NativeAsset{}
	default:
		return fmt.Errorf("-asset must be USDC or XLM")
	}

	if err := testnet.LoadEnv(testnet.EnvFile); err != nil {
		return err
	}
	user, err := keypair.ParseFull(os.Getenv("USER_SECRET"))
	if err != nil {
		return errors.New("USER_SECRET missing or invalid; run make testnet-setup")
	}
	client := &horizonclient.Client{HorizonURL: testnet.HorizonURL, HTTP: &http.Client{Timeout: time.Minute}}
	account, err := client.AccountDetail(horizonclient.AccountRequest{AccountID: user.Address()})
	if err != nil {
		return err
	}
	tx, err := txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount:        &account,
		IncrementSequenceNum: true,
		Operations:           []txnbuild.Operation{&txnbuild.Payment{Destination: order.PayTo, Amount: *amount, Asset: payAsset}},
		BaseFee:              10 * txnbuild.MinBaseFee,
		Memo:                 txnbuild.MemoText(*memo),
		Preconditions:        txnbuild.Preconditions{TimeBounds: txnbuild.NewTimeout(120)},
	})
	if err != nil {
		return err
	}
	if tx, err = tx.Sign(testnet.Passphrase, user); err != nil {
		return err
	}
	res, err := client.SubmitTransaction(tx)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "paid %s %s to %s with memo %q\n", *amount, *asset, order.PayTo, *memo)
	fmt.Println(res.Hash)
	return nil
}
