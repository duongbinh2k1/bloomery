package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// countingScanner counts scans, to check the base scan cache.
type countingScanner struct {
	secretScanner
	scans int
}

func (c *countingScanner) scan(ctx context.Context, files []scanFile) ([]secretFinding, error) {
	c.scans++
	return c.secretScanner.scan(ctx, files)
}

func TestScanBase(t *testing.T) {
	ctx := t.Context()
	tok := fakeGitHubToken()
	repo, _ := bare(t)
	w := filepath.Join(t.TempDir(), "w")
	gitT(t, filepath.Dir(w), "clone", repo, w)
	require.NoError(t, os.MkdirAll(filepath.Join(w, "testdata"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(w, "config.go"), []byte("package app\n\nconst token = \""+tok+"\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(w, "testdata", "fixture.env"), []byte("GITHUB_TOKEN="+tok+"\n"), 0o600))
	gitT(t, w, "add", ".")
	gitT(t, w, "commit", "-m", "secrets")
	gitT(t, w, "push", "origin", "HEAD:main")
	base := gitT(t, w, "rev-parse", "HEAD")

	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "t1"), repo, "", base, "", "bloomery/run-1")
	require.NoError(t, err)
	// An untracked file the runner wrote is not part of the repository.
	require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, "untracked.txt"), []byte(tok), 0o600))

	sc := &countingScanner{secretScanner: sharedScanner(t)}
	var r *Runner // one runner, one cache
	run := func(kind, mode string, allow ...string) (*execution, error) {
		spec := jobSpec{Kind: kind, TaskID: "t1"}
		spec.Scan = &struct {
			SecretAllow  []string `json:"secretAllow"`
			OnBaseSecret string   `json:"onBaseSecret"`
		}{SecretAllow: allow, OnBaseSecret: mode}
		x, _, _ := newExec(t, spec)
		if r == nil {
			r = x.r
			r.scanner = sc
		}
		x.r = r
		return x, x.scanBase(ctx, ws)
	}

	// Unset means warn: the agent runs, the attestation says so.
	x, err := run(kindAgent, "")
	require.NoError(t, err)
	require.Equal(t, base, x.baseScan.Commit)
	require.Equal(t, baseScanWarned, x.baseScan.Result)
	require.Equal(t, 2, x.baseScan.Findings, "config.go and the fixture, not the untracked file")

	x, err = run(kindAgent, baseSecretFail)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "base_secret_detected", te.code)
	require.Contains(t, te.msg, "config.go:3")
	require.NotContains(t, te.msg, tok)
	require.Equal(t, checkFailed, x.baseScan.Result)
	require.Equal(t, 1, sc.scans, "the same commit and allow list scan once")

	x, err = run(kindAgent, baseSecretFail, "testdata/**", "config.go")
	require.NoError(t, err, "verify.secretAllow covers the base scan too")
	require.Equal(t, checkPassed, x.baseScan.Result)
	require.Equal(t, 2, sc.scans, "another allow list scans again")

	for _, c := range []struct{ kind, mode string }{{kindAgent, baseSecretOff}, {kindScript, baseSecretFail}} {
		x, err = run(c.kind, c.mode)
		require.NoError(t, err)
		require.Nil(t, x.baseScan, "%s/%s does not scan", c.kind, c.mode)
	}
}

func TestListFindings(t *testing.T) {
	var found []secretFinding
	for i := range maxListedFindings + 3 {
		found = append(found, secretFinding{Path: "a.go", Line: i + 1, Rule: "r"})
	}
	s := listFindings(found)
	require.Contains(t, s, "a.go:20 (r)")
	require.NotContains(t, s, "a.go:21 ")
	require.Contains(t, s, "and 3 more")
	require.Equal(t, "a.go:1 (r)", listFindings(found[:1]))
}

func TestScanPathsBatches(t *testing.T) {
	dir := t.TempDir()
	tok := fakeGitHubToken()
	big := make([]byte, maxScanBytes) // under the per-file cap, so it is read
	for i := range big {
		big[i] = 'a'
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "first.go"), []byte("const t = \""+tok+"\"\n"), 0o600))
	paths := []string{"first.go"}
	for i := range maxScanBatchBytes/maxScanBytes + 2 {
		p := filepath.Join(dir, "f"+string(rune('a'+i%26))+string(rune('a'+i/26)))
		require.NoError(t, os.WriteFile(p, big, 0o600))
		paths = append(paths, filepath.Base(p))
	}
	sc := &countingScanner{secretScanner: sharedScanner(t)}
	found, n, err := scanPaths(t.Context(), sc, dir, paths, nil)
	require.NoError(t, err)
	require.Equal(t, len(paths), n)
	require.Equal(t, 2, sc.scans, "a batch per %d bytes", maxScanBatchBytes)
	require.Len(t, found, 1)
	require.Equal(t, "first.go", found[0].Path, "findings of every batch are kept")
}
