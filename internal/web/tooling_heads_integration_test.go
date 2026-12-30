//go:build integration

// Werkzeugarchiv: Kopf, Messersatz und lose Messer über die Oberfläche.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ToolingHead ./internal/web/
package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// tlHeads: ein Kopf mit Einsatzstelle und ein Satz (vier Messer) der Abteilung A; Messer sind von der Art aus tlParts.
type tlHeads struct {
	*tlParts
	headKind, station, head, set string
}

func newTLHeads(t *testing.T) *tlHeads {
	e := &tlHeads{tlParts: newTLParts(t)}
	bg := context.Background()
	e.headKind = e.id(`INSERT INTO tooling_kinds (name, build, insert_kind_id) VALUES ('Zerspaner ' || $1, 'head', $2::uuid) RETURNING id::text`, e.sfx, e.kind)
	e.station = e.id(`INSERT INTO tooling_places (infrastructure_id, name, kind_id) VALUES ($1::uuid, 'Spindel ' || $2::text, $3::uuid) RETURNING id::text`, e.infra, e.sfx, e.headKind)
	t.Cleanup(func() {
		kinds := []string{e.kind, e.headKind}
		for _, q := range []string{
			`DELETE FROM tooling_stock_moves WHERE item_event_id IN (SELECT id FROM tooling_events WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id = ANY($1::uuid[])))`,
			`DELETE FROM tooling_stock_moves WHERE event_id IN (SELECT id FROM tooling_part_events WHERE head_id IN (SELECT id FROM tooling_items WHERE kind_id = ANY($1::uuid[])))`,
			`DELETE FROM tooling_part_events WHERE head_id IN (SELECT id FROM tooling_items WHERE kind_id = ANY($1::uuid[]))`,
			`DELETE FROM tooling_head_parts WHERE head_id IN (SELECT id FROM tooling_items WHERE kind_id = ANY($1::uuid[]))`,
			`DELETE FROM tooling_events WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id = ANY($1::uuid[]))`,
			`DELETE FROM tooling_uses WHERE parent_use_id IS NOT NULL AND place_id IN (SELECT id FROM tooling_places WHERE kind_id = ANY($1::uuid[]))`,
			`DELETE FROM tooling_uses WHERE place_id IN (SELECT id FROM tooling_places WHERE kind_id = ANY($1::uuid[]))`,
			`UPDATE tooling_items SET parent_id = NULL WHERE kind_id = ANY($1::uuid[])`,
			`DELETE FROM tooling_items WHERE kind_id = ANY($1::uuid[])`,
			`DELETE FROM tooling_places WHERE kind_id = ANY($1::uuid[]) AND name LIKE 'Spindel %'`,
			`DELETE FROM tooling_kinds WHERE id = ANY($1::uuid[]) AND build = 'head'`,
		} {
			if _, err := e.pool.Exec(bg, q, kinds); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
	})
	e.head = e.create("Kopf ", url.Values{"kind_id": {e.headKind}, "pieces": {"4"}})
	e.set = e.create("Satz ", url.Values{"build": {"set"}, "pieces": {"4"}})
	return e
}

// create legt über „Neues Werkzeug“ an.
func (e *tlHeads) create(name string, more url.Values) string {
	e.t.Helper()
	f := url.Values{"once": {newBookOnce()}, "name": {name + e.sfx}, "kind_id": {e.kind}, "storage_node_id": {e.sharp}}
	for k, v := range more {
		f[k] = v
	}
	answer(e.t, "anlegen "+name, e.do("POST", toolingURL, e.full, f), true)
	return e.str(`SELECT id::text FROM tooling_items WHERE name = $1`, name+e.sfx)
}

// inside: Felder zum laufenden Einsatz der Messer, wie sie das Formular mitschickt.
func (e *tlHeads) inside(head string) url.Values {
	f := url.Values{}
	if use := e.str(`SELECT COALESCE((SELECT c.id::text FROM tooling_uses c JOIN tooling_uses u ON u.id = c.parent_use_id WHERE u.item_id = $1::uuid AND c.ended_at IS NULL AND c.voided_at IS NULL), '')`, head); use != "" {
		f.Set("messer_einsatz", use)
		f.Set("messer_stand", e.stamp(use))
	}
	return f
}

func (e *tlHeads) knives(uid string, more url.Values) *httptest.ResponseRecorder {
	f := e.inside(e.head)
	f.Set("once", newBookOnce())
	for k, v := range more {
		f[k] = v
	}
	return e.step(uid, e.head, "messer", f)
}

func (e *tlHeads) swap(in string, more url.Values) *httptest.ResponseRecorder {
	f := e.inside(e.head)
	for k, v := range more {
		f[k] = v
	}
	if in == "" {
		f.Set("nichts", "1")
	}
	return e.change(e.full, e.station, e.openUse(e.station), in, newBookOnce(), f)
}

func TestToolingHeadSetWeb(t *testing.T) {
	e := newTLHeads(t)
	unit := e.hours(100)
	e.exec(`INSERT INTO tooling_kind_units (kind_id, unit_id, main) SELECT $1::uuid, unit_id, main FROM tooling_kind_units WHERE kind_id = $2::uuid ON CONFLICT DO NOTHING`, e.headKind, e.kind)
	head, set := toolingURL+"/"+e.head, toolingURL+"/"+e.set
	if b := e.str(`SELECT string_agg(build || pieces, ',' ORDER BY build) FROM tooling_items WHERE id = ANY($1::uuid[])`, []string{e.head, e.set}); b != "head4,set4" {
		t.Fatalf("Ausführung: %s", b)
	}
	setNo := e.str(`SELECT number FROM tooling_items WHERE id = $1::uuid`, e.set)
	headNo := e.str(`SELECT number FROM tooling_items WHERE id = $1::uuid`, e.head)

	wantBody(t, "leerer Kopf", e.get(e.full, head), []string{"Der Kopf ist leer.", "Messer einsetzen"}, nil)
	form := e.get(e.full, head+"?aktion=messer")
	wantBody(t, "Auswahl der Messer", form, []string{`action="` + head + `/messer"`, setNo, e.pick(e.partA, e.sharp), `name="in_qty"`}, []string{`name="warum"`, "Messer-B", headNo + "</b> "})
	answer(t, "nichts gewählt", e.knives(e.full, nil), false)
	wantCode(t, "fremde Person", e.knives(e.foreignUser, url.Values{"rein": {e.set}}), 403)
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)

	wantBody(t, "Kopf mit Satz", e.get(e.full, head), []string{setNo, set, "Messer tauschen", "Messertausche: <b>0</b>"}, []string{"Der Kopf ist leer."})
	wantBody(t, "Satz im Kopf", e.get(e.full, set), []string{"im Kopf " + headNo, head, "Dieser Schritt gehört zu einem Kopf. Bitte ihn dort zurücknehmen."}, []string{`href="` + set + `?aktion=zurueck`})
	wantBody(t, "Liste", e.get(e.full, toolingURL+"?liste=1"), []string{"im Kopf " + headNo}, nil)
	answer(t, "Satz im Kopf ausmustern", e.step(e.full, e.set, "vorschlag", url.Values{"once": {newBookOnce()}, "reason_id": {e.reason("retire")}}), false)

	page := e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station)
	wantBody(t, "Kopf zum Einbau", page, []string{`value="` + e.head + `"`, setNo}, []string{`value="` + e.set + `"`, "data-tl-blunt"})
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	wantBody(t, "Einsatzstelle", e.get(e.full, "/werkzeuge/stellen/"+e.station), []string{headNo, setNo, "Laufleistung der Messer"}, nil)
	wantBody(t, "Einsatzstellen", e.get(e.full, "/werkzeuge/stellen"), []string{setNo}, nil)
	wantBody(t, "Anlage", e.get(e.full, "/infrastructure/"+e.infra+"/werkzeuge"), []string{setNo}, nil)
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL`, e.station); n != "2" {
		t.Fatalf("Einsätze: %s", n)
	}
	page = e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station)
	wantBody(t, "Ausbau", page, []string{`name="messer_einsatz"`, `name="messer_scharf"`, `name="w_` + unit + `"`, `name="w_m_` + unit + `"`, `data-tl-suggest="m_` + unit + `"`}, []string{`value="propose"`, `value="retire"`})
	w := e.do("GET", "/werkzeuge/wechsel/vorschlag?stelle="+e.station, e.full, nil)
	wantBody(t, "Vorschlag", w.Body.String(), []string{`"m_` + unit + `"`, `"` + unit + `"`}, nil)

	// Messertausch am eingebauten Kopf: Laufleistung geht an den alten Satz, der Kopf läuft weiter
	second := e.create("Zweitsatz ", url.Values{"build": {"set"}, "pieces": {"4"}})
	old := e.inside(e.head)
	tooFew := url.Values{"rein": {second}, "ziel": {"waiting"}, "messer_einsatz": {""}, "messer_stand": {""}}
	answer(t, "ohne Stand der Messer", e.knives(e.full, tooFew), false)
	answer(t, "ohne Grund", e.knives(e.full, url.Values{"rein": {second}, "ziel": {"waiting"}, "warum": {"ausserplan"}}), false)
	answer(t, "tauschen", e.knives(e.full, url.Values{"rein": {second}, "ziel": {"waiting"}, "warum": {"plan"}, "w_m_" + unit: {"80"}}), true)
	run := func(item string) string {
		return e.str(`SELECT COALESCE(SUM(v.value), 0)::float8::text FROM tooling_use_values v JOIN tooling_uses u ON u.id = v.use_id WHERE u.item_id = $1::uuid`, item)
	}
	if run(e.set) != "80" || run(e.head) != "0" || e.status(e.set) != "waiting" || e.status(e.head) != "in_use" {
		t.Fatalf("Tausch: Satz %s h (%s), Kopf %s h (%s)", run(e.set), e.status(e.set), run(e.head), e.status(e.head))
	}
	answer(t, "alter Stand", e.knives(e.full, old), false)
	hist := e.get(e.full, head)
	wantBody(t, "Verlauf", hist, []string{"Messer getauscht", "heraus: " + setNo, "hinein: ", "Messertausche: <b>1</b>"}, nil)
	wantBody(t, "Einsätze des Kopfs", e.get(e.full, head+"?tab=uses"), []string{"Messer in diesem Kopf", "Zweitsatz ", "Messertausche"}, nil)
	wantBody(t, "Zahl an der Einsatzstelle", e.get(e.full, "/werkzeuge/stellen/"+e.station), []string{"Messertausche"}, nil)

	// zurücknehmen nur am Kopf, beides zusammen; danach wieder tauschen
	answer(t, "am Satz zurücknehmen", e.step(e.full, e.set, "zurueck", url.Values{"event": {e.last(e.set)}, "note": {"x"}}), false)
	answer(t, "am Kopf zurücknehmen", e.step(e.full, e.head, "zurueck", url.Values{"event": {e.last(e.head)}, "note": {"vertippt"}}), true)
	if got := e.str(`SELECT parent_id::text FROM tooling_items WHERE id = $1::uuid`, e.set); got != e.head || e.status(e.set) != "in_use" || e.status(second) != "stock" {
		t.Fatalf("zurückgenommen: %s, %s, %s", got, e.status(e.set), e.status(second))
	}

	// Ausbau samt Inhalt
	wantCode(t, "Ausbau ohne Stand der Messer", e.swap("", url.Values{"ziel": {"stock"}, "messer_einsatz": {""}}), 409)
	w = e.swap("", url.Values{"ziel": {"stock"}, "w_" + unit: {"30"}, "w_m_" + unit: {"25"}})
	wantCode(t, "Ausbau", w, 303)
	if run(e.set) != "25" || run(e.head) != "30" || e.status(e.head) != "stock" || e.status(e.set) != "waiting" {
		t.Fatalf("Ausbau: Satz %s (%s), Kopf %s (%s)", run(e.set), e.status(e.set), run(e.head), e.status(e.head))
	}
	wantBody(t, "Ergebnis", e.get(e.full, w.Header().Get("Location")), []string{"Messer im ausgebauten Kopf", setNo}, nil)
	wantBody(t, "stumpf", e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station), []string{"data-tl-blunt", "stumpf, bitte erst tauschen"}, nil)
	wantCode(t, "mit stumpfen Messern einbauen", e.swap(e.head, nil), 422)
	list, err := loadListToolingHeads(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
	e.must(err)
	if l := list.([]listItem); len(l) != 1 || l[0].Badge != "Messer stumpf" {
		t.Errorf("Widget: %+v", l)
	}
	if list, err = loadListToolingHeads(e.h, e.req("GET", "/", e.foreignUser, nil).Context(), e.foreignUser, WidgetInstance{}, nil); err != nil || len(list.([]listItem)) != 0 {
		t.Errorf("Widget fremd: %+v %v", list, err)
	}
	// Schärfen-Seite: der wartende Satz steht mit seinem Kopf da und geht nicht in einen Auftrag oder Versand
	wantBody(t, "Schärfen", e.get(e.full, toolingSharpenURL), []string{setNo, "im Kopf " + headNo, "gehen nicht in einen Auftrag oder Versand"}, nil)
	w = e.do("POST", toolingSharpenURL, e.full, url.Values{"once": {newBookOnce()}, "aktion": {"auftrag"}, "ids": {e.set}, "letzter_" + e.set: {e.last(e.set)}})
	if w.Code != 422 || !strings.Contains(w.Body.String(), "Die Messer stecken in einem Kopf.") {
		t.Errorf("Satz im Kopf im Schärfauftrag: %d", w.Code)
	}
	// Etikett von Kopf und Satz
	wantBody(t, "Etiketten", e.get(e.full, toolingLabelsURL+"?werkzeug="+e.head+"&werkzeug="+e.set), []string{headNo, setNo}, nil)
	// im Kopf geschärft: Er lässt sich wieder einbauen
	answer(t, "im Kopf geschärft", e.step(e.full, e.set, "geschaerft", url.Values{"once": {newBookOnce()}}), true)
	wantCode(t, "wieder einbauen", e.swap(e.head, nil), 303)
	answer(t, "Kopf mit Messern löschen", e.do("POST", head+"/delete", e.newFrameUser("ktadm", "tooling.view@"+e.dA, "tooling.admin@"+e.dA), url.Values{}), false)
}

func (e *tlHeads) reason(use string) string {
	return e.str(`SELECT id::text FROM tooling_reasons WHERE use = $1 AND active ORDER BY name LIMIT 1`, use)
}

func TestToolingHeadLooseWeb(t *testing.T) {
	e := newTLHeads(t)
	head := toolingURL + "/" + e.head
	in := url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}
	answer(t, "mehr als Plätze", e.knives(e.full, url.Values{"rein": in["rein"], "in_qty": {"5"}}), false)
	answer(t, "ohne Lagerrecht", e.knives(e.noStock, in), false)
	answer(t, "fremdes Teil", e.knives(e.full, url.Values{"rein": {e.pick(e.partB, e.foreign)}, "in_qty": {"4"}}), false)
	answer(t, "einsetzen", e.knives(e.full, in), true)
	e.stock("im Kopf", "46", "4", "0", "0")
	wantBody(t, "Kopf", e.get(e.full, head), []string{"4 Stk KT-Messer-A", toolingPartsURL + "/" + e.partA}, nil)
	wantBody(t, "Kleinteil", e.get(e.full, toolingPartsURL+"/"+e.partA+"?tab=history"), []string{`href="` + head + `"`}, []string{"aktion=zurueck&amp;schritt="})
	wantBody(t, "kein falscher Hinweis", e.get(e.full, toolingPartsURL+"/"+e.partA), nil, []string{"An den Einsatzstellen sind eingebaut"})
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	e.stock("eingebaut", "46", "4", "0", "0")

	form := e.get(e.full, head+"?aktion=messer")
	wantBody(t, "Formular", form, []string{`name="qty_blunt"`, `name="qty_back"`, `name="qty_gone"`, `name="warum"`, `name="stelle" value="` + e.station + `"`}, []string{`name="ziel"`})
	if q := answer(t, "nicht aufgeteilt", e.knives(e.full, url.Values{"warum": {"plan"}, "qty_blunt": {"3"}}), false); q.Get("aktion") != "messer" {
		t.Errorf("Formular nach Ablehnung: %v", q)
	}
	answer(t, "ohne Grund ausgemustert", e.knives(e.full, url.Values{"warum": {"plan"}, "qty_blunt": {"3"}, "qty_gone": {"1"}}), false)
	answer(t, "Tausch auf den Satz", e.knives(e.full, url.Values{"warum": {"plan"}, "rein": {e.set}, "qty_blunt": {"2"}, "qty_back": {"1"}, "qty_gone": {"1"}, "retire_reason_id": {e.reason("retire")}}), true)
	e.stock("getauscht", "47", "0", "2", "0")
	answer(t, "zurücknehmen ohne Lagerrecht", e.step(e.noStock, e.head, "zurueck", url.Values{"event": {e.last(e.head)}, "note": {"x"}}), false)
	e.stock("unverändert", "47", "0", "2", "0")
	answer(t, "zurücknehmen", e.step(e.full, e.head, "zurueck", url.Values{"event": {e.last(e.head)}, "note": {"x"}}), true)
	e.stock("zurückgenommen", "46", "4", "0", "0")

	// Messer einer anderen Abteilung im Kopf: kein Name, kein Herausnehmen; der Kopf selbst lässt sich wechseln
	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = ANY($1::uuid[])`, []string{e.sharp, e.inUse}, e.dB)
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, e.head, e.dA)
	e.warm()
	wantBody(t, "fremde Messer", e.get(e.full, head+"?aktion=messer"), []string{toolingPartForeign}, []string{"Messer-A", e.partA, `name="qty_blunt"`})
	answer(t, "fremde Messer herausnehmen", e.knives(e.full, url.Values{"warum": {"plan"}, "qty_blunt": {"4"}}), false)
}

func TestToolingHeadReplaceAndSettings(t *testing.T) {
	e := newTLHeads(t)
	set := toolingURL + "/" + e.set
	wantBody(t, "Formular", e.get(e.full, set+"?aktion=ersetzen"), []string{`action="` + set + `/ersetzen"`, e.pick(e.partA, e.sharp)}, nil)
	f := func(kv ...string) url.Values {
		v := url.Values{"once": {newBookOnce()}, "qty": {"2"}, "reason_id": {e.reason("change")}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	if q := answer(t, "ohne Zahl", e.step(e.full, e.set, "ersetzen", f("qty", "")), false); q.Get("feld") != "qty" || q.Get("aktion") != "ersetzen" {
		t.Errorf("ohne Zahl: %v", q)
	}
	answer(t, "mehr als im Satz", e.step(e.full, e.set, "ersetzen", f("qty", "5")), false)
	answer(t, "ohne Grund", e.step(e.full, e.set, "ersetzen", f("reason_id", "")), false)
	answer(t, "ohne Lagerrecht", e.step(e.noStock, e.set, "ersetzen", f("aus_lager", e.pick(e.partA, e.sharp))), false)
	answer(t, "ohne Lagerbuchung", e.step(e.noStock, e.set, "ersetzen", f()), true)
	answer(t, "aus dem Lager", e.step(e.full, e.set, "ersetzen", f("aus_lager", e.pick(e.partA, e.sharp))), true)
	e.stock("ersetzt", "48", "0", "0", "0")
	wantBody(t, "Verlauf", e.get(e.full, set), []string{"Messer ersetzt", "2 Messer"}, nil)
	answer(t, "Kopf ersetzen", e.step(e.full, e.head, "ersetzen", f()), false)
	answer(t, "zurücknehmen", e.step(e.full, e.set, "zurueck", url.Values{"event": {e.last(e.set)}, "note": {"x"}}), true)
	e.stock("zurückgenommen", "50", "0", "0", "0")

	// Stammdaten: weniger Plätze als Messer, Ausführung nach einem Tausch
	answer(t, "Satz einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	edit := func(build, pieces string) *httptest.ResponseRecorder {
		page := e.get(e.full, toolingURL+"/"+e.head+"?tab=master")
		_, rest, _ := strings.Cut(page, `name="stand" value="`)
		stand, _, _ := strings.Cut(rest, `"`)
		return e.do("POST", toolingURL+"/"+e.head+"/edit", e.full, url.Values{"stand": {stand}, "name": {"Kopf " + e.sfx}, "kind_id": {e.headKind}, "storage_node_id": {e.sharp}, "build": {build}, "pieces": {pieces}})
	}
	bad := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != 422 && !(w.Code == 303 && strings.Contains(w.Header().Get("Location"), "fehler=")) {
			t.Errorf("%s: %d %s", what, w.Code, w.Header().Get("Location"))
		}
	}
	bad("weniger Plätze", edit("head", "3"))
	bad("Ausführung mit Messern", edit("tool", "4"))
	if w := edit("head", "6"); w.Code != 303 || e.str(`SELECT pieces::text FROM tooling_items WHERE id = $1::uuid`, e.head) != "6" {
		t.Errorf("mehr Plätze: %d %s", w.Code, w.Header().Get("Location"))
	}

	all := e.newFrameUser("ktall2", "tooling.view", "tooling.edit", "inventory.view")
	wantBody(t, "Einstellungen", e.get(all, "/werkzeuge/einstellungen"), []string{`name="build"`, `name="insert_kind_id"`}, nil)
	kind := func(build, insert string) *httptest.ResponseRecorder {
		return e.do("POST", "/werkzeuge/arten/"+e.headKind, all, url.Values{"name": {"Zerspaner " + e.sfx}, "sharpenable": {"1"}, "active": {"1"}, "build": {build}, "insert_kind_id": {insert}})
	}
	answer(t, "eigene Art", kind("head", e.headKind), false)
	answer(t, "Werkzeug", kind("tool", e.kind), true)
	if s := e.str(`SELECT build || COALESCE(insert_kind_id::text, '-') FROM tooling_kinds WHERE id = $1::uuid`, e.headKind); s != "tool-" {
		t.Errorf("Art: %s", s)
	}
	answer(t, "Kopf", kind("head", e.kind), true)
	if s := e.str(`SELECT build || insert_kind_id::text FROM tooling_kinds WHERE id = $1::uuid`, e.headKind); s != "head"+e.kind {
		t.Errorf("Art: %s", s)
	}
}
