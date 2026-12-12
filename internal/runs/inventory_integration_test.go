//go:build integration

package runs

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/metrics"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// ADR 0049: the AI inventory aggregates what signed task attestations name,
// per project and period, with the approvals of each Skill and MCP digest.
func TestAIInventory(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	q := f.st.Queries()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer := inventorySigner{key}

	pv, err := f.svc.StartRun(ctx, "dan", "", "p", "pair", nil)
	require.NoError(t, err)
	ov, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	day := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	attest := func(run pgtype.UUID, at time.Time, p evidence.TaskPredicate) {
		t.Helper()
		st, err := evidence.NewStatement(evidence.TaskPredicateType, nil, p)
		require.NoError(t, err)
		env, err := evidence.SignStatement(ctx, signer, st)
		require.NoError(t, err)
		raw, err := json.Marshal(env)
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		require.NoError(t, q.InsertAttestation(ctx, db.InsertAttestationParams{RunID: run, SubjectKind: "task",
			SubjectID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, PredicateType: evidence.TaskPredicateType,
			Envelope: raw, Digest: sum[:], KeyID: signer.KeyID(), CreatedAt: pgtype.Timestamptz{Time: at, Valid: true}}))
	}
	agent := evidence.TaskPredicate{Harness: "claude-code", HarnessVer: "2.1.0", Model: "claude",
		ModelProviders: []string{"anthropic", "bedrock"},
		Skills:         []evidence.SkillRef{{Name: "api-standard", Digest: "sha256:s1"}},
		McpServers:     []evidence.McpServerRef{{Name: "jira", Digest: "sha256:m1"}}}
	attest(pv.Row.ID, day, agent)
	attest(pv.Row.ID, day.Add(time.Hour), agent)
	attest(pv.Row.ID, day.Add(2*time.Hour), evidence.TaskPredicate{}) // a script task: no AI
	old := agent
	old.ModelProviders, old.McpServers = nil, nil // attested before ADR 0049
	attest(pv.Row.ID, day.AddDate(0, -1, 0), old)
	attest(ov.Row.ID, day, evidence.TaskPredicate{Harness: "codex", Model: "gpt"})

	_, err = q.InsertSkillBundle(ctx, db.InsertSkillBundleParams{Digest: "sha256:s1", Name: "api-standard", SizeBytes: 1, Files: 1,
		PushedBy: "admin", PushedAt: pgtype.Timestamptz{Time: day, Valid: true}})
	require.NoError(t, err)
	approvedAt := day.AddDate(0, 0, -3)
	_, err = q.InsertSkillApproval(ctx, db.InsertSkillApprovalParams{Scope: "org", Name: "api-standard", Digest: "sha256:s1",
		ApprovedBy: "lea", ApprovedAt: pgtype.Timestamptz{Time: approvedAt, Valid: true}})
	require.NoError(t, err)
	_, err = q.InsertMcpServerApproval(ctx, db.InsertMcpServerApprovalParams{Scope: "org", Name: "jira", Digest: "sha256:other",
		ApprovedBy: "lea", ApprovedAt: pgtype.Timestamptz{Time: approvedAt, Valid: true}})
	require.NoError(t, err)

	ms := metrics.New(f.st, &authz.RBAC{Source: f.res, OrgAdmins: []string{"boss"}})
	period := metrics.Filter{Project: "p", Since: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	items, err := ms.Inventory(ctx, "mia", period)
	require.NoError(t, err)
	last := day.Add(time.Hour)
	require.Equal(t, []metrics.InventoryItem{
		{Project: "p", Kind: "harness", Name: "claude-code", Version: "2.1.0", Tasks: 2, Runs: 1, FirstUsed: day, LastUsed: last},
		{Project: "p", Kind: "mcp", Name: "jira", Version: "sha256:m1", Tasks: 2, Runs: 1, FirstUsed: day, LastUsed: last},
		{Project: "p", Kind: "model", Name: "claude", Providers: []string{"anthropic", "bedrock"}, Tasks: 2, Runs: 1, FirstUsed: day, LastUsed: last},
		{Project: "p", Kind: "skill", Name: "api-standard", Version: "sha256:s1", Tasks: 2, Runs: 1, FirstUsed: day, LastUsed: last,
			Approvals: []metrics.InventoryApproval{{Scope: "org", By: "lea", At: approvedAt}}},
	}, normalize(items), "the October task and the other project are outside; an approval of another MCP spec does not count")

	items, err = ms.Inventory(ctx, "boss", metrics.Filter{})
	require.NoError(t, err)
	var models []string
	for _, it := range items {
		if it.Kind == "model" {
			models = append(models, it.Project+"/"+it.Name+"/"+it.Version+"/"+strings.Join(it.Providers, ","))
		}
	}
	require.Equal(t, []string{"other/gpt//", "p/claude//", "p/claude//anthropic,bedrock"}, models,
		"without a period every attestation counts; a task attested without providers is its own row")

	_, err = ms.Inventory(ctx, "mia", metrics.Filter{})
	require.ErrorIs(t, err, metrics.ErrForbidden, "every project needs org-admin")
	_, err = ms.Inventory(ctx, "olga", period)
	require.ErrorIs(t, err, metrics.ErrForbidden, "olga cannot read project p")
	_, err = ms.Inventory(ctx, "mia", metrics.Filter{Project: "p", Workflow: "pair"})
	require.ErrorIs(t, err, metrics.ErrInvalid)
}

// normalize puts the times in UTC for comparison.
func normalize(items []metrics.InventoryItem) []metrics.InventoryItem {
	for i := range items {
		items[i].FirstUsed, items[i].LastUsed = items[i].FirstUsed.UTC(), items[i].LastUsed.UTC()
		for j := range items[i].Approvals {
			items[i].Approvals[j].At = items[i].Approvals[j].At.UTC()
		}
	}
	return items
}

type inventorySigner struct{ key ed25519.PrivateKey }

func (s inventorySigner) KeyID() string {
	id, _ := evidence.KeyID(s.key.Public())
	return id
}
func (s inventorySigner) Sign(_ context.Context, p []byte) ([]byte, error) {
	return ed25519.Sign(s.key, p), nil
}
