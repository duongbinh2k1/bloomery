package api

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// The runs list shows each run's cost and budget, as the run page does.
func TestRunRowCarriesCost(t *testing.T) {
	var cost, budget pgtype.Numeric
	require.NoError(t, cost.Scan("0.052202"))
	require.NoError(t, budget.Scan("5"))
	out := toRunRow(db.Run{CostUsd: cost, BudgetUsd: budget})
	require.InDelta(t, 0.052202, out.CostUsd, 1e-9)
	require.NotNil(t, out.BudgetUsd)
	require.InDelta(t, 5, *out.BudgetUsd, 1e-9)

	out = toRunRow(db.Run{CostUsd: cost})
	require.Nil(t, out.BudgetUsd, "no budget override: the policy's applies")
}
