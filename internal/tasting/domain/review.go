package domain

import (
	"errors"
	"strings"
	"time"
)

var ErrScore = errors.New("score must be between 1 and 5")
var ErrNotes = errors.New("invalid tasting notes")

var noteNames = map[string]bool{
	"ореховый": true, "шоколадный": true, "цветочный": true, "фруктовый": true,
	"дымный": true, "древесный": true, "сладкий": true, "пряный": true,
	"травяной": true, "минеральный": true,
}

func ValidScore(score int) bool { return score >= 1 && score <= 5 }

func CanRate(status string, readyAt, completedAt *time.Time, now time.Time) bool {
	start := readyAt
	if status == "COMPLETED" {
		start = completedAt
	} else if status != "READY" {
		return false
	}
	return start != nil && !now.Before(*start) && now.Before(start.Add(7*24*time.Hour))
}

func Notes(text string, tags []string) (normalizedText string, normalizedTags []string, err error) {
	text = strings.TrimSpace(text)
	if len([]rune(text)) > 500 || len(tags) > 5 {
		return "", nil, ErrNotes
	}
	seen := make(map[string]bool, len(tags))
	for i, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if strings.HasPrefix(tag, "#") {
			tag = strings.TrimPrefix(tag, "#")
		} else if !noteNames[tag] {
			return "", nil, ErrNotes
		}
		if len([]rune(tag)) > 30 || tag == "" || seen[tag] {
			return "", nil, ErrNotes
		}
		tags[i] = tag
		seen[tag] = true
	}
	return text, tags, nil
}
