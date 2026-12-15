package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/google/uuid"
)

var ErrForbidden = errors.New("not allowed to manage this session")

const (
	defaultFormat     = "unspecified"
	staleButton       = "Кнопка устарела"
	staleCard         = "Карточка устарела"
	unreserveAction   = "unreserve"
	unknownTea        = "Чай пока не выбран"
	adminRole         = "ADMIN"
	openRequest       = "OPEN"
	commandTimezone   = "/timezone"
	commandGroupPlace = "/groupplace"
	commandDMFlag     = "/dmflag"
	commandRetention  = "/retention"
	commandRole       = "/role"
	commandNLP        = "/nlp"
	commandShadow     = "/shadow"
	offValue          = "off"
	privateChatType   = "private"
	nlpModeSetting    = "nlp_mode"
	nlpShadowMode     = "SHADOW"
	nlpAIShadowMode   = "AI_SHADOW"
	nlpAutoMode       = "CHAT_AUTO"
)

type Service struct {
	store        Store
	botID        int64
	now          func() time.Time
	requestTTL   time.Duration
	classifier   IntentClassifier
	aiEnabled    bool
	aiDailyLimit int
}

func New(store Store, botID int64, now func() time.Time, requestTTL ...time.Duration) *Service {
	if now == nil {
		now = time.Now
	}
	ttl := time.Hour
	if len(requestTTL) > 0 && requestTTL[0] >= time.Minute && requestTTL[0] <= 24*time.Hour {
		ttl = requestTTL[0]
	}
	return &Service{store: store, botID: botID, now: now, requestTTL: ttl}
}

// ConfigureIntentAI is called once at startup before the service handles updates.
func (s *Service) ConfigureIntentAI(classifier IntentClassifier, dailyLimit int) {
	if classifier == nil || dailyLimit < 1 {
		return
	}
	s.classifier, s.aiEnabled, s.aiDailyLimit = classifier, true, dailyLimit
}

func Handles(update identity.Update) bool {
	if update.Callback != nil {
		return strings.HasPrefix(update.Callback.Data, "s:") || strings.HasPrefix(update.Callback.Data, "r:") || strings.HasPrefix(update.Callback.Data, "sh:")
	}
	if update.Message == nil {
		return false
	}
	if update.Message.Chat.Type == privateChatType {
		return Command(update.Message.Text) == commandShadow
	}
	if update.Message.Text != "" && !strings.HasPrefix(strings.TrimSpace(update.Message.Text), "/") {
		return true
	}
	switch Command(update.Message.Text) {
	case commandShu, commandTea, "/now", "/schedule", "/stats", "/status", commandShadow, commandTimezone, commandGroupPlace, commandDMFlag, commandRetention, commandRole, commandNLP, "/ready", "/finish", "/cancel", "/repeat", "/request", "/settea", "/time", "/place", "/capacity", "/format", commandTimer, "/timerrecipe", commandTimerPreset, commandNotify, commandQuiet:
		return true
	default:
		return false
	}
}

func (s *Service) Process(ctx context.Context, update identity.Update) (identity.Result, error) {
	result := identity.Result{}
	if update.Callback != nil {
		result.CallbackID = update.Callback.ID
	}
	var intent IntentResult
	var intentMode string
	if update.Message != nil && isOrdinaryGroupMessage(*update.Message) {
		var err error
		intent, intentMode, err = s.prepareIntent(ctx, *update.Message)
		if err != nil {
			return result, err
		}
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inserted, err := tx.RecordUpdate(ctx, s.botID, update.UpdateID)
	if err != nil {
		return result, err
	}
	if !inserted {
		result.CallbackText = "Уже обработано"
		return result, nil
	}
	if update.Message != nil {
		err = s.processMessage(ctx, tx, update.UpdateID, *update.Message, intent, intentMode)
	} else if update.Callback != nil {
		if strings.HasPrefix(update.Callback.Data, "sh:") {
			result.CallbackText, err = s.shadowCallback(ctx, tx, update.UpdateID, *update.Callback)
		} else {
			result.CallbackText, err = s.callback(ctx, tx, update.UpdateID, *update.Callback)
		}
	}
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func isOrdinaryGroupMessage(msg identity.Message) bool {
	return msg.Chat.Type != privateChatType && msg.Text != "" && !strings.HasPrefix(strings.TrimSpace(msg.Text), "/")
}

func (s *Service) processMessage(ctx context.Context, tx Tx, updateID int64, msg identity.Message, intent IntentResult, intentMode string) error {
	switch {
	case msg.Chat.Type == privateChatType:
		return s.shadowReview(ctx, tx, updateID, msg)
	case Command(msg.Text) == commandShadow:
		if msg.From == nil || msg.From.IsBot {
			return nil
		}
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Откройте личный чат с ботом и отправьте /shadow. В режиме ai-shadow обычные сообщения не получают ответа в группе.")
	case isOrdinaryGroupMessage(msg):
		return s.observeIntent(ctx, tx, updateID, msg, intent, intentMode)
	default:
		return s.message(ctx, tx, updateID, msg)
	}
}

func (s *Service) message(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	if msg.From == nil || msg.From.IsBot || msg.From.ID == s.botID {
		return nil
	}
	actor, err := tx.Actor(ctx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	now := s.now().UTC()
	cmd := Command(msg.Text)
	switch cmd {
	case commandShu, commandTea:
		zone, err := time.LoadLocation(actor.Timezone)
		if err != nil {
			return err
		}
		spec, err := ParseCreate(msg.Text, now, zone)
		if err != nil {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /shu, /tea [название], /tea в HH:MM или /tea в YYYY-MM-DD HH:MM")
		}
		return s.create(ctx, tx, updateID, actor, msg.Chat.ID, msg.MessageThreadID, spec)
	case "/repeat":
		return s.repeat(ctx, tx, updateID, actor, msg.Chat.ID, msg.MessageThreadID)
	case "/now":
		return s.nowList(ctx, tx, updateID, actor, msg.Chat.ID, msg.MessageThreadID)
	case "/schedule":
		return s.scheduleList(ctx, tx, updateID, actor, msg.Chat.ID, msg.MessageThreadID)
	case "/stats":
		return s.stats(ctx, tx, updateID, actor, msg)
	case "/status":
		return s.status(ctx, tx, updateID, actor, msg)
	case "/request":
		return s.createRequest(ctx, tx, updateID, actor, msg.Chat.ID, msg.MessageThreadID, arguments(msg.Text))
	case commandTimerPreset, commandNotify, commandQuiet:
		return s.adminSettingsCommand(ctx, tx, updateID, actor, msg)
	case commandTimezone, commandGroupPlace, commandDMFlag, commandRetention, commandRole, commandNLP:
		return s.workspaceAdminCommand(ctx, tx, updateID, actor, msg)
	default:
		return s.masterCommand(ctx, tx, updateID, actor, msg)
	}
}

func (s *Service) create(ctx context.Context, tx Tx, updateID int64, actor Actor, chatID, threadID int64, spec CreateSpec) error {
	_, err := s.createSession(ctx, tx, actor, chatID, threadID, spec, strconv.FormatInt(updateID, 10))
	if errors.Is(err, ErrConflict) {
		return s.reply(ctx, tx, updateID, chatID, threadID, "У вас уже есть активное чаепитие здесь. Завершите его или откройте /now.")
	}
	return err
}

func (s *Service) createSession(ctx context.Context, tx Tx, actor Actor, chatID, threadID int64, spec CreateSpec, correlation string) (domain.Session, error) {
	now := s.now().UTC()
	session := domain.Session{Workspace: actor.WorkspaceID, Master: actor.UserID, ChatID: chatID, ThreadID: threadID,
		Title: spec.Title, TeaType: spec.TeaType, Format: defaultFormat, Place: actor.DefaultPlace, Status: spec.Status, Version: 1, PlannedAt: spec.PlannedAt}
	if spec.Status == domain.Preparing {
		session.StartedAt = &now
	}
	if err := tx.CreateSession(ctx, &session); err != nil {
		return domain.Session{}, err
	}
	if err := tx.SyncSessionJobs(ctx, session, "TeaSessionCreated", now); err != nil {
		return domain.Session{}, err
	}
	return session, tx.Event(ctx, "TeaSessionCreated", actor.WorkspaceID, session.ID, session.Version, correlation, now)
}

func (s *Service) repeat(ctx context.Context, tx Tx, updateID int64, actor Actor, chatID, threadID int64) error {
	last, err := tx.LastCompleted(ctx, actor.WorkspaceID, actor.UserID)
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Завершённых чаепитий для повтора пока нет.")
	}
	if err != nil {
		return err
	}
	spec := CreateSpec{Title: last.Title, TeaType: last.TeaType, Status: domain.Preparing}
	now := s.now().UTC()
	session := domain.Session{Workspace: actor.WorkspaceID, Master: actor.UserID, ChatID: chatID, ThreadID: threadID,
		Title: spec.Title, TeaType: spec.TeaType, Format: last.Format, Place: actor.DefaultPlace, Status: domain.Preparing, Version: 1, StartedAt: &now}
	if err := tx.CreateSession(ctx, &session); err != nil {
		if errors.Is(err, ErrConflict) {
			return s.reply(ctx, tx, updateID, chatID, threadID, "У вас уже есть активное чаепитие здесь. Завершите его перед повтором.")
		}
		return err
	}
	return tx.Event(ctx, "TeaSessionCreated", actor.WorkspaceID, session.ID, 1, strconv.FormatInt(updateID, 10), now)
}

func (s *Service) nowList(ctx context.Context, tx Tx, updateID int64, actor Actor, chatID, threadID int64) error {
	sessions, err := tx.CurrentSessions(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Сейчас активных чаепитий нет.")
	}
	var lines []string
	for _, session := range sessions {
		title := session.Title
		if title == "" {
			title = unknownTea
		}
		lines = append(lines, fmt.Sprintf("🍵 %s · %s · #%s", title, session.Status, session.ID[:8]))
	}
	return s.reply(ctx, tx, updateID, chatID, threadID, strings.Join(lines, "\n"))
}

func (s *Service) scheduleList(ctx context.Context, tx Tx, updateID int64, actor Actor, chatID, threadID int64) error {
	list, err := tx.PlannedSessions(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	rules, err := tx.ScheduleRules(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	if len(list) == 0 && len(rules) == 0 {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Запланированных чаепитий нет.")
	}
	zone, err := time.LoadLocation(actor.Timezone)
	if err != nil {
		return err
	}
	lines := []string{"🗓 Запланированные чаепития"}
	for _, session := range list {
		if session.PlannedAt == nil {
			continue
		}
		title := session.Title
		if title == "" {
			title = unknownTea
		}
		lines = append(lines, fmt.Sprintf("• %s · %s · #%s", session.PlannedAt.In(zone).Format("02.01 15:04"), title, session.ID[:8]))
	}
	for _, rule := range rules {
		title := rule.Title
		if title == "" {
			title = unknownTea
		}
		line := fmt.Sprintf("• %s · регулярно %s %02d:%02d (%s) · #%s", title,
			scheduleDays(rule.WeekdaysMask), rule.LocalTimeMinutes/60, rule.LocalTimeMinutes%60,
			rule.Timezone, rule.ID[:8])
		if len(strings.Join(lines, "\n"))+len(line)+1 > identity.MaxMessageBytes {
			break
		}
		lines = append(lines, line)
	}
	return s.reply(ctx, tx, updateID, chatID, threadID, strings.Join(lines, "\n"))
}

func scheduleDays(mask int) string {
	if mask == 127 {
		return "ежедневно"
	}
	if mask == 62 {
		return "будни"
	}
	labels := []string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"}
	var days []string
	for day, label := range labels {
		if mask&(1<<day) != 0 {
			days = append(days, label)
		}
	}
	return strings.Join(days, ",")
}

func (s *Service) masterCommand(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message) error {
	list, err := tx.ActiveByMaster(ctx, actor.WorkspaceID, actor.UserID)
	if err != nil {
		return err
	}
	if actor.Role == adminRole {
		list, err = tx.ActiveForAdmin(ctx, actor.WorkspaceID)
		if err != nil {
			return err
		}
	}
	arg := arguments(msg.Text)
	if strings.HasPrefix(arg, "#") {
		return s.masterCommandByID(ctx, tx, updateID, actor, msg, list, arg)
	}
	if len(list) == 0 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Активного чаепития нет. Начните с /shu или /tea.")
	}
	if len(list) > 1 {
		return s.chooseSession(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, list, Command(msg.Text))
	}
	session, err := tx.FindSession(ctx, actor.WorkspaceID, list[0].ID, true)
	if err != nil {
		return err
	}
	return s.changeSession(ctx, tx, updateID, actor, &session, Command(msg.Text), arguments(msg.Text), msg.Chat.ID, msg.MessageThreadID)
}

func (s *Service) masterCommandByID(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message, list []domain.Session, arg string) error {
	parts := strings.SplitN(arg, " ", 2)
	shortID := strings.TrimPrefix(parts[0], "#")
	if len(shortID) < 8 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "ID слишком короткий.")
	}
	for _, candidate := range list {
		if !strings.HasPrefix(candidate.ID, shortID) {
			continue
		}
		session, err := tx.FindSession(ctx, actor.WorkspaceID, candidate.ID, true)
		if err != nil {
			return err
		}
		value := ""
		if len(parts) == 2 {
			value = strings.TrimSpace(parts[1])
		}
		return s.changeSession(ctx, tx, updateID, actor, &session, Command(msg.Text), value, msg.Chat.ID, msg.MessageThreadID)
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чаепитие с таким ID не найдено.")
}

func (s *Service) chooseSession(ctx context.Context, tx Tx, updateID, chatID, threadID int64, list []domain.Session, action string) error {
	lines := make([]string, 0, len(list))
	for _, session := range list {
		label := session.Title
		if label == "" {
			label = unknownTea
		}
		lines = append(lines, "#"+session.ID[:8]+" · "+label)
	}
	return s.reply(ctx, tx, updateID, chatID, threadID, "Выберите чаепитие: "+strings.Join(lines, "; ")+". Повторите "+action+" #ID [аргумент].")
}

func (s *Service) changeSession(ctx context.Context, tx Tx, updateID int64, actor Actor, session *domain.Session, cmd, arg string, chatID, threadID int64) error {
	if session.Master != actor.UserID && actor.Role != adminRole {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Управлять чаепитием может мастер или администратор.")
	}
	now := s.now().UTC()
	if cmd == commandTimer {
		return s.timerCommand(ctx, tx, updateID, actor, session, arg, chatID, threadID, now)
	}
	if cmd == "/timerrecipe" {
		return s.recipeTimerCommand(ctx, tx, updateID, actor, session, arg, chatID, threadID)
	}
	event, err := s.applySessionChange(ctx, tx, actor, session, cmd, arg, now)
	if err != nil {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Действие недоступно или формат неверен. Используйте /time, /place, /capacity, /format, /settea.")
	}
	if event == "" {
		return nil
	}
	if err := tx.SaveSession(ctx, session); err != nil {
		return err
	}
	if err := tx.SyncSessionJobs(ctx, *session, event, now); err != nil {
		return err
	}
	return tx.Event(ctx, event, actor.WorkspaceID, session.ID, session.Version, strconv.FormatInt(updateID, 10), now)
}

func (s *Service) recipeTimerCommand(ctx context.Context, tx Tx, updateID int64, actor Actor, session *domain.Session, arg string, chatID, threadID int64) error {
	parts := strings.Fields(arg)
	if len(parts) != 2 {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Формат: /timerrecipe UUID_рецепта номер_пролива")
	}
	step, err := strconv.Atoi(parts[1])
	if err != nil {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Номер пролива должен быть целым числом.")
	}
	if err := s.startRecipeTimer(ctx, tx, actor, session, parts[0], step, strconv.FormatInt(updateID, 10)); err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, domain.ErrTransition) {
			return s.reply(ctx, tx, updateID, chatID, threadID, "Рецепт или пролив недоступен для этого чаепития.")
		}
		return err
	}
	return s.reply(ctx, tx, updateID, chatID, threadID, "Таймер пролива запущен.")
}

func (s *Service) applySessionChange(ctx context.Context, tx Tx, actor Actor, session *domain.Session, cmd, arg string, now time.Time) (string, error) {
	switch cmd {
	case "/ready":
		return transitionEvent(session, domain.Ready, now, "TeaSessionReady")
	case "/finish":
		return transitionEvent(session, domain.Completed, now, "TeaSessionCompleted")
	case "/cancel":
		return transitionEvent(session, domain.Canceled, now, "TeaSessionCanceled")
	case "/settea":
		if session.Status == domain.Completed || session.Status == domain.Canceled {
			return "", domain.ErrTransition
		}
		if teaID, ok := strings.CutPrefix(arg, "catalog "); ok {
			return selectCatalogTea(ctx, tx, session, teaID)
		}
		if arg == "" || len([]rune(arg)) > 80 {
			return "", ErrSyntax
		}
		if session.Title == arg && session.TeaItemID == "" {
			return "", nil
		}
		session.Title = arg
		session.TeaItemID = ""
		session.TeaType = ""
		session.Version++
		return "TeaSelected", nil
	case "/place":
		if arg == "" || len([]rune(arg)) > 80 {
			return "", ErrSyntax
		}
		if session.Place == arg {
			return "", nil
		}
		session.Place = arg
		session.Version++
		return "SessionPlaceChanged", nil
	case "/format":
		if arg != "gongfu" && arg != "mugs" && arg != defaultFormat {
			return "", ErrSyntax
		}
		if session.Format == arg {
			return "", nil
		}
		session.Format = arg
		session.Version++
		return "SessionFormatChanged", nil
	case "/capacity":
		return changeCapacity(ctx, tx, session, arg)
	case "/time":
		zone, err := time.LoadLocation(actor.Timezone)
		if err != nil {
			return "", err
		}
		when, err := ParseLocalTime(arg, now, zone)
		if err != nil {
			return "", err
		}
		if session.PlannedAt != nil && session.PlannedAt.Equal(when) {
			return "", nil
		}
		session.PlannedAt = &when
		session.Version++
		return "SessionRescheduled", nil
	default:
		return "", ErrSyntax
	}
}

func selectCatalogTea(ctx context.Context, tx Tx, session *domain.Session, teaID string) (string, error) {
	if _, err := uuid.Parse(teaID); err != nil {
		return "", ErrSyntax
	}
	if session.Status == domain.Completed || session.Status == domain.Canceled {
		return "", domain.ErrTransition
	}
	tea, err := tx.AvailableCatalogTea(ctx, session.Workspace, teaID)
	if err != nil {
		return "", err
	}
	if session.TeaItemID == tea.ID {
		return "", nil
	}
	session.TeaItemID, session.Title, session.TeaType = tea.ID, tea.Name, tea.Category
	session.Version++
	return "TeaSelected", nil
}

// SelectTea attaches an available catalog tea to an existing session without changing availability.
func (s *Service) SelectTea(ctx context.Context, chatID, telegramID int64, sessionID, teaID string,
	expectedVersion int64) (domain.Session, error) {
	if _, err := uuid.Parse(sessionID); err != nil {
		return domain.Session{}, ErrNotFound
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, "", false)
	if err != nil {
		return domain.Session{}, err
	}
	session, err := tx.FindSession(ctx, actor.WorkspaceID, sessionID, true)
	if err != nil {
		return domain.Session{}, err
	}
	if session.ChatID != chatID || session.Master != actor.UserID && actor.Role != adminRole {
		return domain.Session{}, ErrForbidden
	}
	if session.Version != expectedVersion {
		return domain.Session{}, ErrConflict
	}
	event, err := selectCatalogTea(ctx, tx, &session, teaID)
	if err != nil {
		return domain.Session{}, err
	}
	if event != "" {
		if err := tx.SaveSession(ctx, &session); err != nil {
			return domain.Session{}, err
		}
		if err := tx.Event(ctx, event, actor.WorkspaceID, session.ID, session.Version, uuid.NewString(), s.now().UTC()); err != nil {
			return domain.Session{}, err
		}
	}
	return session, tx.Commit(ctx)
}

func transitionEvent(session *domain.Session, next domain.Status, now time.Time, event string) (string, error) {
	changed, err := session.Transition(next, now)
	if err != nil || !changed {
		return "", err
	}
	return event, nil
}

func changeCapacity(ctx context.Context, tx Tx, session *domain.Session, arg string) (string, error) {
	capacity, err := ParseCapacity(arg)
	if err != nil {
		return "", err
	}
	counts, err := tx.Counts(ctx, session.ID)
	if err != nil {
		return "", err
	}
	if err := session.CanSetCapacity(capacity, counts.Reserved); err != nil {
		return "", err
	}
	if (capacity == nil && session.Capacity == nil) || (capacity != nil && session.Capacity != nil && *capacity == *session.Capacity) {
		return "", nil
	}
	session.Capacity = capacity
	session.Version++
	return "SessionCapacityChanged", nil
}

func (s *Service) createRequest(ctx context.Context, tx Tx, updateID int64, actor Actor, chatID, threadID int64, teaType string) error {
	if len([]rune(teaType)) > 80 {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Слишком длинное название чая.")
	}
	now := s.now().UTC()
	r := Request{WorkspaceID: actor.WorkspaceID, RequesterID: actor.UserID, ChatID: chatID, ThreadID: threadID,
		TeaType: teaType, Status: openRequest, ExpiresAt: now.Add(s.requestTTL), Version: 1}
	if err := tx.CreateRequest(ctx, &r); err != nil {
		return err
	}
	if err := tx.ScheduleExpiry(ctx, r.WorkspaceID, r.ID, r.ExpiresAt); err != nil {
		return err
	}
	return tx.Event(ctx, "TeaRequestCreated", r.WorkspaceID, r.ID, 1, strconv.FormatInt(updateID, 10), now)
}

func parseCallback(data string) (kind, action, id string, version int64, ok bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 4 || (parts[0] != "s" && parts[0] != "r") {
		return
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return
	}
	v, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || v < 1 {
		return
	}
	return parts[0], parts[1], parts[2], v, true
}

func (s *Service) callback(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	if cb.Message == nil || cb.From.IsBot || cb.Message.Chat.Type == "private" || len(cb.Data) > 64 {
		return "Кнопка недоступна", nil
	}
	kind, action, id, version, ok := parseCallback(cb.Data)
	if !ok {
		return staleButton, nil
	}
	actor, err := tx.Actor(ctx, cb.Message.Chat.ID, cb.From.ID, cb.From.FirstName, false)
	if errors.Is(err, ErrNotFound) {
		return "Нет доступа", nil
	}
	if err != nil {
		return "", err
	}
	if kind == "r" {
		if action == "accept" {
			return s.acceptRequest(ctx, tx, updateID, actor, cb, id, version)
		}
		if action == timerCancel {
			return s.cancelRequest(ctx, tx, updateID, actor, cb, id, version)
		}
		return staleButton, nil
	}
	return s.sessionCallback(ctx, tx, updateID, actor, cb, id, action, version)
}

func (s *Service) sessionCallback(ctx context.Context, tx Tx, updateID int64, actor Actor, cb identity.CallbackQuery, id, action string, version int64) (string, error) {
	session, err := tx.FindSession(ctx, actor.WorkspaceID, id, true)
	if errors.Is(err, ErrNotFound) {
		return staleCard, nil
	}
	if err != nil {
		return "", err
	}
	if session.ChatID != cb.Message.Chat.ID || (session.CardMessageID != 0 && session.CardMessageID != cb.Message.MessageID) {
		return staleCard, nil
	}
	now := s.now().UTC()
	switch action {
	case "going", "later", "cup", "skip", unreserveAction, "checkin":
		return s.participationCallback(ctx, tx, updateID, actor, &session, action, now)
	case timerWater:
		return s.waterCallback(ctx, tx, updateID, actor, &session, version, now)
	case "time":
		return "Используйте /time HH:MM или /time YYYY-MM-DD HH:MM", nil
	case "settea":
		return "Используйте /settea название", nil
	case "capacity":
		return "Используйте /capacity N или /capacity off", nil
	default:
		if session.Master != actor.UserID && actor.Role != adminRole {
			return "Только мастер или администратор", nil
		}
		if session.Version != version {
			return staleCard, nil
		}
		var next domain.Status
		switch action {
		case "begin":
			next = domain.Preparing
		case "brew":
			next = domain.Brewing
		case "ready":
			next = domain.Ready
		case "finish":
			next = domain.Completed
		case timerCancel:
			next = domain.Canceled
		default:
			return staleButton, nil
		}
		changed, err := session.Transition(next, now)
		if errors.Is(err, domain.ErrTransition) {
			return "Переход недоступен", nil
		}
		if err != nil {
			return "", err
		}
		if !changed {
			return "Уже выполнено", nil
		}
		if err := tx.SaveSession(ctx, &session); err != nil {
			return "", err
		}
		if err := tx.SyncSessionJobs(ctx, session, "TeaSessionStatusChanged", now); err != nil {
			return "", err
		}
		if err := tx.Event(ctx, "TeaSessionStatusChanged", actor.WorkspaceID, id, session.Version, strconv.FormatInt(updateID, 10), now); err != nil {
			return "", err
		}
		return "Карточка обновляется", nil
	}
}

func (s *Service) participationCallback(ctx context.Context, tx Tx, updateID int64, actor Actor, session *domain.Session, action string, now time.Time) (string, error) {
	current, err := tx.Participation(ctx, session.ID, actor.UserID)
	if err != nil {
		return "", err
	}
	if action == "checkin" {
		if current.Attended {
			return "Уже отмечено", nil
		}
		if err := session.CanCheckIn(now); err != nil {
			return "Отметка посещения недоступна", nil
		}
		if err := tx.SetParticipation(ctx, session.Workspace, session.ID, actor.UserID, current.RSVP, true, now); err != nil {
			return "", err
		}
		session.Version++
		if err := tx.SaveSession(ctx, session); err != nil {
			return "", err
		}
		return "Я пил чай — отмечено", tx.Event(ctx, "AttendanceConfirmed", session.Workspace, session.ID, session.Version, strconv.FormatInt(updateID, 10), now)
	}
	target := map[string]domain.RSVP{"going": domain.Going, "later": domain.Later, "cup": domain.SaveCup, "skip": domain.Skip, unreserveAction: ""}[action]
	if target == "" && action != unreserveAction {
		return staleButton, nil
	}
	changed, err := s.updateRSVP(ctx, tx, actor, session, current, target, now, strconv.FormatInt(updateID, 10))
	if errors.Is(err, domain.ErrCapacity) {
		return "Свободных мест нет", nil
	}
	if errors.Is(err, domain.ErrTransition) {
		return "Чаепитие уже закрыто", nil
	}
	if err != nil {
		return "", err
	}
	if !changed {
		return "Уже учтено", nil
	}
	return "Ответ обновлён", nil
}

func (s *Service) updateRSVP(ctx context.Context, tx Tx, actor Actor, session *domain.Session, current Participation,
	target domain.RSVP, now time.Time, correlation string) (bool, error) {
	if current.RSVP == target {
		return false, nil
	}
	counts, err := tx.Counts(ctx, session.ID)
	if err != nil {
		return false, err
	}
	if err := session.CanReserve(current.RSVP, target, counts.Reserved); err != nil {
		return false, err
	}
	if err := tx.SetParticipation(ctx, session.Workspace, session.ID, actor.UserID, target, false, now); err != nil {
		return false, err
	}
	session.Version++
	if err := tx.SaveSession(ctx, session); err != nil {
		return false, err
	}
	return true, tx.Event(ctx, "ParticipationChanged", session.Workspace, session.ID, session.Version, correlation, now)
}

func (s *Service) acceptRequest(ctx context.Context, tx Tx, updateID int64, actor Actor, cb identity.CallbackQuery, id string, version int64) (string, error) {
	r, err := tx.FindRequest(ctx, actor.WorkspaceID, id)
	if errors.Is(err, ErrNotFound) {
		return "Запрос не найден", nil
	}
	if err != nil {
		return "", err
	}
	if r.ChatID != cb.Message.Chat.ID || (r.MessageID != 0 && r.MessageID != cb.Message.MessageID) {
		return staleCard, nil
	}
	now := s.now().UTC()
	if r.Status != openRequest || r.Version != version || !now.Before(r.ExpiresAt) {
		return "Запрос уже закрыт", nil
	}
	session := domain.Session{Workspace: r.WorkspaceID, Master: actor.UserID, ChatID: r.ChatID, ThreadID: r.ThreadID,
		Title: r.TeaType, TeaType: r.TeaType, Format: defaultFormat, Place: actor.DefaultPlace, Status: domain.Preparing, Version: 1, StartedAt: &now}
	if err := tx.CreateSession(ctx, &session); err != nil {
		if errors.Is(err, ErrConflict) {
			return "У вас уже есть активное чаепитие здесь", nil
		}
		return "", err
	}
	if err := tx.AcceptRequest(ctx, r, actor.UserID, session.ID, now); err != nil {
		return "", err
	}
	if err := tx.Event(ctx, "TeaRequestAccepted", r.WorkspaceID, r.ID, r.Version+1, strconv.FormatInt(updateID, 10), now); err != nil {
		return "", err
	}
	if err := tx.Event(ctx, "TeaSessionCreated", r.WorkspaceID, session.ID, 1, strconv.FormatInt(updateID, 10), now); err != nil {
		return "", err
	}
	return "Мастер найден", nil
}

func (s *Service) cancelRequest(ctx context.Context, tx Tx, updateID int64, actor Actor, cb identity.CallbackQuery, id string, version int64) (string, error) {
	r, err := tx.FindRequest(ctx, actor.WorkspaceID, id)
	if errors.Is(err, ErrNotFound) {
		return staleCard, nil
	}
	if err != nil {
		return "", err
	}
	if r.ChatID != cb.Message.Chat.ID || (r.MessageID != 0 && r.MessageID != cb.Message.MessageID) {
		return staleCard, nil
	}
	if r.RequesterID != actor.UserID && actor.Role != adminRole {
		return "Только автор запроса или администратор", nil
	}
	if r.Status != openRequest || r.Version != version {
		return "Запрос уже закрыт", nil
	}
	if err := tx.CancelRequest(ctx, r); err != nil {
		return "", err
	}
	return "Запрос отменён", tx.Event(ctx, "TeaRequestCanceled", r.WorkspaceID, r.ID, r.Version+1, strconv.FormatInt(updateID, 10), s.now().UTC())
}

func (s *Service) reply(ctx context.Context, tx Tx, updateID, chatID, threadID int64, text string) error {
	return s.replyMarkup(ctx, tx, updateID, chatID, threadID, text, nil)
}

func (s *Service) replyMarkup(ctx context.Context, tx Tx, updateID, chatID, threadID int64, text string, rows [][]identity.Button) error {
	req := identity.SendMessageRequest{ChatID: chatID, MessageThreadID: threadID, Text: text}
	if len(rows) > 0 {
		req.ReplyMarkup = &identity.Markup{InlineKeyboard: rows}
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, "session_reply", chatID, threadID, data)
}
