package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
)

type intentRegressionSet struct {
	Version int                    `json:"version"`
	Cases   []intentRegressionCase `json:"cases"`
}

type intentRegressionCase struct {
	ID            string           `json:"id"`
	Text          string           `json:"text"`
	ActorID       string           `json:"actor_id"`
	ThreadID      int64            `json:"thread_id"`
	ReplyToCardID int64            `json:"reply_to_card_id"`
	IsBot         bool             `json:"is_bot"`
	IsPrivate     bool             `json:"is_private"`
	IsForward     bool             `json:"is_forward"`
	IsQuote       bool             `json:"is_quote"`
	IsReply       bool             `json:"is_reply"`
	IsEdited      bool             `json:"is_edited"`
	Sessions      []domain.Session `json:"sessions"`
	WantKind      IntentKind       `json:"want_kind"`
	WantReason    string           `json:"want_reason"`
	WantTea       string           `json:"want_tea"`
	WantDelay     int              `json:"want_delay"`
	WantSession   string           `json:"want_session"`
}

type intentCounts struct {
	truePositive  int
	falsePositive int
	falseNegative int
}

func TestIntentRegression(t *testing.T) {
	data, err := os.ReadFile("testdata/intent_v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var dataset intentRegressionSet
	if err := json.Unmarshal(data, &dataset); err != nil {
		t.Fatal(err)
	}
	if dataset.Version != 1 || len(dataset.Cases) < 30 {
		t.Fatalf("unexpected intent dataset version or size: %d, %d", dataset.Version, len(dataset.Cases))
	}
	kinds := []IntentKind{CreateSession, StartPreparation, MarkBrewing, MarkReady}
	counts := make(map[IntentKind]*intentCounts, len(kinds))
	for _, kind := range kinds {
		counts[kind] = &intentCounts{}
	}
	var falsePositives []string
	for _, test := range dataset.Cases {
		actorID := test.ActorID
		if actorID == "" {
			actorID = "u1"
		}
		got := EvaluateIntent(IntentInput{Text: test.Text, WorkspaceID: "w1", ActorID: actorID, ChatID: -100,
			ThreadID: test.ThreadID, ReplyToCardID: test.ReplyToCardID, IsBot: test.IsBot, IsPrivate: test.IsPrivate,
			IsForward: test.IsForward, IsQuote: test.IsQuote, IsReply: test.IsReply, IsEdited: test.IsEdited,
			Sessions: test.Sessions})
		want := IntentResult{Kind: test.WantKind, TeaType: test.WantTea, DelaySeconds: test.WantDelay,
			SessionID: test.WantSession, ReasonCode: test.WantReason}
		if got != want {
			t.Errorf("case %s: got %+v, want %+v", test.ID, got, want)
		}
		if got.Kind != NoAction && test.WantKind == NoAction {
			falsePositives = append(falsePositives, test.ID)
		}
		for _, kind := range kinds {
			switch {
			case got.Kind == kind && test.WantKind == kind:
				counts[kind].truePositive++
			case got.Kind == kind:
				counts[kind].falsePositive++
			case test.WantKind == kind:
				counts[kind].falseNegative++
			}
		}
	}
	for _, kind := range kinds {
		c := counts[kind]
		precision := ratio(c.truePositive, c.truePositive+c.falsePositive)
		recall := ratio(c.truePositive, c.truePositive+c.falseNegative)
		t.Logf("%s: precision=%.2f recall=%.2f TP=%d FP=%d FN=%d", kind, precision, recall,
			c.truePositive, c.falsePositive, c.falseNegative)
	}
	if len(falsePositives) == 0 {
		t.Log("false positives on NO_ACTION examples: none")
	} else {
		t.Logf("false positives on NO_ACTION examples: %s", strings.Join(falsePositives, ", "))
	}
}

func ratio(numerator, denominator int) float64 {
	if denominator == 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

func TestEvaluateIntentKeepsSessionUnchanged(t *testing.T) {
	session := domain.Session{ID: "s1", Workspace: "w1", Master: "u1", ChatID: -100, Status: domain.Preparing}
	sessions := []domain.Session{session}
	result := EvaluateIntent(IntentInput{Text: "Заливаю", WorkspaceID: "w1", ActorID: "u1", ChatID: -100,
		Sessions: sessions})
	if result.Kind != MarkBrewing || sessions[0].Status != domain.Preparing || sessions[0].BrewedAt != nil {
		t.Fatalf("evaluation mutated the input session: %+v, %+v", result, sessions[0])
	}
}

func TestEvaluateIntentRejectsUntrustedInput(t *testing.T) {
	base := IntentInput{Text: "Шуууу", WorkspaceID: "w1", ActorID: "u1", ChatID: -100}
	for _, test := range []struct {
		name  string
		input IntentInput
	}{
		{name: "missing workspace", input: IntentInput{Text: base.Text, ActorID: base.ActorID, ChatID: base.ChatID}},
		{name: "oversize", input: IntentInput{Text: strings.Repeat("у", identity.MaxMessageBytes),
			WorkspaceID: base.WorkspaceID, ActorID: base.ActorID, ChatID: base.ChatID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if result := EvaluateIntent(test.input); result.Kind != NoAction {
				t.Fatalf("unexpected intent: %+v", result)
			}
		})
	}
}
