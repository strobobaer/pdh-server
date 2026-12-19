package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/hostnet"
)

// „Adresse bearbeiten“ im Agenten (Aktionen set und dhcp): Prüfung der Werte, Rückfallfrist,
// Verbund-Regeln. Alle Befehle sind Attrappen – nichts am echten Netz.

func netSetBody(ip, gw string, dns ...string) string {
	d := `["` + strings.Join(dns, `","`) + `"]`
	return `{"action":"set","ip":"` + ip + `","gw":"` + gw + `","dns":` + d + `,"by":"Anna Admin"}`
}

func TestNetApplySetValidation(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"ohne Adresse":      {`{"action":"set","gw":"192.0.2.1","dns":["192.0.2.1"]}`, "Adresse und Gateway fehlen"},
		"ohne Präfix":       {netSetBody("192.0.2.50", "192.0.2.1", "192.0.2.1"), "Adresse bitte mit Präfix"},
		"Präfix 31":         {netSetBody("192.0.2.50/31", "192.0.2.1", "192.0.2.1"), "zwischen 8 und 30"},
		"Netzadresse":       {netSetBody("192.0.2.0/24", "192.0.2.1", "192.0.2.1"), "Netz- oder Broadcastadresse"},
		"Gateway fremd":     {netSetBody("192.0.2.50/24", "198.51.100.1", "192.0.2.1"), "liegt nicht im Netz"},
		"Gateway = Adresse": {netSetBody("192.0.2.50/24", "192.0.2.50", "192.0.2.1"), "darf nicht"},
		"DNS ungültig":      {netSetBody("192.0.2.50/24", "192.0.2.1", "x.y"), "Ungültiger DNS-Server"},
		"ohne DNS":          {netSetBody("192.0.2.50/24", "192.0.2.1"), "ein bis drei DNS-Server"},
		"vier DNS":          {netSetBody("192.0.2.50/24", "192.0.2.1", "1.1.1.1", "8.8.8.8", "9.9.9.9", "192.0.2.1"), "ein bis drei DNS-Server"},
		"Suchdomäne":        {`{"action":"set","ip":"192.0.2.50/24","gw":"192.0.2.1","dns":["192.0.2.1"],"search":["-x-"]}`, "Ungültige Suchdomäne"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := &netRec{}
			a := netTestAgent(t, rec, nil)
			ans := netCall(t, a, http.MethodPost, "/v1/net/apply", c.body)
			if ans.OK || !strings.Contains(ans.Error, c.want) {
				t.Errorf("%+v, erwartet %q", ans, c.want)
			}
			if len(rec.all()) != 0 {
				t.Error("Skript gestartet")
			}
		})
	}
}

// Gültige Änderung: Werte nur über die Umgebung; im selben Netz 120 s, in einem anderen 300 s.
func TestNetApplySetRunsScriptWithRollback(t *testing.T) {
	for name, c := range map[string]struct{ ip, gw, rollback string }{
		"selbes Netz":    {"192.0.2.50/24", "192.0.2.1", "120"},
		"anderes Netz":   {"198.51.100.20/24", "198.51.100.1", "300"},
		"anderer Präfix": {"192.0.2.50/25", "192.0.2.1", "300"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := &netRec{}
			a := netTestAgent(t, rec, nil)
			body := `{"action":"set","ip":"` + c.ip + `","gw":"` + c.gw + `","dns":["192.0.2.1"," 9.9.9.9"],"search":["Firma.Example"],"by":"Anna\nAdmin=x"}`
			if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", body); !ans.OK {
				t.Fatalf("%+v", ans)
			}
			netWaitIdle(t, a)
			calls := rec.all()
			if len(calls) != 1 {
				t.Fatalf("%d Läufe", len(calls))
			}
			env := calls[0].env
			if env["PDH_NET_ACTION"] != "set" || env["PDH_NET_IP"] != c.ip || env["PDH_NET_GW"] != c.gw || env["PDH_NET_DNS"] != "192.0.2.1,9.9.9.9" ||
				env["PDH_NET_SEARCH"] != "firma.example" || env["PDH_NET_ROLLBACK"] != c.rollback || env["PDH_NET_BY"] != "AnnaAdminx" || env["PDH_NET_IF"] != "eth0" {
				t.Errorf("Umgebung: %v", env)
			}
			for _, v := range []string{"192.0.2.50", "198.51.100", "firma", "Anna"} {
				if strings.Contains(calls[0].script, v) {
					t.Errorf("Skripttext enthält %q", v)
				}
			}
		})
	}
}

// Die DNS-Server der neuen Einstellung müssen antworten – sonst bleibt alles, wie es ist.
func TestNetApplySetProbesDNS(t *testing.T) {
	rec := &netRec{}
	a := netTestAgent(t, rec, nil)
	a.netProbe = func(_ context.Context, s string) error {
		if s == "9.9.9.9" {
			return os.ErrDeadlineExceeded
		}
		return nil
	}
	ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.50/24", "192.0.2.1", "192.0.2.1", "9.9.9.9"))
	if ans.OK || !strings.Contains(ans.Error, "es wurde nichts geändert") || len(rec.all()) != 0 {
		t.Errorf("%+v", ans)
	}
}

// Verbund: die Adresse des aktiven Servers erst nach Rollentausch; Adressen von VIP, Partner und
// Zeuge nie; am Spiegel erlaubt; wartende Änderung am Partner sperrt alles.
func TestNetApplySetCluster(t *testing.T) {
	const cluster = `"mode":"trio","access":{"vip":"192.0.2.15/24"},"peers":[{"id":"b","kind":"node","seen":true,"paths":[{"addr":"192.0.2.14:7946"}],"net":{"addr":"192.0.2.14/24"%s}},{"id":"w","kind":"witness","seen":true,"paths":[{"addr":"192.0.2.231:7946"}]}]`
	status := func(role, pend string) string {
		return `{"ok":true,"configured":true,` + strings.Replace(cluster, "%s", pend, 1) + `,"self":{"id":"a","role":"` + role + `"}}`
	}
	newAgent := func(t *testing.T, st string) (*updateAgent, *netRec) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		haInstalled(t)
		haFakeSocket(t, st)
		return a, rec
	}
	t.Run("aktiver Server: andere Adresse", func(t *testing.T) {
		a, rec := newAgent(t, status("aktiv", ""))
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.50/24", "192.0.2.1", "192.0.2.1"))
		if ans.OK || ans.Error != netMsgActiveAddr || len(rec.all()) != 0 {
			t.Errorf("%+v", ans)
		}
	})
	t.Run("aktiver Server: nur DNS und Gateway", func(t *testing.T) {
		a, rec := newAgent(t, status("aktiv", ""))
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.17/24", "192.0.2.1", "9.9.9.9"))
		if !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
		if c := rec.all(); len(c) != 1 || c[0].env["PDH_NET_HA_MAINT"] != "1" {
			t.Errorf("Wartung nicht verlangt: %+v", c)
		}
	})
	t.Run("aktiver Server: zurück auf DHCP", func(t *testing.T) {
		a, rec := newAgent(t, status("aktiv", ""))
		a.netCollect = func(context.Context) hostnet.Summary {
			s := netTestSummary
			s.Mode = hostnet.ModeStatic
			return s
		}
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", `{"action":"dhcp"}`)
		if ans.OK || ans.Error != netMsgActiveAddr || len(rec.all()) != 0 {
			t.Errorf("%+v", ans)
		}
	})
	t.Run("Spiegel", func(t *testing.T) {
		a, rec := newAgent(t, status("passiv", ""))
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.50/24", "192.0.2.1", "192.0.2.1"))
		if !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
		// Im Verbund wird jede Änderung von Adresse, Präfix oder DHCP unter Wartung des Ausfallschutzes
		// gemacht – auch am Spiegel und auch, wenn das PDH es nicht verlangt.
		if c := rec.all(); len(c) != 1 || c[0].env["PDH_NET_HA_MAINT"] != "1" || c[0].env["PDH_NET_IP"] != "192.0.2.50/24" {
			t.Errorf("Spiegel: %+v", c)
		}
	})
	t.Run("Spiegel: Präfix ändern", func(t *testing.T) {
		a, rec := newAgent(t, status("passiv", ""))
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.17/25", "192.0.2.1", "192.0.2.1"))
		if !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
		if c := rec.all(); len(c) != 1 || c[0].env["PDH_NET_HA_MAINT"] != "1" || c[0].env["PDH_NET_ROLLBACK"] != "300" {
			t.Errorf("Präfix am Spiegel: %+v", c)
		}
	})
	t.Run("aktiver Server: Präfix ändern zählt wie eine neue Adresse", func(t *testing.T) {
		a, rec := newAgent(t, status("aktiv", ""))
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.17/25", "192.0.2.1", "192.0.2.1"))
		if ans.OK || ans.Error != netMsgActiveAddr || len(rec.all()) != 0 {
			t.Errorf("%+v", ans)
		}
	})
	t.Run("Spiegel: nur DNS ohne Wartung", func(t *testing.T) {
		a, rec := newAgent(t, status("passiv", ""))
		if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.17/24", "192.0.2.1", "9.9.9.9")); !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
		if c := rec.all(); len(c) != 1 || c[0].env["PDH_NET_HA_MAINT"] != "0" {
			t.Errorf("nur DNS: %+v", c)
		}
	})
	t.Run("Spiegel: zurück auf DHCP unter Wartung", func(t *testing.T) {
		a, rec := newAgent(t, status("passiv", ""))
		a.netCollect = func(context.Context) hostnet.Summary {
			s := netTestSummary
			s.Mode = hostnet.ModeStatic
			return s
		}
		if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", `{"action":"dhcp"}`); !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
		c := rec.all()
		// Verbundadressen gehen als Ausschluss an das Skript (DHCP darf sie nicht vergeben)
		if len(c) != 1 || c[0].env["PDH_NET_HA_MAINT"] != "1" || !strings.Contains(c[0].env["PDH_NET_EXCLUDE"], "192.0.2.15") ||
			!strings.Contains(c[0].env["PDH_NET_EXCLUDE"], "192.0.2.14") || !strings.Contains(c[0].env["PDH_NET_EXCLUDE"], "192.0.2.231") {
			t.Errorf("DHCP am Spiegel: %+v", c)
		}
	})
	// Rolle und Sperren werden unmittelbar vor dem Start frisch gelesen: Wechselt der Server während
	// der Prüfungen (DNS-Probe) die Rolle oder geht die Wartung an, startet nichts.
	for name, c := range map[string]struct{ later, want string }{
		"Rolle wird aktiv":      {status("aktiv", ""), netMsgActiveAddr},
		"Wartung geht an":       {strings.Replace(status("passiv", ""), `"configured":true,`, `"configured":true,"maint":true,`, 1), netMsgMaint},
		"Rollentausch beginnt":  {strings.Replace(status("passiv", ""), `"configured":true,`, `"configured":true,"busy":true,`, 1), netMsgSwap},
		"Partner meldet Änderung": {status("passiv", `,"pend":true`), netMsgPeerPending},
	} {
		t.Run("frisch gelesen: "+name, func(t *testing.T) {
			rec := &netRec{}
			a := netTestAgent(t, rec, nil)
			haInstalled(t)
			swap := haSwapSocket(t, status("passiv", ""))
			a.netProbe = func(context.Context, string) error { swap(c.later); return nil }
			ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.50/24", "192.0.2.1", "192.0.2.1"))
			if ans.OK || ans.Error != c.want || len(rec.all()) != 0 {
				t.Errorf("%+v, erwartet %q", ans, c.want)
			}
		})
	}
	for name, addr := range map[string]string{"gemeinsame Adresse": "192.0.2.15/24", "Partner": "192.0.2.14/24", "Zeuge": "192.0.2.231/24"} {
		t.Run("Spiegel: "+name, func(t *testing.T) {
			a, rec := newAgent(t, status("passiv", ""))
			ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody(addr, "192.0.2.1", "192.0.2.1"))
			if ans.OK || !strings.Contains(ans.Error, "gehört schon zum Verbund") || len(rec.all()) != 0 {
				t.Errorf("%+v", ans)
			}
		})
	}
	t.Run("Änderung am Partner wartet", func(t *testing.T) {
		a, rec := newAgent(t, status("passiv", `,"pend":true`))
		for _, body := range []string{`{"action":"fix"}`, `{"action":"dns","dns":["192.0.2.1"]}`, netSetBody("192.0.2.50/24", "192.0.2.1", "192.0.2.1")} {
			ans := netCall(t, a, http.MethodPost, "/v1/net/apply", body)
			if ans.OK || ans.Error != netMsgPeerPending {
				t.Errorf("%s: %+v", body, ans)
			}
		}
		if len(rec.all()) != 0 {
			t.Error("Skript gestartet")
		}
	})
}

// haSwapSocket: wie haFakeSocket, aber die Antwort lässt sich während des Tests austauschen.
func haSwapSocket(t *testing.T, initial string) func(string) {
	t.Helper()
	var mu sync.Mutex
	body := initial
	sock := filepath.Join(t.TempDir(), "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("Unix-Socket nicht möglich: %v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		b := body
		mu.Unlock()
		_, _ = io.WriteString(w, b)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	t.Setenv("PDH_HA_SOCKET", sock)
	return func(s string) {
		mu.Lock()
		body = s
		mu.Unlock()
	}
}

// Anderes Netz: die DNS-Server sind von hier aus womöglich nicht erreichbar – vorab nur die Schreibweise,
// danach Prüfung mit der neuen Einstellung; antworten sie nicht, steht ein Hinweis im Status (keine Sperre).
func TestNetApplySetOtherSubnetProbesDNSAfterwards(t *testing.T) {
	old := netDNSPause
	netDNSPause = time.Millisecond
	t.Cleanup(func() { netDNSPause = old })
	var calls atomic.Int32
	rec := &netRec{}
	var a *updateAgent
	a = netTestAgent(t, rec, netScriptFake(func() *updateAgent { return a }))
	a.netProbe = func(_ context.Context, s string) error {
		calls.Add(1)
		if s == "198.51.100.53" {
			return os.ErrDeadlineExceeded
		}
		return nil
	}
	ans := netCall(t, a, http.MethodPost, "/v1/net/apply", netSetBody("198.51.100.20/24", "198.51.100.1", "198.51.100.1", "198.51.100.53"))
	if !ans.OK {
		t.Fatalf("anderes Netz abgelehnt: %+v", ans)
	}
	st := netWaitIdle(t, a)
	if len(rec.all()) != 2 { // Anwenden und Ergebnis der DNS-Prüfung speichern
		t.Fatalf("%d Läufe", len(rec.all()))
	}
	if !strings.Contains(st.DNSWarn, "198.51.100.53") || strings.Contains(st.DNSWarn, "198.51.100.1,") {
		t.Errorf("DNSWarn = %q", st.DNSWarn)
	}
	// das Ergebnis steht im Zustand (übersteht einen Neustart des Agenten), nicht nur im Speicher
	if p := a.netReadState(); p == nil || p.DNSCheck != "warn" || !strings.Contains(p.DNSWarn, "198.51.100.53") {
		t.Errorf("Zustand: %+v", p)
	}
	if int(calls.Load()) != netDNSTries+1 { // 198.51.100.1 einmal, der tote Server netDNSTries-mal – nach dem Anwenden
		t.Errorf("Proben: %d", calls.Load())
	}
	// im selben Netz bleibt die Vorprüfung (kein Hinweis, Ablehnung vorab – siehe TestNetApplySetProbesDNS)
	rec2 := &netRec{}
	var b *updateAgent
	b = netTestAgent(t, rec2, netScriptFake(func() *updateAgent { return b }))
	if ans := netCall(t, b, http.MethodPost, "/v1/net/apply", netSetBody("192.0.2.50/24", "192.0.2.1", "192.0.2.1")); !ans.OK {
		t.Fatal(ans.Error)
	}
	if st := netWaitIdle(t, b); st.DNSWarn != "" {
		t.Errorf("selbes Netz: DNSWarn = %q", st.DNSWarn)
	}
}

func TestNetParseStateNewAddr(t *testing.T) {
	if p := parseNetState([]byte("state=pending\nnew_ip=192.0.2.50\n")); p == nil || p.NewAddr != "192.0.2.50" {
		t.Errorf("%+v", p)
	}
	for _, bad := range []string{"192.0.2.50/24", "x", "192.0.2.050", "2001:db8::1"} {
		if p := parseNetState([]byte("state=pending\nnew_ip=" + bad + "\n")); p == nil || p.NewAddr != "" {
			t.Errorf("%q übernommen: %+v", bad, p)
		}
	}
}

func TestNetApplyDHCP(t *testing.T) {
	static := func(context.Context) hostnet.Summary {
		s := netTestSummary
		s.Mode = hostnet.ModeStatic
		return s
	}
	t.Run("zurück auf DHCP", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		a.netCollect = static
		if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", `{"action":"dhcp","by":"Anna"}`); !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
		c := rec.all()
		if len(c) != 1 || c[0].env["PDH_NET_ACTION"] != "dhcp" || c[0].env["PDH_NET_ROLLBACK"] != "120" || c[0].env["PDH_NET_DNS"] != "" {
			t.Errorf("%+v", c)
		}
	})
	t.Run("schon DHCP", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil) // netTestSummary ist DHCP
		ans := netCall(t, a, http.MethodPost, "/v1/net/apply", `{"action":"dhcp"}`)
		if ans.OK || !strings.Contains(ans.Error, "schon automatisch") || len(rec.all()) != 0 {
			t.Errorf("%+v", ans)
		}
	})
	t.Run("keine Werte erlaubt", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		a.netCollect = static
		for _, b := range []string{`{"action":"dhcp","dns":["192.0.2.1"]}`, `{"action":"dhcp","ip":"192.0.2.9/24"}`, `{"action":"dhcp","gw":"192.0.2.1"}`} {
			if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", b); ans.OK {
				t.Errorf("%s angenommen", b)
			}
		}
		if len(rec.all()) != 0 {
			t.Error("Skript gestartet")
		}
	})
}

// Der Aufruf im Host für set und dhcp: Werte als einzelne Argumente (echte bash, Attrappe für systemd-run).
func TestNetApplyWrapperArgsSetDHCP(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash nicht verfügbar")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte("#!/usr/bin/env bash\nprintf '%s\\n' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(env ...string) string {
		cmd := exec.Command(bash, "-c", netApplyScript)
		cmd.Env = append(os.Environ(), append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"PDH_NET_ROLLBACK=300", "PDH_NET_BY=Anna", "PDH_NET_IF=eth0", "PDH_NET_SCRIPT=/srv/pdh/scripts/pdh-static-ip.sh", "PDH_NET_HA_MAINT=0"}, env...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.ReplaceAll(string(out), "\n", " ")
	}
	set := run("PDH_NET_ACTION=set", "PDH_NET_IP=192.0.2.50/24", "PDH_NET_GW=192.0.2.1", "PDH_NET_DNS=192.0.2.1,9.9.9.9", "PDH_NET_SEARCH=firma.example")
	for _, want := range []string{"--auto", "--rollback 300", "--if eth0", "--change", "--ip 192.0.2.50/24", "--gw 192.0.2.1", "--dns 192.0.2.1,9.9.9.9", "--search firma.example"} {
		if !strings.Contains(set, want) {
			t.Errorf("set ohne %q: %s", want, set)
		}
	}
	dhcp := run("PDH_NET_ACTION=dhcp", "PDH_NET_IP=192.0.2.17/24", "PDH_NET_GW=192.0.2.1")
	if !strings.Contains(dhcp, "--dhcp") || strings.Contains(dhcp, "--ip") || strings.Contains(dhcp, "--gw") || strings.Contains(dhcp, "--change") {
		t.Errorf("dhcp: %s", dhcp)
	}
	if dns := run("PDH_NET_ACTION=dns", "PDH_NET_IP=192.0.2.17/24", "PDH_NET_GW=192.0.2.1", "PDH_NET_DNS=9.9.9.9"); strings.Contains(dns, "--change") || !strings.Contains(dns, "--dns 9.9.9.9") {
		t.Errorf("dns: %s", dns)
	}
}
