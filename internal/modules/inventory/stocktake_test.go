//go:build integration

// Inventur (0.82.103): Buchen in einer Transaktion und nur einmal, Zählen und Ergänzen nur an
// offenen Inventuren, ganz oder gar nicht.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Stocktake ./internal/modules/inventory/
package inventory

import (
	"context"
	"errors"
	"maps"
	"math"
	"pdh/pkg/testdb"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func allowAll([]PartAtNode) error { return nil }

func fp(v float64) *float64 { return &v }

// noConfirm: diese Tests prüfen Buchen und Sperren, nicht die Bestätigung (stocktake_nachweis_…).
var noConfirm = BookStocktakeOpts{WithoutConfirmationReason: "Test ohne Bestätigung"}

func allowNodes([]string) error { return nil }

// stocktake: Inventur über n1 bis n2 mit ihren Zeilen.
func (e *lockEnv) stocktake(t *testing.T, from, to string) (string, []*StocktakeItem) {
	t.Helper()
	s, _, err := e.svc.CreateStocktake(context.Background(), &CreateStocktakeInput{FromNodeID: from, ToNodeID: to}, e.uid, allowNodes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // vor den Testteilen (addPart): die Zeilen verweisen auf sie
		_ = testdb.PurgeStock(context.Background(), e.pool, testdb.Scope{Sessions: []string{s.ID}})
	})
	return s.ID, e.items(t, s.ID)
}

func (e *lockEnv) items(t *testing.T, sid string) []*StocktakeItem {
	t.Helper()
	items, err := e.svc.GetStocktakeItems(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (e *lockEnv) wantStatus(t *testing.T, sid string, want StocktakeStatus) {
	t.Helper()
	s, err := e.svc.GetStocktakeSession(context.Background(), sid)
	if err != nil || s.Status != want {
		t.Errorf("Inventur: Status %v (%v), erwartet %s", s, err, want)
	}
}

func (e *lockEnv) count(sid string, items ...CountItemInput) error {
	return e.svc.SubmitCounts(context.Background(), sid, &SubmitCountsInput{Items: items}, e.uid)
}

// itemOf: die Zeile des Teils am Ort (part "" = Platz ohne Teil).
func itemOf(t *testing.T, items []*StocktakeItem, part, node string) *StocktakeItem {
	t.Helper()
	for _, it := range items {
		if it.StorageNodeID == node && ((it.PartID == nil && part == "") || (it.PartID != nil && *it.PartID == part)) {
			return it
		}
	}
	t.Fatalf("keine Zeile für Teil %q am Ort %s", part, node)
	return nil
}

// blockedBy wartet, bis eine andere Verbindung auf eine Sperre von tx wartet, und liefert deren
// Anweisung.
func (e *lockEnv) blockedBy(t *testing.T, tx pgx.Tx) string {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var q string
		err := e.pool.QueryRow(context.Background(), `SELECT query FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)) LIMIT 1`,
			int32(tx.Conn().PgConn().PID())).Scan(&q)
		if err == nil {
			return q
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
	}
	t.Fatal("niemand wartet auf die Sperre")
	return ""
}

func TestStocktakeBookOnce(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVB")
	e.put(t, e.part, e.n1, 5)
	e.put(t, p2, e.n2, 4)
	sid, items := e.stocktake(t, e.n1, e.n2)
	if err := e.count(sid, CountItemInput{ItemID: itemOf(t, items, e.part, e.n1).ID, CountedQty: fp(3)},
		CountItemInput{ItemID: itemOf(t, items, p2, e.n2).ID, CountedQty: fp(6)}); err != nil {
		t.Fatal(err)
	}
	// Die erste Buchung hält in der Prüfung an, bis die zweite auch dort ist. Das darf nie
	// geschehen: die zweite wartet auf die gesperrte Inventur (die Frist beendet das Warten).
	first, second := make(chan struct{}), make(chan struct{})
	res := make(chan error, 2)
	go func() {
		res <- e.svc.BookStocktakeChecked(ctx, sid, e.uid, func([]PartAtNode) error {
			close(first)
			select {
			case <-second:
				t.Error("beide Buchungen sind zugleich in der Prüfung")
			case <-time.After(700 * time.Millisecond):
			}
			return nil
		}, noConfirm)
	}()
	<-first
	go func() {
		res <- e.svc.BookStocktakeChecked(ctx, sid, e.uid, func([]PartAtNode) error { close(second); return nil }, noConfirm)
	}()
	var ok, closed int
	for range 2 {
		switch err := <-res; {
		case err == nil:
			ok++
		case errors.Is(err, ErrStocktakeClosed) && strings.Contains(err.Error(), "Inventur ist nicht mehr offen"):
			closed++
		default:
			t.Errorf("unerwarteter Fehler: %v", err)
		}
	}
	if ok != 1 || closed != 1 {
		t.Errorf("%d gebucht, %d abgelehnt, erwartet je 1", ok, closed)
	}
	e.wantStatus(t, sid, StocktakeBooked)
	e.wantStock(t, "Teil 1", e.part, e.n1, 3)
	e.wantStock(t, "Teil 2", p2, e.n2, 6)
	for _, p := range []string{e.part, p2} {
		if n := e.num(t, `SELECT COUNT(*)::float8 FROM stock_movements WHERE part_id = $1::uuid AND type = 'inventory'`, p); n != 1 {
			t.Errorf("Teil %s: %v Inventurbuchungen, erwartet 1", p, n)
		}
	}
}

func TestStocktakeBookAllOrNothing(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVN")
	e.put(t, e.part, e.n1, 5)
	e.put(t, p2, e.n2, 4)
	sid, items := e.stocktake(t, e.n1, e.n2)
	i1, i2 := itemOf(t, items, e.part, e.n1), itemOf(t, items, p2, e.n2)
	untouched := func(name string) {
		t.Helper()
		e.wantStatus(t, sid, StocktakeOpen)
		e.wantStock(t, name, e.part, e.n1, 5)
		e.wantStock(t, name, p2, e.n2, 4)
		if n := e.moveCount(t, e.part) + e.moveCount(t, p2); n != 2 {
			t.Errorf("%s: %d Bewegungen, erwartet 2 (nur der Startbestand)", name, n)
		}
	}
	if err := e.count(sid, CountItemInput{ItemID: i1.ID, CountedQty: fp(3)}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err == nil || !strings.Contains(err.Error(), "nicht alle Positionen") {
		t.Errorf("unvollständig gezählt: %v", err)
	}
	untouched("unvollständig")
	if err := e.count(sid, CountItemInput{ItemID: i2.ID, CountedQty: fp(4)}); err != nil {
		t.Fatal(err)
	}
	// die Prüfung bekommt nur die Zeile mit Differenz; ihr Fehler kommt unverändert zurück
	denied := errors.New("kein recht")
	err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, func(pairs []PartAtNode) error {
		if len(pairs) != 1 || pairs[0] != (PartAtNode{PartID: e.part, NodeID: e.n1}) {
			t.Errorf("Paare der Prüfung: %v", pairs)
		}
		return denied
	}, noConfirm)
	if !errors.Is(err, denied) {
		t.Errorf("Prüfung lehnt ab: %v", err)
	}
	untouched("abgelehnt")
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, nil, noConfirm); err == nil {
		t.Error("ohne Prüfung gebucht")
	}
	untouched("ohne Prüfung")
	// Der Lagerplatz des zweiten Teils ist gesperrt: Das erste Teil ist in der Transaktion schon
	// gebucht (Reihenfolge nach Teil), dann bricht die Buchung ab – auch das erste bleibt ungebucht.
	if err := e.count(sid, CountItemInput{ItemID: i2.ID, CountedQty: fp(1)}); err != nil {
		t.Fatal(err)
	}
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if tag, err := tx.Exec(ctx, `SELECT 1 FROM spare_part_stock WHERE part_id = $1 FOR UPDATE`, max(e.part, p2)); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("Lagerplatz sperren: %v %v", tag, err)
	}
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	res := make(chan error, 1)
	go func() { res <- e.svc.BookStocktakeChecked(stop, sid, e.uid, allowAll, noConfirm) }()
	if q := e.blockedBy(t, tx); !strings.Contains(q, "FROM spare_part_stock") {
		t.Errorf("die Buchung wartet nicht am Lagerplatz des zweiten Teils: %s", q)
	}
	cancel()
	if err := <-res; err == nil {
		t.Error("gebucht, obwohl der Lagerplatz gesperrt war")
	}
	_ = tx.Rollback(ctx)
	untouched("mittendrin abgebrochen")
	// danach geht es
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err != nil {
		t.Fatalf("buchen: %v", err)
	}
	e.wantStatus(t, sid, StocktakeBooked)
	e.wantStock(t, "gebucht", e.part, e.n1, 3)
	e.wantStock(t, "gebucht", p2, e.n2, 1)
	if err := e.svc.BookStocktakeChecked(ctx, uuid.NewString(), e.uid, allowAll, noConfirm); err == nil || errors.Is(err, ErrStocktakeClosed) {
		t.Errorf("unbekannte Inventur: %v", err)
	}
}

// Beim Buchen warten andere Buchungen der Orte nicht und werden abgelehnt, bis die Inventur zu ist;
// Zählen während des Buchens wartet und wird dann abgelehnt.
func TestStocktakeCountWaitsForBooking(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n1)
	it := items[0]
	if err := e.count(sid, CountItemInput{ItemID: it.ID, CountedQty: fp(3)}); err != nil {
		t.Fatal(err)
	}
	counted := make(chan error, 1)
	err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, func([]PartAtNode) error {
		go func() { counted <- e.count(sid, CountItemInput{ItemID: it.ID, CountedQty: fp(99)}) }()
		select {
		case err := <-counted:
			t.Errorf("Zählen überholt das Buchen: %v", err)
			counted <- err
		case <-time.After(500 * time.Millisecond):
		}
		return nil
	}, noConfirm)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-counted; !errors.Is(err, ErrStocktakeClosed) {
		t.Errorf("Zählen nach dem Buchen: %v", err)
	}
	if got := e.items(t, sid)[0]; *got.CountedQty != 3 {
		t.Errorf("Zeile nach dem Buchen geändert: %v", *got.CountedQty)
	}
	e.wantStock(t, "gebucht", e.part, e.n1, 3)
}

func TestStocktakeCountClosed(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	closers := map[string]func(string) error{
		"gebucht":     func(sid string) error { return e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm) },
		"abgebrochen": func(sid string) error { return e.svc.CancelStocktake(ctx, sid, e.uid, "nur zum Testen angelegt", allowCancel) },
	}
	for name, end := range closers {
		sid, items := e.stocktake(t, e.n1, e.n1)
		it := items[0]
		if err := e.count(sid, CountItemInput{ItemID: it.ID, CountedQty: fp(5)}); err != nil {
			t.Fatal(err)
		}
		if err := end(sid); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := e.count(sid, CountItemInput{ItemID: it.ID, CountedQty: fp(9)}); !errors.Is(err, ErrStocktakeClosed) {
			t.Errorf("%s, zählen: %v", name, err)
		}
		if err := e.count(sid); !errors.Is(err, ErrStocktakeClosed) {
			t.Errorf("%s, ohne Zeilen zählen: %v", name, err)
		}
		if got := e.items(t, sid)[0]; got.CountedQty == nil || *got.CountedQty != 5 {
			t.Errorf("%s: Zeile geändert: %+v", name, got)
		}
		if err := e.svc.CancelStocktake(ctx, sid, e.uid, "nur zum Testen angelegt", allowCancel); !errors.Is(err, ErrStocktakeClosed) {
			t.Errorf("%s, abbrechen: %v", name, err)
		}
		if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); !errors.Is(err, ErrStocktakeClosed) {
			t.Errorf("%s, buchen: %v", name, err)
		}
	}
	e.wantStock(t, "am Ende", e.part, e.n1, 5)
}

// Mengen und Zeilen: ein Fehler in einer Zeile, und keine wird gespeichert.
func TestStocktakeCountChecked(t *testing.T) {
	e := newLockEnv(t)
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n2)
	row, empty := itemOf(t, items, e.part, e.n1), itemOf(t, items, "", e.n2)
	for name, bad := range map[string]CountItemInput{
		"negative Menge": {ItemID: empty.ID, CountedQty: fp(-1)},
		"zu große Menge": {ItemID: empty.ID, CountedQty: fp(MaxQty + 1)},
		"fremde Zeile":   {ItemID: uuid.NewString(), CountedQty: fp(1)},
		"keine Kennung":  {ItemID: "zeile", CountedQty: fp(1)},
		"Zeile doppelt":  {ItemID: row.ID, CountedQty: fp(3)},
	} {
		err := e.count(sid, CountItemInput{ItemID: row.ID, CountedQty: fp(2)}, bad)
		if err == nil || !strings.Contains(err.Error(), "Zeile 2") {
			t.Errorf("%s: %v", name, err)
		}
		for _, it := range e.items(t, sid) {
			if it.CountedQty != nil {
				t.Errorf("%s: trotzdem gespeichert: %+v", name, it)
			}
		}
	}
	// ohne Menge: bleibt ungezählt, kein Fehler (das Fenster schickt immer alle Zeilen)
	if err := e.count(sid, CountItemInput{ItemID: strings.ToUpper(row.ID), CountedQty: fp(0)}, CountItemInput{ItemID: empty.ID}); err != nil {
		t.Fatal(err)
	}
	got := e.items(t, sid)
	if it := itemOf(t, got, e.part, e.n1); it.CountedQty == nil || *it.CountedQty != 0 || it.CountedBy == nil || *it.CountedBy != e.uid {
		t.Errorf("gezählt: %+v", it)
	}
	if it := itemOf(t, got, "", e.n2); it.CountedQty != nil {
		t.Errorf("ohne Menge gezählt: %+v", it)
	}
}

// Teil beim Zählen zuordnen: nur an Plätzen ohne Soll-Teil.
func TestStocktakeCountAssign(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVZ")
	p3, _ := e.addPart(t, "INVY")
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n2)
	row, empty := itemOf(t, items, e.part, e.n1), itemOf(t, items, "", e.n2)
	assign := func(item, part string) error {
		return e.count(sid, CountItemInput{ItemID: item, PartID: &part, CountedQty: fp(2)})
	}
	if err := assign(row.ID, p2); err == nil || !strings.Contains(err.Error(), "anderes Teil") {
		t.Errorf("anderes Teil an einer Zeile mit Soll: %v", err)
	}
	if err := assign(row.ID, strings.ToUpper(e.part)); err != nil {
		t.Errorf("dasselbe Teil: %v", err)
	}
	if err := assign(empty.ID, uuid.NewString()); err == nil || !strings.Contains(err.Error(), "Ersatzteil nicht gefunden") {
		t.Errorf("unbekanntes Teil: %v", err)
	}
	for _, p := range []string{p2, p3} { // zuordnen und neu zuordnen
		if err := assign(empty.ID, p); err != nil {
			t.Errorf("zuordnen: %v", err)
		}
		itemOf(t, e.items(t, sid), p, e.n2)
	}
	// dasselbe Teil steht am Ort schon
	extra, err := e.svc.AddStocktakeItem(ctx, sid, e.n2, p2, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	if err := assign(extra.ID, p3); err == nil || !strings.Contains(err.Error(), "schon in der Zählliste") {
		t.Errorf("doppelt am Ort: %v", err)
	}
	if err := e.count(sid, CountItemInput{ItemID: extra.ID, CountedQty: fp(0)}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "zugeordnet", p3, e.n2, 2)
	e.wantStock(t, "ergänzt und leer gezählt", p2, e.n2, 0)
}

// Zuordnen hält die Teile über den Fremdschlüssel bis zum Ende fest. Ohne feste Reihenfolge
// verklemmt das mit einer Buchung mehrerer Teile (lockPart, sortiert).
func TestStocktakeCountNoDeadlock(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVD")
	sid, items := e.stocktake(t, e.n1, e.n2)
	r1, r2 := itemOf(t, items, "", e.n1), itemOf(t, items, "", e.n2)
	low, high := min(e.part, p2), max(e.part, p2)
	tx, err := e.pool.Begin(ctx) // wie eine Buchung beider Teile
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := lockPart(ctx, tx, low); err != nil {
		t.Fatal(err)
	}
	res := make(chan error, 1)
	go func() { // in umgekehrter Reihenfolge, das zweite auch in anderer Schreibweise
		up := strings.ToUpper(low)
		res <- e.count(sid, CountItemInput{ItemID: r1.ID, PartID: &high, CountedQty: fp(1)},
			CountItemInput{ItemID: r2.ID, PartID: &up, CountedQty: fp(2)})
	}()
	e.blockedBy(t, tx)
	if err := lockPart(ctx, tx, high); err != nil {
		t.Errorf("Buchung: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Errorf("Buchung: %v", err)
	}
	if err := <-res; err != nil {
		t.Fatalf("Zählen: %v", err)
	}
	got := e.items(t, sid)
	itemOf(t, got, high, e.n1)
	itemOf(t, got, low, e.n2)
}

// Ergänzen hält nur ein Teil fest: Es wartet auf eine Buchung, verklemmt aber nicht.
func TestStocktakeAddItemWaitsForBooking(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVW")
	sid, _ := e.stocktake(t, e.n1, e.n1)
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := lockPart(ctx, tx, min(e.part, p2)); err != nil {
		t.Fatal(err)
	}
	res := make(chan error, 1)
	go func() { _, err := e.svc.AddStocktakeItem(ctx, sid, e.n1, min(e.part, p2), e.uid); res <- err }()
	e.blockedBy(t, tx)
	if err := lockPart(ctx, tx, max(e.part, p2)); err != nil {
		t.Errorf("Buchung: %v", err)
	}
	_ = tx.Commit(ctx)
	if err := <-res; err != nil {
		t.Errorf("Ergänzen: %v", err)
	}
}

// Ein veraltetes Fenster zählt keine Zeile, deren Teil sich geändert hat (seen_part_id).
func TestStocktakeCountSeenPart(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVS")
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n2)
	row, empty := itemOf(t, items, e.part, e.n1), itemOf(t, items, "", e.n2)
	if it, err := e.svc.AddStocktakeItem(ctx, sid, e.n2, p2, e.uid); err != nil || it.ID != empty.ID {
		t.Fatalf("ergänzen am leeren Platz: %+v %v", it, err)
	}
	none, up, other := "", strings.ToUpper(e.part), e.part
	first := CountItemInput{ItemID: row.ID, SeenPartID: &up, CountedQty: fp(4)}
	for name, stale := range map[string]CountItemInput{
		"als leerer Platz gezählt": {ItemID: empty.ID, SeenPartID: &none, CountedQty: fp(0)},
		"umgeordnet":               {ItemID: empty.ID, SeenPartID: &none, PartID: &other, CountedQty: fp(1)},
		"anderes Teil gesehen":     {ItemID: empty.ID, SeenPartID: &other, CountedQty: fp(1)},
	} {
		err := e.count(sid, first, stale)
		var se *StocktakeError
		if !errors.Is(err, ErrStocktakeChanged) || !errors.As(err, &se) || se.Status != 409 || !strings.HasPrefix(err.Error(), "Zeile 2: ") {
			t.Errorf("%s: %v", name, err)
		}
		for _, it := range e.items(t, sid) {
			if it.CountedQty != nil {
				t.Errorf("%s: trotzdem gespeichert: %+v", name, it)
			}
		}
	}
	itemOf(t, e.items(t, sid), p2, e.n2)
	// dieselbe Zeile zweimal: gemeldet wird die Dopplung, nicht „inzwischen geändert“ – nach dem
	// Zuordnen durch die erste stimmt das gesehene Teil der zweiten nie. Die Stelle steht auch im Fehler.
	p3, _ := e.addPart(t, "INVD")
	seen := CountItemInput{ItemID: empty.ID, SeenPartID: &p2, PartID: &p3, CountedQty: fp(1)}
	err := e.count(sid, first, seen, seen)
	var re *StocktakeRowError
	if err == nil || err.Error() != "Zeile 3: die Zeile kommt mehrfach vor" || !errors.As(err, &re) || re.Row != 3 {
		t.Errorf("Zeile zweimal: %v", err)
	}
	// ohne Menge ändert sich nichts – keine Ablehnung; richtig gesehen oder ohne Angabe: gezählt
	if err := e.count(sid, first, CountItemInput{ItemID: empty.ID, SeenPartID: &none}); err != nil {
		t.Errorf("ohne Menge: %v", err)
	}
	for name, ok := range map[string]CountItemInput{
		"richtig gesehen": {ItemID: empty.ID, SeenPartID: &p2, CountedQty: fp(2)},
		"ohne Angabe":     {ItemID: empty.ID, CountedQty: fp(3)},
	} {
		if err := e.count(sid, ok); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Menge an einem leeren Platz ohne Teil: speichern ja, buchen nein – sie ginge sonst still verloren.
func TestStocktakeBookQtyWithoutPart(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n2)
	row, empty := itemOf(t, items, e.part, e.n1), itemOf(t, items, "", e.n2)
	count := func(q float64, part *string) {
		t.Helper()
		if err := e.count(sid, CountItemInput{ItemID: row.ID, CountedQty: fp(3)}, CountItemInput{ItemID: empty.ID, PartID: part, CountedQty: fp(q)}); err != nil {
			t.Fatal(err)
		}
	}
	count(4, nil)
	err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm)
	want := "am Lagerort " + empty.StorageName + " wurde eine Menge ohne Ersatzteil gezählt – bitte ein Teil zuordnen oder 0 eintragen"
	var se *StocktakeError
	if !errors.As(err, &se) || se.Status != 400 || err.Error() != want {
		t.Errorf("Menge ohne Teil: %v, erwartet %q", err, want)
	}
	e.wantStatus(t, sid, StocktakeOpen)
	e.wantStock(t, "Menge ohne Teil", e.part, e.n1, 5)
	// 0 eingetragen: geht
	count(0, nil)
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err != nil {
		t.Errorf("leerer Platz mit 0: %v", err)
	}
	e.wantStock(t, "gebucht", e.part, e.n1, 3)
}

func TestStocktakeAddItem(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, no := e.addPart(t, "INVA")
	p3, _ := e.addPart(t, "INVC")
	e.put(t, e.part, e.n1, 5)
	sid, _ := e.stocktake(t, e.n1, e.n1)
	it, err := e.svc.AddStocktakeItem(ctx, sid, strings.ToUpper(e.n1), p2, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID == "" || it.SessionID != sid || it.StorageNodeID != e.n1 || it.PartID == nil || *it.PartID != p2 ||
		it.ExpectedQty != 0 || it.CountedQty != nil || it.PartNumber != no || it.StorageName == "" {
		t.Errorf("neue Zeile: %+v", it)
	}
	if got := itemOf(t, e.items(t, sid), p2, e.n1); got.ID != it.ID {
		t.Errorf("gespeichert: %+v", got)
	}
	for name, c := range map[string][3]string{
		"fremder Ort":        {e.n2, p3, "gehört nicht zu dieser Inventur"},
		"doppelt (Soll)":     {e.n1, e.part, "schon in der Zählliste"},
		"doppelt (ergänzt)":  {e.n1, p2, "schon in der Zählliste"},
		"unbekanntes Teil":   {e.n1, uuid.NewString(), "Ersatzteil nicht gefunden"},
		"Teil keine Kennung": {e.n1, "teil", "Ersatzteil nicht gefunden"},
	} {
		if _, err := e.svc.AddStocktakeItem(ctx, sid, c[0], c[1], e.uid); err == nil || !strings.Contains(err.Error(), c[2]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := len(e.items(t, sid)); n != 2 {
		t.Errorf("%d Zeilen, erwartet 2", n)
	}
	// ergänztes Teil zählen und buchen: Zugang am Ort
	for _, x := range e.items(t, sid) {
		if err := e.count(sid, CountItemInput{ItemID: x.ID, CountedQty: fp(x.ExpectedQty + 2)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err != nil {
		t.Fatal(err)
	}
	e.wantStock(t, "Soll-Teil", e.part, e.n1, 7)
	e.wantStock(t, "ergänzt", p2, e.n1, 2)
	if _, err := e.svc.AddStocktakeItem(ctx, sid, e.n1, p3, e.uid); !errors.Is(err, ErrStocktakeClosed) {
		t.Errorf("nach dem Buchen: %v", err)
	}
}

// An einem leeren Platz übernimmt das ergänzte Teil dessen ungezählte Zeile – sonst bliebe
// „leerer Platz“ offen und sperrte das Buchen.
func TestStocktakeAddItemEmptyPlace(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVE")
	sid, items := e.stocktake(t, e.n1, e.n1)
	if len(items) != 1 || items[0].PartID != nil {
		t.Fatalf("leerer Platz: %+v", items)
	}
	it, err := e.svc.AddStocktakeItem(ctx, sid, e.n1, e.part, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID != items[0].ID || len(e.items(t, sid)) != 1 {
		t.Errorf("leerer Platz nicht übernommen: %+v", it)
	}
	if it, err = e.svc.AddStocktakeItem(ctx, sid, e.n1, p2, e.uid); err != nil || len(e.items(t, sid)) != 2 || it.ID == items[0].ID {
		t.Errorf("zweites Teil am Platz: %+v %v", it, err)
	}
}

// Nach dem Buchen oder Abbrechen steht fest, wer die Inventur wann geschlossen hat.
func TestStocktakeClosedBy(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	for want, end := range map[StocktakeStatus]func(sid string) error{
		StocktakeCancelled: func(sid string) error { return e.svc.CancelStocktake(ctx, sid, e.uid, "nur zum Testen angelegt", allowCancel) },
		StocktakeBooked: func(sid string) error {
			if err := e.count(sid, CountItemInput{ItemID: e.items(t, sid)[0].ID, CountedQty: fp(0)}); err != nil {
				return err
			}
			return e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm)
		},
	} {
		sid, _ := e.stocktake(t, e.n1, e.n1)
		if err := end(sid); err != nil {
			t.Fatal(err)
		}
		s, err := e.svc.GetStocktakeSession(ctx, sid)
		if err != nil || s.Status != want || s.BookedBy == nil || *s.BookedBy != e.uid || s.BookedAt == nil || time.Since(*s.BookedAt) > time.Minute {
			t.Errorf("%s: %+v %v", want, s, err)
		}
	}
}

// Die Inventur umfasst alle Orte des Bereichs: Blatt-Orte immer, Orte mit Unterorten mit ihrem
// eigenen Bestand. Leere Oberorte und inaktive Orte erzeugen keine Zeile.
func TestStocktakeInnerNodes(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	child := func(parent string) string {
		t.Helper()
		var id string
		if err := e.pool.QueryRow(ctx, `INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ('INVL Fach '||$1::text, 'fach', $1::uuid, $2::uuid) RETURNING id::text`, parent, e.uid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			bg := context.Background()
			_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Nodes: []string{id}})
			_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE storage_node_id = $1::uuid`, id)
			_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, id)
		})
		return id
	}
	f1, f2, off := child(e.n1), child(e.n2), child(e.n2)
	e.put(t, e.part, e.parent, 4) // am gewählten Ort selbst
	e.put(t, e.part, e.n1, 2)     // an einem mittleren Ort
	e.put(t, e.part, off, 9)
	if _, err := e.pool.Exec(ctx, `UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, off); err != nil {
		t.Fatal(err)
	}
	all := func(ids ...string) string { slices.Sort(ids); return strings.Join(ids, ",") }
	for _, c := range []struct {
		name, from, to string
		nodes          string
		rows           map[string]float64 // Ort → Soll
	}{
		{"Bereich von – bis", e.n1, e.n2, all(e.n1, e.n2, f1, f2), map[string]float64{e.n1: 2, f1: 0, f2: 0}},
		{"gewählter Ort", e.parent, e.parent, all(e.parent, e.n1, e.n2, f1, f2), map[string]float64{e.parent: 4, e.n1: 2, f1: 0, f2: 0}},
	} {
		no := errors.New("kein recht") // die Rechteprüfung bekommt auch leere Oberorte
		if _, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: c.from, ToNodeID: c.to}, e.uid, func(nodes []string) error {
			if all(nodes...) != c.nodes {
				t.Errorf("%s, Orte: %v", c.name, nodes)
			}
			return no
		}); err != no {
			t.Errorf("%s: abgelehnte Prüfung: %v", c.name, err)
		}
		sid, items := e.stocktake(t, c.from, c.to)
		got := map[string]float64{}
		for _, it := range items {
			got[it.StorageNodeID] = it.ExpectedQty
			if (it.PartID == nil) != (it.ExpectedQty == 0) {
				t.Errorf("%s: Zeile %+v", c.name, it)
			}
		}
		if len(items) != len(c.rows) || !maps.Equal(got, c.rows) {
			t.Errorf("%s: Zeilen %v, erwartet %v", c.name, got, c.rows)
		}
		for node := range c.rows {
			if _, err := e.svc.Book(ctx, e.in(node), e.uid); err == nil {
				t.Errorf("%s: an %s lässt sich während der Inventur buchen", c.name, node)
			}
		}
		// überschneidet sich mit der laufenden am mittleren Ort
		if _, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: e.n1, ToNodeID: e.n1}, e.uid, allowNodes); err == nil || !strings.Contains(err.Error(), "laufende Inventur") {
			t.Errorf("%s: zweite Inventur %v", c.name, err)
		}
		if c.from == e.n1 {
			if err := e.svc.CancelStocktake(ctx, sid, e.uid, "nur zum Testen angelegt", allowCancel); err != nil {
				t.Fatal(err)
			}
			continue
		}
		var in []CountItemInput
		for _, it := range items {
			in = append(in, CountItemInput{ItemID: it.ID, CountedQty: fp(max(it.ExpectedQty-1, 0))})
		}
		if err := e.count(sid, in...); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.BookStocktakeChecked(ctx, sid, e.uid, allowAll, noConfirm); err != nil {
			t.Fatal(err)
		}
		e.wantStock(t, "gewählter Ort", e.part, e.parent, 3)
		e.wantStock(t, "mittlerer Ort", e.part, e.n1, 1)
	}
}

// Eine Menge, die der Absender nicht gesehen hat, wird nicht still überschrieben.
func TestStocktakeCountSeenQty(t *testing.T) {
	e := newLockEnv(t)
	p2, _ := e.addPart(t, "INVQ")
	e.put(t, e.part, e.n1, 5)
	e.put(t, p2, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n1)
	row, other := itemOf(t, items, e.part, e.n1), itemOf(t, items, p2, e.n1)
	s := func(v string) *string { return &v }
	send := func(seen *string, qty float64) error {
		return e.count(sid, CountItemInput{ItemID: other.ID, CountedQty: fp(1)}, CountItemInput{ItemID: row.ID, SeenPartID: &e.part, SeenCountedQty: seen, CountedQty: fp(qty)})
	}
	want := func(name string, qty float64) {
		t.Helper()
		if it := itemOf(t, e.items(t, sid), e.part, e.n1); it.CountedQty == nil || *it.CountedQty != qty {
			t.Errorf("%s: gespeichert %+v, erwartet %v", name, it.CountedQty, qty)
		}
	}
	changed := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrStocktakeChanged) || !strings.HasPrefix(err.Error(), "Zeile 2: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := send(s(""), 2.5); err != nil { // noch nicht gezählt, wie gesehen
		t.Fatal(err)
	}
	if err := e.count(sid, CountItemInput{ItemID: other.ID, CountedQty: fp(3)}); err != nil {
		t.Fatal(err)
	}
	changed("als ungezählt gesehen", send(s(""), 4))
	changed("andere Menge gesehen", send(s("2,499"), 4))
	want("nach Ablehnung", 2.5)
	if it := itemOf(t, e.items(t, sid), p2, e.n1); *it.CountedQty != 3 {
		t.Errorf("trotz Ablehnung gespeichert: %v", *it.CountedQty)
	}
	var se *StocktakeError
	if err := send(s("zwei"), 4); !errors.As(err, &se) || se.Status != 400 {
		t.Errorf("gesehene Menge ungültig: %v", err)
	}
	for _, c := range []struct {
		name string
		seen *string
		qty  float64
	}{
		{"beide dasselbe gezählt", s(""), 2.5},
		{"dasselbe auf drei Stellen", s("9"), 2.5000001},
		{"gesehen mit Komma", s("2,500"), 4},
		{"gesehen mit Punkt", s(" 4.0004 "), 6},
		{"ohne Angabe", nil, 7},
	} {
		if err := send(c.seen, c.qty); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		want(c.name, math.Round(c.qty*1000)/1000)
	}
	changed("noch nie gezählt gesehen", send(s(""), 8))
}

// Haben zwei Personen dieselbe Menge gezählt, ist das nur dann kein Konflikt, wenn die Zeile auch
// ihr Teil behält – sonst stünde die Menge der ersten plötzlich bei einem anderen Teil.
func TestStocktakeCountSeenQtyOtherPart(t *testing.T) {
	e := newLockEnv(t)
	q, _ := e.addPart(t, "INVO")
	sid, items := e.stocktake(t, e.n1, e.n1) // leerer Platz
	row := items[0].ID
	empty := ""
	if err := e.count(sid, CountItemInput{ItemID: row, PartID: &e.part, SeenPartID: &empty, SeenCountedQty: &empty, CountedQty: fp(5)}); err != nil {
		t.Fatal(err)
	}
	if err := e.count(sid, CountItemInput{ItemID: row, PartID: &q, SeenPartID: &e.part, SeenCountedQty: &empty, CountedQty: fp(5)}); !errors.Is(err, ErrStocktakeChanged) {
		t.Errorf("anderes Teil mit derselben Menge: %v, erwartet „inzwischen geändert“", err)
	}
	if it := itemOf(t, e.items(t, sid), e.part, e.n1); it.CountedQty == nil || *it.CountedQty != 5 {
		t.Errorf("Zeile: %+v", it)
	}
	// dasselbe Teil, dieselbe Menge: kein Konflikt; gesehene Menge stimmt: Umstellen geht
	if err := e.count(sid, CountItemInput{ItemID: row, PartID: &e.part, SeenPartID: &e.part, SeenCountedQty: &empty, CountedQty: fp(5)}); err != nil {
		t.Errorf("dasselbe Teil: %v", err)
	}
	seen := "5"
	if err := e.count(sid, CountItemInput{ItemID: row, PartID: &q, SeenPartID: &e.part, SeenCountedQty: &seen, CountedQty: fp(5)}); err != nil {
		t.Errorf("umstellen mit gesehener Menge: %v", err)
	}
}

// Anlegen: Geprüft werden genau die Orte, aus denen die Inventur entsteht. Ändert sich der Bereich
// zwischen Prüfung und Inventursperre, entsteht keine. Ohne Prüfung geht nichts.
func TestStocktakeCreateChecked(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	e.put(t, e.part, e.n2, 3)
	if _, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: e.n1, ToNodeID: e.n1}, e.uid, nil); err == nil {
		t.Fatal("ohne Prüfung der Rechte angelegt")
	}
	for _, c := range []struct {
		name, from, to, change, undo string
	}{
		{"Ort kommt dazu", e.n1, e.n1, `UPDATE storage_nodes SET parent_id = $1::uuid WHERE id = $2::uuid`, `UPDATE storage_nodes SET parent_id = $3::uuid WHERE id = $2::uuid AND $1::uuid IS NOT NULL`},
		{"Ort ausgeblendet", e.parent, e.parent, `UPDATE storage_nodes SET active = false WHERE id = $2::uuid AND $1::uuid IS NOT NULL`, `UPDATE storage_nodes SET active = true WHERE id = $2::uuid AND $1::uuid IS NOT NULL AND $3::uuid IS NOT NULL`},
		{"gewählter Ort ausgeblendet", e.n2, e.n2, `UPDATE storage_nodes SET active = false WHERE id = $2::uuid AND $1::uuid IS NOT NULL`, `UPDATE storage_nodes SET active = true WHERE id = $2::uuid AND $1::uuid IS NOT NULL AND $3::uuid IS NOT NULL`},
	} {
		_, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: c.from, ToNodeID: c.to}, e.uid, func([]string) error {
			_, err := e.pool.Exec(ctx, c.change, e.n1, e.n2)
			return err
		})
		var se *StocktakeError
		if !errors.As(err, &se) || se.Status != 409 || !strings.Contains(se.Msg, "Bereich hat sich gerade geändert") {
			t.Errorf("%s: %v, erwartet „Bereich hat sich gerade geändert“", c.name, err)
		}
		if n := e.num(t, `SELECT COUNT(*)::float8 FROM inventory_sessions WHERE created_by = $1::uuid`, e.uid); n != 0 {
			t.Errorf("%s: trotzdem angelegt", c.name)
			_ = testdb.PurgeStock(ctx, e.pool, testdb.Scope{SessionsBy: e.uid})
		}
		if _, err := e.pool.Exec(ctx, c.undo, e.n1, e.n2, e.parent); err != nil {
			t.Fatal(err)
		}
	}
	if _, items := e.stocktake(t, e.parent, e.parent); len(items) != 2 {
		t.Errorf("unverändert: %d Zeilen, erwartet 2", len(items))
	}
}
