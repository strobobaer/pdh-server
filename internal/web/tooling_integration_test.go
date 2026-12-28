//go:build integration

// Werkzeugarchiv: Sicht und Rechte je Abteilung, Wechsel über die Oberfläche (veralteter Stand, gleichzeitig,
// doppelt abgesendet), Reihenerfassung und Einstellungen. Alle Aufrufe laufen über die Wege samt Rechteprüfung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Tooling ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

type tlEnv struct {
	*srEnv
	kind string
	rt   http.Handler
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
	id := e.id(`INSERT INTO storage_nodes (name, type, department_id, created_by) VALUES ($1 || $2::text, 'regal', $3::uuid, $4::uuid) RETURNING id::text`, name, e.sfx, dept, e.srEnv.person("tlshelf"))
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
	return e.str(`SELECT COALESCE((SELECT id::text FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL), '')`, place)
}

func (e *tlEnv) change(uid, place, use, in, once string, more url.Values) *httptest.ResponseRecorder {
	f := url.Values{"stelle": {place}, "einsatz": {use}, "rein": {in}, "ziel": {"waiting"}, "warum": {"plan"}, "once": {once}}
	for k, v := range more {
		f[k] = v
	}
	return e.do("POST", "/werkzeuge/wechsel", uid, f)
}

func wantCode(t *testing.T, what string, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("%s: %d, erwartet %d: %s", what, w.Code, code, w.Body.String())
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
	for path, want := range map[string]string{"/stumpf": permToolingSharpen, "/edit": permToolingEdit, "/delete": permToolingAdmin, "/ausmustern": permToolingRetire, "/vorschlag": permToolingChange} {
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
	w := e.change(uid, s, "", t2, "c2"+e.sfx, nil)
	wantCode(t, "veraltet", w, 409)
	wantBody(t, "veraltet", w.Body.String(), []string{"Inzwischen hat jemand anderes gebucht", "Band eins ", e.openUse(s)}, nil)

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
	wantCode(t, "ausmustern", e.do("POST", "/werkzeuge/"+t1+"/ausmustern", boss, url.Values{"reason_id": {retire}}), 303)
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
	field := e.id(`INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1::uuid, 'TL Stundenzähler', 'number') RETURNING id::text`, set)
	e.exec(`INSERT INTO field_measures (field_id, kind) VALUES ($1::uuid, 'counter')`, field)
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, infra, set)
	return field
}

func (e *tlEnv) messages(uid string) string {
	return e.str(`SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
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
		return e.do("POST", "/werkzeuge/einsaetze/"+use+"/werte", who, url.Values{"w_" + u: {v}})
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
	for at, v := range map[string]string{"2026-01-04 08:00+01": "1000", "2026-01-20 08:00+01": "1042"} {
		e.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at) VALUES ($1::uuid, $2::uuid, $3::text, $3::text::numeric, $4::text::timestamptz)`, pA, field, v, at)
	}
	wantBody(t, "Vorschlag", e.get(uid, "/werkzeuge/wechsel?stelle="+s), []string{"Vorschlag laut Zähler", `data-value="42"`}, []string{`value="42"  data-tl-unit`})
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
		wantCode(t, "Stand", e.do("POST", "/werkzeuge/einsaetze/"+use+"/werte", resp, url.Values{"w_" + u: {v}}), 303)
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
	// Wer die Anlage nicht sieht, bekommt auch als Zuständiger nichts
	e.exec(`UPDATE tooling_places SET responsible_to = $2::uuid WHERE id = $1::uuid`, s, blind)
	use = e.openUse(s)
	value("150")
	run()
	if m := e.messages(blind); m != "" {
		t.Errorf("Meldung ohne Sicht: %s", m)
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
	wantCode(t, "Stand", e.do("POST", "/werkzeuge/einsaetze/"+e.openUse(s)+"/werte", own, url.Values{"w_" + u: {"110"}}), 303)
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
