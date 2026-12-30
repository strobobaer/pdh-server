package vaultnode

import (
	"strings"
	"testing"
)

func TestStandRoundTrip(t *testing.T) {
	in := Stand{Nr: 7, Soll: On, Live: true, Name: "tresor.example.org", Port: 8222, Rev: "ab12", MailRev: "QX7", TestRev: "QX7", TestAt: 1798000000,
		UID: 990, GID: 991, Env: strings.Repeat("a", 64), Next: "1.38.0"}
	c, err := in.Comment()
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseRow("false|false|1|1|" + c + "|pdh-tresor stand=1.37.5\n")
	in.Version = "1.37.5"
	if err != nil || d.Stand != in || d.ReadOnly || d.Standby || !d.Role || !d.Exists {
		t.Errorf("%v %+v", err, d)
	}
	if min, err := (Stand{Nr: 1, Soll: Gone}).Comment(); err != nil || min != "pdh-tresor nr=1 soll=entfernt" {
		t.Errorf("%q %v", min, err)
	}
}

func TestStandRefusesForeignText(t *testing.T) {
	for _, s := range []string{"etwas anderes", "pdh-tresor nr=x soll=an", "pdh-tresor nr=1", "pdh-tresor nr=1 soll=vielleicht", "pdh-tresor nr=1 soll=an name=a'b"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("angenommen: %q", s)
		}
	}
	for _, st := range []Stand{{Soll: On, Name: "a'; DROP ROLE x"}, {Soll: On, Rev: "a b"}, {Soll: ""}, {Soll: On, Name: "a|b"}} {
		if c, err := st.Comment(); err == nil {
			t.Errorf("geschrieben: %q", c)
		}
	}
	if st, err := Parse(""); err != nil || st != (Stand{}) {
		t.Error("leerer Kommentar ist kein Fehler")
	}
	if ParseVersion("pdh-tresor stand=2.0.0'") != "" || ParseVersion("") != "" {
		t.Error("Version nicht geprüft")
	}
	if _, err := ParseRow("nur|drei|teile"); err == nil {
		t.Error("kurze Zeile angenommen")
	}
}
