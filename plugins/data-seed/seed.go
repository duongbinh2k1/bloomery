// Package dataseed is the builtin `seed` and `none` data providers (DESIGN
// §14). `seed` starts a database container next to the sandbox, on its
// private network, and loads fixtures from the workspace through the image's
// init directory. It may only import pkg/.
package dataseed

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/data"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

const (
	// ServiceName is the host name sandbox commands reach the database by.
	ServiceName = "db"
	// InitDir is where fixtures go: postgres, mysql, mariadb and mongo
	// images load *.sql / *.sh / *.js files from it on first start.
	InitDir = "/docker-entrypoint-initdb.d"
	// DefaultPassword is used for images that refuse to start without one.
	// The database is reachable only from this sandbox.
	DefaultPassword = "bloomery"
)

func init() {
	data.Builtins.Register("none", func(context.Context, plugin.Config, plugin.Host) (data.Provider, error) { return None{}, nil })
	data.Builtins.Register("seed", func(context.Context, plugin.Config, plugin.Host) (data.Provider, error) { return Seed{}, nil })
}

// None is the `none` mode: no data.
type None struct{}

// Info implements data.Provider.
func (None) Info() data.Info { return data.Info{Name: "none", Mode: "none"} }

// Provision implements data.Provider.
func (None) Provision(context.Context, data.Plan, sandbox.Sandbox) (data.Handle, error) {
	return data.Handle{Env: map[string]string{}}, nil
}

// Release implements data.Provider.
func (None) Release(context.Context, sandbox.Sandbox, data.Handle) error { return nil }

// Seed is the `seed` mode.
type Seed struct{}

// Info implements data.Provider.
func (Seed) Info() data.Info { return data.Info{Name: "seed", Mode: "seed"} }

// kind is the database family, from the image name.
func kind(image string) string {
	name := image
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name, _, _ = strings.Cut(name, ":")
	name, _, _ = strings.Cut(name, "@")
	for _, k := range []string{"postgres", "postgis", "mysql", "mariadb", "mongo", "redis"} {
		if strings.HasPrefix(name, k) {
			return k
		}
	}
	return ""
}

// DefaultPort guesses the port of well-known database images.
func DefaultPort(image string) int {
	switch kind(image) {
	case "postgres", "postgis":
		return 5432
	case "mysql", "mariadb":
		return 3306
	case "mongo":
		return 27017
	case "redis":
		return 6379
	}
	return 0
}

// serviceEnv is the container environment: the plan's, plus a password for
// images that need one.
func serviceEnv(plan *data.SeedPlan) map[string]string {
	env := map[string]string{}
	for k, v := range plan.Env {
		env[k] = v
	}
	set := func(k, v string) {
		if _, ok := env[k]; !ok {
			env[k] = v
		}
	}
	switch kind(plan.Image) {
	case "postgres", "postgis":
		set("POSTGRES_PASSWORD", DefaultPassword)
	case "mysql":
		set("MYSQL_ROOT_PASSWORD", DefaultPassword)
	case "mariadb":
		set("MARIADB_ROOT_PASSWORD", DefaultPassword)
	}
	return env
}

// commandEnv is what sandbox commands get: where the database is, its
// environment, and libpq variables for postgres.
func commandEnv(plan *data.SeedPlan, svcEnv map[string]string, port int) map[string]string {
	env := map[string]string{}
	for k, v := range svcEnv {
		env[k] = v
	}
	env["BLOOMERY_DATA_HOST"] = ServiceName
	env["BLOOMERY_DATA_PORT"] = strconv.Itoa(port)
	if k := kind(plan.Image); k == "postgres" || k == "postgis" {
		user := svcEnv["POSTGRES_USER"]
		if user == "" {
			user = "postgres"
		}
		db := svcEnv["POSTGRES_DB"]
		if db == "" {
			db = user
		}
		env["PGHOST"], env["PGPORT"], env["PGUSER"], env["PGPASSWORD"], env["PGDATABASE"] =
			ServiceName, strconv.Itoa(port), user, svcEnv["POSTGRES_PASSWORD"], db
	}
	return env
}

// Provision implements data.Provider.
func (Seed) Provision(ctx context.Context, plan data.Plan, sb sandbox.Sandbox) (data.Handle, error) {
	sp := plan.Seed
	if sp == nil || sp.Image == "" {
		return data.Handle{}, errors.New("data seed: the plan has no seed image")
	}
	att, ok := sb.(sandbox.Attacher)
	if !ok {
		return data.Handle{}, errors.New("data seed: this sandbox cannot run a database next to it (needs container isolation)")
	}
	port := sp.Port
	if port == 0 {
		port = DefaultPort(sp.Image)
	}
	if port == 0 {
		return data.Handle{}, fmt.Errorf("data seed: no port for image %q; set seed.port", sp.Image)
	}
	var files []sandbox.File
	if len(sp.Fixtures) > 0 {
		got, err := sb.GetFiles(ctx, sp.Fixtures)
		if err != nil {
			return data.Handle{}, fmt.Errorf("data seed: fixtures: %w", err)
		}
		for i, f := range got {
			files = append(files, sandbox.File{Path: fmt.Sprintf("%s/%02d-%s", InitDir, i+1, path.Base(f.Path)), Data: f.Data, Mode: 0o644})
		}
	}
	env := serviceEnv(sp)
	if err := att.Attach(ctx, sandbox.Service{Name: ServiceName, Image: sp.Image, Env: env, Files: files, Port: port}); err != nil {
		return data.Handle{}, fmt.Errorf("data seed: %w", err)
	}
	return data.Handle{ID: ServiceName, Env: commandEnv(sp, env, port)}, nil
}

// Release implements data.Provider.
func (Seed) Release(ctx context.Context, sb sandbox.Sandbox, h data.Handle) error {
	att, ok := sb.(sandbox.Attacher)
	if !ok || h.ID == "" {
		return nil
	}
	return att.Detach(ctx, h.ID)
}
