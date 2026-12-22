package runs

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// frozen is a workflow resolved for a run: its inputs, its snapshot (with
// the workflows its subflow nodes call, recursively) and whether it or a
// workflow it calls touches the repository.
type frozen struct {
	in        resource.RunInputs
	snap      engine.Snapshot
	needsRepo bool
}

// freeze resolves workflow for a run started from source (ADR 0044). chain
// lists the calling workflows, outermost first: a workflow calling one of
// them is a cycle, and the chain may not grow past api.MaxSubflowDepth.
// The base commit is left to the caller: a child run's is its parent's
// head when the subflow node starts.
func (s *Service) freeze(ctx context.Context, q *db.Queries, project, workflow, source string, chain []string) (frozen, error) {
	in, err := s.resources.RunInputs(ctx, q, project, workflow, source)
	if err != nil {
		return frozen{}, err
	}
	f := frozen{in: in, snap: snapshotOf(in, project, workflow, source), needsRepo: resource.NeedsRepo(in.Workflow)}
	chain = append(slices.Clip(chain), workflow)
	for _, key := range slices.Sorted(maps.Keys(in.Workflow.Nodes)) {
		n := in.Workflow.Nodes[key]
		if n.Type != api.NodeSubflow {
			continue
		}
		ref := fmt.Sprintf("Workflow project/%s/%s", project, workflow)
		path := "spec.nodes." + key + ".workflow"
		switch {
		case slices.Contains(chain, n.Workflow):
			return frozen{}, resource.Reject(ref, resource.ReasonInvalid, path, "subflows form a cycle: %s → %s", strings.Join(chain, " → "), n.Workflow)
		case len(chain) > api.MaxSubflowDepth:
			return frozen{}, resource.Reject(ref, resource.ReasonInvalid, path, "subflows nest deeper than %d: %s → %s", api.MaxSubflowDepth, strings.Join(chain, " → "), n.Workflow)
		}
		if _, done := f.snap.Subflows[n.Workflow]; done {
			continue
		}
		child, err := s.freeze(ctx, q, project, n.Workflow, source, chain)
		if err != nil {
			return frozen{}, err
		}
		if err := checkWith(ref, key, child.in.Workflow, n.With); err != nil {
			return frozen{}, err
		}
		if f.snap.Subflows == nil {
			f.snap.Subflows = map[string]engine.FrozenSubflow{}
		}
		f.snap.Subflows[n.Workflow] = engine.FrozenSubflow{WorkflowRevID: audit.UUIDString(child.in.WorkflowRevID), Snapshot: child.snap}
		f.needsRepo = f.needsRepo || child.needsRepo
	}
	return f, nil
}

// checkWith checks a subflow node passes what the called workflow takes:
// its required inputs, no undeclared ones, and literals of the declared
// types. Templates are checked once rendered, when the node starts.
func checkWith(ref, key string, called api.WorkflowSpec, with map[string]any) error {
	var problems []resource.Problem
	path := "spec.nodes." + key + ".with."
	for _, name := range slices.Sorted(maps.Keys(called.Inputs)) {
		if _, ok := with[name]; !ok && called.Inputs[name].Required {
			problems = append(problems, resource.Problem{Path: path + name, Message: "required input of the called workflow is missing"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(with)) {
		in, ok := called.Inputs[name]
		if !ok {
			problems = append(problems, resource.Problem{Path: path + name, Message: "the called workflow does not declare this input"})
			continue
		}
		if hasTemplate(with[name]) {
			continue
		}
		if _, err := in.Resolve(with[name]); err != nil {
			problems = append(problems, resource.Problem{Path: path + name, Message: err.Error()})
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return &resource.AdmissionError{Ref: ref, Reason: resource.ReasonInvalid, Problems: problems}
}

// hasTemplate reports whether v holds a ${{ }} expression at any depth.
func hasTemplate(v any) bool {
	switch t := v.(type) {
	case string:
		return strings.Contains(t, "${{")
	case []any:
		return slices.ContainsFunc(t, hasTemplate)
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(t)), hasTemplate)
	default:
		return false
	}
}

// snapshotOf is what a run of the workflow freezes, without its base
// commit, untrusted inputs and subflows.
func snapshotOf(in resource.RunInputs, project, workflow, source string) engine.Snapshot {
	snap := engine.Snapshot{Project: project, Workflow: workflow, WorkflowGeneration: in.WorkflowGeneration, WorkflowSource: in.WorkflowSource,
		Spec: in.Workflow, PolicyLayers: in.Layers,
		Policy:        engine.PolicyValues{Values: in.Effective.Values, Mandatory: in.Effective.Mandatory},
		Repo:          engine.RepoSnapshot{Provider: in.Project.Repo.Provider, URL: in.Project.Repo.URL, DefaultBranch: defaultBranch(in.Project)},
		AgentProfiles: in.AgentProfiles, SandboxTemplates: in.SandboxTemplates, DataPlans: in.DataPlans, Skills: in.Skills, McpServers: in.McpServers, Warnings: in.Warnings, ArtifactTypes: in.ArtifactTypes, CheckRules: in.CheckRules, Holdouts: in.Holdouts,
		Verify: in.Project.Verify, Source: source, RunsOn: in.Project.RunsOn}
	for _, p := range in.Project.Packs {
		snap.Packs = append(snap.Packs, p.Name)
	}
	return snap
}
