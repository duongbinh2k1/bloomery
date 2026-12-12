package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	for _, ok := range []string{"0 6 * * 1", "*/15 * * * *", "@daily", "@weekly", "0 0 1 1 *"} {
		_, err := Parse(ok, "")
		require.NoError(t, err, ok)
	}
	for expr, want := range map[string]string{
		"":                      "empty",
		"@every 5m":             "@every is not supported",
		"CRON_TZ=UTC 0 * * * *": "timezone",
		"0 6 * *":               "invalid cron expression",
		"0 0 6 * * 1":           "invalid cron expression", // no seconds field
		"61 * * * *":            "invalid cron expression",
	} {
		_, err := Parse(expr, "")
		require.ErrorContains(t, err, want, expr)
	}
	_, err := Parse("@daily", "Mars/Base")
	require.ErrorContains(t, err, "unknown time zone")
	_, err = Parse("@daily", "Local")
	require.ErrorContains(t, err, "unknown time zone", "the server's zone would differ between replicas")
}

func TestSlots(t *testing.T) {
	berlin, err := Parse("0 6 * * 1", "Europe/Berlin") // Mondays 06:00 local
	require.NoError(t, err)
	mon := time.Date(2026, 12, 14, 5, 0, 0, 0, time.UTC) // 06:00 CET
	require.Equal(t, mon, berlin.Next(mon.Add(-time.Hour)))
	require.Equal(t, time.Date(2026, 6, 15, 4, 0, 0, 0, time.UTC), berlin.Next(time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)), "06:00 CEST")

	_, ok := berlin.Latest(mon.Add(-time.Hour), mon.Add(-time.Minute))
	require.False(t, ok, "not due yet")
	slot, ok := berlin.Latest(mon.Add(-time.Hour), mon)
	require.True(t, ok)
	require.Equal(t, mon, slot, "a slot at now is due")
	_, ok = berlin.Latest(mon, mon.Add(time.Hour))
	require.False(t, ok, "the interval excludes after: a fired slot is not due again")

	slot, ok = berlin.Latest(mon.Add(-time.Hour), mon.Add(3*7*24*time.Hour+time.Hour))
	require.True(t, ok)
	require.Equal(t, mon.Add(3*7*24*time.Hour), slot, "after an outage only the latest missed slot is due")

	minutely, err := Parse("* * * * *", "")
	require.NoError(t, err)
	start := time.Date(2026, 1, 1, 0, 0, 30, 0, time.UTC)
	slot, ok = minutely.Latest(start, start.Add(90*24*time.Hour))
	require.True(t, ok)
	require.Equal(t, time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), slot)
}
