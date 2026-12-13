// Package scmbitbucket is the builtin `bitbucket` SCM provider for
// Bitbucket Cloud (DESIGN §18.2, ADR 0061): REST API 2.0 for branches,
// pull requests, comments and build statuses, an access token for
// credentials, and X-Hub-Signature verification for inbound webhooks.
//
// Secrets come from environment variables named in the configuration,
// never from the configuration itself. It may only import pkg/.
package scmbitbucket

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Name is the provider's registered name.
const Name = "bitbucket"

// Defaults.
const (
	DefaultAPIURL           = "https://api.bitbucket.org/2.0"
	DefaultTokenEnv         = "BITBUCKET_TOKEN"
	DefaultWebhookSecretEnv = "BITBUCKET_WEBHOOK_SECRET"
	defaultTimeout          = 15 * time.Second
	maxBody                 = 1 << 20
	pageLen                 = "50"
)

// GitUser is the user name git sends with an access token over HTTPS
// (https://support.atlassian.com/bitbucket-cloud/docs/using-access-tokens/).
const GitUser = "x-token-auth"

// idemMarker hides a pull request's idempotency key in its description.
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
	// APIURL is the REST endpoint (default https://api.bitbucket.org/2.0).
	APIURL string `json:"apiURL,omitempty"`
	// TokenEnv names the variable holding a repository, project or
	// workspace access token (default BITBUCKET_TOKEN).
	TokenEnv string `json:"tokenEnv,omitempty"`
	// WebhookSecretEnv names the variable holding the webhook secret
	// (default BITBUCKET_WEBHOOK_SECRET); unset disables inbound webhooks.
	WebhookSecretEnv string `json:"webhookSecretEnv,omitempty"`
	// CIKeys names the build status keys whose results count as CI; empty
	// counts every key but Bloomery's own.
	CIKeys  []string `json:"ciKeys,omitempty"`
	Timeout string   `json:"timeout,omitempty"`
}

// Provider implements scm.Provider for Bitbucket Cloud.
type Provider struct {
	api   *url.URL
	token plugin.SecretVar
	// webhookSecret is optional: unset disables inbound webhooks.
	webhookSecret plugin.SecretVar
	ciKeys        []string
	http          *http.Client
	now           func() time.Time
}

// New checks c and that the access token is set.
func New(ctx context.Context, c Config, host plugin.Host) (*Provider, error) {
	api, err := url.Parse(strings.TrimRight(orDefault(c.APIURL, DefaultAPIURL), "/"))
	if err != nil || (api.Scheme != "http" && api.Scheme != "https") || api.Host == "" {
		return nil, fmt.Errorf("scm bitbucket: apiURL %q must be an http(s) URL", c.APIURL)
	}
	token := host.Var(orDefault(c.TokenEnv, DefaultTokenEnv))
	if err := token.Check(ctx); err != nil {
		return nil, fmt.Errorf("scm bitbucket: the access token: %w", err)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("scm bitbucket: timeout %q is not a positive duration", c.Timeout)
		}
	}
	return &Provider{api: api, token: token, webhookSecret: host.Var(orDefault(c.WebhookSecretEnv, DefaultWebhookSecretEnv)),
		ciKeys: c.CIKeys, http: &http.Client{Timeout: timeout}, now: time.Now}, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Info implements scm.Provider. Access tokens cannot be limited to a branch
// prefix; protect the default branch with branch restrictions instead.
func (p *Provider) Info() scm.Info { return scm.Info{Name: Name} }

// repoPath is a repository's workspace and slug.
type repoPath struct {
	workspace, slug string
}

// api is the escaped API path of the repository.
func (r repoPath) api() string {
	return "/repositories/" + url.PathEscape(r.workspace) + "/" + url.PathEscape(r.slug)
}

// RepoPath extracts workspace and slug from a repository URL
// (https://bitbucket.org/workspace/slug(.git),
// https://user@bitbucket.org/workspace/slug.git,
// git@bitbucket.org:workspace/slug.git or workspace/slug).
func RepoPath(repoURL string) (workspace, slug string, err error) {
	path := repoURL
	switch {
	case strings.Contains(repoURL, "://"):
		u, err := url.Parse(repoURL)
		if err != nil {
			return "", "", fmt.Errorf("scm bitbucket: repository url %q: %w", repoURL, err)
		}
		path = u.Path
	case strings.Contains(repoURL, ":"):
		_, path, _ = strings.Cut(repoURL, ":")
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("scm bitbucket: repository url %q must name workspace/repository", repoURL)
	}
	return parts[0], parts[1], nil
}

func parseRepo(repoURL string) (repoPath, error) {
	ws, slug, err := RepoPath(repoURL)
	return repoPath{workspace: ws, slug: slug}, err
}

// escapeRef escapes a branch name for a path, keeping its slashes.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// apiError is a non-2xx answer.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("scm bitbucket: HTTP %d: %s", e.status, e.message)
}

func isStatus(err error, status int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.status == status
}

// call sends one request authenticated with the access token; path is
// escaped by the caller.
func (p *Provider) call(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := *p.api
	u.RawPath = p.api.EscapedPath() + path
	u.Path, _ = url.PathUnescape(u.RawPath)
	u.RawQuery = query.Encode()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("scm bitbucket: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	token, err := p.token.Get(ctx)
	if err != nil {
		return fmt.Errorf("scm bitbucket: access token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return fmt.Errorf("scm bitbucket: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("scm bitbucket: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("scm bitbucket: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(string(raw))
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		return &apiError{status: resp.StatusCode, message: msg}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("scm bitbucket: decode %s %s: %w", method, path, err)
	}
	return nil
}

// GetBranchHead implements scm.Provider. Bitbucket answers 404 both for a
// missing branch and a missing repository: the repository is looked up to
// tell them apart.
func (p *Provider) GetBranchHead(ctx context.Context, ref scm.RepoRef, branch string) (string, error) {
	repo, err := parseRepo(ref.URL)
	if err != nil {
		return "", err
	}
	var out struct {
		Target struct {
			Hash string `json:"hash"`
		} `json:"target"`
	}
	err = p.call(ctx, http.MethodGet, repo.api()+"/refs/branches/"+escapeRef(branch), nil, nil, &out)
	if !isStatus(err, http.StatusNotFound) {
		return out.Target.Hash, err
	}
	if rerr := p.call(ctx, http.MethodGet, repo.api(), nil, nil, nil); rerr != nil {
		return "", fmt.Errorf("scm bitbucket: repository %s/%s: %w", repo.workspace, repo.slug, rerr)
	}
	return "", fmt.Errorf("%s: %w", branch, scm.ErrBranchNotFound)
}

// IssueToken implements scm.Provider: the configured access token, valid
// for the lease's TTL as far as Bloomery is concerned, for git as user
// x-token-auth. Bitbucket offers no API to mint access tokens, so the
// token has no ID and is not revoked when the lease ends (ADR 0070).
func (p *Provider) IssueToken(ctx context.Context, ref scm.RepoRef, scope scm.TokenScope) (scm.Token, error) {
	if _, err := parseRepo(ref.URL); err != nil {
		return scm.Token{}, err
	}
	ttl := scope.TTL
	if ttl == 0 {
		ttl = time.Hour
	}
	token, err := p.token.Get(ctx)
	if err != nil {
		return scm.Token{}, fmt.Errorf("scm bitbucket: access token: %w", err)
	}
	return scm.Token{Value: token, ExpiresAt: p.now().Add(ttl), GitUser: GitUser}, nil
}

// RevokeToken implements scm.Provider. The configured access token has no
// ID and must outlive the lease, so there is nothing to revoke (ADR 0070).
func (p *Provider) RevokeToken(context.Context, scm.RepoRef, string) error { return nil }

type pullRequest struct {
	ID          int    `json:"id"`
	Description string `json:"description"`
	Links       struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

// mr uses head, the source branch's full hash: Bitbucket shortens the
// hashes it shows in pull requests.
func (pr pullRequest) mr(head string) scm.MR {
	return scm.MR{ID: strconv.Itoa(pr.ID), URL: pr.Links.HTML.Href, SourceSHA: head}
}

// OpenMergeRequest implements scm.Provider. Bitbucket has no idempotency
// keys: the key is kept in the description and looked up among open pull
// requests of the same branches first.
func (p *Provider) OpenMergeRequest(ctx context.Context, req scm.MRRequest) (scm.MR, error) {
	repo, err := parseRepo(req.Repo.URL)
	if err != nil {
		return scm.MR{}, err
	}
	head, err := p.GetBranchHead(ctx, req.Repo, req.SourceBranch)
	if err != nil {
		return scm.MR{}, err
	}
	desc := req.Description
	if req.IdempotencyKey != "" {
		marker := fmt.Sprintf(idemMarker, req.IdempotencyKey)
		if pr, ok, err := p.findOpen(ctx, repo, req, marker); err != nil || ok {
			return pr.mr(head), err
		}
		desc = strings.TrimRight(desc, "\n") + "\n\n" + marker
	}
	in := map[string]any{"title": req.Title, "description": desc,
		"source": map[string]any{"branch": map[string]any{"name": req.SourceBranch}}}
	if req.TargetBranch != "" {
		in["destination"] = map[string]any{"branch": map[string]any{"name": req.TargetBranch}}
	}
	var pr pullRequest
	if err := p.call(ctx, http.MethodPost, repo.api()+"/pullrequests", nil, in, &pr); err != nil {
		return scm.MR{}, err
	}
	return pr.mr(head), nil
}

// quote is a string literal of Bitbucket's filtering language.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// findOpen looks for an open pull request of the same branches whose
// description holds marker.
func (p *Provider) findOpen(ctx context.Context, repo repoPath, req scm.MRRequest, marker string) (pullRequest, bool, error) {
	var page struct {
		Values []pullRequest `json:"values"`
	}
	q := url.Values{"state": {"OPEN"}, "pagelen": {pageLen},
		"q": {"source.branch.name = " + quote(req.SourceBranch) + " AND destination.branch.name = " + quote(req.TargetBranch)}}
	if err := p.call(ctx, http.MethodGet, repo.api()+"/pullrequests", q, nil, &page); err != nil {
		return pullRequest{}, false, err
	}
	for _, pr := range page.Values {
		if strings.Contains(pr.Description, marker) {
			return pr, true, nil
		}
	}
	return pullRequest{}, false, nil
}

// CommentMergeRequest implements scm.Provider.
func (p *Provider) CommentMergeRequest(ctx context.Context, ref scm.MRRef, body string) error {
	repo, err := parseRepo(ref.Repo.URL)
	if err != nil {
		return err
	}
	if n, err := strconv.Atoi(ref.ID); err != nil || n < 1 {
		return fmt.Errorf("pull request %q: %w", ref.ID, scm.ErrNotFound)
	}
	in := map[string]any{"content": map[string]any{"raw": body}}
	err = p.call(ctx, http.MethodPost, repo.api()+"/pullrequests/"+ref.ID+"/comments", nil, in, nil)
	if isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("pull request %s: %w: %w", ref.ID, scm.ErrNotFound, err)
	}
	return err
}

// CommentIssue implements scm.Provider: Bitbucket Cloud removed its issue
// tracker and the API for it (ADR 0061).
func (p *Provider) CommentIssue(context.Context, scm.RepoRef, string, string) error {
	return scm.ErrNotSupported
}

// bitbucketStates maps commit status states to build status states.
var bitbucketStates = map[string]string{scm.StatusSuccess: "SUCCESSFUL", scm.StatusFailure: "FAILED"}

// SetCommitStatus implements scm.Provider (ADR 0060): a build status keyed
// by st.Name, with the title as description and the link as URL. Bitbucket
// overwrites the status of the same key on the commit, so a repeat
// replaces it. The summary does not fit a description: it is not sent.
func (p *Provider) SetCommitStatus(ctx context.Context, ref scm.RepoRef, st scm.CommitStatus) error {
	if err := st.Validate(); err != nil {
		return err
	}
	repo, err := parseRepo(ref.URL)
	if err != nil {
		return err
	}
	in := map[string]any{"key": st.Name, "name": st.Name, "state": bitbucketStates[st.State], "description": st.Title}
	if st.Ref != "" {
		in["refname"] = st.Ref
	}
	if st.DetailsURL != "" {
		in["url"] = st.DetailsURL
	}
	err = p.call(ctx, http.MethodPost, repo.api()+"/commit/"+url.PathEscape(st.SHA)+"/statuses/build", nil, in, nil)
	if isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("commit %s: %w: %w", st.SHA, scm.ErrNotFound, err)
	}
	return err
}
