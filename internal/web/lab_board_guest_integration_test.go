//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// Leitstand ohne Anmeldung: nur „Labor n.i.O.“ an der Anlage – kein Auftrag, keine Nummer, kein Verweis, keine Kennung.
// Anlage im Bau, nachgeprüfte Reihe und Zugriff von außen: nichts.
func TestBoardLabGuest(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	e.warm()
	h.forgetConstruction()
	order := func(infra, title string) (id, number string) {
		t.Helper()
		e.must(e.pool.QueryRow(e.ctx, `INSERT INTO lab_orders (plan_name, title, infrastructure_id, status, result, evaluated_at, on_nok_warn, charge)
			VALUES ($1, $2, $3::uuid, 'done', 'nok', NOW(), true, 'GEHEIMCHARGE') RETURNING id::text, number`, "GEHEIMPLAN "+e.sfx, title, infra).Scan(&id, &number))
		return
	}
	id, number := order(e.halle, "GEHEIMTITEL "+e.sfx)
	order(e.halle, "GEHEIMTITEL2 "+e.sfx) // zwei Prüfungen, eine Anlage: ein Hinweis
	order(e.presse, "GEHEIMBAU "+e.sfx)
	part := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "Anbauteil "+e.sfx, e.halle)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, part)
	})
	order(part, "GEHEIMTEIL "+e.sfx)
	for range 2 { // zwei Anlagen gleichen Namens: zwei Hinweise
		pump := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "Pumpe "+e.sfx, e.halle)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, pump)
		})
		order(pump, "GEHEIMPUMPE "+e.sfx)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM lab_orders WHERE plan_name = $1`, "GEHEIMPLAN "+e.sfx)
	})
	halle := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.halle)
	presse := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.presse)
	get := func(addr string) (GlobalDashboardData, string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/global/data", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.GlobalDashboardData(rec, req)
		if rec.Code != 200 {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var d GlobalDashboardData
		e.must(json.Unmarshal(rec.Body.Bytes(), &d))
		return d, rec.Body.String()
	}
	count := func(d GlobalDashboardData, name string) (n int) {
		for _, x := range d.LabHints {
			if x == name {
				n++
			}
		}
		return
	}
	d, raw := get(boardInside)
	if !d.Guest || count(d, halle) != 1 {
		t.Errorf("Hinweis an der Anlage: %v", d.LabHints)
	}
	if len(d.LabWarnings) != 0 || strings.Contains(raw, "GEHEIM") || strings.Contains(raw, id) || strings.Contains(raw, number) || strings.Contains(raw, "/lab/") {
		t.Error("Gast erfährt mehr als den Hinweis")
	}
	// Unteranlage: nur ihr Name, nicht die Anlagen darüber
	if count(d, "Anbauteil "+e.sfx) != 1 || strings.Contains(strings.Join(d.LabHints, "|"), "›") {
		t.Errorf("Pfad genannt: %v", d.LabHints)
	}
	if n := count(d, "Pumpe "+e.sfx); n != 2 {
		t.Errorf("zwei gleichnamige Anlagen: %d Hinweise", n)
	}
	if count(d, presse) != 0 {
		t.Error("Anlage im Bau genannt")
	}
	if d, _ := get("203.0.113.9:4000"); len(d.LabHints) != 0 {
		t.Errorf("von außen: %v", d.LabHints)
	}
	// nachgeprüft: weg
	if _, err := e.pool.Exec(e.ctx, `UPDATE lab_orders SET warn_settled = true WHERE plan_name = $1`, "GEHEIMPLAN "+e.sfx); err != nil {
		t.Fatal(err)
	}
	if d, _ := get(boardInside); count(d, halle) != 0 {
		t.Errorf("nachgeprüft: %v", d.LabHints)
	}
}
