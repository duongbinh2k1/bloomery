// Package artifact is the conformance suite for artifact.Store (DESIGN §23.4).
package artifact

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
)

// Run checks s against the store contract.
func Run(t *testing.T, s artifact.Store) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, s.Info().Name)

	data := []byte("# Design\n")
	obj, err := s.Put(ctx, "runs/r1/docs/design.md", bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, int64(len(data)), obj.Size)
	require.Equal(t, sha256.Sum256(data), obj.SHA256)
	require.NotEmpty(t, obj.URI)
	require.Equal(t, data, get(t, s, "runs/r1/docs/design.md"))

	obj, err = s.Put(ctx, "runs/r1/docs/design.md", strings.NewReader("v2"))
	require.NoError(t, err, "Put replaces")
	require.Equal(t, int64(2), obj.Size)
	require.Equal(t, []byte("v2"), get(t, s, "runs/r1/docs/design.md"))

	big := bytes.Repeat([]byte("0123456789"), 300_000)
	obj, err = s.Put(ctx, "big.bin", bytes.NewReader(big))
	require.NoError(t, err)
	require.Equal(t, sha256.Sum256(big), obj.SHA256)

	_, err = s.Get(ctx, "nope")
	require.ErrorIs(t, err, artifact.ErrNotFound)
	require.NoError(t, s.Delete(ctx, "big.bin"))
	_, err = s.Get(ctx, "big.bin")
	require.ErrorIs(t, err, artifact.ErrNotFound)
	require.NoError(t, s.Delete(ctx, "big.bin"), "deleting a missing key is not an error")

	for _, bad := range []string{"", "/abs", "../up", "a/../../b", "a//b", "a/./b", ".", "a\\b"} {
		_, err := s.Put(ctx, bad, strings.NewReader("x"))
		require.Error(t, err, "Put(%q)", bad)
		_, err = s.Get(ctx, bad)
		require.Error(t, err, "Get(%q)", bad)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			_, err := s.Put(ctx, fmt.Sprintf("par/%d", i), strings.NewReader(fmt.Sprint(i)))
			require.NoError(t, err)
		})
	}
	wg.Wait()
	for i := range 8 {
		require.Equal(t, fmt.Sprint(i), string(get(t, s, fmt.Sprintf("par/%d", i))))
	}
}

func get(t *testing.T, s artifact.Store, key string) []byte {
	t.Helper()
	r, err := s.Get(t.Context(), key)
	require.NoError(t, err)
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	return b
}
