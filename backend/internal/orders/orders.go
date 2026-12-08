// Package orders prices plans, stores orders in SQLite and confirms them from Stellar payments.
package orders

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const stroopsPerCent = 100_000 // USDC has 7 decimals

// Price returns the sell price in USDC stroops: wholesale plus markupPercent, rounded up to the cent.
func Price(wholesaleCents, markupPercent int64) int64 {
	cents := (wholesaleCents*(100+markupPercent) + 99) / 100
	return cents * stroopsPerCent
}

// PricePerMB returns the per-MB sell price in USDC stroops: wholesale (millionths of a USD) plus
// markupPercent, rounded up to the stroop.
func PricePerMB(microUSD, markupPercent int64) int64 {
	return (microUSD*10*(100+markupPercent) + 99) / 100
}

// FormatAmount renders stroops as a decimal string with 7 places, e.g. "5.1800000".
func FormatAmount(stroops int64) string {
	return fmt.Sprintf("%d.%07d", stroops/10_000_000, stroops%10_000_000)
}

// NewMemo returns a 16-character text memo carrying 80 random bits (Stellar allows 28 bytes).
func NewMemo() string {
	b := make([]byte, 10)
	rand.Read(b)
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

type Order struct {
	ID        string
	PlanID    string
	Amount    int64 // USDC stroops, fixed at creation
	Memo      string
	CreatedAt time.Time
	ExpiresAt time.Time
	PaidTx    string // empty until paid
	PaidFrom  string
	Paid      int64 // USDC stroops credited by the payment; can exceed Amount
	// KYCAccount is the SEP-10 account whose accepted KYC allowed the order, for plans that need it.
	KYCAccount string

	// Set by fulfilment once paid.
	State           string // "", StateRefunding, StatusFulfilled, StatusRefunded or StatusRefundFailed
	SupplierOrderID string
	ICCID           string
	LPA             string
	RefundTx        string // hash of the refund transaction, stored before it is submitted
	RefundEnvelope  string // its signed XDR
	RefundExpires   int64  // its max time, unix seconds
	RefundAttempts  int    // refund transactions built so far
	Reason          string // why the supplier or the refund failed

	// Payg is set for pay-as-you-go orders. Their deposit goes into the balance contract instead
	// of a payment; PaidTx is then the transaction that opened the plan, PaidFrom the user, and
	// the Refund* fields hold the transaction that closes it.
	Payg *Payg
}

// Payg is a pay-as-you-go plan in the balance contract. Amounts are USDC stroops.
type Payg struct {
	Key        string // the contract's plan_id, 32 bytes as hex, random per order
	Account    string // the user who must open the plan
	Contract   string // the balance contract
	Deposit    int64
	PricePerMB int64
	Until      time.Time // the plan's expires_at
	// Close says why the plan is being closed: one of the Close* constants.
	Close string
	// What the close paid out, read from the transaction's Closed event.
	Charged, Refunded int64
}

// Why a pay-as-you-go plan is closed.
const (
	CloseExpired   = "expired"
	CloseUser      = "ended by user"
	CloseExhausted = "deposit used up"
	CloseSupplier  = "supplier failed"
	// CloseRejected: the deposit does not match the order or came after it expired. Prefixed to the reason.
	CloseRejected = "deposit rejected: "
)

const (
	StatusPending      = "pending"
	StatusPaid         = "paid"
	StatusExpired      = "expired"
	StatusFulfilled    = "fulfilled"
	StatusRefunded     = "refunded"
	StatusRefundFailed = "refund_failed"
	// Pay-as-you-go: the eSIM is issued and usage is charged; then the plan is closing (unused
	// deposit on its way back) and closed. A plan closed because the supplier failed or the
	// deposit was rejected ends refunded instead.
	StatusActive  = "active"
	StatusClosing = "closing"
	StatusClosed  = "closed"
	// StateRefunding is a paid order the supplier could not fill whose refund is not confirmed
	// yet. Its status is still paid.
	StateRefunding = "refunding"
	// StateNotRefunded is an unmatched payment that is kept, for the reason in RefundReason.
	StateNotRefunded = "not_refunded"
)

func (o Order) Status(now time.Time) string {
	switch {
	case o.State != "" && o.State != StateRefunding:
		return o.State
	case o.PaidTx != "":
		return StatusPaid
	case !now.Before(o.ExpiresAt):
		return StatusExpired
	}
	return StatusPending
}

var ErrNotFound = errors.New("order not found")

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS orders (
	id         TEXT PRIMARY KEY,
	plan_id    TEXT NOT NULL,
	amount     INTEGER NOT NULL,
	memo       TEXT NOT NULL UNIQUE,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	paid_tx    TEXT UNIQUE,
	paid_op    TEXT UNIQUE,
	paid_from  TEXT
);
CREATE TABLE IF NOT EXISTS unmatched_payments (
	operation_id TEXT PRIMARY KEY,
	tx_hash      TEXT NOT NULL,
	from_account TEXT NOT NULL,
	asset        TEXT NOT NULL,
	amount       TEXT NOT NULL,
	memo         TEXT NOT NULL,
	reason       TEXT NOT NULL,
	seen_at      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS cursors (
	account TEXT PRIMARY KEY,
	cursor  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS usage_reports (
	order_id   TEXT NOT NULL,
	report_id  INTEGER NOT NULL,
	mb         INTEGER NOT NULL,
	amount     INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	state      TEXT NOT NULL,
	tx         TEXT NOT NULL DEFAULT '',
	envelope   TEXT NOT NULL DEFAULT '',
	expires    INTEGER NOT NULL DEFAULT 0,
	attempts   INTEGER NOT NULL DEFAULT 0,
	reason     TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (order_id, report_id)
);`

// Columns added after a table's first release. Adding them one by one keeps existing databases.
var addedColumns = []string{
	"orders ADD COLUMN paid_amount INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN state TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN supplier_order_id TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN iccid TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN lpa TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN refund_tx TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN refund_envelope TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN refund_expires INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN refund_attempts INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN fail_reason TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN kyc_account TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN payg_key TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN payg_account TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN payg_contract TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN payg_deposit INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN payg_price INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN payg_until INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN payg_close TEXT NOT NULL DEFAULT ''",
	"orders ADD COLUMN payg_charged INTEGER NOT NULL DEFAULT 0",
	"orders ADD COLUMN payg_refunded INTEGER NOT NULL DEFAULT 0",
	// Rows recorded before automatic refunds get these defaults and are never refunded.
	"unmatched_payments ADD COLUMN refund_state TEXT NOT NULL DEFAULT '" + StateNotRefunded + "'",
	"unmatched_payments ADD COLUMN refund_reason TEXT NOT NULL DEFAULT '" + NoRefundOld + "'",
	"unmatched_payments ADD COLUMN refund_tx TEXT NOT NULL DEFAULT ''",
	"unmatched_payments ADD COLUMN refund_envelope TEXT NOT NULL DEFAULT ''",
	"unmatched_payments ADD COLUMN refund_expires INTEGER NOT NULL DEFAULT 0",
	"unmatched_payments ADD COLUMN refund_attempts INTEGER NOT NULL DEFAULT 0",
}

const columns = `id, plan_id, amount, memo, created_at, expires_at, paid_tx, paid_from, paid_amount, state,
	supplier_order_id, iccid, lpa, refund_tx, refund_envelope, refund_expires, refund_attempts, fail_reason, kyc_account,
	payg_key, payg_account, payg_contract, payg_deposit, payg_price, payg_until, payg_close, payg_charged, payg_refunded`

// Open opens or creates the database at path and its schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; keeps confirmation transactions strictly serial
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	for _, c := range addedColumns {
		if _, err := db.Exec(`ALTER TABLE ` + c); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			db.Close()
			return nil, fmt.Errorf("add column %s: %w", c, err)
		}
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// DB is the underlying database, for packages that keep their own tables in it.
func (s *Store) DB() *sql.DB { return s.db }

// Create stores a new pending order. kycAccount is empty for plans that need no KYC.
func (s *Store) Create(ctx context.Context, planID, kycAccount string, amount int64, ttl time.Duration, now time.Time) (Order, error) {
	id := make([]byte, 16)
	rand.Read(id)
	o := Order{
		ID:         hex.EncodeToString(id),
		PlanID:     planID,
		KYCAccount: kycAccount,
		Amount:     amount,
		Memo:       NewMemo(),
		CreatedAt:  now.Truncate(time.Second),
		ExpiresAt:  now.Add(ttl).Truncate(time.Second),
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO orders (id, plan_id, amount, memo, created_at, expires_at, kyc_account) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		o.ID, o.PlanID, o.Amount, o.Memo, o.CreatedAt.Unix(), o.ExpiresAt.Unix(), o.KYCAccount)
	return o, err
}

// CreatePayg stores a new pending pay-as-you-go order for p. amount is the deposit.
func (s *Store) CreatePayg(ctx context.Context, planID string, p Payg, ttl time.Duration, now time.Time) (Order, error) {
	key := make([]byte, 32)
	rand.Read(key)
	p.Key, p.Until = hex.EncodeToString(key), p.Until.Truncate(time.Second)
	o, err := s.Create(ctx, planID, "", p.Deposit, ttl, now)
	if err != nil {
		return o, err
	}
	o.Payg = &p
	_, err = s.db.ExecContext(ctx, `UPDATE orders SET payg_key = ?, payg_account = ?, payg_contract = ?, payg_deposit = ?,
		payg_price = ?, payg_until = ? WHERE id = ?`, p.Key, p.Account, p.Contract, p.Deposit, p.PricePerMB, p.Until.Unix(), o.ID)
	return o, err
}

func (s *Store) Get(ctx context.Context, id string) (Order, error) {
	return get(ctx, s.db, "id", id)
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func get(ctx context.Context, q querier, column, value string) (Order, error) {
	o, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM orders WHERE `+column+` = ?`, value))
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrNotFound
	}
	return o, err
}

func scan(row interface{ Scan(...any) error }) (Order, error) {
	var o Order
	var created, expires int64
	var paidTx, paidFrom sql.NullString
	var p Payg
	var until int64
	err := row.Scan(&o.ID, &o.PlanID, &o.Amount, &o.Memo, &created, &expires, &paidTx, &paidFrom, &o.Paid, &o.State,
		&o.SupplierOrderID, &o.ICCID, &o.LPA, &o.RefundTx, &o.RefundEnvelope, &o.RefundExpires, &o.RefundAttempts, &o.Reason, &o.KYCAccount,
		&p.Key, &p.Account, &p.Contract, &p.Deposit, &p.PricePerMB, &until, &p.Close, &p.Charged, &p.Refunded)
	o.CreatedAt, o.ExpiresAt = time.Unix(created, 0), time.Unix(expires, 0)
	o.PaidTx, o.PaidFrom = paidTx.String, paidFrom.String
	if p.Key != "" {
		p.Until = time.Unix(until, 0)
		o.Payg = &p
	}
	return o, err
}

// Unfinished returns the paid orders that are neither fulfilled nor done refunding, and the
// pay-as-you-go orders that are active or closing, oldest first.
func (s *Store) Unfinished(ctx context.Context) ([]Order, error) {
	return s.list(ctx, `paid_tx IS NOT NULL AND state IN ('', ?, ?, ?)`, StateRefunding, StatusActive, StatusClosing)
}

// PendingPayg returns the pay-as-you-go orders without a confirmed deposit that expire after since.
func (s *Store) PendingPayg(ctx context.Context, since time.Time) ([]Order, error) {
	return s.list(ctx, `paid_tx IS NULL AND payg_key != '' AND expires_at > ?`, since.Unix())
}

func (s *Store) list(ctx context.Context, where string, args ...any) ([]Order, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM orders WHERE `+where+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Order
	for rows.Next() {
		o, err := scan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, o)
	}
	return list, rows.Err()
}

// Update stores the fulfilment fields of o, provided the order is still in state from.
func (s *Store) Update(ctx context.Context, o Order, from string) error {
	var p Payg
	if o.Payg != nil {
		p = *o.Payg
	}
	res, err := s.db.ExecContext(ctx, `UPDATE orders SET state = ?, supplier_order_id = ?, iccid = ?, lpa = ?,
		refund_tx = ?, refund_envelope = ?, refund_expires = ?, refund_attempts = ?, fail_reason = ?,
		payg_close = ?, payg_charged = ?, payg_refunded = ?
		WHERE id = ? AND state = ? AND paid_tx IS NOT NULL`,
		o.State, o.SupplierOrderID, o.ICCID, o.LPA, o.RefundTx, o.RefundEnvelope, o.RefundExpires, o.RefundAttempts, o.Reason,
		p.Close, p.Charged, p.Refunded, o.ID, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("order %s is not paid in state %q", o.ID, from)
	}
	return nil
}

// ConfirmDeposit records the transaction that opened the pay-as-you-go plan of order id, once.
// state is "" to fulfil the order, or StatusClosing with a CloseRejected reason to return the deposit.
func (s *Store) ConfirmDeposit(ctx context.Context, id, tx, user string, deposit int64, state, closeReason string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE orders SET paid_tx = ?, paid_from = ?, paid_amount = ?, state = ?, payg_close = ?
		WHERE id = ? AND paid_tx IS NULL AND payg_key != ''`, tx, user, deposit, state, closeReason, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("order %s is not a pay-as-you-go order waiting for its deposit", id)
	}
	return nil
}

// RequestClose asks the worker to close the active pay-as-you-go plan of order id. It reports
// whether the order was active.
func (s *Store) RequestClose(ctx context.Context, id, why string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE orders SET state = ?, payg_close = ? WHERE id = ? AND state = ? AND payg_key != ''`,
		StatusClosing, why, id, StatusActive)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Report is one simulated usage report of a pay-as-you-go order and its charge on the balance
// contract. Its charge transaction is stored before it is submitted, like a refund.
type Report struct {
	OrderID  string
	ID       int64 // the contract's report_id: 1, 2, ... per order
	MB       int64
	Amount   int64 // stroops; at most MB * price and the deposit's remainder
	At       time.Time
	State    string // StateCharging, StateCharged or StatusRefundFailed (never charged)
	Tx       string
	Envelope string
	Expires  int64
	Attempts int
	Reason   string
}

const (
	StateCharging = "charging"
	StateCharged  = "charged"
)

// AddReport stores the next usage report of order id, to be charged.
func (s *Store) AddReport(ctx context.Context, orderID string, mb, amount int64, now time.Time) (Report, error) {
	r := Report{OrderID: orderID, MB: mb, Amount: amount, At: now.Truncate(time.Second), State: StateCharging}
	err := s.db.QueryRowContext(ctx, `INSERT INTO usage_reports (order_id, report_id, mb, amount, created_at, state)
		SELECT ?, coalesce(max(report_id), 0) + 1, ?, ?, ?, ? FROM usage_reports WHERE order_id = ?
		RETURNING report_id`, orderID, mb, amount, r.At.Unix(), r.State, orderID).Scan(&r.ID)
	return r, err
}

// Reports returns the usage reports of order id, oldest first.
func (s *Store) Reports(ctx context.Context, orderID string) ([]Report, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT order_id, report_id, mb, amount, created_at, state, tx, envelope, expires, attempts, reason
		FROM usage_reports WHERE order_id = ? ORDER BY report_id`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Report
	for rows.Next() {
		var r Report
		var at int64
		if err := rows.Scan(&r.OrderID, &r.ID, &r.MB, &r.Amount, &at, &r.State, &r.Tx, &r.Envelope, &r.Expires, &r.Attempts, &r.Reason); err != nil {
			return nil, err
		}
		r.At = time.Unix(at, 0)
		list = append(list, r)
	}
	return list, rows.Err()
}

// UpdateReport stores the charge fields of r, provided it is still in state from.
func (s *Store) UpdateReport(ctx context.Context, r Report, from string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE usage_reports SET state = ?, amount = ?, tx = ?, envelope = ?, expires = ?, attempts = ?, reason = ?
		WHERE order_id = ? AND report_id = ? AND state = ?`, r.State, r.Amount, r.Tx, r.Envelope, r.Expires, r.Attempts, r.Reason, r.OrderID, r.ID, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("usage report %s/%d is not in state %q", r.OrderID, r.ID, from)
	}
	return nil
}

// Cursor returns the stored Horizon paging token for account, or "" if none.
func (s *Store) Cursor(ctx context.Context, account string) (string, error) {
	var cursor string
	err := s.db.QueryRowContext(ctx, `SELECT cursor FROM cursors WHERE account = ?`, account).Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return cursor, err
}

func (s *Store) SaveCursor(ctx context.Context, account, cursor string) error {
	return saveCursor(ctx, s.db, account, cursor)
}

func saveCursor(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, account, cursor string) error {
	_, err := db.ExecContext(ctx,
		`INSERT INTO cursors (account, cursor) VALUES (?, ?) ON CONFLICT (account) DO UPDATE SET cursor = excluded.cursor`,
		account, cursor)
	return err
}

// Unmatched is a row of the unmatched_payments table.
type Unmatched struct {
	OperationID, TxHash, From, Asset, Amount, Memo, Reason string

	// Its refund, with the same meaning as an order's.
	RefundState    string // StateRefunding, StatusRefunded, StatusRefundFailed or StateNotRefunded
	RefundTx       string
	RefundEnvelope string
	RefundExpires  int64
	RefundAttempts int
	RefundReason   string // why it is not refunded, or why the refund failed
}

// Unmatched returns all unmatched payments, oldest first.
func (s *Store) Unmatched(ctx context.Context) ([]Unmatched, error) {
	return s.unmatched(ctx, `1`)
}

// Refunding returns the unmatched payments whose refund is not done, oldest first.
func (s *Store) Refunding(ctx context.Context) ([]Unmatched, error) {
	return s.unmatched(ctx, `refund_state = ?`, StateRefunding)
}

func (s *Store) unmatched(ctx context.Context, where string, args ...any) ([]Unmatched, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT operation_id, tx_hash, from_account, asset, amount, memo, reason,
		refund_state, refund_tx, refund_envelope, refund_expires, refund_attempts, refund_reason
		FROM unmatched_payments WHERE `+where+` ORDER BY seen_at, operation_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Unmatched
	for rows.Next() {
		var u Unmatched
		if err := rows.Scan(&u.OperationID, &u.TxHash, &u.From, &u.Asset, &u.Amount, &u.Memo, &u.Reason,
			&u.RefundState, &u.RefundTx, &u.RefundEnvelope, &u.RefundExpires, &u.RefundAttempts, &u.RefundReason); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

// UpdateRefund stores the refund fields of u, provided its refund is still in state from.
func (s *Store) UpdateRefund(ctx context.Context, u Unmatched, from string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE unmatched_payments SET refund_state = ?, refund_tx = ?, refund_envelope = ?,
		refund_expires = ?, refund_attempts = ?, refund_reason = ? WHERE operation_id = ? AND refund_state = ?`,
		u.RefundState, u.RefundTx, u.RefundEnvelope, u.RefundExpires, u.RefundAttempts, u.RefundReason, u.OperationID, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("unmatched payment %s is not in refund state %q", u.OperationID, from)
	}
	return nil
}

// Apply records one payment operation seen on merchant's account and moves the cursor past
// it, atomically. p is nil for operations that are not payments. It returns the confirmed
// order id, or the reason the payment did not match; both are empty for skipped operations.
// An unmatched payment is stored as to be refunded unless NoRefund(p, merchant, minRefund)
// gives a reason. Applying the same operation twice changes nothing.
func (s *Store) Apply(ctx context.Context, merchant string, minRefund int64, p *Payment, cursor string) (orderID, reason string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()

	var done int
	if p != nil {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM orders WHERE paid_op = ?`, p.OperationID).Scan(&done)
		if err != nil {
			return "", "", err
		}
	}
	if p != nil && done == 0 {
		var order *Order
		if p.MemoType == "text" && p.Memo != "" {
			o, err := get(ctx, tx, "memo", p.Memo)
			if err == nil {
				order = &o
			} else if !errors.Is(err, ErrNotFound) {
				return "", "", err
			}
		}
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM orders WHERE paid_tx = ?`, p.TxHash).Scan(&used); err != nil {
			return "", "", err
		}
		reason = Match(*p, merchant, order, used > 0)
		switch reason {
		case "":
			orderID = order.ID
			// The UNIQUE paid_tx and paid_op columns stop a payment from confirming twice.
			res, err := tx.ExecContext(ctx, `UPDATE orders SET paid_tx = ?, paid_op = ?, paid_from = ?, paid_amount = ? WHERE id = ? AND paid_tx IS NULL`,
				p.TxHash, p.OperationID, p.From, p.Amount, order.ID)
			if err != nil {
				return "", "", err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return "", "", fmt.Errorf("order %s changed while confirming", order.ID)
			}
		case ReasonNotToMerchant:
			reason = "" // outgoing; not ours to refund
		default:
			state, why := StateRefunding, NoRefund(*p, merchant, minRefund)
			if why != "" {
				state = StateNotRefunded
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO unmatched_payments (operation_id, tx_hash, from_account, asset, amount, memo, reason, seen_at,
				 refund_state, refund_reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.OperationID, p.TxHash, p.From, p.Asset(), FormatAmount(p.Amount), p.Memo, reason, time.Now().Unix(),
				state, why); err != nil {
				return "", "", err
			}
		}
	}
	if err := saveCursor(ctx, tx, merchant, cursor); err != nil {
		return "", "", err
	}
	return orderID, reason, tx.Commit()
}
