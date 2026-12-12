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
type fakeSearcher struct {
	calls []searchCall
	docs  []knowledge.DocumentQuery
	all   []knowledge.AllQuery
}

func (s *fakeSearcher) All(_ context.Context, actor string, q knowledge.AllQuery) (knowledge.AllResult, error) {
	s.all = append(s.all, q)
	return knowledge.AllResult{Passages: []knowledge.Passage{{Source: q.Sources[0], DocID: "lesson-1", Text: actor}}, Omitted: 2}, nil
}

func (s *fakeSearcher) Document(_ context.Context, actor string, q knowledge.DocumentQuery) ([]knowledge.Passage, bool, error) {
	s.docs = append(s.docs, q)
	return []knowledge.Passage{{Source: q.Source, DocID: q.DocID, Text: actor}}, true, nil
}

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
	      "context":{"knowledge":[{"query":"${{ inputs.topic }} rules","sources":["adrs"],"k":3},{"query":"glossary"},
	        {"all":true,"sources":["lessons"]}]}}}}}`), &m))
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
	require.Len(t, got, 3)
	require.Equal(t, KnowledgeResult{All: true, Sources: []string{"lessons"}, Omitted: 2,
		Passages: []knowledge.Passage{{Source: "lessons", DocID: "lesson-1", Text: "cody"}}}, got[2], "an all query (ADR 0052), as the run's principal")
	require.Len(t, searcher.all, 1)
	require.Equal(t, "code", searcher.all[0].Project)
	require.Equal(t, "internal", searcher.all[0].TaskPolicy["knowledge.maxClassification"], "with the task's frozen policy")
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

// TestSearchKnowledgeForTask (ADR 0026 step C): on-demand calls need
// context.knowledgeSearch in the leased JobSpec, stay within its sources,
// and are marked on demand so knowledge.requirePinned applies.
func TestSearchKnowledgeForTask(t *testing.T) {
	searcher := &fakeSearcher{}
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Knowledge: searcher})
	ctx := t.Context()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"Workflow","metadata":{"name":"explore","scope":"project/code"},
	  "spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go",
	    "context":{"knowledgeSearch":{"sources":["adrs","handbook"],"maxCalls":5}}}}}}`), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	_, err = f.runs.StartRun(ctx, "cody", "", "code", "explore", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	tid := audit.UUIDString(l.Task.ID)

	_, err = f.svc.SearchKnowledgeForTask(ctx, r1, tid, l.LeaseID, "refunds", nil, 50)
	require.NoError(t, err)
	c := searcher.calls[0]
	require.Equal(t, "cody", c.actor)
	require.Equal(t, []string{"adrs", "handbook"}, c.q.Sources, "no sources asked: the node's")
	require.Equal(t, api.MaxNodeKnowledgePassages, c.q.Limit)
	require.True(t, c.q.OnDemand)
	_, err = f.svc.SearchKnowledgeForTask(ctx, r1, tid, l.LeaseID, "refunds", []string{"adrs"}, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"adrs"}, searcher.calls[1].q.Sources)
	_, err = f.svc.SearchKnowledgeForTask(ctx, r1, tid, l.LeaseID, "pay", []string{"hr"}, 0)
	require.Equal(t, resource.ReasonForbidden, reason(err), "outside the node's sources")

	ps, truncated, err := f.svc.GetKnowledgeDocument(ctx, r1, tid, l.LeaseID, "handbook", "payments.md")
	require.NoError(t, err)
	require.True(t, truncated)
	require.Equal(t, "cody", ps[0].Text, "read as the run's principal")
	require.Equal(t, "code", searcher.docs[0].Project)
	_, _, err = f.svc.GetKnowledgeDocument(ctx, r1, tid, l.LeaseID, "hr", "x.md")
	require.Equal(t, resource.ReasonForbidden, reason(err))
	_, err = f.svc.SearchKnowledgeForTask(ctx, r2, tid, l.LeaseID, "refunds", nil, 0)
	require.ErrorIs(t, err, ErrLeaseLost)
	require.Len(t, searcher.calls, 2)
}

// A task whose node does not declare knowledgeSearch cannot search.
func TestSearchKnowledgeForTaskNeedsTheNodeToAllowIt(t *testing.T) {
	searcher := &fakeSearcher{}
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Knowledge: searcher})
	ctx := t.Context()
	r1 := f.register(t, "r1")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	_, err = f.svc.SearchKnowledgeForTask(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "refunds", nil, 0)
	require.Equal(t, resource.ReasonForbidden, reason(err))
	_, _, err = f.svc.GetKnowledgeDocument(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "adrs", "x.md")
	require.Equal(t, resource.ReasonForbidden, reason(err))
	require.Empty(t, searcher.calls)
	require.Empty(t, searcher.docs)
}
