package app

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Exevald/puernetes/internal/sessions/domain"
)

var ErrSyntax = errors.New("invalid command syntax")

const commandShu = "/shu"
const commandTea = "/tea"
const shuTeaName = "Шу пуэр"

var relativeTime = regexp.MustCompile(`(?i)^(.*?)\s+через\s+([0-9]{1,4})\s+минут(?:у|ы)?$`)

type CreateSpec struct {
	Title     string
	TeaType   string
	PlannedAt *time.Time
	Status    domain.Status
}

func Command(text string) string {
	words := strings.Fields(text)
	if len(words) == 0 || !strings.HasPrefix(words[0], "/") {
		return ""
	}
	return strings.SplitN(words[0], "@", 2)[0]
}

func arguments(text string) string {
	words := strings.SplitN(strings.TrimSpace(text), " ", 2)
	if len(words) < 2 {
		return ""
	}
	return strings.TrimSpace(words[1])
}

func ParseCreate(text string, now time.Time, zone *time.Location) (CreateSpec, error) {
	cmd := Command(text)
	if cmd != commandTea && cmd != commandShu {
		return CreateSpec{}, ErrSyntax
	}
	arg := arguments(text)
	spec := CreateSpec{Status: domain.Preparing}
	if cmd == commandShu {
		spec.TeaType = shuTeaName
		spec.Title = shuTeaName
	}
	if after, ok := strings.CutPrefix(arg, "в "); ok {
		when, err := ParseLocalTime(strings.TrimSpace(after), now, zone)
		if err != nil {
			return CreateSpec{}, err
		}
		spec.PlannedAt = &when
		spec.Status = domain.Planned
	} else {
		var err error
		spec, err = parseUntimedOrRelative(cmd, arg, now, spec)
		if err != nil {
			return CreateSpec{}, err
		}
	}
	if len([]rune(spec.Title)) > 80 {
		return CreateSpec{}, ErrSyntax
	}
	return spec, nil
}

func parseUntimedOrRelative(cmd, arg string, now time.Time, spec CreateSpec) (CreateSpec, error) {
	parts := relativeTime.FindStringSubmatch(arg)
	if parts == nil {
		if cmd == commandTea {
			spec.Title = arg
		}
		return spec, nil
	}
	minutes, err := strconv.Atoi(parts[2])
	if err != nil || minutes < 1 || minutes > 1440 {
		return CreateSpec{}, ErrSyntax
	}
	when := now.Add(time.Duration(minutes) * time.Minute).UTC()
	spec.PlannedAt, spec.Status = &when, domain.Planned
	if cmd == commandTea {
		spec.Title = strings.TrimSpace(parts[1])
	}
	return spec, nil
}

func ParseLocalTime(value string, now time.Time, zone *time.Location) (time.Time, error) {
	const clock = "15:04"
	const dateClock = "2006-01-02 15:04"
	localNow := now.In(zone)
	var parsed time.Time
	var err error
	if len(value) == 5 {
		parsed, err = time.ParseInLocation(clock, value, zone)
		if err != nil {
			return time.Time{}, ErrSyntax
		}
		parsed = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), parsed.Hour(), parsed.Minute(), 0, 0, zone)
	} else {
		parsed, err = time.ParseInLocation(dateClock, value, zone)
		if err != nil {
			return time.Time{}, ErrSyntax
		}
	}
	if parsed.Format(func() string {
		if len(value) == 5 {
			return clock
		}
		return dateClock
	}()) != value || !parsed.After(now) {
		return time.Time{}, ErrSyntax
	}
	for _, other := range []time.Time{parsed.Add(-time.Hour), parsed.Add(time.Hour)} {
		if other.In(zone).Format(dateClock) == parsed.In(zone).Format(dateClock) {
			return time.Time{}, ErrSyntax
		}
	}
	return parsed.UTC(), nil
}

func ParseCapacity(value string) (*int, error) {
	if value == offValue {
		return nil, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 1000 {
		return nil, ErrSyntax
	}
	return &n, nil
}
