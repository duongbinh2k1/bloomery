package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

type memStore struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (m *memStore) Info() artifact.Info { return artifact.Info{Name: "mem"} }
func (m *memStore) Put(_ context.Context, key string, r io.Reader) (artifact.Object, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return artifact.Object{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		m.objs = map[string][]byte{}
	}
	m.objs[key] = data
	return artifact.Object{Key: key, Size: int64(len(data)), SHA256: sha256.Sum256(data)}, nil
}
func (m *memStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.objs[key]
	if !ok {
		return nil, artifact.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}
func (m *memStore) Delete(_ context.Context, key string) error { return nil }

func bundle(t *testing.T, name string) skill.Bundle {
	t.Helper()
	b, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte("---\nname: " + name + "\ndescription: d\n---\nbody\n")}})
	require.NoError(t, err)
	return b
}

func skillObj(t *testing.T, name string, spec api.SkillSpec) api.Object {
	t.Helper()
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	return api.Object{APIVersion: api.APIVersion, Kind: api.KindSkill, Metadata: api.Metadata{Name: name, Scope: "org"}, Spec: raw}
}

func TestPutGetRoundTrip(t *testing.T) {
	st := NewStore(&memStore{})
	b := bundle(t, "api-standard")
	got, err := st.Put(t.Context(), b.Tar)
	require.NoError(t, err)
	require.Equal(t, b.Digest, got.Digest)
	back, err := st.Get(t.Context(), b.Digest)
	require.NoError(t, err)
	require.Equal(t, b.Files, back.Files)
}

func TestPutRejectsNonCanonicalAndInvalid(t *testing.T) {
	st := NewStore(&memStore{})
	_, err := st.Put(t.Context(), []byte("not a tar"))
	require.Error(t, err)
	b := bundle(t, "x")
	padded := append(append([]byte{}, b.Tar...), make([]byte, 1024)...)
	_, err = st.Put(t.Context(), padded)
	require.ErrorContains(t, err, "canonical")
}

func TestGetUnknownAndInvalidDigest(t *testing.T) {
	st := NewStore(&memStore{})
	_, err := st.Get(t.Context(), "sha256:"+strings.Repeat("a", 64))
	require.ErrorIs(t, err, ErrNotFound)
	_, err = st.Get(t.Context(), "sha256:../../etc")
	require.ErrorContains(t, err, "invalid digest")
}

func TestAdmit(t *testing.T) {
	st := NewStore(&memStore{})
	b := bundle(t, "api-standard")
	_, err := st.Put(t.Context(), b.Tar)
	require.NoError(t, err)

	require.NoError(t, st.Admit(t.Context(), skillObj(t, "api-standard", api.SkillSpec{Digest: b.Digest})))
	require.ErrorContains(t, st.Admit(t.Context(), skillObj(t, "api-standard", api.SkillSpec{Ref: "oci://r/s"})), "spec.digest is required")
	require.ErrorContains(t, st.Admit(t.Context(), skillObj(t, "other", api.SkillSpec{Digest: b.Digest})), `names "api-standard"`)
	require.ErrorIs(t, st.Admit(t.Context(), skillObj(t, "api-standard", api.SkillSpec{Digest: "sha256:" + strings.Repeat("b", 64)})), ErrNotFound)
	// Other kinds pass through.
	require.NoError(t, st.Admit(t.Context(), api.Object{Kind: api.KindPolicy}))
}
