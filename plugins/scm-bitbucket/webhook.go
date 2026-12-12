package scmbitbucket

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
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Bitbucket Cloud's webhook payloads (ADR 0061):
// https://support.atlassian.com/bitbucket-cloud/docs/event-payloads/

// VerifyInboundWebhook implements scm.Provider. X-Hub-Signature must be
// sha256= and the HMAC-SHA256 of the body under the webhook secret. A build
// status that finished (repo:commit_status_created or _updated) decides the
// commit's CI with the other build statuses on it: FAILED or STOPPED maps to
// ci.pipeline.failed at once, SUCCESSFUL to ci.pipeline.succeeded once
// every counted status on the commit is SUCCESSFUL. A merged pull request
// (pullrequest:fulfilled) maps to scm.mr.merged. Everything else is
// scm.ErrIgnoredEvent: Bitbucket has no issues any more, and its pull
// requests are numbered apart from issues, so comments on them are not
// issue events.
func (p *Provider) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	secret, err := p.webhookSecret.Get(r.Context())
	if errors.Is(err, plugin.ErrSecretNotSet) {
		return scm.InboundEvent{}, scm.ErrNotSupported
	}
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm bitbucket: webhook secret: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm bitbucket: read webhook: %w", err)
	}
	if !validSignature(secret, body, r.Header.Get("X-Hub-Signature")) {
		return scm.InboundEvent{}, errors.New("scm bitbucket: X-Hub-Signature does not match")
	}
	var ev scm.InboundEvent
	switch r.Header.Get("X-Event-Key") {
	case "repo:commit_status_created", "repo:commit_status_updated":
		ev, err = p.commitStatusEvent(r.Context(), body)
	case "pullrequest:fulfilled":
		ev, err = pullRequestEvent(body)
	default:
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	if err == nil {
		ev.DeliveryID = r.Header.Get("X-Request-UUID")
	}
	return ev, err
}

// validSignature checks a WebSub signature "method=hex". Bitbucket signs
// with sha256 and says that may change: another method is refused rather
// than trusted.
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

// ciStates maps a finished build status state to a signal; INPROGRESS is
// not listed and is ignored.
var ciStates = map[string]string{
	"SUCCESSFUL": scm.SignalPipelineSucceeded,
	"FAILED":     scm.SignalPipelineFailed,
	"STOPPED":    scm.SignalPipelineFailed,
}

type buildStatus struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	State   string `json:"state"`
	URL     string `json:"url"`
	Refname string `json:"refname"`
	Links   struct {
		Commit struct {
			Href string `json:"href"`
		} `json:"commit"`
	} `json:"links"`
}

// hash is the commit's full hash, the last segment of the commit's API
// link: the payload names the commit no other way.
func (st buildStatus) hash() string {
	u, err := url.Parse(st.Links.Commit.Href)
	if err != nil || !strings.Contains(u.Path, "/commit/") {
		return ""
	}
	return path.Base(u.Path)
}

type commitStatusHook struct {
	CommitStatus buildStatus `json:"commit_status"`
	Repository   struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// counts reports whether a build status key decides CI: never Bloomery's
// own evidence status (ADR 0060), and only the configured keys when set.
func (p *Provider) counts(key string) bool {
	return key != scm.EvidenceStatusName && (len(p.ciKeys) == 0 || slices.Contains(p.ciKeys, key))
}

// commitStatusEvent decides the commit's CI when one of its build statuses
// finishes: a failed one fails it at once; a successful one succeeds it
// once every counted status on the commit is successful, found by listing
// them, and until then the event is ignored.
func (p *Provider) commitStatusEvent(ctx context.Context, body []byte) (scm.InboundEvent, error) {
	var h commitStatusHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm bitbucket: decode commit status: %w", err)
	}
	st := h.CommitStatus
	signal, ok := ciStates[st.State]
	hash := st.hash()
	if !ok || hash == "" || !p.counts(st.Key) {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	if signal == scm.SignalPipelineFailed {
		return ciEvent(signal, st, hash), nil
	}
	repo, err := parseRepo(h.Repository.FullName)
	if err != nil {
		return scm.InboundEvent{}, err
	}
	var page struct {
		Values []buildStatus `json:"values"`
	}
	q := url.Values{"pagelen": {"100"}}
	if err := p.call(ctx, http.MethodGet, repo.api()+"/commit/"+url.PathEscape(hash)+"/statuses", q, nil, &page); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm bitbucket: list build statuses of %s: %w", hash, err)
	}
	for _, other := range page.Values {
		// Still running, or failed (its own event reported it).
		if other.Key != st.Key && p.counts(other.Key) && other.State != "SUCCESSFUL" {
			return scm.InboundEvent{}, scm.ErrIgnoredEvent
		}
	}
	return ciEvent(signal, st, hash), nil
}

// ciEvent has GitLab's payload keys; pipelineId is the build status key.
func ciEvent(signal string, st buildStatus, hash string) scm.InboundEvent {
	return scm.InboundEvent{Signal: signal, Branch: st.Refname, Payload: map[string]any{
		"ref": st.Refname, "sha": hash, "pipelineId": st.Key, "status": st.State, "name": st.Name, "url": st.URL}}
}

type pullRequestHook struct {
	PullRequest struct {
		ID     int    `json:"id"`
		State  string `json:"state"`
		Source struct {
			Branch struct {
				Name string `json:"name"`
			} `json:"branch"`
		} `json:"source"`
		MergeCommit struct {
			Hash string `json:"hash"`
		} `json:"merge_commit"`
	} `json:"pullrequest"`
}

// pullRequestEvent maps a merged pull request to scm.mr.merged with payload
// {mergeRequest, sha}; sha is the merge commit's hash as Bitbucket shows it
// (shortened).
func pullRequestEvent(body []byte) (scm.InboundEvent, error) {
	var h pullRequestHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm bitbucket: decode pull request: %w", err)
	}
	pr := h.PullRequest
	if pr.State != "MERGED" || pr.ID <= 0 {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	id := strconv.Itoa(pr.ID)
	return scm.InboundEvent{Signal: scm.SignalMRMerged, Branch: pr.Source.Branch.Name, MergedMR: id,
		Payload: map[string]any{"mergeRequest": id, "sha": pr.MergeCommit.Hash}}, nil
}
