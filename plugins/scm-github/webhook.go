package scmgithub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// VerifyInboundWebhook implements scm.Provider. X-Hub-Signature-256 must
// be the HMAC-SHA256 of the body under the webhook secret. CI results map
// to ci.pipeline.succeeded or ci.pipeline.failed with {ref, sha,
// pipelineId, status}: for GitHub Actions a completed workflow run decides
// for the whole commit (ADR 0035), for another CI app a completed check
// suite decides alone. A merged pull request maps to scm.mr.merged with
// {mergeRequest, sha}. A label added to
// an issue or pull request and a new comment on one map to an issue event
// (ADR 0029). Everything else (ping included) is scm.ErrIgnoredEvent.
func (p *Provider) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	secret, err := p.webhookSecret.Get(r.Context())
	if errors.Is(err, plugin.ErrSecretNotSet) {
		return scm.InboundEvent{}, scm.ErrNotSupported
	}
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: webhook secret: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: read webhook: %w", err)
	}
	if !validSignature(secret, body, r.Header.Get("X-Hub-Signature-256")) {
		return scm.InboundEvent{}, errors.New("scm github: X-Hub-Signature-256 does not match")
	}
	var ev scm.InboundEvent
	switch r.Header.Get("X-GitHub-Event") {
	case "workflow_run":
		if p.ciApp != DefaultCIApp {
			return scm.InboundEvent{}, scm.ErrIgnoredEvent
		}
		ev, err = p.workflowRunEvent(r.Context(), body)
	case "check_suite":
		if p.ciApp == DefaultCIApp { // one per workflow run: workflow_run decides
			return scm.InboundEvent{}, scm.ErrIgnoredEvent
		}
		ev, err = checkSuiteEvent(body, p.ciApp)
	case "pull_request":
		ev, err = pullRequestEvent(body)
	case "issues", "issue_comment":
		ev, err = issueEvent(body)
	default:
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	if err == nil {
		ev.DeliveryID = r.Header.Get("X-GitHub-Delivery")
	}
	return ev, err
}

func validSignature(secret string, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}

// ciConclusions maps a check suite or workflow run conclusion to a signal;
// conclusions not listed (neutral, skipped, stale) are ignored.
var ciConclusions = map[string]string{
	"success":         scm.SignalPipelineSucceeded,
	"failure":         scm.SignalPipelineFailed,
	"timed_out":       scm.SignalPipelineFailed,
	"cancelled":       scm.SignalPipelineFailed,
	"action_required": scm.SignalPipelineFailed,
	"startup_failure": scm.SignalPipelineFailed,
}

// passing conclusions let a commit's CI succeed when every run has one.
var passing = map[string]bool{"success": true, "skipped": true, "neutral": true}

type workflowRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	HeadBranch string `json:"head_branch"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}

type workflowRunHook struct {
	Action      string      `json:"action"`
	WorkflowRun workflowRun `json:"workflow_run"`
	Repository  struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// workflowRunEvent decides the commit's CI when one of its workflow runs
// completes (ADR 0035): a failed run fails it at once; otherwise it
// succeeds once every counted run on the commit has completed and passed,
// and until then the event is ignored.
func (p *Provider) workflowRunEvent(ctx context.Context, body []byte) (scm.InboundEvent, error) {
	var h workflowRunHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: decode workflow_run: %w", err)
	}
	run := h.WorkflowRun
	if h.Action != "completed" || run.HeadSHA == "" || !p.counts(run.Name) {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	if ciConclusions[run.Conclusion] == scm.SignalPipelineFailed {
		return ciEvent(scm.SignalPipelineFailed, run), nil
	}
	if !passing[run.Conclusion] {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	repo, err := parseRepo(h.Repository.FullName)
	if err != nil {
		return scm.InboundEvent{}, err
	}
	var list struct {
		WorkflowRuns []workflowRun `json:"workflow_runs"`
	}
	q := url.Values{"head_sha": {run.HeadSHA}, "per_page": {"100"}}
	if err := p.call(ctx, repo, http.MethodGet, "/actions/runs", q, nil, &list); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: list workflow runs of %s: %w", run.HeadSHA, err)
	}
	for _, other := range list.WorkflowRuns {
		if other.ID == run.ID || other.HeadSHA != run.HeadSHA || !p.counts(other.Name) {
			continue
		}
		// Still running, or failed (its own completion reported it).
		if other.Status != "completed" || !passing[other.Conclusion] {
			return scm.InboundEvent{}, scm.ErrIgnoredEvent
		}
	}
	return ciEvent(scm.SignalPipelineSucceeded, run), nil
}

// counts reports whether a workflow's runs decide CI.
func (p *Provider) counts(workflow string) bool {
	return len(p.ciWorkflows) == 0 || slices.Contains(p.ciWorkflows, workflow)
}

func ciEvent(signal string, run workflowRun) scm.InboundEvent {
	return scm.InboundEvent{Signal: signal, Branch: run.HeadBranch, Payload: map[string]any{
		"ref": run.HeadBranch, "sha": run.HeadSHA, "pipelineId": run.ID, "status": run.Conclusion,
		"name": run.Name, "url": run.HTMLURL}}
}

type checkSuiteHook struct {
	Action     string `json:"action"`
	CheckSuite struct {
		ID         int64  `json:"id"`
		HeadBranch string `json:"head_branch"`
		HeadSHA    string `json:"head_sha"`
		Conclusion string `json:"conclusion"`
		App        struct {
			Slug string `json:"slug"`
		} `json:"app"`
	} `json:"check_suite"`
}

func checkSuiteEvent(body []byte, ciApp string) (scm.InboundEvent, error) {
	var h checkSuiteHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: decode check_suite: %w", err)
	}
	cs := h.CheckSuite
	signal, ok := ciConclusions[cs.Conclusion]
	if h.Action != "completed" || cs.App.Slug != ciApp || !ok {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	return scm.InboundEvent{Signal: signal, Branch: cs.HeadBranch,
		Payload: map[string]any{"ref": cs.HeadBranch, "sha": cs.HeadSHA, "pipelineId": cs.ID, "status": cs.Conclusion}}, nil
}

type pullRequestHook struct {
	Action      string `json:"action"`
	PullRequest struct {
		Number         int    `json:"number"`
		Merged         bool   `json:"merged"`
		MergeCommitSHA string `json:"merge_commit_sha"`
		Head           struct {
			Ref string `json:"ref"`
		} `json:"head"`
	} `json:"pull_request"`
}

func pullRequestEvent(body []byte) (scm.InboundEvent, error) {
	var h pullRequestHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: decode pull_request: %w", err)
	}
	pr := h.PullRequest
	if h.Action != "closed" || !pr.Merged || pr.Number <= 0 {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	id := strconv.Itoa(pr.Number)
	return scm.InboundEvent{Signal: scm.SignalMRMerged, Branch: pr.Head.Ref, MergedMR: id,
		Payload: map[string]any{"mergeRequest": id, "sha": pr.MergeCommitSHA}}, nil
}

type account struct {
	Login string `json:"login"`
	Type  string `json:"type"` // User, Bot, Organization
}

// issueHook covers the "issues" and "issue_comment" payloads; pull
// requests arrive here too, as issues.
type issueHook struct {
	Action string `json:"action"`
	Label  struct {
		Name string `json:"name"`
	} `json:"label"`
	Comment struct {
		Body string `json:"body"`
	} `json:"comment"`
	Issue struct {
		Number  int     `json:"number"`
		Title   string  `json:"title"`
		Body    string  `json:"body"`
		HTMLURL string  `json:"html_url"`
		User    account `json:"user"`
		Labels  []struct {
			Name string `json:"name"`
		} `json:"labels"`
	} `json:"issue"`
	Sender account `json:"sender"`
}

// issueEvent maps "issues" with action labeled and "issue_comment" with
// action created; other actions are ignored.
func issueEvent(body []byte) (scm.InboundEvent, error) {
	var h issueHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: decode issue event: %w", err)
	}
	is := h.Issue
	if is.Number <= 0 || h.Sender.Login == "" {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	ev := &scm.IssueEvent{Sender: h.Sender.Login, SenderIsBot: h.Sender.Type == "Bot", Number: strconv.Itoa(is.Number),
		Title: is.Title, Body: is.Body, URL: is.HTMLURL, Author: is.User.Login}
	for _, l := range is.Labels {
		ev.Labels = append(ev.Labels, l.Name)
	}
	switch {
	case h.Action == "labeled" && h.Label.Name != "":
		ev.Kind, ev.AddedLabels = scm.IssueLabeled, []string{h.Label.Name}
	case h.Action == "created" && h.Comment.Body != "":
		ev.Kind, ev.Comment = scm.IssueCommented, h.Comment.Body
	default:
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	return scm.InboundEvent{Issue: ev}, nil
}
