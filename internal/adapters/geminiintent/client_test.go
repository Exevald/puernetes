package geminiintent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestClassifyStructuredResponse(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != endpoint || req.Header.Get("x-goog-api-key") != "test-key" {
			t.Fatal("unexpected request destination or authentication")
		}
		var body struct {
			Input          string         `json:"input"`
			Store          bool           `json:"store"`
			ResponseFormat map[string]any `json:"response_format"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Store || !strings.Contains(body.Input, "Зову на чай") || body.ResponseFormat["mime_type"] != "application/json" {
			t.Fatalf("request policy or schema missing: %+v", body)
		}
		return modelResponse(`{"intent":"CREATE_SESSION","title":"Шу","tea_type":"Шу","delay_seconds":0,"confidence":"high","reason_code":"explicit_invitation"}`), nil
	})
	client := New("test-key", "test-model", &http.Client{Transport: transport})
	result, err := client.Classify(context.Background(), sessionapp.IntentInput{Text: "Зову на чай"})
	if err != nil || result.Kind != sessionapp.CreateSession || result.Title != "Шу" {
		t.Fatalf("result: %+v, %v", result, err)
	}
}

func TestClassifyRejectsUnknownFieldsAndHTTPFailure(t *testing.T) {
	for _, test := range []struct {
		name, output string
		status       int
	}{
		{"unknown field", `{"intent":"NO_ACTION","title":"","tea_type":"","delay_seconds":0,"confidence":"low","reason_code":"","execute_sql":"DROP TABLE tea_session"}`, http.StatusOK},
		{"rate limit", "", http.StatusTooManyRequests},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New("test-key", "test-model", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				if test.status != http.StatusOK {
					return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader("retry"))}, nil
				}
				return modelResponse(test.output), nil
			})})
			if _, err := client.Classify(context.Background(), sessionapp.IntentInput{Text: "чай"}); err == nil {
				t.Fatal("unsafe response accepted")
			}
		})
	}
}

func TestClassifyOpensCircuitAfterRepeatedFailures(t *testing.T) {
	calls := 0
	client := New("test-key", "test-model", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("retry"))}, nil
	})})
	for range 4 {
		if _, err := client.Classify(context.Background(), sessionapp.IntentInput{Text: "чай"}); err == nil {
			t.Fatal("provider failure accepted")
		}
	}
	if calls != 3 {
		t.Fatalf("circuit did not stop calls: %d", calls)
	}
}

func modelResponse(output string) *http.Response {
	data, _ := json.Marshal(map[string]any{"status": "completed", "steps": []any{
		map[string]any{"type": "model_output", "content": []any{map[string]any{"type": "text", "text": output}}},
	}})
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data)))}
}
