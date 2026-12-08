// Package kyc implements the SEP-12 customer API for natural persons, with SEP-9 field names.
// https://github.com/stellar/stellar-protocol/blob/master/ecosystem/sep-0012.md
//
// Phase 1 has no identity-verification vendor: a customer is ACCEPTED as soon as every
// required field has been provided and passed the format checks below. Nothing checks that
// the identity is real.
package kyc

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"
)

const (
	StatusAccepted  = "ACCEPTED"
	StatusNeedsInfo = "NEEDS_INFO"
)

type Field struct {
	Name        string
	Description string
	Type        string // SEP-12: string, binary, number or date
	Choices     []string
	max         int // longest accepted value, in characters
}

// Fields are the SEP-9 fields required for acceptance, in display order. They are also the
// table's columns.
var Fields = []Field{
	{"first_name", "Given or first name", "string", nil, 100},
	{"last_name", "Family or last name", "string", nil, 100},
	{"birth_date", "Date of birth, ISO 8601 (YYYY-MM-DD); at least 18 years ago", "date", nil, 10},
	{"email_address", "Email address", "string", nil, 254},
	{"address_country_code", "Country of current address, ISO 3166-1 alpha-3 (e.g. VNM)", "string", nil, 3},
	{"id_type", "Type of government-issued ID", "string", []string{"passport", "drivers_license", "id_card"}, 20},
	{"id_number", "Passport or ID number", "string", nil, 64},
}

// BinaryFields are the SEP-9 document fields. Uploads are out of scope, so they are refused.
var BinaryFields = []string{"photo_id_front", "photo_id_back", "notary_approval_of_photo_id",
	"photo_proof_residence", "proof_of_income", "proof_of_liveness",
	"organization.photo_incorporation_doc", "organization.photo_proof_address"}

// Validate returns why value is not acceptable for the field, or nil.
func (f Field) Validate(value string, now time.Time) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must not be empty", f.Name)
	}
	if n := len([]rune(value)); n > f.max {
		return fmt.Errorf("%s must be at most %d characters", f.Name, f.max)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("%s must not contain control characters", f.Name)
	}
	switch f.Name {
	case "birth_date":
		d, err := time.Parse(time.DateOnly, value)
		if err != nil {
			return errors.New("birth_date must be an ISO 8601 date like 1990-04-23")
		}
		today := now.UTC().Truncate(24 * time.Hour)
		if d.After(today) {
			return errors.New("birth_date must not be in the future")
		}
		if d.After(today.AddDate(-18, 0, 0)) {
			return errors.New("birth_date must be at least 18 years ago")
		}
	case "email_address":
		a, err := mail.ParseAddress(value)
		if err != nil || a.Address != value || !strings.Contains(value[strings.LastIndex(value, "@"):], ".") {
			return errors.New("email_address must be a plain address like name@example.com")
		}
	case "address_country_code":
		// shortcut: checks the alpha-3 format, not the ISO code list; add the list if a supplier needs it.
		if len(value) != 3 || strings.IndexFunc(value, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 {
			return errors.New("address_country_code must be an ISO 3166-1 alpha-3 code in capitals, like VNM")
		}
	case "id_number":
		if strings.IndexFunc(value, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == ' ')
		}) >= 0 {
			return errors.New("id_number may contain only letters, digits, spaces and hyphens")
		}
	}
	if f.Choices != nil && !contains(f.Choices, value) {
		return fmt.Errorf("%s must be one of %s", f.Name, strings.Join(f.Choices, ", "))
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func field(name string) (Field, bool) {
	for _, f := range Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// Customer is the stored identity of one Stellar account.
type Customer struct {
	ID      string
	Account string
	Values  map[string]string // provided fields only
}

func (c Customer) Status() string {
	for _, f := range Fields {
		if c.Values[f.Name] == "" {
			return StatusNeedsInfo
		}
	}
	return StatusAccepted
}

var ErrNotFound = errors.New("customer not found")

type Store struct{ db *sql.DB }

// NewStore creates the kyc_customers table in db if needed.
func NewStore(db *sql.DB) (*Store, error) {
	cols := ""
	for _, f := range Fields {
		cols += ",\n\t" + f.Name + " TEXT NOT NULL DEFAULT ''"
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS kyc_customers (
	account    TEXT PRIMARY KEY,
	id         TEXT NOT NULL UNIQUE,
	updated_at INTEGER NOT NULL` + cols + `
)`)
	if err != nil {
		return nil, fmt.Errorf("create kyc_customers: %w", err)
	}
	return &Store{db}, nil
}

func names() string {
	var s []string
	for _, f := range Fields {
		s = append(s, f.Name)
	}
	return strings.Join(s, ", ")
}

func (s *Store) Get(ctx context.Context, account string) (Customer, error) {
	c := Customer{Account: account, Values: map[string]string{}}
	values := make([]string, len(Fields))
	dest := []any{&c.ID}
	for i := range values {
		dest = append(dest, &values[i])
	}
	err := s.db.QueryRowContext(ctx, `SELECT id, `+names()+` FROM kyc_customers WHERE account = ?`, account).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	for i, v := range values {
		if v != "" {
			c.Values[Fields[i].Name] = v
		}
	}
	return c, err
}

// Merge stores values, which must already be validated, over the account's earlier ones and
// returns the customer id.
func (s *Store) Merge(ctx context.Context, account string, values map[string]string, now time.Time) (string, error) {
	b := make([]byte, 16)
	rand.Read(b)
	cols, marks, sets := "account, id, updated_at", "?, ?, ?", "updated_at = excluded.updated_at"
	args := []any{account, hex.EncodeToString(b), now.Unix()}
	for _, f := range Fields { // fixed column names only; values are bound
		if v, ok := values[f.Name]; ok {
			cols += ", " + f.Name
			marks += ", ?"
			sets += ", " + f.Name + " = excluded." + f.Name
			args = append(args, v)
		}
	}
	var id string
	err := s.db.QueryRowContext(ctx, `INSERT INTO kyc_customers (`+cols+`) VALUES (`+marks+`)
		ON CONFLICT (account) DO UPDATE SET `+sets+` RETURNING id`, args...).Scan(&id)
	return id, err
}

// Delete removes all stored data of account.
func (s *Store) Delete(ctx context.Context, account string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM kyc_customers WHERE account = ?`, account)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
