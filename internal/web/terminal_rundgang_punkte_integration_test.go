//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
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
		if !strings.Contains(page, "Rundgang: Sicht") || !strings.Contains(page, "Station 2 von 3 hier") {
			t.Errorf("%s: Rundgang fehlt", name)
		}
		for _, secret := range []string{"RG-Rundgang", "RG-Geheimtext", "RGHalle", "Punkt woanders", foreign, hall, `vorgaenge/beenden" class="vb-form"`} {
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
