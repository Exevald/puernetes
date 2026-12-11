//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	tasting "github.com/Exevald/puernetes/internal/tasting/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

//nolint:gocognit,gocyclo // One database lifecycle covers ratings, authorization, ranking, export, and deletion.
func TestTastingPrivateRatingsAndPassport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("tasting_test"),
		postgres.WithUsername("tasting_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	if err := identity.New(adapterpostgres.NewIdentityStore(pool), 777,
		map[int64]int64{-2001: 11}, "Europe/Moscow").Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	var workspaceID, adminID, teaID, sessionID string
	if err := pool.QueryRow(ctx, `SELECT w.id,u.id FROM workspace w,app_user u WHERE w.tg_chat_id=-2001 AND u.tg_user_id=11`).Scan(&workspaceID, &adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE membership SET observed_at=now() WHERE workspace_id=$1 AND user_id=$2`, workspaceID, adminID); err != nil {
		t.Fatal(err)
	}
	for _, tgID := range []int64{22, 33, 44} {
		if _, err := pool.Exec(ctx, `INSERT INTO app_user(tg_user_id) VALUES($1)`, tgID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO membership(workspace_id,user_id,observed_at)
			SELECT $1,id,now() FROM app_user WHERE tg_user_id=$2`, workspaceID, tgID); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.QueryRow(ctx, `INSERT INTO tea_item(workspace_id,name,category,region,status,created_by)
		VALUES($1,'Шу <особый>','Шу','Юньнань','AVAILABLE',$2) RETURNING id`, workspaceID, adminID).Scan(&teaID); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	if err := pool.QueryRow(ctx, `INSERT INTO tea_session(workspace_id,master_id,chat_id,title,tea_item_id,status,ready_at)
		VALUES($1,$2,-2001,'Шу <особый>',$3,'READY',$4) RETURNING id`, workspaceID, adminID, teaID, now.Add(-time.Hour)).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO participation(workspace_id,session_id,user_id,attended_at)
		SELECT $1,$2,id,$3 FROM app_user WHERE tg_user_id IN (11,22,33)`, workspaceID, sessionID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO participation(workspace_id,session_id,user_id,rsvp)
		SELECT $1,$2,id,'GOING' FROM app_user WHERE tg_user_id=44`, workspaceID, sessionID); err != nil {
		t.Fatal(err)
	}
	service := tasting.New(adapterpostgres.NewTastingStore(pool), 777, func() time.Time { return now })
	message := func(updateID, tgID int64, chatID int64, text string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{From: &identity.User{ID: tgID}, Chat: identity.Chat{ID: chatID, Type: privateType}, Text: text}}
	}
	callback := func(updateID, tgID int64, data string) identity.Update {
		return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: "callback", From: identity.User{ID: tgID}, Message: &identity.Message{Chat: identity.Chat{ID: tgID, Type: privateType}, MessageID: 100}, Data: data}}
	}
	if _, err := service.Process(ctx, message(1, 11, 11, "/rate")); err != nil {
		t.Fatal(err)
	}
	var menu []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=1`).Scan(&menu); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(menu), sessionID) {
		t.Fatalf("eligible session missing: %s", menu)
	}
	for _, item := range []struct {
		updateID, tgID int64
		score          int
	}{{2, 11, 5}, {3, 11, 4}, {4, 22, 3}, {5, 33, 4}} {
		if _, err := service.Process(ctx, callback(item.updateID, item.tgID, "t:r:"+sessionID+":"+strconv.Itoa(item.score))); err != nil {
			t.Fatal(err)
		}
	}
	var count, score int
	if err := pool.QueryRow(ctx, `SELECT count(*),max(score) FROM tea_review WHERE session_id=$1 AND user_id=$2`, sessionID, adminID).Scan(&count, &score); err != nil || count != 1 || score != 4 {
		t.Fatalf("review upsert: %d %d %v", count, score, err)
	}
	if _, err := service.Process(ctx, callback(2, 11, "t:r:"+sessionID+":5")); err != nil {
		t.Fatal(err)
	}
	var concurrent sync.WaitGroup
	for _, tc := range []struct {
		updateID int64
		value    string
	}{{17, "2"}, {18, "5"}} {
		concurrent.Add(1)
		go func() {
			defer concurrent.Done()
			if _, err := service.Process(ctx, callback(tc.updateID, 11, "t:r:"+sessionID+":"+tc.value)); err != nil {
				t.Error(err)
			}
		}()
	}
	concurrent.Wait()
	if err := pool.QueryRow(ctx, `SELECT count(*),max(score) FROM tea_review WHERE session_id=$1 AND user_id=$2`, sessionID, adminID).Scan(&count, &score); err != nil || count != 1 || (score != 2 && score != 5) {
		t.Fatalf("concurrent review: %d %d %v", count, score, err)
	}
	if _, err := service.Process(ctx, callback(6, 44, "t:r:"+sessionID+":5")); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_review`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("unauthorized rating: %d %v", count, err)
	}
	if _, err := service.Process(ctx, message(11, 11, 11, "/ratenote "+sessionID+" Сладкий и мягкий")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Process(ctx, message(12, 11, 11, "/ratetag "+sessionID+" ореховый,#слива")); err != nil {
		t.Fatal(err)
	}
	var notes string
	var tags []string
	if err := pool.QueryRow(ctx, `SELECT notes,tags FROM tea_review WHERE session_id=$1 AND user_id=$2`, sessionID, adminID).Scan(&notes, &tags); err != nil || notes != "Сладкий и мягкий" || len(tags) != 2 {
		t.Fatalf("notes: %q %v %v", notes, tags, err)
	}
	for i := 0; i < 6; i++ {
		var visitID string
		if err := pool.QueryRow(ctx, `INSERT INTO tea_session(workspace_id,master_id,chat_id,title,status,ready_at,completed_at)
			VALUES($1,$2,-2001,$3,'COMPLETED',$4,$4) RETURNING id`, workspaceID, adminID, "Чай "+strconv.Itoa(i+1), now.Add(-time.Hour)).Scan(&visitID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO participation(workspace_id,session_id,user_id,attended_at)
			VALUES($1,$2,$3,$4)`, workspaceID, visitID, adminID, now.Add(-time.Duration(i+1)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.Process(ctx, message(13, 44, 44, "/profile")); err != nil {
		t.Fatal(err)
	}
	var rsvpProfile []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=13`).Scan(&rsvpProfile); err != nil {
		t.Fatal(err)
	}
	var rsvpCard identity.SendMessageRequest
	if err := json.Unmarshal(rsvpProfile, &rsvpCard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rsvpCard.Text, "Недавние чаепития") || !strings.Contains(rsvpCard.Text, "<b>0</b>") {
		t.Fatalf("RSVP counted as attendance: %s", rsvpCard.Text)
	}
	if _, err := service.Process(ctx, message(7, 11, 11, "/profile")); err != nil {
		t.Fatal(err)
	}
	var profile []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=7`).Scan(&profile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(profile), "Шу &lt;особый&gt;") {
		t.Fatalf("profile HTML not escaped: %s", profile)
	}
	if !strings.Contains(string(profile), "Далее") {
		t.Fatalf("passport history lacks pagination: %s", profile)
	}
	if _, err := service.Process(ctx, callback(19, 11, "t:p:"+workspaceID+":1")); err != nil {
		t.Fatal(err)
	}
	var secondPage []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=19`).Scan(&secondPage); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secondPage), "стр. 2") || !strings.Contains(string(secondPage), "Назад") {
		t.Fatalf("passport page 2: %s", secondPage)
	}
	if err := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-2002: 44}, "Europe/Moscow").Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	var foreignWorkspace string
	if err := pool.QueryRow(ctx, `SELECT id FROM workspace WHERE tg_chat_id=-2002`).Scan(&foreignWorkspace); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Process(ctx, callback(16, 11, "t:p:"+foreignWorkspace)); err != nil {
		t.Fatal(err)
	}
	var deniedProfile []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=16`).Scan(&deniedProfile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(deniedProfile), "Нет доступа") {
		t.Fatalf("foreign profile exposed: %s", deniedProfile)
	}
	if _, err := service.Process(ctx, callback(8, 11, "t:f:"+teaID)); err != nil {
		t.Fatal(err)
	}
	groupTop := identity.Update{UpdateID: 10, Message: &identity.Message{From: &identity.User{ID: 11}, Chat: identity.Chat{ID: -2001, Type: "supergroup"}, Text: "/top"}}
	if _, err := service.Process(ctx, groupTop); err != nil {
		t.Fatal(err)
	}
	var top []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=10`).Scan(&top); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(top), "3 оценок") || strings.Contains(string(top), "Константин") {
		t.Fatalf("top result: %s", top)
	}
	now = now.Add(8 * 24 * time.Hour)
	if _, err := service.Process(ctx, callback(14, 22, "t:d:"+sessionID)); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_review`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("late deletion: %d %v", count, err)
	}
	if _, err := service.Process(ctx, message(15, 11, 11, "/rate")); err != nil {
		t.Fatal(err)
	}
	var expiredMenu []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=15`).Scan(&expiredMenu); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(expiredMenu), "Нет посещённых сеансов") {
		t.Fatalf("rating window ignored: %s", expiredMenu)
	}
	now = now.Add(-8 * 24 * time.Hour)
	identityTx, err := adapterpostgres.NewIdentityStore(pool).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exported, err := identityTx.ExportPersonalData(ctx, adminID)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal([]byte(exported), &data); err != nil {
		t.Fatal(err)
	}
	if len(data["tea_reviews"]) == 0 || len(data["tea_favorites"]) == 0 {
		t.Fatalf("tasting data absent from export: %s", exported)
	}
	requestID, err := identityTx.CreateDeleteRequest(ctx, adminID)
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := identityTx.ConfirmDeleteRequest(ctx, requestID, 11, 11)
	if err != nil || !deleted {
		t.Fatalf("privacy deletion: %v %v", deleted, err)
	}
	if err := identityTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_review WHERE user_id=$1`, adminID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("reviews after delete: %d %v", count, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_favorite WHERE user_id=$1`, adminID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("favorites after delete: %d %v", count, err)
	}
}
