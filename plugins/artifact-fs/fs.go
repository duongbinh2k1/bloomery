// Package artifactfs is the builtin `fs` artifact store: files under a
// directory on the server's disk.
//
// It may only import pkg/.
package artifactfs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
)

// Name is the store's registered name.
const Name = "fs"

func init() {
	artifact.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (artifact.Store, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c)
	})
}

// Config configures the store.
type Config struct {
	Dir string `json:"dir"`
}

// Store keeps objects as files under a directory.
type Store struct{ dir string }

// New creates the directory if needed.
func New(cfg Config) (*Store, error) {
	if cfg.Dir == "" {
		return nil, errors.New("artifact fs: dir is required")
	}
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("artifact fs: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".tmp"), 0o700); err != nil {
		return nil, fmt.Errorf("artifact fs: %w", err)
	}
	return &Store{dir: dir}, nil
}

// Info implements artifact.Store.
func (s *Store) Info() artifact.Info { return artifact.Info{Name: Name} }

func (s *Store) path(key string) (string, error) {
	if err := artifact.ValidateKey(key); err != nil {
		return "", err
	}
	if key == ".tmp" || filepath.Dir(filepath.FromSlash(key)) == ".tmp" {
		return "", fmt.Errorf("artifact: invalid key %q", key)
	}
	return filepath.Join(s.dir, filepath.FromSlash(key)), nil
}

// Put implements artifact.Store. It writes to a temporary file and renames
// it into place, so readers never see a partial object.
func (s *Store) Put(_ context.Context, key string, r io.Reader) (artifact.Object, error) {
	p, err := s.path(key)
	if err != nil {
		return artifact.Object{}, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return artifact.Object{}, fmt.Errorf("artifact fs: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Join(s.dir, ".tmp"), "put-")
	if err != nil {
		return artifact.Object{}, fmt.Errorf("artifact fs: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return artifact.Object{}, fmt.Errorf("artifact fs: write %s: %w", key, err)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return artifact.Object{}, fmt.Errorf("artifact fs: %w", err)
	}
	obj := artifact.Object{Key: key, URI: "file://" + filepath.ToSlash(p), Size: n}
	copy(obj.SHA256[:], h.Sum(nil))
	return obj, nil
}

// Get implements artifact.Store.
func (s *Store) Get(_ context.Context, key string) (io.ReadCloser, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", artifact.ErrNotFound, key)
	}
	if err != nil {
		return nil, fmt.Errorf("artifact fs: %w", err)
	}
	return f, nil
}

// Delete implements artifact.Store.
func (s *Store) Delete(_ context.Context, key string) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("artifact fs: %w", err)
	}
	return nil
}
