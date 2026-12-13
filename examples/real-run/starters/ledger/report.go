package ledger

import (
	"strings"

	"example.com/money"
	"example.com/textfmt"
)

// Balances is a table of each account's balance, amounts right-aligned.
func Balances(l *Ledger) string {
	accounts := l.Accounts()
	amounts := make([]string, len(accounts))
	width := len("Balance")
	for i, a := range accounts {
		amounts[i] = formatAmount(l.Balance(a))
		width = max(width, len(amounts[i]))
	}
	rows := [][]string{{"Account", padLeft("Balance", width)}}
	for i, a := range accounts {
		rows = append(rows, []string{a, padLeft(amounts[i], width)})
	}
	return textfmt.Table(rows)
}

// formatAmount works around money v1.2.0, whose String drops the sign of
// amounts between -1.00 and 0 (-0.50 prints as "0.50").
func formatAmount(a money.Amount) string {
	s := a.String()
	if a < 0 && !strings.HasPrefix(s, "-") {
		return "-" + s
	}
	return s
}

func padLeft(s string, w int) string {
	if len(s) < w {
		return strings.Repeat(" ", w-len(s)) + s
	}
	return s
}
