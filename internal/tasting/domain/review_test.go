package domain

import (
	"testing"
	"time"
)

func TestCanRate(t *testing.T) {
	const ready = "READY"
	start := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		status string
		now    time.Time
		want   bool
	}{
		{ready, start, true},
		{ready, start.Add(7*24*time.Hour - time.Nanosecond), true},
		{ready, start.Add(7 * 24 * time.Hour), false},
		{"COMPLETED", start.Add(time.Hour), true},
		{"CANCELED", start.Add(time.Hour), false},
		{"PREPARING", start.Add(time.Hour), false},
	} {
		if got := CanRate(tc.status, &start, &start, tc.now); got != tc.want {
			t.Errorf("%s at %s: got %v, want %v", tc.status, tc.now, got, tc.want)
		}
	}
	if CanRate(ready, nil, nil, start) {
		t.Fatal("missing ready time")
	}
}

func TestNotes(t *testing.T) {
	text, tags, err := Notes("  мягкий  ", []string{"Ореховый", "#слива"})
	if err != nil || text != "мягкий" || len(tags) != 2 || tags[0] != "ореховый" || tags[1] != "слива" {
		t.Fatalf("notes: %q %v %v", text, tags, err)
	}
	if _, _, err := Notes("", []string{"#слива", "#Слива"}); err == nil {
		t.Fatal("duplicate custom tag accepted")
	}
	if _, _, err := Notes("", []string{"неизвестная нота"}); err == nil {
		t.Fatal("unknown controlled note accepted")
	}
}
