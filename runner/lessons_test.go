package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func lessonsSpec() jobSpec {
	return jobSpec{TaskID: "t1", Kind: kindAgent, Lessons: &lessonsSection{Max: 2, AppliesTo: []string{"project", "unit"}}}
}

func TestReadLessons(t *testing.T) {
	x, sb, _ := newExec(t, lessonsSpec())
	ls, err := x.readLessons(t.Context(), sb)
	require.NoError(t, err)
	require.Empty(t, ls, "none written")

	require.NoError(t, sb.PutFiles(t.Context(), []sandbox.File{{Path: lessonsPath, Mode: 0o644, Data: []byte(
		`[{"title":"Seed after migrating","body":"The seed job needs the latest schema."},` +
			`{"title":"Ledger is append-only","body":"Never UPDATE ledger rows.","appliesTo":"unit"}]`)}}))
	ls, err = x.readLessons(t.Context(), sb)
	require.NoError(t, err)
	require.Len(t, ls, 2)
	require.Equal(t, "project", ls[0].GetAppliesTo(), "the default is explicit on the wire")
	require.Equal(t, "unit", ls[1].GetAppliesTo())

	for _, c := range []struct{ data, want string }{
		{`{"title":"x"}`, "not a JSON array of lessons"},
		{`[{"title":"a","body":"b","appliesTo":"org"}]`, `appliesTo "org" is not allowed`},
		{`[{"title":"a","body":"b"},{"title":"a","body":"b"},{"title":"a","body":"b"}]`, "at most 2"},
	} {
		require.NoError(t, sb.PutFiles(t.Context(), []sandbox.File{{Path: lessonsPath, Mode: 0o644, Data: []byte(c.data)}}))
		_, err := x.readLessons(t.Context(), sb)
		var te *taskError
		require.ErrorAs(t, err, &te, c.data)
		require.Equal(t, "lessons_invalid", te.code)
		require.Contains(t, te.msg, c.want)
	}

	y, sb2, _ := newExec(t, jobSpec{TaskID: "t2", Kind: kindAgent})
	require.NoError(t, sb2.PutFiles(t.Context(), []sandbox.File{{Path: lessonsPath, Mode: 0o644, Data: []byte(`nonsense`)}}))
	ls, err = y.readLessons(t.Context(), sb2)
	require.NoError(t, err, "ignored when the node does not allow lessons")
	require.Empty(t, ls)
}

func TestLessonsNote(t *testing.T) {
	require.Empty(t, (*lessonsSection)(nil).note())
	n := lessonsSpec().Lessons.note()
	require.Contains(t, n, lessonsPath)
	require.Contains(t, n, "up to 2 lesson(s)")
	require.Contains(t, n, `["project" "unit"]`)
	require.Contains(t, n, "Never put secrets")
}

// Lessons become shared knowledge: verify.secretAllow never exempts them.
func TestSecretAllowNeverCoversLessons(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, filepath.FromSlash(lessonsPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	require.NoError(t, os.WriteFile(full, []byte(`[{"title":"t","body":"use `+fakeGitHubToken()+`"}]`), 0o600))
	x, _, _ := newExec(t, lessonsSpec())
	x.r.scanner = sharedScanner(t)
	x.changed = func(context.Context) ([]string, error) { return []string{lessonsPath}, nil }
	err := x.scanSecrets(t.Context(), dir, []string{"**"})
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "secret_detected", te.code)
	require.Contains(t, te.msg, lessonsPath)
}
