package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	pollapp "github.com/Exevald/puernetes/internal/poll/app"
	"github.com/Exevald/puernetes/internal/poll/domain"
)

type pollOptionDTO struct {
	Position int     `json:"position"`
	Title    string  `json:"title"`
	TeaID    *string `json:"teaID"`
	Votes    int     `json:"votes"`
}

type pollDTO struct {
	ID             string          `json:"id"`
	Status         string          `json:"status"`
	ClosesAt       time.Time       `json:"closesAt"`
	Version        int64           `json:"version"`
	WinnerPosition *int            `json:"winnerPosition"`
	Options        []pollOptionDTO `json:"options"`
}

func pollResponse(p domain.Poll) pollDTO {
	result := pollDTO{ID: p.ID, Status: p.Status, ClosesAt: p.ClosesAt, Version: p.Version,
		Options: make([]pollOptionDTO, 0, len(p.Options))}
	if p.Winner > 0 {
		result.WinnerPosition = &p.Winner
	}
	for _, option := range p.Options {
		item := pollOptionDTO{Position: option.Position, Title: option.Title, Votes: option.Votes}
		if option.TeaID != "" {
			item.TeaID = &option.TeaID
		}
		result.Options = append(result.Options, item)
	}
	return result
}

func (s *Server) pollList(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	items, err := s.polls.List(r.Context(), workspace.ChatID, a.telegramID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить голосования")
		return
	}
	result := make([]pollDTO, 0, len(items))
	for _, item := range items {
		result = append(result, pollResponse(item))
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) pollVote(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	if !mutationKey(w, r) {
		return
	}
	version, ok := expectedVersion(w, r)
	if !ok {
		return
	}
	var input struct {
		Position int `json:"position"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный запрос")
		return
	}
	poll, err := s.polls.Vote(r.Context(), workspace.ChatID, a.telegramID, r.PathValue("pollID"), input.Position, version)
	switch {
	case errors.Is(err, pollapp.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Голосование не найдено")
	case errors.Is(err, pollapp.ErrConflict):
		writeError(w, http.StatusConflict, "CONFLICT", "Голосование изменилось")
	case errors.Is(err, domain.ErrClosed):
		writeError(w, http.StatusConflict, "CLOSED", "Голосование закрыто")
	case errors.Is(err, domain.ErrChoice):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Вариант не найден")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось учесть голос")
	default:
		writeJSON(w, http.StatusOK, pollResponse(poll))
	}
}

type proposalDTO struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Votes   int    `json:"votes"`
	Version int64  `json:"version"`
	TeaID   string `json:"teaID,omitempty"`
}

func proposalResponse(p domain.Proposal) proposalDTO {
	return proposalDTO{ID: p.ID, Title: p.Title, Votes: p.Votes, Version: p.Version, TeaID: p.TeaID}
}

func (s *Server) proposalList(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	items, err := s.polls.ListProposals(r.Context(), workspace.ChatID, a.telegramID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить предложения")
		return
	}
	result := make([]proposalDTO, 0, len(items))
	for _, item := range items {
		result = append(result, proposalResponse(item))
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) propose(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	if !mutationKey(w, r) {
		return
	}
	var input struct {
		Title     string `json:"title"`
		TeaItemID string `json:"teaItemID"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный запрос")
		return
	}
	p, err := s.polls.Propose(r.Context(), workspace.ChatID, a.telegramID, input.Title, input.TeaItemID)
	switch {
	case errors.Is(err, domain.ErrInvalidProposal):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверное название чая")
	case errors.Is(err, pollapp.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Чай не найден")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось добавить предложение")
	default:
		writeJSON(w, http.StatusCreated, proposalResponse(p))
	}
}
