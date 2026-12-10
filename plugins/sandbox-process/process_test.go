package sandboxprocess

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func newBox(t *testing.T) (sandbox.Sandbox, string) {
	t.Helper()
	ws := t.TempDir()
	sb, err := New(Config{BaseDir: t.TempDir()}).Create(t.Context(), sandbox.Spec{
		Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: ws, Target: "/workspace"}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	return sb, ws
}

func TestSymlinkCannotEscape(t *testing.T) {
	sb, ws := newBox(t)
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(ws, "link")))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o600))

	err := sb.PutFiles(t.Context(), []sandbox.File{{Path: "link/x.txt", Data: []byte("x")}})
	require.ErrorContains(t, err, "escapes the sandbox")
	_, err = os.Stat(filepath.Join(outside, "x.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = sb.GetFiles(t.Context(), []string{"link/secret"})
	require.ErrorContains(t, err, "escapes the sandbox")

	// A symlink as the file itself is replaced, not followed.
	target := filepath.Join(outside, "target")
	require.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(ws, "f")))
	require.NoError(t, sb.PutFiles(t.Context(), []sandbox.File{{Path: "f", Data: []byte("new")}}))
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "keep", string(got))
}

func TestDestroyKillsRunningCommands(t *testing.T) {
	sb, _ := newBox(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Killed by Destroy: a result or an error are both fine here.
		_, _ = sb.Exec(context.Background(), sandbox.ExecRequest{Cmd: []string{"sh", "-c", "sleep 60 & sleep 60"}})
	}()
	time.Sleep(300 * time.Millisecond)
	require.NoError(t, sb.Destroy(t.Context()))
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Exec still running after Destroy")
	}
}

func TestCreateValidatesMounts(t *testing.T) {
	p := New(Config{BaseDir: t.TempDir()})
	_, err := p.Create(t.Context(), sandbox.Spec{Mounts: []sandbox.Mount{{Source: "relative", Target: "/w"}}})
	require.ErrorContains(t, err, "absolute")
	_, err = p.Create(t.Context(), sandbox.Spec{Mounts: []sandbox.Mount{{Source: filepath.Join(t.TempDir(), "missing"), Target: "/w"}}})
	require.ErrorContains(t, err, "not a directory")
}

func TestSandboxLifetime(t *testing.T) {
	sb, err := New(Config{BaseDir: t.TempDir()}).Create(t.Context(), sandbox.Spec{Timeout: 300 * time.Millisecond})
	require.NoError(t, err)
	defer func() { _ = sb.Destroy(context.Background()) }()
	res, err := sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"sleep", "30"}})
	require.NoError(t, err)
	require.True(t, res.TimedOut, "Spec.Timeout bounds every command")
}
