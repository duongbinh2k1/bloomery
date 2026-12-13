package api

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/duongbinh2k1/bloomery/internal/skills"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// WithSkillSources lets Apply fetch the git or OCI source a Skill names
// (ADR 0076); nil leaves Skills with a source unappliable.
func (h *ResourceHandler) WithSkillSources(f *skills.Fetcher) *ResourceHandler {
	h.sources = f
	return h
}

// fetchSkillSource makes sure the bundle a Skill pins was fetched by this
// server from the source it names, before the resource service admits it
// (which runs under the resource write lock, so no network there). A
// bundle already fetched from that source is not fetched again: a moved
// tag cannot change what a digest names.
func (h *ResourceHandler) fetchSkillSource(ctx context.Context, obj api.Object) error {
	if obj.Kind != api.KindSkill {
		return nil
	}
	spec, err := api.DecodeSpec[api.SkillSpec](obj)
	if err != nil || spec.Source == nil {
		return nil // admission reports a bad spec
	}
	if err := spec.Source.Check(); err != nil {
		return invalidArgument("resource.spec.source", err.Error())
	}
	src := spec.Source.String()
	if spec.Digest != "" {
		ok, err := h.svc.HasSkillBundleSource(ctx, spec.Digest, src)
		if err != nil {
			return toConnectError(ctx, h.log, err)
		}
		if ok {
			return nil
		}
	}
	if h.sources == nil || h.skills == nil {
		return connect.NewError(connect.CodeFailedPrecondition,
			errors.New("this server fetches no skill sources (server.yaml skills.sources.allowedHosts); push the bundle with `bloomery skill push` instead"))
	}
	if err := h.svc.AuthorizeApply(ctx, actor(ctx), obj); err != nil {
		return toConnectError(ctx, h.log, err)
	}
	f, err := h.sources.Fetch(ctx, *spec.Source)
	if err != nil {
		h.log.WarnContext(ctx, "skill source fetch failed", "skill", obj.Ref(), "source", src, "error", err)
		return invalidArgument("resource.spec.source", err.Error())
	}
	switch got := f.Bundle.Digest; {
	case spec.Digest == "":
		return invalidArgument("resource.spec.digest", fmt.Sprintf("%s resolves to bundle %s; review it and set spec.digest to pin it", src, got))
	case got != spec.Digest:
		return invalidArgument("resource.spec.digest", fmt.Sprintf(
			"%s resolves to bundle %s, not spec.digest %s: the tag moved or the content differs; review the new bundle and pin its digest", src, got, spec.Digest))
	case f.Bundle.Manifest.Name != obj.Metadata.Name:
		return invalidArgument("resource.spec.source", fmt.Sprintf("the bundle's SKILL.md names %q, the resource is %q", f.Bundle.Manifest.Name, obj.Metadata.Name))
	}
	b, err := h.skills.Put(ctx, f.Bundle.Tar)
	if err != nil {
		return invalidArgument("resource.spec.source", err.Error())
	}
	tier, err := h.svc.RecordFetchedSkillBundle(ctx, actor(ctx), b, src, f.Resolved)
	if err != nil {
		return toConnectError(ctx, h.log, err)
	}
	h.log.InfoContext(ctx, "skill bundle fetched", "skill", b.Manifest.Name, "digest", b.Digest, "source", src,
		"resolved", f.Resolved, "risk_tier", tier, "by", actor(ctx))
	return nil
}
