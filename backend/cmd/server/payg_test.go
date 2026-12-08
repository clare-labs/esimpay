package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/keypair"
	protocol "github.com/stellar/go-stellar-sdk/protocols/rpc"
	"github.com/stellar/go-stellar-sdk/strkey"
	"github.com/stellar/go-stellar-sdk/xdr"

	"github.com/clare-labs/esimpay/backend/internal/balance"
	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

const (
	balanceContract = "CBEZ65MNDA5MRDFLCWOXW2FCC57UUJRDKX67CKSPIMGKAPTFCEL3KL2B"
	tokenContract   = "CBIELTK6YBZJU5UP2WWQEUCYKLPU6AUNZ2BQ4WWFEIE3USCIHMXQDAMA"
)

// fakeRPC is a Stellar RPC on testnet whose balance contract has operator as its operator.
func fakeRPC(t *testing.T, operator string) string {
	t.Helper()
	contractID := func(c string) *xdr.ContractId {
		var id xdr.ContractId
		copy(id[:], strkey.MustDecode(strkey.VersionByteContract, c))
		return &id
	}
	name := func(s string) xdr.ScVal {
		sym := xdr.ScSymbol(s)
		v := &xdr.ScVec{{Type: xdr.ScValTypeScvSymbol, Sym: &sym}}
		return xdr.ScVal{Type: xdr.ScValTypeScvVec, Vec: &v}
	}
	op, _ := balance.Address(operator)
	token := xdr.ScVal{Type: xdr.ScValTypeScvAddress, Address: &xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: contractID(tokenContract)}}
	storage := xdr.ScMap{{Key: name("Operator"), Val: op}, {Key: name("Token"), Val: token}}
	inst := xdr.ScContractInstance{Executable: xdr.ContractExecutable{Type: xdr.ContractExecutableTypeContractExecutableWasm, WasmHash: &xdr.Hash{}}, Storage: &storage}
	entry, err := xdr.MarshalBase64(xdr.LedgerEntryData{Type: xdr.LedgerEntryTypeContractData, ContractData: &xdr.ContractDataEntry{
		Contract: xdr.ScAddress{Type: xdr.ScAddressTypeScAddressTypeContract, ContractId: contractID(balanceContract)},
		Key:      xdr.ScVal{Type: xdr.ScValTypeScvLedgerKeyContractInstance}, Durability: xdr.ContractDataDurabilityPersistent,
		Val: xdr.ScVal{Type: xdr.ScValTypeScvContractInstance, Instance: &inst}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "getNetwork":
			result = protocol.GetNetworkResponse{Passphrase: testnet.Passphrase}
		case "getLedgerEntries":
			result = protocol.GetLedgerEntriesResponse{Entries: []protocol.LedgerEntryResult{{DataXDR: entry}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A balance contract run by another operator hides pay-as-you-go; fixed plans are unaffected.
func TestPaygHiddenWhenOperatorDiffers(t *testing.T) {
	merchantAccount := keypair.MustRandom().Address()
	t.Setenv("BALANCE_CONTRACT_ID", balanceContract)
	if c, p := loadPayg(fakeRPC(t, merchantAccount), merchantAccount); c == nil || p == nil || p.contract != balanceContract || p.token != tokenContract {
		t.Fatalf("own contract: %v %+v", c, p)
	}
	if c, p := loadPayg(fakeRPC(t, keypair.MustRandom().Address()), merchantAccount); c != nil || p != nil {
		t.Fatalf("foreign operator: %v %+v", c, p)
	}

	a, _ := newAPI(t) // a.payg nil, as loadPayg left it
	var all []planJSON
	do(t, a, "GET", "/plans", "", http.StatusOK, &all)
	for _, p := range all {
		if p.Payg {
			t.Errorf("payg plan %s listed", p.ID)
		}
	}
	do(t, a, "POST", "/orders", `{"plan_id":"jp-payg-30d","account":"`+keypair.MustRandom().Address()+`"}`, http.StatusUnprocessableEntity, nil)
	do(t, a, "POST", "/orders", `{"plan_id":"jp-1gb-7d"}`, http.StatusCreated, nil)
}

func paygAPI(t *testing.T) (*api, *time.Time) {
	a, now := newAPI(t)
	a.payg = &payg{contract: balanceContract, token: tokenContract}
	return a, now
}

func TestPaygPlans(t *testing.T) {
	a, _ := paygAPI(t)
	var all []map[string]any
	do(t, a, "GET", "/plans", "", http.StatusOK, &all)
	oldKeys := []string{"country", "country_name", "data_mb", "id", "kyc_required", "price_usdc", "validity_days"}
	countries := map[any]bool{}
	for _, p := range all {
		var keys []string
		for k := range p {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if p["payg"] == nil {
			if !reflect.DeepEqual(keys, oldKeys) {
				t.Errorf("fixed plan %s keys %v", p["id"], keys)
			}
			continue
		}
		countries[p["country"]] = true
		if len(keys) != len(oldKeys)+3 || p["price_usdc"] != p["deposit_usdc"] {
			t.Errorf("payg plan %v", p)
		}
	}
	if len(countries) < 2 {
		t.Errorf("payg plans in %d countries", len(countries))
	}
	var jp []planJSON
	do(t, a, "GET", "/plans?country=JP", "", http.StatusOK, &jp)
	want := planJSON{ID: "jp-payg-30d", Country: "JP", CountryName: "Japan", ValidityDays: 30, PriceUSDC: "10.0000000",
		Payg: true, PricePerMBUSDC: "0.0040250", DepositUSDC: "10.0000000"}
	if jp[len(jp)-1] != want {
		t.Errorf("JP payg plan = %+v", jp[len(jp)-1])
	}
}

func TestPaygOrder(t *testing.T) {
	a, now := paygAPI(t)
	ctx := context.Background()
	user := keypair.MustRandom().Address()
	for _, body := range []string{`{"plan_id":"jp-payg-30d"}`, `{"plan_id":"jp-payg-30d","account":"GABC"}`,
		`{"plan_id":"jp-payg-30d","account":"` + balanceContract + `"}`} {
		do(t, a, "POST", "/orders", body, http.StatusBadRequest, nil)
	}
	var o orderJSON
	do(t, a, "POST", "/orders", `{"plan_id":"jp-payg-30d","account":"`+user+`"}`, http.StatusCreated, &o)
	p := o.Payg
	if o.Status != "pending" || o.AmountUSDC != "10.0000000" || p == nil || p.ContractID != balanceContract || len(p.PlanKey) != 64 ||
		p.Account != user || p.Deposit != "10.0000000" || p.PricePerMB != "0.0040250" || !p.ExpiresAt.Equal(now.Add(30*24*time.Hour)) ||
		p.TokenContractID != tokenContract || p.NetworkPassphrase != testnet.Passphrase || !p.UsageSimulated || p.Charges == nil || p.Remaining != "10.0000000" {
		t.Fatalf("created = %+v payg %+v", o, p)
	}
	do(t, a, "POST", "/orders/"+o.ID+"/close", "", http.StatusConflict, nil)

	// Deposit confirmed, eSIM placed, one report charged and one in flight, as the worker does.
	stored, _ := a.store.Get(ctx, o.ID)
	if err := a.store.ConfirmDeposit(ctx, o.ID, "opentx", user, stored.Amount, orders.StatusActive, ""); err != nil {
		t.Fatal(err)
	}
	stored, _ = a.store.Get(ctx, o.ID)
	stored.SupplierOrderID, stored.ICCID, stored.LPA = "S1", "8901", "LPA:1$smdp.test$CODE"
	if err := a.store.Update(ctx, stored, orders.StatusActive); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r, err := a.store.AddReport(ctx, o.ID, 25, 1_006_250, *now)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			r.State, r.Tx = orders.StateCharged, "chargetx"
			if err := a.store.UpdateReport(ctx, r, orders.StateCharging); err != nil {
				t.Fatal(err)
			}
		}
	}
	var got orderJSON
	do(t, a, "GET", "/orders/"+o.ID, "", http.StatusOK, &got)
	p = got.Payg
	if got.Status != "active" || got.ESIM == nil || got.PaymentTx != "opentx" || p.OpenTx != "opentx" || p.MBUsed != 25 ||
		p.Charged != "0.1006250" || p.Remaining != "9.8993750" || len(p.Charges) != 1 || p.Charges[0].TxHash != "chargetx" || p.CloseTx != "" {
		t.Errorf("active = %+v payg %+v", got, p)
	}

	do(t, a, "POST", "/orders/"+o.ID+"/close", "", http.StatusAccepted, &got)
	if got.Status != "closing" || got.Payg.CloseReason != orders.CloseUser {
		t.Errorf("after close = %+v", got)
	}
	do(t, a, "POST", "/orders/"+o.ID+"/close", "", http.StatusOK, &got)

	// Closed: the totals come from the close transaction.
	stored, _ = a.store.Get(ctx, o.ID)
	stored.State, stored.RefundTx, stored.Payg.Charged, stored.Payg.Refunded = orders.StatusClosed, "closetx", 2_012_500, 97_987_500
	if err := a.store.Update(ctx, stored, orders.StatusClosing); err != nil {
		t.Fatal(err)
	}
	do(t, a, "GET", "/orders/"+o.ID, "", http.StatusOK, &got)
	p = got.Payg
	if got.Status != "closed" || got.ESIM == nil || p.Charged != "0.2012500" || p.Refunded != "9.7987500" || p.Remaining != "0.0000000" || p.CloseTx != "closetx" {
		t.Errorf("closed = %+v payg %+v", got, p)
	}

	var fixed orderJSON
	do(t, a, "POST", "/orders", `{"plan_id":"jp-1gb-7d","account":"`+user+`"}`, http.StatusCreated, &fixed)
	do(t, a, "POST", "/orders/"+fixed.ID+"/close", "", http.StatusNotFound, nil)
	if fixed.Payg != nil {
		t.Errorf("fixed order has payg: %+v", fixed)
	}
}
