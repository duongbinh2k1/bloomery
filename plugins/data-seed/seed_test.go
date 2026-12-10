package dataseed

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/data"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

func TestDefaultPortAndKind(t *testing.T) {
	for image, port := range map[string]int{
		"postgres:16": 5432, "docker.io/library/postgres:18-alpine": 5432, "postgis/postgis:16-3.4": 5432,
		"mysql:8": 3306, "mariadb": 3306, "mongo:7": 27017, "redis:7-alpine": 6379, "example/custom-db:1": 0,
		"registry.local:5000/postgres@sha256:abc": 5432,
	} {
		require.Equal(t, port, DefaultPort(image), image)
	}
}

func TestEnv(t *testing.T) {
	sp := &data.SeedPlan{Image: "postgres:16", Env: map[string]string{"POSTGRES_DB": "app"}}
	svc := serviceEnv(sp)
	require.Equal(t, map[string]string{"POSTGRES_DB": "app", "POSTGRES_PASSWORD": DefaultPassword}, svc)
	cmd := commandEnv(sp, svc, 5432)
	require.Equal(t, "db", cmd["PGHOST"])
	require.Equal(t, "postgres", cmd["PGUSER"])
	require.Equal(t, "app", cmd["PGDATABASE"])
	require.Equal(t, DefaultPassword, cmd["PGPASSWORD"])
	require.Equal(t, "5432", cmd["BLOOMERY_DATA_PORT"])

	mysql := serviceEnv(&data.SeedPlan{Image: "mysql:8", Env: map[string]string{"MYSQL_ROOT_PASSWORD": "x"}})
	require.Equal(t, "x", mysql["MYSQL_ROOT_PASSWORD"], "the plan's value wins")
	require.NotContains(t, commandEnv(&data.SeedPlan{Image: "redis"}, nil, 6379), "PGHOST")
}

// attacher is a process sandbox that records attached services.
type attacher struct {
	sandbox.Sandbox
	attached []sandbox.Service
	detached []string
}

func (a *attacher) Attach(_ context.Context, s sandbox.Service) error {
	a.attached = append(a.attached, s)
	return nil
}

func (a *attacher) Detach(_ context.Context, name string) error {
	a.detached = append(a.detached, name)
	return nil
}

func processBox(t *testing.T) sandbox.Sandbox {
	t.Helper()
	sb, err := sandboxprocess.New(sandboxprocess.Config{}).Create(t.Context(), sandbox.Spec{
		Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	return sb
}

func TestProvisionSeed(t *testing.T) {
	ctx := t.Context()
	sb := &attacher{Sandbox: processBox(t)}
	require.NoError(t, sb.PutFiles(ctx, []sandbox.File{{Path: "db/schema.sql", Data: []byte("create table t(x int);")},
		{Path: "db/rows.sql", Data: []byte("insert into t values (1);")}}))
	plan := data.Plan{Name: "orders", Mode: "seed", Seed: &data.SeedPlan{Image: "postgres:16", Fixtures: []string{"db/schema.sql", "db/rows.sql"}}}
	h, err := Seed{}.Provision(ctx, plan, sb)
	require.NoError(t, err)
	require.Len(t, sb.attached, 1)
	svc := sb.attached[0]
	require.Equal(t, "db", svc.Name)
	require.Equal(t, 5432, svc.Port)
	require.Equal(t, "/docker-entrypoint-initdb.d/01-schema.sql", svc.Files[0].Path)
	require.Equal(t, "/docker-entrypoint-initdb.d/02-rows.sql", svc.Files[1].Path, "fixtures load in order")
	require.Equal(t, "create table t(x int);", string(svc.Files[0].Data))
	require.Equal(t, "db", h.Env["PGHOST"])
	require.NoError(t, Seed{}.Release(ctx, sb, h))
	require.Equal(t, []string{"db"}, sb.detached)
}

func TestProvisionSeedErrors(t *testing.T) {
	ctx := t.Context()
	plain := processBox(t)
	_, err := Seed{}.Provision(ctx, data.Plan{Mode: "seed", Seed: &data.SeedPlan{Image: "postgres"}}, plain)
	require.ErrorContains(t, err, "needs container isolation")
	sb := &attacher{Sandbox: plain}
	_, err = Seed{}.Provision(ctx, data.Plan{Mode: "seed"}, sb)
	require.ErrorContains(t, err, "no seed image")
	_, err = Seed{}.Provision(ctx, data.Plan{Mode: "seed", Seed: &data.SeedPlan{Image: "custom/db"}}, sb)
	require.ErrorContains(t, err, "set seed.port")
	_, err = Seed{}.Provision(ctx, data.Plan{Mode: "seed", Seed: &data.SeedPlan{Image: "redis", Fixtures: []string{"missing.sql"}}}, sb)
	require.ErrorContains(t, err, "fixtures")

	h, err := None{}.Provision(ctx, data.Plan{}, plain)
	require.NoError(t, err)
	require.Empty(t, h.Env)
	require.NoError(t, None{}.Release(ctx, plain, h))
	require.Equal(t, "none", None{}.Info().Mode)
	require.Equal(t, "seed", Seed{}.Info().Mode)
}
