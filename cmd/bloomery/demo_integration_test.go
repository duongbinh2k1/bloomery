//go:build integration

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// M3 DoD 1: `bloomery demo` finishes in under 60s, the run succeeds, the run
// branch has the agent's commit and a local merge request exists.
func TestDemo(t *testing.T) {
	var out bytes.Buffer
	dir := t.TempDir()
	res, err := runDemo(t.Context(), dir, demoOptions{}, &out, slog.New(slog.DiscardHandler))
	require.NoError(t, err, out.String())
	require.Equal(t, "succeeded", res.Status, out.String())
	require.Less(t, res.Elapsed, 60*time.Second)

	// DESIGN §29: design → gate → approve → foreach over 2 stories →
	// integrate → script → signal → local MR.
	msg := gitE(t, res.Repo, "log", "-1", "--format=%B", res.Branch)
	require.Contains(t, msg, "Bloomery-Node: stories", "the head is the integration merge")
	require.Len(t, taskCommits(t, res.Repo, res.Branch), 5, "design, story 0 (attempt and fix), story 1 and the integration; the script changed nothing tracked")
	require.Contains(t, gitE(t, res.Repo, "show", res.Branch+":greet/farewell.py"), `return f"Goodbye, {name}!"`,
		"story 0 is committed at its fixed round, not the first attempt")
	require.Contains(t, gitE(t, res.Repo, "show", res.Branch+":greet/shout.py"), "HELLO")
	for _, want := range []string{"stories[0] succeeded", "stories[1] succeeded", "ci.pipeline.succeeded sent", "open-mr    succeeded"} {
		require.Contains(t, out.String(), want)
	}
	require.NotNil(t, res.Verify, "the runner uploaded verify-report.json")
	require.Equal(t, "passed", res.Verify.Result)
	require.Equal(t, 1, res.Verify.FixRounds, "the first attempt fails the test check; round 1 fixes it")
	require.Contains(t, out.String(), "fixRounds = 1")

	require.NotNil(t, res.MergeRequest)
	require.Equal(t, res.Branch, res.MergeRequest.SourceBranch)
	require.Equal(t, "main", res.MergeRequest.TargetBranch)
	require.Equal(t, res.Commit, res.MergeRequest.SourceSHA)
	require.True(t, strings.Contains(out.String(), "approved by bob"), out.String())
	require.NotEmpty(t, res.MergeRequest.Comments, "the server commented the verification result")
	require.Contains(t, res.MergeRequest.Comments[0].Body, "Bloomery evidence verified")
	require.NotNil(t, res.Audit)
	require.True(t, res.Audit.GetOk(), "bloomery audit verify passes: %+v", res.Audit)

	// M5 DoD 1: the bundle verifies; one changed byte in any envelope is
	// reported on exactly that envelope.
	require.NotNil(t, res.Evidence)
	require.True(t, res.Evidence.Valid, "%+v", res.Evidence)
	kinds := map[string]int{}
	for _, e := range res.Evidence.Entries {
		kinds[e.Kind]++
	}
	require.Equal(t, map[string]int{"task": 5, "node": 9, "run": 1}, kinds,
		"design, 2 stories, integrate and test tasks; open-mr runs on the server")
	var cli bytes.Buffer
	verify := newVerifyCmd()
	verify.SetOut(&cli)
	verify.SetArgs([]string{res.Bundle, "--repo", res.Repo})
	require.NoError(t, verify.ExecuteContext(t.Context()), cli.String())
	require.Contains(t, cli.String(), "✓ evidence valid")

	raw, err := os.ReadFile(res.Bundle)
	require.NoError(t, err)
	var b evidence.Bundle
	require.NoError(t, json.Unmarshal(raw, &b))
	for i, a := range b.Attestations {
		b64 := base64.StdEncoding.EncodeToString(a.Envelope.Payload)
		at := bytes.Index(raw, []byte(b64)) + len(b64)/2
		mut := bytes.Clone(raw)
		mut[at] = map[bool]byte{true: 'B', false: 'A'}[mut[at] == 'A']
		rep := evidence.VerifyJSON(mut, evidence.Options{})
		bad := rep.Invalid()
		require.Len(t, bad, 1, "entry %d", i)
		require.Equal(t, i, bad[0].Index)
	}
	tampered := filepath.Join(t.TempDir(), "tampered.json")
	mut := bytes.Clone(raw)
	at := bytes.Index(raw, []byte(base64.StdEncoding.EncodeToString(b.Attestations[2].Envelope.Payload))) + 10
	mut[at] = map[bool]byte{true: 'B', false: 'A'}[mut[at] == 'A']
	require.NoError(t, os.WriteFile(tampered, mut, 0o600))
	cli.Reset()
	verify = newVerifyCmd()
	verify.SetOut(&cli)
	verify.SilenceErrors, verify.SilenceUsage = true, true
	verify.SetArgs([]string{tampered})
	require.ErrorIs(t, verify.ExecuteContext(t.Context()), errInvalidBundle)
	require.Contains(t, cli.String(), "attestations[2] ("+b.Attestations[2].Kind+" "+b.Attestations[2].ID+"): signature")
}

// M6 DoD 1: with a low node ceiling the rework of design is blocked on
// budget, budget.exceeded reaches the webhook with a valid signature, and
// once the owner raises the ceiling the run continues and succeeds.
func TestDemoBudget(t *testing.T) {
	var out bytes.Buffer
	res, err := runDemo(t.Context(), t.TempDir(), demoOptions{NodeBudgetUSD: 0.01}, &out, slog.New(slog.DiscardHandler))
	require.NoError(t, err, out.String())
	require.Equal(t, "succeeded", res.Status, out.String())
	require.Equal(t, []string{"dev.bloomery.budget.exceeded", "dev.bloomery.budget.raised"}, res.Events, out.String())
	s := out.String()
	for _, want := range []string{"rejected by bob", "design     blocked", "webhook    dev.bloomery.budget.exceeded (signature ok)",
		"ceiling raised to $1.01 by admin", "approved by bob"} {
		require.Contains(t, s, want)
	}
	require.Less(t, strings.Index(s, "design     blocked"), strings.Index(s, "ceiling raised"))
}
