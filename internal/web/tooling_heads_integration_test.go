//go:build integration

// Werkzeugarchiv: Kopf, Messersatz und lose Messer über die Oberfläche.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ToolingHead ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/inventory"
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

	wantBody(t, "Kopf mit Satz", e.get(e.full, head), []string{setNo, set, "Messer tauschen", "Messer eingesetzt", "Messertausche: <b>0</b>"}, []string{"Der Kopf ist leer.", "Messer getauscht"})
	wantBody(t, "Satz im Kopf", e.get(e.full, set), []string{"im Kopf " + headNo, head, "Dieser Schritt gehört zu einem Kopf. Bitte ihn dort zurücknehmen."}, []string{`href="` + set + `?aktion=zurueck`})
	wantBody(t, "Liste", e.get(e.full, toolingURL+"?liste=1"), []string{"im Kopf " + headNo}, nil)
	answer(t, "Satz im Kopf ausmustern", e.step(e.full, e.set, "vorschlag", url.Values{"once": {newBookOnce()}, "reason_id": {e.reason("retire")}}), false)

	page := e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station)
	wantBody(t, "Kopf zum Einbau", page, []string{`value="` + e.head + `"`, setNo, "data-tl-blocked", "nicht als scharf gemeldet", head + "?aktion=scharf#aktion"}, []string{`value="` + e.set + `"`})
	wantCode(t, "Einbau ohne Meldung", e.swap(e.head, nil), 422)
	wantBody(t, "Formular", e.get(e.full, head+"?aktion=scharf"), []string{`action="` + head + `/scharf"`, "Messer nicht gemeldet", setNo}, nil)
	answer(t, "melden", e.report(e.full), true)
	answer(t, "noch einmal melden", e.report(e.full), false)
	wantBody(t, "gemeldet", e.get(e.full, head), []string{"Messer als scharf gemeldet", "scharf gemeldet</span>"}, []string{"Messer nicht gemeldet", "?aktion=scharf"})
	wantBody(t, "Kopf frei", e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station), []string{`value="` + e.head + `"`, `data-tl-knives="` + setNo + " · "}, []string{"data-tl-blocked"})
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	wantBody(t, "Einsatzstelle", e.get(e.full, "/werkzeuge/stellen/"+e.station), []string{headNo, setNo, "Laufleistung der Messer"}, nil)
	wantBody(t, "Einsatzstellen", e.get(e.full, "/werkzeuge/stellen"), []string{setNo}, nil)
	wantBody(t, "Anlage", e.get(e.full, "/infrastructure/"+e.infra+"/werkzeuge"), []string{setNo}, nil)
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL`, e.station); n != "2" {
		t.Fatalf("Einsätze: %s", n)
	}
	page = e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station)
	wantBody(t, "Ausbau", page, []string{`name="messer_einsatz"`, "laufen nach dem nächsten Einbau weiter", `name="w_` + unit + `"`, `name="w_m_` + unit + `"`, `data-tl-suggest="m_` + unit + `"`}, []string{`value="propose"`, `value="retire"`, "messer_scharf"})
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
	wantBody(t, "eingebaut, nicht gemeldet", e.get(e.full, "/werkzeuge/stellen"), []string{"nicht als scharf gemeldet"}, nil)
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
	if run(e.set) != "25" || run(e.head) != "30" || e.status(e.head) != "stock" || e.status(e.set) != "stock" {
		t.Fatalf("Ausbau: Satz %s (%s), Kopf %s (%s)", run(e.set), e.status(e.set), run(e.head), e.status(e.head))
	}
	wantBody(t, "Ergebnis", e.get(e.full, w.Header().Get("Location")), []string{"Messer im ausgebauten Kopf", setNo}, nil)
	// Der Ausbau sperrt nichts: Der Kopf lässt sich mit denselben Messern wieder einbauen, ihre Laufleistung läuft weiter
	wantBody(t, "Satz im ausgebauten Kopf", e.get(e.full, set), []string{`<span class="badge b-gray">Im Kopf</span>`}, []string{"Wartet auf Schärfen</span>"})
	badge := func(want string) {
		t.Helper()
		list, err := loadListToolingHeads(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
		e.must(err)
		if l := list.([]listItem); len(l) != 1 || l[0].Badge != want {
			t.Errorf("Widget: %+v, erwartet %s", l, want)
		}
	}
	badge("scharf gemeldet")
	wantCode(t, "wieder einbauen", e.swap(e.head, nil), 303)
	wantCode(t, "wieder ausbauen", e.swap("", url.Values{"ziel": {"stock"}}), 303)
	// Messertausch am ausgebauten Kopf: gesperrt bis zur Meldung
	answer(t, "Tausch im Lager", e.knives(e.full, url.Values{"rein": {second}, "ziel": {"waiting"}, "warum": {"plan"}}), true)
	badge("Messer nicht gemeldet")
	wantCode(t, "getauscht, nicht gemeldet", e.swap(e.head, nil), 422)
	noSharp := e.newFrameUser("ktnosh", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA, "inventory.view@"+e.dA)
	wantCode(t, "melden ohne Recht", e.report(noSharp), 403)
	wantBody(t, "Akte ohne Recht", e.get(noSharp, head+"?aktion=scharf"), []string{"Messer nicht gemeldet"}, []string{`action="` + head + `/scharf"`})
	list, err := loadListToolingHeads(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
	e.must(err)
	if list, err = loadListToolingHeads(e.h, e.req("GET", "/", e.foreignUser, nil).Context(), e.foreignUser, WidgetInstance{}, nil); err != nil || len(list.([]listItem)) != 0 {
		t.Errorf("Widget fremd: %+v %v", list, err)
	}
	// Schärfen-Seite: Der gesperrte Kopf steht dort zum Melden, der getauschte Satz wartet; der neue steckt im Kopf und geht nicht in einen Auftrag
	wantBody(t, "Schärfen", e.get(e.full, toolingSharpenURL), []string{setNo, headNo, "Messer noch nicht als scharf gemeldet", head + "?aktion=scharf#aktion"}, nil)
	wantBody(t, "Schärfen ohne Recht", e.get(noSharp, toolingSharpenURL), []string{headNo}, []string{head + "?aktion=scharf#aktion"})
	w = e.do("POST", toolingSharpenURL, e.full, url.Values{"once": {newBookOnce()}, "aktion": {"auftrag"}, "ids": {second}, "letzter_" + second: {e.last(second)}})
	if w.Code != 422 || !strings.Contains(w.Body.String(), "Die Messer stecken in einem Kopf.") {
		t.Errorf("Satz im Kopf im Schärfauftrag: %d", w.Code)
	}
	// Etikett von Kopf und Satz
	wantBody(t, "Etiketten", e.get(e.full, toolingLabelsURL+"?werkzeug="+e.head+"&werkzeug="+e.set), []string{headNo, setNo}, nil)
	// im Kopf geschärft: zählt die Schärfung, ersetzt aber die Meldung am Kopf nicht
	answer(t, "im Kopf geschärft", e.step(e.full, second, "geschaerft", url.Values{"once": {newBookOnce()}}), true)
	wantCode(t, "geschärft, nicht gemeldet", e.swap(e.head, nil), 422)
	answer(t, "melden", e.report(e.full), true)
	answer(t, "Meldung ohne Recht zurücknehmen", e.step(noSharp, e.head, "zurueck", url.Values{"event": {e.last(e.head)}, "note": {"x"}}), false)
	answer(t, "Meldung zurücknehmen", e.step(e.full, e.head, "zurueck", url.Values{"event": {e.last(e.head)}, "note": {"x"}}), true)
	wantCode(t, "Meldung zurückgenommen", e.swap(e.head, nil), 422)
	answer(t, "wieder melden", e.report(e.full), true)
	wantCode(t, "wieder einbauen", e.swap(e.head, nil), 303)
	answer(t, "Kopf mit Messern löschen", e.do("POST", head+"/delete", e.newFrameUser("ktadm", "tooling.view@"+e.dA, "tooling.admin@"+e.dA), url.Values{}), false)
}

// report meldet die Messer im Kopf als scharf.
func (e *tlHeads) report(uid string) *httptest.ResponseRecorder {
	return e.step(uid, e.head, "scharf", url.Values{"once": {newBookOnce()}})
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
	answer(t, "melden", e.report(e.full), true)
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
	admin := e.newFrameUser("ktadm3", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.admin@"+e.dA, "infrastructure.view@"+e.dA, "inventory.view@"+e.dA, "inventory.book@"+e.dA)
	answer(t, "zurücknehmen", e.step(admin, e.head, "zurueck", url.Values{"event": {e.last(e.head)}, "note": {"x"}}), true)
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

// Ausgemusterte Messer holt nur der Bereichsadministrator zurück; der Knopf richtet sich danach.
func TestToolingHeadUndoRetiredWeb(t *testing.T) {
	e := newTLHeads(t)
	admin := e.newFrameUser("ktadm2", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.admin@"+e.dA, "infrastructure.view@"+e.dA, "inventory.view@"+e.dA, "inventory.book@"+e.dA)
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	answer(t, "ausmustern", e.knives(e.full, url.Values{"warum": {"plan"}, "rein": {e.set}, "qty_blunt": {"3"}, "qty_gone": {"1"}, "retire_reason_id": {e.reason("retire")}}), true)
	form := `name="event" value="` + e.last(e.head) + `"`
	page := toolingURL + "/" + e.head + "?aktion=zurueck"
	wantBody(t, "Formular ohne Recht", e.get(e.full, page), nil, []string{form})
	wantBody(t, "Formular Administrator", e.get(admin, page), []string{form}, nil)
	undo := func() url.Values { return url.Values{"event": {e.last(e.head)}, "note": {"x"}} }
	q := answer(t, "ohne Recht", e.step(e.full, e.head, "zurueck", undo()), false)
	if !strings.Contains(q.Get("fehler"), "Bereichsadministrator") {
		t.Errorf("Meldung: %v", q)
	}
	e.stock("unverändert", "46", "0", "3", "0")
	answer(t, "Administrator", e.step(admin, e.head, "zurueck", undo()), true)
	e.stock("zurückgenommen", "46", "4", "0", "0")
}

// Der Assistent schickt den Einsatz der Messer immer genau einmal mit – auch ohne sichtbare Einheiten. Laufleistung an fremden Messern
// nimmt der Server nicht an; ausbauen lässt sich der Kopf trotzdem.
func TestToolingHeadForeignInside(t *testing.T) {
	e := newTLHeads(t)
	unit := e.hours(100)
	page := func(what string, values bool) {
		t.Helper()
		body := e.get(e.full, "/werkzeuge/wechsel?stelle="+e.station)
		if n := strings.Count(body, `name="messer_einsatz"`); n != 1 {
			t.Errorf("%s: %d-mal messer_einsatz", what, n)
		}
		if n := strings.Count(body, `name="messer_stand"`); n != 1 {
			t.Errorf("%s: %d-mal messer_stand", what, n)
		}
		field := strings.Index(body, `name="w_m_`+unit+`"`)
		if (field >= 0) != values {
			t.Errorf("%s: Felder der Messer %v", what, field >= 0)
		}
		if step := strings.Index(body, `data-tl-key="lauf"`); values && (step < 0 || step > field || strings.Index(body, `data-tl-key="rein"`) < field) {
			t.Errorf("%s: Felder stehen nicht bei der Laufleistung", what)
		}
	}
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	answer(t, "melden", e.report(e.full), true)
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	page("nur die Messer haben Einheiten", true)
	e.exec(`INSERT INTO tooling_kind_units (kind_id, unit_id, main) VALUES ($1::uuid, $2::uuid, true)`, e.headKind, unit)
	page("Kopf und Messer", true)

	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = ANY($1::uuid[])`, []string{e.sharp, e.inUse}, e.dB)
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, e.head, e.dA)
	e.warm()
	page("fremde Messer", false)
	use := e.inside(e.head).Get("messer_einsatz")
	values := func() string {
		return e.str(`SELECT COUNT(*)::text FROM tooling_use_values WHERE use_id = $1::uuid`, use)
	}
	before := values()
	wantCode(t, "fremde Laufleistung", e.swap("", url.Values{"ziel": {"stock"}, "w_m_" + unit: {"25"}}), 422)
	wantCode(t, "fremder Zählerstand", e.swap("", url.Values{"ziel": {"stock"}, "u_m_" + unit: {"1"}}), 422)
	if values() != before || e.status(e.head) != "in_use" {
		t.Fatal("trotz Ablehnung gebucht")
	}
	wantCode(t, "Ausbau ohne Angabe", e.swap("", url.Values{"ziel": {"stock"}, "w_" + unit: {"30"}}), 303)
	if e.status(e.head) != "stock" {
		t.Fatal("Kopf nicht ausgebaut")
	}
}

// Nur Herausnehmen oder nur Einsetzen ist kein Messertausch.
func TestToolingHeadKnifeCount(t *testing.T) {
	e := newTLHeads(t)
	head, set := toolingURL+"/"+e.head, toolingURL+"/"+e.set
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	answer(t, "herausnehmen", e.knives(e.full, url.Values{"warum": {"plan"}, "ziel": {"stock"}, "storage_node_id": {e.sharp}}), true)
	wantBody(t, "Kopf", e.get(e.full, head), []string{"Messertausche: <b>0</b>"}, nil)
	wantBody(t, "Satz", e.get(e.full, set+"?tab=uses"), nil, []string{"Messertausche: <b>"})
	answer(t, "wieder einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	answer(t, "tauschen", e.knives(e.full, url.Values{"warum": {"plan"}, "ziel": {"stock"}, "storage_node_id": {e.sharp}, "rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	wantBody(t, "Kopf nach Tausch", e.get(e.full, head), []string{"Messertausche: <b>1</b>"}, nil)
	wantBody(t, "Satz nach Tausch", e.get(e.full, set+"?tab=uses"), []string{"Messertausche: <b>1</b>"}, nil)
}

// Bereitschaftsprüfung, Messertausch und Lagerschritt nehmen dasselbe Teil in derselben Reihenfolge in Sperre: Wer wartet, hält nichts, was
// der andere noch braucht.
func TestToolingPartLockOrder(t *testing.T) {
	e := newTLHeads(t)
	ctx := context.Background()
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	job := func(tx pgx.Tx) error {
		_, _, err := toolingReadyLocked(ctx, tx, e.partA)
		return err
	}
	knives := func(tx pgx.Tx) error {
		in := tooling.HeadInput{HeadID: e.head, Expect: e.last(e.head), By: e.full, At: time.Now(), OutBlunt: 4}
		if err := tooling.ResolveHead(ctx, tx, &in); err != nil {
			return err
		}
		_, err := tooling.HeadChange(ctx, tx, in)
		return err
	}
	retire := func(tx pgx.Tx) error {
		if err := tooling.LockStockFirst(ctx, tx); err != nil {
			return err
		}
		_, err := tooling.PartStep(ctx, tx, tooling.PartStepInput{PartID: e.partA, Action: tooling.PartRetire, FromNode: e.sharp, ReasonID: e.reason("retire"), By: e.full, Qty: 1, At: time.Now()})
		return err
	}
	change := func(tx pgx.Tx) error { // Wechsel von Kleinteilen an der Maschine
		in := tooling.ChangeInput{PlaceID: e.place, InPart: e.partA, InNode: e.sharp, InQty: 2, By: e.full, At: time.Now()}
		if err := tooling.ResolveParts(ctx, tx, &in); err != nil {
			return err
		}
		_, err := tooling.Change(ctx, tx, in)
		return err
	}
	undo := func(tx pgx.Tx) error { // setzt die losen Messer wieder ein
		if err := tooling.LockStockFirst(ctx, tx); err != nil {
			return err
		}
		_, err := tooling.Undo(ctx, tx, tooling.UndoInput{ItemID: e.head, EventID: e.last(e.head), By: e.full, Note: "x"})
		return err
	}
	for _, c := range []struct {
		what         string
		first, other func(pgx.Tx) error
	}{{"Messertausch gegen Prüfung", knives, job}, {"Kleinteilwechsel gegen Prüfung", change, job}, {"Prüfung gegen Lagerschritt", job, retire}, {"Prüfung gegen Zurücknehmen", job, undo}} {
		tx, err := e.pool.Begin(ctx)
		e.must(err)
		e.must(inventory.LockStock(ctx, tx, []string{e.partA})) // so weit ist der erste schon
		pid, done := make(chan uint32, 1), make(chan error, 1)
		go func() {
			done <- pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
				pid <- tx.Conn().PgConn().PID()
				return c.other(tx)
			})
		}()
		p := <-pid
		for i := 0; ; i++ {
			var waits bool
			e.must(e.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock')`, int32(p)).Scan(&waits))
			if waits {
				break
			}
			if i > 200 {
				t.Fatalf("%s: der zweite wartet nicht", c.what)
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err := c.first(tx); err != nil {
			t.Errorf("%s: erster: %v", c.what, err)
			_ = tx.Rollback(ctx)
		} else {
			e.must(tx.Commit(ctx))
		}
		if err := <-done; err != nil {
			t.Errorf("%s: zweiter: %v", c.what, err)
		}
	}
}

// Ein Satz der Abteilung B im Kopf der Abteilung A: Wer nur in A Rechte hat, holt ihn auch über „Zurücknehmen“ nicht hinein oder heraus und
// trägt ihm nichts ein. Ein- und Ausbau des Kopfs gehen weiter, auch zurück.
func TestToolingHeadForeignSet(t *testing.T) {
	e := newTLHeads(t)
	unit := e.hours(100)
	both := e.newFrameUser("ktboth", "tooling.view", "tooling.change", "tooling.sharpen", "infrastructure.view", "inventory.view", "inventory.book")
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid, storage_node_id = $3::uuid WHERE id = $1::uuid`, e.set, e.dB, e.foreign)
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, e.head, e.dA)
	e.warm()
	answer(t, "fremden Satz einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), false)
	answer(t, "Satz einsetzen", e.knives(both, url.Values{"rein": {e.set}}), true)
	undo := func() url.Values { return url.Values{"event": {e.last(e.head)}, "note": {"x"}} }
	parent := func() string {
		return e.str(`SELECT COALESCE(parent_id::text, '') FROM tooling_items WHERE id = $1::uuid`, e.set)
	}
	answer(t, "Einsetzen zurücknehmen ohne Recht am Satz", e.step(e.full, e.head, "zurueck", undo()), false)
	if parent() != e.head {
		t.Fatal("Satz trotz Ablehnung heraus")
	}
	wantBody(t, "kein Formular", e.get(e.full, toolingURL+"/"+e.head+"?aktion=zurueck"), nil, []string{`name="event" value="` + e.last(e.head) + `"`})
	onlyA := e.newFrameUser("ktshA", "tooling.view", "tooling.sharpen@"+e.dA)
	if q := answer(t, "melden ohne Recht am Satz", e.report(onlyA), false); !strings.Contains(q.Get("fehler"), "nicht als scharf melden") {
		t.Errorf("Meldung: %v", q)
	}
	wantBody(t, "Akte ohne Recht am Satz", e.get(onlyA, toolingURL+"/"+e.head+"?aktion=scharf"), nil, []string{"/scharf\""})
	answer(t, "melden", e.report(both), true)
	answer(t, "Meldung zurücknehmen ohne Recht am Satz", e.step(onlyA, e.head, "zurueck", undo()), false)
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	wantCode(t, "Laufleistung am fremden Satz", e.swap("", url.Values{"ziel": {"stock"}, "w_m_" + unit: {"77"}}), 422)
	change := "/werkzeuge/wechsel?stelle=" + e.station
	wantBody(t, "Ausbau ohne Recht am Satz", e.get(e.full, change), []string{`name="messer_einsatz"`, "Du darfst die Messer im Kopf nicht ändern."}, nil)
	wantBody(t, "Ausbau mit Recht am Satz", e.get(both, change), []string{`name="w_m_` + unit}, []string{"Du darfst die Messer im Kopf nicht ändern."})
	if e.status(e.head) != "in_use" || e.status(e.set) != "in_use" {
		t.Fatal("trotz Ablehnung gebucht")
	}
	wantCode(t, "Ausbau", e.swap("", url.Values{"ziel": {"stock"}}), 303)
	if a, b := e.status(e.head), e.status(e.set); a != "stock" || b != "stock" {
		t.Fatalf("nach dem Ausbau: Kopf %s, Satz %s", a, b)
	}
	answer(t, "Ausbau zurücknehmen", e.step(e.full, e.head, "zurueck", undo()), true)
	wantCode(t, "wieder ausbauen", e.swap("", url.Values{"ziel": {"stock"}}), 303)
	answer(t, "Satz herausnehmen", e.knives(both, url.Values{"warum": {"plan"}, "ziel": {"stock"}, "storage_node_id": {e.foreign}}), true)
	answer(t, "Entnahme zurücknehmen ohne Recht am Satz", e.step(e.full, e.head, "zurueck", undo()), false)
	if parent() != "" {
		t.Fatal("Satz trotz Ablehnung im Kopf")
	}
	answer(t, "Entnahme zurücknehmen", e.step(both, e.head, "zurueck", undo()), true)
}

// Wird der Kopf zwischen der Prüfung der Rechte und den Sperren eingebaut, merkt es die Buchung vor der ersten weiteren Sperre.
func TestToolingBasisSeesMount(t *testing.T) {
	e := newTLHeads(t)
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	answer(t, "melden", e.report(e.full), true)
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	wantCode(t, "Ausbau", e.swap("", url.Values{"ziel": {"stock"}}), 303)
	ran := false
	err := e.h.toolingBook(context.Background(), nil, toolingBasis{items: []string{e.head}}, func() error {
		wantCode(t, "Einbau dazwischen", e.swap(e.head, nil), 303)
		return nil
	}, func(pgx.Tx) error { ran = true; return nil })
	if !errors.Is(err, tooling.ErrStale) || ran {
		t.Errorf("Einbau nicht bemerkt: %v, gebucht %v", err, ran)
	}
}

// Zahlen neben der Akte: Karte am Ersatzteil und Kachel zählen Messer in Köpfen nicht mit; die Frist nach Tagen folgt der Art auch bei Mengen.
func TestToolingHeadNumbers(t *testing.T) {
	e := newTLHeads(t)
	card := func() int {
		t.Helper()
		c := e.h.toolingPartCardFor(e.req("GET", "/", e.full, nil), e.partA)
		if c == nil {
			t.Fatal("keine Karte")
		}
		return c.Changes
	}
	stat := func() string {
		t.Helper()
		d, err := loadStatTooling(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
		e.must(err)
		return d.(statData).Value + " · " + d.(statData).Sub
	}
	if s := stat(); !strings.Contains(s, "2 scharf im Lager") {
		t.Fatalf("Kachel vorher: %s", s)
	}
	answer(t, "Satz einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	if s := stat(); !strings.Contains(s, "1 scharf im Lager") {
		t.Errorf("Kachel zählt den Satz im Kopf mit: %s", s)
	}
	answer(t, "lose Messer", e.knives(e.full, url.Values{"warum": {"plan"}, "ziel": {"stock"}, "storage_node_id": {e.sharp}, "rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	answer(t, "melden", e.report(e.full), true)
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	e.exec(`UPDATE tooling_kinds SET every_days = 20 WHERE id = $1::uuid`, e.kind)
	e.must(pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		n := 20
		return toolingKindDue{days: &n, warn: 90}.save(context.Background(), tx, e.kind)
	}))
	if d := e.str(`SELECT COALESCE((due_on - (started_at AT TIME ZONE 'Europe/Berlin')::date)::text, 'leer') FROM tooling_uses WHERE id = $1::uuid`, e.inside(e.head).Get("messer_einsatz")); d != "20" {
		t.Errorf("Frist der losen Messer: %s", d)
	}
	wantCode(t, "Ausbau", e.swap("", url.Values{"ziel": {"stock"}}), 303)
	if n := card(); n != 0 {
		t.Errorf("Karte am Ersatzteil: %d Wechsel, die Seite des Kleinteils zeigt keinen", n)
	}
}

// Messer, die nicht geschärft werden: Auch sie sperren den Kopf erst nach einem Tausch; der Satz im Kopf wartet nirgends auf Schärfen.
func TestToolingHeadBluntNotSharpenable(t *testing.T) {
	e := newTLHeads(t)
	e.exec(`UPDATE tooling_kinds SET sharpenable = false WHERE id = $1::uuid`, e.kind)
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	wantCode(t, "nicht gemeldet", e.swap(e.head, nil), 422)
	answer(t, "melden", e.report(e.full), true)
	for range 2 { // der Ausbau sperrt nichts
		wantCode(t, "Einbau", e.swap(e.head, nil), 303)
		wantCode(t, "Ausbau", e.swap("", url.Values{"ziel": {"stock"}}), 303)
	}
	setNo := e.str(`SELECT number FROM tooling_items WHERE id = $1::uuid`, e.set)
	wantBody(t, "Akte", e.get(e.full, toolingURL+"/"+e.set), []string{`<span class="badge b-gray">Im Kopf</span>`}, []string{"Wartet auf Schärfen</span>"})
	wantBody(t, "Schärfen", e.get(e.full, toolingSharpenURL), nil, []string{setNo})
	d, err := loadStatTooling(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
	e.must(err)
	if v := d.(statData).Value; !strings.HasPrefix(v, "0 ") {
		t.Errorf("Kachel: %s", v)
	}
	list, err := loadListToolingWaiting(e.h, e.req("GET", "/", e.full, nil).Context(), e.full, WidgetInstance{}, nil)
	e.must(err)
	if l := list.([]listItem); len(l) != 0 {
		t.Errorf("Widget „wartet“: %+v", l)
	}
	all := e.newFrameUser("ktall3", "tooling.view", "tooling.edit", "inventory.view")
	answer(t, "Art speichern", e.do("POST", "/werkzeuge/arten/"+e.kind, all, url.Values{"name": {"KT-Art " + e.sfx}, "tracking": {"both"}, "active": {"1"}}), true)
	answer(t, "Satz ins Lager", e.knives(e.full, url.Values{"warum": {"plan"}, "ziel": {"stock"}, "storage_node_id": {e.sharp}}), true)
	if e.status(e.set) != "stock" {
		t.Errorf("Satz: %s", e.status(e.set))
	}
}

// Lose Messer der Abteilung B im Kopf der Abteilung A: Sehen allein genügt nicht, um Laufleistung einzutragen – es braucht das Recht
// „Werkzeuge wechseln“ auch an ihnen, beim Wechsel wie beim Nachtragen. Der Kopf selbst lässt sich weiter wechseln.
func TestToolingHeadForeignLoose(t *testing.T) {
	e := newTLHeads(t)
	unit := e.hours(100)
	both := e.newFrameUser("kllboth", "tooling.view", "tooling.change", "tooling.sharpen", "infrastructure.view", "inventory.view", "inventory.book")
	sees := e.newFrameUser("kllsees", "tooling.view", "tooling.change@"+e.dA, "infrastructure.view", "inventory.view", "inventory.book")
	answer(t, "lose Messer einsetzen", e.knives(both, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = ANY($1::uuid[])`, []string{e.sharp, e.inUse}, e.dB)
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid, storage_node_id = NULL WHERE id = $1::uuid`, e.head, e.dA)
	e.warm()
	answer(t, "melden, Messer nur sehen", e.report(e.newFrameUser("kllsh", "tooling.view", "tooling.sharpen@"+e.dA, "inventory.view")), false)
	answer(t, "melden", e.report(both), true)
	wantCode(t, "Einbau", e.change(sees, e.station, "", e.head, newBookOnce(), nil), 303)
	swap := func(uid string, more url.Values) *httptest.ResponseRecorder {
		f := e.inside(e.head)
		f.Set("nichts", "1")
		for k, v := range more {
			f[k] = v
		}
		return e.change(uid, e.station, e.openUse(e.station), "", newBookOnce(), f)
	}
	change, hint := "/werkzeuge/wechsel?stelle="+e.station, "Du darfst die Messer im Kopf nicht ändern."
	fields := []string{`name="w_m_` + unit + `"`}
	wantBody(t, "Ausbau, Messer nur sehen", e.get(sees, change), []string{`name="messer_einsatz"`, "Messer-A", hint}, append([]string{"gehören zu einer anderen Abteilung"}, fields...))
	wantBody(t, "Ausbau mit Recht", e.get(both, change), fields, []string{hint})
	wantBody(t, "Tausch, Messer nur sehen", e.get(sees, toolingURL+"/"+e.head+"?aktion=messer"), []string{`name="qty_blunt"`}, fields)
	suggest := func(uid string) string {
		return e.do("GET", "/werkzeuge/wechsel/vorschlag?stelle="+e.station, uid, nil).Body.String()
	}
	wantBody(t, "Vorschlag, Messer nur sehen", suggest(sees), nil, []string{"m_" + unit})
	wantBody(t, "Vorschlag mit Recht", suggest(both), []string{"m_" + unit}, nil)
	for what, more := range map[string]url.Values{"Laufleistung": {"ziel": {"waiting"}, "w_m_" + unit: {"7"}}} {
		w := swap(sees, more)
		wantCode(t, what, w, 422)
		wantBody(t, what, w.Body.String(), []string{hint}, []string{"gehören zu einer anderen Abteilung"})
	}
	use := e.inside(e.head).Get("messer_einsatz")
	note := func(uid string) *httptest.ResponseRecorder {
		return e.do("POST", "/werkzeuge/einsaetze/"+use+"/werte", uid, url.Values{"w_" + unit: {"5"}, "stand": {e.stamp(use)}})
	}
	page := toolingPartsURL + "/" + e.partA + "?tab=uses&einsatz=" + use
	wantBody(t, "Kleinteil, nur sehen", e.get(sees, page), []string{"Spindel "}, []string{`id="werte"`, "einsatz=" + use + "#werte"})
	wantBody(t, "Kleinteil mit Recht", e.get(both, page), []string{`id="werte"`}, nil)
	wantCode(t, "Nachtrag, nur sehen", note(sees), 403)
	wantCode(t, "Nachtrag mit Recht", note(both), 303)
	wantCode(t, "Ausbau ohne Angabe", swap(sees, url.Values{"ziel": {"waiting"}}), 303)
}

// Lose Messer in Stück gibt es auch im Kopf nur ganz.
func TestToolingHeadLooseWhole(t *testing.T) {
	e := newTLHeads(t)
	if q := answer(t, "1,5 einsetzen", e.knives(e.full, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"1,5"}}), false); q.Get("feld") != "in_qty" {
		t.Errorf("Feld: %v", q)
	}
	answer(t, "4 einsetzen", e.knives(e.full, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	if q := answer(t, "krumm aufteilen", e.knives(e.full, url.Values{"warum": {"plan"}, "qty_blunt": {"2,5"}, "qty_back": {"1,5"}, "storage_node_id": {e.sharp}}), false); q.Get("feld") != "qty_blunt" {
		t.Errorf("Feld: %v", q)
	}
	e.stock("nichts gebucht", "46", "4", "0", "0")
}

// Ersetzte Messer im Kopf sperren ihn; dafür braucht es das Wechselrecht auch am Kopf, beim Zurücknehmen ebenso.
func TestToolingHeadReplaceBlocks(t *testing.T) {
	e := newTLHeads(t)
	answer(t, "Satz einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	answer(t, "melden", e.report(e.full), true)
	f := func() url.Values {
		return url.Values{"once": {newBookOnce()}, "qty": {"4"}, "reason_id": {e.reason("change")}}
	}
	if q := answer(t, "ersetzen", e.step(e.full, e.set, "ersetzen", f()), true); !strings.Contains(q.Get("msg"), "als scharf gemeldet werden") {
		t.Errorf("Meldung nennt die Sperre nicht: %v", q)
	}
	head, set := toolingURL+"/"+e.head, toolingURL+"/"+e.set
	wantBody(t, "Kopf", e.get(e.full, head), []string{"nicht als scharf gemeldet", "Messer ersetzt", toolingUndoAtSet}, []string{`href="` + head + `?aktion=zurueck`})
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, e.head, e.dB)
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, e.set, e.dA)
	onlyA := e.newFrameUser("ktrepl", "tooling.view@"+e.dA, "tooling.change@"+e.dA)
	e.warm()
	undo := func(uid string) *httptest.ResponseRecorder {
		return e.step(uid, e.set, "zurueck", url.Values{"event": {e.last(e.set)}, "note": {"x"}})
	}
	answer(t, "ersetzen ohne Recht am Kopf", e.step(onlyA, e.set, "ersetzen", f()), false)
	answer(t, "zurücknehmen ohne Recht am Kopf", undo(onlyA), false)
	wantBody(t, "Satz", e.get(onlyA, set), nil, []string{`href="` + set + `?aktion=zurueck`})
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid WHERE id = $1::uuid`, e.head, e.dA)
	e.warm()
	answer(t, "zurücknehmen", undo(e.full), true)
	if e.str(`SELECT knives_open::text FROM tooling_items WHERE id = $1::uuid`, e.head) != "false" {
		t.Error("Kopf nach dem Zurücknehmen noch gesperrt")
	}
	// Wartet der Kopf selbst auf Schärfen, verspricht die Meldung keinen Einbau.
	answer(t, "noch einmal ersetzen", e.step(e.full, e.set, "ersetzen", f()), true)
	e.exec(`UPDATE tooling_items SET status = 'waiting' WHERE id = $1::uuid`, e.head)
	if q := answer(t, "melden am wartenden Kopf", e.report(e.full), true); strings.Contains(q.Get("msg"), "einbauen") {
		t.Errorf("Meldung verspricht den Einbau: %v", q)
	}
}
