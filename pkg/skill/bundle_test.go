package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const manifest = "---\nname: api-standard\ndescription: How APIs are designed here.\n---\n# API standard\n"

func writeDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	return dir
}

func TestFromDirIsDeterministicAndRoundTrips(t *testing.T) {
	files := map[string]string{"SKILL.md": manifest, "scripts/check.sh": "#!/bin/sh\n", "ref/a.md": "a", ".git/HEAD": "x", ".hidden": "x"}
	a, err := FromDir(writeDir(t, files))
	require.NoError(t, err)
	b, err := FromDir(writeDir(t, files))
	require.NoError(t, err)
	require.Equal(t, a.Digest, b.Digest, "same content, same digest")
	require.True(t, strings.HasPrefix(a.Digest, "sha256:"))
	require.Equal(t, "api-standard", a.Manifest.Name)
	paths := []string{}
	for _, f := range a.Files {
		paths = append(paths, f.Path)
	}
	require.Equal(t, []string{"SKILL.md", "ref/a.md", "scripts/check.sh"}, paths, "sorted, hidden files skipped")

	opened, err := Open(a.Tar, a.Digest)
	require.NoError(t, err)
	require.Equal(t, a.Files, opened.Files)
}

func TestExecutableBitIsKept(t *testing.T) {
	b, err := New([]File{{Path: "SKILL.md", Mode: 0o600, Data: []byte(manifest)}, {Path: "run.sh", Mode: 0o700, Data: []byte("x")}})
	require.NoError(t, err)
	require.EqualValues(t, 0o644, b.Files[0].Mode)
	require.EqualValues(t, 0o755, b.Files[1].Mode)
}

func TestOpenRejectsWrongDigest(t *testing.T) {
	b, err := New([]File{{Path: "SKILL.md", Data: []byte(manifest)}})
	require.NoError(t, err)
	_, err = Open(b.Tar, "sha256:"+strings.Repeat("0", 64))
	require.ErrorContains(t, err, "digest")
}

func TestNewRejects(t *testing.T) {
	ok := File{Path: "SKILL.md", Data: []byte(manifest)}
	for name, files := range map[string][]File{
		"empty":       nil,
		"no manifest": {{Path: "README.md", Data: []byte("x")}},
		"escape":      {ok, {Path: "../x", Data: []byte("x")}},
		"absolute":    {ok, {Path: "/etc/x", Data: []byte("x")}},
		"unclean":     {ok, {Path: "a//b", Data: []byte("x")}},
		"duplicate":   {ok, ok},
		"too large":   {ok, {Path: "big", Data: make([]byte, MaxBundleBytes)}},
		"bad name":    {{Path: "SKILL.md", Data: []byte("---\nname: API Standard\ndescription: d\n---\n")}},
		"no desc":     {{Path: "SKILL.md", Data: []byte("---\nname: a\n---\n")}},
		"no front":    {{Path: "SKILL.md", Data: []byte("# just text\n")}},
		"unclosed":    {{Path: "SKILL.md", Data: []byte("---\nname: a\ndescription: d\n")}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(files)
			require.Error(t, err)
		})
	}
}

func TestFromDirRejectsSymlinks(t *testing.T) {
	dir := writeDir(t, map[string]string{"SKILL.md": manifest})
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(dir, "link")))
	_, err := FromDir(dir)
	require.ErrorContains(t, err, "symlink")
}

func TestValidName(t *testing.T) {
	require.True(t, ValidName("api-standard"))
	require.True(t, ValidName("a1"))
	require.False(t, ValidName("Api"))
	require.False(t, ValidName("a--b"))
	require.False(t, ValidName("-a"))
	require.False(t, ValidName(strings.Repeat("a", MaxNameLen+1)))
}
