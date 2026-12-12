package runner

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/mcp"
)

// searchClient answers the on-demand knowledge calls; everything else is
// unimplemented.
type searchClient struct {
	bloomeryv1connect.RunnerServiceClient
	searches []*bloomeryv1.SearchKnowledgeForTaskRequest
}

func (c *searchClient) SearchKnowledgeForTask(_ context.Context, req *connect.Request[bloomeryv1.SearchKnowledgeForTaskRequest]) (*connect.Response[bloomeryv1.SearchKnowledgeForTaskResponse], error) {
	c.searches = append(c.searches, req.Msg)
	if req.Msg.GetQuery() == "hr" {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New(`knowledge source "hr" is not in the node's context.knowledgeSearch.sources`))
	}
	return connect.NewResponse(&bloomeryv1.SearchKnowledgeForTaskResponse{Passages: []*bloomeryv1.KnowledgePassage{
		passage("adr/0007.md", "Idempotency › Keys", "Keys live 24h.")}}), nil
}

func (c *searchClient) GetKnowledgeDocument(_ context.Context, req *connect.Request[bloomeryv1.GetKnowledgeDocumentRequest]) (*connect.Response[bloomeryv1.GetKnowledgeDocumentResponse], error) {
	return connect.NewResponse(&bloomeryv1.GetKnowledgeDocumentResponse{Truncated: true, Passages: []*bloomeryv1.KnowledgePassage{
		passage(req.Msg.GetDocumentId(), "Idempotency", "Part one."), passage(req.Msg.GetDocumentId(), "Idempotency › Keys", "Part two.")}}), nil
}

func searchSpec(maxCalls int) jobSpec {
	spec := jobSpec{TaskID: "t1", Kind: kindAgent, Agent: &agentSection{Harness: "mock"}, Knowledge: &knowledgeSection{}}
	spec.Knowledge.Search = &struct {
		Sources  []string `json:"sources"`
		MaxCalls int      `json:"maxCalls"`
	}{MaxCalls: maxCalls}
	return spec
}

func TestKnowledgeMCPServer(t *testing.T) {
	x, _, _ := newExec(t, searchSpec(3))
	client := &searchClient{}
	x.r.client = client
	x.lease = &bloomeryv1.Lease{LeaseId: "l1"}
	g := newGateway(t)
	x.r.mcpOnce.Do(func() { x.r.mcp = g })
	release, err := x.routeMCP(t.Context())
	require.NoError(t, err)
	defer release()
	servers := x.mcpServers(t.Context())
	require.Len(t, servers, 1)
	require.Equal(t, KnowledgeMCPServer, servers[0].Name)

	c := &mcp.Client{URL: servers[0].URL}
	tools, err := c.ListTools(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"search", "get"}, []string{tools[0].Name, tools[1].Name})

	res, err := c.CallTool(t.Context(), "search", map[string]any{"query": "idempotency", "limit": 50})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Contains(t, res.Content[0].Text, "> Keys live 24h.")
	require.Equal(t, "t1", client.searches[0].GetTaskId())
	require.Equal(t, "l1", client.searches[0].GetLeaseId())
	require.EqualValues(t, 20, client.searches[0].GetLimit(), "capped")

	res, err = c.CallTool(t.Context(), "get", map[string]any{"source": "adrs", "document": "adr/0008.md"})
	require.NoError(t, err)
	require.Contains(t, res.Content[0].Text, "> Part two.")
	require.Contains(t, res.Content[0].Text, "only its beginning is shown")

	res, err = c.CallTool(t.Context(), "search", map[string]any{"query": "hr"})
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, res.Content[0].Text, `"hr" is not in the node's context.knowledgeSearch.sources`, "the agent sees why")

	res, err = c.CallTool(t.Context(), "search", map[string]any{"query": "again"})
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Contains(t, res.Content[0].Text, "call limit reached (3 per task)")
	require.Len(t, client.searches, 2, "over the cap nothing reaches the server")

	require.Equal(t, []evidence.KnowledgeRef{
		{Source: "adrs", Scope: "unit/payments", Document: "adr/0007.md", Version: "v-adr/0007.md", Digest: "sha256:adr/0007.md"},
		{Source: "adrs", Scope: "unit/payments", Document: "adr/0008.md", Version: "v-adr/0008.md", Digest: "sha256:adr/0008.md"},
	}, x.knowledgeRead(), "every document returned is in the attestation")
	_, calls := x.mcp.report()
	require.Equal(t, []evidence.MCPCalls{
		{Server: KnowledgeMCPServer, Tool: "get", Calls: 1},
		{Server: KnowledgeMCPServer, Tool: "search", Calls: 3, Errors: 2},
	}, calls)
	require.NoError(t, x.mcpViolations(), "refusals are tool errors, not pin violations")
}
