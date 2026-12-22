package runner

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/secrets"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"

	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// PluginConfig selects a builtin plugin and its configuration.
type PluginConfig struct {
	Plugin string         `yaml:"plugin"`
	Config map[string]any `yaml:"config"`
}

// Config is runner.yaml (DESIGN §27.2).
type Config struct {
	Server string `yaml:"server"`
	Name   string `yaml:"name"`
	// CredentialFile holds the runner credential once registered.
	CredentialFile string `yaml:"credentialFile"`
	// JoinToken registers the runner when CredentialFile does not exist yet.
	// Prefer JoinTokenFile or BLOOMERY_JOIN_TOKEN over writing it here.
	JoinToken     string `yaml:"joinToken"`
	JoinTokenFile string `yaml:"joinTokenFile"`
	// KeyFile is the Ed25519 signing key, created on first start. It must
	// not be under WorkDir or CacheDir (both are mounted into sandboxes).
	KeyFile   string       `yaml:"keyFile"`
	Labels    []string     `yaml:"labels"`
	Capacity  int          `yaml:"capacity"`
	Sandbox   PluginConfig `yaml:"sandbox"`
	Harnesses []string     `yaml:"harnesses"`
	// HarnessPlugins maps a harness name to the plugin serving it, so
	// several names can share one plugin (ADR 0030: `codex: cli`); a name
	// without an entry is served by the plugin of the same name.
	HarnessPlugins map[string]string `yaml:"harnessPlugins"`
	// HarnessConfig holds per-harness plugin configs, keyed by name.
	HarnessConfig map[string]map[string]any `yaml:"harnessConfig"`
	// CacheDir holds repository mirrors (mounted read-only later).
	// EgressNames resolves the special egress names in a JobSpec's
	// allowlist (DESIGN §13.3): gateway, registry, and git (default: the
	// repository's host). Unresolved special names are dropped.
	EgressNames map[string]string `yaml:"egressNames"`
	CacheDir    string            `yaml:"cacheDir"`
	// CacheRetention is how long an unused mirror or built template is
	// kept (ADR 0081): zero is DefaultCacheRetention, negative keeps them
	// forever.
	CacheRetention time.Duration `yaml:"cacheRetention"`
	// WorkDir holds task workspaces (each mounted into its sandbox).
	WorkDir string `yaml:"workDir"`
	// GitAuthor is the commit identity (DESIGN §12.4: the service identity).
	GitAuthorName  string `yaml:"gitAuthorName"`
	GitAuthorEmail string `yaml:"gitAuthorEmail"`
	// Telemetry exports traces over OTLP/HTTP (DESIGN §22.1); off by default.
	Telemetry telemetry.Config `yaml:"telemetry"`
	// Plugins declares out-of-process plugins by name (DESIGN §23.2); the
	// sandbox and harness settings may then use those names.
	Plugins map[string]pluginhost.External `yaml:"plugins"`
	// MCPGateway places the gateway sandboxes use to reach http MCP
	// servers; MCPServers holds the credentials it adds, by server name
	// (ADR 0025). Credentials never enter the sandbox.
	MCPGateway MCPGatewayConfig           `yaml:"mcpGateway"`
	MCPServers map[string]MCPServerConfig `yaml:"mcpServers"`
	// ProviderKey is the model provider key agents use when the server's
	// gateway issues none, as with the passthrough gateway (DESIGN §16.1).
	// Development only: nothing caps spend while a task runs.
	ProviderKey ProviderKeyConfig `yaml:"providerKey"`
	// Secrets maps the secret names this file uses (providerKey.env,
	// headersFromEnv, plugin env) to secret stores (ADR 0038); unmapped
	// names are read from the environment.
	Secrets secrets.Config `yaml:"secrets"`
}

// ProviderKeyConfig names the environment variable that holds the provider
// key, never the key itself, and the endpoint the harness calls with it.
type ProviderKeyConfig struct {
	Env string `yaml:"env"`
	// BaseURL is optional: the harness's default endpoint when empty. When
	// set, the egress name `gateway` resolves to its host.
	BaseURL string `yaml:"baseURL"`
}

// check validates the provider key settings; the key must be set at start.
func (p ProviderKeyConfig) check() error {
	if p.Env == "" {
		if p.BaseURL != "" {
			return errors.New("runner config: providerKey.baseURL needs providerKey.env")
		}
		return nil
	}
	if !envName.MatchString(p.Env) {
		return fmt.Errorf("runner config: providerKey.env: %q is not an environment variable name", p.Env)
	}
	if p.BaseURL != "" {
		u, err := url.Parse(p.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("runner config: providerKey.baseURL: %q is not an http(s) URL", p.BaseURL)
		}
	}
	return nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Defaults.
const (
	DefaultCapacity    = 1
	DefaultAuthorName  = "Bloomery Runner"
	DefaultAuthorEmail = "runner@bloomery.invalid"
)

// withDefaults fills unset fields and checks the result.
func (c Config) withDefaults() (Config, error) {
	if c.Server == "" {
		return c, errors.New("runner config: server is required")
	}
	c.Server = strings.TrimRight(c.Server, "/")
	if c.Name == "" {
		h, err := os.Hostname()
		if err != nil {
			return c, fmt.Errorf("runner config: name: %w", err)
		}
		c.Name = h
	}
	if c.Capacity <= 0 {
		c.Capacity = DefaultCapacity
	}
	if c.Sandbox.Plugin == "" {
		c.Sandbox.Plugin = "process"
	}
	if len(c.Harnesses) == 0 {
		c.Harnesses = []string{"mock"}
	}
	if c.GitAuthorName == "" {
		c.GitAuthorName = DefaultAuthorName
	}
	if c.GitAuthorEmail == "" {
		c.GitAuthorEmail = DefaultAuthorEmail
	}
	if c.CacheRetention == 0 {
		c.CacheRetention = DefaultCacheRetention
	}
	if c.CacheRetention > 0 && c.CacheRetention < MinCacheRetention {
		return c, fmt.Errorf("runner config: cacheRetention %s must be at least %s, zero for the default or negative to keep forever", c.CacheRetention, MinCacheRetention)
	}
	for _, f := range []struct{ name, val string }{
		{"credentialFile", c.CredentialFile}, {"keyFile", c.KeyFile}, {"cacheDir", c.CacheDir}, {"workDir", c.WorkDir},
	} {
		if f.val == "" {
			return c, fmt.Errorf("runner config: %s is required", f.name)
		}
	}
	for _, p := range []*string{&c.CredentialFile, &c.KeyFile, &c.CacheDir, &c.WorkDir, &c.JoinTokenFile} {
		if *p == "" {
			continue
		}
		abs, err := filepath.Abs(*p)
		if err != nil {
			return c, fmt.Errorf("runner config: %w", err)
		}
		*p = abs
	}
	for name, plug := range c.HarnessPlugins {
		if !slices.Contains(c.Harnesses, name) {
			return c, fmt.Errorf("runner config: harnessPlugins.%s: %s is not listed in harnesses", name, name)
		}
		if plug == "" {
			return c, fmt.Errorf("runner config: harnessPlugins.%s: plugin name is empty", name)
		}
	}
	if err := c.ProviderKey.check(); err != nil {
		return c, err
	}
	// Secrets never live where a sandbox can see them (CLAUDE.md, DESIGN §19.3).
	mounted := []string{c.WorkDir, c.CacheDir}
	for _, secret := range []string{c.KeyFile, c.CredentialFile} {
		if err := outside(secret, mounted); err != nil {
			return c, fmt.Errorf("runner config: %w", err)
		}
	}
	return c, nil
}

// harnessPlugin is the plugin that serves a harness name.
func (c Config) harnessPlugin(name string) string {
	if p := c.HarnessPlugins[name]; p != "" {
		return p
	}
	return name
}

// outside fails when path is inside any of dirs, after resolving symlinks.
func outside(path string, dirs []string) error {
	p, err := resolve(path)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		rd, err := resolve(d)
		if err != nil {
			return err
		}
		if p == rd || strings.HasPrefix(p, rd+string(filepath.Separator)) {
			return fmt.Errorf("%s is inside %s, which is mounted into sandboxes", path, d)
		}
	}
	return nil
}

// resolve makes path absolute and resolves symlinks in its longest existing
// prefix, so a path that does not exist yet is still compared correctly.
func resolve(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	rest := []string{}
	cur := abs
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(append([]string{r}, rest...)...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("resolve %s: %w", path, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}
