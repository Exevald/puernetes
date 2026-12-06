package bootstrap

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/telegram"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
)

func Webhook(secret string, service *identity.Service, client *telegram.Client, log *slog.Logger, metrics *Metrics, sessions ...*sessionapp.Service) http.Handler {
	return WebhookWithHandlers(secret, service, client, log, metrics, sessionHandlers(sessions)...)
}

type UpdateHandler struct {
	Handles func(identity.Update) bool
	Process func(context.Context, identity.Update) (identity.Result, error)
}

func sessionHandlers(sessions []*sessionapp.Service) []UpdateHandler {
	if len(sessions) == 0 || sessions[0] == nil {
		return nil
	}
	return []UpdateHandler{{Handles: sessionapp.Handles, Process: sessions[0].Process}}
}

func WebhookWithHandlers(secret string, service *identity.Service, client *telegram.Client, log *slog.Logger, metrics *Metrics, handlers ...UpdateHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Telegram-Bot-Api-Secret-Token")), []byte(secret)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body := http.MaxBytesReader(w, r.Body, 1<<20)
		defer body.Close()
		data, err := io.ReadAll(body)
		if err != nil {
			http.Error(w, "invalid body", http.StatusRequestEntityTooLarge)
			return
		}
		var update telegram.Update
		if err := json.Unmarshal(data, &update); err != nil || update.UpdateID <= 0 {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		started := time.Now()
		result, err := processTelegramUpdate(r.Context(), service, handlers, update)
		defer func() { metrics.RecordUpdate(messageTime(update), update.Callback != nil, time.Since(started), err) }()
		if err != nil {
			log.Error("processing Telegram update failed", "operation", "webhook_update", "correlation_id", update.UpdateID, "error", err)
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		acknowledge(r.Context(), client, result, log)
		w.WriteHeader(http.StatusOK)
	})
}

func Poll(ctx context.Context, service *identity.Service, client *telegram.Client, log *slog.Logger, metrics *Metrics, sessions ...*sessionapp.Service) {
	PollWithHandlers(ctx, service, client, log, metrics, sessionHandlers(sessions)...)
}

func PollWithHandlers(ctx context.Context, service *identity.Service, client *telegram.Client, log *slog.Logger, metrics *Metrics, handlers ...UpdateHandler) {
	var offset int64
	for ctx.Err() == nil {
		updates, err := client.GetUpdates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Warn("Telegram polling failed", "operation", "get_updates", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		for _, update := range updates {
			started := time.Now()
			result, err := processTelegramUpdate(ctx, service, handlers, update)
			if err != nil {
				metrics.RecordUpdate(messageTime(update), update.Callback != nil, time.Since(started), err)
				log.Error("processing Telegram update failed", "operation", "poll_update", "correlation_id", update.UpdateID, "error", err)
				pause(ctx, time.Second)
				break
			}
			acknowledge(ctx, client, result, log)
			metrics.RecordUpdate(messageTime(update), update.Callback != nil, time.Since(started), nil)
			offset = update.UpdateID + 1
		}
	}
}

func messageTime(update telegram.Update) int64 {
	if update.Message != nil {
		return update.Message.Date
	}
	return 0
}

func processTelegramUpdate(ctx context.Context, identityService *identity.Service, handlers []UpdateHandler, update telegram.Update) (identity.Result, error) {
	for _, handler := range handlers {
		if handler.Handles(update) {
			return handler.Process(ctx, update)
		}
	}
	return identityService.Process(ctx, update)
}

func acknowledge(ctx context.Context, client *telegram.Client, result identity.Result, log *slog.Logger) {
	if result.CallbackID == "" {
		return
	}
	ackCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := client.AnswerCallback(ackCtx, result.CallbackID, result.CallbackText); err != nil && !errors.Is(err, context.Canceled) {
		log.Warn("Telegram callback acknowledgement failed", "operation", "callback_ack", "error", err)
	}
}

func pause(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
