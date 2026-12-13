// Package gatewaylitellm is the builtin `litellm` gateway (DESIGN §16.1). It
// creates one LiteLLM virtual key per task lease through the proxy's admin
// API, with `max_budget` and `models` set, so the proxy stops the agent at
// the budget. The key's spend is the authoritative cost of the task.
//
// The master key is named in the config and read through the host where
// it is used (ADR 0038), never written in the config file. It may only import pkg/.
package gatewaylitellm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// Name is the gateway's registered name.
const Name = "litellm"

// DefaultMasterKeyEnv holds the LiteLLM master key unless MasterKeyEnv says otherwise.
const DefaultMasterKeyEnv = "LITELLM_MASTER_KEY"

const defaultTimeout = 15 * time.Second

// DefaultUsageDelay is Config.UsageDelay's default (ADR 0066).
const DefaultUsageDelay = 2 * time.Minute

// maxBody bounds an admin answer; maxSpendLogsBody a key's spend logs,
// one entry per model call.
const (
	maxBody          = 1 << 20
	maxSpendLogsBody = 64 << 20
)

func init() {
	gateway.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (gateway.Gateway, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the gateway.
type Config struct {
	// URL is the LiteLLM proxy as the server reaches it (admin API).
	URL string `json:"url"`
	// PublicURL is the proxy as sandboxes reach it; defaults to URL.
	PublicURL string `json:"publicUrl,omitempty"`
	// MasterKeyEnv names the master key (default LITELLM_MASTER_KEY).
	MasterKeyEnv string `json:"masterKeyEnv,omitempty"`
	// Timeout bounds each admin call; default 15s.
	Timeout string `json:"timeout,omitempty"`
	// UsageDelay is how long after a request its spend may still be
	// unrecorded (ADR 0066); default 2m, above LiteLLM's own 90-second
	// bound on its batched spend writes. Raise it with
	// proxy_batch_write_at.
	UsageDelay string `json:"usageDelay,omitempty"`
}

// Gateway talks to one LiteLLM proxy.
type Gateway struct {
	base, public string
	master       plugin.SecretVar
	http         *http.Client
	usageDelay   time.Duration
}

// New checks c and that the master key is set.
func New(ctx context.Context, c Config, host plugin.Host) (*Gateway, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("litellm: url %q must be an http(s) URL", c.URL)
	}
	env := c.MasterKeyEnv
	if env == "" {
		env = DefaultMasterKeyEnv
	}
	master := host.Var(env)
	if err := master.Check(ctx); err != nil {
		return nil, fmt.Errorf("litellm: master key: %w", err)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("litellm: timeout %q is not a positive duration", c.Timeout)
		}
	}
	usageDelay := DefaultUsageDelay
	if c.UsageDelay != "" {
		if usageDelay, err = time.ParseDuration(c.UsageDelay); err != nil || usageDelay < 0 {
			return nil, fmt.Errorf("litellm: usageDelay %q is not a duration of zero or more", c.UsageDelay)
		}
	}
	public := c.PublicURL
	if public == "" {
		public = c.URL
	}
	return &Gateway{base: strings.TrimRight(c.URL, "/"), public: strings.TrimRight(public, "/"),
		master: master, http: &http.Client{Timeout: timeout}, usageDelay: usageDelay}, nil
}

// Info implements gateway.Gateway.
func (g *Gateway) Info() gateway.Info {
	return gateway.Info{Name: Name, AuthoritativeUsage: true, UsageDelay: g.usageDelay}
}

type generateRequest struct {
	Models    []string          `json:"models,omitempty"`
	MaxBudget *float64          `json:"max_budget,omitempty"`
	Duration  string            `json:"duration,omitempty"`
	KeyAlias  string            `json:"key_alias,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

type generateResponse struct {
	Key     string `json:"key"`
	Token   string `json:"token"`
	Expires string `json:"expires"`
}

// IssueKey creates a virtual key. Its ID is LiteLLM's hashed token, so the
// secret itself is never stored by the server.
func (g *Gateway) IssueKey(ctx context.Context, req gateway.KeyRequest) (gateway.Key, error) {
	body := generateRequest{Models: req.Models, KeyAlias: "bloomery-" + req.TaskID + "-" + fmt.Sprint(time.Now().UnixNano()),
		Metadata: map[string]string{"bloomery_task_id": req.TaskID, "bloomery_run_id": req.RunID}}
	if req.MaxBudgetUSD > 0 {
		b := req.MaxBudgetUSD
		body.MaxBudget = &b
	}
	if req.TTL > 0 {
		body.Duration = fmt.Sprintf("%ds", int(req.TTL.Seconds()))
	}
	var providers []string
	if len(req.Models) == 1 {
		var err error
		if providers, err = g.providers(ctx, req.Models[0]); err != nil {
			return gateway.Key{}, err
		}
	}
	var out generateResponse
	if err := g.call(ctx, http.MethodPost, "/key/generate", body, &out); err != nil {
		return gateway.Key{}, fmt.Errorf("litellm: generate key: %w", err)
	}
	if out.Key == "" || out.Token == "" {
		return gateway.Key{}, errors.New("litellm: generate key: response has no key or token")
	}
	k := gateway.Key{ID: out.Token, Value: out.Key, BaseURL: g.public, Providers: providers}
	if out.Expires != "" {
		if t, err := time.Parse(time.RFC3339Nano, out.Expires); err == nil {
			k.ExpiresAt = t
		}
	}
	if k.ExpiresAt.IsZero() && req.TTL > 0 {
		k.ExpiresAt = time.Now().Add(req.TTL)
	}
	return k, nil
}

type modelGroupResponse struct {
	Data []struct {
		ModelGroup string   `json:"model_group"`
		Providers  []string `json:"providers"`
	} `json:"data"`
}

// providers are the providers LiteLLM routes a model group to, sorted; a
// model group it does not know has none.
func (g *Gateway) providers(ctx context.Context, model string) ([]string, error) {
	var out modelGroupResponse
	if err := g.call(ctx, http.MethodGet, "/model_group/info?model_group="+url.QueryEscape(model), nil, &out); err != nil {
		return nil, fmt.Errorf("litellm: model group info: %w", err)
	}
	var ps []string
	for _, d := range out.Data {
		if d.ModelGroup == model {
			ps = append(ps, d.Providers...)
		}
	}
	slices.Sort(ps)
	return slices.Compact(ps), nil
}

// spendLog is one request in LiteLLM's spend logs; the fields Usage sums.
type spendLog struct {
	Spend            float64 `json:"spend"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
}

// Usage sums the key's spend logs. /key/info's spend is not used: once a
// key is deleted it answers with the spend as of the deletion, and spend
// recorded later is missing (ADR 0066). /key/info still tells a key that
// never existed (404) from one that spent nothing.
func (g *Gateway) Usage(ctx context.Context, keyID string) (gateway.Usage, error) {
	if err := g.call(ctx, http.MethodGet, "/key/info?key="+url.QueryEscape(keyID), nil, nil); err != nil {
		return gateway.Usage{}, fmt.Errorf("litellm: key info: %w", err)
	}
	var logs []spendLog
	if err := g.do(ctx, http.MethodGet, "/spend/logs?api_key="+url.QueryEscape(keyID), nil, &logs, maxSpendLogsBody); err != nil {
		return gateway.Usage{}, fmt.Errorf("litellm: spend logs: %w", err)
	}
	var u gateway.Usage
	for _, l := range logs {
		u.SpendUSD += l.Spend
		u.InputTokens += l.PromptTokens
		u.OutputTokens += l.CompletionTokens
	}
	return u, nil
}

// RevokeKey deletes the key; an unknown key counts as revoked.
func (g *Gateway) RevokeKey(ctx context.Context, keyID string) error {
	err := g.call(ctx, http.MethodPost, "/key/delete", map[string][]string{"keys": {keyID}}, nil)
	if err != nil && !errors.Is(err, gateway.ErrUnknownKey) {
		return fmt.Errorf("litellm: delete key: %w", err)
	}
	return nil
}

func (g *Gateway) call(ctx context.Context, method, path string, in, out any) error {
	return g.do(ctx, method, path, in, out, maxBody)
}

// do makes one admin call, reading at most limit bytes of the answer.
func (g *Gateway) do(ctx context.Context, method, path string, in, out any, limit int64) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	master, err := g.master.Get(ctx)
	if err != nil {
		return fmt.Errorf("litellm: master key: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+master)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("%s %s: answer over %d bytes", method, strings.SplitN(path, "?", 2)[0], limit)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return gateway.ErrUnknownKey
	case resp.StatusCode >= 300:
		return fmt.Errorf("%s %s: HTTP %d: %s", method, strings.SplitN(path, "?", 2)[0], resp.StatusCode, snippet(raw))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// snippet keeps error bodies short; LiteLLM errors carry no secrets but may be long.
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
