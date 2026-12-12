package resource

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestCheckPrincipals(t *testing.T) {
	cases := []struct {
		name, kind, spec, wantPath string
	}{
		{"user and group entries", api.KindProject, `{"repo":{"url":"x"},"owners":["ana","group:/core"],"jobRoles":{"Dev":["group:00aa-11"]}}`, ""},
		{"empty group", api.KindProject, `{"members":["group:"]}`, "spec.members[0]"},
		{"spaces", api.KindOrganization, `{"admins":["ana","group: ops"]}`, "spec.admins[1]"},
		{"job role", api.KindProject, `{"jobRoles":{"QA":["group:qa\n"]}}`, "spec.jobRoles.QA[0]"},
		{"skill owners", api.KindSkill, `{"owners":["group:` + strings.Repeat("x", 300) + `"]}`, "spec.owners[0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := &admitter{obj: api.Object{Kind: c.kind, Metadata: api.Metadata{Name: "n"}, Spec: json.RawMessage(c.spec)}}
			err := a.checkPrincipals()
			if c.wantPath == "" {
				require.NoError(t, err)
				return
			}
			var ae *AdmissionError
			require.ErrorAs(t, err, &ae)
			require.Equal(t, c.wantPath, ae.Problems[0].Path)
		})
	}
}
