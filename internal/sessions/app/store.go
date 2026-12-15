package app

import (
	"context"
	"errors"
	"time"

	"github.com/Exevald/puernetes/internal/sessions/domain"
)

var ErrNotFound = errors.New("resource not found")
var ErrConflict = errors.New("resource changed")

type Actor struct {
	WorkspaceID  string
	UserID       string
	Role         string
	Timezone     string
	DefaultPlace string
}

type Participation struct {
	RSVP     domain.RSVP
	Attended bool
}

type Counts struct {
	Going, Later, SaveCup, Reserved int
}

type Stats struct {
	Announced, Completed, Canceled, Unconfirmed                                 int
	Shu, Sheng, Gaba, Oolong, Heicha, White, Red, Green, Yellow, Other, Unknown int
	Attended, Going                                                             int
}

type GroupSettings struct {
	ReadyGroup                       bool
	QuietEnabled                     bool
	QuietStartMinute, QuietEndMinute int
	WaterPresetSeconds               int
	Version                          int64
}

type Request struct {
	ID, WorkspaceID, RequesterID, TeaType, Status string
	ChatID, ThreadID, MessageID                   int64
	ExpiresAt                                     time.Time
	Version                                       int64
}

type ScheduleRulePreview struct {
	ID, Title, Timezone string
	LocalTimeMinutes    int
	WeekdaysMask        int
}

type CatalogTea struct {
	ID, Name, Category string
}

type IntentObservation struct {
	ID, WorkspaceID, Candidate, ReasonCode string
	ChatID, ThreadID, MessageID            int64
	EvaluatorVersion                       int
	SourceAt, CreatedAt                    time.Time
}

type IntentScore struct {
	Kind                        IntentKind
	TruePositive, FalsePositive int
	FalseNegative, Support      int
}

type Store interface {
	Begin(context.Context) (Tx, error)
}

type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	Actor(context.Context, int64, int64, string, bool) (Actor, error)
	FindSession(context.Context, string, string, bool) (domain.Session, error)
	AvailableCatalogTea(context.Context, string, string) (CatalogTea, error)
	RecipeInfusions(context.Context, string, string, string) (string, []int, error)
	ActiveByMaster(context.Context, string, string) ([]domain.Session, error)
	ActiveForAdmin(context.Context, string) ([]domain.Session, error)
	CurrentSessions(context.Context, string) ([]domain.Session, error)
	PlannedSessions(context.Context, string) ([]domain.Session, error)
	ScheduleRules(context.Context, string) ([]ScheduleRulePreview, error)
	LastCompleted(context.Context, string, string) (domain.Session, error)
	CreateSession(context.Context, *domain.Session) error
	SaveSession(context.Context, *domain.Session) error
	Participation(context.Context, string, string) (Participation, error)
	Counts(context.Context, string) (Counts, error)
	SetParticipation(context.Context, string, string, string, domain.RSVP, bool, time.Time) error
	CreateRequest(context.Context, *Request) error
	FindRequest(context.Context, string, string) (Request, error)
	AcceptRequest(context.Context, Request, string, string, time.Time) error
	CancelRequest(context.Context, Request) error
	Event(context.Context, string, string, string, int64, string, time.Time) error
	Reply(context.Context, int64, int64, string, int64, int64, []byte) error
	ScheduleExpiry(context.Context, string, string, time.Time) error
	ScheduleTimer(context.Context, domain.Session, string, string, time.Duration, time.Time) error
	CancelTimer(context.Context, domain.Session, string) (bool, error)
	SyncSessionJobs(context.Context, domain.Session, string, time.Time) error
	GroupSettings(context.Context, string) (GroupSettings, error)
	SetReadyGroup(context.Context, string, bool) (int64, error)
	SetQuietHours(context.Context, string, bool, int, int) (int64, error)
	SetWaterPreset(context.Context, string, int) (int64, error)
	Stats(context.Context, string, time.Time, time.Time, time.Time) (Stats, error)
	WorkspaceSetting(context.Context, string, string, string) (string, int64, error)
	SetMemberRole(context.Context, string, int64, string) (string, string, int64, error)
	AuditSetting(context.Context, string, string, string, string, string, string) error
	ShadowContext(context.Context, int64, int64) (string, string, string, error)
	ReserveIntentCall(context.Context, string, time.Time, int) (bool, error)
	IntentAutoGate(context.Context, string, time.Time) (int, int, int, error)
	IntentSessions(context.Context, string, int64, int64) ([]domain.Session, error)
	SaveIntentObservation(context.Context, IntentObservation) (bool, error)
	NextIntentObservation(context.Context, int64, time.Time) (IntentObservation, error)
	LabelIntentObservation(context.Context, int64, string, IntentKind, time.Time) (bool, error)
	IntentScores(context.Context, int64, time.Time) ([]IntentScore, int, error)
}
