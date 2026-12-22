package vorgnr

import "testing"

func TestSQL(t *testing.T) {
	if got := SQL(Stoerung, "r"); got != "'ST-' || lpad(r.number::text, greatest(4, length(r.number::text)), '0')" {
		t.Errorf("SQL: %s", got)
	}
	if got := SQLTitle(Ticket, "", "title"); got != "'TK-' || lpad(number::text, greatest(4, length(number::text)), '0') || ' · ' || title" {
		t.Errorf("SQLTitle: %s", got)
	}
}

func TestFormatParse(t *testing.T) {
	for _, c := range []struct {
		a Art
		n int
		s string
	}{{Stoerung, 12, "ST-0012"}, {Ticket, 1, "TK-0001"}, {Aufgabe, 12345, "AU-12345"}, {Wartung, 7, "WA-0007"}, {Projekt, 3, "PR-0003"}} {
		if got := Format(c.a, c.n); got != c.s {
			t.Errorf("Format(%s,%d)=%q, erwartet %q", c.a, c.n, got, c.s)
		}
		a, n, ok := Parse(c.s)
		if !ok || a != c.a || n != c.n {
			t.Errorf("Parse(%q)=%v,%d,%v", c.s, a, n, ok)
		}
	}
	if Format(Stoerung, 0) != "" || Format("x", 5) != "" {
		t.Error("ohne Nummer/Art muss leer bleiben")
	}
	for _, s := range []string{"", "ST", "ST-", "ST-abc", "RZ-0001", "Pumpe", "st-0", "ST-12x"} {
		if _, _, ok := Parse(s); ok {
			t.Errorf("Parse(%q) darf nicht gelten", s)
		}
	}
	if a, n, ok := Parse(" st 12 "); !ok || a != Stoerung || n != 12 {
		t.Errorf("Parse mit Leerzeichen: %v %d %v", a, n, ok)
	}
}
