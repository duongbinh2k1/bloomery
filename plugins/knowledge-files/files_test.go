package files

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

func TestSymlinksStayInsideTheRoot(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.md")
	require.NoError(t, os.WriteFile(outside, []byte("# Secret\n"), 0o600))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ok.md"), []byte("# Ok\n"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "leak.md")))
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(dir, "linked")))
	c, err := New(Config{Roots: map[string]string{"h": dir}})
	require.NoError(t, err)
	ch, err := c.Sync(t.Context(), plugin.Config{"root": "h"}, "")
	require.NoError(t, err)
	require.Len(t, ch.Documents, 1)
	require.Equal(t, "ok.md", ch.Documents[0].ID)
}

func TestConfigNeedsAbsoluteRoots(t *testing.T) {
	_, err := New(Config{Roots: map[string]string{"h": "relative/dir"}})
	require.Error(t, err)
	_, err = New(Config{})
	require.Error(t, err)
}
