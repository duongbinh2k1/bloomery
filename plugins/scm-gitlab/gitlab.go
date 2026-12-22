// Package scmgitlab is the builtin `gitlab` SCM provider (DESIGN §18.2):
// GitLab's REST API v4 for branches, merge requests, notes and project
// access tokens, and X-Gitlab-Token verification for inbound webhooks.
//
// Secrets come from environment variables named in the configuration,
// never from the configuration itself. It may only import pkg/.
package scmgitlab

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Name is the provider's registered name.
const Name = "gitlab"

// Defaults.
const (
	DefaultTokenEnv         = "GITLAB_TOKEN"
	DefaultWebhookSecretEnv = "GITLAB_WEBHOOK_SECRET"
	defaultTimeout          = 15 * time.Second
	maxBody                 = 1 << 20
)

// Token modes.
const (
	// TokenService hands runners the configured token (a service account).
	TokenService = "service"
	// TokenProject issues a project access token per lease (write_repository,
	// Developer, expiring the next day: GitLab expiry is a date). The
	// server revokes it when the lease ends (ADR 0070).
	TokenProject = "projectToken"
)

// idemMarker hides a merge request's idempotency key in its description.
const idemMarker = "<!-- bloomery-idempotency-key: %s -->"

func init() {
	scm.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (scm.Provider, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the provider. Secrets are named and read through the
// host where they are used (ADR 0038).
type Config struct {
	// URL is the GitLab instance, e.g. https://gitlab.example.com.
	URL string `json:"url"`
	// TokenEnv names the variable holding the API token (default GITLAB_TOKEN).
	TokenEnv string `json:"tokenEnv,omitempty"`
	// WebhookSecretEnv names the variable holding the X-Gitlab-Token secret
	// (default GITLAB_WEBHOOK_SECRET); unset disables inbound webhooks.
	WebhookSecretEnv string `json:"webhookSecretEnv,omitempty"`
	// TokenMode is service (default) or projectToken.
	TokenMode string `json:"tokenMode,omitempty"`
	Timeout   string `json:"timeout,omitempty"`
}

// Provider implements scm.Provider for one GitLab instance.
type Provider struct {
	api   *url.URL
	host  string
	token plugin.SecretVar
	// webhookSecret is optional: unset disables inbound webhooks.
	webhookSecret plugin.SecretVar
	mode          string
	http          *http.Client
	now           func() time.Time
	tokenID       atomic.Int64 // names project tokens uniquely within a process
}

// New checks c and that the API token is set.
func New(ctx context.Context, c Config, host plugin.Host) (*Provider, error) {
	u, err := url.Parse(strings.TrimRight(c.URL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("scm gitlab: url %q must be an http(s) URL", c.URL)
	}
	token := host.Var(orDefault(c.TokenEnv, DefaultTokenEnv))
	if err := token.Check(ctx); err != nil {
		return nil, fmt.Errorf("scm gitlab: the API token: %w", err)
	}
	mode := orDefault(c.TokenMode, TokenService)
	if mode != TokenService && mode != TokenProject {
		return nil, fmt.Errorf("scm gitlab: tokenMode %q must be %s or %s", c.TokenMode, TokenService, TokenProject)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("scm gitlab: timeout %q is not a positive duration", c.Timeout)
		}
	}
	api := u.JoinPath("api", "v4")
	return &Provider{api: api, host: u.Host, token: token, webhookSecret: host.Var(orDefault(c.WebhookSecretEnv, DefaultWebhookSecretEnv)),
		mode: mode, now: time.Now, http: &http.Client{Timeout: timeout}}, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Info implements scm.Provider.
func (p *Provider) Info() scm.Info { return scm.Info{Name: Name} }

// ProjectPath extracts "group/project" from a repository URL
// (https://host/group/project.git or git@host:group/project.git).
func ProjectPath(repoURL string) (string, error) {
	path := ""
	switch {
	case strings.Contains(repoURL, "://"):
		u, err := url.Parse(repoURL)
		if err != nil {
			return "", fmt.Errorf("scm gitlab: repository url %q: %w", repoURL, err)
		}
		path = u.Path
	case strings.Contains(repoURL, ":"):
		_, path, _ = strings.Cut(repoURL, ":")
	default:
		path = repoURL
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if !strings.Contains(path, "/") {
		return "", fmt.Errorf("scm gitlab: repository url %q names no group/project", repoURL)
	}
	return path, nil
}

// apiError is a non-2xx answer.
type apiError struct {
	status int
	body   string
}

func (e *apiError) Error() string { return fmt.Sprintf("scm gitlab: HTTP %d: %s", e.status, e.body) }

func isStatus(err error, status int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.status == status
}

// call sends one API request; path segments are escaped by the caller.
func (p *Provider) call(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := *p.api
	u.RawPath = p.api.EscapedPath() + path
	u.Path, _ = url.PathUnescape(u.RawPath)
	u.RawQuery = query.Encode()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("scm gitlab: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	token, err := p.token.Get(ctx)
	if err != nil {
		return fmt.Errorf("scm gitlab: API token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return fmt.Errorf("scm gitlab: %w", err)
	}
	req.Header.Set("PRIVATE-TOKEN", token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("scm gitlab: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("scm gitlab: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &apiError{status: resp.StatusCode, body: strings.TrimSpace(string(raw))}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("scm gitlab: decode %s %s: %w", method, path, err)
	}
	return nil
}

func project(repo scm.RepoRef) (string, error) {
	path, err := ProjectPath(repo.URL)
	if err != nil {
		return "", err
	}
	return "/projects/" + url.PathEscape(path), nil
}

// GetBranchHead implements scm.Provider.
func (p *Provider) GetBranchHead(ctx context.Context, repo scm.RepoRef, branch string) (string, error) {
	proj, err := project(repo)
	if err != nil {
		return "", err
	}
	var out struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	err = p.call(ctx, http.MethodGet, proj+"/repository/branches/"+url.PathEscape(branch), nil, nil, &out)
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusNotFound && !strings.Contains(ae.body, "Project Not Found") {
		return "", fmt.Errorf("%s: %w", branch, scm.ErrBranchNotFound)
	}
	return out.Commit.ID, err
}

// IssueToken implements scm.Provider. GitLab tokens cannot be limited to a
// branch prefix; protect the default branch instead.
func (p *Provider) IssueToken(ctx context.Context, repo scm.RepoRef, scope scm.TokenScope) (scm.Token, error) {
	ttl := scope.TTL
	if ttl == 0 {
		ttl = time.Hour
	}
	if p.mode == TokenService {
		token, err := p.token.Get(ctx)
		if err != nil {
			return scm.Token{}, fmt.Errorf("scm gitlab: API token: %w", err)
		}
		return scm.Token{Value: token, ExpiresAt: p.now().Add(ttl)}, nil
	}
	proj, err := project(repo)
	if err != nil {
		return scm.Token{}, err
	}
	n := p.tokenID.Add(1)
	expires := p.now().UTC().AddDate(0, 0, 1)
	in := map[string]any{"name": fmt.Sprintf("bloomery %s #%d", scope.PushPrefix, n), "scopes": []string{"write_repository"},
		"access_level": 30, "expires_at": expires.Format(time.DateOnly)}
	var out struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	if err := p.call(ctx, http.MethodPost, proj+"/access_tokens", nil, in, &out); err != nil {
		return scm.Token{}, err
	}
	return scm.Token{Value: out.Token, ExpiresAt: expires, ID: strconv.FormatInt(out.ID, 10)}, nil
}

// RevokeToken implements scm.Provider: it revokes a project access token
// (ADR 0070). GitLab answers 404 for a token already revoked or a project
// deleted since, which counts as revoked. A service-mode token has no ID.
func (p *Provider) RevokeToken(ctx context.Context, repo scm.RepoRef, tokenID string) error {
	if tokenID == "" {
		return nil
	}
	if _, err := strconv.ParseInt(tokenID, 10, 64); err != nil {
		return fmt.Errorf("scm gitlab: token id %q is not a number", tokenID)
	}
	proj, err := project(repo)
	if err != nil {
		return err
	}
	err = p.call(ctx, http.MethodDelete, proj+"/access_tokens/"+tokenID, nil, nil, nil)
	if isStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

type mergeRequest struct {
	IID          int    `json:"iid"`
	WebURL       string `json:"web_url"`
	SHA          string `json:"sha"`
	Description  string `json:"description"`
	SourceBranch string `json:"source_branch"`
}

// OpenMergeRequest implements scm.Provider. GitLab has no idempotency keys:
// the key is kept in the description and looked up among open merge
// requests of the same branches first.
func (p *Provider) OpenMergeRequest(ctx context.Context, req scm.MRRequest) (scm.MR, error) {
	proj, err := project(req.Repo)
	if err != nil {
		return scm.MR{}, err
	}
	if _, err := p.GetBranchHead(ctx, req.Repo, req.SourceBranch); err != nil {
		return scm.MR{}, err
	}
	marker := ""
	if req.IdempotencyKey != "" {
		marker = fmt.Sprintf(idemMarker, req.IdempotencyKey)
		var open []mergeRequest
		q := url.Values{"state": {"opened"}, "source_branch": {req.SourceBranch}, "target_branch": {req.TargetBranch}}
		if err := p.call(ctx, http.MethodGet, proj+"/merge_requests", q, nil, &open); err != nil {
			return scm.MR{}, err
		}
		for _, mr := range open {
			if strings.Contains(mr.Description, marker) {
				return toMR(mr), nil
			}
		}
	}
	desc := req.Description
	if marker != "" {
		desc = strings.TrimRight(desc, "\n") + "\n\n" + marker
	}
	var mr mergeRequest
	in := map[string]any{"source_branch": req.SourceBranch, "target_branch": req.TargetBranch, "title": req.Title, "description": desc}
	if err := p.call(ctx, http.MethodPost, proj+"/merge_requests", nil, in, &mr); err != nil {
		return scm.MR{}, err
	}
	return toMR(mr), nil
}

func toMR(mr mergeRequest) scm.MR {
	return scm.MR{ID: strconv.Itoa(mr.IID), URL: mr.WebURL, SourceSHA: mr.SHA}
}

// CommentMergeRequest implements scm.Provider.
func (p *Provider) CommentMergeRequest(ctx context.Context, ref scm.MRRef, body string) error {
	proj, err := project(ref.Repo)
	if err != nil {
		return err
	}
	if _, err := strconv.Atoi(ref.ID); err != nil {
		return fmt.Errorf("merge request %q: %w", ref.ID, scm.ErrNotFound)
	}
	err = p.call(ctx, http.MethodPost, proj+"/merge_requests/"+ref.ID+"/notes", nil, map[string]any{"body": body}, nil)
	if isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("merge request %s: %w", ref.ID, scm.ErrNotFound)
	}
	return err
}

// CommentIssue implements scm.Provider: a note on the issue with this iid.
func (p *Provider) CommentIssue(ctx context.Context, repo scm.RepoRef, number, body string) error {
	proj, err := project(repo)
	if err != nil {
		return err
	}
	if n, err := strconv.Atoi(number); err != nil || n < 1 {
		return fmt.Errorf("issue %q: %w", number, scm.ErrNotFound)
	}
	err = p.call(ctx, http.MethodPost, proj+"/issues/"+number+"/notes", nil, map[string]any{"body": body}, nil)
	if isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("issue %s: %w", number, scm.ErrNotFound)
	}
	return err
}

// gitlabStates maps commit status states to GitLab's.
var gitlabStates = map[string]string{scm.StatusSuccess: "success", scm.StatusFailure: "failed"}

// SetCommitStatus implements scm.Provider (ADR 0060): an external job named
// st.Name with the title as description and the link as target URL, in
// the pipeline of st.Ref on the commit (GitLab creates an external
// pipeline when there is none). GitLab only updates a job of that name
// while it is pending or running, so a repeat adds a finished job and the
// newest one is shown. The summary does not fit a description: it is not
// sent.
func (p *Provider) SetCommitStatus(ctx context.Context, repo scm.RepoRef, st scm.CommitStatus) error {
	if err := st.Validate(); err != nil {
		return err
	}
	proj, err := project(repo)
	if err != nil {
		return err
	}
	in := map[string]any{"state": gitlabStates[st.State], "name": st.Name, "description": st.Title}
	if st.Ref != "" {
		in["ref"] = st.Ref
	}
	if st.DetailsURL != "" {
		in["target_url"] = st.DetailsURL
	}
	err = p.call(ctx, http.MethodPost, proj+"/statuses/"+url.PathEscape(st.SHA), nil, in, nil)
	if isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("commit %s: %w: %w", st.SHA, scm.ErrNotFound, err)
	}
	return err
}

// mergeRequestHook is the part of a GitLab "Merge Request Hook" payload used here.
type mergeRequestHook struct {
	ObjectAttributes struct {
		IID          int    `json:"iid"`
		SourceBranch string `json:"source_branch"`
		Action       string `json:"action"`
		MergeSHA     string `json:"merge_commit_sha"`
	} `json:"object_attributes"`
}

// mergeRequestEvent maps a merged merge request to scm.mr.merged with
// payload {mergeRequest, sha}; other actions are scm.ErrIgnoredEvent.
func mergeRequestEvent(body []byte) (scm.InboundEvent, error) {
	var h mergeRequestHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm gitlab: decode merge request hook: %w", err)
	}
	a := h.ObjectAttributes
	if a.Action != "merge" || a.IID <= 0 {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	id := strconv.Itoa(a.IID)
	return scm.InboundEvent{Signal: scm.SignalMRMerged, Branch: a.SourceBranch, MergedMR: id,
		Payload: map[string]any{"mergeRequest": id, "sha": a.MergeSHA}}, nil
}

// pipelineHook is the part of a GitLab "Pipeline Hook" payload used here.
type pipelineHook struct {
	ObjectKind       string `json:"object_kind"`
	ObjectAttributes struct {
		ID     int64  `json:"id"`
		Ref    string `json:"ref"`
		Tag    bool   `json:"tag"`
		SHA    string `json:"sha"`
		Status string `json:"status"`
	} `json:"object_attributes"`
	Builds []struct {
		Name string `json:"name"`
	} `json:"builds"`
}

// VerifyInboundWebhook implements scm.Provider: X-Gitlab-Token must equal
// the configured secret. Finished pipelines map to ci.pipeline.succeeded or
// ci.pipeline.failed with payload {ref, sha, pipelineId}, a merged merge
// request to scm.mr.merged, labels added to an issue and a new comment on
// one to an issue event (ADR 0029, ADR 0056), confidential issues included:
// GitLab sends those only to hooks that enable their own triggers. Other
// events and states are scm.ErrIgnoredEvent.
func (p *Provider) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	ev, err := p.verifyInbound(r)
	if err == nil {
		ev.DeliveryID = deliveryID(r.Header)
	}
	return ev, err
}

// deliveryID is the id GitLab keeps across retries of one delivery:
// Idempotency-Key, or the event's UUID before GitLab 17.4. Webhooks that
// trigger one another share the UUID, so it is only the fallback.
func deliveryID(h http.Header) string {
	return cmp.Or(h.Get("Idempotency-Key"), h.Get("X-Gitlab-Event-UUID"))
}

func (p *Provider) verifyInbound(r *http.Request) (scm.InboundEvent, error) {
	secret, err := p.webhookSecret.Get(r.Context())
	if errors.Is(err, plugin.ErrSecretNotSet) {
		return scm.InboundEvent{}, scm.ErrNotSupported
	}
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm gitlab: webhook secret: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gitlab-Token")), []byte(secret)) != 1 {
		return scm.InboundEvent{}, errors.New("scm gitlab: X-Gitlab-Token does not match")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm gitlab: read webhook: %w", err)
	}
	switch r.Header.Get("X-Gitlab-Event") {
	case "Pipeline Hook":
		return pipelineEvent(body)
	case "Merge Request Hook":
		return mergeRequestEvent(body)
	case "Issue Hook", "Confidential Issue Hook":
		return p.issueHookEvent(r.Context(), body)
	case "Note Hook", "Confidential Note Hook":
		return p.noteHookEvent(r.Context(), body)
	default:
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
}

// onlyEvidenceJobs reports a pipeline that holds nothing but Bloomery's
// evidence status: the external pipeline GitLab creates for it when the
// commit has none. Its result is Bloomery's own, never CI's (ADR 0060).
func onlyEvidenceJobs(h pipelineHook) bool {
	if len(h.Builds) == 0 {
		return false
	}
	for _, b := range h.Builds {
		if b.Name != scm.EvidenceStatusName {
			return false
		}
	}
	return true
}

// pipelineEvent maps a finished pipeline to a CI signal.
func pipelineEvent(body []byte) (scm.InboundEvent, error) {
	var h pipelineHook
	if err := json.Unmarshal(body, &h); err != nil {
		return scm.InboundEvent{}, fmt.Errorf("scm gitlab: decode pipeline hook: %w", err)
	}
	a := h.ObjectAttributes
	if onlyEvidenceJobs(h) {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	var signal string
	switch a.Status {
	case "success":
		signal = scm.SignalPipelineSucceeded
	case "failed":
		signal = scm.SignalPipelineFailed
	default:
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	ev := scm.InboundEvent{Signal: signal, Payload: map[string]any{"ref": a.Ref, "sha": a.SHA, "pipelineId": a.ID, "status": a.Status}}
	if !a.Tag {
		ev.Branch = a.Ref
	}
	return ev, nil
}
