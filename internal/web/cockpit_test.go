package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Baum und Detail Paket 3a, Aufgabe 12: Cockpit der Core-Einstellungen aus Widgets – ohne Datenbank.

func cockpitDefByType(t *testing.T, typ string) WidgetDef {
	t.Helper()
	for _, d := range cockpitDefs {
		if d.Type == typ {
			return d
		}
	}
	t.Fatalf("Widget %q fehlt in cockpitDefs", typ)
	return WidgetDef{}
}

func TestCockpitDefs(t *testing.T) {
	if cockpitBoard.Key != "cockpit" || cockpitBoard.Base != "/core/settings/cockpit" {
		t.Fatalf("Board: Key %q Base %q", cockpitBoard.Key, cockpitBoard.Base)
	}
	if keyDefaultCockpit != "defaults.widgets.cockpit" {
		t.Errorf("keyDefaultCockpit = %q", keyDefaultCockpit)
	}
	if len(cockpitDefs) != 6 {
		t.Fatalf("%d Widgets statt 6", len(cockpitDefs))
	}
	fixed := map[string]string{
		"cockpit_version": "leaf:core:updates",
		"cockpit_backup":  "leaf:nav:backup",
		"cockpit_cluster": "leaf:srv:dr",
		"cockpit_mail":    "leaf:srv:mail",
	}
	for typ, perm := range fixed {
		if d := cockpitDefByType(t, typ); d.Perm != perm {
			t.Errorf("%s: Recht %q statt %q", typ, d.Perm, perm)
		}
	}
	// Zertifikate: je Quelle ein eigenes Recht (PKI der Nextcloud, Let's Encrypt der Server-Einstellungen)
	certs := cockpitDefByType(t, "cockpit_certs")
	if alts := strings.Split(certs.Perm, "|"); len(alts) != 2 || alts[0] != "leaf:page:pki" || alts[1] != cockpitPermLE {
		t.Errorf("cockpit_certs: Recht %q", certs.Perm)
	}
	// Warnungen: kein festes Blatt – sichtbar, sobald eine der anderen Quellen sichtbar ist
	warn := cockpitDefByType(t, "cockpit_warnings")
	var others []string
	for _, d := range cockpitDefs {
		if d.Type != "cockpit_warnings" {
			others = append(others, strings.Split(d.Perm, "|")...)
		}
	}
	got := strings.Split(warn.Perm, "|")
	sort.Strings(got)
	sort.Strings(others)
	if strings.Join(got, " ") != strings.Join(others, " ") {
		t.Errorf("cockpit_warnings: Recht %q, erwartet die Quellen %v", warn.Perm, others)
	}
	cats := map[string]bool{}
	for _, c := range cockpitBoard.Categories {
		cats[c] = true
	}
	defaults := map[string]bool{}
	for _, w := range defaultCockpitWidgets() {
		defaults[w.Type] = true
	}
	for _, d := range cockpitDefs {
		if d.Name == "" || d.Icon == "" || d.Desc == "" || d.load == nil || !cats[d.Category] {
			t.Errorf("%s: unvollständig (%+v)", d.Type, d)
		}
		if !defaults[d.Type] {
			t.Errorf("%s fehlt in der Vorgabe im Programm", d.Type)
		}
		// jedes Widget führt in seinen Abschnitt – bei Blättern genau dessen Adresse
		href := cockpitSectionHref(d.Type)
		if href == "" && d.Type != "cockpit_warnings" { // Warnungen verweisen einzeln (K3)
			t.Errorf("%s: kein Verweis auf den Abschnitt", d.Type)
		}
		for _, alt := range strings.Split(d.Perm, "|") {
			key, isLeaf := strings.CutPrefix(alt, "leaf:")
			if !isLeaf {
				continue
			}
			l, ok := settingsLeafIndex[key]
			if !ok {
				t.Errorf("%s: unbekanntes Blatt %q", d.Type, key)
				continue
			}
			if d.Type != "cockpit_warnings" && d.Type != "cockpit_certs" && href != l.Href {
				t.Errorf("%s: Verweis %q statt %q", d.Type, href, l.Href)
			}
		}
	}
	if cockpitSectionHref("cockpit_certs") != settingsLeafIndex["page:pki"].Href {
		t.Errorf("cockpit_certs: Verweis %q", cockpitSectionHref("cockpit_certs"))
	}
	if cockpitSectionHref("cockpit_warnings") != "" { // kein Verweis auf das Cockpit selbst
		t.Errorf("cockpit_warnings: Verweis %q", cockpitSectionHref("cockpit_warnings"))
	}
	// eine Kachel aus fremdem Katalog (Startseite) gibt es im Cockpit nicht
	if list, _ := sanitizeWidgetsFor(cockpitBoard, []WidgetInstance{{ID: "x", Type: "note"}, {ID: "y", Type: "cockpit_mail"}}); len(list) != 1 || list[0].Type != "cockpit_mail" {
		t.Errorf("Prüfung des Cockpits: %+v", list)
	}
}

// cockpitTypes: Widget-Arten der Kacheln und des Katalogs.
func cockpitTypes(views []DashboardWidgetView, cat []WidgetCatalogGroup) (string, string) {
	var v, c []string
	for _, x := range views {
		v = append(v, x.Type)
	}
	for _, g := range cat {
		for _, d := range g.Items {
			c = append(c, d.Type)
		}
	}
	sort.Strings(v)
	sort.Strings(c)
	return strings.Join(v, " "), strings.Join(c, " ")
}

func TestCockpitWidgetRights(t *testing.T) {
	// nur system.backup: nur „Letzte Sicherung“ und „Offene Warnungen“
	h := sfHandler("system.backup")
	h.tmpl = loadTestTemplates(t)
	r := sfReq("/core/settings")
	b := sfBase(h, r)
	b.CanBackup = true
	can := h.cockpitCan(r, b)
	views, cat, _ := h.widgetViewsFor(r, cockpitBoard, can)
	v, c := cockpitTypes(views, cat)
	if want := "cockpit_backup cockpit_warnings"; v != want || c != want {
		t.Errorf("nur Datensicherung: Kacheln %q, Katalog %q – erwartet %q", v, c, want)
	}
	// Fragment eines fremden Widgets: „Keine Berechtigung.“
	var verID string
	for _, w := range cockpitBoard.Load(h, r.Context(), getUser(r).ID) {
		if w.Type == "cockpit_version" {
			verID = w.ID
		}
	}
	if verID == "" {
		t.Fatal("Vorgabe ohne Versions-Widget")
	}
	for _, id := range []string{verID, "new"} {
		target := cockpitBoard.Base + "/w/" + id
		if id == "new" {
			target += "?type=cockpit_mail"
		}
		rr := sfReq(target)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		rr = rr.WithContext(context.WithValue(rr.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		h.widgetFragment(w, rr, cockpitBoard, can)
		if !strings.Contains(w.Body.String(), "Keine Berechtigung.") {
			t.Errorf("Fragment %s ohne Recht: %.200s", id, w.Body.String())
		}
	}
	// Offene Warnungen: nur aus Quellen, die die Person sehen darf
	src := []cockpitSource{
		{Type: "cockpit_version", Perm: cockpitPermVersion, Load: func(*Handler, context.Context, string, func(string) bool) (cockpitData, error) {
			return cockpitData{Warnings: []cockpitWarn{{Text: "Update verfügbar"}}}, nil
		}},
		{Type: "cockpit_backup", Perm: cockpitPermBackup, Load: func(*Handler, context.Context, string, func(string) bool) (cockpitData, error) {
			return cockpitData{Warnings: []cockpitWarn{{Text: "Letzte Sicherung fehlgeschlagen"}}}, nil
		}},
		{Type: "cockpit_mail", Perm: cockpitPermMail, Load: func(*Handler, context.Context, string, func(string) bool) (cockpitData, error) {
			t.Error("Quelle ohne Recht geladen")
			return cockpitData{}, nil
		}},
	}
	d := h.cockpitWarningsFrom(r.Context(), "u1", can, src)
	if len(d.Warnings) != 1 || d.Warnings[0].Text != "Letzte Sicherung fehlgeschlagen" {
		t.Errorf("Warnungen nur Datensicherung: %+v", d.Warnings)
	}
	// Fehler einer Quelle: Hinweis statt Abbruch
	src[1].Load = func(*Handler, context.Context, string, func(string) bool) (cockpitData, error) {
		return cockpitData{}, context.DeadlineExceeded
	}
	if d := h.cockpitWarningsFrom(r.Context(), "u1", can, src); len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0].Text, "konnte nicht geladen werden") {
		t.Errorf("Fehler einer Quelle: %+v", d.Warnings)
	}

	// Rollenverwaltung und Zertifikate (überall): Version und Zertifikate (PKI), keine Sicherung
	h2 := sfHandler(permManageRoles, "pki.manage")
	r2 := sfReq("/core/settings")
	can2 := h2.cockpitCan(r2, sfBase(h2, r2))
	if !can2(cockpitPermVersion) || !can2(cockpitDefByType(t, "cockpit_certs").Perm) || can2(cockpitPermBackup) || can2(cockpitPermLE) {
		t.Error("Rollenverwaltung: falsche Widgets")
	}
	// verschließend: unbekannte Angabe, leeres Recht, Systembenutzer, Kurzsitzung am Leitstand
	if can("") || can("tickets.view") || can("leaf:unbekannt") {
		t.Error("unbekanntes Recht gilt als erlaubt")
	}
	sys := httptest.NewRequest("GET", "/core/settings", nil)
	sys = sys.WithContext(context.WithValue(sys.Context(), "user", &users.User{ID: "u2", Role: "admin", IsSystemUser: true})) //nolint:staticcheck // Schlüssel wie getUser
	sb := sfBase(h, sys)
	sb.CanBackup = true
	if h.cockpitCan(sys, sb)(cockpitPermBackup) {
		t.Error("Systembenutzer sieht Cockpit-Widgets")
	}
}

func TestCockpitDefaultGate(t *testing.T) {
	_, perm, refType, _, ok := matchGate("POST", "/core/settings/cockpit/default")
	if !ok || perm != permUIDefaults || refType != gateEverywhere {
		t.Fatalf("Gate: ok %v, Recht %q, Typ %q", ok, perm, refType)
	}
	if _, _, _, _, ok := matchGate("POST", "/core/settings/cockpit/widgets"); ok {
		t.Error("eigene Zusammenstellung braucht kein Gate-Recht")
	}
	// ohne Recht: 403, nichts geschrieben (ohne Datenbank würde jeder Schreibversuch scheitern)
	h := sfHandler(permManageRoles, "system.backup")
	for _, action := range []string{"set", "reset"} {
		r := withTestUser(httptest.NewRequest("POST", "/core/settings/cockpit/default", strings.NewReader("action="+action)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.CockpitDefaultWeb(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: HTTP %d", action, w.Code)
		}
	}
	// ohne Einstellbaum-Recht: weder Fragment noch Speichern
	h = sfHandler("tickets.view")
	for _, c := range []struct {
		method, path string
		fn           http.HandlerFunc
	}{
		{"GET", "/core/settings/cockpit/w/c1", h.CockpitWidgetWeb},
		{"POST", "/core/settings/cockpit/widgets", h.CockpitWidgetsSaveWeb},
	} {
		r := withTestUser(httptest.NewRequest(c.method, c.path, strings.NewReader(`{"reset":true}`)))
		w := httptest.NewRecorder()
		c.fn(w, r) // ohne Datenbank: ein Speicherversuch fiele auf
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s ohne Recht: HTTP %d", c.method, c.path, w.Code)
		}
	}
}

func TestCoreSettingsCockpitRender(t *testing.T) {
	views := []DashboardWidgetView{{WidgetInstance: WidgetInstance{ID: "c1", Type: "cockpit_backup", Size: 2, Col: 1, Row: 1, Span: 6, Height: 2},
		Def: cockpitDefByType(t, "cockpit_backup"), Title: "Letzte Sicherung"}}
	page := func(newFrame bool, f *settingsFrame) CoreSettingsPageData {
		d := CoreSettingsPageData{CanManageRoles: true, CanSetupEdit: true, Defaults: DefaultsView{Allowed: true},
			Widgets: views, WidgetBase: cockpitBoard.Base}
		d.Title, d.Page, d.NewFrame, d.Lang, d.Settings = "Core-Einstellungen", "core-settings", newFrame, "de", f
		if f != nil {
			d.Section = f.Section
		}
		return d
	}
	// neuer Rahmen ohne Abschnitt: Raster des Cockpits, keine Karte
	html := renderCoreContent(t, page(true, &settingsFrame{Cockpit: true}))
	if !strings.Contains(html, `data-dw-base="/core/settings/cockpit"`) || !strings.Contains(html, `data-type="cockpit_backup"`) {
		t.Errorf("Cockpit fehlt: %.400s", html)
	}
	for _, not := range []string{`class="card-title"`, `id="defaults"`, "Für diesen Abschnitt gibt es hier nichts einzustellen."} {
		if strings.Contains(html, not) {
			t.Errorf("Cockpit zeigt %q", not)
		}
	}
	// neuer Rahmen mit Abschnitt: Karte, kein Cockpit
	html = renderCoreContent(t, page(true, &settingsFrame{Section: "vorgaben"}))
	if !strings.Contains(html, `id="defaults"`) || strings.Contains(html, `id="dw-root"`) {
		t.Errorf("Abschnitt: Karte fehlt oder Cockpit da")
	}
	// klassisch: kein Cockpit (Byte für Byte: TestClassicAdminContentUnchanged)
	if html = renderCoreContent(t, page(false, nil)); strings.Contains(html, `id="dw-root"`) {
		t.Error("klassischer Rahmen mit Cockpit")
	}
}

func TestCockpitBand(t *testing.T) {
	group := func(b *BaseData, label string) ([]ribbonItem, bool) {
		for _, g := range pageActions(b).Band {
			if g.Label == label {
				return g.Items, true
			}
		}
		return nil, false
	}
	b := settingsBase("core-settings", "", false)
	b.Settings.Cockpit, b.Settings.CockpitFirm = true, true
	items, ok := group(b, "Cockpit")
	if !ok {
		t.Fatal("Gruppe „Cockpit“ fehlt")
	}
	want := []struct{ key, action, label, when string }{
		{"grid-edit", "grid-edit", "Bearbeiten", "idle"},
		{"addw", "addw", "Widget hinzufügen", "editing"},
		{"save-edit", "save-edit", "Speichern", "editing"},
		{"cancel-edit", "cancel-edit", "Abbrechen", "editing"},
		{"dash-reset", "dash-reset", "Auf Vorgabe zurücksetzen", "idle"},
		{"cockpit-standard", "cockpit-standard", "Als Standard für alle setzen", "idle"},
	}
	if len(items) != len(want) {
		t.Fatalf("Gruppe „Cockpit“: %d Einträge statt %d", len(items), len(want))
	}
	for i, w := range want {
		if it := items[i]; it.Key != w.key || it.Action != w.action || it.Label != w.label || it.When != w.when {
			t.Errorf("Eintrag %d: %+v, erwartet %+v", i, it, w)
		}
	}
	if !items[2].Primary {
		t.Error("Speichern ist nicht hervorgehoben")
	}
	if _, ok := group(b, "Abschnitt"); ok {
		t.Error("Cockpit mit Gruppe „Abschnitt“")
	}
	// ohne Oberflächen-Vorgaben überall: kein „Als Standard für alle“
	b.Settings.CockpitFirm = false
	items, _ = group(b, "Cockpit")
	if _, ok := settingsItem(items, "cockpit-standard"); ok {
		t.Error("„Als Standard für alle“ ohne Recht")
	}
	// Abschnitt gewählt: keine Gruppe „Cockpit“, Gruppe „Abschnitt“ da
	b = settingsBase("core-settings", "core:faelligkeiten", true)
	if _, ok := group(b, "Cockpit"); ok {
		t.Error("Abschnitt mit Gruppe „Cockpit“")
	}
	if _, ok := group(b, "Abschnitt"); !ok {
		t.Error("Abschnitt ohne Gruppe „Abschnitt“")
	}

	// baseData: Cockpit nur ohne gültigen Abschnitt, Firmenvorgabe nur mit dem Recht überall
	h := sfHandler(permManageRoles, permUIDefaults)
	for _, c := range []struct {
		target        string
		cockpit, firm bool
	}{
		{"/core/settings", true, true},
		{"/core/settings?abschnitt=unbekannt", true, true},
		{"/core/settings?abschnitt=faelligkeiten", false, false},
		{"/admin/backup", false, false},
	} {
		r := sfReq(c.target)
		sb := sfBase(h, r)
		sb.CanBackup = true
		h.attachSettingsTree(r, sb)
		if sb.Settings == nil || sb.Settings.Cockpit != c.cockpit || sb.Settings.CockpitFirm != c.firm {
			t.Errorf("%s: %+v", c.target, sb.Settings)
		}
	}
	h = sfHandler(permManageRoles)
	r := sfReq("/core/settings")
	sb := sfBase(h, r)
	h.attachSettingsTree(r, sb)
	if sb.Settings == nil || !sb.Settings.Cockpit || sb.Settings.CockpitFirm {
		t.Errorf("ohne Oberflächen-Vorgaben: %+v", sb.Settings)
	}

	// Menüband und Skript kennen beide neuen Aktionen
	js := uiFile(t, "pdh-frame.js")
	for _, a := range []string{"grid-edit", "cockpit-standard"} {
		found := false
		for _, k := range ribbonActions {
			found = found || k == a
		}
		if !found {
			t.Errorf("ribbonActions kennt %q nicht", a)
		}
		if !strings.Contains(js, "'"+a+"': function") {
			t.Errorf("pdh-frame.js führt %q nicht aus", a)
		}
	}
	if !strings.Contains(js, "/core/settings/cockpit/default") || !strings.Contains(js, "window.dwEdit(true)") {
		t.Error("pdh-frame.js: Firmenvorgabe oder Bearbeiten des Rasters fehlt")
	}
}

// W1 (Korrekturrunde 1): Ohne Cockpit-Widget führt /core/settings ohne Abschnitt im neuen Rahmen
// auf das erste sichtbare Blatt (Reihenfolge des Baums) – nie stumm auf „/“. Mit Cockpit-Widget
// bleibt das Cockpit; klassisch gibt es keinen Baum und kein Ziel.
func TestCockpitFirstLeaf(t *testing.T) {
	cases := []struct {
		name    string
		perms   []string
		cockpit bool
		first   string
	}{
		{"nur Kategorien", []string{"tickets.view"}, false, settingsLeafIndex["nav:categories"].Href},
		{"nur Rüstzeiten", []string{permSetupEdit}, false, settingsLeafIndex["core:ruestzeiten"].Href},
		{"Datensicherung", []string{"system.backup"}, true, ""},
	}
	for _, c := range cases {
		h := sfHandler(c.perms...)
		r := sfReq("/core/settings")
		b := sfBase(h, r)
		b.CanBackup = h.hasPerm(r, "system.backup")
		h.attachSettingsTree(r, b)
		if b.Settings == nil {
			t.Fatalf("%s: kein Einstellbaum", c.name)
		}
		if b.Settings.Cockpit != c.cockpit || b.Settings.First != c.first {
			t.Errorf("%s: Cockpit %v, erstes Blatt %q – erwartet %v, %q", c.name, b.Settings.Cockpit, b.Settings.First, c.cockpit, c.first)
		}
	}
	// mit gewähltem Abschnitt kein Ziel
	h := sfHandler(permSetupEdit)
	r := sfReq("/core/settings?abschnitt=ruestzeiten")
	b := sfBase(h, r)
	h.attachSettingsTree(r, b)
	if b.Settings == nil || b.Settings.Section != "ruestzeiten" || b.Settings.First != "" {
		t.Errorf("Abschnitt gewählt: %+v", b.Settings)
	}
	// Seite: Weiterleitung auf das Ziel, klassisch weiterhin keine
	if got := settingsFirstLeaf(h.settingsCanFor(r, b)); got != settingsLeafIndex["core:ruestzeiten"].Href {
		t.Errorf("settingsFirstLeaf: %q", got)
	}
}

// N1/N2/N3 (Aufgabe 14): Die Weiterleitung nimmt notice, error und baum=1 mit (sonst nichts,
// sauber kodiert, keine fremde Adresse); das Ziel lädt im neuen Rahmen als richtiges Blatt ohne
// weitere Weiterleitung; mit baum=1 zeigt es am Handy den Baum – „Zurück“ führt nie auf sich selbst.
func TestCockpitFirstLeafRedirect(t *testing.T) {
	q := url.Values{"notice": {"Gespeichert & fertig"}, "error": {"x y"}, "baum": {"1"}, "abschnitt": {"zzz"}, "evil": {"1"}}
	got := settingsFirstRedirect("/categories", q)
	u, err := url.Parse(got)
	if err != nil || u.Path != "/categories" {
		t.Fatalf("Ziel: %q", got)
	}
	if v := u.Query(); v.Get("notice") != "Gespeichert & fertig" || v.Get("error") != "x y" || v.Get("baum") != "1" || v.Get("evil") != "" || v.Get("abschnitt") != "" {
		t.Errorf("Abfrage: %q", got)
	}
	if !strings.Contains(got, "notice=Gespeichert+%26+fertig") {
		t.Errorf("nicht sauber kodiert: %q", got)
	}
	// Ziel mit eigener Abfrage (Abschnitt) bleibt, ohne Wünsche gar keine Zusätze
	if got := settingsFirstRedirect(settingsLeafIndex["core:ruestzeiten"].Href, nil); got != settingsLeafIndex["core:ruestzeiten"].Href {
		t.Errorf("ohne Abfrage: %q", got)
	}
	if got := settingsFirstRedirect("//evil.example/x", q); got != "/" {
		t.Errorf("fremde Adresse: %q", got)
	}

	// Ziel folgen: richtiges Blatt, kein weiteres Ziel, mit baum=1 die Baumansicht
	for _, c := range []struct {
		perms []string
		leaf  string
	}{
		{[]string{"tickets.view"}, "nav:categories"},
		{[]string{permSetupEdit}, "core:ruestzeiten"},
	} {
		h := sfHandler(c.perms...)
		r0 := sfReq("/core/settings")
		b0 := sfBase(h, r0)
		h.attachSettingsTree(r0, b0)
		if b0.Settings == nil || b0.Settings.First == "" {
			t.Fatalf("%s: kein Ziel", c.leaf)
		}
		target := settingsFirstRedirect(b0.Settings.First, url.Values{"baum": {"1"}})
		r := sfReq(target)
		b := sfBase(h, r)
		h.attachSettingsTree(r, b)
		if b.Settings == nil || b.Settings.Sel.Leaf != c.leaf || b.Settings.First != "" {
			t.Fatalf("%s: Ziel %q lädt als %+v", c.leaf, target, b.Settings)
		}
		if b.Settings.Tree.View != "tree" {
			t.Errorf("%s: mit baum=1 Ansicht %q statt tree", c.leaf, b.Settings.Tree.View)
		}
	}
	// klassischer Rahmen (K5): ohne Core-Abschnitt führt /core/settings auf „/“ – so belassen
	src, err := os.ReadFile("core_settings.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `!coreSectionsAny(secOK) && !cockpit {`) || !strings.Contains(string(src), `http.Redirect(w, r, "/", http.StatusFound)`) {
		t.Error("klassisch: ohne Core-Abschnitt soll /core/settings auf / führen")
	}
}

// K2 (Korrekturrunde 1): Zertifikate der Nextcloud – bei einem Lesefehler neutral „Stand nicht
// lesbar“, nie grün „0 gültig“.
func TestCockpitPKILine(t *testing.T) {
	l, w := cockpitPKILine("de", 0, 0, context.DeadlineExceeded)
	if l.Value != "Stand nicht lesbar" || l.Tone != "" || w != nil {
		t.Errorf("Fehler: %+v %+v", l, w)
	}
	l, w = cockpitPKILine("de", 3, 0, nil)
	if l.Value != "3 gültig" || l.Tone != "ok" || w != nil {
		t.Errorf("ohne Ablauf: %+v %+v", l, w)
	}
	l, w = cockpitPKILine("de", 3, 2, nil)
	if l.Tone != "warn" || w == nil || !strings.Contains(w.Text, "2 Zertifikate") || w.Href != settingsLeafIndex["page:pki"].Href {
		t.Errorf("bald ablaufend: %+v %+v", l, w)
	}
}
