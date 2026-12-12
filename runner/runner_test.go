package runner

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	_ "github.com/duongbinh2k1/bloomery/plugins/harness-cli"
)

func baseConfig(dir string) Config {
	return Config{
		Server:         "http://127.0.0.1:1",
		Name:           "r",
		CredentialFile: filepath.Join(dir, "secrets", "credential"),
		KeyFile:        filepath.Join(dir, "secrets", "runner.key"),
		CacheDir:       filepath.Join(dir, "cache"),
		WorkDir:        filepath.Join(dir, "work"),
	}
}

// CLAUDE.md: the runner's signing key never sits in a path mounted into a
// sandbox. Both the config check and the per-sandbox check enforce it.
func TestKeyNeverInsideSandboxMounts(t *testing.T) {
	dir := t.TempDir()
	_, err := baseConfig(dir).withDefaults()
	require.NoError(t, err)

	for name, mutate := range map[string]func(*Config){
		"key in work dir":          func(c *Config) { c.KeyFile = filepath.Join(c.WorkDir, "runner.key") },
		"key in cache dir":         func(c *Config) { c.KeyFile = filepath.Join(c.CacheDir, "nested", "runner.key") },
		"credential in work dir":   func(c *Config) { c.CredentialFile = filepath.Join(c.WorkDir, "credential") },
		"key is the work dir":      func(c *Config) { c.KeyFile = c.WorkDir },
		"key via relative escapes": func(c *Config) { c.KeyFile = filepath.Join(c.WorkDir, "x", "..", "runner.key") },
	} {
		t.Run(name, func(t *testing.T) {
			c := baseConfig(dir)
			mutate(&c)
			_, err := c.withDefaults()
			require.ErrorContains(t, err, "mounted into sandboxes")
		})
	}

	t.Run("symlinked work dir", func(t *testing.T) {
		secrets := filepath.Join(dir, "real-secrets")
		require.NoError(t, os.MkdirAll(secrets, 0o700))
		link := filepath.Join(dir, "work-link")
		require.NoError(t, os.Symlink(secrets, link))
		c := baseConfig(dir)
		c.WorkDir = link
		c.KeyFile = filepath.Join(secrets, "runner.key")
		_, err := c.withDefaults()
		require.ErrorContains(t, err, "mounted into sandboxes")
	})

	t.Run("sandbox mounts are checked at create", func(t *testing.T) {
		c, err := baseConfig(dir).withDefaults()
		require.NoError(t, err)
		r := &Runner{cfg: c}
		require.NoError(t, r.checkMounts([]sandbox.Mount{{Source: filepath.Join(c.WorkDir, "t1", "ws")}}))
		err = r.checkMounts([]sandbox.Mount{{Source: filepath.Dir(c.KeyFile)}})
		require.ErrorContains(t, err, "refusing to create sandbox")
		err = r.checkMounts([]sandbox.Mount{{Source: dir}})
		require.ErrorContains(t, err, "refusing to create sandbox")
	})
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func bare(t *testing.T) (string, string) {
	dir := t.TempDir()
	b := filepath.Join(dir, "code.git")
	gitT(t, dir, "init", "--bare", "-b", "main", b)
	w := filepath.Join(dir, "w")
	gitT(t, dir, "clone", b, w)
	require.NoError(t, os.WriteFile(filepath.Join(w, "README"), []byte("hi"), 0o600))
	gitT(t, w, "add", ".")
	gitT(t, w, "commit", "-m", "init")
	gitT(t, w, "push", "origin", "HEAD:main")
	return b, gitT(t, w, "rev-parse", "HEAD")
}

func TestWorkspaceCommitPushAndReuse(t *testing.T) {
	ctx := t.Context()
	repo, base := bare(t)
	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	cache := t.TempDir()
	mirror, err := g.mirror(ctx, cache, repo)
	require.NoError(t, err)
	branch := "bloomery/run-abc"

	ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "t1"), repo, mirror, base, branch, branch)
	require.NoError(t, err)
	require.Equal(t, base, ws.Base)
	_, err = os.Stat(filepath.Join(ws.Dir, ".git"))
	require.ErrorIs(t, err, os.ErrNotExist, "the git dir stays out of the mounted tree")
	_, _, ok, err := ws.previous(ctx, "task-1")
	require.NoError(t, err)
	require.False(t, ok)

	// An agent's hook must not run on the host.
	hook := filepath.Join(ws.GitDir, "hooks", "pre-commit")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o750))
	marker := filepath.Join(t.TempDir(), "hook-ran")
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700)) //nolint:gosec // test hook
	require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, "feature.txt"), []byte("x"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(ws.Dir, ".bloomery"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, outputsPath), []byte(`{"a":1}`), 0o600))
	paths, err := ws.changed(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"feature.txt", outputsPath}, paths)
	sha, changed, err := ws.commitAndPush(ctx, commitInfo{TaskID: "task-1", RunID: "run-1", NodeKey: "impl", Outputs: map[string]any{"a": 1.0}})
	require.NoError(t, err)
	require.True(t, changed)
	_, err = os.Stat(marker)
	require.ErrorIs(t, err, os.ErrNotExist, "hooks are disabled")
	require.Equal(t, sha, gitT(t, repo, "rev-parse", branch))
	files := gitT(t, repo, "show", "--name-only", "--format=", sha)
	require.Equal(t, "feature.txt", files, "the outputs file is not committed")
	msg := gitT(t, repo, "log", "-1", "--format=%B", sha)
	require.Contains(t, msg, "Bloomery-Task: task-1")
	changes, err := ws.taskChanges(ctx, "task-1", sha)
	require.NoError(t, err)
	require.Equal(t, &evidence.Changes{Files: []string{"feature.txt"}, FileCount: 1, Added: 1}, changes,
		"listed from the commit, without the outputs file")

	// A second lease of the same task finds the commit and reuses it.
	ws2, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "t1b"), repo, mirror, base, branch, branch)
	require.NoError(t, err)
	require.Equal(t, sha, ws2.Base, "later work starts from the run branch tip")
	got, outputs, ok, err := ws2.previous(ctx, "task-1")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, sha, got)
	again, err := ws2.taskChanges(ctx, "task-1", got)
	require.NoError(t, err)
	require.Equal(t, changes, again, "a re-leased task reports the same change")
	require.Equal(t, map[string]any{"a": 1.0}, outputs)
	_, _, ok, err = ws2.previous(ctx, "task-2")
	require.NoError(t, err)
	require.False(t, ok)

	// No changes: nothing committed, the branch stays.
	head, changed, err := ws2.commitAndPush(ctx, commitInfo{TaskID: "task-2", NodeKey: "n"})
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, sha, head)
	none, err := ws2.taskChanges(ctx, "task-2", head)
	require.NoError(t, err)
	require.Equal(t, &evidence.Changes{Files: []string{}}, none, "a task that committed nothing changed nothing")
	require.Equal(t, "2", gitT(t, repo, "rev-list", "--count", branch))
}

// ADR 0030: several harness names can share one plugin, each with its own
// configuration; a name without an entry is its own plugin.
func TestHarnessPlugins(t *testing.T) {
	dir := t.TempDir()
	c := baseConfig(dir)
	c.Harnesses = []string{"mock", "codex", "aider"}
	c.HarnessPlugins = map[string]string{"codex": "cli", "aider": "cli"}
	c.HarnessConfig = map[string]map[string]any{
		"codex": {"version": "codex-1", "command": []any{"codex"}, "output": map[string]any{"format": "text"}},
		"aider": {"version": "aider-1", "command": []any{"aider"}, "output": map[string]any{"format": "text"}},
	}
	c, err := c.withDefaults()
	require.NoError(t, err)
	host, err := pluginhost.New(nil)
	require.NoError(t, err)
	r := &Runner{cfg: c, plugins: host}
	require.NoError(t, r.openPlugins(t.Context()))
	require.Equal(t, "mock", r.harnesses["mock"].Info().Name)
	require.Equal(t, "codex-1", r.harnesses["codex"].Info().Version)
	require.Equal(t, "aider-1", r.harnesses["aider"].Info().Version)

	bad := baseConfig(dir)
	bad.HarnessPlugins = map[string]string{"codex": "cli"}
	_, err = bad.withDefaults()
	require.ErrorContains(t, err, "harnessPlugins.codex: codex is not listed in harnesses")
}

func TestTransient(t *testing.T) {
	reset := &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"unavailable":          {connect.NewError(connect.CodeUnavailable, errors.New("x")), true},
		"reset seen as cancel": {connect.NewError(connect.CodeCanceled, reset), true},
		"our own cancellation": {connect.NewError(connect.CodeCanceled, context.Canceled), false},
		"permission denied":    {connect.NewError(connect.CodePermissionDenied, errors.New("x")), false},
	} {
		t.Run(name, func(t *testing.T) { require.Equal(t, tc.want, transient(tc.err)) })
	}
}
