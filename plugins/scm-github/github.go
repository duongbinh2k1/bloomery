// Package scmgithub is the builtin `github` SCM provider (DESIGN §18.2,
// ADR 0028): GitHub's REST API for branches, pull requests and comments,
// a token or a GitHub App for credentials, and X-Hub-Signature-256
// verification for inbound webhooks.
//
// Secrets come from environment variables named in the configuration,
// never from the configuration itself. It may only import pkg/.
package scmgithub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Name is the provider's registered name.
const Name = "github"

// Defaults.
const (
	DefaultAPIURL           = "https://api.github.com"
	DefaultTokenEnv         = "GITHUB_TOKEN"
	DefaultPrivateKeyEnv    = "GITHUB_APP_PRIVATE_KEY"
	DefaultWebhookSecretEnv = "GITHUB_WEBHOOK_SECRET"
	DefaultCIApp            = "github-actions"
	defaultTimeout          = 15 * time.Second
	maxBody                 = 1 << 20
	pageSize                = "100"
)

// idemMarker hides a pull request's idempotency key in its body.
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

// Config configures the provider. Setting AppID selects GitHub App
// credentials; otherwise the token in TokenEnv is used. Secrets are named
// and read through the host where they are used (ADR 0038).
type Config struct {
	// APIURL is the REST endpoint: https://api.github.com (default) or
	// https://HOST/api/v3 for GitHub Enterprise Server.
	APIURL string `json:"apiURL,omitempty"`
	// TokenEnv names the variable holding a token (default GITHUB_TOKEN).
	TokenEnv string `json:"tokenEnv,omitempty"`
	// AppID is the GitHub App's id.
	AppID int64 `json:"appId,omitempty"`
	// PrivateKeyEnv names the variable holding the App's PEM private key
	// (default GITHUB_APP_PRIVATE_KEY).
	PrivateKeyEnv string `json:"privateKeyEnv,omitempty"`
	// WebhookSecretEnv names the variable holding the webhook secret
	// (default GITHUB_WEBHOOK_SECRET); unset disables inbound webhooks.
	WebhookSecretEnv string `json:"webhookSecretEnv,omitempty"`
	// CIApp is the app whose results map to CI signals (default
	// github-actions). For GitHub Actions the commit's workflow runs are
	// combined (ADR 0035); another app's check suites map one by one.
	CIApp string `json:"ciApp,omitempty"`
	// CIWorkflows names the GitHub Actions workflows whose runs count;
	// empty counts every workflow run on the commit.
	CIWorkflows []string `json:"ciWorkflows,omitempty"`
	Timeout     string   `json:"timeout,omitempty"`
}

// Provider implements scm.Provider for one GitHub endpoint.
type Provider struct {
	api   *client
	creds credentials
	// webhookSecret is optional: unset disables inbound webhooks.
	webhookSecret plugin.SecretVar
	ciApp         string
	// ciWorkflows narrows the workflows that count; empty means all.
	ciWorkflows []string
	// appID is the GitHub App's id, 0 with a token: only Apps can write
	// check runs, so a token writes commit statuses (ADR 0060).
	appID int64
}

// New checks c and that the credentials it names are set.
func New(ctx context.Context, c Config, host plugin.Host) (*Provider, error) {
	return newProvider(ctx, c, host, time.Now)
}

func newProvider(ctx context.Context, c Config, host plugin.Host, now func() time.Time) (*Provider, error) {
	base, err := url.Parse(strings.TrimRight(orDefault(c.APIURL, DefaultAPIURL), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("scm github: apiURL %q must be an http(s) URL", c.APIURL)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("scm github: timeout %q is not a positive duration", c.Timeout)
		}
	}
	api := &client{base: base, http: &http.Client{Timeout: timeout}}
	creds, err := newCredentials(ctx, c, host, api, now)
	if err != nil {
		return nil, err
	}
	return &Provider{api: api, creds: creds, webhookSecret: host.Var(orDefault(c.WebhookSecretEnv, DefaultWebhookSecretEnv)),
		ciApp: orDefault(c.CIApp, DefaultCIApp), ciWorkflows: c.CIWorkflows, appID: c.AppID}, nil
}

func newCredentials(ctx context.Context, c Config, host plugin.Host, api *client, now func() time.Time) (credentials, error) {
	if c.AppID == 0 {
		token := host.Var(orDefault(c.TokenEnv, DefaultTokenEnv))
		if err := token.Check(ctx); err != nil {
			return nil, fmt.Errorf("scm github: the token (or set appId): %w", err)
		}
		return tokenAuth{token: token, now: now}, nil
	}
	if c.AppID < 0 {
		return nil, fmt.Errorf("scm github: appId %d is not a GitHub App id", c.AppID)
	}
	return newAppAuth(ctx, api, c.AppID, host.Var(orDefault(c.PrivateKeyEnv, DefaultPrivateKeyEnv)), now)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Info implements scm.Provider. Neither tokens nor App installation tokens
// can be limited to a branch prefix; protect the default branch instead.
func (p *Provider) Info() scm.Info { return scm.Info{Name: Name} }

// call authenticates as the provider on repo and sends one request.
func (p *Provider) call(ctx context.Context, repo repoPath, method, path string, query url.Values, in, out any) error {
	token, err := p.creds.apiToken(ctx, repo)
	if err != nil {
		return err
	}
	return p.api.call(ctx, method, repo.api()+path, query, token, in, out)
}

// GetBranchHead implements scm.Provider.
func (p *Provider) GetBranchHead(ctx context.Context, ref scm.RepoRef, branch string) (string, error) {
	repo, err := parseRepo(ref.URL)
	if err != nil {
		return "", err
	}
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	err = p.call(ctx, repo, http.MethodGet, "/branches/"+escapeRef(branch), nil, nil, &out)
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusNotFound && strings.Contains(ae.message, "Branch not found") {
		return "", fmt.Errorf("%s: %w", branch, scm.ErrBranchNotFound)
	}
	return out.Commit.SHA, err
}

// IssueToken implements scm.Provider: the configured token, or in App mode
// a fresh installation token that can only read and push this repository.
func (p *Provider) IssueToken(ctx context.Context, ref scm.RepoRef, scope scm.TokenScope) (scm.Token, error) {
	repo, err := parseRepo(ref.URL)
	if err != nil {
		return scm.Token{}, err
	}
	ttl := scope.TTL
	if ttl == 0 {
		ttl = time.Hour
	}
	return p.creds.pushToken(ctx, repo, ttl)
}

// RevokeToken implements scm.Provider (ADR 0070): in App mode it revokes
// an installation token this instance minted; a configured token has no
// ID. GitHub revokes an installation token only when called with the
// token, which the server never stores, so another instance's token
// answers scm.ErrTokenNotHeld.
func (p *Provider) RevokeToken(ctx context.Context, _ scm.RepoRef, tokenID string) error {
	return p.creds.revoke(ctx, tokenID)
}

type pull struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
	Head    struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

func (pr pull) mr() scm.MR {
	return scm.MR{ID: strconv.Itoa(pr.Number), URL: pr.HTMLURL, SourceSHA: pr.Head.SHA}
}

// OpenMergeRequest implements scm.Provider. GitHub has no idempotency
// keys: the key is kept in the body and looked up among open pull requests
// of the same branches first.
func (p *Provider) OpenMergeRequest(ctx context.Context, req scm.MRRequest) (scm.MR, error) {
	repo, err := parseRepo(req.Repo.URL)
	if err != nil {
		return scm.MR{}, err
	}
	if _, err := p.GetBranchHead(ctx, req.Repo, req.SourceBranch); err != nil {
		return scm.MR{}, err
	}
	body := req.Description
	if req.IdempotencyKey != "" {
		marker := fmt.Sprintf(idemMarker, req.IdempotencyKey)
		if pr, ok, err := p.findOpen(ctx, repo, req, marker); err != nil || ok {
			return pr.mr(), err
		}
		body = strings.TrimRight(body, "\n") + "\n\n" + marker
	}
	var pr pull
	in := map[string]any{"title": req.Title, "head": req.SourceBranch, "base": req.TargetBranch, "body": body}
	if err := p.call(ctx, repo, http.MethodPost, "/pulls", nil, in, &pr); err != nil {
		return scm.MR{}, err
	}
	return pr.mr(), nil
}

// findOpen looks for an open pull request of the same branches whose body
// holds marker.
func (p *Provider) findOpen(ctx context.Context, repo repoPath, req scm.MRRequest, marker string) (pull, bool, error) {
	var open []pull
	q := url.Values{"state": {"open"}, "head": {repo.owner + ":" + req.SourceBranch}, "base": {req.TargetBranch},
		"per_page": {pageSize}}
	if err := p.call(ctx, repo, http.MethodGet, "/pulls", q, nil, &open); err != nil {
		return pull{}, false, err
	}
	for _, pr := range open {
		if strings.Contains(pr.Body, marker) {
			return pr, true, nil
		}
	}
	return pull{}, false, nil
}

// CommentMergeRequest implements scm.Provider: an issue comment on the
// pull request.
func (p *Provider) CommentMergeRequest(ctx context.Context, ref scm.MRRef, body string) error {
	return p.comment(ctx, ref.Repo, ref.ID, body)
}

// CommentIssue implements scm.Provider.
func (p *Provider) CommentIssue(ctx context.Context, ref scm.RepoRef, number, body string) error {
	return p.comment(ctx, ref, number, body)
}

// comment posts on an issue or pull request: GitHub numbers them in one
// sequence and comments on both through the issues API.
func (p *Provider) comment(ctx context.Context, ref scm.RepoRef, number, body string) error {
	repo, err := parseRepo(ref.URL)
	if err != nil {
		return err
	}
	if n, err := strconv.Atoi(number); err != nil || n < 1 {
		return fmt.Errorf("issue %q: %w", number, scm.ErrNotFound)
	}
	err = p.call(ctx, repo, http.MethodPost, "/issues/"+number+"/comments", nil, map[string]any{"body": body}, nil)
	if isStatus(err, http.StatusNotFound) {
		return fmt.Errorf("issue %s: %w", number, scm.ErrNotFound)
	}
	return err
}

// SetCommitStatus implements scm.Provider (ADR 0060). A GitHub App writes a
// check run, which shows the title, the Markdown summary and the link; a
// repeat updates the App's check run of the same name and external id
// instead of adding one. GitHub lets only Apps write check runs, so with a
// token it writes a commit status: the title and the link, under the name
// as its context; GitHub keeps the latest status of each context.
func (p *Provider) SetCommitStatus(ctx context.Context, ref scm.RepoRef, st scm.CommitStatus) error {
	if err := st.Validate(); err != nil {
		return err
	}
	repo, err := parseRepo(ref.URL)
	if err != nil {
		return err
	}
	if p.appID != 0 {
		err = p.checkRun(ctx, repo, st)
	} else {
		err = p.commitStatus(ctx, repo, st)
	}
	var ae *apiError
	if errors.As(err, &ae) && (ae.status == http.StatusNotFound ||
		(ae.status == http.StatusUnprocessableEntity && strings.Contains(ae.message, "No commit found"))) {
		return fmt.Errorf("commit %s: %w: %w", st.SHA, scm.ErrNotFound, err)
	}
	return err
}

// checkRun creates the check run, or updates the one an earlier call
// created: the App's latest check run of this name on the commit, when its
// external id matches.
func (p *Provider) checkRun(ctx context.Context, repo repoPath, st scm.CommitStatus) error {
	summary := st.Summary
	if summary == "" {
		summary = st.Title
	}
	body := map[string]any{"name": st.Name, "conclusion": st.State, "external_id": st.ExternalID,
		"output": map[string]any{"title": st.Title, "summary": summary}}
	if st.DetailsURL != "" {
		body["details_url"] = st.DetailsURL
	}
	if st.ExternalID != "" {
		var list struct {
			CheckRuns []struct {
				ID         int64  `json:"id"`
				ExternalID string `json:"external_id"`
			} `json:"check_runs"`
		}
		q := url.Values{"check_name": {st.Name}, "app_id": {strconv.FormatInt(p.appID, 10)}, "filter": {"latest"}, "per_page": {pageSize}}
		if err := p.call(ctx, repo, http.MethodGet, "/commits/"+url.PathEscape(st.SHA)+"/check-runs", q, nil, &list); err != nil {
			return err
		}
		for _, cr := range list.CheckRuns {
			if cr.ExternalID == st.ExternalID {
				return p.call(ctx, repo, http.MethodPatch, "/check-runs/"+strconv.FormatInt(cr.ID, 10), nil, body, nil)
			}
		}
	}
	body["head_sha"] = st.SHA
	return p.call(ctx, repo, http.MethodPost, "/check-runs", nil, body, nil)
}

// commitStatus maps the states to GitHub's success and failure.
func (p *Provider) commitStatus(ctx context.Context, repo repoPath, st scm.CommitStatus) error {
	body := map[string]any{"state": st.State, "description": st.Title, "context": st.Name}
	if st.DetailsURL != "" {
		body["target_url"] = st.DetailsURL
	}
	return p.call(ctx, repo, http.MethodPost, "/statuses/"+url.PathEscape(st.SHA), nil, body, nil)
}
