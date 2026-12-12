package file

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

func TestFileStore(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "secrets")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "..2026_12_12"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "..2026_12_12", "token"), []byte("tok\r\n"), 0o600))
	// The layout of a Kubernetes secret volume: links inside the directory.
	require.NoError(t, os.Symlink("..2026_12_12", filepath.Join(dir, "..data")))
	require.NoError(t, os.Symlink("..data/token", filepath.Join(dir, "token")))
	require.NoError(t, os.WriteFile(filepath.Join(base, "outside"), []byte("nope"), 0o600))
	require.NoError(t, os.Symlink("../outside", filepath.Join(dir, "escape")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "n.json"), []byte(`{"n":1}`), 0o600))

	s, err := New(Config{Dir: dir})
	require.NoError(t, err)
	got, err := s.Get(t.Context(), "token", "")
	require.NoError(t, err)
	require.Equal(t, "tok", got.Value, "links inside the directory are followed; the newline is dropped")
	require.NotEmpty(t, got.Version)

	for _, p := range []string{"../outside", "escape", "/etc/passwd"} {
		_, err := s.Get(t.Context(), p, "")
		require.Error(t, err, p)
	}
	_, err = s.Get(t.Context(), "..data", "")
	require.ErrorIs(t, err, secrets.ErrNotFound, "a directory is not a secret")
	_, err = s.Get(t.Context(), "token", "k")
	require.ErrorContains(t, err, "needs a JSON object")
	_, err = s.Get(t.Context(), "n.json", "n")
	require.ErrorContains(t, err, "not a string")

	_, err = New(Config{})
	require.ErrorContains(t, err, "dir is required")
	_, err = New(Config{Dir: filepath.Join(dir, "token")})
	require.ErrorContains(t, err, "not a directory")
}
