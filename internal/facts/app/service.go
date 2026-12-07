package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
)

var ErrNoFact = errors.New("no eligible fact")
var ErrNoWorkspace = errors.New("workspace not found")

type Candidate struct {
	Category, TextRU, SourceURL, SourceID string
}

type Setting struct {
	WorkspaceID, Timezone string
	ChatID                int64
	Enabled               bool
	Minute                int
}

type Store interface {
	Begin(context.Context) (Tx, error)
	Settings(context.Context) ([]Setting, error)
	ReserveDaily(context.Context, string, time.Time, time.Time) (bool, error)
	InsertFact(context.Context, Candidate, string) error
}

type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	ActorSetting(context.Context, int64, int64) (Setting, string, error)
	UpdateSetting(context.Context, string, bool, int) error
	ReserveManual(context.Context, Setting, int64, int64, int64, time.Time, time.Time) error
	Reply(context.Context, int64, int64, int64, int64, string) error
}

type Service struct {
	store  Store
	botID  int64
	now    func() time.Time
	active bool
}

func New(store Store, botID int64, now func() time.Time, active bool) *Service {
	return &Service{store: store, botID: botID, now: now, active: active}
}

func Handles(update identity.Update) bool {
	if update.Message == nil || update.Message.Chat.Type == "private" {
		return false
	}
	word, _, _ := strings.Cut(strings.TrimSpace(update.Message.Text), " ")
	return strings.SplitN(word, "@", 2)[0] == "/facts"
}

func (s *Service) Process(ctx context.Context, update identity.Update) (identity.Result, error) {
	msg := update.Message
	if msg == nil || msg.From == nil || msg.From.IsBot {
		return identity.Result{}, nil
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return identity.Result{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inserted, err := tx.RecordUpdate(ctx, s.botID, update.UpdateID)
	if err != nil || !inserted {
		return identity.Result{}, err
	}
	setting, role, err := tx.ActorSetting(ctx, msg.Chat.ID, msg.From.ID)
	if errors.Is(err, ErrNoWorkspace) {
		return identity.Result{}, tx.Commit(ctx)
	}
	if err != nil {
		return identity.Result{}, err
	}
	text, err := s.command(ctx, tx, setting, role, update.UpdateID, msg.MessageThreadID, msg.Text)
	if err != nil {
		return identity.Result{}, err
	}
	if err := tx.Reply(ctx, s.botID, update.UpdateID, msg.Chat.ID, msg.MessageThreadID, text); err != nil {
		return identity.Result{}, err
	}
	return identity.Result{}, tx.Commit(ctx)
}

func (s *Service) command(ctx context.Context, tx Tx, setting Setting, role string, updateID, threadID int64, raw string) (string, error) {
	if !s.active {
		return "Ежедневные факты временно отключены.", nil
	}
	if role != "ADMIN" {
		return "Настраивать и публиковать факты может администратор.", nil
	}
	parts := strings.Fields(raw)
	if len(parts) == 1 || len(parts) == 2 && parts[1] == "status" {
		state := "выключены"
		if setting.Enabled {
			state = "включены"
		}
		return fmt.Sprintf("Факты %s; ежедневная публикация в %02d:%02d по времени группы.", state, setting.Minute/60, setting.Minute%60), nil
	}
	if len(parts) == 2 && parts[1] == "publish" {
		zone, err := time.LoadLocation(setting.Timezone)
		if err != nil {
			return "Неверный часовой пояс группы.", nil
		}
		current := s.now().UTC()
		if err := tx.ReserveManual(ctx, setting, s.botID, updateID, threadID, localDay(current, zone), current); err != nil {
			if errors.Is(err, ErrNoFact) {
				return "Проверенных фактов пока нет.", nil
			}
			return "", err
		}
		return "Факт поставлен в очередь для публикации.", nil
	}
	if len(parts) == 2 && (parts[1] == "on" || parts[1] == "off") {
		enabled := parts[1] == "on"
		if err := tx.UpdateSetting(ctx, setting.WorkspaceID, enabled, setting.Minute); err != nil {
			return "", err
		}
		if enabled {
			return "Ежедневные факты включены.", nil
		}
		return "Ежедневные факты выключены.", nil
	}
	if len(parts) == 3 && parts[1] == "time" {
		value, err := time.Parse("15:04", parts[2])
		if err != nil {
			return "Формат: /facts time HH:MM", nil
		}
		minute := value.Hour()*60 + value.Minute()
		if err := tx.UpdateSetting(ctx, setting.WorkspaceID, setting.Enabled, minute); err != nil {
			return "", err
		}
		return "Время следующих ежедневных фактов: " + parts[2], nil
	}
	return "Формат: /facts status|publish|on|off|time HH:MM", nil
}

func (s *Service) Materialize(ctx context.Context) (int, error) {
	if !s.active {
		return 0, nil
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, setting := range settings {
		if !setting.Enabled {
			continue
		}
		zone, err := time.LoadLocation(setting.Timezone)
		if err != nil {
			return count, fmt.Errorf("workspace %s timezone: %w", setting.WorkspaceID, err)
		}
		local := s.now().In(zone)
		date := localDay(local, zone)
		due := time.Date(local.Year(), local.Month(), local.Day(), setting.Minute/60, setting.Minute%60, 0, 0, zone)
		if local.After(due.Add(2 * time.Hour)) {
			date = date.AddDate(0, 0, 1)
			due = due.AddDate(0, 0, 1)
		}
		created, err := s.store.ReserveDaily(ctx, setting.WorkspaceID, date, due.UTC())
		if errors.Is(err, ErrNoFact) {
			continue
		}
		if err != nil {
			return count, err
		}
		if created {
			count++
		}
	}
	return count, nil
}

func localDay(now time.Time, zone *time.Location) time.Time {
	local := now.In(zone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Service) Ingest(ctx context.Context, candidates []Candidate) (int, error) {
	count := 0
	for _, candidate := range candidates {
		if candidate.Category != "TEA" && candidate.Category != "CULTURE" ||
			len([]rune(candidate.TextRU)) < 10 || len([]rune(candidate.TextRU)) > 320 ||
			!strings.HasPrefix(candidate.SourceURL, "https://") || candidate.SourceID == "" {
			continue
		}
		hash := sha256.Sum256([]byte(candidate.Category + "\x00" + candidate.SourceID + "\x00" + candidate.TextRU))
		if err := s.store.InsertFact(ctx, candidate, hex.EncodeToString(hash[:])); err != nil {
			return count, fmt.Errorf("store fact %s: %w", strconv.Quote(candidate.SourceID), err)
		}
		count++
	}
	return count, nil
}
