//go:build integration

package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

// R4: Auswertung Stillstand – Anlagen im Bau (Auswahl, Pfade, Stillstände) nennt die Seite einem
// Nicht-Mitglied nicht, auch nicht einer Rolle, die an eine Abteilung gebunden ist; das Mitglied sieht sie.
func TestConstructionFinal3DowntimeReport(t *testing.T) {
	tmpl := loadTestTemplates(t) // vor dem Wechsel des Arbeitsverzeichnisses
	e, h, out := newFinalEnv(t)
	h.tmpl = tmpl
	t.Chdir("../..") // Vorlagen per ParseFiles wie im Betrieb
	mem := e.user("f3dtm", "viewer", false)
	e.grant(mem, permDowntimeView, "", true)
	e.grant(mem, "infrastructure.view", "", true)
	e.member(mem)
	e.grant(out, permDowntimeView, "", true)
	lim := f3Limited(e, "f3dtl", permDowntimeView)
	e.warm()
	h.forgetConstruction()
	bau, halle := "F3Bau"+e.sfx, "F3Halle"+e.sfx
	e.exec(`INSERT INTO downtimes (infrastructure_id, reason_id, reason_name, started_at, ended_at) VALUES
		($1::uuid, (SELECT id FROM downtime_reasons LIMIT 1), $3, now() - interval '3 hours', now() - interval '2 hours'),
		($2::uuid, (SELECT id FROM downtime_reasons LIMIT 1), $4, now() - interval '3 hours', now() - interval '2 hours')`,
		e.presse, e.halle, bau, halle)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM downtimes WHERE reason_name IN ($1, $2)`, bau, halle)
	})
	page := func(uid, query string) string {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		rec := httptest.NewRecorder()
		h.DowntimePage(rec, withUser(httptest.NewRequest("GET", "/downtime?days=90&work=0"+query, nil), u))
		if rec.Code != 200 {
			t.Fatalf("HTTP %d: %.200s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	for who, uid := range map[string]string{"Nicht-Mitglied": out, "Abteilungsrolle": lim} {
		for _, q := range []string{"", "&infra=" + e.linie, "&infra=" + e.presse, "&infra=" + e.halle} {
			b := page(uid, q)
			if strings.Contains(b, "B5 Presse") || strings.Contains(b, "B5 Linie") || strings.Contains(b, bau) {
				t.Errorf("%s sieht die Anlage im Bau in der Stillstand-Auswertung (%q)", who, q)
			}
		}
		if b := page(uid, ""); !strings.Contains(b, "B5 Halle") || !strings.Contains(b, halle) {
			t.Errorf("%s: sichtbare Halle samt Stillstand fehlt", who)
		}
	}
	// Werks-Kennzahlen zählen Anlagen im Bau für niemanden (Entwurf 4.3); an der Anlage selbst sieht das Mitglied sie
	if b := page(mem, "&infra="+e.presse); !strings.Contains(b, "B5 Presse") || !strings.Contains(b, bau) {
		t.Errorf("Mitglied sieht die Anlage im Bau nicht in ihrer eigenen Stillstand-Auswertung")
	}
}
