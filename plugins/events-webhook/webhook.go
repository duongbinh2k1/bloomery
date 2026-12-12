// Package eventswebhook is the builtin `webhook` event sink (DESIGN §21): it
// POSTs each event as structured CloudEvents JSON and signs it with
//
//	Bloomery-Signature: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>
//
// Receivers check the signature and that t is within ±5 minutes. The
// secret is read from an environment variable, never from the config file.
//
// It may only import pkg/.
package eventswebhook

import (
	"bytes"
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
	"strconv"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
)

// Name is the sink's registered name.
const Name = "webhook"

// Header names.
const (
	HeaderSignature = "Bloomery-Signature"
	HeaderDelivery  = "Bloomery-Delivery"
	HeaderEvent     = "Bloomery-Event"
)

// Tolerance is how far a signature's timestamp may be from the receiver's clock.
const Tolerance = 5 * time.Minute

const defaultTimeout = 10 * time.Second

func init() {
	events.Builtins.Register(Name, func(ctx context.Context, cfg plugin.Config, host plugin.Host) (events.Sink, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(ctx, c, host)
	})
}

// Config configures the sink.
type Config struct {
	URL string `json:"url"`
	// SecretEnv names the signing secret, read through the host at each
	// delivery (ADR 0038).
	SecretEnv string `json:"secretEnv"`
	// Timeout bounds one attempt; default 10s.
	Timeout string `json:"timeout,omitempty"`
}

// Sink posts to one URL.
type Sink struct {
	url    string
	secret plugin.SecretVar
	http   *http.Client
	now    func() time.Time
}

// New checks c and that the secret is set.
func New(ctx context.Context, c Config, host plugin.Host) (*Sink, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("webhook: url %q must be an http(s) URL", c.URL)
	}
	if c.SecretEnv == "" {
		return nil, errors.New("webhook: secretEnv is required: every delivery is signed")
	}
	secret := host.Var(c.SecretEnv)
	if err := secret.Check(ctx); err != nil {
		return nil, fmt.Errorf("webhook: signing secret: %w", err)
	}
	timeout := defaultTimeout
	if c.Timeout != "" {
		if timeout, err = time.ParseDuration(c.Timeout); err != nil || timeout <= 0 {
			return nil, fmt.Errorf("webhook: timeout %q is not a positive duration", c.Timeout)
		}
	}
	return &Sink{url: c.URL, secret: secret, now: time.Now,
		http: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Info implements events.Sink.
func (s *Sink) Info() events.Info { return events.Info{Name: Name} }

// Deliver implements events.Sink. 2xx is success; 408, 429 and 5xx are
// retried; other statuses are permanent failures.
func (s *Sink) Deliver(ctx context.Context, deliveryID string, e events.Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("webhook: encode event: %w: %w", err, events.ErrPermanent)
	}
	secret, err := s.secret.Get(ctx)
	if err != nil {
		return fmt.Errorf("webhook: signing secret: %w", err) // retried: the store may recover
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("webhook: %w: %w", err, events.ErrPermanent)
	}
	req.Header.Set("Content-Type", "application/cloudevents+json")
	req.Header.Set(HeaderSignature, Sign([]byte(secret), s.now(), body))
	req.Header.Set(HeaderDelivery, deliveryID)
	req.Header.Set(HeaderEvent, e.Type)
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		return nil
	case c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500:
		return fmt.Errorf("webhook: HTTP %d", c)
	default:
		return fmt.Errorf("webhook: HTTP %d: %w", c, events.ErrPermanent)
	}
}

// Sign returns the Bloomery-Signature header value for body at t.
func Sign(secret []byte, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + mac(secret, ts, body)
}

func mac(secret []byte, ts string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(ts))
	m.Write([]byte("."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// ErrBadSignature is returned by Verify.
var ErrBadSignature = errors.New("webhook: bad signature")

// Verify checks a Bloomery-Signature header against body, as a receiver
// should: a v1 HMAC must match and t must be within Tolerance of now.
func Verify(secret []byte, header string, body []byte, now time.Time) error {
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return fmt.Errorf("%w: malformed header", ErrBadSignature)
	}
	if d := now.Sub(time.Unix(sec, 0)); d > Tolerance || d < -Tolerance {
		return fmt.Errorf("%w: timestamp outside ±%s", ErrBadSignature, Tolerance)
	}
	want := mac(secret, ts, body)
	for _, s := range sigs {
		if hmac.Equal([]byte(s), []byte(want)) {
			return nil
		}
	}
	return ErrBadSignature
}
