package supplier

import (
	"context"
	"errors"
	"regexp"
	"testing"
)

func TestFakeOrder(t *testing.T) {
	t.Setenv("FAKE_SUPPLIER_FAIL_PLANS", "kr-3gb-10d, vn-2gb-7d")
	s, ctx := New(), context.Background()
	a, err := s.Order(ctx, "jp-1gb-7d", "order-a")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^LPA:1\$[^$]+\$[^$]+$`).MatchString(a.LPA) || !regexp.MustCompile(`^89\d{18}$`).MatchString(a.ICCID) || a.ID == "" {
		t.Errorf("order = %+v", a)
	}
	if again, _ := New().Order(ctx, "jp-1gb-7d", "order-a"); again != a {
		t.Errorf("same reference gave %+v, then %+v", a, again)
	}
	if b, _ := s.Order(ctx, "jp-1gb-7d", "order-b"); b.ID == a.ID || b.ICCID == a.ICCID || b.LPA == a.LPA {
		t.Errorf("two references share an eSIM: %+v, %+v", a, b)
	}
	for _, plan := range []string{"kr-3gb-10d", "vn-2gb-7d", "no-such-plan"} {
		if _, err := s.Order(ctx, plan, "order-c"); !errors.Is(err, ErrPermanent) {
			t.Errorf("%s: err = %v, want permanent", plan, err)
		}
	}
}
