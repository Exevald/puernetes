package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakePinger struct{ err error }

func (p fakePinger) Ping(context.Context) error { return p.err }

func TestHealthAndReadiness(t *testing.T) {
	for _, tt := range []struct {
		path string
		err  error
		want int
	}{
		{"/healthz", errors.New("offline"), http.StatusOK},
		{"/readyz", errors.New("offline"), http.StatusServiceUnavailable},
		{"/readyz", nil, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, tt.path, http.NoBody)
		res := httptest.NewRecorder()
		Handler(fakePinger{tt.err}).ServeHTTP(res, req)
		if res.Code != tt.want {
			t.Fatalf("%s: got %d, want %d", tt.path, res.Code, tt.want)
		}
	}
}

func TestServeStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, "127.0.0.1:0", Handler(fakePinger{}), slog.Default()) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop")
	}
}
