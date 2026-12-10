package sandbox

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsolationOrder(t *testing.T) {
	require.True(t, IsolationMicroVM.AtLeast(IsolationContainer))
	require.True(t, IsolationContainer.AtLeast(IsolationContainer))
	require.False(t, IsolationProcess.AtLeast(IsolationContainer))
	require.True(t, IsolationProcess.AtLeast(""), "no requirement")
	require.False(t, Isolation("vm?").AtLeast(IsolationProcess), "unknown levels satisfy nothing")
	require.Zero(t, Isolation("vm?").Rank())
}
