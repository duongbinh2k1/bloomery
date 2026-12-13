package runner

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

type testSigner struct{ key ed25519.PrivateKey }

func (s testSigner) KeyID() string {
	id, _ := evidence.KeyID(s.key.Public())
	return id
}
func (s testSigner) PublicKey() crypto.PublicKey { return s.key.Public() }
func (s testSigner) Sign(_ context.Context, p []byte) ([]byte, error) {
	return ed25519.Sign(s.key, p), nil
}

func TestTaskAttestation(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	spec := jobSpec{TaskID: "t1", RunID: "run-1", NodeKey: "implement", Attempt: 2, Kind: kindAgent}
	spec.Agent = &agentSection{Harness: "mock", Model: "m1",
		McpServers: []mcpRef{{Name: "jira", Transport: "http", URL: "https://jira.example/mcp", Digest: "sha256:j1"}},
		Skills:     []skillRef{{Name: "api", Digest: "sha256:s1", Source: "oci://reg.example/skills/api:1"}}}
	spec.Verify = &verifySpec{ProtectedPaths: []string{"tests/**"}}
	x, _, _ := newExec(t, spec)
	sg := testSigner{key: key}
	x.r.signer = sg
	x.lease = &bloomeryv1.Lease{TaskId: "t1", RunnerId: "r1", JobspecDigest: []byte{0xab, 0xcd},
		ModelProviders: []string{"anthropic", "bedrock"}}
	x.report = &verifyReport{Result: "passed", FixRounds: 1, FreshSandbox: true}
	know := []evidence.KnowledgeRef{{Source: "adrs", Scope: "org", Document: "adr/1.md", Version: "b1", Digest: "sha256:aa"}}
	x.knowledge = know
	x.skills = []harness.Skill{{Name: "api", Digest: "sha256:s1"}}
	holdouts := []evidence.HoldoutResult{{Pack: "qa", Digest: "sha256:cc", Passed: true, DurationMs: 7}}
	x.holdouts = holdouts
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	res := &bloomeryv1.TaskResult{Succeeded: true, CommitSha: "c0ffee", StartedAt: timestamppb.New(at), FinishedAt: timestamppb.New(at),
		Usage:     &bloomeryv1.Usage{InputTokens: 5, CostUsd: 0.5},
		Artifacts: []*bloomeryv1.ArtifactRef{{Name: VerifyReportArtifact, Sha256: []byte{1, 2}}, {Name: "design", Sha256: []byte{3}}}}

	raw, err := x.attest(t.Context(), res)
	require.NoError(t, err)
	var env evidence.Envelope
	require.NoError(t, json.Unmarshal(raw, &env))
	_, err = env.VerifySignature(map[string]crypto.PublicKey{sg.KeyID(): key.Public()})
	require.NoError(t, err)
	st, err := evidence.ParseStatement(env)
	require.NoError(t, err)
	require.Equal(t, evidence.TaskPredicateType, st.PredicateType)
	require.Equal(t, []evidence.Subject{
		{Name: "git+commit", Digest: map[string]string{"gitCommit": "c0ffee"}},
		{Name: "artifact:verify-report", Digest: map[string]string{"sha256": "0102"}},
		{Name: "artifact:design", Digest: map[string]string{"sha256": "03"}},
	}, st.Subject)
	var p evidence.TaskPredicate
	require.NoError(t, json.Unmarshal(st.Predicate, &p))
	require.Equal(t, evidence.TaskPredicate{RunID: "run-1", NodeKey: "implement", TaskID: "t1", JobSpecDigest: "abcd",
		RunnerID: "r1", Isolation: "process", Harness: "mock", HarnessVer: p.HarnessVer, Model: "m1",
		ModelProviders: []string{"anthropic", "bedrock"}, McpServers: []evidence.McpServerRef{{Name: "jira", Digest: "sha256:j1", Source: "https://jira.example/mcp"}},
		Skills:    []evidence.SkillRef{{Name: "api", Digest: "sha256:s1", Source: "oci://reg.example/skills/api:1"}},
		Knowledge: know, Holdouts: holdouts, Attempts: 2,
		Succeeded: true, Verify: &evidence.VerifySummary{Digest: "0102", Passed: true, FixRounds: 1, FreshSandbox: true},
		Usage: evidence.Usage{InputTokens: 5, CostUSD: 0.5}, StartedAt: at, FinishedAt: at, ProtectedPaths: "passed"}, p)

	res = &bloomeryv1.TaskResult{ErrorCode: "protected_path_modified"}
	st, err = x.statement(res)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(st.Predicate, &p))
	require.Equal(t, "failed", p.ProtectedPaths)
	require.Empty(t, st.Subject)

	res = &bloomeryv1.TaskResult{Succeeded: true, ProtectedChanges: []string{"tests/test_a.py"}}
	st, err = x.statement(res)
	require.NoError(t, err)
	p = evidence.TaskPredicate{}
	require.NoError(t, json.Unmarshal(st.Predicate, &p))
	require.Equal(t, "review", p.ProtectedPaths)
	require.Equal(t, []string{"tests/test_a.py"}, p.ProtectedChanges, "the attestation names the files waiting for review")
}
