// Package textfmt lays out plain-text tables for terminals and emails.
package textfmt

import (
	"strings"
	"unicode/utf8"
)

// Table lays out rows in columns separated by two spaces. The first row
// is the header, underlined with dashes. Cells are left-aligned.
func Table(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	widths := map[int]int{}
	for _, r := range rows {
		for i, c := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	line := func(cells []string) {
		parts := make([]string, len(cells))
		for i, c := range cells {
			parts[i] = PadRight(c, widths[i])
		}
		b.WriteString(strings.TrimRight(strings.Join(parts, "  "), " "))
		b.WriteByte('\n')
	}
	line(rows[0])
	dashes := make([]string, len(rows[0]))
	for i := range dashes {
		dashes[i] = strings.Repeat("-", widths[i])
	}
	line(dashes)
	for _, r := range rows[1:] {
		line(r)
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
