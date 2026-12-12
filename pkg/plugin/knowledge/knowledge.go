// Package knowledge defines the Connector plugin interface: where the
// documents of a KnowledgeSource come from (ADR 0026, DESIGN §23).
//
// A connector is configured once by the operator (server.yaml
// `knowledge.connectors`), with the credentials and the limits every
// source must stay within. Each KnowledgeSource resource then gives a
// source config that picks what to read inside those limits; the connector
// checks it at admission (Validate) and on every Sync.
package knowledge

import (
	"context"
	"errors"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Info describes a connector.
type Info struct {
	Name string `json:"name"`
}

// Limits a connector must respect in a Changes.
const (
	// MaxDocumentBytes bounds one document's text; larger documents are
	// skipped by the connector.
	MaxDocumentBytes = 1 << 20
	// MaxDocuments bounds the documents of one source.
	MaxDocuments = 10_000
	// MaxIDBytes bounds a document id, version and cursor.
	MaxIDBytes = 1024
)

// Document is one document as the source has it now.
type Document struct {
	// ID is stable across versions (a path, a page id).
	ID string
	// Version changes whenever the text changes (a blob or content hash,
	// a page version). The server skips documents whose version it has.
	Version string
	// URI is where a person can read it; empty when there is none.
	URI   string
	Title string
	// Text is the content: Markdown or plain text, valid UTF-8.
	Text string
}

// Changes is the result of a Sync.
type Changes struct {
	// Documents were added or changed since the cursor; every document
	// when Complete.
	Documents []Document
	// Deleted lists ids removed since the cursor (not Complete only).
	Deleted []string
	// Complete means Documents is the whole source: documents the server
	// has and Documents does not list are gone.
	Complete bool
	// Cursor is passed to the next Sync. An unchanged cursor with no
	// documents means nothing changed.
	Cursor string
}

// Connector reads documents from one kind of system.
type Connector interface {
	Info() Info
	// Validate checks a source config (KnowledgeSource spec.config)
	// against the connector's limits, without I/O.
	Validate(source plugin.Config) error
	// Sync returns what changed in the source since cursor ("" for the
	// first sync, which must be Complete). A connector that cannot tell
	// what changed returns a Complete result.
	Sync(ctx context.Context, source plugin.Config, cursor string) (Changes, error)
}

// ErrInvalidSource wraps Validate and Sync errors about the source config:
// the resource must change, retrying does not help.
var ErrInvalidSource = errors.New("knowledge: invalid source config")

// Builtins is the registry of builtin connectors.
var Builtins = plugin.NewRegistry[Connector]("knowledge connector")
