//go:build integration

package tooling

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Gesperrt wird der Kopf mit dem Messertausch, nicht mit dem Ausbau; erst die Meldung „Messer scharf“ gibt ihn frei (Anwender 30.12.2026).
// Das gilt für einen Satz und für lose Messer, auch für solche, die nicht geschärft werden.
func TestHeadBlockedFromChange(t *testing.T) {
	for _, loose := range []bool{false, true} {
		e := newHeadEnv(t)
		in, out := HeadInput{InSet: e.set, At: ago(30)}, HeadInput{OutTo: ToStock, StorageID: e.sharp}
		if loose {
			e.exec(`UPDATE tooling_kinds SET sharpenable = false WHERE id = $1`, e.kind)
			in, out = HeadInput{InPart: e.part, InNode: e.sharp, InQty: 6, At: ago(30)}, HeadInput{OutGone: 6}
		}
		blocked := func(what string, at time.Time) {
			t.Helper()
			_, err := e.swap(ChangeInput{PlaceID: e.spindle, In: e.head, At: at})
			wantRefused(t, err, what)
		}
		mount := func(at time.Time) string {
			t.Helper()
			return e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: at}).InUse
		}
		unmount := func(use string, at time.Time) {
			t.Helper()
			child, stamp := e.inside(e.head)
			e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: use, OutTo: ToStock, At: at, Inside: InsideInput{Use: child, Stamp: stamp}})
		}
		wantRefused(t, e.report(e.head, ago(30)), "Meldung ohne Messer")
		e.mustKnives(in)
		blocked("eingesetzt, nicht gemeldet", ago(28))
		if err := e.report(e.head, ago(29)); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, e.report(e.head, ago(29)), "zweite Meldung")
		unmount(mount(ago(28)), ago(26))
		use := mount(ago(24)) // der Ausbau hat nichts gesperrt

		// Tausch am eingebauten Kopf: Er bleibt eingebaut, die Meldung geht auch dort. Ohne sie sperrt der nächste Ausbau.
		out.InSet, out.InPart, out.InNode, out.InQty, out.At = in.InSet, in.InPart, in.InNode, in.InQty, ago(20)
		if !loose {
			out.InSet = e.newSet(6)
		}
		e.mustKnives(out)
		if e.use(e.head) != use {
			t.Fatal("Kopf läuft nach dem Tausch nicht weiter")
		}
		unmount(use, ago(18))
		blocked("getauscht, ausgebaut, nicht gemeldet", ago(16))
		e.mustUndo(e.head) // Ausbau
		if err := e.report(e.head, ago(17)); err != nil {
			t.Fatal(err)
		}
		unmount(use, ago(14))
		mount(ago(12))
		e.mustUndo(e.head) // Einbau
		e.mustUndo(e.head) // Ausbau
		e.mustUndo(e.head) // Meldung: wieder gesperrt
		unmount(use, ago(10))
		blocked("Meldung zurückgenommen", ago(8))

		// Ein leerer Kopf ist nicht gesperrt; der Tausch geht samt Sperre zurück.
		out.InSet, out.InPart, out.InNode, out.InQty, out.At = "", "", "", 0, ago(6)
		e.mustKnives(out)
		mount(ago(5))
		e.mustUndo(e.head)
		e.mustUndo(e.head)
		blocked("Herausnehmen zurückgenommen", ago(4))
	}
}

// Auch ersetzte Messer eines Satzes im Kopf sind neue Messer: Ohne Meldung lässt er sich nicht einbauen, egal wie viele ersetzt wurden.
func TestHeadBlockedFromReplace(t *testing.T) {
	for _, n := range []int{1, 6} {
		e := newHeadEnv(t)
		replace := func(at time.Time) {
			t.Helper()
			if err := e.tx(func(tx pgx.Tx) error {
				_, err := Replace(context.Background(), tx, ReplaceInput{ItemID: e.set, Expect: e.last(e.set), ReasonID: e.change, By: e.user, Qty: n, At: at})
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		mount := func(at time.Time) error {
			_, err := e.swap(ChangeInput{PlaceID: e.spindle, In: e.head, At: at})
			return err
		}
		e.ready(HeadInput{InSet: e.set, At: ago(30)})
		replace(ago(28))
		wantRefused(t, mount(ago(27)), "ersetzt, nicht gemeldet")
		wantRefused(t, e.undoItem(e.head), "am Kopf zurücknehmen, was am Satz gebucht wurde")
		e.mustUndo(e.set) // der alte Stand des Kopfs gilt wieder
		if err := mount(ago(26)); err != nil {
			t.Fatal(err)
		}
		use := e.use(e.head)
		replace(ago(24))
		if e.use(e.head) != use || e.use(e.set) == "" {
			t.Fatal("Kopf läuft nach dem Ersetzen nicht weiter")
		}
		if err := e.report(e.head, ago(22)); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, e.undoItem(e.set), "Ersetzen nach der Meldung zurückgenommen")
		e.mustUndo(e.head) // Meldung: wieder gesperrt
		child, stamp := e.inside(e.head)
		e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: use, OutTo: ToStock, At: ago(20), Inside: InsideInput{Use: child, Stamp: stamp}})
		wantRefused(t, mount(ago(18)), "ausgebaut, nicht gemeldet")
		if err := e.report(e.head, ago(16)); err != nil {
			t.Fatal(err)
		}
		if err := mount(ago(14)); err != nil {
			t.Fatal(err)
		}
	}
}
