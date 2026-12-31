package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/sshnode"
	"pdh/internal/integrations/cloudflare"
)

// Vorschau der Karte „SSH-Zugang über Cloudflare“: PDH_SSH_PREVIEW=<Ordner> schreibt je Zustand eine Seite je Stil
// (fiori, fluent) und Modus (hell, dunkel) mit den echten Stildateien und dem Skript. Ohne die Variable übersprungen.
func TestSSHCardPreview(t *testing.T) {
	dir := os.Getenv("PDH_SSH_PREVIEW")
	if dir == "" {
		t.Skip("PDH_SSH_PREVIEW nicht gesetzt")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"tokens.css", "pdh.css", "frame.css", "pdh-ssh.js"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	card := func(mod func(h *Handler, f *sshFakeCF)) string {
		h, f, _, _ := sshTestHandler(t)
		mod(h, f)
		return sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
	}
	open := func(h *Handler, f *sshFakeCF) {
		_ = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
	}
	yes := true
	states := map[string]string{
		"bereit":   card(func(*Handler, *sshFakeCF) {}),
		"gesperrt": card(func(_ *Handler, f *sshFakeCF) { f.authApps = true }),
		"offen":    card(open),
		"offen-ohne-frist": card(func(h *Handler, f *sshFakeCF) {
			_ = sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(url.Values{"duration": {"unbegrenzt"}, "confirm_unlimited": {"on"}}))
		}),
		"fehler": func() string {
			h, f, _, _ := sshTestHandler(t)
			f.fail["POST dns"] = true
			return sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(nil))
		}(),
		"kennwort": card(func(h *Handler, _ *sshFakeCF) {
			h.sshProbeHook = func(context.Context) (*sshdState, error) {
				return &sshdState{Available: true, Installed: true, Active: true, Unit: "ssh", PasswordAuth: &yes, RootLogin: "yes"}, nil
			}
		}),
		"pruefung": func() string {
			h, f, _, _ := sshTestHandler(t)
			f.apps = []cloudflare.AccessApp{{ID: "o", Name: "Mein SSH", Domain: "ssh.firma.de", Type: "self_hosted"}}
			f.policies = map[string][]cloudflare.AccessPolicy{"o": {{Name: "alle", Decision: "allow", Include: []cloudflare.AccessRule{{"everyone": json.RawMessage(`{}`)}}}}}
			return sshPost(h, h.SSHCheckWeb, "/admin/server-config/ssh/check", url.Values{"host": {"ssh.firma.de"}, "emails": {"a@firma.de"}, "own_app": {"Mein SSH"}})
		}(),
		"verbund":        card(func(h *Handler, _ *sshFakeCF) { sshHAMode(h, "duo", nil) }),
		"verbund-bereit": func() string { h, _, _, _, _ := sshDuo(t); return sshCard(h) }(),
		"verbund-gesperrt": func() string {
			h, _, _, _, _ := sshDuo(t)
			sshPeerMod(h, func(_ *haStatus, p *haNode) { p.Version, p.KeyFP = "0.9.0", "k2" })
			return sshCard(h)
		}(),
		"verbund-offen": func() string {
			h, _, _, _, _ := sshDuo(t)
			sshOn(t, h, nil)
			return sshCard(h)
		}(),
		"verbund-server": func() string {
			h, _, _, o := sshPair(t, peerB(t, sshnode.Key{FP: testFP, Type: "ssh-ed25519", Managed: true}))
			_ = h.sshSetAll(context.Background(), sshKPFP, testFP, sshKPPub, testPub, sshKeyClosedAt, "2026-12-16T09:00:00Z", sshKeyHost, "ssh.firma.de")
			o.list = []sshnode.OrderView{{FP: "SHA256:" + strings.Repeat("Z", 43), Want: sshnode.Absent, SelfDone: true, PeerErr: "Der andere Server ist nicht erreichbar"}}
			return sshCard(h)
		}(),
		"verbund-schliesst": func() string {
			h, f, _, _, at := sshDuo(t)
			sshOn(t, h, nil)
			*at = haAt{node: "b", term: 6, role: "aktiv"}
			f.fail["DELETE dns"] = true
			h.sshWatchOnce(context.Background())
			return sshCard(h)
		}(),
		"verbund-unklar": func() string {
			h, f, _, _, at := sshDuo(t)
			f.records = []cloudflare.Record{{ID: "r1", Type: "CNAME", Name: "ssh.firma.de", Content: "tun1.cfargotunnel.com"}}
			f.apps = []cloudflare.AccessApp{{ID: "x1", Name: sshAppName("ssh.firma.de"), Domain: "ssh.firma.de", Type: "self_hosted"}}
			*at = haAt{node: "b", term: 6, role: "aktiv"}
			h.sshWatchOnce(context.Background())
			at.term = 7 // danach noch nicht wieder nachgesehen
			return sshCard(h)
		}(),
		"spiegel": card(func(h *Handler, _ *sshFakeCF) { h.SetMirror(MirrorInfo{On: true}) }),
	}
	for name, body := range states {
		for _, style := range []string{"fiori", "fluent"} {
			for _, mode := range []string{"light", "dark"} {
				for _, cls := range []string{"", "frame-ui"} {
					frame := "klassisch"
					if cls != "" {
						frame = "neu"
					}
					page := fmt.Sprintf(`<!DOCTYPE html><html lang="de" data-style="%s" data-theme="%s" class="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="stylesheet" href="tokens.css"><link rel="stylesheet" href="pdh.css">%s</head>
<body style="margin:0;padding:12px;background:var(--bg);color:var(--text)">%s<div id="ssh-live" role="status"></div><script src="pdh-ssh.js"></script></body></html>`,
						style, mode, cls, map[bool]string{true: `<link rel="stylesheet" href="frame.css">`}[cls != ""], body)
					f := filepath.Join(dir, fmt.Sprintf("%s-%s-%s-%s.html", name, frame, style, mode))
					if err := os.WriteFile(f, []byte(page), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
}
