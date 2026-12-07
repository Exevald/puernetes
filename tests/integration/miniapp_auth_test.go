//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	"github.com/Exevald/puernetes/internal/adapters/httpapi"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	miniapp "github.com/Exevald/puernetes/internal/miniapp/app"
	pollapp "github.com/Exevald/puernetes/internal/poll/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

//nolint:gocyclo // One database lifecycle verifies authentication, scope, mutation and outbox together.
func TestMiniAppAuthAndWorkspaceIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("miniapp_test"),
		postgres.WithUsername("miniapp_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := puernetes.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	identityService := identity.New(adapterpostgres.NewIdentityStore(pool), 777,
		map[int64]int64{-2001: 11, -2002: 22}, "Europe/Moscow")
	if err := identityService.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	catalog := catalogapp.New(adapterpostgres.NewCatalogStore(pool), 777, time.Now)
	observe := identity.Update{UpdateID: 1, Message: &identity.Message{
		From: &identity.User{ID: 11, FirstName: testAdminName}, Chat: identity.Chat{ID: -2001, Type: groupType}, Text: "/stock"}}
	if _, err := catalog.Process(ctx, observe); err != nil {
		t.Fatal(err)
	}
	item, err := catalog.CreateItem(ctx, -2001, 11, testAdminName, domain.Details{Name: "Тестовый чай", Category: "шу"})
	if err != nil {
		t.Fatal(err)
	}
	var workspaceID string
	if err := pool.QueryRow(ctx, `SELECT id FROM workspace WHERE tg_chat_id=-2001`).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	var foreignID string
	if err := pool.QueryRow(ctx, `SELECT id FROM workspace WHERE tg_chat_id=-2002`).Scan(&foreignID); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	server := httpapi.New("777:test", strings.Repeat("s", 32), "https://example.test",
		miniapp.New(adapterpostgres.NewMiniAppStore(pool)), catalog,
		sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, func() time.Time { return now }),
		pollapp.New(adapterpostgres.NewPollStore(pool), 777, func() time.Time { return now }),
		func() time.Time { return now })
	handler := server.Handler()
	initData := signedMiniAppData("777:test", 11, now)
	loginBody, err := json.Marshal(map[string]string{"initData": initData})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/telegram", bytes.NewReader(loginBody))
	request.Header.Set("Origin", "https://example.test")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("login: %d %s", response.Code, response.Body.String())
	}
	var login struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &login); err != nil || login.Token == "" {
		t.Fatalf("token: %v", err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
		req.Header.Set("Authorization", "Bearer "+login.Token)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	if resp := get("/api/v1/workspaces"); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), workspaceID) || strings.Contains(resp.Body.String(), foreignID) {
		t.Fatalf("workspaces: %d %s", resp.Code, resp.Body.String())
	}
	if resp := get("/api/v1/workspaces/" + workspaceID + "/teas"); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), item.ID) {
		t.Fatalf("teas: %d %s", resp.Code, resp.Body.String())
	}
	if resp := get("/api/v1/workspaces/" + foreignID + "/teas"); resp.Code != http.StatusNotFound {
		t.Fatalf("foreign workspace: %d %s", resp.Code, resp.Body.String())
	}
	status := identity.Update{UpdateID: 2, Message: &identity.Message{
		From: &identity.User{ID: 11, FirstName: testAdminName}, Chat: identity.Chat{ID: -2001, Type: groupType},
		Text: "/teastatus " + item.ID + " available"}}
	if _, err := catalog.Process(ctx, status); err != nil {
		t.Fatal(err)
	}
	post := func(path, body string, version int64) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+login.Token)
		req.Header.Set("Idempotency-Key", "test-request-key-123456")
		if version > 0 {
			req.Header.Set("If-Match", fmt.Sprintf("\"%d\"", version))
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	create := post("/api/v1/workspaces/"+workspaceID+"/sessions", `{"title":"Встреча"}`, 0)
	if create.Code != http.StatusCreated {
		t.Fatalf("create session: %d %s", create.Code, create.Body.String())
	}
	var created struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/workspaces/" + workspaceID + "/sessions/" + created.ID + "/tea"
	selection := post(path, fmt.Sprintf(`{"teaID":%q}`, item.ID), created.Version)
	if selection.Code != http.StatusOK || !strings.Contains(selection.Body.String(), item.ID) {
		t.Fatalf("select tea: %d %s", selection.Code, selection.Body.String())
	}
	if resp := post(path, fmt.Sprintf(`{"teaID":%q}`, item.ID), created.Version); resp.Code != http.StatusConflict {
		t.Fatalf("stale selection: %d %s", resp.Code, resp.Body.String())
	}
	if resp := post("/api/v1/workspaces/"+foreignID+"/sessions/"+created.ID+"/tea",
		fmt.Sprintf(`{"teaID":%q}`, item.ID), created.Version+1); resp.Code != http.StatusNotFound {
		t.Fatalf("foreign selection: %d %s", resp.Code, resp.Body.String())
	}
	var teaEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE type='TeaSelected' AND aggregate_id=$1`, created.ID).Scan(&teaEvents); err != nil || teaEvents != 1 {
		t.Fatalf("selection event: %d %v", teaEvents, err)
	}
	bad := httptest.NewRequest(http.MethodPost, "/api/v1/auth/telegram", bytes.NewReader([]byte(`{"initData":"tampered"}`)))
	badResponse := httptest.NewRecorder()
	handler.ServeHTTP(badResponse, bad)
	if badResponse.Code != http.StatusUnauthorized {
		t.Fatalf("invalid initData: %d", badResponse.Code)
	}
}

func signedMiniAppData(token string, userID int64, now time.Time) string {
	user := fmt.Sprintf(`{"id":%d}`, userID)
	data := fmt.Sprintf("auth_date=%d\nuser=%s", now.Unix(), user)
	key := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = key.Write([]byte(token))
	mac := hmac.New(sha256.New, key.Sum(nil))
	_, _ = mac.Write([]byte(data))
	return fmt.Sprintf("auth_date=%d&user=%s&hash=%s", now.Unix(), url.QueryEscape(user), hex.EncodeToString(mac.Sum(nil)))
}
