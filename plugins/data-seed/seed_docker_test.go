//go:build docker

package dataseed

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/data"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	sandboxdocker "github.com/duongbinh2k1/bloomery/plugins/sandbox-docker"
)

const pgImage = "docker.io/library/postgres:18-alpine"

// TestSeedPostgres seeds a real database next to a docker sandbox and
// queries it from inside the sandbox.
func TestSeedPostgres(t *testing.T) {
	ctx := t.Context()
	sb, err := sandboxdocker.New(sandboxdocker.Config{}).Create(ctx, sandbox.Spec{
		Template: sandbox.TemplateRef{Image: pgImage}, Workdir: "/workspace",
		Mounts:  []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
		Timeout: 5 * time.Minute,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	require.NoError(t, sb.PutFiles(ctx, []sandbox.File{
		{Path: "fixtures/schema.sql", Data: []byte("create table greetings(name text);")},
		{Path: "fixtures/rows.sql", Data: []byte("insert into greetings values ('Ada'), ('Grace');")},
	}))
	h, err := Seed{}.Provision(ctx, data.Plan{Name: "greetings", Mode: "seed",
		Seed: &data.SeedPlan{Image: pgImage, Fixtures: []string{"fixtures/schema.sql", "fixtures/rows.sql"}}}, sb)
	require.NoError(t, err)

	var out, errb bytes.Buffer
	res, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"psql", "-tAc", "select string_agg(name, ',' order by name) from greetings"},
		Env: h.Env, Stdout: &out, Stderr: &errb})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, errb.String())
	require.Equal(t, "Ada,Grace\n", out.String(), "fixtures loaded before Provision returned")

	require.NoError(t, Seed{}.Release(ctx, sb, h))
	res, err = sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"psql", "-tAc", "select 1"}, Env: h.Env})
	require.NoError(t, err)
	require.NotEqual(t, 0, res.ExitCode, "released database is gone")
}
