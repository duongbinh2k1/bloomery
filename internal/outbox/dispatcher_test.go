package outbox

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRetryDelay(t *testing.T) {
	r := Retry{Base: 30 * time.Second, Max: 10 * time.Minute}
	for n, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute,
		4: 4 * time.Minute, 5: 8 * time.Minute, 6: 10 * time.Minute, 50: 10 * time.Minute} {
		require.Equal(t, want, r.Delay(n), "attempt %d", n)
	}
}

func TestBackoffJitterStaysInBounds(t *testing.T) {
	d, err := NewDispatcher(nil, nil, Options{Retry: Retry{Base: time.Second, Max: time.Minute, Jitter: 0.2}})
	require.NoError(t, err)
	for _, x := range []float64{0, 0.5, 0.999} {
		d.rand = func() float64 { return x }
		got := d.backoff(3)
		require.GreaterOrEqual(t, got, 3200*time.Millisecond)
		require.Less(t, got, 4800*time.Millisecond)
	}
	d.opts.Retry.Jitter = 0
	require.Equal(t, 4*time.Second, d.backoff(3))
}

func TestNewDispatcherChecksSinks(t *testing.T) {
	_, err := NewDispatcher(nil, []Sink{{Name: "a"}}, Options{})
	require.Error(t, err)
}
