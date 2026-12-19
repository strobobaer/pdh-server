package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Vierte Runde: Fristwechsel (Zustand vor Wecker), zu früh beendeter Wecker, Zeitgrenzen unter der Sperre,
// Ausgangszustand und „nur passiv“ an der letzten Stelle, DHCP-Lease und Adressen der Karte, Rückfall mit Wiederholung.

func netDeadline(t *testing.T, e *netSEnv) int64 {
	t.Helper()
	n, err := strconv.ParseInt(e.stateMap()["deadline"], 10, 64)
	if err != nil {
		t.Fatalf("keine Frist im Zustand: %v", e.stateMap())
	}
	return n
}

// Stirbt das Skript zwischen den Schritten des Fristwechsels, gilt nie eine spätere Frist als der Wecker: die neue (kurze)
// Frist steht im Zustand, bestätigen geht nicht, und der Rückfall (Wache, --resume) kommt nach Ablauf.
func TestStaticIPDeadlineChangeDies(t *testing.T) {
	t.Parallel()
	// Tod beim Neustellen des Weckers (2. systemd-run nach dem Anwenden)
	e := newNetSEnv(t)
	out, code := e.main([]string{"NET_DIE_ON_RUN=2"}, netChg()...)
	if code == 0 {
		t.Fatalf("Skript lebt noch: %s", out)
	}
	st := e.stateMap()
	if st["state"] != "pending" || st["applied"] != "" {
		t.Fatalf("Zustand nach dem Tod: %v", st)
	}
	if dl := netDeadline(t, e); dl > time.Now().Unix()+125 || dl < time.Now().Unix()+100 {
		t.Errorf("Frist %d ist nicht die kurze Frist (jetzt %d)", dl, time.Now().Unix())
	}
	if out, c := e.main(nil, "--confirm"); c != 3 || !strings.Contains(out, "noch nicht angewendet") {
		t.Errorf("Bestätigen trotz fehlendem applied: %d %s", c, out)
	}
	// Frist abgelaufen: --resume nimmt zurück
	e.setDeadline(-5)
	if out, c := e.main(nil, "--resume"); c != 0 || e.stateMap()["state"] != "restored" || netExists(e.yaml) {
		t.Errorf("Rückfall nach Tod: %d %s %v", c, out, e.stateMap())
	}
	// Das Neustellen des Weckers scheitert (nur der 2. Aufruf): sofortiger Rückfall
	e = newNetSEnv(t)
	out, code = e.main([]string{"NET_FAIL_RUN_AT=2", "NET_HA_ROLE=passiv"}, netChg(netPassiveArgs...)...)
	if st := e.stateMap(); code != 1 || st["state"] != "restored" || netExists(e.yaml) || !strings.Contains(st["msg"], "nicht neu stellen") || e.ha() != "false 9" {
		t.Errorf("Wecker scheitert: %d %s %v Wartung %q", code, out, st, e.ha())
	}
}

// Ein zu früh beendeter Wecker (Frist noch offen) stellt einen neuen – unter dem anderen Namen, weil die laufende
// Einheit ihren Namen noch belegt – oder fällt sofort zurück.
func TestStaticIPEarlyTimerRearms(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	if out, code := e.main(nil, netChg()...); code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	e.setDeadline(300)
	mark := len(e.lines())
	out, code := e.main([]string{"PDH_NET_TIMER=1"}, "--restore")
	if code != 0 || e.stateMap()["state"] != "pending" || !strings.Contains(out, "neu gestellt") {
		t.Fatalf("zu früher Wecker: %d %s %v", code, out, e.stateMap())
	}
	i := e.index("systemd-run", mark)
	if i < 0 || !strings.Contains(e.lines()[i], "--unit=pdh-static-ip-rollback-b") {
		t.Errorf("kein neuer Wecker unter dem anderen Namen:\n%s", e.dump())
	}
	if n := netDeadline(t, e); n < time.Now().Unix()+250 {
		t.Errorf("Frist verändert: %d", n)
	}
	// aus der -b-Einheit heraus kommt wieder der Standardname
	mark = len(e.lines())
	e.main([]string{"PDH_NET_TIMER=1", "PDH_NET_TIMER_UNIT=pdh-static-ip-rollback-b"}, "--restore")
	i = e.index("systemd-run", mark)
	if i < 0 || strings.Contains(e.lines()[i], "rollback-b") {
		t.Errorf("zweiter Wecker nicht unter dem Standardnamen:\n%s", e.dump())
	}
	// Wecker lässt sich nicht stellen: sofortiger Rückfall
	out, code = e.main([]string{"PDH_NET_TIMER=1", "NET_FAIL_RUN=1"}, "--restore")
	if code != 0 || e.stateMap()["state"] != "restored" || netExists(e.yaml) {
		t.Errorf("zu früher Wecker ohne neuen Wecker: %d %s %v", code, out, e.stateMap())
	}
}

// Zeitgrenzen: pdh-ha, resolvectl & Co. hängen nie unbegrenzt unter der Sperre.
func TestStaticIPCommandsBounded(t *testing.T) {
	t.Parallel()
	// pdh-ha hängt: Abbruch nach der Zeitgrenze, nichts geändert
	e := newNetSEnv(t)
	start := time.Now()
	out, code := e.main([]string{"NET_HA_HANG=1", "PDH_NET_HA_TIMEOUT=1", "NET_HA_ROLE=passiv"}, netChg(netPassiveArgs...)...)
	if code != 1 || !strings.Contains(out, "pdh-ha") || time.Since(start) > 20*time.Second {
		t.Errorf("pdh-ha hängt: %d %q nach %s", code, out, time.Since(start))
	}
	netNothingChanged(t, e, "pdh-ha hängt")
	// resolvectl als Programm, das nie antwortet: die Funktion des Skripts begrenzt es
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "resolvectl"), []byte("#!/usr/bin/env bash\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash nicht verfügbar")
	}
	script := newNetSEnv(t).script
	cmd := exec.Command(bash, "-c", `source "$1"; resolvectl dns eth0 || echo "rc=$?"`, "x", script)
	cmd.Env = append(os.Environ(), "PDH_NET_CMD_TIMEOUT=1", "PATH="+filepath.ToSlash(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	start = time.Now()
	b, _ := cmd.CombinedOutput()
	if !strings.Contains(string(b), "rc=124") || time.Since(start) > 15*time.Second {
		t.Errorf("resolvectl nicht begrenzt: %q nach %s", b, time.Since(start))
	}
}

// Der Ausgangszustand wird unter der Sperre noch einmal verglichen; im Verbund gilt „nur passiv“ immer, wenn der Auftrag
// dann Adresse, Präfix oder DHCP ändert – auch wenn der Agent vorab nichts davon sah.
func TestStaticIPExpectedStateUnderLock(t *testing.T) {
	t.Parallel()
	exp := func(addr, gw, id string) []string { return []string{"--expect-addr", addr, "--expect-gw", gw, "--expect-id", id} }
	stale := "Der Zustand hat sich seit der Vorschau geändert"
	for name, ex := range map[string][]string{
		"andere Adresse": exp("192.0.2.99/24", "192.0.2.1", ""),
		"anderes Gateway": exp("192.0.2.17/24", "192.0.2.2", ""),
		"andere Kennung":  exp("192.0.2.17/24", "192.0.2.1", "alt-1"),
	} {
		e := newNetSEnv(t)
		out, code := e.main(nil, netChg(ex...)...)
		if code != 3 || !strings.Contains(out, stale) {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		netNothingChanged(t, e, name)
		if e.count("pdh-ha maintenance on") != 0 || e.stateMap()["state"] != "" {
			t.Errorf("%s: Wartung oder Zustand trotz Ablehnung: %v", name, e.stateMap())
		}
	}
	e := newNetSEnv(t)
	if out, code := e.main([]string{"NET_HA_ROLE=passiv"}, netChg(append(exp("192.0.2.17/24", "192.0.2.1", ""), netPassiveArgs...)...)...); code != 0 {
		t.Errorf("passender Stand: %d %s", code, out)
	}
	// Verbund: derselbe Auftrag war dem Agenten ein DNS-Auftrag, ist unter der Sperre aber ein Adresswechsel
	// (--cluster, ohne --need-passive/--ha-maint) → aktiver Server lehnt ab, Wartung nie eingeschaltet
	e = newNetSEnv(t)
	out, code := e.main([]string{"NET_HA_ROLE=aktiv"}, netChg("--cluster")...)
	if code != 1 || !strings.Contains(out, "nur der passive Server") || e.count("pdh-ha maintenance on") != 0 {
		t.Errorf("Verbund, aktiv, Adresswechsel: %d %s", code, out)
	}
	netNothingChanged(t, e, "Verbund aktiv")
	// Verbund, passiv: Wartung wird dann auch ohne --ha-maint eingeschaltet
	e = newNetSEnv(t)
	if out, code := e.main([]string{"NET_HA_ROLE=passiv"}, netChg("--cluster")...); code != 0 || e.stateMap()["maint"] != "1" || e.count("pdh-ha maintenance on") != 1 {
		t.Errorf("Verbund, passiv, Adresswechsel: %d %s %v", code, out, e.stateMap())
	}
	// Verbund, nur DNS (dieselbe Adresse und Präfix): kein „nur passiv“
	e = newNetSEnv(t)
	if out, code := e.main([]string{"NET_HA_ROLE=aktiv"}, "--auto", "--if", "eth0", "--ip", "192.0.2.17/24", "--gw", "192.0.2.1", "--dns", "192.0.2.1,9.9.9.9", "--cluster", "--ha-maint"); code != 0 {
		t.Errorf("Verbund, aktiv, nur DNS: %d %s", code, out)
	}
	// ungültige Angaben
	if _, code := newNetSEnv(t).main(nil, "--auto", "--if", "eth0", "--ip", "192.0.2.17/24", "--expect-addr", "kaputt", "--expect-gw", "192.0.2.1", "--expect-id", ""); code != 2 {
		t.Errorf("ungültige --expect-addr: Ausgang %d", code)
	}
	if _, code := newNetSEnv(t).main(nil, "--confirm", "--cluster"); code != 2 {
		t.Errorf("--cluster mit --confirm: Ausgang %d", code)
	}
}

// DHCP: Adresse und Standardroute gehören zum selben Lease; alle Adressen der Karte gegen die Ausschlussliste.
func TestStaticIPDHCPLeaseBinding(t *testing.T) {
	t.Parallel()
	fest := "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	run := func(env ...string) (*netSEnv, string, int) {
		e := newNetSEnv(t)
		e.write(e.yaml, fest)
		e.write(e.netplan+"/50-cloud-init.yaml", "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n")
		out, code := e.main(append([]string{"PDH_NET_LEASE_WAIT=1", "NET_HA_ROLE=passiv"}, env...),
			append([]string{"--auto", "--if", "eth0", "--dhcp", "--exclude", "192.0.2.15,192.0.2.14"}, netPassiveArgs...)...)
		return e, out, code
	}
	// Gateway liegt nicht im Netz der vergebenen Adresse: kein gemeinsamer Lease → Rückfall, nie bestätigbar
	e, out, code := run("NET_LEASE_IP=198.51.100.7")
	if code != 1 || !strings.Contains(out, "nicht zum selben DHCP-Lease") || e.stateMap()["state"] != "restored" || e.read(e.yaml) != fest {
		t.Errorf("fremdes Gateway: %d %s %v", code, out, e.stateMap())
	}
	// eine Adresse der Karte gehört zum Verbund (Rest, nicht vom DHCP): sofortiger Rückfall
	e, out, code = run("NET_STATIC_LEFT=1", "NET_LEFT_IP=192.0.2.14/24")
	if code != 1 || !strings.Contains(out, "gehört zum Verbund") || e.stateMap()["state"] != "restored" {
		t.Errorf("Adresse des Verbunds auf der Karte: %d %s %v", code, out, e.stateMap())
	}
	// die Abfrage der Adressen scheitert: nicht bereit, nie „keine Treffer“ – sofortiger Rückfall
	e, out, code = run("NET_ADDR_FAIL=1")
	if code != 1 || !strings.Contains(out, "ließen sich nicht lesen") || e.stateMap()["state"] != "restored" {
		t.Errorf("Adressabfrage scheitert: %d %s %v", code, out, e.stateMap())
	}
	// alles stimmt
	e, out, code = run()
	if code != 0 || e.stateMap()["applied"] != "1" {
		t.Errorf("gültiger Lease: %d %s %v", code, out, e.stateMap())
	}
}

// Im Verbund (--cluster) gibt es kein „Zurück auf DHCP“: das Skript lehnt es ab und ändert nichts.
func TestStaticIPDHCPRefusedInCluster(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	out, code := e.main([]string{"NET_HA_ROLE=passiv"}, append([]string{"--auto", "--if", "eth0", "--dhcp", "--exclude", "192.0.2.15,192.0.2.14", "--cluster"}, netPassiveArgs...)...)
	if code != 1 || !strings.Contains(out, "gesperrt") {
		t.Errorf("DHCP im Verbund: %d %s", code, out)
	}
	netNothingChanged(t, e, "DHCP im Verbund")
}

// Rückfall mit Wiederholung: Zustand „restore_failed“ bis es klappt; die Erfolgsmeldung nur bei echtem Erfolg.
func TestStaticIPRestoreRetry(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	if out, code := e.main([]string{"NET_HA_ROLE=passiv"}, netChg(netPassiveArgs...)...); code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	e.setDeadline(-5)
	out, code := e.main([]string{"NET_FAIL_APPLY=1"}, "--restore")
	st := e.stateMap()
	if code == 0 || st["state"] != "restore_failed" || strings.Contains(out, "wiederhergestellt\n") && !strings.Contains(out, "wird wiederholt") || e.ha() != "true 8" {
		t.Fatalf("1. Versuch: %d %q %v Wartung %q", code, out, st, e.ha())
	}
	// weiter scheitert: weiter restore_failed, Wartung an
	if _, code = e.main([]string{"NET_FAIL_APPLY=1"}, "--resume"); code == 0 || e.stateMap()["state"] != "restore_failed" || e.ha() != "true 8" {
		t.Errorf("2. Versuch: %d %v Wartung %q", code, e.stateMap(), e.ha())
	}
	// gelingt: zurück, Wartung aus
	if out, code = e.main(nil, "--resume"); code != 0 || e.stateMap()["state"] != "restored" || e.ha() != "false 9" || netExists(e.yaml) {
		t.Errorf("3. Versuch: %d %q %v Wartung %q", code, out, e.stateMap(), e.ha())
	}
}
