package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
)

const MaxMessageBytes = identity.MaxMessageBytes

type Client struct {
	http     *http.Client
	baseURL  string
	token    string
	observer func(bool)
}

func NewClient(token string, httpClient *http.Client, baseURL string) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 40 * time.Second}
	}
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	return &Client{http: httpClient, baseURL: baseURL, token: token}
}

func (c *Client) SetCallObserver(observer func(bool)) { c.observer = observer }

type User = identity.User
type Chat = identity.Chat
type Message = identity.Message
type CallbackQuery = identity.CallbackQuery
type ChatMemberUpdated = identity.ChatMemberUpdated
type Update = identity.Update
type Button = identity.Button
type Markup = identity.Markup
type SendMessageRequest = identity.SendMessageRequest
type EditMessageRequest = identity.EditMessageRequest

type APIError struct {
	Code          int
	Description   string
	RetryAfter    int
	MigrateChatID int64
}

func (e *APIError) Error() string { return fmt.Sprintf("Telegram API returned %d", e.Code) }

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  struct {
		RetryAfter    int   `json:"retry_after"`
		MigrateChatID int64 `json:"migrate_to_chat_id"`
	} `json:"parameters"`
}

func (c *Client) call(ctx context.Context, method string, input, output any) (callErr error) {
	defer func() {
		if c.observer != nil {
			c.observer(callErr == nil)
		}
	}()
	body, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode Telegram request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("cannot create Telegram request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("telegram transport unavailable")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return errors.New("cannot read Telegram response")
	}
	var result envelope
	if err := json.Unmarshal(data, &result); err != nil {
		return errors.New("invalid Telegram response")
	}
	if !result.OK {
		code := result.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		return &APIError{Code: code, Description: result.Description, RetryAfter: result.Parameters.RetryAfter, MigrateChatID: result.Parameters.MigrateChatID}
	}
	if output != nil && len(result.Result) > 0 {
		if err := json.Unmarshal(result.Result, output); err != nil {
			return errors.New("invalid Telegram result")
		}
	}
	return nil
}

func (c *Client) GetMe(ctx context.Context) (User, error) {
	var user User
	err := c.call(ctx, "getMe", struct{}{}, &user)
	return user, err
}

func (c *Client) GetWebhookInfo(ctx context.Context) (string, error) {
	var info struct {
		URL string `json:"url"`
	}
	err := c.call(ctx, "getWebhookInfo", struct{}{}, &info)
	return info.URL, err
}

func (c *Client) GetChatMember(ctx context.Context, chatID, userID int64) (string, error) {
	var member struct {
		Status string `json:"status"`
	}
	err := c.call(ctx, "getChatMember", struct {
		ChatID int64 `json:"chat_id"`
		UserID int64 `json:"user_id"`
	}{chatID, userID}, &member)
	return member.Status, err
}

func (c *Client) GetUpdates(ctx context.Context, offset int64) ([]Update, error) {
	var updates []Update
	err := c.call(ctx, "getUpdates", struct {
		Offset         int64    `json:"offset"`
		Timeout        int      `json:"timeout"`
		AllowedUpdates []string `json:"allowed_updates"`
	}{offset, 25, []string{"message", "callback_query", "my_chat_member", "chat_member"}}, &updates)
	return updates, err
}

func (c *Client) SendMessage(ctx context.Context, req SendMessageRequest) error {
	if req.Text == "" || len(req.Text) > MaxMessageBytes {
		return errors.New("telegram message exceeds size limit")
	}
	if err := validateMarkup(req.ReplyMarkup); err != nil {
		return err
	}
	return c.call(ctx, "sendMessage", req, nil)
}

func (c *Client) SendMessageRef(ctx context.Context, req SendMessageRequest) (int64, error) {
	if req.Text == "" || len(req.Text) > MaxMessageBytes {
		return 0, errors.New("telegram message exceeds size limit")
	}
	if err := validateMarkup(req.ReplyMarkup); err != nil {
		return 0, err
	}
	var result struct {
		MessageID int64 `json:"message_id"`
	}
	err := c.call(ctx, "sendMessage", req, &result)
	return result.MessageID, err
}

func (c *Client) EditMessage(ctx context.Context, req EditMessageRequest) error {
	if req.Text == "" || len(req.Text) > MaxMessageBytes {
		return errors.New("telegram message exceeds size limit")
	}
	if err := validateMarkup(req.ReplyMarkup); err != nil {
		return err
	}
	return c.call(ctx, "editMessageText", req, nil)
}

func validateMarkup(markup *Markup) error {
	if markup == nil {
		return nil
	}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if len(button.Data) < 1 || len(button.Data) > 64 {
				return errors.New("telegram callback data must be 1-64 bytes")
			}
		}
	}
	return nil
}

func (c *Client) AnswerCallback(ctx context.Context, id, text string) error {
	return c.call(ctx, "answerCallbackQuery", struct {
		ID   string `json:"callback_query_id"`
		Text string `json:"text,omitempty"`
	}{id, text}, nil)
}

func (c *Client) SetCommands(ctx context.Context) error {
	return c.call(ctx, "setMyCommands", struct {
		Commands []struct {
			Command     string `json:"command"`
			Description string `json:"description"`
		} `json:"commands"`
	}{[]struct {
		Command     string `json:"command"`
		Description string `json:"description"`
	}{{"help", "Доступные команды"}, {"start", "Начать в личном чате"}, {"settings", "Личные настройки"},
		{"subscribe", "Личные подписки"}, {"rate", "Оценить чай"}, {"profile", "Чайный паспорт"}, {"privacy", "Личные данные"}, {"export", "Экспорт данных"}, {"delete", "Удаление данных"},
		{"shu", "Начать шу"}, {"tea", "Начать чаепитие"}, {"now", "Текущие чаепития"},
		{"top", "Рейтинг чаёв"}, {"stats", "Статистика группы"}, {"status", "Состояние группы"},
		{"request", "Попросить заварить"}, {"repeat", "Повторить прошлое"}, {"ready", "Чай готов"},
		{"schedule", "Запланированные чаепития"}, {"settea", "Выбрать чай"}, {"time", "Изменить время"},
		{"place", "Изменить место"}, {"capacity", "Число мест"}, {"format", "Формат чаепития"},
		{"timer", "Чайный таймер"}, {"timerpreset", "Пресет воды"}, {"notify", "Групповое READY"}, {"quiet", "Тихие часы"},
		{"timezone", "Часовой пояс группы"}, {"groupplace", "Место по умолчанию"},
		{"dmflag", "Личные уведомления группы"}, {"retention", "Срок хранения"}, {"role", "Роль участника"},
		{"finish", "Завершить чаепитие"}, {"cancel", "Отменить чаепитие"},
		{"nlp", "Режим анализа сообщений"}, {"shadow", "Разметка сообщений в личном чате"},
		{"stock", "Доступные чаи"}, {"catalog", "Каталог чая"}, {"random", "Выбрать доступный чай"},
		{"teaadd", "Добавить чай"}, {"teastatus", "Изменить наличие чая"}, {"teaimport", "Импорт заказа с просмотром"},
		{"recipe", "Рецепты чая"}, {"recipeadd", "Добавить рецепт чая"},
		{"scheduleadd", "Создать регулярное чаепитие"}, {"schedulerules", "Регулярные чаепития"},
		{"scheduleoff", "Отключить регулярное правило"}, {"facts", "Ежедневные факты о чае"}}}, nil)
}

// SetMiniAppMenu configures the private-chat menu; the web URL opens in Telegram's WebView.
func (c *Client) SetMiniAppMenu(ctx context.Context, url string) error {
	if url == "" {
		return c.call(ctx, "setChatMenuButton", struct {
			MenuButton struct {
				Type string `json:"type"`
			} `json:"menu_button"`
		}{MenuButton: struct {
			Type string `json:"type"`
		}{Type: "default"}}, nil)
	}
	return c.call(ctx, "setChatMenuButton", struct {
		MenuButton struct {
			Type   string `json:"type"`
			Text   string `json:"text"`
			WebApp struct {
				URL string `json:"url"`
			} `json:"web_app"`
		} `json:"menu_button"`
	}{MenuButton: struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		WebApp struct {
			URL string `json:"url"`
		} `json:"web_app"`
	}{Type: "web_app", Text: "Чаепития", WebApp: struct {
		URL string `json:"url"`
	}{URL: url}}}, nil)
}
