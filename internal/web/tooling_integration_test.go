//go:build integration

// Werkzeugarchiv: Sicht und Rechte je Abteilung, Wechsel über die Oberfläche (veralteter Stand, gleichzeitig,
// doppelt abgesendet), Reihenerfassung und Einstellungen. Alle Aufrufe laufen über die Wege samt Rechteprüfung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Tooling ./internal/web/
package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/tooling"
)

type tlEnv struct {
	*srEnv
	kind string
	rt   http.Handler

	shelfOnce sync.Once
	shelfID   string
}

func newTLEnv(t *testing.T) *tlEnv {
	e := &tlEnv{srEnv: newSREnv(t)}
	e.kind = e.id(`INSERT INTO tooling_kinds (name) VALUES ('Sägeband ' || $1) RETURNING id::text`, e.sfx)
	rt := chi.NewRouter()
	rt.Use(e.h.PermissionGateMiddleware)
	e.h.toolingRoutes(rt)
	e.rt = rt
	e.inRepoRoot()
	e.peopleHandler()
	t.Cleanup(e.clean)
	return e
}

// clean räumt die Buchungen dieser Art weg; die Anlagen löscht atEnv danach.
func (e *tlEnv) clean() {
	bg := context.Background()
	for _, q := range []string{
		`WITH o AS (DELETE FROM tooling_orders WHERE id IN (SELECT x.order_id FROM tooling_order_items x JOIN tooling_items i ON i.id = x.item_id WHERE i.kind_id = $1::uuid) RETURNING task_id)
			DELETE FROM tasks WHERE id IN (SELECT task_id FROM o)`,
		`DELETE FROM tooling_events WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id = $1::uuid)`,
		`DELETE FROM tooling_uses WHERE place_id IN (SELECT id FROM tooling_places WHERE kind_id = $1::uuid)`,
		`DELETE FROM tooling_items WHERE kind_id = $1::uuid`,
		`DELETE FROM tooling_places WHERE kind_id = $1::uuid`,
	} {
		if _, err := e.pool.Exec(bg, q, e.kind); err != nil {
			e.t.Errorf("aufräumen: %v", err)
		}
	}
}

func (e *tlEnv) newFrameUser(name string, grants ...string) string {
	id := e.srEnv.newFrameUser(name, grants...)
	e.warm()
	return id
}

func (e *tlEnv) site(name, dept string) string {
	id := e.atEnv.infra(name, dept, "")
	e.t.Cleanup(e.clean) // vor dem Löschen der Anlage
	return id
}

func (e *tlEnv) place(infra, name string) string {
	return e.id(`INSERT INTO tooling_places (infrastructure_id, name, kind_id) VALUES ($1::uuid, $2 || $3::text, $4::uuid) RETURNING id::text`, infra, name, e.sfx, e.kind)
}

func (e *tlEnv) tool(name, dept, node string) string {
	return e.id(`INSERT INTO tooling_items (name, kind_id, department_id, storage_node_id) VALUES ($1 || $2::text, $3::uuid, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid) RETURNING id::text`,
		name, e.sfx, e.kind, dept, node)
}

func (e *tlEnv) shelf(name, dept string) string {
	id := e.id(`INSERT INTO storage_nodes (name, type, department_id, created_by) VALUES ($1 || $2::text, 'regal', $3::uuid, $4::uuid) RETURNING id::text`, name, e.sfx, dept, e.srEnv.person("tlshelf"+strings.ToLower(strings.ReplaceAll(name, " ", ""))))
	e.t.Cleanup(func() {
		e.clean()
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM storage_nodes WHERE id = $1::uuid`, id)
	})
	return id
}

func (e *tlEnv) do(method, path, uid string, f url.Values) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, e.req(method, path, uid, f))
	return w
}

func (e *tlEnv) get(uid, path string) string {
	e.t.Helper()
	w := e.do("GET", path, uid, nil)
	if w.Code != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "</html>") && !strings.Contains(path, "/infrastructure/") {
		e.t.Fatalf("GET %s: Seite bricht ab", path)
	}
	return w.Body.String()
}

func (e *tlEnv) str(q string, args ...any) string {
	e.t.Helper()
	var s string
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&s))
	return s
}

func (e *tlEnv) status(id string) string {
	return e.str(`SELECT status FROM tooling_items WHERE id = $1::uuid`, id)
}

func (e *tlEnv) openUse(place string) string {
	return e.str(`SELECT COALESCE((SELECT id::text FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL AND parent_use_id IS NULL), '')`, place)
}

func (e *tlEnv) change(uid, place, use, in, once string, more url.Values) *httptest.ResponseRecorder {
	f := url.Values{"stelle": {place}, "einsatz": {use}, "rein": {in}, "ziel": {"waiting"}, "warum": {"plan"}, "once": {once}}
	if use != "" {
		f.Set("stand", e.stamp(use))
	}
	for k, v := range more {
		f[k] = v
	}
	return e.do("POST", "/werkzeuge/wechsel", uid, f)
}

// stamp: Stand des Einsatzes, wie ihn ein gerade geöffnetes Formular mitschickt.
func (e *tlEnv) stamp(use string) string {
	e.t.Helper()
	s, err := tooling.UseStamp(e.ctx, e.pool, use)
	e.must(err)
	return s
}

// last: letzter Schritt des Werkzeugs, wie ihn ein gerade geöffnetes Formular mitschickt.
func (e *tlEnv) last(item string) string {
	return e.str(`SELECT COALESCE((SELECT id::text FROM tooling_events WHERE item_id = $1::uuid AND undone_at IS NULL AND action NOT IN ('create', 'cost') ORDER BY seq DESC LIMIT 1), '')`, item)
}

// step bucht einen Schritt in der Akte.
func (e *tlEnv) step(uid, item, action string, f url.Values) *httptest.ResponseRecorder {
	if f == nil {
		f = url.Values{}
	}
	if !f.Has("letzter") {
		f.Set("letzter", e.last(item))
	}
	return e.do("POST", "/werkzeuge/"+item+"/"+action, uid, f)
}

func (e *tlEnv) note(uid, use, unit, v string) *httptest.ResponseRecorder {
	return e.do("POST", "/werkzeuge/einsaetze/"+use+"/werte", uid, url.Values{"w_" + unit: {v}, "stand": {e.stamp(use)}})
}

func (e *tlEnv) reading(infra, field, at, v string) {
	e.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at) VALUES ($1::uuid, $2::uuid, $3::text, $3::text::numeric, $4::text::timestamptz)`, infra, field, v, at)
}

func wantCode(t *testing.T, what string, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		body := w.Body.String()
		if _, alert, ok := strings.Cut(body, `role="alert"`); ok { // ganze Seiten machen die Ausgabe unlesbar
			body = alert
		}
		t.Fatalf("%s: %d, erwartet %d: %.300s", what, w.Code, code, body)
	}
}

func wantBody(t *testing.T, what, body string, has, lacks []string) {
	t.Helper()
	for _, s := range has {
		if !strings.Contains(body, s) {
			t.Errorf("%s: %q fehlt", what, s)
		}
	}
	for _, s := range lacks {
		if strings.Contains(body, s) {
			t.Errorf("%s: %q steht da", what, s)
		}
	}
}

func TestToolingSightPerDepartment(t *testing.T) {
	e := newTLEnv(t)
	pA, pB := e.site("TL-A", e.dA), e.site("TL-B", e.dB)
	sA, sB := e.place(pA, "Band A "), e.place(pB, "Band B ")
	tA, tB, free := e.tool("Werkzeug A ", e.dA, ""), e.tool("Werkzeug B ", e.dB, ""), e.tool("Werkzeug frei ", "", "")
	view := e.newFrameUser("tlview", "tooling.view@"+e.dA, "infrastructure.view@"+e.dA)
	none := e.newFrameUser("tlnone", "infrastructure.view@"+e.dA)

	wantBody(t, "Liste", e.get(view, "/werkzeuge?liste=1&art="+e.kind), []string{"Werkzeug A ", "Werkzeug frei "}, []string{"Werkzeug B "})
	wantBody(t, "CSV", e.do("GET", "/werkzeuge?export=csv", view, nil).Body.String(), []string{"Werkzeug A "}, []string{"Werkzeug B "})
	wantBody(t, "Einsatzstellen", e.get(view, "/werkzeuge/stellen"), []string{"Band A "}, []string{"Band B ", "TL-B"})
	wantBody(t, "Schärfen", e.get(view, "/werkzeuge/schaerfen"), nil, []string{"Werkzeug B "})
	for path, code := range map[string]int{"/werkzeuge/" + tA: 200, "/werkzeuge/" + free: 200, "/werkzeuge/" + tB: 403, "/werkzeuge/stellen/" + sA: 200,
		"/werkzeuge/stellen/" + sB: 404, "/infrastructure/" + pA + "/werkzeuge": 200, "/infrastructure/" + pB + "/werkzeuge": 403,
		"/werkzeuge/neu": 403, "/werkzeuge/wechsel": 403, "/werkzeuge/einstellungen": 403} {
		wantCode(t, path, e.do("GET", path, view, nil), code)
	}
	for _, path := range []string{"/werkzeuge", "/werkzeuge/" + tA, "/werkzeuge/stellen", "/werkzeuge/schaerfen"} {
		wantCode(t, "ohne Recht "+path, e.do("GET", path, none, nil), 403)
	}
	for _, tab := range []string{"uses", "sharpen", "docs", "history"} {
		e.get(view, "/werkzeuge/"+tA+"?tab="+tab)
	}
	names := ""
	for _, it := range e.h.paletteTooling(e.req("GET", "/", view, nil), "Werkzeug", "de") {
		names += it.Label
	}
	wantBody(t, "Strg+K", names, []string{"Werkzeug A "}, []string{"Werkzeug B "})
	if e.h.apiAttachmentView(e.req("GET", "/", view, nil), toolingRef, tB) || !e.h.apiAttachmentView(e.req("GET", "/", view, nil), toolingRef, tA) {
		t.Error("Anhänge folgen nicht der Sicht")
	}
	if !apiAttachmentKinds[toolingRef] {
		t.Error("der Reiter „Dokumente“ bekommt keine Anhänge")
	}
	// Lesen allein bucht nichts
	for _, path := range []string{"/werkzeuge/" + tA + "/stumpf", "/werkzeuge/" + tA + "/edit", "/werkzeuge/" + tA + "/delete", "/werkzeuge/" + tA + "/ausmustern", "/werkzeuge/schaerfen", "/werkzeuge/reihe", "/werkzeuge/arten"} {
		wantCode(t, "POST "+path, e.do("POST", path, view, url.Values{"ids": {tA}, "name": {"x"}}), 403)
	}
	if s := e.status(tA); s != "stock" {
		t.Errorf("Zustand %s", s)
	}
	// dieselben Wege im zentralen Netz (perm_gate.go)
	for path, want := range map[string]string{"/stumpf": permToolingSharpen, "/edit": permToolingEdit, "/delete": permToolingAdmin, "/ausmustern": permToolingRetire, "/vorschlag": permToolingChange, "/messer": permToolingChange, "/ersetzen": permToolingChange} {
		if _, perm, ref, id, hit := matchGate("POST", "/werkzeuge/"+tA+path); !hit || perm != want || ref != toolingRef || id != tA {
			t.Errorf("Netz %s: %s %s %s", path, perm, ref, id)
		}
	}
	for path, want := range map[string]string{"/werkzeuge": permToolingEdit, "/werkzeuge/wechsel": permToolingChange, "/werkzeuge/schaerfen": permToolingSharpen, "/werkzeuge/arten": permToolingEdit} {
		if _, perm, _, _, hit := matchGate("POST", path); !hit || perm != want {
			t.Errorf("Netz %s: %s", path, perm)
		}
	}
}

// Ein Werkzeug der Abteilung B an einer Anlage der Abteilung A: A sieht den Einsatz, aber nicht das Werkzeug.
func TestToolingForeignToolAtOwnPlace(t *testing.T) {
	e := newTLEnv(t)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	tB := e.tool("Fremdes Werkzeug ", e.dB, "")
	both := e.newFrameUser("tlboth", "tooling.view", "tooling.change", "infrastructure.view")
	onlyA := e.newFrameUser("tlonlya", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(both, s, "", tB, "f1"+e.sfx, nil), 303)
	for _, path := range []string{"/werkzeuge/stellen", "/werkzeuge/stellen/" + s, "/infrastructure/" + pA + "/werkzeuge", "/werkzeuge/wechsel?stelle=" + s} {
		wantBody(t, path, e.get(onlyA, path), []string{"Werkzeug einer anderen Abteilung"}, []string{"Fremdes Werkzeug"})
	}
	w := e.change(onlyA, s, e.openUse(s), "", "f2"+e.sfx, url.Values{"nichts": {"1"}})
	wantCode(t, "fremdes ausbauen", w, 422)
	if e.status(tB) != "in_use" {
		t.Error("das fremde Werkzeug wurde ausgebaut")
	}
}

func TestToolingChangeFlow(t *testing.T) {
	e := newTLEnv(t)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	uid := e.newFrameUser("tlchange", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	reason := e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('change', 'Riss ' || $1) RETURNING id::text`, e.sfx)
	retire := e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('retire', 'Bruch ' || $1) RETURNING id::text`, e.sfx)
	e.t.Cleanup(func() {
		e.clean()
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_reasons WHERE id = ANY($1::uuid[])`, []string{reason, retire})
	})

	wantBody(t, "Auswahl", e.get(uid, "/werkzeuge/wechsel"), []string{"Band "}, nil)
	wantBody(t, "Formular", e.get(uid, "/werkzeuge/wechsel?stelle="+s), []string{"Band eins ", "Band zwei ", "data-tl-wizard"}, nil)
	wantCode(t, "Einbau", e.change(uid, s, "", t1, "c1"+e.sfx, nil), 303)
	// doppelt abgesendet: kein zweiter Einsatz, die Ergebnisseite erscheint
	wantCode(t, "doppelt", e.change(uid, s, "", t1, "c1"+e.sfx, nil), 303)
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_uses WHERE place_id = $1::uuid`, s); n != "1" {
		t.Fatalf("%s Einsätze nach doppeltem Absenden", n)
	}
	// veralteter Stand: die Seite dachte, die Stelle sei leer
	w := e.change(uid, s, "", t2, "c2"+e.sfx, url.Values{"note": {"alte Eingabe"}})
	wantCode(t, "veraltet", w, 409)
	wantBody(t, "veraltet", w.Body.String(), []string{"Inzwischen hat jemand anderes gebucht", "Band eins ", e.openUse(s)}, []string{"alte Eingabe", `data-tl-label="` + t2 + `" checked`})

	// außerplanmäßig ohne Grund, dann mit; ausmustern nur als Vorschlag
	use := e.openUse(s)
	wantCode(t, "ohne Grund", e.change(uid, s, use, t2, "c3"+e.sfx, url.Values{"warum": {"ausserplan"}}), 422)
	wantCode(t, "ausmustern ohne Recht", e.change(uid, s, use, t2, "c3"+e.sfx, url.Values{"ziel": {"retire"}, "retire_reason_id": {retire}}), 422)
	w = e.change(uid, s, use, t2, "c3"+e.sfx, url.Values{"warum": {"ausserplan"}, "reason_id": {reason}, "ziel": {"propose"}, "retire_reason_id": {retire}, "note": {"Zahn fehlt"}})
	wantCode(t, "Wechsel", w, 303)
	if e.status(t1) != "proposed" || e.status(t2) != "in_use" {
		t.Fatalf("Zustände %s / %s", e.status(t1), e.status(t2))
	}
	wantBody(t, "Ergebnis", e.get(uid, w.Header().Get("Location")), []string{"Band zwei ", "Band eins ", "Ausmustern vorgeschlagen"}, nil)
	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+t1), []string{"Zahn fehlt", "Bruch "}, nil)
	wantBody(t, "Anlage", e.get(uid, "/infrastructure/"+pA+"/werkzeuge"), []string{"Band zwei ", "Riss ", "außerplanmäßig"}, nil)

	// Entscheiden darf nur, wer ausmustern darf; zurücknehmen nur der Bereichsadministrator
	wantCode(t, "entscheiden ohne Recht", e.do("POST", "/werkzeuge/"+t1+"/ausmustern", uid, url.Values{"reason_id": {retire}}), 403)
	boss := e.newFrameUser("tlretire", "tooling.view@"+e.dA, "tooling.retire@"+e.dA)
	wantCode(t, "ausmustern", e.step(boss, t1, "ausmustern", url.Values{"reason_id": {retire}}), 303)
	if e.status(t1) != "retired" {
		t.Fatalf("Zustand %s", e.status(t1))
	}
	ev := e.str(`SELECT id::text FROM tooling_events WHERE item_id = $1::uuid ORDER BY seq DESC LIMIT 1`, t1)
	undo := url.Values{"event": {ev}, "note": {"Irrtum"}}
	e.do("POST", "/werkzeuge/"+t1+"/zurueck", boss, undo)
	if e.status(t1) != "retired" {
		t.Error("ohne Bereichsadministrator zurückgenommen")
	}
	admin := e.newFrameUser("tladmin", "tooling.view@"+e.dA, "tooling.admin@"+e.dA)
	e.do("POST", "/werkzeuge/"+t1+"/zurueck", admin, undo)
	if e.status(t1) != "proposed" {
		t.Errorf("Zustand nach dem Zurücknehmen: %s", e.status(t1))
	}
	// mit Einsatz nicht löschbar
	if loc := e.do("POST", "/werkzeuge/"+t1+"/delete", admin, url.Values{}).Header().Get("Location"); !strings.Contains(loc, "fehler=") {
		t.Errorf("Löschen mit Einsatz: %s", loc)
	}
}

// Zwei Personen wechseln gleichzeitig an derselben Stelle: genau eine bucht, die andere bekommt den neuen Stand.
func TestToolingChangeConcurrent(t *testing.T) {
	e := newTLEnv(t)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	first := e.tool("Band null ", e.dA, "")
	uid := e.newFrameUser("tlrace", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(uid, s, "", first, "r0"+e.sfx, nil), 303)
	use := e.openUse(s)
	const n = 6
	codes := make([]int, n)
	tools := make([]string, n)
	for i := range tools {
		tools[i] = e.tool("Band neu ", e.dA, "")
	}
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { codes[i] = e.change(uid, s, use, tools[i], string(rune('a'+i))+e.sfx, nil).Code })
	}
	wg.Wait()
	ok, stale := 0, 0
	for _, c := range codes {
		switch c {
		case 303:
			ok++
		case 409:
			stale++
		}
	}
	if ok != 1 || stale != n-1 {
		t.Errorf("Antworten %v", codes)
	}
	if c := e.str(`SELECT COUNT(*)::text FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL`, s); c != "1" {
		t.Errorf("%s offene Einsätze", c)
	}
	if c := e.str(`SELECT COUNT(*)::text FROM tooling_items WHERE kind_id = $1::uuid AND status = 'in_use'`, e.kind); c != "1" {
		t.Errorf("%s Werkzeuge im Einsatz", c)
	}
}

func TestToolingRowEntry(t *testing.T) {
	e := newTLEnv(t)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	uid := e.newFrameUser("tlrow", "tooling.view@"+e.dA, "tooling.edit@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	lager := e.shelf("TL ", e.dA)
	base := url.Values{"name": {"Reihe " + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {lager}, "department_id": {e.dA}, "r_engraved": {"17", "18", "", ""}, "r_sharp": {"3", "", "", "0"},
		"r_state": {"stock", "in_use", "stock", "stock"}, "r_place": {"", s, "", ""}, "r_since": {"", "2026-01-05T08:00", "", ""}, "anzahl": {"2"}, "once": {"row1" + e.sfx}}
	n := func() string {
		return e.str(`SELECT COUNT(*)::text FROM tooling_items WHERE kind_id = $1::uuid`, e.kind)
	}

	e.get(uid, "/werkzeuge/reihe")
	bad := url.Values{}
	for k, v := range base {
		bad[k] = v
	}
	bad["r_engraved"] = []string{"17", "17", "", ""}
	w := e.do("POST", "/werkzeuge/reihe", uid, bad)
	wantCode(t, "doppelt in der Reihe", w, 422)
	wantBody(t, "doppelt in der Reihe", w.Body.String(), []string{"Diese Nummer steht zweimal in der Reihe."}, nil)
	if n() != "0" {
		t.Fatalf("%s Werkzeuge trotz Fehler", n())
	}
	bad["r_engraved"], bad["department_id"] = base["r_engraved"], []string{e.dB}
	wantCode(t, "fremde Abteilung", e.do("POST", "/werkzeuge/reihe", uid, bad), 422)

	w = e.do("POST", "/werkzeuge/reihe", uid, base)
	wantCode(t, "Reihe", w, 303)
	if n() != "4" {
		t.Fatalf("%s Werkzeuge, erwartet 4", n())
	}
	wantBody(t, "Kopf bleibt stehen", e.get(uid, w.Header().Get("Location")), []string{`value="Reihe ` + e.sfx + `"`, "Werkzeuge angelegt"}, nil)
	if got := e.str(`SELECT start_sharpenings::text || status FROM tooling_items WHERE kind_id = $1::uuid AND engraved_no = '17'`, e.kind); got != "3stock" {
		t.Errorf("Nr. 17: %s", got)
	}
	if e.openUse(s) == "" {
		t.Error("Nr. 18 ist nicht eingebaut")
	}
	// schon vergeben: erst nach dem Haken
	again := url.Values{"name": {"Reihe " + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {lager}, "department_id": {e.dA}, "r_engraved": {"17"}, "r_sharp": {""}, "r_state": {"stock"}, "r_place": {""}, "r_since": {""}}
	w = e.do("POST", "/werkzeuge/reihe", uid, again)
	wantCode(t, "vergeben", w, 422)
	wantBody(t, "vergeben", w.Body.String(), []string{`name="doppelt"`}, nil)
	again.Set("doppelt", "1")
	wantCode(t, "trotzdem", e.do("POST", "/werkzeuge/reihe", uid, again), 303)
}

// 100 Werkzeuge auf einmal: Die Weiterleitung bleibt kurz (ein vorgeschalteter Webserver nimmt lange Köpfe nicht an), und Kopf
// und Etiketten sind trotzdem da – auch nach einem Doppelklick.
func TestToolingRowHundred(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("tlrow100", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	other := e.newFrameUser("tlrow100b", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	notes := strings.Repeat("Größe prüfen ", 300)
	f := url.Values{"name": {"Hundert " + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {e.shelf("TL ", e.dA)}, "department_id": {e.dA}, "price": {"12,50"}, "min_size": {"1,5"},
		"purchased_on": {"2026-02-03"}, "notes": {notes}, "anzahl": {"100"}, "once": {"row100" + e.sfx},
		"r_engraved": make([]string, 5)} // die leeren Zeilen der Seite zählen nicht
	more := maps.Clone(f)
	more["r_engraved"], more["once"] = []string{"H1 " + e.sfx}, []string{"row101" + e.sfx}
	wantCode(t, "101 Werkzeuge", e.do("POST", "/werkzeuge/reihe", uid, more), 422)
	e.tool("Einzeln ", e.dA, "") // gehört nicht dazu
	for _, what := range []string{"angelegt", "Doppelklick"} {
		w := e.do("POST", "/werkzeuge/reihe", uid, f)
		wantCode(t, what, w, 303)
		loc := w.Header().Get("Location")
		if len(loc) > 1000 {
			t.Fatalf("%s: Weiterleitung mit %d Zeichen", what, len(loc))
		}
		body := e.get(uid, loc)
		wantBody(t, what, body, []string{`value="Hundert ` + e.sfx + `"`, `value="12,50"`, `value="1,5"`, `value="2026-02-03"`, "Etiketten drucken"}, nil)
		m := regexp.MustCompile(`href="(/werkzeuge/etiketten[^"]*)"`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("%s: keine Taste für Etiketten", what)
		}
		if n := strings.Count(e.get(uid, html.UnescapeString(m[1])), `<div class="label lx">`); n != 100 {
			t.Errorf("%s: %d Etiketten statt 100", what, n)
		}
		wantBody(t, "fremde Person", e.get(other, loc), nil, []string{"Hundert " + e.sfx, "Etiketten drucken"})
	}
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_items WHERE kind_id = $1::uuid`, e.kind); n != "101" {
		t.Errorf("%s Werkzeuge", n)
	}
}

// Wird ein altes Formular noch einmal gesendet, zeigt die Seite seine eigene Reihe – nicht die neuere mit demselben Namen: Sonst kämen
// deren Etiketten auf die falschen Werkzeuge.
func TestToolingRowAgain(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("tlrowag", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	row := func(once, engraved string) url.Values {
		return url.Values{"name": {"Gleich " + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {e.ownShelf()}, "department_id": {e.dA}, "r_engraved": {engraved}, "once": {once + e.sfx}}
	}
	first := func(w *httptest.ResponseRecorder) string {
		wantCode(t, "Reihe", w, 303)
		loc, err := url.Parse(w.Header().Get("Location"))
		e.must(err)
		return e.str(`SELECT COALESCE((SELECT engraved_no FROM tooling_items WHERE id = NULLIF($1, '')::uuid), '-')`, loc.Query().Get("neu"))
	}
	one := row("ra1", "R1")
	if got := first(e.do("POST", "/werkzeuge/reihe", uid, one)) + first(e.do("POST", "/werkzeuge/reihe", uid, row("ra2", "R2"))); got != "R1R2" {
		t.Fatal(got)
	}
	if got := first(e.do("POST", "/werkzeuge/reihe", uid, one)); got != "R1" {
		t.Fatalf("Etiketten von %s statt R1", got)
	}
}

func TestToolingMasterAndSharpen(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("tledit", "tooling.view@"+e.dA, "tooling.edit@"+e.dA, "tooling.sharpen@"+e.dA)
	lager := e.shelf("TL ", e.dA)
	f := url.Values{"name": {"Neu " + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {lager}, "zustand": {"waiting"}, "start_sharpenings": {"2"}, "once": {"n1" + e.sfx}}
	e.get(uid, "/werkzeuge/neu")
	wantCode(t, "fremde Abteilung", e.do("POST", "/werkzeuge", uid, url.Values{"name": {"x"}, "kind_id": {e.kind}, "department_id": {e.dB}}), 422)
	wantCode(t, "ohne Lagerort", e.do("POST", "/werkzeuge", uid, url.Values{"name": {"x"}, "kind_id": {e.kind}, "department_id": {e.dA}}), 422)
	w := e.do("POST", "/werkzeuge", uid, f)
	wantCode(t, "Anlegen", w, 303)
	id := e.str(`SELECT id::text FROM tooling_items WHERE kind_id = $1::uuid`, e.kind)

	body := e.get(uid, "/werkzeuge/"+id+"?tab=master")
	stand := e.str(`SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS') FROM tooling_items WHERE id = $1::uuid`, id)
	if !strings.Contains(body, stand) {
		t.Errorf("Stand %s fehlt im Formular", stand)
	}
	f.Set("name", "Geändert "+e.sfx)
	wantCode(t, "Ändern", e.do("POST", "/werkzeuge/"+id+"/edit", uid, f), 303)
	f.Set("stand", "2020-01-01T00:00:00Z")
	wantCode(t, "veraltetes Formular", e.do("POST", "/werkzeuge/"+id+"/edit", uid, f), 422)
	if c := e.str(`SELECT COUNT(*)::text FROM record_history WHERE ref_type = 'tooling' AND ref_id = $1::uuid AND action = 'update'`, id); c != "1" {
		t.Errorf("%s Einträge in der Historie", c)
	}

	g := url.Values{"ids": {id}, "storage_node_id": {lager}, "size_" + id: {"118,5"}, "once": {"s1" + e.sfx}}
	for range 2 { // zweimal abgesendet zählt einmal
		wantCode(t, "geschärft", e.do("POST", "/werkzeuge/schaerfen", uid, g), 303)
	}
	if got := e.str(`SELECT status || sharpen_count || '/' || last_size::float8 FROM tooling_items WHERE id = $1::uuid`, id); got != "stock1/118.5" {
		t.Errorf("nach dem Schärfen: %s", got)
	}
}

func TestToolingSettingsAndPlaces(t *testing.T) {
	e := newTLEnv(t)
	pA, pB := e.site("TL-A", e.dA), e.site("TL-B", e.dB)
	dept := e.newFrameUser("tldept", "tooling.view@"+e.dA, "tooling.edit@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	all := e.newFrameUser("tlall", "tooling.view", "tooling.edit", "infrastructure.view")
	name := "Neue Art " + e.sfx
	wantCode(t, "Art nur mit Recht überall", e.do("POST", "/werkzeuge/arten", dept, url.Values{"value": {name}}), 403)
	w := e.do("POST", "/werkzeuge/arten", all, url.Values{"value": {name}})
	wantCode(t, "Art", w, 200)
	wantBody(t, "Art", w.Body.String(), []string{`"key"`, name}, nil)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_kinds WHERE name = $1`, name) })
	wantCode(t, "Art doppelt", e.do("POST", "/werkzeuge/arten", all, url.Values{"value": {strings.ToUpper(name)}}), 422)
	wantBody(t, "Einstellungen", e.get(all, "/werkzeuge/einstellungen"), []string{name}, nil)
	e.get(dept, "/werkzeuge/einstellungen")

	form := url.Values{"infrastructure_id": {pA}, "name": {"Kopf links"}, "kind_id": {e.kind}}
	w = e.do("POST", "/werkzeuge/stellen", dept, form)
	wantCode(t, "Stelle", w, 303)
	e.get(dept, strings.Split(w.Header().Get("Location"), "#")[0])
	wantCode(t, "Stelle doppelt", e.do("POST", "/werkzeuge/stellen", dept, form), 422)
	wantCode(t, "fremde Anlage", e.do("POST", "/werkzeuge/stellen", dept, url.Values{"infrastructure_id": {pB}, "name": {"x"}, "kind_id": {e.kind}}), 422)
	s := e.str(`SELECT id::text FROM tooling_places WHERE infrastructure_id = $1::uuid`, pA)
	wantCode(t, "umhängen an fremde Anlage", e.do("POST", "/werkzeuge/stellen/"+s, dept, url.Values{"infrastructure_id": {pB}, "name": {"x"}, "kind_id": {e.kind}}), 422)
	wantCode(t, "fremde Stelle", e.do("POST", "/werkzeuge/stellen/"+e.place(pB, "B "), dept, form), 403)
	form.Set("name", "Kopf rechts")
	wantCode(t, "Ändern", e.do("POST", "/werkzeuge/stellen/"+s, dept, form), 303)
	tool := e.tool("Band ", e.dA, "")
	wantCode(t, "Einbau", e.change(dept, s, "", tool, "p1"+e.sfx, nil), 303)
	form.Set("active", "0")
	wantCode(t, "Stilllegen mit Werkzeug", e.do("POST", "/werkzeuge/stellen/"+s, dept, form), 422)
}

// ── Laufleistung, Intervalle, Meldungen (Paket 2) ──

func (e *tlEnv) unit() string {
	return e.str(`SELECT id::text FROM tooling_units WHERE name = 'Betriebsstunden'`)
}

// hours: Die Art zählt Betriebsstunden und ist nach every Stunden fällig.
func (e *tlEnv) hours(every int) string {
	u := e.unit()
	e.exec(`INSERT INTO tooling_kind_units (kind_id, unit_id, main, every) VALUES ($1::uuid, $2::uuid, true, $3)`, e.kind, u, every)
	return u
}

func (e *tlEnv) counter(infra string) string {
	set := e.id(`INSERT INTO field_sets (module, name) VALUES ('infrastructure', 'TL Satz ' || $1) RETURNING id::text`, e.sfx+infra)
	field := e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'TL Stundenzähler', 'number', 'h') RETURNING id::text`, set)
	e.exec(`INSERT INTO field_measures (field_id, kind) VALUES ($1::uuid, 'counter')`, field)
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, infra, set)
	return field
}

func (e *tlEnv) messages(uid string) string {
	return e.str(`SELECT COALESCE(string_agg(m.body, ' | ' ORDER BY m.created_at, m.id), '') FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
		WHERE c.user_id = $1::uuid AND m.user_id = $2::uuid`, uid, pdhSystemUserID)
}

func TestToolingUsageOverPages(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	uid := e.newFrameUser("tlrun", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.edit@"+e.dA, "infrastructure.view@"+e.dA)
	view := e.newFrameUser("tlrunview", "tooling.view@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(uid, s, "", t1, "u1"+e.sfx, url.Values{"at": {"2026-01-05T08:00"}}), 303)
	use := e.openUse(s)

	wantBody(t, "Assistent", e.get(uid, "/werkzeuge/wechsel?stelle="+s), []string{`name="w_` + u + `"`, "Stand fehlt"}, nil)
	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+t1), []string{"Stand unbekannt, Wechsel nach 100 h"}, nil)

	// Zwischenstand: nur mit Recht, dann steht die Stelle in der Liste nach Fälligkeit
	note := func(who, v string) *httptest.ResponseRecorder {
		return e.note(who, use, u, v)
	}
	wantCode(t, "Zwischenstand ohne Recht", note(view, "95"), 403)
	if w := note(uid, "-3"); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Errorf("negativer Stand: %s", w.Header().Get("Location"))
	}
	wantCode(t, "Zwischenstand", note(uid, "95,5"), 303)
	wantBody(t, "Einsätze", e.get(uid, "/werkzeuge/"+t1+"?tab=uses"), []string{"95,5 h", "Zwischenstand vom"}, nil)
	for _, path := range []string{"/werkzeuge/stellen", "/werkzeuge/stellen?zustand=faellig", "/werkzeuge/stellen?nach=faellig", "/werkzeuge/stellen/" + s, "/infrastructure/" + pA + "/werkzeuge"} {
		wantBody(t, path, e.get(view, path), []string{"95,5 von 100 h", "bald fällig"}, nil)
	}
	wantBody(t, "CSV", e.do("GET", "/werkzeuge/stellen?export=csv", view, nil).Body.String(), []string{"95,5"}, nil)

	// ungültige Eingabe beim Wechsel ändert nichts und bleibt stehen
	w := e.change(uid, s, use, t2, "u2"+e.sfx, url.Values{"w_" + u: {"viel"}})
	wantCode(t, "ungültig", w, 422)
	wantBody(t, "ungültig", w.Body.String(), []string{`value="viel"`}, nil)
	wantCode(t, "Wechsel", e.change(uid, s, use, t2, "u2"+e.sfx, url.Values{"w_" + u: {"120"}}), 303)
	if got := e.str(`SELECT value::float8 || source FROM tooling_use_values WHERE use_id = $1::uuid`, use); got != "120hand" {
		t.Errorf("gebucht: %s", got)
	}
	wantBody(t, "Akte danach", e.get(uid, "/werkzeuge/"+t1), []string{"120"}, []string{"Stand unbekannt"})
	// Nachtrag am beendeten Einsatz
	wantCode(t, "Nachtrag", note(uid, "130"), 303)
	if got := e.str(`SELECT value::float8::text FROM tooling_use_values WHERE use_id = $1::uuid`, use); got != "130" {
		t.Errorf("Nachtrag: %s", got)
	}
	// eigenes Intervall in den Stammdaten
	wantBody(t, "Stammdaten", e.get(uid, "/werkzeuge/"+t2+"?tab=master"), []string{`name="every_` + u + `"`, `name="every_days"`}, nil)
	f := url.Values{"name": {"Band zwei"}, "kind_id": {e.kind}, "department_id": {e.dA}, "every_" + u: {"50"}, "start_" + u: {"700"}, "every_days": {"30"}}
	wantCode(t, "Intervall", e.do("POST", "/werkzeuge/"+t2+"/edit", uid, f), 303)
	if got := e.str(`SELECT every::float8 || '/' || start_value::float8 FROM tooling_item_units WHERE item_id = $1::uuid`, t2); got != "50/700" {
		t.Errorf("eigenes Intervall: %s", got)
	}
	if e.str(`SELECT COALESCE(due_on::text, '') FROM tooling_uses WHERE id = $1::uuid`, e.openUse(s)) == "" {
		t.Error("die Frist in Tagen fehlt am laufenden Einsatz")
	}
	// Reihe: bisherige Laufleistung
	row := url.Values{"name": {"Reihe " + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {e.shelf("TL ", e.dA)}, "department_id": {e.dA}, "r_engraved": {"R1"}, "r_sharp": {""}, "r_run": {"340"}, "r_state": {"stock"}, "r_place": {""}, "r_since": {""}, "once": {"ur" + e.sfx}}
	wantCode(t, "Reihe", e.do("POST", "/werkzeuge/reihe", uid, row), 303)
	if got := e.str(`SELECT x.start_value::float8::text FROM tooling_item_units x JOIN tooling_items i ON i.id = x.item_id WHERE i.kind_id = $1::uuid AND i.engraved_no = 'R1'`, e.kind); got != "340" {
		t.Errorf("bisherige Laufleistung: %s", got)
	}
}

func TestToolingUnitsAndKindIntervals(t *testing.T) {
	e := newTLEnv(t)
	u := e.unit()
	dept := e.newFrameUser("tlunitd", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	all := e.newFrameUser("tlunita", "tooling.view", "tooling.edit")
	name := "Hübe " + e.sfx
	wantCode(t, "Einheit nur mit Recht überall", e.do("POST", "/werkzeuge/einheiten", dept, url.Values{"name": {name}}), 403)
	wantCode(t, "Einheit", e.do("POST", "/werkzeuge/einheiten", all, url.Values{"name": {name}, "short": {"Hübe"}}), 303)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_kinds WHERE id = $1::uuid`, e.kind)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_units WHERE name = $1`, name)
	})
	own := e.str(`SELECT id::text FROM tooling_units WHERE name = $1`, name)
	wantBody(t, "Einstellungen", e.get(all, "/werkzeuge/einstellungen"), []string{name, `name="unit_main"`, `name="make_task"`}, nil)
	kind := func(more url.Values) string {
		f := url.Values{"name": {"Sägeband " + e.sfx}, "sharpenable": {"1"}, "einheiten": {"1"}, "unit": {u, own}, "unit_main": {own}, "every_" + u: {"200"}, "every_" + own: {"1.500,5"}, "every_days": {"90"}, "warn_percent": {"80"}, "make_task": {"1"}, "responsible_to": {all}}
		for k, v := range more {
			f[k] = v
		}
		w := e.do("POST", "/werkzeuge/arten/"+e.kind, all, f)
		wantCode(t, "Art", w, 303)
		return w.Header().Get("Location")
	}
	if loc := kind(nil); strings.Contains(loc, "fehler=") {
		t.Fatalf("Art speichern: %s", loc)
	}
	if got := e.str(`SELECT string_agg(n.name || '=' || k.main || '=' || k.every::float8, ',' ORDER BY k.main) FROM tooling_kind_units k JOIN tooling_units n ON n.id = k.unit_id WHERE k.kind_id = $1::uuid`, e.kind); got != "Betriebsstunden=false=200,"+name+"=true=1500.5" {
		t.Errorf("Einheiten der Art: %s", got)
	}
	if got := e.str(`SELECT every_days || '/' || warn_percent || '/' || make_task || '/' || (responsible_to = $2::uuid) FROM tooling_kinds WHERE id = $1::uuid`, e.kind, all); got != "90/80/true/true" {
		t.Errorf("Art: %s", got)
	}
	if loc := kind(url.Values{"warn_percent": {"140"}}); !strings.Contains(loc, "fehler=") {
		t.Error("Vorwarnung 140 % wurde angenommen")
	}
	if loc := kind(url.Values{"every_" + u: {"1.500"}}); !strings.Contains(loc, "fehler=") {
		t.Error("„1.500“ ist mehrdeutig und wurde angenommen")
	}
	bad, err := url.Parse(kind(url.Values{"every_" + own: {"1.500"}}))
	if err != nil {
		t.Fatal(err)
	}
	if html := e.get(all, bad.RequestURI()); !strings.Contains(html, `data-field="every_`+own+`"`) {
		t.Errorf("Feld des Intervalls nicht markiert: %s", bad.RequestURI())
	}
	if got := e.str(`SELECT make_task::text FROM tooling_kinds WHERE name <> $1 AND NOT make_task LIMIT 1`, "Sägeband "+e.sfx); got != "false" {
		t.Errorf("Vorgabe Aufgabe: %s", got)
	}
}

func TestToolingMeterSource(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	field, foreign := e.counter(pA), e.counter(e.site("TL-A2", e.dA))
	uid := e.newFrameUser("tlmeter", "tooling.view@"+e.dA, "tooling.edit@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	form := func(src string) url.Values {
		return url.Values{"infrastructure_id": {pA}, "kind_id": {e.kind}, "name": {"Band " + e.sfx}, "src_" + u: {src}}
	}
	wantBody(t, "Stelle", e.get(uid, "/werkzeuge/stellen/"+s), []string{"TL Stundenzähler"}, nil)
	wantCode(t, "fremder Zähler", e.do("POST", "/werkzeuge/stellen/"+s, uid, form(foreign)), 422)
	wantCode(t, "Zähler", e.do("POST", "/werkzeuge/stellen/"+s, uid, form(field)), 303)
	wantCode(t, "Einbau", e.change(uid, s, "", e.tool("Band ", e.dA, ""), "m1"+e.sfx, url.Values{"at": {"2026-01-05T08:00"}}), 303)
	for at, v := range map[string]string{"2026-01-04 08:00+01": "1000", "2026-01-06 08:00+01": "1010", "2026-01-12 08:00+01": "1020", "2026-01-20 08:00+01": "1130"} {
		e.reading(pA, field, at, v)
	}
	// gezählt wird erst ab dem ersten Stand nach dem Einbau: 1130 - 1010, nicht 1130 - 1000
	wantBody(t, "Vorschlag", e.get(uid, "/werkzeuge/wechsel?stelle="+s), []string{"Vorschlag laut Zähler: mindestens 120 h", "06.01.2026", "20.01.2026", `data-value="120"`, "Stand fehlt", "laut Zähler voraussichtlich fällig"}, []string{` value="120"`, "Wechsel fällig"})
	// zum gewählten Zeitpunkt
	w := e.do("GET", "/werkzeuge/wechsel/vorschlag?stelle="+s+"&at=2026-01-13T08:00", uid, nil)
	wantCode(t, "Vorschlag zum Zeitpunkt", w, 200)
	wantBody(t, "Vorschlag zum Zeitpunkt", w.Body.String(), []string{`"value":"10"`, u}, nil)
	stranger := e.newFrameUser("tlmeterb", "tooling.view@"+e.dB, "tooling.change@"+e.dB, "infrastructure.view@"+e.dB)
	wantCode(t, "Vorschlag fremder Stelle", e.do("GET", "/werkzeuge/wechsel/vorschlag?stelle="+s, stranger, nil), 403)
	// Stückzähler passt nicht zu Stunden
	e.exec(`UPDATE field_defs SET unit = 'Stk' WHERE id = $1::uuid`, field)
	wantBody(t, "falsche Einheit", e.get(uid, "/werkzeuge/stellen/"+s), []string{"passt nicht zur Einheit"}, nil)
	wantBody(t, "falsche Einheit, Assistent", e.get(uid, "/werkzeuge/wechsel?stelle="+s), nil, []string{"Vorschlag laut Zähler", "voraussichtlich"})
	wantCode(t, "falsche Einheit abwählen", e.do("POST", "/werkzeuge/stellen/"+s, uid, form("")), 303)
	wantCode(t, "falsche Einheit wählen", e.do("POST", "/werkzeuge/stellen/"+s, uid, form(field)), 422)
	e.exec(`UPDATE field_defs SET unit = 'h' WHERE id = $1::uuid`, field)
	// Der Vorschlag wird nie von selbst gebucht: leeres Feld = unbekannt
	use := e.openUse(s)
	wantCode(t, "Ausbau ohne Eingabe", e.change(uid, s, use, "", "m2"+e.sfx, url.Values{"nichts": {"1"}, "w_" + u: {""}}), 303)
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_use_values WHERE use_id = $1::uuid`, use); n != "0" {
		t.Errorf("%s Werte ohne Eingabe gespeichert", n)
	}
}

func TestToolingAlertsOnce(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	resp := e.newFrameUser("tlresp", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	blind := e.newFrameUser("tlblind", "tooling.view@"+e.dB, "infrastructure.view@"+e.dB)
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, resp)
	wantCode(t, "Einbau", e.change(resp, s, "", e.tool("Band eins ", e.dA, ""), "a1"+e.sfx, nil), 303)
	use := e.openUse(s)
	run := func() {
		t.Helper()
		e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	}
	value := func(v string) {
		e.exec(`INSERT INTO tooling_use_values (use_id, unit_id, value, source, noted_at) VALUES ($1::uuid, $2::uuid, $3::text::numeric, 'hand', now())
			ON CONFLICT (use_id, unit_id) DO UPDATE SET value = excluded.value, noted_at = now()`, use, u, v)
	}
	tasks := func() string {
		return e.str(`SELECT COUNT(*) || '/' || COUNT(*) FILTER (WHERE status = 'resolved') FROM tasks WHERE infrastructure_id = $1::uuid`, pA)
	}
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE infrastructure_id = $1::uuid`, pA)
	})
	run()
	if m := e.messages(resp); m != "" {
		t.Fatalf("Meldung ohne Anlass: %s", m)
	}
	value("92")
	run()
	run()
	if m := e.messages(resp); strings.Count(m, "Werkzeugwechsel bald fällig") != 1 {
		t.Errorf("bald fällig: %s", m)
	}
	value("101")
	run()
	run()
	if m := e.messages(resp); strings.Count(m, "Werkzeugwechsel fällig") != 1 || !strings.Contains(m, "Band eins ") {
		t.Errorf("fällig: %s", m)
	}
	if n := tasks(); n != "0/0" {
		t.Errorf("Aufgabe trotz Vorgabe aus: %s", n)
	}
	e.exec(`UPDATE tooling_kinds SET make_task = true WHERE id = $1::uuid`, e.kind)
	run()
	run()
	if n := tasks(); n != "1/0" {
		t.Errorf("Aufgaben %s, erwartet genau eine offene", n)
	}
	if got := e.str(`SELECT COALESCE(responsible_to::text, '') FROM tasks WHERE infrastructure_id = $1::uuid`, pA); got != resp {
		t.Errorf("zuständig für die Aufgabe: %s", got)
	}
	wantCode(t, "Wechsel", e.change(resp, s, use, e.tool("Band zwei ", e.dA, ""), "a2"+e.sfx, url.Values{"w_" + u: {"103"}}), 303)
	if n := tasks(); n != "1/1" {
		t.Errorf("Aufgaben nach dem Wechsel %s, erwartet erledigt", n)
	}
	// Aufgabe von Anfang an: keine zusätzliche Meldung
	before := e.messages(resp)
	use = e.openUse(s)
	value("150")
	run()
	run()
	if n := tasks(); n != "2/1" || e.messages(resp) != before {
		t.Errorf("Aufgabe und Meldung: %s, %s", n, e.messages(resp))
	}
	wantCode(t, "Wechsel", e.change(resp, s, use, e.tool("Band drei ", e.dA, ""), "a3"+e.sfx, url.Values{"w_" + u: {"150"}}), 303)
	// Wer die Anlage nicht sieht, bekommt auch als Zuständiger nichts; die Aufgabe entsteht ohne Zuständigen
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, blind)
	use = e.openUse(s)
	value("150")
	run()
	run()
	if m := e.messages(blind); m != "" {
		t.Errorf("Meldung ohne Sicht: %s", m)
	}
	if got := e.str(`SELECT COALESCE(t.responsible_to::text, '-') FROM tooling_uses u JOIN tasks t ON t.id = u.change_task_id WHERE u.id = $1::uuid`, use); got != "-" {
		t.Errorf("Aufgabe bei Person ohne Sicht: %s", got)
	}
	marks := func() string {
		return e.str(`SELECT COALESCE(string_agg(kind, ',' ORDER BY kind), '') FROM tooling_alerts WHERE use_id = $1::uuid`, use)
	}
	if m := marks(); m != "task" {
		t.Errorf("Merker ohne Empfänger: %s", m)
	}
	// Sobald jemand zuständig ist, der die Anlage sieht, kommt die Meldung nach
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, resp)
	run()
	run()
	if m := strings.TrimPrefix(e.messages(resp), before); strings.Count(m, "Werkzeugwechsel fällig") != 1 || marks() != "due,task" {
		t.Errorf("nachgeholte Meldung: %s (%s)", m, marks())
	}
}

// Der Zähler allein löst nur einen eigenen, vorsichtigen Hinweis aus – nie „fällig“ und nie eine Aufgabe.
func TestToolingAlertMeterOnly(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s, field := e.place(pA, "Band "), e.counter(pA)
	e.exec(`INSERT INTO tooling_place_sources (place_id, unit_id, field_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, s, u, field)
	resp := e.newFrameUser("tlmresp", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	e.exec(`UPDATE tooling_kinds SET make_task = true WHERE id = $1::uuid`, e.kind)
	wantCode(t, "Einbau", e.change(resp, s, "", e.tool("Band eins ", e.dA, ""), "mo"+e.sfx, url.Values{"at": {"2026-01-05T08:00"}}), 303)
	use := e.openUse(s)
	marks := func() string {
		return e.str(`SELECT COALESCE(string_agg(kind, ',' ORDER BY kind), '') FROM tooling_alerts WHERE use_id = $1::uuid`, use)
	}
	e.reading(pA, field, "2026-01-04 08:00+01", "500") // vor dem Einbau: zählt nicht
	e.reading(pA, field, "2026-01-06 08:00+01", "1000")
	e.reading(pA, field, "2026-01-20 08:00+01", "1080")
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if m := marks(); m != "" {
		t.Errorf("Merker ohne Zuständige: %s", m)
	}
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, resp)
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if m := e.messages(resp); marks() != "missing" || !strings.Contains(m, "Laufleistung fehlt") {
		t.Errorf("80 von 100 h: %s (%s)", m, marks())
	}
	e.reading(pA, field, "2026-01-22 08:00+01", "1105")
	for range 2 {
		e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	}
	m := e.messages(resp)
	if strings.Count(m, "Werkzeugwechsel laut Zähler voraussichtlich fällig") != 1 || !strings.Contains(m, "mindestens 105 von 100 h") || strings.Contains(m, "Werkzeugwechsel fällig") || marks() != "meter,missing" {
		t.Errorf("laut Zähler: %s (%s)", m, marks())
	}
	if n := e.str(`SELECT COUNT(*)::text FROM tasks WHERE infrastructure_id = $1::uuid`, pA); n != "0" {
		t.Errorf("%s Aufgaben aus einem Vorschlag", n)
	}
	wantBody(t, "Liste", e.get(resp, "/werkzeuge/stellen?zustand=faellig"), []string{"laut Zähler voraussichtlich fällig", "Stand fehlt"}, []string{"Wechsel fällig<"})
}

// Gruppe, in der nicht alle die Anlage sehen: Aufgabe ohne Zuständige, Meldung nur an die mit Sicht.
func TestToolingAlertMixedGroup(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	sees := e.newFrameUser("tlgsees", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	blind := e.newFrameUser("tlgblind", "tooling.view@"+e.dB, "infrastructure.view@"+e.dB)
	g := e.id(`INSERT INTO user_groups (name) VALUES ('TL Gruppe ' || $1) RETURNING id::text`, e.sfx)
	for _, uid := range []string{sees, blind} {
		e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, g, uid)
	}
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE infrastructure_id = $1::uuid`, pA)
		e.clean()
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, g)
	})
	e.exec(`UPDATE tooling_places SET responsible_group_id = $2::uuid WHERE id = $1::uuid`, s, g)
	e.exec(`UPDATE tooling_kinds SET make_task = true WHERE id = $1::uuid`, e.kind)
	wantCode(t, "Einbau", e.change(sees, s, "", e.tool("Band eins ", e.dA, ""), "mg"+e.sfx, nil), 303)
	wantCode(t, "Stand", e.note(sees, e.openUse(s), u, "110"), 303)
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if got := e.str(`SELECT COALESCE(assigned_group_id::text, '-') || COALESCE(responsible_to::text, '-') FROM tasks WHERE infrastructure_id = $1::uuid`, pA); got != "--" {
		t.Errorf("Aufgabe: %s", got)
	}
	if m := e.messages(sees); strings.Count(m, "Werkzeugwechsel fällig") != 1 {
		t.Errorf("mit Sicht: %s", m)
	}
	if m := e.messages(blind); m != "" {
		t.Errorf("ohne Sicht: %s", m)
	}
}

// Zurücknehmen folgt der Anlage des Einsatzes, nicht nur der Abteilung des Werkzeugs.
func TestToolingUndoNeedsPlace(t *testing.T) {
	e := newTLEnv(t)
	s := e.place(e.site("TL-B", e.dB), "Band B ")
	tool := e.tool("Werkzeug A ", e.dA, "")
	both := e.newFrameUser("tluboth", "tooling.view", "tooling.change", "infrastructure.view")
	onlyA := e.newFrameUser("tluonly", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(both, s, "", tool, "ub"+e.sfx, nil), 303)
	f := url.Values{"event": {e.last(tool)}, "note": {"Irrtum"}}
	e.do("POST", "/werkzeuge/"+tool+"/zurueck", onlyA, f)
	if e.status(tool) != "in_use" {
		t.Error("Einsatz an einer fremden Anlage zurückgenommen")
	}
	wantBody(t, "Akte", e.get(onlyA, "/werkzeuge/"+tool), nil, []string{"aktion=zurueck"})
	wantCode(t, "mit Recht", e.do("POST", "/werkzeuge/"+tool+"/zurueck", both, f), 303)
	if e.status(tool) != "stock" {
		t.Errorf("Zustand %s", e.status(tool))
	}
}

// Formulare mit altem Stand buchen nichts – auch nicht über einen inzwischen eingetragenen Wert hinweg.
func TestToolingStaleForms(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	uid := e.newFrameUser("tlstale", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.edit@"+e.dA, "tooling.sharpen@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(uid, s, "", t1, "st1"+e.sfx, nil), 303)
	use := e.openUse(s)
	old := e.stamp(use)
	wantCode(t, "Stand", e.note(uid, use, u, "40"), 303)
	value := func() string {
		return e.str(`SELECT COALESCE((SELECT value::float8::text FROM tooling_use_values WHERE use_id = $1::uuid), '')`, use)
	}
	w := e.do("POST", "/werkzeuge/einsaetze/"+use+"/werte", uid, url.Values{"w_" + u: {"7"}, "stand": {old}})
	if !strings.Contains(w.Header().Get("Location"), "fehler=") || value() != "40" {
		t.Errorf("veraltetes Werteformular: %s, Wert %s", w.Header().Get("Location"), value())
	}
	w = e.change(uid, s, use, t2, "st2"+e.sfx, url.Values{"stand": {old}, "w_" + u: {"7"}})
	wantCode(t, "Wechsel mit altem Stand", w, 409)
	wantBody(t, "Wechsel mit altem Stand", w.Body.String(), []string{e.stamp(use)}, []string{`value="7"`})
	// auch mit ungültiger Eingabe kein Gemisch aus altem und neuem Stand
	w = e.change(uid, s, use, t2, "st3"+e.sfx, url.Values{"stand": {old}, "w_" + u: {"viel"}})
	wantCode(t, "alt und ungültig", w, 409)
	wantBody(t, "alt und ungültig", w.Body.String(), nil, []string{`value="viel"`})
	// Fehler führt zum betroffenen Schritt
	for step, more := range map[string]url.Values{"raus": {"warum": {"ausserplan"}}, "wann": {"at": {"2031-01-01T08:00"}}, "lauf": {"w_" + u: {"viel"}}, "rein": {"rein": {""}}} {
		w = e.change(uid, s, use, t2, "st4"+step+e.sfx, more)
		wantCode(t, step, w, 422)
		wantBody(t, step, w.Body.String(), []string{`data-tl-start="` + step + `"`}, nil)
	}
	wantCode(t, "Wechsel", e.change(uid, s, use, t2, "st5"+e.sfx, url.Values{"w_" + u: {"0.500"}}), 303)
	if value() != "0.5" {
		t.Errorf("0.500 gespeichert als %s", value())
	}
	// Schärfen: dieselbe Seite noch einmal abgesendet, mit neuer Einmal-Kennung
	last, lager := e.last(t1), e.shelf("TL ", e.dA)
	for i, code := range []int{303, 422} {
		f := url.Values{"ids": {t1}, "letzter_" + t1: {last}, "cost_" + t1: {"12,50"}, "storage_node_id": {lager}, "once": {"sh" + string(rune('a'+i)) + e.sfx}}
		wantCode(t, "geschärft", e.do("POST", "/werkzeuge/schaerfen", uid, f), code)
	}
	if n := e.str(`SELECT sharpen_count::text FROM tooling_items WHERE id = $1::uuid`, t1); n != "1" {
		t.Errorf("%s Schärfungen", n)
	}
	wantBody(t, "Schärfungen", e.get(uid, "/werkzeuge/"+t1+"?tab=sharpen"), []string{"Kosten gesamt", "12,50 €"}, nil)
	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+t1), []string{"0,5 h"}, nil)
}

// Wert 0 zählt als eingetragen; Werte zu einer entfernten Einheit werden abgelehnt, alte bleiben sichtbar.
func TestToolingUnitRemoved(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	tool := e.tool("Band eins ", e.dA, "")
	uid := e.newFrameUser("tlgone", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.edit@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(uid, s, "", tool, "ur1"+e.sfx, nil), 303)
	use := e.openUse(s)
	wantCode(t, "Stand", e.note(uid, use, u, "0"), 303)
	wantBody(t, "Null", e.get(uid, "/werkzeuge/"+tool), []string{"0 von 100 h"}, []string{"Stand unbekannt"})
	wantCode(t, "Stand", e.note(uid, use, u, "12"), 303)
	f := url.Values{"name": {"Band eins"}, "kind_id": {e.kind}, "department_id": {e.dA}, "every_" + u: {"50"}}
	wantCode(t, "Intervall", e.do("POST", "/werkzeuge/"+tool+"/edit", uid, f), 303)
	e.exec(`DELETE FROM tooling_kind_units WHERE kind_id = $1::uuid`, e.kind)
	if w := e.note(uid, use, u, "20"); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Errorf("Wert zu entfernter Einheit: %s", w.Header().Get("Location"))
	}
	wantCode(t, "Wechsel mit entfernter Einheit", e.change(uid, s, use, "", "ur2"+e.sfx, url.Values{"nichts": {"1"}, "w_" + u: {"20"}}), 422)
	wantCode(t, "unverändert", e.do("POST", "/werkzeuge/"+tool+"/edit", uid, f), 303)
	f.Set("every_"+u, "60")
	wantCode(t, "Intervall zu entfernter Einheit", e.do("POST", "/werkzeuge/"+tool+"/edit", uid, f), 422)
	wantCode(t, "Ausbau", e.change(uid, s, use, "", "ur3"+e.sfx, url.Values{"nichts": {"1"}}), 303)
	wantBody(t, "alter Wert", e.get(uid, "/werkzeuge/"+tool), []string{"12 h", "wird nicht mehr gezählt"}, nil)
}

// Zwischen Rechteprüfung und Buchung wechselt die Einsatzstelle die Anlage: nichts wird gebucht.
func TestToolingBasisChanged(t *testing.T) {
	e := newTLEnv(t)
	pB := e.site("TL-B", e.dB)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	booked := false
	err := e.h.toolingBook(e.ctx, nil, toolingBasis{places: []string{s}}, func() error {
		e.exec(`UPDATE tooling_places SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, s, pB)
		return nil
	}, func(pgx.Tx) error { booked = true; return nil })
	if !errors.Is(err, tooling.ErrStale) || booked {
		t.Errorf("gebucht %v, %v", booked, err)
	}
}

// Fremdes Werkzeug an der eigenen Stelle: auch Laufleistung und Intervall bleiben verborgen.
func TestToolingMaskedUsage(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(777)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	both := e.newFrameUser("tlmboth", "tooling.view", "tooling.change", "infrastructure.view")
	onlyA := e.newFrameUser("tlmonly", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(both, s, "", e.tool("Fremdes Werkzeug ", e.dB, ""), "mk"+e.sfx, nil), 303)
	wantCode(t, "Stand", e.note(both, e.openUse(s), u, "888"), 303)
	wantBody(t, "mit Sicht", e.get(both, "/werkzeuge/stellen/"+s), []string{"888 von 777 h"}, nil)
	wantBody(t, "CSV mit Sicht", e.do("GET", "/werkzeuge/stellen?export=csv", both, nil).Body.String(), []string{"888", "777"}, nil)
	pages := map[string]string{"CSV": e.do("GET", "/werkzeuge/stellen?export=csv", onlyA, nil).Body.String()}
	for _, path := range []string{"/werkzeuge/stellen", "/werkzeuge/stellen?zustand=faellig", "/werkzeuge/stellen/" + s, "/infrastructure/" + pA + "/werkzeuge"} {
		pages[path] = e.get(onlyA, path)
	}
	out, err := loadListToolingDue(e.h, e.req("GET", "/", onlyA, nil).Context(), onlyA, WidgetInstance{}, nil)
	e.must(err)
	pages["Widget"] = fmt.Sprint(out)
	// Ganze Zahlen: Namen aus früheren Läufen und die Uhr (Millisekunden) enthalten dieselben Ziffern mitten in längeren.
	nums := regexp.MustCompile(`\b(888|777)\b`)
	for what, body := range pages {
		if at := nums.FindStringIndex(body); at != nil {
			t.Errorf("%s verrät: …%s…", what, body[max(0, at[0]-120):min(len(body), at[1]+60)])
		}
	}
}

// Änderungsverlauf: Lagerorte anderer Abteilungen ohne Namen. Zahlen und Dubletten nur aus der eigenen Sicht.
func TestToolingForeignNames(t *testing.T) {
	e := newTLEnv(t)
	own, foreign := e.shelf("Regal eigen ", e.dA), e.shelf("Regal fremd ", e.dB)
	tool := e.tool("Band eins ", e.dA, own)
	all := e.newFrameUser("tlnall", "tooling.view", "tooling.edit", "stock.view")
	onlyA := e.newFrameUser("tlnonly", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	f := url.Values{"name": {"Band eins"}, "kind_id": {e.kind}, "department_id": {e.dA}, "storage_node_id": {foreign}}
	wantCode(t, "Umlagern", e.do("POST", "/werkzeuge/"+tool+"/edit", all, f), 303)
	history := func(uid string) string {
		w := httptest.NewRecorder()
		rt := chi.NewRouter()
		rt.Get("/records/history/{module}/{id}", e.h.RecordHistoryWeb)
		rt.ServeHTTP(w, e.req("GET", "/records/history/tooling/"+tool, uid, nil))
		return w.Body.String()
	}
	wantBody(t, "Verlauf mit Sicht", history(all), []string{"Regal fremd ", "Regal eigen "}, nil)
	wantBody(t, "Verlauf ohne Sicht", history(onlyA), []string{"Regal eigen "}, []string{"Regal fremd ", foreign})

	e.exec(`UPDATE tooling_items SET engraved_no = 'G77' WHERE id = $1::uuid`, e.tool("Band fremd ", e.dB, ""))
	wantBody(t, "Zahl je Art", e.get(onlyA, "/werkzeuge/einstellungen"), []string{"<b>Sägeband " + e.sfx + `</b> <span class="rec-sub">1 `}, nil)
	wantBody(t, "Zahl je Art, alle", e.get(all, "/werkzeuge/einstellungen"), []string{"<b>Sägeband " + e.sfx + `</b> <span class="rec-sub">2 `}, nil)
	row := url.Values{"name": {"Reihe"}, "kind_id": {e.kind}, "storage_node_id": {own}, "department_id": {e.dA}, "r_engraved": {"G77"}, "r_sharp": {""}, "r_state": {"stock"}, "r_place": {""}, "r_since": {""}}
	wantCode(t, "fremde Nummer verrät nichts", e.do("POST", "/werkzeuge/reihe", onlyA, row), 303)
}

// Ändern ohne Leserecht reicht für keine Seite.
func TestToolingChangeNeedsView(t *testing.T) {
	e := newTLEnv(t)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	tool := e.tool("Band eins ", e.dA, "")
	uid := e.newFrameUser("tlnoview", "tooling.change@"+e.dA, "tooling.edit@"+e.dA, "tooling.sharpen@"+e.dA, "tooling.retire@"+e.dA, "infrastructure.view@"+e.dA)
	for _, path := range []string{"/werkzeuge/wechsel", "/werkzeuge/wechsel?stelle=" + s, "/werkzeuge/neu", "/werkzeuge/reihe", "/werkzeuge/einstellungen", "/werkzeuge/schaerfen", "/werkzeuge/stellen", "/werkzeuge/" + tool} {
		wantCode(t, path, e.do("GET", path, uid, nil), 403)
	}
	if w := e.change(uid, s, "", tool, "nv"+e.sfx, nil); w.Code < 400 || e.status(tool) != "stock" {
		t.Errorf("Wechsel ohne Leserecht: %d", w.Code)
	}
	if w := e.step(uid, tool, "stumpf", nil); w.Code < 400 {
		t.Errorf("Schritt ohne Leserecht: %d", w.Code)
	}
}

// Stillgelegte Anlage: Akte und Einsatzstelle bleiben lesbar, das Werkzeug lässt sich ausbauen, gemeldet wird nichts.
func TestToolingInfraGone(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	uid := e.newFrameUser("tlgonei", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	stranger := e.newFrameUser("tlgones", "tooling.view@"+e.dB, "tooling.change@"+e.dB, "infrastructure.view@"+e.dB)
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, uid)
	wantCode(t, "Einbau", e.change(uid, s, "", t1, "ig1"+e.sfx, nil), 303)
	use := e.openUse(s)
	wantCode(t, "Stand", e.note(uid, use, u, "120"), 303)
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, pA)
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if m := e.messages(uid); m != "" {
		t.Errorf("Meldung zu stillgelegter Anlage: %s", m)
	}
	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+t1), []string{"stillgelegt"}, nil)
	wantBody(t, "Stelle", e.get(uid, "/werkzeuge/stellen/"+s), []string{"Die Anlage ist stillgelegt.", "/werkzeuge/wechsel?stelle="}, []string{"/infrastructure/" + pA + "?tab"})
	wantCode(t, "fremde Stelle", e.do("GET", "/werkzeuge/stellen/"+s, stranger, nil), 404)
	wantBody(t, "Assistent", e.get(uid, "/werkzeuge/wechsel?stelle="+s), []string{"nur noch ausbauen"}, []string{"Band zwei "})
	wantCode(t, "Einbau an stillgelegter Anlage", e.change(uid, s, use, t2, "ig2"+e.sfx, nil), 422)
	wantCode(t, "Ausbau", e.change(uid, s, use, "", "ig3"+e.sfx, url.Values{"nichts": {"1"}, "w_" + u: {"125"}}), 303)
	if e.status(t1) != "waiting" {
		t.Errorf("Zustand %s", e.status(t1))
	}
	wantBody(t, "leere Stelle nicht anbieten", e.get(uid, "/werkzeuge/wechsel"), nil, []string{"stelle=" + s})
}

// Mit nur einer Verbindung im Pool darf keine Buchung auf eine zweite warten.
func TestToolingOnePoolConnection(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s, field := e.place(pA, "Band "), e.counter(pA)
	lager := e.shelf("TL ", e.dA)
	t1, t2 := e.tool("Band eins ", e.dA, lager), e.tool("Band zwei ", e.dA, lager)
	uid := e.newFrameUser("tlpool", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.edit@"+e.dA, "tooling.sharpen@"+e.dA, "tooling.admin@"+e.dA, "infrastructure.view@"+e.dA)
	cfg := e.pool.Config()
	cfg.MaxConns, cfg.MinConns = 1, 0
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	old := e.h.db
	defer func() { e.h.db = old; one.Close() }()
	e.h.db = one
	post := func(what, path string, f url.Values, code int) {
		t.Helper()
		r := e.req("POST", path, uid, f)
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		w := httptest.NewRecorder()
		e.rt.ServeHTTP(w, r.WithContext(ctx))
		wantCode(t, what, w, code)
		if strings.Contains(w.Header().Get("Location"), "fehler=") {
			t.Errorf("%s: %s", what, w.Header().Get("Location"))
		}
	}
	post("Zähler", "/werkzeuge/stellen/"+s, url.Values{"infrastructure_id": {pA}, "kind_id": {e.kind}, "name": {"Band"}, "src_" + u: {field}}, 303)
	post("Stammdaten", "/werkzeuge/"+t1+"/edit", url.Values{"name": {"Band eins"}, "kind_id": {e.kind}, "department_id": {e.dA}, "storage_node_id": {lager}, "every_" + u: {"50"}, "every_days": {"30"}}, 303)
	post("Anlegen", "/werkzeuge", url.Values{"name": {"Neu"}, "kind_id": {e.kind}, "storage_node_id": {lager}, "department_id": {e.dA}, "start_value": {"5"}}, 303)
	post("Einbau", "/werkzeuge/wechsel", url.Values{"stelle": {s}, "einsatz": {""}, "rein": {t1}, "once": {"p1" + e.sfx}}, 303)
	use := e.openUse(s)
	post("Zwischenstand", "/werkzeuge/einsaetze/"+use+"/werte", url.Values{"w_" + u: {"60"}, "stand": {e.stamp(use)}}, 303)
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, uid)
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	e.must(e.h.runToolingAlerts(ctx, time.Now()))
	if m := e.messages(uid); !strings.Contains(m, "Werkzeugwechsel fällig") {
		t.Errorf("Meldung: %s", m)
	}
	post("Wechsel", "/werkzeuge/wechsel", url.Values{"stelle": {s}, "einsatz": {use}, "stand": {e.stamp(use)}, "rein": {t2}, "ziel": {"waiting"}, "warum": {"plan"}, "storage_node_id": {lager}, "w_" + u: {"61"}, "once": {"p2" + e.sfx}}, 303)
	post("Schärfen", "/werkzeuge/schaerfen", url.Values{"ids": {t1}, "letzter_" + t1: {e.last(t1)}, "storage_node_id": {lager}, "once": {"p3" + e.sfx}}, 303)
	post("Zurücknehmen", "/werkzeuge/"+t1+"/zurueck", url.Values{"event": {e.last(t1)}, "note": {"Irrtum"}}, 303)
}

// Ein Ladefehler liefert keine leere Datei mit „200“.
func TestToolingCSVError(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("tlcsv", "tooling.view", "infrastructure.view")
	e.exec(`ALTER TABLE tooling_kinds RENAME COLUMN sharpenable TO tl_weg`)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `ALTER TABLE tooling_kinds RENAME COLUMN tl_weg TO sharpenable`)
	})
	wantCode(t, "Werkzeuge", e.do("GET", "/werkzeuge?export=csv", uid, nil), 500)
	e.exec(`ALTER TABLE tooling_kinds RENAME COLUMN tl_weg TO sharpenable`)
	e.exec(`ALTER TABLE tooling_places RENAME COLUMN notes TO tl_weg`)
	w := e.do("GET", "/werkzeuge/stellen?export=csv", uid, nil)
	e.exec(`ALTER TABLE tooling_places RENAME COLUMN tl_weg TO notes`)
	wantCode(t, "Einsatzstellen", w, 500)
}

// „Letzte Werkzeugwechsel“: Ein neuer Ausbau steht vor einem jüngeren Einbau von gestern.
func TestToolingChangesOrder(t *testing.T) {
	e := newTLEnv(t)
	pA := e.site("TL-A", e.dA)
	s1, s2 := e.place(pA, "Stelle eins "), e.place(pA, "Stelle zwei ")
	uid := e.newFrameUser("tlorder", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau eins", e.change(uid, s1, "", e.tool("Alt ", e.dA, ""), "o1"+e.sfx, url.Values{"at": {"2026-01-05T08:00"}}), 303)
	wantCode(t, "Einbau zwei", e.change(uid, s2, "", e.tool("Jung ", e.dA, ""), "o2"+e.sfx, url.Values{"at": {"2026-02-05T08:00"}}), 303)
	wantCode(t, "Ausbau zwei", e.change(uid, s2, e.openUse(s2), "", "o3"+e.sfx, url.Values{"nichts": {"1"}, "at": {"2026-02-06T08:00"}}), 303)
	wantCode(t, "Ausbau eins", e.change(uid, s1, e.openUse(s1), "", "o4"+e.sfx, url.Values{"nichts": {"1"}, "at": {"2026-03-05T08:00"}}), 303)
	out, err := loadListToolingChanges(e.h, e.req("GET", "/", uid, nil).Context(), uid, WidgetInstance{}, nil)
	e.must(err)
	text := fmt.Sprint(out)
	if a, b := strings.Index(text, "Stelle eins "), strings.Index(text, "Stelle zwei "); a < 0 || b < 0 || a > b {
		t.Errorf("Reihenfolge: %s", text)
	}
}

func TestToolingDueWidget(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	own := e.newFrameUser("tlwown", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	other := e.newFrameUser("tlwother", "tooling.view@"+e.dB, "infrastructure.view@"+e.dB)
	none := e.newFrameUser("tlwnone", "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(own, s, "", e.tool("Band eins ", e.dA, ""), "w1"+e.sfx, nil), 303)
	wantCode(t, "Stand", e.note(own, e.openUse(s), u, "110"), 303)
	list := func(uid string) string {
		ctx := e.req("GET", "/", uid, nil).Context()
		out, err := loadListToolingDue(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := out.([]listItem)
		text := ""
		for _, it := range items {
			text += it.Title + "|" + it.Sub + "|" + it.Badge + "\n"
		}
		return text
	}
	wantBody(t, "Widget", list(own), []string{"TL-A", "110 von 100 h", "Wechsel fällig"}, nil)
	for _, uid := range []string{other, none} {
		wantBody(t, "Widget fremd", list(uid), nil, []string{"TL-A"})
	}
}

// whileHeld führt req aus, während hold in einer offenen Transaktion steht: erst wenn req wartet (oder fertig ist),
// wird sie abgeschlossen. So liegt die Änderung sicher zwischen Rechteprüfung und Buchung.
func (e *tlEnv) whileHeld(req func(), hold ...string) {
	e.t.Helper()
	e.whileHeldTx(req, func(tx pgx.Tx) error {
		for _, q := range hold {
			if _, err := tx.Exec(e.ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *tlEnv) whileHeldTx(req func(), hold func(pgx.Tx) error) {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach dem Commit ohne Wirkung
	e.must(hold(tx))
	var pid int32
	e.must(tx.QueryRow(e.ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	done := make(chan struct{})
	go func() { defer close(done); req() }()
	for range 200 {
		var waits bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&waits))
		if waits {
			break
		}
		select {
		case <-done:
			waits = true
		case <-time.After(25 * time.Millisecond):
		}
		if waits {
			break
		}
	}
	e.must(tx.Commit(e.ctx))
	<-done
}

// „Stand fehlt“ wird unabhängig von der Fälligkeit gemeldet und gezeigt.
func TestToolingMissingBesideDue(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	resp := e.newFrameUser("tlmiss", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, resp)
	wantCode(t, "Einbau", e.change(resp, s, "", e.tool("Band eins ", e.dA, ""), "mi"+e.sfx, url.Values{"at": {"2026-01-05T08:00"}}), 303)
	for _, x := range [][2]string{{"95", "bald fällig"}, {"110", "Wechsel fällig"}} {
		level := x[1]
		wantCode(t, "Stand", e.note(resp, e.openUse(s), u, x[0]), 303)
		e.exec(`UPDATE tooling_use_values SET noted_at = now() - interval '9 days' WHERE use_id = $1::uuid`, e.openUse(s))
		wantBody(t, "Stelle", e.get(resp, "/werkzeuge/stellen/"+s), []string{level, "Stand fehlt"}, nil)
	}
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if m := e.messages(resp); strings.Count(m, "Werkzeugwechsel fällig") != 1 || strings.Count(m, "Laufleistung fehlt") != 1 {
		t.Errorf("Meldungen: %s", m)
	}
}

// Nur eine offene Aufgabe ersetzt die Meldung.
func TestToolingClosedTaskDoesNotSilence(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s := e.place(pA, "Band ")
	resp := e.newFrameUser("tlclosed", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, resp)
	e.exec(`UPDATE tooling_kinds SET make_task = true WHERE id = $1::uuid`, e.kind)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE infrastructure_id = $1::uuid`, pA)
	})
	wantCode(t, "Einbau", e.change(resp, s, "", e.tool("Band eins ", e.dA, ""), "ct"+e.sfx, nil), 303)
	wantCode(t, "Stand", e.note(resp, e.openUse(s), u, "110"), 303)
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if m := e.messages(resp); m != "" {
		t.Fatalf("Meldung trotz offener Aufgabe: %s", m)
	}
	e.exec(`UPDATE tasks SET status = 'resolved', resolved_at = now() WHERE infrastructure_id = $1::uuid`, pA)
	e.must(e.h.runToolingAlerts(e.ctx, time.Now()))
	if m := e.messages(resp); strings.Count(m, "Werkzeugwechsel fällig") != 1 {
		t.Errorf("Aufgabe erledigt, Wechsel offen: %s", m)
	}
}

// Eigenes Werkzeug an einer fremden Anlage: Wann, wer, Bemerkung, Einzelwerte und Zähler bleiben dort; die Akte sagt nur,
// dass es bei einer anderen Abteilung war.
func TestToolingHiddenPlace(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(500)
	pB := e.site("TL-B", e.dB)
	s, field := e.place(pB, "Band B "), e.counter(pB)
	e.exec(`INSERT INTO tooling_place_sources (place_id, unit_id, field_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`, s, u, field)
	tool := e.tool("Werkzeug A ", e.dA, "")
	both := e.newFrameUser("tlhboth", "tooling.view", "tooling.change", "infrastructure.view")
	onlyA := e.newFrameUser("tlhonly", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	e.exec(`UPDATE users SET first_name = 'Geheim', last_name = 'Wechsler' WHERE id = $1::uuid`, both)
	mount := func(at, once string) {
		wantCode(t, "Einbau", e.change(both, s, "", tool, once+e.sfx, url.Values{"at": {at}, "note": {"Notiz intern"}}), 303)
	}
	mount("2026-01-05T08:00", "h1")
	wantCode(t, "Ausbau", e.change(both, s, e.openUse(s), "", "h2"+e.sfx, url.Values{"nichts": {"1"}, "at": {"2026-01-07T09:00"}, "ziel": {"stock"}, "storage_node_id": {e.shelf("TL ", e.dA)},
		"note": {"Notiz intern"}, "w_" + u: {"333"}}), 303)
	mount("2026-01-09T10:00", "h3")
	e.reading(pB, field, "2026-01-10 08:00+01", "1000")
	e.reading(pB, field, "2026-01-20 08:00+01", "1077")
	wantCode(t, "Zwischenstand", e.note(both, e.openUse(s), u, "44"), 303)
	// Die Gesamtleistung gehört zum Werkzeug und bleibt sichtbar; mit dem Stand vor dem PDH unterscheidet sie sich vom Einzelwert.
	e.exec(`INSERT INTO tooling_item_units (item_id, unit_id, start_value) VALUES ($1::uuid, $2::uuid, 1100)`, tool, u)
	secret := []string{"05.01.2026", "07.01.2026", "09.01.2026", "Geheim", "Notiz intern", "333 h", "44 h", "laut Zähler", "Band B ", "TL-B", "einsatz=" + e.openUse(s)}
	pages := map[string]string{"CSV": e.do("GET", "/werkzeuge?export=csv&art="+e.kind, onlyA, nil).Body.String()}
	for _, path := range []string{"/werkzeuge/" + tool, "/werkzeuge/" + tool + "?tab=uses", "/werkzeuge/" + tool + "?tab=uses&einsatz=" + e.openUse(s), "/werkzeuge?liste=1&art=" + e.kind} {
		pages[path] = e.get(onlyA, path)
	}
	for what, body := range pages {
		wantBody(t, what, body, []string{"Werkzeug A "}, secret)
	}
	wantBody(t, "Summe", pages["/werkzeuge/"+tool], []string{"1433 h"}, []string{"1477"})
	wantBody(t, "Hinweis", pages["/werkzeuge/"+tool+"?tab=uses"], []string{movesForeign}, nil)
	wantBody(t, "Verlauf", pages["/werkzeuge/"+tool], []string{"Eingebaut", "Ausgebaut", movesForeign}, nil)
	wantBody(t, "mit Sicht", e.get(both, "/werkzeuge/"+tool+"?tab=uses"), []string{"05.01.2026", "Geheim", "Notiz intern", "333 h", "44 h"}, nil)
}

// Das Werkzeug wechselt die Abteilung, während das Löschen auf die Sperre wartet: nichts wird gelöscht.
func TestToolingDeleteRechecksRight(t *testing.T) {
	e := newTLEnv(t)
	tool := e.tool("Band eins ", e.dA, "")
	admin := e.newFrameUser("tldel", "tooling.view@"+e.dA, "tooling.admin@"+e.dA)
	e.whileHeld(func() { e.do("POST", "/werkzeuge/"+tool+"/delete", admin, url.Values{}) },
		`UPDATE tooling_items SET department_id = '`+e.dB+`' WHERE id = '`+tool+`'`)
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_items WHERE id = $1::uuid`, tool); n != "1" {
		t.Error("Werkzeug einer fremden Abteilung gelöscht")
	}
}

// Die Anlage wird stillgelegt oder umgehängt, während die Einsatzstelle angelegt wird: nichts wird angelegt.
func TestToolingPlaceCreateLocksInfra(t *testing.T) {
	e := newTLEnv(t)
	uid := e.newFrameUser("tlpc", "tooling.view@"+e.dA, "tooling.edit@"+e.dA, "infrastructure.view@"+e.dA)
	for _, set := range []string{`active = false`, `department_id = '` + e.dB + `'`} {
		pA := e.site("TL-A", e.dA)
		var w *httptest.ResponseRecorder
		e.whileHeld(func() {
			w = e.do("POST", "/werkzeuge/stellen", uid, url.Values{"infrastructure_id": {pA}, "kind_id": {e.kind}, "name": {"Neu " + e.sfx}})
		}, `UPDATE infrastructure SET `+set+` WHERE id = '`+pA+`'`)
		if n := e.str(`SELECT COUNT(*)::text FROM tooling_places WHERE infrastructure_id = $1::uuid`, pA); w.Code != 422 || n != "0" {
			t.Errorf("%s: %d, %s Einsatzstellen", set, w.Code, n)
		}
	}
}

// Während gebucht wird, lassen sich Anlage und Lagerort (samt übergeordneten) nicht umhängen.
func TestToolingBasisLocksPlaces(t *testing.T) {
	e := newTLEnv(t)
	top := e.site("TL-oben", e.dA)
	infra := e.site("TL-unten", "")
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, infra, top)
	hall, shelf := e.shelf("TL Halle ", e.dA), e.shelf("TL Fach ", e.dA)
	e.exec(`UPDATE storage_nodes SET parent_id = $2::uuid, department_id = NULL WHERE id = $1::uuid`, shelf, hall)
	s, tool := e.place(infra, "Band "), e.tool("Band eins ", e.dA, shelf)
	e.must(e.h.toolingBook(e.ctx, nil, toolingBasis{places: []string{s}, items: []string{tool}}, func() error { return nil }, func(pgx.Tx) error {
		for table, ids := range map[string][]string{"infrastructure": {infra, top}, "storage_nodes": {shelf, hall}} {
			for _, id := range ids {
				err := pgx.BeginFunc(e.ctx, e.pool, func(tx pgx.Tx) error {
					if _, err := tx.Exec(e.ctx, `SET LOCAL lock_timeout = '200ms'`); err != nil {
						return err
					}
					_, err := tx.Exec(e.ctx, `UPDATE `+table+` SET department_id = $2::uuid WHERE id = $1::uuid`, id, e.dB)
					return err
				})
				if err == nil {
					t.Errorf("%s %s ließ sich während der Buchung umhängen", table, id)
				}
			}
		}
		return nil
	}))
}

// Die Anlage geht an eine andere Abteilung oder die Person wird gesperrt, nachdem die Empfänger feststehen: keine Meldung.
func TestToolingAlertRechecksReceivers(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	for i, what := range []string{"Anlage", "Person"} {
		pA := e.site("TL-A", e.dA)
		s := e.place(pA, "Band ")
		resp := e.newFrameUser("tlrc"+what, "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
		e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, resp)
		wantCode(t, "Einbau", e.change(resp, s, "", e.tool("Band eins ", e.dA, ""), fmt.Sprint("rc", i, e.sfx), nil), 303)
		wantCode(t, "Stand", e.note(resp, e.openUse(s), u, "110"), 303)
		hold := `UPDATE infrastructure SET department_id = '` + e.dB + `' WHERE id = '` + pA + `'`
		if what == "Person" {
			hold = `UPDATE users SET active = false WHERE id = '` + resp + `'`
		}
		e.whileHeld(func() { _ = e.h.runToolingAlerts(e.ctx, time.Now()) }, `SELECT 1 FROM tooling_uses WHERE id = '`+e.openUse(s)+`' FOR UPDATE`, hold)
		if m := e.messages(resp); m != "" {
			t.Errorf("%s geändert, trotzdem gemeldet: %s", what, m)
		}
	}
}

// Dieselbe eingravierte Nummer gleichzeitig erfasst: genau eine Reihe wird gespeichert.
func TestToolingEngravedConcurrent(t *testing.T) {
	e := newTLEnv(t)
	lager := e.shelf("TL ", e.dA)
	uid := e.newFrameUser("tlengr", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			codes[i] = e.do("POST", "/werkzeuge/reihe", uid, url.Values{"name": {"Reihe"}, "kind_id": {e.kind}, "storage_node_id": {lager}, "department_id": {e.dA},
				"r_engraved": {"R-9", fmt.Sprint("R-1", i)}, "r_sharp": {"", ""}, "r_state": {"stock", "stock"}, "r_place": {"", ""}, "r_since": {"", ""}, "once": {fmt.Sprint("eg", i, e.sfx)}}).Code
		})
	}
	wg.Wait()
	if got := e.str(`SELECT COUNT(*)::text FROM tooling_items WHERE kind_id = $1::uuid AND engraved_no = 'R-9'`, e.kind); got != "1" {
		t.Errorf("%s Werkzeuge mit derselben Nummer (%v)", got, codes)
	}
}

// Mehr Werkzeuge als die Ladegrenze: Seite mit Hinweis, gefilterte Liste und CSV sind vollständig.
func TestToolingLoadLimit(t *testing.T) {
	e := newTLEnv(t)
	e.tool("Aal ", e.dA, "")
	e.tool("Zander ", e.dA, "")
	uid := e.newFrameUser("tllimit", "tooling.view@"+e.dA)
	old := toolingLoadLimit
	toolingLoadLimit = 1
	defer func() { toolingLoadLimit = old }()
	const hint = "Es gibt mehr als 1 Werkzeuge"
	wantBody(t, "CSV", e.do("GET", "/werkzeuge?export=csv", uid, nil).Body.String(), []string{"Aal " + e.sfx, "Zander " + e.sfx}, nil)
	wantBody(t, "Liste", e.get(uid, "/werkzeuge?liste=1"), []string{hint}, nil)
	wantBody(t, "gefiltert", e.get(uid, "/werkzeuge?liste=1&q=Zander"), []string{"Zander " + e.sfx}, []string{hint})
}
