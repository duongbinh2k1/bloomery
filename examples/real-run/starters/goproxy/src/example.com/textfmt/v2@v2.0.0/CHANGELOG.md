# Changelog

## v2.0.0

Breaking: import `example.com/textfmt/v2`.

- `Table(rows [][]string) string` is gone. Build a table with
  `NewTable(header...)`, add rows with `Row(cells...)` and call `String()`.
  The layout is the same as v1's.
- `AlignRight(col)` right-aligns a column, header included, so callers no
  longer pad numbers themselves.

Migrating:

```go
// v1
out := textfmt.Table(append([][]string{{"Name", "Total"}}, rows...))

// v2
t := textfmt.NewTable("Name", "Total").AlignRight(1)
for _, r := range rows {
	t.Row(r...)
}
out := t.String()
```

## v1.1.0

- `PadLeft`.

## v1.0.0

- `Table` and `PadRight`.
