package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

// DefaultListen is the server's listen address when none is configured (DESIGN §27.1).
const DefaultListen = ":8080"

// EnvDatabaseURL names the environment variable holding the database URL.
const EnvDatabaseURL = "BLOOMERY_DATABASE_URL"

// Config is the subset of server.yaml implemented so far (DESIGN §27.1).
// Unknown keys are rejected so a setting that is not implemented yet is never silently ignored.
type Config struct {
	Listen   string         `yaml:"listen"`
	Database DatabaseConfig `yaml:"database"`
}

// DatabaseConfig configures the PostgreSQL connection.
type DatabaseConfig struct {
	// URL contains credentials: never log it.
	URL string `yaml:"url"`
}

// Overrides are values from flags; empty fields leave the config unchanged.
type Overrides struct {
	Listen      string
	DatabaseURL string
}

// ResolveConfig builds the effective config with precedence
// flags > environment (BLOOMERY_DATABASE_URL) > config file > defaults.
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
	if flags.Listen != "" {
		cfg.Listen = flags.Listen
	}
	if flags.DatabaseURL != "" {
		cfg.Database.URL = flags.DatabaseURL
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	if cfg.Database.URL == "" {
		return Config{}, fmt.Errorf("database url is required: set database.url, %s or --database-url", EnvDatabaseURL)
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
