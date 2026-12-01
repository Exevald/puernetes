package app

import (
	"errors"
	"testing"
	"time"
)

func TestParseTimer(t *testing.T) {
	for _, tc := range []struct {
		input, kind string
		duration    time.Duration
		cancel      bool
	}{
		{"5m", "water", 5 * time.Minute, false},
		{"brew 2m", "brew", 2 * time.Minute, false},
		{"pour 30s", "pour", 30 * time.Second, false},
		{"cancel water", "water", 0, true},
	} {
		got, err := ParseTimer(tc.input)
		if err != nil || got.Kind != tc.kind || got.Duration != tc.duration || got.Cancel != tc.cancel {
			t.Errorf("%q: %+v %v", tc.input, got, err)
		}
	}
	for _, input := range []string{"", "0s", "25h", "pour 0s", "cancel other", "brew 1ms", "unknown 5m"} {
		if _, err := ParseTimer(input); !errors.Is(err, ErrSyntax) {
			t.Errorf("%q: %v", input, err)
		}
	}
	for _, input := range []string{"1s", "24h"} {
		if _, err := ParseDuration(input); err != nil {
			t.Errorf("boundary %q: %v", input, err)
		}
	}
}

func TestQuietHours(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	enabled, start, end, err := ParseQuiet("22:00-08:00")
	if err != nil || !enabled || start != 1320 || end != 480 {
		t.Fatalf("parse: %v %d %d %v", enabled, start, end, err)
	}
	settings := GroupSettings{QuietEnabled: true, QuietStartMinute: start, QuietEndMinute: end}
	for _, tc := range []struct {
		hour int
		want bool
	}{{7, true}, {8, false}, {21, false}, {22, true}} {
		now := time.Date(2026, 12, 1, tc.hour, 0, 0, 0, zone)
		if got := IsQuiet(now, zone, settings); got != tc.want {
			t.Errorf("hour %d: %v", tc.hour, got)
		}
	}
	for _, input := range []string{"24:00-08:00", "22:00-22:00", "bad", "8:00-09:00"} {
		if _, _, _, err := ParseQuiet(input); !errors.Is(err, ErrSyntax) {
			t.Errorf("%q: %v", input, err)
		}
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, instant := range []time.Time{time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC), time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)} {
		if !IsQuiet(instant, newYork, GroupSettings{QuietEnabled: true, QuietStartMinute: 60, QuietEndMinute: 120}) {
			t.Errorf("DST overlap was not quiet: %s", instant)
		}
	}
}
