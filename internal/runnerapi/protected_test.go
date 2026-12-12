package runnerapi

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

func TestProtectedReview(t *testing.T) {
	task := func(jobspec string) db.Task { return db.Task{Jobspec: []byte(jobspec)} }
	review := task(`{"kind":"agent","verify":{"protectedPaths":["tests/**",".golangci.yml"],"onProtectedChange":"review","reviewRoles":["SA"]}}`)

	r, err := protectedReview(review, nil)
	require.NoError(t, err)
	require.Nil(t, r, "no changes, nothing to review")

	r, err = protectedReview(review, []string{"tests/b.py", ".golangci.yml", "tests/b.py"})
	require.NoError(t, err)
	require.Equal(t, &engine.ProtectedReview{Files: []string{".golangci.yml", "tests/b.py"}, Roles: []string{"SA"}}, r,
		"sorted, without duplicates; the roles come from the leased JobSpec")

	for name, tc := range map[string]struct {
		task  db.Task
		files []string
		want  string
	}{
		"fail mode":           {task(`{"kind":"agent","verify":{"protectedPaths":["tests/**"],"onProtectedChange":"fail"}}`), []string{"tests/a"}, "does not review"},
		"review without role": {task(`{"kind":"agent","verify":{"protectedPaths":["tests/**"],"onProtectedChange":"review","reviewRoles":[]}}`), []string{"tests/a"}, "does not review"},
		"script task":         {task(`{"kind":"script","verify":{"protectedPaths":["tests/**"],"onProtectedChange":"review","reviewRoles":["SA"]}}`), []string{"tests/a"}, "does not review"},
		"not protected":       {review, []string{"src/main.go"}, `"src/main.go" matches no protected path`},
		"too many":            {review, make([]string, MaxProtectedChanges+1), "at most 500"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := protectedReview(tc.task, tc.files)
			var ae *resource.AdmissionError
			require.ErrorAs(t, err, &ae)
			require.Equal(t, resource.ReasonInvalid, ae.Reason)
			require.ErrorContains(t, err, tc.want)
		})
	}
}
