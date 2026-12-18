//go:build integration

// Schlusskorrektur Projektmodus B1, Runde 2 (R1–R5, K1–K5 aus final-fixes-2.md).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstructionFinal3' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// f3Limited: Person mit einer Rolle, die an die Abteilung A gebunden ist (s.All = false), mit den
// genannten Rechten in dieser Abteilung. Kein Mitglied, kein Sonderrecht.
func f3Limited(e *b5Env, name string, perms ...string) string {
	e.t.Helper()
	role := "f3r" + name + e.sfx
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'F3', 10, $2::uuid)`, role, e.deptA)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	uid := e.user(name, role, false)
	for _, p := range perms {
		e.grant(uid, p, e.deptA, true)
	}
	e.warm()
	return uid
}

// R1: die Anlagenliste der Leitstand-Tafel (/global/data) zeigt keine Anlage im Bau und keine
// Unteranlage davon – weder Gästen noch Nicht-Mitgliedern (global oder auf eine Abteilung begrenzt);
// Mitglieder sehen sie, die sichtbare Halle bleibt immer.
func TestConstructionFinal3LeitstandInfra(t *testing.T) {
	e, h, out := newFinalEnv(t)
	mem := e.user("f3mem", "viewer", false)
	e.grant(mem, "infrastructure.view", "", true)
	e.member(mem)
	lim := f3Limited(e, "f3lim", "infrastructure.view")
	e.warm()
	h.forgetConstruction()
	infra := func(uid string) string {
		req := httptest.NewRequest("GET", "/global/data", nil)
		req.RemoteAddr = "10.10.20.5:4000" // Firmennetz: Gäste sehen die Tafel nur dort (Sicherheitspaket 2)
		if uid != "" {
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
		}
		rec := httptest.NewRecorder()
		h.GlobalDashboardData(rec, req)
		if rec.Code != 200 {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		var d GlobalDashboardData
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		for _, o := range d.Infrastructure {
			sb.WriteString(o.ID + "|" + o.Name + "\n")
		}
		return sb.String()
	}
	for who, uid := range map[string]string{"Gast": "", "Nicht-Mitglied": out, "Abteilungsrolle": lim} {
		got := infra(uid)
		if !strings.Contains(got, e.halle) {
			t.Errorf("%s: sichtbare Halle fehlt", who)
		}
		for _, id := range []string{e.linie, e.presse} {
			if strings.Contains(got, id) {
				t.Errorf("%s sieht Anlage im Bau %s in /global/data", who, id)
			}
		}
		if strings.Contains(got, "B5 Linie") || strings.Contains(got, "B5 Presse") {
			t.Errorf("%s sieht Namen aus dem Bau", who)
		}
	}
	got := infra(mem)
	for _, id := range []string{e.halle, e.linie, e.presse} {
		if !strings.Contains(got, id) {
			t.Errorf("Mitglied sieht %s nicht", id)
		}
	}
}
