package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Handbuch: Kapitel „Server“ erklärt, wie man cloudflared aktuell hält; „Administration“ nennt das Recht.
func TestHelpCloudflaredUpdate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	c, _ := tmpl.Clone()
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "help.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "help-chapters", HelpPageData{Shots: map[string]string{}}); err != nil {
		t.Fatalf("help-chapters: %v", err)
	}
	out := buf.String()
	chapter := func(id string) string {
		_, rest, ok := strings.Cut(out, `<section class="hb-ch" id="`+id+`"`)
		if !ok {
			t.Fatalf("Kapitel %s fehlt", id)
		}
		rest, _, _ = strings.Cut(rest, "</section>")
		return rest
	}
	server := chapter("server")
	_, box, ok := strings.Cut(server, "So hältst du cloudflared aktuell")
	if !ok {
		t.Fatal("Kapitel Server ohne „So hältst du cloudflared aktuell“")
	}
	box, _, _ = strings.Cut(box, "<ul>") // Kasten samt hb-note dahinter
	for _, want := range []string{"cloudflared-update.timer", "Statusleiste", "festgehalten", "Jetzt prüfen", "Jetzt aktualisieren", "Tunnel neu starten", "Bei „gescheitert“", "Bei „Tunnel gestört“", "Rückfrage"} {
		if !strings.Contains(box, want) {
			t.Errorf("Kasten „So hältst du cloudflared aktuell“ ohne %q", want)
		}
	}
	if strings.Contains(box, "try-restart") {
		t.Error("Handbuch nennt try-restart (die Befehle nennt die Karte)")
	}
	if regexp.MustCompile(`0\.82\.\d+`).MatchString(box) {
		t.Error("Handbuch nennt eine Versionsnummer 0.82.x")
	}
	admin := chapter("admin")
	i := strings.Index(admin, "system.cloudflare")
	if i < 0 || !strings.Contains(admin[i:min(i+700, len(admin))], "cloudflared") {
		t.Error("Administration nennt cloudflared nicht beim Recht system.cloudflare")
	}
	if !strings.Contains(chapter("versions"), `href="#server"`) {
		t.Error("Versionen & Updates verweist nicht auf das Kapitel Server")
	}
}

// Vorschau der Karte „cloudflared auf diesem Server“: PDH_CFD_PREVIEW=<Ordner> schreibt je Zustand eine Seite je Stil
// (fiori, fluent) und Modus (hell, dunkel) mit den echten Stildateien, dazu die Statusleiste des neuen Rahmens mit
// Warnung. Ohne die Umgebungsvariable übersprungen. Die echte Seite prüft der Steuernde am Testverbund.
func TestCloudflaredCardPreview(t *testing.T) {
	dir := os.Getenv("PDH_CFD_PREVIEW")
	if dir == "" {
		t.Skip("PDH_CFD_PREVIEW nicht gesetzt")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"tokens.css", "pdh.css", "frame.css"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := func() *cfdView {
		return &cfdView{CanAct: true, CanAbort: true, Available: true, Art: "paket", ArtText: "Paket von GitHub",
			Installed: "2026.11.2", Running: "2026.11.2", ServiceActive: true, TunnelKnown: true, TunnelReady: true, Connections: 4,
			Latest: "2026.11.2", LatestAt: "28.11.2026", LatestDays: 9, CheckedAt: "07.12.2026 08:15", Previous: "2026.10.6",
			NoRightHint: cfdNoRightHint}
	}
	lastOK := &cfdLastRunView{Outcome: "ok", OK: true, At: "05.12.2026 03:10", Message: "cloudflared 2026.10.6 → 2026.11.2, Tunnel verbunden (4 Verbindungen)"}
	lastFail := &cfdLastRunView{Outcome: "rueckfall", At: "07.12.2026 03:12", Message: "2026.12.0 gescheitert, 2026.11.2 wiederhergestellt",
		Journal: "Dec 07 03:12:01 srv cloudflared[812]: ERR Failed to connect to the edge: dial tcp 198.41.200.13:7844: i/o timeout\nDec 07 03:12:31 srv systemd[1]: cloudflared.service: Main process exited, code=exited, status=1/FAILURE"}
	states := map[string]func(v *cfdView){
		"aktuell":    func(v *cfdView) { v.LastRun = lastOK },
		"ungeprueft": func(v *cfdView) { v.CheckedAt = ""; v.Latest, v.LatestAt = "", "" },
		"neu": func(v *cfdView) {
			v.Newer, v.Latest, v.LatestAt, v.LatestDays = true, "2026.12.0", "03.12.2026", 4
			v.LastRun = lastOK
		},
		"karenz": func(v *cfdView) {
			v.Newer, v.Latest, v.LatestAt, v.LatestDays = true, "2026.12.0", "06.12.2026", 1
			v.KarenzText = "Die Version ist erst seit 1 Tag veröffentlicht."
		},
		"laeuft": func(v *cfdView) {
			v.Job = &cfdJobViewWeb{Kind: "update", StepText: "Datei wird geprüft", From: "2026.11.2", To: "2026.12.0", Since: "08:15", Abortable: true}
			v.Polling = true
		},
		"gescheitert": func(v *cfdView) {
			v.Newer, v.Latest, v.LatestAt = true, "2026.12.0", "03.12.2026"
			v.Failed = &cfdFailedView{Version: "2026.12.0", Reason: "Tunnel hatte nach dem Neustart keine Verbindung", At: "07.12.2026 03:12", Journal: lastFail.Journal}
			v.LastRun = lastFail
		},
		"gestoert": func(v *cfdView) {
			v.Broken, v.TunnelReady, v.Connections = true, false, 0
			v.ConsoleCmd = "sudo systemctl restart cloudflared"
		},
		"gestoert-notfall": func(v *cfdView) {
			v.Broken, v.TunnelReady, v.Connections, v.ServiceActive = true, false, 0, false
			v.ConsoleCmd = "sudo dpkg -i /var/cache/pdh-updater/cloudflared/cloudflared-linux-amd64_2026.11.2.deb && sudo systemctl restart cloudflared"
			v.LastRun = &cfdLastRunView{Outcome: "gestoert", At: "07.12.2026 03:14", Message: "Rückfall gescheitert – Tunnel gestört", Journal: lastFail.Journal}
		},
		"neustart":     func(v *cfdView) { v.Running, v.RunningDiffers, v.Installed = "2026.10.6", true, "2026.11.2" },
		"festgehalten": func(v *cfdView) { v.Newer, v.Latest, v.Held = true, "2026.12.0", true },
		"selbstaktualisierung": func(v *cfdView) {
			v.SelfUpdate, v.Art, v.TimerMsg, v.TimerCmd = true, "datei", cfdTimerMsg, cfdTimerCmd
			v.NoAutoupdateMissing = true
		},
		"fehlt": func(v *cfdView) { *v = cfdView{NoRightHint: cfdNoRightHint, CanAct: true, Art: "fehlt"} },
		"docker": func(v *cfdView) {
			*v = cfdView{NoRightHint: cfdNoRightHint, CanAct: true, Docker: true, Reason: "Im Docker-Betrieb nicht verfügbar."}
		},
		"verbund": func(v *cfdView) { v.Cluster = true },
		"kein-agent": func(v *cfdView) {
			*v = cfdView{NoRightHint: cfdNoRightHint, CanAct: true, Err: cfdNoAgentMsg, errKind: "kein-agent"}
		},
		"ohne-recht": func(v *cfdView) { v.CanAct, v.CanAbort = false, false; v.Newer, v.Latest = true, "2026.12.0" },
	}
	tmpl := loadTestTemplates(t)
	shell := func(style, mode, body, cls string) string {
		return fmt.Sprintf(`<!DOCTYPE html><html lang="de" data-style="%s" data-theme="%s" class="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="stylesheet" href="tokens.css"><link rel="stylesheet" href="pdh.css"><link rel="stylesheet" href="frame.css"></head>
<body style="margin:0;padding:12px;background:var(--bg);color:var(--text)">%s</body></html>`, style, mode, cls, body)
	}
	for name, mod := range states {
		v := base()
		mod(v)
		v.State, v.StateText = cfdCardState(v)
		card := renderFragment(t, tmpl, "cloudflared-card", v)
		for _, style := range []string{"fiori", "fluent"} {
			for _, mode := range []string{"light", "dark"} {
				f := filepath.Join(dir, fmt.Sprintf("%s-%s-%s.html", name, style, mode))
				if err := os.WriteFile(f, []byte(shell(style, mode, card, "")), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// Statusleiste des neuen Rahmens mit der Warnung (pdh-frame.js setzt den Text aus cfd_warn)
	const warn = "Tunnel gestört: cloudflared hat keine Verbindung – Befehl in der Karte unter Server-Einstellungen"
	footer := `<footer class="global-footer warn" id="global-status-footer"><div class="footer-status-left"><span class="footer-status-dot" id="footer-status-dot"></span><span id="footer-status-text">Bereit</span></div>
<div class="footer-progress" role="progressbar" id="footer-progress"><div class="footer-progress-fill" id="footer-progress-fill"></div><span class="footer-progress-label" id="footer-progress-label"></span></div>
<span class="frame-warn" id="frame-warn" title="` + warn + `">` + warn + `</span><div class="footer-status-error" id="footer-status-error">Keine Fehler</div><span class="ft-ver"><span>V0.82.116</span></span></footer>`
	for _, style := range []string{"fiori", "fluent"} {
		for _, mode := range []string{"light", "dark"} {
			f := filepath.Join(dir, fmt.Sprintf("frame-warn-%s-%s.html", style, mode))
			if err := os.WriteFile(f, []byte(shell(style, mode, footer, "frame-ui")), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
