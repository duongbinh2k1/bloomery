package knowledge

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestSplit(t *testing.T) {
	text := "# Payments\n\nIntro.\n\n## Retries\n\nRetry twice.\n\n```\n# not a heading\n```\n\n### Backoff\n\nExponential.\n\n## Refunds\n\nWithin 30 days.\n"
	got := split("Payments", text)
	require.Equal(t, []chunk{
		{heading: "Payments", body: "Intro."},
		{heading: "Payments › Retries", body: "Retry twice.\n\n```\n# not a heading\n```"},
		{heading: "Payments › Retries › Backoff", body: "Exponential."},
		{heading: "Payments › Refunds", body: "Within 30 days."},
	}, got)

	long := strings.Repeat("ă", MaxChunkBytes) // two bytes a rune
	parts := split("Doc", "para one\n\n"+long)
	require.Greater(t, len(parts), 2)
	for _, c := range parts {
		require.LessOrEqual(t, len(c.body), MaxChunkBytes)
		require.True(t, utf8.ValidString(c.body))
		require.Equal(t, "Doc", c.heading, "no headings: the title")
	}
	require.Empty(t, split("Empty", "  \n\n"))
}
