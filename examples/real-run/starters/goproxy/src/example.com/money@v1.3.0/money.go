// Package money handles sums of money in cents.
package money

import (
	"fmt"
	"strconv"
	"strings"
)

// Amount is a sum of money in cents.
type Amount int64

// FromCents makes an Amount.
func FromCents(c int64) Amount { return Amount(c) }

// Parse reads "12.34", "-5", "0.5" (at most two decimals).
func Parse(s string) (Amount, error) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	whole, frac, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	if len(frac) > 2 {
		return 0, fmt.Errorf("money: too many decimals in %q", s)
	}
	frac += strings.Repeat("0", 2-len(frac))
	if whole == "" {
		whole = "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("money: %q: %w", s, err)
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("money: %q: %w", s, err)
	}
	a := Amount(w*100 + f)
	if neg {
		a = -a
	}
	return a, nil
}

// String formats the amount with two decimals, as "-12.34".
func (a Amount) String() string {
	sign := ""
	if a < 0 {
		sign = "-"
	}
	v := abs(int64(a))
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// Allocate splits a into n parts that differ by at most one cent and add
// up to a; the first parts get the extra cents.
func Allocate(a Amount, n int) []Amount {
	if n <= 0 {
		return nil
	}
	parts := make([]Amount, n)
	base, rest := int64(a)/int64(n), int64(a)%int64(n)
	for i := range parts {
		parts[i] = Amount(base)
		if int64(i) < abs(rest) {
			if rest < 0 {
				parts[i]--
			} else {
				parts[i]++
			}
		}
	}
	return parts
}

// Sum adds amounts.
func Sum(as ...Amount) Amount {
	var t Amount
	for _, a := range as {
		t += a
	}
	return t
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
