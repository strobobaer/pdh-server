//go:build integration

// Werkzeugarchiv Paket 3: Schärfaufträge und Sendungen über die Oberfläche – Sicht und Rechte je Abteilung, Kosten, doppelt und
// gleichzeitig abgesendet, veralteter Stand, gelöschte Aufgabe, Automatik, überfällige Rückkehr, Abschluss-Assistent, Lieferschein.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ToolingOrder ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/duedate"
	"pdh/internal/core/tooling"
	"pdh/internal/modules/tasks"
)

func (e *tlEnv) service(name string) string {
	id := e.id(`INSERT INTO business_partners (name, kind, is_sharpening_service, street, postal_code, city) VALUES ($1 || $2::text, 'supplier', true, 'Musterweg 1', '12345', 'Musterstadt') RETURNING id::text`, name, e.sfx)
	e.t.Cleanup(func() {
		e.clean()
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM business_partners WHERE id = $1::uuid`, id)
	})
	return id
}

func (e *tlEnv) wait(ids ...string) {
	e.exec(`UPDATE tooling_items SET status = 'waiting' WHERE id = ANY($1::uuid[])`, ids)
}

// order schickt das Formular „Schärfen“ ab, wie es eine gerade geöffnete Seite täte.
func (e *tlEnv) order(uid, action, once string, more url.Values, ids ...string) *httptest.ResponseRecorder {
	f := url.Values{"aktion": {action}, "ids": ids, "once": {once + e.sfx}}
	for _, id := range ids {
		f.Set("letzter_"+id, e.last(id))
	}
	for k, v := range more {
		f[k] = v
	}
	r := e.req("POST", "/werkzeuge/schaerfen", uid, f)
	r.Header.Set(duedate.HeaderAnswer, "keep")
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, r)
	return w
}

// orderOK: angelegter Auftrag, Kennung aus der Weiterleitung.
func (e *tlEnv) orderOK(uid, action, once string, more url.Values, ids ...string) string {
	e.t.Helper()
	w := e.order(uid, action, once, more, ids...)
	wantCode(e.t, action, w, 303)
	path, _, _ := strings.Cut(w.Header().Get("Location"), "?")
	id := strings.TrimPrefix(path, toolingOrdersURL+"/")
	if !bareUUIDRe.MatchString(id) {
		e.t.Fatalf("%s: Weiterleitung %s", action, w.Header().Get("Location"))
	}
	return id
}

func (e *tlEnv) result(uid, order, once string, f url.Values, ids ...string) *httptest.ResponseRecorder {
	f = cloneValues(f)
	f.Set("once", once+e.sfx)
	if !f.Has("storage_node_id") {
		f.Set("storage_node_id", e.ownShelf())
	}
	for _, id := range ids {
		if !f.Has("letzter_" + id) {
			f.Set("letzter_"+id, e.last(id))
		}
	}
	if f.Get("gesamt") != "" && !f.Has("kostenstand") {
		stamp, err := tooling.CostStamp(e.ctx, e.pool, order)
		e.must(err)
		f.Set("kostenstand", stamp)
	}
	return e.do("POST", toolingOrdersURL+"/"+order+"/ergebnis", uid, f)
}

// ownShelf: ein Lagerort der Abteilung A; die Prüfwerkzeuge haben keinen Stammplatz.
func (e *tlEnv) ownShelf() string {
	e.shelfOnce.Do(func() { e.shelfID = e.shelf("TO ", e.dA) })
	return e.shelfID
}

func cloneValues(f url.Values) url.Values {
	out := url.Values{}
	for k, v := range f {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func (e *tlEnv) retireReason() string {
	id := e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('retire', 'Riss ' || $1) RETURNING id::text`, e.sfx)
	e.t.Cleanup(func() {
		e.clean()
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_reasons WHERE id = $1::uuid`, id)
	})
	return id
}

func (e *tlEnv) sharpener(name string, more ...string) string {
	return e.newFrameUser(name, append([]string{"tooling.view@" + e.dA, "tooling.sharpen@" + e.dA}, more...)...)
}

// Intern: ein Auftrag, eine Aufgabe; Doppelklick legt nichts zweites an, ein alter Stand wird abgelehnt.
func TestToolingOrderInternal(t *testing.T) {
	e := newTLEnv(t)
	t1, t2, t3 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, ""), e.tool("Band drei ", e.dA, "")
	e.wait(t1, t2)
	uid := e.sharpener("toint")
	reason := e.retireReason()
	stale := url.Values{"letzter_" + t1: {""}}

	w := e.order(uid, "auftrag", "i1", url.Values{"assignees": {uid}, "due_date": {"2027-03-01"}}, t1, t2, t3)
	wantCode(t, "Auftrag", w, 303)
	wantCode(t, "doppelt", e.order(uid, "auftrag", "i1", url.Values{"assignees": {uid}, "due_date": {"2027-03-01"}}, t1, t2, t3), 303)
	if n := e.str(`SELECT COUNT(DISTINCT o.id) || '/' || COUNT(*) FROM tooling_orders o JOIN tooling_order_items x ON x.order_id = o.id JOIN tooling_items i ON i.id = x.item_id WHERE i.kind_id = $1::uuid`, e.kind); n != "1/3" {
		t.Fatalf("Aufträge/Posten %s", n)
	}
	order := e.str(`SELECT DISTINCT order_id::text FROM tooling_order_items WHERE item_id = $1::uuid`, t1)
	task := e.str(`SELECT task_id::text FROM tooling_orders WHERE id = $1::uuid`, order)
	if got := e.str(`SELECT t.title || '|' || t.description || '|' || t.due_date::date || '|' || t.assigned_to::text FROM tasks t WHERE t.id = $1::uuid`, task); strings.Contains(got, "Band eins") ||
		!strings.Contains(got, "3 × Sägeband") || !strings.HasSuffix(got, "|2027-03-01|"+uid) {
		t.Errorf("Aufgabe: %s", got)
	}
	wantCode(t, "neuer Auftrag mit altem Stand", e.order(uid, "auftrag", "i2", stale, t1), 422)
	for _, tab := range []string{"", "intern", "extern", "fehlt", "fertig"} {
		body := e.get(uid, "/werkzeuge/schaerfen?tab="+tab)
		if has := strings.Contains(body, toolingOrdersURL+"/"+order); has != (tab == "intern") {
			t.Errorf("Reiter %q: Auftrag da = %v", tab, has)
		}
	}
	wantBody(t, "Auftrag", e.get(uid, toolingOrdersURL+"/"+order), []string{"Band eins ", "Band drei ", "Ergebnis buchen"}, nil)
	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+t1), []string{toolingOrdersURL + "/" + order}, nil)

	// Gesamtbetrag verteilt sich; ohne Ausmusterrecht wird daraus ein Vorschlag
	res := url.Values{"erg_" + t1: {"sharpened"}, "size_" + t1: {"118,5"}, "erg_" + t2: {"retired"}, "grund_" + t2: {reason}, "gesamt": {"10,01"}}
	old := cloneValues(res)
	old.Set("letzter_"+t1, "")
	wantCode(t, "Ergebnis mit altem Stand", e.result(uid, order, "r0", old, t1, t2), 422)
	both := cloneValues(res)
	both.Set("cost_"+t1, "3")
	wantCode(t, "Kosten doppelt angegeben", e.result(uid, order, "r0", both, t1, t2), 422)
	if e.status(t1) != "sharpening_int" || e.status(t2) != "sharpening_int" {
		t.Fatal("abgelehnt, trotzdem gebucht")
	}
	keep := url.Values{"letzter_" + t1: {e.last(t1)}, "letzter_" + t2: {e.last(t2)}}
	for k, v := range keep {
		res[k] = v
	}
	wantCode(t, "Ergebnis", e.result(uid, order, "r1", res, t1, t2), 303)
	wantCode(t, "Ergebnis doppelt", e.result(uid, order, "r1", res, t1, t2), 303)
	if got := e.status(t1) + e.status(t2) + e.status(t3); got != "stockproposedsharpening_int" {
		t.Errorf("Zustände %s", got)
	}
	if got := e.str(`SELECT string_agg(cost::text, '+' ORDER BY cost) FROM tooling_events WHERE item_id = ANY($1::uuid[]) AND cost IS NOT NULL`, []string{t1, t2}); got != "5.00+5.01" {
		t.Errorf("Kosten %s", got)
	}
	if got := e.str(`SELECT sharpen_count::text FROM tooling_items WHERE id = $1::uuid`, t1); got != "1" {
		t.Errorf("Schärfungen %s", got)
	}

	// Aufgabe geschlossen, t3 offen: „Ergebnis fehlt“
	e.exec(`UPDATE tasks SET status = 'resolved' WHERE id = $1::uuid`, task)
	wantBody(t, "Ergebnis fehlt", e.get(uid, "/werkzeuge/schaerfen?tab=fehlt"), []string{toolingOrdersURL + "/" + order}, nil)
	wantCode(t, "Nachtrag ohne Bemerkung", e.result(uid, order, "r2", url.Values{"erg_" + t3: {"blunt"}}, t3), 422)
	wantCode(t, "Nachtrag", e.result(uid, order, "r2", url.Values{"erg_" + t3: {"blunt"}, "note_" + t3: {"Zahn fehlt"}}, t3), 303)
	if e.status(t3) != "waiting" {
		t.Errorf("ungeschärft zurück: %s", e.status(t3))
	}
	wantBody(t, "erledigt", e.get(uid, "/werkzeuge/schaerfen?tab=fertig"), []string{toolingOrdersURL + "/" + order}, nil)
}

// Ein Auftrag mit Werkzeugen zweier Abteilungen: Fremde stehen nur als Anzahl da, auf jeder Seite.
func TestToolingOrderSight(t *testing.T) {
	e := newTLEnv(t)
	tA, tB := e.tool("Eigenes ", e.dA, ""), e.tool("Fremdes ", e.dB, "")
	svc := e.service("Schärferei ")
	all := e.newFrameUser("tosall", "tooling.view", "tooling.sharpen", "forms.print")
	onlyA := e.sharpener("tosa", "forms.print")
	view := e.newFrameUser("tosview", "tooling.view@"+e.dA)
	onlyB := e.newFrameUser("tosb", "tooling.view@"+e.dB)
	none := e.newFrameUser("tosnone")
	mixed := e.orderOK(all, "versand", "s1", url.Values{"service_id": {svc}, "expected_on": {"2027-02-01"}, "note": {"nur schärfen"}, "tracking_no": {"TRK" + e.sfx}}, tA, tB)
	page := toolingOrdersURL + "/" + mixed

	body := e.get(onlyA, page)
	wantBody(t, "Auftrag", body, []string{"Eigenes ", "weitere Werkzeuge gehören zu einer anderen Abteilung"}, []string{"Fremdes ", tB})
	wantBody(t, "Liste", e.get(onlyA, "/werkzeuge/schaerfen?tab=extern"), []string{page}, []string{"Fremdes "})
	wantBody(t, "nur Ansehen", e.get(view, page), []string{"Eigenes "}, []string{"Fremdes ", "Werkzeuge ohne Auswahl bleiben offen", `name="erg_`})
	wantCode(t, "Auftrag ohne Recht", e.do("GET", page, none, nil), 403)
	wantCode(t, "unbekannt", e.do("GET", toolingOrdersURL+"/00000000-0000-0000-0000-000000000001", all, nil), 404)
	own := e.orderOK(all, "versand", "s2", url.Values{"service_id": {svc}}, e.tool("Drittes ", e.dA, ""))
	wantCode(t, "fremder Auftrag", e.do("GET", toolingOrdersURL+"/"+own, onlyB, nil), 404)

	// Lieferschein nur vollständig
	wantCode(t, "Lieferschein mit fremdem Werkzeug", e.do("GET", page+"/lieferschein", onlyA, nil), 403)
	wantCode(t, "Lieferschein ohne Druckrecht", e.do("GET", toolingOrdersURL+"/"+own+"/lieferschein", view, nil), 403)
	w := e.do("GET", page+"/lieferschein", all, nil)
	wantCode(t, "Lieferschein", w, 200)
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("%PDF")) {
		t.Error("kein PDF")
	}
	intern := e.orderOK(all, "auftrag", "s3", nil, e.tool("Viertes ", e.dA, ""))
	// Verweis auf der Aufgabenseite: nur wer den Auftrag sehen darf
	task := e.str(`SELECT task_id::text FROM tooling_orders WHERE id = $1::uuid`, intern)
	for uid, want := range map[string]bool{all: true, view: true, onlyB: false, none: false} {
		if got := e.h.toolingTaskOrder(e.req("GET", "/tasks/"+task, uid, nil), task); (got != nil && got.ID == intern) != want {
			t.Errorf("Verweis auf der Aufgabe (%s): %v, erwartet %v", uid, got, want)
		}
	}
	wantCode(t, "Lieferschein intern", e.do("GET", toolingOrdersURL+"/"+intern+"/lieferschein", all, nil), 404)

	// Angaben der ganzen Sendung ändern darf nur, wer an allen Werkzeugen schärfen darf; Ergebnis des fremden ebenso
	stand := e.str(`SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYYMMDDHH24MISSUS') FROM tooling_orders WHERE id = $1::uuid`, mixed)
	wantCode(t, "ändern", e.do("POST", page+"/edit", onlyA, url.Values{"stand": {stand}, "note": {"x"}}), 403)
	wantCode(t, "fremdes Ergebnis", e.result(onlyA, mixed, "s4", url.Values{"erg_" + tB: {"sharpened"}}, tB), 422)
	wantCode(t, "eigenes Ergebnis", e.result(onlyA, mixed, "s5", url.Values{"erg_" + tA: {"sharpened"}}, tA), 303)
	if e.status(tA) != "stock" || e.status(tB) != "sharpening_ext" {
		t.Errorf("Zustände %s %s", e.status(tA), e.status(tB))
	}

	number := e.str(`SELECT number FROM tooling_orders WHERE id = $1::uuid`, own)
	find := func(uid, q string) string {
		s := ""
		for _, it := range e.h.paletteTooling(e.req("GET", "/", uid, nil), q, "de") {
			s += it.Label + it.Href + it.Hint
		}
		return s
	}
	if !strings.Contains(find(all, number), own) || !strings.Contains(find(onlyA, "TRK"+e.sfx), mixed) || strings.Contains(find(onlyB, number), own) {
		t.Error("Strg+K folgt nicht der Sicht")
	}
	wd := func(uid string) string {
		v, err := loadListToolingOrders(e.h, e.req("GET", "/", uid, nil).Context(), uid, WidgetInstance{}, nil)
		e.must(err)
		return fmt.Sprint(v)
	}
	if s := wd(onlyA); !strings.Contains(s, own) || strings.Contains(s, "Fremdes") {
		t.Errorf("Widget: %s", s)
	}
	if s := wd(onlyB); strings.Contains(s, own) || !strings.Contains(s, mixed) {
		t.Errorf("Widget B: %s", s)
	}
}

// Kosten sieht nur, wer am Werkzeug schärfen oder bearbeiten darf.
func TestToolingOrderCosts(t *testing.T) {
	e := newTLEnv(t)
	tA := e.tool("Band ", e.dA, "")
	svc := e.service("Schärferei ")
	uid, view := e.sharpener("tocost", "forms.print"), e.newFrameUser("tocview", "tooling.view@"+e.dA)
	o := e.orderOK(uid, "versand", "k1", url.Values{"service_id": {svc}}, tA)
	wantCode(t, "Rückkehr", e.result(uid, o, "k2", url.Values{"erg_" + tA: {"sharpened"}, "cost_" + tA: {"4711,12"}}, tA), 303)
	for _, path := range []string{toolingOrdersURL + "/" + o, "/werkzeuge/" + tA + "?tab=sharpen", "/werkzeuge/" + tA + "?tab=history", "/werkzeuge/" + tA, "/werkzeuge/schaerfen?tab=fertig"} {
		wantBody(t, path, e.get(view, path), nil, []string{"4711,12", "4711.12"})
	}
	for _, path := range []string{toolingOrdersURL + "/" + o, "/werkzeuge/" + tA + "?tab=sharpen"} {
		wantBody(t, path, e.get(uid, path), []string{"4711,12"}, nil)
	}
}

// Zwei Personen schicken dasselbe Werkzeug gleichzeitig zum Schärfen, zwei buchen dieselbe Rückkehr: je genau eine kommt durch.
func TestToolingOrderConcurrent(t *testing.T) {
	e := newTLEnv(t)
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	svc := e.service("Schärferei ")
	a, b := e.sharpener("toca"), e.sharpener("tocb")
	race := func(what string, fn func(uid string, i int) *httptest.ResponseRecorder) {
		t.Helper()
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for i, uid := range []string{a, b} {
			wg.Go(func() { codes[i] = fn(uid, i).Code })
		}
		wg.Wait()
		if !(codes[0] == 303 && codes[1] == 422) && !(codes[0] == 422 && codes[1] == 303) {
			t.Fatalf("%s: %v", what, codes)
		}
	}
	last := url.Values{"letzter_" + t1: {e.last(t1)}, "letzter_" + t2: {e.last(t2)}, "service_id": {svc}}
	race("anlegen", func(uid string, i int) *httptest.ResponseRecorder {
		return e.order(uid, []string{"auftrag", "versand"}[i], fmt.Sprint("p", i), last, []string{t1, t2}[i:]...)
	})
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_order_items WHERE item_id = $1::uuid`, t2); n > "1" {
		t.Errorf("%s Posten", n)
	}
	e.clean()
	t1 = e.tool("Band drei ", e.dA, "")
	o := e.orderOK(a, "versand", "p3", url.Values{"service_id": {svc}}, t1)
	step := e.last(t1)
	race("Rückkehr", func(uid string, i int) *httptest.ResponseRecorder {
		return e.result(uid, o, fmt.Sprint("p4", i), url.Values{"erg_" + t1: {"sharpened"}, "letzter_" + t1: {step}}, t1)
	})
	if n := e.str(`SELECT sharpen_count::text FROM tooling_items WHERE id = $1::uuid`, t1); n != "1" {
		t.Errorf("%s Schärfungen", n)
	}
}

// Rechte ändern sich, während die Buchung wartet: Unter der Sperre wird neu geprüft.
func TestToolingOrderRechecks(t *testing.T) {
	e := newTLEnv(t)
	t1 := e.tool("Band ", e.dA, "")
	uid := e.sharpener("torc")
	var w *httptest.ResponseRecorder
	last := url.Values{"letzter_" + t1: {""}}
	e.whileHeld(func() { w = e.order(uid, "auftrag", "x1", last, t1) }, `SELECT 1 FROM tooling_items WHERE id = '`+t1+`' FOR UPDATE`,
		`UPDATE tooling_items SET department_id = '`+e.dB+`' WHERE id = '`+t1+`'`)
	if w.Code == 303 || e.status(t1) != "stock" {
		t.Errorf("trotz fremder Abteilung gebucht: %d %s", w.Code, e.status(t1))
	}
}

// Die Aufgabe wird gelöscht: Werkzeuge warten wieder, auch wenn die Aufgabe wegen einer Buchung nur ins Archiv geht.
func TestToolingOrderTaskDeleted(t *testing.T) {
	e := newTLEnv(t)
	uid := e.sharpener("todel")
	repo := tasks.NewRepository(e.pool)
	for i, archive := range []bool{false, true} {
		t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
		o := e.orderOK(uid, "auftrag", fmt.Sprint("d", i), nil, t1, t2)
		task := e.str(`SELECT task_id::text FROM tooling_orders WHERE id = $1::uuid`, o)
		wantCode(t, "Ergebnis", e.result(uid, o, fmt.Sprint("de", i), url.Values{"erg_" + t1: {"sharpened"}}, t1), 303)
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		if archive {
			part := e.id(`INSERT INTO spare_parts (name, part_number, created_by) VALUES ('TL ' || $1, 'TL-' || $1, $2::uuid) RETURNING id::text`, e.sfx, uid)
			_, err = tx.Exec(e.ctx, `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, task_id, created_by) VALUES ($1::uuid, 'out', 1, 1, 0, $4::uuid, $2::uuid, $3::uuid)`, part, task, uid, e.ownShelf())
			e.must(err)
		}
		archived, _, err := repo.DeleteIn(e.ctx, tx, task)
		e.must(err)
		if archived != archive {
			t.Fatalf("archiviert %v, erwartet %v", archived, archive)
		}
		var got string
		e.must(tx.QueryRow(e.ctx, `SELECT string_agg(i.status || ':' || x.result, ' ' ORDER BY i.name) FROM tooling_order_items x JOIN tooling_items i ON i.id = x.item_id WHERE x.order_id = $1::uuid`, o).Scan(&got))
		if got != "stock:sharpened waiting:cancelled" {
			t.Errorf("nach dem Löschen: %s", got)
		}
		if archive {
			_ = tx.Rollback(e.ctx) // Lagerbewegungen sind unveränderlich
			e.exec(`DELETE FROM spare_parts WHERE part_number = 'TL-' || $1`, e.sfx)
			continue
		}
		e.must(tx.Commit(e.ctx))
		wantBody(t, "Auftrag ohne Aufgabe", e.get(uid, toolingOrdersURL+"/"+o), []string{"Band eins "}, []string{"/tasks/" + task})
	}
}

// Automatik: je Art und Abteilung ab n wartenden Werkzeugen genau ein Auftrag; gelöschte und stumpf zurückgekommene lösen nichts aus.
func TestToolingOrderAutomatic(t *testing.T) {
	e := newTLEnv(t)
	resp, blind := e.sharpener("toauto"), e.newFrameUser("toablind", "tooling.view@"+e.dB)
	a1, a2, b1 := e.tool("A eins ", e.dA, ""), e.tool("A zwei ", e.dA, ""), e.tool("B eins ", e.dB, "")
	e.wait(a1, b1)
	run := func() {
		t.Helper()
		e.must(e.h.runToolingOrders(e.ctx, time.Now()))
	}
	orders := func() string {
		return e.str(`SELECT COUNT(DISTINCT x.order_id) || '/' || COUNT(*) FILTER (WHERE x.result = 'open') FROM tooling_order_items x JOIN tooling_items i ON i.id = x.item_id WHERE i.kind_id = $1::uuid`, e.kind)
	}
	e.wait(a2)
	run()
	if n := orders(); n != "0/0" {
		t.Fatalf("Vorgabe ist aus, trotzdem %s", n)
	}
	e.exec(`UPDATE tooling_kinds SET auto_order_from = 2, responsible_to = $2::uuid WHERE id = $1::uuid`, e.kind, resp)
	var wg sync.WaitGroup
	for range 3 { // auch gleichzeitig entsteht nur einer
		wg.Go(func() { _ = e.h.runToolingOrders(e.ctx, time.Now()) })
	}
	wg.Wait()
	run()
	if n := orders(); n != "1/2" || e.status(b1) != "waiting" {
		t.Fatalf("Aufträge %s, B %s", n, e.status(b1))
	}
	if got := e.str(`SELECT o.auto::text || ' ' || COALESCE(t.assigned_to::text, '-') FROM tooling_orders o JOIN tasks t ON t.id = o.task_id JOIN tooling_order_items x ON x.order_id = o.id WHERE x.item_id = $1::uuid`, a1); got != "true "+resp {
		t.Errorf("Auftrag: %s", got)
	}
	// gelöschte Aufgabe: nicht sofort wieder derselbe Auftrag
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, _, err = tasks.NewRepository(e.pool).DeleteIn(e.ctx, tx, e.str(`SELECT o.task_id::text FROM tooling_orders o JOIN tooling_order_items x ON x.order_id = o.id WHERE x.item_id = $1::uuid`, a1))
	e.must(err)
	e.must(tx.Commit(e.ctx))
	run()
	if n := orders(); n != "1/0" {
		t.Errorf("nach dem Löschen %s", n)
	}
	// Zuständige ohne Sicht bekommen die Aufgabe nicht
	e.exec(`UPDATE tooling_kinds SET auto_order_from = 1, responsible_to = $2::uuid WHERE id = $1::uuid`, e.kind, blind)
	e.exec(`UPDATE tooling_items SET status = 'retired' WHERE id = $1::uuid`, b1)
	c := e.tool("A drei ", e.dA, "")
	e.wait(c)
	run()
	if got := e.str(`SELECT COALESCE(t.assigned_to::text, '-') FROM tooling_orders o JOIN tasks t ON t.id = o.task_id JOIN tooling_order_items x ON x.order_id = o.id WHERE x.item_id = $1::uuid`, c); got != "-" {
		t.Errorf("Aufgabe bei Person ohne Sicht: %s", got)
	}
}

// Überfällige Rückkehr: einmal je erwartetem Tag an die versendende Person; ein neuer Tag meldet neu.
func TestToolingOrderOverdue(t *testing.T) {
	e := newTLEnv(t)
	t1 := e.tool("Band ", e.dA, "")
	uid := e.sharpener("toover")
	o := e.orderOK(uid, "versand", "o1", url.Values{"service_id": {e.service("Schärferei ")}, "expected_on": {time.Now().AddDate(0, 0, 3).Format(dayISO)}}, t1)
	count := func() int { return strings.Count(e.messages(uid), "überfällig") }
	run := func(days int) {
		t.Helper()
		e.must(e.h.runToolingOrders(e.ctx, time.Now().AddDate(0, 0, days)))
	}
	expected := e.str(`SELECT (expected_on - CURRENT_DATE)::text FROM tooling_orders WHERE id = $1::uuid`, o)
	var n int
	_, err := fmt.Sscan(expected, &n)
	e.must(err)
	run(n)
	if count() != 0 {
		t.Fatal("am erwarteten Tag schon gemeldet")
	}
	run(n + 1)
	run(n + 1)
	run(n + 2)
	if count() != 1 {
		t.Fatalf("%d Meldungen", count())
	}
	page := toolingOrdersURL + "/" + o
	stand := func() string {
		return e.str(`SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYYMMDDHH24MISSUS') FROM tooling_orders WHERE id = $1::uuid`, o)
	}
	edit := func(stand, day string) *httptest.ResponseRecorder {
		r := e.req("POST", page+"/edit", uid, url.Values{"stand": {stand}, "expected_on": {day}, "tracking_no": {"T1"}, "note": {"neu"}})
		r.Header.Set(duedate.HeaderAnswer, "keep")
		w := httptest.NewRecorder()
		e.rt.ServeHTTP(w, r)
		return w
	}
	first := stand()
	later := time.Now().AddDate(0, 0, n+5).Format(dayISO)
	wantCode(t, "ändern", edit(first, later), 303)
	wantCode(t, "ändern mit altem Stand", edit(first, later), 422)
	run(n + 6)
	if count() != 2 {
		t.Errorf("nach neuem Tag %d Meldungen", count())
	}
	wantCode(t, "Rückkehr", e.result(uid, o, "o2", url.Values{"erg_" + t1: {"sharpened"}}, t1), 303)
	e.exec(`UPDATE tooling_orders SET overdue_for = NULL WHERE id = $1::uuid`, o)
	run(n + 30)
	if count() != 2 {
		t.Error("zurück und trotzdem gemeldet")
	}
}

// Der Assistent „Fertigstellen“ fragt je Werkzeug; ohne das Feld (App) schließt die Aufgabe und der Auftrag steht unter „Ergebnis fehlt“.
func TestToolingOrderCompletion(t *testing.T) {
	e := newTLEnv(t)
	uid := e.sharpener("tocomp", "tasks.view", "tasks.edit")
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	call := func(method, task string, body any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		r := e.req(method, "/complete/task/"+task, uid, nil)
		r2, _ := http.NewRequestWithContext(r.Context(), method, r.URL.String(), bytes.NewReader(b))
		r2.Header.Set("Content-Type", "application/json")
		r2.Header.Set(duedate.HeaderAnswer, "keep")
		fn := e.h.CompletionWeb
		if method == "GET" {
			fn = e.h.CompletionInfoWeb
		}
		w := e.serve("/complete/{type}/{id}", fn, r2)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	start := func(once string, ids ...string) (string, string) {
		o := e.orderOK(uid, "auftrag", once, url.Values{"assignees": {uid}}, ids...)
		return o, e.str(`SELECT task_id::text FROM tooling_orders WHERE id = $1::uuid`, o)
	}
	done := func(task string) string { return e.str(`SELECT status::text FROM tasks WHERE id = $1::uuid`, task) }
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	_, task := start("c1", t1, t2)
	code, info := call("GET", task, nil)
	tl, _ := info["data"].(map[string]any)
	if tl == nil {
		tl = info
	}
	if x, _ := tl["tooling"].(map[string]any); code != 200 || x == nil || len(x["items"].([]any)) != 2 {
		t.Fatalf("Info %d: %v", code, info)
	}
	item := func(id, res string) map[string]any {
		return map[string]any{"id": id, "last": e.last(id), "result": res}
	}
	node := ""
	ago := time.Hour
	base := func(tools any) map[string]any {
		m := map[string]any{"finish": true, "no_parts": true, "comment": "fertig", "start": time.Now().Add(-ago).Format("2006-01-02T15:04"), "minutes": 30}
		if tools != nil {
			m["tooling"], m["tooling_storage"] = tools, node
		}
		return m
	}
	if code, m := call("POST", task, base([]any{item(t1, "sharpened")})); code == 200 || done(task) == "resolved" {
		t.Fatalf("unvollständig angenommen: %d %v", code, m)
	}
	bad := item(t2, "sharpened")
	bad["last"] = "00000000-0000-0000-0000-000000000001"
	if code, m := call("POST", task, base([]any{item(t1, "sharpened"), bad})); code == 200 || done(task) == "resolved" {
		t.Fatalf("alter Stand angenommen: %d %v", code, m)
	}
	// ohne Stammplatz: der fehlende Lagerort fällt vor dem Abschluss auf
	for _, node = range []string{"", "00000000-0000-0000-0000-000000000001"} {
		if code, m := call("POST", task, base([]any{item(t1, "sharpened"), item(t2, "sharpened")})); code == 200 || done(task) == "resolved" {
			t.Fatalf("ohne Lagerort angenommen: %d %v", code, m)
		}
	}
	node = e.ownShelf()
	if code, m := call("POST", task, base([]any{item(t1, "sharpened"), item(t2, "sharpened")})); code != 200 || m["warning"] != nil {
		t.Fatalf("Abschluss: %d %v", code, m)
	}
	if got := e.status(t1) + e.status(t2) + done(task); got != "stockstockresolved" {
		t.Errorf("nach dem Abschluss: %s", got)
	}
	wantBody(t, "Buchungen", e.get(uid, "/werkzeuge/"+t1+"?tab=bookings"), []string{"15min"}, nil)

	t3 := e.tool("Band drei ", e.dA, "")
	o, task := start("c2", t3)
	ago = 2 * time.Hour // nicht über der ersten Buchung
	if code, m := call("POST", task, base(nil)); code != 200 {
		t.Fatalf("App: %d %v", code, m)
	}
	if e.status(t3) != "sharpening_int" {
		t.Error("ohne Angabe gebucht")
	}
	wantBody(t, "Ergebnis fehlt", e.get(uid, "/werkzeuge/schaerfen?tab=fehlt"), []string{o}, nil)
}

// Mit nur einer freien Datenbankverbindung darf keine Anfrage auf sich selbst warten.
func TestToolingOrderOnePoolConnection(t *testing.T) {
	e := newTLEnv(t)
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	svc := e.service("Schärferei ")
	uid, shelf := e.sharpener("toone", "forms.print"), e.ownShelf()
	e.exec(`UPDATE tooling_kinds SET auto_order_from = 1, responsible_to = $2::uuid WHERE id = $1::uuid`, e.kind, uid)
	cfg := e.pool.Config()
	cfg.MaxConns, cfg.MinConns = 1, 0
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	old := e.h.db
	defer func() { e.h.db = old; one.Close() }()
	e.h.db = one
	try := func(what string, fn func(ctx context.Context) int, code int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
		defer cancel()
		if got := fn(ctx); got != code || ctx.Err() != nil {
			t.Fatalf("%s: %d (%v)", what, got, ctx.Err())
		}
	}
	send := func(method, path string, f url.Values) func(context.Context) int {
		return func(ctx context.Context) int {
			r := e.req(method, path, uid, f)
			r.Header.Set(duedate.HeaderAnswer, "keep")
			rctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			w := httptest.NewRecorder()
			e.rt.ServeHTTP(w, r.WithContext(rctx))
			return w.Code
		}
	}
	try("Versand", send("POST", "/werkzeuge/schaerfen", url.Values{"aktion": {"versand"}, "service_id": {svc}, "expected_on": {"2027-02-01"}, "ids": {t1}, "letzter_" + t1: {""}, "once": {"z1" + e.sfx}}), 303)
	o := e.str(`SELECT order_id::text FROM tooling_order_items WHERE item_id = $1::uuid`, t1)
	page, number := toolingOrdersURL+"/"+o, e.str(`SELECT number FROM tooling_orders WHERE id = $1::uuid`, o)
	try("Seite", send("GET", page, nil), 200)
	try("Lieferschein", send("GET", page+"/lieferschein", nil), 200)
	try("Liste", send("GET", "/werkzeuge/schaerfen?tab=extern", nil), 200)
	try("Strg+K", func(ctx context.Context) int {
		r := e.req("GET", "/", uid, nil)
		rctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		return len(e.h.paletteTooling(r.WithContext(rctx), "Band", "de")) + len(e.h.paletteTooling(r.WithContext(rctx), number, "de"))
	}, 3)
	try("Rückkehr", send("POST", page+"/ergebnis", url.Values{"erg_" + t1: {"sharpened"}, "letzter_" + t1: {e.last(t1)}, "cost_" + t1: {"3"}, "storage_node_id": {shelf}, "once": {"z2" + e.sfx}}), 303)
	e.wait(t2)
	try("Automatik", func(ctx context.Context) int {
		e.must(e.h.runToolingOrders(ctx, time.Now()))
		return 0
	}, 0)
	if e.status(t2) != "sharpening_int" {
		t.Errorf("Automatik: %s", e.status(t2))
	}
}
