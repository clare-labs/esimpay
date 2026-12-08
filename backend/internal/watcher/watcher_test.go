package watcher

import (
	"testing"
	"time"

	"github.com/stellar/go-stellar-sdk/protocols/horizon"
	"github.com/stellar/go-stellar-sdk/protocols/horizon/base"
	"github.com/stellar/go-stellar-sdk/protocols/horizon/operations"

	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

const (
	merchant = "GMERCHANT"
	user     = "GUSER"
)

var (
	created = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	order   = orders.Order{
		ID: "o1", PlanID: "jp-1gb-7d", Amount: orders.Price(450, 15), Memo: "abcdefghijklmnop",
		CreatedAt: created, ExpiresAt: created.Add(15 * time.Minute),
	}
	usdc = base.Asset{Type: "credit_alphanum4", Code: testnet.USDCCode, Issuer: testnet.USDCIssuer}
	xlm  = base.Asset{Type: "native"}
)

// payment builds the Horizon record of a payment from user to merchant, as fetched with join=transactions.
func payment(asset base.Asset, amount string) operations.Payment {
	return operations.Payment{
		Base: operations.Base{
			ID: "op1", PT: "op1", TransactionSuccessful: true, Type: "payment",
			LedgerCloseTime: created.Add(time.Minute), TransactionHash: "tx1",
			Transaction: &horizon.Transaction{Successful: true, Hash: "tx1", MemoType: "text", Memo: order.Memo},
		},
		Asset: asset, From: user, To: merchant, Amount: amount,
	}
}

// match decodes op and runs the matching rules, finding the order by memo as Store.Apply does.
func match(t *testing.T, op operations.Operation, o orders.Order, hashUsed bool) string {
	t.Helper()
	p, err := decode(op)
	if err != nil || p == nil {
		t.Fatalf("decode = %v, %v", p, err)
	}
	var found *orders.Order
	if p.MemoType == "text" && p.Memo == o.Memo {
		found = &o
	}
	return orders.Match(*p, merchant, found, hashUsed)
}

func TestMatchPayments(t *testing.T) {
	exact := orders.FormatAmount(order.Amount)           // 5.1800000
	short := orders.FormatAmount(order.Amount - 100_000) // 0.01 USDC short
	paid := order
	paid.PaidTx = "tx0"

	for _, c := range []struct {
		name     string
		op       func() operations.Operation
		order    orders.Order
		hashUsed bool
		want     string
	}{
		{name: "plain payment accepted", op: func() operations.Operation { return payment(usdc, exact) }},
		{name: "overpayment accepted", op: func() operations.Operation { return payment(usdc, "100.0000000") }},
		{name: "path payment strict receive credited in USDC accepted", op: func() operations.Operation {
			p := payment(usdc, exact)
			p.Base.Type = "path_payment_strict_receive"
			return operations.PathPayment{Payment: p, SourceAssetType: "native", SourceAmount: "40.0000000", SourceMax: "45.0000000"}
		}},
		{name: "path payment strict send credited in USDC accepted", op: func() operations.Operation {
			p := payment(usdc, "5.2000000")
			p.Base.Type = "path_payment_strict_send"
			return operations.PathPaymentStrictSend{Payment: p, SourceAssetType: "native", SourceAmount: "40.0000000", DestinationMin: exact}
		}},
		{name: "path payment strict send credited short", want: orders.ReasonShort, op: func() operations.Operation {
			// The sender spent plenty, but the merchant received less than the price.
			p := payment(usdc, short)
			return operations.PathPaymentStrictSend{Payment: p, SourceAssetType: "native", SourceAmount: "900.0000000"}
		}},
		{name: "path payment credited in XLM", want: orders.ReasonWrongAsset, op: func() operations.Operation {
			p := payment(xlm, "100.0000000")
			return operations.PathPayment{Payment: p, SourceAssetType: usdc.Type, SourceAssetCode: usdc.Code, SourceAssetIssuer: usdc.Issuer, SourceAmount: exact}
		}},
		{name: "failed transaction", want: orders.ReasonFailed, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.TransactionSuccessful, p.Transaction.Successful = false, false
			return p
		}},
		{name: "outgoing payment not credited to merchant", want: orders.ReasonNotToMerchant, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.From, p.To = merchant, user
			return p
		}},
		{name: "wrong issuer with code USDC", want: orders.ReasonWrongAsset, op: func() operations.Operation {
			return payment(base.Asset{Type: usdc.Type, Code: "USDC", Issuer: "GFAKEUSDCISSUER"}, exact)
		}},
		{name: "native XLM", want: orders.ReasonWrongAsset, op: func() operations.Operation { return payment(xlm, exact) }},
		{name: "short amount by 0.01 USDC", want: orders.ReasonShort, op: func() operations.Operation { return payment(usdc, short) }},
		{name: "short amount by one stroop", want: orders.ReasonShort, op: func() operations.Operation {
			return payment(usdc, orders.FormatAmount(order.Amount-1))
		}},
		{name: "expired order", want: orders.ReasonExpired, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.LedgerCloseTime = order.ExpiresAt.Add(time.Second)
			return p
		}},
		{name: "ledger closed exactly at expiry", want: orders.ReasonExpired, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.LedgerCloseTime = order.ExpiresAt
			return p
		}},
		{name: "reused transaction hash", hashUsed: true, want: orders.ReasonHashUsed, op: func() operations.Operation { return payment(usdc, exact) }},
		{name: "order already paid", order: paid, want: orders.ReasonAlreadyPaid, op: func() operations.Operation { return payment(usdc, exact) }},
		{name: "missing memo", want: orders.ReasonNoMemo, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.Transaction.MemoType, p.Transaction.Memo = "none", ""
			return p
		}},
		{name: "id memo", want: orders.ReasonNoMemo, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.Transaction.MemoType, p.Transaction.Memo = "id", "42"
			return p
		}},
		{name: "wrong memo", want: orders.ReasonUnknownMemo, op: func() operations.Operation {
			p := payment(usdc, exact)
			p.Transaction.Memo = "wrongmemo"
			return p
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := c.order
			if o.ID == "" {
				o = order
			}
			if got := match(t, c.op(), o, c.hashUsed); got != c.want {
				t.Errorf("reason = %q, want %q", got, c.want)
			}
		})
	}
}

func TestDecodeSkipsOtherOperations(t *testing.T) {
	p, err := decode(operations.CreateAccount{Account: merchant, StartingBalance: "10000.0000000"})
	if p != nil || err != nil {
		t.Errorf("decode(create_account) = %v, %v", p, err)
	}
}
