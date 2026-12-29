package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Chat in der PDH-App (docs/app-arbeiten-api.md): dieselben Unterhaltungen und Regeln wie /chat (chat.go).
//
//	GET  /api/app/v1/chat                       Personen, Teams und Unterhaltungen mit ungelesenen Nachrichten
//	GET  /api/app/v1/chat/unread                Zahl der ungelesenen
//	GET  /api/app/v1/chat/{id}/messages         Nachrichten (?before= ältere)
//	POST /api/app/v1/chat/{id}/messages         senden {"body","parent"}
//	POST /api/app/v1/chat/{id}/files?name=      eine Datei senden (Körper = Datei)
//	POST /api/app/v1/chat/{id}/read             gelesen
//	POST /api/app/v1/chat/direct                Unterhaltung mit einer Person öffnen {"user"}
//	GET  /api/app/v1/chat/files/{id}            Datei laden

const (
	appStepChat     = "chat"
	appChatFileMax  = 20 << 20
	appChatReadTime = 5 * time.Minute
)

// AppAuthChatFile ist AppAuth mit der Größengrenze einer Datei im Chat.
func (h *Handler) AppAuthChatFile(next http.Handler) http.Handler {
	return h.appAuthLimit(next, &appUpload{readTime: appChatReadTime, perms: []string{"chat.use"}, limit: func(*http.Request) int { return appChatFileMax }})
}

func (h *Handler) appCanChat(r *http.Request) bool { return h.appIsPerson(r) && h.canChat(r) }

// appChatClaim merkt die Nachricht zur Kennung des Telefons in derselben Transaktion. So steht sie höchstens einmal im
// Chat, auch wenn die Antwort verloren ging. Außerhalb der App ohne Wirkung.
func appChatClaim(ctx context.Context, tx pgx.Tx, r *http.Request, msgID string) error {
	once := appOnce(r)
	if once == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE app_steps SET result_type = $2, result_id = $3::uuid WHERE id = $1::uuid`, once, appStepChat, msgID)
	return err
}

func (h *Handler) AppChatAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanChat) {
		return
	}
	c := appRun(h.ChatBootstrap, r)
	var in struct {
		Me            string            `json:"me"`
		Users         []chatUser        `json:"users"`
		Teams         []chatTeam        `json:"teams"`
		Conversations []json.RawMessage `json:"conversations"`
	}
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	if err := json.Unmarshal(c.body.Bytes(), &in); err != nil {
		appUnavailable(w, err, "chat", "", "app: chat laden")
		return
	}
	if crew := crewOf(r.Context()); crew != nil { // Team-Gerät: nur, was alle Gewählten sehen
		may, err := h.crewConvs(r.Context(), crew)
		if err != nil {
			appUnavailable(w, err, "chat", "", "app: unterhaltungen des teams")
			return
		}
		in.Teams = nil
		in.Conversations = slices.DeleteFunc(in.Conversations, func(raw json.RawMessage) bool {
			var c struct {
				ID string `json:"id"`
			}
			return json.Unmarshal(raw, &c) != nil || !may[c.ID]
		})
	}
	users := make([]map[string]any, len(in.Users)) // ohne E-Mail-Adressen, die braucht das Telefon nicht
	for i, u := range in.Users {
		users[i] = map[string]any{"id": u.ID, "name": u.Name, "initials": u.Initials, "department": u.Department, "online": u.Online, "bot": u.Bot}
	}
	teams := make([]map[string]any, len(in.Teams))
	for i, t := range in.Teams {
		teams[i] = map[string]any{"id": t.ID, "name": t.Name}
	}
	if in.Conversations == nil {
		in.Conversations = []json.RawMessage{}
	}
	terminalJSON(w, http.StatusOK, map[string]any{"me": in.Me, "users": users, "teams": teams, "conversations": in.Conversations})
}

func (h *Handler) AppChatUnreadAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanChat) {
		return
	}
	crew := crewOf(r.Context())
	if crew == nil {
		appRelay(w, r, h.ChatUnread)
		return
	}
	may, err := h.crewConvs(r.Context(), crew)
	var list []*chatConversation
	if err == nil {
		list, err = h.chatConversations(r.Context(), crew.ActorID)
	}
	if err != nil {
		appUnavailable(w, err, "chat", "", "app: ungelesene des teams")
		return
	}
	n := 0
	for _, c := range list {
		if may[c.ID] && !c.Muted {
			n += c.Unread
		}
	}
	terminalJSON(w, http.StatusOK, map[string]int{"unread": n, "mentions": 0})
}

func (h *Handler) AppChatMessagesAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.appChatConv(w, r); ok {
		appRelay(w, r, h.ChatMessages)
	}
}

func (h *Handler) appChatConv(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !h.appLibraryGate(w, r, h.appCanChat) {
		return "", false
	}
	id, ok := appLibraryID(w, r)
	return id, ok && h.crewConvOK(w, r, id)
}

// crewConvOK: am Team-Gerät nur Unterhaltungen, in denen alle Gewählten sind (Fremdes wie Unbekanntes).
func (h *Handler) crewConvOK(w http.ResponseWriter, r *http.Request, conv string) bool {
	crew := crewOf(r.Context())
	if crew == nil {
		return true
	}
	may, err := h.crewConvs(r.Context(), crew)
	if err != nil {
		appUnavailable(w, err, "chat", conv, "app: unterhaltungen des teams")
		return false
	}
	if !may[conv] {
		appLibraryNotFound(w)
	}
	return may[conv]
}

// AppChatSendAPI: POST …/messages {"body","parent"}.
func (h *Handler) AppChatSendAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.appChatConv(w, r); !ok || h.appChatAgain(w, r) {
		return
	}
	var in struct{ Body, Parent string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in) != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	sub, done := appValuesRequest(r, url.Values{"body": {in.Body}, "parent_id": {in.Parent}})
	defer done()
	h.appChatSend(w, r, sub)
}

// AppChatSendFileAPI: POST …/files?name= – der Körper ist die Datei; geprüft wird sie wie im Web (chatStoreFile).
func (h *Handler) AppChatSendFileAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.appChatConv(w, r); !ok || h.appChatAgain(w, r) {
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	data, err := io.ReadAll(r.Body)
	if err != nil || len(data) == 0 || name == "" {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Die Datei ist leer oder nicht lesbar.")
		return
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("files", name)
	if err == nil {
		_, err = part.Write(data)
	}
	if err == nil {
		err = mw.Close()
	}
	if err != nil {
		appUnavailable(w, err, "chat", "", "app: datei senden")
		return
	}
	sub, done := appSubRequest(r, mw.FormDataContentType(), buf.Bytes())
	defer done()
	h.appChatSend(w, r, sub)
}

// appChatAgain: Wiederholung einer schon gespeicherten Nachricht – diese liefern, nichts schreiben.
func (h *Handler) appChatAgain(w http.ResponseWriter, r *http.Request) bool {
	typ, id := appStepResult(r)
	if typ != appStepChat {
		return false
	}
	msgs, err := h.chatLoadMessagesByID(r.Context(), []string{id})
	if err != nil {
		appUnavailable(w, err, "chat", id, "app: nachricht laden")
		return true
	}
	if len(msgs) != 1 {
		terminalJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	terminalJSON(w, http.StatusOK, msgs[0])
	return true
}

func (h *Handler) appChatSend(w http.ResponseWriter, r, sub *http.Request) {
	c := appRun(h.ChatSend, sub)
	if !c.ok() {
		if c.code >= http.StatusInternalServerError {
			appKeepOnce(r) // vielleicht doch gespeichert: die Kennung bleibt, der nächste Versuch klärt es
		}
		appRelayErr(w, c)
		return
	}
	appKeepOnce(r)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(c.body.Bytes())
}

func (h *Handler) AppChatReadAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.appChatConv(w, r); ok {
		appRelay(w, r, h.ChatRead)
	}
}

func (h *Handler) AppChatDirectAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanChat) {
		return
	}
	if crewOf(r.Context()) != nil {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "Persönliche Nachrichten gibt es am Team-Gerät nicht.")
		return
	}
	var in struct{ User string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBodyMax)).Decode(&in) != nil || !bareUUIDRe.MatchString(in.User) || in.User == getUser(r).ID {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Bitte eine Person wählen.")
		return
	}
	b, _ := json.Marshal(map[string]string{"user_id": in.User})
	sub, done := appSubRequest(r, "application/json", b)
	defer done()
	appRelay(w, sub, h.ChatDirect)
}

// AppChatFileAPI: GET …/chat/files/{id} – direkt durchgereicht (große Dateien, Teilabrufe).
func (h *Handler) AppChatFileAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appCanChat) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok {
		return
	}
	if crewOf(r.Context()) != nil {
		var conv string
		if err := h.db.QueryRow(r.Context(), `SELECT conversation_id::text FROM chat_files WHERE id = $1::uuid`, id).Scan(&conv); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			appUnavailable(w, err, "chat", id, "app: datei im chat")
			return
		}
		if !h.crewConvOK(w, r, conv) {
			return
		}
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(appFileWriteTime))
	h.ChatFileDownload(w, r)
}
