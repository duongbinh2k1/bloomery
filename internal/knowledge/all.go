package knowledge

import (
	"context"
	"fmt"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	pk "github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// AllQuery reads every document of some sources (ADR 0052).
type AllQuery struct {
	Project string
	// Sources are read in this order; required.
	Sources []string
	// TaskPolicy narrows the project's policy as in Query.
	TaskPolicy map[string]any
	// MaxBytes bounds the text returned (api.MaxKnowledgeAllBytes when 0).
	MaxBytes int
}

// AllResult is the documents an AllQuery returned, as passages (each
// document's chunks in order), and how many were left out.
type AllResult struct {
	Passages []Passage
	// Omitted counts the documents that did not fit in MaxBytes.
	Omitted int
}

// All returns every document of q.Sources the project may read: source by
// source in the order given, newest document first, whole documents only.
// A document that no longer fits in MaxBytes is left out and counted, and
// later smaller ones may still fit. Asking for a source the project may
// not read is an error, as in Search.
func (s *Service) All(ctx context.Context, actor string, q AllQuery) (AllResult, error) {
	ref := "project/" + q.Project
	if len(q.Sources) == 0 {
		return AllResult{}, resource.Reject(ref, resource.ReasonInvalid, "sources", "an all query names its sources")
	}
	budget := q.MaxBytes
	if budget <= 0 {
		budget = api.MaxKnowledgeAllBytes
	}
	sources, err := s.readable(ctx, actor, q.Project, q.TaskPolicy, false)
	if err != nil {
		return AllResult{}, err
	}
	out := AllResult{Passages: []Passage{}}
	for _, name := range q.Sources {
		matched := false
		for _, r := range sources {
			if r.src.Name != name || r.reason != "" {
				continue
			}
			matched = true
			ps, omitted, err := s.allOf(ctx, r.src, &budget)
			if err != nil {
				return AllResult{}, err
			}
			out.Passages = append(out.Passages, ps...)
			out.Omitted += omitted
		}
		if !matched {
			return AllResult{}, resource.Reject(ref, resource.ReasonInvalid, "sources", "project %s may not read knowledge source %q (see `bloomery knowledge list --project %s`)", q.Project, name, q.Project)
		}
	}
	return out, nil
}

// allOf reads the documents of one source that fit in budget, which it
// lowers.
func (s *Service) allOf(ctx context.Context, src resource.KnowledgeSource, budget *int) ([]Passage, int, error) {
	docs, err := s.store.Queries().ListKnowledgeDocumentSizes(ctx, db.ListKnowledgeDocumentSizesParams{SourceID: src.ID, MaxDocs: pk.MaxDocuments})
	if err != nil {
		return nil, 0, fmt.Errorf("list documents of knowledge source %s: %w", src.Name, err)
	}
	var keep []string
	omitted := 0
	for _, d := range docs {
		if int(d.Bytes) > *budget {
			omitted++
			continue
		}
		*budget -= int(d.Bytes)
		keep = append(keep, d.DocID)
	}
	if len(keep) == 0 {
		return nil, omitted, nil
	}
	rows, err := s.store.Queries().ListKnowledgeChunksOfDocuments(ctx, db.ListKnowledgeChunksOfDocumentsParams{SourceID: src.ID, DocIds: keep})
	if err != nil {
		return nil, 0, fmt.Errorf("read documents of knowledge source %s: %w", src.Name, err)
	}
	out := make([]Passage, len(rows))
	for i, r := range rows {
		out[i] = Passage{Source: src.Name, Scope: src.Scope, DocID: r.DocID, Title: r.Title, URI: r.Uri, Version: r.Version,
			Digest: r.Digest, Heading: r.Heading, Text: r.Body}
	}
	return out, omitted, nil
}
