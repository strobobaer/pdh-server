package extsync

import (
	"context"
	"testing"
	"time"
)

// „Umbau“ im Meldetext = Rüstzeit (Anwender 22.12.2026): Zeilen, die Störmeldung
// oder Ticket würden, werden Rüstzeit – außer bei Zuordnung zur Instandhaltung;
// ausdrückliche Regeln gewinnen; bestehende Verknüpfungen bleiben.

func umbauInfo() *TableInfo {
	info := kindInfo()
	info.Columns = append(info.Columns,
		Column{Name: "Gruppe", Type: "nvarchar", Nullable: true},
		Column{Name: "Notiz", Type: "nvarchar", Nullable: true})
	return info
}

func umbauMaps() []FieldMap {
	return append(kindMaps(), FieldMap{ForeignColumn: "Gruppe", PDHField: "category_id", Direction: DirIn, Position: 8})
}

// umbauPlainMaps: ein Ticket-Profil ohne Regel-Liste – nur Ticketfelder.
func umbauPlainMaps() []FieldMap {
	return []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Beschreibung", PDHField: "description", Direction: DirIn, Position: 1},
		{ForeignColumn: "Prio", PDHField: "priority", Direction: DirIn, Translate: stdTranslatePrio, Position: 2},
		{ForeignColumn: "AnlageNr", PDHField: "infrastructure_id", Direction: DirIn, Position: 3},
		{ForeignColumn: "Gruppe", PDHField: "category_id", Direction: DirIn, Position: 4},
	}
}

func (f *kindFix) putUmbau(nr int64, art, titel, text, gruppe, notiz string) {
	f.ff.put(map[string]any{"Nr": nr, "Titel": titel + " " + f.tag, "Beschreibung": text, "Prio": "hoch",
		"Zustand": "offen", "Art": art, "AnlageNr": int64(7), "GrundNr": int64(3), "StGrundNr": int64(5),
		"Melder": "Huber", "Beginn": time.Date(2026, 12, 1, 6, 30, 0, 0, time.UTC), "Erstellt": time.Now().UTC(),
		"Gruppe": gruppe, "Notiz": notiz})
}

func TestInboundUmbauIsSetup(t *testing.T) {
	for _, mode := range []string{"Regeln", "ohne Regel-Liste"} {
		t.Run(mode, func(t *testing.T) {
			maps, created := umbauMaps(), ""
			if mode != "Regeln" {
				maps, created = umbauPlainMaps(), "Erstellt" // Beginn aus dem Anlagedatum
			}
			f := newKindFixWith(t, created, umbauInfo(), maps)
			ctx := context.Background()
			if mode != "Regeln" {
				f.p.RowRules, f.p.RowDefault = nil, ""
				f.p.Defaults = map[string]string{"setup_reason_id": "Formatwechsel " + f.tag}
				must(t, f.s.SaveProfile(ctx, f.p, systemUser))
				f.reload()
				if f.p.PerRowTarget() {
					t.Fatal("Regel-Modus sollte aus sein")
				}
			}
			f.putUmbau(1, "X", "Umbau Linie", "Text", "Produktion", "")
			f.putUmbau(2, "X", "Pumpe defekt", "Text", "Produktion", "")
			f.putUmbau(3, "X", "Pumpe", "Nach dem Umbauen Probelauf", "", "")
			f.putUmbau(4, "X", "Umbau Presse", "Text", "Instandhaltung elektrisch", "")
			f.putUmbau(5, "X", "Umbau Presse", "Text", "Mechanik", "")
			f.putUmbau(6, "X", "Pumpe", "Text", "", "Umbau steht im Kommentarfeld")

			_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
			must(t, err)
			got := map[string]bool{}
			for _, pv := range prev {
				got[pv.ForeignKey] = pv.Umbau && pv.Target == RefSetup
			}
			for n, want := range map[int]bool{1: true, 2: false, 3: true, 4: false, 5: false, 6: false} {
				if got[k(n)] != want {
					t.Errorf("Probelauf Zeile %d: Umbau=%v, erwartet %v", n, got[k(n)], want)
				}
			}

			r := f.run(RunOptions{})
			// Zeile 3 hat dieselbe Anlage wie Zeile 1: an der Anlage läuft schon eine
			// Rüstzeit – bleibt wie bisher ein Zeilenfehler (kein neues Verhalten).
			if r.New != 5 || r.Failed != 1 {
				t.Fatalf("Lauf: %+v", r)
			}
			for n, want := range map[int]string{1: RefSetup, 2: RefTicket, 4: RefTicket, 5: RefTicket, 6: RefTicket} {
				if l := f.link(k(n)); l.RefType != want {
					t.Errorf("Zeile %d angelegt als %q, erwartet %q", n, l.RefType, want)
				}
			}
			if s, _ := f.setupRec(k(1)); s.kind != "setup" || s.infra != f.infra {
				t.Errorf("Rüstzeit: %+v", s)
			}

			// Bestehendes Ticket bleibt Ticket, auch wenn der Titel jetzt „Umbau“ nennt.
			before := f.count(`SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid`, f.infra)
			f.ff.set(2, "Titel", "Umbau der Pumpe "+f.tag)
			r = f.run(RunOptions{})
			if r.New != 0 {
				t.Fatalf("Lauf nach Titeländerung: %+v", r)
			}
			if l := f.link(k(2)); l.RefType != RefTicket {
				t.Errorf("bestehendes Ticket umgewandelt: %q", l.RefType)
			}
			if n := f.count(`SELECT count(*) FROM setup_times WHERE infrastructure_id = $1::uuid`, f.infra); n != before {
				t.Errorf("Rüstzeiten %d, vorher %d", n, before)
			}
			// Die Rüstzeit aus Zeile 1 bleibt Rüstzeit, auch wenn „Umbau“ später fehlt.
			f.ff.set(1, "Titel", "Linie "+f.tag)
			f.run(RunOptions{})
			if l := f.link(k(1)); l.RefType != RefSetup {
				t.Errorf("Rüstzeit umgewandelt: %q", l.RefType)
			}
			if n := f.count(`SELECT count(*) FROM sync_links WHERE profile_id = $1`, f.p.ID); n != 6 {
				t.Errorf("Verknüpfungen: %d, erwartet 6", n)
			}
		})
	}
}

// Ohne Rüstgrund im Profil (kein Vorgabewert, keine Zuordnung) bleibt es bei Ticket:
// bisher gut laufende Zeilen werden nicht zu Zeilenfehlern.
func TestInboundUmbauNeedsSetupReason(t *testing.T) {
	f := newKindFixWith(t, "Erstellt", umbauInfo(), umbauPlainMaps())
	ctx := context.Background()
	f.p.RowRules, f.p.RowDefault = nil, ""
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	f.putUmbau(1, "X", "Umbau Linie", "Text", "Produktion", "")
	r := f.run(RunOptions{})
	if r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	if l := f.link(k(1)); l.RefType != RefTicket {
		t.Errorf("angelegt als %q, erwartet Ticket", l.RefType)
	}
}

// Eine ausdrückliche Regel auf Stillstand (oder Rüstzeit) behält Vorrang vor dem Wort.
func TestInboundUmbauExplicitRuleWins(t *testing.T) {
	f := newKindFixWith(t, "", umbauInfo(), umbauMaps())
	f.putUmbau(1, "D", "Umbau Presse", "Text", "Produktion", "")
	_, prev, err := f.in.Run(context.Background(), f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	if len(prev) != 1 || prev[0].Target != RefDowntime || prev[0].Umbau {
		t.Fatalf("Vorschau: %+v", prev)
	}
	if r := f.run(RunOptions{}); r.New != 1 {
		t.Fatalf("Lauf: %+v", r)
	}
	if l := f.link(k(1)); l.RefType != RefDowntime {
		t.Errorf("angelegt als %q, erwartet Stillstand", l.RefType)
	}
}
