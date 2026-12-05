package extsync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Rückmeldung (0.82.109): Testlauf und Schreibversuch prüfen das Beenden und die Lösung mit,
// gegen den SQL Server des Labors (dbo.MeldungenRueck, dbo.MeldungRueckKommentare).

// rueckProfile ist ein Profil mit der Rückmeldung des Labors; nur im Speicher.
func rueckProfile() (*Profile, []FieldMap) {
	fb := labFeedback
	p := &Profile{ID: "lab-rueck", Name: "Labor-Rückmeldung", TargetType: RefTicket, SourceSchema: "dbo", SourceTable: "MeldungenRueck",
		KeyColumns: []string{"Nr"}, ChangeColumn: "RV", ChangeKind: changeKindRowVersion, TimeZone: "UTC", Feedback: &fb,
		CommentTable: &CommentTable{Schema: "dbo", Table: "MeldungRueckKommentare", FKColumn: "MeldungNr",
			TextColumn: "Text", AuthorColumn: "Verfasser", TimeColumn: "Zeit", ResolvingColumn: "IsResolvingComment"}}
	return p, []FieldMap{{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn}}
}

// rueckState: alle Zeilen der Meldungstabelle in allen Spalten (samt rowversion) und die
// Zahl der Kommentare – als ein Text, zum Vergleich vor und nach dem Versuch.
func rueckState(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT CONCAT(Nr, '|', Titel, '|', Resolved, '|', NeedsResolvement, '|',
		ISNULL(ResolvedBy, '~'), '|', ISNULL(CONVERT(varchar(33), FaultEnd, 126), '~'), '|', CONVERT(varchar(20), CAST(RV AS bigint)))
		FROM dbo.MeldungenRueck ORDER BY Nr`)
	must(t, err)
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var s string
		must(t, rows.Scan(&s))
		b.WriteString(s + "\n")
	}
	must(t, rows.Err())
	var n int
	must(t, db.QueryRowContext(context.Background(), `SELECT count(*) FROM dbo.MeldungRueckKommentare`).Scan(&n))
	return fmt.Sprintf("%sKommentare %d", b.String(), n)
}

func TestProbeFeedbackLab(t *testing.T) {
	db := openLab(t)
	ctx := context.Background()
	ms, err := DialectFor("mssql")
	must(t, err)
	f := NewSQLForeign(db, ms, 30*time.Second)
	p, maps := rueckProfile()
	if !NeedsWriteTest(maps, p) {
		t.Fatal("Rückmeldung allein verlangt den Schreibversuch")
	}
	for _, c := range []struct {
		nr       int
		reopen   bool
		sentence string // Anfang des Satzes für die Oberfläche
		resolved string // Wert von „Erledigt“ im Befehl
	}{
		{1, false, "Beim Beenden: Resolved = 1, ResolvedBy = ‚PDH-Probe‘, FaultEnd = ", "true"},
		{7, true, "Beim Wiederöffnen: Resolved = 0, ResolvedBy = NULL, FaultEnd = NULL", "false"},
		{8, false, "Beim Beenden: Resolved = 1, ResolvedBy = ‚PDH-Probe‘", "true"}, // Ende steht schon: bleibt
	} {
		key := EncodeKey([]string{fmt.Sprint(c.nr)})
		before := rueckState(t, db)

		dry := DryOutbound(ctx, f, ms, p, maps, key, nil)
		if len(dry.Errors) != 0 {
			t.Fatalf("Meldung %d, Trockenlauf: %+v", c.nr, dry.Errors)
		}
		if !strings.HasPrefix(dry.Feedback, c.sentence) {
			t.Errorf("Meldung %d, Satz %q, erwartet Anfang %q", c.nr, dry.Feedback, c.sentence)
		}
		if c.nr == 8 && strings.Contains(dry.Feedback, "FaultEnd") {
			t.Errorf("Meldung 8: das vorhandene Ende wird nicht überschrieben, Satz %q", dry.Feedback)
		}

		res := ProbeWrite(ctx, db, ms, p, maps, key, nil, true, 30*time.Second)
		t.Logf("Meldung %d: OK=%v Befehl %s %q Kommentar %s %q Fehler %q", c.nr, res.OK, res.FeedbackStatement, res.FeedbackParams,
			res.CommentStatement, res.CommentParams, res.Error)
		if !res.OK || !res.RolledBack || res.Error != "" {
			t.Fatalf("Meldung %d: %+v", c.nr, res)
		}
		if !strings.HasPrefix(res.FeedbackStatement, "UPDATE ") || !strings.Contains(res.FeedbackStatement, "[Resolved]") {
			t.Errorf("Meldung %d: Befehl %q", c.nr, res.FeedbackStatement)
		}
		if res.Statement != "" {
			t.Errorf("Meldung %d: es gibt keine hinausgehende Zuordnung, aber Befehl %q", c.nr, res.Statement)
		}
		// Der Probekommentar trägt „Lösung“ (nur beim Beenden bei Rückmeldung ohne Text darf es anders sein).
		if res.CommentStatement == "" || !strings.Contains(res.CommentStatement, "[IsResolvingComment]") {
			t.Errorf("Meldung %d: Kommentar %q", c.nr, res.CommentStatement)
		}
		found := false
		for _, a := range res.CommentParams {
			found = found || strings.HasSuffix(a, "= true")
		}
		if !found {
			t.Errorf("Meldung %d: Probekommentar ohne Lösung %q", c.nr, res.CommentParams)
		}
		if dry.SQL != "" || res.FeedbackStatement != dry.FeedbackSQL || !reflect.DeepEqual(res.FeedbackParams[:1], dry.FeedbackParams[:1]) {
			t.Errorf("Meldung %d: Trockenlauf und Versuch senden Verschiedenes: %q / %q", c.nr, dry.FeedbackSQL, res.FeedbackStatement)
		}
		if after := rueckState(t, db); after != before {
			t.Fatalf("Meldung %d: Stand nach dem Versuch nicht wie vorher\nvorher\n%s\nnachher\n%s", c.nr, before, after)
		}
	}

	// Die Bedingung „Nur wenn …“ trifft nicht zu (Meldung 6): nichts wird gesendet.
	before := rueckState(t, db)
	key6 := EncodeKey([]string{"6"})
	res := ProbeWrite(ctx, db, ms, p, maps, key6, nil, true, 30*time.Second)
	if res.OK || len(res.Errors) == 0 || !strings.Contains(res.Error, "Nur wenn") || res.FeedbackStatement != "" {
		t.Fatalf("Bedingung trifft nicht zu: %+v", res)
	}
	if dry := DryOutbound(ctx, f, ms, p, maps, key6, nil); len(dry.Errors) == 0 {
		t.Fatalf("Trockenlauf bei nicht zutreffender Bedingung: %+v", dry)
	}
	if after := rueckState(t, db); after != before {
		t.Fatal("Stand verändert")
	}
}

// denyConn lässt jeden Befehl scheitern, der die Spalte ResolvedBy ändert – wie ein Konto
// ohne Recht auf diese Spalte (das Labor-Konto darf alle Spalten der Tabelle ändern).
type denyConn struct{ probeConn }

func (c denyConn) Begin(ctx context.Context) (probeTx, error) {
	tx, err := c.probeConn.Begin(ctx)
	return denyTx{tx}, err
}

type denyTx struct{ probeTx }

func (t denyTx) Exec(ctx context.Context, st Stmt) (int64, error) {
	if strings.Contains(st.SQL, "[ResolvedBy]") {
		return 0, errors.New("The UPDATE permission was denied on the column 'ResolvedBy' of the object 'MeldungenRueck'")
	}
	return t.probeTx.Exec(ctx, st)
}

func TestProbeFeedbackPermission(t *testing.T) {
	db := openLab(t)
	ctx := context.Background()
	ms, err := DialectFor("mssql")
	must(t, err)
	p, maps := rueckProfile()
	before := rueckState(t, db)
	res := probeWrite(ctx, denyConn{newSQLProbeConn(db, ms, 30*time.Second)}, ms, p, maps, EncodeKey([]string{"2"}), nil, true, probeEnv{})
	t.Logf("Schreibversuch: OK=%v RolledBack=%v Fehler=%q", res.OK, res.RolledBack, res.Error)
	if res.OK || !res.RolledBack || !strings.Contains(res.Error, "Rückmeldung") || !strings.Contains(res.Error, "ResolvedBy") {
		t.Fatalf("%+v", res)
	}
	if after := rueckState(t, db); after != before {
		t.Fatal("Stand verändert")
	}
	// Ohne die Spalte „Beendet von“ geht es.
	p.Feedback.ByColumn = ""
	res = probeWrite(ctx, denyConn{newSQLProbeConn(db, ms, 30*time.Second)}, ms, p, maps, EncodeKey([]string{"2"}), nil, true, probeEnv{})
	if !res.OK {
		t.Fatalf("ohne ResolvedBy: %+v", res)
	}
}

// Die Rückmeldung wird als Ganzes geprüft, ehe etwas gesendet wird: Inhaltliche Fehler lassen
// Trockenlauf und Schreibversuch scheitern.
func TestProbeFeedbackChecked(t *testing.T) {
	db := openLab(t)
	ctx := context.Background()
	ms, err := DialectFor("mssql")
	must(t, err)
	f := NewSQLForeign(db, ms, 30*time.Second)
	key := EncodeKey([]string{"1"})
	before := rueckState(t, db)
	for _, c := range []struct {
		name, want string
		edit       func(fb *Feedback)
	}{
		{"gleiche Werte", "gleich", func(fb *Feedback) { fb.OpenValue = "1" }},
		{"Beendet von ohne Text", "Textspalte", func(fb *Feedback) { fb.ByColumn = "NeedsResolvement" }},
		{"unbekannte Spalte", "gibt es", func(fb *Feedback) { fb.ByColumn = "Gibtsnicht" }},
	} {
		p, maps := rueckProfile()
		c.edit(p.Feedback)
		dry := DryOutbound(ctx, f, ms, p, maps, key, nil)
		res := ProbeWrite(ctx, db, ms, p, maps, key, nil, true, 30*time.Second)
		if len(dry.Errors) == 0 || !strings.Contains(dry.Errors[0].Message, c.want) {
			t.Errorf("%s: Trockenlauf %+v", c.name, dry.Errors)
		}
		if res.OK || res.FeedbackStatement != "" || res.CommentStatement != "" || !strings.Contains(res.Error, c.want) {
			t.Errorf("%s: Schreibversuch %+v", c.name, res)
		}
	}
	if after := rueckState(t, db); after != before {
		t.Fatal("Stand verändert")
	}
}

// Eine Spalte aus „Nur wenn …“ ist zugleich ausgehend zugeordnet: Der Probe-UPDATE der
// Feldzuordnungen ändert sie in derselben Transaktion zuerst. Der Befehl der Rückmeldung
// vergleicht mit der Zeile, wie sie dann in der Transaktion steht – nicht mit dem Stand davor.
func TestProbeFeedbackConditionColumnChangedByProbe(t *testing.T) {
	db := openLab(t)
	ms, err := DialectFor("mssql")
	must(t, err)
	p, _ := rueckProfile()
	p.Feedback.Only = RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Titel", Op: RuleNotEmpty}}}}}
	maps := []FieldMap{{ForeignColumn: "Titel", PDHField: "title", Direction: DirOut, Position: 1}}
	before := rueckState(t, db)
	res := ProbeWrite(context.Background(), db, ms, p, maps, EncodeKey([]string{"1"}), map[string]string{"title": "Probe-Titel"}, true, 30*time.Second)
	if !res.OK || !res.RolledBack || res.Error != "" {
		t.Fatalf("Schreibversuch: %+v", res)
	}
	if res.Statement == "" || res.FeedbackStatement == "" {
		t.Fatalf("beide Befehle erwartet: %q / %q", res.Statement, res.FeedbackStatement)
	}
	// Angezeigt wird der Befehl, der wirklich gesendet wurde: mit dem Wert der Transaktion.
	if shown := strings.Join(res.FeedbackParams, " "); !strings.Contains(shown, `"Probe-Titel"`) || strings.Contains(shown, `"Rück 1"`) {
		t.Errorf("angezeigte Werte: %q", res.FeedbackParams)
	}
	if after := rueckState(t, db); after != before {
		t.Fatal("Stand verändert")
	}
}

// Ändert der Probe-UPDATE der Zuordnungen die Spalte aus „Nur wenn …“ so, dass die Bedingung
// nicht mehr zutrifft, plant der Versuch die Rückmeldung für diesen Stand neu – wie der Versand:
// Das Beenden läuft nicht, der Versuch meldet es als Hinweis, nicht als Erfolg der Rückmeldung.
func TestProbeFeedbackConditionNoLongerTrue(t *testing.T) {
	db := openLab(t)
	ms, err := DialectFor("mssql")
	must(t, err)
	p, _ := rueckProfile()
	p.Feedback.Only = RowRule{Any: []RuleGroup{{All: []RuleCond{{Column: "Titel", Op: RuleIn, Values: []string{"Rück 1"}}}}}}
	maps := []FieldMap{{ForeignColumn: "Titel", PDHField: "title", Direction: DirOut, Position: 1}}
	before := rueckState(t, db)
	res := ProbeWrite(context.Background(), db, ms, p, maps, EncodeKey([]string{"1"}), map[string]string{"title": "Anderer Titel"}, true, 30*time.Second)
	if !res.OK || !res.RolledBack || res.Error != "" {
		t.Fatalf("Schreibversuch: %+v", res)
	}
	if res.FeedbackStatement != "" || res.FeedbackBackStatement != "" || len(res.FeedbackParams) != 0 {
		t.Errorf("das Beenden darf nicht laufen: %q %q", res.FeedbackStatement, res.FeedbackBackStatement)
	}
	found := false
	for _, w := range res.Warnings {
		found = found || strings.Contains(w, "Nur wenn")
	}
	if !found {
		t.Errorf("Hinweis zum Überspringen fehlt: %q", res.Warnings)
	}
	if after := rueckState(t, db); after != before {
		t.Fatal("Stand verändert")
	}
}

// Ein Profil, das nur zurückmeldet, besteht erst mit dem Schreibversuch: MarkTest lässt es
// nach dem Trockenlauf Entwurf, Arm verlangt die Stufe „write“.
func TestMarkTestArmFeedbackOnly(t *testing.T) {
	f := newStoreFixture(t)
	ctx := context.Background()
	p := f.profile(t, "rueck-nur")
	p.Feedback = &Feedback{Close: true, DoneColumn: "Resolved", DoneValue: "1", OpenValue: "0"}
	must(t, f.s.SaveProfile(ctx, p, systemUser))
	must(t, f.s.ReplaceMaps(ctx, p.ID, []FieldMap{{ForeignColumn: "Titel", PDHField: "title", Direction: DirIn}}))
	must(t, f.s.MarkTest(ctx, p.ID, TestStageDry, true))
	g, err := f.s.GetProfile(ctx, p.ID)
	must(t, err)
	if g.State != StateDraft {
		t.Fatalf("nach dem Trockenlauf: Zustand %s, erwartet Entwurf", g.State)
	}
	var nt *NotTestedError
	if err := f.s.Arm(ctx, p.ID, time.Now()); !errors.As(err, &nt) || nt.Stage != TestStageDry && nt.Stage != TestStageWrite {
		t.Fatalf("Arm: %v", err)
	}
	// Auch aus „getestet“ (alter Stand) verlangt Arm den Schreibversuch.
	f.setTestState(t, p.ID, StateTested, true, false)
	if err := f.s.Arm(ctx, p.ID, time.Now()); !errors.As(err, &nt) || nt.Stage != TestStageWrite {
		t.Fatalf("Arm ohne Schreibversuch: %v", err)
	}
	must(t, f.s.MarkTest(ctx, p.ID, TestStageWrite, true))
	if err := f.s.Arm(ctx, p.ID, time.Now()); err != nil {
		t.Fatalf("Arm nach beiden Stufen: %v", err)
	}
	// Ohne Rückmeldung (und ohne Ausgang) genügt der Trockenlauf wie bisher.
	q := f.testProfile(t, "ohne-rueck", false)
	must(t, f.s.MarkTest(ctx, q.ID, TestStageDry, true))
	if g, _ := f.s.GetProfile(ctx, q.ID); g.State != StateTested {
		t.Fatalf("ohne Rückmeldung: %s", g.State)
	}
}
