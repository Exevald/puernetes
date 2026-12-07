package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	catalog "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/catalog/domain"
	miniapp "github.com/Exevald/puernetes/internal/miniapp/app"
	polldomain "github.com/Exevald/puernetes/internal/poll/domain"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	sessiondomain "github.com/Exevald/puernetes/internal/sessions/domain"
)

type Catalog interface {
	ListItems(context.Context, int64, int64, string, bool, int) ([]domain.Item, error)
	GetItem(context.Context, int64, int64, string) (domain.Item, error)
	ListRecipes(context.Context, int64, int64, string) ([]domain.Recipe, error)
	RandomItem(context.Context, int64, int64, string) (catalog.RandomResult, error)
}

type Sessions interface {
	ListForMember(context.Context, int64, int64) ([]sessionapp.SessionView, error)
	CreateForMember(context.Context, int64, int64, string) (sessiondomain.Session, error)
	SetRSVP(context.Context, int64, int64, string, int64, sessiondomain.RSVP) (sessiondomain.Session, error)
	SelectTea(context.Context, int64, int64, string, string, int64) (sessiondomain.Session, error)
}

type Polls interface {
	List(context.Context, int64, int64) ([]polldomain.Poll, error)
	Vote(context.Context, int64, int64, string, int, int64) (polldomain.Poll, error)
	ListProposals(context.Context, int64, int64) ([]polldomain.Proposal, error)
	Propose(context.Context, int64, int64, string, string) (polldomain.Proposal, error)
}

type Server struct {
	auth          auth
	miniapp       *miniapp.Service
	catalog       Catalog
	sessions      Sessions
	polls         Polls
	allowedOrigin string
	staticDir     string
}

func (s *Server) SetStaticDir(path string) { s.staticDir = path }

func New(botToken, sessionSecret, allowedOrigin string, mini *miniapp.Service, teas Catalog, sessions Sessions, polls Polls, now func() time.Time) *Server {
	return &Server{auth: auth{botToken: botToken, secret: []byte(sessionSecret), now: now},
		miniapp: mini, catalog: teas, sessions: sessions, polls: polls, allowedOrigin: strings.TrimSuffix(allowedOrigin, "/")}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/telegram", s.login)
	mux.HandleFunc("GET /api/v1/workspaces", s.authenticated(s.workspaces))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/teas", s.authenticated(s.teas))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/teas/{teaID}", s.authenticated(s.tea))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/teas/{teaID}/recipes", s.authenticated(s.recipes))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/random", s.authenticated(s.random))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/sessions", s.authenticated(s.sessionsList))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/schedules", s.authenticated(s.schedules))
	mux.HandleFunc("POST /api/v1/workspaces/{workspaceID}/sessions", s.authenticated(s.createSession))
	mux.HandleFunc("POST /api/v1/workspaces/{workspaceID}/sessions/{sessionID}/participation", s.authenticated(s.participation))
	mux.HandleFunc("POST /api/v1/workspaces/{workspaceID}/sessions/{sessionID}/tea", s.authenticated(s.selectTea))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/polls", s.authenticated(s.pollList))
	mux.HandleFunc("POST /api/v1/workspaces/{workspaceID}/polls/{pollID}/vote", s.authenticated(s.pollVote))
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}/proposals", s.authenticated(s.proposalList))
	mux.HandleFunc("POST /api/v1/workspaces/{workspaceID}/proposals", s.authenticated(s.propose))
	if s.staticDir != "" {
		mux.Handle("/", http.FileServer(http.Dir(s.staticDir)))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if origin := r.Header.Get("Origin"); origin != "" && origin != s.allowedOrigin {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "Origin не разрешён")
			return
		}
		if r.Header.Get("Origin") == s.allowedOrigin {
			w.Header().Set("Access-Control-Allow-Origin", s.allowedOrigin)
			w.Header().Set("Vary", "Origin")
		}
		mux.ServeHTTP(w, r)
	})
}

type actor struct{ telegramID int64 }

func (s *Server) authenticated(next func(http.ResponseWriter, *http.Request, actor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		if !strings.HasPrefix(authorization, "Bearer ") {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Требуется авторизация")
			return
		}
		telegramID, err := s.auth.parse(strings.TrimPrefix(authorization, "Bearer "))
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Авторизация истекла")
			return
		}
		next(w, r, actor{telegramID: telegramID})
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		InitData string `json:"initData"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверный запрос")
		return
	}
	id, err := s.auth.validateInitData(input.InitData)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Неверные данные Telegram")
		return
	}
	workspaces, err := s.miniapp.Workspaces(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось проверить доступ")
		return
	}
	if len(workspaces) == 0 {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "Нет доступа к группам")
		return
	}
	token, err := s.auth.issue(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось создать сессию")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Token string `json:"token"`
	}{token})
}

func (s *Server) workspaces(w http.ResponseWriter, r *http.Request, a actor) {
	items, err := s.miniapp.Workspaces(r.Context(), a.telegramID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить группы")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) workspace(w http.ResponseWriter, r *http.Request, a actor) (miniapp.Workspace, bool) {
	item, err := s.miniapp.Workspace(r.Context(), a.telegramID, r.PathValue("workspaceID"))
	if errors.Is(err, miniapp.ErrNoAccess) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Группа не найдена")
		return item, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось проверить доступ")
		return item, false
	}
	return item, true
}

func (s *Server) teas(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	offset, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if r.URL.Query().Get("offset") == "" {
		offset = 0
		err = nil
	}
	if err != nil || offset < 0 || offset > 10000 {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Неверная страница")
		return
	}
	available := r.URL.Query().Get("availableOnly") == "true"
	items, err := s.catalog.ListItems(r.Context(), workspace.ChatID, a.telegramID,
		r.URL.Query().Get("query"), available, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить чай")
		return
	}
	result := make([]teaDTO, 0, len(items))
	for _, item := range items {
		result = append(result, teaResponse(item))
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) tea(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	item, err := s.catalog.GetItem(r.Context(), workspace.ChatID, a.telegramID, r.PathValue("teaID"))
	if errors.Is(err, catalog.ErrNotFound) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Чай не найден")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить чай")
		return
	}
	writeJSON(w, http.StatusOK, teaResponse(item))
}

func (s *Server) recipes(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	items, err := s.catalog.ListRecipes(r.Context(), workspace.ChatID, a.telegramID, r.PathValue("teaID"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось загрузить рецепты")
		return
	}
	result := make([]recipeDTO, 0, len(items))
	for _, item := range items {
		result = append(result, recipeDTO{ID: item.ID, Scope: item.Scope, WaterTempC: item.WaterTempC,
			MassMilligrams: item.MassMilligrams, VolumeML: item.VolumeML, Format: item.Format,
			InfusionSeconds: item.InfusionSeconds, Notes: item.Notes})
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) random(w http.ResponseWriter, r *http.Request, a actor) {
	workspace, ok := s.workspace(w, r, a)
	if !ok {
		return
	}
	result, err := s.catalog.RandomItem(r.Context(), workspace.ChatID, a.telegramID, r.URL.Query().Get("category"))
	if errors.Is(err, catalog.ErrNoEligible) {
		writeError(w, http.StatusNotFound, "NO_ELIGIBLE_TEA", "Доступных чаёв нет")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Не удалось выбрать чай")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Item          teaDTO `json:"item"`
		EligibleCount int    `json:"eligibleCount"`
	}{teaResponse(result.Item), result.EligibleCount})
}

type teaDTO struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Category    string        `json:"category"`
	Status      domain.Status `json:"status"`
	Version     int64         `json:"version"`
	Tags        []string      `json:"tags"`
	Description string        `json:"description"`
}

type recipeDTO struct {
	ID              string             `json:"id"`
	Scope           domain.RecipeScope `json:"scope"`
	WaterTempC      int                `json:"waterTempC"`
	MassMilligrams  int                `json:"massMilligrams"`
	VolumeML        int                `json:"volumeML"`
	Format          string             `json:"format"`
	InfusionSeconds []int              `json:"infusionSeconds"`
	Notes           string             `json:"notes"`
}

func teaResponse(item domain.Item) teaDTO {
	return teaDTO{ID: item.ID, Name: item.Name, Category: item.Category, Status: item.Status,
		Version: item.Version, Tags: item.Tags, Description: item.Description}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{code, message})
}
