// Package bundlestore keeps pushed bundles (pkg/bundle) in the artifact
// store, keyed by digest: skills (ADR 0025) and pack check rules (ADR 0050).
package bundlestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
)

// ErrNotFound is returned for a digest with no stored bundle.
var ErrNotFound = errors.New("bundle not found")

// SecretsError refuses a bundle that looks like it carries credentials.
type SecretsError struct{ Findings []bundle.Finding }

func (e *SecretsError) Error() string {
	parts := make([]string, len(e.Findings))
	for i, f := range e.Findings {
		parts[i] = f.String()
	}
	return "the bundle looks like it contains secrets; remove them and push again: " + strings.Join(parts, ", ")
}

// Store keeps bundles under <prefix>/sha256/<hex>.tar.
type Store struct {
	arts   artifact.Store
	prefix string
}

// New returns a store over arts for bundles under prefix.
func New(arts artifact.Store, prefix string) *Store { return &Store{arts: arts, prefix: prefix} }

func (s *Store) key(digest string) (string, error) {
	if !bundle.ValidDigest(digest) {
		return "", fmt.Errorf("invalid digest %q", digest)
	}
	return s.prefix + "/sha256/" + strings.TrimPrefix(digest, "sha256:") + ".tar", nil
}

// Put stores a checked bundle after refusing one that looks like it holds
// secrets.
func (s *Store) Put(ctx context.Context, b bundle.Bundle) error {
	if found := bundle.ScanSecrets(b.Files); len(found) > 0 {
		return &SecretsError{Findings: found}
	}
	k, err := s.key(b.Digest)
	if err != nil {
		return err
	}
	if _, err := s.arts.Put(ctx, k, bytes.NewReader(b.Tar)); err != nil {
		return fmt.Errorf("store bundle: %w", err)
	}
	return nil
}

// Get returns the stored bytes of the bundle with digest. Callers open
// them with bundle.Open, which checks the digest.
func (s *Store) Get(ctx context.Context, digest string) ([]byte, error) {
	k, err := s.key(digest)
	if err != nil {
		return nil, err
	}
	rc, err := s.arts.Get(ctx, k)
	if errors.Is(err, artifact.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, digest)
	}
	if err != nil {
		return nil, fmt.Errorf("read bundle: %w", err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, bundle.MaxBytes*2))
	if err != nil {
		return nil, fmt.Errorf("read bundle: %w", err)
	}
	return data, nil
}
