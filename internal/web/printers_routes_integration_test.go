//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// Drucker anlegen, ändern, als Standard setzen und löschen – jede Art, über die Routen des Programms.
func TestPrinterRoutes(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("drucker-a", "admin", false)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM printers WHERE name LIKE '%'||$1::text`, e.sfx)
	})
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t), jwtSecret: matSecret, users: users.NewService(users.NewRepository(e.pool), matSecret, 1)}
	gate := h.PermissionGateMiddleware(h.Routes())
	field := "" // beanstandetes Feld der letzten Antwort
	post := func(path string, form url.Values) (notice, fail string) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: matSign(t, matSecret, jwt.MapClaims{"sub": admin})})
		gate.ServeHTTP(w, req)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%s: HTTP %d %.300s", path, w.Code, w.Body)
		}
		field = locQuery(w, "feld")
		return locQuery(w, "notice"), locQuery(w, "err")
	}
	for kind, form := range map[string]url.Values{
		"network": {"network_host": {"10.1.2.3"}, "network_port": {"9100"}, "network_protocol": {"raw"}},
		"zebra":   {"zebra_host": {"10.1.2.4"}, "zebra_dpi": {"203"}, "zebra_label_width_mm": {"100"}, "zebra_label_height_mm": {"50"}},
		"dymo":    {"dymo_printer_name": {"DYMO LabelWriter 450"}, "dymo_service_port": {"41951"}},
	} {
		// Die Vorgabe gilt je Art: vorhandene Drucker dieser Art sollen nicht stören
		var ids []string
		for _, no := range []string{"eins ", "zwei "} {
			form.Set("kind", kind)
			form.Set("name", kind+" "+no+e.sfx)
			form.Set("enabled", "on")
			if notice, fail := post("/admin/printers", form); fail != "" || !strings.Contains(notice, "angelegt") {
				t.Fatalf("%s anlegen: %q %q", kind, notice, fail)
			}
			ids = append(ids, e.id(`SELECT id::text FROM printers WHERE name = $1`, form.Get("name")))
		}
		form.Set("printer_id", ids[0])
		form.Set("name", kind+" neu "+e.sfx)
		form.Set("location", "Halle 2")
		if _, fail := post("/admin/printers", form); fail != "" || e.id(`SELECT name || '|' || location FROM printers WHERE id = $1::uuid`, ids[0]) != kind+" neu "+e.sfx+"|Halle 2" {
			t.Errorf("%s ändern: %q", kind, fail)
		}
		for _, id := range ids {
			if _, fail := post("/admin/printers/"+id+"/default", nil); fail != "" || e.id(`SELECT string_agg(id::text, ',') FROM printers WHERE kind = $1 AND is_default`, kind) != id {
				t.Errorf("%s als Standard: %q", kind, fail)
			}
		}
		if kind != "dymo" { // der Server selbst ist kein Drucker, egal über welches Protokoll
			for _, host := range []string{"127.0.0.1", "localhost", "::1", "169.254.169.254", "0.0.0.0"} {
				form.Set(kind+"_host", host)
				if _, fail := post("/admin/printers", form); !strings.Contains(fail, "nicht erlaubt") || field != kind+"_host" {
					t.Errorf("%s mit Adresse %s: %q Feld %q", kind, host, fail, field)
				}
			}
		}
		for _, id := range ids {
			if notice, fail := post("/admin/printers/"+id+"/delete", nil); fail != "" || notice == "" || e.count(`SELECT COUNT(*) FROM printers WHERE id = $1::uuid`, id) != 0 {
				t.Errorf("%s löschen: %q", kind, fail)
			}
		}
	}
	// Datenbankfehler nie im Wortlaut
	if _, fail := post("/admin/printers", url.Values{"printer_id": {"kein-drucker"}, "name": {"x y"}}); fail == "" || strings.Contains(fail, "SQLSTATE") || strings.Contains(fail, "no rows") {
		t.Errorf("unbekannter Drucker: %q", fail)
	}
}
