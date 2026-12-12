// Package file is the builtin `file` secret store (ADR 0038): one file per
// secret under a directory, as Kubernetes secret volumes, the Secrets Store
// CSI driver and Vault Agent templates write them. Files are read again on
// every Get, so a rotated file is picked up.
package file

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// Name is the store's registered name.
const Name = "file"

// maxSize bounds a secret file.
const maxSize = 1 << 20

func init() {
	secrets.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (secrets.Store, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c)
	})
}

// Config configures the store.
type Config struct {
	// Dir holds the secret files; paths are relative to it and cannot
	// leave it.
	Dir string `json:"dir"`
}

// Store reads files under one directory.
type Store struct{ dir string }

// New checks that dir is a directory.
func New(c Config) (*Store, error) {
	if c.Dir == "" {
		return nil, errors.New("secrets file: dir is required")
	}
	fi, err := os.Stat(c.Dir)
	if err != nil {
		return nil, fmt.Errorf("secrets file: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("secrets file: %s is not a directory", c.Dir)
	}
	return &Store{dir: c.Dir}, nil
}

// Info implements secrets.Store.
func (s *Store) Info() secrets.Info { return secrets.Info{Name: Name} }

// Get implements secrets.Store. The file's content, without a trailing
// newline, is the secret; with key, the file must hold a JSON object and
// the key's string value is the secret. Version is the file's modification
// time.
func (s *Store) Get(_ context.Context, path, key string) (secrets.Secret, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return secrets.Secret{}, fmt.Errorf("secrets file: %w", err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(path) // os.Root refuses paths that leave dir, symlinks included
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return secrets.Secret{}, fmt.Errorf("secrets file: %s: %w", path, secrets.ErrNotFound)
	case errors.Is(err, fs.ErrPermission):
		return secrets.Secret{}, fmt.Errorf("secrets file: %s: %w", path, secrets.ErrForbidden)
	case err != nil:
		return secrets.Secret{}, fmt.Errorf("secrets file: %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return secrets.Secret{}, fmt.Errorf("secrets file: %s: %w", path, err)
	}
	if fi.IsDir() {
		return secrets.Secret{}, fmt.Errorf("secrets file: %s is a directory: %w", path, secrets.ErrNotFound)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return secrets.Secret{}, fmt.Errorf("secrets file: %s: %w", path, err)
	}
	if len(raw) > maxSize {
		return secrets.Secret{}, fmt.Errorf("secrets file: %s is larger than %d bytes", path, maxSize)
	}
	value, err := pick(path, key, raw)
	if err != nil {
		return secrets.Secret{}, err
	}
	return secrets.Secret{Value: value, Version: fi.ModTime().UTC().Format("20060102T150405.000000000Z")}, nil
}

func pick(path, key string, raw []byte) (string, error) {
	if key == "" {
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", fmt.Errorf("secrets file: %s: key %q needs a JSON object in the file", path, key)
	}
	v, ok := fields[key]
	if !ok {
		return "", fmt.Errorf("secrets file: %s has no key %q: %w", path, key, secrets.ErrNotFound)
	}
	str, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("secrets file: %s: key %q is not a string", path, key)
	}
	return str, nil
}
