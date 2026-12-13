package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"

	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/retention"
	"github.com/duongbinh2k1/bloomery/internal/scim"
	"github.com/duongbinh2k1/bloomery/internal/secrets"
	"github.com/duongbinh2k1/bloomery/internal/skills"
	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// DefaultListen is the server's listen address when none is configured (DESIGN §27.1).
const DefaultListen = ":8080"

// EnvDatabaseURL names the environment variable holding the database URL.
const EnvDatabaseURL = "BLOOMERY_DATABASE_URL"

// EnvDatabaseDirectURL names the environment variable holding the direct
// database URL (DatabaseConfig.DirectURL).
const EnvDatabaseDirectURL = "BLOOMERY_DATABASE_DIRECT_URL"

// Config is the subset of server.yaml implemented so far (DESIGN §27.1).
// Unknown keys are rejected so a setting that is not implemented yet is never silently ignored.
type Config struct {
	Listen string `yaml:"listen"`
	// PublicURL is where people reach the UI, e.g.
	// https://bloomery.example.com; replies on issues link runs there.
	PublicURL string         `yaml:"publicURL"`
	Database  DatabaseConfig `yaml:"database"`
	Auth      AuthConfig     `yaml:"auth"`
	// SCM maps repository provider names (Project spec.repo.provider) to
	// their plugin configs. Unset means {local: {}}.
	SCM map[string]map[string]any `yaml:"scm"`
	// Chat maps chat provider names (Project spec.chat.provider) to their
	// plugin configs, e.g. {slack: {botTokenEnv: SLACK_BOT_TOKEN}}
	// (ADR 0037). Unset means no chat.
	Chat map[string]map[string]any `yaml:"chat"`
	// Trackers maps issue tracker names (Project spec.tracker.provider)
	// to their plugin configs, e.g. {jira: {url, email, tokenEnv}} (ADR
	// 0039). Unset means no tracker.
	Trackers map[string]map[string]any `yaml:"trackers"`
	// Knowledge configures where KnowledgeSource documents come from
	// (ADR 0026).
	Knowledge KnowledgeConfig `yaml:"knowledge"`
	// Skills configures where the server may fetch Skill bundles from
	// (ADR 0076).
	Skills SkillsConfig `yaml:"skills"`
	// ArtifactStore holds task artifacts. Unset means the fs plugin under
	// ./.bloomery/artifacts.
	ArtifactStore PluginConfig `yaml:"artifactStore"`
	// Signer signs node and run attestations and audit checkpoints. Unset
	// means the file signer with a key at ./.bloomery/server-key.pem,
	// created on first start.
	Signer PluginConfig `yaml:"signer"`
	// Gateway issues per-task model keys (DESIGN §16). Unset means passthrough.
	Gateway PluginConfig `yaml:"gateway"`
	Audit   AuditConfig  `yaml:"audit"`
	// EventSinks receive outbox events (DESIGN §21); none by default.
	EventSinks []EventSinkConfig `yaml:"eventSinks"`
	Events     EventsConfig      `yaml:"events"`
	// Retention bounds how long bookkeeping rows are kept (ADR 0071).
	Retention RetentionConfig `yaml:"retention"`
	// Telemetry exports traces over OTLP/HTTP (DESIGN §22.1); off by default.
	Telemetry telemetry.Config `yaml:"telemetry"`
	// Plugins declares out-of-process plugins by name (DESIGN §23.2); the
	// scm, signer and gateway settings may then use those names.
	Plugins map[string]pluginhost.External `yaml:"plugins"`
	// PluginTrust holds the keys PluginInstall artifacts must be signed
	// with, and where verified binaries are cached.
	PluginTrust PluginTrustConfig `yaml:"pluginTrust"`
	// Secrets maps the secret names other settings use (tokenEnv, ...)
	// to secret stores (ADR 0038); unmapped names are read from the
	// environment.
	Secrets secrets.Config `yaml:"secrets"`
}

// PluginTrustConfig configures OCI plugin installs (DESIGN §23.3).
type PluginTrustConfig struct {
	// PublicKeys are PEM files of the cosign keys trusted for
	// PluginInstall resources. Empty means PluginInstalls are ignored.
	PublicKeys []string `yaml:"publicKeys"`
	// CacheDir holds verified plugin binaries; default .bloomery/plugins.
	CacheDir string `yaml:"cacheDir"`
}

// DefaultPluginCacheDir is relative to the working directory.
const DefaultPluginCacheDir = ".bloomery/plugins"

// AuditConfig configures the audit log (DESIGN §20).
type AuditConfig struct {
	// CheckpointInterval is how often the server signs a checkpoint of each
	// org's chain head. Zero means one hour.
	CheckpointInterval time.Duration `yaml:"checkpointInterval"`
}

// EventSinkConfig is one event sink: a named plugin and the event types
// (path.Match patterns, e.g. dev.bloomery.budget.*) it receives.
type EventSinkConfig struct {
	Name   string         `yaml:"name"`
	Plugin string         `yaml:"plugin"`
	Config map[string]any `yaml:"config"`
	Types  []string       `yaml:"types"`
}

// EventsConfig tunes the event dispatcher. Zero values take the defaults:
// retries start at 30s, double up to 1h, and stop after 24h.
type EventsConfig struct {
	Source       string        `yaml:"source"`
	PollInterval time.Duration `yaml:"pollInterval"`
	RetryBase    time.Duration `yaml:"retryBase"`
	RetryMax     time.Duration `yaml:"retryMax"`
	RetryFor     time.Duration `yaml:"retryFor"`
}

// RetentionConfig bounds how long rows that would otherwise grow forever
// are kept (ADR 0071). Zero takes the default, a negative value keeps the
// rows forever, and a positive one must be at least retention.Minimum.
// The audit log is never pruned.
type RetentionConfig struct {
	// Events applies to dispatched outbox rows and finished deliveries
	// (default 720h); pending deliveries are always kept.
	Events time.Duration `yaml:"events"`
	// IdempotencyKeys applies to the keys of StartRun and SendSignal
	// (default 168h).
	IdempotencyKeys time.Duration `yaml:"idempotencyKeys"`
}

func (c RetentionConfig) validate() error {
	for _, f := range []struct {
		key string
		d   time.Duration
	}{{"retention.events", c.Events}, {"retention.idempotencyKeys", c.IdempotencyKeys}} {
		if f.d > 0 && f.d < retention.Minimum {
			return fmt.Errorf("%s %s must be at least %s, zero for the default or negative to keep forever", f.key, f.d, retention.Minimum)
		}
	}
	return nil
}

// SkillsConfig is server.yaml skills (ADR 0076).
type SkillsConfig struct {
	// Sources bounds the git and OCI sources Skills may name; empty
	// allowedHosts turns fetching off.
	Sources skills.SourcesConfig `yaml:"sources"`
}

// KnowledgeConfig holds the knowledge connectors a KnowledgeSource may
// name (spec.connector), each a builtin connector plugin with the
// credentials and limits its sources must stay within.
type KnowledgeConfig struct {
	Connectors map[string]PluginConfig `yaml:"connectors"`
}

// PluginConfig selects a builtin plugin and its configuration (DESIGN §27.1).
type PluginConfig struct {
	Plugin string         `yaml:"plugin"`
	Config map[string]any `yaml:"config"`
}

// Default artifact store location, relative to the working directory.
const DefaultArtifactDir = ".bloomery/artifacts"

// DefaultServerKey is the default server signing key, relative to the
// working directory.
const DefaultServerKey = ".bloomery/server-key.pem"

// DefaultSigner is the file signer at path, created on first start.
func DefaultSigner(path string) PluginConfig {
	return PluginConfig{Plugin: "file", Config: map[string]any{"path": path, "create": true}}
}

// AuthConfig configures authentication (DESIGN §11.1). UsersFile, OIDC, or
// Disabled is required, so a server never runs open by accident.
type AuthConfig struct {
	// UsersFile holds static users and their bearer tokens.
	UsersFile string `yaml:"usersFile"`
	// OIDC enables browser sign-in (authorization code + PKCE).
	OIDC *authn.OIDCConfig `yaml:"oidc"`
	// TokenLogin lets browsers sign in by pasting a token; off by default.
	TokenLogin bool `yaml:"tokenLogin"`
	// SessionTTL is the browser session lifetime (default 12h).
	SessionTTL time.Duration `yaml:"sessionTTL"`
	// Disabled turns authentication and authorization off (local testing only).
	Disabled bool `yaml:"disabled"`
	// SCIM lets the identity provider provision users and groups (ADR 0048).
	SCIM *scim.Config `yaml:"scim"`
}

// DatabaseConfig configures the PostgreSQL connection.
type DatabaseConfig struct {
	// URL contains credentials: never log it. It may go through a
	// transaction-mode pooler such as PgBouncer (DESIGN §9.2).
	URL string `yaml:"url"`
	// DirectURL is a direct or session-mode connection for the engine's
	// LISTEN, which a transaction-mode pooler does not serve; empty uses
	// URL. Contains credentials: never log it.
	DirectURL string `yaml:"directUrl"`
}

// Overrides are values from flags; empty fields leave the config unchanged.
type Overrides struct {
	Listen      string
	DatabaseURL string
	UsersFile   string
	NoAuth      bool
}

// ResolveConfig builds the effective config with precedence
// flags > environment (BLOOMERY_DATABASE_URL, BLOOMERY_DATABASE_DIRECT_URL)
// > config file > defaults.
// path may be empty to skip the file.
func ResolveConfig(path string, getenv func(string) string, flags Overrides) (Config, error) {
	cfg := Config{}
	if path != "" {
		f, err := os.Open(path) //nolint:gosec // path is an operator-supplied config file
		if err != nil {
			return Config{}, fmt.Errorf("open config: %w", err)
		}
		defer func() { _ = f.Close() }()
		if cfg, err = decodeConfig(f); err != nil {
			return Config{}, fmt.Errorf("config %s: %w", path, err)
		}
	}
	if v := getenv(EnvDatabaseURL); v != "" {
		cfg.Database.URL = v
	}
	if v := getenv(EnvDatabaseDirectURL); v != "" {
		cfg.Database.DirectURL = v
	}
	if flags.Listen != "" {
		cfg.Listen = flags.Listen
	}
	if flags.DatabaseURL != "" {
		cfg.Database.URL = flags.DatabaseURL
	}
	if flags.UsersFile != "" {
		cfg.Auth.UsersFile = flags.UsersFile
	}
	if flags.NoAuth {
		cfg.Auth.Disabled = true
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	if cfg.SCM == nil {
		cfg.SCM = map[string]map[string]any{"local": {}}
	}
	if cfg.ArtifactStore.Plugin == "" {
		cfg.ArtifactStore = PluginConfig{Plugin: "fs", Config: map[string]any{"dir": DefaultArtifactDir}}
	}
	if cfg.Signer.Plugin == "" {
		cfg.Signer = DefaultSigner(DefaultServerKey)
	}
	if cfg.Gateway.Plugin == "" {
		cfg.Gateway = PluginConfig{Plugin: "passthrough"}
	}
	if cfg.PublicURL != "" {
		u, err := url.Parse(cfg.PublicURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return Config{}, fmt.Errorf("publicURL %q must be an absolute http(s) URL without query or fragment", cfg.PublicURL)
		}
		cfg.PublicURL = strings.TrimSuffix(cfg.PublicURL, "/")
	}
	if err := cfg.Retention.validate(); err != nil {
		return Config{}, err
	}
	if err := cfg.Skills.Sources.Validate(); err != nil {
		return Config{}, err
	}
	if cfg.Database.URL == "" {
		return Config{}, fmt.Errorf("database url is required: set database.url, %s or --database-url", EnvDatabaseURL)
	}
	configured := cfg.Auth.UsersFile != "" || cfg.Auth.OIDC != nil
	if !configured && !cfg.Auth.Disabled {
		return Config{}, errors.New("authentication is not configured: set auth.usersFile (or --users-file) or auth.oidc, or auth.disabled / --insecure-no-auth for local testing")
	}
	if configured && cfg.Auth.Disabled {
		return Config{}, errors.New("auth.disabled is mutually exclusive with auth.usersFile and auth.oidc")
	}
	if cfg.Auth.SCIM != nil && cfg.Auth.Disabled {
		return Config{}, errors.New("auth.scim needs authentication: it cannot be used with auth.disabled")
	}
	return cfg, nil
}

func decodeConfig(r io.Reader) (Config, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Config{}, fmt.Errorf("read: %w", err)
	}
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse: %w", err)
	}
	return cfg, nil
}
