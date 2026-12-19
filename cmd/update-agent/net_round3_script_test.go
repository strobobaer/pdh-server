package main

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// Dritte Runde: Skript als root am passiven Server – Rolle, Wartung als Reservierung, Frist,
// Laufzeitprüfung nach dem Anwenden, DNS-Ergebnis im Zustand, ganze netplan-Hierarchie.

var netPassiveArgs = []string{"--ha-maint", "--need-passive"}

func netChg(extra ...string) []string {
	return netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1", extra...)
}

func netNothingChanged(t *testing.T, e *netSEnv, name string) {
	t.Helper()
	if netExists(e.yaml) || e.count("netplan apply") != 0 {
		t.Errorf("%s: trotz Ablehnung geändert:\n%s", name, e.dump())
	}
}

// Adresse, Präfix und DHCP ändert nur der ausdrücklich passive Server; die Rolle zählt unter derselben
// Sperre noch einmal, nachdem die Wartung (Reservierung) an ist.
func TestStaticIPPassiveRequired(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"aktiv":               {[]string{"NET_HA_ROLE=aktiv"}, "nur der passive Server"},
		"abgeschaltet":        {[]string{"NET_HA_ROLE=abgeschaltet"}, "nur der passive Server"},
		"Wiedereingl.":        {[]string{"NET_HA_ROLE=wiedereingliederung"}, "nur der passive Server"},
		"pdh-ha stumm":        {[]string{"NET_HA_DOWN=1"}, "pdh-ha"},
		"Rolle kippt":         {[]string{"NET_HA_ROLE=passiv", "NET_ROLE_AFTER_ON=aktiv"}, "nicht mehr passiv"},
		"Wartung wirkt nicht": {[]string{"NET_HA_ROLE=passiv", "NET_MAINT_NOEFFECT=1"}, "nach dem Einschalten nicht an"},
	} {
		e := newNetSEnv(t)
		out, code := e.main(c.env, netChg(netPassiveArgs...)...)
		if code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		netNothingChanged(t, e, name)
		if st := e.stateMap()["state"]; st != "" && st != "failed" {
			t.Errorf("%s: Zustand %q", name, st)
		}
		// Wartung nie hängen lassen: entweder nie an, oder wieder aus (nur die eigene)
		if h := e.ha(); h != "false 7" && h != "false 9" {
			t.Errorf("%s: Wartung %q", name, h)
		}
		if name == "aktiv" && e.count("pdh-ha maintenance on") != 0 {
			t.Errorf("%s: Wartung trotz falscher Rolle eingeschaltet", name)
		}
	}
	// passiv: geht, Wartung bleibt bis zum Bestätigen an
	e := newNetSEnv(t)
	out, code := e.main([]string{"NET_HA_ROLE=passiv"}, netChg(netPassiveArgs...)...)
	st := e.stateMap()
	if code != 0 || st["state"] != "pending" || st["applied"] != "1" || st["maint"] != "1" || e.ha() != "true 8" {
		t.Fatalf("passiv: Ausgang %d: %s %v %q\n%s", code, out, st, e.ha(), e.dump())
	}
	// --need-passive nur mit --auto und --ha-maint
	for _, a := range [][]string{
		netChg("--need-passive"),
		{"--need-passive"},
		{"--confirm", "--need-passive"},
	} {
		if _, code := newNetSEnv(t).main(nil, a...); code != 2 {
			t.Errorf("%v: Ausgang %d", a, code)
		}
	}
}

// Jeder Ausgang schaltet die eigene Wartung wieder aus – oder lässt sie vom Agenten nachholen.
func TestStaticIPMaintenanceEveryExit(t *testing.T) {
	t.Parallel()
	pas := "NET_HA_ROLE=passiv"
	// bestätigt
	e := newNetSEnv(t)
	if out, code := e.main([]string{pas}, netChg(netPassiveArgs...)...); code != 0 {
		t.Fatalf("Ausgang %d: %s", code, out)
	}
	if out, code := e.main([]string{pas}, "--confirm", "--id", e.stateMap()["id"]); code != 0 {
		t.Fatalf("Bestätigen %d: %s", code, out)
	}
	if e.ha() != "false 9" || e.stateMap()["maint_off"] != "done" {
		t.Errorf("bestätigt: Wartung %q, %v", e.ha(), e.stateMap())
	}
	// Rückfall durch den Wecker
	e = newNetSEnv(t)
	e.main([]string{pas}, netChg(netPassiveArgs...)...)
	e.setDeadline(-5)
	if out, code := e.main([]string{pas}, "--restore"); code != 0 {
		t.Fatalf("Rückfall %d: %s", code, out)
	}
	if e.ha() != "false 9" || e.stateMap()["state"] != "restored" || e.stateMap()["maint_off"] != "done" {
		t.Errorf("Rückfall: Wartung %q, %v", e.ha(), e.stateMap())
	}
	// Neustart des Agenten nach Ablauf der Frist (--resume)
	e = newNetSEnv(t)
	e.main([]string{pas}, netChg(netPassiveArgs...)...)
	e.setDeadline(-5)
	if out, code := e.main([]string{pas}, "--resume"); code != 0 {
		t.Fatalf("--resume %d: %s", code, out)
	}
	if e.ha() != "false 9" || e.stateMap()["state"] != "restored" {
		t.Errorf("--resume: Wartung %q, %v", e.ha(), e.stateMap())
	}
	// netplan apply scheitert, und die Wiederherstellung scheitert ebenfalls: Zustand „restore_failed“, die Wartung
	// bleibt an; die Wiederholung (--resume) nimmt zurück und schaltet die Wartung erst dann aus
	e = newNetSEnv(t)
	out, code := e.main([]string{pas, "NET_FAIL_APPLY=1"}, netChg(netPassiveArgs...)...)
	if code != 1 || e.ha() != "true 8" || e.stateMap()["state"] != "restore_failed" || e.stateMap()["maint_off"] != "" {
		t.Errorf("apply scheitert: Ausgang %d, Wartung %q, %v: %s", code, e.ha(), e.stateMap(), out)
	}
	if out, code = e.main([]string{pas, "NET_FAIL_APPLY=1"}, "--maint-off"); code != 0 || e.ha() != "true 8" {
		t.Errorf("--maint-off bei restore_failed: %d, Wartung %q: %s", code, e.ha(), out)
	}
	if out, code = e.main([]string{pas}, "--resume"); code != 0 || e.ha() != "false 9" || e.stateMap()["state"] != "restored" {
		t.Errorf("Wiederholung: %d, Wartung %q, %v: %s", code, e.ha(), e.stateMap(), out)
	}
	// Rückfall-Wecker lässt sich nicht stellen: nichts geändert, Wartung aus
	e = newNetSEnv(t)
	out, code = e.main([]string{pas, "NET_FAIL_RUN=1"}, netChg(netPassiveArgs...)...)
	if code != 1 || e.ha() != "false 9" || netExists(e.yaml) || e.count("netplan apply") != 0 {
		t.Errorf("Wecker scheitert: Ausgang %d, Wartung %q: %s\n%s", code, e.ha(), out, e.dump())
	}
	// Laufzeitprüfung scheitert: zurück, Wartung aus
	e = newNetSEnv(t)
	out, code = e.main([]string{pas, "NET_RT_STALE=1"}, netChg(netPassiveArgs...)...)
	if code != 1 || e.ha() != "false 9" || e.stateMap()["state"] != "restored" {
		t.Errorf("Prüfung scheitert: Ausgang %d, Wartung %q, %v: %s", code, e.ha(), e.stateMap(), out)
	}
	// DHCP ohne Lease: zurück, Wartung aus
	e = newNetSEnv(t)
	fest := "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	e.write(e.yaml, fest)
	e.write(e.netplan+"/50-cloud-init.yaml", "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n")
	out, code = e.main([]string{pas, "NET_NO_LEASE=1", "PDH_NET_LEASE_WAIT=1"}, append([]string{"--auto", "--if", "eth0", "--dhcp"}, netPassiveArgs...)...)
	if code != 1 || e.ha() != "false 9" || e.read(e.yaml) != fest {
		t.Errorf("DHCP ohne Lease: Ausgang %d, Wartung %q: %s", code, e.ha(), out)
	}
	// Wartung lässt sich nicht ausschalten: der Agent holt es nach (--maint-off)
	e = newNetSEnv(t)
	e.main([]string{pas}, netChg(netPassiveArgs...)...)
	e.setDeadline(-5)
	e.main([]string{pas, "NET_FAIL_OFF=1"}, "--restore")
	if e.ha() != "true 8" || e.stateMap()["maint_off"] != "pending" {
		t.Fatalf("Ausschalten gescheitert: Wartung %q, %v", e.ha(), e.stateMap())
	}
	if _, code := e.main([]string{pas, "NET_FAIL_OFF=1"}, "--maint-off"); code != 1 {
		t.Errorf("--maint-off bei Fehler: Ausgang %d", code)
	}
	if out, code := e.main([]string{pas}, "--maint-off"); code != 0 || e.ha() != "false 9" || e.stateMap()["maint_off"] != "done" {
		t.Errorf("--maint-off: Ausgang %d, Wartung %q, %v: %s", code, e.ha(), e.stateMap(), out)
	}
	// Bindung an die eigene Wartung: hat jemand anders sie inzwischen gestellt, bleibt sie
	e = newNetSEnv(t)
	e.main([]string{pas}, netChg(netPassiveArgs...)...)
	e.write(e.log+".ha", "true 12\n")
	e.main([]string{pas}, "--confirm")
	if e.ha() != "true 12" || e.stateMap()["maint_off"] != "skipped" {
		t.Errorf("fremde Wartung angefasst: %q %v", e.ha(), e.stateMap())
	}
}

// Die Frist zum Bestätigen beginnt erst nach dem Anwenden; der erste Wecker deckt die Wartezeiten ab, und ein
// Wecker, der zu früh kommt, nimmt nichts zurück.
func TestStaticIPDeadlineAfterApply(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	before := time.Now().Unix()
	if out, code := e.main(nil, netChg("--rollback", "60")...); code != 0 {
		t.Fatalf("Ausgang %d: %s", code, out)
	}
	l := e.lines()
	first := e.index("systemd-run --unit=pdh-static-ip-rollback --on-active=", 0)
	fs := l[first][strings.Index(l[first], "--on-active=")+len("--on-active="):]
	fs = fs[:strings.Index(fs, "s ")]
	n, _ := strconv.Atoi(fs)
	if n <= 60+60+90 {
		t.Errorf("erster Wecker %d s deckt die Zeitgrenzen des Anwendens nicht ab", n)
	}
	dl, _ := strconv.ParseInt(e.stateMap()["deadline"], 10, 64)
	if dl < before+58 || dl > time.Now().Unix()+62 || e.count("systemd-run --unit=pdh-static-ip-rollback --on-active=60s") != 1 {
		t.Errorf("Frist %d (ab %d), Wecker neu gestellt: %d\n%s", dl, before, e.count("systemd-run --unit=pdh-static-ip-rollback --on-active=60s"), e.dump())
	}
	// Wecker kommt zu früh (vom Wecker: PDH_NET_TIMER=1): nichts zurücknehmen
	out, code := e.main([]string{"PDH_NET_TIMER=1"}, "--restore")
	if code != 0 || !strings.Contains(out, "noch nicht abgelaufen") || e.stateMap()["state"] != "pending" || e.count("netplan apply") != 1 {
		t.Errorf("früher Wecker: %d %q %v", code, out, e.stateMap())
	}
	// abgelaufen: Rückfall; Bestätigen nach Ablauf wird abgelehnt, nie „confirmed“
	e.setDeadline(-3)
	if out, code := e.main(nil, "--confirm"); code != 3 || !strings.Contains(out, "Frist abgelaufen") || e.stateMap()["state"] != "pending" {
		t.Errorf("zu spät bestätigt: %d %q %v", code, out, e.stateMap())
	}
	if out, code := e.main([]string{"PDH_NET_TIMER=1"}, "--restore"); code != 0 || e.stateMap()["state"] != "restored" {
		t.Errorf("Rückfall: %d %q %v", code, out, e.stateMap())
	}
}

// Nach „netplan apply“ muss genau die Vorschau wirken (Adresse mit Präfix, Route, DNS, Suchdomänen).
func TestStaticIPSetVerifiedAtRuntime(t *testing.T) {
	t.Parallel()
	for name, env := range map[string][]string{
		"netplan wirkt nicht": {"NET_RT_STALE=1"},
		"resolvectl kaputt":   {"NET_RESOLV_FAIL=1"},
	} {
		e := newNetSEnv(t)
		out, code := e.main(env, netChg("--search", "firma.example")...)
		if code != 1 || !strings.Contains(out, "vorige Einstellung wiederhergestellt") || e.stateMap()["state"] != "restored" || netExists(e.yaml) {
			t.Errorf("%s: Ausgang %d: %s %v", name, code, out, e.stateMap())
		}
		if e.count("netplan apply") != 2 {
			t.Errorf("%s: apply %d-mal", name, e.count("netplan apply"))
		}
	}
	// wirkt alles: bestätigbar
	e := newNetSEnv(t)
	if out, code := e.main(nil, netChg("--search", "firma.example")...); code != 0 || e.stateMap()["applied"] != "1" {
		t.Errorf("Ausgang %d: %s %v", code, out, e.stateMap())
	}
	// nur geprüfte, normalisierte Elemente gehen in die YAML
	if y := e.read(e.yaml); !strings.Contains(y, "search: [firma.example]") {
		t.Errorf("YAML: %s", y)
	}
}

// Andere netplan-Dateien (auch /lib und /run), die für die Karte Adressen, Routen oder DNS festlegen, bleiben
// neben der neuen Einstellung wirksam – dann wird abgelehnt.
func TestStaticIPSetRejectsInjectingFiles(t *testing.T) {
	t.Parallel()
	inj := "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n      addresses: [192.0.2.99/24]\n"
	for name, dir := range map[string]func(e *netSEnv) string{
		"etc": func(e *netSEnv) string { return e.netplan },
		"lib": func(e *netSEnv) string { return e.libDir },
		"run": func(e *netSEnv) string { return e.runDir },
	} {
		e := newNetSEnv(t)
		e.write(dir(e)+"/60-extra.yaml", inj)
		out, code := e.main(nil, netChg()...)
		if code != 1 || !strings.Contains(out, "legt für eth0 Adressen") {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		netNothingChanged(t, e, name)
	}
	// andere Karte oder nur DHCP stört nicht
	e := newNetSEnv(t)
	e.write(e.netplan+"/60-extra.yaml", "network:\n  version: 2\n  ethernets:\n    eth1:\n      addresses: [192.0.2.99/24]\n    eth0:\n      dhcp4: true\n")
	if out, code := e.main(nil, netChg()...); code != 0 {
		t.Errorf("harmlose Datei: Ausgang %d: %s", code, out)
	}
}

// Zurück auf DHCP: die ganze Hierarchie (/lib, /etc, /run, Reihenfolge, späteres „dhcp4: false“) zählt.
func TestStaticIPDHCPHierarchy(t *testing.T) {
	t.Parallel()
	fest := "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	on := "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n"
	off := "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	for name, c := range map[string]struct {
		files map[string]string // "etc/50-a.yaml" → Inhalt
		ok    bool
	}{
		"nur in /lib":                {map[string]string{"lib/50-a.yaml": on}, true},
		"nur in /run":                {map[string]string{"run/50-a.yaml": on}, true},
		"/run überdeckt /etc":        {map[string]string{"etc/50-a.yaml": on, "run/50-a.yaml": off}, false},
		"/etc überdeckt /lib":        {map[string]string{"lib/50-a.yaml": on, "etc/50-a.yaml": off}, false},
		"späterer Name schaltet aus": {map[string]string{"etc/50-a.yaml": on, "etc/60-b.yaml": off}, false},
		"späterer Name schaltet ein": {map[string]string{"etc/50-a.yaml": off, "etc/60-b.yaml": on}, true},
		"nichts":                     {map[string]string{}, false},
	} {
		e := newNetSEnv(t)
		e.write(e.yaml, fest)
		for f, body := range c.files {
			d, n, _ := strings.Cut(f, "/")
			dir := map[string]string{"etc": e.netplan, "lib": e.libDir, "run": e.runDir}[d]
			e.write(dir+"/"+n, body)
		}
		out, code := e.main([]string{"PDH_NET_LEASE_WAIT=1"}, "--auto", "--if", "eth0", "--dhcp")
		if c.ok && code != 0 || !c.ok && (code != 1 || !strings.Contains(out, "schaltet keine andere Datei")) {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		if !c.ok && (e.read(e.yaml) != fest || e.count("netplan apply") != 0) {
			t.Errorf("%s: trotz Ablehnung geändert", name)
		}
	}
}

// Eine ausgeschlossene Adresse (Verbund) fällt sofort auf, ohne die Wartezeit abzuwarten; eine feste Adresse
// oder Route, die übrig bleibt, ist kein Lease.
func TestStaticIPDHCPLeaseChecks(t *testing.T) {
	t.Parallel()
	fest := "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	on := "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n"
	e := newNetSEnv(t)
	e.write(e.yaml, fest)
	e.write(e.netplan+"/50-cloud-init.yaml", on)
	t0 := time.Now()
	out, code := e.main([]string{"PDH_NET_LEASE_WAIT=120", "NET_LEASE_IP=192.0.2.15"}, "--auto", "--if", "eth0", "--dhcp", "--exclude", "192.0.2.15")
	if code != 1 || !strings.Contains(out, "gehört zum Verbund") || time.Since(t0) > 40*time.Second {
		t.Errorf("ausgeschlossene Adresse: Ausgang %d nach %v: %s", code, time.Since(t0), out)
	}
	// feste Reste ohne Lease: kein Erfolg
	e = newNetSEnv(t)
	e.write(e.yaml, fest)
	e.write(e.netplan+"/50-cloud-init.yaml", on)
	out, code = e.main([]string{"PDH_NET_LEASE_WAIT=1", "NET_NO_LEASE=1", "NET_STATIC_LEFT=1"}, "--auto", "--if", "eth0", "--dhcp")
	if code != 1 || e.stateMap()["state"] != "restored" {
		t.Errorf("feste Reste: Ausgang %d: %s %v", code, out, e.stateMap())
	}
	// Lease verschwindet bis zum Bestätigen: kein „confirmed“, sondern Rückfall
	e = newNetSEnv(t)
	e.write(e.yaml, fest)
	e.write(e.netplan+"/50-cloud-init.yaml", on)
	if out, code := e.main([]string{"PDH_NET_LEASE_WAIT=1"}, "--auto", "--if", "eth0", "--dhcp"); code != 0 {
		t.Fatalf("Ausgang %d: %s", code, out)
	}
	out, code = e.main([]string{"NET_NO_LEASE=1"}, "--confirm")
	if code != 1 || e.stateMap()["state"] != "restored" || e.read(e.yaml) != fest {
		t.Errorf("Lease weg beim Bestätigen: Ausgang %d: %s %v", code, out, e.stateMap())
	}
}

// Wechsel in ein anderes Netz: bestätigen erst nach der DNS-Prüfung; bei Warnung nur ausdrücklich.
func TestStaticIPDNSResultGatesConfirm(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	arp := "NET_ARP_UP=198.51.100.1"
	if out, code := e.main([]string{arp}, netChgArgs("198.51.100.20/24", "198.51.100.1", "198.51.100.1")...); code != 0 {
		t.Fatalf("Ausgang %d: %s", code, out)
	}
	id := e.stateMap()["id"]
	if e.stateMap()["dns_check"] != "pending" {
		t.Fatalf("keine DNS-Prüfung erwartet: %v", e.stateMap())
	}
	if out, code := e.main(nil, "--confirm", "--id", id); code != 3 || !strings.Contains(out, "noch geprüft") {
		t.Errorf("vor der Prüfung bestätigt: %d %q", code, out)
	}
	// falsche Kennung / ungültiger Wert
	if _, code := e.main(nil, "--dns-result", "ok", "--id", "anderer-1"); code != 3 {
		t.Errorf("fremde Kennung: Ausgang %d", code)
	}
	if _, code := e.main(nil, "--dns-result", "vielleicht", "--id", id); code != 2 {
		t.Errorf("ungültiges Ergebnis: Ausgang %d", code)
	}
	// Warnung: ohne „trotzdem“ nicht, mit schon
	if out, code := e.main(nil, "--dns-result", "warn", "--id", id, "--msg", "192.0.2.53 antwortet nicht"); code != 0 {
		t.Fatalf("dns-result: %d %s", code, out)
	}
	if st := e.stateMap(); st["dns_check"] != "warn" || st["dns_warn"] != "192.0.2.53 antwortet nicht" {
		t.Errorf("Zustand: %v", st)
	}
	if out, code := e.main(nil, "--confirm", "--id", id); code != 3 || !strings.Contains(out, "trotzdem bestätigen") || e.stateMap()["state"] != "pending" {
		t.Errorf("Warnung ohne Zustimmung: %d %q", code, out)
	}
	if out, code := e.main(nil, "--confirm", "--id", id, "--accept-dns"); code != 0 || e.stateMap()["state"] != "confirmed" {
		t.Errorf("mit Zustimmung: %d %q %v", code, out, e.stateMap())
	}
	// ohne Wechsel des Netzes gibt es keine DNS-Prüfung
	e2 := newNetSEnv(t)
	e2.main(nil, netChg()...)
	if e2.stateMap()["dns_check"] != "" {
		t.Errorf("DNS-Prüfung ohne Netzwechsel: %v", e2.stateMap())
	}
	if _, code := e2.main(nil, "--dns-result", "ok"); code != 3 {
		t.Errorf("dns-result ohne Erwartung: Ausgang %d", code)
	}
	// ok → bestätigbar
	e3 := newNetSEnv(t)
	e3.main([]string{arp}, netChgArgs("198.51.100.20/24", "198.51.100.1", "198.51.100.1")...)
	e3.main(nil, "--dns-result", "ok")
	if out, code := e3.main(nil, "--confirm"); code != 0 {
		t.Errorf("nach ok: %d %q", code, out)
	}
	// --accept-dns / --msg nur mit passendem Modus
	for _, a := range [][]string{{"--accept-dns"}, {"--restore", "--accept-dns"}, {"--confirm", "--msg", "x"}} {
		if _, code := newNetSEnv(t).main(nil, a...); code != 2 {
			t.Errorf("%v: Ausgang %d", a, code)
		}
	}
}
