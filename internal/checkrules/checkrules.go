// Package checkrules keeps the check rule bundles packs ship (ADR 0050):
// the lint configuration, architecture rules and thresholds a project's
// checks read, pushed once and pinned by digest in a Pack. Holdout
// bundles (ADR 0058) are kept the same way.
package checkrules

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/bundlestore"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ErrNotFound is returned for a digest with no stored bundle.
var ErrNotFound = bundlestore.ErrNotFound

// Store keeps bundles under check-rules/sha256/<hex>.tar.
type Store struct {
	bundles *bundlestore.Store
}

// NewStore returns a check rules store over arts.
func NewStore(arts artifact.Store) *Store {
	return &Store{bundles: bundlestore.New(arts, "check-rules")}
}

// Put checks data as a canonical bundle and stores it.
func (s *Store) Put(ctx context.Context, data []byte) (bundle.Bundle, error) {
	b, err := bundle.Canonical(data)
	if err != nil {
		return bundle.Bundle{}, fmt.Errorf("check rules: %w; build it with `bloomery check-rules push`", err)
	}
	if err := s.bundles.Put(ctx, b); err != nil {
		return bundle.Bundle{}, fmt.Errorf("check rules: %w", err)
	}
	return b, nil
}

// Get returns the stored bytes of the bundle with digest, checked against it.
func (s *Store) Get(ctx context.Context, digest string) ([]byte, error) {
	data, err := s.bundles.Get(ctx, digest)
	if err != nil {
		return nil, err
	}
	if _, err := bundle.Open(data, digest); err != nil {
		return nil, fmt.Errorf("check rules: %w", err)
	}
	return data, nil
}

// Admit is a resource admission hook: a Pack's checkRules and holdout
// must name stored bundles, so a run never freezes a bundle no runner can
// fetch (ADR 0050, ADR 0058).
func (s *Store) Admit(ctx context.Context, obj api.Object) error {
	if obj.Kind != api.KindPack {
		return nil
	}
	spec, err := api.DecodeSpec[api.PackSpec](obj)
	if err != nil {
		return err
	}
	if spec.CheckRules != nil {
		if err := s.stored(ctx, "checkRules", "check-rules", spec.CheckRules.Digest); err != nil {
			return err
		}
	}
	if spec.Holdout != nil {
		if strings.TrimSpace(spec.Holdout.Run) == "" {
			return errors.New("pack: spec.holdout.run is empty")
		}
		return s.stored(ctx, "holdout", "holdout", spec.Holdout.Digest)
	}
	return nil
}

// stored checks that the bundle a Pack field pins is held; command is the
// bloomery subcommand that pushes it.
func (s *Store) stored(ctx context.Context, field, command, digest string) error {
	if !bundle.ValidDigest(digest) {
		return fmt.Errorf("pack: spec.%s.digest %q is not sha256:<hex>; push the bundle with `bloomery %s push`", field, digest, command)
	}
	if _, err := s.Get(ctx, digest); err != nil {
		return fmt.Errorf("pack: spec.%s: %w; push the bundle with `bloomery %s push`", field, err, command)
	}
	return nil
}
