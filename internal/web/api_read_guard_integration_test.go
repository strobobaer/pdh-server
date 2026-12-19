//go:build integration

// Lesewege der Schnittstelle (Sicherheitspaket 6a): Partner, Zeiten eines Vorgangs, Anhänge,
// Checklisten-Vorlagen. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run APIV1Read ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAPIV1ReadDirectory(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	viewer := e.user("apiview", e.roleTech, false)
	editor := e.user("apiedit", e.roleTech, false)
	e.grant(viewer, "directory.view", "", true)
	e.grant(editor, "directory.edit", "", true)
	e.warm()
	pid := e.id(`INSERT INTO business_partners (name, short_name, kind, iban, bic, bank_name, tax_no, partner_no, created_by)
		VALUES ($1, 'KZ', 'supplier', 'DE0012345', 'BICXXX', 'Testbank', 'ST-1', 'ZZ-'||$2, $3::uuid) RETURNING id::text`, "Lieferant"+e.sfx, e.sfx, tech)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM business_partners WHERE id = $1::uuid`, pid) })

	fields := func(uid, path string) map[string]any {
		t.Helper()
		w := e.call("GET", path, uid, e.roleTech, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
		var out struct{ Data map[string]any }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data
	}
	// ohne Recht: nur die Felder der Auswahlliste
	d := fields(tech, "/directory/"+pid)
	for _, k := range []string{"iban", "bic", "bank_name", "tax_no", "email", "payment_terms"} {
		if _, ok := d[k]; ok {
			t.Errorf("ohne Recht liefert die Schnittstelle %q", k)
		}
	}
	if d["name"] != "Lieferant"+e.sfx {
		t.Errorf("Name fehlt in der Auswahl: %v", d["name"])
	}
	if w := e.call("GET", "/directory", tech, e.roleTech, ""); strings.Contains(w.Body.String(), "BICXXX") || strings.Contains(w.Body.String(), "ST-1") {
		t.Errorf("Liste ohne Recht verrät Kontodaten: %s", w.Body.String())
	}
	// mit „Partner ansehen“: Stammdaten, aber keine Kontoverbindung
	d = fields(viewer, "/directory/"+pid)
	if d["tax_no"] != "ST-1" {
		t.Errorf("Ansicht ohne Steuernummer: %v", d["tax_no"])
	}
	for _, k := range []string{"iban", "bic", "bank_name"} {
		if _, ok := d[k]; ok {
			t.Errorf("Ansicht ohne Bearbeiten-Recht liefert %q", k)
		}
	}
	// mit „Partner bearbeiten“: alles
	if d = fields(editor, "/directory/"+pid); d["iban"] != "DE0012345" {
		t.Errorf("Bearbeiter sieht die IBAN nicht: %v", d["iban"])
	}
}

func TestAPIV1ReadTimeRef(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	other := e.user("apiother", e.roleTech, false)
	boss := e.user("apiboss", e.roleTech, false)
	e.grant(boss, "timetracking.view_all", "", true)
	// Recht der Seite (Ansicht) – ohne dieses oder Beteiligung gibt es auch keine Zeiten des Vorgangs
	e.grant(tech, "tickets.view", "", true)
	e.grant(boss, "tickets.view", "", true)
	e.warm()
	ticket := e.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, "zeit"+e.sfx, other)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE ref_id = $1::uuid`, ticket) })
	for _, uid := range []string{tech, other} {
		e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '3 hours', now() - interval '2 hours', 60)`, uid, ticket)
	}
	count := func(uid string) int {
		t.Helper()
		w := e.call("GET", "/time/ref/ticket/"+ticket, uid, e.roleTech, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var out struct{ Data []map[string]any }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return len(out.Data)
	}
	if n := count(tech); n != 1 {
		t.Errorf("ohne Recht: %d Buchungen, erwartet nur die eigene", n)
	}
	if n := count(boss); n != 2 {
		t.Errorf("mit „Zeiten aller sehen“: %d Buchungen, erwartet 2", n)
	}
	if w := e.call("GET", "/time/ref/gibtsnicht/"+ticket, boss, e.roleTech, ""); w.Code != http.StatusNotFound {
		t.Errorf("unbekannte Art: %d, erwartet 404", w.Code)
	}
}

func TestAPIV1ReadAttachmentsAndChecklists(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apitech", e.roleTech, false)
	viewer := e.user("apiview", e.roleTech, false)
	e.grant(viewer, "tickets.view", "", true)
	e.grant(viewer, "maintenance.view", "", true)
	// nur Bearbeiten/Erledigen (Menüpunkt erscheint nach nav.go trotzdem): Galerie und Checklisten gehen
	editor := e.user("apiedit", e.roleTech, false)
	e.grant(editor, "tickets.edit", "", true)
	e.grant(editor, "maintenance.complete", "", true)
	e.warm()
	ticket := e.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, "anh"+e.sfx, viewer)
	_ = ticket
	other := e.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, "anh2"+e.sfx, viewer)
	for _, c := range []struct {
		uid  string
		path string
		want int
	}{
		{tech, "/attachments/ticket/" + other, http.StatusForbidden},       // ohne Ansichtsrecht der Art
		{viewer, "/attachments/ticket/" + other, http.StatusOK},            // mit Recht
		{viewer, "/attachments/gibtsnicht/" + other, http.StatusNotFound},  // unbekannte Art
		{tech, "/maintenance/checklists", http.StatusForbidden},
		{viewer, "/maintenance/checklists", http.StatusOK},
		{editor, "/attachments/ticket/" + other, http.StatusOK},            // nur tickets.edit
		{editor, "/maintenance/checklists", http.StatusOK},                 // nur maintenance.complete
		{editor, "/time/ref/ticket/" + other, http.StatusOK},               // Zeiten: dasselbe Recht der Seite
		{tech, "/time/ref/ticket/" + other, http.StatusForbidden},
		{tech, "/%61ttachments/ticket/" + other, http.StatusBadRequest},    // nicht-kanonische Schreibweise
	} {
		if w := e.call("GET", c.path, c.uid, e.roleTech, ""); w.Code != c.want {
			t.Errorf("GET %s: %d, erwartet %d (%s)", c.path, w.Code, c.want, w.Body.String())
		}
	}
	// Beteiligte (Ersteller/zuständig) sehen die Anhänge ihres Tickets auch ohne Ansichtsrecht
	mine := e.id(`INSERT INTO tickets (title, description, created_by, assigned_to) VALUES ($1, '', $2::uuid, $2::uuid) RETURNING id::text`, "anh3"+e.sfx, tech)
	if w := e.call("GET", "/attachments/ticket/"+mine, tech, e.roleTech, ""); w.Code != http.StatusOK {
		t.Errorf("Beteiligte: %d, erwartet 200", w.Code)
	}
}
