package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	pk "github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Sync tuning.
const (
	DefaultSyncPoll  = 5 * time.Second
	syncLease        = 10 * time.Minute
	syncBackoffBase  = 30 * time.Second
	syncErrorMaxSize = 500
)

// Audit action and event of a sync that changed documents.
const (
	AuditActionSync = "knowledge.sync"
	EventSynced     = "dev.bloomery.knowledge.synced"
)

// Run syncs due sources until ctx ends. Every server runs it; sources are
// claimed with SKIP LOCKED and leased while their connector reads them.
func (s *Service) Run(ctx context.Context, poll time.Duration) {
	if poll <= 0 {
		poll = DefaultSyncPoll
	}
	for ctx.Err() == nil {
		found, err := s.Step(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("knowledge sync", "err", err)
		}
		if found && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(poll):
		}
	}
}

// Step drops the documents of deleted sources, then syncs one due source;
// it reports whether it found one. A failed sync is retried with backoff.
func (s *Service) Step(ctx context.Context) (bool, error) {
	now := s.now().UTC()
	q := s.store.Queries()
	if err := q.EnsureKnowledgeSyncs(ctx, ts(now)); err != nil {
		return false, fmt.Errorf("ensure knowledge syncs: %w", err)
	}
	if err := s.purgeDeleted(ctx); err != nil {
		return false, err
	}
	c, lease, ok, err := s.claim(ctx, now)
	if err != nil || !ok {
		return false, err
	}
	return true, s.sync(ctx, c, lease)
}

// purgeDeleted removes the documents of deleted sources.
func (s *Service) purgeDeleted(ctx context.Context) error {
	ids, err := s.store.Queries().ListDeletedKnowledgeSources(ctx)
	if err != nil {
		return fmt.Errorf("list deleted knowledge sources: %w", err)
	}
	for _, id := range ids {
		err := s.store.InTx(ctx, func(q *db.Queries) error {
			if err := q.DeleteAllKnowledgeDocuments(ctx, id); err != nil {
				return fmt.Errorf("delete knowledge documents: %w", err)
			}
			return q.DeleteKnowledgeSync(ctx, id)
		})
		if err != nil {
			return fmt.Errorf("purge knowledge source %s: %w", audit.UUIDString(id), err)
		}
	}
	return nil
}

// claim leases one due source.
func (s *Service) claim(ctx context.Context, now time.Time) (db.ClaimKnowledgeSyncRow, pgtype.Timestamptz, bool, error) {
	var (
		c     db.ClaimKnowledgeSyncRow
		found bool
	)
	lease := ts(now.Add(syncLease))
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		var err error
		c, err = q.ClaimKnowledgeSync(ctx, ts(now))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim knowledge sync: %w", err)
		}
		found = true
		return q.LeaseKnowledgeSync(ctx, db.LeaseKnowledgeSyncParams{SourceID: c.SourceID, LeaseUntil: lease, Now: ts(now)})
	})
	return c, lease, found, err
}

// sync reads the source through its connector and writes what changed.
func (s *Service) sync(ctx context.Context, c db.ClaimKnowledgeSyncRow, lease pgtype.Timestamptz) error {
	ref := api.KindKnowledgeSource + " " + c.Scope + "/" + c.Name
	spec, err := api.DecodeSpec[api.KnowledgeSourceSpec](api.Object{Kind: api.KindKnowledgeSource, Spec: c.Spec})
	if err != nil {
		return s.fail(ctx, c, lease, ref, fmt.Errorf("%w: %w", pk.ErrInvalidSource, err), time.Hour)
	}
	every, err := resource.KnowledgeSyncEvery(spec)
	if err != nil {
		every = resource.DefaultKnowledgeSync
	}
	cursor := c.Cursor
	if c.Generation != c.ResourceGeneration {
		cursor = "" // a changed spec reads everything again
	}
	ch, err := s.changes(ctx, c.Scope, spec, cursor)
	if err == nil {
		err = check(ch, cursor)
	}
	if err != nil {
		return s.fail(ctx, c, lease, ref, err, every)
	}
	now := s.now().UTC()
	return s.store.InTx(ctx, func(q *db.Queries) error {
		n, err := apply(ctx, q, c.SourceID, ch, now)
		if err != nil {
			return err
		}
		rows, err := q.FinishKnowledgeSync(ctx, db.FinishKnowledgeSyncParams{SourceID: c.SourceID, Generation: c.ResourceGeneration,
			Cursor: ch.Cursor, NextSyncAt: ts(now.Add(every)), Now: ts(now), LeaseUntil: lease})
		if err != nil {
			return fmt.Errorf("finish knowledge sync: %w", err)
		}
		if rows == 0 {
			return fmt.Errorf("%s: %w", ref, errLostLease)
		}
		if n.zero() {
			return nil
		}
		return record(ctx, q, "server", AuditActionSync, EventSynced, ref, map[string]any{"scope": c.Scope, "name": c.Name,
			"added": n.added, "updated": n.updated, "deleted": n.deleted}, now)
	})
}

// changes reads a source: the builtin lessons connector serves the
// server's approved lessons of the source's scope; any other connector is
// a configured plugin.
func (s *Service) changes(ctx context.Context, scope string, spec api.KnowledgeSourceSpec, cursor string) (pk.Changes, error) {
	if spec.Connector == LessonsConnector {
		return s.lessonChanges(ctx, scope)
	}
	conn, err := s.connectors.get(spec.Connector)
	if err != nil {
		return pk.Changes{}, fmt.Errorf("%w: %w", pk.ErrInvalidSource, err)
	}
	return conn.Sync(ctx, plugin.Config(spec.Config), cursor)
}

// check rejects a result that breaks the connector contract.
func check(ch pk.Changes, cursor string) error {
	if cursor == "" && !ch.Complete {
		return errors.New("connector returned a partial result for a first sync")
	}
	if len(ch.Documents) > pk.MaxDocuments || len(ch.Cursor) > pk.MaxIDBytes {
		return errors.New("connector result exceeds the document or cursor limits")
	}
	for _, d := range ch.Documents {
		if d.ID == "" || len(d.ID) > pk.MaxIDBytes || d.Version == "" || len(d.Version) > pk.MaxIDBytes ||
			len(d.Text) > pk.MaxDocumentBytes || !utf8.ValidString(d.Text) || !utf8.ValidString(d.Title) {
			return fmt.Errorf("connector returned an invalid document %.80q", d.ID)
		}
	}
	return nil
}

// counts says what a sync changed.
type counts struct{ added, updated, deleted int64 }

func (n counts) zero() bool { return n.added == 0 && n.updated == 0 && n.deleted == 0 }

// apply writes ch: documents whose version changed get new chunks; with a
// complete result, documents it does not list are deleted.
func apply(ctx context.Context, q *db.Queries, source pgtype.UUID, ch pk.Changes, now time.Time) (counts, error) {
	var n counts
	have, err := q.ListKnowledgeDocumentVersions(ctx, source)
	if err != nil {
		return n, fmt.Errorf("list knowledge documents: %w", err)
	}
	versions := make(map[string]string, len(have))
	for _, h := range have {
		versions[h.DocID] = h.Version
	}
	keep := make([]string, 0, len(ch.Documents))
	for _, d := range ch.Documents {
		keep = append(keep, d.ID)
		old, exists := versions[d.ID]
		if exists && old == d.Version {
			continue
		}
		if err := writeDocument(ctx, q, source, d, now); err != nil {
			return n, err
		}
		if exists {
			n.updated++
		} else {
			n.added++
		}
	}
	if ch.Complete {
		n.deleted, err = q.DeleteKnowledgeDocumentsExcept(ctx, db.DeleteKnowledgeDocumentsExceptParams{SourceID: source, Keep: keep})
	} else if len(ch.Deleted) > 0 {
		n.deleted, err = q.DeleteKnowledgeDocuments(ctx, db.DeleteKnowledgeDocumentsParams{SourceID: source, DocIds: ch.Deleted})
	}
	if err != nil {
		return n, fmt.Errorf("delete knowledge documents: %w", err)
	}
	return n, nil
}

func writeDocument(ctx context.Context, q *db.Queries, source pgtype.UUID, d pk.Document, now time.Time) error {
	sum := sha256.Sum256([]byte(d.Text))
	title := d.Title
	if title == "" {
		title = d.ID
	}
	if err := q.UpsertKnowledgeDocument(ctx, db.UpsertKnowledgeDocumentParams{SourceID: source, DocID: d.ID, Version: d.Version,
		Digest: "sha256:" + hex.EncodeToString(sum[:]), Uri: d.URI, Title: title, Now: ts(now)}); err != nil {
		return fmt.Errorf("write knowledge document: %w", err)
	}
	if err := q.DeleteKnowledgeChunks(ctx, db.DeleteKnowledgeChunksParams{SourceID: source, DocID: d.ID}); err != nil {
		return fmt.Errorf("delete knowledge chunks: %w", err)
	}
	chunks := split(title, d.Text)
	if len(chunks) == 0 {
		return nil
	}
	p := db.InsertKnowledgeChunksParams{SourceID: source, DocID: d.ID}
	for i, c := range chunks {
		p.Seqs = append(p.Seqs, int32(i)) //nolint:gosec // a document has few chunks
		p.Headings = append(p.Headings, c.heading)
		p.Bodies = append(p.Bodies, c.body)
	}
	if err := q.InsertKnowledgeChunks(ctx, p); err != nil {
		return fmt.Errorf("write knowledge chunks: %w", err)
	}
	return nil
}

// fail records a failed sync. An invalid source waits a full interval; other
// errors back off from 30s up to the interval.
func (s *Service) fail(ctx context.Context, c db.ClaimKnowledgeSyncRow, lease pgtype.Timestamptz, ref string, cause error, every time.Duration) error {
	attempts := int(c.Attempts) + 1
	wait := min(syncBackoffBase<<min(attempts-1, 16), every)
	if errors.Is(cause, pk.ErrInvalidSource) {
		wait = every
	}
	msg := cause.Error()
	if len(msg) > syncErrorMaxSize {
		msg = strings.ToValidUTF8(msg[:syncErrorMaxSize], "")
	}
	s.log.Warn("knowledge source not synced", "source", ref, "attempt", attempts, "retry_in", wait, "err", cause)
	now := s.now().UTC()
	if err := s.store.Queries().FailKnowledgeSync(ctx, db.FailKnowledgeSyncParams{SourceID: c.SourceID, LastError: msg, Generation: c.ResourceGeneration,
		NextSyncAt: ts(now.Add(wait)), Now: ts(now), LeaseUntil: lease}); err != nil {
		return fmt.Errorf("record knowledge sync failure: %w", err)
	}
	return nil
}
