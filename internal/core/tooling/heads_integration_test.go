//go:build integration

package tooling

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// headEnv: ein Zerspanerkopf, dessen Messer als Satz und als Menge geführt werden (Art e.kind); der Kopf hat die Art e.other.
type headEnv struct {
	*partEnv
	head, set, unit string
	spindle         string // Einsatzstelle für Köpfe
}

func newHeadEnv(t *testing.T) *headEnv {
	t.Helper()
	e := &headEnv{partEnv: newPartEnv(t, 50)}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM tooling_head_parts WHERE head_id IN (SELECT id FROM tooling_items WHERE kind_id = $1)`,
			`DELETE FROM tooling_uses WHERE parent_use_id IN (SELECT id FROM tooling_uses WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id = $1))`} {
			if _, err := e.pool.Exec(context.Background(), q, e.other); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
	})
	e.exec(`UPDATE tooling_kinds SET build = 'head', insert_kind_id = $2 WHERE id = $1`, e.other, e.kind)
	e.unit, _ = e.hours(100)
	e.spindle = e.id(`INSERT INTO tooling_places (infrastructure_id, name, kind_id) VALUES ($1, 'Spindel ' || gen_random_uuid(), $2) RETURNING id::text`, e.infra, e.other)
	six := 6
	e.head = e.item(NewItem{Name: "Kopf", KindID: e.other, Pieces: &six, DepartmentID: e.dept})
	e.set = e.newSet(6)
	return e
}

func (e *headEnv) newSet(n int) string {
	return e.item(NewItem{Name: "Messersatz", Build: BuildSet, Pieces: &n})
}

func (e *headEnv) knives(in HeadInput) error {
	if in.HeadID == "" {
		in.HeadID = e.head
	}
	in.By, in.Expect = e.user, e.last(in.HeadID)
	if in.At.IsZero() {
		in.At = ago(0)
	}
	if in.Inside.Use == "" {
		in.Inside.Use, in.Inside.Stamp = e.inside(in.HeadID)
	}
	return e.tx(func(tx pgx.Tx) error {
		if err := LockStockFirst(context.Background(), tx); err != nil {
			return err
		}
		if err := ResolveHead(context.Background(), tx, &in); err != nil {
			return err
		}
		_, err := HeadChange(context.Background(), tx, in)
		return err
	})
}

func (e *headEnv) mustKnives(in HeadInput) {
	e.t.Helper()
	if err := e.knives(in); err != nil {
		e.t.Fatal(err)
	}
}

// inside: laufender Einsatz der Messer eines Kopfs.
func (e *headEnv) inside(head string) (use, stamp string) {
	e.t.Helper()
	use = e.id(`SELECT COALESCE((SELECT c.id::text FROM tooling_uses c JOIN tooling_uses u ON u.id = c.parent_use_id
		WHERE u.item_id = $1 AND c.ended_at IS NULL AND c.voided_at IS NULL), '')`, head)
	return use, e.stamp(use)
}

func (e *headEnv) use(item string) string {
	return e.id(`SELECT COALESCE((SELECT id::text FROM tooling_uses WHERE item_id = $1 AND ended_at IS NULL AND voided_at IS NULL), '')`, item)
}

func (e *headEnv) parent(item string) string {
	return e.id(`SELECT COALESCE(parent_id::text, '') FROM tooling_items WHERE id = $1`, item)
}

func (e *headEnv) undoItem(item string) error {
	e.t.Helper()
	id := e.last(item)
	return e.tx(func(tx pgx.Tx) error {
		if err := LockStockFirst(context.Background(), tx); err != nil {
			return err
		}
		_, err := Undo(context.Background(), tx, UndoInput{ItemID: item, EventID: id, By: e.user, Note: "vertippt"})
		return err
	})
}

func (e *headEnv) mustUndo(item string) {
	e.t.Helper()
	if err := e.undoItem(item); err != nil {
		e.t.Fatal(err)
	}
}

func (e *headEnv) sum(item string) float64 {
	e.t.Helper()
	list, err := ItemTotals(context.Background(), e.pool, item)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, u := range list {
		if u.UnitID == e.unit {
			return u.All
		}
	}
	return 0
}

// Satz einsetzen, Kopf ein- und ausbauen: Der Satz geht mit, jede Laufleistung an das richtige Stück; alles lässt sich am Kopf zurücknehmen.
func TestHeadWithSet(t *testing.T) {
	e := newHeadEnv(t)
	e.mustKnives(HeadInput{InSet: e.set, At: ago(20)})
	if e.parent(e.set) != e.head || e.status(e.set) != Stock {
		t.Fatal("Satz steckt nicht im Kopf")
	}
	_, err := e.swap(ChangeInput{In: e.set, At: ago(19)})
	wantRefused(t, err, "Satz ohne Kopf einbauen")
	r := e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(18)})
	use, stamp := e.inside(e.head)
	if use == "" || use != e.use(e.set) || e.status(e.set) != InUse {
		t.Fatal("Satz läuft nicht mit")
	}
	// Ohne den gesehenen Einsatz der Messer wird nichts gebucht
	_, err = e.swap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToStock, At: ago(10)})
	if err != ErrStale {
		t.Fatalf("Messer nicht gesehen: %v", err)
	}
	_, err = e.swap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToRetire, RetireReasonID: e.retire, At: ago(10), Inside: InsideInput{Use: use, Stamp: stamp}})
	wantRefused(t, err, "Kopf mit Messern ausmustern")
	e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToStock, At: ago(10), Unplanned: true, ReasonID: e.change,
		Inside: InsideInput{Use: use, Stamp: stamp, Values: Values{e.unit: num(80)}}})
	if e.status(e.head) != Stock || e.status(e.set) != Waiting || e.parent(e.set) != e.head {
		t.Fatalf("Kopf %s, Satz %s", e.status(e.head), e.status(e.set))
	}
	if e.sum(e.set) != 80 {
		t.Fatalf("Laufleistung %v", e.sum(e.set))
	}
	if e.id(`SELECT (unplanned AND reason_id = $2)::text FROM tooling_uses WHERE id = $1`, use, e.change) != "true" {
		t.Fatal("Grund fehlt am Einsatz der Messer")
	}
	_, err = e.swap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(9)})
	wantRefused(t, err, "Kopf mit stumpfen Messern")
	wantRefused(t, e.undoItem(e.set), "Schritt des Satzes für sich")
	// Zurücknehmen des Ausbaus: beide laufen wieder, die Laufleistung des Ausbaus ist weg
	e.mustUndo(e.head)
	if e.use(e.set) != use || e.use(e.head) != r.InUse || e.status(e.set) != InUse || e.sum(e.set) != 0 {
		t.Fatal("Ausbau nicht ganz zurückgenommen")
	}
	e.mustUndo(e.head) // Einbau
	if e.use(e.set) != "" || e.use(e.head) != "" || e.status(e.set) != Stock || e.parent(e.set) != e.head {
		t.Fatal("Einbau nicht ganz zurückgenommen")
	}
	e.mustUndo(e.head) // Einsetzen
	if e.parent(e.set) != "" || e.last(e.set) != "" {
		t.Fatal("Satz steckt noch im Kopf")
	}
}

// Messer am eingebauten Kopf tauschen: Der Einsatz des Kopfs läuft weiter, der alte Satz endet mit seiner Laufleistung, der neue beginnt.
func TestHeadKnivesMounted(t *testing.T) {
	e := newHeadEnv(t)
	second := e.newSet(6)
	e.mustKnives(HeadInput{InSet: e.set, At: ago(20)})
	r := e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(18)})
	use, stamp := e.inside(e.head)
	err := e.knives(HeadInput{InSet: second, At: ago(10), Inside: InsideInput{Use: use, Stamp: stamp}})
	wantRefused(t, err, "ohne Ziel für die alten Messer")
	e.mustKnives(HeadInput{InSet: second, OutTo: ToWaiting, At: ago(10), Inside: InsideInput{Use: use, Stamp: stamp, Values: Values{e.unit: num(60)}}})
	if e.use(e.head) != r.InUse || e.status(e.set) != Waiting || e.parent(e.set) != "" || e.status(second) != InUse || e.parent(second) != e.head {
		t.Fatal("Tausch falsch gebucht")
	}
	use2, stamp2 := e.inside(e.head)
	e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToStock, At: ago(5), Inside: InsideInput{Use: use2, Stamp: stamp2, Sharp: true, Values: Values{e.unit: num(25)}}})
	if e.sum(e.set) != 60 || e.sum(second) != 25 || e.status(second) != Stock {
		t.Fatalf("Laufleistung %v und %v, Satz %s", e.sum(e.set), e.sum(second), e.status(second))
	}
	e.mustUndo(e.head)
	e.mustUndo(e.head) // der Tausch
	if e.use(e.set) != use || e.parent(e.set) != e.head || e.parent(second) != "" || e.status(second) != Stock {
		t.Fatal("Tausch nicht zurückgenommen")
	}
	// Schritte am Satz nach dem Tausch halten das Zurücknehmen auf
	e.mustKnives(HeadInput{OutTo: ToWaiting, At: ago(3)})
	if err := e.tx(func(tx pgx.Tx) error {
		return Sharpened(context.Background(), tx, SharpenedInput{ItemID: e.set, Expect: e.last(e.set), By: e.user, At: ago(2)})
	}); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, e.undoItem(e.head), "Satz inzwischen geschärft")
}

// Lose Messer: Bestand folgt dem Kopf, auch in der Werkstatt; nichts wird doppelt gezählt.
func TestHeadLoose(t *testing.T) {
	e := newHeadEnv(t)
	wantField(t, e.knives(HeadInput{InPart: e.part, InNode: e.sharp, InQty: 7}), "in_qty")
	e.mustKnives(HeadInput{InPart: e.part, InNode: e.sharp, InQty: 6, At: ago(20)})
	e.wantStock(44, 6, 0, 0)
	e.wantInUse(6)
	r := e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(18)})
	e.wantStock(44, 6, 0, 0)
	e.wantInUse(6)
	use, stamp := e.inside(e.head)
	if s := e.open(use); s.PartID != e.part {
		t.Fatalf("Einsatz der Messer: %+v", s)
	}
	e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToStock, At: ago(10), Inside: InsideInput{Use: use, Stamp: stamp, Values: Values{e.unit: num(40)}}})
	e.wantStock(44, 6, 0, 0)
	_, err := e.swap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(9)})
	wantRefused(t, err, "Kopf mit stumpfen losen Messern")
	wantField(t, e.knives(HeadInput{OutBlunt: 5, At: ago(8)}), "qty_back")
	e.mustKnives(HeadInput{OutBlunt: 5, OutBack: 1, InPart: e.part, InNode: e.sharp, InQty: 6, At: ago(8)})
	e.wantStock(39, 6, 5, 0)
	wantRefused(t, e.undoLast(true), "Schritt des Kleinteils für sich")
	e.mustUndo(e.head)
	e.wantStock(44, 6, 0, 0)
	e.mustUndo(e.head) // Ausbau: Messer laufen wieder und gelten nicht mehr als stumpf
	if now, _ := e.inside(e.head); now != use {
		t.Fatal("Messer laufen nicht wieder")
	}
	if e.id(`SELECT worn::text FROM tooling_head_parts WHERE head_id = $1`, e.head) != "false" {
		t.Fatal("Messer gelten noch als stumpf")
	}
	// am eingebauten Kopf gegen einen Satz tauschen
	e.mustKnives(HeadInput{OutBlunt: 6, InSet: e.set, At: ago(4)})
	e.wantStock(44, 0, 6, 0)
	e.wantInUse(0)
	if e.status(e.set) != InUse {
		t.Fatal("Satz läuft nicht")
	}
	e.mustUndo(e.head)
	e.wantStock(44, 6, 0, 0)
	e.mustUndo(e.head)
	e.mustUndo(e.head)
	e.wantStock(50, 0, 0, 0)
	if e.id(`SELECT COUNT(*)::text FROM tooling_uses WHERE part_id = $1 AND voided_at IS NULL`, e.part) != "0" {
		t.Fatal("Einsatz der Messer bleibt stehen")
	}
}

func (e *headEnv) wantInUse(n float64) {
	e.t.Helper()
	var got float64
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE(SUM(qty), 0)::float8 FROM tooling_parts_in_use WHERE part_id = $1`, e.part).Scan(&got); err != nil || got != n {
		e.t.Fatalf("eingebaut %v (%v), erwartet %v", got, err, n)
	}
}

// Was nur für sich allein geht; und passende Messer.
func TestHeadGuards(t *testing.T) {
	e := newHeadEnv(t)
	ctx := context.Background()
	big, wrong := e.newSet(8), e.item(NewItem{})
	wantField(t, e.knives(HeadInput{InSet: big}), "rein")
	wantField(t, e.knives(HeadInput{InSet: wrong}), "rein")
	wantField(t, e.knives(HeadInput{}), "rein")
	wantRefused(t, e.knives(HeadInput{HeadID: e.set, InSet: big}), "Satz ist kein Kopf")
	e.mustKnives(HeadInput{InSet: e.set, At: ago(5)})
	head2 := e.item(NewItem{Name: "Kopf 2", KindID: e.other})
	wantRefused(t, e.knives(HeadInput{HeadID: head2, InSet: e.set}), "Satz steckt schon")
	for what, id := range map[string]string{"Kopf": e.head, "Satz": e.set} {
		in := RetireInput{ItemID: id, Expect: e.last(id), ReasonID: e.retire, By: e.user, At: ago(0)}
		wantRefused(t, e.tx(func(tx pgx.Tx) error { return Retire(ctx, tx, in) }), what+" ausmustern")
		wantRefused(t, e.tx(func(tx pgx.Tx) error { return Propose(ctx, tx, in) }), what+" vorschlagen")
		wantRefused(t, e.tx(func(tx pgx.Tx) error { _, err := Delete(ctx, tx, id, e.user); return err }), what+" löschen")
	}
	wantRefused(t, e.tx(func(tx pgx.Tx) error {
		_, _, err := CreateOrder(ctx, tx, OrderInput{Items: []OrderItem{{ID: e.set, Expect: e.last(e.set)}}, By: e.user, At: ago(0)})
		return err
	}), "Satz im Kopf versenden")
	wantRefused(t, e.tx(func(tx pgx.Tx) error {
		return Move(ctx, tx, e.set, e.last(e.set), Waiting, "", "", e.user, ago(0))
	}), "Satz im Kopf umlegen")
	four, six := 4, 6
	wantField(t, e.tx(func(tx pgx.Tx) error { return SetBuild(ctx, tx, e.head, BuildHead, &four) }), "pieces")
	wantField(t, e.tx(func(tx pgx.Tx) error { return SetBuild(ctx, tx, e.set, BuildTool, nil) }), "build")
	if err := e.tx(func(tx pgx.Tx) error { return SetBuild(ctx, tx, e.set, BuildSet, &six) }); err != nil {
		t.Fatal(err)
	}
	// Im Kopf schärfen geht: danach ist er wieder einbaubar
	if err := e.tx(func(tx pgx.Tx) error {
		return Sharpened(ctx, tx, SharpenedInput{ItemID: e.set, Expect: e.last(e.set), By: e.user, At: ago(1)})
	}); err != nil {
		t.Fatal(err)
	}
	e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head})
}

// Einzelne Messer eines Satzes ersetzen: Laufleistung läuft weiter, die Entnahme steht im Lager und geht mit dem Schritt zurück.
func TestSetReplace(t *testing.T) {
	e := newHeadEnv(t)
	ctx := context.Background()
	replace := func(in ReplaceInput) error {
		in.ItemID, in.Expect, in.By, in.ReasonID, in.At = e.set, e.last(e.set), e.user, e.change, ago(0)
		return e.tx(func(tx pgx.Tx) error {
			if err := LockStockFirst(ctx, tx); err != nil {
				return err
			}
			_, err := Replace(ctx, tx, in)
			return err
		})
	}
	wantField(t, replace(ReplaceInput{Qty: 7}), "qty")
	wantField(t, replace(ReplaceInput{}), "qty")
	e.mustKnives(HeadInput{InSet: e.set, At: ago(5)})
	e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(4)})
	use := e.use(e.set)
	if err := replace(ReplaceInput{Qty: 2, PartID: e.part, PartNode: e.sharp}); err != nil {
		t.Fatal(err)
	}
	e.wantStock(48, 0, 0, 0)
	if e.use(e.set) != use || e.id(`SELECT COUNT(*)::text FROM stock_movements WHERE part_id = $1 AND infrastructure_id = $2 AND type = 'out'`, e.part, e.infra) != "1" {
		t.Fatal("Entnahme oder Einsatz falsch")
	}
	wantRefused(t, e.undoItem(e.head), "Einbau trotz ersetzter Messer")
	e.mustUndo(e.set)
	e.wantStock(50, 0, 0, 0)
	e.mustUndo(e.head)
}

// Zwei tauschen gleichzeitig am selben Kopf: einer bucht, der andere wird abgelehnt; der Bestand stimmt.
func TestHeadConcurrent(t *testing.T) {
	e := newHeadEnv(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	in := []HeadInput{{InSet: e.set}, {InPart: e.part, InNode: e.sharp, InQty: 6}}
	last := e.last(e.head)
	for i := range in {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x := in[i]
			x.HeadID, x.By, x.Expect, x.At = e.head, e.user, last, ago(1)
			errs[i] = e.tx(func(tx pgx.Tx) error {
				ctx := context.Background()
				if err := LockStockFirst(ctx, tx); err != nil {
					return err
				}
				if err := ResolveHead(ctx, tx, &x); err != nil {
					return err
				}
				_, err := HeadChange(ctx, tx, x)
				return err
			})
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("beide gleich: %v / %v", errs[0], errs[1])
	}
	for _, err := range errs {
		if err != nil {
			wantRefused(t, err, "zweiter Tausch")
		}
	}
	if errs[0] == nil {
		e.wantStock(50, 0, 0, 0)
	} else {
		e.wantStock(44, 6, 0, 0)
	}
}

func (e *headEnv) undoAs(item string, admin bool) error {
	e.t.Helper()
	id := e.last(item)
	return e.tx(func(tx pgx.Tx) error {
		if err := LockStockFirst(context.Background(), tx); err != nil {
			return err
		}
		_, err := Undo(context.Background(), tx, UndoInput{ItemID: item, EventID: id, By: e.user, Note: "vertippt", Admin: admin})
		return err
	})
}

// Beim Messertausch ausgemusterte Messer holt nur der Bereichsadministrator zurück – lose Messer wie einen Satz.
func TestHeadUndoRetired(t *testing.T) {
	e := newHeadEnv(t)
	e.mustKnives(HeadInput{InPart: e.part, InNode: e.sharp, InQty: 6, At: ago(20)})
	e.mustKnives(HeadInput{OutBlunt: 4, OutGone: 2, RetireReasonID: e.retire, InSet: e.set, At: ago(18)})
	e.wantStock(44, 0, 4, 0)
	wantRefused(t, e.undoAs(e.head, false), "ausgemusterte lose Messer")
	e.wantStock(44, 0, 4, 0)
	if e.parent(e.set) != e.head {
		t.Fatal("Satz trotz Ablehnung herausgenommen")
	}
	if err := e.undoAs(e.head, true); err != nil {
		t.Fatal(err)
	}
	e.wantStock(44, 6, 0, 0)
	e.mustKnives(HeadInput{OutBlunt: 6, InSet: e.set, At: ago(16)})
	e.mustKnives(HeadInput{OutTo: ToRetire, RetireReasonID: e.retire, At: ago(14)})
	err := e.undoAs(e.head, false)
	wantRefused(t, err, "ausgemusterter Satz am Kopf")
	if !strings.Contains(err.Error(), "Bereichsadministrator") {
		t.Errorf("Hinweis auf den Bereichsadministrator fehlt: %v", err)
	}
	wantRefused(t, e.undoAs(e.set, false), "ausgemusterter Satz in seiner Akte")
	if e.status(e.set) != Retired {
		t.Fatal("Satz nicht mehr ausgemustert")
	}
}

// Zurücknehmen setzt nur Messer wieder ein, die noch in den Kopf passen.
func TestHeadUndoFits(t *testing.T) {
	e := newHeadEnv(t)
	pieces := func(id, build string, n int) {
		t.Helper()
		if err := e.tx(func(tx pgx.Tx) error { return SetBuild(context.Background(), tx, id, build, &n) }); err != nil {
			t.Fatal(err)
		}
	}
	e.mustKnives(HeadInput{InSet: e.set, At: ago(20)})
	e.mustKnives(HeadInput{OutTo: ToStock, StorageID: e.sharp, At: ago(18)})
	pieces(e.head, BuildHead, 4)
	wantRefused(t, e.undoItem(e.head), "Kopf hat weniger Plätze")
	if e.parent(e.set) != "" {
		t.Fatal("Satz steckt wieder im Kopf")
	}
	pieces(e.head, BuildHead, 6)
	pieces(e.set, BuildSet, 8)
	wantRefused(t, e.undoItem(e.head), "Satz hat mehr Messer")
	pieces(e.set, BuildSet, 6)
	e.exec(`UPDATE tooling_kinds SET insert_kind_id = $1 WHERE id = $1`, e.other)
	wantRefused(t, e.undoItem(e.head), "Art passt nicht mehr")
	e.exec(`UPDATE tooling_kinds SET insert_kind_id = $2 WHERE id = $1`, e.other, e.kind)
	e.mustUndo(e.head)
	e.mustUndo(e.head)

	e.mustKnives(HeadInput{InPart: e.part, InNode: e.sharp, InQty: 6, At: ago(16)})
	e.mustKnives(HeadInput{OutBlunt: 6, At: ago(14)})
	pieces(e.head, BuildHead, 4)
	wantRefused(t, e.undoItem(e.head), "zu viele lose Messer")
	e.wantStock(44, 0, 6, 0)
	pieces(e.head, BuildHead, 6)
	e.mustUndo(e.head)
	e.wantStock(44, 6, 0, 0)
}

// Noch scharfe Messer zählen nach dem nächsten Einbau weiter – lose Messer wie ein Satz, in Einheiten und in Tagen. Neue Messer beginnen bei 0.
func TestHeadSharpKeepsRunning(t *testing.T) {
	for _, loose := range []bool{false, true} {
		e := newHeadEnv(t)
		e.exec(`UPDATE tooling_kinds SET every_days = 30 WHERE id = $1`, e.kind)
		in, out := HeadInput{InSet: e.set}, HeadInput{OutTo: ToWaiting}
		if loose {
			in, out = HeadInput{InPart: e.part, InNode: e.sharp, InQty: 6}, HeadInput{OutBlunt: 6}
		}
		day := func(n int) int { return 24 * n }
		in.At = ago(day(12))
		e.mustKnives(in)
		run := func(from, to int, h float64) {
			t.Helper()
			r := e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(day(from))})
			use, stamp := e.inside(e.head)
			e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToStock, At: ago(day(to)), Inside: InsideInput{Use: use, Stamp: stamp, Sharp: true, Values: Values{e.unit: num(h)}}})
		}
		run(11, 9, 50)
		run(8, 7, 30)
		e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(day(4))})
		check := func(what string, prior float64, known, days, left int) {
			t.Helper()
			use, _ := e.inside(e.head)
			s := e.open(use)
			if len(s.Units) != 1 || s.Units[0].Prior != prior || s.Units[0].PriorKnown != known || s.DaysUsed != days {
				t.Errorf("lose %v, %s: %+v, Tage %d; erwartet %v aus %d, %d Tage", loose, what, s.Units, s.DaysUsed, prior, known, days)
			}
			if got := e.id(`SELECT (due_on - (started_at AT TIME ZONE 'Europe/Berlin')::date)::text FROM tooling_uses WHERE id = $1`, use); got != strconv.Itoa(left) {
				t.Errorf("lose %v, %s: noch %s Tage bis zum Wechsel, erwartet %d", loose, what, got, left)
			}
		}
		check("wieder eingebaut", 80, 2, 7, 27)
		out.At, in.At = ago(day(3)), ago(day(2))
		e.mustKnives(out)
		if !loose {
			in.InSet = e.newSet(6)
		}
		e.mustKnives(in)
		check("neue Messer", 0, 0, 2, 30)
		e.mustUndo(e.head)
		e.mustUndo(e.head)
		check("Tausch zurückgenommen", 80, 2, 7, 27)
	}
}

// Messer, die nicht geschärft werden: Ein stumpfer Satz sperrt den Kopf genauso wie stumpfe lose Messer, bis die Messer getauscht sind.
func TestHeadBluntNotSharpenable(t *testing.T) {
	for _, loose := range []bool{false, true} {
		e := newHeadEnv(t)
		e.exec(`UPDATE tooling_kinds SET sharpenable = false WHERE id = $1`, e.kind)
		in, out := HeadInput{InSet: e.set, At: ago(20)}, HeadInput{OutTo: ToStock, StorageID: e.sharp, At: ago(6)}
		if loose {
			in, out = HeadInput{InPart: e.part, InNode: e.sharp, InQty: 6, At: ago(20)}, HeadInput{OutGone: 6, At: ago(6)}
		}
		e.mustKnives(in)
		run := func(from, to int, sharp bool) {
			t.Helper()
			r := e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(from)})
			use, stamp := e.inside(e.head)
			e.mustSwap(ChangeInput{PlaceID: e.spindle, ExpectUse: r.InUse, OutTo: ToStock, At: ago(to), Inside: InsideInput{Use: use, Stamp: stamp, Sharp: sharp}})
		}
		run(18, 16, true)
		run(14, 12, false)
		_, err := e.swap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(8)})
		wantRefused(t, err, "stumpfe Messer ohne Schärfen")
		e.mustKnives(out)
		in.At = ago(4)
		if !loose {
			in.InSet = e.newSet(6)
		}
		e.mustKnives(in)
		e.mustSwap(ChangeInput{PlaceID: e.spindle, In: e.head, At: ago(2)})
	}
}
