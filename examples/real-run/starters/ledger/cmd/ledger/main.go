// Command ledger prints each account's balance from a CSV file.
//
//	ledger [-v] expenses.csv
//
// -v logs what it reads to standard error.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"example.com/ledger"
)

// debug logs only with -v.
var debug = log.New(os.Stderr, "ledger: debug: ", 0)

func main() {
	verbose := flag.Bool("v", false, "log what the command reads")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, "usage: ledger [-v] FILE.csv") }
	flag.Parse()
	log.SetFlags(0)
	log.SetPrefix("ledger: ")
	if !*verbose {
		debug.SetOutput(io.Discard)
	}
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0)); err != nil {
		log.Fatal(err)
	}
}

func run(path string) error {
	debug.Printf("reading %s", path)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := ledger.ParseCSV(f)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	l := ledger.New(entries...)
	debug.Printf("read %d entries for %d accounts", len(entries), len(l.Accounts()))
	fmt.Print(ledger.Balances(l))
	return nil
}
