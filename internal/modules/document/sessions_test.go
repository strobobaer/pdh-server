package document

import (
	"reflect"
	"testing"

	"pdh/internal/modules/protocol"
)

func sessionsTpl(t *testing.T, d Definition, k protocol.Kind) protocol.Template {
	t.Helper()
	tpl, err := d.ProtocolTemplate("k", k, "n")
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

// Ab Werk aus: die Vorlage bleibt, wie sie war. An: vor der Unterschrift, nur beim Wartungsprotokoll, die Definition bleibt unberührt.
func TestSessionsSwitch(t *testing.T) {
	d := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	if d.Sessions || PrintsSessions(sessionsTpl(t, d, protocol.KindMaintenance)) {
		t.Fatal("ab Werk an")
	}
	before, _ := Canonical(d)
	plain := sessionsTpl(t, d, protocol.KindMaintenance)
	d.Sessions = true
	tpl := sessionsTpl(t, d, protocol.KindMaintenance)
	if !PrintsSessions(tpl) || len(tpl.Body) != len(plain.Body)+2 {
		t.Fatal("Tabelle fehlt")
	}
	if PrintsSessions(sessionsTpl(t, d, protocol.KindTime)) {
		t.Error("andere Art druckt Abschnitte")
	}
	var table, sign protocol.Element
	for _, e := range tpl.Body {
		switch {
		case e.Source == SessionsSource:
			table = e
		case e.Type == protocol.ElSignature:
			sign = e
		}
	}
	if table.Y+table.H > sign.Y || table.When != SessionsSource {
		t.Errorf("nicht vor der Unterschrift: %v / %v", table.Y, sign.Y)
	}
	w := 0.0
	for _, c := range table.Columns {
		w += c.W
	}
	if w < 179.9 || w > 180.1 {
		t.Errorf("Spalten %v mm", w)
	}
	d.Sessions = false
	if after, _ := Canonical(d); string(before) != string(after) {
		t.Error("Definition verändert")
	}
	without := WithoutBooked(tpl)
	for _, e := range without.Body {
		for _, c := range e.Columns {
			if e.Source == SessionsSource && c.Key == SessionsBooked {
				t.Error("Spalte „Gebucht“ noch da")
			}
		}
	}
	if !reflect.DeepEqual(tpl, sessionsTpl(t, func() Definition { d.Sessions = true; return d }(), protocol.KindMaintenance)) {
		t.Error("WithoutBooked ändert die Vorlage")
	}
}

func TestSessionsWithoutSignature(t *testing.T) {
	out := withSessions([]protocol.Element{{Type: protocol.ElText, Y: 10, H: 6}}, 90)
	if len(out) != 3 || out[1].Y != 20 || out[2].W != 90 {
		t.Fatalf("%+v", out)
	}
}

func TestInheritSessions(t *testing.T) {
	base := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	def := base
	def.Sessions = true
	ov := Diff(base, def, Open{})
	if ov.Empty() || !Resolve(base, ov, Open{}).Sessions {
		t.Fatalf("Abweichung geht verloren: %+v", ov)
	}
	base.Locked = []string{LockPages}
	if len(CheckLocked(base, def, Open{})) == 0 || Resolve(base, ov, Open{}).Sessions {
		t.Fatal("gesperrter Seitenaufbau lässt sich umgehen")
	}
}

// Mehrseitige Vorlage: Steht die Unterschrift auf einer späteren Seite, stehen die Abschnitte dort davor.
func TestSessionsOnSignaturePage(t *testing.T) {
	d := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	d.Sessions, d.AllPages = true, true
	var first, last []protocol.Element
	for _, e := range d.Pages[0].Body {
		if e.Type == protocol.ElSignature {
			last = append(last, e)
		} else {
			first = append(first, e)
		}
	}
	if len(last) == 0 {
		t.Fatal("Vorlage ohne Unterschrift")
	}
	page := func(when string, body []protocol.Element) Page {
		p := d.Pages[0]
		p.When, p.Body = when, body
		return p
	}
	at := func(tpl protocol.Template) (out []int) { // Seiten mit der Tabelle
		for i, body := range append([][]protocol.Element{tpl.Body}, func() (b [][]protocol.Element) {
			for _, p := range tpl.More {
				b = append(b, p.Body)
			}
			return b
		}()...) {
			for _, e := range body {
				if e.Source == SessionsSource {
					out = append(out, i)
				}
			}
		}
		return out
	}
	text := []protocol.Element{{Type: protocol.ElText, Text: "Anhang", Y: 5, W: 50, H: 6}}
	for name, c := range map[string]struct {
		pages []Page
		want  int
	}{
		"Unterschrift auf Seite 3": {[]Page{page("", first), page("", text), page("", last)}, 2},
		"Unterschrift auf Seite 1": {[]Page{page("", d.Pages[0].Body), page("", last)}, 0},
		"ohne Unterschrift":        {[]Page{page("", first), page("", text)}, 0},
		"Seite nur mit Bedingung":  {[]Page{page("", first), page("notes", last)}, 0},
	} {
		d.Pages = c.pages
		tpl := sessionsTpl(t, d, protocol.KindMaintenance)
		if got := at(tpl); len(got) != 1 || got[0] != c.want || !PrintsSessions(tpl) {
			t.Errorf("%s: Abschnitte auf Seite %v, erwartet %d", name, got, c.want)
		}
		for i, p := range tpl.More {
			if i+1 == c.want {
				for _, e := range p.Body {
					if e.Type == protocol.ElSignature && e.Y < sessionsRoom {
						t.Errorf("%s: Unterschrift nicht nach unten gerückt: %v", name, e.Y)
					}
				}
			}
			for _, e := range WithoutBooked(tpl).More[i].Body {
				for _, col := range e.Columns {
					if e.Source == SessionsSource && col.Key == SessionsBooked {
						t.Errorf("%s: Spalte „Gebucht“ noch da", name)
					}
				}
			}
		}
	}
	d.AllPages, d.Pages = false, []Page{page("", first), page("", last)}
	if got := at(sessionsTpl(t, d, protocol.KindMaintenance)); len(got) != 1 || got[0] != 0 {
		t.Errorf("nur die erste Seite wird gedruckt: %v", got)
	}
}
