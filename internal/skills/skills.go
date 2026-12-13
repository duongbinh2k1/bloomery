// Package skills keeps Agent Skills bundles on the server and admits Skill
// resources that name them (ADR 0025).
package skills

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/bundlestore"
	bundlepkg "github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// ErrNotFound is returned for a digest with no stored bundle.
var ErrNotFound = bundlestore.ErrNotFound

// Store keeps bundles in the artifact store under skills/sha256/<hex>.tar.
type Store struct {
	bundles *bundlestore.Store
}

// NewStore returns a bundle store over arts.
func NewStore(arts artifact.Store) *Store { return &Store{bundles: bundlestore.New(arts, "skills")} }

// Put checks data as a canonical skill bundle and stores it.
func (s *Store) Put(ctx context.Context, data []byte) (skill.Bundle, error) {
	files, err := skill.Unpack(data)
	if err != nil {
		return skill.Bundle{}, fmt.Errorf("skill: %w", err)
	}
	b, err := skill.New(files)
	if err != nil {
		return skill.Bundle{}, err
	}
	if !bytes.Equal(b.Tar, data) {
		return skill.Bundle{}, errors.New("skill: bundle is not in canonical form; build it with `bloomery skill push`")
	}
	if err := s.bundles.Put(ctx, bundlepkg.Bundle{Files: b.Files, Tar: b.Tar, Digest: b.Digest}); err != nil {
		return skill.Bundle{}, fmt.Errorf("skill: %w", err)
	}
	return b, nil
}

// Get returns the bundle with digest, checked against it.
func (s *Store) Get(ctx context.Context, digest string) (skill.Bundle, error) {
	data, err := s.bundles.Get(ctx, digest)
	if err != nil {
		return skill.Bundle{}, fmt.Errorf("skill %w", err) // "skill bundle not found: <digest>"
	}
	return skill.Open(data, digest)
}

// Admit is a resource admission hook: a Skill must name a stored bundle by
// digest, and the bundle's SKILL.md must carry the resource's name.
func (s *Store) Admit(ctx context.Context, obj api.Object) error {
	if obj.Kind != api.KindSkill {
		return nil
	}
	spec, err := api.DecodeSpec[api.SkillSpec](obj)
	if err != nil {
		return err
	}
	if spec.Digest == "" {
		return errors.New("skill: spec.digest is required; push the bundle with `bloomery skill push`, or name spec.source and the digest it resolves to (ADR 0076)")
	}
	if spec.Sunset != "" {
		if _, err := time.Parse(time.DateOnly, spec.Sunset); err != nil {
			return fmt.Errorf("skill: spec.sunset %q is not a date (YYYY-MM-DD)", spec.Sunset)
		}
	}
	for _, sw := range spec.SharedWith {
		sc, err := api.ParseScope(sw)
		if err != nil || (sc.Type != api.ScopeUnit && sc.Type != api.ScopeProject) {
			return fmt.Errorf("skill: spec.sharedWith %q must be unit/<path> or project/<name>", sw)
		}
	}
	for _, o := range spec.Owners {
		if strings.TrimSpace(o) == "" {
			return errors.New("skill: spec.owners has an empty entry")
		}
	}
	b, err := s.Get(ctx, spec.Digest)
	if err != nil {
		return err
	}
	if b.Manifest.Name != obj.Metadata.Name {
		return fmt.Errorf("skill: the bundle's SKILL.md names %q, the resource is %q", b.Manifest.Name, obj.Metadata.Name)
	}
	return nil
}
