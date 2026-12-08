package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"pdh/internal/core/users"
)

// Baum und Detail Paket 3a, Aufgabe 4: Anbindung des Einstellbaums in baseData – ohne Datenbank.

// sfHandler: Rechte nur über den Prüf-Haken (perms = erteilte Rechte).
func sfHandler(perms ...string) *Handler {
	set := map[string]bool{}
	for _, p := range perms {
		set[p] = true
	}
	return &Handler{hasPermHook: func(_ *http.Request, p string) bool { return set[p] }}
}

// sfBase: BaseData des neuen Rahmens, Navigation nach denselben Rechten.
func sfBase(h *Handler, r *http.Request) *BaseData {
	return &BaseData{NewFrame: true, Lang: "de", navCan: func(p string) bool { return h.hasPerm(r, p) }}
}

func sfReq(target string) *http.Request {
	return withTestUser(httptest.NewRequest("GET", target, nil))
}

func TestAttachSettingsTreeOnlyNewFrame(t *testing.T) {
	h := sfHandler("system.manage_roles", "system.backup")

	// klassischer Rahmen: nichts
	r := sfReq("/admin/backup")
	b := sfBase(h, r)
	b.NewFrame, b.CanBackup = false, true
	h.attachSettingsTree(r, b)
	if b.Settings != nil {
		t.Fatalf("klassischer Rahmen mit Baum: %+v", b.Settings)
	}

	// neuer Rahmen, Datensicherung: Blatt gewählt, Ansicht Detail, Zurück zum Baum
	b = sfBase(h, r)
	b.CanBackup = true
	h.attachSettingsTree(r, b)
	if b.Settings == nil || b.Settings.Tree == nil {
		t.Fatal("neuer Rahmen ohne Einstellbaum")
	}
	if b.Settings.Sel.Leaf != "nav:backup" || b.Settings.Sel.Group != "g:updates" || b.Settings.Tree.Selected != "nav:backup" {
		t.Errorf("Auswahl: %+v, Selected %q", b.Settings.Sel, b.Settings.Tree.Selected)
	}
	if b.Settings.Tree.Kind != "settings" || b.Settings.Tree.View != "detail" || b.Settings.Tree.BackURL != "/admin/backup?baum=1" {
		t.Errorf("Baum: Kind %q View %q BackURL %q", b.Settings.Tree.Kind, b.Settings.Tree.View, b.Settings.Tree.BackURL)
	}
	if b.Settings.Section != "" || b.SideTree() != b.Settings.Tree {
		t.Errorf("Section %q, SideTree nicht der Einstellbaum", b.Settings.Section)
	}

	// eingebettet, HTMX-Teilantwort, fremde Seite, Protokollansicht: nichts
	for _, x := range []struct {
		name string
		r    *http.Request
	}{
		{"embed", sfReq("/admin/backup?embed=1")},
		{"Vorgänge", sfReq("/tickets")},
		{"Protokoll", sfReq("/admin/server-config/logs")},
		{"HTMX", func() *http.Request { q := sfReq("/admin/backup"); q.Header.Set("HX-Request", "true"); return q }()},
	} {
		b := sfBase(h, x.r)
		b.CanBackup = true
		h.attachSettingsTree(x.r, b)
		if b.Settings != nil {
			t.Errorf("%s: Baum gesetzt", x.name)
		}
	}

	// Vorgangs- bzw. Lagerbaum schon da: kein zweiter Baum
	b = sfBase(h, r)
	b.CanBackup = true
	b.Work = &workFrame{Kind: workKinds["fault"]}
	h.attachSettingsTree(r, b)
	if b.Settings != nil {
		t.Error("Work gesetzt: trotzdem Einstellbaum")
	}
	b = sfBase(h, r)
	b.CanBackup = true
	b.Stock = &stockFrame{Page: "parts"}
	h.attachSettingsTree(r, b)
	if b.Settings != nil {
		t.Error("Stock gesetzt: trotzdem Einstellbaum")
	}

	// Gast und Systembenutzer (Terminal): kein Baum
	guest := httptest.NewRequest("GET", "/categories", nil)
	b = sfBase(h, guest)
	h.attachSettingsTree(guest, b)
	if b.Settings != nil {
		t.Error("Gast mit Einstellbaum")
	}
	// Systembenutzer nur im Kontext (BaseData ohne IsSystemUser)
	sys := httptest.NewRequest("GET", "/categories", nil)
	sys = sys.WithContext(context.WithValue(sys.Context(), "user", &users.User{ID: "t1", Role: "terminal", IsSystemUser: true})) //nolint:staticcheck // Schlüssel wie getUser
	b = sfBase(h, sys)
	h.attachSettingsTree(sys, b)
	if b.Settings != nil {
		t.Error("Systembenutzer (Kontext) mit Einstellbaum")
	}
	// Systembenutzer nur in BaseData (Kontext: gewöhnliche Person)
	cat := sfReq("/categories")
	b = sfBase(h, cat)
	b.IsSystemUser = true
	h.attachSettingsTree(cat, b)
	if b.Settings != nil {
		t.Error("Systembenutzer (BaseData) mit Einstellbaum")
	}
	// Gegenprobe: dieselbe Seite für eine gewöhnliche Person hat den Baum
	b = sfBase(h, cat)
	h.attachSettingsTree(cat, b)
	if b.Settings == nil {
		t.Fatal("Kategorien ohne Einstellbaum")
	}

	// Kurzsitzung am Leitstand (Ruling): kein Baum – über BaseData und über das Cookie
	b = sfBase(h, cat)
	b.IsBoardVisit = true
	h.attachSettingsTree(cat, b)
	if b.Settings != nil {
		t.Error("Kurzsitzung (BaseData) mit Einstellbaum")
	}
	visit := sfReq("/categories")
	visit.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	b = sfBase(h, visit)
	h.attachSettingsTree(visit, b)
	if b.Settings != nil {
		t.Error("Kurzsitzung (Cookie) mit Einstellbaum")
	}
	// Override-Sitzung (Anmelden zur Erledigung): Baum nach den Rechten der handelnden Person
	b = sfBase(h, r)
	b.IsOverrideSession, b.CanBackup = true, true
	h.attachSettingsTree(r, b)
	if b.Settings == nil || b.Settings.Sel.Leaf != "nav:backup" {
		t.Errorf("Override-Sitzung: %+v", b.Settings)
	}
	hb0 := sfHandler() // handelnde Person ohne Rechte: nur Kategorien (für alle)
	b = sfBase(hb0, r)
	b.IsOverrideSession = true
	hb0.attachSettingsTree(r, b)
	if b.Settings == nil || b.Settings.Sel.Leaf != "" || visibleSettingsLeaves(t, *b.Settings.Tree)["g:updates"] != nil {
		t.Errorf("Override-Sitzung ohne system.backup: %+v", b.Settings)
	}

	// Abschnitt ohne Recht: kein Abschnitt, nichts gewählt (Cockpit)
	hb := sfHandler("system.backup")
	pr := sfReq("/core/settings?abschnitt=push")
	b = sfBase(hb, pr)
	b.CanBackup = true
	hb.attachSettingsTree(pr, b)
	if b.Settings == nil || b.Settings.Section != "" || b.Settings.Sel.Leaf != "" || b.Settings.Tree.Selected != "" {
		t.Errorf("push ohne ManageRoles: %+v", b.Settings)
	}
	// mit Recht: Abschnitt gesetzt
	pr = sfReq("/core/settings?abschnitt=push")
	b = sfBase(h, pr)
	h.attachSettingsTree(pr, b)
	if b.Settings == nil || b.Settings.Section != "push" || b.Settings.Sel.Leaf != "core:push" || b.Settings.Sel.Group != "g:mail" {
		t.Errorf("push mit ManageRoles: %+v", b.Settings)
	}
	// unbekannter Abschnitt: Cockpit
	pr = sfReq("/core/settings?abschnitt=unsinn")
	b = sfBase(h, pr)
	h.attachSettingsTree(pr, b)
	if b.Settings == nil || b.Settings.Section != "" || b.Settings.Sel.Leaf != "" {
		t.Errorf("unbekannter Abschnitt: %+v", b.Settings)
	}
}

func TestSettingsCanForUsesPageChecks(t *testing.T) {
	// Systemverwaltung, aber nicht Rolle admin: keine Server-Einstellungen (canServerConfig)
	r := withTestUser(httptest.NewRequest("GET", "/core/settings", nil))
	viewer := r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u2", Role: "viewer"})) //nolint:staticcheck // Schlüssel wie getUser
	h := sfHandler("system.server_config", "system.manage_roles", "fieldsets.manage", "setup.edit", "system.unifi")
	c := h.settingsCanFor(viewer, sfBase(h, viewer))
	if c.ServerConfig || !c.ManageRoles || !c.CoreRoles || !c.PKI || !c.FieldSets || !c.SetupEdit || c.DowntimeEdit || c.Defaults || c.Omada || c.SNMP {
		t.Errorf("viewer: %+v", c)
	}
	if !c.Unifi {
		t.Error("Unifi: Recht system.unifi nicht übernommen")
	}
	// Rolle admin mit system.server_config
	c = h.settingsCanFor(r, sfBase(h, r))
	if !c.ServerConfig {
		t.Error("admin mit system.server_config: ServerConfig falsch")
	}
	// Zertifikate auch mit pki.manage allein (canPKI)
	hp := sfHandler("pki.manage")
	if c := hp.settingsCanFor(r, sfBase(hp, r)); !c.PKI || c.ManageRoles {
		t.Errorf("pki.manage: %+v", c)
	}
	// Einzelrechte wie die Seiten: Standards, Stillstände, SNMP
	hs := sfHandler(permDefaults, permDowntimeEdit, permSNMP)
	c = hs.settingsCanFor(r, sfBase(hs, r))
	if !c.Defaults || !c.DowntimeEdit || !c.SNMP || c.ManageRoles {
		t.Errorf("Einzelrechte: %+v", c)
	}
	// Benutzerverwaltung: eigenes Recht überall (coreMay), nicht BaseData.CanManageUsers
	b := sfBase(hs, r)
	b.CanManageUsers = true
	if c := hs.settingsCanFor(r, b); c.ManageUsers {
		t.Error("ManageUsers ohne system.manage_users")
	}
	hu := sfHandler("system.manage_users")
	if c := hu.settingsCanFor(r, sfBase(hu, r)); !c.ManageUsers {
		t.Error("ManageUsers nicht übernommen")
	}
	// Kurzsitzung am Leitstand und Systembenutzer: keine Rechte der Core-Abschnitte
	all := sfHandler("system.manage_roles", "system.manage_users", permDefaults, permSetupEdit, permDowntimeEdit)
	bv := withTestUser(httptest.NewRequest("GET", "/core/settings", nil))
	bv.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	sys := r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u3", Role: "terminal", IsSystemUser: true})) //nolint:staticcheck // Schlüssel wie getUser
	for name, rq := range map[string]*http.Request{"Kurzsitzung": bv, "Systembenutzer": sys} {
		if c := all.settingsCanFor(rq, sfBase(all, rq)); c.CoreRoles || c.ManageUsers || c.Defaults || c.SetupEdit || c.DowntimeEdit {
			t.Errorf("%s: %+v", name, c)
		}
	}
	// Navigation: wie navDef.show
	b = sfBase(hs, r)
	b.CanBackup = true
	c = hs.settingsCanFor(r, b)
	if !c.Nav("backup") || c.Nav("cleanup") || c.Nav("gibt-es-nicht") || !c.Nav("categories") {
		t.Errorf("Nav: backup %v cleanup %v unbekannt %v Kategorien %v", c.Nav("backup"), c.Nav("cleanup"), c.Nav("gibt-es-nicht"), c.Nav("categories"))
	}
}

func TestSettingsTreeViewMobile(t *testing.T) {
	cases := []struct{ path, query, want string }{
		{"/core/settings", "", "tree"},
		{"/core/settings", "abschnitt=push", "detail"},
		{"/core/settings", "notice=gespeichert", "detail"},
		{"/core/settings", "abschnitt=push&baum=1", "tree"},
		// Rückfragen und Meldungen ohne Abschnitt zeigen die Seite (sonst verdeckt der Baum sie)
		{"/core/settings", "ask=1", "detail"},
		{"/core/settings", "ask=os", "detail"},
		{"/core/settings", "err=x", "detail"},
		{"/core/settings", "bereich=verwaltung", "tree"},
		{"/core/settings", "bereich=verwaltung&baum=1", "tree"},
		{"/core/settings", "ask=1&baum=1", "tree"},
		{"/admin/backup", "", "detail"},
		{"/admin/backup", "baum=1", "tree"},
		{"/admin/server-config", "tab=mail", "detail"},
		{"/admin/server-config", "tab=mail&baum=1", "tree"},
		{"/core/settings/pki", "baum=1", "tree"},
	}
	for _, c := range cases {
		q, _ := url.ParseQuery(c.query)
		if got := settingsTreeView(c.path, q); got != c.want {
			t.Errorf("%s?%s: %q, erwartet %q", c.path, c.query, got, c.want)
		}
	}
	// Zurück führt auf den aktuellen Pfad mit dem Baum
	h := sfHandler("system.manage_roles", "system.server_config")
	for path, want := range map[string]string{
		"/core/settings?abschnitt=push":     "/core/settings?baum=1",
		"/admin/server-config?tab=mail":     "/admin/server-config?baum=1",
		"/core/settings/grafana":            "/core/settings/grafana?baum=1",
		"/core/settings?abschnitt=x&baum=1": "/core/settings?baum=1",
	} {
		r := sfReq(path)
		b := sfBase(h, r)
		h.attachSettingsTree(r, b)
		if b.Settings == nil || b.Settings.Tree.BackURL != want {
			t.Errorf("%s: BackURL %+v, erwartet %s", path, b.Settings, want)
		}
	}
}

func TestRibbonSettingsPageTab(t *testing.T) {
	// Einstellseite ohne Bereichsreiter (z. B. Eintrag in einen anderen Bereich verschoben), aber
	// mit Band der Seite (Seitenaufbau): eigener Reiter „seite“ wie bei Vorgängen und Lager
	seite := func(b *BaseData) *ribbonTab {
		for _, tab := range ribbonFor(b) {
			if tab.Key == "seite" {
				return &tab
			}
		}
		return nil
	}
	b := &BaseData{NewFrame: true, Lang: "de", Page: "ui-layout"}
	if len(pageActions(b).Band) == 0 {
		t.Fatal("Seitenaufbau ohne Band der Seite – Testvoraussetzung fehlt")
	}
	if seite(b) != nil {
		t.Fatal("ohne Einstellbaum schon ein Reiter „seite“")
	}
	b.Settings = &settingsFrame{Tree: &treeView{Kind: "settings"}}
	tab := seite(b)
	if tab == nil || !tab.Selected || !tab.Page || tab.Label != "Einstellungen" || len(tab.Groups) == 0 {
		t.Errorf("Reiter „seite“ an der Einstellseite: %+v", tab)
	}
}

// TestWorkStockClearSettings: baseData hängt den Einstellbaum vor den Vorgangs- und
// Lagerseiten an; setzen diese ihren Rahmen, fällt der Einstellbaum weg (nie zwei Bäume).
func TestWorkStockClearSettings(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	set := func() *BaseData {
		return &BaseData{NewFrame: true, Lang: "de", Settings: &settingsFrame{Tree: &treeView{Kind: "settings"}}}
	}
	b := set()
	h.attachWorkTree(withTestUser(httptest.NewRequest("GET", "/faults", nil)), b, "fault", workSel{}, wfArea())
	if b.Work == nil || b.Settings != nil {
		t.Errorf("Vorgänge: Work %v, Settings %+v", b.Work != nil, b.Settings)
	}
	b = set()
	h.attachStockTree(withTestUser(httptest.NewRequest("GET", "/inventory?embed=1", nil)), b, "parts", stockSel{}, nil)
	if b.Stock == nil || b.Settings != nil {
		t.Errorf("Lager: Stock %v, Settings %+v", b.Stock != nil, b.Settings)
	}
}
