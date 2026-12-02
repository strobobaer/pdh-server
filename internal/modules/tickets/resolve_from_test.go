package tickets

import (
	"errors"
	"testing"
)

// ResolveFrom (Board per Ziehen) schließt nur ab, wenn das Ticket noch den erwarteten
// Status hat – auch das abschließende Update selbst ist bedingt (Wettlauf zwischen
// Vorprüfung und Update, z. B. normaler Abschluss am anderen Server).
func TestResolveFromConditional(t *testing.T) {
	e := rcSetup(t)
	id := e.ticket("ResolveFrom", false)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM ticket_actions WHERE ticket_id = $1::uuid`, id)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM tickets WHERE id = $1::uuid`, id)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM users WHERE id = $1::uuid`, e.uid)
	})
	_, err := e.svc.AddAction(e.ctx, id, "gemacht", e.uid)
	e.must(err)

	// falscher erwarteter Status: nichts geschrieben
	if ok, err := e.svc.ResolveFrom(e.ctx, id, "pending", "Lösung", "", e.uid, true); ok || err != nil {
		t.Fatalf("falscher Status: ok=%v err=%v", ok, err)
	}
	if s, archived, _ := e.state(id); s != "open" || archived {
		t.Fatalf("Status %q archiviert=%v, erwartet offen", s, archived)
	}
	// abschließendes Update allein: bedingt
	if err := e.svc.repo.resolveFrom(e.ctx, id, "in_progress", true, "x", "", e.uid, true); !errors.Is(err, errStatusChanged) {
		t.Fatalf("bedingtes Update: %v", err)
	}
	// richtiger Status: abgeschlossen; zweiter Versuch: inzwischen geändert
	if ok, err := e.svc.ResolveFrom(e.ctx, id, "open", "Lösung", "", e.uid, true); !ok || err != nil {
		t.Fatalf("Abschluss: ok=%v err=%v", ok, err)
	}
	// erledigt, archiviert erst der Tageslauf (0.82.102)
	if s, archived, _ := e.state(id); s != "resolved" || archived {
		t.Fatalf("Status %q archiviert=%v", s, archived)
	}
	if ok, err := e.svc.ResolveFrom(e.ctx, id, "open", "Lösung", "", e.uid, true); ok || err != nil {
		t.Fatalf("zweiter Abschluss: ok=%v err=%v", ok, err)
	}
	var hist int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND action = 'resolved'`, id).Scan(&hist))
	if hist != 1 {
		t.Errorf("Verlaufseinträge „gelöst“: %d, erwartet 1", hist)
	}
	// ohne erwarteten Status lehnt ResolveFrom ab
	if _, err := e.svc.ResolveFrom(e.ctx, id, "", "x", "", e.uid, true); err == nil {
		t.Error("leerer erwarteter Status angenommen")
	}
	// der normale Abschluss (Assistent, Leitstand, Detailseite) nach dem Board:
	// schließt nicht noch einmal ab, Lösung und Verlauf bleiben
	if err := e.svc.Resolve(e.ctx, id, "Überschrieben", "Andere Ursache", e.uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("zweiter Abschluss über Resolve: %v, erwartet ErrAlreadyClosed", err)
	}
	var res, rc string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(resolution,''), COALESCE(root_cause,'') FROM tickets WHERE id = $1::uuid`, id).Scan(&res, &rc))
	if res != "Lösung" || rc == "Andere Ursache" {
		t.Errorf("Lösung/Ursache überschrieben: %q / %q", res, rc)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND action = 'resolved'`, id).Scan(&hist))
	if hist != 1 {
		t.Errorf("Verlaufseinträge „gelöst“ nach zweitem Resolve: %d, erwartet 1", hist)
	}
	// abschließendes Update allein: auch ohne erwarteten Status nur für offene Tickets
	if err := e.svc.repo.resolveFrom(e.ctx, id, "", true, "x", "", e.uid, true); !errors.Is(err, ErrAlreadyClosed) {
		t.Fatalf("bedingtes Abschluss-Update ohne Status: %v", err)
	}
}
