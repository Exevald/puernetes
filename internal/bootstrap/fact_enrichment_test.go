package bootstrap

import (
	"errors"
	"testing"
	"time"

	"github.com/Exevald/puernetes/internal/facts/gemini"
)

func TestFactRetryDelay(t *testing.T) {
	if got := factRetryDelay(errors.Join(errors.New("source unavailable"), gemini.ErrUnavailable)); got != 5*time.Minute {
		t.Fatalf("Gemini retry delay=%s", got)
	}
	if got := factRetryDelay(gemini.ErrRateLimited); got != 5*time.Minute {
		t.Fatalf("rate-limit retry delay=%s", got)
	}
	if got := factRetryDelay(errors.New("source unavailable")); got != time.Hour {
		t.Fatalf("source retry delay=%s", got)
	}
}
