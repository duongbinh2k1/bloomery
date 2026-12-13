package ledger

import (
	"fmt"
	"sort"

	"example.com/money"
)

// Transfer is one payment that settles the ledger: From pays To.
type Transfer struct {
	From, To string
	Amount   money.Amount
}

func (t Transfer) String() string {
	return fmt.Sprintf("%s pays %s %s", t.From, t.To, t.Amount)
}

// Settle lists the payments that bring every balance to zero. The largest
// debt is paid to the largest credit first, so n accounts settle in at
// most n-1 payments; ties go in alphabetical order of account. Balances
// that do not sum to zero (an entry is missing) are an error.
func Settle(l *Ledger) ([]Transfer, error) {
	type balance struct {
		account string
		amount  money.Amount
	}
	var debtors, creditors []balance
	var total money.Amount
	for _, a := range l.Accounts() {
		b := l.Balance(a)
		total += b
		switch {
		case b < 0:
			debtors = append(debtors, balance{a, -b})
		case b > 0:
			creditors = append(creditors, balance{a, b})
		}
	}
	if total != 0 {
		return nil, fmt.Errorf("balances sum to %s, not zero", total)
	}
	largestFirst := func(s []balance) {
		sort.SliceStable(s, func(i, j int) bool { return s[i].amount > s[j].amount })
	}
	largestFirst(debtors)
	largestFirst(creditors)
	var out []Transfer
	for len(debtors) > 0 && len(creditors) > 0 {
		d, c := &debtors[0], &creditors[0]
		amount := min(d.amount, c.amount)
		out = append(out, Transfer{From: d.account, To: c.account, Amount: amount})
		d.amount -= amount
		c.amount -= amount
		if d.amount == 0 {
			debtors = debtors[1:]
		}
		if c.amount == 0 {
			creditors = creditors[1:]
		}
	}
	return out, nil
}
