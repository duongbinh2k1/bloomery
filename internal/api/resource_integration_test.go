//go:build integration

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func newAPI(t *testing.T) (bloomeryv1connect.ResourceServiceClient, bloomeryv1connect.AdminServiceClient) {
	t.Helper()
	ctx := context.Background()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	h := NewResourceHandler(resource.NewService(st, resource.Options{}), discard)
	mux := http.NewServeMux()
	mux.Handle(bloomeryv1connect.NewResourceServiceHandler(h))
	mux.Handle(bloomeryv1connect.NewAdminServiceHandler(NewAdminHandler(h, nil, nil)))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return bloomeryv1connect.NewResourceServiceClient(srv.Client(), srv.URL),
		bloomeryv1connect.NewAdminServiceClient(srv.Client(), srv.URL)
}

func res(t *testing.T, kind, scope, name string, spec map[string]any) *bloomeryv1.Resource {
	t.Helper()
	s, err := structpb.NewStruct(spec)
	require.NoError(t, err)
	return &bloomeryv1.Resource{ApiVersion: api.APIVersion, Kind: kind, Metadata: &bloomeryv1.Metadata{Name: name, Scope: scope}, Spec: s}
}

func TestResourceAPI(t *testing.T) {
	ctx := context.Background()
	rc, ac := newAPI(t)
	apply := func(r *bloomeryv1.Resource, dry bool) (*bloomeryv1.ApplyResponse, error) {
		resp, err := rc.Apply(ctx, connect.NewRequest(&bloomeryv1.ApplyRequest{Resource: r, DryRun: dry}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}

	_, err := apply(nil, false)
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// AuditVerify before an organization exists is NotFound.
	_, err = ac.AuditVerify(ctx, connect.NewRequest(&bloomeryv1.AuditVerifyRequest{}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	out, err := apply(res(t, api.KindOrganization, "", "acme", map[string]any{}), false)
	require.NoError(t, err)
	require.Equal(t, bloomeryv1.ApplyResponse_OPERATION_CREATED, out.GetOperation())

	// Schema errors come back as InvalidArgument with details.
	_, err = apply(res(t, api.KindUnit, "org", "u", map[string]any{"colour": "red"}), false)
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	require.NotEmpty(t, details(t, err))

	for _, name := range []string{"a", "b", "c"} {
		_, err := apply(res(t, api.KindUnit, "org", name, map[string]any{}), false)
		require.NoError(t, err)
	}
	out, err = apply(res(t, api.KindUnit, "org", "a", map[string]any{"displayName": "A"}), true)
	require.NoError(t, err)
	require.True(t, out.GetDryRun())
	require.Equal(t, bloomeryv1.ApplyResponse_OPERATION_UPDATED, out.GetOperation())
	out, err = apply(res(t, api.KindUnit, "org", "a", map[string]any{"displayName": "A"}), false)
	require.NoError(t, err)
	require.EqualValues(t, 2, out.GetResource().GetStatus().GetGeneration())

	// List pages with tokens.
	var names []string
	token := ""
	for {
		resp, err := rc.List(ctx, connect.NewRequest(&bloomeryv1.ListRequest{Kind: api.KindUnit, PageSize: 2, PageToken: token}))
		require.NoError(t, err)
		for _, r := range resp.Msg.GetResources() {
			names = append(names, r.GetMetadata().GetName())
		}
		if token = resp.Msg.GetNextPageToken(); token == "" {
			break
		}
	}
	require.Equal(t, []string{"a", "b", "c"}, names)
	_, err = rc.List(ctx, connect.NewRequest(&bloomeryv1.ListRequest{PageToken: "%%%"}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	revs, err := rc.ListRevisions(ctx, connect.NewRequest(&bloomeryv1.ListRevisionsRequest{Kind: api.KindUnit, Scope: "org", Name: "a"}))
	require.NoError(t, err)
	require.Len(t, revs.Msg.GetRevisions(), 2)
	require.Equal(t, "A", revs.Msg.GetRevisions()[0].GetSpec().AsMap()["displayName"])
	require.Equal(t, authz.Anonymous.ID, revs.Msg.GetRevisions()[0].GetCreatedBy())
	_, err = rc.ListRevisions(ctx, connect.NewRequest(&bloomeryv1.ListRevisionsRequest{Kind: api.KindUnit, Scope: "org", Name: "zz"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	got, err := rc.Get(ctx, connect.NewRequest(&bloomeryv1.GetRequest{Kind: api.KindUnit, Scope: "org", Name: "b"}))
	require.NoError(t, err)
	require.Equal(t, "b", got.Msg.GetResource().GetMetadata().GetName())

	del, err := rc.Delete(ctx, connect.NewRequest(&bloomeryv1.DeleteRequest{Kind: api.KindUnit, Scope: "org", Name: "b"}))
	require.NoError(t, err)
	require.Equal(t, "b", del.Msg.GetResource().GetMetadata().GetName())
	_, err = rc.Delete(ctx, connect.NewRequest(&bloomeryv1.DeleteRequest{Kind: api.KindUnit, Scope: "org", Name: "b"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = rc.Delete(ctx, connect.NewRequest(&bloomeryv1.DeleteRequest{Kind: api.KindOrganization, Name: "acme"}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err)) // units are still live

	_, err = rc.ExplainPolicy(ctx, connect.NewRequest(&bloomeryv1.ExplainPolicyRequest{}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = rc.ExplainPolicy(ctx, connect.NewRequest(&bloomeryv1.ExplainPolicyRequest{Project: "nope"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	// ListWorkflows includes workflows shipped in the project's packs.
	_, err = rc.ListWorkflows(ctx, connect.NewRequest(&bloomeryv1.ListWorkflowsRequest{}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = rc.ListWorkflows(ctx, connect.NewRequest(&bloomeryv1.ListWorkflowsRequest{Project: "nope"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = apply(res(t, api.KindPack, "org", "starter", map[string]any{"version": "1.0.0", "workflows": []any{
		map[string]any{"name": "hold", "spec": map[string]any{"start": "w", "nodes": map[string]any{"w": map[string]any{"type": "wait", "signal": "go"}}}},
	}}), false)
	require.NoError(t, err)
	_, err = apply(res(t, api.KindProject, "unit/a", "p", map[string]any{
		"repo": map[string]any{"provider": "local", "url": "/tmp/p"}, "packs": []any{map[string]any{"name": "starter", "version": "^1"}},
	}), false)
	require.NoError(t, err)
	wfs, err := rc.ListWorkflows(ctx, connect.NewRequest(&bloomeryv1.ListWorkflowsRequest{Project: "p"}))
	require.NoError(t, err)
	require.Len(t, wfs.Msg.GetWorkflows(), 1)
	wf := wfs.Msg.GetWorkflows()[0]
	require.Equal(t, "pack/starter@1.0.0", wf.GetSource())
	require.Equal(t, "w", wf.GetSpec().AsMap()["start"])

	schemas, err := rc.ExportSchema(ctx, connect.NewRequest(&bloomeryv1.ExportSchemaRequest{}))
	require.NoError(t, err)
	require.Len(t, schemas.Msg.GetSchemas(), len(api.Kinds()))
	one, err := rc.ExportSchema(ctx, connect.NewRequest(&bloomeryv1.ExportSchemaRequest{Kind: api.KindWorkflow}))
	require.NoError(t, err)
	require.Contains(t, one.Msg.GetSchemas()[0].GetSchemaJson(), `"title": "Workflow"`)
	_, err = rc.ExportSchema(ctx, connect.NewRequest(&bloomeryv1.ExportSchemaRequest{Kind: "Nope"}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	v, err := ac.AuditVerify(ctx, connect.NewRequest(&bloomeryv1.AuditVerifyRequest{}))
	require.NoError(t, err)
	require.True(t, v.Msg.GetOk())
	require.EqualValues(t, 8, v.Msg.GetEntries()) // org, 3 units, 1 update, 1 delete, pack, project
	require.Len(t, v.Msg.GetLastHash(), 64)
}
