//go:build integration

package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// Buchungsvorschläge des KI-Zugangs (Zeit und Material): vorschlagen, im Browser bestätigen, genau einmal.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run KIRest ./internal/web/

// browser: Anfrage wie aus dem angemeldeten Browser an die Seite (GET), „Buchen“ oder „Verwerfen“.
func (k *kiEnv) browser(uid, id, action string, form url.Values, change func(*http.Request)) (int, string) {
	k.t.Helper()
	u, err := k.h.userByID(k.ctx, uid)
	k.must(err)
	if k.h.jwtSecret == "" {
		k.t.Fatal("jwtSecret fehlt")
	}
	method, path := "POST", "/ki-vorschlag/"+id+"/"+action
	if action == "" {
		method, path = "GET", "/ki-vorschlag/"+id
	}
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "amr": "pwd", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(k.h.jwtSecret))
	k.must(err)
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
	if change != nil {
		change(req)
	}
	rec := httptest.NewRecorder()
	req = withSessionFingerprint(req)
	switch action {
	case "":
		k.h.MCPProposalPage(rec, req)
	case "verwerfen":
		k.h.MCPProposalDiscardWeb(rec, req)
	default:
		k.h.MCPBookingApplyWeb(rec, req)
	}
	return rec.Code, html.UnescapeString(rec.Body.String())
}

func (k *kiEnv) page(uid, id string, want int) string {
	k.t.Helper()
	code, body := k.browser(uid, id, "", nil, nil)
	if code != want {
		k.t.Fatalf("Seite: %d statt %d: %.400s", code, want, body)
	}
	return body
}

func (k *kiEnv) book(id string, want int, persons ...string) string {
	k.t.Helper()
	code, body := k.browser(k.me, id, "buchen", kiForm(persons...), nil)
	if i := strings.Index(body, `class="kib-msg"`); i > 0 {
		body = body[i:]
	}
	if code != want {
		k.t.Fatalf("Buchen: %d statt %d: %.600s", code, want, body)
	}
	return body
}

// proposal: Vorschlag über ein Werkzeug, liefert seine Kennung.
func (k *kiEnv) proposal(tool string, args map[string]any) string {
	k.t.Helper()
	args["request_id"] = "v" + k.sfx + "-" + time.Now().Format("150405.000000000")
	defer delete(args, "request_id")
	out := k.ok(tool, args)
	u, _ := out["url"].(string)
	if out["booked"] != false || !strings.Contains(u, "/ki-vorschlag/") {
		k.t.Fatalf("%s: kein Vorschlag: %v", tool, out)
	}
	return u[strings.LastIndex(u, "/")+1:]
}

func (k *kiEnv) reject(tool string, args map[string]any, want string) string {
	k.t.Helper()
	args["request_id"] = "r" + k.sfx + "-" + time.Now().Format("150405.000000000")
	defer delete(args, "request_id")
	return k.fails(tool, args, want)
}

// mcpOpenMonth setzt den Monatsbeginn für Zeitvorschläge. mcpTestHandler nimmt den Vormonat dazu, damit Abschlüsse mit
// Minuten auch am Monatsersten früh gehen; die echte Grenze prüfen TestKITimeMonthRule und TestKIFinishNotLastMonth.
func mcpOpenMonth(t *testing.T, begin func(time.Time) time.Time) {
	old := timeProposalMonth
	timeProposalMonth = begin
	t.Cleanup(func() { timeProposalMonth = old })
}

// Abschließen mit einer Zeit, die vor dem Monat beginnt: nichts abgeschlossen, kein Vorschlag, Hinweis auf das PDH.
func TestKIFinishNotLastMonth(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	first := time.Now().Truncate(time.Minute).Add(-5 * time.Minute)
	mcpOpenMonth(t, func(time.Time) time.Time { return first })
	for before, kind := range []string{"fault", "maintenance"} {
		id := k.record(kind)
		tool, args := k.finish(kind, id)
		args["minutes"] = 20
		k.reject(tool, args, "Vormonat")
		delete(args, "minutes")
		args["minutes"], args["start"] = 2, first.Add(-time.Minute).In(workLocation).Format(mcpTimeLayout)
		k.reject(tool, args, "Vormonat")
		var status string
		k.must(k.pool.QueryRow(k.ctx, `SELECT status::text FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&status))
		if closedStatus[status] {
			t.Errorf("%s trotzdem abgeschlossen: %s", kind, status)
		}
		if open, err := k.h.mcpBookingOpen(k.ctx, k.me, mcpProposalTime, ""); err != nil || len(open) != before {
			t.Errorf("%s: Vorschlag angelegt (%v)", kind, err)
		}
		args["start"] = first.In(workLocation).Format(mcpTimeLayout) // ab dem Monatsbeginn geht es
		args["request_id"] = "fm" + k.sfx + kind
		if kind == "maintenance" {
			args["start"] = first.Add(2 * time.Minute).In(workLocation).Format(mcpTimeLayout)
		}
		if out := k.ok(tool, args); out["closed"] != true {
			t.Errorf("%s im laufenden Monat: %v", kind, out)
		}
	}
}

// ago: Ortszeit vor n Minuten, wie die Werkzeuge sie erwarten. Für time_book gibt es slot: ago liegt am Monatsersten
// früh im Vormonat.
func (k *kiEnv) ago(n int) string {
	return time.Now().In(workLocation).Add(-time.Duration(n) * time.Minute).Format(mcpTimeLayout)
}

// slotAt: volle Minute i (0 bis 4) ab dem ersten Aufruf im Test. time_book nimmt nur den laufenden Monat und höchstens
// 5 Minuten in der Zukunft – diese Minuten gehen deshalb auch am Monatsersten um 00:00.
func (k *kiEnv) slotAt(i int) time.Time {
	if k.first.IsZero() {
		k.first = monthSlot(0)
	}
	return k.first.Add(time.Duration(i) * time.Minute)
}

// slot: slotAt, wie die Werkzeuge die Ortszeit erwarten.
func (k *kiEnv) slot(i int) string { return k.slotAt(i).In(workLocation).Format(mcpTimeLayout) }

func (k *kiEnv) deny(uid, perm string) {
	k.t.Helper()
	k.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key = $2
		ON CONFLICT (user_id, permission_id) DO UPDATE SET granted = false`, uid, perm)
	k.warm()
}

func (k *kiEnv) times(uid string) int {
	return k.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid`, uid)
}

func TestKIRestTimeProposal(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.exec(`DELETE FROM app_settings WHERE key LIKE 'mcp.area.%'`)
	args := map[string]any{"type": "plant", "id": k.infra, "text": "Riemen gespannt", "start": k.slot(0), "end": k.slot(2)}
	k.reject("time_book", args, "ausgeschaltet")
	k.area(mcpAreaTime)
	k.fails("time_book", args, "request_id")

	// Zeiten müssen von der Person kommen: ohne Beginn, in der Zukunft, im Vormonat, verdreht
	for _, c := range []struct{ start, end, want string }{
		{"", k.slot(2), "Beginn fehlt"},
		{k.slot(0), "", "Ende fehlt"},
		{k.slot(2), k.slot(0), "Ende muss nach dem Beginn"},
		{k.slot(0), k.ago(-90), "Zukunft"},
		{correctMonthStart().Add(-time.Hour).Format(mcpTimeLayout), correctMonthStart().Add(-time.Minute).Format(mcpTimeLayout), "laufenden Monat"},
		// Nachtschicht, die am Monatsletzten beginnt und am Ersten endet
		{correctMonthStart().Add(-2 * time.Hour).Format(mcpTimeLayout), correctMonthStart().Format(mcpTimeLayout), "laufenden Monat"},
	} {
		k.reject("time_book", map[string]any{"type": "plant", "id": k.infra, "start": c.start, "end": c.end}, c.want)
	}

	id := k.proposal("time_book", args)
	if n := k.times(k.me); n != 0 {
		t.Fatalf("vor der Bestätigung gebucht: %d", n)
	}
	k.reject("time_book", args, "Wartend") // überschneidet den eigenen Vorschlag
	body := k.page(k.me, id, 200)
	for _, s := range []string{"KI-Vorschlag: Zeit", "KI Presse", "Riemen gespannt", "/buchen"} {
		if !strings.Contains(body, s) {
			t.Errorf("Seite ohne „%s“", s)
		}
	}
	k.book(id, 303)
	k.book(id, 409) // Doppelklick
	if n := k.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND origin_via = 'ki' AND NOT pending AND duration_min = 2`, k.me); n != 1 || k.times(k.me) != 1 {
		t.Fatalf("gebucht: %d von %d", n, k.times(k.me))
	}
	if !strings.Contains(k.page(k.me, id, 200), "gebucht") {
		t.Error("gebuchter Vorschlag ohne Zustand")
	}
	// eigene Buchung belegt die Zeit; dasselbe Ziel am selben Tag nur nach Rückfrage
	k.reject("time_book", args, "")
	args["start"], args["end"] = k.slot(3), k.slot(4)
	k.reject("time_book", args, "confirm_same_day")
	args["confirm_same_day"] = true
	id = k.proposal("time_book", args)
	if !strings.Contains(k.page(k.me, id, 200), "schon Zeit gebucht") {
		t.Error("Hinweis auf vorhandene Zeit fehlt")
	}
	// Inzwischen anders belegt: beim Bestätigen neu geprüft, der Vorschlag bleibt offen
	k.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min) VALUES ($1::uuid, 'production', $2::uuid, 'x', $3, $4, 1)`, k.me, k.infra, k.slotAt(3), k.slotAt(4))
	k.book(id, 409)
	if n := k.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, id); n != 1 {
		t.Error("gescheiterte Buchung hat den Vorschlag verbraucht")
	}
	if code, _ := k.browser(k.me, id, "verwerfen", nil, nil); code != 303 || k.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid`, id) != 0 {
		t.Error("Verwerfen ging nicht")
	}

	// time_day: nur eigene Zeiten
	other := k.person("ki-andere", "technician")
	k.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min) VALUES ($1::uuid, 'production', $2::uuid, 'Fremdzeit', $3, $4, 1)`, other, k.infra, k.slotAt(0), k.slotAt(1))
	text, isErr := k.raw(k.key, "time_day", map[string]any{"date": time.Now().In(workLocation).Format("2006-01-02"), "user_id": other})
	if isErr || strings.Contains(text, "Fremdzeit") || !strings.Contains(text, "KI Presse") {
		t.Errorf("time_day: %s", text)
	}
	// Kein Klartext im Protokoll
	if n := k.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND (mcp_calls::text LIKE '%Riemen%' OR mcp_calls::text LIKE '%Wartend:%' OR mcp_calls::text LIKE '%Vorhanden:%')`, k.me); n != 0 {
		t.Errorf("Text oder Uhrzeiten im KI-Protokoll: %d", n)
	}
}

// Fremde, verfallene und entzogene Vorschläge buchen nichts.
func TestKIRestProposalGuards(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime)
	boss := k.person("ki-chef", "admin")
	args := map[string]any{"type": "plant", "id": k.infra, "start": k.slot(0), "end": k.slot(1)}
	id := k.proposal("time_book", args)

	k.page(boss, id, 303) // auch ein anderer Administrator nicht
	for _, act := range []string{"buchen", "verwerfen"} {
		if code, _ := k.browser(boss, id, act, nil, nil); code == 200 || code >= 500 || k.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, id) != 1 {
			t.Errorf("fremdes %s: %d", act, code)
		}
	}
	for name, change := range map[string]func(*http.Request){
		"fremde Seite": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"Schlüssel":    func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") },
		"ohne Cookie":  func(r *http.Request) { r.Header.Del("Cookie") },
	} {
		if code, _ := k.browser(k.me, id, "buchen", nil, change); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
	// Schalter aus, dann wieder an
	k.exec(`UPDATE app_settings SET value = '0' WHERE key = $1`, mcpAreaKeyPrefix+mcpAreaTime)
	k.book(id, 410)
	k.exec(`UPDATE app_settings SET value = '1' WHERE key = $1`, mcpAreaKeyPrefix+mcpAreaTime)
	// Zugang zurückgezogen
	k.exec(`UPDATE mcp_tokens SET revoked_at = now() WHERE user_id = $1::uuid`, k.me)
	k.book(id, 410)
	k.exec(`UPDATE mcp_tokens SET revoked_at = NULL WHERE user_id = $1::uuid`, k.me)
	// abgelaufen
	k.exec(`UPDATE mcp_proposals SET expires_at = now() - interval '1 second' WHERE id = $1::uuid`, id)
	k.book(id, 410)
	if !strings.Contains(k.page(k.me, id, 200), "gilt nicht mehr") {
		t.Error("abgelaufener Vorschlag ohne Hinweis")
	}
	k.exec(`UPDATE mcp_proposals SET expires_at = now() + interval '1 hour' WHERE id = $1::uuid`, id)
	if n := k.times(k.me); n != 0 {
		t.Fatalf("trotz Sperre gebucht: %d", n)
	}

	// Zwei Fenster gleichzeitig: genau eine Buchung
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = k.browser(k.me, id, "buchen", kiForm(), nil)
		}()
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		if c == 303 {
			won++
		}
	}
	if won != 1 || k.times(k.me) != 1 {
		t.Fatalf("gleichzeitig: %v, %d Buchungen", codes, k.times(k.me))
	}

	// Höchstens 20 offene Vorschläge
	k.exec(`INSERT INTO mcp_proposals (kind, user_id, payload, summary, link_ref, token_id, expires_at)
		SELECT 'time', $1::uuid, p.payload, 'x', '', p.token_id, now() + interval '1 hour' FROM mcp_proposals p, generate_series(1, 20) WHERE p.id = $2::uuid`, k.me, id)
	k.exec(`UPDATE mcp_proposals SET payload = jsonb_set(jsonb_set(payload, '{time,start}', '"2020-01-01T08:00:00Z"'), '{time,end}', '"2020-01-01T09:00:00Z"') WHERE user_id = $1::uuid AND applied_at IS NULL`, k.me)
	k.reject("time_book", map[string]any{"type": "other", "text": "Büro", "start": k.slot(2), "end": k.slot(3)}, "Es warten schon 20")
	k.exec(`DELETE FROM mcp_proposals WHERE user_id = $1::uuid`, k.me)
}

// Entzogene Rechte zwischen Vorschlag und Bestätigung (Rolle mit Einzelrechten).
func TestKIRestProposalRevokedRights(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime, mcpAreaStock)
	part, node := k.part("Dichtung", "", 5)
	p := k.person("ki-recht", "technician")
	for _, q := range []string{permMCPUse, permMCPWork, permMCPTime, permMCPStock, "inventory.view", "inventory.book", "faults.view", "faults.edit", "infrastructure.view"} {
		k.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, true FROM permissions WHERE key = $2 ON CONFLICT DO NOTHING`, p, q)
	}
	f := k.fault("Undicht")
	k.me, k.key = p, k.token(p)
	k.warm()
	timeID := k.proposal("time_book", map[string]any{"type": "plant", "id": k.infra, "start": k.slot(0), "end": k.slot(1)})
	stockID := k.proposal("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 2}}})

	k.deny(p, permMCPTime)
	k.book(timeID, 403)
	k.deny(p, "inventory.book")
	if s := k.book(stockID, 409); !strings.Contains(s, "Keine Berechtigung") {
		t.Errorf("ohne Buchungsrecht: %.300s", s)
	}
	if k.times(p) != 0 || k.count(`SELECT count(*) FROM stock_movements WHERE fault_id = $1::uuid`, f) != 0 {
		t.Error("trotz entzogener Rechte gebucht")
	}
}

// „War dabei“: erst nach der Bestätigung, unbestätigt, abwählbar.
func TestKIRestColleagues(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime)
	a, b := k.person("ki-kol-a", "technician"), k.person("ki-kol-b", "technician")
	f := k.fault("Zu zweit")
	args := map[string]any{"type": "fault", "id": f, "text": "Motor getauscht", "start": k.slot(0), "end": k.slot(2), "colleagues": []string{a, b}}
	k.reject("time_book", map[string]any{"type": "plant", "id": k.infra, "start": k.slot(0), "end": k.slot(2), "colleagues": []string{a}}, "nur bei Störung")
	k.reject("time_book", map[string]any{"type": "fault", "id": f, "start": k.slot(0), "end": k.slot(2), "colleagues": []string{k.me}}, "eigene Person")
	id := k.proposal("time_book", args)
	if k.times(a)+k.times(b) != 0 {
		t.Fatal("Kollegen vor der Bestätigung eingetragen")
	}
	if n := strings.Count(k.page(k.me, id, 200), `name="person"`); n != 2 {
		t.Fatalf("%d Personen zur Auswahl", n)
	}
	fremd := k.person("ki-fremd", "technician")
	k.book(id, 303, a, fremd) // b abgewählt, fremd stand nie im Vorschlag
	if k.times(b) != 0 || k.times(fremd) != 0 {
		t.Error("abgewählte oder untergeschobene Person eingetragen")
	}
	if n := k.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND pending AND pending_from = $2::uuid AND ref_id = $3::uuid`, a, k.me, f); n != 1 || k.times(a) != 1 {
		t.Errorf("Zeit der Kollegin ist nicht unbestätigt: %d", n)
	}
	if n := k.count(`SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND NOT pending`, k.me); n != 1 {
		t.Errorf("eigene Zeit: %d", n)
	}
	if n := k.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND mcp_calls::text LIKE '%ki-kol%'`, k.me); n != 0 {
		t.Error("Name im KI-Protokoll")
	}
	// Überschneidung bei der Kollegin: nichts wird gebucht, auch die eigene Zeit nicht
	g := k.fault("Zweite")
	id = k.proposal("time_book", map[string]any{"type": "fault", "id": g, "start": k.slot(3), "end": k.slot(4), "colleagues": []string{a}})
	k.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min) VALUES ($1::uuid, 'production', $2::uuid, 'x', $3, $4, 1)`, a, k.infra, k.slotAt(3), k.slotAt(4))
	k.book(id, 409, a)
	if n := k.count(`SELECT count(*) FROM time_entries WHERE ref_id = $1::uuid`, g); n != 0 {
		t.Errorf("teilweise gebucht: %d", n)
	}
	k.book(id, 303)
}

// Zeit aus dem Abschluss: Abschluss sofort, Zeit erst nach der Bestätigung.
func TestKIRestFinishProposesTime(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.exec(`DELETE FROM app_settings WHERE key LIKE 'mcp.area.%'`)
	f := k.fault("Abschluss")
	args := map[string]any{"type": "fault", "id": f, "stand": k.stand("fault", f), "comment": "Getauscht", "root_cause": "Verschleiß", "no_parts": true}
	k.fails("work_finish", args, "Arbeitszeit")
	args["minutes"] = 20
	col := k.person("ki-dabei", "technician")
	args["colleagues"] = []string{col}
	k.fails("work_finish", args, "ausgeschaltet") // Kollegen nur mit Bereich „Zeiten“
	delete(args, "colleagues")
	out := k.ok("work_finish", args)
	link, _ := out["time_proposal"].(string)
	if out["closed"] != true || out["time_booked"] != false || link == "" || !strings.Contains(out["text"].(string), "NICHT gebucht") {
		t.Fatalf("Abschluss: %v", out)
	}
	if k.times(k.me) != 0 {
		t.Fatal("Zeit ohne Bestätigung gebucht")
	}
	k.book(link[strings.LastIndex(link, "/")+1:], 303)
	if n := k.count(`SELECT COALESCE(sum(duration_min), 0)::int FROM time_entries WHERE ref_id = $1::uuid`, f); n != 20 {
		t.Errorf("gebucht: %d min", n)
	}
	// Läuft noch die eigene Uhr am Vorgang, schließt die KI nicht ab
	g := k.fault("Uhr läuft")
	k.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at) VALUES ($1::uuid, 'fault', $2::uuid, 'x', now())`, k.me, g)
	k.fails("work_finish", map[string]any{"type": "fault", "id": g, "stand": k.stand("fault", g), "comment": "x", "root_cause": "y", "no_parts": true, "minutes": 5}, "läuft noch")

	// Wartung: die Dauer am Auftrag kommt erst mit der Bestätigung
	k.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, k.me)
	k.area(mcpAreaMaint)
	m := k.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ('KI Zeitwartung', $1::uuid, CURRENT_DATE, $2::uuid) RETURNING id::text`, k.infra, k.me)
	out = k.ok("maint_finish", map[string]any{"id": m, "stand": k.stand("maintenance", m), "comment": "Geschmiert", "no_parts": true, "minutes": 10, "start": k.ago(90), "request_id": "mf1" + k.sfx})
	link, _ = out["time_proposal"].(string)
	if link == "" || k.count(`SELECT COALESCE(duration_min, 0) FROM maintenance_tasks WHERE id = $1::uuid`, m) != 0 {
		t.Fatalf("Wartung: %v", out)
	}
	k.book(link[strings.LastIndex(link, "/")+1:], 303)
	if n := k.count(`SELECT COALESCE(duration_min, 0) FROM maintenance_tasks WHERE id = $1::uuid`, m); n != 10 {
		t.Errorf("Dauer am Auftrag: %d", n)
	}
}

func (k *kiEnv) qty(part, node string) int {
	k.t.Helper()
	return k.count(`SELECT COALESCE(sum(qty), 0)::int FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, part, node)
}

func TestKIRestStock(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.exec(`DELETE FROM app_settings WHERE key LIKE 'mcp.area.%'`)
	part, node := k.part("Lager 6205", "", 5)
	_, node2 := k.part("Anderes", "", 0)
	f := k.fault("Lager defekt")
	item := func(q any) []map[string]any { return []map[string]any{{"part_id": part, "place_id": node, "qty": q}} }
	out := map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": item(2)}
	k.reject("stock_propose", out, "ausgeschaltet")
	k.area(mcpAreaStock)

	// suchen
	text, isErr := k.raw(k.key, "stock_find", map[string]any{"query": "KI-Lager 6205" + k.sfx, "place": "Regal Anderes" + k.sfx})
	if isErr || !strings.Contains(text, part) || !strings.Contains(text, node) || !strings.Contains(text, node2) || !strings.Contains(text, `"free":5`) {
		t.Fatalf("stock_find: %s", text)
	}
	// reservieren: sofort, nur einmal je request_id
	res := map[string]any{"ref_type": "fault", "ref_id": f, "part_id": part, "place_id": node, "qty": 1, "request_id": "res" + k.sfx}
	if r := k.ok("stock_reserve", res); r["ok"] != true || k.qty(part, node) != 4 {
		t.Fatalf("reservieren: %v, Bestand %d", r, k.qty(part, node))
	}
	k.raw(k.key, "stock_reserve", res)
	if k.qty(part, node) != 4 {
		t.Error("dieselbe request_id reservierte zweimal")
	}

	// Vorschlag bucht nichts; die Einzelheiten nennt die Antwort an die KI, nicht das Protokoll
	k.reject("stock_propose", map[string]any{"kind": "out", "items": item(1)}, "Bezug")
	k.reject("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": item(0)}, "Menge")
	k.reject("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": item(9)}, "frei sind 4 Stk")
	k.reject("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": append(item(3), item(2)...)}, "Position 2")
	if n := k.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND mcp_calls::text LIKE '%Lager 6205%'`, k.me); n != 0 {
		t.Error("Teilename im KI-Protokoll")
	}
	id := k.proposal("stock_propose", out)
	if k.qty(part, node) != 4 {
		t.Fatal("Vorschlag hat gebucht")
	}
	body := strings.Join(strings.Fields(k.page(k.me, id, 200)), " ")
	for _, s := range []string{"KI-Vorschlag: Material", "Entnahme", "Lager 6205", "frei jetzt 4 → danach 2", "Lager defekt"} {
		if !strings.Contains(body, s) {
			t.Errorf("Seite ohne „%s“", s)
		}
	}
	// Eine wartende Entnahme hält den Abschluss auf
	fin := map[string]any{"type": "fault", "id": f, "stand": k.stand("fault", f), "comment": "x", "root_cause": "y", "no_parts": true, "minutes": 5}
	k.fails("work_finish", fin, "noch Material reserviert")
	resID := k.id(`SELECT id::text FROM fault_pending_parts WHERE fault_id = $1::uuid`, f)
	_, err := k.h.inv.ReturnReservation(k.ctx, "fault", f, resID, 0, k.me)
	k.must(err)
	fin["stand"] = k.stand("fault", f)
	k.fails("work_finish", fin, "wartet noch eine Materialentnahme")
	_, err = k.h.inv.Reserve(k.ctx, "fault", f, part, node, 1, k.me)
	k.must(err)
	k.book(id, 303)
	k.book(id, 409)
	if k.qty(part, node) != 2 || k.count(`SELECT count(*) FROM stock_movements WHERE fault_id = $1::uuid AND type::text = 'out' AND notes LIKE '%über den KI-Zugang, von % bestätigt%'`, f) != 1 {
		t.Fatalf("Entnahme: Bestand %d", k.qty(part, node))
	}
	// dieselbe Buchung noch einmal: Hinweis an die KI und auf der Seite
	r := k.ok("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": item(2), "request_id": "dop" + k.sfx})
	if !strings.Contains(r["text"].(string), "Dieselbe Buchung") {
		t.Errorf("Doppelte ohne Hinweis: %v", r)
	}
	id = r["url"].(string)[strings.LastIndex(r["url"].(string), "/")+1:]
	if !strings.Contains(k.page(k.me, id, 200), "schon einmal gebucht") {
		t.Error("Position nicht markiert")
	}
	// Inzwischen fehlt der Bestand: nichts gebucht, die Seite sagt warum
	_, err = k.h.inv.Book(k.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementOut, Qty: 1, StorageNodeID: node}, k.me)
	k.must(err)
	if s := k.book(id, 409); !strings.Contains(s, "Bestand reicht nicht") || k.qty(part, node) != 1 {
		t.Errorf("ohne Bestand: %.300s", s)
	}

	// Zugang, Umbuchung, Rückgabe
	k.book(k.proposal("stock_propose", map[string]any{"kind": "in", "items": item("2,5"), "reference": "LS 4711"}), 303)
	if n := k.count(`SELECT (qty * 10)::int FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, part, node); n != 35 {
		t.Errorf("Zugang: %d Zehntel", n)
	}
	move := []map[string]any{{"part_id": part, "place_id": node, "to_place_id": node2, "qty": 1}}
	k.reject("stock_propose", map[string]any{"kind": "transfer", "items": []map[string]any{{"part_id": part, "place_id": node, "to_place_id": node, "qty": 1}}}, "derselbe Lagerplatz")
	id = k.proposal("stock_propose", map[string]any{"kind": "transfer", "items": move})
	k.book(id, 303)
	k.book(id, 409)
	if k.qty(part, node2) != 1 {
		t.Errorf("Umbuchung: %d", k.qty(part, node2))
	}
	k.exec(`UPDATE faults SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`, f)
	k.reject("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": item(1)}, "")
	k.book(k.proposal("stock_propose", map[string]any{"kind": "return", "ref_type": "fault", "ref_id": f, "items": item(1)}), 303)

	// laufende Inventur: beim Vorschlagen und beim Bestätigen
	id = k.proposal("stock_propose", map[string]any{"kind": "in", "items": item(1)})
	sess := k.id(`INSERT INTO inventory_sessions (from_node_id, to_node_id, status, created_by) VALUES ($1::uuid, $1::uuid, 'open', $2::uuid) RETURNING id::text`, node, k.me)
	k.exec(`INSERT INTO inventory_session_items (session_id, storage_node_id) VALUES ($1::uuid, $2::uuid)`, sess, node)
	k.exec(`INSERT INTO inventory_session_nodes (session_id, node_id) VALUES ($1::uuid, $2::uuid)`, sess, node)
	t.Cleanup(func() { _ = testdb.PurgeStock(context.Background(), k.pool, testdb.Scope{Sessions: []string{sess}}) })
	before := k.count(`SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, part)
	k.reject("stock_propose", map[string]any{"kind": "in", "items": item(1)}, "Inventur")
	if s := k.book(id, 409); !strings.Contains(s, "Inventur") || k.count(`SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, part) != before {
		t.Errorf("Inventur: %.300s", s)
	}
}

// Abteilung, Stammabteilung eines Administrators und Anlage im Bau gelten auch über die KI.
func TestKIRestStockScope(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaStock, mcpAreaTime)
	dA, dB := k.dept("KIS A "), k.dept("KIS B ")
	partA, nodeA := k.part("Teil A", dA, 5)
	partB, nodeB := k.part("Teil B", dB, 5)
	f := k.fault("Bezug")
	k.exec(`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f, k.infra0("KIS Anlage ", dA))
	t.Cleanup(func() { _, _ = k.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, f) })
	args := func(part, node string) map[string]any {
		return map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 1}}}
	}
	admin, adminKey := k.me, k.key
	// eigene Rolle ohne Rechte; Lagerrechte nur in A
	p := k.person("ki-lager", "kis"+k.sfx)
	for _, q := range []string{permMCPUse, permMCPWork, permMCPStock, permMCPTime, "faults.view", "faults.edit", "infrastructure.view"} {
		k.grant(p, q, "", true)
	}
	k.grant(p, "inventory.view", dA, true)
	k.grant(p, "inventory.book", dA, true)
	k.me, k.key = p, k.token(p)
	k.warm()
	k.proposal("stock_propose", args(partA, nodeA))
	k.reject("stock_propose", args(partB, nodeB), "")
	if text, _ := k.raw(k.key, "stock_find", map[string]any{"query": "Teil B" + k.sfx, "place": "Regal Teil B" + k.sfx}); strings.Contains(text, nodeB) {
		t.Errorf("fremder Lagerplatz sichtbar: %s", text)
	}

	// Anlage im Bau: ohne Mitgliedschaft weder Material noch Zeit
	proj := k.id(`INSERT INTO projects (name, created_by) VALUES ('KIS Projekt', $1::uuid) RETURNING id::text`, admin)
	bau := k.infra0("KIS Bau ", dA)
	k.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, proj, bau)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = k.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, bau)
		_, _ = k.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	x := args(partA, nodeA)
	x["ref_type"], x["ref_id"] = "asset", bau
	k.reject("stock_propose", x, "Recht zum Buchen")
	k.reject("time_book", map[string]any{"type": "plant", "id": bau, "start": k.slot(0), "end": k.slot(1)}, "")

	// Stammabteilung: Vorschlag vorher, Grenze danach
	k.me, k.key = admin, adminKey
	id := k.proposal("stock_propose", args(partB, nodeB))
	k.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, admin, dA)
	k.adminMode("on")
	k.warm()
	k.reject("stock_propose", args(partB, nodeB), "")
	k.book(id, 409)
	if k.qty(partB, nodeB) != 5 {
		t.Error("außerhalb der Stammabteilung gebucht")
	}
	k.adminMode("off")
}
