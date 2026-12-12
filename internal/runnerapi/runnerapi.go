// Package runnerapi is the server side of the runner protocol (DESIGN §12,
// ADR 0012): join tokens, registration, leases, heartbeats, logs,
// artifacts and task completion, plus the server's own action worker.
package runnerapi

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Errors the API maps to Connect codes.
var (
	// ErrLeaseLost: the lease expired, was handed to another runner, or the
	// task finished or was canceled. The runner must stop.
	ErrLeaseLost = errors.New("lease lost")
	// ErrUnauthenticated: unknown, used or expired token or credential.
	ErrUnauthenticated = errors.New("invalid or expired token")
)

// Defaults (DESIGN §12.2, ADR 0012).
const (
	DefaultPool          = api.DefaultRunnerPool
	DefaultLease         = 60 * time.Second
	DefaultJoinTokenTTL  = time.Hour
	MaxJoinTokenTTL      = 7 * 24 * time.Hour
	MaxWait              = 30 * time.Second
	DefaultPollInterval  = 200 * time.Millisecond
	DefaultMaxLogBytes   = 4 << 20
	MaxArtifactBytes     = 8 << 20
	credentialPrefix     = "blr_"
	joinTokenPrefix      = "blj_"
	runnerKinds          = "agent,script,integrate"
	actionKind           = "action"
	serverActor          = "server"
	maxSkipsPerLeaseLoop = 8
)

// SCMResolver returns the SCM provider for a repository provider name.
type SCMResolver func(provider string) (scm.Provider, error)

// Options tune the service; zero values take the defaults.
type Options struct {
	Lease        time.Duration
	PollInterval time.Duration
	MaxLogBytes  int64
	// Gateway issues per-task model keys (DESIGN §16); nil issues none.
	Gateway gateway.Gateway
	// Host reads the secrets server-side actions use (ADR 0038).
	Host plugin.Host
	// Knowledge resolves tasks' knowledge queries (ADR 0026); nil when the
	// server has no knowledge connectors.
	Knowledge KnowledgeSearcher
	// Lessons records the lessons agents propose (ADR 0026); nil refuses
	// them.
	Lessons LessonRecorder
	// ActionWorkers is how many `action` tasks one server runs at once;
	// zero means DefaultActionWorkers.
	ActionWorkers int
}

// DefaultActionWorkers bounds concurrent server-side actions per replica.
// Actions mostly wait on the SCM, so this is above the CPU count.
const DefaultActionWorkers = 16

// Service implements the runner protocol.
type Service struct {
	store     *store.Store
	authz     authz.Authorizer
	artifacts artifact.Store
	scm       SCMResolver
	opts      Options
	log       *slog.Logger
	now       func() time.Time
}

// New creates the service.
func New(st *store.Store, az authz.Authorizer, artifacts artifact.Store, scmFor SCMResolver, opts Options, log *slog.Logger) *Service {
	if opts.Lease == 0 {
		opts.Lease = DefaultLease
	}
	if opts.ActionWorkers <= 0 {
		opts.ActionWorkers = DefaultActionWorkers
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = DefaultPollInterval
	}
	if opts.MaxLogBytes == 0 {
		opts.MaxLogBytes = DefaultMaxLogBytes
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{store: st, authz: az, artifacts: artifacts, scm: scmFor, opts: opts, log: log, now: time.Now}
}

// Runner is an authenticated runner.
type Runner struct {
	ID   pgtype.UUID
	Name string
	Pool string
	// Labels are what the runner declared; they pick tasks, never a
	// security boundary (ADR 0042).
	Labels        []string
	Harnesses     []string
	IsolationRank int
	Isolation     string
	// PublicKey verifies the runner's task attestations.
	PublicKey crypto.PublicKey
	KeyID     string
}

// actor is how a runner appears in the audit log.
func (r Runner) actor() string { return "runner/" + audit.UUIDString(r.ID) }

// newSecret returns a random token with prefix and its sha256.
func newSecret(prefix string) (string, []byte) {
	var b [32]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	tok := prefix + base64.RawURLEncoding.EncodeToString(b[:])
	return tok, hashSecret(tok)
}

func hashSecret(tok string) []byte {
	sum := sha256.Sum256([]byte(tok))
	return sum[:]
}

func newID() pgtype.UUID {
	var u pgtype.UUID
	_, _ = rand.Read(u.Bytes[:])
	u.Bytes[6] = (u.Bytes[6] & 0x0f) | 0x40
	u.Bytes[8] = (u.Bytes[8] & 0x3f) | 0x80
	u.Valid = true
	return u
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func parseID(field, s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(s); err != nil || !u.Valid {
		return u, resource.Reject("task", resource.ReasonInvalid, field, "not a UUID: %q", s)
	}
	return u, nil
}

func (s *Service) authorizeAdmin(ctx context.Context, actor string) error {
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionRunnerAdmin, authz.Target{Kind: "Runner", Scope: "org"})
	if err != nil {
		return fmt.Errorf("authorize: %w", err)
	}
	if !d.Allowed {
		return resource.Reject("runners", resource.ReasonForbidden, "", "%s: %s", actor, d.Reason)
	}
	return nil
}

func orgID(ctx context.Context, q *db.Queries) (pgtype.UUID, error) {
	org, err := q.GetLiveOrganization(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, resource.Reject("runners", resource.ReasonReferenceNotFound, "", "apply an Organization first")
	}
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("load organization: %w", err)
	}
	return org.ID, nil
}

// CreateJoinToken makes a single-use join token (DESIGN §12.1).
func (s *Service) CreateJoinToken(ctx context.Context, actor, pool string, ttl time.Duration) (string, time.Time, error) {
	if err := s.authorizeAdmin(ctx, actor); err != nil {
		return "", time.Time{}, err
	}
	if pool == "" {
		pool = DefaultPool
	}
	if ttl == 0 {
		ttl = DefaultJoinTokenTTL
	}
	if ttl < 0 || ttl > MaxJoinTokenTTL {
		return "", time.Time{}, resource.Reject("join token", resource.ReasonInvalid, "ttl_seconds", "must be between 1s and %s", MaxJoinTokenTTL)
	}
	tok, hash := newSecret(joinTokenPrefix)
	now := s.now()
	expires := now.Add(ttl)
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		org, err := orgID(ctx, q)
		if err != nil {
			return err
		}
		if err := resource.CheckRunnerPool(ctx, q, pool); err != nil {
			return err
		}
		id := newID()
		if _, err := q.InsertJoinToken(ctx, db.InsertJoinTokenParams{ID: id, TokenHash: hash, Pool: pool,
			CreatedBy: actor, CreatedAt: ts(now), ExpiresAt: ts(expires)}); err != nil {
			return fmt.Errorf("insert join token: %w", err)
		}
		return auditEvent(ctx, q, org, actor, "runner.join_token.create", "join-token/"+audit.UUIDString(id),
			"dev.bloomery.runner.join_token_created", map[string]any{"pool": pool, "expiresAt": expires}, now)
	})
	return tok, expires, err
}

// ListRunners returns every runner, revoked ones included.
func (s *Service) ListRunners(ctx context.Context, actor string) ([]db.Runner, error) {
	if err := s.authorizeAdmin(ctx, actor); err != nil {
		return nil, err
	}
	rows, err := s.store.Queries().ListRunners(ctx)
	if err != nil {
		return nil, fmt.Errorf("list runners: %w", err)
	}
	return rows, nil
}

// RevokeRunner invalidates a runner's credential. Its leases expire and are
// handed to other runners by the sweeper.
func (s *Service) RevokeRunner(ctx context.Context, actor, id string) error {
	if err := s.authorizeAdmin(ctx, actor); err != nil {
		return err
	}
	rid, err := parseID("runner_id", id)
	if err != nil {
		return err
	}
	now := s.now()
	return s.store.InTx(ctx, func(q *db.Queries) error {
		n, err := q.RevokeRunner(ctx, db.RevokeRunnerParams{ID: rid, RevokedAt: ts(now)})
		if err != nil {
			return fmt.Errorf("revoke runner: %w", err)
		}
		if n == 0 {
			if _, err := q.GetRunner(ctx, rid); errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("runner %s: %w", id, resource.ErrNotFound)
			}
			return nil // already revoked
		}
		org, err := orgID(ctx, q)
		if err != nil {
			return err
		}
		return auditEvent(ctx, q, org, actor, "runner.revoke", "runner/"+id, "dev.bloomery.runner.revoked", map[string]any{"runnerId": id}, now)
	})
}

// Authenticate resolves a runner credential.
func (s *Service) Authenticate(ctx context.Context, credential string) (Runner, error) {
	if len(credential) < len(credentialPrefix)+16 {
		return Runner{}, ErrUnauthenticated
	}
	hash := hashSecret(credential)
	row, err := s.store.Queries().GetRunnerByCredential(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Runner{}, ErrUnauthenticated
	}
	if err != nil {
		return Runner{}, fmt.Errorf("load runner: %w", err)
	}
	if subtle.ConstantTimeCompare(row.CredentialHash, hash) != 1 {
		return Runner{}, ErrUnauthenticated
	}
	pub, err := x509.ParsePKIXPublicKey(row.PublicKey)
	if err != nil {
		return Runner{}, fmt.Errorf("runner %s public key: %w", audit.UUIDString(row.ID), err)
	}
	return Runner{ID: row.ID, Name: row.Name, Pool: row.Pool, Labels: row.Labels, Harnesses: row.Harnesses, IsolationRank: int(row.IsolationRank),
		Isolation: row.Isolation, PublicKey: pub, KeyID: row.KeyID}, nil
}
