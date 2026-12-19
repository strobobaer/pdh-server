package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/hostnet"
)

// Dritte Runde im Agenten: Stand der Vorschau, Vorgangskennung, nur passiv, nur IPv4 im Ausschluss, DNS-Prüfung im
// Zustand des Skripts, Bestätigen erst nach der DNS-Prüfung.

// netSetStateKey: Schlüssel in der Zustandsdatei setzen (Attrappe des Skripts).
func netSetStateKey(s, key, val string) string {
	var out []string
	done := false
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if strings.HasPrefix(l, key+"=") {
			l, done = key+"="+val, true
		}
		if l != "" {
			out = append(out, l)
		}
	}
	if !done {
		out = append(out, key+"="+val)
	}
	return strings.Join(out, "\n") + "\n"
}

// netScriptFake: Attrappe des Skripts. „Anwenden“ legt die wartende Änderung an (bei einer Adresse außerhalb von
// 192.0.2.0/24 mit offener DNS-Prüfung), „--dns-result“ schreibt deren Ergebnis.
func netScriptFake(get func() *updateAgent) func(context.Context, string, map[string]string) (string, error) {
	return func(_ context.Context, script string, env map[string]string) (string, error) {
		a := get()
		file := a.netStateFile()
		switch {
		case strings.Contains(script, "--dns-result"):
			b, _ := os.ReadFile(file)
			s := netSetStateKey(string(b), "dns_check", env["PDH_NET_DNS_RESULT"])
			s = netSetStateKey(s, "dns_warn", env["PDH_NET_MSG"])
			_ = os.WriteFile(file, []byte(s), 0o600)
		case strings.Contains(script, "--auto"):
			s := "id=fake1\nstate=pending\naction=" + env["PDH_NET_ACTION"] + "\napplied=1\ndeadline=" + strconv.FormatInt(time.Now().Unix()+120, 10) + "\n"
			if env["PDH_NET_ACTION"] == "set" && !strings.HasPrefix(env["PDH_NET_IP"], "192.0.2.") {
				s += "dns_check=pending\ndns_list=" + env["PDH_NET_DNS"] + "\n"
			}
			_ = os.WriteFile(file, []byte(s), 0o600)
		}
		return "ok\n", nil
	}
}

func TestNetApplyChecksExpectedState(t *testing.T) {
	static := func(context.Context) hostnet.Summary {
		s := netTestSummary
		s.Mode = hostnet.ModeStatic
		return s
	}
	gen := func(a *updateAgent) string {
		last := ""
		if p := a.netReadState(); p != nil {
			last = p.ID
		}
		return hostnet.Generation(a.netSummary(context.Background(), nil), last)
	}
	set := func(expect string) string {
		return `{"action":"set","ip":"192.0.2.50/24","gw":"192.0.2.1","dns":["192.0.2.1"],"expect":"` + expect + `"}`
	}
	t.Run("fehlt", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		a.netCollect = static
		for _, body := range []string{`{"action":"dhcp"}`, set("")} {
			ans := netCallRaw(t, a, http.MethodPost, "/v1/net/apply", body)
			if ans.OK || ans.Kind != netKindStale || ans.Error != netMsgStale || len(rec.all()) != 0 {
				t.Errorf("%s: %+v", body, ans)
			}
		}
	})
	t.Run("stimmt", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		if ans := netCallRaw(t, a, http.MethodPost, "/v1/net/apply", set(gen(a))); !ans.OK {
			t.Fatalf("%+v", ans)
		}
		netWaitIdle(t, a)
	})
	t.Run("anderer Stand", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		old := gen(a)
		// in der Zwischenzeit hat jemand anders die DNS-Server geändert
		a.netCollect = func(context.Context) hostnet.Summary {
			s := netTestSummary
			s.DNS = []string{"192.0.2.1", "9.9.9.9"}
			return s
		}
		ans := netCallRaw(t, a, http.MethodPost, "/v1/net/apply", set(old))
		if ans.OK || ans.Kind != netKindStale || len(rec.all()) != 0 {
			t.Errorf("%+v", ans)
		}
	})
	t.Run("andere Änderung davor", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		old := gen(a)
		netWriteState(t, a, "id=20261120-1\nstate=confirmed\naction=fix\n")
		ans := netCallRaw(t, a, http.MethodPost, "/v1/net/apply", set(old))
		if ans.OK || ans.Kind != netKindStale || len(rec.all()) != 0 {
			t.Errorf("%+v", ans)
		}
	})
	t.Run("Zustand durch fix/dns ohne Angabe erlaubt", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		if ans := netCallRaw(t, a, http.MethodPost, "/v1/net/apply", `{"action":"fix"}`); !ans.OK {
			t.Errorf("%+v", ans)
		}
		netWaitIdle(t, a)
	})
}

func TestNetApplyDuplicateTokenStartsOnce(t *testing.T) {
	rec := &netRec{}
	a := netTestAgent(t, rec, nil)
	body := `{"action":"fix","token":"vorschau-1"}`
	var wg sync.WaitGroup
	oks := make([]bool, 3)
	for i := range oks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			oks[i] = netCall(t, a, http.MethodPost, "/v1/net/apply", body).OK
		}()
	}
	wg.Wait()
	netWaitIdle(t, a)
	if n := len(rec.all()); n != 1 {
		t.Errorf("%d Läufe für dieselbe Kennung", n)
	}
	// nach dem Ende: dieselbe Kennung bekommt dieselbe Antwort, startet aber nichts
	ans := netCall(t, a, http.MethodPost, "/v1/net/apply", body)
	if !ans.OK || len(rec.all()) != 1 {
		t.Errorf("Wiederholung: %+v, %d Läufe", ans, len(rec.all()))
	}
}

// Im Verbund: nur der ausdrücklich passive Server; die Rolle prüft das Skript unter seiner Sperre noch einmal
// (--need-passive); im Ausschluss stehen nur IPv4-Adressen (die IPv6-Adresse ließe das Skript sonst ablehnen).
func TestNetApplyClusterPassiveAndIPv4Exclude(t *testing.T) {
	const cluster = `"mode":"trio","access":{"vip":"192.0.2.15/24","vip6":"2001:db8::15"},"peers":[{"id":"b","kind":"node","seen":true,"paths":[{"addr":"192.0.2.14:7946"},{"addr":"[2001:db8::14]:7946"}],"net":{"addr":"192.0.2.14/24"}},{"id":"w","kind":"witness","seen":true,"paths":[{"addr":"192.0.2.231:7946"}]}]`
	status := func(role string) string {
		return `{"ok":true,"configured":true,` + cluster + `,"self":{"id":"a","role":"` + role + `","vip6_held":"2001:db8::15"}}`
	}
	static := func(context.Context) hostnet.Summary {
		s := netTestSummary
		s.Mode = hostnet.ModeStatic
		return s
	}
	setBody := func(a *updateAgent) string {
		return `{"action":"set","ip":"192.0.2.50/24","gw":"192.0.2.1","dns":["192.0.2.1"],"expect":"` +
			hostnet.Generation(a.netSummary(context.Background(), nil), "") + `"}`
	}
	rec := &netRec{}
	a := netTestAgent(t, rec, nil)
	a.netCollect = static
	haInstalled(t)
	haFakeSocket(t, status("passiv"))
	// Zurück auf DHCP ist im Verbund ganz gesperrt – auch am passiven Server
	if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", `{"action":"dhcp"}`); ans.OK || ans.Error != netMsgDHCPCluster || len(rec.all()) != 0 {
		t.Fatalf("DHCP im Verbund: %+v", ans)
	}
	if ans := netCall(t, a, http.MethodPost, "/v1/net/apply", setBody(a)); !ans.OK {
		t.Fatalf("%+v", ans)
	}
	netWaitIdle(t, a)
	c := rec.all()
	if len(c) != 1 || c[0].env["PDH_NET_NEED_PASSIVE"] != "1" || c[0].env["PDH_NET_HA_MAINT"] != "1" {
		t.Fatalf("%+v", c)
	}
	ex := c[0].env["PDH_NET_EXCLUDE"]
	if strings.Contains(ex, ":") || !strings.Contains(ex, "192.0.2.15") || !strings.Contains(ex, "192.0.2.14") || !strings.Contains(ex, "192.0.2.231") {
		t.Errorf("PDH_NET_EXCLUDE = %q", ex)
	}
	// nicht ausdrücklich passiv: abgelehnt, auch ohne dass pdh-ha „aktiv“ meldet
	for _, role := range []string{"aktiv", "zeuge", ""} {
		rec := &netRec{}
		b := netTestAgent(t, rec, nil)
		b.netCollect = static
		haInstalled(t)
		haFakeSocket(t, status(role))
		ans := netCall(t, b, http.MethodPost, "/v1/net/apply", setBody(b))
		if ans.OK || ans.Error != netMsgActiveAddr || len(rec.all()) != 0 {
			t.Errorf("Rolle %q: %+v", role, ans)
		}
	}
	// Einzelserver: keine Rollenprüfung nötig
	rec2 := &netRec{}
	d := netTestAgent(t, rec2, nil)
	d.netCollect = static
	if ans := netCall(t, d, http.MethodPost, "/v1/net/apply", `{"action":"dhcp"}`); !ans.OK {
		t.Fatalf("Einzelserver: %+v", ans)
	}
	netWaitIdle(t, d)
	if c := rec2.all(); len(c) != 1 || c[0].env["PDH_NET_NEED_PASSIVE"] != "" {
		t.Errorf("Einzelserver: %+v", c)
	}
}

func TestNetConfirmGatedByDNSCheck(t *testing.T) {
	state := func(check, warn string) string {
		return "id=x1\nstate=pending\naction=set\napplied=1\ndeadline=" + strconv.FormatInt(time.Now().Unix()+100, 10) +
			"\ndns_check=" + check + "\ndns_warn=" + warn + "\ndns_list=198.51.100.53\n"
	}
	body := func(override bool) string {
		if override {
			return `{"id":"x1","by":"Bert","dns_override":true}`
		}
		return `{"id":"x1","by":"Bert"}`
	}
	t.Run("läuft noch", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		netWriteState(t, a, state("pending", ""))
		for _, ov := range []bool{false, true} {
			ans := netCall(t, a, http.MethodPost, "/v1/net/confirm", body(ov))
			if ans.OK || ans.Kind != netKindDNSWait || len(rec.all()) != 0 {
				t.Errorf("override=%v: %+v", ov, ans)
			}
		}
	})
	t.Run("Warnung", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		netWriteState(t, a, state("warn", "Die DNS-Server 198.51.100.53 antworten nicht"))
		ans := netCall(t, a, http.MethodPost, "/v1/net/confirm", body(false))
		if ans.OK || ans.Kind != netKindDNSWarn || !strings.Contains(ans.Error, "198.51.100.53") || len(rec.all()) != 0 {
			t.Fatalf("%+v", ans)
		}
		if ans := netCall(t, a, http.MethodPost, "/v1/net/confirm", body(true)); !ans.OK {
			t.Fatalf("mit Zustimmung: %+v", ans)
		}
		if c := rec.all(); len(c) != 1 || c[0].env["PDH_NET_ACCEPT_DNS"] != "1" {
			t.Errorf("Zustimmung nicht an das Skript gegeben: %+v", c)
		}
		// der Status nennt die Warnung (auch nach einem Neustart des Agenten: aus dem Zustand)
		if st := netCall(t, a, http.MethodGet, "/v1/net/status", ""); st.DNSWarn == "" {
			t.Errorf("Status ohne Warnung: %+v", st)
		}
	})
	t.Run("in Ordnung", func(t *testing.T) {
		rec := &netRec{}
		a := netTestAgent(t, rec, nil)
		netWriteState(t, a, state("ok", ""))
		if ans := netCall(t, a, http.MethodPost, "/v1/net/confirm", body(false)); !ans.OK {
			t.Fatalf("%+v", ans)
		}
		if c := rec.all(); len(c) != 1 || c[0].env["PDH_NET_ACCEPT_DNS"] != "" {
			t.Errorf("%+v", c)
		}
	})
}

// Fehlt das Ergebnis der DNS-Prüfung (Agent neu gestartet), holt die Wache es nach.
func TestNetWatchCompletesDNSCheck(t *testing.T) {
	old := netDNSPause
	netDNSPause = time.Millisecond
	t.Cleanup(func() { netDNSPause = old })
	rec := &netRec{}
	var a *updateAgent
	a = netTestAgent(t, rec, netScriptFake(func() *updateAgent { return a }))
	a.netProbe = func(_ context.Context, s string) error {
		if s == "198.51.100.53" {
			return os.ErrDeadlineExceeded
		}
		return nil
	}
	netWriteState(t, a, "id=x1\nstate=pending\naction=set\napplied=1\ndeadline="+strconv.FormatInt(time.Now().Unix()+100, 10)+
		"\ndns_check=pending\ndns_list=198.51.100.1,198.51.100.53\n")
	a.netWatch(context.Background(), time.Now())
	p := a.netReadState()
	if p == nil || p.DNSCheck != "warn" || !strings.Contains(p.DNSWarn, "198.51.100.53") || strings.Contains(p.DNSWarn, "198.51.100.1,") {
		t.Errorf("Zustand: %+v", p)
	}
	c := rec.all()
	if len(c) != 1 || c[0].env["PDH_NET_DNS_RESULT"] != "warn" || c[0].env["PDH_NET_CONFIRM_ID"] != "x1" {
		t.Errorf("Aufrufe: %+v", c)
	}
	if running, _ := a.netJob.get(); running {
		t.Error("Auftrag bleibt laufend")
	}
	// ohne bekannte Server: Warnung statt stiller Erfolg
	if w := a.netDNSAfter(nil); w == "" {
		t.Error("ohne DNS-Liste kein Hinweis")
	}
}

// Vierte Runde: Der Rückfall hat Vorrang vor der DNS-Nachprüfung. Auch wenn das Speichern ihres Ergebnisses
// scheitert, wird nach Fristablauf zurückgestellt (--resume), nicht wieder die DNS-Prüfung versucht.
func TestNetWatchRestoreBeatsDNSCheck(t *testing.T) {
	old := netDNSPause
	netDNSPause = time.Millisecond
	t.Cleanup(func() { netDNSPause = old })
	rec := &netRec{}
	var a *updateAgent
	fake := netScriptFake(func() *updateAgent { return a })
	a = netTestAgent(t, rec, func(ctx context.Context, script string, env map[string]string) (string, error) {
		if strings.Contains(script, "--dns-result") {
			return "kaputt\n", os.ErrPermission // Speichern scheitert
		}
		return fake(ctx, script, env)
	})
	a.netProbe = func(context.Context, string) error { return nil }
	now := time.Now()
	netWriteState(t, a, "id=x2\nstate=pending\naction=set\napplied=1\ndeadline="+strconv.FormatInt(now.Add(-time.Hour).Unix(), 10)+
		"\ndns_check=pending\ndns_list=198.51.100.1\n")
	a.netWatch(context.Background(), now)
	c := rec.all()
	if len(c) != 1 || !strings.Contains(c[0].script, "--resume") {
		t.Fatalf("erwartet genau den Rückfall (--resume), Aufrufe: %+v", c)
	}
	// noch innerhalb der Frist: die DNS-Prüfung läuft (Speichern scheitert hier, die Wache geht weiter)
	netWriteState(t, a, "id=x3\nstate=pending\naction=set\napplied=1\ndeadline="+strconv.FormatInt(now.Add(time.Minute).Unix(), 10)+
		"\ndns_check=pending\ndns_list=198.51.100.1\n")
	a.netWatch(context.Background(), now)
	c = rec.all()
	if len(c) != 2 || !strings.Contains(c[1].script, "--dns-result") {
		t.Errorf("innerhalb der Frist: Aufrufe: %+v", c)
	}
	if running, _ := a.netJob.get(); running {
		t.Error("Auftrag bleibt laufend")
	}
}

func TestNetParseStateDNSCheck(t *testing.T) {
	p := parseNetState([]byte("state=pending\ndns_check=warn\ndns_warn=nicht erreichbar\ndns_list=198.51.100.1,kein,198.51.100.53\n"))
	if p == nil || p.DNSCheck != "warn" || p.DNSWarn != "nicht erreichbar" || !reflect.DeepEqual(p.DNSList, []string{"198.51.100.1", "198.51.100.53"}) {
		t.Errorf("%+v", p)
	}
}

// Die Aufrufe im Host: nur-passiv, Zustimmung zur Warnung und DNS-Ergebnis als einzelne Argumente.
func TestNetWrapperArgsRound3(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash nicht verfügbar")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte("#!/usr/bin/env bash\nprintf '%s\\n' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(script string, env ...string) []string {
		t.Helper()
		cmd := exec.Command(bash, "-c", script)
		cmd.Env = append(os.Environ(), append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	}
	got := run(netApplyScript, "PDH_NET_ACTION=dhcp", "PDH_NET_BY=Anna", "PDH_NET_HA_MAINT=1", "PDH_NET_NEED_PASSIVE=1", "PDH_NET_ROLLBACK=300",
		"PDH_NET_SCRIPT=/s.sh", "PDH_NET_IF=eth0", "PDH_NET_EXCLUDE=192.0.2.15,192.0.2.14")
	want := []string{"bash", "/s.sh", "--auto", "--rollback", "300", "--by", "Anna", "--if", "eth0", "--dhcp", "--exclude", "192.0.2.15,192.0.2.14", "--ha-maint", "--need-passive"}
	if !reflect.DeepEqual(got[5:], want) {
		t.Errorf("dhcp:\n%q\nerwartet:\n%q", got[5:], want)
	}
	got = run(netConfirmScript, "PDH_NET_SCRIPT=/s.sh", "PDH_NET_BY=Bert", "PDH_NET_CONFIRM_ID=x1", "PDH_NET_ACCEPT_DNS=1")
	if !reflect.DeepEqual(got[5:], []string{"bash", "/s.sh", "--confirm", "--id", "x1", "--by", "Bert", "--accept-dns"}) {
		t.Errorf("confirm: %q", got)
	}
	got = run(netDNSResultScript, "PDH_NET_SCRIPT=/s.sh", "PDH_NET_DNS_RESULT=warn", "PDH_NET_CONFIRM_ID=x1", "PDH_NET_MSG=Server; rm -rf /")
	if !reflect.DeepEqual(got[5:], []string{"bash", "/s.sh", "--dns-result", "warn", "--id", "x1", "--msg", "Server; rm -rf /"}) ||
		!strings.HasPrefix(got[4], "--unit=pdh-static-ip-dns-") {
		t.Errorf("dns-result: %q", got)
	}
}
