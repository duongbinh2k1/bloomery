package bundle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewIsCanonical(t *testing.T) {
	a, err := New([]File{{Path: "b.yml", Data: []byte("b")}, {Path: "a/run", Mode: 0o700, Data: []byte("#!/bin/sh\n")}})
	require.NoError(t, err)
	b, err := New([]File{{Path: "a/run", Mode: 0o755, Data: []byte("#!/bin/sh\n")}, {Path: "b.yml", Mode: 0o600, Data: []byte("b")}})
	require.NoError(t, err)
	require.Equal(t, a.Digest, b.Digest, "order and permission bits beyond executable do not matter")
	require.Equal(t, "a/run", a.Files[0].Path)
	require.True(t, ValidDigest(a.Digest))

	got, err := Open(a.Tar, a.Digest)
	require.NoError(t, err)
	require.Equal(t, a.Files, got.Files)
	_, err = Open(a.Tar, b.Digest[:len(b.Digest)-1]+"0")
	require.ErrorContains(t, err, "digest")
	_, err = Canonical(append(append([]byte{}, a.Tar...), make([]byte, 1024)...))
	require.ErrorContains(t, err, "canonical")
}

func TestNewRefuses(t *testing.T) {
	for name, files := range map[string][]File{
		"empty":     nil,
		"absolute":  {{Path: "/etc/passwd"}},
		"parent":    {{Path: "../x"}},
		"unclean":   {{Path: "a/../b"}},
		"duplicate": {{Path: "a"}, {Path: "a"}},
		"too large": {{Path: "a", Data: make([]byte, MaxBytes)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(files)
			require.Error(t, err)
		})
	}
}

func TestFromDirSkipsHiddenAndRefusesSymlinks(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.yml"), []byte("r"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("x"), 0o644))
	files, err := FromDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.NoError(t, os.Symlink("/etc/hosts", filepath.Join(dir, "hosts")))
	_, err = FromDir(dir)
	require.ErrorContains(t, err, "symlink")
}

func TestValidDigest(t *testing.T) {
	require.False(t, ValidDigest("sha256:ABC"))
	require.False(t, ValidDigest("md5:"+string(make([]byte, 64))))
	require.True(t, ValidDigest("sha256:"+"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
}
