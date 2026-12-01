package app

import (
	"strconv"
	"strings"
	"time"
)

const (
	timerWater         = "water"
	timerCancel        = "cancel"
	commandTimer       = "/timer"
	commandNotify      = "/notify"
	commandQuiet       = "/quiet"
	commandTimerPreset = "/timerpreset"
)

type TimerAction struct {
	Kind     string
	Duration time.Duration
	Cancel   bool
}

func ParseDuration(value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < time.Second || d > 24*time.Hour {
		return 0, ErrSyntax
	}
	return d, nil
}

func ParseTimer(value string) (TimerAction, error) {
	parts := strings.Fields(value)
	if len(parts) == 1 {
		d, err := ParseDuration(parts[0])
		return TimerAction{Kind: timerWater, Duration: d}, err
	}
	if len(parts) != 2 {
		return TimerAction{}, ErrSyntax
	}
	if parts[0] == timerCancel {
		if !timerKind(parts[1]) {
			return TimerAction{}, ErrSyntax
		}
		return TimerAction{Kind: parts[1], Cancel: true}, nil
	}
	if !timerKind(parts[0]) {
		return TimerAction{}, ErrSyntax
	}
	d, err := ParseDuration(parts[1])
	return TimerAction{Kind: parts[0], Duration: d}, err
}

func timerKind(kind string) bool { return kind == timerWater || kind == "brew" || kind == "pour" }

func ParseQuiet(value string) (enabled bool, start, end int, err error) {
	if value == offValue {
		return false, 0, 0, nil
	}
	parts := strings.Split(value, "-")
	if len(parts) != 2 {
		return false, 0, 0, ErrSyntax
	}
	start, err = parseMinute(parts[0])
	if err != nil {
		return false, 0, 0, err
	}
	end, err = parseMinute(parts[1])
	if err != nil || start == end {
		return false, 0, 0, ErrSyntax
	}
	return true, start, end, nil
}

func parseMinute(value string) (int, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, ErrSyntax
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, ErrSyntax
	}
	return h*60 + m, nil
}

func IsQuiet(now time.Time, zone *time.Location, settings GroupSettings) bool {
	if !settings.QuietEnabled {
		return false
	}
	local := now.In(zone)
	minute := local.Hour()*60 + local.Minute()
	if settings.QuietStartMinute < settings.QuietEndMinute {
		return minute >= settings.QuietStartMinute && minute < settings.QuietEndMinute
	}
	return minute >= settings.QuietStartMinute || minute < settings.QuietEndMinute
}
