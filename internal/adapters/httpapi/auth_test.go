package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTelegramInitDataAndSession(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	a := auth{botToken: "123:test-token", secret: []byte(strings.Repeat("s", 32)), now: func() time.Time { return now }}
	user := `{"id":42,"first_name":"Test"}`
	data := fmt.Sprintf("auth_date=%d\nquery_id=abc\nuser=%s", now.Unix(), user)
	secret := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = secret.Write([]byte(a.botToken))
	mac := hmac.New(sha256.New, secret.Sum(nil))
	_, _ = mac.Write([]byte(data))
	valid := fmt.Sprintf("auth_date=%d&query_id=abc&user=%s&hash=%s", now.Unix(), url.QueryEscape(user), hex.EncodeToString(mac.Sum(nil)))
	for _, test := range []struct {
		name, raw string
		valid     bool
	}{
		{"valid", valid, true},
		{"tampered", strings.Replace(valid, "query_id=abc", "query_id=def", 1), false},
		{"duplicate", valid + "&user=another", false},
		{"bad hash", strings.Replace(valid, "hash=", "hash=00", 1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			id, err := a.validateInitData(test.raw)
			if test.valid && (err != nil || id != 42) || !test.valid && err == nil {
				t.Fatalf("id=%d err=%v", id, err)
			}
		})
	}
	token, err := a.issue(42)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := a.parse(token); err != nil || id != 42 {
		t.Fatalf("token: id=%d err=%v", id, err)
	}
	a.now = func() time.Time { return now.Add(16 * time.Minute) }
	if _, err := a.parse(token); err == nil {
		t.Fatal("expired token accepted")
	}
	if _, err := a.validateInitData(valid); err == nil {
		t.Fatal("expired initData accepted")
	}
}
