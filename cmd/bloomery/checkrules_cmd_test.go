package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/bundle"
)

func TestCheckRulesPushDryRun(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "golangci.yml"), []byte("linters: {enable: [dupl]}\n"), 0o644))
	files, err := bundle.FromDir(dir)
	require.NoError(t, err)
	want, err := bundle.New(files)
	require.NoError(t, err)

	cmd := newCheckRulesCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"push", "--dry-run", dir})
	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), want.Digest+" (1 files)")
	require.Contains(t, out.String(), "checkRules:\n      digest: "+want.Digest)
}

func TestHoldoutPushDryRun(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "run.sh"), []byte("go test ./hidden/...\n"), 0o755))
	files, err := bundle.FromDir(dir)
	require.NoError(t, err)
	want, err := bundle.New(files)
	require.NoError(t, err)

	cmd := newHoldoutCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"push", "--dry-run", dir})
	require.NoError(t, cmd.Execute())
	require.Contains(t, out.String(), "holdout:\n      digest: "+want.Digest+"\n      run: ")
}
