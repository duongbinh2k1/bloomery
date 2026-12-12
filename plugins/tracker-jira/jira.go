// Package jira is the builtin `jira` tracker provider (ADR 0039): Jira
// Cloud and Data Center through REST API v2. It reads signed webhooks,
// comments on issues and keeps remote links to runs and merge requests.
// It may only import pkg/.
package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
)

// Name is the provider's registered name.
const Name = "jira"

// Defaults.
const (
	DefaultTokenEnv         = "JIRA_TOKEN"
	DefaultWebhookSecretEnv = "JIRA_WEBHOOK_SECRET"
	defaultTimeout          = 15 * time.Second
	maxBody                 = 1 << 20
)

// Headers Jira sends with webhooks.
const (
	HeaderSignature = "X-Hub-Signature"
	HeaderDelivery  = "X-Atlassian-Webhook-Identifier"
)

var keyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[0-9]+$`)

func init() {
	tracker.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (tracker.Provider, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the provider.
type Config struct {
	// URL is the Jira site, e.g. https://acme.atlassian.net.
	URL string `json:"url"`
	// Email is the account the API token belongs to (Jira Cloud). Without
	// it the token is sent as a personal access token (Data Center).
	Email string `json:"email,omitempty"`
	// TokenEnv names the API token (default JIRA_TOKEN).
	TokenEnv string `json:"tokenEnv,omitempty"`
	// WebhookSecretEnv names the webhooks' signing secret (default
	// JIRA_WEBHOOK_SECRET). Unsigned webhooks are refused.
	WebhookSecretEnv string `json:"webhookSecretEnv,omitempty"`
	// Timeout bounds each API call; default 15s.
	Timeout string `json:"timeout,omitempty"`
}

// Provider talks to one Jira site.
type Provider struct {
	base   string
	email  string
	token  plugin.SecretVar
	secret plugin.SecretVar
	http   *http.Client

	mu     sync.Mutex
	selfID string // the token's own account, read on first use
}

// New checks c and that its secrets are set.
func New(ctx context.Context, c Config, host plugin.Host) (*Provider, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("jira: url %q must be an http(s) URL", c.URL)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("jira: timeout %q is not a positive duration", c.Timeout)
		}
	}
	p := &Provider{base: strings.TrimRight(c.URL, "/"), email: c.Email,
		token: host.Var(orDefault(c.TokenEnv, DefaultTokenEnv)), secret: host.Var(orDefault(c.WebhookSecretEnv, DefaultWebhookSecretEnv)),
		http: &http.Client{Timeout: timeout}}
	if err := p.token.Check(ctx); err != nil {
		return nil, fmt.Errorf("jira: token: %w", err)
	}
	if err := p.secret.Check(ctx); err != nil {
		return nil, fmt.Errorf("jira: webhook secret: %w", err)
	}
	return p, nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// Info implements tracker.Provider.
func (p *Provider) Info() tracker.Info { return tracker.Info{Name: Name} }

// Comment implements tracker.Provider.
func (p *Provider) Comment(ctx context.Context, issue tracker.IssueRef, body string) error {
	path, err := issuePath(issue.Key, "comment")
	if err != nil {
		return err
	}
	return p.call(ctx, http.MethodPost, path, map[string]string{"body": WikiFromMarkdown(body)}, nil)
}

// Link implements tracker.Provider: a remote issue link whose globalId is
// l.ID, which Jira updates in place when posted again.
func (p *Provider) Link(ctx context.Context, issue tracker.IssueRef, l tracker.Link) error {
	path, err := issuePath(issue.Key, "remotelink")
	if err != nil {
		return err
	}
	if l.ID == "" || l.URL == "" {
		return errors.New("jira: a link needs an id and a url")
	}
	in := map[string]any{"globalId": l.ID, "object": map[string]any{"url": l.URL, "title": l.Title, "summary": l.Summary,
		"status": map[string]any{"resolved": l.Resolved}}}
	return p.call(ctx, http.MethodPost, path, in, nil)
}

func issuePath(key string, sub ...string) (string, error) {
	if !keyPattern.MatchString(key) {
		return "", fmt.Errorf("jira: %q is not an issue key", key)
	}
	return strings.Join(append([]string{"/rest/api/2/issue", url.PathEscape(key)}, sub...), "/"), nil
}

// apiError is a non-2xx answer.
type apiError struct {
	status   int
	messages []string
}

func (e *apiError) Error() string {
	if len(e.messages) == 0 {
		return fmt.Sprintf("HTTP %d", e.status)
	}
	return fmt.Sprintf("HTTP %d: %s", e.status, strings.Join(e.messages, "; "))
}

func (e *apiError) Unwrap() error {
	if e.status == http.StatusNotFound {
		return tracker.ErrNotFound
	}
	return nil
}

// call sends one authenticated API request.
func (p *Provider) call(ctx context.Context, method, path string, in, out any) error {
	token, err := p.token.Get(ctx)
	if err != nil {
		return fmt.Errorf("jira: token: %w", err)
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("jira: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, body)
	if err != nil {
		return fmt.Errorf("jira: %w", err)
	}
	if p.email != "" {
		req.SetBasicAuth(p.email, token)
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("jira: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("jira: read %s: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			ErrorMessages []string          `json:"errorMessages"`
			Errors        map[string]string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		msgs := e.ErrorMessages
		for k, v := range e.Errors {
			msgs = append(msgs, k+": "+v)
		}
		return fmt.Errorf("jira: %s %s: %w", method, path, &apiError{status: resp.StatusCode, messages: msgs})
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("jira: decode %s: %w", path, err)
	}
	return nil
}

// self is the id of the token's own account, so its comments are
// recognized as Bloomery's.
func (p *Provider) self(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.selfID != "" {
		return p.selfID, nil
	}
	var u user
	if err := p.call(ctx, http.MethodGet, "/rest/api/2/myself", nil, &u); err != nil {
		return "", err
	}
	if p.selfID = u.id(); p.selfID == "" {
		return "", errors.New("jira: /myself returned no account id or name")
	}
	return p.selfID, nil
}

// user is a Jira user in Cloud or Data Center shape.
type user struct {
	AccountID   string `json:"accountId"`
	AccountType string `json:"accountType"`
	Name        string `json:"name"`
}

// id is the account id on Cloud and the user name on Data Center.
func (u user) id() string {
	if u.AccountID != "" {
		return u.AccountID
	}
	return u.Name
}
