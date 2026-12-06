package domain

import (
	"errors"
	"fmt"
	"time"
)

var ErrInvalidRule = errors.New("invalid schedule rule")
var ErrRuleConflict = errors.New("schedule rule changed")

type Rule struct {
	ID, WorkspaceID, MasterID, Title, TeaType, Place, Timezone string
	ChatID, ThreadID                                           int64
	LocalTimeMinutes, WeekdaysMask, DurationMinutes            int
	Capacity                                                   *int
	Enabled                                                    bool
	Version                                                    int64
}

type Occurrence struct {
	Key, LocalDate string
	Start, End     time.Time
}

func (r *Rule) Disable(expectedVersion int64) error {
	if !r.Enabled || r.Version != expectedVersion {
		return ErrRuleConflict
	}
	r.Enabled = false
	r.Version++
	return nil
}

func (r Rule) Validate() error {
	if r.WorkspaceID == "" || r.MasterID == "" || r.ChatID == 0 ||
		r.LocalTimeMinutes < 0 || r.LocalTimeMinutes >= 1440 ||
		r.WeekdaysMask < 1 || r.WeekdaysMask > 127 ||
		r.DurationMinutes < 1 || r.DurationMinutes > 1440 ||
		len([]rune(r.Title)) > 120 || len([]rune(r.Place)) > 120 ||
		(r.Capacity != nil && *r.Capacity < 1) {
		return ErrInvalidRule
	}
	if _, err := time.LoadLocation(r.Timezone); err != nil {
		return fmt.Errorf("%w: timezone", ErrInvalidRule)
	}
	return nil
}

// Occurrences uses the original local wall time as identity, even when DST skips it.
func (r Rule) Occurrences(now time.Time, horizonDays int) ([]Occurrence, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if horizonDays < 1 || horizonDays > 31 {
		return nil, ErrInvalidRule
	}
	zone, _ := time.LoadLocation(r.Timezone)
	today := now.In(zone)
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	var result []Occurrence
	for i := range horizonDays {
		date := day.AddDate(0, 0, i)
		if r.WeekdaysMask&(1<<date.Weekday()) == 0 {
			continue
		}
		hour, minute := r.LocalTimeMinutes/60, r.LocalTimeMinutes%60
		start, exists := resolveLocal(date.Year(), date.Month(), date.Day(), hour, minute, zone)
		if !exists || start.Before(now) {
			continue
		}
		localDate := date.Format("2006-01-02")
		result = append(result, Occurrence{
			Key:       fmt.Sprintf("%sT%02d:%02d@%s", localDate, hour, minute, r.Timezone),
			LocalDate: localDate, Start: start.UTC(), End: start.Add(time.Duration(r.DurationMinutes) * time.Minute).UTC(),
		})
	}
	return result, nil
}

// resolveLocal skips nonexistent wall times and chooses the earlier instant in a fold.
func resolveLocal(year int, month time.Month, day, hour, minute int, zone *time.Location) (time.Time, bool) {
	guess := time.Date(year, month, day, hour, minute, 0, 0, zone)
	wallUTC := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	var earliest time.Time
	for _, shift := range []time.Duration{-36 * time.Hour, -12 * time.Hour, 0, 12 * time.Hour, 36 * time.Hour} {
		_, offset := guess.Add(shift).In(zone).Zone()
		candidate := wallUTC.Add(-time.Duration(offset) * time.Second)
		local := candidate.In(zone)
		if local.Year() == year && local.Month() == month && local.Day() == day &&
			local.Hour() == hour && local.Minute() == minute && (earliest.IsZero() || candidate.Before(earliest)) {
			earliest = candidate
		}
	}
	return earliest, !earliest.IsZero()
}
