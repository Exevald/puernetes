package config

import (
	"strings"
	"testing"
	"time"
)

const databaseURLKey = "DATABASE_URL"
const testDSN = "postgres://user@localhost/tea"

func TestParse(t *testing.T) {
	dsn := "postgres://user@localhost:5432/tea"
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"valid", map[string]string{databaseURLKey: dsn}, ""},
		{"missing database", nil, "DATABASE_URL is required"},
		{"invalid database", map[string]string{databaseURLKey: "postgres://very-secret:%zz"}, "DATABASE_URL is invalid"},
		{"invalid address", map[string]string{databaseURLKey: dsn, "HTTP_ADDR": "bad"}, "HTTP_ADDR must be host:port"},
		{"invalid port", map[string]string{databaseURLKey: dsn, "HTTP_ADDR": ":0"}, "HTTP_ADDR has an invalid port"},
		{"invalid zone", map[string]string{databaseURLKey: dsn, "DEFAULT_TIMEZONE": "Nowhere/very-secret"}, "DEFAULT_TIMEZONE is invalid"},
		{"invalid level", map[string]string{databaseURLKey: dsn, "LOG_LEVEL": "very-secret"}, "LOG_LEVEL must be"},
		{"invalid request TTL", map[string]string{databaseURLKey: dsn, "TEA_REQUEST_TTL": "25h"}, "TEA_REQUEST_TTL must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse(func(key string) (string, bool) { v, ok := tt.env[key]; return v, ok })
			if tt.want == "" {
				if err != nil || cfg.DatabaseURL != dsn {
					t.Fatalf("got config=%+v err=%v", cfg, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "very-secret") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestRequestTTL(t *testing.T) {
	cfg, err := Parse(func(key string) (string, bool) {
		values := map[string]string{databaseURLKey: testDSN, "TEA_REQUEST_TTL": "90m"}
		value, ok := values[key]
		return value, ok
	})
	if err != nil || cfg.RequestTTL != 90*time.Minute {
		t.Fatalf("request TTL: %v %v", cfg.RequestTTL, err)
	}
}

func TestNLPAIConfig(t *testing.T) {
	values := map[string]string{databaseURLKey: testDSN, "NLP_AI_ENABLED": "true"}
	parse := func() (Config, error) {
		return Parse(func(key string) (string, bool) { value, ok := values[key]; return value, ok })
	}
	if _, err := parse(); err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Fatalf("missing AI key accepted: %v", err)
	}
	values["GEMINI_API_KEY"] = "test-key"
	values["NLP_AI_DAILY_LIMIT"] = "12"
	if cfg, err := parse(); err != nil || !cfg.NLPAIEnabled || cfg.NLPAIDailyLimit != 12 {
		t.Fatalf("AI config: %+v %v", cfg, err)
	}
	values["NLP_AI_DAILY_LIMIT"] = "0"
	if _, err := parse(); err == nil || !strings.Contains(err.Error(), "NLP_AI_DAILY_LIMIT") {
		t.Fatalf("invalid daily limit accepted: %v", err)
	}
}

func TestTelegramConfig(t *testing.T) {
	base := map[string]string{
		"DATABASE_URL":       testDSN,
		"TELEGRAM_MODE":      "polling",
		"TELEGRAM_BOT_TOKEN": "test-token",
		"ALLOWED_CHAT_IDS":   "-1001234567890",
		"BOOTSTRAP_ADMINS":   "-1001234567890:123456789",
	}
	parse := func(env map[string]string) (Config, error) {
		return Parse(func(key string) (string, bool) { value, ok := env[key]; return value, ok })
	}
	cfg, err := parse(base)
	if err != nil || cfg.AllowedChats[-1001234567890] != 123456789 {
		t.Fatalf("got config=%+v err=%v", cfg, err)
	}
	for _, tt := range []struct{ key, value string }{
		{"TELEGRAM_MODE", "invalid"},
		{"TELEGRAM_BOT_TOKEN", ""},
		{"ALLOWED_CHAT_IDS", "bad"},
		{"BOOTSTRAP_ADMINS", "-1001234567890:0"},
	} {
		env := make(map[string]string, len(base))
		for key, value := range base {
			env[key] = value
		}
		env[tt.key] = tt.value
		if _, err := parse(env); err == nil || strings.Contains(err.Error(), "test-token") {
			t.Fatalf("%s: expected safe validation error, got %v", tt.key, err)
		}
	}
	webhook := make(map[string]string, len(base))
	for key, value := range base {
		webhook[key] = value
	}
	webhook["TELEGRAM_MODE"] = "webhook"
	if _, err := parse(webhook); err == nil {
		t.Fatal("webhook without secret accepted")
	}
}
