package runs

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

const sha40 = "0123456789abcdef0123456789abcdef01234567"

func TestCIEventMapsResults(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want scm.InboundEvent
	}{
		"success": {
			body: `{"ref":"bloomery/run-1","sha":"` + sha40 + `","status":"succeeded"}`,
			want: scm.InboundEvent{Signal: scm.SignalPipelineSucceeded, Branch: "bloomery/run-1",
				Payload: map[string]any{"ref": "bloomery/run-1", "sha": sha40, "status": "succeeded"}},
		},
		"failure with name and url, full ref, upper-case sha": {
			body: `{"ref":"refs/heads/feat","sha":"` + strings.ToUpper(sha40) + `","status":"failed","name":"jenkins #12","url":"https://ci.example/job/12"}`,
			want: scm.InboundEvent{Signal: scm.SignalPipelineFailed, Branch: "feat",
				Payload: map[string]any{"ref": "feat", "sha": sha40, "status": "failed", "name": "jenkins #12", "url": "https://ci.example/job/12"}},
		},
		"sha-256 repository": {
			body: `{"ref":"main","sha":"` + strings.Repeat("ab", 32) + `","status":"succeeded"}`,
			want: scm.InboundEvent{Signal: scm.SignalPipelineSucceeded, Branch: "main",
				Payload: map[string]any{"ref": "main", "sha": strings.Repeat("ab", 32), "status": "succeeded"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ev, err := ciEvent("project/p", []byte(c.body))
			require.NoError(t, err)
			require.Equal(t, c.want, ev)
		})
	}
}

func TestCIEventRejectsBadResults(t *testing.T) {
	ok := map[string]string{"ref": `"main"`, "sha": `"` + sha40 + `"`, "status": `"succeeded"`}
	body := func(over map[string]string) string {
		f := map[string]string{}
		for k, v := range ok {
			f[k] = v
		}
		for k, v := range over {
			f[k] = v
		}
		parts := make([]string, 0, len(f))
		for k, v := range f {
			if v != "" {
				parts = append(parts, `"`+k+`":`+v)
			}
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	for name, c := range map[string]struct{ body, field string }{
		"not JSON":           {`status=succeeded`, "body"},
		"two objects":        {body(nil) + body(nil), "body"},
		"unknown field":      {body(map[string]string{"commit": `"x"`}), "body"},
		"other status":       {body(map[string]string{"status": `"success"`}), "status"},
		"no status":          {body(map[string]string{"status": ""}), "status"},
		"no ref":             {body(map[string]string{"ref": ""}), "ref"},
		"a tag":              {body(map[string]string{"ref": `"refs/tags/v1"`}), "ref"},
		"empty branch":       {body(map[string]string{"ref": `"refs/heads/"`}), "ref"},
		"branch with space":  {body(map[string]string{"ref": `"a b"`}), "ref"},
		"control in branch":  {body(map[string]string{"ref": `"a\nb"`}), "ref"},
		"long branch":        {body(map[string]string{"ref": `"` + strings.Repeat("b", maxCIRef+1) + `"`}), "ref"},
		"short sha":          {body(map[string]string{"sha": `"abc123"`}), "sha"},
		"no sha":             {body(map[string]string{"sha": ""}), "sha"},
		"non-hex sha":        {body(map[string]string{"sha": `"` + strings.Repeat("g", 40) + `"`}), "sha"},
		"javascript url":     {body(map[string]string{"url": `"javascript:alert(1)"`}), "url"},
		"relative url":       {body(map[string]string{"url": `"/job/1"`}), "url"},
		"other scheme":       {body(map[string]string{"url": `"ftp://ci.example/job/1"`}), "url"},
		"long name":          {body(map[string]string{"name": `"` + strings.Repeat("n", maxCIName+1) + `"`}), "name"},
		"control in name":    {body(map[string]string{"name": `"a\u0007"`}), "name"},
		"status not a value": {body(map[string]string{"status": `1`}), "body"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ciEvent("project/p", []byte(c.body))
			var ae *resource.AdmissionError
			require.ErrorAs(t, err, &ae)
			require.Equal(t, resource.ReasonInvalid, ae.Reason)
			require.Contains(t, ae.Error(), c.field)
		})
	}
}

type fakeSecrets map[string]string

func (f fakeSecrets) Secret(_ context.Context, name string) (string, error) {
	if v, ok := f[name]; ok {
		return v, nil
	}
	return "", plugin.ErrSecretNotSet
}

func TestCISecret(t *testing.T) {
	s := &Service{secrets: plugin.Host{Secrets: fakeSecrets{
		"BLOOMERY_CI_OK":    strings.Repeat("k", MinCISecretLength),
		"BLOOMERY_CI_SHORT": strings.Repeat("k", MinCISecretLength-1),
	}}}
	got, err := s.ciSecret(t.Context(), "BLOOMERY_CI_OK")
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("k", MinCISecretLength), got)
	_, err = s.ciSecret(t.Context(), "BLOOMERY_CI_SHORT")
	require.ErrorContains(t, err, "shorter than")
	_, err = s.ciSecret(t.Context(), "BLOOMERY_CI_UNSET")
	require.ErrorIs(t, err, plugin.ErrSecretNotSet)
}
