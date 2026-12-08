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

	// Migration 265: Rollen mit fieldsets.manage haben auch fieldsets.options
	var missing int
	_ = e.pool.QueryRow(e.ctx, `
		SELECT count(*) FROM role_permissions rp JOIN permissions m ON m.id = rp.permission_id AND m.key = 'fieldsets.manage'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions r2 JOIN permissions o ON o.id = r2.permission_id AND o.key = 'fieldsets.options'
		                  WHERE r2.role_id = rp.role_id AND r2.department_id IS NULL)`).Scan(&missing)
	if missing != 0 {
		t.Errorf("%d Rolle(n) mit fieldsets.manage ohne fieldsets.options", missing)
	}
}
