package domain

import (
	"errors"
	"testing"
	"time"
)

func TestTransitions(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		from, to Status
		valid    bool
	}{
		{Planned, Preparing, true}, {Planned, Canceled, true},
		{Preparing, Brewing, true}, {Preparing, Ready, true},
		{Brewing, Ready, true}, {Ready, Completed, true},
		{Ready, Canceled, true}, {Completed, Ready, false},
		{Canceled, Preparing, false}, {Preparing, Completed, false},
	} {
		s := Session{Status: tt.from, Version: 1}
		changed, err := s.Transition(tt.to, now)
		if tt.valid {
			if err != nil || !changed || s.Version != 2 || s.Status != tt.to {
				t.Fatalf("%s -> %s: %+v %v", tt.from, tt.to, s, err)
			}
		} else if !errors.Is(err, ErrTransition) || changed || s.Version != 1 {
			t.Fatalf("invalid %s -> %s: %v", tt.from, tt.to, err)
		}
	}
	s := Session{Status: Ready, Version: 3}
	changed, err := s.Transition(Ready, now)
	if err != nil || changed || s.Version != 3 {
		t.Fatalf("repeat transition: %+v %v", s, err)
	}
}

func TestReservationAndAttendance(t *testing.T) {
	limit := 1
	s := Session{Status: Ready, Capacity: &limit}
	if !errors.Is(s.CanReserve("", Going, 1), ErrCapacity) {
		t.Fatal("last place double-booked")
	}
	if err := s.CanReserve(Going, Later, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.CanReserve(Going, SaveCup, 1); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.CanSetCapacity(&limit, 2), ErrCapacity) {
		t.Fatal("capacity lowered under reservations")
	}
	now := time.Now().UTC()
	completed := Session{Status: Completed, CompletedAt: &now}
	if err := completed.CanCheckIn(now.Add(23 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(completed.CanCheckIn(now.Add(24*time.Hour)), ErrAttendance) {
		t.Fatal("late check-in accepted")
	}
}
