package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const queueMetricsQuery = `SELECT
	(SELECT count(*) FROM outbox_event WHERE status IN ('PENDING','LEASED')),
	(SELECT count(*) FROM timer_job WHERE status IN ('PENDING','LEASED')),
	(SELECT count(*) FROM notification_delivery WHERE status IN ('PENDING','LEASED')),
	(SELECT count(*) FROM timer_job WHERE status='FAILED'),
	COALESCE((SELECT EXTRACT(EPOCH FROM now()-min(due_at)) FROM timer_job WHERE status IN ('PENDING','LEASED') AND due_at<now()),0)::float8`

type Metrics struct {
	updates, updateErrors, callbackCount, callbackLatencyNS           atomic.Uint64
	telegramCalls, telegramErrors, messageLagCount, messageLagSeconds atomic.Uint64
}

func (m *Metrics) RecordUpdate(updateTime int64, callback bool, latency time.Duration, err error) {
	m.updates.Add(1)
	if err != nil {
		m.updateErrors.Add(1)
	}
	if callback {
		m.callbackCount.Add(1)
		m.callbackLatencyNS.Add(uint64(max(latency, 0)))
	}
	if updateTime > 0 {
		lag := time.Now().Unix() - updateTime
		if lag >= 0 && lag < 86400 {
			m.messageLagCount.Add(1)
			m.messageLagSeconds.Add(uint64(lag))
		}
	}
}

func (m *Metrics) RecordTelegramCall(success bool) {
	m.telegramCalls.Add(1)
	if !success {
		m.telegramErrors.Add(1)
	}
}

func (m *Metrics) Handler(pool *pgxpool.Pool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var outbox, jobs, notifications, failed int64
		var oldest float64
		if err := pool.QueryRow(ctx, queueMetricsQuery).Scan(&outbox, &jobs, &notifications, &failed, &oldest); err != nil {
			http.Error(w, "metrics unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = fmt.Fprintf(w, "puerbot_updates_total %d\npuerbot_update_errors_total %d\n"+
			"puerbot_callback_ack_count %d\npuerbot_callback_ack_seconds_sum %g\n"+
			"puerbot_message_lag_count %d\npuerbot_message_lag_seconds_sum %d\n"+
			"puerbot_telegram_calls_total %d\npuerbot_telegram_errors_total %d\n"+
			"puerbot_outbox_pending %d\npuerbot_timer_pending %d\npuerbot_notification_pending %d\n"+
			"puerbot_timer_failed %d\npuerbot_oldest_timer_due_seconds %g\n",
			m.updates.Load(), m.updateErrors.Load(), m.callbackCount.Load(), float64(m.callbackLatencyNS.Load())/float64(time.Second),
			m.messageLagCount.Load(), m.messageLagSeconds.Load(), m.telegramCalls.Load(), m.telegramErrors.Load(),
			outbox, jobs, notifications, failed, oldest)
	})
}
