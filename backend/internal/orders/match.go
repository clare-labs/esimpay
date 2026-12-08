package orders

import (
	"strings"
	"time"

	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

// Payment is one payment or path payment operation as decoded from Horizon.
type Payment struct {
	OperationID string
	TxHash      string
	Successful  bool
	From, To    string
	AssetCode   string // "" for native XLM
	AssetIssuer string
	Amount      int64 // stroops credited to To
	MemoType    string
	Memo        string
	ClosedAt    time.Time // ledger close time
}

func (p Payment) Asset() string {
	if p.AssetCode == "" {
		return "native"
	}
	return p.AssetCode + ":" + p.AssetIssuer
}

// Reasons a payment does not confirm an order.
const (
	ReasonFailed        = "transaction failed"
	ReasonNotToMerchant = "not credited to merchant"
	ReasonWrongAsset    = "asset is not testnet USDC"
	ReasonNoMemo        = "missing or non-text memo"
	ReasonUnknownMemo   = "memo matches no order"
	ReasonHashUsed      = "transaction hash already used"
	ReasonAlreadyPaid   = "order already paid"
	ReasonShort         = "amount below order amount"
	ReasonExpired       = "order expired before the ledger closed"
	ReasonPayg          = "order is pay-as-you-go; its deposit goes to the balance contract"
)

// Match reports why p does not pay order, or "" if it does. order is the order whose memo
// equals p.Memo, or nil; hashUsed says whether p.TxHash already paid any order.
func Match(p Payment, merchant string, order *Order, hashUsed bool) string {
	switch {
	case p.To != merchant:
		return ReasonNotToMerchant
	case !p.Successful:
		return ReasonFailed
	case p.AssetCode != testnet.USDCCode || p.AssetIssuer != testnet.USDCIssuer:
		return ReasonWrongAsset
	case p.MemoType != "text" || p.Memo == "":
		return ReasonNoMemo
	case order == nil || order.Memo != p.Memo:
		return ReasonUnknownMemo
	case order.Payg != nil:
		return ReasonPayg
	case hashUsed:
		return ReasonHashUsed
	case order.PaidTx != "":
		return ReasonAlreadyPaid
	case p.Amount < order.Amount:
		return ReasonShort
	case !p.ClosedAt.Before(order.ExpiresAt):
		return ReasonExpired
	}
	return ""
}

// RefundPrefix starts the text memo of every refund the merchant sends.
const RefundPrefix = "refund:"

// Reasons an unmatched payment is not sent back, besides ReasonFailed, ReasonNotToMerchant
// and ReasonWrongAsset.
const (
	NoRefundOld      = "recorded before automatic refunds"
	NoRefundMerchant = "sent by the merchant account"
	NoRefundLoop     = "memo marks it as a refund; refunding it could loop"
	NoRefundDust     = "amount below MIN_REFUND_USDC"
)

// NoRefund reports why the unmatched payment p must not be sent back, or "" if it is refunded.
// minRefund is MIN_REFUND_USDC in stroops; smaller refunds would only burn the merchant's fees.
func NoRefund(p Payment, merchant string, minRefund int64) string {
	switch {
	case !p.Successful:
		return ReasonFailed
	case p.To != merchant:
		return ReasonNotToMerchant
	case p.From == merchant:
		return NoRefundMerchant
	case p.AssetCode != testnet.USDCCode || p.AssetIssuer != testnet.USDCIssuer:
		return ReasonWrongAsset
	case p.MemoType == "text" && strings.HasPrefix(p.Memo, RefundPrefix):
		return NoRefundLoop
	case p.Amount < minRefund:
		return NoRefundDust
	}
	return ""
}
