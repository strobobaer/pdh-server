//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// B1: Übersicht der Import- und Export-Zuordnungen – Zuordnungen an Anlagen im Bau (samt Pfad) nennt die
// Seite einem Nicht-Mitglied nicht, auch nicht einer Rolle, die an eine Abteilung gebunden ist;
// Zuordnungen an sichtbaren Anlagen bleiben, das Mitglied sieht alles. Eine Zuordnung ohne Anlage gibt es nicht:
// import_mappings.infrastructure_id ist NOT NULL (Migration 057), der Fall frei ist deshalb eine zweite Zuordnung an der Halle.
func TestConstructionFinal3MappingsOverview(t *testing.T) {
	tmpl := loadTestTemplates(t) // vor dem Wechsel des Arbeitsverzeichnisses
	e, h, out := newFinalEnv(t)
	h.tmpl = tmpl
	t.Chdir("../..")
	mem := e.user("f3mom", "viewer", false)
	e.member(mem)
	lim := f3Limited(e, "f3mol")
	for _, uid := range []string{mem, out, lim} {
		e.grant(uid, "import.read", "", true)
		e.grant(uid, "export.read", "", true)
	}
	e.warm()
	h.forgetConstruction()
	bau, halle, frei := "F3MapBau"+e.sfx, "F3MapHalle"+e.sfx, "F3MapFrei"+e.sfx
	var imp, exp string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('import', 'mqtt', $1, '{}'::jsonb) RETURNING id::text`, "F3 Imp "+e.sfx).Scan(&imp))
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('export', 'mqtt', $1, '{}'::jsonb) RETURNING id::text`, "F3 Exp "+e.sfx).Scan(&exp))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE id = ANY($1::uuid[])`, []string{imp, exp})
	})
	for name, infra := range map[string]string{bau: e.presse, halle: e.halle, frei: e.halle} {
		var id string
		e.must(e.pool.QueryRow(e.ctx, `INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name) VALUES ($1::uuid, $2, $3::uuid, $2) RETURNING id::text`, imp, name, infra).Scan(&id))
		e.exec(`INSERT INTO export_mappings (connection_id, import_mapping_id, field_name, note, created_by) VALUES ($1::uuid, $2::uuid, $3, '', $4::uuid)`, exp, id, "F"+name, mem)
	}
	page := func(uid, path string, fn http.HandlerFunc) string {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		rec := httptest.NewRecorder()
		fn(rec, withUser(httptest.NewRequest("GET", path, nil), u))
		if rec.Code != 200 {
			t.Fatalf("%s: HTTP %d: %.200s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	pages := map[string]http.HandlerFunc{
		"/import/mappings": h.ImportMappingsOverviewPage,
		"/export/mappings": h.ExportMappingsOverviewPage,
	}
	for path, fn := range pages {
		for who, uid := range map[string]string{"Nicht-Mitglied": out, "Abteilungsrolle": lim} {
			b := page(uid, path, fn)
			if strings.Contains(b, bau) || strings.Contains(b, "B5 Presse") || strings.Contains(b, "B5 Linie") {
				t.Errorf("%s sieht die Zuordnung an der Anlage im Bau (%s)", who, path)
			}
			if !strings.Contains(b, halle) || !strings.Contains(b, frei) {
				t.Errorf("%s: Zuordnung an sichtbarer Anlage fehlt (%s)", who, path)
			}
		}
		if b := page(mem, path, fn); !strings.Contains(b, bau) || !strings.Contains(b, "B5 Presse") {
			t.Errorf("Mitglied sieht die Zuordnung an der Anlage im Bau nicht (%s)", path)
		}
	}
}
