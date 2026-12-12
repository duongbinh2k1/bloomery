// Package signerfile is the builtin `file` signer (DESIGN §19.3): an Ed25519
// key in a PEM file on disk, mode 0600. For development, and for runners
// once they have container-or-better sandboxes. The key file must never be
// inside a directory mounted into a sandbox; callers check that.
//
// It may only import pkg/.
package signerfile

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
)

// Name is the signer's registered name.
const Name = "file"

func init() {
	signer.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (signer.Signer, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return Open(c)
	})
}

// Config configures the signer.
type Config struct {
	Path string `json:"path"`
	// Create generates a new key when Path does not exist.
	Create bool `json:"create,omitempty"`
}

// Signer signs with an Ed25519 key loaded from disk.
type Signer struct {
	key   ed25519.PrivateKey
	keyID string
}

// Open loads (or, with Create, generates) the key at cfg.Path. It refuses a
// key file readable by group or others.
func Open(cfg Config) (*Signer, error) {
	if cfg.Path == "" {
		return nil, errors.New("signer file: path is required")
	}
	st, err := os.Stat(cfg.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && cfg.Create:
		if err := generate(cfg.Path); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, fmt.Errorf("signer file: %w", err)
	case st.Mode().Perm()&0o077 != 0:
		return nil, fmt.Errorf("signer file: %s has mode %v; it must not be readable by group or others (chmod 600)", cfg.Path, st.Mode().Perm())
	}
	raw, err := os.ReadFile(cfg.Path)
	if err != nil {
		return nil, fmt.Errorf("signer file: %w", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("signer file: %s is not a PEM PRIVATE KEY", cfg.Path)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("signer file: %w", err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("signer file: %s holds a %T, want Ed25519", cfg.Path, parsed)
	}
	id, err := signer.KeyIDOf(key.Public())
	if err != nil {
		return nil, err
	}
	return &Signer{key: key, keyID: id}, nil
}

func generate(path string) error {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("signer file: generate: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("signer file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("signer file: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("signer file: %w", err)
	}
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		_ = f.Close()
		return fmt.Errorf("signer file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("signer file: %w", err)
	}
	return nil
}

// KeyID implements signer.Signer.
func (s *Signer) KeyID() string { return s.keyID }

// PublicKey implements signer.Signer.
func (s *Signer) PublicKey() crypto.PublicKey { return s.key.Public() }

// Sign implements signer.Signer.
func (s *Signer) Sign(_ context.Context, payload []byte) ([]byte, error) {
	return ed25519.Sign(s.key, payload), nil
}
