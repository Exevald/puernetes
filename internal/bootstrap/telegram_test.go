package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Exevald/puernetes/internal/adapters/telegram"
	identity "github.com/Exevald/puernetes/internal/identity/app"
)

func TestCallbackAcknowledgement(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottest-token/answerCallbackQuery" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		calls.Add(1)
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()
	client := telegram.NewClient("test-token", server.Client(), server.URL)
	acknowledge(context.Background(), client, identity.Result{CallbackID: "callback-1", CallbackText: "Готово"}, slog.Default())
	acknowledge(context.Background(), client, identity.Result{}, slog.Default())
	if got := calls.Load(); got != 1 {
		t.Fatalf("callback acknowledged %d times", got)
	}
}
