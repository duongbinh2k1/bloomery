// Package files is the builtin `files` knowledge connector: documents in
// directories the operator names, such as a Kubernetes volume or a synced
// share (ADR 0026).
//
// Server config: {roots: {handbook: /srv/knowledge/handbook}}. Source
// config: {root: handbook, paths: ["**/*.md"]}. A source may read only
// below a named root; symbolic links may not leave it.
package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/duongbinh2k1/bloomery/pkg/glob"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
)

// Name is the connector's registered name.
const Name = "files"

// DefaultPaths are read when a source names none.
var DefaultPaths = []string{"**/*.md"}

// Config is the server-side configuration.
type Config struct {
	// Roots maps names sources use to absolute directories.
	Roots map[string]string `json:"roots"`
}

// Source is a KnowledgeSource's spec.config.
type Source struct {
	Root  string   `json:"root"`
	Paths []string `json:"paths,omitempty"`
}

func init() {
	knowledge.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (knowledge.Connector, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c)
	})
}

// Connector reads files below its roots.
type Connector struct{ roots map[string]string }

// New checks that every root is an absolute directory name.
func New(c Config) (*Connector, error) {
	if len(c.Roots) == 0 {
		return nil, errors.New("files: roots is required")
	}
	for name, dir := range c.Roots {
		if name == "" || !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("files: root %q must be an absolute directory", name)
		}
	}
	return &Connector{roots: c.Roots}, nil
}

// Info names the connector.
func (c *Connector) Info() knowledge.Info { return knowledge.Info{Name: Name} }

// Validate checks that the source names a configured root and valid globs.
func (c *Connector) Validate(source plugin.Config) error {
	_, _, err := c.source(source)
	return err
}

func (c *Connector) source(cfg plugin.Config) (Source, string, error) {
	var s Source
	if err := cfg.Decode(&s); err != nil {
		return s, "", fmt.Errorf("%w: %w", knowledge.ErrInvalidSource, err)
	}
	dir, ok := c.roots[s.Root]
	if !ok {
		names := make([]string, 0, len(c.roots))
		for n := range c.roots {
			names = append(names, n)
		}
		sort.Strings(names)
		return s, "", fmt.Errorf("%w: root %q is not configured on the server (have %v)", knowledge.ErrInvalidSource, s.Root, names)
	}
	if len(s.Paths) == 0 {
		s.Paths = DefaultPaths
	}
	for _, p := range s.Paths {
		if !glob.Valid(p) {
			return s, "", fmt.Errorf("%w: invalid path pattern %q", knowledge.ErrInvalidSource, p)
		}
	}
	return s, dir, nil
}

// Sync reads every matching file; it reports no change when the listing
// digest equals cursor.
func (c *Connector) Sync(ctx context.Context, cfg plugin.Config, cursor string) (knowledge.Changes, error) {
	s, dir, err := c.source(cfg)
	if err != nil {
		return knowledge.Changes{}, err
	}
	root, err := os.OpenRoot(dir) // confines reads, symbolic links included
	if err != nil {
		return knowledge.Changes{}, fmt.Errorf("files: open root %s: %w", s.Root, err)
	}
	defer func() { _ = root.Close() }()
	var docs []knowledge.Document
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.Type().IsRegular() || !slices.ContainsFunc(s.Paths, func(g string) bool { return glob.Match(g, p) }) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > knowledge.MaxDocumentBytes {
			return nil
		}
		data, err := root.ReadFile(p)
		if err != nil {
			return err
		}
		if !utf8.Valid(data) {
			return nil
		}
		if len(docs) == knowledge.MaxDocuments {
			return fmt.Errorf("files: root %s has more than %d matching documents", s.Root, knowledge.MaxDocuments)
		}
		sum := sha256.Sum256(data)
		text := string(data)
		docs = append(docs, knowledge.Document{ID: p, Version: hex.EncodeToString(sum[:]), Title: knowledge.Title(p, text), Text: text})
		return nil
	})
	if err != nil {
		return knowledge.Changes{}, fmt.Errorf("files: read root %s: %w", s.Root, err)
	}
	next := knowledge.ListingCursor(docs)
	if next == cursor {
		return knowledge.Changes{Cursor: cursor}, nil
	}
	return knowledge.Changes{Documents: docs, Complete: true, Cursor: next}, nil
}
