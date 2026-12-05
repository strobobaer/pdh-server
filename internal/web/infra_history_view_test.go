package web

import (
	"strings"
	"testing"
	"time"
)

// Anlagen-Historie: Einträge zu Vorgängen einer Art ohne Ansichtsrecht erscheinen nicht – weder
// der Vorgang noch seine Maßnahmen und Kommentare, auch nicht angeheftet (wie im Reiter „Vorgänge“).
func TestInfraHistoryNeedsViewRightOfKind(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	fid := e.fault("HF-Stoerung", "x", root, maker)
	e.faultAction(fid, "HF-Massnahme", maker, time.Now())
	e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, created_by) VALUES ($1::uuid, 'fault', $2::uuid, 'HF-Kommentar', $3::uuid)`, root, fid, maker.ID)
	e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by) VALUES ($1::uuid, 'fault', $2::uuid, 'HF-Angeheftet', true, $3::uuid)`, root, fid, maker.ID)
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('HT-Ticket', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	e.exec(`INSERT INTO infrastructure_comments (infrastructure_id, text, created_by) VALUES ($1::uuid, 'HF-Frei', $2::uuid)`, root, maker.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(t.Context(), `DELETE FROM infrastructure_comments WHERE infrastructure_id = $1::uuid`, root)
		_, _ = e.pool.Exec(t.Context(), `DELETE FROM fault_actions WHERE fault_id = $1::uuid`, fid)
	})

	body := e.getInfra(e.recordsViewer("Nora", "tickets.view"), root, "").Body.String()
	for _, s := range []string{"HF-Stoerung", "HF-Massnahme", "HF-Kommentar", "HF-Angeheftet"} {
		if strings.Contains(body, s) {
			t.Errorf("ohne faults.view sichtbar: %s", s)
		}
	}
	for _, s := range []string{"HT-Ticket", "HF-Frei"} {
		if !strings.Contains(body, s) {
			t.Errorf("fehlt trotz Recht: %s", s)
		}
	}
	body = e.getInfra(e.recordsViewer("Willi", "faults.view"), root, "").Body.String()
	for _, s := range []string{"HF-Stoerung", "HF-Massnahme", "HF-Kommentar", "HF-Angeheftet", "HF-Frei"} {
		if !strings.Contains(body, s) {
			t.Errorf("mit faults.view fehlt: %s", s)
		}
	}
	if strings.Contains(body, "HT-Ticket") {
		t.Errorf("ohne tickets.view sichtbar: HT-Ticket")
	}
}
