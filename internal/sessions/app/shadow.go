package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/google/uuid"
)

const shadowTTL = 7 * 24 * time.Hour
const aiIntentTimeout = 5 * time.Second

var shadowLabels = []struct {
	code  string
	kind  IntentKind
	title string
}{
	{"n", NoAction, "Нет действия"},
	{"c", CreateSession, "Создать"},
	{"p", StartPreparation, "Подготовка"},
	{"b", MarkBrewing, "Заливаю"},
	{"r", MarkReady, "Готово"},
}

func (s *Service) prepareIntent(ctx context.Context, msg identity.Message) (IntentResult, string, error) {
	if !s.aiEnabled || msg.From == nil || msg.From.IsBot || msg.From.ID == s.botID ||
		msg.ForwardOrigin != nil || msg.Quote != nil || msg.ReplyToMessage != nil ||
		msg.Text == "" || len(msg.Text) > 1024 || msg.MessageID <= 0 {
		return IntentResult{}, "", nil
	}
	if hasPrivateIntentData(msg.Text) {
		return IntentResult{}, "", nil
	}
	if msg.Date > 0 {
		age := s.now().UTC().Sub(time.Unix(msg.Date, 0).UTC())
		if age > 5*time.Minute || age < -time.Minute {
			return IntentResult{}, "", nil
		}
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return IntentResult{}, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	workspaceID, actorID, mode, err := tx.ShadowContext(ctx, msg.Chat.ID, msg.From.ID)
	if errors.Is(err, ErrNotFound) {
		return IntentResult{}, "", nil
	}
	if err != nil || mode != nlpAIShadowMode && mode != nlpAutoMode {
		return IntentResult{}, "", err
	}
	if actorID == "" {
		actorID = "telegram:" + strconv.FormatInt(msg.From.ID, 10)
	}
	sessions, err := tx.IntentSessions(ctx, workspaceID, msg.Chat.ID, msg.MessageThreadID)
	if err != nil {
		return IntentResult{}, "", err
	}
	allowed, err := tx.ReserveIntentCall(ctx, workspaceID, s.now().UTC(), s.aiDailyLimit)
	if err != nil {
		return IntentResult{}, "", err
	}
	if !allowed {
		return noAction("budget_exhausted"), mode, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return IntentResult{}, "", err
	}
	input := intentInput(msg, workspaceID, actorID, sessions)
	callCtx, cancel := context.WithTimeout(ctx, aiIntentTimeout)
	defer cancel()
	result, err := s.classifier.Classify(callCtx, input)
	if err != nil {
		return noAction("model_unavailable"), mode, nil
	}
	return result, mode, nil
}

func intentInput(msg identity.Message, workspaceID, actorID string, sessions []domain.Session) IntentInput {
	input := IntentInput{Text: msg.Text, WorkspaceID: workspaceID, ActorID: actorID,
		ChatID: msg.Chat.ID, ThreadID: msg.MessageThreadID,
		IsForward: msg.ForwardOrigin != nil, IsQuote: msg.Quote != nil,
		IsReply: msg.ReplyToMessage != nil, Sessions: sessions}
	if msg.ReplyToMessage != nil {
		for _, session := range sessions {
			if session.CardMessageID == msg.ReplyToMessage.MessageID {
				input.ReplyToCardID = session.CardMessageID
				break
			}
		}
	}
	return input
}

func (s *Service) observeIntent(ctx context.Context, tx Tx, updateID int64, msg identity.Message, candidate IntentResult, preflightMode string) error {
	if msg.From == nil || msg.From.IsBot || msg.From.ID == s.botID || msg.MessageID <= 0 {
		return nil
	}
	workspaceID, actorID, mode, err := tx.ShadowContext(ctx, msg.Chat.ID, msg.From.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil || mode != nlpShadowMode && mode != nlpAIShadowMode && mode != nlpAutoMode {
		return err
	}
	if actorID == "" {
		actorID = "telegram:" + strconv.FormatInt(msg.From.ID, 10)
	}
	sessions, err := tx.IntentSessions(ctx, workspaceID, msg.Chat.ID, msg.MessageThreadID)
	if err != nil {
		return err
	}
	input := intentInput(msg, workspaceID, actorID, sessions)
	var result IntentResult
	if mode == nlpShadowMode {
		result = EvaluateIntent(input)
	} else {
		if !s.aiEnabled || preflightMode != mode {
			return nil
		}
		result = candidate
		if result.Kind != NoAction {
			result = ValidateAIIntent(input, result)
		}
	}
	sourceAt := time.Unix(msg.Date, 0).UTC()
	if msg.Date <= 0 {
		sourceAt = s.now().UTC()
	}
	version := 1
	if mode != nlpShadowMode {
		version = 2
	}
	inserted, err := tx.SaveIntentObservation(ctx, IntentObservation{WorkspaceID: workspaceID,
		ChatID: msg.Chat.ID, ThreadID: msg.MessageThreadID, MessageID: msg.MessageID,
		EvaluatorVersion: version, SourceAt: sourceAt, Candidate: string(result.Kind), ReasonCode: result.ReasonCode, CreatedAt: s.now().UTC()})
	if err != nil {
		return err
	}
	if !inserted || mode != nlpAutoMode || result.Kind == NoAction {
		return nil
	}
	actor, err := tx.Actor(ctx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true)
	if err != nil {
		return err
	}
	if actor.WorkspaceID != workspaceID || actor.UserID != actorID && !strings.HasPrefix(actorID, "telegram:") {
		return nil
	}
	title := strings.TrimSpace(result.Title)
	if result.Kind == StartPreparation {
		title = strings.TrimSpace(result.TeaType)
	}
	spec := CreateSpec{Title: title, TeaType: result.TeaType, Status: domain.Preparing}
	if result.DelaySeconds > 0 {
		when := s.now().UTC().Add(time.Duration(result.DelaySeconds) * time.Second)
		spec.PlannedAt, spec.Status = &when, domain.Planned
	}
	_, err = s.createSession(ctx, tx, actor, msg.Chat.ID, msg.MessageThreadID, spec, strconv.FormatInt(updateID, 10))
	if errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

func (s *Service) shadowReview(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	if msg.From == nil || msg.From.IsBot || msg.Chat.ID != msg.From.ID {
		return nil
	}
	if strings.TrimSpace(arguments(msg.Text)) == "report" {
		return s.shadowReport(ctx, tx, updateID, msg.Chat.ID)
	}
	return s.shadowNext(ctx, tx, updateID, msg.Chat.ID)
}

func (s *Service) shadowCallback(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	if cb.From.IsBot || cb.Message == nil || cb.Message.Chat.Type != privateChatType ||
		cb.Message.Chat.ID != cb.From.ID || len(cb.Data) > 64 {
		return "Кнопка недоступна", nil
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) != 3 || parts[0] != "sh" {
		return staleButton, nil
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return staleButton, nil
	}
	var kind IntentKind
	for _, label := range shadowLabels {
		if label.code == parts[2] {
			kind = label.kind
			break
		}
	}
	if kind == "" {
		return staleButton, nil
	}
	updated, err := tx.LabelIntentObservation(ctx, cb.From.ID, parts[1], kind, s.now().UTC())
	if err != nil {
		return "", err
	}
	if !updated {
		return "Нет доступа или запись уже размечена", nil
	}
	return "Размечено", s.shadowNext(ctx, tx, updateID, cb.From.ID)
}

func (s *Service) shadowNext(ctx context.Context, tx Tx, updateID, chatID int64) error {
	o, err := tx.NextIntentObservation(ctx, chatID, s.now().UTC().Add(-shadowTTL))
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, chatID, 0, "Неразмеченных наблюдений нет. /shadow report — метрики.")
	}
	if err != nil {
		return err
	}
	link := fmt.Sprintf("chat %d, сообщение %d", o.ChatID, o.MessageID)
	if o.ChatID < -1000000000000 {
		link = fmt.Sprintf("https://t.me/c/%d/%d", -o.ChatID-1000000000000, o.MessageID)
	}
	message := fmt.Sprintf("🍵 Shadow · %s\nИсточник: %s\nКандидат: %s (%s)\nТекст остаётся в Telegram. Откройте источник и выберите верную метку.",
		o.SourceAt.UTC().Format("02.01 15:04 UTC"), link, o.Candidate, o.ReasonCode)
	rows := make([][]identity.Button, 0, len(shadowLabels))
	for _, label := range shadowLabels {
		rows = append(rows, []identity.Button{{Text: label.title, Data: "sh:" + o.ID + ":" + label.code}})
	}
	return s.replyMarkup(ctx, tx, updateID, chatID, 0, message, rows)
}

func (s *Service) shadowReport(ctx context.Context, tx Tx, updateID, chatID int64) error {
	scores, unlabeled, err := tx.IntentScores(ctx, chatID, s.now().UTC().Add(-shadowTTL))
	if err != nil {
		return err
	}
	var lines []string
	labeled := 0
	for _, score := range scores {
		labeled += score.Support
		if score.Kind == NoAction {
			continue
		}
		precision := scorePercent(score.TruePositive, score.TruePositive+score.FalsePositive)
		recall := scorePercent(score.TruePositive, score.TruePositive+score.FalseNegative)
		lines = append(lines, fmt.Sprintf("%s: P %.0f%% · R %.0f%% · TP %d · FP %d · FN %d",
			score.Kind, precision, recall, score.TruePositive, score.FalsePositive, score.FalseNegative))
	}
	text := fmt.Sprintf("🍵 Shadow за 7 дней: размечено %d, ожидает %d.\n%s\nОтсутствие примеров даёт P/R 0%%.",
		labeled, unlabeled, strings.Join(lines, "\n"))
	return s.reply(ctx, tx, updateID, chatID, 0, text)
}

func scorePercent(numerator, denominator int) float64 {
	if denominator == 0 {
		return 0
	}
	return 100 * float64(numerator) / float64(denominator)
}
