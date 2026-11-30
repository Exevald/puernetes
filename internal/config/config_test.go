package config

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	const databaseURLKey = "DATABASE_URL"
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
