//go:build integration

// Werkzeugarchiv Paket 3: Befunde aus der Prüfung – Löschen der Aufgabe mit fremden Werkzeugen, Aufgabe ins Archiv, Vorabprüfung im
// Abschluss-Assistenten, neutraler Titel, Frist im Widget, abgeschaltete Automatik, Restminuten, Eingaben nach einem Fehler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ToolingReview ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
	"pdh/internal/modules/tasks"
	"pdh/pkg/middleware"
)

func (e *tlEnv) taskOf(order string) string {
	return e.str(`SELECT task_id::text FROM tooling_orders WHERE id = $1::uuid`, order)
}

// complete: der Abschluss-Assistent zu einer Aufgabe.
func (e *tlEnv) complete(method, uid, task string, body any) (int, map[string]any) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequestWithContext(e.req(method, "/", uid, nil).Context(), method, "/complete/task/"+task, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(duedate.HeaderAnswer, "keep")
	fn := e.h.CompletionWeb
	if method == "GET" {
		fn = e.h.CompletionInfoWeb
	}
	w := e.serve("/complete/{type}/{id}", fn, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func finishBody(node string, ago time.Duration, tools ...map[string]any) map[string]any {
	return map[string]any{"finish": true, "no_parts": true, "comment": "fertig", "start": time.Now().Add(-ago).Format("2006-01-02T15:04"), "minutes": 10,
		"tooling": tools, "tooling_storage": node}
}

// Aufgabe löschen: nur, wer an jedem offenen Werkzeug schärfen darf. Hintergrundläufe (ohne Person) bleiben frei.
func TestToolingReviewTaskDeleteForeign(t *testing.T) {
	e := newTLEnv(t)
	all := e.newFrameUser("trdall", "tooling.view", "tooling.sharpen", "tasks.admin", "tasks.edit", "tasks.view", "mcp.use", "mcp.work")
	onlyA := e.sharpener("trda", "tasks.admin", "tasks.edit", "tasks.view", "mcp.use", "mcp.work")
	tA, tB := e.tool("Eigenes ", e.dA, ""), e.tool("Fremdes ", e.dB, "")
	order := e.orderOK(all, "auftrag", "l1", nil, tA, tB)
	task := e.taskOf(order)
	h, root, _ := newAPIV1(e.pool, e.h.rbac)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	del := func(uid string) *httptest.ResponseRecorder {
		tok, err := h.users.IssueToken(&users.User{ID: uid, Role: users.Role(e.role)}, time.Hour, nil)
		e.must(err)
		r := httptest.NewRequest("DELETE", "/api/v1/tasks/"+task, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		root.ServeHTTP(w, r)
		return w
	}
	w := del(onlyA)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Schärfauftrag") || strings.Contains(w.Body.String(), "Fremdes") {
		t.Errorf("fremdes offenes Werkzeug: %d %s", w.Code, w.Body.String())
	}
	if got := e.status(tA) + e.status(tB); got != "sharpening_intsharpening_int" {
		t.Fatalf("trotzdem zurückgesetzt: %s", got)
	}
	// derselbe Dienst für den Löschweg der Oberfläche und für den Löschantrag der KI
	if err := h.tasks.Delete(e.req("POST", "/", onlyA, nil).Context(), task); err == nil {
		t.Error("Löschweg der Oberfläche ohne Prüfung")
	}
	if err := e.h.mcpDeleteMay(e.req("POST", "/", onlyA, nil), task); err == nil || !strings.Contains(err.Error(), "Schärfauftrag") {
		t.Errorf("Löschantrag: %v", err)
	}
	// Das fremde hat ein Ergebnis: Dann hängt nichts Fremdes mehr daran
	wantCode(t, "Ergebnis", e.result(all, order, "l2", url.Values{"erg_" + tB: {"sharpened"}}, tB), 303)
	if err := e.h.mcpDeleteMay(e.req("POST", "/", onlyA, nil), task); err != nil {
		t.Errorf("Löschantrag ohne fremde offene: %v", err)
	}
	wantCode(t, "löschen", del(onlyA), 200)
	if got := e.status(tA) + e.status(tB); got != "waitingstock" {
		t.Errorf("nach dem Löschen: %s", got)
	}
	// Ohne Person: frei
	order = e.orderOK(all, "auftrag", "l3", nil, tA, tB)
	e.must(h.tasks.Delete(e.ctx, e.taskOf(order)))
	if got := e.status(tA) + e.status(tB); got != "waitingwaiting" {
		t.Errorf("Hintergrund: %s", got)
	}
}

// Ein Werkzeug wechselt die Abteilung, während das Löschen auf die Sperre wartet: nichts wird gelöscht.
func TestToolingReviewTaskDeleteRechecks(t *testing.T) {
	e := newTLEnv(t)
	uid := e.sharpener("trdr", "tasks.admin")
	tA := e.tool("Eigenes ", e.dA, "")
	task := e.taskOf(e.orderOK(uid, "auftrag", "lr", nil, tA))
	h, _, _ := newAPIV1(e.pool, e.h.rbac)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	var err error
	e.whileHeld(func() { err = h.tasks.Delete(e.req("POST", "/", uid, nil).Context(), task) },
		`UPDATE tooling_items SET department_id = '`+e.dB+`' WHERE id = '`+tA+`'`)
	if err == nil || e.status(tA) != "sharpening_int" {
		t.Errorf("gelöscht trotz Wechsel: %v %s", err, e.status(tA))
	}
}

// Aufgabe nur ins Archiv: Der Auftrag behält den Verweis, damit Zeit und Anteile stehen bleiben.
func TestToolingReviewArchiveKeepsTask(t *testing.T) {
	e := newTLEnv(t)
	uid := e.sharpener("trarch")
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	order := e.orderOK(uid, "auftrag", "a1", nil, t1, t2)
	task := e.taskOf(order)
	wantCode(t, "Ergebnis", e.result(uid, order, "a2", url.Values{"erg_" + t1: {"sharpened"}}, t1), 303)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background()) //nolint:errcheck // Lagerbewegungen sind unveränderlich: nie festschreiben
	var part string
	e.must(tx.QueryRow(e.ctx, `INSERT INTO spare_parts (name, part_number, created_by) VALUES ('TL ' || $1, 'TL-' || $1, $2::uuid) RETURNING id::text`, e.sfx, uid).Scan(&part))
	_, err = tx.Exec(e.ctx, `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, task_id, created_by) VALUES ($1::uuid, 'out', 1, 1, 0, $4::uuid, $2::uuid, $3::uuid)`, part, task, uid, e.ownShelf())
	e.must(err)
	archived, _, err := tasks.NewRepository(e.pool).DeleteIn(e.ctx, tx, task)
	e.must(err)
	var got string
	e.must(tx.QueryRow(e.ctx, `SELECT COALESCE(o.task_id::text, '-') || ' ' || (SELECT string_agg(i.status || ':' || x.result, ' ' ORDER BY i.name) FROM tooling_order_items x JOIN tooling_items i ON i.id = x.item_id WHERE x.order_id = o.id)
		FROM tooling_orders o WHERE o.id = $1::uuid`, order).Scan(&got))
	if !archived || got != task+" stock:sharpened waiting:cancelled" {
		t.Errorf("archiviert %v: %s", archived, got)
	}
}

// Alles, was die Buchung ablehnen würde, fällt vor dem Abschluss auf.
func TestToolingReviewCompletionPrechecks(t *testing.T) {
	e := newTLEnv(t)
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	uid := e.newFrameUser("trcomp", "tasks.view", "tasks.edit", "tooling.view", "tooling.sharpen@"+e.dA)
	own, foreign := e.ownShelf(), e.shelf("TF ", e.dB)
	t1 := e.tool("Band eins ", e.dA, "")
	order := e.orderOK(uid, "auftrag", "c1", url.Values{"assignees": {uid}}, t1)
	task := e.taskOf(order)
	_, info := e.complete("GET", uid, task, nil)
	raw, _ := json.Marshal(info)
	if !bytes.Contains(raw, []byte(own)) || bytes.Contains(raw, []byte(foreign)) {
		t.Errorf("Auswahl der Lagerorte: eigener %v, fremder %v", bytes.Contains(raw, []byte(own)), bytes.Contains(raw, []byte(foreign)))
	}
	if body := e.get(uid, toolingOrdersURL+"/"+order); !strings.Contains(body, own) || strings.Contains(body, foreign) {
		t.Error("Auftragsseite bietet einen Lagerort ohne Schärfrecht an")
	}
	item := func(res string, more ...string) map[string]any {
		m := map[string]any{"id": t1, "last": e.last(t1), "result": res}
		for i := 0; i < len(more); i += 2 {
			m[more[i]] = more[i+1]
		}
		return m
	}
	for what, body := range map[string]map[string]any{
		"Lagerort ohne Schärfrecht": finishBody(foreign, time.Hour, item("sharpened")),
		"Maß 0":                     finishBody(own, time.Hour, item("sharpened", "size", "0")),
		"ohne Grund":                finishBody(own, time.Hour, item("retired")),
		"unbekannter Grund":         finishBody(own, time.Hour, item("retired", "reason", "00000000-0000-0000-0000-000000000001")),
		"ohne Bemerkung":            finishBody(own, time.Hour, item("blunt")),
	} {
		code, m := e.complete("POST", uid, task, body)
		if s := e.str(`SELECT status::text FROM tasks WHERE id = $1::uuid`, task); code == 200 || s == "resolved" {
			t.Fatalf("%s: Aufgabe %s, %d %v", what, s, code, m)
		}
		if n := e.str(`SELECT COUNT(*)::text FROM time_entries WHERE ref_id = $1::uuid`, task); n != "0" || e.status(t1) != "sharpening_int" {
			t.Fatalf("%s: abgelehnt, trotzdem gebucht (%s Zeiten, %s)", what, n, e.status(t1))
		}
	}
	if code, m := e.complete("POST", uid, task, finishBody(own, time.Hour, item("sharpened", "size", "80"))); code != 200 || m["warning"] != nil || e.status(t1) != "stock" {
		t.Fatalf("Abschluss: %d %v %s", code, m, e.status(t1))
	}
}

// 500 Werkzeuge mit langen Bemerkungen sprengen 64 KB; andere Vorgänge behalten die alte Grenze.
func TestToolingReviewCompletionLargeBody(t *testing.T) {
	e := newTLEnv(t)
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	uid := e.sharpener("trbig", "tasks.view", "tasks.edit")
	var ids []string
	for i := range 40 {
		ids = append(ids, e.tool(fmt.Sprintf("Band %02d ", i), e.dA, ""))
	}
	order := e.orderOK(uid, "auftrag", "g1", url.Values{"assignees": {uid}}, ids...)
	var tools []map[string]any
	for _, id := range ids {
		tools = append(tools, map[string]any{"id": id, "last": e.last(id), "result": "blunt", "note": strings.Repeat("ä", 2000)})
	}
	if code, m := e.complete("POST", uid, e.taskOf(order), finishBody("", time.Hour, tools...)); code != 200 || m["warning"] != nil {
		t.Fatalf("Abschluss mit langen Bemerkungen: %d %v", code, m)
	}
	other := e.id(`INSERT INTO tasks (title, created_by, assigned_to) VALUES ('ohne Auftrag', $1::uuid, $1::uuid) RETURNING id::text`, uid)
	e.t.Cleanup(func() { e.exec(`DELETE FROM tasks WHERE id = $1::uuid`, other) })
	big := finishBody("", 2*time.Hour)
	big["comment"] = strings.Repeat("a", 70<<10)
	if code, _ := e.complete("POST", uid, other, big); code != http.StatusBadRequest {
		t.Errorf("andere Aufgabe mit 70 KB: %d", code)
	}
}

// Werkzeuge mehrerer Abteilungen: Der Titel der Aufgabe nennt weder Art noch Menge; wer nicht alles sieht, darf zuständig sein, aber mit Hinweis.
func TestToolingReviewNeutralTitle(t *testing.T) {
	e := newTLEnv(t)
	all, onlyA := e.newFrameUser("trtall", "tooling.view", "tooling.sharpen"), e.sharpener("trta")
	title := func(o string) string {
		return e.str(`SELECT t.title || '|' || COALESCE(t.assigned_to::text, '-') FROM tasks t WHERE t.id = $1::uuid`, e.taskOf(o))
	}
	w := e.order(all, "auftrag", "n1", url.Values{"assignees": {onlyA}}, e.tool("Eigenes ", e.dA, ""), e.tool("Fremdes ", e.dB, ""))
	wantCode(t, "gemischt", w, 303)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if got := title(strings.TrimPrefix(loc.Path, toolingOrdersURL+"/")); strings.Contains(got, "Sägeband") || strings.Contains(got, "×") || !strings.HasSuffix(got, "|"+onlyA) {
		t.Errorf("Titel: %s", got)
	}
	if msg := loc.Query().Get("msg"); !strings.Contains(msg, "nicht alle Werkzeuge") {
		t.Errorf("Hinweis fehlt: %q", msg)
	}
	w = e.order(all, "auftrag", "n2", url.Values{"assignees": {onlyA}}, e.tool("Drittes ", e.dA, ""))
	wantCode(t, "eine Abteilung", w, 303)
	loc, _ = url.Parse(w.Header().Get("Location"))
	if got := title(strings.TrimPrefix(loc.Path, toolingOrdersURL+"/")); !strings.Contains(got, "1 × Sägeband") {
		t.Errorf("Titel einer Abteilung: %s", got)
	}
	if msg := loc.Query().Get("msg"); strings.Contains(msg, "nicht alle Werkzeuge") {
		t.Errorf("Hinweis ohne Anlass: %q", msg)
	}
}

// Die Frist der Aufgabe zeigt das Widget nur, wer die Aufgabe sehen darf.
func TestToolingReviewWidgetDue(t *testing.T) {
	e := newTLEnv(t)
	uid, view := e.sharpener("trw", "tasks.view"), e.newFrameUser("trwview", "tooling.view@"+e.dA)
	o := e.orderOK(uid, "auftrag", "w1", url.Values{"assignees": {uid}, "due_date": {"2027-03-01"}}, e.tool("Band ", e.dA, ""))
	for who, want := range map[string]bool{uid: true, view: false} {
		v, err := loadListToolingOrders(e.h, e.req("GET", "/", who, nil).Context(), who, WidgetInstance{}, nil)
		e.must(err)
		s := fmt.Sprint(v)
		if !strings.Contains(s, o) || strings.Contains(s, "01.03.2027") != want {
			t.Errorf("Frist sichtbar soll %v: %s", want, s)
		}
	}
}

// Die Automatik wird abgeschaltet, während der Lauf wartet: kein Auftrag mehr.
func TestToolingReviewAutomaticSwitchedOff(t *testing.T) {
	e := newTLEnv(t)
	a := e.tool("Band ", e.dA, "")
	e.wait(a)
	e.exec(`UPDATE tooling_kinds SET auto_order_from = 1 WHERE id = $1::uuid`, e.kind)
	e.whileHeld(func() { _ = e.h.runToolingOrders(e.ctx, time.Now()) }, `UPDATE tooling_kinds SET auto_order_from = NULL WHERE id = '`+e.kind+`'`)
	if s := e.status(a); s != "waiting" {
		t.Errorf("nach dem Abschalten noch ein Auftrag: %s", s)
	}
}

// Restminuten: Die Anteile ergeben zusammen immer die Zeit der Aufgabe, auch mit nicht sichtbaren Werkzeugen.
func TestToolingReviewShares(t *testing.T) {
	e := newTLEnv(t)
	all, onlyA := e.newFrameUser("trsall", "tooling.view", "tooling.sharpen"), e.sharpener("trsa")
	ids := []string{e.tool("Eins ", e.dA, ""), e.tool("Zwei ", e.dB, ""), e.tool("Drei ", e.dA, "")}
	task := e.taskOf(e.orderOK(all, "auftrag", "s1", nil, ids...))
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min) VALUES ($1::uuid, 'task', $2::uuid, 'x', now() - interval '2 hours', now() - interval '1 hour', 11)`, all, task)
	e.t.Cleanup(func() { e.exec(`DELETE FROM time_entries WHERE ref_id = $1::uuid`, task) })
	share := func(uid, id string) int {
		list, err := e.h.toolingBookings(e.req("GET", "/", uid, nil), toolingPlaces{}, id)
		e.must(err)
		return list[0].Share
	}
	var got []int
	for _, id := range ids {
		got = append(got, share(all, id))
	}
	if share(onlyA, ids[0]) != got[0] || share(onlyA, ids[2]) != got[2] {
		t.Error("der Anteil hängt von der Sicht ab")
	}
	slices.Sort(got)
	if !slices.Equal(got, []int{3, 4, 4}) {
		t.Errorf("Anteile %v, zusammen nicht 11", got)
	}
}

// Ein zurückgenommenes Werkzeug gehört nicht mehr zur Sendung und verhindert ihr Ändern nicht. Eingaben bleiben nach einem Fehler stehen.
func TestToolingReviewShipmentEdit(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("tredit", "tooling.view", "tooling.sharpen@"+e.dA)
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	o := e.orderOK(uid, "versand", "e1", url.Values{"service_id": {e.service("Schärferei ")}, "note": {"alte Bemerkung"}}, t1, t2)
	wantCode(t, "zurücknehmen", e.do("POST", "/werkzeuge/"+t2+"/zurueck", uid, url.Values{"event": {e.last(t2)}, "note": {"falsch"}}), 303)
	if r := e.str(`SELECT result FROM tooling_order_items WHERE item_id = $1::uuid`, t2); r != "undone" {
		t.Fatalf("nicht zurückgenommen: %s", r)
	}
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, t2, e.dB)
	page := toolingOrdersURL + "/" + o
	stand := e.str(`SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYYMMDDHH24MISSUS') FROM tooling_orders WHERE id = $1::uuid`, o)
	edit := func(f url.Values) *httptest.ResponseRecorder {
		r := e.req("POST", page+"/edit", uid, f)
		r.Header.Set(duedate.HeaderAnswer, "keep")
		w := httptest.NewRecorder()
		e.rt.ServeHTTP(w, r)
		return w
	}
	w := edit(url.Values{"stand": {stand}, "expected_on": {"2020-01-02"}, "tracking_no": {"NEU-77"}, "note": {"neue Bemerkung"}})
	wantCode(t, "Rückkehr vor dem Versand", w, 422)
	body := w.Body.String()
	wantBody(t, "Eingaben bleiben", body, []string{`value="NEU-77"`, `value="2020-01-02"`, `value="neue Bemerkung"`}, nil)
	if strings.Count(body, `value="neue Bemerkung"`) != 1 {
		t.Error("die Bemerkung der Sendung steht auch im Formular „Rückkehr buchen“")
	}
	w = e.result(uid, o, "e2", url.Values{"erg_" + t1: {"blunt"}, "note": {""}, "size_" + t1: {"77,5"}}, t1)
	wantCode(t, "ohne Bemerkung", w, 422)
	wantBody(t, "Ergebnis bleibt", w.Body.String(), []string{`value="77,5"`, `value="alte Bemerkung"`}, nil)
	wantCode(t, "ändern", edit(url.Values{"stand": {stand}, "tracking_no": {"NEU-77"}, "note": {"neue Bemerkung"}}), 303)
	if got := e.str(`SELECT tracking_no || '|' || note FROM tooling_orders WHERE id = $1::uuid`, o); got != "NEU-77|neue Bemerkung" {
		t.Errorf("gespeichert: %s", got)
	}
}

// „Kosten gesamt“ steht nur da, wenn es wirklich alle sind.
func TestToolingReviewCostLabel(t *testing.T) {
	e := newTLEnv(t)
	all, onlyA := e.newFrameUser("trkall", "tooling.view", "tooling.sharpen"), e.sharpener("trka")
	part := e.newFrameUser("trkp", "tooling.view", "tooling.sharpen@"+e.dA)
	page := toolingOrdersURL + "/" + e.orderOK(all, "auftrag", "k1", nil, e.tool("Eigenes ", e.dA, ""), e.tool("Fremdes ", e.dB, ""))
	wantBody(t, "alle", e.get(all, page), []string{"<dt>Kosten gesamt</dt>"}, []string{"Kosten (sichtbare Werkzeuge)"})
	for _, uid := range []string{onlyA, part} { // eines unsichtbar bzw. sichtbar ohne Kosten
		wantBody(t, "Teilsumme", e.get(uid, page), []string{"Kosten (sichtbare Werkzeuge)"}, []string{"<dt>Kosten gesamt</dt>"})
	}
}

// Kennzeichen „Schärfdienst“: Fehlt das Feld im gesendeten Formular ganz, bleibt es stehen.
func TestToolingReviewSharpeningServiceKept(t *testing.T) {
	e := newTLEnv(t)
	uid, svc := e.newFrameUser("trpart", "directory.edit", "directory.view"), e.service("Schärferei ")
	save := func(f url.Values) string {
		f.Set("name", "Schärferei neu "+e.sfx)
		f.Set("kind", "supplier")
		w := e.serve("/directory/{id}/update", e.h.PartnerUpdateWeb, e.req("POST", "/directory/"+svc+"/update", uid, f))
		if loc := w.Header().Get("Location"); w.Code != 303 || strings.Contains(loc, "err=") {
			t.Fatalf("speichern: %d %s", w.Code, loc)
		}
		return e.str(`SELECT is_sharpening_service::text FROM business_partners WHERE id = $1::uuid`, svc)
	}
	if save(url.Values{}) != "true" {
		t.Error("altes Formular löscht das Kennzeichen")
	}
	if save(url.Values{"is_sharpening_service": {"0"}}) != "false" {
		t.Error("abgewählt, trotzdem noch gesetzt")
	}
	if save(url.Values{"is_sharpening_service": {"0", "1"}}) != "true" {
		t.Error("angekreuzt, trotzdem nicht gesetzt")
	}
}
