package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Baum und Detail Paket 3a – Verwaltung, Aufgabe 7: Im neuen Rahmen sind die Reiter der
// Server-Einstellungen Blätter im Einstellbaum. Die Seite hat dort weder Reiterleiste noch
// Überschrift, Zurück-Knopf und Neustart-Formular; genau ein Reiter ist aktiv.

var activePaneRe = regexp.MustCompile(`class="rec-pane active" data-pane="([^"]+)"`)

// serverConfigContent: das Inhalts-Fragment der Server-Einstellungen mit den Daten d.
func serverConfigContent(t *testing.T, d ServerConfigData) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "server_config.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "content", d); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func serverConfigFrameData(tab string, newFrame bool) ServerConfigData {
	d := ServerConfigData{
		Tab: tab, Groups: adminServerGroups(), EnvFile: "/opt/pdh/.env", FileWritable: true,
		FileExposed:    "Die Einstellungsdatei ist für andere Benutzer lesbar.",
		RestartPending: []string{"Port"}, CanRestart: true, CanLogs: true,
		Msg: "Gespeichert.", Err: "Eine Einstellung ist ungültig.", Origin: "Core-Einstellungen",
		CF:    &CloudflareView{},
		Unifi: unifiTab{Can: true}, Omada: omadaTab{Can: true}, SNMP: snmpTab{Can: true}, Vault: vaultPanel{Can: true}, InternetCan: true,
	}
	d.NewFrame = newFrame
	d.Title, d.Page = "Server-Einstellungen", "server-config"
	return d
}

func TestServerConfigNewFrame(t *testing.T) {
	out := serverConfigContent(t, serverConfigFrameData("mail", true))
	for _, gone := range []string{`class="rec-tabs"`, `<h1`, `action="/admin/server-config/restart"`, `ti-arrow-left`, `href="/admin/server-config/logs"`, `data-tab=`} {
		if strings.Contains(out, gone) {
			t.Errorf("neuer Rahmen: %q gehört nicht in die Seite", gone)
		}
	}
	for _, want := range []string{"/opt/pdh/.env", "Core-Einstellungen", "Gespeichert.", "Eine Einstellung ist ungültig.",
		"wirkt erst nach einem <b>Neustart</b>", "für andere Benutzer lesbar"} {
		if !strings.Contains(out, want) {
			t.Errorf("neuer Rahmen: %q fehlt", want)
		}
	}
	// Der Hinweis auf einen ausstehenden Neustart verspricht keinen Knopf in der Seite.
	if i := strings.Index(out, "wirkt erst nach einem"); i < 0 || strings.Contains(out[i:i+300], "Server neu starten") {
		t.Error("Neustart-Hinweis darf keinen Knopf versprechen")
	}
	if got := activePaneRe.FindAllStringSubmatch(out, -1); len(got) != 1 || got[0][1] != "mail" {
		t.Errorf("aktive Reiter = %v, will genau [mail]", got)
	}
	if n := strings.Count(out, `class="rec-pane`); n < 10 {
		t.Errorf("Reiter-Inhalte fehlen: %d", n)
	}
}

// Genau ein Reiter ist aktiv – bei leerem oder unbekanntem Reiter der Vorgabe-Reiter
// (erste Gruppe, wie klassisch tabs[0] und im Einstellbaum srv:server), nie eine leere Seite.
func TestServerConfigNewFrameOneActivePane(t *testing.T) {
	first := envGroups[0].Key
	cases := []struct {
		name string
		tab  string
		mod  func(*ServerConfigData)
		want string
	}{
		{"leer", "", nil, first},
		{"unbekannt", "unsinn", nil, first},
		{"gruppe", "nextcloud", nil, "nextcloud"},
		{"branding", "branding", nil, "branding"},
		{"passwords", "passwords", nil, "passwords"},
		{"vpn", "vpn", nil, "vpn"},
		{"unifi", "unifi", nil, "unifi"},
		{"omada", "omada", nil, "omada"},
		{"snmp", "snmp", nil, "snmp"},
		{"esppdh", "esppdh", nil, "esppdh"},
		{"dr", "dr", nil, "dr"},
		{"unifi ohne Recht", "unifi", func(d *ServerConfigData) { d.Unifi.Can = false }, first},
		{"omada ohne Recht", "omada", func(d *ServerConfigData) { d.Omada.Can = false }, first},
		{"snmp ohne Recht", "snmp", func(d *ServerConfigData) { d.SNMP.Can = false }, first},
		{"vault ohne Recht", "vault", func(d *ServerConfigData) { d.Vault.Can = false }, first},
	}
	for _, c := range cases {
		d := serverConfigFrameData(c.tab, true)
		if c.mod != nil {
			c.mod(&d)
		}
		out := serverConfigContent(t, d)
		if got := activePaneRe.FindAllStringSubmatch(out, -1); len(got) != 1 || got[0][1] != c.want {
			t.Errorf("%s: aktive Reiter = %v, will genau [%s]", c.name, got, c.want)
		}
	}
	// Jedes Blatt srv:<reiter> des Einstellbaums zeigt genau seinen Reiter.
	for _, g := range settingsGroups {
		for _, l := range g.Leaves {
			if !strings.HasPrefix(l.Key, "srv:") {
				continue
			}
			tab := strings.TrimPrefix(l.Key, "srv:")
			out := serverConfigContent(t, serverConfigFrameData(tab, true))
			if got := activePaneRe.FindAllStringSubmatch(out, -1); len(got) != 1 || got[0][1] != tab {
				t.Errorf("Blatt %s: aktive Reiter = %v", l.Key, got)
			}
		}
	}
}

// Klassisch bleibt alles beim Alten: Reiterleiste, Überschrift, Neustart-Formular, und die
// Reiter werden allein vom Skript aktiv geschaltet (kein „active“ im Markup).
func TestServerConfigClassicKeepsTabs(t *testing.T) {
	out := serverConfigContent(t, serverConfigFrameData("mail", false))
	for _, want := range []string{`class="rec-tabs"`, `<h1`, `action="/admin/server-config/restart"`, `Protokoll ansehen`} {
		if !strings.Contains(out, want) {
			t.Errorf("klassisch: %q fehlt", want)
		}
	}
	if strings.Contains(out, `rec-pane active`) {
		t.Error("klassisch: Reiter-Hülle trägt „active“ – das Skript schaltet sie")
	}
}

// Nach dem Speichern, Testen, Übernehmen und im Ausfallschutz landet man beim selben Reiter.
func TestServerConfigRedirectsKeepTab(t *testing.T) {
	loc := func(f func(w http.ResponseWriter, r *http.Request)) url.Values {
		w := httptest.NewRecorder()
		f(w, httptest.NewRequest("POST", "/x", nil))
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		return u.Query()
	}
	if q := loc(func(w http.ResponseWriter, r *http.Request) { serverConfigRedirect(w, r, "mail", "ok", nil) }); q.Get("tab") != "mail" {
		t.Errorf("serverConfigRedirect: %v", q)
	}
	if q := loc(func(w http.ResponseWriter, r *http.Request) { drRedirect(w, r, "ok", nil) }); q.Get("tab") != "dr" {
		t.Errorf("drRedirect: %v", q)
	}
}
