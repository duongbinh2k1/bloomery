package knowledge

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// writeTree makes dir hold exactly docs.
func writeTree(t *testing.T, dir string, docs map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		if e.Name() != ".git" {
			require.NoError(t, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
	}
	for p, text := range docs {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte(text), 0o600))
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	c, err := knowledge.Builtins.New(t.Context(), "files", plugin.Config{"roots": map[string]any{"handbook": dir}}, plugin.Host{})
	require.NoError(t, err)
	Run(t, c, Fixture{
		Source:  plugin.Config{"root": "handbook"},
		Outside: plugin.Config{"root": "etc"},
		Write:   func(t *testing.T, docs map[string]string) { writeTree(t, dir, docs) },
	})
}

func TestGit(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "repos", "handbook")
	require.NoError(t, os.MkdirAll(work, 0o750))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "--quiet", "--initial-branch=main")
	c, err := knowledge.Builtins.New(t.Context(), "git", plugin.Config{
		"allowedURLs": []any{"file://" + filepath.Join(base, "repos") + "/"}, "cacheDir": filepath.Join(base, "cache")}, plugin.Host{})
	require.NoError(t, err)
	Run(t, c, Fixture{
		Source:  plugin.Config{"url": "file://" + work, "ref": "main", "webURL": "https://git.example.com/handbook/blob/main"},
		Outside: plugin.Config{"url": "file://" + base + "/other"},
		Write: func(t *testing.T, docs map[string]string) {
			writeTree(t, work, docs)
			git("add", "--all")
			git("commit", "--quiet", "--allow-empty", "-m", "update")
		},
	})
}
