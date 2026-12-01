package bootstrap

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
)

type fakeNotificationStore struct {
	current     postgres.NotificationContext
	status      string
	delay       time.Duration
	unreachable bool
}

func (s *fakeNotificationStore) Context(context.Context, postgres.Notification) (postgres.NotificationContext, error) {
	return s.current, nil
}
func (s *fakeNotificationStore) Finish(_ context.Context, _ postgres.Notification, status string, delay time.Duration) error {
	s.status, s.delay = status, delay
	return nil
}
func (s *fakeNotificationStore) MarkUnreachable(context.Context, int64) error {
	s.unreachable = true
	return nil
}

func TestNotificationConsentAndQuietHours(t *testing.T) {
	chatID := int64(11)
	n := postgres.Notification{Kind: "announced"}
	c := postgres.NotificationContext{SessionStatus: "PREPARING", Title: "Шу пуэр",
		WorkspaceEnabled: true, DMEnabled: true, MemberStatus: "ACTIVE", DMOptIn: true,
		ChatID: &chatID, Events: []string{"announced"}, Categories: []string{"shu"}}
	if !notificationAllowed(n, c) {
		t.Fatal("explicit subscription should receive shu")
	}
	c.DMOptIn = false
	if notificationAllowed(n, c) {
		t.Fatal("DM opt-out must suppress queued delivery")
	}
	c.DMOptIn = true
	c.Title = "Неизвестный чай"
	if notificationAllowed(n, c) {
		t.Fatal("unknown tea must not match a guessed category")
	}
	c.Categories = []string{"all"}
	if !notificationAllowed(n, c) {
		t.Fatal("all must include unknown tea")
	}
	c.Title = "Улун габа"
	c.Categories = []string{"gaba"}
	if !notificationAllowed(n, c) {
		t.Fatal("gaba tag must match an oolong")
	}
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 23, 0, 0, 0, zone)
	if got := quietDelay(now, zone, 22*60, 8*60); got != 9*time.Hour {
		t.Fatalf("quiet delay = %s", got)
	}
	if got := quietDelay(now.Add(10*time.Hour), zone, 22*60, 8*60); got != 0 {
		t.Fatalf("outside quiet hours = %s", got)
	}
}

func TestNotificationDeliveryErrorsAndOptOut(t *testing.T) {
	chatID := int64(11)
	valid := postgres.NotificationContext{SessionStatus: "READY", Title: "Шу пуэр", Timezone: "UTC",
		WorkspaceEnabled: true, DMEnabled: true, MemberStatus: "ACTIVE", DMOptIn: true,
		ChatID: &chatID, Events: []string{"ready"}, Categories: []string{"all"}}
	n := postgres.Notification{Kind: "ready", Attempts: 1, CreatedAt: time.Now()}
	for _, test := range []struct {
		name            string
		code            int
		wantStatus      string
		wantDelay       time.Duration
		wantUnreachable bool
	}{
		{"blocked", 403, "FAILED", 0, true},
		{"rate limited", 429, "PENDING", 2 * time.Second, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.code)
				_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d,"parameters":{"retry_after":2}}`, test.code)
			}))
			defer server.Close()
			store := &fakeNotificationStore{current: valid}
			client := telegram.NewClient("test", server.Client(), server.URL)
			_ = deliverNotification(context.Background(), store, client, n)
			if store.status != test.wantStatus || store.delay != test.wantDelay || store.unreachable != test.wantUnreachable {
				t.Fatalf("delivery: status=%q delay=%s unreachable=%t", store.status, store.delay, store.unreachable)
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("opt-out must not call Telegram")
	}))
	defer server.Close()
	valid.DMOptIn = false
	store := &fakeNotificationStore{current: valid}
	if err := deliverNotification(context.Background(), store, telegram.NewClient("test", server.Client(), server.URL), n); err != nil || store.status != "SKIPPED" {
		t.Fatalf("opt-out: status=%q err=%v", store.status, err)
	}
}
