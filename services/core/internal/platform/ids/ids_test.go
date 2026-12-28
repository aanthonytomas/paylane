package ids

import (
	"strings"
	"testing"
	"time"
)

func TestNewIsValidAndPrefixed(t *testing.T) {
	id := New("pay")
	if !strings.HasPrefix(id, "pay_") || len(id) != len("pay_")+26 {
		t.Fatalf("unexpected id %q", id)
	}
	if !Valid("pay", id) {
		t.Fatalf("Valid(pay, %q) = false", id)
	}
	if Valid("ref", id) {
		t.Fatalf("Valid(ref, %q) = true, want false", id)
	}
}

func TestIDsSortByTime(t *testing.T) {
	base := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	a := newAt("pay", base)
	b := newAt("pay", base.Add(time.Millisecond))
	if a[4:14] >= b[4:14] {
		t.Fatalf("time part not increasing: %s then %s", a, b)
	}
}

func TestIDsAreUnique(t *testing.T) {
	seen := make(map[string]bool, 10000)
	for range 10000 {
		id := New("evt")
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
	}
}

func TestValidRejectsMalformed(t *testing.T) {
	for _, id := range []string{"", "pay", "pay_", "PAY_0123456789abcdefghjkmnpq", "pay_0123456789abcdefghjkmnpi", "pay_short"} {
		if Valid("pay", id) {
			t.Errorf("Valid(pay, %q) = true", id)
		}
	}
}

func TestNewPanicsOnBadPrefix(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	New("Bad-Prefix")
}
