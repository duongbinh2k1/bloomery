package runner

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// Outcomes of the protected-paths check and the secret scan in the task
// predicate.
const (
	checkPassed = "passed"
	checkFailed = "failed"
	checkReview = "review"
)

// attest signs the task attestation for res with the runner key (DESIGN
// §19.2), outside the sandbox. Subjects are the commit and every artifact.
func (x *execution) attest(ctx context.Context, res *bloomeryv1.TaskResult) ([]byte, error) {
	st, err := x.statement(res)
	if err != nil {
		return nil, err
	}
	env, err := evidence.SignStatement(ctx, x.r.signer, st)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("encode attestation: %w", err)
	}
	return raw, nil
}

func (x *execution) statement(res *bloomeryv1.TaskResult) (evidence.Statement, error) {
	var subjects []evidence.Subject
	if c := res.GetCommitSha(); c != "" {
		subjects = append(subjects, evidence.Subject{Name: evidence.SubjectCommit, Digest: map[string]string{"gitCommit": c}})
	}
	p := evidence.TaskPredicate{
		RunID: x.spec.RunID, NodeKey: x.spec.NodeKey, TaskID: x.spec.TaskID,
		JobSpecDigest: hex.EncodeToString(x.lease.GetJobspecDigest()),
		RunnerID:      x.lease.GetRunnerId(), Isolation: string(x.r.sandbox.Info().Isolation),
		Attempts: max(x.spec.Attempt, 1), Succeeded: res.GetSucceeded(), ErrorCode: res.GetErrorCode(),
		Usage: evidence.Usage{InputTokens: res.GetUsage().GetInputTokens(), OutputTokens: res.GetUsage().GetOutputTokens(),
			CostUSD: res.GetUsage().GetCostUsd()},
		StartedAt: res.GetStartedAt().AsTime().UTC(), FinishedAt: res.GetFinishedAt().AsTime().UTC(),
	}
	for _, a := range res.GetArtifacts() {
		subjects = append(subjects, evidence.Subject{Name: evidence.SubjectArtifact + a.GetName(),
			Digest: map[string]string{"sha256": hex.EncodeToString(a.GetSha256())}})
		if a.GetName() == VerifyReportArtifact && x.report != nil {
			p.Verify = &evidence.VerifySummary{Digest: hex.EncodeToString(a.GetSha256()),
				Passed: x.report.Result == "passed", FixRounds: x.report.FixRounds, FreshSandbox: x.report.FreshSandbox}
		}
	}
	if c := res.GetChanges(); c != nil {
		p.Changes = &evidence.Changes{Files: c.GetFiles(), FileCount: int(c.GetFileCount()), Added: c.GetAdded(),
			Deleted: c.GetDeleted(), Truncated: c.GetTruncated()}
		if p.Changes.Files == nil {
			p.Changes.Files = []string{}
		}
	}
	p.ConflictsResolved = x.resolved
	if a := x.spec.Agent; a != nil && (x.spec.Kind == kindAgent || x.agentRan) {
		p.Harness, p.Model = a.Harness, a.Model
		p.ModelProviders = x.lease.GetModelProviders()
		for _, m := range a.McpServers {
			p.McpServers = append(p.McpServers, evidence.McpServerRef{Name: m.Name, Digest: m.Digest, Source: m.source()})
		}
		sources := map[string]string{}
		for _, ref := range a.Skills {
			sources[ref.Name] = ref.Source
		}
		for _, sk := range x.skills {
			p.Skills = append(p.Skills, evidence.SkillRef{Name: sk.Name, Digest: sk.Digest, Source: sources[sk.Name]})
		}
		p.Knowledge = x.knowledgeRead()
		if x.mcp != nil {
			_, p.MCP = x.mcp.report()
		}
		if h, ok := x.r.harnesses[a.Harness]; ok {
			p.HarnessVer = h.Info().Version
		}
	}
	if v := x.spec.Verify; v != nil && len(v.ProtectedPaths) > 0 {
		p.ProtectedPaths = checkPassed
		switch {
		case res.GetErrorCode() == codeProtectedPath:
			p.ProtectedPaths = checkFailed
		case len(res.GetProtectedChanges()) > 0:
			p.ProtectedPaths, p.ProtectedChanges = checkReview, res.GetProtectedChanges()
		}
	}
	p.SecretScan = x.secretScan
	p.BaseSecretScan = x.baseScan
	p.Holdouts = x.holdouts
	return evidence.NewStatement(evidence.TaskPredicateType, subjects, p)
}
