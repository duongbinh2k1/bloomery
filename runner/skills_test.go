package runner

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// bundleClient serves skill bundles by digest; everything else is unimplemented.
type bundleClient struct {
	bloomeryv1connect.RunnerServiceClient
	bundles map[string][]byte
}

func (c bundleClient) FetchSkillBundle(_ context.Context, req *connect.Request[bloomeryv1.FetchSkillBundleRequest]) (*connect.Response[bloomeryv1.FetchSkillBundleResponse], error) {
	data, ok := c.bundles[req.Msg.GetDigest()]
	if !ok {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("not in the JobSpec"))
	}
	return connect.NewResponse(&bloomeryv1.FetchSkillBundleResponse{Bundle: data}), nil
}

func TestFetchSkills(t *testing.T) {
	b, err := skill.New([]skill.File{
		{Path: "SKILL.md", Data: []byte("---\nname: api-standard\ndescription: d\n---\n")},
		{Path: "scripts/lint.sh", Mode: 0o755, Data: []byte("#!/bin/sh\n")},
	})
	require.NoError(t, err)
	other, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte("---\nname: other\ndescription: d\n---\n")}})
	require.NoError(t, err)

	x, _, _ := newExec(t, jobSpec{TaskID: "t1"})
	x.r.client = bundleClient{bundles: map[string][]byte{b.Digest: b.Tar, other.Digest: other.Tar,
		"sha256:" + "ab": b.Tar}}

	got, err := x.fetchSkills(t.Context(), []skillRef{{Name: "api-standard", Digest: b.Digest}, {Name: "legacy"}})
	require.NoError(t, err)
	require.Len(t, got, 1, "a skill without a digest is skipped")
	require.Equal(t, "api-standard", got[0].Name)
	require.Equal(t, b.Digest, got[0].Digest)
	require.Len(t, got[0].Files, 2)
	require.EqualValues(t, 0o755, got[0].Files[1].Mode)

	for name, ref := range map[string]skillRef{
		"wrong bytes for the digest": {Name: "api-standard", Digest: "sha256:" + "ab"},
		"bundle names another skill": {Name: "api-standard", Digest: other.Digest},
		"server refuses":             {Name: "x", Digest: "sha256:" + "cd"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := x.fetchSkills(t.Context(), []skillRef{ref})
			var te *taskError
			require.ErrorAs(t, err, &te)
			require.Equal(t, "skill_failed", te.code)
		})
	}
}
