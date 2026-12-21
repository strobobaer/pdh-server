//go:build integration

// Kommentar ohne Anmeldung (easy_comment.go) und Fertigmelden über den QR-Sprung (scan_jump.go)
// gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'EasyComment|ScanFinish' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func easyCommentRouter(e *wfEnv) http.Handler {
	r := chi.NewRouter()
	r.With(e.h.guestWriteGate).Post("/e/{id}/comment", e.h.EasyCommentWeb)
	return r
}

type ecResp struct {
	Code int
	OK   bool
	Err  string
}

func easyCommentPost(h http.Handler, asset string, body map[string]any, hdr map[string]string) ecResp {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/e/"+asset+"/comment", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-PDH-Easy", "1")
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	req.RemoteAddr = "10.10.20.5:4000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var m struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return ecResp{rec.Code, m.Success, m.Error}
}

func (e *wfEnv) fault(name, status, infra string) string {
	return e.id(`INSERT INTO faults (title, description, severity, status, created_by, infrastructure_id) VALUES ($1, '', 'low', $2, $3::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		name+" "+e.sfx, status, e.other, infra)
}

func (e *wfEnv) ticketAt(name, status, infra string) string {
	id := e.ticket(name, status, "")
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, infra)
	return id
}

func TestEasyCommentFlow(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	sub := e.infra("ecSub", e.deptA, e.infraA)
	h := easyCommentRouter(e)
	good := func(id string) map[string]any {
		return map[string]any{"kind": "ticket", "id": id, "text": "Pumpe läuft wieder", "name": "Max"}
	}
	subTicket := e.ticketAt("EC Unteranlage", "open", sub)
	fault := e.fault("EC Störung", "detected", e.infraA)
	otherAsset := e.ticketAt("EC fremde Anlage", "open", e.infraB)
	closed := e.ticketAt("EC geschlossen", "closed", e.infraA)
	archived := e.ticketAt("EC archiviert", "open", e.infraA) // Trigger löscht archived_at bei offenem Status
	e.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, archived)

	// Teilbaum: Vorgang an einer Unteranlage geht über den Code der Anlage
	if r := easyCommentPost(h, e.infraA, good(subTicket), nil); r.Code != 200 || !r.OK {
		t.Fatalf("Unteranlage: %+v", r)
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid AND origin = 'guest_link' AND user_id = $2::uuid AND text LIKE 'Max: %'`, subTicket, pdhGuestUserID); n != 1 {
		t.Errorf("Kommentar mit Herkunft guest_link und Gast-Konto: %d", n)
	}
	// Störung an der Anlage selbst
	if r := easyCommentPost(h, e.infraA, map[string]any{"kind": "fault", "id": fault, "text": "Sicherung ist raus"}, nil); r.Code != 200 || !r.OK {
		t.Fatalf("Störung: %+v", r)
	}
	if n := e.count(`SELECT COUNT(*) FROM fault_comments WHERE fault_id = $1::uuid AND origin = 'guest_link' AND user_id = $2::uuid`, fault, pdhGuestUserID); n != 1 {
		t.Errorf("Störungskommentar: %d", n)
	}
	// kein Abgleich: nichts in der Warteliste des Abgleichs für diese Kommentare
	if n := e.count(`SELECT COUNT(*) FROM sync_outbox WHERE payload::text LIKE '%'||$1||'%'`, subTicket); n != 0 {
		t.Errorf("Kommentar eines Gastes im Abgleich: %d", n)
	}
	// Vorgang einer fremden Anlage, geschlossen, archiviert, nicht vorhanden, falsche Art
	for name, body := range map[string]map[string]any{
		"fremde Anlage": good(otherAsset), "geschlossen": good(closed), "archiviert": good(archived),
		"unbekannt": good("33333333-3333-4333-8333-333333333333"), "Aufgabe": {"kind": "task", "id": subTicket, "text": "Hallo da"},
	} {
		want := 404
		if name == "Aufgabe" {
			want = 400
		}
		if r := easyCommentPost(h, e.infraA, body, nil); r.Code != want {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = ANY($1::uuid[])`, []string{otherAsset, closed, archived}); n != 0 {
		t.Errorf("trotzdem geschrieben: %d", n)
	}
	// Hürden: Kopfzeile, Honigtopf, Name unter 3 Buchstaben, zu kurzer Text
	if r := easyCommentPost(h, e.infraA, good(subTicket), map[string]string{"X-PDH-Easy": ""}); r.Code != 400 {
		t.Errorf("ohne Kopfzeile: %+v", r)
	}
	hp := good(subTicket)
	hp["website"], hp["text"] = "http://spam", "Honigtopf-Text"
	if r := easyCommentPost(h, e.infraA, hp, nil); r.Code != 200 || e.count(`SELECT COUNT(*) FROM ticket_comments WHERE text LIKE '%Honigtopf-Text%'`) != 0 {
		t.Errorf("Honigtopf: %+v", r)
	}
	short := good(subTicket)
	short["name"] = "MK"
	if r := easyCommentPost(h, e.infraA, short, nil); r.Code != 400 || r.Err != "name" {
		t.Errorf("Name unter 3 Buchstaben: %+v", r)
	}
	short["name"], short["text"] = "", "ab"
	if r := easyCommentPost(h, e.infraA, short, nil); r.Code != 400 || r.Err != "text" {
		t.Errorf("Text zu kurz: %+v", r)
	}
	// Herkunft der Anfrage: fremde Seite im Browser wird abgewiesen
	if r := easyCommentPost(h, e.infraA, good(subTicket), map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}); r.Code != 403 {
		t.Errorf("fremde Herkunft: %+v", r)
	}
	// derselbe Text am selben Vorgang binnen 10 Minuten: nur einmal
	before := e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, subTicket)
	if r := easyCommentPost(h, e.infraA, good(subTicket), nil); r.Code != 200 || e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid`, subTicket) != before {
		t.Errorf("doppelter Text: %+v", r)
	}
	// offene Auswahl: nur offene, sichtbare Vorgänge des Teilbaums
	var ids []string
	for _, it := range e.h.easyOpenRecords(e.ctx, "de", e.infraA) {
		ids = append(ids, it.ID)
	}
	joined := strings.Join(ids, ",")
	for _, want := range []string{subTicket, fault} {
		if !strings.Contains(joined, want) {
			t.Errorf("offene Auswahl ohne %s: %s", want, joined)
		}
	}
	for _, bad := range []string{otherAsset, closed, archived} {
		if strings.Contains(joined, bad) {
			t.Errorf("offene Auswahl mit %s", bad)
		}
	}
}

func TestEasyCommentLimitsAndSwitch(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 1000, 1000)
	id := e.ticketAt("EC Grenzen", "open", e.infraA)
	h := easyCommentRouter(e)
	post := func(i int) ecResp {
		return easyCommentPost(h, e.infraA, map[string]any{"kind": "ticket", "id": id, "text": fmt.Sprintf("Kommentar Nummer %d", i)}, nil)
	}
	for i := 1; i <= 10; i++ {
		if r := post(i); r.Code != 200 {
			t.Fatalf("Kommentar %d: %+v", i, r)
		}
	}
	if r := post(11); r.Code != 429 {
		t.Errorf("11. Kommentar je Vorgang und Stunde: %+v", r)
	}
	// Grenze je Absender (vor jeder Abfrage)
	resetGuestLimits(t, 2, 1000)
	id2 := e.ticketAt("EC Absender", "open", e.infraA)
	for i := 1; i <= 3; i++ {
		r := easyCommentPost(h, e.infraA, map[string]any{"kind": "ticket", "id": id2, "text": fmt.Sprintf("Absender %d", i)}, nil)
		if (i <= 2) != (r.Code == 200) || (i == 3 && r.Code != 429) {
			t.Errorf("Absender-Grenze %d: %+v", i, r)
		}
	}
	// gemeinsames Stundenkontingent
	resetGuestLimits(t, 1000, 1)
	id3 := e.ticketAt("EC Stunde", "open", e.infraA)
	a := easyCommentPost(h, e.infraA, map[string]any{"kind": "ticket", "id": id3, "text": "Erster Kommentar"}, nil)
	b := easyCommentPost(h, e.infraA, map[string]any{"kind": "ticket", "id": id3, "text": "Zweiter Kommentar"}, nil)
	if a.Code != 200 || b.Code != 429 {
		t.Errorf("Stundenkontingent: %+v %+v", a, b)
	}
	// Firmenschalter aus: 404, nichts gespeichert; die Auswahl entfällt
	resetGuestLimits(t, 1000, 1000)
	e.setting(KeyEasyComments, "0")
	id4 := e.ticketAt("EC Schalter", "open", e.infraA)
	if r := easyCommentPost(h, e.infraA, map[string]any{"kind": "ticket", "id": id4, "text": "Geht nicht"}, nil); r.Code != 404 {
		t.Errorf("Schalter aus: %+v", r)
	}
	if e.h.easyCommentsEnabled(e.ctx) {
		t.Error("easyCommentsEnabled trotz Schalter aus")
	}
	e.setting(KeyEasyComments, "1")
	if !e.h.easyCommentsEnabled(e.ctx) {
		t.Error("Schalter an wirkt nicht")
	}
	// Wartung des Servers: gesperrt
	e.h.mlock.mu.Lock()
	e.h.mlock.locked = true
	e.h.mlock.mu.Unlock()
	r := easyCommentPost(h, e.infraA, map[string]any{"kind": "ticket", "id": id4, "text": "Während der Wartung"}, nil)
	e.h.mlock.mu.Lock()
	e.h.mlock.locked = false
	e.h.mlock.mu.Unlock()
	if r.Code != 503 {
		t.Errorf("Wartung: %+v", r)
	}
}

// Fertigmelden über den QR-Sprung: nur mit Abschluss-Recht UND Instandhaltung oder Anlagenverantwortlicher.
func TestScanFinishRules(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	id := e.ticketAt("SF Vorgang", "open", e.infraA) // ohne Zuständige: normal darf jeder
	other := e.ticketAt("SF Vorgang B", "open", e.infraB)
	mk := func(name, dept string, resolve bool) *users.User {
		u := e.roleUser(name, "")
		e.exec(`UPDATE users SET department = $2 WHERE id = $1::uuid`, u.ID, dept)
		if resolve {
			e.grant(u.ID, "tickets.resolve", "", true)
		}
		return u
	}
	maint := mk("sfmaint", "Instandhaltung", true)
	maintNoRight := mk("sfnoright", "Instandhaltung", false)
	outsider := mk("sfout", "Verwaltung", true)
	resp := mk("sfresp", "Verwaltung", true)
	e.exec(`UPDATE infrastructure SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.infraA, resp.ID)
	e.warm()
	k := completionKinds["ticket"]
	may := func(u *users.User, rec string) bool {
		return e.h.scanMayFinish(withUser(httptest.NewRequest("GET", "/", nil), u), k, rec)
	}
	for name, c := range map[string]struct {
		u    *users.User
		rec  string
		want bool
	}{
		"Instandhaltung mit Recht": {maint, id, true}, "Anlagenverantwortlicher mit Recht": {resp, id, true},
		"Instandhaltung ohne Recht": {maintNoRight, id, false}, "fremde Abteilung ohne Verantwortung": {outsider, id, false},
		"Verantwortlicher einer anderen Anlage": {resp, other, false},
	} {
		if got := may(c.u, c.rec); got != c.want {
			t.Errorf("%s: %v, erwartet %v", name, got, c.want)
		}
	}
	// die weite Regel „ohne Zuständige darf jeder“ gilt im normalen Weg, über den Sprung nicht
	req := withUser(httptest.NewRequest("GET", "/", nil), maintNoRight)
	if !e.h.canFinish(req, k, id) {
		t.Error("Vorbedingung: im normalen Weg darf eine beteiligte Person fertigmelden")
	}
	strictReq := withUser(httptest.NewRequest("GET", "/", nil), maintNoRight)
	strictReq.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: "1"})
	if e.h.canFinish(strictReq, k, id) {
		t.Error("Sprung-Sitzung: Fertigmelden ohne Recht erlaubt")
	}

	// Seite nach dem Sprung: Assistent für den Vorgang, Hinweis, oder nichts
	view := func(u *users.User, asset, q string, jump bool) scanFinishView {
		r := withUser(httptest.NewRequest("GET", "/a/"+asset+"?fertig="+q, nil), u)
		if jump {
			r.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: "1"})
		}
		return e.h.scanFinishFor(r, asset, q)
	}
	if v := view(maint, e.infraA, "ticket:"+id, true); v.ID != id || v.Kind != "ticket" || v.Minutes != 2 || v.Denied {
		t.Errorf("erlaubt: %+v", v)
	}
	if v := view(maint, e.infraA, "ticket:"+id, false); v.ID != id || v.Minutes != 0 {
		t.Errorf("bereits angemeldet, keine Abmeldezeit: %+v", v)
	}
	if v := view(outsider, e.infraA, "ticket:"+id, true); !v.Denied || v.ID != "" {
		t.Errorf("verboten: %+v", v)
	}
	if v := view(maint, e.infraB, "ticket:"+id, true); v.ID != "" || v.Denied {
		t.Errorf("Vorgang gehört nicht zur Anlage: %+v", v)
	}
	if v := view(maint, e.infraA, "task:"+id, true); v.ID != "" {
		t.Errorf("falsche Art: %+v", v)
	}
	e.exec(`UPDATE tickets SET status = 'closed' WHERE id = $1::uuid`, id)
	if v := view(maint, e.infraA, "ticket:"+id, true); v.ID != "" || v.Denied {
		t.Errorf("geschlossen: %+v", v)
	}

	// Assistent selbst (Auskunft und Abschluss) in der Sprung-Sitzung: Antwort 403 ohne Recht
	open := e.ticketAt("SF Assistent", "open", e.infraA)
	call := func(u *users.User, method string) int {
		req := httptest.NewRequest(method, "/complete/ticket/"+open, strings.NewReader(`{"finish":true,"comment":"erledigt"}`))
		req.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: "1"})
		rc := chi.NewRouteContext()
		rc.URLParams.Add("type", "ticket")
		rc.URLParams.Add("id", open)
		req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			e.h.CompletionInfoWeb(w, req)
		} else {
			e.h.CompletionWeb(w, req)
		}
		return w.Code
	}
	if c := call(outsider, http.MethodGet); c != 403 {
		t.Errorf("Auskunft ohne Instandhaltung: %d", c)
	}
	if c := call(outsider, http.MethodPost); c != 403 {
		t.Errorf("Abschluss ohne Instandhaltung: %d", c)
	}
	if c := call(maint, http.MethodGet); c != 200 {
		t.Errorf("Auskunft mit Instandhaltung: %d", c)
	}
}
