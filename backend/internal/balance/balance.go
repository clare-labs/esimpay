// Package balance calls the pay-as-you-go balance contract (contracts/balance) through Stellar RPC.
// Reads are simulations; calls the merchant signs are simulated here and returned ready to sign.
package balance

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"time"

	protocol "github.com/stellar/go-stellar-sdk/protocols/rpc"
	"github.com/stellar/go-stellar-sdk/strkey"
	"github.com/stellar/go-stellar-sdk/txnbuild"
	"github.com/stellar/go-stellar-sdk/xdr"
)

// Plan is the contract's stored Plan. Amounts are USDC stroops.
type Plan struct {
	User         string
	Deposit      int64
	Charged      int64
	PricePerMB   int64
	LastReportID uint64
	ExpiresAt    uint64 // unix seconds
	Closed       bool
}

// Error is a contract error code from contracts/balance/src/lib.rs.
type Error int

const (
	PlanClosed     Error = 6
	StaleReport    Error = 7
	ExceedsDeposit Error = 10
	PlanExpired    Error = 11
	PlanNotFound   Error = 5
)

func (e Error) Error() string { return fmt.Sprintf("balance contract error #%d", int(e)) }

// Key is a plan id: 32 bytes, hex in the API.
type Key [32]byte

func ParseKey(s string) (Key, error) {
	var k Key
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(k) {
		return k, fmt.Errorf("plan key %q is not 32 bytes of hex", s)
	}
	copy(k[:], b)
	return k, nil
}

func (k Key) ScVal() xdr.ScVal {
	b := xdr.ScBytes(k[:])
	return xdr.ScVal{Type: xdr.ScValTypeScvBytes, Bytes: &b}
}

func U64(n uint64) xdr.ScVal {
	v := xdr.Uint64(n)
	return xdr.ScVal{Type: xdr.ScValTypeScvU64, U64: &v}
}

func I128(n int64) xdr.ScVal {
	hi := xdr.Int64(0)
	if n < 0 {
		hi = -1
	}
	return xdr.ScVal{Type: xdr.ScValTypeScvI128, I128: &xdr.Int128Parts{Hi: hi, Lo: xdr.Uint64(n)}}
}

// Address is a G... account as a contract argument.
func Address(account string) (xdr.ScVal, error) {
	id, err := xdr.AddressToAccountId(account)
	if err != nil {
		return xdr.ScVal{}, err
	}
	a := xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeAccount, AccountId: &id}
	return xdr.ScVal{Type: xdr.ScValTypeScvAddress, Address: &a}, nil
}

func symbol(s string) xdr.ScVal {
	sym := xdr.ScSymbol(s)
	return xdr.ScVal{Type: xdr.ScValTypeScvSymbol, Sym: &sym}
}

// Client talks to one deployed balance contract.
type Client struct {
	URL      string // Stellar RPC, testnet
	HTTP     *http.Client
	Contract string // C...
	// Source is any existing account, the source of read-only simulations. Nothing is signed for it.
	Source string
}

func (c *Client) call(ctx context.Context, method string, params, result any) error {
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(r)
	if err != nil {
		return fmt.Errorf("rpc %s: %w", method, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("rpc %s: %w", method, err)
	}
	var out struct {
		Result json.RawMessage
		Error  *struct {
			Code    int
			Message string
		}
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("rpc %s: HTTP %d: %w", method, res.StatusCode, err)
	}
	if out.Error != nil {
		return fmt.Errorf("rpc %s: %s (%d)", method, out.Error.Message, out.Error.Code)
	}
	return json.Unmarshal(out.Result, result)
}

func (c *Client) contractAddress() (xdr.ScAddress, error) {
	raw, err := strkey.Decode(strkey.VersionByteContract, c.Contract)
	if err != nil {
		return xdr.ScAddress{}, fmt.Errorf("contract id %q: %w", c.Contract, err)
	}
	var id xdr.ContractId
	copy(id[:], raw)
	return xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: &id}, nil
}

var contractError = regexp.MustCompile(`Error\(Contract, #(\d+)\)`)

// simulate runs fn(args) on the contract with source as the transaction source.
func (c *Client) simulate(ctx context.Context, source string, fn string, args []xdr.ScVal) (*txnbuild.InvokeHostFunction, protocol.SimulateTransactionResponse, error) {
	var sim protocol.SimulateTransactionResponse
	addr, err := c.contractAddress()
	if err != nil {
		return nil, sim, err
	}
	op := &txnbuild.InvokeHostFunction{HostFunction: xdr.HostFunction{
		Type:           xdr.HostFunctionTypeHostFunctionTypeInvokeContract,
		InvokeContract: &xdr.InvokeContractArgs{ContractAddress: addr, FunctionName: xdr.ScSymbol(fn), Args: args},
	}}
	// Simulation checks neither the sequence number nor signatures.
	tx, err := txnbuild.NewTransaction(txnbuild.TransactionParams{
		SourceAccount: &txnbuild.SimpleAccount{AccountID: source}, IncrementSequenceNum: true,
		Operations: []txnbuild.Operation{op}, BaseFee: txnbuild.MinBaseFee,
		Preconditions: txnbuild.Preconditions{TimeBounds: txnbuild.NewInfiniteTimeout()},
	})
	if err != nil {
		return nil, sim, err
	}
	envelope, err := tx.Base64()
	if err != nil {
		return nil, sim, err
	}
	if err := c.call(ctx, "simulateTransaction", protocol.SimulateTransactionRequest{Transaction: envelope}, &sim); err != nil {
		return nil, sim, err
	}
	if sim.Error != "" {
		if m := contractError.FindStringSubmatch(sim.Error); m != nil {
			n, _ := strconv.Atoi(m[1])
			return nil, sim, Error(n)
		}
		return nil, sim, fmt.Errorf("simulate %s: %.300s", fn, sim.Error)
	}
	if len(sim.Results) != 1 {
		return nil, sim, fmt.Errorf("simulate %s: %d results", fn, len(sim.Results))
	}
	return op, sim, nil
}

// Invoke simulates fn(args) with source as the transaction source and returns the operation
// with the footprint, resource fee and authorisation filled in. Only the source's signature on
// the transaction is needed. Contract rejections come back as Error.
func (c *Client) Invoke(ctx context.Context, source string, fn string, args ...xdr.ScVal) (*txnbuild.InvokeHostFunction, error) {
	op, sim, err := c.simulate(ctx, source, fn, args)
	if err != nil {
		return nil, err
	}
	var data xdr.SorobanTransactionData
	if err := xdr.SafeUnmarshalBase64(sim.TransactionDataXDR, &data); err != nil {
		return nil, fmt.Errorf("simulate %s: transaction data: %w", fn, err)
	}
	// Headroom for state that changes between simulation and the ledger; unused fees are refunded.
	data.ResourceFee = xdr.Int64(max(int64(data.ResourceFee), sim.MinResourceFee) * 6 / 5)
	op.Ext = xdr.TransactionExt{V: 1, SorobanData: &data}
	if sim.Results[0].AuthXDR != nil {
		for _, a := range *sim.Results[0].AuthXDR {
			var entry xdr.SorobanAuthorizationEntry
			if err := xdr.SafeUnmarshalBase64(a, &entry); err != nil {
				return nil, fmt.Errorf("simulate %s: auth: %w", fn, err)
			}
			if entry.Credentials.Type != xdr.SorobanCredentialsTypeSorobanCredentialsSourceAccount {
				return nil, fmt.Errorf("simulate %s: needs a signature other than the source account's", fn)
			}
			op.Auth = append(op.Auth, entry)
		}
	}
	return op, nil
}

// Plan reads plan(key). A plan that was never opened returns PlanNotFound.
func (c *Client) Plan(ctx context.Context, key Key) (Plan, error) {
	_, sim, err := c.simulate(ctx, c.Source, "plan", []xdr.ScVal{key.ScVal()})
	if err != nil {
		return Plan{}, err
	}
	var v xdr.ScVal
	if sim.Results[0].ReturnValueXDR == nil {
		return Plan{}, errors.New("plan: no return value")
	}
	if err := xdr.SafeUnmarshalBase64(*sim.Results[0].ReturnValueXDR, &v); err != nil {
		return Plan{}, fmt.Errorf("plan: %w", err)
	}
	return decodePlan(v)
}

func decodePlan(v xdr.ScVal) (Plan, error) {
	fields, err := mapOf(v)
	if err != nil {
		return Plan{}, fmt.Errorf("plan: %w", err)
	}
	var p Plan
	var errs []error
	p.User, err = addressOf(fields["user"])
	errs = append(errs, err)
	p.Deposit, err = int128Of(fields["deposit"])
	errs = append(errs, err)
	p.Charged, err = int128Of(fields["charged"])
	errs = append(errs, err)
	p.PricePerMB, err = int128Of(fields["price_per_mb"])
	errs = append(errs, err)
	last, ok1 := fields["last_report_id"].GetU64()
	expires, ok2 := fields["expires_at"].GetU64()
	closed, ok3 := fields["closed"].GetB()
	if !ok1 || !ok2 || !ok3 {
		errs = append(errs, errors.New("missing fields"))
	}
	p.LastReportID, p.ExpiresAt, p.Closed = uint64(last), uint64(expires), closed
	if err := errors.Join(errs...); err != nil {
		return Plan{}, fmt.Errorf("plan: %w", err)
	}
	return p, nil
}

func mapOf(v xdr.ScVal) (map[string]xdr.ScVal, error) {
	m, ok := v.GetMap()
	if !ok || m == nil {
		return nil, errors.New("not a map")
	}
	out := map[string]xdr.ScVal{}
	for _, e := range *m {
		if k, ok := e.Key.GetSym(); ok {
			out[string(k)] = e.Val
		}
	}
	return out, nil
}

func int128Of(v xdr.ScVal) (int64, error) {
	p, ok := v.GetI128()
	if !ok || p.Hi != 0 || p.Lo > math.MaxInt64 {
		return 0, fmt.Errorf("not a non-negative i128 below 2^63: %v", v)
	}
	return int64(p.Lo), nil
}

func addressOf(v xdr.ScVal) (string, error) {
	a, ok := v.GetAddress()
	if !ok {
		return "", errors.New("not an address")
	}
	return a.String()
}

// Passphrase returns the network passphrase of the RPC server.
func (c *Client) Passphrase(ctx context.Context) (string, error) {
	var res protocol.GetNetworkResponse
	err := c.call(ctx, "getNetwork", nil, &res)
	return res.Passphrase, err
}

// Instance reads the operator and token the contract was deployed with, from its instance storage.
func (c *Client) Instance(ctx context.Context) (operator, token string, err error) {
	addr, err := c.contractAddress()
	if err != nil {
		return "", "", err
	}
	key, err := xdr.MarshalBase64(xdr.LedgerKey{Type: xdr.LedgerEntryTypeContractData, ContractData: &xdr.LedgerKeyContractData{
		Contract: addr, Key: xdr.ScVal{Type: xdr.ScValTypeScvLedgerKeyContractInstance}, Durability: xdr.ContractDataDurabilityPersistent,
	}})
	if err != nil {
		return "", "", err
	}
	var res protocol.GetLedgerEntriesResponse
	if err := c.call(ctx, "getLedgerEntries", protocol.GetLedgerEntriesRequest{Keys: []string{key}}, &res); err != nil {
		return "", "", err
	}
	if len(res.Entries) != 1 {
		return "", "", fmt.Errorf("contract %s not found on testnet", c.Contract)
	}
	var data xdr.LedgerEntryData
	if err := xdr.SafeUnmarshalBase64(res.Entries[0].DataXDR, &data); err != nil {
		return "", "", err
	}
	inst, ok := data.MustContractData().Val.GetInstance()
	if !ok || inst.Storage == nil {
		return "", "", fmt.Errorf("contract %s has no instance storage", c.Contract)
	}
	// DataKey::Operator and DataKey::Token are unit enum variants: a vector holding the name.
	for _, e := range *inst.Storage {
		vec, ok := e.Key.GetVec()
		if !ok || vec == nil || len(*vec) != 1 {
			continue
		}
		name, _ := (*vec)[0].GetSym()
		a, ok := e.Val.GetAddress()
		if !ok {
			continue
		}
		s, _ := a.String()
		switch name {
		case "Operator":
			operator = s
		case "Token":
			token = s
		}
	}
	if operator == "" || token == "" {
		return "", "", fmt.Errorf("contract %s is not a balance contract (no operator or token)", c.Contract)
	}
	return operator, token, nil
}

// OpenTx returns the hash of the transaction that opened the plan and when its ledger closed,
// from the plan's Opened event, searching the ledgers closed in the last `since` seconds. The
// hash is "" if there is none.
func (c *Client) OpenTx(ctx context.Context, key Key, since int64) (string, time.Time, error) {
	var latest protocol.GetLatestLedgerResponse
	if err := c.call(ctx, "getLatestLedger", nil, &latest); err != nil {
		return "", time.Time{}, err
	}
	opened, err := symbol("opened").MarshalBinary()
	if err != nil {
		return "", time.Time{}, err
	}
	plan, err := key.ScVal().MarshalBinary()
	if err != nil {
		return "", time.Time{}, err
	}
	start := int64(latest.Sequence) - since/5 - 60 // a ledger closes about every 5 seconds
	var res protocol.GetEventsResponse
	req := protocol.GetEventsRequest{
		StartLedger: uint32(max(start, 1)),
		Filters: []protocol.EventFilter{{
			ContractIDs: []string{c.Contract},
			Topics:      []protocol.TopicFilter{{{ScVal: opened}, {ScVal: plan}}},
		}},
		Pagination: &protocol.PaginationOptions{Limit: 10},
	}
	if err := c.call(ctx, "getEvents", req, &res); err != nil {
		return "", time.Time{}, err
	}
	for _, e := range res.Events {
		if e.ContractID == c.Contract {
			at, err := time.Parse(time.RFC3339, e.LedgerClosedAt)
			return e.TransactionHash, at, err
		}
	}
	return "", time.Time{}, nil
}

// Closed reads what close paid out, from the Closed event of the successful transaction hash.
func (c *Client) Closed(ctx context.Context, hash string) (toOperator, toUser int64, err error) {
	var res protocol.GetTransactionResponse
	if err := c.call(ctx, "getTransaction", protocol.GetTransactionRequest{Hash: hash}, &res); err != nil {
		return 0, 0, err
	}
	if res.Status != protocol.TransactionStatusSuccess {
		return 0, 0, fmt.Errorf("close transaction %s: status %s", hash, res.Status)
	}
	for _, op := range res.Events.ContractEventsXDR {
		for _, raw := range op {
			var e xdr.ContractEvent
			if err := xdr.SafeUnmarshalBase64(raw, &e); err != nil {
				return 0, 0, err
			}
			v0, ok := e.Body.GetV0()
			if !ok || len(v0.Topics) == 0 || e.ContractId == nil || strkey.MustEncode(strkey.VersionByteContract, e.ContractId[:]) != c.Contract {
				continue
			}
			if name, _ := v0.Topics[0].GetSym(); name != "closed" {
				continue
			}
			fields, err := mapOf(v0.Data)
			if err != nil {
				return 0, 0, fmt.Errorf("closed event: %w", err)
			}
			if toOperator, err = int128Of(fields["to_operator"]); err != nil {
				return 0, 0, err
			}
			toUser, err = int128Of(fields["to_user"])
			return toOperator, toUser, err
		}
	}
	return 0, 0, fmt.Errorf("close transaction %s has no Closed event", hash)
}
