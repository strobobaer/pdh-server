package hostnet

import (
	"net/netip"
	"strings"
	"testing"
)

func TestParseResolvectlDomains(t *testing.T) {
	got := ParseResolvectlDomains("Link 2 (eth0): Firma.Example. lan.example ~. ~intern\nGlobal:\n")
	if strings.Join(got, ",") != "firma.example,lan.example" {
		t.Errorf("%v", got)
	}
	if got := ParseResolvectlDomains("Link 2 (eth0):\n"); len(got) != 0 {
		t.Errorf("leer erwartet: %v", got)
	}
}

var changeCur =Summary{Iface: "eth0", Addr: "192.0.2.17/24", Mode: ModeDHCP, Gateway: "192.0.2.1", Netplan: true}

func TestCheckChange(t *testing.T) {
	ok := Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1", " 9.9.9.9", "", "192.0.2.1"}, Search: []string{"Firma.Example, lan.example"}}
	got, err := CheckChange(ok, changeCur, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Addr != "192.0.2.50/24" || got.Gateway != "192.0.2.1" || strings.Join(got.DNS, ",") != "192.0.2.1,9.9.9.9" ||
		strings.Join(got.Search, ",") != "firma.example,lan.example" || got.NewSubnet || !got.NewAddr || got.Rollback() != RollbackSameNet {
		t.Errorf("%+v", got)
	}

	// anderes Netz: längere Frist
	other, err := CheckChange(Change{Addr: "198.51.100.20/24", Gateway: "198.51.100.1", DNS: []string{"198.51.100.1"}}, changeCur, nil)
	if err != nil || !other.NewSubnet || other.Rollback() != RollbackOtherNet {
		t.Errorf("anderes Netz: %+v %v", other, err)
	}
	// anderer Präfix zählt als anderes Netz
	if c, err := CheckChange(Change{Addr: "192.0.2.50/25", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}, changeCur, nil); err != nil || !c.NewSubnet {
		t.Errorf("Präfix: %+v %v", c, err)
	}
	// dieselbe Adresse, nur Gateway/DNS neu: keine neue Adresse (keine Belegungsprüfung nötig)
	same, err := CheckChange(Change{Addr: "192.0.2.17/24", Gateway: "192.0.2.2", DNS: []string{"9.9.9.9"}}, changeCur, nil)
	if err != nil || same.NewAddr || same.NewSubnet {
		t.Errorf("gleiche Adresse: %+v %v", same, err)
	}
	if same.AddrChange {
		t.Errorf("gleiche Adresse und Präfix: keine Adressänderung erwartet")
	}
	// nur der Präfix ändert sich: gleiche Adresse, aber Adressänderung (am aktiven Server gesperrt)
	pre, err := CheckChange(Change{Addr: "192.0.2.17/25", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}, changeCur, nil)
	if err != nil || pre.NewAddr || !pre.AddrChange || !pre.NewSubnet {
		t.Errorf("Präfixwechsel: %+v %v", pre, err)
	}

	for name, c := range map[string]struct {
		ch   Change
		want string
	}{
		"ohne Präfix":       {Change{Addr: "192.0.2.50", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}, "Präfix"},
		"IPv6":              {Change{Addr: "2001:db8::1/64", Gateway: "2001:db8::2", DNS: []string{"192.0.2.1"}}, "Präfix"},
		"Präfix 7":          {Change{Addr: "10.0.0.5/7", Gateway: "10.0.0.1", DNS: []string{"10.0.0.1"}}, "zwischen 8 und 30"},
		"Präfix 31":         {Change{Addr: "192.0.2.50/31", Gateway: "192.0.2.51", DNS: []string{"192.0.2.1"}}, "zwischen 8 und 30"},
		"Netzadresse":       {Change{Addr: "192.0.2.0/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}, "Netz- oder Broadcast"},
		"Broadcast":         {Change{Addr: "192.0.2.255/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}, "Netz- oder Broadcast"},
		"Loopback":          {Change{Addr: "127.0.0.5/8", Gateway: "127.0.0.1", DNS: []string{"192.0.2.1"}}, "keine Adresse für einen Server"},
		"Link-Local":        {Change{Addr: "169.254.1.5/16", Gateway: "169.254.1.1", DNS: []string{"192.0.2.1"}}, "keine Adresse für einen Server"},
		"Multicast":         {Change{Addr: "224.0.0.5/8", Gateway: "224.0.0.1", DNS: []string{"192.0.2.1"}}, "keine Adresse für einen Server"},
		"Gateway fremd":     {Change{Addr: "192.0.2.50/24", Gateway: "198.51.100.1", DNS: []string{"192.0.2.1"}}, "liegt nicht im Netz"},
		"Gateway = Adresse": {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.50", DNS: []string{"192.0.2.1"}}, "darf nicht"},
		"Gateway Netz":      {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.0", DNS: []string{"192.0.2.1"}}, "darf nicht"},
		"Gateway leer":      {Change{Addr: "192.0.2.50/24", DNS: []string{"192.0.2.1"}}, "Gateway bitte"},
		"DNS ungültig":      {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"abc"}}, "Ungültiger DNS-Server"},
		"DNS Loopback":      {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"127.0.0.1"}}, "Ungültiger DNS-Server"},
		"ohne DNS":          {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1"}, "ein bis drei DNS-Server"},
		"vier DNS":          {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "4.4.4.4"}}, "ein bis drei DNS-Server"},
		"Suchdomäne":        {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}, Search: []string{"-bad-"}}, "Ungültige Suchdomäne"},
		"vier Suchdomänen":  {Change{Addr: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}, Search: []string{"a.de b.de c.de d.de"}}, "Höchstens drei"},
	} {
		if _, err := CheckChange(c.ch, changeCur, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, erwartet %q", name, err, c.want)
		}
	}

	// Adressen des Verbunds sind tabu
	ex := []netip.Addr{netip.MustParseAddr("192.0.2.15"), netip.MustParseAddr("192.0.2.14")}
	for _, a := range []string{"192.0.2.15/24", "192.0.2.14/24"} {
		if _, err := CheckChange(Change{Addr: a, Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}, changeCur, ex); err == nil || !strings.Contains(err.Error(), "Verbund") {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestSearchList(t *testing.T) {
	got, err := SearchList(" Firma.Example,lan.example; firma.example. ")
	if err != nil || strings.Join(got, "|") != "firma.example|lan.example" {
		t.Errorf("%v %v", got, err)
	}
	if got, err := SearchList(""); err != nil || len(got) != 0 {
		t.Errorf("leer: %v %v", got, err)
	}
}

func TestStatePending(t *testing.T) {
	read := func(s string) func(string) ([]byte, error) {
		return func(p string) ([]byte, error) {
			if p != StateFile {
				t.Errorf("Datei %s", p)
			}
			return []byte(s), nil
		}
	}
	if !statePending(read("id=1\nstate=pending\napplied=1\n")) || !statePending(read("state=pending\r\n")) {
		t.Error("wartende Änderung nicht erkannt")
	}
	for _, s := range []string{"state=confirmed\n", "state=restored\n", "", "msg=state=pending\n"} {
		if statePending(read(s)) {
			t.Errorf("%q gilt als wartend", s)
		}
	}
	if statePending(func(string) ([]byte, error) { return nil, errTest }) {
		t.Error("ohne Datei wartend")
	}
}

type testErr struct{}

func (testErr) Error() string { return "fehlt" }

var errTest = testErr{}
