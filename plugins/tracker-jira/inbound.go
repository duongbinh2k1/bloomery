package jira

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
	"regexp"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
)

// Webhook events Bloomery reads.
const (
	eventIssueUpdated   = "jira:issue_updated"
	eventCommentCreated = "comment_created"
)

// webhook is the part of a Jira webhook body Bloomery reads.
type webhook struct {
	WebhookEvent string `json:"webhookEvent"`
	User         *user  `json:"user"`
	Issue        struct {
		Key string `json:"key"`
	} `json:"issue"`
	Changelog struct {
		Items []struct {
			Field      string `json:"field"`
			FromString string `json:"fromString"`
			ToString   string `json:"toString"`
		} `json:"items"`
	} `json:"changelog"`
	Comment *struct {
		Body   string `json:"body"`
		Author *user  `json:"author"`
	} `json:"comment"`
}

// Sign returns the X-Hub-Signature value for body (tests and senders).
func Sign(secret, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// ReadInbound implements tracker.Provider.
func (p *Provider) ReadInbound(ctx context.Context, r *http.Request) (tracker.Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return tracker.Event{}, fmt.Errorf("jira: read webhook: %w", err)
	}
	if len(body) > maxBody {
		return tracker.Event{}, fmt.Errorf("jira: webhook body larger than %d bytes", maxBody)
	}
	if err := p.verify(ctx, r.Header.Get(HeaderSignature), body); err != nil {
		return tracker.Event{}, err
	}
	var w webhook
	if err := json.Unmarshal(body, &w); err != nil {
		return tracker.Event{}, fmt.Errorf("jira: decode webhook: %w", err)
	}
	ev := tracker.Event{DeliveryID: r.Header.Get(HeaderDelivery)}
	var sender *user
	switch w.WebhookEvent {
	case eventIssueUpdated:
		ev.Kind, sender = tracker.KindLabeled, w.User
		for _, it := range w.Changelog.Items {
			if it.Field == "labels" {
				ev.AddedLabels = addedLabels(it.FromString, it.ToString)
			}
		}
		if len(ev.AddedLabels) == 0 {
			return tracker.Event{}, tracker.ErrIgnoredEvent
		}
	case eventCommentCreated:
		if w.Comment == nil {
			return tracker.Event{}, tracker.ErrIgnoredEvent
		}
		ev.Kind, sender, ev.Comment = tracker.KindCommented, w.Comment.Author, w.Comment.Body
	default:
		return tracker.Event{}, tracker.ErrIgnoredEvent
	}
	if sender == nil || sender.id() == "" {
		return tracker.Event{}, errors.New("jira: webhook names no user")
	}
	ev.Sender = sender.id()
	self, err := p.self(ctx)
	if err != nil {
		return tracker.Event{}, err
	}
	ev.SenderIsBot = sender.AccountType == "app" || ev.Sender == self
	if ev.Issue, err = p.issue(ctx, w.Issue.Key); err != nil {
		return tracker.Event{}, err
	}
	return ev, nil
}

// verify checks the HMAC-SHA256 signature of body; unsigned webhooks are
// refused.
func (p *Provider) verify(ctx context.Context, header string, body []byte) error {
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return fmt.Errorf("%w: no sha256 %s header", tracker.ErrUnauthenticated, HeaderSignature)
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return fmt.Errorf("%w: malformed signature", tracker.ErrUnauthenticated)
	}
	secret, err := p.secret.Get(ctx)
	if err != nil {
		return fmt.Errorf("jira: webhook secret: %w", err)
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	if !hmac.Equal(got, m.Sum(nil)) {
		return fmt.Errorf("%w: signature mismatch", tracker.ErrUnauthenticated)
	}
	return nil
}

// addedLabels are the labels in to that are not in from; Jira lists
// labels separated by spaces.
func addedLabels(from, to string) []string {
	before := strings.Fields(from)
	var out []string
	for _, l := range strings.Fields(to) {
		if !slices.Contains(before, l) {
			out = append(out, l)
		}
	}
	return out
}

// issue reads an issue: comment webhooks omit its description and labels.
func (p *Provider) issue(ctx context.Context, key string) (tracker.Issue, error) {
	path, err := issuePath(key)
	if err != nil {
		return tracker.Issue{}, err
	}
	var out struct {
		Key    string `json:"key"`
		Fields struct {
			Summary     string   `json:"summary"`
			Description string   `json:"description"`
			Labels      []string `json:"labels"`
			Project     struct {
				Key string `json:"key"`
			} `json:"project"`
			Reporter *user `json:"reporter"`
		} `json:"fields"`
	}
	if err := p.call(ctx, http.MethodGet, path+"?fields=summary,description,labels,project,reporter", nil, &out); err != nil {
		return tracker.Issue{}, err
	}
	is := tracker.Issue{Key: out.Key, Project: out.Fields.Project.Key, Title: out.Fields.Summary, Body: out.Fields.Description,
		URL: p.base + "/browse/" + out.Key, Labels: out.Fields.Labels}
	if out.Fields.Reporter != nil {
		is.Author = out.Fields.Reporter.id()
	}
	return is, nil
}

var (
	mdLink = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)
	mdCode = regexp.MustCompile("`([^`\n]+)`")
	mdBold = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
)

// WikiFromMarkdown renders the Markdown Bloomery writes in comments
// (links, inline code, bold) as Jira wiki markup.
func WikiFromMarkdown(s string) string {
	s = mdLink.ReplaceAllString(s, "[$1|$2]")
	s = mdCode.ReplaceAllString(s, "{{$1}}")
	return mdBold.ReplaceAllString(s, "*$1*")
}
