// Package textfmt lays out plain-text tables for terminals and emails.
package textfmt

import (
	"strings"
	"unicode/utf8"
)

// Table is a plain-text table: columns separated by two spaces, the
// header underlined with dashes. Build it with NewTable and Row.
type Table struct {
	header []string
	rows   [][]string
	right  map[int]bool
}

// NewTable starts a table with these column headers.
func NewTable(header ...string) *Table {
	return &Table{header: header, right: map[int]bool{}}
}

// Row adds a row. Missing cells are empty; extra cells are dropped.
func (t *Table) Row(cells ...string) *Table {
	row := make([]string, len(t.header))
	copy(row, cells)
	t.rows = append(t.rows, row)
	return t
}

// AlignRight right-aligns column col (0-based), header included. Use it
// for numbers.
func (t *Table) AlignRight(col int) *Table {
	t.right[col] = true
	return t
}

// String lays the table out.
func (t *Table) String() string {
	widths := make([]int, len(t.header))
	for _, r := range append([][]string{t.header}, t.rows...) {
		for i, c := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	line := func(cells []string, pad bool) {
		parts := make([]string, len(cells))
		for i, c := range cells {
			if pad && t.right[i] {
				parts[i] = PadLeft(c, widths[i])
			} else {
				parts[i] = PadRight(c, widths[i])
			}
		}
		b.WriteString(strings.TrimRight(strings.Join(parts, "  "), " "))
		b.WriteByte('\n')
	}
	line(t.header, true)
	dashes := make([]string, len(t.header))
	for i := range dashes {
		dashes[i] = strings.Repeat("-", widths[i])
	}
	line(dashes, false)
	for _, r := range t.rows {
		line(r, true)
	}
	return b.String()
}

// PadRight pads s with spaces to w runes.
func PadRight(s string, w int) string {
	if n := utf8.RuneCountInString(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// PadLeft pads s with spaces on the left to w runes.
func PadLeft(s string, w int) string {
	if n := utf8.RuneCountInString(s); n < w {
		return strings.Repeat(" ", w-n) + s
	}
	return s
}
