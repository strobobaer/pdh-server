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
