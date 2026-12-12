package runs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
)

// CIHookProvider is the provider segment of the generic CI webhook,
// POST /hooks/ci/<project> (ADR 0057). No SCM or tracker provider may be
// configured under this name.
const CIHookProvider = "ci"

// MinCISecretLength is the shortest CI webhook secret the server uses.
const MinCISecretLength = 16

// CI result statuses a sender may report.
const (
	CIStatusSucceeded = "succeeded"
	CIStatusFailed    = "failed"
)

// ErrHookUnauthenticated means the request was not signed with the
// project's CI webhook secret, or the signature is too old.
var ErrHookUnauthenticated = errors.New("webhook verification failed")

// WithSecrets sets where the server reads secrets that resources name,
// such as Project.spec.ci.webhookSecretEnv (ADR 0038). The zero Host reads
// the process environment.
func WithSecrets(h plugin.Host) Option { return func(s *Service) { s.secrets = h } }

// ciResult is the body a CI posts.
type ciResult struct {
	// Ref is the branch the CI ran on, with or without refs/heads/.
	Ref string `json:"ref"`
	// SHA is the commit the CI checked (40 or 64 hex digits).
	SHA string `json:"sha"`
	// Status is CIStatusSucceeded or CIStatusFailed.
	Status string `json:"status"`
	// Name and URL describe the pipeline; both optional.
	Name string `json:"name,omitempty"`
	URL  string `json:"url,omitempty"`
}

var commitSHA = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Limits on a CI result's fields.
const (
	maxCIRef  = 255
	maxCIName = 128
	maxCIURL  = 2048
)

// DeliverCI handles a POST to the generic CI webhook of project (ADR
// 0057). signature is the Bloomery-Signature header; the body must be
// signed with the secret Project.spec.ci.webhookSecretEnv names. A
// verified result becomes the same ci.pipeline.* signal the SCM providers
// send, so wait nodes treat both alike (ADR 0035). A request repeated
// within the signature's tolerance is ErrDuplicateDelivery.
func (s *Service) DeliverCI(ctx context.Context, project, signature string, body []byte) (InboundResult, error) {
	spec, err := s.hookProject(ctx, project)
	if err != nil {
		return InboundResult{}, err
	}
	if spec.CI == nil {
		return InboundResult{}, ErrUnknownHook
	}
	secret, err := s.ciSecret(ctx, spec.CI.WebhookSecretEnv)
	if err != nil {
		return InboundResult{}, err
	}
	at, err := webhooksig.Verify([]byte(secret), signature, body, s.now())
	if err != nil {
		return InboundResult{}, fmt.Errorf("%w: %w", ErrHookUnauthenticated, err)
	}
	ev, err := ciEvent("project/"+project, body)
	if err != nil {
		return InboundResult{}, err
	}
	// The signed (time, body) pair identifies the request: a replay inside
	// the tolerance repeats both, a new request signs a new time.
	ev.DeliveryID = fmt.Sprintf("%d.%x", at.Unix(), sha256.Sum256(body))
	return s.deliver(ctx, CIHookProvider, project, spec, ev)
}

// ciSecret reads the project's CI webhook secret. A missing or short
// secret is the server's configuration error, not the caller's.
func (s *Service) ciSecret(ctx context.Context, name string) (string, error) {
	secret, err := s.secrets.Secret(ctx, name)
	if err != nil {
		return "", fmt.Errorf("CI webhook secret: %w", err)
	}
	if len(secret) < MinCISecretLength {
		return "", fmt.Errorf("CI webhook secret %s is shorter than %d bytes", name, MinCISecretLength)
	}
	return secret, nil
}

// ciEvent checks a CI result and maps it to the signal SCM providers send
// for the same outcome, with the same payload keys.
func ciEvent(ref string, body []byte) (scm.InboundEvent, error) {
	var r ciResult
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return scm.InboundEvent{}, reject(ref, resource.ReasonInvalid, "body", "must be a JSON object {ref, sha, status, name?, url?}: %v", err)
	}
	if dec.More() {
		return scm.InboundEvent{}, reject(ref, resource.ReasonInvalid, "body", "must hold one JSON object")
	}
	var signal string
	switch r.Status {
	case CIStatusSucceeded:
		signal = scm.SignalPipelineSucceeded
	case CIStatusFailed:
		signal = scm.SignalPipelineFailed
	default:
		return scm.InboundEvent{}, reject(ref, resource.ReasonInvalid, "status", "must be %q or %q", CIStatusSucceeded, CIStatusFailed)
	}
	branch, err := ciBranch(ref, r.Ref)
	if err != nil {
		return scm.InboundEvent{}, err
	}
	sha := strings.ToLower(r.SHA)
	if !commitSHA.MatchString(sha) {
		return scm.InboundEvent{}, reject(ref, resource.ReasonInvalid, "sha", "must be a full commit id (40 or 64 hex digits)")
	}
	payload := map[string]any{"ref": branch, "sha": sha, "status": r.Status}
	if r.Name != "" {
		if len(r.Name) > maxCIName || !printable(r.Name) {
			return scm.InboundEvent{}, reject(ref, resource.ReasonInvalid, "name", "at most %d printable characters", maxCIName)
		}
		payload["name"] = r.Name
	}
	if r.URL != "" {
		u, err := url.Parse(r.URL)
		if err != nil || len(r.URL) > maxCIURL || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return scm.InboundEvent{}, reject(ref, resource.ReasonInvalid, "url", "must be an http(s) URL of at most %d characters", maxCIURL)
		}
		payload["url"] = r.URL
	}
	return scm.InboundEvent{Signal: signal, Branch: branch, Payload: payload}, nil
}

// ciBranch returns the branch name of ref. A result must name a branch:
// one without would reach every running run of the project.
func ciBranch(ref, raw string) (string, error) {
	if strings.HasPrefix(raw, "refs/") && !strings.HasPrefix(raw, "refs/heads/") {
		return "", reject(ref, resource.ReasonInvalid, "ref", "must be a branch, not %s", raw)
	}
	b := strings.TrimPrefix(raw, "refs/heads/")
	if b == "" || len(b) > maxCIRef || !printable(b) || strings.ContainsRune(b, ' ') {
		return "", reject(ref, resource.ReasonInvalid, "ref", "must be a branch name of at most %d characters", maxCIRef)
	}
	return b, nil
}

func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}
