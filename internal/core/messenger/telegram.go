package messenger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TelegramBase ist die einzige Adresse der Bot-Schnittstelle.
const TelegramBase = "https://api.telegram.org"

var tokenRe = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,80}$`)

// ValidTelegramToken prüft nur die Form des Bot-Tokens.
func ValidTelegramToken(t string) bool { return tokenRe.MatchString(t) }

// Telegram spricht die Bot-API. Base ist nur in Tests ein anderer Wert.
type Telegram struct {
	Token string
	Base  string
	HTTP  *http.Client
}

func (t *Telegram) Kind() string { return KindTelegram }

type tgResp struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// call ruft eine Methode auf. Fehlertexte enthalten nie Token oder Adresse mit Token.
func (t *Telegram) call(ctx context.Context, method string, params any, out any) error {
	body, _ := json.Marshal(params)
	return t.post(ctx, method, "application/json", bytes.NewReader(body), out)
}

// post sendet einen fertigen Anfragekörper und wertet die Antwort aus (gemeinsam für JSON und Datei-Upload).
func (t *Telegram) post(ctx context.Context, method, contentType string, body io.Reader, out any) error {
	base := t.Base
	if base == "" {
		base = TelegramBase
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+t.Token+"/"+method, body)
	if err != nil {
		return &SendError{Msg: "Telegram: Anfrage nicht möglich"}
	}
	req.Header.Set("Content-Type", contentType)
	cl := t.HTTP
	if cl == nil {
		cl = http.DefaultClient
	}
	resp, err := cl.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && errors.Is(ue.Err, context.Canceled) {
			return context.Canceled
		}
		return &SendError{Msg: "Telegram nicht erreichbar"}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var r tgResp
	if json.Unmarshal(raw, &r) != nil {
		return &SendError{Msg: fmt.Sprintf("Telegram: unerwartete Antwort (HTTP %d)", resp.StatusCode)}
	}
	if !r.OK {
		e := &SendError{Msg: "Telegram: " + cleanDesc(r.Description, t.Token)}
		if r.ErrorCode == 429 || resp.StatusCode == 429 {
			e.RetryAfter = time.Duration(max(r.Parameters.RetryAfter, 1)) * time.Second
		}
		// 403 Bot blockiert/Chat verlassen, 400 Chat unbekannt: dauerhaft; 401 falscher Token: nicht die Adresse
		d := strings.ToLower(r.Description)
		if r.ErrorCode == 403 || (r.ErrorCode == 400 && strings.Contains(d, "chat not found")) {
			e.Permanent = true
		}
		return e
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// SendPhoto lädt ein JPEG-Bild hoch (sendPhoto, multipart): PDH muss dafür nicht öffentlich erreichbar sein.
func (t *Telegram) SendPhoto(ctx context.Context, to string, jpeg []byte) (string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", to)
	_ = mw.WriteField("disable_notification", "true")
	fw, err := mw.CreateFormFile("photo", "logo.jpg")
	if err != nil {
		return "", &SendError{Msg: "Telegram: Anfrage nicht möglich"}
	}
	_, _ = fw.Write(jpeg)
	if mw.Close() != nil {
		return "", &SendError{Msg: "Telegram: Anfrage nicht möglich"}
	}
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	if err := t.post(ctx, "sendPhoto", mw.FormDataContentType(), &buf, &m); err != nil {
		return "", err
	}
	return strconv.FormatInt(m.MessageID, 10), nil
}

func cleanDesc(s, token string) string {
	s = strings.ReplaceAll(s, token, "***")
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func (t *Telegram) Me(ctx context.Context) (BotInfo, error) {
	var me struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	if err := t.call(ctx, "getMe", map[string]any{}, &me); err != nil {
		return BotInfo{}, err
	}
	return BotInfo{ID: me.ID, Username: me.Username}, nil
}

func (t *Telegram) Send(ctx context.Context, to, text string) (string, error) {
	var m struct {
		MessageID int64 `json:"message_id"`
	}
	err := t.call(ctx, "sendMessage", map[string]any{
		"chat_id": to, "text": Clip(text, MaxTextLen), // reiner Text, nie parse_mode: Nutzereingaben können nichts auslösen
		"link_preview_options": map[string]any{"is_disabled": true},
	}, &m)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(m.MessageID, 10), nil
}

func (t *Telegram) Updates(ctx context.Context, offset int64, waitSec int) ([]Update, error) {
	var raw []struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			Text     string          `json:"text"`
			Caption  string          `json:"caption"`
			Photo    json.RawMessage `json:"photo"`
			Document json.RawMessage `json:"document"`
			Video    json.RawMessage `json:"video"`
			Voice    json.RawMessage `json:"voice"`
			Chat     struct {
				ID   int64  `json:"id"`
				Type string `json:"type"`
			} `json:"chat"`
			From struct {
				IsBot bool `json:"is_bot"`
			} `json:"from"`
			Reply *struct {
				MessageID int64 `json:"message_id"`
			} `json:"reply_to_message"`
		} `json:"message"`
	}
	err := t.call(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": waitSec, "limit": 100, "allowed_updates": []string{"message"},
	}, &raw)
	if err != nil {
		return nil, err
	}
	out := make([]Update, 0, len(raw))
	for _, u := range raw {
		up := Update{ID: u.UpdateID}
		if u.Message != nil {
			up.Chat = strconv.FormatInt(u.Message.Chat.ID, 10)
			up.Private = u.Message.Chat.Type == "private"
			up.FromBot = u.Message.From.IsBot
			up.Text = u.Message.Text
			up.Media = len(u.Message.Photo) > 0 || len(u.Message.Document) > 0 || len(u.Message.Video) > 0 || len(u.Message.Voice) > 0
			if up.Text == "" {
				up.Text = u.Message.Caption
			}
			if u.Message.Reply != nil && u.Message.Reply.MessageID != 0 {
				up.ReplyTo = strconv.FormatInt(u.Message.Reply.MessageID, 10)
			}
		}
		out = append(out, up)
	}
	return out, nil
}
