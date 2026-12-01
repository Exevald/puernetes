package telegram_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Exevald/puernetes/internal/adapters/telegram"
)

func TestClientContracts(t *testing.T) {
	var lastMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = strings.TrimPrefix(r.URL.Path, "/bottest-token/")
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if lastMethod == "getUpdates" {
			var request struct {
				Offset int64 `json:"offset"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Offset != 42 {
				t.Errorf("unexpected getUpdates request: %+v, %v", request, err)
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":42}]}`))
			return
		}
		if lastMethod == "getChatMember" {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"status":"left"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()
	client := telegram.NewClient("test-token", server.Client(), server.URL)
	if err := client.SendMessage(context.Background(), telegram.SendMessageRequest{ChatID: -1001, Text: "Привет"}); err != nil || lastMethod != "sendMessage" {
		t.Fatalf("sendMessage: %v, method %q", err, lastMethod)
	}
	if err := client.EditMessage(context.Background(), telegram.EditMessageRequest{ChatID: -1001, MessageID: 1, Text: "Новое"}); err != nil || lastMethod != "editMessageText" {
		t.Fatalf("editMessageText: %v, method %q", err, lastMethod)
	}
	if err := client.AnswerCallback(context.Background(), "callback", "Готово"); err != nil || lastMethod != "answerCallbackQuery" {
		t.Fatalf("answerCallbackQuery: %v, method %q", err, lastMethod)
	}
	updates, err := client.GetUpdates(context.Background(), 42)
	if err != nil || len(updates) != 1 || updates[0].UpdateID != 42 {
		t.Fatalf("getUpdates: %+v, %v", updates, err)
	}
	status, err := client.GetChatMember(context.Background(), -1001, 99)
	if err != nil || status != "left" {
		t.Fatalf("getChatMember: %q, %v", status, err)
	}
}

func TestClientErrorsAndLimits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bottest-token/sendMessage":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"parameters":{"retry_after":3}}`))
		case "/bottest-token/answerCallbackQuery":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":403}`))
		default:
			_, _ = w.Write([]byte(`broken`))
		}
	}))
	defer server.Close()
	client := telegram.NewClient("test-token", server.Client(), server.URL)
	err := client.SendMessage(context.Background(), telegram.SendMessageRequest{ChatID: 1, Text: "x"})
	var apiErr *telegram.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != 429 || apiErr.RetryAfter != 3 {
		t.Fatalf("429 parsed incorrectly: %v", err)
	}
	if err := client.AnswerCallback(context.Background(), "cb", ""); !errors.As(err, &apiErr) || apiErr.Code != 403 {
		t.Fatalf("403 parsed incorrectly: %v", err)
	}
	if _, err := client.GetMe(context.Background()); err == nil || strings.Contains(err.Error(), "test-token") {
		t.Fatalf("malformed response exposed token or passed: %v", err)
	}
	for _, req := range []telegram.SendMessageRequest{
		{ChatID: 1, Text: strings.Repeat("x", telegram.MaxMessageBytes+1)},
		{ChatID: 1, Text: "x", ReplyMarkup: &telegram.Markup{InlineKeyboard: [][]telegram.Button{{{Text: "x", Data: ""}}}}},
		{ChatID: 1, Text: "x", ReplyMarkup: &telegram.Markup{InlineKeyboard: [][]telegram.Button{{{Text: "x", Data: strings.Repeat("a", 65)}}}}},
	} {
		if err := client.SendMessage(context.Background(), req); err == nil {
			t.Fatalf("invalid message accepted: %+v", req)
		}
	}
}
