package scm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// needsNetwork lists builtins the default run leaves out.
var needsNetwork = map[string]bool{"gitlab": true}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// localFixture builds a bare repository with main and feature branches.
func localFixture(t *testing.T) Fixture {
	dir := t.TempDir()
	bare, work := filepath.Join(dir, "repo.git"), filepath.Join(dir, "work")
	run(t, dir, "init", "--bare", "-b", "main", bare)
	run(t, dir, "clone", bare, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), 0o644))
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "init")
	run(t, work, "push", "origin", "HEAD:main")
	mainSHA := run(t, work, "rev-parse", "HEAD")
	run(t, work, "checkout", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(work, "b.txt"), []byte("b"), 0o644))
	run(t, work, "add", ".")
	run(t, work, "commit", "-m", "feature")
	run(t, work, "push", "origin", "feature")
	return Fixture{Repo: scm.RepoRef{Provider: "local", URL: bare}, MainSHA: mainSHA, FeatureSHA: run(t, work, "rev-parse", "HEAD")}
}

func TestBuiltinProviders(t *testing.T) {
	fixtures := map[string]func(*testing.T) Fixture{"local": localFixture}
	for _, name := range scm.Builtins.Names() {
		if needsNetwork[name] {
			continue
		}
		t.Run(name, func(t *testing.T) {
			fx, ok := fixtures[name]
			require.True(t, ok, "add a conformance fixture for builtin scm %q", name)
			p, err := scm.Builtins.New(name, nil)
			require.NoError(t, err)
			Run(t, p, fx(t))
		})
	}
}
