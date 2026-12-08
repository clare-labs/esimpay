// Command testnet-setup prepares the Stellar testnet accounts used in development.
// It is safe to run again: keys are reused and only missing steps are done.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/stellar/go-stellar-sdk/amount"
	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/network"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/txnbuild"
)

// Testnet only, so none of these are configurable.
const (
	horizonURL = "https://horizon-testnet.stellar.org/"
	passphrase = network.TestNetworkPassphrase
	// Circle's testnet issuer: https://developers.circle.com/stablecoins/usdc-contract-addresses
	usdcIssuer = "GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5"
	usdcCode   = "USDC"

	envFile    = ".env.testnet"
	userTarget = 100 * amount.One // stroops
)

var (
	names  = []string{"MERCHANT", "USER"}
	usdc   = txnbuild.CreditAsset{Code: usdcCode, Issuer: usdcIssuer}
	client = &horizonclient.Client{HorizonURL: horizonURL, HTTP: &http.Client{Timeout: time.Minute}}
)

func main() {
	if err := run(); err != nil {
		var herr *horizonclient.Error
		if errors.As(err, &herr) {
			if codes, e := herr.ResultCodes(); e == nil {
				err = fmt.Errorf("%w (result codes: %+v)", err, *codes)
			}
		}
		fmt.Fprintln(os.Stderr, "testnet-setup:", err)
		os.Exit(1)
	}
}

func run() error {
	keys, err := loadKeys(envFile)
	if err != nil {
		return err
	}
	accounts := make([]horizon.Account, len(keys))
	for i, kp := range keys {
		if accounts[i], err = prepare(names[i], kp); err != nil {
			return fmt.Errorf("%s: %w", names[i], err)
		}
	}
	printSummary(os.Stdout, keys, accounts)
	return nil
}

// loadKeys returns one keypair per name, in order. Missing keys are generated and
// appended to path; existing lines are never rewritten.
func loadKeys(path string) ([]*keypair.Full, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		if value = strings.Trim(strings.TrimSpace(value), `"'`); value != "" {
			values[strings.TrimSpace(key)] = value
		}
	}

	var keys []*keypair.Full
	var added strings.Builder
	for _, name := range names {
		variable := name + "_SECRET"
		var kp *keypair.Full
		if secret, ok := values[variable]; ok {
			// The parse error is dropped so that no part of the secret reaches the terminal.
			if kp, err = keypair.ParseFull(secret); err != nil {
				return nil, fmt.Errorf("%s in %s is not a valid secret key; fix or remove that line", variable, path)
			}
		} else {
			if kp, err = keypair.Random(); err != nil {
				return nil, err
			}
			fmt.Fprintf(&added, "%s=%s\n", variable, kp.Seed())
		}
		keys = append(keys, kp)
	}
	if added.Len() == 0 {
		return keys, nil
	}

	text := added.String()
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		text = "\n" + text
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	// A copy of .env.example is usually world-readable.
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.WriteString(text)
	}
	return keys, errors.Join(err, f.Close())
}

// prepare funds the account, adds the USDC trustline and tops USER up, as needed.
func prepare(name string, kp *keypair.Full) (horizon.Account, error) {
	request := horizonclient.AccountRequest{AccountID: kp.Address()}
	account, err := client.AccountDetail(request)
	if horizonclient.IsNotFoundError(err) {
		if _, err = client.Fund(kp.Address()); err != nil {
			return account, fmt.Errorf("friendbot: %w", err)
		}
		account, err = client.AccountDetail(request)
	}
	if err != nil {
		return account, err
	}

	balance, trusted := usdcBalance(account)
	if !trusted {
		line, err := usdc.ToChangeTrustAsset()
		if err != nil {
			return account, err
		}
		if err := submit(kp, &account, &txnbuild.ChangeTrust{Line: line}); err != nil {
			return account, fmt.Errorf("add trustline: %w", err)
		}
	}

	if name == "USER" {
		have, err := amount.ParseInt64(balance)
		if err != nil {
			return account, err
		}
		if have < userTarget {
			if err := buyUSDC(kp, &account, userTarget-have); err != nil {
				return account, fmt.Errorf("buy USDC: %w", err)
			}
		}
	}
	return client.AccountDetail(request)
}

func usdcBalance(account horizon.Account) (balance string, trusted bool) {
	for _, b := range account.Balances {
		if b.Code == usdcCode && b.Issuer == usdcIssuer {
			return b.Balance, true
		}
	}
	return "0", false
}

// buyUSDC swaps the account's own XLM for USDC on the testnet DEX.
func buyUSDC(kp *keypair.Full, account *horizon.Account, stroops int64) error {
	want := amount.StringFromInt64(stroops)
	page, err := client.StrictReceivePaths(horizonclient.PathsRequest{
		DestinationAssetType:   horizonclient.AssetType4,
		DestinationAssetCode:   usdcCode,
		DestinationAssetIssuer: usdcIssuer,
		DestinationAmount:      want,
		SourceAssets:           "native",
	})
	if err != nil {
		return err
	}

	var cost int64
	var path []txnbuild.Asset
	for _, record := range page.Embedded.Records {
		c, err := amount.ParseInt64(record.SourceAmount)
		if err != nil {
			return err
		}
		if cost != 0 && c >= cost {
			continue
		}
		cost, path = c, nil
		for _, a := range record.Path {
			if a.Type == "native" {
				path = append(path, txnbuild.NativeAsset{})
			} else {
				path = append(path, txnbuild.CreditAsset{Code: a.Code, Issuer: a.Issuer})
			}
		}
	}
	if cost == 0 {
		return fmt.Errorf("no testnet DEX liquidity for %s USDC; send it to %s from https://faucet.circle.com and run again", want, kp.Address())
	}

	return submit(kp, account, &txnbuild.PathPaymentStrictReceive{
		SendAsset:   txnbuild.NativeAsset{},
		SendMax:     amount.StringFromInt64(cost + cost/10), // 10% slippage
		Destination: kp.Address(),
		DestAsset:   usdc,
		DestAmount:  want,
		Path:        path,
	})
}

func submit(kp *keypair.Full, account *horizon.Account, op txnbuild.Operation) error {
	tx, err := txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount:        account,
		IncrementSequenceNum: true,
		Operations:           []txnbuild.Operation{op},
		BaseFee:              10 * txnbuild.MinBaseFee, // headroom for a busy testnet
		Preconditions:        txnbuild.Preconditions{TimeBounds: txnbuild.NewTimeout(120)},
	})
	if err != nil {
		return err
	}
	if tx, err = tx.Sign(passphrase, kp); err != nil {
		return err
	}
	_, err = client.SubmitTransaction(tx)
	return err
}

// printSummary writes public information only.
func printSummary(w io.Writer, keys []*keypair.Full, accounts []horizon.Account) {
	fmt.Fprintf(w, "Stellar TESTNET, USDC issuer %s (Circle)\n", usdcIssuer)
	for i, kp := range keys {
		xlm, _ := accounts[i].GetNativeBalance()
		balance, trusted := usdcBalance(accounts[i])
		if !trusted {
			balance = "no trustline"
		}
		fmt.Fprintf(w, "\n%s\n  public key: %s\n  XLM:        %s\n  USDC:       %s\n  explorer:   https://stellar.expert/explorer/testnet/account/%s\n",
			names[i], kp.Address(), xlm, balance, kp.Address())
	}
}
