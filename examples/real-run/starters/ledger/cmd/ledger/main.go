// Command ledger prints each account's balance from a CSV file.
//
//	ledger expenses.csv
package main

import (
	"fmt"
	"os"

	"example.com/ledger"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: ledger FILE.csv")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "ledger:", err)
		os.Exit(1)
	}
}

func run(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := ledger.ParseCSV(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	fmt.Print(ledger.Balances(ledger.New(entries...)))
	return nil
}
