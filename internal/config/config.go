package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Config struct {
	DatabaseURL      string
	HTTPAddr         string
	DefaultTimezone  string
	LogLevel         slog.Level
	TelegramMode     string
	TelegramToken    string
	WebhookSecret    string
	MiniAppEnabled   bool
	MiniAppURL       string
	MiniAppSecret    string
	MiniAppStaticDir string
	FactsEnabled     bool
	GeminiAPIKey     string
	GeminiModel      string
	NLPAIEnabled     bool
	NLPAIDailyLimit  int
	AllowedChats     map[int64]int64 // chat ID -> bootstrap administrator Telegram user ID
	RequestTTL       time.Duration
}

const (
	trueValue  = "true"
	falseValue = "false"
)

func Load() (Config, error) {
	return Parse(os.LookupEnv)
}

func Parse(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, fallback string) string {
		if value, ok := lookup(key); ok {
			return value
		}
		return fallback
	}
	cfg := Config{
		DatabaseURL:      get("DATABASE_URL", ""),
		HTTPAddr:         get("HTTP_ADDR", ":8080"),
		DefaultTimezone:  get("DEFAULT_TIMEZONE", "Europe/Moscow"),
		TelegramMode:     strings.ToLower(get("TELEGRAM_MODE", "off")),
		TelegramToken:    get("TELEGRAM_BOT_TOKEN", ""),
		WebhookSecret:    get("TELEGRAM_WEBHOOK_SECRET", ""),
		MiniAppURL:       get("MINI_APP_URL", ""),
		MiniAppSecret:    get("MINI_APP_SESSION_SECRET", ""),
		MiniAppStaticDir: get("MINI_APP_STATIC_DIR", "web/dist"),
		FactsEnabled:     true,
		GeminiAPIKey:     get("GEMINI_API_KEY", ""),
		GeminiModel:      get("GEMINI_MODEL", "gemini-3.5-flash-lite"),
		NLPAIDailyLimit:  300,
		AllowedChats:     make(map[int64]int64),
		RequestTTL:       time.Hour,
	}
	if err := configureNLPAI(&cfg, get); err != nil {
		return Config{}, err
	}
	if err := configureMiniApp(&cfg, get); err != nil {
		return Config{}, err
	}
	if err := configureFacts(&cfg, get); err != nil {
		return Config{}, err
	}
	requestTTL, err := parseRequestTTL(get("TEA_REQUEST_TTL", "60m"))
	if err != nil {
		return Config{}, err
	}
	cfg.RequestTTL = requestTTL
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if _, err := pgxpool.ParseConfig(cfg.DatabaseURL); err != nil {
		return Config{}, errors.New("DATABASE_URL is invalid")
	}
	_, port, err := net.SplitHostPort(cfg.HTTPAddr)
	if err != nil {
		return Config{}, errors.New("HTTP_ADDR must be host:port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return Config{}, errors.New("HTTP_ADDR has an invalid port")
	}
	if _, err := time.LoadLocation(cfg.DefaultTimezone); err != nil {
		return Config{}, errors.New("DEFAULT_TIMEZONE is invalid")
	}
	if cfg.LogLevel, err = parseLogLevel(get("LOG_LEVEL", "info")); err != nil {
		return Config{}, err
	}
	switch cfg.TelegramMode {
	case "off":
		return cfg, nil
	case "polling", "webhook":
	default:
		return Config{}, errors.New("TELEGRAM_MODE must be off, polling, or webhook")
	}
	if cfg.TelegramToken == "" {
		return Config{}, errors.New("TELEGRAM_BOT_TOKEN is required when Telegram is enabled")
	}
	if cfg.TelegramMode == "webhook" && !validWebhookSecret(cfg.WebhookSecret) {
		return Config{}, errors.New("TELEGRAM_WEBHOOK_SECRET must be 1-256 ASCII letters, digits, underscore, or hyphen")
	}
	chatIDs := strings.Split(get("ALLOWED_CHAT_IDS", ""), ",")
	admins := make(map[int64]int64)
	for _, entry := range strings.Split(get("BOOTSTRAP_ADMINS", ""), ",") {
		parts := strings.Split(strings.TrimSpace(entry), ":")
		if len(parts) != 2 {
			return Config{}, errors.New("BOOTSTRAP_ADMINS must contain chat_id:user_id pairs")
		}
		chatID, err1 := strconv.ParseInt(parts[0], 10, 64)
		userID, err2 := strconv.ParseInt(parts[1], 10, 64)
		if err1 != nil || err2 != nil || chatID == 0 || userID <= 0 {
			return Config{}, errors.New("BOOTSTRAP_ADMINS has an invalid ID")
		}
		admins[chatID] = userID
	}
	for _, entry := range chatIDs {
		chatID, err2 := strconv.ParseInt(strings.TrimSpace(entry), 10, 64)
		if err2 != nil || chatID == 0 {
			return Config{}, errors.New("ALLOWED_CHAT_IDS has an invalid ID")
		}
		adminID, ok := admins[chatID]
		if !ok {
			return Config{}, errors.New("every allowed chat needs a BOOTSTRAP_ADMINS entry")
		}
		cfg.AllowedChats[chatID] = adminID
	}
	if len(cfg.AllowedChats) != len(admins) {
		return Config{}, errors.New("BOOTSTRAP_ADMINS contains a chat outside ALLOWED_CHAT_IDS")
	}
	return cfg, nil
}

func configureNLPAI(cfg *Config, get func(string, string) string) error {
	switch get("NLP_AI_ENABLED", falseValue) {
	case trueValue:
		cfg.NLPAIEnabled = true
	case falseValue:
	default:
		return errors.New("NLP_AI_ENABLED must be true or false")
	}
	limit, err := strconv.Atoi(get("NLP_AI_DAILY_LIMIT", "300"))
	if err != nil || limit < 1 || limit > 10000 {
		return errors.New("NLP_AI_DAILY_LIMIT must be between 1 and 10000")
	}
	cfg.NLPAIDailyLimit = limit
	if cfg.NLPAIEnabled && cfg.GeminiAPIKey == "" {
		return errors.New("GEMINI_API_KEY is required when NLP_AI_ENABLED is true")
	}
	return nil
}

func configureFacts(cfg *Config, get func(string, string) string) error {
	switch get("FACTS_ENABLED", trueValue) {
	case trueValue:
		cfg.FactsEnabled = true
	case falseValue:
		cfg.FactsEnabled = false
	default:
		return errors.New("FACTS_ENABLED must be true or false")
	}
	return nil
}

func parseLogLevel(value string) (slog.Level, error) {
	switch strings.ToLower(value) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error")
	}
}

func configureMiniApp(cfg *Config, get func(string, string) string) error {
	switch get("MINI_APP_ENABLED", falseValue) {
	case trueValue:
		cfg.MiniAppEnabled = true
	case falseValue:
		return nil
	default:
		return errors.New("MINI_APP_ENABLED must be true or false")
	}
	parsed, err := url.Parse(cfg.MiniAppURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return errors.New("MINI_APP_URL must be an HTTPS origin")
	}
	if len(cfg.MiniAppSecret) < 32 {
		return errors.New("MINI_APP_SESSION_SECRET must contain at least 32 bytes")
	}
	if cfg.TelegramToken == "" {
		return errors.New("TELEGRAM_BOT_TOKEN is required when Mini App is enabled")
	}
	return nil
}

func parseRequestTTL(value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil || duration < time.Minute || duration > 24*time.Hour {
		return 0, errors.New("TEA_REQUEST_TTL must be between 1m and 24h")
	}
	return duration, nil
}

func validWebhookSecret(secret string) bool {
	if len(secret) < 1 || len(secret) > 256 {
		return false
	}
	for _, char := range secret {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '_' && char != '-' {
			return false
		}
	}
	return true
}
