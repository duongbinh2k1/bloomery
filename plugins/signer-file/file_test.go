package signerfile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpen(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "keys", "runner.key")
	_, err := Open(Config{Path: p})
	require.ErrorIs(t, err, os.ErrNotExist, "no key and no create")

	s, err := Open(Config{Path: p, Create: true})
	require.NoError(t, err)
	st, err := os.Stat(p)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	dst, err := os.Stat(filepath.Dir(p))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dst.Mode().Perm())

	again, err := Open(Config{Path: p, Create: true})
	require.NoError(t, err)
	require.Equal(t, s.KeyID(), again.KeyID(), "an existing key is loaded, not replaced")

	require.NoError(t, os.Chmod(p, 0o644))
	_, err = Open(Config{Path: p})
	require.ErrorContains(t, err, "must not be readable by group or others")

	bad := filepath.Join(dir, "bad.key")
	require.NoError(t, os.WriteFile(bad, []byte("not pem"), 0o600))
	_, err = Open(Config{Path: bad})
	require.ErrorContains(t, err, "not a PEM PRIVATE KEY")
	_, err = Open(Config{})
	require.ErrorContains(t, err, "path is required")
}
