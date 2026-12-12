package authn

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Token and session limits.
const (
	APITokenPrefix     = "blp_"
	DefaultTokenTTL    = 30 * 24 * time.Hour
	MaxTokenTTL        = 365 * 24 * time.Hour
	DefaultSessionTTL  = 12 * time.Hour
	maxTokenNameLength = 64
	touchEvery         = time.Minute
)

// Event types.
const (
	EventTokenCreated   = "dev.bloomery.token.created"
	EventTokenRevoked   = "dev.bloomery.token.revoked"
	EventSessionCreated = "dev.bloomery.session.created"
	EventSessionRevoked = "dev.bloomery.session.revoked"
)

// ErrNotFound is a token or session that does not exist, is not the
// caller's, or is no longer live.
var ErrNotFound = errors.New("not found")

// ErrBlocked is a user the identity provider deactivated (ADR 0048).
var ErrBlocked = errors.New("deactivated by the identity provider")

// refuseBlocked fails with ErrBlocked for a user the identity provider
// deactivated. The shared lock orders it with SCIM writes, so a credential
// issued here is either refused or revoked by the deactivation.
func refuseBlocked(ctx context.Context, q *db.Queries, user string) error {
	if err := q.LockSCIMShared(ctx); err != nil {
		return fmt.Errorf("lock scim: %w", err)
	}
	blocked, err := q.SCIMUserBlocked(ctx, user)
	if err != nil {
		return fmt.Errorf("check whether %s is deactivated: %w", user, err)
	}
	if blocked {
		return ErrBlocked
	}
	return nil
}

// ErrInvalid is a request with an invalid name or lifetime.
var ErrInvalid = errors.New("invalid")

// Credentials issues and checks personal API tokens and sessions. Only
// sha256 digests are stored; the secret is shown once.
type Credentials struct {
	store      *store.Store
	sessionTTL time.Duration
	now        func() time.Time
}

// NewCredentials returns credentials kept in st; sessionTTL zero means
// DefaultSessionTTL.
func NewCredentials(st *store.Store, sessionTTL time.Duration) *Credentials {
	if sessionTTL <= 0 {
		sessionTTL = DefaultSessionTTL
	}
	return &Credentials{store: st, sessionTTL: sessionTTL, now: time.Now}
}

// APIToken is a personal API token's metadata.
type APIToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

func secret(prefix string) (string, [32]byte, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", [32]byte{}, fmt.Errorf("generate secret: %w", err)
	}
	s := prefix + base64.RawURLEncoding.EncodeToString(buf)
	return s, sha256.Sum256([]byte(s)), nil
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func optTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func toAPIToken(r db.ApiToken) APIToken {
	return APIToken{ID: audit.UUIDString(r.ID), Name: r.Name, CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(),
		RevokedAt: optTime(r.RevokedAt), LastUsedAt: optTime(r.LastUsedAt)}
}

// CreateToken issues a personal API token for user; the secret is returned
// once. ttl zero means DefaultTokenTTL; above MaxTokenTTL is refused.
func (c *Credentials) CreateToken(ctx context.Context, user, name string, ttl time.Duration) (string, APIToken, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxTokenNameLength {
		return "", APIToken{}, fmt.Errorf("%w: token name must be 1 to %d characters", ErrInvalid, maxTokenNameLength)
	}
	if ttl == 0 {
		ttl = DefaultTokenTTL
	}
	if ttl < 0 || ttl > MaxTokenTTL {
		return "", APIToken{}, fmt.Errorf("%w: token lifetime must be at most 365 days", ErrInvalid)
	}
	tok, digest, err := secret(APITokenPrefix)
	if err != nil {
		return "", APIToken{}, err
	}
	now := c.now()
	var out APIToken
	err = c.store.InTx(ctx, func(q *db.Queries) error {
		if err := refuseBlocked(ctx, q, user); err != nil {
			return err
		}
		row, err := q.InsertAPIToken(ctx, db.InsertAPITokenParams{UserID: user, Name: name, Digest: digest[:], Now: ts(now), ExpiresAt: ts(now.Add(ttl))})
		if err != nil {
			return fmt.Errorf("insert api token: %w", err)
		}
		out = toAPIToken(row)
		return Record(ctx, q, user, "token.create", "token/"+out.ID, EventTokenCreated,
			map[string]any{"tokenId": out.ID, "user": user, "name": name, "expiresAt": out.ExpiresAt}, now)
	})
	return tok, out, err
}

// ListTokens lists user's tokens, newest first.
func (c *Credentials) ListTokens(ctx context.Context, user string) ([]APIToken, error) {
	rows, err := c.store.Queries().ListAPITokens(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	out := make([]APIToken, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAPIToken(r))
	}
	return out, nil
}

// RevokeToken revokes one of user's live tokens.
func (c *Credentials) RevokeToken(ctx context.Context, user, id string) error {
	var uid pgtype.UUID
	if err := uid.Scan(id); err != nil {
		return ErrNotFound
	}
	now := c.now()
	return c.store.InTx(ctx, func(q *db.Queries) error {
		if _, err := q.RevokeAPIToken(ctx, db.RevokeAPITokenParams{Now: ts(now), ID: uid, UserID: user}); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return fmt.Errorf("revoke api token: %w", err)
		}
		return Record(ctx, q, user, "token.revoke", "token/"+id, EventTokenRevoked, map[string]any{"tokenId": id, "user": user}, now)
	})
}

// token checks a personal API token; it returns the user id.
func (c *Credentials) token(ctx context.Context, tok string) (string, bool) {
	d := sha256.Sum256([]byte(tok))
	now := c.now()
	row, err := c.store.Queries().GetLiveAPIToken(ctx, db.GetLiveAPITokenParams{Digest: d[:], Now: ts(now)})
	if err != nil {
		return "", false
	}
	_ = c.store.Queries().TouchAPIToken(ctx, db.TouchAPITokenParams{Now: ts(now), ID: row.ID, StaleBefore: ts(now.Add(-touchEvery))})
	return row.UserID, true
}

// CreateSession starts a browser session for user signed in by method
// ("oidc" or "token"); it returns the cookie value and its expiry.
func (c *Credentials) CreateSession(ctx context.Context, user, method string) (string, time.Time, error) {
	id, digest, err := secret("")
	if err != nil {
		return "", time.Time{}, err
	}
	now := c.now()
	exp := now.Add(c.sessionTTL)
	err = c.store.InTx(ctx, func(q *db.Queries) error {
		if err := refuseBlocked(ctx, q, user); err != nil {
			return err
		}
		if err := q.InsertSession(ctx, db.InsertSessionParams{Digest: digest[:], UserID: user, Method: method, Now: ts(now), ExpiresAt: ts(exp)}); err != nil {
			return fmt.Errorf("insert session: %w", err)
		}
		if err := q.DeleteExpiredSessions(ctx, ts(now)); err != nil {
			return fmt.Errorf("delete expired sessions: %w", err)
		}
		return Record(ctx, q, user, "session.create", "user/"+user, EventSessionCreated,
			map[string]any{"user": user, "method": method, "expiresAt": exp.UTC()}, now)
	})
	return id, exp, err
}

// session checks a session cookie value; it returns the user id.
func (c *Credentials) session(ctx context.Context, id string) (string, bool) {
	d := sha256.Sum256([]byte(id))
	row, err := c.store.Queries().GetLiveSession(ctx, db.GetLiveSessionParams{Digest: d[:], Now: ts(c.now())})
	if err != nil {
		return "", false
	}
	return row.UserID, true
}

// RevokeSession ends a session (sign out); an unknown one is a no-op.
func (c *Credentials) RevokeSession(ctx context.Context, id string) error {
	d := sha256.Sum256([]byte(id))
	now := c.now()
	return c.store.InTx(ctx, func(q *db.Queries) error {
		row, err := q.RevokeSession(ctx, db.RevokeSessionParams{Now: ts(now), Digest: d[:]})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("revoke session: %w", err)
		}
		return Record(ctx, q, row.UserID, "session.revoke", "user/"+row.UserID, EventSessionRevoked, map[string]any{"user": row.UserID}, now)
	})
}

// Record audits a change to a user or credential and emits its event, in
// q's transaction. Before an Organization exists there is no audit chain
// to append to; the event is still emitted.
func Record(ctx context.Context, q *db.Queries, actor, action, target, eventType string, data map[string]any, now time.Time) error {
	org, err := q.GetLiveOrganization(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("load organization: %w", err)
	default:
		raw, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("encode audit data: %w", err)
		}
		if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org.ID, Time: now, Actor: actor, Action: action, Target: target, Data: raw}); err != nil {
			return err
		}
	}
	data["actor"] = actor
	return outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: target, Data: data, Time: now})
}
