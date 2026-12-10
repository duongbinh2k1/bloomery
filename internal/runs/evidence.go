package runs

import (
	"context"

	"github.com/duongbinh2k1/bloomery/internal/attest"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// ExportBundle returns the run's evidence bundle (DESIGN §19.4); anyone who
// may read the run may export it.
func (s *Service) ExportBundle(ctx context.Context, actor, runID string) (evidence.Bundle, error) {
	v, err := s.GetRun(ctx, actor, runID)
	if err != nil {
		return evidence.Bundle{}, err
	}
	return attest.Bundle(ctx, s.store.Queries(), v.Row)
}

// VerifyRun verifies the run's bundle server-side with the keys the server
// holds; the report is the same as `bloomery verify` gives offline.
func (s *Service) VerifyRun(ctx context.Context, actor, runID string) (evidence.Report, error) {
	b, err := s.ExportBundle(ctx, actor, runID)
	if err != nil {
		return evidence.Report{}, err
	}
	return evidence.Verify(b, evidence.Options{}), nil
}
