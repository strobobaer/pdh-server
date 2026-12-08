//go:build integration

// „+“ an Auswahlfeldern (fieldsets_options.go) gegen die Labor-Datenbank: ohne Recht 403,
// mit Recht wird der Wert angelegt (Verlauf am Feldsatz), Doppelte ohne Groß-/Kleinschreibung
// 409, zu lang und leer 400, Textfeld und unbekanntes Feld 404; die Rolle bekommt das Recht
// über die Migration 265 von fieldsets.manage.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestSelectAddOption ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestSelectAddOptionIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	plain := e.user("sa-plain", "viewer", false)
	editor := e.user("sa-editor", "viewer", false)
	e.grant(editor, permFieldsetsOptions, "", true)
	e.warm()
	set := e.id(`INSERT INTO field_sets (module, name) VALUES ('infrastructure', $1) RETURNING id::text`, "SA Satz "+e.sfx)
	sel := e.id(`INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1::uuid, 'Antrieb', 'select') RETURNING id::text`, set)
	txt := e.id(`INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1::uuid, 'Notiz', 'text') RETURNING id::text`, set)
	e.exec(`INSERT INTO field_options (field_id, value, sort_order) VALUES ($1::uuid, 'Diesel', 100)`, sel)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'field_set' AND ref_id = $1::uuid`, set)
		_, _ = e.pool.Exec(bg, `DELETE FROM field_sets WHERE id = $1::uuid`, set)
	})
	up, _ := h.userByID(e.ctx, plain)
	ue, _ := h.userByID(e.ctx, editor)

	post := func(u any, fieldID, value string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/fieldsets/fields/"+fieldID+"/options", strings.NewReader(url.Values{"value": {value}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		ctx := context.WithValue(r.Context(), "user", u)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("fieldID", fieldID)
		rec := httptest.NewRecorder()
		h.FieldOptionQuickAddWeb(rec, r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rc)))
		return rec
	}
	count := func() int {
		var n int
		_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM field_options WHERE field_id = $1::uuid AND active`, sel).Scan(&n)
		return n
	}

	if rec := post(up, sel, "Elektro"); rec.Code != http.StatusForbidden || count() != 1 {
		t.Errorf("ohne Recht: %d, %d Werte", rec.Code, count())
	}
	rec := post(ue, sel, "  Elektro   Antrieb ")
	if rec.Code != http.StatusOK {
		t.Fatalf("mit Recht: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out["value"] != "Elektro Antrieb" || out["field_id"] != sel || out["id"] == "" {
		t.Errorf("Antwort: %v %s", err, rec.Body.String())
	}
	var sortOrder int
	_ = e.pool.QueryRow(e.ctx, `SELECT sort_order FROM field_options WHERE field_id = $1::uuid AND value = 'Elektro Antrieb'`, sel).Scan(&sortOrder)
	if count() != 2 || sortOrder != 110 {
		t.Errorf("angelegt: %d Werte, Reihenfolge %d", count(), sortOrder)
	}
	// Verlauf am Feldsatz: wer, was
	var who, field, val string
	if err := e.pool.QueryRow(e.ctx, `SELECT created_by::text, field_name, new_value FROM record_history WHERE ref_type = 'field_set' AND ref_id = $1::uuid`, set).Scan(&who, &field, &val); err != nil || who != editor || field != "Antrieb" || val != "Elektro Antrieb" {
		t.Errorf("Verlauf: %v %s %s %s", err, who, field, val)
	}
	// doppelt, auch in anderer Schreibweise
	for _, v := range []string{"elektro antrieb", "DIESEL"} {
		if rec := post(ue, sel, v); rec.Code != http.StatusConflict {
			t.Errorf("doppelt %q: %d", v, rec.Code)
		}
	}
	if rec := post(ue, sel, "   "); rec.Code != http.StatusBadRequest {
		t.Errorf("leer: %d", rec.Code)
	}
	if rec := post(ue, sel, strings.Repeat("x", 101)); rec.Code != http.StatusBadRequest {
		t.Errorf("zu lang: %d", rec.Code)
	}
	if rec := post(ue, sel, strings.Repeat("ä", 100)); rec.Code != http.StatusOK {
		t.Errorf("genau 100 Zeichen: %d", rec.Code)
	}
	if rec := post(ue, txt, "x"); rec.Code != http.StatusNotFound {
		t.Errorf("Textfeld: %d", rec.Code)
	}
	if rec := post(ue, "11111111-1111-4111-8111-111111111111", "x"); rec.Code != http.StatusNotFound {
		t.Errorf("unbekannt: %d", rec.Code)
	}
	if rec := post(ue, "kein-uuid", "x"); rec.Code != http.StatusNotFound {
		t.Errorf("keine Kennung: %d", rec.Code)
	}
	// inaktiver Feldsatz: kein Ergänzen
	e.exec(`UPDATE field_sets SET active = false WHERE id = $1::uuid`, set)
	if rec := post(ue, sel, "Gas"); rec.Code != http.StatusNotFound {
		t.Errorf("inaktiver Feldsatz: %d", rec.Code)
	}

	// Migration 265: Rollen und Benutzer mit fieldsets.manage überall haben auch fieldsets.options;
	// eine nur in einer Abteilung geltende Verwaltung gibt es nicht weiter.
	var missing, withManage int
	e.must(e.pool.QueryRow(e.ctx, `
		SELECT count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM role_permissions r2 JOIN permissions o ON o.id = r2.permission_id AND o.key = 'fieldsets.options'
		                  WHERE r2.role_id = rp.role_id AND r2.department_id IS NULL)), count(*)
		FROM role_permissions rp JOIN permissions m ON m.id = rp.permission_id AND m.key = 'fieldsets.manage'
		WHERE rp.department_id IS NULL`).Scan(&missing, &withManage))
	if withManage == 0 {
		t.Fatal("keine Rolle mit fieldsets.manage überall – der Test prüft nichts")
	}
	if missing != 0 {
		t.Errorf("%d Rolle(n) mit fieldsets.manage ohne fieldsets.options", missing)
	}
	// Die Migration noch einmal in einer Transaktion: abteilungsgebundene Verwaltung bekommt nichts.
	dept := e.dept("SA Abt ")
	roleG, roleD := "sa-g"+e.sfx, "sa-d"+e.sfx
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, 'G', 10), ($2, 'D', 10)`, roleG, roleD)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key IN ($1, $2)`, roleG, roleD) })
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, NULL FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'fieldsets.manage'`, roleG)
	e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT r.id, p.id, $2::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = 'fieldsets.manage'`, roleD, dept)
	uD := e.user("sa-ud", "viewer", false)
	e.grant(uD, "fieldsets.manage", dept, true)
	raw, err := os.ReadFile("../../migrations/265_fieldsets_options.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(e.ctx, string(raw)); err != nil {
		t.Fatalf("Migration 265 erneut: %v", err)
	}
	cnt := func(q, key string) int {
		var n int
		if err := tx.QueryRow(e.ctx, q, key).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const roleQ = `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id AND p.key = 'fieldsets.options' WHERE r.key = $1`
	if cnt(roleQ, roleG) != 1 {
		t.Error("Rolle mit Verwaltung überall bekam das Recht nicht")
	}
	if n := cnt(roleQ, roleD); n != 0 {
		t.Errorf("abteilungsgebundene Rolle bekam %d Recht(e)", n)
	}
	if n := cnt(`SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id AND p.key = 'fieldsets.options' WHERE up.user_id = $1::uuid`, uD); n != 0 {
		t.Errorf("abteilungsgebundener Benutzer bekam %d Recht(e)", n)
	}
}