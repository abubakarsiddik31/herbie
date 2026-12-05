package workflow

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// scheduleParser accepts the standard 5-field cron syntax plus @every /
// @daily style descriptors, matching the bot routine scheduler.
var scheduleParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// MinScheduleInterval is the shortest gap the scheduler allows between two
// fires; anything tighter is rejected when the schedule is saved.
const MinScheduleInterval = time.Minute

// ParseSchedule validates a cron expression and IANA timezone and returns the
// schedule bound to that location.
func ParseSchedule(spec, timezone string) (cron.Schedule, *time.Location, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil, fmt.Errorf("schedule is required")
	}
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, nil, fmt.Errorf("unknown timezone %q", timezone)
	}
	sched, err := scheduleParser.Parse(spec)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid cron schedule (m h dom mon dow): %w", err)
	}
	// Reject sub-minute @every intervals: the scheduler ticks per minute.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	first := sched.Next(base)
	if second := sched.Next(first); !first.IsZero() && !second.IsZero() && second.Sub(first) < MinScheduleInterval {
		return nil, nil, fmt.Errorf("schedule must be at least %s apart", MinScheduleInterval)
	}
	return sched, loc, nil
}

// NextFire returns the next occurrence strictly after `after`, or the zero
// time when the schedule cannot be parsed or never fires again.
func NextFire(spec, timezone string, after time.Time) time.Time {
	sched, loc, err := ParseSchedule(spec, timezone)
	if err != nil {
		return time.Time{}
	}
	return sched.Next(after.In(loc))
}

// IsDue reports whether a scheduled workflow should fire now: its next
// occurrence after `last` has already passed.
func IsDue(spec, timezone string, last, now time.Time) bool {
	next := NextFire(spec, timezone, last)
	return !next.IsZero() && !next.After(now)
}
