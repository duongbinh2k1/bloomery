package runner

import (
	"context"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// skillRef is a JobSpec agent.skills entry (ADR 0025).
type skillRef struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	// Source is where the server fetched the bundle from, empty for a
	// pushed bundle (ADR 0076).
	Source string `json:"source"`
}

// fetchSkills downloads the task's skill bundles from the server and checks
// each against its digest, so the harness installs exactly what the run
// froze. Entries without a digest come from runs started before bundles
// existed and are skipped.
func (x *execution) fetchSkills(ctx context.Context, refs []skillRef) ([]harness.Skill, error) {
	var out []harness.Skill
	for _, ref := range refs {
		if ref.Digest == "" {
			x.log.WarnContext(ctx, "skill has no bundle digest; not installed", "skill", ref.Name)
			continue
		}
		var data []byte
		if err := retryTransient(ctx, x.log, "fetch skill "+ref.Name, func() error {
			resp, err := x.r.client.FetchSkillBundle(ctx, connect.NewRequest(&bloomeryv1.FetchSkillBundleRequest{
				TaskId: x.spec.TaskID, LeaseId: x.lease.GetLeaseId(), Digest: ref.Digest}))
			if err != nil {
				return err
			}
			data = resp.Msg.GetBundle()
			return nil
		}); err != nil {
			return nil, fail("skill_failed", "fetch skill %s: %v", ref.Name, err)
		}
		b, err := skill.Open(data, ref.Digest)
		if err != nil {
			return nil, fail("skill_failed", "skill %s: %v", ref.Name, err)
		}
		if b.Manifest.Name != ref.Name {
			return nil, fail("skill_failed", "skill %s: the bundle names %q", ref.Name, b.Manifest.Name)
		}
		files := make([]sandbox.File, 0, len(b.Files))
		for _, f := range b.Files {
			files = append(files, sandbox.File{Path: f.Path, Mode: f.Mode, Data: f.Data})
		}
		out = append(out, harness.Skill{Name: ref.Name, Digest: ref.Digest, Files: files})
		x.log.InfoContext(ctx, "skill installed", "skill", ref.Name, "digest", ref.Digest, "files", len(files))
	}
	return out, nil
}
