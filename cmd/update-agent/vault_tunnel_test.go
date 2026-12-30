package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	vaultTunName = "tresor.example.org"
	vaultTunSite = "/etc/nginx/conf.d/tresor-tresor.example.org.conf"
)

func vaultTunnelLive(t *testing.T) *vaultFixture {
	t.Helper()
	old := certSettle
	certSettle = time.Millisecond
	t.Cleanup(func() { certSettle = old })
	f := newVaultFixture(t, true)
	f.cert(t, vaultTunName)
	f.state(t, func(s *vaultState) { s.Name, s.MailRev, s.TestRev, s.BackupAt, s.LatestAt = vaultTunName, "h", "h", time.Now(), time.Now() })
	if _, _ = f.call(t, "POST", "/v1/vault/enable", ""); f.jobErr() != "" || !f.exists(vaultTunSite) {
		t.Fatal(f.jobErr())
	}
	return f
}

func (f *vaultFixture) site(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.real(vaultTunSite))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVaultTunnelConf(t *testing.T) {
	without, with := vaultSiteConf(vaultTunName, 8222, 0, false), vaultSiteConf(vaultTunName, 8222, 8300, false)
	if strings.Contains(without, "real_ip") || strings.Contains(without, "127.0.0.1:83") || !strings.HasPrefix(with, without) {
		t.Fatal("ohne Eingang darf nichts dazukommen, mit Eingang nur der Block am Ende")
	}
	block := strings.TrimPrefix(with, without)
	for _, want := range []string{"listen 127.0.0.1:8300;", "set_real_ip_from 127.0.0.1;", "real_ip_header CF-Connecting-IP;", `if ($remote_addr = "127.0.0.1") { return 404; }`,
		`if ($host != "tresor.example.org") { return 404; }`, "location ~* ^/+admin { return 404; }", "location ~* ^/+api/+public { return 404; }",
		"proxy_set_header X-Real-IP $remote_addr;", "location /notifications/ {", "merge_slashes on;"} {
		if !strings.Contains(block, want) {
			t.Errorf("fehlt am Eingang: %s", want)
		}
	}
	if strings.Contains(block, "[::]") || strings.Count(block, "listen ") != 1 {
		t.Error("der Eingang lauscht nicht nur auf 127.0.0.1")
	}
	// Den Absender aus der Kopfzeile übernimmt nur dieser Eingang
	if strings.Count(with, "real_ip_header") != 1 || !strings.Contains(without, "if ($http_cf_connecting_ip) { return 404; }") {
		t.Error("443 nimmt Anfragen über Cloudflare an")
	}
	if !strings.Contains(vaultSiteConf(vaultTunName, 8222, 8300, true), "listen [::]:443 ssl;") {
		t.Error("IPv6 auf 443 fehlt")
	}
}

func TestVaultTunnelOpenAndClose(t *testing.T) {
	f := vaultTunnelLive(t)
	f.role, f.hs.Self.Term = vaultHere, 7
	f.db.Soll = "an"
	if code, m := f.call(t, "POST", "/v1/vault/tunnel/open", ""); code != 202 || f.jobErr() != "" {
		t.Fatal(code, m, f.jobErr())
	}
	tp := f.agent.vaultTunnelPort()
	st := f.agent.vaultLoad()
	if tp < vaultTunnelFrom || tp > vaultTunnelTo || st.Tunnel != tp || st.TunnelTerm != 7 || !st.Live {
		t.Fatal(tp, st)
	}
	if _, m := f.call(t, "GET", "/v1/vault/status", ""); m["tunnel"].(float64) != float64(tp) || m["tunnel_term"].(float64) != 7 {
		t.Error("Status:", m["tunnel"], m["tunnel_term"])
	}
	// Nichts davon steht in der Datenbank: Sie wandert zum anderen Server
	if b, _ := json.Marshal(f.db.Stand); strings.Contains(strings.ToLower(string(b)), "tunnel") {
		t.Error("Eingang in der Datenbank vermerkt")
	}
	// Der Lauf lässt ihn in derselben Amtszeit stehen …
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if f.agent.vaultTunnelPort() == 0 {
		t.Fatal("Lauf schließt ohne Grund")
	}
	// … und schließt ihn nach einem Rollentausch hin und zurück; das Heimnetz bleibt
	f.hs.Self.Term = 9
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if st := f.agent.vaultLoad(); f.agent.vaultTunnelPort() != 0 || st.Tunnel != 0 || !st.Live || !f.exists(vaultTunSite) {
		t.Fatal("nach dem Rollentausch: ", st)
	}
	if code, m := f.call(t, "POST", "/v1/vault/tunnel/close", ""); code != 200 || m["closed"] != true {
		t.Error("schon zu: ", code, m)
	}
}

func TestVaultTunnelCloseAlways(t *testing.T) {
	for _, role := range []vaultRole{vaultThere, vaultBetween} {
		f := vaultTunnelLive(t)
		_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
		f.role = role
		if code, _ := f.call(t, "POST", "/v1/vault/tunnel/open", ""); code != 409 {
			t.Error("Öffnen am falschen Server: ", code)
		}
		if code, _ := f.call(t, "POST", "/v1/vault/tunnel/close", ""); code != 202 || f.jobErr() != "" || f.agent.vaultTunnelPort() != 0 {
			t.Error("Schließen: ", code, f.jobErr())
		}
	}
}

func TestVaultTunnelFailsClosed(t *testing.T) {
	f := vaultTunnelLive(t)
	// Die Prüfung gelingt nicht: Eingang zu, Heimnetz bleibt
	f.gate = vaultGate{Err: "keine Antwort"}
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	if st := f.agent.vaultLoad(); f.jobErr() == "" || f.agent.vaultTunnelPort() != 0 || st.Tunnel != 0 || !st.Live {
		t.Fatal(f.jobErr(), st)
	}
	// Eine gesperrte Adresse ist offen: alles zu
	f.gate = vaultGate{Open: true, Err: "offen"}
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	if st := f.agent.vaultLoad(); !st.GateOpen || st.Live || f.exists(vaultTunSite) || st.Tunnel != 0 {
		t.Fatal(st)
	}
	f.gate = vaultGate{}
	if code, _ := f.call(t, "POST", "/v1/vault/tunnel/open", ""); code != 409 {
		t.Error("Eingang ohne eingeschalteten Tresor: ", code)
	}
	// nginx lehnt die Seite ab (z. B. ohne realip): die alte bleibt
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	before := f.site(t)
	f.nginxTest = func() (string, error) { return "unknown directive", errors.New("1") }
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	if f.jobErr() == "" || f.site(t) != before || f.agent.vaultLoad().Tunnel != 0 {
		t.Fatal(f.jobErr(), f.agent.vaultLoad())
	}
}

func TestVaultTunnelClosesWithTresor(t *testing.T) {
	f := vaultTunnelLive(t)
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	if f.agent.vaultTunnelPort() == 0 {
		t.Fatal(f.jobErr())
	}
	_, _ = f.call(t, "POST", "/v1/vault/disable", "")
	if f.exists(vaultTunSite) || f.agent.vaultLoad().Tunnel != 0 {
		t.Fatal("Abschalten lässt den Eingang stehen")
	}
	// Wieder eingeschaltet ist er zu
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	if !f.exists(vaultTunSite) || f.agent.vaultTunnelPort() != 0 {
		t.Fatal("Einschalten öffnet den Eingang", f.jobErr())
	}
}

// Ein Öffnen, das der Neustart des Agenten unterbrach, endet geschlossen.
func TestVaultTunnelResume(t *testing.T) {
	f := vaultTunnelLive(t)
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	err := f.agent.vaultFinish(context.Background(), vaultJobRec{Kind: "tunnel"}, false, io.Discard)
	if !errors.Is(err, errVaultRestart) || f.agent.vaultTunnelPort() != 0 {
		t.Fatal(err)
	}
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	if err := f.agent.vaultFinish(context.Background(), vaultJobRec{Kind: "tunnel-zu"}, false, io.Discard); err != nil || f.agent.vaultTunnelPort() != 0 {
		t.Fatal(err)
	}
}

func TestVaultTunnelStandby(t *testing.T) {
	f := vaultTunnelLive(t)
	_, _ = f.call(t, "POST", "/v1/vault/tunnel/open", "")
	d := f.db
	d.Live, d.Soll, d.Name, d.Port = true, "an", vaultTunName, 8222
	if err := f.agent.vaultSiteThere(context.Background(), d); err != nil || f.agent.vaultTunnelPort() != 0 || !f.exists(vaultTunSite) {
		t.Fatal("am passiven Server bleibt der Eingang", err)
	}
}

func TestVaultProbeTunnel(t *testing.T) {
	run := func(lock func(string) bool, needHead, needHost bool, alive int) vaultGate {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case needHead && r.Header.Get("CF-Connecting-IP") == "", needHost && r.Host != vaultTunName:
				w.WriteHeader(404)
			case r.URL.Path == "/alive":
				w.WriteHeader(alive)
			case lock(strings.ToLower(r.URL.Path)):
				w.WriteHeader(404)
			default:
				w.WriteHeader(301)
			}
		}))
		defer s.Close()
		return vaultProbeTunnel(context.Background(), s.Listener.Addr().String(), vaultTunName)
	}
	all := func(string) bool { return true }
	if g := run(all, true, true, 200); g.Err != "" {
		t.Errorf("gesperrt: %+v", g)
	}
	if g := run(func(p string) bool { return p != "/admin" }, true, true, 200); !g.Open {
		t.Errorf("Umleitung auf /admin gilt als gesperrt: %+v", g)
	}
	if g := run(all, false, true, 200); !g.Open || !strings.Contains(g.Err, "ohne Absender") {
		t.Errorf("ohne Absender: %+v", g)
	}
	if g := run(all, true, false, 200); !g.Open || !strings.Contains(g.Err, "anderen Namen") {
		t.Errorf("anderer Name: %+v", g)
	}
	if g := run(all, true, true, 502); g.Open || g.Err == "" {
		t.Errorf("Dienst aus: %+v", g)
	}
}

func TestVaultFailLines(t *testing.T) {
	log := "[2026-12-30][vaultwarden::api::identity][ERROR] Username or password is incorrect. Try again. IP: 192.0.2.1. Username: a@example.org.\n" +
		"[INFO] ok\n[ERROR] Invalid TOTP code! Server time: x\n[ERROR] Too many login requests\n"
	if n := vaultFailLines(log); n != 3 {
		t.Error(n)
	}
}
