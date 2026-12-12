package runnerapi

import (
	"path"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// checkChanges rejects a change list a runner could not have produced
// (ADR 0046): more paths than the cap, unsorted or repeated paths, paths
// that leave the repository, or counts that do not add up.
func checkChanges(c *evidence.Changes) error {
	if c == nil {
		return nil
	}
	bad := func(format string, args ...any) error {
		return resource.Reject("task", resource.ReasonInvalid, "result.changes", format, args...)
	}
	switch {
	case len(c.Files) > evidence.MaxChangedFiles:
		return bad("at most %d files, got %d", evidence.MaxChangedFiles, len(c.Files))
	case c.Truncated != (c.FileCount > len(c.Files)):
		return bad("truncated must be set exactly when fileCount exceeds the files listed")
	case !c.Truncated && c.FileCount != len(c.Files):
		return bad("fileCount %d does not match %d files", c.FileCount, len(c.Files))
	case c.Added < 0 || c.Deleted < 0:
		return bad("line counts must not be negative")
	}
	for i, f := range c.Files {
		if f == "" || path.IsAbs(f) || path.Clean(f) != f || f == ".." || strings.HasPrefix(f, "../") {
			return bad("%q is not a path inside the repository", f)
		}
		if i > 0 && c.Files[i-1] >= f {
			return bad("files must be sorted without repeats")
		}
	}
	return nil
}

// sameChanges compares the attested change list with the result's.
func sameChanges(a, b *evidence.Changes) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return slices.Equal(a.Files, b.Files) && a.FileCount == b.FileCount && a.Added == b.Added &&
		a.Deleted == b.Deleted && a.Truncated == b.Truncated
}
