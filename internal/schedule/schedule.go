// Package schedule parses the cron expressions of project schedules and
// computes their slots (ADR 0036). It does no I/O.
package schedule

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// maxSkip bounds the slots Latest walks past, so a schedule that fires
// every minute after a long outage still answers quickly.
const maxSkip = 1 << 20

// parser accepts five fields and the @hourly…@yearly descriptors.
var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Spec is a parsed schedule.
type Spec struct {
	sched cron.Schedule
	loc   *time.Location
}

// Location loads an IANA time zone; "" is UTC. "Local" is rejected: the
// server's zone may differ between replicas.
func Location(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}
	l, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, fmt.Errorf("unknown time zone %q: use an IANA name such as Europe/Berlin", name)
	}
	return l, nil
}

// Parse checks a cron expression and a time zone ("" is UTC). @every and
// an inline CRON_TZ are rejected: replicas must agree on the slots, and the
// time zone has its own field.
func Parse(expr, timezone string) (Spec, error) {
	loc, err := Location(timezone)
	if err != nil {
		return Spec{}, err
	}
	return ParseIn(expr, loc)
}

// ParseIn checks a cron expression whose slots are in loc.
func ParseIn(expr string, loc *time.Location) (Spec, error) {
	e := strings.TrimSpace(expr)
	switch {
	case e == "":
		return Spec{}, errors.New("cron expression is empty")
	case strings.HasPrefix(e, "@every"):
		return Spec{}, errors.New("@every is not supported: use five fields or @hourly, @daily, @weekly, @monthly, @yearly")
	case strings.HasPrefix(e, "CRON_TZ=") || strings.HasPrefix(e, "TZ="):
		return Spec{}, errors.New("set the time zone in timezone, not in the expression")
	}
	s, err := parser.Parse(e)
	if err != nil {
		return Spec{}, fmt.Errorf("invalid cron expression %q: %w", expr, err)
	}
	return Spec{sched: s, loc: loc}, nil
}

// Next returns the first slot strictly after t.
func (s Spec) Next(t time.Time) time.Time { return s.sched.Next(t.In(s.loc)).UTC() }

// Latest returns the last slot in (after, now], and false when there is
// none. Earlier slots in the interval are skipped: missed slots are not
// replayed.
func (s Spec) Latest(after, now time.Time) (time.Time, bool) {
	slot := s.Next(after)
	if slot.IsZero() || slot.After(now) {
		return time.Time{}, false
	}
	for range maxSkip {
		next := s.Next(slot)
		if next.IsZero() || next.After(now) {
			break
		}
		slot = next
	}
	return slot, true
}
