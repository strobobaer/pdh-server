package extsync

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Lauf mit Störungsregel (0.82.80): Gruppen mit UND, untereinander ODER; eine
// schon verknüpfte Zeile behält ihre Art, auch wenn die Regel jetzt anders
// entscheidet (vorher: im falschen Bestand gesucht, als gelöscht gemeldet).
func TestInboundRowRule(t *testing.T) {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Art", Type: "nvarchar", Nullable: true})
	maps := []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Prio", PDHField: "priority", Direction: DirIn, Translate: stdTranslatePrio, Position: 1},
		{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: stdTranslatePrio, Position: 2},
	}
	f := newInFix(t, fixOpt{target: RefTicket, info: info, maps: maps})
	f.p.RowRule = RowRule{Any: []RuleGroup{
		{All: []RuleCond{{Column: "Art", Op: RuleIn, Values: []string{"Störung", "Ausfall"}}}},
		{All: []RuleCond{{Column: "Art", Op: RuleEmpty}, {Column: "Prio", Op: RuleIn, Values: []string{"hoch"}}}},
	}}
	ctx := context.Background()
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	if !f.p.PerRowTarget() || len(f.p.RowRule.Any) != 2 {
		t.Fatalf("Regel nicht gespeichert: %+v", f.p.RowRule)
	}
	put := func(nr int64, titel, prio, art string) {
		f.ff.put(map[string]any{"Nr": nr, "Titel": titel + " " + f.tag, "Prio": prio, "Zustand": "offen", "Art": art})
	}
	put(1, "Eins", "niedrig", "störung") // Gruppe 1
	put(2, "Zwei", "mittel", "Wartung")  // keine Gruppe → Ticket
	put(3, "Drei", "hoch", "")           // Gruppe 2
	put(4, "Vier", "hoch", "Wartung")    // Gruppe 2 nur halb → Ticket

	_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	got := map[string]string{}
	for _, pv := range prev {
		got[pv.ForeignKey] = fmt.Sprintf("%s/%d", pv.Target, pv.RuleGroup)
	}
	want := map[string]string{k(1): "fault/1", k(2): "ticket/0", k(3): "fault/2", k(4): "ticket/0"}
	for key, w := range want {
		if got[key] != w {
			t.Errorf("Probelauf %s: %q, erwartet %q", key, got[key], w)
		}
	}

	r := f.run(RunOptions{})
	if r.New != 4 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	for key, w := range map[string]string{k(1): RefFault, k(2): RefTicket, k(3): RefFault, k(4): RefTicket} {
		if l := f.link(key); l.RefType != w {
			t.Errorf("%s angelegt als %s, erwartet %s", key, l.RefType, w)
		}
	}

	// Zeile 2 wird im Fremdsystem eine Störung: Ticket bleibt, Hinweis im Lauf.
	before := f.link(k(2))
	f.ff.set(2, "Art", "Ausfall")
	f.ff.set(2, "Titel", "Zwei neu "+f.tag)
	r = f.run(RunOptions{})
	if r.Failed != 0 || r.New != 0 || r.Changed != 1 {
		t.Fatalf("Lauf nach Wechsel: %+v", r)
	}
	after := f.link(k(2))
	if after.RefType != RefTicket || after.RefID == nil || *after.RefID != *before.RefID {
		t.Fatalf("Verknüpfung gewechselt: vorher %+v, nachher %+v", before, after)
	}
	hint := false
	for _, e := range r.Errors {
		if strings.Contains(e.Message, "nach den Regeln jetzt Störmeldung, bleibt aber Ticket") {
			hint = true
		}
	}
	if !hint {
		t.Errorf("Hinweis fehlt: %+v", r.Errors)
	}
	// Probelauf: beibehaltene Art ist gekennzeichnet, die Gruppe bleibt sichtbar.
	f.ff.set(2, "Titel", "Zwei neuer "+f.tag)
	_, prev, err = f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	seen := false
	for _, pv := range prev {
		if pv.ForeignKey == k(2) {
			seen = true
			if !pv.Kept || pv.Target != RefTicket || pv.RuleGroup != 1 {
				t.Errorf("Probelauf beibehalten: %+v", pv)
			}
		}
	}
	if !seen {
		t.Error("Zeile 2 fehlt im Probelauf")
	}
	var title string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT title FROM tickets WHERE id = $1`, *after.RefID).Scan(&title))
	if title != "Zwei neu "+f.tag {
		t.Errorf("Ticket nicht weiter abgeglichen: %q", title)
	}
}
