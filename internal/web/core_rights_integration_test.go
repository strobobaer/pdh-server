//go:build integration

// Core-Einstellungen nach Einzelrecht gegen die Labor-Datenbank (Baum und Detail Paket 3a,
// Aufgabe 8): jede Person sieht genau ihre Abschnitte, im klassischen und im neuen Rahmen;
// jeder Schreibweg prüft sein eigenes Recht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestCoreSettingsSingleRightsIntegration|TestCoreWriteRoutesKeepChecks|TestCoreSectionsDeptScopeIntegration' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/pkg/appsettings"
)

// coreAllPerms: die Rechte, an denen Core-Abschnitte und ihre Schreibwege hängen.
var coreAllPerms = []string{"system.manage_roles", "system.manage_users", permDefaults, permSetupEdit, permDowntimeEdit, permOSUpdate}

func TestCoreSettingsSingleRightsIntegration(t *testing.T) {
	e := newSREnv(t)
	secretDept := "CSGEHEIM" + e.sfx // Abteilungsliste des Abschluss-Assistenten
	filler := e.person("csdep")
	e.exec(`UPDATE users SET department = $2 WHERE id = $1::uuid`, filler, secretDept)

	people := []struct {
		name, uid string
		only      string // "" = alle Abschnitte; "-" = keiner
	}{
		{"nur Rüstzeiten", e.person("cssetup", permSetupEdit), "ruestzeiten"},
		{"nur Stillstände", e.person("csdown", permDowntimeEdit), "stillstaende"},
		{"nur Benutzer verwalten", e.person("csusers", "system.manage_users"), "terminal"},
		{"nur Standards für alle", e.person("csdef", permDefaults), "vorgaben"},
		{"anderes Recht", e.person("csother", "system.backup", "fieldsets.manage"), "-"},
		{"alle Rechte", e.person("csall", coreAllPerms...), ""},
	}
	term := e.user("csterm", e.role, true) // Systembenutzer mit Rüstzeiten-Recht: kein Core-Zugang
	e.grant(term, permSetupEdit, "", true)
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
			if p.only == "-" {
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
			if !full {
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

func TestCoreWriteRoutesKeepChecks(t *testing.T) {
	e := newSREnv(t)
	h := e.h
	routes := []struct {
		path string
		fn   http.HandlerFunc
		perm string
		form url.Values
	}{
		{"/core/settings", h.SaveCoreSettings, "system.manage_roles", url.Values{"auto_check_enabled": {"on"}, "check_interval_hours": {"7"}}},
		{"/core/settings/due-dates", h.SaveDueDateSettings, "system.manage_roles", url.Values{"due_days_fault": {"11"}, "due_days_ticket": {"11"}, "due_days_task": {"11"}, "due_days_maintenance": {"11"}}},
		{"/core/settings/infra-responsible", h.InfraRespDefaultWeb, "system.manage_roles", url.Values{"on": {"0"}}},
		{"/core/settings/completion", h.CompletionSettingsWeb, "system.manage_roles", url.Values{"departments": {"Testabteilung"}}},
		{"/core/settings/easy-mode", h.EasyModeSettingsWeb, "system.manage_roles", url.Values{"enabled": {"on"}}},
		{"/core/settings/board-pick", h.BoardPickSettingsWeb, "system.manage_roles", url.Values{"terminal_only": {"on"}}},
		{"/core/settings/push", h.PushSettingsWeb, "system.manage_roles", url.Values{"enabled": {"on"}}},
		{"/core/settings/check-update", h.CheckUpdateWeb, "system.manage_roles", url.Values{}},
		{"/core/settings/install-update", h.InstallUpdateWeb, "system.manage_roles", url.Values{"force": {"1"}}},
		{"/core/settings/nextcloud/check", h.NextcloudCheckWeb, "system.manage_roles", url.Values{}},
		{"/core/settings/nextcloud/update", h.NextcloudUpdateWeb, "system.manage_roles", url.Values{"what": {"apps"}}},
		{"/core/settings/nextcloud/dir", h.NextcloudDirWeb, "system.manage_roles", url.Values{"dir": {"/var/www/anders"}}},
		{"/admin/settings", h.SettingsWeb, "system.manage_roles", url.Values{"idle_timeout_minutes": {"77"}, "override_timeout_minutes": {"7"}}},
		{"/core/settings/terminal", h.TerminalSettingsWeb, "system.manage_users", url.Values{"idle_seconds": {"222"}}},
		{"/core/settings/defaults", h.DefaultsSaveWeb, permDefaults, url.Values{"what": {"design"}, "action": {"reset"}}},
		{"/core/settings/setup-web", h.SetupSettingsWeb, permSetupEdit, url.Values{"max_minutes": {"77"}, "grace_minutes": {"3"}, "archive_days": {"33"}}},
		{"/core/settings/downtime-web", h.DowntimeSettingsWeb, permDowntimeEdit, url.Values{"archive_days": {"33"}}},
		{"/core/settings/os-update/check", h.OSUpdateCheckWeb, permOSUpdate, url.Values{}},
		{"/core/settings/os-update/install", h.OSUpdateInstallWeb, permOSUpdate, url.Values{}},
		{"/core/settings/os-update/config", h.OSUpdateConfigWeb, permOSUpdate, url.Values{"with_pdh_update": {"on"}}},
	}
	// je Recht eine Person mit allen übrigen Core-Rechten
	without := map[string]string{}
	for i, perm := range coreAllPerms {
		var grants []string
		for _, p := range coreAllPerms {
			if p != perm {
				grants = append(grants, p)
			}
		}
		without[perm] = e.person("cw"+strconv.Itoa(i), grants...)
	}
	allRights := e.person("cwall", coreAllPerms...)
	e.warm()
	e.inRepoRoot()

	for _, rt := range routes {
		uid := without[rt.perm]
		before := appSettingsSnapshot(e)
		w := e.serve(rt.path, rt.fn, e.req("POST", rt.path, uid, rt.form))
		denied := w.Code == http.StatusForbidden || (w.Code >= 300 && w.Code < 400 && w.Header().Get("Location") == "/")
		if !denied {
			t.Errorf("%s ohne %s: HTTP %d %q", rt.path, rt.perm, w.Code, w.Header().Get("Location"))
		}
		if after := appSettingsSnapshot(e); after != before {
			t.Errorf("%s ohne %s: Einstellungen geändert", rt.path, rt.perm)
		}
	}

	// Gegenprobe: mit dem Recht schreibt derselbe Weg wirklich (der Test sieht Änderungen)
	keys := []string{appsettings.KeyDefaultDueDaysFault, appsettings.KeyDefaultDueDaysTicket, appsettings.KeyDefaultDueDaysTask, appsettings.KeyDefaultDueDaysMaintenance}
	old := map[string]string{}
	for _, k := range keys {
		var v string
		if e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, k).Scan(&v) == nil {
			old[k] = v
		}
	}
	t.Cleanup(func() {
		bg := context.Background()
		for _, k := range keys {
			if v, ok := old[k]; ok {
				_, _ = e.pool.Exec(bg, `UPDATE app_settings SET value = $2 WHERE key = $1`, k, v)
			} else {
				_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, k)
			}
		}
	})
	before := appSettingsSnapshot(e)
	w := e.serve("/core/settings/due-dates", h.SaveDueDateSettings, e.req("POST", "/core/settings/due-dates", allRights, routes[1].form))
	if w.Code != http.StatusSeeOther || appSettingsSnapshot(e) == before {
		t.Errorf("Gegenprobe mit Recht: HTTP %d, Änderung %v", w.Code, appSettingsSnapshot(e) != before)
	}
}

// Abteilungsebene: Ein Recht nur in einer Abteilung öffnet den Abschnitt genau dann, wenn der
// Schreibweg es auch annimmt (dieselbe Prüfung, keine schärfere und keine weichere).
func TestCoreSectionsDeptScopeIntegration(t *testing.T) {
	e := newSREnv(t)
	type pc struct {
		perm, key string
		write     func(r *http.Request) bool
	}
	h := e.h
	checks := []pc{
		{permSetupEdit, "ruestzeiten", func(r *http.Request) bool { return h.setupCan(r, permSetupEdit, "") }},
		{permDowntimeEdit, "stillstaende", func(r *http.Request) bool { return h.hasPerm(r, permDowntimeEdit) }},
		{permDefaults, "vorgaben", h.canSetDefaults},
		{"system.manage_users", "terminal", h.canManageUsers},
		{"system.manage_roles", "faelligkeiten", h.canManageRoles},
	}
	uids := map[string]string{}
	for _, c := range checks {
		uids[c.perm] = e.person("csd"+c.key[:4], c.perm+"@"+e.dA)
	}
	e.warm()
	for _, c := range checks {
		r := e.req("GET", "/core/settings", uids[c.perm], nil)
		b := h.baseData(r, "core-settings", "Core-Einstellungen", "")
		sec := h.coreSectionsFor(r, &b)
		if sec[c.key] != c.write(r) {
			t.Errorf("%s nur in Abteilung: Abschnitt %v, Schreibweg %v", c.perm, sec[c.key], c.write(r))
		}
		if b.CanCoreSettings != sec[c.key] {
			t.Errorf("%s nur in Abteilung: CanCoreSettings %v", c.perm, b.CanCoreSettings)
		}
	}
}
