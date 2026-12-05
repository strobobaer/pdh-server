package extsync

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// keptNotes zählt die Verlaufseinträge, nach denen ein Fremdwert nicht übernommen wurde.
func (f *fbEcho) keptNotes(id string) string {
	f.t.Helper()
	return f.text(`SELECT count(*)::text FROM record_history WHERE ref_id = $1::uuid AND message LIKE 'Wert im Fremdsystem%nicht übernommen%'`, id)
}

// Nach der Rückmeldung hat sich der Abschluss im PDH noch geändert (erneut beendet, ehe das
// Wiederöffnen hinausging; Ende berichtigt; gelöst → geschlossen). Öffnet das Fremdsystem
// danach, geht der Vorgang trotzdem auf, und der Verlauf behauptet nichts anderes.
func TestForeignReopenAfterChangedClose(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)
		for _, c := range []struct {
			what          string
			before, after func() // vor und nach der Rückmeldung
		}{
			{"erneut beendet", func() { f.set(k, id, k.againSet) }, func() {
				f.set(k, id, k.reopenSet)
				f.finish(k, id, "Lager getauscht")
			}},
			{"Ende berichtigt", func() {}, func() { f.set(k, id, k.againSet) }},
		} {
			f.finish(k, id, "Motor getauscht")
			c.before()
			f.sent(true)
			end := f.endOf(k, id)
			f.run(id)
			c.after()
			f.sent(true)
			if f.endOf(k, id) == end {
				t.Fatalf("%s, %s: Ende unverändert, der Test prüft nichts", k.ref, c.what)
			}
			f.quiet(k, id, c.what)
			f.foreign(id, foreignOpen)
			f.run(id)
			f.wantClosed(k, id, c.what+", dort geöffnet", false, "")
			if n := f.keptNotes(id); n != "0" {
				t.Errorf("%s, %s: %s Vermerke über nicht übernommene Werte", k.ref, c.what, n)
			}
			if st := f.linkOf(id).CloseState; st != nil {
				t.Errorf("%s, %s: Stand %+v", k.ref, c.what, st)
			}
			n := len(f.fr.log)
			f.sent(true)
			if len(f.fr.log) != n {
				t.Errorf("%s, %s: %d Befehle, nachdem dort geöffnet wurde", k.ref, c.what, len(f.fr.log)-n)
			}
			f.quiet(k, id, c.what+", dort geöffnet")
		}
	}
}

// „Im Fremdsystem geöffnet“ gilt nur, wenn es vorher beendet sagte: Ein Wechsel zwischen
// offenen Werten öffnet nichts, was im PDH beendet ist.
func TestForeignOpenValueKeepsClosed(t *testing.T) {
	open := map[string]string{"status": "in_progress", "closed_at": ""}
	done := map[string]string{"status": "resolved", "closed_at": "2026-12-05T09:00:00Z"}
	pdh := map[string]string{"status": "closed", "closed_at": "2026-12-05T08:00:00Z"}
	sent := &Link{CloseState: &CloseState{Phase: closeWritten, EndOwn: true}}
	maps := []FieldMap{{PDHField: "status", Direction: DirIn}, {PDHField: "closed_at", Direction: DirIn}}
	for _, c := range []struct {
		what  string
		link  *Link
		seen  map[string]string
		opens bool
	}{
		{"von uns beendet, dort geöffnet", sent, done, true},
		{"dort nur anders offen", sent, map[string]string{"status": "open", "closed_at": " "}, false},
		{"nie zurückgemeldet", &Link{}, done, false},
		{"Versuch nicht bestätigt", &Link{CloseState: &CloseState{Phase: closeSending, EndOwn: true}}, done, false},
	} {
		dec := Decide(maps, c.seen, nil, open, pdh)
		foreignReopens(dec, c.seen, c.link)
		_, status := dec.Apply["status"]
		_, end := dec.Apply["closed_at"]
		if status != c.opens || end != c.opens || c.opens && len(dec.KeepPDH)+len(dec.ForeignLost) != 0 {
			t.Errorf("%s: %+v", c.what, dec)
		}
	}
}

// Speist das Ende im Fremdsystem auch das Ende des Stillstands der Störung, kommt es dort
// an, obwohl die Rückmeldung es geschrieben hat: Einig sind nur Status und „Beendet am“.
func TestFeedbackEndsFaultDowntime(t *testing.T) {
	f := newFbEcho(t)
	ctx := context.Background()
	must(t, f.s.ReplaceMaps(ctx, f.p.ID, append(f.maps, FieldMap{ForeignColumn: "FaultEnd", PDHField: "downtime_end", Direction: DirIn, Position: 3})))
	f.reload(f.p.ID)
	k := fbKinds[1]
	id := f.start(k, 2)
	_, err := f.pool.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, origin, fault_id) VALUES ($1::uuid, now() - interval '3 hours', 'sync', $2::uuid)`, f.infra, id)
	must(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE faults SET sync_downtime_start = now() - interval '3 hours' WHERE id = $1::uuid`, id)
	must(t, err)
	end := func() string {
		return f.text(`SELECT COALESCE(to_char(ended_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS'), '-') FROM downtimes WHERE fault_id = $1::uuid`, id)
	}

	// Beendet und wieder geöffnet, ehe ein Lauf es sah: Der Stillstand läuft weiter.
	f.finish(k, id, "Motor getauscht")
	f.sent(true)
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.quiet(k, id, "gleich wieder geöffnet")
	if got := end(); got != "-" {
		t.Errorf("gleich wieder geöffnet: Ende des Stillstands %s", got)
	}

	f.finish(k, id, "Motor getauscht")
	f.set(k, id, `resolved_at = now() - interval '1 hour'`)
	f.sent(true)
	f.run(id)
	if got, want := end(), f.rueck(2)[2]; got != want || want == "-" {
		t.Errorf("beendet: Ende des Stillstands %s, im Fremdsystem %s", got, want)
	}
	f.quiet(k, id, "beendet")

	// Wieder geöffnet: Ein erfasstes Ende wird nie geleert (syncDowntimeTx) und bleibt auch,
	// wenn die Störung erneut beendet wird – mit Vermerk, wie ohne Rückmeldung.
	was := end()
	f.set(k, id, k.reopenSet)
	f.sent(true)
	f.run(id)
	f.wantClosed(k, id, "wieder geöffnet", false, "")
	if got := end(); got != was {
		t.Errorf("wieder geöffnet: Ende des Stillstands %s, erwartet %s", got, was)
	}
	f.quiet(k, id, "wieder geöffnet")
	f.finish(k, id, "Lager getauscht")
	f.sent(true)
	f.run(id)
	if got := end(); got != was {
		t.Errorf("erneut beendet: Ende des Stillstands %s, erwartet %s", got, was)
	}
	f.quiet(k, id, "erneut beendet")
	f.wantClosed(k, id, "erneut beendet", true, "")
	if n := f.keptNotes(id); n != "1" {
		t.Errorf("%s Vermerke über nicht übernommene Werte, erwartet einen zum Stillstand", n)
	}
}

// retro wendet die Einrichtung auf den schon übernommenen Vorgang an.
func (f *fbEcho) retro(id string, dry bool) *Run {
	f.t.Helper()
	p := *f.p
	p.ChangeKind, p.ChangeColumn, p.FilterSQL = changeKindNone, "", fmt.Sprintf("Nr = %d", f.nr[id])
	in := &Inbound{Store: f.s, Targets: f.targets, SystemUser: systemUser, Location: time.UTC}
	r, err := in.Retro(context.Background(), &p, f.maps, f.fr, f.d, dry, nil)
	must(f.t, err)
	if r.Failed != 0 || r.SkippedReason != "" {
		f.t.Fatalf("rückwirkend: %d gescheitert, %q, %+v", r.Failed, r.SkippedReason, r.Errors)
	}
	return r
}

// „Auf alle bisherigen Importe anwenden“, während die Rückmeldung wartet und gleich danach:
// Beides lässt den Vorgang, wie er ist, und die Rückmeldung wirkt danach wie sonst.
func TestFeedbackRetro(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		id := f.start(k, i+1)
		same := func(what string) {
			t.Helper()
			before, log := f.all(k, id), len(f.fr.log)
			for _, dry := range []bool{true, false} {
				if r := f.retro(id, dry); r.Changed != 0 {
					t.Errorf("%s, %s (Vorschau %t): %d Änderungen", k.ref, what, dry, r.Changed)
				}
				if after := f.all(k, id); after != before {
					t.Fatalf("%s, %s (Vorschau %t) ändert den Vorgang\nvorher  %s\nnachher %s", k.ref, what, dry, before, after)
				}
			}
			if len(f.fr.log) != log {
				t.Errorf("%s, %s: Befehle ans Fremdsystem", k.ref, what)
			}
		}
		f.finish(k, id, "Motor getauscht")
		same("Beenden wartet")
		f.sent(true)
		f.wantRow(i+1, "beendet", [3]string{"1", "Erika Muster", f.endOf(k, id)})
		same("gleich nach dem Beenden")
		f.quiet(k, id, "beendet")

		f.set(k, id, k.reopenSet)
		same("Wiederöffnen wartet")
		f.sent(true)
		f.wantRow(i+1, "wieder geöffnet", [3]string{"0", "-", "-"})
		same("gleich nach dem Wiederöffnen")
		f.quiet(k, id, "wieder geöffnet")

		f.finish(k, id, "Lager getauscht")
		f.sent(true)
		same("erneut beendet")
		f.foreign(id, foreignOpen)
		f.run(id)
		f.wantClosed(k, id, "dort geöffnet", false, "")
	}
}

// Ist „Beenden zurückmelden“ ausgeschaltet, öffnet das Fremdsystem nichts mehr im PDH: Der
// Stand der Rückmeldung von früher gilt dann nicht (er könnte veraltet sein).
//
// Rüstzeit, Reinigung und Stillstand: Dort entscheidet allein „Beendet am“. Am Ticket und an
// der Störung öffnet auch der gewöhnliche Vergleich (Status im PDH seit dem letzten Lauf
// unverändert, im Fremdsystem geändert) – das ist hier nicht gemeint.
func TestForeignReopenNeedsFeedbackClose(t *testing.T) {
	f := newFbEcho(t)
	for i, k := range fbKinds {
		if k.actionTable != "" {
			continue
		}
		id := f.start(k, i+1)
		f.finish(k, id, "Motor getauscht")
		f.sent(true)
		f.run(id)
		if st := f.linkOf(id).CloseState; st == nil || st.Phase != closeWritten {
			t.Fatalf("%s: Stand %+v, der Test prüft nichts", k.ref, st)
		}
		f.feedback(func(fb *Feedback) { fb.Close = false })
		f.set(k, id, k.againSet) // im PDH weitergearbeitet, der Abschluss weicht vom geschriebenen ab
		f.foreign(id, foreignOpen)
		f.run(id)
		f.wantClosed(k, id, "Rückmeldung aus, dort geöffnet", true, "")
		f.feedback(func(fb *Feedback) { fb.Close = true })
	}
}
