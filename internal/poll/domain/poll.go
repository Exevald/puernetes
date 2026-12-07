package domain

import (
	"errors"
	"strings"
	"time"
)

var ErrInvalidPoll = errors.New("invalid tea poll")
var ErrClosed = errors.New("tea poll is closed")
var ErrChoice = errors.New("invalid tea poll choice")

const OpenStatus = "OPEN"
const ClosedStatus = "CLOSED"

type Option struct {
	Position int
	Title    string
	TeaID    string
	Votes    int
}

type Poll struct {
	ID, WorkspaceID, CreatorID string
	ChatID, ThreadID           int64
	Status                     string
	ClosesAt                   time.Time
	ClosedAt                   *time.Time
	Winner                     int
	Version                    int64
	MessageID                  int64
	AppliedVersion             int64
	Options                    []Option
}

func ValidateOptions(options []Option) error {
	if len(options) < 2 || len(options) > 8 {
		return ErrInvalidPoll
	}
	seen := make(map[string]bool, len(options))
	for i, option := range options {
		name := strings.TrimSpace(option.Title)
		key := strings.ToLower(name)
		if name == "" || len([]rune(name)) > 80 || seen[key] || option.Position != i+1 {
			return ErrInvalidPoll
		}
		seen[key] = true
	}
	return nil
}

func (p *Poll) CanVote(now time.Time, position int) error {
	if p.Status != OpenStatus || !now.Before(p.ClosesAt) {
		return ErrClosed
	}
	if position < 1 || position > len(p.Options) {
		return ErrChoice
	}
	return nil
}

func (p *Poll) Close(now time.Time) bool {
	if p.Status != OpenStatus || now.Before(p.ClosesAt) {
		return false
	}
	p.Status = ClosedStatus
	p.ClosedAt = &now
	p.Version++
	best, ties := 0, 0
	for _, option := range p.Options {
		if option.Votes > best {
			best, ties, p.Winner = option.Votes, 1, option.Position
		} else if option.Votes == best && best > 0 {
			ties++
		}
	}
	if best == 0 || ties > 1 {
		p.Winner = 0
	}
	return true
}

func (p *Poll) Tied() []int {
	best := 0
	for _, option := range p.Options {
		best = max(best, option.Votes)
	}
	if best == 0 {
		return nil
	}
	var positions []int
	for _, option := range p.Options {
		if option.Votes == best {
			positions = append(positions, option.Position)
		}
	}
	if len(positions) < 2 {
		return nil
	}
	return positions
}

func (p *Poll) Resolve(position int) error {
	if p.Status != ClosedStatus || p.Winner != 0 {
		return ErrChoice
	}
	for _, tied := range p.Tied() {
		if tied == position {
			p.Winner = position
			p.Version++
			return nil
		}
	}
	return ErrChoice
}
