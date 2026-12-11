package scmgithub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// VerifyInboundWebhook implements scm.Provider. X-Hub-Signature-256 must
// be the HMAC-SHA256 of the body under the webhook secret. A completed
// check suite of the CI app maps to ci.pipeline.succeeded or
// ci.pipeline.failed with {ref, sha, pipelineId, status}; a merged pull
// request maps to scm.mr.merged with {mergeRequest, sha}. A label added to
// an issue or pull request and a new comment on one map to an issue event
// (ADR 0029). Everything else (ping included) is scm.ErrIgnoredEvent.
func (p *Provider) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	if p.secret == "" {
		return scm.InboundEvent{}, scm.ErrNotSupported
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm github: read webhook: %w", err)
	}
	if !validSignature(p.secret, body, r.Header.Get("X-Hub-Signature-256")) {
		return scm.InboundEvent{}, errors.New("scm github: X-Hub-Signature-256 does not match")
	}
	var ev scm.InboundEvent
	switch r.Header.Get("X-GitHub-Event") {
	case "check_suite":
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

// ciConclusions maps a check suite conclusion to a signal; conclusions not
// listed (neutral, skipped, stale) are ignored.
var ciConclusions = map[string]string{
	"success":         scm.SignalPipelineSucceeded,
	"failure":         scm.SignalPipelineFailed,
	"timed_out":       scm.SignalPipelineFailed,
	"cancelled":       scm.SignalPipelineFailed,
	"action_required": scm.SignalPipelineFailed,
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
		ev.Kind, ev.Label = scm.IssueLabeled, h.Label.Name
	case h.Action == "created" && h.Comment.Body != "":
		ev.Kind, ev.Comment = scm.IssueCommented, h.Comment.Body
	default:
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	return scm.InboundEvent{Issue: ev}, nil
}
