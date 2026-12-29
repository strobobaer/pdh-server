package web

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Baum und Detail Paket 3a, Aufgabe 10: „Speichern“ steht in den Einstellformularen des neuen Rahmens
// nur noch im Menüband. Die Aktionsknöpfe (Testen, Prüfen, Update installieren …) bleiben im Abschnitt,
// der klassische Rahmen behält alle Knöpfe.

var (
	buttonRe  = regexp.MustCompile(`(?s)<button\b[^>]*>(.*?)</button>`)
	tagStrip  = regexp.MustCompile(`(?s)<[^>]*>`)
	spaceRe   = regexp.MustCompile(`\s+`)
	formFull  = regexp.MustCompile(`(?s)<form\b[^>]*>.*?</form>`)
	formShape = regexp.MustCompile(`(?s)^<form\b[^>]*>`)
)

// buttonLabels: Beschriftungen aller Knöpfe (ohne Symbole), mit Anzahl.
func buttonLabels(s string) map[string]int {
	out := map[string]int{}
	for _, m := range buttonRe.FindAllStringSubmatch(s, -1) {
		l := strings.TrimSpace(spaceRe.ReplaceAllString(tagStrip.ReplaceAllString(m[1], ""), " "))
		out[l]++
	}
	return out
}

func formsFull(s string) []string { return formFull.FindAllString(s, -1) }

func formTarget(form string) string {
	tag := formShape.FindString(form)
	if a := formAttrRe.FindStringSubmatch(tag); a != nil {
		return a[1]
	}
	return ""
}

func labelDiff(a, b map[string]int) string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var ks []string
	for k := range keys {
		if k != "Speichern" && a[k] != b[k] {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	var out []string
	for _, k := range ks {
		out = append(out, fmt.Sprintf("%q klassisch %d, neu %d", k, a[k], b[k]))
	}
	return strings.Join(out, "; ")
}

// saveVariant: eine Ansicht eines Reiters mit Daten (leer, Ausfallschutz aktiv/passiv, VPN mit Geräten, Cloudflare).
type saveVariant struct {
	name string
	set  func(d *ServerConfigData, newFrame bool)
}

func saveVariants(tab string) []saveVariant {
	switch tab {
	case "dr":
		out := []saveVariant{{"leer", func(*ServerConfigData, bool) {}}}
		for i := range haFilledViews() {
			i := i
			out = append(out, saveVariant{fmt.Sprintf("Ausfallschutz %d", i), func(d *ServerConfigData, nf bool) {
				v := haFilledViews()[i]
				v.NewFrame = nf
				d.DR.HA = v
				d.DR.Single = maintSingle{Available: i != 0, Window: v.Window, Faulty: []string{"x"}}
			}})
		}
		return out
	case "vpn":
		return []saveVariant{{"leer", func(*ServerConfigData, bool) {}}, {"mit Geräten", func(d *ServerConfigData, nf bool) {
			peer := func(id, kind string) vpnPeer {
				return vpnPeer{ID: id, Kind: kind, Name: "Gerät " + id, Address: "10.8.0.2", Routes: "192.0.2.0/24", Endpoint: "vpn.example.org:51820", Iface: "pdhout1", UserName: "Eva"}
			}
			d.VPN.Mine = []vpnPeer{peer("m1", "user")}
			d.VPN.Users = []vpnPeer{peer("u1", "user"), func() vpnPeer { p := peer("u2", "user"); p.Revoked = true; return p }()}
			d.VPN.Gateways = []vpnPeer{peer("g1", "gateway")}
			d.VPN.Outbound = []vpnPeer{peer("o1", "outbound")}
		}}}
	case "cloudflare":
		return []saveVariant{{"leer", func(*ServerConfigData, bool) {}}, {"mit API", func(d *ServerConfigData, nf bool) {
			d.CF = &CloudflareView{CanAPI: true, APITokenSet: true, CanCerts: true, OriginScheme: "HTTP", OriginAddr: "127.0.0.1:8090"}
		}}}
	}
	return []saveVariant{{"leer", func(*ServerConfigData, bool) {}}}
}

func saveServerData(tab string, newFrame bool, v saveVariant) ServerConfigData {
	var groups []envGroupView
	for _, g := range envGroups {
		groups = append(groups, envGroupView{Key: g.Key, Label: g.Label, Icon: "ti-settings"})
	}
	d := frameTestData(newFrame)
	d.Page, d.Tab, d.Groups, d.Policy = "server-config", tab, groups, &users.PasswordPolicy{}
	d.Unifi.Can, d.Omada.Can, d.SNMP.Can, d.Vault.Can = true, true, true, true
	d.Unifi.NewFrame, d.Omada.NewFrame, d.SNMP.NewFrame = newFrame, newFrame, newFrame        // im Betrieb setzt sie der Handler (newFrameFor)
	d.SNMP.Profiles = []snmpProfileRow{{SNMPProfile: SNMPProfile{ID: "p1", Name: "Drucker"}}} // mit Profil: das Formular „Ändern“ ist da
	d.VPN.Admin, d.VPN.NewFrame, d.DR.NewFrame, d.VPN.Base = true, newFrame, newFrame, "/vpn"
	v.set(&d, newFrame)
	return d
}

// srvPane: der Bereich (data-pane) eines Reiters aus der gerenderten Seite samt seinem öffnenden Tag.
func srvPane(t *testing.T, d ServerConfigData, tab string) (pane, open string) {
	t.Helper()
	out := renderFrameForTest(t, "server_config", d)
	marker := `data-pane="` + tab + `"`
	i := strings.Index(out, marker)
	if i < 0 {
		t.Fatalf("srv:%s: Fläche fehlt", tab)
	}
	start := strings.LastIndex(out[:i], "<div")
	pane = out[start:divEnd(out, start)]
	return pane, pane[:strings.Index(pane, ">")+1]
}

// divEnd: Ende des <div>, das bei start beginnt (zählt öffnende und schließende div).
func divEnd(s string, start int) int {
	depth := 0
	for i := start; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "<div"):
			depth++
			i += 4
		case strings.HasPrefix(s[i:], "</div>"):
			depth--
			i += 6
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(s)
}

func saveTabs() (tabs, cores []string) {
	for _, k := range allSettingsLeafKeys() {
		switch {
		case strings.HasPrefix(k, "srv:"):
			tabs = append(tabs, strings.TrimPrefix(k, "srv:"))
		case strings.HasPrefix(k, "core:"):
			cores = append(cores, strings.TrimPrefix(k, "core:"))
		}
	}
	return tabs, cores
}

func fullCoreData(t *testing.T) CoreSettingsPageData {
	t.Helper()
	for _, c := range classicAdminCases(t)["core_settings"] {
		if c.name == "full" {
			return c.data.(CoreSettingsPageData)
		}
	}
	t.Fatal("Fall „full“ der Core-Einstellungen fehlt")
	return CoreSettingsPageData{}
}

// saveView: eine Ansicht eines Blatts in beiden Rahmen.
type saveView struct {
	where        string
	classic, new string
	watchPane    bool
}

func saveViews(t *testing.T) []saveView {
	t.Helper()
	tabs, cores := saveTabs()
	var out []saveView
	for _, tab := range tabs {
		if tab == "internet" { // nur im neuen Rahmen, dort ohne „Speichern“ (TestInternetOnlyNewFrame)
			continue
		}
		for _, v := range saveVariants(tab) {
			n, open := srvPane(t, saveServerData(tab, true, v), tab)
			c := n
			if tab != "vault" { // den Kennwort-Tresor gibt es nur im neuen Rahmen
				c, _ = srvPane(t, saveServerData(tab, false, v), tab)
			}
			out = append(out, saveView{where: "srv:" + tab + " (" + v.name + ")", classic: c, new: n, watchPane: strings.Contains(open, "data-settings-watch")})
		}
	}
	full := fullCoreData(t)
	for _, k := range cores {
		c, n := full, full
		c.NewFrame, c.Section, c.secOK = false, k, nil
		n.NewFrame, n.Section, n.secOK = true, k, nil
		out = append(out, saveView{where: "core:" + k, classic: renderCoreContent(t, c), new: renderCoreContent(t, n)})
	}
	return out
}

// In keinem Einstellformular des neuen Rahmens steht ein Knopf „Speichern“; alle übrigen Knöpfe
// (Aktionen) sind in beiden Rahmen gleich oft da.
func TestSettingsSaveOnlyInBand(t *testing.T) {
	seen := map[string]bool{}
	marked := 0
	for _, v := range saveViews(t) {
		for _, f := range formsFull(v.new) {
			if strings.Contains(formShape.FindString(f), "data-settings-form=") {
				marked++
			}
			// auch unmarkierte Formulare in überwachten Bereichen (UniFi, Omada, SNMP): kein Knopf „Speichern“
			if n := buttonLabels(f)["Speichern"]; n > 0 {
				t.Errorf("%s: Formular %q hat noch einen Knopf „Speichern“", v.where, formTarget(f))
			}
		}
		cl, nl := buttonLabels(v.classic), buttonLabels(v.new)
		// Karte „Arbeitsflächen-Hintergrund“ gibt es nur im neuen Rahmen (dort steht der Baum)
		if strings.HasPrefix(v.where, "srv:branding ") {
			nl["Hochladen"]--
		}
		if d := labelDiff(cl, nl); d != "" {
			t.Errorf("%s: Aktionsknöpfe weichen ab: %s", v.where, d)
		}
		for l := range nl {
			seen[l] = true
		}
	}
	if marked < 25 {
		t.Errorf("nur %d Einstellformulare gesehen", marked)
	}
	for _, want := range []string{"Updates prüfen", "Update im Verbund installieren", "Betriebssystem prüfen", "Testen", "Verbindung testen",
		"Meine als Standard", "Jetzt ausführen", "Zugänge erstellen", "Tunnel prüfen", "Deaktivieren"} {
		if !seen[want] {
			t.Errorf("Aktionsknopf %q fehlt im neuen Rahmen (gesehen: %d Beschriftungen)", want, len(seen))
		}
	}
}

// Jedes Formular, das im klassischen Rahmen einen Knopf „Speichern“ hat, trägt im neuen Rahmen
// data-settings-form – sonst bliebe es ohne Speichern-Weg. Auch in den überwachten Bereichen (UniFi, Omada,
// SNMP, Cloudflare): sie speichern per htmx über das Band, nicht über eigene Knöpfe.
func TestSettingsMarkedEverywhere(t *testing.T) {
	checked := 0
	for _, v := range saveViews(t) {
		want := map[string]int{}
		for _, f := range formsFull(v.classic) {
			if buttonLabels(f)["Speichern"] > 0 {
				want[formTarget(f)]++
			}
		}
		got := map[string]int{}
		for _, f := range formsFull(v.new) {
			if strings.Contains(formShape.FindString(f), "data-settings-form=") {
				got[formTarget(f)]++
			}
		}
		for target, n := range want {
			checked += n
			if got[target] < n {
				t.Errorf("%s: %d Formular(e) %q mit „Speichern“ im klassischen Rahmen, aber nur %d mit data-settings-form im neuen", v.where, n, target, got[target])
			}
		}
	}
	if checked < 25 {
		t.Errorf("nur %d Formulare mit „Speichern“ geprüft", checked)
	}
}

// Die nachgeladenen Karten des Cloudflare-Reiters (Zertifikate, Tunnel/DNS/Verschlüsselung) kommen als
// htmx-Bruchstück und stehen nicht in der Seite: hier einzeln gerendert, in beiden Rahmen.
// Ausnahme mit Grund: „Verschlüsselung der Domain“ (…/cloudflare/zone) behält ihren Knopf „Speichern“ –
// sie fragt vorher ausdrücklich nach (hx-confirm) und gilt für die ganze Domain; das Band speichert sie nicht.
func TestSettingsCloudflareFragments(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(name string, data any) string {
		t.Helper()
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	cert := func(nf bool) string {
		return render("cert-panel", certPanel{CanManage: true, AgentOK: true, NginxOK: true, Zone: "firma.de", Email: "it@firma.de", NewFrame: nf,
			Lines: []certLine{{Name: "nc.firma.de", State: certStateGueltig, ValidUntil: "09.02.2027", LAN: "direkt", CanRemove: true}}, Suggested: []string{"neu.firma.de"}})
	}
	cf := func() string {
		return render("cf-panel", cfPanel{Zone: "firma.de", Types: cfRecordTypes, SSL: "strict",
			Targets: []cfTarget{{Label: "Nextcloud", Host: "nc.firma.de", Service: "http://localhost:80", TunnelNote: "fehlt", DNSNote: "fehlt"}}})
	}
	c, n := cert(false), cert(true)
	// klassisch: Knopf da, keine Markierung
	if strings.Contains(c, "data-settings-form") || buttonLabels(c)["Speichern"] != 1 {
		t.Errorf("klassisch: Zertifikatskarte mit einem Knopf „Speichern“ und ohne Markierung erwartet (Knöpfe: %v)", buttonLabels(c))
	}
	// neu: markiert, kein Knopf; die Aktionen (Eintragen, Erneuern, Entfernen …) bleiben
	found := false
	for _, f := range formsFull(n) {
		if formTarget(f) == "/admin/server-config/certs/settings" {
			found = true
			if !strings.Contains(formShape.FindString(f), `data-settings-form="`) || buttonLabels(f)["Speichern"] != 0 {
				t.Errorf("neu: Formular der Zertifikatseinstellungen ohne Markierung oder mit Knopf „Speichern“: %s", f)
			}
		}
	}
	if !found {
		t.Error("neu: Formular /admin/server-config/certs/settings fehlt")
	}
	if d := labelDiff(buttonLabels(c), buttonLabels(n)); d != "" {
		t.Errorf("Zertifikatskarte: Aktionsknöpfe weichen ab: %s", d)
	}
	// Tunnel/DNS/Verschlüsselung: die Domain-Verschlüsselung behält ihren Knopf, in beiden Rahmen gleich
	z := cf()
	zoneSeen := false
	for _, f := range formsFull(z) {
		if formTarget(f) == "/admin/server-config/cloudflare/zone" {
			zoneSeen = true
			if buttonLabels(f)["Speichern"] != 1 || strings.Contains(formShape.FindString(f), "data-settings-form") {
				t.Errorf("Verschlüsselung der Domain: Knopf „Speichern“ ohne Markierung erwartet: %s", f)
			}
		}
	}
	if !zoneSeen {
		t.Error("Formular …/cloudflare/zone fehlt")
	}
}

// Ist die Einstellungsdatei nicht beschreibbar, bleibt der Knopf im klassischen Rahmen gesperrt; im neuen
// trägt das Formular den Grund (das Menüband zeigt „Speichern“ dann grau).
func TestSettingsSaveLockedFile(t *testing.T) {
	v := saveVariant{"leer", func(*ServerConfigData, bool) {}}
	c := saveServerData("mail", false, v)
	c.FileWritable = false
	n := saveServerData("mail", true, v)
	n.FileWritable = false
	cp, _ := srvPane(t, c, "mail")
	np, _ := srvPane(t, n, "mail")
	if !strings.Contains(cp, "disabled") || strings.Contains(cp, "data-settings-why") {
		t.Error("klassisch: Knopf „Speichern“ muss gesperrt sein, ohne neues Merkmal")
	}
	if !strings.Contains(np, `data-settings-why="Die Einstellungsdatei ist für den PDH-Dienst nicht beschreibbar."`) {
		t.Error("neu: Grund am Formular fehlt")
	}
	if buttonLabels(np)["Speichern"] != 0 {
		t.Error("neu: kein Knopf „Speichern“")
	}
	// beschreibbar: kein Grund
	ok, _ := srvPane(t, saveServerData("mail", true, v), "mail")
	if strings.Contains(ok, "data-settings-why") {
		t.Error("beschreibbar: kein Grund erwartet")
	}
}

// „Verantwortliche aus der Infrastruktur“: der Haken sendet im neuen Rahmen nicht sofort, klassisch schon.
func TestSettingsCheckboxNoAutoSubmit(t *testing.T) {
	full := fullCoreData(t)
	c, n := full, full
	c.NewFrame, c.Section, c.secOK = false, "verantwortliche", nil
	n.NewFrame, n.Section, n.secOK = true, "verantwortliche", nil
	if got := renderCoreContent(t, c); !strings.Contains(got, `onchange="this.form.submit()"`) {
		t.Error("klassisch: Haken sendet sofort")
	}
	got := renderCoreContent(t, n)
	if strings.Contains(got, "this.form.submit()") || strings.Contains(got, "onchange") {
		t.Errorf("neu: Haken darf nicht sofort senden: %s", got)
	}
	if !strings.Contains(got, `data-settings-form="Verantwortliche aus der Infrastruktur"`) || !strings.Contains(got, `name="on"`) {
		t.Error("neu: Formular und Haken fehlen")
	}
}

// Cloudflare: die nachgeladenen Karten (Tunnel, DNS, Zertifikate) stehen im neuen Rahmen in einem
// überwachten Bereich – ihre Eingaben zählen als Änderung, ein Abruf ersetzt sie nicht still.
func TestSettingsCloudflareWatched(t *testing.T) {
	var v saveVariant
	for _, x := range saveVariants("cloudflare") {
		if x.name == "mit API" {
			v = x
		}
	}
	n, _ := srvPane(t, saveServerData("cloudflare", true, v), "cloudflare")
	c, _ := srvPane(t, saveServerData("cloudflare", false, v), "cloudflare")
	if strings.Contains(c, "data-settings-watch") {
		t.Error("klassisch: kein Überwachungsbereich")
	}
	open := strings.Index(n, `data-settings-watch="Cloudflare"`)
	if open < 0 {
		t.Fatal("neu: Überwachungsbereich fehlt")
	}
	// der Bereich beginnt vor den Karten und endet nach der Zertifikatskarte
	start := strings.LastIndex(n[:open], "<div")
	area := n[start:divEnd(n, start)]
	for _, id := range []string{`id="cf-panel"`, `id="mtls-panel"`, `id="cert-panel"`} {
		if !strings.Contains(area, id) {
			t.Errorf("neu: %s liegt nicht im Überwachungsbereich", id)
		}
	}
	// das Formular der Gruppe selbst bleibt ein Einstellformular außerhalb des Bereichs
	if strings.Contains(area, "data-settings-form=") {
		t.Error("neu: das Gruppenformular liegt im Überwachungsbereich")
	}
	if !strings.Contains(n, `data-settings-form="`) {
		t.Error("neu: Gruppenformular ohne data-settings-form")
	}
}
