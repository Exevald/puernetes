package domain

import (
	"errors"
	"slices"
	"time"
)

var (
	ErrTransition = errors.New("session transition is not allowed")
	ErrCapacity   = errors.New("session is full")
	ErrAttendance = errors.New("attendance window is closed")
)

type Status string

const (
	Planned   Status = "PLANNED"
	Preparing Status = "PREPARING"
	Brewing   Status = "BREWING"
	Ready     Status = "READY"
	Completed Status = "COMPLETED"
	Canceled  Status = "CANCELED"
)

type RSVP string

const (
	Going   RSVP = "GOING"
	Later   RSVP = "LATER"
	SaveCup RSVP = "SAVE_CUP"
	Skip    RSVP = "SKIP"
)

func (r RSVP) Reserves() bool { return r == Going || r == Later }

type Session struct {
	ID            string
	Workspace     string
	Master        string
	Status        Status
	Version       int64
	Capacity      *int
	PlannedAt     *time.Time
	StartedAt     *time.Time
	BrewedAt      *time.Time
	ReadyAt       *time.Time
	CompletedAt   *time.Time
	CanceledAt    *time.Time
	Title         string
	TeaItemID     string
	TeaType       string
	Format        string
	Place         string
	ChatID        int64
	ThreadID      int64
	CardMessageID int64
}

func (s *Session) Transition(next Status, now time.Time) (bool, error) {
	if s.Status == next {
		return false, nil
	}
	allowed := map[Status][]Status{
		Planned:   {Preparing, Canceled},
		Preparing: {Brewing, Ready, Canceled},
		Brewing:   {Ready, Canceled},
		Ready:     {Completed, Canceled},
	}
	valid := slices.Contains(allowed[s.Status], next)
	if !valid {
		return false, ErrTransition
	}
	s.Status = next
	s.Version++
	now = now.UTC()
	switch next {
	case Preparing:
		s.StartedAt = &now
	case Brewing:
		s.BrewedAt = &now
	case Ready:
		s.ReadyAt = &now
	case Completed:
		s.CompletedAt = &now
	case Canceled:
		s.CanceledAt = &now
	default:
	}
	return true, nil
}

func (s Session) CanReserve(current, target RSVP, reserved int) error {
	if s.Status == Completed || s.Status == Canceled {
		return ErrTransition
	}
	if target != "" && target != Going && target != Later && target != SaveCup && target != Skip {
		return ErrTransition
	}
	if s.Capacity != nil && !current.Reserves() && target.Reserves() && reserved >= *s.Capacity {
		return ErrCapacity
	}
	return nil
}

func (s Session) CanCheckIn(now time.Time) error {
	if s.Status == Ready {
		return nil
	}
	if s.Status == Completed && s.CompletedAt != nil && !now.Before(*s.CompletedAt) && now.Before(s.CompletedAt.Add(24*time.Hour)) {
		return nil
	}
	return ErrAttendance
}

func (s Session) CanSetCapacity(capacity *int, reserved int) error {
	if s.Status == Completed || s.Status == Canceled {
		return ErrTransition
	}
	if capacity != nil && (*capacity < 1 || *capacity < reserved) {
		return ErrCapacity
	}
	return nil
}
