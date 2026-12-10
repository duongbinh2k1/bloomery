// Package pgtest starts an embedded PostgreSQL for integration tests.
package pgtest

import (
	"testing"

	"github.com/duongbinh2k1/bloomery/internal/devenv"
)

// Start runs a fresh embedded PostgreSQL in a temp dir and stops it when the test ends.
// It returns the connection URL.
func Start(t testing.TB) string {
	t.Helper()
	pg, err := devenv.StartPostgres(t.Context(), devenv.PostgresOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("start embedded postgres: %v", err)
	}
	t.Cleanup(func() {
		if err := pg.Stop(); err != nil {
			t.Errorf("stop embedded postgres: %v", err)
		}
	})
	return pg.URL()
}
