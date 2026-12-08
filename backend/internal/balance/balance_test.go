package balance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stellar/go-stellar-sdk/keypair"
	protocol "github.com/stellar/go-stellar-sdk/protocols/rpc"
	"github.com/stellar/go-stellar-sdk/strkey"
	"github.com/stellar/go-stellar-sdk/xdr"
)

const contract = "CBEZ65MNDA5MRDFLCWOXW2FCC57UUJRDKX67CKSPIMGKAPTFCEL3KL2B"

// rpc is a fake Stellar RPC answering each method with the result its handler returns.
func rpc(t *testing.T, handlers map[string]func(params json.RawMessage) any) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params json.RawMessage
		}
		json.NewDecoder(r.Body).Decode(&req)
		h, ok := handlers[req.Method]
		if !ok {
			t.Errorf("unexpected %s", req.Method)
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "no such method"}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": h(req.Params)})
	}))
	t.Cleanup(srv.Close)
	return &Client{URL: srv.URL, HTTP: srv.Client(), Contract: contract, Source: keypair.MustRandom().Address()}
}

func b64(t *testing.T, v any) string {
	t.Helper()
	s, err := xdr.MarshalBase64(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func contractID() *xdr.ContractId {
	var id xdr.ContractId
	copy(id[:], strkey.MustDecode(strkey.VersionByteContract, contract))
	return &id
}

func scMap(t *testing.T, fields map[string]xdr.ScVal) xdr.ScVal {
	t.Helper()
	var m xdr.ScMap
	for k, v := range fields {
		m = append(m, xdr.ScMapEntry{Key: symbol(k), Val: v})
	}
	p := &m
	return xdr.ScVal{Type: xdr.ScValTypeScvMap, Map: &p}
}

func TestPlan(t *testing.T) {
	user := keypair.MustRandom().Address()
	addr, _ := Address(user)
	tr, b := true, xdr.ScVal{Type: xdr.ScValTypeScvBool}
	b.B = &tr
	plan := scMap(t, map[string]xdr.ScVal{"user": addr, "deposit": I128(10_000_000), "charged": I128(2_012_500),
		"price_per_mb": I128(40_250), "last_report_id": U64(2), "expires_at": U64(1_800_000_000), "closed": b})
	ret := b64(t, plan)
	c := rpc(t, map[string]func(json.RawMessage) any{"simulateTransaction": func(json.RawMessage) any {
		return protocol.SimulateTransactionResponse{Results: []protocol.SimulateHostFunctionResult{{ReturnValueXDR: &ret}}}
	}})
	got, err := c.Plan(context.Background(), Key{1})
	want := Plan{User: user, Deposit: 10_000_000, Charged: 2_012_500, PricePerMB: 40_250, LastReportID: 2, ExpiresAt: 1_800_000_000, Closed: true}
	if err != nil || got != want {
		t.Errorf("Plan = %+v, %v", got, err)
	}
}

func TestContractErrors(t *testing.T) {
	c := rpc(t, map[string]func(json.RawMessage) any{"simulateTransaction": func(json.RawMessage) any {
		return protocol.SimulateTransactionResponse{Error: "HostError: Error(Contract, #7)\n\nEvent log (newest first): ..."}
	}})
	if _, err := c.Invoke(context.Background(), c.Source, "charge", Key{1}.ScVal(), U64(1), U64(25), I128(1)); !errors.Is(err, StaleReport) {
		t.Errorf("Invoke = %v, want StaleReport", err)
	}
	c = rpc(t, map[string]func(json.RawMessage) any{"simulateTransaction": func(json.RawMessage) any {
		return protocol.SimulateTransactionResponse{Error: "HostError: Error(Contract, #5)"}
	}})
	if _, err := c.Plan(context.Background(), Key{1}); !errors.Is(err, PlanNotFound) {
		t.Errorf("Plan = %v, want PlanNotFound", err)
	}
}

// Invoke keeps only authorisation the source account's signature covers.
func TestInvokeAuth(t *testing.T) {
	data := b64(t, xdr.SorobanTransactionData{ResourceFee: 1000})
	auth := func(typ xdr.SorobanCredentialsType) string {
		e := xdr.SorobanAuthorizationEntry{Credentials: xdr.SorobanCredentials{Type: typ}, RootInvocation: xdr.SorobanAuthorizedInvocation{
			Function: xdr.SorobanAuthorizedFunction{Type: xdr.SorobanAuthorizedFunctionTypeSorobanAuthorizedFunctionTypeContractFn,
				ContractFn: &xdr.InvokeContractArgs{ContractAddress: xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: contractID()}, FunctionName: "close"}}}}
		if typ == xdr.SorobanCredentialsTypeSorobanCredentialsAddress {
			a, _ := xdr.AddressToAccountId(keypair.MustRandom().Address())
			e.Credentials.Address = &xdr.SorobanAddressCredentials{Address: xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeAccount, AccountId: &a},
				Signature: xdr.ScVal{Type: xdr.ScValTypeScvVoid}}
		}
		return b64(t, e)
	}
	for typ, wantErr := range map[xdr.SorobanCredentialsType]bool{
		xdr.SorobanCredentialsTypeSorobanCredentialsSourceAccount: false,
		xdr.SorobanCredentialsTypeSorobanCredentialsAddress:       true,
	} {
		entries := []string{auth(typ)}
		c := rpc(t, map[string]func(json.RawMessage) any{"simulateTransaction": func(json.RawMessage) any {
			return protocol.SimulateTransactionResponse{TransactionDataXDR: data, MinResourceFee: 2000,
				Results: []protocol.SimulateHostFunctionResult{{AuthXDR: &entries}}}
		}})
		op, err := c.Invoke(context.Background(), c.Source, "close", Key{1}.ScVal())
		if (err != nil) != wantErr {
			t.Fatalf("credentials %v: %v", typ, err)
		}
		if err == nil && (len(op.Auth) != 1 || op.Ext.SorobanData.ResourceFee != 2400 || op.HostFunction.InvokeContract.FunctionName != "close") {
			t.Errorf("op = %+v", op)
		}
	}
}

func TestInstance(t *testing.T) {
	operator := keypair.MustRandom().Address()
	op, _ := Address(operator)
	var token xdr.ContractId
	token[0] = 9
	tokenVal := xdr.ScVal{Type: xdr.ScValTypeScvAddress, Address: &xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: &token}}
	name := func(s string) xdr.ScVal {
		v := &xdr.ScVec{symbol(s)}
		return xdr.ScVal{Type: xdr.ScValTypeScvVec, Vec: &v}
	}
	storage := xdr.ScMap{{Key: name("Operator"), Val: op}, {Key: name("Token"), Val: tokenVal}}
	hash := xdr.Hash{}
	inst := xdr.ScContractInstance{Executable: xdr.ContractExecutable{Type: xdr.ContractExecutableTypeContractExecutableWasm, WasmHash: &hash}, Storage: &storage}
	entry := b64(t, xdr.LedgerEntryData{Type: xdr.LedgerEntryTypeContractData, ContractData: &xdr.ContractDataEntry{
		Contract: xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: contractID()},
		Key:      xdr.ScVal{Type: xdr.ScValTypeScvLedgerKeyContractInstance}, Durability: xdr.ContractDataDurabilityPersistent,
		Val: xdr.ScVal{Type: xdr.ScValTypeScvContractInstance, Instance: &inst}}})
	c := rpc(t, map[string]func(json.RawMessage) any{"getLedgerEntries": func(json.RawMessage) any {
		return protocol.GetLedgerEntriesResponse{Entries: []protocol.LedgerEntryResult{{DataXDR: entry}}}
	}})
	gotOp, gotToken, err := c.Instance(context.Background())
	if err != nil || gotOp != operator || gotToken != strkey.MustEncode(strkey.VersionByteContract, token[:]) {
		t.Errorf("Instance = %s, %s, %v", gotOp, gotToken, err)
	}
}

func TestClosed(t *testing.T) {
	event := func(id *xdr.ContractId, name string) string {
		return b64(t, xdr.ContractEvent{ContractId: id, Type: xdr.ContractEventTypeContract, Body: xdr.ContractEventBody{V: 0, V0: &xdr.ContractEventV0{
			Topics: []xdr.ScVal{symbol(name), Key{1}.ScVal()},
			Data:   scMap(t, map[string]xdr.ScVal{"to_operator": I128(2_012_500), "to_user": I128(7_987_500)})}}})
	}
	other := xdr.ContractId{7}
	c := rpc(t, map[string]func(json.RawMessage) any{"getTransaction": func(json.RawMessage) any {
		return protocol.GetTransactionResponse{TransactionDetails: protocol.TransactionDetails{Status: protocol.TransactionStatusSuccess,
			Events: protocol.Events{ContractEventsXDR: [][]string{{event(&other, "closed"), event(contractID(), "transfer"), event(contractID(), "closed")}}}}}
	}})
	toOp, toUser, err := c.Closed(context.Background(), "abc")
	if err != nil || toOp != 2_012_500 || toUser != 7_987_500 {
		t.Errorf("Closed = %d, %d, %v", toOp, toUser, err)
	}
}
