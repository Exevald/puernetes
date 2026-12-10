//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/Exevald/puernetes/internal/bootstrap"
	facts "github.com/Exevald/puernetes/internal/facts/app"
	factsource "github.com/Exevald/puernetes/internal/facts/source"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const manualFactKind = "manual_fact"
const factTestChina = "China"
const factTestTeaBowl = "Tea Bowl"
const factTestCultureField = "culture"
const factTestTitleField = "title"
const factTestCleveland = "cleveland"

//nolint:gocognit,gocyclo // The same database lifecycle exercises scheduling, rights, delivery, and replay.
func TestDailyAndManualFacts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("fact_test"),
		postgres.WithUsername("fact_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	store := adapterpostgres.NewFactStore(pool)
	now := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	service := facts.New(store, 777, func() time.Time { return now }, true)
	if count, err := service.Materialize(ctx); err != nil || count != 0 {
		t.Fatalf("empty corpus: %d %v", count, err)
	}
	items, err := factsource.Seed()
	if err != nil {
		t.Fatal(err)
	}
	if count, err := service.Ingest(ctx, items); err != nil || count != len(items) || count < 30 {
		t.Fatalf("ingest: %d %v", count, err)
	}
	if count, err := service.Materialize(ctx); err != nil || count != 0 {
		t.Fatalf("legacy facts must be hidden: %d %v", count, err)
	}
	if _, err := service.Process(ctx, identity.Update{UpdateID: 1, Message: &identity.Message{
		From: &identity.User{ID: 11, FirstName: testAdminName}, Chat: identity.Chat{ID: -2001, Type: groupType}, Text: "/facts publish",
	}}); err != nil {
		t.Fatalf("manual request with only legacy facts: %v", err)
	}
	var legacyDeliveries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM fact_delivery`).Scan(&legacyDeliveries); err != nil || legacyDeliveries != 0 {
		t.Fatalf("legacy fact reserved: %d %v", legacyDeliveries, err)
	}
	record := facts.SourceRecord{Provider: "met", ExternalID: "9001", SourceURL: "https://www.metmuseum.org/art/collection/search/9001", Category: facts.CategoryTea, Revision: strings.Repeat("a", 64), Fields: map[string]string{factTestTitleField: factTestTeaBowl, factTestCultureField: factTestChina}}
	claimed, err := store.ClaimRecord(ctx, record, facts.GenerationVersion, now)
	if err != nil || !claimed {
		t.Fatalf("claim source: %v %v", claimed, err)
	}
	claimed, err = store.ClaimRecord(ctx, record, facts.GenerationVersion, now)
	if err != nil || claimed {
		t.Fatalf("duplicate source claim: %v %v", claimed, err)
	}
	draft := facts.Draft{TextRU: "Чашу для чая изготовили в Китае. Каталог музея описывает её форму и материал; предмет показывает, как чайная посуда соединяла повседневный обиход и ремесло.", Evidence: []facts.Evidence{{Field: factTestTitleField, Quote: factTestTeaBowl}, {Field: factTestCultureField, Quote: factTestChina}}}
	if err := store.AcceptRecord(ctx, record, draft, facts.GenerationVersion, now); err != nil {
		t.Fatal(err)
	}
	claimed, err = store.ClaimRecord(ctx, record, facts.GenerationVersion, now.Add(time.Hour))
	if err != nil || claimed {
		t.Fatalf("accepted source reprocessed: %v %v", claimed, err)
	}
	richSource := factRecordSource{records: []facts.SourceRecord{{Provider: factTestCleveland, ExternalID: "9002", SourceURL: "https://clevelandart.org/art/9002", Category: facts.CategoryTea, Fields: map[string]string{factTestTitleField: factTestTeaBowl, factTestCultureField: factTestChina}}}}
	enricher := facts.NewEnricher(richSource, factRecordWriter{draft: draft}, store, func() time.Time { return now })
	if accepted, rejected, err := enricher.Run(ctx); err != nil || accepted != 1 || rejected != 0 {
		t.Fatalf("enrichment: accepted=%d rejected=%d err=%v", accepted, rejected, err)
	}
	if accepted, _, err := enricher.Run(ctx); err != nil || accepted != 0 {
		t.Fatalf("enrichment replay: accepted=%d err=%v", accepted, err)
	}
	for i := 2; i < 30; i++ {
		category := facts.CategoryTea
		if i >= 21 {
			category = facts.CategoryCulture
		}
		_, err := pool.Exec(ctx, `INSERT INTO fact(category,text_ru,source_url,source_id,content_hash,publishable,provider,evidence,generation_version)
		VALUES($1,$2,'https://www.metmuseum.org/art/collection/search/1',$3,$3,true,'met','[]','integration')`,
			category, fmt.Sprintf("Подробная проверенная заметка о предмете %d: форма, материал и происхождение подтверждены каталогом музея.", i), fmt.Sprintf("rich-%d", i))
		if err != nil {
			t.Fatal(err)
		}
	}
	if count, err := service.Materialize(ctx); err != nil || count != 1 {
		t.Fatalf("daily schedule: %d %v", count, err)
	}
	if count, err := service.Materialize(ctx); err != nil || count != 0 {
		t.Fatalf("duplicate daily schedule: %d %v", count, err)
	}
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Errorf("unexpected Telegram method: %s", r.URL.Path)
		}
		sends.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":123}}`))
	}))
	defer server.Close()
	client := telegram.NewClient("test-token", server.Client(), server.URL)
	cardStore := adapterpostgres.NewCardStore(pool)
	job, err := cardStore.ClaimTimer(ctx)
	if err != nil || job.Kind != "daily_fact" {
		t.Fatalf("daily claim: %+v %v", job, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE fact_delivery SET fact_id=(SELECT id FROM fact WHERE publishable=false LIMIT 1) WHERE id=$1`, job.ResourceID); err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.DeliverFact(ctx, store, client, job, now, true); err != nil {
		t.Fatal(err)
	}
	var deliveredRich bool
	if err := pool.QueryRow(ctx, `SELECT f.publishable FROM fact_delivery d JOIN fact f ON f.id=d.fact_id WHERE d.id=$1`, job.ResourceID).Scan(&deliveredRich); err != nil || !deliveredRich {
		t.Fatalf("pending legacy fact not reassigned: %v %v", deliveredRich, err)
	}
	message := func(updateID, userID, chatID int64, command string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{From: &identity.User{ID: userID, FirstName: testAdminName},
			Chat: identity.Chat{ID: chatID, Type: groupType}, Text: command}}
	}
	for _, update := range []identity.Update{message(2, 11, -2001, "/facts publish"),
		message(2, 11, -2001, "/facts publish"), message(3, 11, -2001, "/facts publish")} {
		if _, err := service.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	var acknowledgements int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbound WHERE update_id IN (2,3)`).Scan(&acknowledgements); err != nil || acknowledgements != 0 {
		t.Fatalf("publish acknowledgements: %d %v", acknowledgements, err)
	}
	for i := 0; i < 2; i++ {
		job, err := cardStore.ClaimTimer(ctx)
		if err != nil || job.Kind != manualFactKind {
			t.Fatalf("manual claim %d: %+v %v", i, job, err)
		}
		if err := bootstrap.DeliverFact(ctx, store, client, job, now, true); err != nil {
			t.Fatal(err)
		}
	}
	if sends.Load() != 3 {
		t.Fatalf("sent messages: %d", sends.Load())
	}
	var daily, manual int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind='DAILY'),
		count(*) FILTER (WHERE kind='MANUAL') FROM fact_delivery WHERE status='SENT'`).Scan(&daily, &manual); err != nil || daily != 1 || manual != 2 {
		t.Fatalf("deliveries daily=%d manual=%d: %v", daily, manual, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO app_user(tg_user_id) VALUES(22)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO membership(workspace_id,user_id,role,status,observed_at)
		SELECT w.id,u.id,'MEMBER','ACTIVE',now() FROM workspace w,app_user u
		WHERE w.tg_chat_id=-2001 AND u.tg_user_id=22`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Process(ctx, message(4, 22, -2001, "/facts publish")); err != nil {
		t.Fatal(err)
	}
	var total int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM fact_delivery`).Scan(&total); err != nil || total != 3 {
		t.Fatalf("member created delivery: %d %v", total, err)
	}
	var deniedReply string
	if err := pool.QueryRow(ctx, `SELECT payload->>'text' FROM telegram_outbound WHERE update_id=4`).Scan(&deniedReply); err != nil || !strings.Contains(deniedReply, "администратор") {
		t.Fatalf("missing denied reply: %q %v", deniedReply, err)
	}
	if _, err := service.Process(ctx, message(5, 11, -2001, "/facts off")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	if count, err := service.Materialize(ctx); err != nil || count != 0 {
		t.Fatalf("daily opt-out scheduled a fact: %d %v", count, err)
	}
	now = now.Add(-24 * time.Hour)
	if _, err := service.Process(ctx, message(6, 11, -2001, "/facts publish")); err != nil {
		t.Fatal(err)
	}
	job, err = cardStore.ClaimTimer(ctx)
	if err != nil || job.Kind != manualFactKind {
		t.Fatalf("manual claim while daily off: %+v %v", job, err)
	}
	if err := bootstrap.DeliverFact(ctx, store, client, job, now, true); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 4 {
		t.Fatalf("manual send while daily off: %d", sends.Load())
	}
	now = now.Add(24 * time.Hour)
	if _, err := service.Process(ctx, message(7, 11, -2001, "/facts time 09:30")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Process(ctx, message(8, 11, -2001, "/facts on")); err != nil {
		t.Fatal(err)
	}
	if count, err := service.Materialize(ctx); err != nil || count != 1 {
		t.Fatalf("daily schedule after opt-in: %d %v", count, err)
	}
	var minute int
	if err := pool.QueryRow(ctx, `SELECT facts_local_time_minute FROM workspace WHERE tg_chat_id=-2001`).Scan(&minute); err != nil || minute != 570 {
		t.Fatalf("fact time: %d %v", minute, err)
	}
	now = now.Add(-24 * time.Hour)
	if _, err := service.Process(ctx, message(9, 11, -2001, "/facts publish")); err != nil {
		t.Fatal(err)
	}
	job, err = cardStore.ClaimTimer(ctx)
	if err != nil || job.Kind != manualFactKind {
		t.Fatalf("manual claim before global off: %+v %v", job, err)
	}
	if err := bootstrap.DeliverFact(ctx, store, client, job, now, false); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 4 {
		t.Fatalf("global off sent a message: %d", sends.Load())
	}
	var skipped int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM fact_delivery WHERE status='SKIPPED'`).Scan(&skipped); err != nil || skipped != 1 {
		t.Fatalf("global off delivery status: %d %v", skipped, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workspace SET timezone='Europe/Berlin',facts_local_time_minute=600 WHERE tg_chat_id=-2001`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		date     string
		now, due time.Time
	}{
		{"2026-03-29", time.Date(2026, 3, 29, 7, 0, 0, 0, time.UTC), time.Date(2026, 3, 29, 8, 0, 0, 0, time.UTC)},
		{"2026-10-25", time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC), time.Date(2026, 10, 25, 9, 0, 0, 0, time.UTC)},
	} {
		now = tc.now
		if count, err := service.Materialize(ctx); err != nil || count != 1 {
			t.Fatalf("DST schedule %s: %d %v", tc.date, count, err)
		}
		var due time.Time
		err := pool.QueryRow(ctx, `SELECT j.due_at FROM timer_job j JOIN fact_delivery d ON d.id=j.resource_id
			WHERE d.local_date=$1 AND d.kind='DAILY'`, tc.date).Scan(&due)
		if err != nil || !due.Equal(tc.due) {
			t.Fatalf("DST due %s: %s vs %s: %v", tc.date, due, tc.due, err)
		}
	}
	previousRevision := record.Revision
	record.Revision = strings.Repeat("b", 64)
	claimed, err = store.ClaimRecord(ctx, record, facts.GenerationVersion, now)
	if err != nil || !claimed {
		t.Fatalf("changed source claim: %v %v", claimed, err)
	}
	var disabledBeforeRegeneration bool
	if err := pool.QueryRow(ctx, `SELECT NOT publishable FROM fact WHERE source_id LIKE $1`, "met:9001:"+previousRevision[:16]+":%").Scan(&disabledBeforeRegeneration); err != nil || !disabledBeforeRegeneration {
		t.Fatalf("stale revision remained publishable: %v %v", disabledBeforeRegeneration, err)
	}
	draft.TextRU += " Обновлённое описание подтверждено каталогом."
	if err := store.AcceptRecord(ctx, record, draft, facts.GenerationVersion, now); err != nil {
		t.Fatal(err)
	}
	var oldActive, newActive bool
	if err := pool.QueryRow(ctx, `SELECT publishable FROM fact WHERE source_id LIKE $1`, "met:9001:"+previousRevision[:16]+":%").Scan(&oldActive); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT publishable FROM fact WHERE source_id LIKE $1`, "met:9001:"+record.Revision[:16]+":%").Scan(&newActive); err != nil {
		t.Fatal(err)
	}
	if oldActive || !newActive {
		t.Fatalf("revision availability: old=%v new=%v", oldActive, newActive)
	}
	previousText := draft.TextRU
	versionNext := facts.GenerationVersion + "-next"
	claimed, err = store.ClaimRecord(ctx, record, versionNext, now)
	if err != nil || !claimed {
		t.Fatalf("new generation claim: %v %v", claimed, err)
	}
	draft.TextRU += " Обновлённая формулировка остаётся привязанной к источнику."
	if err := store.AcceptRecord(ctx, record, draft, versionNext, now); err != nil {
		t.Fatal(err)
	}
	var preservedText string
	var versionRows, activeRows int
	if err := pool.QueryRow(ctx, `SELECT text_ru FROM fact WHERE source_id LIKE $1 AND generation_version=$2`, "met:9001:"+record.Revision[:16]+":%", facts.GenerationVersion).Scan(&preservedText); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE publishable) FROM fact WHERE source_id LIKE $1`, "met:9001:"+record.Revision[:16]+":%").Scan(&versionRows, &activeRows); err != nil {
		t.Fatal(err)
	}
	if preservedText != previousText || versionRows != 2 || activeRows != 1 {
		t.Fatalf("generation history: text=%q rows=%d active=%d", preservedText, versionRows, activeRows)
	}
	invalidThenValid := factRecordSource{records: []facts.SourceRecord{
		{Provider: factTestCleveland, ExternalID: "9003", SourceURL: "https://clevelandart.org/art/9003", Category: facts.CategoryTea, Fields: map[string]string{factTestTitleField: factTestTeaBowl, factTestCultureField: factTestChina}},
		{Provider: factTestCleveland, ExternalID: "9004", SourceURL: "https://clevelandart.org/art/9004", Category: facts.CategoryTea, Fields: map[string]string{factTestTitleField: factTestTeaBowl, factTestCultureField: factTestChina}},
	}}
	enricher = facts.NewEnricher(invalidThenValid, factRecordWriter{draft: draft, badID: "9003"}, store, func() time.Time { return now })
	if accepted, rejected, err := enricher.Run(ctx); err != nil || accepted != 1 || rejected != 1 {
		t.Fatalf("unusable draft blocked batch: accepted=%d rejected=%d err=%v", accepted, rejected, err)
	}
	if err := identity.New(adapterpostgres.NewIdentityStore(pool), 777,
		map[int64]int64{-2002: 33}, "Europe/Moscow").Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	var historyWorkspaceID, historyFactID string
	if err := pool.QueryRow(ctx, `SELECT id FROM workspace WHERE tg_chat_id=-2002`).Scan(&historyWorkspaceID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO fact(category,text_ru,source_url,source_id,content_hash,publishable,provider)
		VALUES('CULTURE','Исторический проверенный факт о культуре.','https://clevelandart.org/art/9005','history-culture','history-culture',false,'cleveland')
		RETURNING id`).Scan(&historyFactID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := pool.Exec(ctx, `INSERT INTO fact_delivery(workspace_id,fact_id,local_date,kind,bot_id,update_id,status)
			VALUES($1,$2,$3,'MANUAL',777,$4,'SENT')`, historyWorkspaceID, historyFactID,
			fmt.Sprintf("2026-12-%02d", 7+i), 900+i); err != nil {
			t.Fatal(err)
		}
	}
	now = time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	if count, err := service.Materialize(ctx); err != nil || count < 1 {
		t.Fatalf("schedule after source revision: %d %v", count, err)
	}
	var nextCategory string
	if err := pool.QueryRow(ctx, `SELECT f.category FROM fact_delivery d JOIN fact f ON f.id=d.fact_id
		WHERE d.workspace_id=$1 AND d.kind='DAILY'`, historyWorkspaceID).Scan(&nextCategory); err != nil || nextCategory != facts.CategoryTea {
		t.Fatalf("historical culture deliveries should select tea: %q %v", nextCategory, err)
	}
}

type factRecordSource struct{ records []facts.SourceRecord }

func (s factRecordSource) CollectRecords(context.Context) ([]facts.SourceRecord, error) {
	return s.records, nil
}

type factRecordWriter struct {
	draft facts.Draft
	badID string
}

func (w factRecordWriter) Generate(_ context.Context, record facts.SourceRecord) (facts.Draft, error) {
	if record.ExternalID == w.badID {
		return facts.Draft{}, facts.ErrUnusableDraft
	}
	return w.draft, nil
}

func (w factRecordWriter) Verify(context.Context, facts.SourceRecord, facts.Draft) (bool, error) {
	return true, nil
}
