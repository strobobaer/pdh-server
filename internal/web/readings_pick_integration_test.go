//go:build integration

// Messwerte direkt an der Anlage (0.82.231): ein Feld des Stamms aufnehmen, einen neuen Messwert anlegen;
// beides gilt nur an dieser Anlage und erscheint bei jeder Wartung automatisch als Checklistenpunkt.
package web

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"pdh/internal/core/readings"
)

func TestReadingPickAndCreateAtAsset(t *testing.T) {
	e := newReadEnv(t)
	// zweite Anlage mit demselben Feldsatz: darf von allem nichts merken
	other := e.infra("Andere ", e.dA, "")
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, other, e.set)
	free := e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Max. Druck', 'number', 'bar') RETURNING id::text`, e.set)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM field_sets WHERE name LIKE 'Messwerte: %' AND id IN (SELECT field_set_id FROM record_field_sets WHERE record_id = $1::uuid)`, e.asset)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, other)
	})
	editor := e.person("pk", "infrastructure.view", "infrastructure.edit")
	viewer := e.person("pv", "infrastructure.view")
	call := func(uid, path, pattern string, fn http.HandlerFunc, v url.Values) int {
		return e.serve(pattern, fn, e.req("POST", path, uid, v)).Code
	}
	names := func(infra string) map[string]bool {
		cs, err := readings.Configs(e.ctx, e.pool, infra, true)
		e.must(err)
		m := map[string]bool{}
		for _, c := range cs {
			m[c.Name] = true
		}
		return m
	}

	// Kandidaten: das freie Feld, nicht die schon vorhandenen Messgrößen
	got := e.h.measureCandidates(e.ctx, e.asset, "")
	if len(got) != 1 || got[0].FieldID != free {
		t.Fatalf("Kandidaten: %+v", got)
	}

	// ohne Recht zum Bearbeiten geht nichts
	if c := call(viewer, "/infrastructure/"+e.asset+"/measures-add", "/infrastructure/{id}/measures-add", e.h.InfraMeasureAddWeb, url.Values{"field": {free}}); c != http.StatusForbidden {
		t.Errorf("Aufnehmen ohne Recht: %d", c)
	}
	if c := call(viewer, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb, url.Values{"name": {"X"}}); c != http.StatusForbidden {
		t.Errorf("Anlegen ohne Recht: %d", c)
	}

	// aufnehmen: gilt nur an dieser Anlage
	if c := call(editor, "/infrastructure/"+e.asset+"/measures-add", "/infrastructure/{id}/measures-add", e.h.InfraMeasureAddWeb, url.Values{"field": {free}}); c != http.StatusOK {
		t.Fatalf("Aufnehmen: %d", c)
	}
	if !names(e.asset)["Max. Druck"] || names(other)["Max. Druck"] {
		t.Errorf("Aufnehmen: an der Anlage %v, an der anderen %v", names(e.asset), names(other))
	}
	if n := len(e.h.measureCandidates(e.ctx, e.asset, "")); n != 0 {
		t.Errorf("aufgenommenes Feld ist noch Kandidat (%d)", n)
	}
	// dasselbe Feld an der anderen Anlage ist weiter wählbar
	if n := len(e.h.measureCandidates(e.ctx, other, "")); n != 1 {
		t.Errorf("andere Anlage: %d Kandidaten", n)
	}

	// neu anlegen: Zahl mit Grenzen und Ja/Nein
	if c := call(editor, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb,
		url.Values{"name": {"Öldruck"}, "type": {"number"}, "unit": {"bar"}, "min": {"1"}, "max": {"4"}}); c != http.StatusOK {
		t.Fatalf("Anlegen: %d", c)
	}
	if c := call(editor, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb,
		url.Values{"name": {"Sichtprüfung"}, "type": {"checkbox"}}); c != http.StatusOK {
		t.Fatalf("Anlegen Ja/Nein: %d", c)
	}
	n := names(e.asset)
	if !n["Öldruck"] || !n["Sichtprüfung"] || names(other)["Öldruck"] {
		t.Errorf("Anlegen: %v / andere %v", n, names(other))
	}
	var oil string
	for _, c := range func() []readings.Config { cs, _ := readings.Configs(e.ctx, e.pool, e.asset, true); return cs }() {
		if c.Name == "Öldruck" {
			oil = c.FieldID
			if c.Min == nil || *c.Min != 1 || c.Max == nil || *c.Max != 4 || c.Unit != "bar" {
				t.Errorf("Grenzen oder Einheit: %+v", c)
			}
		}
	}
	// derselbe Name noch einmal: sauber abgewiesen, nichts doppelt
	call(editor, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb, url.Values{"name": {"Öldruck"}})
	if e.count(`SELECT count(*) FROM field_defs f JOIN field_measures m ON m.field_id = f.id WHERE f.name = 'Öldruck' AND m.opt_in AND f.id = $1::uuid`, oil) != 1 {
		t.Error("Messwert doppelt angelegt")
	}
	// Zeitabstand und Pflicht beim Anlegen
	if c := call(editor, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb,
		url.Values{"name": {"Ölstand"}, "type": {"number"}, "cycle_type": {"time"}, "cycle_count": {"3"}, "cycle_unit": {"week"}, "required": {"1"}}); c != http.StatusOK {
		t.Fatalf("Anlegen mit Zeitabstand: %d", c)
	}
	if e.count(`SELECT count(*) FROM field_defs f JOIN field_measures m ON m.field_id = f.id
		WHERE f.name = 'Ölstand' AND m.cycle_type = 'time' AND m.cycle_unit = 'week' AND m.cycle_count = 3 AND m.required`) != 1 {
		t.Error("Zeitabstand oder Pflicht nicht gespeichert")
	}
	// Zeitabstand ohne Zahl: abgelehnt, nichts angelegt
	call(editor, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb,
		url.Values{"name": {"OhneZahl"}, "cycle_type": {"time"}, "cycle_count": {"0"}, "cycle_unit": {"day"}})
	if names(e.asset)["OhneZahl"] {
		t.Error("Messwert mit Zeitabstand 0 angelegt")
	}
	// ungültige Grenzen werden abgelehnt, ohne etwas anzulegen
	call(editor, "/infrastructure/"+e.asset+"/measures-new", "/infrastructure/{id}/measures-new", e.h.InfraMeasureNewWeb, url.Values{"name": {"Falsch"}, "min": {"5"}, "max": {"1"}})
	if names(e.asset)["Falsch"] {
		t.Error("Messwert mit Min über Max angelegt")
	}
}
