package app

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
)

// IntentKind describes a possible action; evaluating it never performs the action.
type IntentKind string

const (
	NoAction         IntentKind = "NO_ACTION"
	CreateSession    IntentKind = "CREATE_SESSION"
	StartPreparation IntentKind = "START_PREPARATION"
	MarkBrewing      IntentKind = "MARK_BREWING"
	MarkReady        IntentKind = "MARK_READY"
)

const (
	reasonExplicitInvitation  = "explicit_invitation"
	reasonExplicitPreparation = "explicit_preparation"
)

var privateNumberPattern = regexp.MustCompile(`\d[\d\s()+-]{8,}\d`)

// IntentInput contains only the context needed to classify one group message.
// Callers must obtain actor and workspace identity from trusted server state.
type IntentInput struct {
	Text          string
	WorkspaceID   string
	ActorID       string
	ChatID        int64
	ThreadID      int64
	ReplyToCardID int64
	IsBot         bool
	IsPrivate     bool
	IsForward     bool
	IsQuote       bool
	IsReply       bool
	IsEdited      bool
	Sessions      []domain.Session
}

type IntentResult struct {
	Kind         IntentKind
	TeaType      string
	Title        string
	DelaySeconds int
	SessionID    string
	ReasonCode   string
	Confidence   string
}

// IntentClassifier interprets untrusted text. Its result is a proposal, never authority.
type IntentClassifier interface {
	Classify(context.Context, IntentInput) (IntentResult, error)
}

// ValidateAIIntent applies server-owned policy to an untrusted model proposal.
func ValidateAIIntent(input IntentInput, result IntentResult) IntentResult {
	if !eligibleAIInput(input) {
		return noAction("excluded_origin")
	}
	if result.Kind == NoAction {
		return noAction("model_no_action")
	}
	if !validAIFields(result) {
		return noAction("invalid_candidate")
	}
	if result.Kind != CreateSession && result.Kind != StartPreparation {
		return noAction("unsupported_candidate")
	}
	if result.Kind == CreateSession && result.ReasonCode != reasonExplicitInvitation ||
		result.Kind == StartPreparation && result.ReasonCode != reasonExplicitPreparation ||
		result.Kind == StartPreparation && (result.Title != "" || result.DelaySeconds != 0) {
		return noAction("invalid_candidate")
	}
	if len(matchingIntentSessions(input)) != 0 {
		return noAction("existing_session")
	}
	return result
}

func eligibleAIInput(input IntentInput) bool {
	return !input.IsBot && !input.IsPrivate && !input.IsForward && !input.IsQuote && !input.IsEdited &&
		!input.IsReply && input.WorkspaceID != "" && input.ActorID != "" && input.ChatID != 0 &&
		input.Text != "" && len(input.Text) <= 1024 && !strings.HasPrefix(strings.TrimSpace(input.Text), "/") &&
		!hasPrivateIntentData(input.Text)
}

func hasPrivateIntentData(text string) bool {
	lower := strings.ToLower(text)
	if strings.ContainsAny(lower, "@₽") || strings.Contains(lower, "http://") || strings.Contains(lower, "https://") ||
		privateNumberPattern.MatchString(lower) {
		return true
	}
	for _, word := range []string{"пароль", "токен", "оплат", "паспорт", "телефон", "почта", "email"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func validAIFields(result IntentResult) bool {
	return result.Confidence == "high" &&
		(result.ReasonCode == reasonExplicitInvitation || result.ReasonCode == reasonExplicitPreparation) &&
		result.DelaySeconds >= 0 && result.DelaySeconds <= 86400 &&
		len([]rune(result.Title)) <= 80 && len([]rune(result.TeaType)) <= 80 &&
		!strings.ContainsAny(result.Title, "\n\r") && !strings.ContainsAny(result.TeaType, "\n\r") &&
		result.SessionID == ""
}

// EvaluateIntent is an offline, side-effect-free candidate evaluator.
func EvaluateIntent(input IntentInput) IntentResult {
	if input.IsBot || input.IsPrivate || input.IsForward || input.IsQuote || input.IsEdited {
		return noAction("excluded_origin")
	}
	if input.IsReply && input.ReplyToCardID == 0 {
		return noAction("unrelated_reply")
	}
	if input.WorkspaceID == "" || input.ActorID == "" || input.ChatID == 0 {
		return noAction("missing_context")
	}
	if len(input.Text) > identity.MaxMessageBytes {
		return noAction("text_too_long")
	}
	phrase := normalizeIntentText(input.Text)
	if phrase == "" || strings.HasPrefix(phrase, "/") || strings.Contains(phrase, "?") {
		return noAction("no_rule")
	}
	kind, teaType, delay := classifyPhrase(phrase)
	if kind == NoAction {
		return noAction("no_rule")
	}
	sessions := matchingIntentSessions(input)
	switch kind {
	case CreateSession:
		return evaluateInvitation(input, sessions, teaType, delay)
	case StartPreparation:
		return evaluatePreparation(input, sessions)
	case MarkBrewing, MarkReady:
		return evaluateStatus(kind, sessions)
	default:
		return noAction("no_rule")
	}
}

func evaluateInvitation(input IntentInput, sessions []domain.Session, teaType string, delay int) IntentResult {
	if input.IsReply {
		return noAction("reply_not_invitation")
	}
	if hasActiveIntentSession(sessions) {
		return noAction("existing_session")
	}
	return IntentResult{Kind: CreateSession, TeaType: teaType, DelaySeconds: delay, ReasonCode: reasonExplicitInvitation}
}

func evaluatePreparation(input IntentInput, sessions []domain.Session) IntentResult {
	if hasActiveIntentSession(sessions) {
		return noAction("existing_session")
	}
	planned := filterIntentSessions(sessions, domain.Planned)
	if input.IsReply && len(planned) == 0 {
		return noAction("no_session")
	}
	if len(planned) > 1 || (!input.IsReply && len(planned) == 1) {
		return noAction("ambiguous_session")
	}
	result := IntentResult{Kind: StartPreparation, ReasonCode: reasonExplicitPreparation}
	if len(planned) == 1 {
		result.SessionID = planned[0].ID
	}
	return result
}

func evaluateStatus(kind IntentKind, sessions []domain.Session) IntentResult {
	if len(sessions) == 0 {
		return noAction("no_session")
	}
	if len(sessions) > 1 {
		return noAction("ambiguous_session")
	}
	target := domain.Brewing
	reason := "explicit_brewing"
	if kind == MarkReady {
		target = domain.Ready
		reason = "explicit_ready"
	}
	candidate := sessions[0]
	changed, err := candidate.Transition(target, time.Time{})
	if err != nil || !changed {
		return noAction("invalid_transition")
	}
	return IntentResult{Kind: kind, SessionID: candidate.ID, ReasonCode: reason}
}

func noAction(reason string) IntentResult {
	return IntentResult{Kind: NoAction, ReasonCode: reason}
}

func normalizeIntentText(text string) string {
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	return strings.TrimRight(text, "! .")
}

func classifyPhrase(phrase string) (kind IntentKind, teaType string, delaySeconds int) {
	switch phrase {
	case "пуэр тайм", "пуер тайм":
		return CreateSession, "", 0
	case "ставлю чайник":
		return StartPreparation, "", 0
	case "заливаю":
		return MarkBrewing, "", 0
	case "можно разливать":
		return MarkReady, "", 0
	}
	if tail, ok := strings.CutPrefix(phrase, "ш"); ok && len([]rune(tail)) >= 3 && strings.Trim(tail, "у") == "" {
		return CreateSession, shuTeaName, 0
	}
	words := strings.Fields(phrase)
	if len(words) == 4 && words[2] == "до" && words[3] == "шу" {
		minutes, err := strconv.Atoi(words[0])
		if err == nil && minutes >= 1 && minutes <= 1440 &&
			(words[1] == "мин" || words[1] == "минута" || words[1] == "минуты" || words[1] == "минут") {
			return CreateSession, shuTeaName, minutes * 60
		}
	}
	return NoAction, "", 0
}

func matchingIntentSessions(input IntentInput) []domain.Session {
	var matches []domain.Session
	for _, session := range input.Sessions {
		if session.Workspace != input.WorkspaceID || session.ChatID != input.ChatID ||
			session.ThreadID != input.ThreadID || session.Master != input.ActorID {
			continue
		}
		if input.ReplyToCardID != 0 && session.CardMessageID != input.ReplyToCardID {
			continue
		}
		if session.Status == domain.Completed || session.Status == domain.Canceled {
			continue
		}
		matches = append(matches, session)
	}
	return matches
}

func hasActiveIntentSession(sessions []domain.Session) bool {
	for _, session := range sessions {
		if session.Status == domain.Preparing || session.Status == domain.Brewing || session.Status == domain.Ready {
			return true
		}
	}
	return false
}

func filterIntentSessions(sessions []domain.Session, status domain.Status) []domain.Session {
	var filtered []domain.Session
	for _, session := range sessions {
		if session.Status == status {
			filtered = append(filtered, session)
		}
	}
	return filtered
}
