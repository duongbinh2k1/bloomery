package runnerapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// scmTokenTTL is how long a lease's SCM token is asked to live; providers
// may give it longer (GitLab project tokens expire the next day).
const scmTokenTTL = time.Hour

// issueSCMToken gives a lease its push token and records it when the
// provider can revoke it, so it is revoked when the lease ends (ADR 0070).
// The task's earlier leases' tokens are revoked.
func (s *Service) issueSCMToken(ctx context.Context, t db.Task, repo scm.RepoRef, pushPrefix string) (scm.Token, error) {
	p, err := s.scm(repo.Provider)
	if err != nil {
		return scm.Token{}, fmt.Errorf("scm provider %s: %w", repo.Provider, err)
	}
	tok, err := p.IssueToken(ctx, repo, scm.TokenScope{PushPrefix: pushPrefix, TTL: scmTokenTTL})
	if err != nil {
		return scm.Token{}, fmt.Errorf("issue scm token: %w", err)
	}
	if err := s.recordSCMToken(ctx, p, t, repo, tok); err != nil {
		return scm.Token{}, err
	}
	s.revokeTaskSCMTokens(ctx, t)
	return tok, nil
}

// recordSCMToken tracks a token that has an ID. A token that cannot be
// recorded is revoked at once: nothing would revoke it later.
func (s *Service) recordSCMToken(ctx context.Context, p scm.Provider, t db.Task, repo scm.RepoRef, tok scm.Token) error {
	if tok.ID == "" {
		return nil
	}
	var expires pgtype.Timestamptz
	if !tok.ExpiresAt.IsZero() {
		expires = ts(tok.ExpiresAt)
	}
	err := s.store.Queries().InsertSCMToken(ctx, db.InsertSCMTokenParams{Provider: repo.Provider, TokenID: tok.ID, TaskID: t.ID,
		LeaseID: t.LeaseID, RepoUrl: repo.URL, Now: ts(s.now()), ExpiresAt: expires})
	if err == nil {
		return nil
	}
	if rerr := p.RevokeToken(ctx, repo, tok.ID); rerr != nil {
		s.log.ErrorContext(ctx, "revoke untracked scm token", "task_id", audit.UUIDString(t.ID),
			"run_id", audit.UUIDString(t.RunID), "token_id", tok.ID, "error", rerr)
	}
	return fmt.Errorf("record scm token: %w", err)
}

// revokeTaskSCMTokens revokes now the tokens of a task's ended leases,
// after CompleteTask or when the task is leased again, logging a failure:
// the upkeep loop tries again (ADR 0070).
func (s *Service) revokeTaskSCMTokens(ctx context.Context, t db.Task) {
	if _, err := s.revokeSCMTokens(ctx, t.ID); err != nil {
		s.log.WarnContext(ctx, "revoke scm tokens", "task_id", audit.UUIDString(t.ID), "run_id", audit.UUIDString(t.RunID),
			"error", err)
	}
}

// RevokeEndedLeaseSCMTokens revokes the unexpired SCM tokens whose task no
// longer holds their lease: it was requeued, cancelled, failed as lost,
// completed or leased again (ADR 0070). It returns how many it revoked; a
// failed revoke is left to the next step and does not stop the others.
func (s *Service) RevokeEndedLeaseSCMTokens(ctx context.Context) (int, error) {
	return s.revokeSCMTokens(ctx, pgtype.UUID{})
}

// revokeSCMTokens revokes the tokens of ended leases, of one task when
// task is valid.
func (s *Service) revokeSCMTokens(ctx context.Context, task pgtype.UUID) (int, error) {
	if s.scm == nil {
		return 0, nil
	}
	due, err := s.store.Queries().ListEndedLeaseSCMTokens(ctx, db.ListEndedLeaseSCMTokensParams{Now: ts(s.now()), TaskID: task,
		MaxTokens: revokeBatch})
	if err != nil {
		return 0, fmt.Errorf("list scm tokens of ended leases: %w", err)
	}
	revoked := 0
	var errs []error
	for _, k := range due {
		tid, rid := audit.UUIDString(k.TaskID), audit.UUIDString(k.RunID)
		err := s.revokeSCMToken(ctx, k)
		switch {
		case err == nil:
			revoked++
			s.log.InfoContext(ctx, "revoked scm token of an ended lease", "task_id", tid, "run_id", rid,
				"provider", k.Provider, "token_id", k.TokenID)
		case errors.Is(err, scm.ErrTokenNotHeld):
			// Another replica issued it and revokes it in its own step.
			s.log.DebugContext(ctx, "scm token held by another replica", "task_id", tid, "run_id", rid,
				"provider", k.Provider, "token_id", k.TokenID)
		default:
			errs = append(errs, fmt.Errorf("task %s: scm token %s/%s: %w", tid, k.Provider, k.TokenID, err))
		}
	}
	return revoked, errors.Join(errs...)
}

// revokeSCMToken revokes one token at its provider and records it. A token
// that was not revoked is marked tried, so the next step tries other
// tokens first.
func (s *Service) revokeSCMToken(ctx context.Context, k db.ListEndedLeaseSCMTokensRow) error {
	q := s.store.Queries()
	p, err := s.scm(k.Provider)
	if err != nil {
		err = fmt.Errorf("scm provider: %w", err)
	} else {
		err = p.RevokeToken(ctx, scm.RepoRef{Provider: k.Provider, URL: k.RepoUrl}, k.TokenID)
	}
	if err != nil {
		if merr := q.MarkSCMTokenAttempted(ctx, db.MarkSCMTokenAttemptedParams{Provider: k.Provider, TokenID: k.TokenID,
			Now: ts(s.now())}); merr != nil {
			return errors.Join(err, fmt.Errorf("record scm token attempt: %w", merr))
		}
		return err
	}
	if err := q.MarkSCMTokenRevoked(ctx, db.MarkSCMTokenRevokedParams{Provider: k.Provider, TokenID: k.TokenID,
		Now: ts(s.now())}); err != nil {
		return fmt.Errorf("record revoked scm token: %w", err)
	}
	return nil
}
