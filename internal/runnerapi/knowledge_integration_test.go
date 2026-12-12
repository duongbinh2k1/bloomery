//go:build integration

package runnerapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// searchCall is one search the runner API asked for.
type searchCall struct {
	actor string
	q     knowledge.Query
}

// fakeSearcher records searches and answers each with one passage.
type fakeSearcher struct{ calls []searchCall }

func (s *fakeSearcher) Search(_ context.Context, actor string, q knowledge.Query) ([]knowledge.Passage, error) {
	s.calls = append(s.calls, searchCall{actor, q})
	return []knowledge.Passage{{Source: "adrs", DocID: q.Text + ".md", Text: "about " + q.Text}}, nil
}

// TestFetchKnowledge (ADR 0026): the leaseholder gets its JobSpec's
// queries resolved as the run's principal in the run's project, with the
// task's frozen policy; no one else gets them.
func TestFetchKnowledge(t *testing.T) {
	searcher := &fakeSearcher{}
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Knowledge: searcher})
	ctx := t.Context()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"Workflow","metadata":{"name":"ask","scope":"project/code"},
	  "spec":{"start":"impl","inputs":{"topic":{"type":"string","required":true}},
	    "policy":{"mandatory":{"knowledge":{"maxClassification":"internal"}}},
	    "nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go",
	      "context":{"knowledge":[{"query":"${{ inputs.topic }} rules","sources":["adrs"],"k":3},{"query":"glossary"}]}}}}}`), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)

	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	_, err = f.runs.StartRun(ctx, "cody", "", "code", "ask", map[string]any{"topic": "refund"})
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	tid := audit.UUIDString(l.Task.ID)

	got, err := f.svc.FetchKnowledge(ctx, r1, tid, l.LeaseID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "refund rules", got[0].Query)
	require.Equal(t, "refund rules.md", got[0].Passages[0].DocID)
	require.Len(t, searcher.calls, 2)
	c := searcher.calls[0]
	require.Equal(t, "cody", c.actor, "searched as the run's principal")
	require.Equal(t, "code", c.q.Project)
	require.Equal(t, []string{"adrs"}, c.q.Sources)
	require.Equal(t, 3, c.q.Limit)
	require.Equal(t, "internal", c.q.TaskPolicy["knowledge.maxClassification"], "the task's frozen policy narrows the search")
	require.Equal(t, api.DefaultKnowledgePassages, searcher.calls[1].q.Limit)

	_, err = f.svc.FetchKnowledge(ctx, r2, tid, l.LeaseID)
	require.ErrorIs(t, err, ErrLeaseLost, "only the leaseholder")
	require.Len(t, searcher.calls, 2)
}

// A task without knowledge queries gets none, and needs no searcher.
func TestFetchKnowledgeWithoutQueries(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	r1 := f.register(t, "r1")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	got, err := f.svc.FetchKnowledge(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID)
	require.NoError(t, err)
	require.Empty(t, got)
	_, err = f.svc.FetchKnowledge(ctx, r1, audit.UUIDString(l.Task.ID), "not-a-uuid")
	require.Equal(t, resource.ReasonInvalid, reason(err))
}
