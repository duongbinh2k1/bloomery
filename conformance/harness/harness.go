// Package harness is the conformance suite for harness.Harness (DESIGN §23.4).
package harness

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Run checks h against the harness contract, using sb (a fresh sandbox with
// an empty workspace) to run in.
func Run(t *testing.T, h harness.Harness, sb sandbox.Sandbox) {
	t.Helper()
	ctx := t.Context()
	info := h.Info()
	require.NotEmpty(t, info.Name)
	require.NotEmpty(t, info.Version)

	// Every harness accepts a node's outputsSchema; it may use it or not.
	schema := map[string]any{"type": "object", "properties": map[string]any{"note": map[string]any{"type": "string"}}}
	require.NoError(t, h.Prepare(ctx, sb, harness.Config{MaxTurns: 5, OutputsSchema: schema}))
	res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "Write a short note.", TaskID: "t-1", NodeKey: "note"})
	require.NoError(t, err)
	require.GreaterOrEqual(t, res.Usage.CostUSD, 0.0)
	require.GreaterOrEqual(t, res.Usage.InputTokens, int64(0))

	again, err := h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "continue", TaskID: "t-1", NodeKey: "note"})
	if !info.SupportsResume {
		require.ErrorIs(t, err, harness.ErrResumeNotSupported)
		return
	}
	require.NoError(t, err)
	require.False(t, errors.Is(err, harness.ErrResumeNotSupported))
	require.NotEmpty(t, again.SessionID, "a resumed session can be resumed again")
	require.GreaterOrEqual(t, again.Usage.CostUSD, 0.0)
}
