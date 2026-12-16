package runner

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

var (
	scannerOnce sync.Once
	scanner     *betterleaks
	scannerErr  error
)

// sharedScanner builds the Betterleaks detector once for the package's
// tests: loading its rules takes a moment.
func sharedScanner(t *testing.T) *betterleaks {
	t.Helper()
	scannerOnce.Do(func() { scanner, scannerErr = newBetterleaks() })
	require.NoError(t, scannerErr)
	return scanner
}

// fakeGitHubToken builds a token of GitHub's format at run time, so no
// token-shaped string sits in the source for other scanners to flag.
func fakeGitHubToken() string {
	const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // test data, not a secret
	var b strings.Builder
	b.WriteString("gh" + "p_")
	for range 36 {
		b.WriteByte(alnum[r.IntN(len(alnum))])
	}
	return b.String()
}

// A dependency keyed by a name ending in "password" or "passwd" pins a
// version (betterleaks#558, backported); the same version under a password
// key, or a password under a package name, is still found. The lockfile
// line is from wade's upgrade to gulp 5 (examples/real-run/oss).
func TestPackageVersionsAreNotPasswords(t *testing.T) {
	s := sharedScanner(t)
	lock := `    "node_modules/homedir-polyfill": {
      "version": "1.0.3",
      "dev": true,
      "dependencies": {
        "parse-passwd": "^1.0.0"
      }
    },
`
	for name, c := range map[string]struct {
		content string
		found   bool
	}{
		"lockfile dependency":   {lock, false},
		"package.json":          {`{"dependencies": {"@inquirer/password": "^5.2.2", "generate-password": "~1.7.1"}}` + "\n", false},
		"pnpm lockfile":         {"  '@inquirer/password': 4.0.23(@types/node@22.20.5)\n", false},
		"version under a key":   {`{"db_password": "^5.2.2"}` + "\n", true},
		"password under a name": {`{"@acme/password": "hunter2-prod"}` + "\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			found, err := s.scan(t.Context(), []scanFile{{Path: "package-lock.json", Content: []byte(c.content)}})
			require.NoError(t, err)
			require.Equal(t, c.found, len(found) > 0, "%v", found)
		})
	}
}

func TestBetterleaksFindsAndIgnoresInlineAllow(t *testing.T) {
	s := sharedScanner(t)
	tok := fakeGitHubToken()
	found, err := s.scan(t.Context(), []scanFile{
		{Path: "deploy.sh", Content: []byte("#!/bin/sh\nexport GITHUB_TOKEN=" + tok + "\n")},
		{Path: "allowed.sh", Content: []byte("TOKEN=" + tok + " # gitleaks:allow\n")},
		{Path: "clean.go", Content: []byte("package main\n\nfunc main() {}\n")},
	})
	require.NoError(t, err)
	paths := map[string]int{}
	for _, f := range found {
		paths[f.Path] = f.Line
		require.NotContains(t, f.String(), tok, "a finding never carries the secret")
		require.NotEmpty(t, f.Rule)
	}
	require.Equal(t, 2, paths["deploy.sh"])
	require.Contains(t, paths, "allowed.sh", "an agent cannot allow its own secret inline")
	require.NotContains(t, paths, "clean.go")
}

func TestScanSecrets(t *testing.T) {
	dir := t.TempDir()
	tok := fakeGitHubToken()
	write := func(p, content string) {
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	write("app/config.go", "package app\n\nconst token = \""+tok+"\"\n")
	write("testdata/fixture.env", "GITHUB_TOKEN="+tok+"\n")
	write(harness.StateDir+"/session.json", `{"token":"`+tok+`"}`)
	write("image.bin", "\x00\x01"+tok)
	write("README.md", "# hello\n")

	x, _, _ := newExec(t, jobSpec{TaskID: "t1"})
	x.r.scanner = sharedScanner(t)
	changed := []string{"app/config.go", "testdata/fixture.env", harness.StateDir + "/session.json", "image.bin", "README.md", "deleted.txt"}
	x.changed = func(context.Context) ([]string, error) { return changed, nil }

	err := x.scanSecrets(t.Context(), dir, []string{"testdata/**"})
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "secret_detected", te.code)
	require.Contains(t, te.msg, "app/config.go:3")
	require.NotContains(t, te.msg, "fixture.env", "allowlisted")
	require.NotContains(t, te.msg, "session.json", "the harness state is never committed")
	require.NotContains(t, te.msg, "image.bin", "binary files are skipped")
	require.NotContains(t, te.msg, tok)
	require.Equal(t, checkFailed, x.secretScan)

	changed = []string{"README.md", "testdata/fixture.env"}
	require.NoError(t, x.scanSecrets(t.Context(), dir, []string{"testdata/**"}))
	require.Equal(t, checkPassed, x.secretScan)

	x.changed = nil
	require.ErrorAs(t, x.scanSecrets(t.Context(), dir, nil), &te)
	require.Equal(t, "runner_error", te.code, "no change lister fails closed")
}

func TestReadScannable(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	require.NoError(t, os.WriteFile(big, []byte(strings.Repeat("a", maxScanBytes+1)), 0o600))
	_, ok, err := readScannable(big)
	require.NoError(t, err)
	require.False(t, ok, "oversized files are skipped")

	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(big, link))
	_, ok, err = readScannable(link)
	require.NoError(t, err)
	require.False(t, ok, "symlinks are not followed")
}
