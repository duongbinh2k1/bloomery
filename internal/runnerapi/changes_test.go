package runnerapi

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

func TestCheckChanges(t *testing.T) {
	require.NoError(t, checkChanges(nil))
	require.NoError(t, checkChanges(&evidence.Changes{Files: []string{}}))
	require.NoError(t, checkChanges(&evidence.Changes{Files: []string{"a.go", "b/c.go"}, FileCount: 2, Added: 3}))
	require.NoError(t, checkChanges(&evidence.Changes{Files: []string{"a.go"}, FileCount: 5000, Truncated: true}))
	for name, c := range map[string]evidence.Changes{
		"unsorted":            {Files: []string{"b", "a"}, FileCount: 2},
		"repeated":            {Files: []string{"a", "a"}, FileCount: 2},
		"absolute":            {Files: []string{"/etc/passwd"}, FileCount: 1},
		"parent":              {Files: []string{"../x"}, FileCount: 1},
		"not clean":           {Files: []string{"a/./b"}, FileCount: 1},
		"count mismatch":      {Files: []string{"a"}, FileCount: 2},
		"truncated, but full": {Files: []string{"a"}, FileCount: 1, Truncated: true},
		"negative lines":      {Files: []string{"a"}, FileCount: 1, Deleted: -1},
		"too many":            {Files: make([]string, evidence.MaxChangedFiles+1), FileCount: evidence.MaxChangedFiles + 1},
	} {
		require.Error(t, checkChanges(&c), name)
	}
}
