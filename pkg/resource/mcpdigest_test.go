package resource

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The approval digest of an McpServer covers what an image server runs:
// image, command, env and egress (ADR 0076), but not owners or the
// description.
func TestMcpServerDigestCoversImage(t *testing.T) {
	base := McpServerSpec{Transport: "stdio", Image: "r.example/m@sha256:" + strings.Repeat("a", 64), Command: []string{"stdio"},
		Env: map[string]string{"A": "1"}, Egress: []string{"api.example:443"}}
	d0, err := base.Digest()
	require.NoError(t, err)
	for name, mutate := range map[string]func(*McpServerSpec){
		"image":   func(s *McpServerSpec) { s.Image = "r.example/m@sha256:" + strings.Repeat("b", 64) },
		"command": func(s *McpServerSpec) { s.Command = []string{"stdio", "--write"} },
		"env":     func(s *McpServerSpec) { s.Env = map[string]string{"A": "2"} },
		"egress":  func(s *McpServerSpec) { s.Egress = []string{"evil.example:443"} },
	} {
		s := base
		mutate(&s)
		d, err := s.Digest()
		require.NoError(t, err)
		require.NotEqual(t, d0, d, name)
	}
	s := base
	s.Description, s.Owners = "docs", []string{"bob"}
	d, err := s.Digest()
	require.NoError(t, err)
	require.Equal(t, d0, d)
}
