package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"pdh/internal/inet"
	"pdh/internal/integrations/snmp"
)

// i18nKeys sammelt alle uebersetzbaren Texte: {{t "…"}} in den Vorlagen und
// die Seitentitel aus h.baseData(r, page, "Titel", "Kontext").
func i18nKeys(t *testing.T) map[string][]string {
	t.Helper()
	keys := map[string][]string{}
	add := func(k, where string) {
		if k != "" {
			keys[k] = append(keys[k], where)
		}
	}
	tplRe := regexp.MustCompile(`\{\{-?\s*th?\s+"((?:[^"\\]|\\.)*)"`)
	root := filepath.Join("..", "..", "web", "templates")
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".gohtml") {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, m := range tplRe.FindAllStringSubmatch(string(b), -1) {
			add(strings.ReplaceAll(m[1], `\"`, `"`), filepath.Base(p))
		}
		return nil
	})
	// tr(…, "Text", …) mit woertlichem Text im Go-Code
	trRe := regexp.MustCompile(`\btr\([^,()]+(?:\([^()]*\))?, "((?:[^"\\]|\\.)*)"`)
	// uiError("Text"): Fehlermeldungen, die beim Ausgeben uebersetzt werden
	errRe := regexp.MustCompile(`\b(?:uiError|trErrorf)\("((?:[^"\\]|\\.)*)"[,)]`)
	// netTx(Sprache, "Text", …): Texte der Karte „Adresse bearbeiten“ (network_server_edit.go)
	netTxRe := regexp.MustCompile(`\bnetTx\([^,()]+, "((?:[^"\\]|\\.)*)"`)
	goRe := regexp.MustCompile(`h\.baseData\(r, "[^"]*", "((?:[^"\\]|\\.)*)", "((?:[^"\\]|\\.)*)"\)`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range goRe.FindAllStringSubmatch(string(b), -1) {
			add(m[1], f)
			add(m[2], f)
		}
		for _, m := range trRe.FindAllStringSubmatch(string(b), -1) {
			add(strings.ReplaceAll(m[1], `\"`, `"`), f)
		}
		for _, m := range errRe.FindAllStringSubmatch(string(b), -1) {
			add(strings.ReplaceAll(m[1], `\"`, `"`), f)
		}
		for _, m := range netTxRe.FindAllStringSubmatch(string(b), -1) {
			add(strings.ReplaceAll(m[1], `\"`, `"`), f)
		}
	}
	for _, m := range qrPhoneTexts { // Anmeldung per QR-Code: Seite am Handy
		add(m, "qrPhoneTexts")
	}
	for _, k := range []string{"qr-handy", "qr-weg", "qr-an", "qr-ab", "qr-seite"} {
		add(twoFactorMsgs[k], "twoFactorMsgs")
	}
	for _, m := range []string{msgQRRejected, msgQRWrong, msgQRExpired, msgQRNextPasskey, msgQRNext, msgPasskeyBadQR} {
		add(m, "qr_login_pc.go")
	}
	for _, m := range netEditTexts { // Konstanten der Karte „Adresse bearbeiten“
		add(m, "netEditTexts")
	}
	// zur Laufzeit uebersetzte Texte (tr mit Variable)
	for _, d := range widgetDefs {
		add(d.Name, "widgetDefs")
		add(d.Desc, "widgetDefs")
		add(d.Empty, "widgetDefs")
	}
	for _, c := range widgetCategories {
		add(c, "widgetCategories")
	}
	for _, d := range cockpitDefs { // Cockpit der Core-Einstellungen (cockpit_widgets.go)
		add(d.Name, "cockpitDefs")
		add(d.Desc, "cockpitDefs")
	}
	for _, c := range cockpitCategories {
		add(c, "cockpitCategories")
	}
	for _, k := range backupKindLabels { // Art des Laufs im Widget „Letzte Sicherung“
		add(k, "backupKindLabels")
	}
	if qa, err := loadQuickActions(nil, context.Background(), "", WidgetInstance{}, func(string) bool { return true }); err == nil {
		for _, a := range qa.([]quickAction) {
			add(a.Name, "quickActions")
		}
	}
	for _, code := range []string{"open", "in_progress", "resolved", "closed", "detected", "analyzing", "pending", "archive", "done", "skipped", "planning", "active", "paused", "completed"} {
		add(statusLabel(code), "statusLabel")
	}
	for _, code := range []string{"low", "medium", "high", "critical"} {
		add(severityWord(code), "severityWord")
	}
	for _, k := range []string{"Ticket", "Störung", "Aufgabe", "Wartung", "Rüstzeit"} { // Arten in "Mir zugewiesen"
		add(k, "listMine")
	}
	for _, d := range appTiles { // Startbildschirm der PDH-App (app_cockpit.go)
		add(d.Label, "appTiles")
		add(d.Hint, "appTiles")
	}
	for _, k := range []string{
		"%d neu", "%d überfällig", "%d heute fällig", "%d zum Schärfen", "%d Wechsel fällig", "%d Prüfungen überfällig", "%d bald fällig", "%d knapp", "%d kritisch",
		"Bitte eine Bezeichnung angeben.", "Ein Text ist zu lang.", "Ungültige Auswahl.",
		"Diese Person darf das Lager hier nicht bearbeiten. Bitte zuerst das Recht „Lager bearbeiten“ geben.",
	} { // zur Laufzeit übersetzt (app_cockpit.go, app_create.go, storage_keeper.go)
		add(k, "appStartTexts")
	}
	for _, tip := range []string{"Wieder nach Abschluss sortieren", "Wieder nach Dringlichkeit sortieren", "Absteigend sortieren", "Aufsteigend sortieren"} { // work_sort.go
		add(tip, "workSortHead")
	}
	for _, g := range navDefaultGroups {
		add(g.Label, "navDefaultGroups")
	}
	for _, l := range []string{"Öffentliche Adresse (Server-Einstellungen)", "Cloudflare-Name (von außen)", "Aufruf dieser Seite"} {
		add(l, "directLinkAddrs")
	}
	for _, d := range directLinkDefs { // Direktlinks (direktlinks.go): Name, Beschreibung, Zugang – mit t im Template
		add(d.Name, "directLinkDefs")
		add(d.Desc, "directLinkDefs")
		lbl, _ := directLinkAccess(d.Access)
		add(lbl, "directLinkDefs")
	}
	for _, c := range slices.Concat(legalMarks, legalKinds, legalApplies, legalDutyKinds, legalBindings, legalCompanyKinds, companyResults, companyFilters) { // Rechtskataster (legal.go, legal_register.go, legal_duties.go)
		add(c.Label, "legal")
	}
	for _, g := range legalGroups {
		add(g.Label, "legal")
	}
	for _, m := range supportMessages { // Support (support.go): Meldungen, Stufen, Dokumente – mit t im Template
		add(m, "support")
	}
	for _, s := range supportTiers {
		for _, v := range []string{s.Name, s.Users, s.Price, s.Reaction, s.Setup} {
			add(v, "supportTiers")
		}
	}
	for _, d := range supportDocs {
		add(d.Title, "supportDocs")
	}
	add(supportUnfinished, "support")
	for _, m := range inetAgentTexts { // Meldungen von Update-Agent und pdh-internet (internet_texts.go)
		add(m, "inetAgentTexts")
	}
	for _, tg := range inet.Targets() { // Internetzugang: Zweck und Ziele in Worten
		add(tg.Purpose, "inet.Targets")
		if !strings.ContainsAny(tg.Host, ".:") {
			add(tg.Host, "inet.Targets")
		}
	}
	add("Betriebssystem-Updates", "inet.AptTargets")
	inetErrRe := regexp.MustCompile(`\b(?:textErr|fail)\("((?:[^"\\]|\\.)*)"`)
	for _, f := range []string{"certs.go", "client.go", "proxy.go"} {
		b, err := os.ReadFile(filepath.Join("..", "inet", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range inetErrRe.FindAllStringSubmatch(string(b), -1) {
			add(strings.ReplaceAll(m[1], `\"`, `"`), "inet/"+f)
		}
	}
	for _, m := range vaultNoteText { // Kennwort-Tresor (vault_people_web.go): Hinweise, Schritte, Stände, Handlungen und Meldungen, mit t im Template
		add(m, "vaultNoteText")
	}
	add(vaultConsentText, "vault")
	for _, s := range vaultSteps(vaultPerson{}) {
		add(s.Title, "vaultSteps")
		add(s.Text, "vaultSteps")
	}
	vaultRe := regexp.MustCompile(`(?:Label: |Text: +|Confirm: +|back\("[a-z]+", |bad\(http\.\w+, |errors\.New\(|msg = |return |p\.Halt, |OrgHalt = )"([A-ZÄÖÜa-zäöü][^"]* [^"]*|[A-ZÄÖÜ][^"]+|[a-zäöü]+)"`)
	for _, f := range []string{"vault_people_web.go", "vault_people.go", filepath.Join("..", "core", "vaultpeople", "plan.go")} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range vaultRe.FindAllStringSubmatch(string(b), -1) {
			if !strings.HasSuffix(m[1], " ") && !strings.HasSuffix(m[1], ":") {
				add(m[1], f)
			}
		}
	}
	for _, d := range navDefs {
		add(d.Label, "navDefs")
	}
	for _, ty := range infraTypes { // Anlagentypen (Auswahl, Legende, Picker)
		add(ty.Label, "infraTypes")
	}
	for _, g := range []string{"machines", "fleet", "pressure", "building"} {
		add(infraTypeGroupLabel(g), "infraTypeGroups")
	}
	for _, m := range snmp.Modes() { // Art der Abfrage in den SNMP-Zugangsprofilen (widgets/snmp.gohtml), mit t im Template
		add(m.Name, "snmpModes")
		add(m.Short, "snmpModes")
		add(m.Warn, "snmpModes")
	}
	for _, m := range snmpSaid { // Meldungen der SNMP-Zugangsprofile (snmp_web.go), übersetzt mit trErr
		add(m, "snmpSaid")
	}
	for _, e := range []error{errSNMPNeedCommunity, errSNMPNeedAuth, errSNMPNeedPriv, errSNMPStale, errSNMPOpenProfile, errSNMPOpenAddr,
		errSNMPNeedOpenOK, errSNMPOpenListNew, errSNMPNotFound, errSNMPNameTaken, errSNMPProfileInUse, errSNMPProfileLimit, errSNMPNoProfile, errSNMPTargetTaken,
		errSNMPTargetLimit, errSNMPSecretUnread, errSNMPNameMissing, errSNMPNameTooLong, errSNMPPort} {
		add(e.Error(), "snmpErrors")
	}
	for _, m := range []string{snmp.MsgPartial, snmp.MsgTooBig, snmp.MsgEmpty, snmp.MsgMute, snmpNeverCommunityText} {
		add(m, "snmpErrors")
	}
	for _, com := range []string{"", "\n", " x"} { // Ablehnungen der Community und der Art aus snmp.Config.Validate
		add(snmp.Config{Host: snmpValidateHostStub, Port: 161, Mode: snmp.ModeV2c, Community: com}.Validate().Error(), "snmpErrors")
	}
	add(snmp.Config{Host: snmpValidateHostStub, Port: 161, Mode: "x"}.Validate().Error(), "snmpErrors")
	for _, m := range warpCheckTexts { // Zugang für Cloudflare-Geräte (warp*.go): Prüfliste, Meldungen und alles, was die Seite mit t zeigt
		add(m, "warpCheckTexts")
	}
	for _, m := range warpNotices {
		add(m, "warpNotices")
	}
	for _, m := range []string{warpTermNobody, warpTermChanged, warpTermNoneLeft, warpTermGone, warpTermHalf, warpTermLost, warpTermLeaked, warpTermByHand, warpTermExpired,
		warpTermOtherAcc, warpTermNotOurs, warpTermFound, warpTermFarAway, warpTermSwitched, warpTermRaced, warpTermSwapped, warpTermRenamed, warpTermUnsure, warpTermKept, warpTermDueText, warpTermErrText, warpNoTerm, warpNoTermWay, warpNoPair, warpNoMatch, msgCardCFTerminal,
		"Es ist noch niemand zugelassen. Bitte zuerst Personen hinzufügen.", "Die Personen in der Zugriffsregel wurden bei Cloudflare geändert", "Es ist niemand mehr zugelassen",
		"In der Zugriffsregel steht niemand mehr, der zugelassen ist", "In der Zugriffsregel steht kein Terminal mehr, das zugelassen ist"} { // Terminals (warp_term.go)
		add(m, "warp_term.go")
	}
	for _, m := range warpTermWarns {
		add(m, "warpTermWarns")
	}
	warpTexts, _ := os.ReadFile("warp_page.go") // Zustände der Terminals: set("…", "ti-…", "Text")
	for _, m := range regexp.MustCompile(`\bset\("\w+", "ti-[\w-]+", "([^"]+)"\)`).FindAllStringSubmatch(string(warpTexts), -1) {
		add(m[1], "warp_page.go")
	}
	warpRe := regexp.MustCompile(`(?:warpErr\(ctx, |errors\.New\(|\bstep\(|\badd\(.*, |warpClose\(ctx, &?c, |\bStep: +|\bbad: |\bnote: |\bErr: |return |\bw = |warpNo\w+ +=  ?)"([A-ZÄÖÜ](?:[^"\\]|\\.)*)"(,|\)|\}|$)`)
	for _, f := range []string{"warp.go", "warp_gate.go", "warp_run.go", "warp_outside.go", "warp_page.go", "warp_term.go"} {
		b, _ := os.ReadFile(f)
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			for _, m := range warpRe.FindAllStringSubmatch(line, -1) {
				add(strings.ReplaceAll(m[1], `\"`, `"`), f)
			}
		}
	}
	for _, m := range identityNotes { // Geräteidentitäten (device_identity_page.go): Meldungen, mit t im Template
		add(m, "identityNotes")
	}
	for _, d := range append(append([]rasterDef{}, rasterDefs...), rasterStammDefs...) { // Bausteine des Rastermodus (raster_layout.go), übersetzt mit tr
		add(d.Label, "rasterDefs")
	}
	for _, d := range pdhLicenseDocs { // Impressum & Lizenzen (imprint.go), übersetzt mit t
		add(d.Title, "pdhLicenseDocs")
	}
	for _, s := range imprintServices {
		add(s.KindLabel(), "imprintServices")
	}
	for where, m := range map[string]map[string]string{"labTrigLabels": labTrigLabels, "labIntervalLabels": labIntervalLabels, "labStatusLabels": labStatusLabels} { // Labor, übersetzt mit t bzw. tr
		for _, v := range m {
			add(v, where)
		}
	}
	for _, g := range settingsGroups { // Einstellbaum (settings_tree.go), übersetzt mit tr
		add(g.Label, "settingsGroups")
		for _, l := range g.Leaves {
			add(l.Label, "settingsGroups")
		}
	}
	return keys
}

func TestI18nCatalogsComplete(t *testing.T) {
	keys := i18nKeys(t)
	if len(keys) < 50 {
		t.Fatalf("nur %d Texte gefunden – Extraktion kaputt?", len(keys))
	}
	for _, l := range supportedLangs {
		if l.Code == defaultLang {
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "i18n", l.Code+".json"))
		if err != nil {
			t.Fatalf("%s: %v", l.Code, err)
		}
		cat := map[string]string{}
		if err := json.Unmarshal(b, &cat); err != nil {
			t.Fatalf("%s.json: %v", l.Code, err)
		}
		var missing []string
		for k := range keys {
			if strings.TrimSpace(cat[k]) == "" {
				missing = append(missing, k)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("%s: %d Übersetzung(en) fehlen, z. B. %q", l.Code, len(missing), missing[:min(5, len(missing))])
		}
		// Platzhalter muessen erhalten bleiben (%d, %s …)
		ph := regexp.MustCompile(`%[dsvq]`)
		for k, v := range cat {
			if _, used := keys[k]; used && len(ph.FindAllString(k, -1)) != len(ph.FindAllString(v, -1)) {
				t.Errorf("%s: Platzhalter in %q passen nicht zu %q", l.Code, k, v)
			}
		}
	}
}

func TestTrAndLangDetection(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	if got := tr("en", "Störungen"); got == "Störungen" || got == "" {
		t.Errorf("en Störungen: %q", got)
	}
	if tr("de", "Störungen") != "Störungen" || tr("xx", "Störungen") != "Störungen" || tr("en", "gibt es nicht ×") != "gibt es nicht ×" {
		t.Error("Rückfall auf Deutsch")
	}
	for in, want := range map[string]string{"tr-TR,tr;q=0.9,en;q=0.8": "tr", "mk": "mk", "fr-FR,ro;q=0.5": "ro", "": "de", "fr": "de"} {
		if got := langFromAcceptLanguage(in); got != want {
			t.Errorf("Accept-Language %q -> %s, erwartet %s", in, got, want)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Language", "en-GB")
	h := &Handler{}
	if h.requestLang(r) != "en" {
		t.Error("Browsersprache")
	}
}

func TestBaseRendersInLanguage(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	c, _ := tmpl.Clone()
	c = bindLang(c, "tr")
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "org_units.gohtml")); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	bd := BaseData{Lang: "tr"}
	bd.Nav = buildNav(&bd, nil)
	if err := c.ExecuteTemplate(&b, "base.gohtml", OrgUnitsData{BaseData: bd}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, `<html lang="tr">`) || !strings.Contains(out, tr("tr", "Störungen")) || strings.Contains(out, ">Störungen<") {
		t.Error("Rahmen nicht auf Türkisch")
	}
	if !strings.Contains(out, `value="mk"`) || !strings.Contains(out, "Македонски") {
		t.Error("Sprachmenü fehlt")
	}
}

func TestNavFoldGroups(t *testing.T) {
	tmpl := loadTestTemplates(t)
	bd := BaseData{CanImport: true, CanExport: true, CanManageUsers: true, Page: "import"}
	bd.Nav = buildNav(&bd, nil)
	out := renderPage(t, tmpl, "org_units", OrgUnitsData{BaseData: bd})
	nav := out[strings.Index(out, `<nav id="pdh-nav">`):strings.Index(out, "</nav>")]
	for _, k := range []string{"work", "material", "people", "admin", "data", "links"} {
		if !strings.Contains(nav, `data-fold="`+k+`"`) || !strings.Contains(nav, `data-fold-group="`+k+`"`) {
			t.Errorf("Gruppe %s fehlt", k)
		}
	}
	if !strings.Contains(nav, `data-nav="import"`) || !strings.Contains(nav, `class="nav-item active" data-nav="import"`) {
		t.Error("aktiver Eintrag Import fehlt")
	}
	if strings.Contains(nav, `data-nav="roles"`) {
		t.Error("Rollen ohne Recht sichtbar")
	}
	if o, c := strings.Count(nav, "<div"), strings.Count(nav, "</div>"); o != c {
		t.Errorf("Navigation: %d <div> vs %d </div>", o, c)
	}
}

func TestDashboardWidgetsInEnglish(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	c, _ := tmpl.Clone()
	c = bindLang(c, "en")
	var b strings.Builder
	d, _ := widgetDef("chart_trend")
	if err := c.ExecuteTemplate(&b, "dw-body", widgetBody{Def: d, Lang: "en", Data: trendData{ShowTickets: true, ShowFaults: true, SumTickets: 3, SumFaults: 1, Days: []trendDay{{Label: "Mon 05.", Tickets: 3, Faults: 1}}}}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"Tickets (3)", "Faults (1)", "Mon 05.: 3 tickets, 1 faults"} {
		if !strings.Contains(out, want) {
			t.Errorf("englisches Widget enthält %q nicht: %s", want, out)
		}
	}
	b.Reset()
	d, _ = widgetDef("quick_links")
	_ = c.ExecuteTemplate(&b, "dw-body", widgetBody{Def: d, Lang: "en"})
	if !strings.Contains(b.String(), "<b>Customize dashboard</b>") {
		t.Errorf("HTML-Satz nicht als HTML: %s", b.String())
	}
	if longDate("de", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) != "Donnerstag, 1. Oktober 2026" || longDate("en", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) != "Thursday, 1 October 2026" {
		t.Error("longDate")
	}
}
