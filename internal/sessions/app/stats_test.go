package app

import (
	"testing"
	"time"
)

func TestStatsWindowUsesWorkspaceCalendar(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 29, 12, 0, 0, 0, zone)
	from, to, ok := statsWindow(now, zone, "today")
	if !ok || to.Sub(from) != 23*time.Hour {
		t.Fatalf("DST day should be 23 hours, got %s to %s", from, to)
	}
	from, to, ok = statsWindow(now, zone, "week")
	if !ok || from.In(zone).Weekday() != time.Monday || to.In(zone).Weekday() != time.Monday {
		t.Fatalf("week must use local Mondays: %s to %s", from, to)
	}
}
