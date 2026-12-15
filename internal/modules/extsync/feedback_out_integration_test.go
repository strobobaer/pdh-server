package extsync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/ruesten"
	"pdh/internal/modules/stillstand"
	"pdh/internal/modules/tickets"
)

// Rückmeldung (0.82.109): Beenden, Wiederöffnen und Maßnahmen gegen den echten SQL
// Server des Labors (dbo.MeldungenRueck, dbo.MeldungRueckKommentare). Alles läuft in
// einer Transaktion, die am Ende zurückgerollt wird (txForeign).

var labFeedback = Feedback{Close: true, DoneColumn: "Resolved", DoneValue: "1", OpenValue: "0",
	EndColumn: "FaultEnd", ByColumn: "ResolvedBy", Actions: true,
	Only: RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "NeedsResolvement", Op: RuleTrue}}}}}}

// countForeign merkt sich die ausgeführten Befehle; onQuery kann gelesene Zeilen ändern,
// onExec einen Befehl scheitern lassen (run führt ihn aus).
type countForeign struct {
	txForeign
	log     []Stmt
	onQuery func(rows []map[string]any) ([]map[string]any, error)
	onExec  func(run func() (int64, error)) (int64, error)
}

func (c *countForeign) Query(ctx context.Context, st Stmt) ([]map[string]any, error) {
	rows, err := c.txForeign.Query(ctx, st)
	if err == nil && c.onQuery != nil {
		return c.onQuery(rows)
	}
	return rows, err
}

func (c *countForeign) Exec(ctx context.Context, st Stmt) (int64, error) {
	c.log = append(c.log, st)
	run := func() (int64, error) { return c.txForeign.Exec(ctx, st) }
	if c.onExec != nil {
		return c.onExec(run)
	}
	return run()
}

type fbOut struct {
	*fbFix
	p       *Profile
	maps    []FieldMap
	d       *recDialect
	fr      *countForeign
	out     *Outbound
	user    string
	targets map[string]Target
}

func newFbOut(t *testing.T) *fbOut {
	t.Helper()
	db := openLab(t)
	f := &fbOut{fbFix: newFbFix(t)}
	ctx := context.Background()
	ms, err := DialectFor("mssql")
	must(t, err)
	f.d = &recDialect{Dialect: ms}
	tx, err := db.BeginTx(ctx, nil)
	must(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	f.fr = &countForeign{txForeign: txForeign{db: db, tx: tx, d: f.d}}

	must(t, f.pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name)
		VALUES ('rueck-' || $1, 'rueck-' || $1 || '@example.invalid', 'x', 'Erika', 'Muster') RETURNING id::text`,
		fmt.Sprint(time.Now().UnixNano())).Scan(&f.user))
	t.Cleanup(func() {
		c := context.Background()
		for tbl, rt := range map[string]string{"tickets": "ticket", "faults": "fault", "setup_times": "setup", "downtimes": "downtime"} {
			_, _ = f.pool.Exec(c, `DELETE FROM record_history WHERE ref_type = $2 AND ref_id IN (SELECT id FROM `+tbl+` WHERE infrastructure_id = $1::uuid)`, f.infra, rt)
			_, _ = f.pool.Exec(c, `DELETE FROM `+tbl+` WHERE infrastructure_id = $1::uuid`, f.infra)
		}
		_, _ = f.pool.Exec(c, `DELETE FROM record_history WHERE created_by = $1::uuid`, f.user)
		if _, err := f.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, f.user); err != nil {
			t.Errorf("Testbenutzer bleibt stehen: %v", err)
		}
	})

	fb := labFeedback
	p := &Profile{Name: fmt.Sprintf("rueck-%d", time.Now().UnixNano()), ConnectionID: f.connID, TargetType: RefTicket,
		SourceSchema: "dbo", SourceTable: "MeldungenRueck", KeyColumns: []string{"Nr"}, TimeZone: "UTC",
		ChangeColumn: "RV", ChangeKind: changeKindRowVersion, Feedback: &fb,
		CommentTable: &CommentTable{Schema: "dbo", Table: "MeldungRueckKommentare", FKColumn: "MeldungNr",
			TextColumn: "Text", AuthorColumn: "Verfasser", TimeColumn: "Zeit", ResolvingColumn: "IsResolvingComment"}}
	must(t, f.s.SaveProfile(ctx, p, systemUser))
	must(t, f.s.ReplaceMaps(ctx, p.ID, []FieldMap{
		{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn, Position: 0},
		{ForeignColumn: "Resolved", PDHField: "status", Direction: DirIn, Position: 1, Translate: map[string]string{"1": "resolved", "0": "open"}},
		{ForeignColumn: "FaultEnd", PDHField: "closed_at", Direction: DirIn, Position: 2},
	}))
	f.reload(p.ID)
	f.targets = map[string]Target{
		RefTicket:   NewTicketTarget(f.pool, tickets.NewService(tickets.NewRepository(f.pool))),
		RefFault:    NewFaultTarget(f.pool, faults.NewService(faults.NewRepository(f.pool), nil)),
		RefSetup:    NewSetupTarget(f.pool, ruesten.NewStore(f.pool), RefSetup),
		RefClean:    NewSetupTarget(f.pool, ruesten.NewStore(f.pool), RefClean),
		RefDowntime: NewDowntimeTarget(f.pool, stillstand.NewStore(f.pool)),
	}
	f.out = &Outbound{Store: f.s, Targets: f.targets, SystemUser: systemUser, Location: time.UTC,
		UserName: func(ctx context.Context, id string) string {
			var n string
			_ = f.pool.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = NULLIF($1, '')::uuid`, id).Scan(&n)
			return n
		}}
	t.Cleanup(func() {
		for _, st := range f.fr.log {
			if !f.d.wasProduced(st) || !strings.HasPrefix(st.SQL, "UPDATE TOP (1) [dbo].[MeldungenRueck] SET ") &&
				!strings.HasPrefix(st.SQL, "INSERT INTO [dbo].[MeldungRueckKommentare] (") {
				t.Errorf("Befehl %s", st.SQL)
			}
		}
	})
	return f
}

func (f *fbOut) reload(id string) {
	f.t.Helper()
	var err error
	f.p, err = f.s.GetProfile(context.Background(), id)
	must(f.t, err)
	f.maps, err = f.s.ListMaps(context.Background(), id)
	must(f.t, err)
}

// feedback ändert die Angaben des Schritts „Rückmeldung“.
func (f *fbOut) feedback(change func(*Feedback)) {
	f.t.Helper()
	change(f.p.Feedback)
	must(f.t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	f.reload(f.p.ID)
}

// linked legt einen offenen Vorgang an und verknüpft ihn mit der Meldung nr.
func (f *fbOut) linked(k fbKind, nr int) string {
	f.t.Helper()
	id := f.record(k)
	_, err := f.pool.Exec(context.Background(), `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1, $2, $3, $4)`,
		f.p.ID, EncodeKey([]string{fmt.Sprint(nr)}), k.ref, id)
	must(f.t, err)
	return id
}

func (f *fbOut) linkOf(id string) *Link {
	f.t.Helper()
	var lid string
	must(f.t, f.pool.QueryRow(context.Background(), `SELECT id::text FROM sync_links WHERE profile_id = $1 AND ref_id = $2::uuid`, f.p.ID, id).Scan(&lid))
	l, err := f.s.LinkByID(context.Background(), lid)
	must(f.t, err)
	return l
}

// finish beendet den Vorgang wie eine Person – über die Dienste, samt Verlauf.
func (f *fbOut) finish(k fbKind, id, text string) {
	f.t.Helper()
	ctx := context.Background()
	switch k.ref {
	case RefTicket:
		must(f.t, tickets.NewService(tickets.NewRepository(f.pool)).QuickResolve(ctx, id, text, "", f.user, false))
	case RefFault:
		must(f.t, faults.NewService(faults.NewRepository(f.pool), nil).QuickResolve(ctx, id, text, "", f.user, false))
	case RefSetup, RefClean:
		must(f.t, ruesten.NewStore(f.pool).Finish(ctx, id, f.user, text))
	case RefDowntime:
		must(f.t, stillstand.NewStore(f.pool).Finish(ctx, f.infra, f.user))
	}
}

// drain arbeitet die Warteliste ab wie der Läufer (je Verknüpfung immer der älteste
// offene Eintrag), bis sie leer ist oder ein Eintrag scheitert.
func (f *fbOut) drain(allowWrite bool) error {
	f.t.Helper()
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		var it OutboxItem
		rows, err := f.pool.Query(ctx, `SELECT o.id, o.link_id::text, o.kind, o.payload, o.attempts, o.last_error FROM sync_outbox o
			JOIN sync_links l ON l.id = o.link_id WHERE l.profile_id = $1 AND o.done_at IS NULL ORDER BY o.id LIMIT 1`, f.p.ID)
		must(f.t, err)
		found := rows.Next()
		if found {
			must(f.t, rows.Scan(&it.ID, &it.LinkID, &it.Kind, &it.Payload, &it.Attempts, &it.LastError))
		}
		rows.Close()
		if !found {
			return nil
		}
		l, err := f.s.LinkByID(ctx, it.LinkID)
		must(f.t, err)
		res, err := f.out.Process(ctx, it, l, f.p, f.maps, f.fr, f.d, allowWrite)
		if err != nil {
			must(f.t, f.s.OutboxFailed(ctx, it.ID, err.Error(), 0))
			return err
		}
		if !res.Done {
			f.t.Fatalf("Eintrag %s: %+v ohne Fehler und nicht erledigt", it.Kind, res)
		}
		must(f.t, f.s.OutboxDoneNote(ctx, it.ID, res.Note))
	}
	f.t.Fatal("die Warteliste wird nicht leer")
	return nil
}

func (f *fbOut) sent(allowWrite bool) {
	f.t.Helper()
	must(f.t, f.drain(allowWrite))
}

// rueck ist die Fremdzeile in Textform: Resolved, ResolvedBy, FaultEnd ("-" = NULL).
func (f *fbOut) rueck(nr int) [3]string {
	f.t.Helper()
	var done bool
	var by sql.NullString
	var end sql.NullTime
	must(f.t, f.fr.tx.QueryRowContext(context.Background(), `SELECT Resolved, ResolvedBy, FaultEnd FROM dbo.MeldungenRueck WHERE Nr = @p1`, nr).Scan(&done, &by, &end))
	out := [3]string{"0", "-", "-"}
	if done {
		out[0] = "1"
	}
	if by.Valid {
		out[1] = by.String
	}
	if end.Valid {
		out[2] = end.Time.Format("2006-01-02 15:04:05")
	}
	return out
}

func (f *fbOut) wantRow(nr int, what string, want [3]string) {
	f.t.Helper()
	if got := f.rueck(nr); got != want {
		f.t.Errorf("%s: Meldung %d = %v, erwartet %v", what, nr, got, want)
	}
}

// comments: Kommentare der Meldung als „Lösung|Verfasser|Text“.
func (f *fbOut) comments(nr int) []string {
	f.t.Helper()
	rows, err := f.fr.tx.QueryContext(context.Background(), `SELECT IsResolvingComment, Verfasser, Text FROM dbo.MeldungRueckKommentare WHERE MeldungNr = @p1 ORDER BY Id`, nr)
	must(f.t, err)
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var b bool
		var by, text string
		must(f.t, rows.Scan(&b, &by, &text))
		out = append(out, fmt.Sprintf("%t|%s|%s", b, by, text))
	}
	must(f.t, rows.Err())
	return out
}

// entryTime ist der Zeitpunkt im Kopf eines Eintrags der Lösung; die Erwartungen schreiben
// dafür „{Zeit}“.
var entryTime = regexp.MustCompile(`\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}`)

func (f *fbOut) wantComments(nr int, what string, want ...string) {
	f.t.Helper()
	got := f.comments(nr)
	for i := range got {
		got[i] = entryTime.ReplaceAllString(got[i], "{Zeit}")
	}
	if !reflect.DeepEqual(got, append([]string{}, want...)) {
		f.t.Errorf("%s: Kommentare der Meldung %d = %q, erwartet %q", what, nr, got, want)
	}
}

// others: Prüfsumme aller übrigen Meldungen.
func (f *fbOut) others(nr int) (sum int64) {
	f.t.Helper()
	must(f.t, f.fr.tx.QueryRowContext(context.Background(), `SELECT CHECKSUM_AGG(BINARY_CHECKSUM(*)) FROM dbo.MeldungenRueck WHERE Nr <> @p1`, nr).Scan(&sum))
	return
}

// endOf ist das Ende des Vorgangs, wie es in datetime2(0) steht.
func (f *fbOut) endOf(k fbKind, id string) string {
	f.t.Helper()
	col := "ended_at"
	if k.actionTable != "" {
		col = "resolved_at"
	}
	var at time.Time
	must(f.t, f.pool.QueryRow(context.Background(), `SELECT `+col+` FROM `+k.table+` WHERE id = $1::uuid`, id).Scan(&at))
	return at.UTC().Truncate(time.Second).Format("2006-01-02 15:04:05")
}

func (f *fbOut) phase(id string) string {
	f.t.Helper()
	if st := f.linkOf(id).CloseState; st != nil {
		return st.Phase
	}
	return ""
}

func (f *fbOut) act(k fbKind, id, text string) {
	f.t.Helper()
	_, err := f.pool.Exec(context.Background(), `INSERT INTO `+k.actionTable+` (`+k.actionFK+`, description, created_by) VALUES ($1::uuid, $2, $3::uuid)`, id, text, f.user)
	must(f.t, err)
}

// ── Beenden ──────────────────────────────────────────────────────────────

func TestFeedbackCloseLab(t *testing.T) {
	f := newFbOut(t)
	for i, k := range fbKinds {
		nr := i + 1
		id := f.linked(k, nr)
		before := f.others(nr)
		text, want := "Motor getauscht", "true|Erika Muster|Motor getauscht"
		if k.ref == RefDowntime { // hat beim Beenden keinen Text
			text, want = "", "true|Erika Muster|Im PDH erledigt"
		}
		f.finish(k, id, text)
		f.sent(true)
		f.wantRow(nr, k.ref, [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.wantComments(nr, k.ref, want)
		if after := f.others(nr); after != before {
			t.Errorf("%s: andere Meldungen geändert", k.ref)
		}
		l := f.linkOf(id)
		if st := l.CloseState; st == nil || st.Phase != "written" || !st.EndOwn || st.Values["Resolved"] != "1" ||
			st.Values["ResolvedBy"] != "Erika Muster" || len(st.Values) != 3 {
			t.Errorf("%s: Stand %+v", k.ref, st)
		}
		wantWritten := map[string]string{"closed_at": strings.Replace(f.endOf(k, id), " ", "T", 1) + "Z"}
		if k.actionTable != "" { // nur Ticket und Störung haben einen Status
			wantWritten["status"] = "resolved"
		}
		if !reflect.DeepEqual(l.WrittenValues, wantWritten) {
			t.Errorf("%s: geschriebene Werte %v, erwartet %v", k.ref, l.WrittenValues, wantWritten)
		}
		if !reflect.DeepEqual(l.SeenValues, wantWritten) { // die Fremdzeile sagt jetzt dasselbe
			t.Errorf("%s: gesehene Werte %v, erwartet %v", k.ref, l.SeenValues, wantWritten)
		}
	}
	if n := len(f.fr.log); n != 10 {
		t.Errorf("%d Befehle, erwartet je Art eine Änderung und einen Kommentar", n)
	}
}

// Wer beendet hat: Person, Kürzel ohne Benutzerkonto, niemand.
func TestFeedbackClosePerson(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	ticket, setup, down := fbKinds[0], fbKinds[2], fbKinds[4]

	// Ticket ohne Verlauf (verknüpfter Vorgang zog mit): „PDH“. Ein früherer Verlauf
	// zählt nicht, und das leere Ende ist die Zeit der Erledigung im PDH.
	id := f.linked(ticket, 1)
	_, err := f.pool.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, created_at)
		VALUES ('ticket', $1::uuid, 'updated', 'status', 'resolved', $2::uuid, now() - interval '1 minute')`, id, f.user)
	must(t, err)
	f.set(ticket, id, ticket.closeSet)
	f.sent(true)
	f.wantRow(1, "ohne Verlauf", [3]string{"1", "PDH", f.endOf(ticket, id)})
	f.wantComments(1, "ohne Verlauf", "true|PDH|Im PDH erledigt")

	// Kürzel am Terminal, kein Benutzerkonto.
	id = f.linked(setup, 2)
	f.set(setup, id, setup.closeSet+`, operator_name = 'MS', updated_by = NULL`)
	f.sent(true)
	f.wantRow(2, "Kürzel Rüstzeit", [3]string{"1", "MS", f.endOf(setup, id)})
	f.wantComments(2, "Kürzel Rüstzeit", "true|MS|Im PDH erledigt")
	id = f.linked(down, 3)
	f.set(down, id, down.closeSet+`, actor_name = 'HU', note = 'Riemen gerissen'`)
	f.sent(true)
	f.wantRow(3, "Kürzel Stillstand", [3]string{"1", "HU", f.endOf(down, id)})
	f.wantComments(3, "Kürzel Stillstand", "true|HU|Riemen gerissen")

	// Der Abgleich ändert die Rüstzeit, nachdem eine Person sie beendet hat und bevor die
	// Rückmeldung draußen ist: Die Person bleibt.
	id = f.linked(setup, 4)
	f.finish(setup, id, "Werkzeug gewechselt")
	f.set(setup, id, `updated_by = '`+systemUser+`'`)
	f.sent(true)
	f.wantRow(4, "vom Abgleich geändert", [3]string{"1", "Erika Muster", f.endOf(setup, id)})

	// Eine andere Person ändert die Rüstzeit danach; ebenso beim Kürzel ohne Benutzerkonto.
	var other string
	must(t, f.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE id <> $1::uuid AND id <> $2::uuid ORDER BY id LIMIT 1`, f.user, systemUser).Scan(&other))
	for i, k := range []fbKind{setup, fbKinds[3]} {
		id = f.linked(k, 8+i)
		f.finish(k, id, "Werkzeug gewechselt")
		f.set(k, id, `updated_by = '`+other+`'`)
		f.sent(true)
		if by := f.rueck(8 + i)[1]; by != "Erika Muster" {
			t.Errorf("%s später geändert: beendet von %q", k.ref, by)
		}
	}
	id = f.linked(setup, 10)
	f.set(setup, id, `operator_name = 'MS'`)
	must(t, ruesten.NewStore(f.pool).Finish(ctx, id, "", ""))
	f.set(setup, id, `updated_by = '`+other+`'`)
	f.sent(true)
	if by := f.rueck(10)[1]; by != "MS" {
		t.Errorf("Kürzel, später geändert: beendet von %q", by)
	}

	// Der Vermerk importierter Rüstzeiten ist Titel und Beschreibung der Meldung, keine Lösung.
	id = f.linked(setup, 5)
	_, err = f.pool.Exec(ctx, `UPDATE sync_links SET seen_values = '{"title":"Rüsten  5","description":"Form 12"}' WHERE ref_id = $1::uuid`, id)
	must(t, err)
	f.set(setup, id, `note = E'Rüsten 5\nForm 12'`)
	f.finish(setup, id, "")
	f.sent(true)
	f.wantComments(5, "Vermerk aus dem Fremdsystem", "true|Erika Muster|Im PDH erledigt")
}

// Gelöst, dann geschlossen: Beendet hat, wer gelöst hat – auch wenn der Abgleich schließt.
// Nach dem Wiederöffnen zählt der neue Abschluss.
func TestFeedbackCloseFirstPerson(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	var other string
	must(t, f.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE id <> $1::uuid AND id <> $2::uuid ORDER BY id LIMIT 1`, f.user, systemUser).Scan(&other))
	history := func(k fbKind, id, status, user string) {
		t.Helper()
		_, err := f.pool.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by) VALUES ($1, $2::uuid, 'status', 'status', $3, $4::uuid)`,
			k.ref, id, status, user)
		must(t, err)
	}
	for i, k := range fbKinds[:2] {
		for j, by := range []string{other, systemUser} {
			nr := 1 + 2*i + j
			id := f.linked(k, nr)
			f.finish(k, id, "Motor getauscht")
			f.set(k, id, `status = 'closed'`)
			history(k, id, "closed", by)
			f.sent(true)
			f.wantRow(nr, "gelöst, dann geschlossen", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		}
	}
	k := fbKinds[0]
	id := f.linked(k, 5)
	f.set(k, id, k.closeSet)
	history(k, id, "resolved", other)
	f.set(k, id, k.reopenSet)
	history(k, id, "open", other)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.wantRow(5, "wieder geöffnet und neu beendet", [3]string{"1", "Erika Muster", f.endOf(k, id)})
}

func TestFeedbackCloseGuards(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	ticket, setup := fbKinds[0], fbKinds[2]
	untouched := func(what string) {
		t.Helper()
		if len(f.fr.log) != 0 {
			t.Errorf("%s: Befehle %+v", what, f.fr.log)
			f.fr.log = nil
		}
	}

	id := f.linked(ticket, 6)
	f.finish(ticket, id, "Motor getauscht")
	f.sent(true)
	untouched("Bedingung trifft nicht zu")
	if p := f.phase(id); p != "" {
		t.Errorf("Bedingung trifft nicht zu: Stand %q", p)
	}

	id = f.linked(ticket, 7)
	f.finish(ticket, id, "Motor getauscht")
	f.sent(true)
	untouched("dort schon beendet")
	f.wantRow(7, "dort schon beendet", [3]string{"1", "Huber", "2026-11-20 08:00:00"})

	id = f.linked(ticket, 999)
	f.finish(ticket, id, "Motor getauscht")
	f.sent(true)
	untouched("Zeile verschwunden")
	if e := f.linkOf(id).LastError; e != LinkErrForeignGone {
		t.Errorf("Zeile verschwunden: Fehler %q", e)
	}

	// Der Abgleich beendet selbst (QuickResolve läuft ohne pdh.sync_origin).
	id = f.linked(ticket, 1)
	must(t, f.targets[RefTicket].Apply(ctx, id, map[string]string{"status": "resolved", "resolution": "Erledigt im Fremdsystem"}, nil, systemUser))
	f.want(id, "Abgleich beendet", KindClose)
	f.sent(true)
	untouched("Abgleich beendet")

	// Von der Überwachung auf „Störung“ gestellt: kein Eintrag; auch ein vorhandener bleibt ohne Wirkung.
	id = f.linked(setup, 2)
	f.set(setup, id, `status = 'fault', ended_at = now()`)
	f.want(id, "Überwachung")
	must(t, f.s.Enqueue(ctx, f.linkOf(id).ID, KindClose, map[string]any{}))
	f.sent(true)
	untouched("Überwachung")

	// Vor dem ersten Versuch wieder geöffnet, dann der Schritt ausgeschaltet.
	id = f.linked(ticket, 3)
	f.finish(ticket, id, "Motor getauscht")
	f.set(ticket, id, ticket.reopenSet)
	f.sent(true)
	untouched("wieder geöffnet")
	f.finish(ticket, id, "Motor getauscht")
	f.feedback(func(fb *Feedback) { fb.Close = false })
	f.sent(true)
	untouched("ausgeschaltet")
	f.feedback(func(fb *Feedback) { fb.Close = true })

	// „Schreiben erlaubt“ aus: wartet und geht nach dem Einschalten hinaus.
	id = f.linked(ticket, 4)
	f.finish(ticket, id, "Motor getauscht")
	if err := f.drain(false); !errors.Is(err, ErrWriteNotAllowed) {
		t.Errorf("Schreiben nicht erlaubt: %v", err)
	}
	untouched("Schreiben nicht erlaubt")
	f.sent(true)
	f.wantRow(4, "nach dem Einschalten", [3]string{"1", "Erika Muster", f.endOf(ticket, id)})
	f.wantComments(4, "nach dem Einschalten", "true|Erika Muster|Motor getauscht")

	// Ohne Kommentartabelle: beendet, ohne Lösungskommentar.
	f.p.CommentTable = nil
	id = f.linked(ticket, 5)
	f.finish(ticket, id, "Motor getauscht")
	f.sent(true)
	f.wantRow(5, "ohne Kommentartabelle", [3]string{"1", "Erika Muster", f.endOf(ticket, id)})
	f.wantComments(5, "ohne Kommentartabelle")
}

// ── Abbruch ──────────────────────────────────────────────────────────────

func TestFeedbackCrashAfterWrite(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[1]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	crash := errors.New("Absturz")
	f.out.testHook = func(step string) error {
		if step == "written" {
			return crash
		}
		return nil
	}
	if err := f.drain(true); !errors.Is(err, crash) {
		t.Fatalf("erster Versuch: %v", err)
	}
	if p := f.phase(id); p != "sending" {
		t.Errorf("nach dem Abbruch: Stand %q", p)
	}
	f.wantRow(1, "nach dem Abbruch", [3]string{"1", "Erika Muster", f.endOf(k, id)})
	f.wantComments(1, "nach dem Abbruch")
	f.out.testHook = nil
	f.sent(true)
	f.wantRow(1, "zweiter Versuch", [3]string{"1", "Erika Muster", f.endOf(k, id)})
	f.wantComments(1, "zweiter Versuch", "true|Erika Muster|Motor getauscht")
	if st := f.linkOf(id).CloseState; st == nil || st.Phase != "written" || !st.EndOwn || len(st.Values) != 3 {
		t.Errorf("zweiter Versuch: Stand %+v", st)
	}

	// Abbruch nach dem Merken, vor dem Erledigen: Der dritte Versuch tut nichts mehr.
	_, err := f.pool.Exec(context.Background(), `UPDATE sync_outbox SET done_at = NULL WHERE kind = 'close' AND link_id = $1::uuid`, f.linkOf(id).ID)
	must(t, err)
	f.sent(true)
	f.wantComments(1, "dritter Versuch", "true|Erika Muster|Motor getauscht")
	st := *f.linkOf(id).CloseState
	must(t, f.s.FinishClose(context.Background(), f.linkOf(id).ID, st, nil, nil, &CommentPayload{Text: &crashText}))
	f.want(id, "FinishClose wiederholt", KindClose, KindComment)

	// Abbruch, dann im PDH wieder geöffnet: das halb Gemeldete wird zurückgenommen.
	id = f.linked(k, 2)
	f.finish(k, id, "Motor getauscht")
	f.out.testHook = func(string) error { return crash }
	_ = f.drain(true)
	f.out.testHook = nil
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(2, "Abbruch und wieder geöffnet", [3]string{"0", "-", "-"})
	f.wantComments(2, "Abbruch und wieder geöffnet")
}

var crashText = "doppelt"

// Lehnt der Server die Änderung ab, ist nichts geschrieben: kein Stand bleibt stehen.
func TestFeedbackCloseRejected(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[0]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	rej := &rejectForeign{countForeign: f.fr}
	l := f.linkOf(id)
	it := OutboxItem{LinkID: l.ID, Kind: KindClose}
	must(t, f.pool.QueryRow(context.Background(), `SELECT id, payload FROM sync_outbox WHERE link_id = $1 AND kind = 'close'`, l.ID).Scan(&it.ID, &it.Payload))
	if _, err := f.out.Process(context.Background(), it, l, f.p, f.maps, rej, f.d, true); err == nil || !strings.Contains(err.Error(), "abgelehnt") {
		t.Fatalf("abgelehnter Befehl: %v", err)
	}
	if p := f.phase(id); p != "" {
		t.Errorf("Stand %q nach sicherer Ablehnung", p)
	}
	f.sent(true)
	f.wantRow(1, "nächster Versuch", [3]string{"1", "Erika Muster", f.endOf(k, id)})

	// Lässt sich dann auch der Stand nicht zurücksetzen (Verknüpfung weg), nennt der Fehler beides.
	id = f.linked(k, 2)
	f.finish(k, id, "Motor getauscht")
	l = f.linkOf(id)
	must(t, f.pool.QueryRow(context.Background(), `SELECT id, link_id::text, payload FROM sync_outbox WHERE link_id = $1 AND kind = 'close'`, l.ID).Scan(&it.ID, &it.LinkID, &it.Payload))
	f.fr.onExec = func(func() (int64, error)) (int64, error) {
		_, err := f.pool.Exec(context.Background(), `DELETE FROM sync_links WHERE id = $1::uuid`, l.ID)
		must(t, err)
		return 0, errors.New("abgelehnt")
	}
	_, err := f.out.Process(context.Background(), it, l, f.p, f.maps, f.fr, f.d, true)
	if err == nil || !strings.Contains(err.Error(), "abgelehnt") || !strings.Contains(err.Error(), "rückmeldung zurücksetzen") {
		t.Errorf("Stand nicht zurückgesetzt: %v", err)
	}
}

// Ungewisser Ausgang (Zeitgrenze) und Abbruch zwischen dem Merken und dem Befehl: „sending“
// bleibt stehen, der nächste Versuch sieht nach – ein Beenden, ein Lösungskommentar.
func TestFeedbackCloseUncertain(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[1]
	for i, c := range []struct {
		what string
		exec func(run func() (int64, error)) (int64, error)
		cmds int // Befehle insgesamt: Änderungen und ein Kommentar
	}{
		{"Zeitgrenze, angekommen", func(run func() (int64, error)) (int64, error) {
			if n, err := run(); err != nil || n != 1 {
				t.Errorf("Änderung: %d, %v", n, err)
			}
			return 0, context.DeadlineExceeded
		}, 2},
		{"Zeitgrenze, nicht angekommen", func(func() (int64, error)) (int64, error) { return 0, context.DeadlineExceeded }, 3},
		{"Abbruch vor dem Befehl", func(func() (int64, error)) (int64, error) { panic("Absturz") }, 3},
	} {
		nr := i + 1
		id := f.linked(k, nr)
		f.act(k, id, "Motor getauscht")
		f.finish(k, id, "Motor getauscht")
		before := len(f.fr.log)
		f.fr.onExec = c.exec
		if err := f.drain(true); err == nil {
			t.Errorf("%s: erster Versuch ohne Fehler", c.what)
		}
		f.fr.onExec = nil
		if st := f.linkOf(id).CloseState; st == nil || st.Phase != closeSending || len(st.Values) != 3 {
			t.Errorf("%s: Stand %+v", c.what, st)
		}
		f.wantComments(nr, c.what+", erster Versuch")
		f.sent(true)
		f.wantRow(nr, c.what, [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.wantComments(nr, c.what, "true|Erika Muster|Motor getauscht")
		if p := f.phase(id); p != closeWritten {
			t.Errorf("%s: Stand %q", c.what, p)
		}
		if n := len(f.fr.log) - before; n != c.cmds {
			t.Errorf("%s: %d Befehle, erwartet %d", c.what, n, c.cmds)
		}
	}
}

// Ein zweiter Lauf mit veraltetem Stand darf ein festgehaltenes Beenden nicht überschreiben.
func TestFeedbackCloseStaleLink(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	k := fbKinds[0]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	stale := f.linkOf(id)
	it := OutboxItem{LinkID: stale.ID, Kind: KindClose}
	must(t, f.pool.QueryRow(ctx, `SELECT id, payload FROM sync_outbox WHERE link_id = $1 AND kind = 'close'`, stale.ID).Scan(&it.ID, &it.Payload))
	f.sent(true)
	want := f.linkOf(id).CloseState
	_, err := f.fr.tx.ExecContext(ctx, `UPDATE dbo.MeldungenRueck SET Resolved = 0, ResolvedBy = NULL, FaultEnd = NULL WHERE Nr = 1`)
	must(t, err)
	n := len(f.fr.log)
	if res, err := f.out.Process(ctx, it, stale, f.p, f.maps, f.fr, f.d, true); err != nil || !res.Done {
		t.Errorf("veralteter Stand: %+v, %v", res, err)
	}
	if got := f.linkOf(id).CloseState; len(f.fr.log) != n || !reflect.DeepEqual(got, want) {
		t.Errorf("veralteter Stand: %d neue Befehle, Stand %+v, erwartet %+v", len(f.fr.log)-n, got, want)
	}
}

// Eine Spalte ohne Unicode gibt den Namen verändert zurück: Gemerkt wird, was dort steht,
// sonst ließe sich das Beenden später nicht zurücknehmen. Scheitert das Zurücklesen, gilt
// das Beenden trotzdem.
func TestFeedbackReadBack(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[0]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	// So legt eine Spalte ohne Unicode den Namen ab (die Laborspalte hat Unicode): Die Zeile
	// trägt danach wirklich, was zurückgelesen wird – das Wiederöffnen schreibt bedingt.
	f.fr.onExec = func(run func() (int64, error)) (int64, error) {
		f.fr.onExec = nil
		n, err := run()
		_, uerr := f.fr.tx.ExecContext(context.Background(), `UPDATE dbo.MeldungenRueck SET ResolvedBy = N'Erika M?ster' WHERE Nr = 1`)
		must(t, uerr)
		return n, err
	}
	f.sent(true)
	if st := f.linkOf(id).CloseState; st == nil || st.Values["ResolvedBy"] != "Erika M?ster" {
		t.Errorf("Stand %+v", st)
	}
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(1, "wieder geöffnet", [3]string{"0", "-", "-"})

	id = f.linked(k, 2)
	f.finish(k, id, "Motor getauscht")
	f.fr.onQuery = func(rows []map[string]any) ([]map[string]any, error) {
		if len(rows) > 0 && rows[0]["Resolved"] == true {
			return nil, errors.New("Verbindung weg")
		}
		return rows, nil
	}
	f.sent(true)
	f.fr.onQuery = nil
	l := f.linkOf(id)
	if st := l.CloseState; st == nil || st.Phase != closeWritten || st.Values["ResolvedBy"] != "Erika Muster" || l.WrittenValues["status"] != "resolved" {
		t.Errorf("Zurücklesen scheitert: Stand %+v, %v", st, l.WrittenValues)
	}
	f.wantComments(2, "Zurücklesen scheitert", "true|Erika Muster|Motor getauscht")
}

// Öffnet jemand die Meldung im Fremdsystem zwischen dem Schreiben und dem Zurücklesen, sind
// seine Angaben keine eigenen: Das Wiederöffnen lässt sie stehen, und der nächste Lauf
// erkennt sie als fremde Änderung.
func TestFeedbackReadBackForeignChange(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[0]
	id := f.linked(k, 1)
	f.finish(k, id, "Motor getauscht")
	end := f.endOf(k, id)
	f.fr.onExec = func(run func() (int64, error)) (int64, error) {
		n, err := run()
		f.fr.onExec = nil
		_, uerr := f.fr.tx.ExecContext(context.Background(), `UPDATE dbo.MeldungenRueck SET Resolved = 0, ResolvedBy = N'Huber' WHERE Nr = 1`)
		must(t, uerr)
		return n, err
	}
	f.sent(true)
	l := f.linkOf(id)
	if st := l.CloseState; st == nil || st.Values["Resolved"] != "1" || st.Values["ResolvedBy"] != "Erika Muster" {
		t.Errorf("Stand %+v", st)
	}
	if l.WrittenValues["status"] != "resolved" {
		t.Errorf("geschriebene Werte %v", l.WrittenValues)
	}
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(1, "wieder geöffnet", [3]string{"0", "Huber", end})
}

type rejectForeign struct{ *countForeign }

func (rejectForeign) Exec(context.Context, Stmt) (int64, error) {
	return 0, errors.New("abgelehnt")
}

// ── Wiederöffnen ─────────────────────────────────────────────────────────

// Beenden, wieder öffnen, erneut beenden: Der Lösungskommentar trägt den ganzen
// Lösungsverlauf des Vorgangs (Ticket und Störung); Rüstzeit und Ordnung & Sauberkeit haben
// nur den Vermerk, den das erneute Beenden ersetzt.
func TestFeedbackCloseReopenClose(t *testing.T) {
	f := newFbOut(t)
	for i, k := range []fbKind{fbKinds[0], fbKinds[3]} {
		last := "true|Erika Muster|Motor getauscht"
		if k.actionTable != "" {
			last = "true|Erika Muster|Erster Anlauf\n\n{Zeit} Erika Muster: Motor getauscht"
		}
		// Alle drei Übergänge vor dem ersten Versuch.
		nr := 1 + i
		id := f.linked(k, nr)
		f.finish(k, id, "Erster Anlauf")
		f.set(k, id, k.reopenSet)
		f.finish(k, id, "Motor getauscht")
		f.want(id, "drei Übergänge", KindClose, KindReopen, KindClose)
		f.sent(true)
		f.wantRow(nr, "ohne Versand dazwischen", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.wantComments(nr, "ohne Versand dazwischen", last)
		if p := f.phase(id); p != "written" {
			t.Errorf("%s: Stand %q", k.ref, p)
		}

		// Dieselbe Folge mit Versand dazwischen.
		nr = 3 + i
		id = f.linked(k, nr)
		f.finish(k, id, "Erster Anlauf")
		f.sent(true)
		f.set(k, id, k.reopenSet)
		f.sent(true)
		f.wantRow(nr, "wieder geöffnet", [3]string{"0", "-", "-"})
		if p := f.phase(id); p != "" {
			t.Errorf("%s: Stand nach dem Wiederöffnen %q", k.ref, p)
		}
		f.finish(k, id, "Motor getauscht")
		f.sent(true)
		f.wantRow(nr, "mit Versand dazwischen", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.wantComments(nr, "mit Versand dazwischen", "true|Erika Muster|Erster Anlauf", last)
	}
}

func TestFeedbackReopenLab(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	for i, k := range fbKinds {
		nr := i + 1
		id := f.linked(k, nr)
		before := f.others(nr)
		f.finish(k, id, "Motor getauscht")
		f.sent(true)
		f.set(k, id, k.reopenSet)
		f.sent(true)
		f.wantRow(nr, k.ref, [3]string{"0", "-", "-"})
		if f.others(nr) != before {
			t.Errorf("%s: andere Meldungen geändert", k.ref)
		}
		if p := f.phase(id); p != "" {
			t.Errorf("%s: Stand %q", k.ref, p)
		}
	}

	// Das Ende stand schon dort: es bleibt beim Beenden und beim Wiederöffnen.
	k := fbKinds[1]
	id := f.linked(k, 8)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.wantRow(8, "Ende stand schon", [3]string{"1", "Erika Muster", "2026-11-20 09:00:00"})
	if st := f.linkOf(id).CloseState; st == nil || st.EndOwn {
		t.Errorf("Ende stand schon: Stand %+v", st)
	}
	if w := f.linkOf(id).WrittenValues; !reflect.DeepEqual(w, map[string]string{"status": "resolved"}) {
		t.Errorf("Ende stand schon: geschriebene Werte %v", w)
	}
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(8, "Ende stand schon, wieder offen", [3]string{"0", "-", "2026-11-20 09:00:00"})

	// Im Fremdsystem hat inzwischen jemand weitergearbeitet: unberührt.
	id = f.linked(k, 9)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	end := f.endOf(k, id)
	_, err := f.fr.tx.ExecContext(ctx, `UPDATE dbo.MeldungenRueck SET ResolvedBy = N'Huber' WHERE Nr = 9`)
	must(t, err)
	n := len(f.fr.log)
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(9, "dort geändert", [3]string{"1", "Huber", end})
	if len(f.fr.log) != n || f.phase(id) != "" {
		t.Errorf("dort geändert: %d neue Befehle, Stand %q", len(f.fr.log)-n, f.phase(id))
	}

	// Nie zurückgemeldet (vor dem Einschalten erledigt): nichts zu tun.
	id = f.linked(k, 7)
	must(t, f.s.Enqueue(ctx, f.linkOf(id).ID, KindReopen, map[string]any{}))
	f.sent(true)
	f.wantRow(7, "nie zurückgemeldet", [3]string{"1", "Huber", "2026-11-20 08:00:00"})

	// Abbruch nach dem Schreiben: der zweite Versuch findet die Zeile schon offen.
	id = f.linked(k, 10)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.set(k, id, k.reopenSet)
	f.out.testHook = func(string) error { return errors.New("Absturz") }
	if f.drain(true) == nil {
		t.Error("Abbruch beim Wiederöffnen ohne Fehler")
	}
	f.out.testHook = nil
	f.sent(true)
	f.wantRow(10, "Abbruch beim Wiederöffnen", [3]string{"0", "-", "-"})
	if p := f.phase(id); p != "" {
		t.Errorf("Abbruch beim Wiederöffnen: Stand %q", p)
	}

	// Schritt zwischen Beenden und Wiederöffnen geändert: Fehler, keine halbe Rücknahme.
	id = f.linked(k, 6)
	_, err = f.fr.tx.ExecContext(ctx, `UPDATE dbo.MeldungenRueck SET NeedsResolvement = 1 WHERE Nr = 6`)
	must(t, err)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	want := f.rueck(6)
	f.feedback(func(fb *Feedback) { fb.ByColumn = "" })
	f.set(k, id, k.reopenSet)
	if err := f.drain(true); err == nil || !strings.Contains(err.Error(), "ResolvedBy") {
		t.Errorf("geänderte Einrichtung: %v", err)
	}
	f.wantRow(6, "geänderte Einrichtung", want)
}

// ── Maßnahmen ────────────────────────────────────────────────────────────

func TestFeedbackActions(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[1]

	// Der Assistent speichert zuerst die Maßnahme, dann den Abschluss mit demselben Text.
	id := f.linked(k, 1)
	f.act(k, id, "Motor getauscht\n\nBeteiligt: Anna")
	f.finish(k, id, "Motor getauscht")
	f.want(id, "Assistent", KindComment, KindClose)
	f.sent(true)
	f.wantComments(1, "gleiche Maßnahme und Lösung", "true|Erika Muster|Motor getauscht")

	id = f.linked(k, 2)
	f.act(k, id, "Sicherung geprüft")
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.wantComments(2, "andere Maßnahme", "false|Erika Muster|Sicherung geprüft", "true|Erika Muster|Motor getauscht")

	// Das Beenden geht nicht hinaus: Die zurückgehaltene Maßnahme geht als gewöhnlicher Kommentar.
	id = f.linked(k, 6)
	f.act(k, id, "Motor getauscht")
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.wantRow(6, "Bedingung trifft nicht zu", [3]string{"0", "-", "-"})
	f.wantComments(6, "Bedingung trifft nicht zu", "false|Erika Muster|Motor getauscht")

	// Offener Vorgang: gewöhnlicher Kommentar. Vor dem Abschluss wieder geöffnet: ebenso.
	id = f.linked(k, 3)
	f.act(k, id, "Motor getauscht")
	f.sent(true)
	f.wantComments(3, "offener Vorgang", "false|Erika Muster|Motor getauscht")

	// Zurückgehalten, dann vor dem Beenden wieder geöffnet.
	id = f.linked(k, 4)
	f.act(k, id, "Motor getauscht")
	f.finish(k, id, "Motor getauscht")
	if err := f.drainOne(); err != nil {
		t.Fatal(err)
	}
	f.wantComments(4, "zurückgehalten")
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.wantRow(4, "zurückgehalten und wieder geöffnet", [3]string{"0", "-", "-"})
	f.wantComments(4, "zurückgehalten und wieder geöffnet", "false|Erika Muster|Motor getauscht")

	// Beendet, wieder geöffnet, mit derselben Lösung und Maßnahme beendet – alles vor dem
	// ersten Versuch: Der eine Lösungskommentar deckt beide Maßnahmen ab.
	id = f.linked(k, 5)
	f.act(k, id, "Motor getauscht")
	f.finish(k, id, "Motor getauscht")
	f.set(k, id, k.reopenSet)
	f.act(k, id, "Motor getauscht")
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.wantComments(5, "zweimal dieselbe Maßnahme", "true|Erika Muster|Motor getauscht")

	// Beendet, dann wieder geöffnet und anders beendet, bevor das Wiederöffnen hinausging: Die
	// Fremdzeile ist schon unser, die neue Maßnahme darf trotzdem nicht verloren gehen.
	id = f.linked(k, 9)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.set(k, id, k.reopenSet)
	f.act(k, id, "Lager getauscht")
	f.finish(k, id, "Lager getauscht")
	f.sent(true)
	f.wantRow(9, "schon unser", [3]string{"1", "Erika Muster", f.rueck(9)[2]})
	f.wantComments(9, "schon unser", "true|Erika Muster|Motor getauscht", "false|Erika Muster|Lager getauscht")

	// Erst beendet, danach am erledigten Vorgang eine Maßnahme, deren Text in der Lösung
	// steckt: Sie gehört zu keinem Abschluss und geht als eigener Kommentar hinaus.
	id = f.linked(k, 8)
	f.finish(k, id, "Motor getauscht, Probelauf ok")
	f.act(k, id, "Motor getauscht")
	f.want(id, "Maßnahme nach dem Beenden", KindClose, KindComment)
	f.sent(true)
	f.wantComments(8, "Maßnahme nach dem Beenden", "false|Erika Muster|Motor getauscht", "true|Erika Muster|Motor getauscht, Probelauf ok")

	// Maßnahmen inzwischen ausgeschaltet.
	id = f.linked(k, 10)
	f.act(k, id, "Motor getauscht")
	f.feedback(func(fb *Feedback) { fb.Actions = false })
	f.sent(true)
	f.wantComments(10, "Maßnahmen aus")
}

// Die Lösung ändert sich, nachdem eine Maßnahme zurückgehalten wurde: Jede Maßnahme kommt
// genau einmal an – im Lösungskommentar (er trägt den ganzen Lösungsverlauf) oder als
// gewöhnlicher Kommentar.
func TestFeedbackFoldedThenChanged(t *testing.T) {
	f := newFbOut(t)
	k := fbKinds[1]
	const motor, lager = "Motor getauscht", "Lager getauscht"
	const both = "true|Erika Muster|" + motor + "\n\n{Zeit} Erika Muster: " + lager
	again := func(id, action, resolution string) {
		t.Helper()
		f.set(k, id, k.reopenSet)
		if action != "" {
			f.act(k, id, action)
		}
		f.finish(k, id, resolution)
	}
	start := func(nr int) string {
		t.Helper()
		id := f.linked(k, nr)
		f.act(k, id, motor)
		f.finish(k, id, motor)
		f.untilFolded(id, motor)
		return id
	}

	id := start(1)
	again(id, lager, lager)
	f.sent(true)
	f.wantRow(1, "andere Lösung", [3]string{"1", "Erika Muster", f.endOf(k, id)})
	f.wantComments(1, "andere Lösung", both)

	// Die Maßnahme passt weiter: ein Kommentar.
	id = start(2)
	again(id, "", motor+", Probelauf ok")
	f.sent(true)
	f.wantComments(2, "Lösung ergänzt", "true|Erika Muster|"+motor+"\n\n{Zeit} Erika Muster: "+motor+", Probelauf ok")

	// Abbruch nach dem Schreiben, dann noch einmal vor dem Erledigen: nichts doppelt.
	id = start(3)
	again(id, lager, lager)
	f.out.testHook = func(string) error { return errors.New("Absturz") }
	if f.drain(true) == nil {
		t.Error("Abbruch ohne Fehler")
	}
	f.out.testHook = nil
	f.wantComments(3, "nach dem Abbruch")
	f.sent(true)
	_, err := f.pool.Exec(context.Background(), `UPDATE sync_outbox SET done_at = NULL WHERE kind = 'close' AND link_id = $1::uuid`, f.linkOf(id).ID)
	must(t, err)
	f.sent(true)
	f.wantComments(3, "weitere Versuche", both)

	// Schon beendet, zuletzt wieder mit der ersten Lösung: Die Maßnahme dazwischen geht hinaus.
	id = f.linked(k, 4)
	f.finish(k, id, motor)
	f.sent(true)
	again(id, lager, lager)
	f.untilFolded(id, lager)
	again(id, "", motor)
	f.sent(true)
	f.wantComments(4, "erste Lösung wieder", "true|Erika Muster|"+motor, "false|Erika Muster|"+lager)

	// Zweiter Abschluss, ehe der erste hinaus ist, dann wird wieder geöffnet: Das erste Beenden
	// ist überholt und schickt nicht den Text des zweiten (A5); das zweite kommt nach dem
	// Wiederöffnen nicht mehr zum Zug. Die Maßnahme kommt genau einmal an – als Kommentar.
	id = f.linked(k, 5)
	f.finish(k, id, motor)
	again(id, lager, lager)
	f.until(id, `kind = 'close' AND done_at IS NOT NULL`)
	f.set(k, id, k.reopenSet)
	f.sent(true)
	if got := f.rueck(5)[0]; got != "0" {
		t.Error("Meldung 5 ist nicht wieder offen")
	}
	f.wantComments(5, "genau einmal", "false|Erika Muster|"+lager)

	// Eine neue Maßnahme mit dem Text eines schon gemeldeten Abschlusses, dazu eine andere
	// Lösung: Sie ist neue Arbeit und geht als eigener Kommentar hinaus.
	id = f.linked(k, 10)
	f.finish(k, id, motor)
	f.sent(true)
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.act(k, id, motor)
	f.finish(k, id, lager)
	f.sent(true)
	f.wantComments(10, "gleiche Maßnahme wie früher", "true|Erika Muster|"+motor, "false|Erika Muster|"+motor, both)
}

// until bearbeitet Eintrag für Eintrag, bis die Verknüpfung einen mit cond hat.
func (f *fbOut) until(id, cond string) {
	f.t.Helper()
	for i := 0; i < 20; i++ {
		var ok bool
		must(f.t, f.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM sync_outbox WHERE link_id = $1::uuid AND `+cond+`)`, f.linkOf(id).ID).Scan(&ok))
		if ok {
			return
		}
		must(f.t, f.drainOne())
	}
	f.t.Fatalf("kein Eintrag mit %s", cond)
}

func (f *fbOut) untilFolded(id, text string) {
	f.t.Helper()
	f.until(id, `payload->>'folded' = 'true' AND done_at IS NOT NULL AND payload->>'text' = '`+text+`'`)
}

// drainOne bearbeitet nur den ältesten offenen Eintrag.
func (f *fbOut) drainOne() error {
	f.t.Helper()
	ctx := context.Background()
	var it OutboxItem
	must(f.t, f.pool.QueryRow(ctx, `SELECT o.id, o.link_id::text, o.kind, o.payload FROM sync_outbox o
		JOIN sync_links l ON l.id = o.link_id WHERE l.profile_id = $1 AND o.done_at IS NULL ORDER BY o.id LIMIT 1`, f.p.ID).
		Scan(&it.ID, &it.LinkID, &it.Kind, &it.Payload))
	l, err := f.s.LinkByID(ctx, it.LinkID)
	must(f.t, err)
	if _, err := f.out.Process(ctx, it, l, f.p, f.maps, f.fr, f.d, true); err != nil {
		return err
	}
	return f.s.OutboxDoneNote(ctx, it.ID, "")
}

// Gewöhnliche Kommentare aller Arten gehen hinaus, mit „Lösung = nein“.
func TestFeedbackPlainComment(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	for i, k := range fbKinds {
		id := f.linked(k, i+1)
		must(t, f.s.Enqueue(ctx, f.linkOf(id).ID, KindComment, map[string]any{"text": "Hinweis", "user_id": f.user, "created_at": time.Now()}))
		f.sent(true)
		f.wantComments(i+1, k.ref, "false|Erika Muster|Hinweis")
	}
}

func TestHasOpenFeedback(t *testing.T) {
	f := newFbOut(t)
	ctx := context.Background()
	k := fbKinds[0]
	a, b, c := f.linked(k, 1), f.linked(k, 2), f.linked(k, 3)
	f.finish(k, a, "Motor getauscht")
	f.act(k, b, "Sicherung geprüft")
	f.finish(k, c, "Motor getauscht")
	ids := []string{f.linkOf(a).ID, f.linkOf(b).ID, f.linkOf(c).ID}
	_, err := f.pool.Exec(ctx, `UPDATE sync_outbox SET done_at = now() WHERE link_id = $1::uuid`, ids[2])
	must(t, err)
	got, err := f.s.HasOpenFeedback(ctx, ids)
	must(t, err)
	if !reflect.DeepEqual(got, map[string]bool{ids[0]: true}) {
		t.Errorf("offene Rückmeldungen %v, erwartet nur %s", got, ids[0])
	}
	if got, err := f.s.HasOpenFeedback(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("ohne Verknüpfungen: %v, %v", got, err)
	}
}
