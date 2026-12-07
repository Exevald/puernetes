package source

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestCollectTypedClaims(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" || req.URL.Host != "query.wikidata.org" || req.Header.Get("User-Agent") == "" {
			t.Fatalf("unsafe query: %s", req.URL)
		}
		var rows []binding
		switch query := req.URL.Query().Get("query"); {
		case strings.Contains(query, "wd:Q484083"):
			rows = []binding{
				{Item: bindingValue{Value: "http://www.wikidata.org/entity/Q1069130"}, Label: bindingValue{Value: "Лунцзин", Lang: "ru"}, Kind: bindingValue{Value: "http://www.wikidata.org/entity/Q484083"}},
				{Item: bindingValue{Value: "http://evil.example/entity/Q99"}, Label: bindingValue{Value: "Подмена", Lang: "ru"}, Kind: bindingValue{Value: "http://www.wikidata.org/entity/Q484083"}},
			}
		case strings.Contains(query, "P757"):
			rows = []binding{{Item: bindingValue{Value: "http://www.wikidata.org/entity/Q4132"}, Label: bindingValue{Value: "Летний дворец", Lang: "ru"}, Identifier: bindingValue{Value: "880"}}}
		case strings.Contains(query, "P10221"):
			rows = []binding{{Item: bindingValue{Value: "http://www.wikidata.org/entity/Q131772"}, Label: bindingValue{Value: "китайский Новый год", Lang: "ru"}, Identifier: bindingValue{Value: "RL/02126"}}}
		default:
			t.Fatalf("unexpected query: %s", query)
		}
		payload, err := json.Marshal(struct {
			Results struct {
				Bindings []binding `json:"bindings"`
			} `json:"results"`
		}{Results: struct {
			Bindings []binding `json:"bindings"`
		}{Bindings: rows}})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/sparql-results+json"}}, Body: io.NopCloser(strings.NewReader(string(payload)))}, nil
	})}
	facts, err := New(client).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 3 || facts[0].SourceURL != "https://whc.unesco.org/en/list/880" ||
		facts[1].SourceURL != "https://ich.unesco.org/en/RL/02126" || facts[2].Category != "TEA" {
		t.Fatalf("unexpected candidates: %+v", facts)
	}
}

func TestCollectRejectsInvalidResponse(t *testing.T) {
	const jsonContentType = "application/json"
	tests := []struct {
		name, body, contentType string
		status                  int
	}{
		{"status", `{"results":{"bindings":[]}}`, jsonContentType, http.StatusTooManyRequests},
		{"html", `<html>challenge</html>`, "text/html", http.StatusOK},
		{"missing", `{}`, jsonContentType, http.StatusOK},
		{"large", strings.Repeat("x", maxResponseBytes+1), jsonContentType, http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {tc.contentType}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			if _, err := New(client).Collect(context.Background()); err == nil {
				t.Fatal("invalid response accepted")
			}
		})
	}
}
