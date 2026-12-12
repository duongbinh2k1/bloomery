package checkrules

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/bundlestore"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	artifactfs "github.com/duongbinh2k1/bloomery/plugins/artifact-fs"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	arts, err := artifactfs.New(artifactfs.Config{Dir: t.TempDir()})
	require.NoError(t, err)
	return NewStore(arts)
}

func rules(t *testing.T, body string) bundle.Bundle {
	t.Helper()
	b, err := bundle.New([]bundle.File{{Path: "golangci.yml", Data: []byte(body)}})
	require.NoError(t, err)
	return b
}

func packObj(t *testing.T, spec api.PackSpec) api.Object {
	t.Helper()
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	return api.Object{APIVersion: api.APIVersion, Kind: api.KindPack, Metadata: api.Metadata{Name: "go-service", Scope: "org"}, Spec: raw}
}

func TestPutGet(t *testing.T) {
	st := newStore(t)
	b := rules(t, "linters: {enable: [dupl]}\n")
	got, err := st.Put(t.Context(), b.Tar)
	require.NoError(t, err)
	require.Equal(t, b.Digest, got.Digest)
	data, err := st.Get(t.Context(), b.Digest)
	require.NoError(t, err)
	require.Equal(t, b.Tar, data)

	_, err = st.Get(t.Context(), rules(t, "other\n").Digest)
	require.ErrorIs(t, err, ErrNotFound)

	t.Run("not canonical", func(t *testing.T) {
		_, err := st.Put(t.Context(), append(append([]byte{}, b.Tar...), make([]byte, 512)...))
		require.ErrorContains(t, err, "canonical")
	})
	t.Run("secrets", func(t *testing.T) {
		_, err := st.Put(t.Context(), rules(t, "token: ghp_"+"0123456789abcdefghijklmnopqrstuvwxyzAB\n").Tar)
		var se *bundlestore.SecretsError
		require.ErrorAs(t, err, &se)
		require.Equal(t, "golangci.yml:1: GitHub token", se.Findings[0].String())
	})
}

func TestAdmitPack(t *testing.T) {
	st := newStore(t)
	b := rules(t, "linters: {enable: [dupl]}\n")
	_, err := st.Put(t.Context(), b.Tar)
	require.NoError(t, err)

	require.NoError(t, st.Admit(t.Context(), packObj(t, api.PackSpec{Version: "1.0.0"})), "a pack without rules")
	require.NoError(t, st.Admit(t.Context(), packObj(t, api.PackSpec{Version: "1.0.0", CheckRules: &api.CheckRules{Digest: b.Digest}})))
	require.ErrorContains(t, st.Admit(t.Context(), packObj(t, api.PackSpec{Version: "1.0.0", CheckRules: &api.CheckRules{Digest: rules(t, "x\n").Digest}})),
		"bloomery check-rules push", "rules that were never pushed")
	require.ErrorContains(t, st.Admit(t.Context(), packObj(t, api.PackSpec{Version: "1.0.0", CheckRules: &api.CheckRules{Digest: "latest"}})),
		"not sha256:<hex>")
	require.NoError(t, st.Admit(t.Context(), api.Object{Kind: api.KindProject}), "other kinds pass")

	// ADR 0058: a holdout is held the same way and needs a command.
	h := func(digest, run string) api.PackSpec {
		return api.PackSpec{Version: "1.0.0", Holdout: &api.Holdout{Digest: digest, Run: run}}
	}
	require.NoError(t, st.Admit(t.Context(), packObj(t, h(b.Digest, "sh $BLOOMERY_HOLDOUT/run.sh"))))
	require.ErrorContains(t, st.Admit(t.Context(), packObj(t, h(rules(t, "y\n").Digest, "true"))), "bloomery holdout push")
	require.ErrorContains(t, st.Admit(t.Context(), packObj(t, h(b.Digest, "  "))), "holdout.run is empty")
	require.ErrorContains(t, st.Admit(t.Context(), packObj(t,
		api.PackSpec{Version: "1.0.0", CheckRules: &api.CheckRules{Digest: "latest"}, Holdout: &api.Holdout{Digest: b.Digest, Run: "true"}})),
		"checkRules.digest", "both are checked")
}
