//go:build integration

// Chat: Nachrichten archivieren, wiederherstellen und nur aus dem Archiv endgültig löschen
// (chat_archive.go, Migration 442).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ChatArchive ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type chatArchEnv struct {
	*atEnv
	h              *Handler
	router         chi.Router
	u1, u2, u3     string // u1, u2 im Chat, u3 nicht
	u1U, u2U, u3U  *users.User
	conv           string
	msgs           []string // u1, u2, u1
	filePath, file string
}

func newChatArchEnv(t *testing.T) *chatArchEnv {
	e := &chatArchEnv{atEnv: newATEnv(t)}
	e.u1 = e.user("cha1", "worker", false)
	e.u2 = e.user("cha2", "worker", false)
	e.u3 = e.user("cha3", "worker", false)
	for _, u := range []string{e.u1, e.u2, e.u3} {
		e.grant(u, "chat.use", "", true)
	}
	e.warm()
	e.u1U = &users.User{ID: e.u1, Role: "worker", Username: "cha1"}
	e.u2U = &users.User{ID: e.u2, Role: "worker", Username: "cha2"}
	e.u3U = &users.User{ID: e.u3, Role: "worker", Username: "cha3"}
	e.h = &Handler{db: e.pool, rbac: e.rb}
	r := chi.NewRouter()
	r.Get("/chat/api/conversations/{id}/messages", e.h.ChatMessages)
	r.Get("/chat/api/conversations/{id}/files", e.h.ChatFilesList)
	r.Get("/chat/api/search", e.h.ChatSearch)
	r.Get("/chat/api/conversations/{id}/archive", e.h.ChatArchiveList)
	r.Post("/chat/api/conversations/{id}/archive-messages", e.h.ChatArchiveMessages)
	r.Post("/chat/api/conversations/{id}/restore-messages", e.h.ChatRestoreMessages)
	r.Post("/chat/api/conversations/{id}/purge-archive", e.h.ChatPurgeArchive)
	e.router = r

	e.conv = e.id(`INSERT INTO chat_conversations (kind, name) VALUES ('group', $1) RETURNING id::text`, "Archivtest "+e.sfx)
	for _, u := range []string{e.u1, e.u2} {
		e.exec(`INSERT INTO chat_members (conversation_id, user_id) VALUES ($1::uuid, $2::uuid)`, e.conv, u)
	}
	base := time.Now().Add(-time.Hour)
	for i, who := range []string{e.u1, e.u2, e.u1} {
		e.msgs = append(e.msgs, e.id(`INSERT INTO chat_messages (conversation_id, user_id, body, created_at) VALUES ($1::uuid, $2::uuid, $3, $4) RETURNING id::text`,
			e.conv, who, "Archivwort "+e.sfx+" "+string(rune('a'+i)), base.Add(time.Duration(i)*time.Minute)))
	}
	// Anhang an der ersten Nachricht (liegt wirklich auf der Platte)
	e.file = "archtest-" + e.sfx + ".txt"
	e.filePath = filepath.Join(chatFileDir, e.file)
	if err := os.MkdirAll(chatFileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO chat_files (message_id, conversation_id, filename, storage_path, created_by) VALUES ($1::uuid, $2::uuid, 'a.txt', $3, $4::uuid)`,
		e.msgs[0], e.conv, e.file, e.u1)
	t.Cleanup(func() {
		_ = os.Remove(e.filePath)
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM chat_conversations WHERE id = $1::uuid`, e.conv)
		for _, u := range []string{e.u1, e.u2, e.u3} {
			_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, u)
		}
	})
	return e
}

func (e *chatArchEnv) call(u *users.User, method, path, body string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, withUser(req, u))
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func (e *chatArchEnv) visible(u *users.User) int {
	e.t.Helper()
	_, m := e.call(u, "GET", "/chat/api/conversations/"+e.conv+"/messages", "")
	l, _ := m["messages"].([]any)
	return len(l)
}

func (e *chatArchEnv) archived(u *users.User) int {
	e.t.Helper()
	_, m := e.call(u, "GET", "/chat/api/conversations/"+e.conv+"/archive", "")
	n, _ := m["count"].(float64)
	return int(n)
}

func (e *chatArchEnv) exists(msg string) bool {
	return e.id(`SELECT count(*)::text FROM chat_messages WHERE id = $1::uuid`, msg) == "1"
}

func TestChatArchiveOnlyOwnView(t *testing.T) {
	e := newChatArchEnv(t)
	hub := e.h.chat()
	ev := hub.subscribe(e.u1)
	defer hub.unsubscribe(e.u1, ev)

	code, m := e.call(e.u1U, "POST", "/chat/api/conversations/"+e.conv+"/archive-messages", "")
	if code != 200 || m["archived"] != float64(3) {
		t.Fatalf("archivieren: %d %v", code, m)
	}
	if n := e.visible(e.u1U); n != 0 {
		t.Errorf("u1 sieht noch %d Nachrichten", n)
	}
	if n := e.visible(e.u2U); n != 3 {
		t.Errorf("u2 sieht %d statt 3 (fremde Sicht darf sich nicht ändern)", n)
	}
	if n := e.archived(e.u1U); n != 3 {
		t.Errorf("Archiv u1: %d", n)
	}
	if n := e.archived(e.u2U); n != 0 {
		t.Errorf("Archiv u2: %d", n)
	}
	// Suche und Dateiliste folgen der eigenen Sicht
	req := httptest.NewRequest("GET", "/chat/api/search?q=Archivwort+"+e.sfx, nil)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, withUser(req, e.u1U))
	var hits []any
	_ = json.Unmarshal(rec.Body.Bytes(), &hits)
	if len(hits) != 0 {
		t.Errorf("Suche findet archivierte Nachrichten: %d", len(hits))
	}
	rec = httptest.NewRecorder()
	e.router.ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/chat/api/search?q=Archivwort+"+e.sfx, nil), e.u2U))
	hits = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &hits)
	if len(hits) != 3 {
		t.Errorf("Suche u2: %d statt 3", len(hits))
	}
	// Hub: das eigene Fenster erfährt davon
	deadline := time.After(2 * time.Second)
	for got := false; !got; {
		select {
		case x := <-ev:
			got = x.Type == "archive" // zuvor kommt die Anwesenheitsmeldung
		case <-deadline:
			t.Fatal("kein Ereignis archive")
		}
	}
	// Wiederherstellen
	code, m = e.call(e.u1U, "POST", "/chat/api/conversations/"+e.conv+"/restore-messages", `{"ids":["`+e.msgs[1]+`"]}`)
	if code != 200 || m["restored"] != float64(1) {
		t.Fatalf("wiederherstellen: %d %v", code, m)
	}
	if n := e.visible(e.u1U); n != 1 {
		t.Errorf("nach Wiederherstellen sichtbar: %d", n)
	}
	code, _ = e.call(e.u1U, "POST", "/chat/api/conversations/"+e.conv+"/restore-messages", `{"all":true}`)
	if n := e.visible(e.u1U); code != 200 || n != 3 {
		t.Errorf("alles zurück: %d %d", code, n)
	}
}

func TestChatArchiveForeignChatRefused(t *testing.T) {
	e := newChatArchEnv(t)
	base := "/chat/api/conversations/" + e.conv
	for _, c := range []struct{ method, path, body string }{
		{"POST", base + "/archive-messages", ""},
		{"GET", base + "/archive", ""},
		{"POST", base + "/restore-messages", `{"all":true}`},
		{"POST", base + "/purge-archive", `{"all":true}`},
	} {
		if code, _ := e.call(e.u3U, c.method, c.path, c.body); code != 404 {
			t.Errorf("%s %s: %d statt 404", c.method, c.path, code)
		}
	}
	if n := e.id(`SELECT count(*)::text FROM chat_message_hidden WHERE conversation_id = $1::uuid`, e.conv); n != "0" {
		t.Errorf("fremder Aufruf hat %s Zeilen geschrieben", n)
	}
	// ohne Recht chat.use: 403
	nobody := &users.User{ID: e.user("cha4", "worker", false), Role: "worker"}
	if code, _ := e.call(nobody, "POST", base+"/archive-messages", ""); code == 200 || code == 204 {
		t.Errorf("ohne Chat-Recht: %d", code)
	}
}

func TestChatPurgeOnlyArchived(t *testing.T) {
	e := newChatArchEnv(t)
	base := "/chat/api/conversations/" + e.conv
	// nichts archiviert: Auswahl und „alles“ löschen nichts
	code, m := e.call(e.u1U, "POST", base+"/purge-archive", `{"ids":["`+e.msgs[0]+`"]}`)
	if code != 409 {
		t.Fatalf("nicht archivierte Nachricht: %d %v", code, m)
	}
	code, m = e.call(e.u1U, "POST", base+"/purge-archive", `{"all":true}`)
	if code != 200 || m["purged"] != float64(0) {
		t.Fatalf("leeres Archiv leeren: %d %v", code, m)
	}
	if n := e.id(`SELECT count(*)::text FROM chat_messages WHERE conversation_id = $1::uuid`, e.conv); n != "3" {
		t.Fatalf("Nachrichten: %s", n)
	}
	if n := e.id(`SELECT count(*)::text FROM chat_message_hidden WHERE purged_at IS NOT NULL AND conversation_id = $1::uuid`, e.conv); n != "0" {
		t.Fatalf("gelöscht markiert: %s", n)
	}
	// archivieren, dann kommt eine neue Nachricht dazu
	e.call(e.u1U, "POST", base+"/archive-messages", "")
	fresh := e.id(`INSERT INTO chat_messages (conversation_id, user_id, body) VALUES ($1::uuid, $2::uuid, 'neu') RETURNING id::text`, e.conv, e.u2)
	// Mischauswahl (archiviert + neu) wird ganz abgelehnt
	code, _ = e.call(e.u1U, "POST", base+"/purge-archive", `{"ids":["`+e.msgs[0]+`","`+fresh+`"]}`)
	if code != 409 {
		t.Errorf("Mischauswahl: %d", code)
	}
	if n := e.id(`SELECT count(*)::text FROM chat_message_hidden WHERE purged_at IS NOT NULL AND conversation_id = $1::uuid`, e.conv); n != "0" {
		t.Errorf("Mischauswahl hat gelöscht: %s", n)
	}
	// falsche Anzahl: Rückfrage veraltet
	if code, _ = e.call(e.u1U, "POST", base+"/purge-archive", `{"all":true,"expect":2}`); code != 409 {
		t.Errorf("veraltete Anzahl: %d", code)
	}
	// Archiv leeren: nur Archiviertes
	code, m = e.call(e.u1U, "POST", base+"/purge-archive", `{"all":true,"expect":3}`)
	if code != 200 || m["purged"] != float64(3) {
		t.Fatalf("Archiv leeren: %d %v", code, m)
	}
	if n := e.visible(e.u1U); n != 1 {
		t.Errorf("neue Nachricht muss sichtbar bleiben, sichtbar: %d", n)
	}
	if !e.exists(fresh) {
		t.Error("neue Nachricht wurde gelöscht")
	}
	// u2 hat noch nichts gelöscht: alles bleibt für u2 da, Datei ebenfalls
	for _, id := range e.msgs {
		if !e.exists(id) {
			t.Errorf("Nachricht %s ist für u2 verschwunden", id)
		}
	}
	if _, err := os.Stat(e.filePath); err != nil {
		t.Errorf("Anhang zu früh entfernt: %v", err)
	}
	if n := e.visible(e.u2U); n != 4 {
		t.Errorf("u2 sieht %d statt 4", n)
	}
	// u1 sieht gelöschte nie wieder im Archiv
	if n := e.archived(e.u1U); n != 0 {
		t.Errorf("Archiv u1 nach dem Leeren: %d", n)
	}
	// Wiederherstellen geht nach dem Löschen nicht mehr
	e.call(e.u1U, "POST", base+"/restore-messages", `{"all":true}`)
	if n := e.visible(e.u1U); n != 1 {
		t.Errorf("gelöschte Nachrichten kamen zurück: %d", n)
	}
}

func TestChatPurgeRemovesWhenAllPurged(t *testing.T) {
	e := newChatArchEnv(t)
	base := "/chat/api/conversations/" + e.conv
	for _, u := range []*users.User{e.u1U, e.u2U} {
		if code, _ := e.call(u, "POST", base+"/archive-messages", ""); code != 200 {
			t.Fatalf("archivieren: %d", code)
		}
	}
	e.call(e.u1U, "POST", base+"/purge-archive", `{"all":true}`)
	if !e.exists(e.msgs[0]) {
		t.Fatal("Nachricht nach dem Löschen nur einer Person bereits weg")
	}
	code, m := e.call(e.u2U, "POST", base+"/purge-archive", `{"all":true}`)
	if code != 200 || m["removed"] != float64(3) {
		t.Fatalf("zweite Person: %d %v", code, m)
	}
	for _, id := range e.msgs {
		if e.exists(id) {
			t.Errorf("Nachricht %s noch da", id)
		}
	}
	if n := e.id(`SELECT count(*)::text FROM chat_files WHERE conversation_id = $1::uuid`, e.conv); n != "0" {
		t.Errorf("Dateizeile noch da: %s", n)
	}
	if _, err := os.Stat(e.filePath); !os.IsNotExist(err) {
		t.Errorf("Anhang liegt noch auf der Platte: %v", err)
	}
}

func TestChatPurgeKeepsParentWithOpenReplies(t *testing.T) {
	e := newChatArchEnv(t)
	base := "/chat/api/conversations/" + e.conv
	reply := e.id(`INSERT INTO chat_messages (conversation_id, parent_id, user_id, body) VALUES ($1::uuid, $2::uuid, $3::uuid, 'Antwort') RETURNING id::text`, e.conv, e.msgs[1], e.u1)
	// beide haben den Beitrag archiviert, die Antwort nicht
	for _, u := range []string{e.u1, e.u2} {
		e.exec(`INSERT INTO chat_message_hidden (message_id, user_id, conversation_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, e.msgs[1], u, e.conv)
	}
	e.call(e.u1U, "POST", base+"/purge-archive", `{"ids":["`+e.msgs[1]+`"]}`)
	code, m := e.call(e.u2U, "POST", base+"/purge-archive", `{"ids":["`+e.msgs[1]+`"]}`)
	if code != 200 || m["removed"] != float64(0) {
		t.Fatalf("Beitrag mit offener Antwort: %d %v", code, m)
	}
	if !e.exists(e.msgs[1]) || !e.exists(reply) {
		t.Error("Beitrag oder Antwort ging verloren")
	}
}
