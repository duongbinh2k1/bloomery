package harness

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBudgetRefusal(t *testing.T) {
	for text, want := range map[string]bool{
		// What Claude Code 2.1 printed when LiteLLM refused a spent key (2026-12-13).
		`API Error: 422 {"type":"error","error":{"type":"invalid_request_error","message":"Budget has been exceeded! Current cost: 0.0071, Max budget: 0.004","litellm_error_type":"budget_exceeded"}}`: true,
		"ExceededBudget: BUDGET HAS BEEN EXCEEDED":         true,
		"API Error: 429 rate limited":                      false,
		"the budget report is in docs/budget.md, exceeded": false,
		"": false,
	} {
		require.Equal(t, want, BudgetRefusal(text), text)
	}
}
