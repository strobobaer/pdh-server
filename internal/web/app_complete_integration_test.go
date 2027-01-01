//go:build integration

// Abschluss-Assistent, Zeiten, Schichtplan und Chat der PDH-App gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppMore ./internal/web/
package web

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
)

func newAppMoreEnv(t *testing.T) *appStockEnv {
	s := newAppStockEnv(t)
	h := s.h
	h.time = timetracking.NewService(timetracking.NewRepository(s.pool))
	faults.SetInventoryService(h.inv)
	tickets.SetInventoryService(h.inv)
	t.Cleanup(func() { faults.SetInventoryService(nil); tickets.SetInventoryService(nil) })
	r := chi.NewRouter()
	g := r.With(h.AppAuth)
	g.Get("/api/app/v1/me", h.AppMeAPI)
	g.Get("/api/app/v1/work/{type}/{id}", h.AppWorkDetailAPI)
	g.Get("/api/app/v1/work/{type}/{id}/complete", h.AppCompleteInfoAPI)
	g.Get("/api/app/v1/work/{type}/{id}/material", h.AppWorkMaterialAPI)
	g.Get("/api/app/v1/time/day", h.AppTimeDayAPI)
	g.Get("/api/app/v1/time/refs", h.AppTimeRefsAPI)
	g.Get("/api/app/v1/time/it-assets", h.AppTimeAssetsAPI)
	g.Get("/api/app/v1/shifts", h.AppShiftsAPI)
	g.Get("/api/app/v1/chat", h.AppChatAPI)
	g.Get("/api/app/v1/chat/unread", h.AppChatUnreadAPI)
	g.Get("/api/app/v1/chat/files/{id}", h.AppChatFileAPI)
	g.Get("/api/app/v1/chat/{id}/messages", h.AppChatMessagesAPI)
	w := r.With(h.AppAuth, h.AppWrite)
	w.Post("/api/app/v1/work/{type}/{id}/complete", h.AppCompleteAPI)
	w.Post("/api/app/v1/work/{type}/{id}/material", h.AppWorkReserveAPI)
	w.Post("/api/app/v1/work/{type}/{id}/material/{item}/remove", h.AppWorkUnreserveAPI)
	w.Post("/api/app/v1/time/entries", h.AppTimeAddAPI)
	w.Post("/api/app/v1/time/entries/{id}/remove", h.AppTimeRemoveAPI)
	w.Post("/api/app/v1/time/entries/{id}/confirm", h.AppTimeConfirmAPI)
	w.Post("/api/app/v1/chat/direct", h.AppChatDirectAPI)
	w.Post("/api/app/v1/chat/{id}/messages", h.AppChatSendAPI)
	w.Post("/api/app/v1/chat/{id}/read", h.AppChatReadAPI)
	r.With(h.AppAuthChatFile, h.AppWrite).Post("/api/app/v1/chat/{id}/files", h.AppChatSendFileAPI)
	s.router = r
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = s.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id IN ($1::uuid, $2::uuid)`, s.uid, s.other)
		_, _ = s.pool.Exec(bg, `DELETE FROM chat_conversations WHERE id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, s.uid)
	})
	return s
}

func (s *appStockEnv) do(path string, body map[string]any, want int, once string) map[string]any {
	s.t.Helper()
	rec, m := s.post("/api/app/v1/"+path, body, once)
	if rec.Code != want {
		s.t.Fatalf("%s %v: %d statt %d: %s", path, body, rec.Code, want, rec.Body.String())
	}
	return m
}

func (s *appStockEnv) booked(user string) int {
	return s.count(`SELECT COUNT(*) FROM time_entries WHERE user_id = $1::uuid`, user)
}

func TestAppMoreComplete(t *testing.T) {
	s := newAppMoreEnv(t)
	s.seed()
	fid := s.idOf("faults", "Stoerung")
	path := "work/fault/" + fid + "/complete"
	info := s.lib(path, 200)
	if info["can_finish"] != true || info["root_cause"] != true || len(info["parts"].([]any)) != 0 || info["checklist"] != nil || info["parts_url"] != nil {
		t.Errorf("angaben: %v", info)
	}
	if !strings.Contains(fmt.Sprint(info["colleagues"]), s.other) {
		t.Error("kollege fehlt")
	}
	// Material: reservieren, auch zweimal mit derselben Kennung nur einmal
	node := s.node("Regal ", "regal", "", "")
	part := s.part("Lager ", node, 5)
	if got := fmt.Sprint(s.lib("work/fault/"+fid+"/material?q="+"Lager", 200)); !strings.Contains(got, part) || !strings.Contains(got, node) {
		t.Errorf("auswahl: %s", got)
	}
	mat := "work/fault/" + fid + "/material"
	for _, q := range []string{"0", "-1", "x", "NaN", "Inf"} {
		s.do(mat, map[string]any{"part": part, "place": node, "qty": q}, 422, "")
	}
	if m := s.do(mat, map[string]any{"part": part, "place": node, "qty": "9"}, 422, ""); m["error"] == "" {
		t.Error("zu viel ohne Meldung")
	}
	once := s.once()
	for range 2 {
		m := s.do(mat, map[string]any{"part": part, "place": node, "qty": "2"}, 200, once)
		if len(m["parts"].([]any)) != 1 {
			t.Fatalf("reserviert: %v", m)
		}
	}
	if q := s.qty(part, node); q != 3 {
		t.Errorf("bestand nach dem reservieren: %v", q)
	}
	item := s.lib(path, 200)["parts"].([]any)[0].(map[string]any)["id"].(string)
	for range 2 { // zweimal entfernen schadet nicht
		if m := s.do(mat+"/"+item+"/remove", nil, 200, ""); len(m["parts"].([]any)) != 0 {
			t.Errorf("entfernt: %v", m)
		}
	}
	if q := s.qty(part, node); q != 5 {
		t.Errorf("bestand nach dem entfernen: %v", q)
	}
	// Prüfungen des Assistenten
	for _, body := range []map[string]any{
		{"finish": true, "no_parts": true, "minutes": 30},
		{"finish": true, "minutes": 30, "comment": "Motor getauscht"},
		{"finish": true, "no_parts": true, "comment": "Motor getauscht"},
	} {
		if m := s.do(path, body, 422, ""); m["code"] != "app_invalid_input" || m["error"] == "" {
			t.Errorf("%v: %v", body, m)
		}
	}
	if s.booked(s.uid) != 0 {
		t.Error("abgelehnt und trotzdem Zeit gebucht")
	}
	// Geht noch weiter: Zeit für beide, Kollege unbestätigt; Wiederholung bucht nicht noch einmal
	once = s.once()
	body := map[string]any{"minutes": 30, "start": time.Now().Add(-3 * time.Hour).Format("2006-01-02T15:04"), "comment": "Fehler gesucht", "colleagues": []string{s.other}, "target": waitStatus}
	if m := s.do(path, body, 200, once); m["closed"] != false || m["message"] == "" {
		t.Errorf("weiter: %v", m)
	}
	if m := s.do(path, body, 200, once); m["replay"] != true || m["closed"] != false {
		t.Errorf("wiederholt: %v", m)
	}
	if s.booked(s.uid) != 1 || s.count(`SELECT COUNT(*) FROM time_entries WHERE user_id = $1::uuid AND pending`, s.other) != 1 {
		t.Error("zeit doppelt oder nicht gebucht")
	}
	if st := s.id(`SELECT status::text FROM faults WHERE id = $1::uuid`, fid); st != "in_progress" {
		t.Errorf("target aus der App darf nichts verschieben: %s", st)
	}
	// Überschneidung: 409, nichts geschrieben
	if m := s.do(path, body, 409, ""); m["code"] != "app_conflict" {
		t.Errorf("überschneidung: %v", m)
	}
	// Warten
	until := time.Now().AddDate(0, 0, 9)
	for until.Weekday() != time.Wednesday {
		until = until.AddDate(0, 0, 1)
	}
	m := s.do(path, map[string]any{"wait": true, "wait_until": until.Format("2006-01-02"), "wait_reason": "Teil bestellt", "comment": "wartet auf Teil", "due": "keep"}, 200, "")
	if m["status"] != waitStatus {
		t.Errorf("warten: %v", m)
	}
	// Fertig, danach zu
	if m := s.do(path, map[string]any{"finish": true, "no_parts": true, "comment": "Motor getauscht", "root_cause": "Lager defekt"}, 200, ""); m["closed"] != true {
		t.Errorf("fertig: %v", m)
	}
	s.do(path, map[string]any{"finish": true, "no_parts": true, "comment": "nochmal"}, 409, "")
	s.lib(path, 409)
	s.lib("work/fault/"+s.other+"/complete", 404)
	// Gerät ohne die Art
	s.exec(`UPDATE app_devices SET allowed_types = '{task}' WHERE id = $1::uuid`, s.devID)
	appDeviceCache.forget(s.devID)
	s.lib("work/ticket/"+s.idOf("tickets", "Ticket")+"/complete", 403)
	s.do("work/ticket/"+s.idOf("tickets", "Ticket")+"/complete", map[string]any{"comment": "abc", "minutes": 5}, 403, "")
	if got := fmt.Sprint(s.lib("time/refs", 200)); strings.Contains(got, "ticket") || !strings.Contains(got, "task") {
		t.Errorf("vorgänge trotz gesperrter art: %s", got)
	}
	s.do("time/entries", map[string]any{"start": "2026-01-01T10:00", "end": "2026-01-01T11:00", "kind": "ref", "ref_type": "ticket", "id": s.idOf("tickets", "Ticket")}, 403, "")
}

func TestAppMoreTime(t *testing.T) {
	s := newAppMoreEnv(t)
	s.seed()
	// at(5) ist jetzt, jede Stufe weniger eine Minute später: so liegt alles im laufenden Monat, auch am Monatsersten früh
	first := monthSlot(0)
	at := func(h int) string { return local(first.Add(time.Duration(5-h) * time.Minute)) }
	if d := s.lib("time/day", 200); d["today"] != true || d["free"] == nil {
		t.Errorf("tag: %v", d)
	}
	s.lib("time/day?d=2999-01-01", 422)
	fid := s.idOf("faults", "Stoerung")
	once := s.once()
	body := map[string]any{"start": at(5), "end": at(4), "kind": "ref", "ref_type": "fault", "id": fid, "note": "gesucht"}
	id := s.do("time/entries", body, 200, once)["id"].(string)
	if again := s.do("time/entries", body, 200, once)["id"]; again != id || s.booked(s.uid) != 1 {
		t.Errorf("doppelt: %v %v", id, again)
	}
	if d := s.id(`SELECT description FROM time_entries WHERE id = $1::uuid`, id); !strings.Contains(d, "Stoerung") || !strings.Contains(d, "gesucht") {
		t.Errorf("text: %s", d)
	}
	if m := s.do("time/entries", body, 409, ""); m["error"] == "app_conflict" {
		t.Errorf("überschneidung ohne Satz: %v", m)
	}
	s.do("time/entries", map[string]any{"start": at(3), "end": at(2), "kind": "plant", "id": s.infra}, 200, "")
	s.do("time/entries", map[string]any{"start": at(2), "end": at(1), "kind": "other"}, 422, "")
	s.do("time/entries", map[string]any{"start": at(2), "end": at(1), "kind": "other", "note": "Schichtübergabe"}, 200, "")
	s.do("time/entries", map[string]any{"start": at(1), "end": at(2), "kind": "other", "note": "x"}, 409, "")
	s.do("time/entries", map[string]any{"start": at(1), "end": at(0), "kind": "project", "id": s.infra}, 422, "")
	once = s.once()
	s.do("time/entries/"+id+"/remove", nil, 200, once)
	s.do("time/entries/"+id+"/remove", nil, 200, once)
	s.do("time/entries/"+id+"/remove", nil, 404, "")
	// Vorschlag bestätigen; fremde Buchungen gibt es für die App nicht
	add := func(user string, h int) string {
		return s.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, pending, pending_from)
			VALUES ($1::uuid, 'fault', $2::uuid, 'Vorschlag', now() - make_interval(hours => $3), now() - make_interval(hours => $3 - 1), true, $4::uuid) RETURNING id::text`, user, fid, h, s.other)
	}
	mine, foreign := add(s.uid, 9), add(s.other, 9)
	if !strings.Contains(fmt.Sprint(s.lib("time/day", 200)["suggestions"]), mine) {
		t.Error("vorschlag fehlt")
	}
	s.do("time/entries/"+foreign+"/confirm", nil, 404, "")
	s.do("time/entries/"+foreign+"/remove", nil, 404, "")
	s.do("time/entries/"+mine+"/confirm", nil, 200, "")
	if s.count(`SELECT COUNT(*) FROM time_entries WHERE pending AND id = $1::uuid`, mine) != 0 {
		t.Error("nicht bestätigt")
	}
}

func TestAppMoreShifts(t *testing.T) {
	s := newAppMoreEnv(t)
	s.deny("shifts.view", "shifts.edit")
	s.lib("shifts", 403)
	if f := s.lib("me", 200)["features"].(map[string]any); f["shifts"] != false || f["complete"] != true || f["time"] != true {
		t.Errorf("me: %v", f)
	}
	s.allow("shifts.view")
	model := s.id(`INSERT INTO shift_models (name) VALUES ($1) RETURNING id::text`, "AM"+s.sfx)
	shift := s.id(`INSERT INTO shift_definitions (model_id, name, short_name, start_time, end_time, min_staff) VALUES ($1::uuid, 'Frühschicht', 'F', '06:00', '14:00', 2) RETURNING id::text`, model)
	week := mondayOf(time.Now()).AddDate(0, 0, 7)
	s.exec(`INSERT INTO shift_assignments (user_id, shift_id, date, note, created_by) VALUES ($1::uuid, $2::uuid, $3, 'geheime Notiz', $4::uuid)`, s.uid, shift, week, s.other)
	s.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days) VALUES ($1::uuid, 'sick', 'approved', $2, $2, 1)`, s.other, week)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = s.pool.Exec(bg, `DELETE FROM shift_assignments WHERE shift_id = $1::uuid`, shift)
		_, _ = s.pool.Exec(bg, `DELETE FROM shift_definitions WHERE id = $1::uuid`, shift)
		_, _ = s.pool.Exec(bg, `DELETE FROM shift_models WHERE id = $1::uuid`, model)
		_, _ = s.pool.Exec(bg, `DELETE FROM absences WHERE user_id = $1::uuid`, s.other)
	})
	m := s.lib("shifts?week="+week.Format("2006-01-02")+"&model="+model, 200)
	row := m["rows"].([]any)[0].(map[string]any)
	cell := row["cells"].([]any)[0].(map[string]any)
	if row["name"] != "Frühschicht" || cell["under"] != true || cell["people"].([]any)[0].(map[string]any)["me"] != true || len(m["days"].([]any)) != 7 {
		t.Errorf("plan: %v", m)
	}
	txt := fmt.Sprint(m)
	if strings.Contains(txt, "geheime") || strings.Contains(strings.ToLower(txt), "krank") || strings.Contains(txt, "sick") {
		t.Error("notiz oder grund in der antwort")
	}
	if !strings.Contains(fmt.Sprint(m["away"].([]any)[0]), "abwesend") {
		t.Errorf("abwesend: %v", m["away"])
	}
}

func (s *appStockEnv) sendFile(path string, data []byte, once string) *httptest.ResponseRecorder {
	req := appSignedRequest(s.t, s.key, "POST", path, data, time.Now(), s.nonce())
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
	req.Header.Set("Authorization", "PDHApp "+s.token)
	req.Header.Set("X-PDH-App-Version", "1.5.0")
	req.Header.Set("X-PDH-Once", once)
	req.RemoteAddr = "192.0.2.77:5000"
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func TestAppMoreChat(t *testing.T) {
	s := newAppMoreEnv(t)
	s.deny("chat.use")
	for _, p := range []string{"chat", "chat/unread", "chat/" + s.uid + "/messages", "chat/files/" + s.uid} {
		s.lib(p, 403)
	}
	s.do("chat/direct", map[string]any{"user": s.other}, 403, "")
	s.allow("chat.use")
	s.do("chat/direct", map[string]any{"user": s.uid}, 422, "")
	conv := s.do("chat/direct", map[string]any{"user": s.other}, 200, "")["id"].(string)
	boot := fmt.Sprint(s.lib("chat", 200))
	if !strings.Contains(boot, conv) || strings.Contains(boot, "email") {
		t.Errorf("übersicht: %v", boot)
	}
	path := "chat/" + conv + "/messages"
	s.do(path, map[string]any{"body": "  "}, 422, "")
	once := s.once()
	a := s.do(path, map[string]any{"body": "Hallo <b>&"}, 200, once)
	b := s.do(path, map[string]any{"body": "Hallo <b>&"}, 200, once)
	if a["id"] != b["id"] || a["body"] != "Hallo <b>&" || s.count(`SELECT COUNT(*) FROM chat_messages WHERE conversation_id = $1::uuid AND kind = 'text'`, conv) != 1 {
		t.Errorf("doppelt gesendet: %v %v", a, b)
	}
	// Datei: ankommen, laden, Sperre für Fremde, unzulässige Endung
	s.must(os.MkdirAll(chatFileDir, 0o755))
	img := []byte("\x89PNG\r\n\x1a\n0000000000")
	if rec := s.sendFile("/api/app/v1/chat/"+conv+"/files?name=foto.png", img, s.once()); rec.Code != http.StatusOK {
		t.Fatalf("datei: %d %s", rec.Code, rec.Body.String())
	}
	file := s.id(`SELECT id::text FROM chat_files WHERE conversation_id = $1::uuid`, conv)
	if rec := s.call("GET", "/api/app/v1/chat/files/"+file, nil, s.key, s.token, "1.5.0"); rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), img) {
		t.Errorf("laden: %d", rec.Code)
	}
	if rec := s.sendFile("/api/app/v1/chat/"+conv+"/files?name=bo.exe", img, s.once()); rec.Code != 422 {
		t.Errorf("exe: %d %s", rec.Code, rec.Body.String())
	}
	// ungelesen und gelesen
	s.exec(`INSERT INTO chat_messages (conversation_id, user_id, body, created_at) VALUES ($1::uuid, $2::uuid, 'Antwort', now() + interval '1 millisecond')`, conv, s.other)
	time.Sleep(5 * time.Millisecond)
	if n := s.lib("chat/unread", 200)["unread"]; n != 1.0 {
		t.Errorf("ungelesen: %v", n)
	}
	if n := len(s.lib(path, 200)["messages"].([]any)); n != 3 {
		t.Errorf("nachrichten: %d", n)
	}
	s.do("chat/"+conv+"/read", nil, 200, "")
	if n := s.lib("chat/unread", 200)["unread"]; n != 0.0 {
		t.Errorf("nach dem lesen: %v", n)
	}
	// fremde Unterhaltung
	foreign := s.id(`INSERT INTO chat_conversations (kind, name) VALUES ('group', $1) RETURNING id::text`, "FG"+s.sfx)
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM chat_conversations WHERE id = $1::uuid`, foreign)
	})
	s.lib("chat/"+foreign+"/messages", 404)
	s.do("chat/"+foreign+"/messages", map[string]any{"body": "x"}, 404, "")
}
