package main

import (
	"strings"
	"testing"
)

// „Adresse bearbeiten“ im Skript (--auto --change bzw. --dhcp): Prüfungen, Belegung, Gateway,
// Suchdomäne, zurück auf DHCP. Alles mit Attrappen (net_script_test.go), nichts am echten Netz.

// netChgArgs: Optionen des Agenten für „set“ (andere Adresse), dazu weitere.
func netChgArgs(ip, gw, dns string, extra ...string) []string {
	return append([]string{"--auto", "--if", "eth0", "--change", "--ip", ip, "--gw", gw, "--dns", dns}, extra...)
}

func TestStaticIPChangeSet(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	out, code := e.main(nil, netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1,9.9.9.9", "--search", "firma.example,lan.example", "--by", "Anna Admin")...)
	if code != 0 {
		t.Fatalf("Ausgang %d: %s\n%s", code, out, e.dump())
	}
	arp := e.index("arping -D", 0)
	timer := e.index("systemd-run --unit=pdh-static-ip-rollback", 0)
	gen := e.index("netplan generate", timer)
	apply := e.index("netplan apply", gen)
	if arp < 0 || timer < 0 || gen < 0 || apply < 0 || !(arp < timer && timer < gen && gen < apply) {
		t.Fatalf("Reihenfolge falsch (Belegung %d, Wecker %d, generate %d, apply %d):\n%s", arp, timer, gen, apply, e.dump())
	}
	if !strings.Contains(e.dump(), "arping -q -c 1 -w 2 -I eth0 192.0.2.1") {
		t.Errorf("Gateway im selben Netz nicht geprüft:\n%s", e.dump())
	}
	st := e.stateMap()
	if st["state"] != "pending" || st["action"] != "set" || st["applied"] != "1" || st["by"] != "Anna Admin" {
		t.Errorf("Zustand: %v", st)
	}
	y := e.read(e.yaml)
	for _, want := range []string{"addresses: [192.0.2.50/24]", "via: 192.0.2.1\n", "addresses: [192.0.2.1, 9.9.9.9]\n", "search: [firma.example, lan.example]"} {
		if !strings.Contains(y, want) {
			t.Errorf("YAML ohne %q:\n%s", want, y)
		}
	}
	if strings.Contains(e.read(e.yaml), "192.0.2.17") {
		t.Errorf("alte Adresse in der YAML:\n%s", y)
	}
	// Rückfall bringt den Zustand davor zurück (hier: keine eigene Datei)
	if out, code := e.main(nil, "--restore"); code != 0 || netExists(e.yaml) {
		t.Errorf("Rückfall: Ausgang %d, YAML da=%v: %s", code, netExists(e.yaml), out)
	}
}

func TestStaticIPChangeOtherSubnetSkipsGatewayProbe(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	out, code := e.main(nil, netChgArgs("198.51.100.20/24", "198.51.100.1", "198.51.100.1", "--rollback", "300")...)
	if code != 0 {
		t.Fatalf("Ausgang %d: %s\n%s", code, out, e.dump())
	}
	if e.count("arping -D") != 1 || strings.Contains(e.dump(), "198.51.100.1\n") && e.count("ping ") > 0 {
		t.Errorf("Prüfungen:\n%s", e.dump())
	}
	for _, l := range e.lines() {
		if strings.HasPrefix(l, "arping -q") || strings.HasPrefix(l, "ping ") && strings.Contains(l, "198.51.100.1 ") {
			t.Errorf("Gateway im anderen Netz geprüft (nicht erreichbar): %s", l)
		}
	}
	dl := e.stateMap()["deadline"]
	if dl == "" || e.stateMap()["started"] == "" {
		t.Errorf("Zustand: %v", e.stateMap())
	}
	if !strings.Contains(e.dump(), "--on-active=300s") {
		t.Errorf("Frist 300 s nicht gestellt:\n%s", e.dump())
	}
}

func TestStaticIPChangeRefusesBusyAddressAndDeadGateway(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"arping belegt": {[]string{"NET_ARP_BUSY=192.0.2.50"}, "schon belegt"},
		"ping belegt":   {[]string{"NET_PING_UP=192.0.2.50"}, "schon belegt"},
		"gateway tot":   {[]string{"NET_ARP_UP="}, "antwortet nicht"},
	} {
		e := newNetSEnv(t)
		out, code := e.main(c.env, netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1")...)
		if code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		if netExists(e.yaml) || e.count("netplan apply") != 0 || e.count("systemd-run --unit=pdh-static-ip-rollback") != 0 || len(e.stateMap()) != 0 {
			t.Errorf("%s: trotz Ablehnung geändert:\n%s", name, e.dump())
		}
	}
	// die jetzige Adresse wird nicht auf Belegung geprüft (sie gehört schon diesem Server)
	e := newNetSEnv(t)
	if out, code := e.main([]string{"NET_ARP_BUSY=192.0.2.17"}, netChgArgs("192.0.2.17/24", "192.0.2.1", "9.9.9.9")...); code != 0 {
		t.Errorf("jetzige Adresse: Ausgang %d: %s", code, out)
	}
	if e.count("arping -D") != 0 {
		t.Errorf("jetzige Adresse geprüft:\n%s", e.dump())
	}
}

func TestStaticIPChangeValidation(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"Präfix 31":            netChgArgs("192.0.2.50/31", "192.0.2.1", "192.0.2.1"),
		"Präfix 7":             netChgArgs("10.0.0.5/7", "10.0.0.1", "10.0.0.1"),
		"ohne Präfix":          netChgArgs("192.0.2.50", "192.0.2.1", "192.0.2.1"),
		"Oktett 256":           netChgArgs("192.0.2.256/24", "192.0.2.1", "192.0.2.1"),
		"führende Null":        netChgArgs("192.0.02.50/24", "192.0.2.1", "192.0.2.1"),
		"Netzadresse":          netChgArgs("192.0.2.0/24", "192.0.2.1", "192.0.2.1"),
		"Broadcast":            netChgArgs("192.0.2.255/24", "192.0.2.1", "192.0.2.1"),
		"Gateway im Fremdnetz": netChgArgs("192.0.2.50/24", "198.51.100.1", "192.0.2.1"),
		"Gateway = Adresse":    netChgArgs("192.0.2.50/24", "192.0.2.50", "192.0.2.1"),
		"Loopback":             netChgArgs("127.0.0.5/8", "127.0.0.1", "192.0.2.1"),
		"DNS ungültig":         netChgArgs("192.0.2.50/24", "192.0.2.1", "nicht-ip"),
		"vier DNS":             netChgArgs("192.0.2.50/24", "192.0.2.1", "1.1.1.1,8.8.8.8,9.9.9.9,192.0.2.1"),
		"Suchdomäne ungültig":  netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1", "--search", "-bad-"),
		"vier Suchdomänen":     netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1", "--search", "a.de,b.de,c.de,d.de"),
		"ohne Gateway":         {"--auto", "--if", "eth0", "--change", "--ip", "192.0.2.50/24", "--dns", "192.0.2.1"},
		"ohne DNS":             {"--auto", "--if", "eth0", "--change", "--ip", "192.0.2.50/24", "--gw", "192.0.2.1"},
		"search ohne change":   {"--auto", "--if", "eth0", "--ip", "192.0.2.17/24", "--gw", "192.0.2.1", "--search", "a.de"},
		"dhcp mit ip":          {"--auto", "--if", "eth0", "--dhcp", "--ip", "192.0.2.17/24"},
		"dhcp mit change":      {"--auto", "--if", "eth0", "--dhcp", "--change"},
	} {
		e := newNetSEnv(t)
		out, code := e.main(nil, args...)
		if code != 2 {
			t.Errorf("%s: Ausgang %d (erwartet 2): %s", name, code, out)
		}
		if netExists(e.yaml) || e.count("netplan apply") != 0 || len(e.stateMap()) != 0 {
			t.Errorf("%s: trotz Ablehnung geändert:\n%s", name, e.dump())
		}
	}
	// Optionen gibt es nur mit --auto
	e := newNetSEnv(t)
	for _, o := range [][]string{{"--change"}, {"--dhcp"}, {"--search", "a.de"}} {
		if _, code := e.main(nil, o...); code != 2 {
			t.Errorf("%v ohne --auto: Ausgang %d", o, code)
		}
	}
	if _, code := e.main(nil, "--confirm", "--dhcp"); code != 2 {
		t.Errorf("--confirm --dhcp: Ausgang %d", code)
	}
}

func TestStaticIPChangeStoresNewAddr(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	if out, code := e.main(nil, netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1")...); code != 0 {
		t.Fatalf("Ausgang %d: %s", code, out)
	}
	if got := e.stateMap()["new_ip"]; got != "192.0.2.50" {
		t.Errorf("new_ip = %q", got)
	}
}

// Eine neue feste Adresse nur mit gelungener ARP-Prüfung: ohne arping oder bei Fehler von arping
// wird abgelehnt (Ping allein reicht nicht), mit unterscheidbaren Texten.
func TestStaticIPChangeNeedsArping(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"arping fehlt":     {[]string{"PDH_NET_ARPING=arping-gibt-es-nicht"}, "arping installieren"},
		"arping fremd":     {[]string{"NET_ARP_HABETS=1"}, "iputils"},
		"arping scheitert": {[]string{"NET_ARP_FAIL=192.0.2.50"}, "Prüfung"},
		"Karte ohne ARP":   {[]string{"NET_NOARP=1"}, "NOARP"},
		"Karte ohne Link":  {[]string{"NET_NOLINK=1"}, "keinen Link"},
		"keine Proben":     {[]string{"NET_ARP_NOSEND=1"}, "keine Proben"},
		"belegt":           {[]string{"NET_ARP_BUSY=192.0.2.50"}, "schon belegt"},
	} {
		e := newNetSEnv(t)
		out, code := e.main(c.env, netChgArgs("192.0.2.50/24", "192.0.2.1", "192.0.2.1")...)
		if code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		if name != "belegt" && strings.Contains(out, "schon belegt") {
			t.Errorf("%s: als belegt gemeldet: %s", name, out)
		}
		if name != "belegt" && e.count("ping ") != 0 {
			t.Errorf("%s: Ping ersetzt arping nicht:\n%s", name, e.dump())
		}
		if netExists(e.yaml) || e.count("netplan apply") != 0 || len(e.stateMap()) != 0 {
			t.Errorf("%s: trotz Ablehnung geändert:\n%s", name, e.dump())
		}
	}
}

func TestStaticIPDHCPBackChecksMergedConfig(t *testing.T) {
	t.Parallel()
	fest := "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	for name, other := range map[string]string{
		"nur Kommentar":      "# dhcp4: true\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n",
		"andere Karte":       "network:\n  version: 2\n  ethernets:\n    eth1:\n      dhcp4: true\n    eth0:\n      dhcp4: false\n",
		"nur andere Karte":   "network:\n  version: 2\n  ethernets:\n    eth1:\n      dhcp4: true\n",
	} {
		e := newNetSEnv(t)
		e.write(e.yaml, fest)
		e.write(e.netplan+"/50-cloud-init.yaml", other)
		out, code := e.main(nil, "--auto", "--if", "eth0", "--dhcp")
		if code != 1 || !strings.Contains(out, "keine andere Datei") {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		if !netExists(e.yaml) || e.count("netplan apply") != 0 || len(e.stateMap()) != 0 {
			t.Errorf("%s: trotz Ablehnung geändert:\n%s", name, e.dump())
		}
	}
	// die Prüfung läuft über eine Kopie ohne die Datei von PDH
	e := newNetSEnv(t)
	e.write(e.yaml, fest)
	e.write(e.netplan+"/50-cloud-init.yaml", "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n")
	if out, code := e.main(nil, "--auto", "--if", "eth0", "--dhcp"); code != 0 {
		t.Fatalf("Ausgang %d: %s\n%s", code, out, e.dump())
	}
	if e.index("netplan get --root-dir", 0) < 0 {
		t.Errorf("kein Aufruf mit --root-dir:\n%s", e.dump())
	}
}

// Nach dem Anwenden zählt nur ein brauchbarer Lease: Adresse, Standardroute und keine Adresse des
// Verbunds – sonst sofort zurück (Datei wieder da, Zustand „restored“, nichts zu bestätigen).
func TestStaticIPDHCPBackNeedsLease(t *testing.T) {
	t.Parallel()
	fest := "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: false\n"
	cloud := "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n"
	for name, c := range map[string]struct {
		env  []string
		args []string
		want string
	}{
		"kein Lease":    {[]string{"NET_NO_LEASE=1"}, nil, "keine vom DHCP-Server vergebene Adresse"},
		"feste Reste":  {[]string{"NET_NO_LEASE=1", "NET_STATIC_LEFT=1"}, nil, "keine vom DHCP-Server vergebene Adresse"},
		"keine Route":   {[]string{"NET_NO_ROUTE=1"}, nil, "kein Gateway"},
		"VIP vergeben":  {[]string{"NET_LEASE_IP=192.0.2.15"}, []string{"--exclude", "192.0.2.15,192.0.2.16"}, "gehört zum Verbund"},
		"Partner":       {nil, []string{"--exclude", "192.0.2.14,192.0.2.17"}, "gehört zum Verbund"},
	} {
		e := newNetSEnv(t)
		e.write(e.yaml, fest)
		e.write(e.netplan+"/50-cloud-init.yaml", cloud)
		args := append([]string{"--auto", "--if", "eth0", "--dhcp"}, c.args...)
		out, code := e.main(append([]string{"PDH_NET_LEASE_WAIT=1"}, c.env...), args...)
		if code != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: Ausgang %d: %s", name, code, out)
		}
		if e.read(e.yaml) != fest || e.stateMap()["state"] != "restored" || e.stateMap()["applied"] == "1" {
			t.Errorf("%s: nicht zurückgenommen (Datei=%v, Zustand %v)", name, e.read(e.yaml) == fest, e.stateMap())
		}
		if e.count("netplan apply") != 2 {
			t.Errorf("%s: apply %d-mal (erwartet: anwenden und zurück):\n%s", name, e.count("netplan apply"), e.dump())
		}
	}
	// ohne Ausschluss und mit Lease: bestätigbar
	e := newNetSEnv(t)
	e.write(e.yaml, fest)
	e.write(e.netplan+"/50-cloud-init.yaml", cloud)
	if out, code := e.main([]string{"PDH_NET_LEASE_WAIT=1"}, "--auto", "--if", "eth0", "--dhcp", "--exclude", "192.0.2.15"); code != 0 || e.stateMap()["applied"] != "1" {
		t.Errorf("Lease in Ordnung: Ausgang %d: %s %v", code, out, e.stateMap())
	}
	// --exclude nur mit --dhcp und nur Adressen
	for _, a := range [][]string{
		{"--auto", "--if", "eth0", "--ip", "192.0.2.17/24", "--exclude", "192.0.2.15"},
		{"--auto", "--if", "eth0", "--dhcp", "--exclude", "kein-ip"},
	} {
		if _, code := newNetSEnv(t).main(nil, a...); code != 2 {
			t.Errorf("%v: Ausgang %d", a, code)
		}
	}
}

func TestStaticIPDHCPBack(t *testing.T) {
	t.Parallel()
	e := newNetSEnv(t)
	// ohne feste Einstellung von PDH: nichts zu tun
	if out, code := e.main(nil, "--auto", "--if", "eth0", "--dhcp"); code != 1 || !strings.Contains(out, "keine feste Einstellung") && !strings.Contains(out, "Es gibt keine feste Einstellung") {
		t.Fatalf("ohne Datei: Ausgang %d: %s", code, out)
	}
	// feste Einstellung von PDH, aber keine andere Datei schaltet DHCP ein: abgelehnt
	e.write(e.yaml, "# PDH: feste IPv4-Adresse (pdh-static-ip.sh)\nnetwork:\n  version: 2\n")
	if out, code := e.main(nil, "--auto", "--if", "eth0", "--dhcp"); code != 1 || !strings.Contains(out, "DHCP") || !netExists(e.yaml) {
		t.Fatalf("ohne DHCP-Quelle: Ausgang %d: %s", code, out)
	}
	if len(e.stateMap()) != 0 || e.count("netplan apply") != 0 {
		t.Fatalf("trotz Ablehnung geändert:\n%s", e.dump())
	}
	// mit DHCP-Quelle in einer anderen Datei: Datei weg, Zustand „pending“, Rückfall stellt sie wieder her
	e.write(e.netplan+"/50-cloud-init.yaml", "network:\n  ethernets:\n    eth0:\n      dhcp4: true\n")
	before := e.read(e.yaml)
	out, code := e.main(nil, "--auto", "--if", "eth0", "--dhcp", "--by", "Anna Admin", "--rollback", "120")
	if code != 0 {
		t.Fatalf("Ausgang %d: %s\n%s", code, out, e.dump())
	}
	if netExists(e.yaml) || netExists(e.cloudFile) {
		t.Errorf("feste Datei noch da oder cloud-init-Datei angelegt (yaml=%v cloud=%v)", netExists(e.yaml), netExists(e.cloudFile))
	}
	st := e.stateMap()
	if st["state"] != "pending" || st["action"] != "dhcp" || st["had_yaml"] != "1" || st["applied"] != "1" {
		t.Errorf("Zustand: %v", st)
	}
	timer := e.index("systemd-run --unit=pdh-static-ip-rollback", 0)
	apply := e.index("netplan apply", timer)
	if timer < 0 || apply < 0 {
		t.Errorf("Wecker muss vor apply stehen:\n%s", e.dump())
	}
	if !strings.Contains(out, "DHCP") {
		t.Errorf("Ausgabe: %s", out)
	}
	if out, code := e.main(nil, "--restore"); code != 0 || e.read(e.yaml) != before {
		t.Errorf("Rückfall: Ausgang %d, Datei unverändert=%v: %s", code, e.read(e.yaml) == before, out)
	}
	if e.stateMap()["state"] != "restored" {
		t.Errorf("Zustand nach Rückfall: %v", e.stateMap())
	}
}
