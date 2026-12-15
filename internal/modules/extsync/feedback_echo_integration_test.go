package extsync

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// Kein Echo beim Hereinholen (0.82.109): hereinkommende Läufe nach und während einer
// Rückmeldung, gegen den SQL Server des Labors (Aufbau: fbOut). Zugeordnet ist wie im
// Betrieb: Resolved → Status, FaultEnd → „Beendet am“, Regel-Liste je Zielart.

const (
	foreignOpen  = `Resolved = 0, ResolvedBy = NULL, FaultEnd = NULL`
	foreignClose = `Resolved = 1, ResolvedBy = N'Huber', FaultEnd = DATEADD(hour, -1, SYSUTCDATETIME())`
)

type fbEcho struct {
	*fbOut
	nr map[string]int // Vorgang → Meldung
}

func newFbEcho(t *testing.T) *fbEcho {
	t.Helper()
	f := &fbEcho{fbOut: newFbOut(t), nr: map[string]int{}}
	f.p.RowDefault = RefTicket
	for i, k := range fbKinds {
		f.p.RowRules = append(f.p.RowRules, TargetRule{Kind: k.ref, Rule: RowRule{Any: []RuleGroup{{All: []RuleCond{
			{Column: "Nr", Op: RuleIn, Values: []string{fmt.Sprint(i + 1)}}}}}}})
	}
	must(t, f.s.SaveProfile(context.Background(), f.p, systemUser))
	// „in Arbeit“ gibt es am Ticket und an der Störung.
	for i := range f.maps {
		if f.maps[i].PDHField == "status" {
			f.maps[i].Translate = map[string]string{"1": "resolved", "0": "in_progress"}
		}
	}
	must(t, f.s.ReplaceMaps(context.Background(), f.p.ID, f.maps))
	f.reload(f.p.ID)
	return f
}

// start verknüpft einen offenen Vorgang mit der Meldung seiner Art und holt sie einmal.
func (f *fbEcho) start(k fbKind, nr int) string {
	f.t.Helper()
	_, err := f.fr.tx.ExecContext(context.Background(), `UPDATE dbo.MeldungenRueck SET NeedsResolvement = 1 WHERE Nr = @p1`, nr)
	must(f.t, err)
	id := f.linked(k, nr)
	f.nr[id] = nr
	f.run(id)
	if f.closed(k, id) {
		f.t.Fatalf("%s: Vorgang nach dem ersten Lauf erledigt", k.ref)
	}
	return id
}

// run holt die Meldung des Vorgangs. Ohne Änderungsspalte: Im Labor läuft alles in einer
// Transaktion, deren rowversion der Dialekt erst nach dem Festschreiben liest.
func (f *fbEcho) run(id string) *Run {
	f.t.Helper()
	p := *f.p
	p.ChangeKind, p.ChangeColumn, p.FilterSQL = changeKindNone, "", fmt.Sprintf("Nr = %d", f.nr[id])
	in := &Inbound{Store: f.s, Targets: f.targets, SystemUser: systemUser, Location: time.UTC}
	r, _, err := in.Run(context.Background(), &p, f.maps, f.fr, f.d, RunOptions{})
	must(f.t, err)
	if r.Failed != 0 || r.New != 0 || r.SkippedReason != "" {
		f.t.Fatalf("Lauf: %d gescheitert, %d neu, %q, %+v", r.Failed, r.New, r.SkippedReason, r.Errors)
	}
	return r
}

func (f *fbEcho) foreign(id, set string) {
	f.t.Helper()
	_, err := f.fr.tx.ExecContext(context.Background(), `UPDATE dbo.MeldungenRueck SET `+set+` WHERE Nr = @p1`, f.nr[id])
	must(f.t, err)
}

func (f *fbEcho) text(sql string, args ...any) string {
	f.t.Helper()
	var s string
	must(f.t, f.pool.QueryRow(context.Background(), sql, args...).Scan(&s))
	return s
}

func (f *fbEcho) closed(k fbKind, id string) bool {
	f.t.Helper()
	return f.text(`SELECT (closed_seen_at IS NOT NULL)::text FROM `+k.table+` WHERE id = $1::uuid`, id) == "true"
}

// wantClosed prüft den Vorgang; bei Ticket und Störung auch, dass der Titel da ist.
func (f *fbEcho) wantClosed(k fbKind, id, what string, want bool, title string) {
	f.t.Helper()
	if got := f.closed(k, id); got != want {
		f.t.Errorf("%s, %s: erledigt = %t, erwartet %t", k.ref, what, got, want)
	}
	if k.actionTable != "" && title != "" {
		if got := f.text(`SELECT title FROM `+k.table+` WHERE id = $1::uuid`, id); got != title {
			f.t.Errorf("%s, %s: Titel %q, erwartet %q", k.ref, what, got, title)
		}
	}
}

// all ist der ganze Stand eines Vorgangs: jede Spalte, Verlauf, übernommene Kommentare
// und offene Einträge.
func (f *fbEcho) all(k fbKind, id string) string {
	f.t.Helper()
	return f.text(`SELECT row_to_json(x)::text || ' Verlauf ' || (SELECT count(*) FROM record_history WHERE ref_id = x.id)
		|| ' Kommentare ' || (SELECT count(*) FROM sync_comment_imports c JOIN sync_links l ON l.id = c.link_id WHERE l.ref_id = x.id)
		|| ' offen ' || (SELECT count(*) FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id WHERE l.ref_id = x.id AND o.done_at IS NULL)
		FROM `+k.table+` x WHERE x.id = $1::uuid`, id)
}

// quiet: drei Läufe ändern nichts.
func (f *fbEcho) quiet(k fbKind, id, what string) {
	f.t.Helper()
	before := f.all(k, id)
	for i := 1; i <= 3; i++ {
		if r := f.run(id); r.Changed != 0 {
			f.t.Errorf("%s, %s: Lauf %d meldet %d Änderungen", k.ref, what, i, r.Changed)
		}
		if after := f.all(k, id); after != before {
			f.t.Fatalf("%s, %s: Lauf %d ändert den Vorgang\nvorher  %s\nnachher %s", k.ref, what, i, before, after)
		}
	}
}

// Was das PDH geschrieben hat, kommt nicht als Änderung zurück – weder das Beenden noch das
// Wiederöffnen noch ein Kommentar.
func TestFeedbackEchoRuns(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)
		if k.actionTable != "" {
			f.act(k, id, "Sicherung geprüft")
		}
		f.finish(k, id, "Motor getauscht")
		f.sent(true)
		f.wantRow(i+1, "beendet", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.quiet(k, id, "beendet")

		f.set(k, id, k.reopenSet)
		f.sent(true)
		f.wantRow(i+1, "wieder geöffnet", [3]string{"0", "-", "-"})
		f.quiet(k, id, "wieder geöffnet")

		// Beendet und wieder geöffnet, ohne dass ein Lauf dazwischen kommt.
		f.finish(k, id, "Lager getauscht")
		f.sent(true)
		f.set(k, id, k.reopenSet)
		f.sent(true)
		f.quiet(k, id, "beides zwischen zwei Läufen")
		f.wantClosed(k, id, "am Ende", false, "")
	}
}

// Im PDH „geschlossen“ statt „gelöst“: Das Fremdsystem kennt nur „erledigt“, auch das ist
// keine Abweichung – und öffnet dort jemand wieder, wird das Ticket wieder offen.
func TestFeedbackEchoClosedStatus(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds[:2] {
		id := f.start(k, i+1)
		f.set(k, id, `status = 'closed', resolution = 'Motor getauscht', resolved_at = now()`)
		f.sent(true)
		f.quiet(k, id, "geschlossen")
		f.foreign(id, foreignOpen)
		f.run(id)
		f.wantClosed(k, id, "dort wieder geöffnet", false, "")
	}
}

// Solange die Rückmeldung einer Person wartet, gilt der Stand des PDH; alles andere der
// Meldung kommt herein. Danach wird neu verglichen.
func TestFeedbackPendingKeepsClosed(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)

		// Erledigt, die Rückmeldung wartet noch (5 s), dann ist „Schreiben erlaubt“ aus.
		f.finish(k, id, "Motor getauscht")
		f.foreign(id, `Titel = N'Neu a'`)
		f.run(id)
		f.wantClosed(k, id, "wartet", true, "Neu a")
		if err := f.drain(false); !errors.Is(err, ErrWriteNotAllowed) {
			t.Fatalf("%s: Schreiben aus: %v", k.ref, err)
		}
		f.foreign(id, `Titel = N'Neu b'`)
		f.run(id)
		f.wantClosed(k, id, "Schreiben aus", true, "Neu b")
		f.sent(true)
		f.wantRow(i+1, "nachgeholt", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.quiet(k, id, "nachgeholt")

		// Dort beendet, im PDH wieder geöffnet, das wartet: bleibt offen.
		f.set(k, id, k.reopenSet)
		f.foreign(id, `Titel = N'Neu c'`)
		f.run(id)
		f.wantClosed(k, id, "wieder geöffnet, wartet", false, "Neu c")

		// Gleich noch einmal beendet, und dort öffnet jemand, ehe es hinausgeht.
		f.finish(k, id, "Lager getauscht")
		f.foreign(id, foreignOpen+`, Titel = N'Neu d'`)
		f.run(id)
		f.wantClosed(k, id, "erneut beendet, dort offen", true, "Neu d")
		f.sent(true)
		f.wantRow(i+1, "erneut beendet", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		f.quiet(k, id, "erneut beendet")
	}
}

// Im PDH beendet und wieder geöffnet, während es dort jemand beendet: Offen, solange das
// Wiederöffnen wartet. Danach gilt das Beenden im Fremdsystem – auch wenn sich die Meldung
// seitdem nicht mehr geändert hat.
func TestFeedbackPendingComparesLater(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)
		f.finish(k, id, "Motor getauscht")
		f.set(k, id, k.reopenSet)
		f.foreign(id, foreignClose)
		before := f.all(k, id)
		for n := 0; n < 2; n++ {
			if r := f.run(id); r.Changed != 0 || f.all(k, id) != before {
				t.Errorf("%s, wartet: %d Änderungen\nvorher  %s\nnachher %s", k.ref, r.Changed, before, f.all(k, id))
			}
		}
		if got := f.linkOf(id).LastError; got != LinkErrFeedbackWaiting {
			t.Errorf("%s, wartet: Vermerk %q", k.ref, got)
		}
		n := len(f.fr.log)
		f.sent(true)
		if len(f.fr.log) != n {
			t.Errorf("%s: %d Befehle, obwohl dort Huber beendet hat", k.ref, len(f.fr.log)-n)
		}
		f.run(id)
		f.wantClosed(k, id, "danach", true, "")
		if got := f.linkOf(id).LastError; got != "" {
			t.Errorf("%s, danach: Vermerk %q", k.ref, got)
		}
		if got, want := f.endOf(k, id), f.rueck(i + 1)[2]; got != want {
			t.Errorf("%s: Ende %s, im Fremdsystem %s", k.ref, got, want)
		}
	}
}

// Nach der Rückmeldung öffnet jemand die Meldung im Fremdsystem wieder: Der Vorgang wird im
// PDH wieder geöffnet, und ein erneutes Beenden geht wieder hinaus.
func TestForeignReopenAfterFeedback(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)
		for n, what := range []string{"nach einem Lauf", "vor dem ersten Lauf"} {
			f.finish(k, id, "Motor getauscht")
			f.sent(true)
			if n == 0 {
				f.run(id)
			}
			f.foreign(id, foreignOpen)
			if r := f.run(id); r.Changed != 1 {
				t.Errorf("%s, %s: %d Änderungen", k.ref, what, r.Changed)
			}
			f.wantClosed(k, id, what, false, "")
			l := f.linkOf(id)
			if l.CloseState != nil {
				t.Errorf("%s, %s: Stand %+v", k.ref, what, l.CloseState)
			}
			for _, field := range []string{"status", "closed_at"} {
				if v, ok := l.WrittenValues[field]; ok {
					t.Errorf("%s, %s: Ausgangswert %s = %q bleibt stehen", k.ref, what, field, v)
				}
			}
			if es := f.entries(f.pool, id); es[len(es)-1].Kind == KindReopen {
				t.Errorf("%s, %s: das Wiederöffnen geht zurück ins Fremdsystem", k.ref, what)
			}
			f.quiet(k, id, what)
		}
		f.finish(k, id, "Lager getauscht")
		f.sent(true)
		f.wantRow(i+1, "erneut beendet", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		// Ticket und Störung melden den ganzen Lösungsverlauf, Rüstzeit und Ordnung &
		// Sauberkeit den ersetzten Vermerk.
		first, last := "true|Erika Muster|Motor getauscht", "true|Erika Muster|Lager getauscht"
		switch {
		case k.ref == RefDowntime: // hat beim Beenden keinen Text
			first = "true|Erika Muster|Im PDH erledigt"
			last = first
		case k.actionTable != "":
			last = "true|Erika Muster|Motor getauscht\n\n{Zeit} Erika Muster: Lager getauscht"
		}
		f.wantComments(i+1, k.ref+": alle Abschlüsse", first, first, last)
		f.quiet(k, id, "erneut beendet")
	}
}

// Im Fremdsystem wird erst „Erledigt“ und später das Ende geleert, dazwischen liegt ein
// Lauf: Solange das Ende steht, bleibt der Vorgang erledigt, danach ist er offen.
func TestForeignReopenInTwoSteps(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds[:2] {
		id := f.start(k, i+1)
		f.finish(k, id, "Motor getauscht")
		f.sent(true)
		f.foreign(id, `Resolved = 0`)
		f.run(id)
		f.wantClosed(k, id, "Ende steht noch", true, "")
		f.foreign(id, `FaultEnd = NULL`)
		f.run(id)
		f.wantClosed(k, id, "Ende geleert", false, "")
	}
}

// Das PDH hat wieder geöffnet, dann beendet jemand im Fremdsystem – ehe ein Lauf die Zeile
// sah und danach. Beides ist eine fremde Änderung und kein eigener Wert von früher.
func TestForeignCloseAfterOwnReopen(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)
		for n, what := range []string{"nach einem Lauf", "vor dem ersten Lauf"} {
			f.finish(k, id, "Motor getauscht")
			f.sent(true)
			end := f.rueck(i + 1)[2]
			f.set(k, id, k.reopenSet)
			f.sent(true)
			if n == 0 {
				f.run(id)
			}
			// Mit demselben Ende wie zuvor das PDH: Auch daran ist es nicht als eigenes zu verwechseln.
			f.foreign(id, `Resolved = 1, ResolvedBy = N'Huber', FaultEnd = '`+end+`'`)
			f.run(id)
			f.wantClosed(k, id, what, true, "")
			f.foreign(id, foreignOpen)
			f.run(id)
			f.wantClosed(k, id, what+", dort wieder offen", false, "")
			// Was der Abgleich selbst geschlossen hat, geht nicht hinaus.
			n := len(f.fr.log)
			f.sent(true)
			if len(f.fr.log) != n {
				t.Errorf("%s, %s: %d Befehle", k.ref, what, len(f.fr.log)-n)
			}
		}
	}
}

// Dort hat inzwischen jemand weitergearbeitet, das Wiederöffnen lässt die Zeile stehen: Der
// frühere eigene Wert gilt danach nicht mehr als eigener.
func TestFeedbackReopenLeavesForeign(t *testing.T) {
	f := newFbEcho(t)
	k := fbKinds[0]
	id := f.start(k, 1)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.foreign(id, `ResolvedBy = N'Huber'`)
	f.set(k, id, k.reopenSet) // „offen“, das Fremdsystem kennt nur „in Arbeit“
	f.sent(true)
	f.quiet(k, id, "dort weiter erledigt")
	f.wantClosed(k, id, "dort weiter erledigt", false, "")
	if w := f.linkOf(id).WrittenValues; len(w) != 0 {
		t.Errorf("Ausgangswerte %v", w)
	}
}

// Wie bisher bleibt: was der Abgleich selbst geschlossen hat, ein archivierter Vorgang und
// ein Profil ohne eingeschaltete Rückmeldung.
func TestFeedbackPendingOnlyPersons(t *testing.T) {
	f := newFbEcho(t)
	k := fbKinds[1]

	// Vom Abgleich geschlossen, „Schreiben erlaubt“ ist aus: Der Eintrag wartet, der Vorgang
	// folgt trotzdem dem Fremdsystem.
	id := f.start(k, 2)
	f.foreign(id, `Resolved = 1`) // ohne Ende: über QuickResolve, also ohne pdh.sync_origin
	f.run(id)
	f.wantClosed(k, id, "dort beendet", true, "")
	if open, err := f.s.HasOpenFeedback(context.Background(), []string{f.linkOf(id).ID}); err != nil || len(open) != 1 {
		t.Fatalf("Ausgangslage: offene Einträge %v, %v", open, err)
	}
	f.foreign(id, foreignOpen)
	f.run(id)
	f.wantClosed(k, id, "vom Abgleich geschlossen", false, "")
	f.sent(true)

	// Archiviert: nichts ändert sich, der Vermerk steht im Verlauf.
	k = fbKinds[0]
	id = f.start(k, 1)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.run(id)
	f.set(k, id, k.reopenSet)
	f.finish(k, id, "Motor getauscht")
	f.set(k, id, k.archiveSet)
	f.foreign(id, foreignOpen)
	f.run(id)
	f.wantClosed(k, id, "archiviert", true, "")
	if n := f.text(`SELECT count(*)::text FROM record_history WHERE ref_id = $1::uuid AND message = $2`, id, NoteArchivedSkipped); n != "1" {
		t.Errorf("archiviert: %s Vermerke", n)
	}

	// Rückmeldung inzwischen ausgeschaltet: Die alten Einträge halten nichts mehr auf.
	k = fbKinds[3]
	id = f.start(k, 4)
	f.foreign(id, foreignClose)
	f.run(id)
	f.set(k, id, k.reopenSet)
	f.foreign(id, foreignOpen)
	f.run(id)
	f.foreign(id, `Resolved = 1, FaultEnd = DATEADD(minute, -30, SYSUTCDATETIME())`)
	f.run(id)
	f.wantClosed(k, id, "eingeschaltet", false, "")
	f.feedback(func(fb *Feedback) { fb.Close = false })
	f.run(id)
	f.wantClosed(k, id, "ausgeschaltet", true, "")
}

// Der Probelauf zeigt keine Änderung an, die der Lauf nicht übernimmt.
func TestFeedbackPendingPreview(t *testing.T) {
	f := newFbEcho(t)
	k := fbKinds[0]
	id := f.start(k, 1)
	f.finish(k, id, "Motor getauscht")
	f.set(k, id, k.reopenSet)
	f.foreign(id, foreignClose)
	p := *f.p
	p.ChangeKind, p.ChangeColumn, p.FilterSQL = changeKindNone, "", "Nr = 1"
	in := &Inbound{Store: f.s, Targets: f.targets, SystemUser: systemUser, Location: time.UTC}
	r, pv, err := in.Run(context.Background(), &p, f.maps, f.fr, f.d, RunOptions{Dry: true})
	must(t, err)
	if r.Changed != 0 || len(pv) != 0 {
		t.Errorf("Probelauf: %d Änderungen, %+v", r.Changed, pv)
	}
}

// Nur was wirklich hinausging, gilt als eigener Kommentar: Der Lösungskommentar kommt nicht
// zurück. Schreibt jemand dort den Text einer zurückgehaltenen Maßnahme, kommt er herein.
func TestFeedbackEchoComments(t *testing.T) {
	f := newFbEcho(t)
	k := fbKinds[1]
	id := f.start(k, 2)
	f.act(k, id, "Motor getauscht")
	f.finish(k, id, "Motor getauscht, Probelauf ok")
	f.sent(true)
	f.wantComments(2, "ein Kommentar", "true|Erika Muster|Motor getauscht, Probelauf ok")
	_, err := f.fr.tx.ExecContext(context.Background(), `INSERT INTO dbo.MeldungRueckKommentare (MeldungNr, Text, Verfasser, Zeit, IsResolvingComment)
		VALUES (2, N'Motor getauscht', N'Huber', SYSUTCDATETIME(), 0)`)
	must(t, err)
	f.run(id)
	f.run(id)
	rows, err := f.pool.Query(context.Background(), `SELECT c.author FROM sync_comment_imports c
		JOIN sync_links l ON l.id = c.link_id WHERE l.ref_id = $1::uuid`, id)
	must(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		must(t, rows.Scan(&s))
		got = append(got, s)
	}
	must(t, rows.Err())
	if !reflect.DeepEqual(got, []string{"Huber"}) {
		t.Errorf("übernommene Kommentare %q, erwartet nur den von Huber", got)
	}
}

// Der Läufer lädt die Warteliste, bevor er die Verbindung bekommt. Was ein Lauf dazwischen
// an der Verknüpfung ändert, muss beim Hinausschreiben gelten.
func TestRunnerReloadsLink(t *testing.T) {
	f := newFbEcho(t)
	ctx := context.Background()
	k := fbKinds[0]
	id := f.start(k, 1)
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	want := f.rueck(1)
	f.set(k, id, k.reopenSet)
	// Nur das Wiederöffnen, sofort: Ein Durchgang nimmt je Verknüpfung den ersten Eintrag.
	_, err := f.pool.Exec(ctx, `UPDATE sync_outbox SET next_try_at = now(), done_at = CASE WHEN kind = $2 THEN done_at ELSE COALESCE(done_at, now()) END
		WHERE link_id = $1::uuid`, f.linkOf(id).ID, KindReopen)
	must(t, err)
	f.arm(t, f.p.ID)

	link := f.linkOf(id).ID
	r := NewRunner(RunnerConfig{Store: f.s, Out: f.out,
		Conn: func(context.Context, string) (string, map[string]string, error) {
			return "mssql", map[string]string{"allow_write": "true"}, nil
		},
		Route: func(context.Context, string, map[string]string) (bool, string) {
			must(t, f.s.ClearClose(ctx, link)) // ein anderer Lauf hat den Stand geleert
			return true, ""
		}})
	r.only = func(pid string) bool { return pid == f.p.ID }
	r.testForeign = func(string) (Foreign, Dialect, error) { return f.fr, f.d, nil }
	n := len(f.fr.log)
	r.outboundPass(ctx)
	if got := f.rueck(1); len(f.fr.log) != n || !reflect.DeepEqual(got, want) {
		t.Errorf("mit veraltetem Stand geschrieben: %v, erwartet %v", got, want)
	}
	if open, err := f.s.HasOpenFeedback(ctx, []string{link}); err != nil || len(open) != 0 {
		t.Errorf("Eintrag nicht erledigt: %v, %v", open, err)
	}
}
