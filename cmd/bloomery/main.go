// Command bloomery is the single binary for the Bloomery server, runner, CLI and dev environment.
package main

import (
	"fmt"
	"os"
	// Schedules name IANA time zones (ADR 0036); embed the database so
	// every replica resolves them alike, even in images without zoneinfo.
	_ "time/tzdata"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
