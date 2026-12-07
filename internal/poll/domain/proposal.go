package domain

import (
	"errors"
	"strings"
)

var ErrInvalidProposal = errors.New("invalid tea proposal")

type Proposal struct {
	ID, WorkspaceID, ProposerID, TeaID, Title, Status, SelectedSessionID string
	ChatID, ThreadID                                                     int64
	Version                                                              int64
	Votes                                                                int
}

func (p Proposal) Validate() error {
	if strings.TrimSpace(p.Title) == "" || len([]rune(p.Title)) > 80 {
		return ErrInvalidProposal
	}
	return nil
}
