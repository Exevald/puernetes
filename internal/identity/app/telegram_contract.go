package app

// Telegram boundary data used by identity use cases.
const MaxMessageBytes = 4096

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

type PhotoSize struct {
	FileID string `json:"file_id"`
}

type Message struct {
	MessageID       int64       `json:"message_id"`
	Date            int64       `json:"date,omitempty"`
	MessageThreadID int64       `json:"message_thread_id,omitempty"`
	From            *User       `json:"from,omitempty"`
	Chat            Chat        `json:"chat"`
	Text            string      `json:"text,omitempty"`
	Caption         string      `json:"caption,omitempty"`
	Photo           []PhotoSize `json:"photo,omitempty"`
	MigrateToChatID int64       `json:"migrate_to_chat_id,omitempty"`
	ForwardOrigin   *struct{}   `json:"forward_origin,omitempty"`
	ReplyToMessage  *struct {
		MessageID int64 `json:"message_id"`
	} `json:"reply_to_message,omitempty"`
	Quote *struct{} `json:"quote,omitempty"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message,omitempty"`
	Data    string   `json:"data,omitempty"`
}

type ChatMemberUpdated struct {
	Chat          Chat `json:"chat"`
	NewChatMember struct {
		Status string `json:"status"`
		User   User   `json:"user"`
	} `json:"new_chat_member"`
}

type Update struct {
	UpdateID      int64              `json:"update_id"`
	Message       *Message           `json:"message,omitempty"`
	EditedMessage *Message           `json:"edited_message,omitempty"`
	Callback      *CallbackQuery     `json:"callback_query,omitempty"`
	MyChatMember  *ChatMemberUpdated `json:"my_chat_member,omitempty"`
	ChatMember    *ChatMemberUpdated `json:"chat_member,omitempty"`
}

type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"`
}

type Markup struct {
	InlineKeyboard [][]Button `json:"inline_keyboard"`
}

type SendMessageRequest struct {
	ChatID          int64   `json:"chat_id"`
	MessageThreadID int64   `json:"message_thread_id,omitempty"`
	Text            string  `json:"text"`
	ParseMode       string  `json:"parse_mode,omitempty"`
	ReplyMarkup     *Markup `json:"reply_markup,omitempty"`
}

type EditMessageRequest struct {
	ChatID      int64   `json:"chat_id"`
	MessageID   int64   `json:"message_id"`
	Text        string  `json:"text"`
	ParseMode   string  `json:"parse_mode,omitempty"`
	ReplyMarkup *Markup `json:"reply_markup,omitempty"`
}
