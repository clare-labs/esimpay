// Package testnet holds the Stellar testnet constants and the .env.testnet reader shared by
// the server and the developer commands. Testnet only, so none of this is configurable.
package testnet

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/stellar/go-stellar-sdk/network"
)

const (
	HorizonURL = "https://horizon-testnet.stellar.org/"
	// RPCURL is the default Stellar RPC (Soroban) server; SOROBAN_RPC_URL overrides it.
	RPCURL     = "https://soroban-testnet.stellar.org"
	Passphrase = network.TestNetworkPassphrase
	// Circle's testnet issuer: https://developers.circle.com/stablecoins/usdc-contract-addresses
	USDCIssuer = "GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5"
	USDCCode   = "USDC"

	EnvFile = ".env.testnet"
)

// ParseEnv reads KEY=value lines, tolerating comments, quotes and "export ". Empty values are dropped.
func ParseEnv(data []byte) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		if value = strings.Trim(strings.TrimSpace(value), `"'`); value != "" {
			values[strings.TrimSpace(key)] = value
		}
	}
	return values
}

// LoadEnv copies variables from path into the environment unless they are already set there.
// A missing file is not an error.
func LoadEnv(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for key, value := range ParseEnv(data) {
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, value)
		}
	}
	return nil
}
