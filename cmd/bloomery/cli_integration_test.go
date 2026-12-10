//go:build integration

package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
)

var devURLPattern = regexp.MustCompile(`http://\S+`)

// M0 DoD: `bloomery dev` prints a URL and HealthService/Check answers over plain JSON.
func TestDevPrintsURLAndServesHealth(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	stdout, stdoutW := io.Pipe()
	cmd := newRootCmd()
	cmd.SetArgs([]string{"dev", "--dir", t.TempDir(), "--listen", "127.0.0.1:0"})
	cmd.SetOut(stdoutW)
	cmd.SetErr(io.Discard)
	done := make(chan error, 1)
	go func() {
		done <- cmd.ExecuteContext(ctx)
		_ = stdoutW.Close()
	}()

	lines := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "Bloomery dev server:") {
				lines <- sc.Text()
			}
		}
	}()

	var baseURL string
	select {
	case line := <-lines:
		baseURL = devURLPattern.FindString(line)
	case err := <-done:
		t.Fatalf("dev exited early: %v", err)
	case <-time.After(3 * time.Minute):
		t.Fatal("dev did not print a URL")
	}
	require.NotEmpty(t, baseURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		baseURL+"/bloomery.v1.HealthService/Check", strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, string(body), `"status":"STATUS_SERVING"`)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("dev did not shut down")
	}
}

// M0 DoD: `bloomery migrate status` works against an external Postgres via BLOOMERY_DATABASE_URL.
func TestMigrateUpAndStatusWithEnvURL(t *testing.T) {
	t.Setenv("BLOOMERY_DATABASE_URL", pgtest.Start(t))

	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		require.NoError(t, cmd.ExecuteContext(t.Context()))
		return out.String()
	}

	require.Contains(t, run("migrate", "status"), "pending")
	require.Contains(t, run("migrate", "up"), "applied 0001")
	require.Contains(t, run("migrate", "up"), "schema is up to date")
	status := run("migrate", "status")
	require.Contains(t, status, "applied")
	require.NotContains(t, status, "pending")
}

func TestServerRefusesOutdatedSchema(t *testing.T) {
	url := pgtest.Start(t)
	cmd := newRootCmd()
	cmd.SetArgs([]string{"server", "--database-url", url, "--listen", "127.0.0.1:0", "--insecure-no-auth"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.ExecuteContext(t.Context())

	require.ErrorContains(t, err, "bloomery migrate up")
}
