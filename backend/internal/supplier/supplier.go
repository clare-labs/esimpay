// Package supplier is what eSIM Pay needs from an eSIM supplier. Until we have supplier
// credentials, New returns a fixed in-memory catalogue.
package supplier

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

type Plan struct {
	ID             string
	Country        string // ISO 3166-1 alpha-2
	CountryName    string
	DataMB         int
	ValidityDays   int
	WholesaleCents int64 // USD
	KYCRequired    bool
	Payg           *Payg // set for pay-as-you-go plans, which have no fixed data or price
}

// Payg are the terms of a pay-as-you-go plan: data is paid per MB from a prepaid deposit.
type Payg struct {
	WholesaleMicroUSDPerMB int64 // millionths of a USD
	DepositCents           int64 // USD; what the user prepays and gets back unused
}

// Order is a placed supplier order: the eSIM and how to install it.
type Order struct {
	ID    string // the supplier's order id
	ICCID string
	LPA   string // eSIM QR content: LPA:1$<SM-DP+ address>$<activation code>
}

// ErrPermanent marks a supplier error that retrying cannot fix. Errors that do not wrap it are temporary.
var ErrPermanent = errors.New("permanent supplier error")

type Supplier interface {
	Plans(ctx context.Context) ([]Plan, error)
	// Order places an order for one eSIM of the plan. Calling it again with the same ref
	// returns the first order instead of placing another.
	Order(ctx context.Context, planID, ref string) (Order, error)
}

// New returns the supplier to use. shortcut: always the fake; switch to the real adapter once we have credentials.
// FAKE_SUPPLIER_FAIL_PLANS (comma-separated plan ids) makes orders for those plans fail permanently.
func New() Supplier {
	return fake{fail: strings.FieldsFunc(os.Getenv("FAKE_SUPPLIER_FAIL_PLANS"), func(r rune) bool { return r == ',' || r == ' ' })}
}

type fake struct{ fail []string }

func (fake) Plans(context.Context) ([]Plan, error) { return slices.Clone(catalogue), nil }

func (f fake) Order(_ context.Context, planID, ref string) (Order, error) {
	if !slices.ContainsFunc(catalogue, func(p Plan) bool { return p.ID == planID }) {
		return Order{}, fmt.Errorf("%w: unknown plan %q", ErrPermanent, planID)
	}
	if slices.Contains(f.fail, planID) {
		return Order{}, fmt.Errorf("%w: plan %s is out of stock (FAKE_SUPPLIER_FAIL_PLANS)", ErrPermanent, planID)
	}
	// Derived from ref, so a repeated ref returns the same order, also after a restart.
	h := sha256.Sum256([]byte("fake-supplier:" + ref))
	return Order{
		ID:    "FS-" + strings.ToUpper(hex.EncodeToString(h[:6])),
		ICCID: fmt.Sprintf("8901000%013d", binary.BigEndian.Uint64(h[6:14])%1e13),
		LPA:   "LPA:1$smdp.fake-supplier.test$" + strings.ToUpper(hex.EncodeToString(h[14:30])),
	}, nil
}

var catalogue = []Plan{
	{"jp-1gb-7d", "JP", "Japan", 1024, 7, 450, false, nil},
	{"jp-5gb-15d", "JP", "Japan", 5120, 15, 1299, false, nil},
	{"jp-20gb-30d", "JP", "Japan", 20480, 30, 3150, true, nil},
	{"kr-3gb-10d", "KR", "South Korea", 3072, 10, 799, false, nil},
	{"kr-10gb-30d", "KR", "South Korea", 10240, 30, 1875, true, nil},
	{"vn-2gb-7d", "VN", "Vietnam", 2048, 7, 333, false, nil},
	{"vn-10gb-30d", "VN", "Vietnam", 10240, 30, 1101, false, nil},
	{"th-3gb-8d", "TH", "Thailand", 3072, 8, 599, false, nil},
	{"th-15gb-30d", "TH", "Thailand", 15360, 30, 1649, false, nil},
	{"jp-payg-30d", "JP", "Japan", 0, 30, 0, false, &Payg{WholesaleMicroUSDPerMB: 3500, DepositCents: 1000}},
	{"th-payg-15d", "TH", "Thailand", 0, 15, 0, false, &Payg{WholesaleMicroUSDPerMB: 2500, DepositCents: 500}},
	{"vn-payg-15d", "VN", "Vietnam", 0, 15, 0, false, &Payg{WholesaleMicroUSDPerMB: 2000, DepositCents: 500}},
}
