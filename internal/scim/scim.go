// Package scim serves SCIM 2.0 provisioning of users and groups (RFC 7643,
// RFC 7644; ADR 0048). The identity provider creates, deactivates and
// deletes users and manages group memberships; memberships become
// `group:<name>` role grants, and deactivating a user revokes everything
// they hold.
package scim

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

const (
	// Actor is the audit actor of every SCIM change.
	Actor = "scim"
	// GroupSource marks memberships written by SCIM; they do not expire.
	GroupSource = "scim"
	// DefaultTokenEnv names the bearer token when auth.scim sets none.
	DefaultTokenEnv = "BLOOMERY_SCIM_TOKEN"
	// MaxPageSize bounds a list response.
	MaxPageSize = 200
	// MaxMembers bounds the members one request may name.
	MaxMembers = 10000
	maxText    = 256
)

// Events.
const (
	EventUserCreated     = "dev.bloomery.scim.user.created"
	EventUserUpdated     = "dev.bloomery.scim.user.updated"
	EventUserDeactivated = "dev.bloomery.scim.user.deactivated"
	EventUserDeleted     = "dev.bloomery.scim.user.deleted"
	EventGroupCreated    = "dev.bloomery.scim.group.created"
	EventGroupUpdated    = "dev.bloomery.scim.group.updated"
	EventGroupDeleted    = "dev.bloomery.scim.group.deleted"
)

// Config is auth.scim in the server config.
type Config struct {
	// TokenEnv names the bearer token the identity provider sends
	// (default BLOOMERY_SCIM_TOKEN), read through the secret store.
	TokenEnv string `yaml:"tokenEnv" json:"tokenEnv"`
}

// Error is a SCIM error: an HTTP status and a scimType (RFC 7644 §3.12).
type Error struct {
	Status   int
	SCIMType string
	Detail   string
}

func (e *Error) Error() string { return e.Detail }

func errorf(status int, scimType, format string, a ...any) *Error {
	return &Error{Status: status, SCIMType: scimType, Detail: fmt.Sprintf(format, a...)}
}

func notFound(kind, id string) *Error {
	return errorf(404, "", "%s %s not found", kind, id)
}

// Service keeps SCIM users and groups.
type Service struct {
	store *store.Store
	now   func() time.Time
}

// New returns a service on st.
func New(st *store.Store) *Service { return &Service{store: st, now: time.Now} }

// User is a provisioned user.
type User struct {
	ID          string
	UserName    string
	ExternalID  string
	DisplayName string
	Active      bool
	Created     time.Time
	Modified    time.Time
}

// UserInput is what a request sets on a user.
type UserInput struct {
	UserName    string
	ExternalID  string
	DisplayName string
	Active      bool
}

// Member is a group member.
type Member struct {
	ID       string
	UserName string
}

// Group is a provisioned group.
type Group struct {
	ID          string
	DisplayName string
	ExternalID  string
	Members     []Member
	Created     time.Time
	Modified    time.Time
}

// GroupInput is what a request sets on a group.
type GroupInput struct {
	DisplayName string
	ExternalID  string
	Members     []string // SCIM user ids
}

// tx runs fn in a transaction holding the SCIM lock.
func (s *Service) tx(ctx context.Context, fn func(q *db.Queries, now time.Time) error) error {
	now := s.now()
	return s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockSCIM(ctx); err != nil {
			return fmt.Errorf("lock scim: %w", err)
		}
		return fn(q, now)
	})
}

func (in *UserInput) normalize() *Error {
	in.UserName = strings.ToLower(strings.TrimSpace(in.UserName))
	if !authn.ValidUserID(in.UserName) {
		return errorf(400, "invalidValue", "userName %q is not a valid Bloomery user id: lowercase letters, digits and . _ @ -, at most 63", in.UserName)
	}
	if len(in.ExternalID) > maxText || len(in.DisplayName) > maxText {
		return errorf(400, "invalidValue", "externalId and displayName are at most %d bytes", maxText)
	}
	return nil
}

func (in *GroupInput) normalize() *Error {
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if in.DisplayName == "" || len(in.DisplayName) > maxText || strings.ContainsFunc(in.DisplayName, isControl) {
		return errorf(400, "invalidValue", "displayName must be 1 to %d printable bytes", maxText)
	}
	if len(in.ExternalID) > maxText {
		return errorf(400, "invalidValue", "externalId is at most %d bytes", maxText)
	}
	if len(in.Members) > MaxMembers {
		return errorf(400, "invalidValue", "at most %d members per request", MaxMembers)
	}
	return nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

func parseID(s string) (pgtype.UUID, bool) {
	var id pgtype.UUID
	return id, id.Scan(s) == nil
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
