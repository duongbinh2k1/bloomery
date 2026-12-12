package runnerapi

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/glob"
)

// MaxProtectedChanges bounds the protected paths one task may report.
const MaxProtectedChanges = 500

// taskVerify is the leased JobSpec's view of protected paths.
type taskVerify struct {
	Kind   string `json:"kind"`
	Verify *struct {
		ProtectedPaths    []string `json:"protectedPaths"`
		OnProtectedChange string   `json:"onProtectedChange"`
		ReviewRoles       []string `json:"reviewRoles"`
	} `json:"verify"`
}

// protectedReview checks the protected paths a succeeded task reports
// against its leased JobSpec (ADR 0040) and returns what the node waits
// for. The roles come from the JobSpec, never from the runner.
func protectedReview(t db.Task, files []string) (*engine.ProtectedReview, error) {
	if len(files) == 0 {
		return nil, nil
	}
	ref := "task/" + audit.UUIDString(t.ID)
	var spec taskVerify
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return nil, fmt.Errorf("decode jobspec: %w", err)
	}
	v := spec.Verify
	switch {
	case spec.Kind != engine.TaskKindAgent || v == nil || v.OnProtectedChange != engine.ProtectedChangeReview || len(v.ReviewRoles) == 0:
		return nil, resource.Reject(ref, resource.ReasonInvalid, "protected_changes", "the task's JobSpec does not review protected changes")
	case len(files) > MaxProtectedChanges:
		return nil, resource.Reject(ref, resource.ReasonInvalid, "protected_changes", "at most %d paths, got %d", MaxProtectedChanges, len(files))
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !slices.ContainsFunc(v.ProtectedPaths, func(g string) bool { return glob.Match(g, f) }) {
			return nil, resource.Reject(ref, resource.ReasonInvalid, "protected_changes", "%q matches no protected path", f)
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return &engine.ProtectedReview{Files: out, Roles: slices.Clone(v.ReviewRoles)}, nil
}
