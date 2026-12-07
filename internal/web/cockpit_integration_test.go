//go:build integration

// Cockpit der Core-Einstellungen gegen die Labor-Datenbank (Baum und Detail Paket 3a, Aufgabe 12):
// Zusammenstellung je Person in user_widget_layouts (Migration `user_widget_layouts`), Firmenvorgabe nur mit
// system.ui_defaults überall, Startseite unberührt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Cockpit' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCockpitStoreIntegration(t *testing.T) {
	e := newSREnv(t)
	bg := context.Background()
	// Firmenvorgabe sichern und für den Test leeren
	var oldDefault *string
	_ = e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultCockpit).Scan(&oldDefault)
	t.Cleanup(func() {
		if oldDefault == nil {
			_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, keyDefaultCockpit)
		} else {
			_, _ = e.pool.Exec(bg, `UPDATE app_settings SET value = $2 WHERE key = $1`, keyDefaultCockpit, *oldDefault)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, defaultsInfoKey("cockpit"))
	})
	e.exec(`DELETE FROM app_settings WHERE key = $1`, keyDefaultCockpit)

	backup := e.newFrameUser("ckbak", "system.backup")
	firm := e.newFrameUser("ckfirm", permManageRoles, permUIDefaults)
	firmDept := e.newFrameUser("ckfirmd", permManageRoles, permUIDefaults+"@"+e.dA) // Vorgaben nur in einer Abteilung
	none := e.newFrameUser("cknone", "tickets.view")
	e.exec(`UPDATE users SET dashboard_widgets = '[{"id":"s1","type":"note","size":1}]'::jsonb WHERE id = $1::uuid`, backup)
	e.warm()
	e.inRepoRoot()

	// K1: die schlanken Kopfdaten der Cockpit-Routen (cockpitBase) entscheiden je Widget genau wie
	// das volle baseData der Seite – auch für Rechte nur in einer Abteilung und am Leitstand.
	for _, uid := range []string{backup, firm, firmDept, none} {
		for _, visit := range []bool{false, true} {
			r := e.req("GET", "/core/settings/cockpit/w/c1", uid, nil)
			if visit {
				r.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
			}
			full := e.h.baseData(r, "core-settings", "", "")
			slim := e.h.cockpitBase(r)
			cf, cs := e.h.cockpitCan(r, &full), e.h.cockpitCan(r, &slim)
			for _, d := range cockpitDefs {
				if cf(d.Perm) != cs(d.Perm) {
					t.Errorf("%s (Leitstand %v), %s: schlank %v, voll %v", uid, visit, d.Type, cs(d.Perm), cf(d.Perm))
				}
			}
		}
	}

	post := func(uid, path string, body string, form url.Values) *httptest.ResponseRecorder {
		var r *http.Request
		if form != nil {
			r = e.req("POST", path, uid, form)
		} else {
			r = e.req("POST", path, uid, nil)
			r.Body = httpBody(body)
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		switch path {
		case "/core/settings/cockpit/widgets":
			e.h.CockpitWidgetsSaveWeb(w, r)
		case "/core/settings/cockpit/default":
			e.h.CockpitDefaultWeb(w, r)
		}
		return w
	}
	rows := func(uid string) (n int, widgets string) {
		_ = e.pool.QueryRow(bg, `SELECT COUNT(*), COALESCE(MAX(widgets::text), '') FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'cockpit'`, uid).Scan(&n, &widgets)
		return n, widgets
	}
	types := func(list []WidgetInstance) string {
		var s []string
		for _, w := range list {
			s = append(s, w.Type)
		}
		return strings.Join(s, " ")
	}
	startBefore := func(uid string) string {
		var s string
		_ = e.pool.QueryRow(bg, `SELECT COALESCE(dashboard_widgets::text, '') FROM users WHERE id = $1::uuid`, uid).Scan(&s)
		return s
	}

	// Speichern legt genau eine Zeile (Person, 'cockpit') an; die Startseite bleibt
	start := startBefore(backup)
	if w := post(backup, "/core/settings/cockpit/widgets", `{"widgets":[{"id":"c1","type":"cockpit_backup","size":2},{"id":"c2","type":"note","size":1}]}`, nil); w.Code != http.StatusOK {
		t.Fatalf("Speichern: HTTP %d %s", w.Code, w.Body.String())
	}
	if n, ws := rows(backup); n != 1 || !strings.Contains(ws, "cockpit_backup") || strings.Contains(ws, `"note"`) {
		t.Errorf("Zeile nach dem Speichern: %d %s", n, ws)
	}
	if got := startBefore(backup); got != start {
		t.Errorf("Startseite verändert: %s → %s", start, got)
	}
	if got := types(cockpitBoard.Load(e.h, bg, backup)); got != "cockpit_backup" {
		t.Errorf("Laden der eigenen Zusammenstellung: %q", got)
	}
	// Fragment des eigenen Widgets lädt aus der Datenbank
	rr := e.req("GET", "/core/settings/cockpit/w/c1", backup, nil)
	if w := e.serve("/core/settings/cockpit/w/{id}", e.h.CockpitWidgetWeb, rr); w.Code != http.StatusOK ||
		strings.Contains(w.Body.String(), "Konnte nicht geladen werden") || strings.Contains(w.Body.String(), "Keine Berechtigung") ||
		!strings.Contains(w.Body.String(), `class="ck-lines"`) || !strings.Contains(w.Body.String(), "Letzte erfolgreiche") ||
		!strings.Contains(w.Body.String(), `class="dw-more" href="`+settingsLeafIndex["nav:backup"].Href+`"`) {
		t.Errorf("Fragment Sicherung: HTTP %d %.600s", w.Code, w.Body.String())
	}
	for _, typ := range []string{"cockpit_warnings", "cockpit_version"} {
		rr = e.req("GET", "/core/settings/cockpit/w/new?type="+typ, backup, nil)
		w := e.serve("/core/settings/cockpit/w/{id}", e.h.CockpitWidgetWeb, rr)
		denied := strings.Contains(w.Body.String(), "Keine Berechtigung.")
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Konnte nicht geladen werden") || denied != (typ == "cockpit_version") {
			t.Errorf("Vorschau %s: HTTP %d %.300s", typ, w.Code, w.Body.String())
		}
	}

	// Zurücksetzen löscht die Zeile → Code-Vorgabe; mit Firmenvorgabe → Firmenvorgabe
	if w := post(backup, "/core/settings/cockpit/widgets", `{"reset":true}`, nil); w.Code != http.StatusOK {
		t.Fatalf("Zurücksetzen: HTTP %d", w.Code)
	}
	if n, _ := rows(backup); n != 0 {
		t.Errorf("Zeile nach dem Zurücksetzen: %d", n)
	}
	if got := types(cockpitBoard.Load(e.h, bg, backup)); got != types(defaultCockpitWidgets()) {
		t.Errorf("ohne Firmenvorgabe: %q", got)
	}

	// Firmenvorgabe: ohne Recht (auch nur in einer Abteilung) 403 und app_settings unverändert
	e.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ($1, 'unverändert', NOW())`, keyDefaultCockpit)
	for _, uid := range []string{backup, firmDept, none} {
		if w := post(uid, "/core/settings/cockpit/default", "", url.Values{"action": {"set"}}); w.Code != http.StatusForbidden {
			t.Errorf("Firmenvorgabe ohne Recht überall: HTTP %d", w.Code)
		}
	}
	var v string
	e.must(e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultCockpit).Scan(&v))
	if v != "unverändert" {
		t.Errorf("app_settings ohne Recht verändert: %q", v)
	}
	// mit Recht: eigene Zusammenstellung wird Firmenvorgabe, die eigene Zeile entfällt
	if w := post(firm, "/core/settings/cockpit/widgets", `{"widgets":[{"id":"f1","type":"cockpit_mail","size":2}]}`, nil); w.Code != http.StatusOK {
		t.Fatalf("Speichern (Firma): HTTP %d", w.Code)
	}
	if w := post(firm, "/core/settings/cockpit/default", "", url.Values{"action": {"set"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("Firmenvorgabe setzen: HTTP %d %s", w.Code, w.Body.String())
	}
	e.must(e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultCockpit).Scan(&v))
	var firmList []WidgetInstance
	if json.Unmarshal([]byte(v), &firmList) != nil || types(firmList) != "cockpit_mail" {
		t.Errorf("Firmenvorgabe: %q", v)
	}
	if n, _ := rows(firm); n != 0 {
		t.Errorf("eigene Zeile nach „Als Standard für alle“: %d", n)
	}
	if got := types(cockpitBoard.Load(e.h, bg, backup)); got != "cockpit_mail" {
		t.Errorf("Person ohne eigene Zusammenstellung sieht nicht die Firmenvorgabe: %q", got)
	}
	// Werksvorgabe: Firmenvorgabe leer → Code-Vorgabe
	if w := post(firm, "/core/settings/cockpit/default", "", url.Values{"action": {"reset"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("Werksvorgabe: HTTP %d", w.Code)
	}
	if got := types(cockpitBoard.Load(e.h, bg, backup)); got != types(defaultCockpitWidgets()) {
		t.Errorf("nach der Werksvorgabe: %q", got)
	}

	// ohne Cockpit-Widget (none sieht nur das Blatt „Kategorien“, das jede Person sieht): weder Speichern noch Fragment
	if w := post(none, "/core/settings/cockpit/widgets", `{"widgets":[]}`, nil); w.Code != http.StatusForbidden {
		t.Errorf("Speichern ohne Recht: HTTP %d", w.Code)
	}
	if n, _ := rows(none); n != 0 {
		t.Errorf("Zeile ohne Recht angelegt: %d", n)
	}

	// Löschen der Person entfernt ihre Zusammenstellung
	if w := post(backup, "/core/settings/cockpit/widgets", `{"widgets":[{"id":"c1","type":"cockpit_backup","size":2}]}`, nil); w.Code != http.StatusOK {
		t.Fatalf("Speichern: HTTP %d", w.Code)
	}
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, backup)
	e.exec(`DELETE FROM users WHERE id = $1::uuid`, backup)
	if n, _ := rows(backup); n != 0 {
		t.Errorf("Zeile nach dem Löschen der Person: %d", n)
	}
}

// F4 (Korrekturrunde der Schlussprüfung): Scheitert beim „Als Standard für alle“ das Lesen der eigenen
// Zusammenstellung, wird nie die Vorgabe des Programms zur Firmenvorgabe: nichts geschrieben, die eigene
// Zeile bleibt, Antwort „Nicht gespeichert“ ohne Wortlaut der Datenbank.
func TestCockpitDefaultReadErrorIntegration(t *testing.T) {
	e := newSREnv(t)
	bg := context.Background()
	var oldDefault *string
	_ = e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultCockpit).Scan(&oldDefault)
	t.Cleanup(func() {
		if oldDefault == nil {
			_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, keyDefaultCockpit)
		} else {
			_, _ = e.pool.Exec(bg, `UPDATE app_settings SET value = $2 WHERE key = $1`, keyDefaultCockpit, *oldDefault)
		}
	})
	e.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ($1, 'unverändert', NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, keyDefaultCockpit)
	firm := e.newFrameUser("ckrerr", permManageRoles, permUIDefaults)
	e.exec(`INSERT INTO user_widget_layouts (user_id, page, widgets) VALUES ($1::uuid, 'cockpit', '[{"id":"m1","type":"cockpit_mail","size":2}]'::jsonb)`, firm)
	e.warm()
	e.inRepoRoot()

	e.h.cockpitReadHook = func() error { return errors.New("lesefehler-db-wortlaut") }
	t.Cleanup(func() { e.h.cockpitReadHook = nil })
	w := httptest.NewRecorder()
	e.h.CockpitDefaultWeb(w, e.req("POST", "/core/settings/cockpit/default", firm, url.Values{"action": {"set"}}))
	if w.Code == http.StatusSeeOther || w.Code < 400 {
		t.Errorf("Lesefehler: HTTP %d, erwartet eine Fehlerantwort", w.Code)
	}
	if strings.Contains(w.Body.String(), "lesefehler") || !strings.Contains(w.Body.String(), "Nicht gespeichert") {
		t.Errorf("Antwort: %q", w.Body.String())
	}
	var v string
	e.must(e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultCockpit).Scan(&v))
	if v != "unverändert" {
		t.Errorf("Firmenvorgabe trotz Lesefehler geschrieben: %q", v)
	}
	var n int
	e.must(e.pool.QueryRow(bg, `SELECT count(*) FROM user_widget_layouts WHERE user_id = $1::uuid AND page = 'cockpit'`, firm).Scan(&n))
	if n != 1 {
		t.Errorf("eigene Zeile trotz Lesefehler gelöscht: %d", n)
	}
	// ohne Fehler geht es weiter wie bisher
	e.h.cockpitReadHook = nil
	w = httptest.NewRecorder()
	e.h.CockpitDefaultWeb(w, e.req("POST", "/core/settings/cockpit/default", firm, url.Values{"action": {"set"}}))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ohne Fehler: HTTP %d %s", w.Code, w.Body.String())
	}
	e.must(e.pool.QueryRow(bg, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultCockpit).Scan(&v))
	if !strings.Contains(v, "cockpit_mail") {
		t.Errorf("Firmenvorgabe ohne Fehler: %q", v)
	}
}

// httpBody: Inhalt einer Anfrage aus Text.
func httpBody(s string) *readCloser { return &readCloser{strings.NewReader(s)} }

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }
