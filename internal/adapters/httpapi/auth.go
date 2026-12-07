package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

var errAuth = errors.New("invalid Telegram authentication")

type auth struct {
	botToken string
	secret   []byte
	now      func() time.Time
}

type claims struct {
	TelegramID int64 `json:"tgID"`
	IssuedAt   int64 `json:"iat"`
	ExpiresAt  int64 `json:"exp"`
}

func (a auth) validateInitData(raw string) (int64, error) {
	if raw == "" || len(raw) > 4096 {
		return 0, errAuth
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return 0, errAuth
	}
	fields := make([]string, 0, len(values)-1)
	for key, entries := range values {
		if len(entries) != 1 {
			return 0, errAuth
		}
		if key != "hash" {
			fields = append(fields, key+"="+entries[0])
		}
	}
	provided, err := hex.DecodeString(values.Get("hash"))
	if err != nil || len(provided) != sha256.Size {
		return 0, errAuth
	}
	sort.Strings(fields)
	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = secretMAC.Write([]byte(a.botToken))
	mac := hmac.New(sha256.New, secretMAC.Sum(nil))
	_, _ = mac.Write([]byte(strings.Join(fields, "\n")))
	if !hmac.Equal(provided, mac.Sum(nil)) {
		return 0, errAuth
	}
	stamp, err := strconv.ParseInt(values.Get("auth_date"), 10, 64)
	if err != nil || stamp <= 0 {
		return 0, errAuth
	}
	age := a.now().Sub(time.Unix(stamp, 0))
	if age < -30*time.Second || age > 5*time.Minute {
		return 0, errAuth
	}
	var user struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(values.Get("user")), &user); err != nil || user.ID <= 0 {
		return 0, errAuth
	}
	return user.ID, nil
}

func (a auth) issue(telegramID int64) (string, error) {
	now := a.now().Unix()
	data, err := json.Marshal(claims{TelegramID: telegramID, IssuedAt: now, ExpiresAt: now + 15*60})
	if err != nil {
		return "", err
	}
	message := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." +
		base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, a.secret)
	_, _ = mac.Write([]byte(message))
	return message + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (a auth) parse(token string) (int64, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) {
		return 0, errAuth
	}
	provided, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(provided) != sha256.Size {
		return 0, errAuth
	}
	mac := hmac.New(sha256.New, a.secret)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(provided, mac.Sum(nil)) {
		return 0, errAuth
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, errAuth
	}
	var value claims
	if err := json.Unmarshal(data, &value); err != nil || value.TelegramID <= 0 || value.IssuedAt > a.now().Unix()+30 || value.ExpiresAt <= a.now().Unix() || value.ExpiresAt-value.IssuedAt != 15*60 {
		return 0, errAuth
	}
	return value.TelegramID, nil
}
