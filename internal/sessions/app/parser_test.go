package app

import (
	"errors"
	"testing"
	"time"

	"github.com/Exevald/puernetes/internal/sessions/domain"
)

func TestParseCreate(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		input   string
		status  domain.Status
		title   string
		wantErr bool
	}{
		{"/shu", domain.Preparing, "Шу пуэр", false},
		{"/tea", domain.Preparing, "", false},
		{"/tea габа через 5 минут", domain.Planned, "габа", false},
		{"/tea в 12:00", domain.Planned, "", true},
		{"/tea в 15:00", domain.Planned, "", false},
		{"/tea в 2026-12-02 09:00", domain.Planned, "", false},
		{"/tea в 09:00", domain.Planned, "", true},
	} {
		spec, err := ParseCreate(tc.input, now, zone)
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: error=%v", tc.input, err)
			continue
		}
		if !tc.wantErr && (spec.Status != tc.status || spec.Title != tc.title) {
			t.Errorf("%q: %+v", tc.input, spec)
		}
	}
}

func TestCapacity(t *testing.T) {
	for _, input := range []string{"0", "-1", "1001", "abc"} {
		if _, err := ParseCapacity(input); !errors.Is(err, ErrSyntax) {
			t.Errorf("%q: %v", input, err)
		}
	}
	if c, err := ParseCapacity("off"); err != nil || c != nil {
		t.Fatalf("off: %v %v", c, err)
	}
}
