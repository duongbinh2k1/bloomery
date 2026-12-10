//go:build integration

package audit

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

func openStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	ctx := context.Background()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	return st, url
}

func TestAppendAndVerify(t *testing.T) {
	ctx := context.Background()
	st, url := openStore(t)
	orgA := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	orgB := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	now := time.Date(2026, 12, 10, 1, 2, 3, 456789123, time.UTC)

	for i := range 5 {
		for _, org := range []pgtype.UUID{orgA, orgB} {
			err := st.InTx(ctx, func(q *db.Queries) error {
				data, _ := json.Marshal(map[string]any{"i": i, "nested": map[string]any{"z": 1, "a": "x"}})
				_, err := Append(ctx, q, Entry{OrgID: org, Time: now.Add(time.Duration(i) * time.Second),
					Actor: "alice", Action: "resource.apply", Target: "Unit org/a", Data: data})
				return err
			})
			require.NoError(t, err)
		}
	}

	res, err := Verify(ctx, st.Queries(), orgA)
	require.NoError(t, err)
	require.EqualValues(t, 5, res.Entries)

	// Tampering with one entry's data is detected at that entry.
	var victim int64
	require.NoError(t, st.InTx(ctx, func(q *db.Queries) error {
		rows, err := q.ListAudit(ctx, db.ListAuditParams{OrgID: orgB, ID: 0, Limit: 10})
		victim = rows[2].ID
		return err
	}))
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `UPDATE audit_log SET data = '{"i": 99}' WHERE id = $1`, victim)
	require.NoError(t, err)
	require.NoError(t, conn.Close(ctx))

	_, err = Verify(ctx, st.Queries(), orgB)
	var ce *ChainError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, victim, ce.ID)

	// Org A's chain is unaffected.
	_, err = Verify(ctx, st.Queries(), orgA)
	require.NoError(t, err)
}

func TestConcurrentAppendsKeepOneChain(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	org := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	const n = 20
	errs := make(chan error, n)
	for i := range n {
		go func() {
			errs <- st.InTx(ctx, func(q *db.Queries) error {
				_, err := Append(ctx, q, Entry{OrgID: org, Time: time.Now(), Actor: "a", Action: "x", Target: "t",
					Data: json.RawMessage(`{"i":` + string(rune('0'+i%10)) + `}`)})
				return err
			})
		}()
	}
	for range n {
		require.NoError(t, <-errs)
	}
	res, err := Verify(ctx, st.Queries(), org)
	require.NoError(t, err)
	require.EqualValues(t, n, res.Entries)
}
