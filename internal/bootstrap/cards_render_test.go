package bootstrap

import (
	"strings"
	"testing"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/sessions/domain"
)

func TestSessionCardTelegramLayout(t *testing.T) {
	for _, status := range []domain.Status{domain.Planned, domain.Preparing, domain.Brewing, domain.Ready, domain.Completed, domain.Canceled} {
		card := postgres.SessionCard{Session: domain.Session{ID: "12345678-1234-1234-1234-123456789012", Title: "Шу <особый>", Place: "Комната & кухня", Status: status, Format: "gongfu", Version: 2}, MasterName: "Алиса <admin>"}
		text, markup := renderSession(card, "test_bot")
		if strings.Contains(text, "<особый>") || strings.Contains(text, "<admin>") || strings.Contains(text, "Комната & кухня") {
			t.Fatalf("unescaped HTML for %s: %s", status, text)
		}
		if !strings.Contains(text, "<b>") || !strings.Contains(text, "Гунфу") || len(text) > 4096 {
			t.Fatalf("invalid card for %s: %s", status, text)
		}
		if status == domain.Canceled && markup != nil {
			t.Fatal("canceled card still has actions")
		}
		if markup != nil {
			for _, row := range markup.InlineKeyboard {
				for _, button := range row {
					if len(button.Data) > 64 {
						t.Fatalf("callback too long: %s", button.Data)
					}
					if button.URL != "" && !strings.Contains(button.URL, "start=rate_") {
						t.Fatalf("unexpected link: %s", button.URL)
					}
				}
			}
		}
	}
}
