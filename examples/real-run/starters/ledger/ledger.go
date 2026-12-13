// Package ledger keeps a team's shared expenses: who paid what, and what
// each account owes or is owed.
package ledger

import (
	"sort"

	"example.com/money"
)

// Entry is one line of the ledger: an amount paid into (positive) or out
// of (negative) an account.
type Entry struct {
	Date    string // YYYY-MM-DD
	Account string
	Memo    string
	Amount  money.Amount
}

// Ledger is a list of entries.
type Ledger struct {
	entries []Entry
}

// New makes a ledger from entries.
func New(entries ...Entry) *Ledger {
	return &Ledger{entries: append([]Entry(nil), entries...)}
}

// Add appends an entry.
func (l *Ledger) Add(e Entry) { l.entries = append(l.entries, e) }

// Entries returns a copy of the entries in the order they were added.
func (l *Ledger) Entries() []Entry { return append([]Entry(nil), l.entries...) }

// Balance is the sum of an account's entries.
func (l *Ledger) Balance(account string) money.Amount {
	var amounts []money.Amount
	for _, e := range l.entries {
		if e.Account == account {
			amounts = append(amounts, e.Amount)
		}
	}
	return money.Sum(amounts...)
}

// Accounts lists the accounts in alphabetical order.
func (l *Ledger) Accounts() []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range l.entries {
		if !seen[e.Account] {
			seen[e.Account] = true
			out = append(out, e.Account)
		}
	}
	sort.Strings(out)
	return out
}
