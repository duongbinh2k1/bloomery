//go:build integration

package audit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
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
	// The append-only trigger stops even the owner; a superuser can switch
	// triggers off for the session (M5 DoD 2: the chain still shows it).
	_, err = conn.Exec(ctx, `UPDATE audit_log SET data = '{"i": 99}' WHERE id = $1`, victim)
	require.ErrorContains(t, err, "audit_log is append-only")
	_, err = conn.Exec(ctx, `SET session_replication_role = replica`)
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

type edSigner struct{ key ed25519.PrivateKey }

func (s edSigner) KeyID() string {
	id, _ := evidence.KeyID(s.key.Public())
	return id
}
func (s edSigner) Sign(_ context.Context, p []byte) ([]byte, error) {
	return ed25519.Sign(s.key, p), nil
}

func appendN(t *testing.T, st *store.Store, org pgtype.UUID, n int) {
	t.Helper()
	for i := range n {
		require.NoError(t, st.InTx(context.Background(), func(q *db.Queries) error {
			_, err := Append(context.Background(), q, Entry{OrgID: org, Time: time.Now(), Actor: "a", Action: "x", Target: "t",
				Data: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i))})
			return err
		}))
	}
}

func TestCheckpointsCatchRewrittenAndTruncatedChains(t *testing.T) {
	ctx := context.Background()
	st, url := openStore(t)
	org := pgtype.UUID{Bytes: [16]byte{7}, Valid: true}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	sg := edSigner{key: key}
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	require.NoError(t, err)
	require.NoError(t, st.Queries().UpsertServerKey(ctx, db.UpsertServerKeyParams{KeyID: sg.KeyID(), PublicKey: der,
		CreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}}))
	checkpoint := func() bool {
		var made bool
		require.NoError(t, st.InTx(ctx, func(q *db.Queries) error {
			var err error
			made, err = Checkpoint(ctx, q, sg, org, time.Now())
			return err
		}))
		return made
	}

	require.False(t, checkpoint(), "empty chain: nothing to sign")
	appendN(t, st, org, 5)
	require.True(t, checkpoint())
	require.False(t, checkpoint(), "head already checkpointed")
	appendN(t, st, org, 2)
	res, err := Verify(ctx, st.Queries(), org)
	require.NoError(t, err)
	require.EqualValues(t, 7, res.Entries)
	require.EqualValues(t, 1, res.Checkpoints)
	cp, err := st.Queries().LastAuditCheckpoint(ctx, org)
	require.NoError(t, err)

	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, `DELETE FROM audit_checkpoints`)
	require.ErrorContains(t, err, "audit_checkpoints is append-only")
	_, err = conn.Exec(ctx, `SET session_replication_role = replica`)
	require.NoError(t, err)

	// A superuser rewrites entries 3.. with recomputed hashes: the chain
	// alone looks fine, the checkpoint does not.
	rows, err := st.Queries().ListAudit(ctx, db.ListAuditParams{OrgID: org, ID: 0, Limit: 100})
	require.NoError(t, err)
	prev := rows[1].Hash
	for _, r := range rows[2:] {
		data := []byte(`{"rewritten":true}`)
		h, err := computeHash(prev, r.OrgID, r.Ts.Time, r.Actor, r.Action, r.Target, data)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, `UPDATE audit_log SET data = $1, prev_hash = $2, hash = $3 WHERE id = $4`, data, prev, h, r.ID)
		require.NoError(t, err)
		prev = h
	}
	_, err = Verify(ctx, st.Queries(), org)
	var ce *ChainError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, cp.LastID, ce.ID)
	require.Contains(t, ce.Reason, "the chain was rewritten")

	// Removing the tail behind a checkpoint is caught too.
	org2 := pgtype.UUID{Bytes: [16]byte{8}, Valid: true}
	appendN(t, st, org2, 4)
	org = org2
	require.True(t, checkpoint())
	_, err = conn.Exec(ctx, `DELETE FROM audit_log WHERE org_id = $1 AND id > (SELECT min(id) + 1 FROM audit_log WHERE org_id = $1)`, org2)
	require.NoError(t, err)
	_, err = Verify(ctx, st.Queries(), org2)
	require.ErrorAs(t, err, &ce)
	require.Contains(t, ce.Reason, "entries were removed")
}

func TestAppendOnlyForTheApplication(t *testing.T) {
	ctx := context.Background()
	st, url := openStore(t)
	org := pgtype.UUID{Bytes: [16]byte{9}, Valid: true}
	appendN(t, st, org, 1)
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	for _, stmt := range []string{`DELETE FROM audit_log`, `UPDATE audit_log SET actor = 'x'`, `TRUNCATE audit_log`} {
		_, err = conn.Exec(ctx, stmt)
		require.ErrorContains(t, err, "audit_log is append-only", stmt)
	}
	res, err := Verify(ctx, st.Queries(), org)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.Entries)
}
