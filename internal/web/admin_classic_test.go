package web

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Wächter „klassisch unverändert“ (Baum und Detail, Paket 3a Verwaltung): Der Inhalt
// der Core- und Server-Einstellungen im klassischen Rahmen (NewFrame=false,
// Settings=nil) bleibt Byte für Byte gleich, auch wenn die Vorlagen für den neuen
// Rahmen eigene Zweige bekommen. Festgehalten in
// testdata/classic_admin_<vorlage>_<fall>.golden, neu schreiben nur bewusst mit
// PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

// adminServerGroups: die Gruppen der Server-Einstellungen aus envGroups, mit etwas
// Abwechslung (Quelle, Test, Übernahme aus .env.docker), damit alle Zweige der
// Vorlage im Markup stehen.
func adminServerGroups() []envGroupView {
	var out []envGroupView
	for i, g := range envGroups {
		gv := envGroupView{Key: g.Key, Label: g.Label, Icon: g.Icon, Intro: g.Intro}
		for j, f := range g.Fields {
			v := envFieldView{envField: f}
			switch (i + j) % 4 {
			case 0:
				v.Source = "db"
			case 1:
				v.Source = "file"
			case 2:
				v.Source = "default"
			default:
				v.Source, v.ReadOnly = "env", true
			}
			if !f.Secret {
				v.Value = f.Default
				if f.Type == "bool" {
					v.Value = "true"
				}
				if len(f.Options) > 0 {
					v.Value = f.Options[0]
				}
			} else {
				v.IsSet = j%2 == 0
			}
			if v.Source == "db" && j == 0 {
				v.StillInEnv = true
			}
			if v.Source == "env" {
				gv.External++
			}
			gv.Fields = append(gv.Fields, v)
		}
		switch g.Key {
		case "mail":
			gv.TestWhat = "mail"
		case "microsoft", "nextcloud":
			gv.TestWhat = g.Key
			gv.TestRecorded = true
			gv.Test = &envTestResult{OK: g.Key == "nextcloud", At: "01.12.2026 08:00", Msg: "Verbindung geprüft"}
			gv.TakeOver = []string{g.Fields[0].Key}
			gv.Removable = []string{g.Fields[1].Key}
			gv.CanRemove = g.Key == "nextcloud"
			gv.EnvStays = []string{g.Fields[2].Key}
		case "translate":
			gv.TestWhat = "deepl"
		}
		out = append(out, gv)
	}
	return out
}

func classicAdminCases(t *testing.T) map[string][]classicCase {
	t.Helper()
	cases := map[string][]classicCase{}

	// core_settings: alle Schalter an, Hinweise, Update- und Betriebssystem-Karte
	full := CoreSettingsPageData{
		CompletionDepartments: "Instandhaltung, Elektro",
		DepartmentOptions:     []string{"Instandhaltung", "Elektro", "Mechanik"},
		CanCode:               true, CanPKI: true, CanSetupEdit: true, CanDowntimeEdit: true, CanTimeAdmin: true, TimeRegularDay: "8:00",
		CanTerminalSettings: true, CanKioskTerminals: true, CanManageUsers: true, CanManageRoles: true,
		AdminTools: []adminTool{
			{Key: "n8n", Label: "n8n (Automatisierung)", Icon: "ti-route", Prefix: "/n8n"},
			{Key: "pgadmin", Label: "pgAdmin (Datenbank)", Icon: "ti-database-cog", Prefix: "/pgadmin"},
		},
		Origin: "Störung S-1042", InfraRespDefault: true,
		AutoCheckEnabled: true, CheckInterval: 6, UpdateBranch: "main",
		CurrentVersion: "0.82.116", LatestVersion: "0.82.117", CurrentCommit: "aaaaaaa1", LatestCommit: "bbbbbbb2",
		ComparisonURL: "https://github.com/strobobaer/pdh-server/compare/aaaaaaa1...bbbbbbb2", ComparisonStatus: "ahead", ComparedCommitCount: 2,
		ComparisonCommits: []UpdateCommitView{{SHA: "bbbbbbb2", URL: "https://github.com/strobobaer/pdh-server/commit/bbbbbbb2", Message: "Neue Funktion", Date: "01.12.2026"}},
		NewReleases: []ChangelogRelease{{Version: "0.82.117", Date: "2026-12-05",
			Sections: []ChangelogSection{{Title: "Neu", Items: []template.HTML{"Ein neuer Punkt", "Noch ein Punkt"}}}}},
		LastChecked: "05.12.2026 07:00", LastCheckError: "GitHub nicht erreichbar",
		UpdateAvailable: true, AgentConfigured: true, AgentReachable: true, AgentStatus: "Agent bereit",
		UpdateCluster: true, UpdatePassive: true, UpdateKindText: "Verbund-Update",
		UpdateAsk: "Nicht alles grün – trotzdem aktualisieren?", UpdateAskHints: []string{"Zeuge nicht erreichbar", "Spiegelung verzögert"}, UpdateAskToken: "tok123",
		AgentOutput: "letzte Ausgabe des Agenten",
		NC: &ncUpdateView{Dir: "/var/www/nextcloud", AgentReady: true, UpdateCount: 2,
			Check: &ncCheckResult{Version: "29.0.4", ServerUpdate: "Nextcloud 29.0.5", AppUpdates: []string{"files_pdfviewer → 3.0.1", "deck → 1.12.2"}, CheckedAt: "05.12.2026 06:00"},
			Job:   &ncJobView{Success: true, Done: true, Finished: "04.12.2026 22:00", Output: "ok"}},
		OS: &osView{Available: true, CanAct: true, WithPDHUpdate: true, RebootRequired: true, System: "Debian 13", Kernel: "6.12.0", CheckedAt: "05.12.2026 05:00",
			PackageCount: 3, SecurityCount: 1, HeldCount: 1,
			Packages:   []osPackageView{{Name: "zstd", Old: "1.5.5", New: "1.5.6", Security: true}, {Name: "curl", Old: "8.5", New: "8.6"}},
			RebootPkgs: []string{"linux-image-amd64"},
			LastRun:    &osLastRunView{At: "01.12.2026 03:00", Message: "3 Pakete eingespielt", Packages: 3, OK: true},
			Ask:        "Nicht alles grün", AskToken: "ostok", AskHints: []string{"Platte fast voll"}},
		Notice:              "Gespeichert.",
		DefaultDueDaysFault: 3, DefaultDueDaysTicket: 7, DefaultDueDaysTask: 14, DefaultDueDaysMaintenance: 30,
		SetupMaxMinutes: 60, SetupGraceMinutes: 10, SetupArchiveDays: 10, DowntimeArchiveDays: 10,
		EasyMode: true, TerminalIdle: 120,
		Defaults: DefaultsView{Allowed: true, DesignName: "PDH-Blau", DesignStyle: "Fiori", DesignInfo: "01.12.2026 von Eva",
			NavSet: true, NavInfo: "02.12.2026", DashboardSet: true, DashboardInfo: "03.12.2026"},
		IdleTimeoutMinutes: 30, OverrideTimeout: 5, BoardPickTerminalOnly: true,
		Push: pushSettingsView{pushSettings: pushSettings{Enabled: true, GroupsFault: []string{"g1"}, GroupsTicket: []string{"g1"}, RepeatSeconds: 60, MaxMinutes: 30},
			Groups:  []pushGroupOption{{ID: "g1", Name: "Instandhaltung", Members: 4, ForFault: true, ForTicket: true}, {ID: "g2", Name: "IT", Members: 2}},
			Devices: 3, HTTPS: true},
	}
	full.Title, full.Page = "Core-Einstellungen", "core-settings"
	minimal := CoreSettingsPageData{CanManageRoles: true}
	minimal.Title, minimal.Page = "Core-Einstellungen", "core-settings"
	cases["core_settings"] = []classicCase{{"full", full}, {"minimal", minimal}}

	// server_config: Reiter „Server“ (alle Gruppen, alle Reiter im Markup), Reiter „VPN“ ohne Zusatzrechte,
	// dazu die beiden Reiter, die erst bei Aufruf geladen werden (ESPPDH, Ausfallschutz).
	srv := ServerConfigData{
		Tab: "server", Groups: adminServerGroups(), EnvFile: "/opt/pdh/.env", FileWritable: true,
		FileExposed: "Die Einstellungsdatei ist für andere Benutzer lesbar.", FileExposedFix: "chmod 600 /opt/pdh/.env",
		RestartPending: []string{"Port", "Betriebsart"}, PendingImport: []string{"PDH_SMTP_HOST", "PDH_SMTP_PORT"},
		Undecryptable: []string{"PDH_SMTP_PASSWORD"}, ImportedAt: "01.12.2026 08:00", ImportedCount: 12,
		CanRestart: true, CanLogs: true, Msg: "Gespeichert.", Err: "Eine Einstellung ist ungültig.",
		CF:    &CloudflareView{TokenSet: true, Host: "pdh.example.org", Origin: "http://127.0.0.1:8090", OriginScheme: "HTTP", OriginAddr: "127.0.0.1:8090", APITokenSet: true, CanAPI: true, CanCerts: true},
		VPN:   vpnView{Admin: true, Base: "/admin/server-config/vpn", Service: vpnService{State: "ok", Label: "läuft", Alive: true}},
		Unifi: unifiTab{Can: true}, Omada: omadaTab{Can: true}, SNMP: snmpTab{Can: true},
		Origin: "Core-Einstellungen", AgentReady: true,
		NCTheme:       ncTheme{Name: "PDH", Slogan: "Instandhaltung & Betrieb", URL: "https://pdh.example.org", Color: "#3457d5"},
		NCAdmin:       ncAdminView{Managed: true, User: "pdh-admin", Checked: "05.12.2026 04:00", AgentReady: true, Configured: true, DefaultUser: "pdh-admin"},
		NCMail:        ncMailView{On: true, Addr: "127.0.0.1:2525", AttachedAt: "01.12.2026", LastOK: "04.12.2026 12:00", AgentReady: true, Via: "SMTP-Server"},
		NCSync:        ncSyncView{On: true, Ready: true, CanManage: true},
		TakeOverTotal: 3, Policy: &users.PasswordPolicy{MinLength: 12, MaxAgeDays: 90, History: 5, RequireUpper: true, RequireDigit: true, ChangeOnFirstLogin: true},
		PasswordPending: 2,
		ESPPDH:          esppdhPanel{Enabled: true, AgentReady: true, Pinned: "2026.10.2", Auto: true, Msg: "Umgebung bereit"},
		DR:              drView{Status: drStatus{OK: true, Supported: true}, DBLocal: true, VMMaxDays: 7, Alerts: []string{"Sicherung fällig"}},
	}
	srv.Title, srv.Page = "Server-Einstellungen", "server-config"
	vpn := ServerConfigData{Tab: "vpn", Groups: adminServerGroups(), EnvFile: "/opt/pdh/.env", FileWritable: false,
		CF: &CloudflareView{}, VPN: vpnView{Base: "/admin/server-config/vpn"}}
	vpn.Title, vpn.Page = "Server-Einstellungen", "server-config"
	esp := srv
	esp.Tab = "esppdh"
	dr := srv
	dr.Tab = "dr"
	cases["server_config"] = []classicCase{{"server", srv}, {"vpn_plain", vpn}, {"esppdh", esp}, {"dr", dr}}
	return cases
}

func TestClassicAdminContentUnchanged(t *testing.T) {
	base := loadTestTemplates(t)
	cases := classicAdminCases(t)
	pages := make([]string, 0, len(cases))
	for p := range cases {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, page := range pages {
		c, err := base.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		for _, cc := range cases[page] {
			var buf bytes.Buffer
			if err := c.ExecuteTemplate(&buf, "content", cc.data); err != nil {
				t.Fatalf("%s/%s: %v", page, cc.name, err)
			}
			got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(fmt.Sprintf("===== %s =====\n%s\n", cc.name, buf.String()), "\r\n", "\n"), "/vendor/V/")
			golden := filepath.Join("testdata", "classic_admin_"+page+"_"+cc.name+".golden")
			if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
			}
			if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
				t.Errorf("Inhalt von %s/%s im klassischen Rahmen hat sich verändert (%s): %s", page, cc.name, golden, firstDiff(w, got))
			}
		}
	}
}
