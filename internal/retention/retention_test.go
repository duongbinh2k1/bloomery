package retention

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewDefaults(t *testing.T) {
	tests := []struct {
		name string
		in   Options
		want Options
	}{
		{
			name: "zero values take the defaults",
			want: Options{Events: DefaultEvents, IdempotencyKeys: DefaultIdempotencyKeys, Interval: DefaultInterval, BatchSize: DefaultBatchSize},
		},
		{
			name: "negative retention keeps forever",
			in:   Options{Events: -1, IdempotencyKeys: -time.Hour},
			want: Options{Events: -1, IdempotencyKeys: -time.Hour, Interval: DefaultInterval, BatchSize: DefaultBatchSize},
		},
		{
			name: "set values are kept",
			in:   Options{Events: 90 * 24 * time.Hour, IdempotencyKeys: 48 * time.Hour, Interval: time.Minute, BatchSize: 10},
			want: Options{Events: 90 * 24 * time.Hour, IdempotencyKeys: 48 * time.Hour, Interval: time.Minute, BatchSize: 10},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := New(nil, tt.in).opts
			require.NotNil(t, got.Log)
			got.Log = nil
			require.Equal(t, tt.want, got)
		})
	}
}

func TestResultTotal(t *testing.T) {
	require.EqualValues(t, 6, Result{Deliveries: 1, Outbox: 2, IdempotencyKeys: 3}.Total())
}
