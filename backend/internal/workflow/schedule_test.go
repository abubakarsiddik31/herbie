package workflow

import (
	"testing"
	"time"
)

func TestParseScheduleValidation(t *testing.T) {
	for _, tc := range []struct {
		spec, tz string
		ok       bool
	}{
		{"*/5 * * * *", "UTC", true},
		{"0 9 * * 1-5", "America/New_York", true},
		{"@daily", "", true},
		{"@every 1h", "UTC", true},
		{"@every 10s", "UTC", false}, // below the minimum interval
		{"not a cron", "UTC", false},
		{"", "UTC", false},
		{"* * * * *", "Mars/Olympus", false},
		{"* * * * * *", "UTC", false}, // 6 fields not accepted
	} {
		_, _, err := ParseSchedule(tc.spec, tc.tz)
		if (err == nil) != tc.ok {
			t.Errorf("ParseSchedule(%q,%q) err=%v, want ok=%v", tc.spec, tc.tz, err, tc.ok)
		}
	}
}

func TestIsDueAndNextFireRespectTimezone(t *testing.T) {
	// 09:00 daily in New York (EST, UTC-5 in January) == 14:00 UTC.
	last := time.Date(2026, 1, 10, 14, 0, 0, 0, time.UTC)
	next := NextFire("0 9 * * *", "America/New_York", last)
	if want := time.Date(2026, 1, 11, 14, 0, 0, 0, time.UTC); !next.UTC().Equal(want) {
		t.Fatalf("next = %v, want %v", next.UTC(), want)
	}
	if IsDue("0 9 * * *", "America/New_York", last, last.Add(23*time.Hour)) {
		t.Fatal("should not be due before the next occurrence")
	}
	if !IsDue("0 9 * * *", "America/New_York", last, last.Add(24*time.Hour)) {
		t.Fatal("should be due at the next occurrence")
	}
	if IsDue("garbage", "UTC", last, last.Add(time.Hour)) {
		t.Fatal("unparseable schedule must never be due")
	}
}
