//go:build integration

// Core-Einstellungen nach Einzelrecht gegen die Labor-Datenbank (Baum und Detail Paket 3a,
// Aufgabe 8): jede Person sieht genau ihre Abschnitte, im klassischen und im neuen Rahmen;
// jeder Schreibweg prüft sein eigenes Recht – firmenweite Werte nur mit dem Recht überall.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestCoreSettingsSingleRightsIntegration|TestCoreWriteRoutesKeepChecks|TestCoreSectionsDeptScopeIntegration' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

// coreAllPerms: die Rechte, an denen Core-Abschnitte und ihre Schreibwege hängen.
var coreAllPerms = []string{permManageRoles, permManageUsers, permDefaults, permSetupEdit, permDowntimeEdit, permOSUpdate, permTimeAdmin}

// firstWith: Hinweis an das erste Blatt hängen (mit ? oder &, je nachdem ob die Adresse schon eine Abfrage hat).
func firstWith(first, kv string) string {
	if strings.Contains(first, "?") {
		return first + "&" + kv
	}
	return first + "?" + kv
}

func TestCoreSettingsSingleRightsIntegration(t *testing.T) {
	e := newSREnv(t)
	secretDept := "CSGEHEIM" + e.sfx // Abteilungsliste des Abschluss-Assistenten
	filler := e.person("csdep")
	e.exec(`UPDATE users SET department = $2 WHERE id = $1::uuid`, filler, secretDept)

	people := []struct {
		name, uid string
		only      string // "" = alle Abschnitte; "-" = keiner
		// first: Ziel im neuen Rahmen ohne Abschnitt und ohne Cockpit-Widget – das erste sichtbare
		// Blatt des Baums (Ruling Korrekturrunde 1, W1); "" = Cockpit
		first string
	}{
		{"nur Rüstzeiten", e.person("cssetup", permSetupEdit), "ruestzeiten", "/core/settings?abschnitt=ruestzeiten"},
		{"nur Stillstände", e.person("csdown", permDowntimeEdit), "stillstaende", "/core/settings?abschnitt=stillstaende"},
		{"nur Zeiterfassung", e.person("cstime", permTimeAdmin), "zeiterfassung", "/core/settings?abschnitt=zeiterfassung"},
		{"nur Benutzer verwalten", e.person("csusers", "system.manage_users"), "terminal", tailnetPath}, // erstes sichtbares Blatt: die Seite Tailnet (Namen),
		{"nur Standards für alle", e.person("csdef", permDefaults), "vorgaben", "/core/settings?abschnitt=vorgaben"},
		{"anderes Recht", e.person("csother", "system.backup", "fieldsets.manage"), "-", ""},
		{"nur Kategorien", e.person("cscat", "tickets.view"), "-", settingsLeafIndex["nav:categories"].Href},
		{"alle Rechte", e.person("csall", coreAllPerms...), "", ""},
	}
	term := e.user("csterm", e.role, true) // Systembenutzer mit Rüstzeiten-Recht: kein Core-Zugang
	e.grant(term, permSetupEdit, "", true)
	for _, p := range people { // wie im Programm: der Bereich Verwaltung ist sichtbar
		e.grant(p.uid, areaPerm("verwaltung"), "", true)
	}
	e.warm()
	e.inRepoRoot()

	req := func(path, uid string) *http.Request {
		r := e.req("GET", path, uid, nil)
		if uid == term { // wie die Anmeldung: Systembenutzer aus dem Benutzerstamm
			r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: term, Role: users.Role(e.role), IsSystemUser: true}))
		}
		return r
	}
	get := func(uid, query string) (int, string, string) {
		w := e.serve("/core/settings", e.h.CoreSettingsPage, req("/core/settings"+query, uid))
		return w.Code, w.Header().Get("Location"), w.Body.String()
	}
	for _, frame := range []string{"classic", "new"} {
		for _, p := range people {
			e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, p.uid, frame)
			code, loc, body := get(p.uid, "")
			if frame == "new" && p.first != "" {
				// W1: ohne Cockpit-Widget nie stumm auf „/“, sondern auf das erste sichtbare Blatt
				if code != http.StatusFound || loc != p.first {
					t.Errorf("%s/%s: %d %q statt Weiterleitung auf %q", frame, p.name, code, loc, p.first)
				}
				if p.only == "-" {
					continue
				}
				code, loc, body = get(p.uid, "?abschnitt="+p.only) // dort weiter wie klassisch ohne Abschnitt
			}
			if frame == "new" && p.first == "" && (p.only == "" || p.only == "-") {
				// Aufgabe 12: Ohne Abschnitt zeigt der neue Rahmen das Cockpit aus Widgets, sobald
				// die Person ein Cockpit-Widget sehen darf (hier: Version bzw. Datensicherung) –
				// keine Karte eines Abschnitts. Jeder erlaubte Abschnitt bleibt über ?abschnitt= offen.
				if code != http.StatusOK || !strings.Contains(body, `id="dw-root"`) {
					t.Errorf("%s/%s: %d %q statt Cockpit", frame, p.name, code, loc)
				}
				for k, mark := range coreSectionMarks {
					if strings.Contains(body, mark) {
						t.Errorf("%s/%s: Karte %q im Cockpit", frame, p.name, k)
					}
					if p.only == "" {
						if c, _, b := get(p.uid, "?abschnitt="+k); c != http.StatusOK || !strings.Contains(b, mark) || strings.Contains(b, `id="dw-root"`) {
							t.Errorf("%s/%s: ?abschnitt=%s zeigt die Karte nicht (%d)", frame, p.name, k, c)
						}
					}
				}
				// Daten der Abschnitte nie im Cockpit; mit Recht unter ihrem Abschnitt (K4)
				for _, s := range []string{"Installierter Commit", "Vorhandene Abteilungen", secretDept} {
					if strings.Contains(body, s) {
						t.Errorf("%s/%s: %q im Cockpit", frame, p.name, s)
					}
				}
				if p.only == "" {
					if _, _, b := get(p.uid, "?abschnitt=updates"); !strings.Contains(b, "Installierter Commit") {
						t.Errorf("%s/%s: Update-Stand fehlt unter ?abschnitt=updates", frame, p.name)
					}
					if _, _, b := get(p.uid, "?abschnitt=abschluss"); !strings.Contains(b, "Vorhandene Abteilungen") || !strings.Contains(b, secretDept) {
						t.Errorf("%s/%s: Abteilungsliste fehlt unter ?abschnitt=abschluss", frame, p.name)
					}
				}
				continue
			}
			if p.only == "-" {
				// K5: klassisch ohne Core-Abschnitt auf „/“ (der neue Rahmen nimmt oben das erste Blatt)
				if code != http.StatusFound || loc != "/" {
					t.Errorf("%s/%s: %d %q statt Weiterleitung auf /", frame, p.name, code, loc)
				}
				continue
			}
			if code != http.StatusOK {
				t.Fatalf("%s/%s: HTTP %d %.300s", frame, p.name, code, body)
			}
			for k, mark := range coreSectionMarks {
				if want := p.only == "" || p.only == k; strings.Contains(body, mark) != want {
					t.Errorf("%s/%s: Karte %q %s", frame, p.name, k, map[bool]string{true: "fehlt", false: "darf nicht erscheinen"}[want])
				}
			}
			full := p.only == ""
			for what, s := range map[string]string{"Kachel-Karte": "/core/settings/microsoft", "Update-Stand": "Installierter Commit",
				"Abteilungsliste": "Vorhandene Abteilungen", "Abteilungsname": secretDept} {
				if what == "Kachel-Karte" && frame == "new" && full {
					continue // im neuen Rahmen steht die Seite als Blatt im Einstellbaum
				}
				want := full && (what != "Kachel-Karte" || frame == "classic")
				if strings.Contains(body, s) != want {
					t.Errorf("%s/%s: %s %s", frame, p.name, what, map[bool]string{true: "fehlt", false: "darf nicht erscheinen"}[want])
				}
			}
			if frame == "new" && !full {
				if n := strings.Count(body, `data-wt-leaf="core:`); n != 1 || !strings.Contains(body, `data-wt-leaf="core:`+p.only+`"`) {
					t.Errorf("%s/%s: %d Core-Blätter im Baum", frame, p.name, n)
				}
			}
			if !full && frame == "new" {
				// F3: bekannter, aber nicht erlaubter oder unbekannter Abschnitt – wie ohne Abschnitt aufs
				// erste eigene Blatt (nicht alle Abschnitte mit grauem „Speichern“); Hinweis und Fehler gehen
				// mit, Rückfragen (ask) nicht
				for q, want := range map[string]string{
					"?abschnitt=updates&ask=1&notice=x": firstWith(p.first, "notice=x"),
					"?abschnitt=quatsch&error=y":        firstWith(p.first, "error=y"),
					"?abschnitt=betriebssystem&ask=os":  p.first,
				} {
					if code, loc, _ := get(p.uid, q); code != http.StatusFound || loc != want {
						t.Errorf("%s/%s %s: %d %q statt Weiterleitung auf %q", frame, p.name, q, code, loc, want)
					}
				}
				if code, _, b := get(p.uid, "?abschnitt="+p.only); code != http.StatusOK || !strings.Contains(b, coreSectionMarks[p.only]) {
					t.Errorf("%s/%s: eigener Abschnitt nicht gezeigt (%d)", frame, p.name, code)
				}
			}
			if !full && frame == "classic" {
				// bekannter, aber nicht erlaubter Abschnitt (samt Rückfrage): nie dessen Karte
				code, _, body = get(p.uid, "?abschnitt=updates&ask=1&notice=x")
				if code != http.StatusOK || strings.Contains(body, coreSectionMarks["updates"]) || strings.Contains(body, "Installierter Commit") ||
					!strings.Contains(body, coreSectionMarks[p.only]) {
					t.Errorf("%s/%s: ?abschnitt=updates zeigt fremde Karte oder nicht die eigene (%d)", frame, p.name, code)
				}
				code, _, body = get(p.uid, "?abschnitt=betriebssystem&ask=os")
				if code != http.StatusOK || strings.Contains(body, `id="os-update"`) {
					t.Errorf("%s/%s: ?abschnitt=betriebssystem zeigt die Karte (%d)", frame, p.name, code)
				}
			}
		}
		e.exec(`UPDATE users SET ui_frame = $2 WHERE id = $1::uuid`, term, frame)
		if code, loc, _ := get(term, "?abschnitt=ruestzeiten"); code != http.StatusFound || loc != "/" {
			t.Errorf("%s/Systembenutzer: %d %q statt Weiterleitung auf /", frame, code, loc)
		}
		if b := e.h.baseData(req("/", term), "dashboard", "Dashboard", ""); b.CanCoreSettings || navHasKey(b.Nav, "core") {
			t.Errorf("%s/Systembenutzer: CanCoreSettings", frame)
		}
	}
	// Unterseiten unter /core/settings/… bleiben bei ihrem eigenen Recht (Rollenverwaltung,
	// Zertifikate, Kiosk) – Einzelrechte der Core-Abschnitte öffnen sie nicht.
	sub := []struct {
		pattern, path string
		fn            http.HandlerFunc
	}{
		{"/core/settings/microsoft", "/core/settings/microsoft", e.h.MicrosoftAdminPage},
		{"/core/settings/drives", "/core/settings/drives", e.h.DrivesPage},
		{"/core/settings/drives/{id}/browse", "/core/settings/drives/00000000-0000-7000-8000-000000000000/browse", e.h.DriveBrowseWeb},
		{"/core/settings/grafana", "/core/settings/grafana", e.h.GrafanaSettingsPage},
		{"/core/settings/pki", "/core/settings/pki", e.h.PKIPage},
		{"/core/settings/kiosk-terminals", "/core/settings/kiosk-terminals", e.h.KioskTerminalsPage},
	}
	for _, p := range people {
		if p.only == "" {
			continue
		}
		for _, s := range sub {
			if w := e.serve(s.pattern, s.fn, req(s.path, p.uid)); w.Code == http.StatusOK {
				t.Errorf("%s: %s ohne eigenes Recht offen", p.name, s.path)
			}
		}
	}
	// Navigation: Eintrag „Core-Einstellungen“ nach CanCoreSettings
	for _, p := range people {
		b := e.h.baseData(e.req("GET", "/", p.uid, nil), "dashboard", "Dashboard", "")
		if want := p.only != "-"; b.CanCoreSettings != want || navHasKey(b.Nav, "core") != want {
			t.Errorf("%s: CanCoreSettings %v, Navigation %v, erwartet %v", p.name, b.CanCoreSettings, navHasKey(b.Nav, "core"), want)
		}
	}
}

func navHasKey(groups []navGroup, key string) bool {
	for _, g := range groups {
		for _, it := range g.Items {
			if it.Key == key {
				return true
			}
		}
	}
	return false
}

// appSettingsSnapshot: alle Einstellungen samt Zeitstempel – jeder Schreibversuch fällt auf.
func appSettingsSnapshot(e *srEnv) string {
	e.t.Helper()
	return e.id(`SELECT COALESCE(string_agg(key || '=' || value || '@' || updated_at::text, ';' ORDER BY key), '') FROM app_settings`)
}

// appSettingsKeep: Einstellungen vor dem Test merken und danach genau so zurückschreiben
// (positive Proben speichern wirklich).
func appSettingsKeep(e *srEnv) {
	e.t.Helper()
	old := map[string]string{}
	rows, err := e.pool.Query(e.ctx, `SELECT key, value FROM app_settings`)
	e.must(err)
	for rows.Next() {
		var k, v string
		e.must(rows.Scan(&k, &v))
		old[k] = v
	}
	rows.Close()
	e.t.Cleanup(func() {
		bg := context.Background()
		rows, err := e.pool.Query(bg, `SELECT key FROM app_settings`)
		if err != nil {
			return
		}
		var now []string
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				now = append(now, k)
			}
		}
		rows.Close()
		for _, k := range now {
			if _, ok := old[k]; !ok {
				_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, k)
			}
		}
		for k, v := range old {
			_, _ = e.pool.Exec(bg, `INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, k, v)
		}
		resetDefaultsCache()
	})
}

// coreRole: eigene Rolle mit Rechten auf Rollenebene ("perm@dept", dept leer = überall).
// Die Rolle wird vor ihren Benutzern angelegt, damit das Aufräumen (rückwärts) erst die
// Benutzer und dann die Rolle entfernt.
func coreRole(e *srEnv, name string, grants ...string) string {
	e.t.Helper()
	key := name + e.sfx
	rid := e.id(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 1) RETURNING id::text`, key)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM role_permissions WHERE role_id = $1::uuid`, rid)
		_, _ = e.pool.Exec(bg, `DELETE FROM roles WHERE id = $1::uuid`, rid)
	})
	// Wie im Programm sieht die Rolle den Bereich Verwaltung (Migration 315 bzw.
	// Vorauswahl beim Anlegen) – sonst fehlte der Menüpunkt schon deshalb.
	for _, g := range append([]string{areaPerm("verwaltung")}, grants...) {
		perm, dept, _ := strings.Cut(g, "@")
		e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
			SELECT $1::uuid, id, NULLIF($3, '')::uuid FROM permissions WHERE key = $2`, rid, perm, dept)
	}
	return key
}

// coreReq: Anfrage mit der Person wie nach der Anmeldung (Rolle und Systembenutzer aus dem
// Benutzerstamm), für baseData.
func coreReq(e *srEnv, uid string) *http.Request {
	e.t.Helper()
	u, err := e.h.users.GetByID(e.ctx, uid)
	e.must(err)
	r := httptest.NewRequest("GET", "/", nil)
	ctx := context.WithValue(r.Context(), "user", u)
	return r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
}

// coreServer: der echte Router (Routes) hinter der Rechte-Sperre wie im Programm – Anmeldung
// über das Cookie pdh_token (authMiddleware), Sperre, Middleware-Kette, Handler.
func coreServer(e *srEnv) http.Handler {
	e.h.users, e.h.jwtSecret = users.NewService(users.NewRepository(e.pool), matSecret, 1), matSecret
	return e.h.PermissionGateMiddleware(e.h.Routes())
}

// coreSend: Anfrage wie aus dem Browser; extra = weitere Cookies (Kurzsitzung, Override).
func coreSend(e *srEnv, srv http.Handler, method, path, uid string, form url.Values, extra ...*http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: matSign(e.t, matSecret, jwt.MapClaims{"sub": uid})})
	for _, c := range extra {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	return w
}

var (
	coreBoardVisit = &http.Cookie{Name: boardVisitCookie, Value: "1"}
	coreOverride   = &http.Cookie{Name: "pdh_return_token", Value: "systemnutzer"}
)

// coreWrite: Schreibweg eines Core-Abschnitts – Recht (nur überall), Adresse und Formular der Probe.
type coreWrite struct {
	perm, path string
	form       url.Values
}

// coreWriteRoutes: alle Schreibwege der Core-Abschnitte (Schlüssel wie chi.Walk: Methode und
// Muster). Ein neuer Schreibweg unter /core/settings oder /admin/settings ohne Eintrag hier
// oder in coreWriteOther lässt TestCoreWriteRoutesKeepChecks scheitern.
var coreWriteRoutes = map[string]coreWrite{
	"POST /core/settings":                           {permManageRoles, "", url.Values{"auto_check_enabled": {"on"}, "check_interval_hours": {"7"}}},
	"POST /core/settings/due-dates":                 {permManageRoles, "", url.Values{"due_days_fault": {"11"}, "due_days_ticket": {"11"}, "due_days_task": {"11"}, "due_days_maintenance": {"11"}}},
	"POST /core/settings/infra-responsible":         {permManageRoles, "", url.Values{"on": {"0"}}},
	"POST /core/settings/completion":                {permManageRoles, "", url.Values{"departments": {"Testabteilung"}}},
	"POST /core/settings/easy-mode":                 {permManageRoles, "", url.Values{"enabled": {"on"}}},
	"POST /core/settings/board-pick":                {permManageRoles, "", url.Values{"terminal_only": {"on"}}},
	"POST /core/settings/push":                      {permManageRoles, "", url.Values{"enabled": {"on"}}},
	"POST /core/settings/check-update":              {permManageRoles, "", url.Values{}},
	"POST /core/settings/install-update":            {permManageRoles, "", url.Values{"force": {"1"}}},
	"POST /core/settings/nextcloud/check":           {permManageRoles, "", url.Values{}},
	"POST /core/settings/nextcloud/update":          {permManageRoles, "", url.Values{"what": {"apps"}}},
	"POST /core/settings/nextcloud/dir":             {permManageRoles, "", url.Values{"dir": {"/var/www/anders"}}},
	"POST /admin/settings":                          {permManageRoles, "", url.Values{"idle_timeout_minutes": {"77"}, "override_timeout_minutes": {"7"}}},
	"POST /core/settings/terminal":                  {permManageUsers, "", url.Values{"idle_seconds": {"222"}}},
	"POST /core/settings/terminal/tailnet":          {permManageUsers, "", url.Values{}},
	"POST /core/settings/defaults":                  {permDefaults, "", url.Values{"what": {"nav"}, "action": {"reset"}}},
	"POST /core/settings/setup-web":                 {permSetupEdit, "", url.Values{"max_minutes": {"77"}, "grace_minutes": {"3"}, "archive_days": {"33"}}},
	"POST /core/settings/downtime-web":              {permDowntimeEdit, "", url.Values{"archive_days": {"33"}}},
	"POST /core/settings/time-web":                  {permTimeAdmin, "", url.Values{"regular_day": {"7:15"}}},
	"POST /core/settings/time-factors-web":      {permTimeAdmin, "", url.Values{"factor_workday": {"100"}, "factor_saturday": {"100"}, "factor_sunday": {"100"}, "factor_holiday": {"100"}}},
	"POST /core/settings/os-update/check":           {permOSUpdate, "", url.Values{}},
	"POST /core/settings/os-update/install":         {permOSUpdate, "", url.Values{}},
	"POST /core/settings/os-update/config":          {permOSUpdate, "", url.Values{"with_pdh_update": {"on"}}},
	"POST /core/settings/grafana":                   {permManageRoles, "/core/settings/grafana", url.Values{}},
	"POST /core/settings/grafana/base":              {permManageRoles, "/core/settings/grafana/base", url.Values{}},
	"POST /core/settings/grafana/adopt":             {permManageRoles, "/core/settings/grafana/adopt", url.Values{}},
	"POST /core/settings/grafana/wall":              {permManageRoles, "/core/settings/grafana/wall", url.Values{}},
	"POST /core/settings/grafana/{id}":              {permManageRoles, "/core/settings/grafana/00000000-0000-7000-8000-000000000001", url.Values{}},
	"POST /core/settings/grafana/{id}/{action}":     {permManageRoles, "/core/settings/grafana/00000000-0000-7000-8000-000000000001/on", url.Values{}},
	"POST /core/settings/drives":                    {permManageRoles, "/core/settings/drives", url.Values{}},
	"POST /core/settings/drives/sync-documents":     {permManageRoles, "/core/settings/drives/sync-documents", url.Values{}},
	"POST /core/settings/drives/{id}/{action}":      {permManageRoles, "/core/settings/drives/00000000-0000-7000-8000-000000000001/on", url.Values{}},
	"POST /core/settings/microsoft/sync":            {permManageRoles, "/core/settings/microsoft/sync", url.Values{}},
	"POST /core/settings/microsoft/nextcloud":       {permManageRoles, "/core/settings/microsoft/nextcloud", url.Values{}},
	"POST /core/settings/microsoft/nextcloud-login": {permManageRoles, "/core/settings/microsoft/nextcloud-login", url.Values{}},
	"POST /core/settings/microsoft/assign":          {permManageRoles, "/core/settings/microsoft/assign", url.Values{}},
	"POST /core/settings/microsoft/{id}/unassign":   {permManageRoles, "/core/settings/microsoft/00000000-0000-7000-8000-000000000001/unassign", url.Values{}},
	"POST /core/settings/pki/issue":                 {permManageRoles, "/core/settings/pki/issue", url.Values{}},
	"POST /core/settings/pki/self-service":          {permManageRoles, "/core/settings/pki/self-service", url.Values{}},
	"POST /core/settings/pki/codesign":              {permManageRoles, "/core/settings/pki/codesign", url.Values{}},
	"POST /work/{kind}/settings":                    {permManageRoles, "/work/ticket/settings", url.Values{"due_days": {"12"}, "archive_days": {"13"}}}, // gleiche Fristen wie „Standard-Fälligkeiten“
}

// coreWriteOther: Schreibwege unter /core/settings/…, die kein Core-Abschnitt sind – eigene
// Seiten mit eigener Prüfung (Kiosk-Terminals: hmi.manage überall). Microsoft 365, Grafana,
// Netzlaufwerke und Zertifikate stehen in coreWriteRoutes (Recht überall, 05.12.2026).
var coreWriteOther = map[string]string{
	"POST /core/settings/kiosk-terminals":              "Kiosk-Terminals",
	"POST /core/settings/kiosk-terminals/{tid}/delete": "Kiosk-Terminals",
	"POST /core/settings/kiosk-terminals/{tid}/check":  "Kiosk-Terminals",
	// Karten anlernen je PDH-Terminal erlauben (user_cards.go): hmi.manage überall wie die übrigen Terminal-Einstellungen
	"POST /core/settings/pdh-terminals/{did}/cards": "Kiosk-Terminals",
	// Cockpit (cockpit.go): eigene Zusammenstellung je Person (mindestens ein Cockpit-Widget) und
	// Firmenvorgabe nur mit system.ui_defaults überall – geprüft in TestCockpitStoreIntegration.
	"POST /core/settings/cockpit/widgets": "Cockpit",
	"POST /core/settings/cockpit/default": "Cockpit",
}

// M4: Alle Schreibwege (POST/PUT/PATCH/DELETE) unter /core/settings und /admin/settings stehen
// in einer der Listen; jeder Weg eines Core-Abschnitts lehnt über den echten Router samt
// Rechte-Sperre ab: Rechte nur in einer Abteilung, Kurzsitzung am Leitstand, Systembenutzer.
// Die Einstellungen bleiben dabei unverändert.
func TestCoreWriteRoutesKeepChecks(t *testing.T) {
	e := newSREnv(t)
	appSettingsKeep(e)
	srv := coreServer(e)

	seen := map[string]bool{}
	err := chi.Walk(e.h.Routes(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
			return nil
		}
		key := method + " " + route
		if _, ok := coreWriteRoutes[key]; ok {
			seen[key] = true
			return nil
		}
		under := strings.HasPrefix(route, "/core/settings") || route == "/admin/settings" || strings.HasPrefix(route, "/admin/settings/")
		if _, ok := coreWriteOther[key]; ok && under {
			seen[key] = true
			return nil
		}
		if under {
			t.Errorf("Schreibweg %s ohne Eintrag in coreWriteRoutes oder coreWriteOther", key)
		}
		return nil
	})
	e.must(err)
	for k := range coreWriteRoutes {
		if !seen[k] {
			t.Errorf("%s steht in coreWriteRoutes, fehlt aber am Router", k)
		}
	}
	for k := range coreWriteOther {
		if !seen[k] {
			t.Errorf("%s steht in coreWriteOther, fehlt aber am Router", k)
		}
	}

	var dept, all []string
	for _, p := range coreAllPerms {
		dept = append(dept, p+"@"+e.dA)
		all = append(all, p)
	}
	roleDept := coreRole(e, "cwdept", dept...)
	roleAll := coreRole(e, "cwall", all...)
	inDept := e.user("cwd", roleDept, false)
	everywhere := e.user("cwa", roleAll, false)
	system := e.user("cws", roleAll, true)
	e.warm()
	e.inRepoRoot()

	keys := make([]string, 0, len(coreWriteRoutes))
	for k := range coreWriteRoutes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rt := coreWriteRoutes[k]
		method, path, _ := strings.Cut(k, " ")
		if rt.path != "" {
			path = rt.path
		}
		for _, probe := range []struct {
			who   string
			uid   string
			extra []*http.Cookie
		}{
			{"Rechte nur in einer Abteilung", inDept, nil},
			{"Kurzsitzung am Leitstand", everywhere, []*http.Cookie{coreBoardVisit}},
			{"Systembenutzer", system, nil},
			{"Override mit Rechten nur in einer Abteilung", inDept, []*http.Cookie{coreOverride}},
		} {
			before := appSettingsSnapshot(e)
			w := coreSend(e, srv, method, path, probe.uid, rt.form, probe.extra...)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s, %s: HTTP %d %q, erwartet 403", k, probe.who, w.Code, w.Header().Get("Location"))
			}
			if appSettingsSnapshot(e) != before {
				t.Errorf("%s, %s: Einstellungen geändert", k, probe.who)
			}
		}
	}
	// Gegenprobe über denselben Router: mit den Rechten überall schreibt der Weg wirklich –
	// auch in einer Override-Sitzung (es zählen die Rechte der angemeldeten Person).
	for _, extra := range [][]*http.Cookie{nil, {coreOverride}} {
		before := appSettingsSnapshot(e)
		w := coreSend(e, srv, "POST", "/core/settings/due-dates", everywhere, coreWriteRoutes["POST /core/settings/due-dates"].form, extra...)
		if w.Code != http.StatusSeeOther || appSettingsSnapshot(e) == before {
			t.Errorf("Gegenprobe (Override %v): HTTP %d, Änderung %v", extra != nil, w.Code, appSettingsSnapshot(e) != before)
		}
	}
}

// I1/B1: Firmenweite Werte der Core-Einstellungen nur mit dem Recht ohne Abteilungsgrenze
// (Entscheidung des Anwenders 05.12.2026). Je Recht: Rolle mit dem Recht nur in einer
// Abteilung – kein Menüpunkt, die Seite zeigt den Abschnitt nicht, der Schreibweg lehnt ab
// (403) und der Wert bleibt; dieselbe Rolle mit dem Recht überall – sichtbar und speicherbar.
// In der Kurzsitzung am Leitstand: kein Abschnitt, Schreibweg 403.
func TestCoreSectionsDeptScopeIntegration(t *testing.T) {
	e := newSREnv(t)
	appSettingsKeep(e)
	srv := coreServer(e)
	cases := []struct {
		perm, key, anchor, path string
		form                    url.Values
	}{
		{permSetupEdit, "ruestzeiten", permDowntimeEdit, "/core/settings/setup-web", url.Values{"max_minutes": {"78"}, "grace_minutes": {"4"}}},
		{permDowntimeEdit, "stillstaende", permSetupEdit, "/core/settings/downtime-web", url.Values{"archive_days": {"34"}}},
		{permTimeAdmin, "zeiterfassung", permSetupEdit, "/core/settings/time-web", url.Values{"regular_day": {"7:30"}}},
		{permDefaults, "vorgaben", permSetupEdit, "/core/settings/defaults", url.Values{"what": {"nav"}, "action": {"reset"}}},
		{permManageUsers, "terminal", permSetupEdit, "/core/settings/terminal", url.Values{"idle_seconds": {"223"}}},
		{permManageRoles, "faelligkeiten", permSetupEdit, "/core/settings/due-dates", url.Values{"due_days_fault": {"12"}, "due_days_ticket": {"12"}, "due_days_task": {"12"}, "due_days_maintenance": {"12"}}},
	}
	type people struct{ dept, anchored, all string }
	who := map[string]people{}
	for i, c := range cases {
		n := strconv.Itoa(i)
		who[c.perm] = people{
			dept:     e.user("csdd"+n, coreRole(e, "csdept"+n, c.perm+"@"+e.dA), false),
			anchored: e.user("csda"+n, coreRole(e, "csanch"+n, c.perm+"@"+e.dA, c.anchor), false),
			all:      e.user("csdw"+n, coreRole(e, "csall"+n, c.perm), false),
		}
	}
	sysDefaults := e.user("csdsys", coreRole(e, "csdsys", permDefaults), true)
	e.warm()
	e.inRepoRoot()

	page := func(uid, key string, extra ...*http.Cookie) (int, string, string) {
		w := coreSend(e, srv, "GET", "/core/settings?abschnitt="+key, uid, nil, extra...)
		return w.Code, w.Header().Get("Location"), w.Body.String()
	}
	base := func(uid string, extra ...*http.Cookie) BaseData {
		r := coreReq(e, uid)
		for _, c := range extra {
			r.AddCookie(c)
		}
		return e.h.baseData(r, "dashboard", "Dashboard", "")
	}
	for _, c := range cases {
		p := who[c.perm]
		mark := coreSectionMarks[c.key]
		// nur in einer Abteilung: kein Menüpunkt, keine Seite
		if b := base(p.dept); b.CanCoreSettings || navHasKey(b.Nav, "core") || b.CoreSection(c.key) {
			t.Errorf("%s nur in Abteilung: Menüpunkt (CanCoreSettings %v, Navigation %v)", c.perm, b.CanCoreSettings, navHasKey(b.Nav, "core"))
		}
		if code, loc, _ := page(p.dept, c.key); code != http.StatusFound || loc != "/" {
			t.Errorf("%s nur in Abteilung: Seite %d %q statt Weiterleitung auf /", c.perm, code, loc)
		}
		// mit einem anderen Abschnitt (Recht überall): die Seite zeigt nur diesen
		code, _, body := page(p.anchored, c.key)
		if code != http.StatusOK || strings.Contains(body, mark) {
			t.Errorf("%s nur in Abteilung (mit anderem Abschnitt): HTTP %d, Karte sichtbar %v", c.perm, code, strings.Contains(body, mark))
		}
		// Schreibweg lehnt ab, Wert bleibt
		for _, uid := range []string{p.dept, p.anchored} {
			before := appSettingsSnapshot(e)
			if w := coreSend(e, srv, "POST", c.path, uid, c.form); w.Code != http.StatusForbidden {
				t.Errorf("%s nur in Abteilung: Schreibweg HTTP %d", c.perm, w.Code)
			}
			if appSettingsSnapshot(e) != before {
				t.Errorf("%s nur in Abteilung: Wert geändert", c.perm)
			}
		}
		// dieselbe Rolle mit dem Recht überall: Menüpunkt, Abschnitt, Speichern
		if b := base(p.all); !b.CanCoreSettings || !navHasKey(b.Nav, "core") || !b.CoreSection(c.key) {
			t.Errorf("%s überall: Menüpunkt fehlt", c.perm)
		}
		if code, _, body := page(p.all, c.key); code != http.StatusOK || !strings.Contains(body, mark) {
			t.Errorf("%s überall: HTTP %d, Karte sichtbar %v", c.perm, code, strings.Contains(body, mark))
		}
		before := appSettingsSnapshot(e)
		if w := coreSend(e, srv, "POST", c.path, p.all, c.form); w.Code != http.StatusSeeOther || appSettingsSnapshot(e) == before {
			t.Errorf("%s überall: Schreibweg HTTP %d %.200s, gespeichert %v", c.perm, w.Code, w.Body.String(), appSettingsSnapshot(e) != before)
		}
		// Kurzsitzung am Leitstand: kein Abschnitt, Schreibweg 403
		if b := base(p.all, coreBoardVisit); b.CanCoreSettings || b.CoreSection(c.key) {
			t.Errorf("%s Kurzsitzung: Abschnitt offen", c.perm)
		}
		if code, loc, _ := page(p.all, c.key, coreBoardVisit); code != http.StatusFound || loc != "/" {
			t.Errorf("%s Kurzsitzung: Seite %d %q", c.perm, code, loc)
		}
		before = appSettingsSnapshot(e)
		if w := coreSend(e, srv, "POST", c.path, p.all, c.form, coreBoardVisit); w.Code != http.StatusForbidden || appSettingsSnapshot(e) != before {
			t.Errorf("%s Kurzsitzung: Schreibweg HTTP %d, geändert %v", c.perm, w.Code, appSettingsSnapshot(e) != before)
		}
		// Override-Sitzung: es zählen die Rechte der angemeldeten Person
		if b := base(p.all, coreOverride); !b.CoreSection(c.key) {
			t.Errorf("%s Override mit Recht überall: Abschnitt fehlt", c.perm)
		}
		if b := base(p.dept, coreOverride); b.CoreSection(c.key) {
			t.Errorf("%s Override mit Recht nur in Abteilung: Abschnitt offen", c.perm)
		}
	}
	// M1: Systembenutzer mit „Standards für alle“ überall – kein Verweis „Startseite-Vorgaben“
	b := base(sysDefaults)
	if !b.IsSystemUser {
		t.Fatal("Systembenutzer nicht als solcher geladen")
	}
	for _, it := range areaSettings(&b, "start") {
		if it.Key == "set-defaults" {
			t.Error("Systembenutzer: Verweis Startseite-Vorgaben ins Leere")
		}
	}
	b.Page = "dashboard"
	if hasAction(pageActions(&b).Band, "dash-standard") {
		t.Error("Systembenutzer: „Als Standard für alle“")
	}
}

// Microsoft 365, Grafana, Netzlaufwerke und Zertifikate: firmen- und serverweite Werte, deshalb
// nur mit dem Recht ohne Abteilungsgrenze (Entscheidung des Anwenders 05.12.2026). Rolle mit
// system.manage_roles nur in einer Abteilung: Seite weist ab, kein Blatt im Einstellbaum;
// dieselbe Rolle mit dem Recht überall: Seite offen, Blatt da. Die Schreibwege prüft
// TestCoreWriteRoutesKeepChecks.
func TestCoreSubpagesDeptScopeIntegration(t *testing.T) {
	e := newSREnv(t)
	appSettingsKeep(e)
	srv := coreServer(e)
	inDept := e.user("csubd", coreRole(e, "csubdept", permManageRoles+"@"+e.dA), false)
	everywhere := e.user("csuba", coreRole(e, "csuball", permManageRoles), false)
	e.warm()
	e.inRepoRoot()
	for _, c := range []struct{ path, leaf string }{
		{"/core/settings/microsoft", "page:microsoft"},
		{"/core/settings/grafana", "page:grafana"},
		{"/core/settings/drives", "page:drives"},
		{"/core/settings/pki", "page:pki"},
	} {
		if w := coreSend(e, srv, "GET", c.path, inDept, nil); w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
			t.Errorf("%s nur in Abteilung: HTTP %d %q statt Weiterleitung auf /", c.path, w.Code, w.Header().Get("Location"))
		}
		if w := coreSend(e, srv, "GET", c.path, everywhere, nil); w.Code != http.StatusOK {
			t.Errorf("%s mit Recht überall: HTTP %d", c.path, w.Code)
		}
		for who, uid := range map[string]string{"in Abteilung": inDept, "überall": everywhere} {
			r := coreReq(e, uid)
			b := e.h.baseData(r, "dashboard", "Dashboard", "")
			c2 := e.h.settingsCanFor(r, &b)
			if got, want := settingsLeafVisible(c.leaf, c2), who == "überall"; got != want {
				t.Errorf("%s %s: Blatt im Einstellbaum sichtbar %v, erwartet %v", c.leaf, who, got, want)
			}
		}
	}
}

// W3: Zertifikate sperren, Kennwort und .p12 holen gelten firmenweit – eine Rolle mit
// pki.manage/system.manage_roles nur in einer Abteilung wird abgewiesen, mit dem Recht überall
// geht es; der Besitzer eines Zertifikats darf sein eigenes weiter holen.
func TestCoreCertificateWritesDeptScopeIntegration(t *testing.T) {
	e := newSREnv(t)
	appSettingsKeep(e)
	srv := coreServer(e)
	inDept := e.user("cpkd", coreRole(e, "cpkdept", "pki.manage@"+e.dA), false)
	everywhere := e.user("cpka", coreRole(e, "cpkall", "pki.manage"), false)
	owner := e.user("cpko", coreRole(e, "cpkown"), false)
	e.warm()
	e.inRepoRoot()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO pki_certificates (kind, serial, common_name, user_id, not_before, not_after, cert_pem)
		VALUES ('client', $1, 'cpk-test', $2::uuid, NOW(), NOW() + interval '1 day', 'x') RETURNING id::text`,
		"cpk"+owner[:8], owner).Scan(&id))
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM pki_certificates WHERE id = $1::uuid`, id)
	})
	for _, p := range []struct{ method, path string }{
		{"GET", "/certificates/" + id + "/password"},
		{"GET", "/certificates/" + id + "/p12"},
		{"POST", "/certificates/" + id + "/revoke"},
	} {
		var form url.Values
		if p.method == "POST" {
			form = url.Values{}
		}
		if w := coreSend(e, srv, p.method, p.path, inDept, form); w.Code != http.StatusForbidden {
			t.Errorf("%s %s nur in Abteilung: HTTP %d statt 403", p.method, p.path, w.Code)
		}
		if w := coreSend(e, srv, p.method, p.path, everywhere, form); w.Code == http.StatusForbidden {
			t.Errorf("%s %s mit Recht überall: HTTP 403", p.method, p.path)
		}
	}
	if w := coreSend(e, srv, "GET", "/certificates/"+id+"/password", owner, nil); w.Code == http.StatusForbidden {
		t.Errorf("Besitzer holt sein Kennwort: HTTP 403")
	}
}

// K6: Admin in Grafana nur mit dem Recht „Rollen verwalten“ überall; in einer Abteilung nur Viewer/Editor.
func TestGrafanaRoleDeptScopeIntegration(t *testing.T) {
	e := newSREnv(t)
	_ = coreServer(e)
	inDept := e.user("cgfd", coreRole(e, "cgfdept", permManageRoles+"@"+e.dA), false)
	everywhere := e.user("cgfa", coreRole(e, "cgfall", permManageRoles), false)
	e.warm()
	if got := e.h.grafanaRole(coreReq(e, inDept)); got == "Admin" {
		t.Errorf("Recht nur in Abteilung: Grafana-Rolle %s", got)
	}
	if got := e.h.grafanaRole(coreReq(e, everywhere)); got != "Admin" {
		t.Errorf("Recht überall: Grafana-Rolle %s statt Admin", got)
	}
}
