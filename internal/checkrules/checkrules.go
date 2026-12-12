// Package checkrules keeps the check rule bundles packs ship (ADR 0050):
// the lint configuration, architecture rules and thresholds a project's
// checks read, pushed once and pinned by digest in a Pack.
package checkrules

import (
	"context"
	"fmt"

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

// Admit is a resource admission hook: a Pack's checkRules must name a
// stored bundle, so a run never freezes rules no runner can fetch.
func (s *Store) Admit(ctx context.Context, obj api.Object) error {
	if obj.Kind != api.KindPack {
		return nil
	}
	spec, err := api.DecodeSpec[api.PackSpec](obj)
	if err != nil {
		return err
	}
	if spec.CheckRules == nil {
		return nil
	}
	if !bundle.ValidDigest(spec.CheckRules.Digest) {
		return fmt.Errorf("pack: spec.checkRules.digest %q is not sha256:<hex>; push the rules with `bloomery check-rules push`", spec.CheckRules.Digest)
	}
	if _, err := s.Get(ctx, spec.CheckRules.Digest); err != nil {
		return fmt.Errorf("pack: spec.checkRules: %w; push the rules with `bloomery check-rules push`", err)
	}
	return nil
}
