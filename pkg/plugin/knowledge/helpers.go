package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"sort"
	"strings"
)

// Title is a document's first Markdown heading of level one, or its file
// name without the extension.
func Title(name, text string) string {
	for line := range strings.Lines(text) {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t)
		}
	}
	base := path.Base(name)
	return strings.TrimSuffix(base, path.Ext(base))
}

// ListingCursor digests the ids and versions of docs, for connectors that
// re-read the whole source and use the digest to tell whether anything
// changed.
func ListingCursor(docs []Document) string {
	lines := make([]string, len(docs))
	for i, d := range docs {
		lines[i] = d.ID + "\x00" + d.Version
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}
