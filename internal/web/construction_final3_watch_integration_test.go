//go:build integration

package web

import (
	"context"
	"strings"
	"testing"
)

// R5: Schnellübersicht – Summen, Zustand, Energiewerte und Handshakes einer sichtbaren Karte (Halle)
// zählen nichts aus einer Unteranlage im Bau mit: weder bei einem Nicht-Mitglied noch bei einer an
// eine Abteilung gebundenen Rolle; das Mitglied sieht alles.
func TestConstructionFinal3PlantWatch(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("f3wm", "viewer", false)
	e.grant(mem, "infrastructure.view", "", true)
	e.member(mem)
	lim := f3Limited(e, "f3wl", "infrastructure.view")
	e.warm()
	h.forgetConstruction()
	// sichtbar: eine nicht kritische Störung an der Halle; im Bau: kritische Störung, Energiewert und
	// ein stehender Heartbeat an der Presse
	e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid)`,
		"F3W sichtbar "+e.sfx, e.halle, e.creator)
	e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'critical', 'detected', $2::uuid, $3::uuid)`,
		"F3W Bau "+e.sfx, e.presse, e.creator)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mqtt', $1, '{}', true) RETURNING id::text`, "F3W Quelle "+e.sfx)
	e.exec(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, created_by, last_value, last_received_at)
		VALUES ($1::uuid, 'f3/energie', $2::uuid, $3, '', $4::uuid, '42 kWh', now())`, conn, e.presse, "F3W Energie "+e.sfx, e.creator)
	e.exec(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, created_by, heartbeat_seconds, created_at)
		VALUES ($1::uuid, 'f3/hb', $2::uuid, $3, '', $4::uuid, 60, now() - interval '1 hour')`, conn, e.presse, "F3W Heartbeat "+e.sfx, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE title LIKE 'F3W %' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	})
	board := &watchBoard{ID: "f3", Name: "F3", Items: map[string]bool{e.halle: true}, Types: map[string]bool{}}
	card := func(uid, role string) watchCard {
		cs := h.constructionSightFor(e.ctx, uid, role)
		body := h.watchBody(e.ctx, board, false, "de", cs)
		for _, c := range body.Cards {
			if c.ID == e.halle {
				return c
			}
		}
		t.Fatalf("Karte der Halle fehlt für %s", uid)
		return watchCard{}
	}
	for who, p := range map[string][2]string{"Nicht-Mitglied": {out, "viewer"}, "Abteilungsrolle": {lim, "f3rf3wl" + e.sfx}} {
		c := card(p[0], p[1])
		if c.Faults != 1 || c.Critical != 0 || c.State() != "amber" {
			t.Errorf("%s: Karte zählt Störungen aus dem Bau mit: %d offen, %d kritisch, Zustand %s", who, c.Faults, c.Critical, c.State())
		}
		for _, en := range c.Energy {
			t.Errorf("%s: Energiewert aus dem Bau: %+v", who, en)
		}
		for _, hs := range c.Handshakes {
			t.Errorf("%s: Handshake aus dem Bau: %+v", who, hs)
		}
		if c.HandshakeDown != 0 {
			t.Errorf("%s: Handshake aus dem Bau färbt die Karte", who)
		}
	}
	c := card(mem, "viewer")
	if c.Faults != 2 || c.Critical != 1 || c.State() != "red" || len(c.Energy) != 1 || len(c.Handshakes) != 1 {
		t.Errorf("Mitglied sieht nicht alles: Störungen %d, kritisch %d, Zustand %s, Energie %d, Handshakes %d", c.Faults, c.Critical, c.State(), len(c.Energy), len(c.Handshakes))
	}
	if !strings.Contains(c.Name, "B5 Halle") {
		t.Errorf("falsche Karte %q", c.Name)
	}
}
