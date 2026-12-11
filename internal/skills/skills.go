// Package skills keeps Agent Skills bundles on the server and admits Skill
// resources that name them (ADR 0025).
package skills

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// ErrNotFound is returned for a digest with no stored bundle.
var ErrNotFound = errors.New("skill bundle not found")

// SecretsError refuses a bundle that looks like it carries credentials.
type SecretsError struct{ Findings []skill.Finding }

func (e *SecretsError) Error() string {
	parts := make([]string, len(e.Findings))
	for i, f := range e.Findings {
		parts[i] = f.String()
	}
	return "skill: the bundle looks like it contains secrets; remove them and push again: " + strings.Join(parts, ", ")
}

// Store keeps bundles in the artifact store under skills/sha256/<hex>.tar.
type Store struct {
	arts artifact.Store
}

// NewStore returns a bundle store over arts.
func NewStore(arts artifact.Store) *Store { return &Store{arts: arts} }

func key(digest string) (string, error) {
	hexPart, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexPart) != 64 || strings.Trim(hexPart, "0123456789abcdef") != "" {
		return "", fmt.Errorf("invalid digest %q", digest)
	}
	return "skills/sha256/" + hexPart + ".tar", nil
}

// Put checks data as a canonical bundle and stores it.
func (s *Store) Put(ctx context.Context, data []byte) (skill.Bundle, error) {
	files, err := skill.Unpack(data)
	if err != nil {
		return skill.Bundle{}, err
	}
	b, err := skill.New(files)
	if err != nil {
		return skill.Bundle{}, err
	}
	if !bytes.Equal(b.Tar, data) {
		return skill.Bundle{}, errors.New("skill: bundle is not in canonical form; build it with `bloomery skill push`")
	}
	if found := skill.ScanSecrets(b); len(found) > 0 {
		return skill.Bundle{}, &SecretsError{Findings: found}
	}
	k, err := key(b.Digest)
	if err != nil {
		return skill.Bundle{}, err
	}
	if _, err := s.arts.Put(ctx, k, bytes.NewReader(b.Tar)); err != nil {
		return skill.Bundle{}, fmt.Errorf("store skill bundle: %w", err)
	}
	return b, nil
}

// Get returns the bundle with digest, checked against it.
func (s *Store) Get(ctx context.Context, digest string) (skill.Bundle, error) {
	k, err := key(digest)
	if err != nil {
		return skill.Bundle{}, err
	}
	rc, err := s.arts.Get(ctx, k)
	if errors.Is(err, artifact.ErrNotFound) {
		return skill.Bundle{}, fmt.Errorf("%w: %s", ErrNotFound, digest)
	}
	if err != nil {
		return skill.Bundle{}, fmt.Errorf("read skill bundle: %w", err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, skill.MaxBundleBytes*2))
	if err != nil {
		return skill.Bundle{}, fmt.Errorf("read skill bundle: %w", err)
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
		return errors.New("skill: spec.digest is required; push the bundle with `bloomery skill push` (fetching spec.ref is not supported yet)")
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
