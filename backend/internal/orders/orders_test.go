package orders

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

func TestPrice(t *testing.T) {
	for _, c := range []struct {
		wholesale, markup, want int64
	}{
		{450, 15, 518 * stroopsPerCent},   // 517.5 rounds up
		{1000, 15, 1150 * stroopsPerCent}, // exact
		{1, 15, 2 * stroopsPerCent},       // 1.15 rounds up
		{333, 0, 333 * stroopsPerCent},
		{1299, 15, 1494 * stroopsPerCent}, // 1493.85 rounds up
	} {
		if got := Price(c.wholesale, c.markup); got != c.want {
			t.Errorf("Price(%d, %d) = %d, want %d", c.wholesale, c.markup, got, c.want)
		}
	}
	if got := FormatAmount(Price(450, 15)); got != "5.1800000" {
		t.Errorf("FormatAmount = %q", got)
	}
	if got := FormatAmount(1); got != "0.0000001" {
		t.Errorf("FormatAmount(1) = %q", got)
	}
}

func TestMemoUniqueAndShort(t *testing.T) {
	seen := map[string]bool{}
	for range 10000 {
		m := NewMemo()
		if len(m) > 28 || len(m) < 16 {
			t.Fatalf("memo %q is %d bytes", m, len(m))
		}
		if seen[m] {
			t.Fatalf("duplicate memo %q", m)
		}
		seen[m] = true
	}
}

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

const merchant = "GMERCHANT"

func usdcPayment(o Order, hash string) *Payment {
	return &Payment{
		OperationID: hash + "-op", TxHash: hash, Successful: true,
		From: "GUSER", To: merchant,
		AssetCode: testnet.USDCCode, AssetIssuer: testnet.USDCIssuer,
		Amount: o.Amount, MemoType: "text", Memo: o.Memo,
		ClosedAt: o.CreatedAt.Add(time.Minute),
	}
}

func TestOrderLifecycle(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	now := time.Now()

	a, err := s.Create(ctx, "jp-1gb-7d", "", Price(450, 15), 15*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create(ctx, "jp-1gb-7d", "", Price(450, 15), 15*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Memo == b.Memo || a.ID == b.ID {
		t.Fatal("two orders share a memo or id")
	}
	if got := a.Status(now); got != StatusPending {
		t.Errorf("new order status = %s", got)
	}
	if got := a.Status(a.ExpiresAt); got != StatusExpired {
		t.Errorf("status at expiry = %s", got)
	}
	if _, err := s.Get(ctx, "nope"); err != ErrNotFound {
		t.Errorf("Get unknown = %v", err)
	}

	// Paying A, 1 USDC over the price, confirms A only and stores the credited amount and the cursor with it.
	over := usdcPayment(a, "hashA")
	over.Amount += 10_000_000
	id, reason, err := s.Apply(ctx, merchant, 0, over, "100")
	if err != nil || id != a.ID || reason != "" {
		t.Fatalf("Apply = %q, %q, %v", id, reason, err)
	}
	if got, _ := s.Get(ctx, a.ID); got.Status(now) != StatusPaid || got.PaidTx != "hashA" || got.PaidFrom != "GUSER" || got.Paid != a.Amount+10_000_000 {
		t.Errorf("A after payment = %+v", got)
	}
	if got, _ := s.Get(ctx, b.ID); got.Status(now) != StatusPending {
		t.Errorf("B changed: %+v", got)
	}
	if c, _ := s.Cursor(ctx, merchant); c != "100" {
		t.Errorf("cursor = %q", c)
	}

	// Replaying the same operation changes nothing.
	id, reason, err = s.Apply(ctx, merchant, 0, usdcPayment(a, "hashA"), "100")
	if err != nil || id != "" || reason != "" {
		t.Fatalf("replay = %q, %q, %v", id, reason, err)
	}

	// The same hash cannot pay B, even through another operation.
	p := usdcPayment(b, "hashA")
	p.OperationID = "hashA-op2"
	if _, reason, _ := s.Apply(ctx, merchant, 0, p, "101"); reason != ReasonHashUsed {
		t.Errorf("reused hash reason = %q", reason)
	}

	// Short, then outgoing, then a non-payment operation.
	p = usdcPayment(b, "hashB")
	p.Amount--
	if _, reason, _ := s.Apply(ctx, merchant, 0, p, "102"); reason != ReasonShort {
		t.Errorf("short reason = %q", reason)
	}
	p = usdcPayment(b, "hashC")
	p.From, p.To = merchant, "GSOMEONE"
	if _, reason, _ := s.Apply(ctx, merchant, 0, p, "103"); reason != "" {
		t.Errorf("outgoing reason = %q", reason)
	}
	if _, _, err := s.Apply(ctx, merchant, 0, nil, "104"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Cursor(ctx, merchant); c != "104" {
		t.Errorf("cursor = %q", c)
	}

	list, err := s.Unmatched(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Reason != ReasonHashUsed || list[1].Reason != ReasonShort || list[1].Amount != FormatAmount(b.Amount-1) {
		t.Errorf("unmatched = %+v", list)
	}
	if got, _ := s.Get(ctx, b.ID); got.Status(now) != StatusPending {
		t.Errorf("B changed: %+v", got)
	}
}

func TestOpenAddsColumnsToExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// The orders table as first released, with one paid order.
	_, err = db.Exec(`CREATE TABLE orders (id TEXT PRIMARY KEY, plan_id TEXT NOT NULL, amount INTEGER NOT NULL,
		memo TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
		paid_tx TEXT UNIQUE, paid_op TEXT UNIQUE, paid_from TEXT);
		INSERT INTO orders VALUES ('o1', 'jp-1gb-7d', 51800000, 'memo', 0, 900, 'tx', 'op', 'GUSER')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		list, err := s.Unfinished(context.Background())
		s.Close()
		if err != nil || len(list) != 1 || list[0].PaidTx != "tx" || list[0].State != "" {
			t.Fatalf("Unfinished = %+v, %v", list, err)
		}
	}
}
