package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
)

type sessionDTO struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	TeaItemID string        `json:"teaItemID,omitempty"`
	Status    domain.Status `json:"status"`
	Version   int64         `json:"version"`
	PlannedAt *time.Time    `json:"plannedAt,omitempty"`
	RSVP      domain.RSVP   `json:"rsvp,omitempty"`
	Capacity  *int          `json:"capacity,omitempty"`
	CanManage bool          `json:"canManage"`
}

func sessionResponse(view sessionapp.SessionView) sessionDTO {
	session := view.Session
	return sessionDTO{ID: session.ID, Title: session.Title, TeaItemID: session.TeaItemID,
		Status: session.Status, Version: session.Version, PlannedAt: session.PlannedAt,
		RSVP: view.Participation.RSVP, Capacity: session.Capacity, CanManage: view.CanManage}
}

func (s *Server) sessionsList(w http.ResponseWriter, r *http.Request, a actor) {
	s.listSessions(w, r, a, false)
}

func (s *Server) schedules(w http.ResponseWriter, r *http.Request, a actor) {
	s.listSessions(w, r, a, true)
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request, a actor, scheduledOnly bool) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	views, err := s.sessions.ListForMember(r.Context(), workspace.ChatID, a.telegramID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить чаепития")
		return
	}
	items := make([]sessionDTO, 0, len(views))
	for _, view := range views {
		if scheduledOnly != (view.Session.Status == domain.Planned) {
			continue
		}
		items = append(items, sessionResponse(view))
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	if !mutationKey(w, r) {
		return
	}
	var input struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный запрос")
		return
	}
	session, err := s.sessions.CreateForMember(r.Context(), workspace.ChatID, a.telegramID, input.Title)
	if errors.Is(err, sessionapp.ErrConflict) {
		writeError(w, http.StatusConflict, "CONFLICT", "Активное чаепитие уже есть")
		return
	}
	if errors.Is(err, sessionapp.ErrSyntax) {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Название слишком длинное")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось создать чаепитие")
		return
	}
	writeJSON(w, http.StatusCreated, sessionResponse(sessionapp.SessionView{Session: session}))
}

func (s *Server) participation(w http.ResponseWriter, r *http.Request, a actor) {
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
		Status string `json:"status"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный запрос")
		return
	}
	target := domain.RSVP(input.Status)
	if input.Status == "NONE" {
		target = ""
	}
	session, err := s.sessions.SetRSVP(r.Context(), workspace.ChatID, a.telegramID, r.PathValue("sessionID"), version, target)
	switch {
	case errors.Is(err, sessionapp.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Чаепитие не найдено")
	case errors.Is(err, sessionapp.ErrConflict):
		writeError(w, http.StatusConflict, "CONFLICT", "Карточка изменилась")
	case errors.Is(err, domain.ErrCapacity):
		writeError(w, http.StatusConflict, "CAPACITY", "Свободных мест нет")
	case errors.Is(err, domain.ErrTransition):
		writeError(w, http.StatusConflict, "CLOSED", "Чаепитие закрыто")
	case errors.Is(err, sessionapp.ErrSyntax):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный ответ")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось обновить бронь")
	default:
		writeJSON(w, http.StatusOK, sessionResponse(sessionapp.SessionView{Session: session, Participation: sessionapp.Participation{RSVP: target}}))
	}
}

func (s *Server) selectTea(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok || !mutationKey(w, r) {
		return
	}
	version, ok := expectedVersion(w, r)
	if !ok {
		return
	}
	var input struct {
		TeaID string `json:"teaID"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный запрос")
		return
	}
	session, err := s.sessions.SelectTea(r.Context(), workspace.ChatID, a.telegramID,
		r.PathValue("sessionID"), input.TeaID, version)
	switch {
	case errors.Is(err, sessionapp.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Чаепитие или чай не найден")
	case errors.Is(err, sessionapp.ErrForbidden):
		writeError(w, http.StatusForbidden, "FORBIDDEN", "Выбор доступен мастеру или администратору")
	case errors.Is(err, sessionapp.ErrConflict):
		writeError(w, http.StatusConflict, "CONFLICT", "Карточка изменилась")
	case errors.Is(err, domain.ErrTransition):
		writeError(w, http.StatusConflict, "CLOSED", "Чаепитие закрыто")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось выбрать чай")
	default:
		writeJSON(w, http.StatusOK, sessionResponse(sessionapp.SessionView{Session: session}))
	}
}

func mutationKey(w http.ResponseWriter, r *http.Request) bool {
	key := r.Header.Get("Idempotency-Key")
	if len(key) < 16 || len(key) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Нужен Idempotency-Key")
		return false
	}
	return true
}

func expectedVersion(w http.ResponseWriter, r *http.Request) (int64, bool) {
	text := strings.Trim(r.Header.Get("If-Match"), `"`)
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil || value < 1 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Нужен If-Match с версией")
		return 0, false
	}
	return value, true
}
