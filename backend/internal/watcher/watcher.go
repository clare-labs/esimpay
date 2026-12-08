// Package watcher follows payments to the merchant account on Horizon and confirms orders.
package watcher

import (
	"context"
	"log"
	"time"

	"github.com/stellar/go-stellar-sdk/amount"
	"github.com/stellar/go-stellar-sdk/clients/horizonclient"
	"github.com/stellar/go-stellar-sdk/protocols/horizon/operations"

	"github.com/clare-labs/esimpay/backend/internal/orders"
)

const pageSize = 200

type Watcher struct {
	Client    *horizonclient.Client
	Store     *orders.Store
	Merchant  string // public key
	MinRefund int64  // unmatched payments below this many USDC stroops are not refunded
	Poll      time.Duration
}

// Run polls until ctx is done. Every operation is applied together with its paging token, so a
// restart resumes exactly after the last applied one.
func (w *Watcher) Run(ctx context.Context) {
	cursor, err := w.startCursor(ctx)
	for err != nil {
		log.Printf("watcher: %v", err)
		if !sleep(ctx, w.Poll) {
			return
		}
		cursor, err = w.startCursor(ctx)
	}

	for {
		page, err := w.Client.Payments(horizonclient.OperationRequest{
			ForAccount: w.Merchant, Cursor: cursor, Order: horizonclient.OrderAsc, Limit: pageSize, Join: "transactions",
		})
		if err != nil {
			log.Printf("watcher: fetch payments: %v", err)
		}
		records := page.Embedded.Records
		failed := err != nil
		for _, op := range records {
			if ctx.Err() != nil {
				return
			}
			p, err := decode(op)
			if err != nil {
				log.Printf("watcher: operation %s: %v; skipped", op.GetID(), err)
			}
			orderID, reason, err := w.Store.Apply(ctx, w.Merchant, w.MinRefund, p, op.PagingToken())
			if err != nil {
				log.Printf("watcher: apply operation %s: %v", op.GetID(), err)
				failed = true
				break
			}
			cursor = op.PagingToken()
			switch {
			case orderID != "":
				log.Printf("watcher: order %s paid by tx %s from %s", orderID, p.TxHash, p.From)
			case reason != "":
				log.Printf("watcher: unmatched payment op %s tx %s from %s: %s %s memo %q: %s",
					p.OperationID, p.TxHash, p.From, orders.FormatAmount(p.Amount), p.Asset(), p.Memo, reason)
			}
		}
		if (failed || len(records) < pageSize) && !sleep(ctx, w.Poll) {
			return
		}
	}
}

// startCursor returns the stored cursor, or on first run the latest payment's paging token:
// earlier payments cannot match orders this database has not created yet.
func (w *Watcher) startCursor(ctx context.Context) (string, error) {
	cursor, err := w.Store.Cursor(ctx, w.Merchant)
	if err != nil || cursor != "" {
		if cursor != "" {
			log.Printf("watcher: resuming from stored cursor %s for %s", cursor, w.Merchant)
		}
		return cursor, err
	}
	page, err := w.Client.Payments(horizonclient.OperationRequest{
		ForAccount: w.Merchant, Order: horizonclient.OrderDesc, Limit: 1,
	})
	if err != nil {
		return "", err
	}
	cursor = "0"
	if len(page.Embedded.Records) > 0 {
		cursor = page.Embedded.Records[0].PagingToken()
	}
	log.Printf("watcher: no stored cursor for %s; starting after latest payment, cursor %s", w.Merchant, cursor)
	return cursor, w.Store.SaveCursor(ctx, w.Merchant, cursor)
}

// decode returns nil for operations that are not payments or path payments.
func decode(op operations.Operation) (*orders.Payment, error) {
	var pay operations.Payment
	switch o := op.(type) {
	case operations.Payment:
		pay = o
	case operations.PathPayment:
		pay = o.Payment
	case operations.PathPaymentStrictSend:
		pay = o.Payment
	default:
		return nil, nil
	}
	// For both path payment kinds Horizon's amount is what the destination received.
	credited, err := amount.ParseInt64(pay.Amount)
	if err != nil {
		return nil, err
	}
	p := &orders.Payment{
		OperationID: pay.ID,
		TxHash:      pay.TransactionHash,
		Successful:  pay.TransactionSuccessful,
		From:        pay.From,
		To:          pay.To,
		AssetCode:   pay.Code,
		AssetIssuer: pay.Issuer,
		Amount:      credited,
		ClosedAt:    pay.LedgerCloseTime,
	}
	if tx := pay.Transaction; tx != nil {
		p.Successful = p.Successful && tx.Successful
		p.MemoType, p.Memo = tx.MemoType, tx.Memo
	}
	return p, nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
