package runs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
)

// MaxArtifactRead caps the content GetArtifact returns in one response.
const MaxArtifactRead = 8 << 20

// storeScheme prefixes store_uri for artifacts in the ArtifactStore.
const storeScheme = "artifact://"

// WithArtifacts sets the store GetArtifact reads uploaded artifacts from.
func WithArtifacts(st artifact.Store) Option { return func(s *Service) { s.artifacts = st } }

// Artifact is an artifact with the node that produced it.
type Artifact struct {
	db.ListRunArtifactsRow
}

// ListArtifacts returns a run's artifacts (metadata only).
func (s *Service) ListArtifacts(ctx context.Context, actor, runID string) ([]Artifact, error) {
	v, err := s.GetRun(ctx, actor, runID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.Queries().ListRunArtifacts(ctx, v.Row.ID)
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	out := make([]Artifact, len(rows))
	for i, r := range rows {
		out[i] = Artifact{r}
	}
	return out, nil
}

// latestArtifacts are the run's newest artifact at each node, foreach item
// and path, newest first, at most MaxInboxArtifacts.
func (s *Service) latestArtifacts(ctx context.Context, runID pgtype.UUID) ([]Artifact, error) {
	rows, err := s.store.Queries().LatestRunArtifacts(ctx, db.LatestRunArtifactsParams{RunID: runID, MaxRows: MaxInboxArtifacts})
	if err != nil {
		return nil, fmt.Errorf("list latest artifacts: %w", err)
	}
	out := make([]Artifact, len(rows))
	for i, r := range rows {
		out[i] = Artifact{db.ListRunArtifactsRow(r)}
	}
	return out, nil
}

// GetArtifact returns one artifact of a run with its content.
func (s *Service) GetArtifact(ctx context.Context, actor, runID, id string) (Artifact, []byte, error) {
	v, err := s.GetRun(ctx, actor, runID)
	if err != nil {
		return Artifact{}, nil, err
	}
	aid, err := engine.ParseID(id)
	if err != nil {
		return Artifact{}, nil, reject("artifact", resource.ReasonInvalid, "id", "%v", err)
	}
	r, err := s.store.Queries().GetRunArtifact(ctx, db.GetRunArtifactParams{RunID: v.Row.ID, ID: aid})
	if errors.Is(err, pgx.ErrNoRows) {
		return Artifact{}, nil, notFound("artifact " + id)
	}
	if err != nil {
		return Artifact{}, nil, fmt.Errorf("get artifact: %w", err)
	}
	a := Artifact{db.ListRunArtifactsRow{ID: r.ID, RunID: r.RunID, TaskID: r.TaskID, Name: r.Name, Path: r.Path,
		Sha256: r.Sha256, Size: r.Size, StoreUri: r.StoreUri, MediaType: r.MediaType, CreatedAt: r.CreatedAt,
		NodeKey: r.NodeKey, Visit: r.Visit}}
	if r.Content != nil {
		return a, r.Content, nil
	}
	if r.Size > MaxArtifactRead {
		return Artifact{}, nil, reject("artifact", resource.ReasonInvalid, "id", "artifact %s is %d bytes; at most %d can be read here", audit.UUIDString(r.ID), r.Size, MaxArtifactRead)
	}
	key, ok := strings.CutPrefix(r.StoreUri, storeScheme)
	if !ok || s.artifacts == nil {
		return Artifact{}, nil, fmt.Errorf("artifact %s: no store for %q", audit.UUIDString(r.ID), r.StoreUri)
	}
	rc, err := s.artifacts.Get(ctx, key)
	if err != nil {
		return Artifact{}, nil, fmt.Errorf("read artifact: %w", err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, MaxArtifactRead+1))
	if err != nil {
		return Artifact{}, nil, fmt.Errorf("read artifact: %w", err)
	}
	return a, data, nil
}
