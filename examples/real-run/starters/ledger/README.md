# ledger

Shared team expenses: read who paid what from a CSV file and print what
each person owes (negative) or is owed (positive).

```
$ go run ./cmd/ledger testdata/sample.csv
Account  Balance
-------  -------
ana        42.50
ben        -0.50
chi       -42.00
```

## Layout

- `ledger.go`: `Ledger`, balances per account.
- `parse.go`: CSV input (`date,account,memo,amount`).
- `report.go`: the balances table.
- `settle.go`: the payments that settle every balance.
- `cache.go`: balances computed once per account.
- `cmd/ledger`: the command (`-v` logs what it reads).

## Dependencies

Two internal modules, served by the company's Go module proxy:

- `example.com/money`: amounts in cents, parsing and formatting.
- `example.com/textfmt`: plain-text tables.

## Checks

```bash
go vet ./...
go test ./...
go mod tidy -diff
```
