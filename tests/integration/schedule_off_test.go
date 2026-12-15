//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	scheduleapp "github.com/Exevald/puernetes/internal/schedule/app"
	"github.com/jackc/pgx/v5/pgxpool"
)

func verifyScheduleOff(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *scheduleapp.Service, now time.Time) {
	t.Helper()
	var ruleID, workspaceID string
	if err := pool.QueryRow(ctx, `SELECT id,workspace_id FROM schedule_rule WHERE title='Утренний шу'`).Scan(&ruleID, &workspaceID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Materialize(ctx); err != nil {
		t.Fatal(err)
	}
	sessions := scheduleOffSessionIDs(ctx, t, pool, ruleID)
	if len(sessions) < 3 {
		t.Fatalf("expected at least three future occurrences, got %d", len(sessions))
	}
	bookScheduleSession(ctx, t, pool, workspaceID, sessions[0], now)
	processScheduleUpdate(ctx, t, service, offCommand(50, 33, -2001, ruleID))
	var payload string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE update_id=50`).Scan(&payload); err != nil || !strings.Contains(payload, "есть брони") || strings.Contains(payload, "callback_data") {
		t.Fatalf("booking preview should refuse: %s %v", payload, err)
	}
	processScheduleUpdate(ctx, t, service, offCommand(51, 44, -2001, ruleID))
	processScheduleUpdate(ctx, t, service, offCommand(52, 22, -2002, ruleID))
	assertRuleEnabled(ctx, t, pool, ruleID, true)
	unbookScheduleSession(ctx, t, pool, workspaceID, sessions[0])
	if _, err := pool.Exec(ctx, `UPDATE tea_session SET status='PREPARING',started_at=$2 WHERE id=$1`, sessions[1], now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tea_session SET planned_at=$2 WHERE id=$1`, sessions[2], now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	processScheduleUpdate(ctx, t, service, offCommand(53, 33, -2001, ruleID))
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE update_id=53`).Scan(&payload); err != nil || !strings.Contains(payload, "sc:off:"+ruleID+":1") {
		t.Fatalf("confirmation button missing: %s %v", payload, err)
	}
	verifyScheduleOffCallback(ctx, t, pool, service, ruleID, workspaceID, sessions, now)
}

func verifyScheduleOffCallback(ctx context.Context, t *testing.T, pool *pgxpool.Pool,
	service *scheduleapp.Service, ruleID, workspaceID string, sessions []string, now time.Time) {
	t.Helper()
	if got := processScheduleUpdate(ctx, t, service, offCallback(54, 22, -2002, ruleID)); got.CallbackText != "Нет доступа к правилу" {
		t.Fatalf("foreign workspace callback: %+v", got)
	}
	if got := processScheduleUpdate(ctx, t, service, offCallback(55, 44, -2001, ruleID)); got.CallbackText != "Нет доступа к правилу" {
		t.Fatalf("non-owner callback: %+v", got)
	}
	bookScheduleSession(ctx, t, pool, workspaceID, sessions[0], now)
	if got := processScheduleUpdate(ctx, t, service, offCallback(56, 33, -2001, ruleID)); got.CallbackText != "Появились брони. Правило не отключено" {
		t.Fatalf("booking race callback: %+v", got)
	}
	assertRuleEnabled(ctx, t, pool, ruleID, true)
	unbookScheduleSession(ctx, t, pool, workspaceID, sessions[0])
	if got := processScheduleUpdate(ctx, t, service, offCallback(57, 33, -2001, ruleID)); !strings.HasPrefix(got.CallbackText, "Правило отключено") {
		t.Fatalf("owner callback: %+v", got)
	}
	if got := processScheduleUpdate(ctx, t, service, offCallback(58, 33, -2001, ruleID)); got.CallbackText != testStaleButton {
		t.Fatalf("repeat callback: %+v", got)
	}
	assertRuleEnabled(ctx, t, pool, ruleID, false)
	assertScheduleOffState(ctx, t, pool, service, ruleID, sessions)
}

func assertScheduleOffState(ctx context.Context, t *testing.T, pool *pgxpool.Pool,
	service *scheduleapp.Service, ruleID string, sessions []string) {
	t.Helper()
	var before, after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schedule_occurrence WHERE schedule_rule_id=$1`, ruleID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Materialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schedule_occurrence WHERE schedule_rule_id=$1`, ruleID).Scan(&after); err != nil || after != before {
		t.Fatalf("disabled rule resurrected: %d -> %d %v", before, after, err)
	}
	var active, past string
	if err := pool.QueryRow(ctx, `SELECT status FROM tea_session WHERE id=$1`, sessions[1]).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM tea_session WHERE id=$1`, sessions[2]).Scan(&past); err != nil {
		t.Fatal(err)
	}
	if active != preparingStatus || past != "PLANNED" {
		t.Fatalf("active/past changed: %s %s", active, past)
	}
	var canceled int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schedule_occurrence WHERE schedule_rule_id=$1 AND status='CANCELED'`, ruleID).Scan(&canceled); err != nil || canceled != before-2 {
		t.Fatalf("future cancellation count: %d of %d %v", canceled, before, err)
	}
}

func scheduleOffSessionIDs(ctx context.Context, t *testing.T, pool *pgxpool.Pool, ruleID string) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT session_id FROM schedule_occurrence WHERE schedule_rule_id=$1 ORDER BY scheduled_at`, ruleID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func offCommand(updateID, userID, chatID int64, ruleID string) identity.Update {
	return identity.Update{UpdateID: updateID, Message: &identity.Message{Chat: identity.Chat{ID: chatID, Type: groupType},
		From: &identity.User{ID: userID}, Text: "/scheduleoff " + ruleID}}
}

func offCallback(updateID, userID, chatID int64, ruleID string) identity.Update {
	return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: fmt.Sprint(updateID),
		From: identity.User{ID: userID}, Message: &identity.Message{Chat: identity.Chat{ID: chatID, Type: groupType}},
		Data: "sc:off:" + ruleID + ":1"}}
}

func processScheduleUpdate(ctx context.Context, t *testing.T, service *scheduleapp.Service, update identity.Update) identity.Result {
	t.Helper()
	result, err := service.Process(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func bookScheduleSession(ctx context.Context, t *testing.T, pool *pgxpool.Pool, workspaceID, sessionID string, now time.Time) {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO participation(workspace_id,session_id,user_id,rsvp,reserved_at)
		VALUES($1,$2,(SELECT id FROM app_user WHERE tg_user_id=11),'GOING',$3)`, workspaceID, sessionID, now); err != nil {
		t.Fatal(err)
	}
}

func unbookScheduleSession(ctx context.Context, t *testing.T, pool *pgxpool.Pool, workspaceID, sessionID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `DELETE FROM participation WHERE workspace_id=$1 AND session_id=$2`, workspaceID, sessionID); err != nil {
		t.Fatal(err)
	}
}

func assertRuleEnabled(ctx context.Context, t *testing.T, pool *pgxpool.Pool, ruleID string, want bool) {
	t.Helper()
	var enabled bool
	if err := pool.QueryRow(ctx, `SELECT enabled FROM schedule_rule WHERE id=$1`, ruleID).Scan(&enabled); err != nil || enabled != want {
		t.Fatalf("rule enabled=%t want=%t: %v", enabled, want, err)
	}
}
