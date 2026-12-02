package extsync

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Regel-Liste je Zielart (0.82.101): erste passende Regel gewinnt, sonst die
// Vorgabe-Art; die Vorschau nennt Regel und Gruppe.

func ruleMaps() []FieldMap {
	return []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirBoth, Position: 0},
		{ForeignColumn: "Prio", PDHField: "priority", Direction: DirIn, Translate: stdTranslatePrio, Position: 1},
		{ForeignColumn: "Prio", PDHField: "severity", Direction: DirIn, Translate: stdTranslatePrio, Position: 2},
	}
}

func ruleInfo() *TableInfo {
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Art", Type: "nvarchar", Nullable: true},
		Column{Name: "IstStoerung", Type: "bit", Nullable: true})
	return info
}

func TestInboundRuleListKinds(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket, info: ruleInfo(), maps: ruleMaps()})
	ctx := context.Background()
	// Alte Angabe daneben: wird beim Speichern der Liste geleert.
	f.p.RowTargetColumn = "IstStoerung"
	f.p.RowRules = []TargetRule{
		{Kind: RefFault, Rule: ruleIn("Art", "S")},
		{Kind: RefTicket, Rule: ruleIn("Art", "T", "S")},
	}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	if len(f.p.RowRules) != 2 || f.p.RowDefault != RefTicket || f.p.RowTargetColumn != "" || !f.p.PerRowTarget() {
		t.Fatalf("Regel-Liste nicht gespeichert: %+v / %q / %q", f.p.RowRules, f.p.RowDefault, f.p.RowTargetColumn)
	}
	put := func(nr int64, art string) {
		f.ff.put(map[string]any{"Nr": nr, "Titel": fmt.Sprintf("R%d %s", nr, f.tag), "Prio": "hoch", "Zustand": "offen", "Art": art})
	}
	put(1, "S") // Regel 1 (auch Regel 2 passt: die erste gewinnt)
	put(2, "T") // Regel 2
	put(3, "X") // keine → Vorgabe

	_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	got := map[string]string{}
	for _, pv := range prev {
		got[pv.ForeignKey] = fmt.Sprintf("%s/%d/%d", pv.Target, pv.Rule, pv.RuleGroup)
	}
	for key, w := range map[string]string{k(1): "fault/1/1", k(2): "ticket/2/1", k(3): "ticket/0/0"} {
		if got[key] != w {
			t.Errorf("Probelauf %s: %q, erwartet %q", key, got[key], w)
		}
	}
	r := f.run(RunOptions{})
	if r.New != 3 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	for key, w := range map[string]string{k(1): RefFault, k(2): RefTicket, k(3): RefTicket} {
		if l := f.link(key); l.RefType != w {
			t.Errorf("%s angelegt als %s, erwartet %s", key, l.RefType, w)
		}
	}
}

// Altprofile entscheiden nach dem Update wie vorher (Review Focus 1).
func TestInboundLegacyRuleUnchanged(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefFault, info: ruleInfo(), maps: ruleMaps()})
	ctx := context.Background()
	f.p.RowTargetColumn, f.p.RowTargetFaultValue = "IstStoerung", ""
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	if f.p.RowTargetColumn != "IstStoerung" || len(f.p.RowRules) != 0 || f.p.RowDefault != "" {
		t.Fatalf("Altangaben verändert: %+v", f.p)
	}
	var rulesNull bool
	var def string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT row_target_rules IS NULL, row_target_default FROM sync_profiles WHERE id = $1`,
		f.p.ID).Scan(&rulesNull, &def))
	if !rulesNull || def != "" {
		t.Fatalf("neue Spalten bei Altprofil gesetzt: %v %q", rulesNull, def)
	}
	put := func(nr int64, ist any) {
		f.ff.put(map[string]any{"Nr": nr, "Titel": fmt.Sprintf("L%d %s", nr, f.tag), "Prio": "hoch", "Zustand": "offen", "IstStoerung": ist})
	}
	put(1, true)
	put(2, false)
	put(3, nil)
	_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	got := map[string]string{}
	for _, pv := range prev {
		got[pv.ForeignKey] = fmt.Sprintf("%s/%d", pv.Target, pv.RuleGroup)
	}
	for key, w := range map[string]string{k(1): "fault/1", k(2): "ticket/0", k(3): "ticket/0"} {
		if got[key] != w {
			t.Errorf("Probelauf %s: %q, erwartet %q", key, got[key], w)
		}
	}
	r := f.run(RunOptions{})
	if r.New != 3 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	for key, w := range map[string]string{k(1): RefFault, k(2): RefTicket, k(3): RefTicket} {
		if l := f.link(key); l.RefType != w {
			t.Errorf("%s angelegt als %s, erwartet %s", key, l.RefType, w)
		}
	}
}

// Verlaufseinträge nennen die Art der Verknüpfung, nicht das Profilziel
// (Festlegung 14): Ticket-Profil, Zeile wird Störung, Widerspruch → Eintrag an
// der Störung mit ref_type 'fault'.
func TestHistoryNoteUsesLinkType(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket, info: ruleInfo(), maps: ruleMaps()})
	ctx := context.Background()
	f.p.RowRules = []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	f.ff.put(map[string]any{"Nr": int64(1), "Titel": "H1 " + f.tag, "Prio": "hoch", "Zustand": "offen", "Art": "S"})
	if r := f.run(RunOptions{}); r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	l := f.link(k(1))
	if l.RefType != RefFault || l.RefID == nil {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	id := *l.RefID
	// Benutzer ändert den Titel im PDH, das Fremdsystem auch: PDH gewinnt, Eintrag im Verlauf.
	tx, err := f.sf.pool.Begin(ctx)
	must(t, err)
	_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`)
	must(t, err)
	_, err = tx.Exec(ctx, `UPDATE faults SET title = $2 WHERE id = $1`, id, "Vom Benutzer "+f.tag)
	must(t, err)
	must(t, tx.Commit(ctx))
	f.ff.set(1, "Titel", "Fremd neu "+f.tag)
	if r := f.run(RunOptions{}); r.Failed != 0 {
		t.Fatalf("Lauf nach Widerspruch: %+v", r)
	}
	var types []string
	rows, err := f.sf.pool.Query(ctx, `SELECT ref_type FROM record_history WHERE ref_id = $1 AND action = 'sync'
		AND message LIKE '%nicht übernommen%'`, id)
	must(t, err)
	for rows.Next() {
		var rt string
		must(t, rows.Scan(&rt))
		types = append(types, rt)
	}
	rows.Close()
	if len(types) != 1 || types[0] != RefFault {
		t.Fatalf("Verlaufseintrag: %v, erwartet [fault]", types)
	}
}

// Migration 242: neue Zielarten, Zuordnungsliste Rüstgrund und Laufart umstellen
// sind erlaubt, unbekannte weiter nicht.
func TestMigration242Checks(t *testing.T) {
	f := newInFix(t, fixOpt{})
	ctx := context.Background()
	try := func(sql string, args ...any) error {
		tx, err := f.sf.pool.Begin(ctx)
		must(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck
		_, err = tx.Exec(ctx, sql, args...)
		return err
	}
	for _, kind := range []string{RefSetup, RefClean, RefDowntime} {
		if err := try(`INSERT INTO sync_links (profile_id, foreign_key, ref_type) VALUES ($1, 'm242', $2)`, f.p.ID, kind); err != nil {
			t.Errorf("ref_type %s: %v", kind, err)
		}
	}
	if err := try(`INSERT INTO sync_links (profile_id, foreign_key, ref_type) VALUES ($1, 'm242', 'wartung')`, f.p.ID); err == nil {
		t.Error("ref_type wartung angenommen")
	}
	if err := try(`INSERT INTO sync_map_entries (profile_id, kind, foreign_key) VALUES ($1, 'setup_reason', '7')`, f.p.ID); err != nil {
		t.Errorf("setup_reason: %v", err)
	}
	if err := try(`INSERT INTO sync_runs (profile_id, direction) VALUES ($1, 'umstellen')`, f.p.ID); err != nil {
		t.Errorf("umstellen: %v", err)
	}
	if err := try(`UPDATE sync_profiles SET row_target_default = 'x' WHERE id = $1`, f.p.ID); err == nil {
		t.Error("row_target_default x angenommen")
	}
}

// Fix-Runde 1: Eine verknüpfte Störmeldung bleibt Störmeldung, auch wenn die
// Regeln Störmeldungen nicht mehr nennen – und wird mit dem Feldsatz und dem
// Ziel der Störmeldung abgeglichen, nicht mit dem der zuletzt bearbeiteten Zeile.
func TestKeptKindOutsideRules(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket, info: ruleInfo(), maps: ruleMaps()})
	ctx := context.Background()
	f.p.RowRules = []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	put := func(nr int64, art string) {
		f.ff.put(map[string]any{"Nr": nr, "Titel": fmt.Sprintf("K%d %s", nr, f.tag), "Prio": "hoch", "Zustand": "offen", "Art": art})
	}
	put(1, "X") // Ticket
	put(2, "S") // Störmeldung
	put(3, "X") // Ticket
	if r := f.run(RunOptions{}); r.New != 3 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	fault := f.link(k(2))
	if fault.RefType != RefFault {
		t.Fatalf("Zeile 2: %+v", fault)
	}
	// Regeln ohne Störmeldung (wie über eine Vorlage möglich): nur noch Ticket.
	f.p.RowRules, f.p.RowDefault = nil, RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	for _, nr := range []int{1, 2, 3} {
		f.ff.set(int64(nr), "Prio", "niedrig")
	}
	_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	for _, pv := range prev {
		if pv.ForeignKey == k(2) && (!pv.Kept || pv.Target != RefFault || pv.Values["severity"] != "low" || pv.Values["priority"] != "") {
			t.Errorf("Probelauf Zeile 2: %+v", pv)
		}
	}
	r := f.run(RunOptions{})
	if r.Failed != 0 || r.Changed != 3 {
		t.Fatalf("Lauf nach Regeländerung: %+v", r)
	}
	after := f.link(k(2))
	if after.RefType != RefFault || after.RefID == nil || *after.RefID != *fault.RefID || after.LastError != "" {
		t.Fatalf("Verknüpfung: vorher %+v, nachher %+v", fault, after)
	}
	var sev string
	must(t, f.sf.pool.QueryRow(ctx, `SELECT severity::text FROM faults WHERE id = $1`, *after.RefID).Scan(&sev))
	if sev != "low" {
		t.Errorf("Störmeldung nicht mit ihrem Feldsatz abgeglichen: Schweregrad %q", sev)
	}
	for _, nr := range []int{1, 3} {
		if _, _, _, lvl, _ := f.rec(k(nr)); lvl != "low" {
			t.Errorf("Ticket %d: Priorität %q", nr, lvl)
		}
	}
}

// Fix-Runde 1: Eine Verknüpfung einer Art ohne eingerichtetes Ziel wird nicht
// mit einem anderen Ziel bearbeitet: Zeilenfehler, die Verknüpfung gilt NICHT
// als gelöscht.
func TestKeptKindWithoutTarget(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket, info: ruleInfo(), maps: ruleMaps()})
	ctx := context.Background()
	f.p.RowRules = []TargetRule{{Kind: RefFault, Rule: ruleIn("Art", "S")}}
	f.p.RowDefault = RefTicket
	must(t, f.s.SaveProfile(ctx, f.p, systemUser))
	f.reload()
	f.ff.put(map[string]any{"Nr": int64(1), "Titel": "W1 " + f.tag, "Prio": "hoch", "Zustand": "offen", "Art": "X"})
	f.ff.put(map[string]any{"Nr": int64(5), "Titel": "W5 " + f.tag, "Prio": "hoch", "Zustand": "offen", "Art": "X"})
	// Zeile 5 ist schon als Rüstzeit verknüpft (Ziel gibt es hier noch nicht).
	_, err := f.sf.pool.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id)
		VALUES ($1, $2, 'setup', gen_random_uuid())`, f.p.ID, k(5))
	must(t, err)
	_, prev, err := f.in.Run(ctx, f.p, f.maps, f.ff, f.d, RunOptions{Dry: true})
	must(t, err)
	seen := false
	for _, pv := range prev {
		if pv.ForeignKey == k(5) {
			seen = true
			if len(pv.Errors) != 1 || pv.Target != RefSetup || !pv.Kept {
				t.Errorf("Probelauf Zeile 5: %+v", pv)
			}
		}
	}
	if !seen {
		t.Error("Zeile 5 fehlt im Probelauf")
	}
	for i := 0; i < 2; i++ {
		r := f.run(RunOptions{})
		if r.New != map[int]int{0: 1, 1: 0}[i] || r.Failed != 1 {
			t.Fatalf("Lauf %d: %+v", i+1, r)
		}
		l := f.link(k(5))
		if l.RefType != RefSetup || l.LastError == LinkErrRecordGone || !strings.Contains(l.LastError, "Rüstzeit") {
			t.Fatalf("Lauf %d: Verknüpfung %+v", i+1, l)
		}
	}
	if n := f.count(`SELECT count(*) FROM sync_links WHERE profile_id = $1 AND foreign_key = $2`, f.p.ID, k(5)); n != 1 {
		t.Fatalf("%d Verknüpfungen für Zeile 5", n)
	}
}
