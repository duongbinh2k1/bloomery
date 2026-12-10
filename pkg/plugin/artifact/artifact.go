// Package artifact defines the artifact Store plugin interface (DESIGN §17.3, §23).
package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Info describes a store.
type Info struct {
	Name string `json:"name"`
}

// Object is a stored artifact.
type Object struct {
	Key    string
	URI    string
	Size   int64
	SHA256 [32]byte
}

// Store keeps artifact bytes. Keys are slash-separated relative paths.
type Store interface {
	Info() Info
	// Put stores r under key, replacing any previous object, and returns
	// its size and sha256.
	Put(ctx context.Context, key string, r io.Reader) (Object, error)
	// Get opens an object; the caller closes it. Missing keys return
	// ErrNotFound.
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// ErrNotFound is returned for missing keys.
var ErrNotFound = errors.New("artifact: not found")

// ValidateKey rejects keys that are empty, absolute, unclean or escape the
// store (`..`). Stores must call it before touching anything.
func ValidateKey(key string) error {
	switch {
	case key == "", strings.HasPrefix(key, "/"), strings.Contains(key, "\\"),
		strings.ContainsRune(key, 0), path.Clean(key) != key, key == ".",
		key == "..", strings.HasPrefix(key, "../"):
		return fmt.Errorf("artifact: invalid key %q", key)
	}
	return nil
}

// Builtins is the registry of builtin stores.
var Builtins = plugin.NewRegistry[Store]("artifact")
