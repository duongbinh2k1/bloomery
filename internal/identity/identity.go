// Package identity links SCM logins to Bloomery users (ADR 0029).
//
// A user asks for a one-time code bound to a provider and a login, then
// posts "/bloomery link <code>" as that login. The provider verifies the
// webhook, so the login is authentic; a code only works for the login it
// names, so copying a posted code gains nothing. Links decide who a run
// started from an issue is attributed to.
package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// CodeTTL is how long a link code is valid.
const CodeTTL = 15 * time.Minute

// Audit actions and event types.
const (
	AuditActionLink   = "identity.link"
	AuditActionUnlink = "identity.unlink"
	EventLinked       = "dev.bloomery.identity.linked"
	EventUnlinked     = "dev.bloomery.identity.unlinked"
)

// Errors.
var (
	ErrInvalid   = errors.New("identity: invalid")
	ErrNotFound  = errors.New("identity: not found")
	ErrForbidden = errors.New("identity: forbidden")
	// ErrBadCode is a code that is unknown, expired, used, or made for
	// another login.
	ErrBadCode = errors.New("identity: the code is not valid for this login")
)

var (
	providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	// Logins are SCM and chat logins, Jira account ids (712020:uuid) and
	// Jira Data Center user names (which may be emails).
	loginPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:@-]{0,127}$`)
	codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// Link is one SCM login linked to a user.
type Link struct {
	Provider string
	Login    string
	User     string
	LinkedAt time.Time
}

// Code is a freshly issued link code.
type Code struct {
	Code      string
	Provider  string
	Login     string
	ExpiresAt time.Time
}

// Command is what the code's owner posts to link the login.
func (c Code) Command() string { return "/bloomery link " + c.Code }

// Service manages identity links.
type Service struct {
	store *store.Store
	authz authz.Authorizer
	now   func() time.Time
}

// New returns a Service.
func New(st *store.Store, az authz.Authorizer) *Service {
	return &Service{store: st, authz: az, now: time.Now}
}

// NormalizeLogin lowercases a login and drops a leading "@": SCM logins
// are case-insensitive.
func NormalizeLogin(login string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(login), "@"))
}

func check(provider, login string) error {
	if !providerPattern.MatchString(provider) {
		return fmt.Errorf("%w: provider %q", ErrInvalid, provider)
	}
	if !loginPattern.MatchString(login) {
		return fmt.Errorf("%w: login %q", ErrInvalid, login)
	}
	return nil
}

func digest(code string) []byte {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return sum[:]
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// CreateCode issues a code that links login on provider to user once user
// posts it as that login. It replaces the user's previous code.
func (s *Service) CreateCode(ctx context.Context, user, provider, login string) (Code, error) {
	login = NormalizeLogin(login)
	if err := check(provider, login); err != nil {
		return Code{}, err
	}
	raw := make([]byte, 10) // 80 bits
	if _, err := rand.Read(raw); err != nil {
		return Code{}, fmt.Errorf("identity: random code: %w", err)
	}
	code := codeEncoding.EncodeToString(raw)
	now := s.now().UTC().Truncate(time.Microsecond)
	out := Code{Code: code, Provider: provider, Login: login, ExpiresAt: now.Add(CodeTTL)}
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.DeleteLinkCodesOf(ctx, db.DeleteLinkCodesOfParams{Provider: provider, UserID: user, Now: ts(now)}); err != nil {
			return fmt.Errorf("identity: drop old codes: %w", err)
		}
		return q.InsertLinkCode(ctx, db.InsertLinkCodeParams{Digest: digest(code), Provider: provider, Login: login,
			UserID: user, Now: ts(now), ExpiresAt: ts(out.ExpiresAt)})
	})
	if err != nil {
		return Code{}, fmt.Errorf("identity: store code: %w", err)
	}
	return out, nil
}

// Redeem links sender on provider to the user who made code, if code was
// made for sender. sender must come from a verified webhook.
func (s *Service) Redeem(ctx context.Context, provider, sender, code string) (Link, error) {
	sender = NormalizeLogin(sender)
	if err := check(provider, sender); err != nil {
		return Link{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	var out Link
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		c, err := q.TakeLinkCode(ctx, db.TakeLinkCodeParams{Digest: digest(code), Provider: provider, Login: sender, Now: ts(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBadCode
		}
		if err != nil {
			return fmt.Errorf("identity: take code: %w", err)
		}
		replaced, err := q.DeleteIdentitiesFor(ctx, db.DeleteIdentitiesForParams{Provider: provider, UserID: c.UserID, Login: sender})
		if err != nil {
			return fmt.Errorf("identity: free previous links: %w", err)
		}
		row, err := q.InsertIdentity(ctx, db.InsertIdentityParams{Provider: provider, Login: sender, UserID: c.UserID, Now: ts(now)})
		if err != nil {
			return fmt.Errorf("identity: link: %w", err)
		}
		out = toLink(row)
		data := map[string]any{"provider": provider, "login": sender, "user": c.UserID}
		if len(replaced) > 0 {
			var prev []map[string]string
			for _, r := range replaced {
				prev = append(prev, map[string]string{"login": r.Login, "user": r.UserID})
			}
			data["replaced"] = prev
		}
		// The actor is the user who asked for the code; the login proved it.
		return record(ctx, q, c.UserID, AuditActionLink, EventLinked, subject(provider, sender), data, now)
	})
	return out, err
}

// UserFor returns the user linked to login on provider, or ErrNotFound.
func (s *Service) UserFor(ctx context.Context, provider, login string) (string, error) {
	row, err := s.store.Queries().GetIdentityByLogin(ctx, db.GetIdentityByLoginParams{Provider: provider, Login: NormalizeLogin(login)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("identity: look up %s login: %w", provider, err)
	}
	return row.UserID, nil
}

// List returns actor's links, or everyone's when all is set (org-admin).
func (s *Service) List(ctx context.Context, actor string, all bool) ([]Link, error) {
	user := actor
	if all {
		if err := s.mustAdmin(ctx, actor); err != nil {
			return nil, err
		}
		user = ""
	}
	rows, err := s.store.Queries().ListIdentities(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("identity: list: %w", err)
	}
	out := make([]Link, 0, len(rows))
	for _, r := range rows {
		out = append(out, toLink(r))
	}
	return out, nil
}

// Unlink removes user's link on provider. Users remove their own; an
// org-admin may remove anyone's (empty user means actor).
func (s *Service) Unlink(ctx context.Context, actor, provider, user string) (Link, error) {
	if user == "" {
		user = actor
	}
	if user != actor {
		if err := s.mustAdmin(ctx, actor); err != nil {
			return Link{}, err
		}
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	var out Link
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		row, err := q.DeleteIdentity(ctx, db.DeleteIdentityParams{Provider: provider, UserID: user})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: %s has no %s link", ErrNotFound, user, provider)
		}
		if err != nil {
			return fmt.Errorf("identity: unlink: %w", err)
		}
		out = toLink(row)
		return record(ctx, q, actor, AuditActionUnlink, EventUnlinked, subject(provider, row.Login),
			map[string]any{"provider": provider, "login": row.Login, "user": user}, now)
	})
	return out, err
}

func (s *Service) mustAdmin(ctx context.Context, actor string) error {
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionIdentityAdmin, authz.Target{Kind: "identities"})
	if err != nil {
		return fmt.Errorf("identity: authorize: %w", err)
	}
	if !d.Allowed {
		return fmt.Errorf("%w: %s", ErrForbidden, d.Reason)
	}
	return nil
}

func subject(provider, login string) string { return "identity/" + provider + "/" + login }

func toLink(r db.ScmIdentity) Link {
	return Link{Provider: r.Provider, Login: r.Login, User: r.UserID, LinkedAt: r.LinkedAt.Time.UTC()}
}

// record writes the audit entry and the event in the caller's transaction.
func record(ctx context.Context, q *db.Queries, actor, action, eventType, subject string, data map[string]any, now time.Time) error {
	org, err := q.GetLiveOrganization(ctx)
	if err != nil {
		return fmt.Errorf("identity: load organization for audit: %w", err)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("identity: encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org.ID, Time: now, Actor: actor, Action: action, Target: subject, Data: raw}); err != nil {
		return err
	}
	data["actor"] = actor
	return outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: subject, Data: data, Time: now})
}
