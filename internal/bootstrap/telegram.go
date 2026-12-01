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
)

func Webhook(secret string, service *identity.Service, client *telegram.Client, log *slog.Logger) http.Handler {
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
		result, err := service.Process(r.Context(), update)
		if err != nil {
			log.Error("processing Telegram update failed", "operation", "webhook_update", "error", err)
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		acknowledge(r.Context(), client, result, log)
		w.WriteHeader(http.StatusOK)
	})
}

func Poll(ctx context.Context, service *identity.Service, client *telegram.Client, log *slog.Logger) {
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
			result, err := service.Process(ctx, update)
			if err != nil {
				log.Error("processing Telegram update failed", "operation", "poll_update", "error", err)
				pause(ctx, time.Second)
				break
			}
			acknowledge(ctx, client, result, log)
			offset = update.UpdateID + 1
		}
	}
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
