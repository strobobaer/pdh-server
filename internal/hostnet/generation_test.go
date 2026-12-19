package hostnet

import "testing"

func TestGenerationReactsToChanges(t *testing.T) {
	base := Summary{Iface: "eth0", Addr: "192.0.2.10/24", Gateway: "192.0.2.1", Mode: "static", DNS: []string{"192.0.2.53"}}
	g := Generation(base, "a1")
	if g == "" || g != Generation(base, "a1") {
		t.Fatalf("Generation nicht stabil: %q", g)
	}
	if Generation(base, "a2") == g {
		t.Error("anderer Auftrag muss anderen Stand ergeben")
	}
	for name, mod := range map[string]func(s *Summary){
		"Adresse": func(s *Summary) { s.Addr = "192.0.2.11/24" },
		"Gateway": func(s *Summary) { s.Gateway = "192.0.2.2" },
		"Modus":   func(s *Summary) { s.Mode = "dhcp" },
		"DNS":     func(s *Summary) { s.DNS = []string{"192.0.2.54"} },
		"Karte":   func(s *Summary) { s.Iface = "eth1" },
	} {
		s := base
		mod(&s)
		if Generation(s, "a1") == g {
			t.Errorf("%s ändert den Stand nicht", name)
		}
	}
	// Suchdomänen zählen nur, wenn sie lesbar waren.
	s := base
	s.Search = []string{"example.test"}
	if Generation(s, "a1") != g {
		t.Error("nicht gelesene Suchdomänen dürfen den Stand nicht ändern")
	}
	s.SearchOK = true
	if Generation(s, "a1") == g {
		t.Error("gelesene Suchdomänen müssen den Stand ändern")
	}
}
