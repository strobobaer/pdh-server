//go:build integration

package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/maintenance"
)

func (x *roundEnv) step(station string) string {
	x.e.t.Helper()
	return x.e.id(`SELECT id::text FROM maintenance_task_steps WHERE task_id = $1::uuid AND station_infra_id = $2::uuid LIMIT 1`, x.task, station)
}

func (x *roundEnv) stepVal(id string) string {
	x.e.t.Helper()
	return x.e.id(`SELECT value || '|' || version FROM maintenance_task_steps WHERE id = $1::uuid`, id)
}

// „Freier Terminal-Benutzer“ an einem Rundgang, dessen Auftrag woanders liegt: nur die Punkte der Stationen hier.
func TestTerminalRoundFreePoints(t *testing.T) {
	x := newRoundEnv(t, false)
	x.e.exec(`UPDATE maintenance_tasks SET description = 'RG-Geheimtext', assigned_to = $2::uuid WHERE id = $1::uuid`, x.task, x.carla)
	x.e.exec(`UPDATE maintenance_task_steps SET item_type = 'number', unit = 'bar', label = 'Druck hier' WHERE id = $1::uuid`, x.step(x.sub))
	x.e.exec(`UPDATE maintenance_task_steps SET label = 'Punkt woanders' WHERE task_id = $1::uuid AND station_infra_id <> $2::uuid`, x.task, x.sub)
	own, foreign, hall := x.step(x.sub), x.step(x.foreign), x.step(x.hall)
	sel := "maintenance:" + x.task
	form := func(id, v, orig, n, who string) url.Values {
		return url.Values{"who": {who}, "v:" + id: {v}, "o:" + id: {orig}, "n:" + id: {n}}
	}
	post := func(f url.Values) (int, string) {
		rec := x.postBar("/terminal/vorgaenge/punkte", "maintenance", x.task, f)
		return rec.Code, rec.Header().Get("Location")
	}
	untouched := func(what string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			if v := x.stepVal(id); v != "|0" {
				t.Errorf("%s: Punkt verändert: %s", what, v)
			}
		}
	}

	// ohne den Schalter: nicht da, nicht zu bedienen
	if strings.Contains(x.bar("", x.devCookie), x.task) {
		t.Error("ohne Schalter: Rundgang sichtbar")
	}
	if c, _ := post(form(own, "1", "", "0", x.anna)); c != http.StatusForbidden {
		t.Errorf("ohne Schalter: %d", c)
	}
	untouched("ohne Schalter", own)

	x.e.exec(`UPDATE users SET terminal_free = true WHERE id = $1::uuid`, x.term)
	for name, page := range map[string]string{"Liste": x.bar("", x.devCookie), "Fenster": x.bar(sel, x.devCookie), "Fertig": x.bar(sel+"&act=fertig", x.devCookie)} {
		if !strings.Contains(page, "Rundgang: Sicht") || !strings.Contains(page, "Station hier") {
			t.Errorf("%s: Rundgang fehlt", name)
		}
		for _, secret := range []string{"RG-Rundgang", "RG-Geheimtext", "RGHalle", "Punkt woanders", "von 3", foreign, hall, `vorgaenge/beenden" class="vb-form"`} {
			if strings.Contains(page, secret) {
				t.Errorf("%s zeigt %q", name, secret)
			}
		}
	}
	if p := x.bar(sel, x.devCookie); !strings.Contains(p, "Druck hier") || !strings.Contains(p, `name="v:`+own+`"`) {
		t.Error("Punkt der eigenen Station fehlt")
	}
	// Assistent und Vorgänge-Seite kennen den Rundgang nicht
	if it := x.wizItem(t); it != nil {
		t.Errorf("Assistent zeigt den Rundgang: %+v", it)
	}

	// Angriff: Punkte anderer Stationen per Kennung
	both := form(foreign, "1", "", "0", x.anna)
	for k, v := range form(hall, "1", "", "0", x.anna) {
		both[k] = v
	}
	post(both)
	untouched("fremde Station", own, foreign, hall)
	// ohne Person, mit fremder Person
	if c, _ := post(form(own, "1", "", "0", "")); c != http.StatusUnprocessableEntity {
		t.Errorf("ohne Person: %d", c)
	}
	if c, _ := post(form(own, "1", "", "0", x.carla)); c != http.StatusUnprocessableEntity {
		t.Errorf("Person außerhalb der Auswahl: %d", c)
	}
	// Auftrag ohne Station hier
	other := x.mkMaint("RG-Anderswo", x.hall, time.Now())
	if rec := x.postBar("/terminal/vorgaenge/punkte", "maintenance", other, form(own, "1", "", "0", x.anna)); rec.Code != http.StatusNotFound {
		t.Errorf("Auftrag ohne Station hier: %d", rec.Code)
	}
	// Auftrag in der eigenen Anlage: dafür ist dieser Weg nicht da
	if rec := x.postBar("/terminal/vorgaenge/punkte", "maintenance", x.maint, form(own, "1", "", "0", x.anna)); rec.Code != http.StatusForbidden {
		t.Errorf("eigener Auftrag: %d", rec.Code)
	}
	untouched("Fehlversuche", own, foreign, hall)
	// keine Gerätesitzung
	if rec := x.req("POST", "/terminal/vorgaenge/punkte", url.Values{"type": {"maintenance"}, "id": {x.task}, "who": {x.anna}, "v:" + own: {"1"}, "n:" + own: {"0"}}, x.plainCookie, nil); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Gerätesitzung: %d", rec.Code)
	}
	// am Auftrag selbst geht nichts: Start, Warten, Ergänzen (Notiz), Unterbrechen, Abschluss
	for _, path := range []string{"start", "warten", "ergaenzen", "unterbrechen", "beenden"} {
		rec := x.postBar("/terminal/vorgaenge/"+path, "maintenance", x.task, url.Values{"who": {x.anna}, "people": {x.anna}, "text": {"Notiz"}})
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}

	// der erlaubte Weg
	if c, loc := post(form(own, "4,5", "", "0", x.anna)); c != http.StatusSeeOther || !strings.Contains(loc, "n=punkte") {
		t.Fatalf("speichern: %d %s", c, loc)
	}
	if v := x.stepVal(own); v != "4,5|1" {
		t.Errorf("Wert: %s", v)
	}
	if x.status("maintenance_tasks", x.task) != "open" {
		t.Error("Auftrag hat den Status gewechselt")
	}
	if n := x.e.count(`SELECT (SELECT COUNT(*) FROM maintenance_task_sessions WHERE task_id = $1::uuid) + (SELECT COUNT(*) FROM time_entries WHERE ref_id = $1::uuid)`, x.task); n != 0 {
		t.Errorf("Abschnitt oder Zeit entstanden: %d", n)
	}
	if n := x.e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND field_name = 'Checkliste' AND origin_via = $2 AND $3::uuid = ANY(people_ids)`, x.task, vorgViaGewaehlt, x.anna); n != 1 {
		t.Errorf("Verlauf: %d", n)
	}
	// alter Stand und keine Zahl: nichts überschrieben
	for name, f := range map[string]url.Values{"alter Stand": form(own, "9", "", "0", x.anna), "keine Zahl": form(own, "abc", "4,5", "1", x.anna)} {
		if c, loc := post(f); c != http.StatusSeeOther || !strings.Contains(loc, "n=teil") || x.stepVal(own) != "4,5|1" {
			t.Errorf("%s: %d %s %s", name, c, loc, x.stepVal(own))
		}
	}
	// „Nur mit Karte“: ohne Karte zu
	x.e.exec(`INSERT INTO terminal_settings (user_id, vorgaenge_modus) VALUES ($1::uuid, $2) ON CONFLICT (user_id) DO UPDATE SET vorgaenge_modus = EXCLUDED.vorgaenge_modus`, x.term, vorgModusNurKarte)
	if strings.Contains(x.bar("", x.devCookie), x.task) {
		t.Error("Nur mit Karte: Rundgang sichtbar")
	}
	if c, _ := post(form(own, "7", "4,5", "1", x.anna)); c != http.StatusForbidden || x.stepVal(own) != "4,5|1" {
		t.Errorf("Nur mit Karte: %d", c)
	}
	x.e.exec(`UPDATE terminal_settings SET vorgaenge_modus = $2 WHERE user_id = $1::uuid`, x.term, vorgModusOhneKarte)
	// mit Karte zählen deren Rechte, nicht der Schalter
	x.pdhEnv.card(x.card)
	if c, _ := post(form(own, "7", "4,5", "1", x.anna)); c != http.StatusForbidden || x.stepVal(own) != "4,5|1" {
		t.Errorf("mit Karte: %d", c)
	}
}

// Was im Fenster „Punkte hier“ niemand anfasst, bleibt wörtlich stehen; zweimal Absenden schreibt einmal.
func TestTerminalRoundPointsUntouched(t *testing.T) {
	x := newRoundEnv(t, false)
	x.e.exec(`UPDATE users SET terminal_free = true WHERE id = $1::uuid`, x.term)
	own := x.step(x.sub)
	sel := "maintenance:" + x.task
	history := func() int {
		return x.e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND field_name = 'Checkliste'`, x.task)
	}
	text := "erste Zeile\nzweite Zeile\r\ndritte"
	x.e.exec(`UPDATE maintenance_task_steps SET item_type = 'text', value = $2, done = true, version = 3 WHERE id = $1::uuid`, own, text)
	page := strings.ReplaceAll(x.bar(sel, x.devCookie), "\r\n", "\n")
	if !regexp.MustCompile(`<textarea name="v:` + own + `"[^>]*>erste Zeile\nzweite Zeile\ndritte</textarea>`).MatchString(page) {
		t.Error("mehrzeiliger Text steht nicht in einem Textfeld")
	}
	send := func(v, o, n string) string {
		t.Helper()
		rec := x.postBar("/terminal/vorgaenge/punkte", "maintenance", x.task, url.Values{"who": {x.anna}, "v:" + own: {v}, "o:" + own: {o}, "n:" + own: {n}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("absenden: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Header().Get("Location")
	}
	// so sendet der Browser: Umbrüche als \r\n, das versteckte Feld unverändert
	send("erste Zeile\r\nzweite Zeile\r\ndritte", text, "3")
	if v := x.stepVal(own); v != text+"|3" || history() != 0 {
		t.Errorf("unberührter Text geändert: %q, Verlauf %d", v, history())
	}
	send("neu\r\nzwei", text, "3")
	send("neu\r\nzwei", text, "3") // doppelt abgesendet
	if v := x.stepVal(own); v != "neu\nzwei|4" {
		t.Errorf("geänderter Text: %q", v)
	}
	if n := history(); n != 1 {
		t.Errorf("doppelt abgesendet: %d Einträge im Verlauf", n)
	}
	// Leeren heißt im Verlauf nicht „erfasst“
	send("", "neu\nzwei", "4")
	if v := x.stepVal(own); v != "|5" {
		t.Errorf("geleert: %q", v)
	}
	if n := x.e.count(`SELECT COUNT(*) FROM record_history r WHERE ref_id = $1::uuid AND field_name = 'Checkliste' AND r::text LIKE '%Am Terminal zurückgesetzt%'`, x.task); n != 1 || history() != 2 {
		t.Errorf("Verlauf beim Leeren: %d von %d", n, history())
	}

	// Anlagenwert mit Auswahl: Der gespeicherte Wert steht nicht mehr in der Liste
	set := x.e.id(`INSERT INTO field_sets (module, name) VALUES ('infrastructure', $1) RETURNING id::text`, "RG Satz "+x.e.sfx)
	t.Cleanup(func() { x.e.exec(`DELETE FROM field_sets WHERE id = $1::uuid`, set) })
	field := x.e.id(`INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1::uuid, 'Farbe', 'select') RETURNING id::text`, set)
	x.e.exec(`INSERT INTO field_options (field_id, value) VALUES ($1::uuid, 'grün'), ($1::uuid, 'gelb')`, field)
	x.e.exec(`INSERT INTO field_measures (field_id, kind) VALUES ($1::uuid, 'state')`, field)
	x.e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, x.sub, set)
	x.e.exec(`UPDATE maintenance_task_steps SET measure_field_id = $2::uuid, measure_infra_id = station_infra_id, value = 'rot', done = true WHERE id = $1::uuid`, own, field)
	page = x.bar(sel, x.devCookie)
	if !strings.Contains(page, `<option value="rot" selected>`) || !strings.Contains(page, `<option value="gelb">`) {
		t.Error("gespeicherte Auswahl fehlt in der Liste oder ist nicht gewählt")
	}
	send("rot", "rot", "5")
	if v := x.stepVal(own); v != "rot|5" {
		t.Errorf("unberührte Auswahl geändert: %q", v)
	}
}

// Vom fremden Auftrag verrät das freie Terminal weder Status noch Termin noch die Zahl der übrigen Stationen, und die
// Punkte hängen am Schalter „Wartungen“ – gleich, was das Formular als Art nennt.
func TestTerminalRoundFreeHidesOrder(t *testing.T) {
	x := newRoundEnv(t, false)
	x.e.exec(`UPDATE users SET terminal_free = true WHERE id = $1::uuid`, x.term)
	own := x.step(x.sub)
	row := func() string {
		page := x.bar("", x.devCookie)
		i := strings.Index(page, "sel=maintenance:"+x.task)
		if i < 0 {
			return ""
		}
		start, end := strings.LastIndex(page[:i], "<li"), strings.Index(page[i:], "</li>")
		return page[start : i+end]
	}
	open := row()
	if open == "" {
		t.Fatal("Rundgang fehlt")
	}
	x.e.exec(`UPDATE maintenance_tasks SET status = 'in_progress', due_date = NOW() + INTERVAL '9 days' WHERE id = $1::uuid`, x.task)
	if work := row(); work != open {
		t.Errorf("Zeile verrät den Status:\n%s\n%s", open, work)
	}
	dlg := between(x.bar("maintenance:"+x.task, x.devCookie), "data-bar-dialog", "</form>")
	for _, secret := range []string{"In Arbeit", "fällig", "von 3"} {
		if dlg == "" || strings.Contains(dlg, secret) {
			t.Errorf("Fenster zeigt %q", secret)
		}
	}
	// zweite Station hier: beide mit Namen
	x.e.exec(`INSERT INTO maintenance_task_steps (task_id, station_infra_id, checklist_name, sort_order, label) VALUES ($1::uuid, $2::uuid, 'Sicht', 9, 'Leckage')`, x.task, x.plant)
	if r := row(); !strings.Contains(r, "Stationen hier: ") {
		t.Errorf("zwei Stationen hier: %s", r)
	}

	// „Wartungen“ aus: nichts zu sehen, nichts zu speichern, auch nicht mit einer anderen Art im Formular
	x.e.exec(`INSERT INTO terminal_settings (user_id, fn_wartungen) VALUES ($1::uuid, false) ON CONFLICT (user_id) DO UPDATE SET fn_wartungen = false`, x.term)
	if r := row(); strings.Contains(r, "act=punkte") {
		t.Error("ohne „Wartungen“: Knopf „Punkte hier“")
	}
	// auch ein Rundgang, den die Leiste zeigt, bekommt den Knopf nur mit „Wartungen“
	for _, on := range []bool{true, false} {
		it := vorgItem{Type: vorgMaintKind.Type, ID: x.task, Here: "Station hier"}
		p := &terminalPage{}
		p.Fn.Wartungen = on
		x.h.leisteRights(httptest.NewRequest(http.MethodGet, "/terminal/info", nil), p, vorgActor{Free: true, Modus: vorgModusOhneKarte}, false, vorgMaintKind, &it)
		if it.CanAct || it.CanPoints != on {
			t.Errorf("„Wartungen“ %v: CanAct %v, CanPoints %v", on, it.CanAct, it.CanPoints)
		}
	}
	for _, typ := range []string{"maintenance", "ticket", ""} {
		if rec := x.postBar("/terminal/vorgaenge/punkte", typ, x.task, url.Values{"who": {x.anna}, "v:" + own: {"1"}, "o:" + own: {""}, "n:" + own: {"0"}}); rec.Code != http.StatusNotFound {
			t.Errorf("ohne „Wartungen“, Art %q: %d", typ, rec.Code)
		}
	}
	if v := x.stepVal(own); v != "|0" {
		t.Errorf("ohne „Wartungen“ gespeichert: %s", v)
	}
}

// Wird der Auftrag zwischen Anzeigen und Speichern abgeschlossen, schreibt der Kern nichts mehr.
func TestTerminalRoundClosedMeanwhile(t *testing.T) {
	x := newRoundEnv(t, false)
	own, v := x.step(x.sub), 0
	in := maintenance.StepSave{TaskID: x.task, StepRef: own, Value: "1", Done: true, UserID: x.anna, Version: &v, Strict: true, OnlyOpen: true}
	for _, st := range []string{"done", "skipped"} {
		x.e.exec(`UPDATE maintenance_tasks SET status = $2::maintenance_status WHERE id = $1::uuid`, x.task, st)
		if _, err := x.h.maint.SaveStepWith(t.Context(), in); !errors.Is(err, maintenance.ErrTaskClosed) {
			t.Errorf("%s: %v", st, err)
		}
	}
	if got := x.stepVal(own); got != "|0" {
		t.Errorf("trotzdem gespeichert: %s", got)
	}
	x.e.exec(`UPDATE maintenance_tasks SET status = 'in_progress' WHERE id = $1::uuid`, x.task)
	if _, err := x.h.maint.SaveStepWith(t.Context(), in); err != nil || x.stepVal(own) != "erledigt|1" {
		t.Errorf("laufender Auftrag: %v %s", err, x.stepVal(own))
	}
}
