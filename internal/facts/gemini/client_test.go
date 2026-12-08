package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func testInput() Input {
	return Input{Provider: "museum", ExternalID: "42", Category: "tea_culture", URL: "https://museum.example/42", Fields: map[string]string{
		"title": "Чайник из Исина", "material": "фиолетовая глина", "period": "XVIII век",
	}}
}

func testDraft() Draft {
	return Draft{
		TextRU:   "Чайник из Исина сделан из фиолетовой глины и датируется XVIII веком. Его описание связывает конкретный материал с местом производства, сохраняя исторический контекст предмета.",
		Evidence: []Evidence{{Field: "title", Quote: "Чайник из Исина"}, {Field: "material", Quote: "фиолетовая глина"}, {Field: "period", Quote: "XVIII век"}},
	}
}

func reply(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(content)), Header: make(http.Header)}
}

func interaction(t *testing.T, data any) string {
	t.Helper()
	output, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	response, err := json.Marshal(map[string]any{"status": "completed", "steps": []any{
		map[string]any{"type": "model_output", "content": []any{map[string]any{"type": "text", "text": string(output)}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(response)
}

func TestGenerateAndVerifyContract(t *testing.T) {
	requests := 0
	client := New("secret-key", "", &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.String() != endpoint || req.Header.Get("x-goog-api-key") != "secret-key" || strings.Contains(req.URL.String(), "secret-key") {
			t.Fatal("wrong endpoint or API key transport")
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["model"] != defaultModel || payload["store"] != false || payload["tools"] != nil || strings.Contains(string(body), "secret-key") {
			t.Fatal("request stores data, grants tools, or leaks key")
		}
		format, ok := payload["response_format"].(map[string]any)
		if !ok || format["mime_type"] != "application/json" {
			t.Fatal("missing structured JSON schema")
		}
		if requests == 1 {
			return reply(http.StatusOK, interaction(t, testDraft())), nil
		}
		return reply(http.StatusOK, interaction(t, map[string]bool{"accepted": true})), nil
	})})
	client.interval = 0
	draft, err := client.Generate(context.Background(), testInput())
	if err != nil {
		t.Fatal(err)
	}
	if draft.TextRU != testDraft().TextRU {
		t.Fatal("draft changed")
	}
	accepted, err := client.Verify(context.Background(), testInput(), draft)
	if err != nil || !accepted || requests != 2 {
		t.Fatalf("verification: accepted=%v requests=%d error=%v", accepted, requests, err)
	}
}

func TestRateLimiterSpacesCallsAndRespectsCancellation(t *testing.T) {
	client := New("test-key", "", nil)
	client.interval = 20 * time.Millisecond
	if err := client.waitTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := client.waitTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 15*time.Millisecond {
		t.Fatal("API calls were not spaced")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.waitTurn(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestGenerateFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"rate limited", http.StatusTooManyRequests, `{"error":"secret-key"}`, ErrRateLimited},
		{"bad JSON", http.StatusOK, `{`, ErrUnavailable},
		{"rejected", http.StatusOK, `{"status":"failed"}`, ErrRejected},
		{"invalid model output", http.StatusOK, `{"status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"not json"}]}]}`, ErrRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := New("secret-key", "", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return reply(tc.status, tc.body), nil
			})})
			_, err := client.Generate(context.Background(), testInput())
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "secret-key") {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGenerateRejectsUngroundedEvidence(t *testing.T) {
	draft := testDraft()
	draft.Evidence[0].Quote = "не содержится в источнике"
	client := New("secret-key", "", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return reply(http.StatusOK, interaction(t, draft)), nil
	})})
	_, err := client.Generate(context.Background(), testInput())
	if !errors.Is(err, ErrInvalidDraft) {
		t.Fatalf("error = %v, want invalid draft", err)
	}
}
