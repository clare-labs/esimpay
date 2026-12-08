// Package supplier is what eSIM Pay needs from an eSIM supplier. Until we have supplier
// credentials, New returns a fixed in-memory catalogue.
package supplier

import (
	"context"
	"slices"
)

type Plan struct {
	ID             string
	Country        string // ISO 3166-1 alpha-2
	CountryName    string
	DataMB         int
	ValidityDays   int
	WholesaleCents int64 // USD
	KYCRequired    bool
}

type Supplier interface {
	Plans(ctx context.Context) ([]Plan, error)
}

// New returns the supplier to use. shortcut: always the fake; switch to the real adapter once we have credentials.
func New() Supplier { return fake{} }

type fake struct{}

func (fake) Plans(context.Context) ([]Plan, error) { return slices.Clone(catalogue), nil }

var catalogue = []Plan{
	{"jp-1gb-7d", "JP", "Japan", 1024, 7, 450, false},
	{"jp-5gb-15d", "JP", "Japan", 5120, 15, 1299, false},
	{"jp-20gb-30d", "JP", "Japan", 20480, 30, 3150, true},
	{"kr-3gb-10d", "KR", "South Korea", 3072, 10, 799, false},
	{"kr-10gb-30d", "KR", "South Korea", 10240, 30, 1875, true},
	{"vn-2gb-7d", "VN", "Vietnam", 2048, 7, 333, false},
	{"vn-10gb-30d", "VN", "Vietnam", 10240, 30, 1101, false},
	{"th-3gb-8d", "TH", "Thailand", 3072, 8, 599, false},
	{"th-15gb-30d", "TH", "Thailand", 15360, 30, 1649, false},
}
