//go:build integration

// Kern Inventur als Nachweis (Inventur Paket A, Aufgabe 4): Nummer, Zähleinträge, Bestätigung,
// Buchen mit den Arten „count“ und „inventory“, Abbrechen mit Grund, Storno der ganzen Inventur.
package inventory

import (
	"context"
	"errors"
	"pdh/pkg/testdb"
	"regexp"
	"strings"
	"testing"
)

var stocktakeNumberRe = regexp.MustCompile(`^INV-\d{4}(-\d{2}|R)?-\d{4,}$`)

// person: zweite Person neben e.uid.
func (e *lockEnv) person(t *testing.T, name string) string {
	t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text || gen_random_uuid()::text, gen_random_uuid()::text || '@x', 'x', $1::text, 'Zählt', 'admin', '', '') RETURNING id::text`,
		name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// Zähleinträge verweisen auf die Person – erst die Inventur wegräumen
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{SessionsBy: e.uid})
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
	return id
}

func (e *lockEnv) text(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *lockEnv) countAs(t *testing.T, uid, sid, item string, q float64) {
	t.Helper()
	if err := e.svc.SubmitCounts(context.Background(), sid, &SubmitCountsInput{Items: []CountItemInput{{ItemID: item, CountedQty: fp(q)}}}, uid); err != nil {
		t.Fatal(err)
	}
}

func (e *lockEnv) book(sid string, opts ...BookStocktakeOpts) error {
	return e.svc.BookStocktakeChecked(context.Background(), sid, e.uid, func([]PartAtNode) error { return nil }, opts...)
}

func (e *lockEnv) confirm(t *testing.T, sid string, uids ...string) {
	t.Helper()
	for _, u := range uids {
		if err := e.svc.ConfirmStocktake(context.Background(), sid, u); err != nil {
			t.Fatal(err)
		}
	}
}

func allowCancel(StocktakeCancelInfo) error { return nil }

func stocktakeStatusOf(err error) int {
	var se *StocktakeError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

func TestNachweisNumberAndCountEntries(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n1)
	s, err := e.svc.GetStocktakeSession(ctx, sid)
	if err != nil || !stocktakeNumberRe.MatchString(s.Number) {
		t.Fatalf("Nummer: %+v (%v)", s, err)
	}
	row := itemOf(t, items, e.part, e.n1).ID
	seen, qty := "", 4.0
	if err := e.svc.SubmitCounts(ctx, sid, &SubmitCountsInput{Source: CountSourcePage, Items: []CountItemInput{{ItemID: row, SeenCountedQty: &seen, CountedQty: &qty}}}, e.uid); err != nil {
		t.Fatal(err)
	}
	seen, qty = "4", 3
	if err := e.svc.SubmitCounts(ctx, sid, &SubmitCountsInput{Items: []CountItemInput{{ItemID: row, SeenCountedQty: &seen, CountedQty: &qty}}}, e.uid); err != nil {
		t.Fatal(err)
	}
	got := e.text(t, `SELECT string_agg(source || ':' || counted_qty::float8::text || ':' || COALESCE(seen_qty::float8::text, '-') || ':' || part_id::text, ' ' ORDER BY counted_at)
		FROM inventory_count_entries WHERE session_id = $1::uuid`, sid)
	if want := "page:4:-:" + e.part + " api:3:4:" + e.part; got != want {
		t.Errorf("Zähleinträge %q, erwartet %q", got, want)
	}
	p2, _ := e.addPart(t, "INVE")
	if _, err := e.svc.AddStocktakeItem(ctx, sid, e.n1, p2, e.uid); err != nil {
		t.Fatal(err)
	}
	ev := e.text(t, `SELECT string_agg(kind, ' ' ORDER BY created_at, id) FROM inventory_session_events WHERE session_id = $1::uuid AND user_id = $2::uuid`, sid, e.uid)
	if ev != "created counted counted item_added" {
		t.Errorf("Verlauf: %q", ev)
	}
}

func TestNachweisConfirmationBeforeBooking(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVF")
	e.put(t, e.part, e.n1, 5)
	e.put(t, p2, e.n2, 4)
	sid, items := e.stocktake(t, e.n1, e.n2)
	ben := e.person(t, "Ben")
	e.countAs(t, e.uid, sid, itemOf(t, items, e.part, e.n1).ID, 5)
	e.countAs(t, ben, sid, itemOf(t, items, p2, e.n2).ID, 4)

	if err := e.svc.ConfirmStocktake(ctx, sid, e.person(t, "Cem")); stocktakeStatusOf(err) != 400 {
		t.Errorf("bestätigen ohne gezählt zu haben: %v", err)
	}
	err := e.book(sid)
	var un *StocktakeUnconfirmedError
	if !errors.As(err, &un) || stocktakeStatusOf(err) != 409 || len(un.Names) != 2 || !strings.Contains(err.Error(), "Ben Zählt") {
		t.Fatalf("ohne Bestätigungen: %v", err)
	}
	e.confirm(t, sid, e.uid, ben, ben) // zweimal bestätigen legt nichts doppelt an
	if n := e.text(t, `SELECT count(*)::text FROM inventory_confirmations WHERE session_id = $1::uuid`, sid); n != "2" {
		t.Errorf("%s Bestätigungen, erwartet 2", n)
	}
	// Nachzählung macht die Bestätigung wieder offen (FE-28)
	e.countAs(t, ben, sid, itemOf(t, items, p2, e.n2).ID, 3)
	counters, err := e.svc.StocktakeCounters(ctx, sid)
	if err != nil || len(counters) != 2 {
		t.Fatalf("Zählende: %v %v", counters, err)
	}
	for _, c := range counters {
		if c.Confirmed != (c.UserID == e.uid) {
			t.Errorf("Bestätigt bei %s: %v", c.Name, c.Confirmed)
		}
	}
	if err := e.book(sid); !errors.As(err, &un) || len(un.Names) != 1 {
		t.Fatalf("nach der Nachzählung: %v", err)
	}
	if err := e.book(sid, BookStocktakeOpts{WithoutConfirmationReason: "  kurz  "}); !errors.As(err, &un) {
		t.Errorf("zu kurzer Grund: %v", err)
	}
	e.wantStatus(t, sid, StocktakeOpen)
	if err := e.book(sid, BookStocktakeOpts{WithoutConfirmationReason: "Ben ist im Urlaub"}); err != nil {
		t.Fatal(err)
	}
	got := e.text(t, `SELECT reason || '|' || (details->'missing'->>0) FROM inventory_session_events WHERE session_id = $1::uuid AND kind = 'booked_unconfirmed'`, sid)
	if want := "Ben ist im Urlaub|" + ben; got != want {
		t.Errorf("Ausnahme im Verlauf: %q, erwartet %q", got, want)
	}
}

func TestNachweisBookCountAndInventory(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	p2, _ := e.addPart(t, "INVG")
	e.put(t, e.part, e.n1, 5)
	e.put(t, p2, e.n1, 4)
	e.text(t, `UPDATE spare_parts SET price = 2.5 WHERE id = $1::uuid RETURNING id::text`, e.part)
	sid, items := e.stocktake(t, e.n1, e.n1)
	e.countAs(t, e.uid, sid, itemOf(t, items, e.part, e.n1).ID, 3)
	e.countAs(t, e.uid, sid, itemOf(t, items, p2, e.n1).ID, 4)
	e.confirm(t, sid, e.uid)
	if err := e.book(sid); err != nil {
		t.Fatal(err)
	}
	number := e.text(t, `SELECT number FROM inventory_sessions WHERE id = $1::uuid`, sid)
	for part, want := range map[string]string{
		e.part: "inventory 2 5 3 Inventur " + number,
		p2:     "count 0 4 4 Inventur " + number,
	} {
		got := e.text(t, `SELECT concat_ws(' ', type::text, abs(qty)::float8, qty_before::float8, qty_after::float8, reference)
			FROM stock_movements WHERE stocktake_id = $1::uuid AND part_id = $2::uuid`, sid, part)
		if strings.Replace(got, "-2 ", "2 ", 1) != want {
			t.Errorf("Buchung %q, erwartet %q", got, want)
		}
	}
	got := e.text(t, `SELECT string_agg(concat_ws(':', COALESCE(unit_price::float8::text, '-'), price_source), ' ' ORDER BY expected_qty DESC)
		FROM inventory_session_items WHERE session_id = $1::uuid`, sid)
	if got != "2.5:master -:none" {
		t.Errorf("Preise der Zeilen: %q", got)
	}
	if n := e.text(t, `SELECT count(*)::text FROM spare_part_stock WHERE last_counted_session_id = $1::uuid AND last_counted_at IS NOT NULL`, sid); n != "2" {
		t.Errorf("zuletzt gezählt: %s Plätze, erwartet 2", n)
	}
	if n, err := e.svc.StocktakeWithoutPrice(ctx, sid); err != nil || n != 0 {
		t.Errorf("ohne Preis (nur Abweichungen zählen): %d %v", n, err)
	}
}

// Gesperrtes Teil: ohne Abweichung geht das Buchen (count), mit Abweichung nennt es die Position.
func TestNachweisBookLockedPart(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n1)
	row := itemOf(t, items, e.part, e.n1).ID
	e.countAs(t, e.uid, sid, row, 4)
	e.confirm(t, sid, e.uid)
	e.text(t, `UPDATE spare_parts SET locked_at = now() WHERE id = $1::uuid RETURNING id::text`, e.part)
	err := e.book(sid)
	var lk *StocktakeLockedError
	if !errors.As(err, &lk) {
		t.Fatalf("gesperrtes Teil mit Abweichung: %v", err)
	}
	shown := e.svc.BookRefusal(ctx, sid, err, func([]*StocktakeItem) error { return nil })
	if stocktakeStatusOf(shown) != 409 || !strings.Contains(shown.Error(), "Sperrtest") || !strings.Contains(shown.Error(), "gesperrt") {
		t.Errorf("Meldung: %v", shown)
	}
	neutral := e.svc.BookRefusal(ctx, sid, err, func(its []*StocktakeItem) error {
		for _, it := range its {
			it.PartHidden = true
		}
		return nil
	})
	if strings.Contains(neutral.Error(), "Sperrtest") || !strings.Contains(neutral.Error(), "gesperrt") {
		t.Errorf("neutrale Meldung: %v", neutral)
	}
	e.countAs(t, e.uid, sid, row, 5)
	e.confirm(t, sid, e.uid)
	if err := e.book(sid); err != nil {
		t.Errorf("gesperrtes Teil ohne Abweichung: %v", err)
	}
}

func TestNachweisCancelNeedsReason(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n1)
	var seen []StocktakeCancelInfo
	check := func(i StocktakeCancelInfo) error { seen = append(seen, i); return nil }
	if err := e.svc.CancelStocktake(ctx, sid, e.uid, "zu kurz", check); stocktakeStatusOf(err) != 400 {
		t.Errorf("kurzer Grund: %v", err)
	}
	if err := e.svc.CancelStocktake(ctx, sid, e.uid, "falschen Ort gewählt", nil); err == nil {
		t.Error("ohne Rechteprüfung abgebrochen")
	}
	deny := StocktakeDenied(403, "nein")
	if err := e.svc.CancelStocktake(ctx, sid, e.uid, "falschen Ort gewählt", func(StocktakeCancelInfo) error { return deny }); !errors.Is(err, deny) {
		t.Errorf("abgelehnt: %v", err)
	}
	e.wantStatus(t, sid, StocktakeOpen)
	e.countAs(t, e.uid, sid, itemOf(t, items, e.part, e.n1).ID, 5)
	if err := e.svc.CancelStocktake(ctx, sid, e.uid, "  falschen Ort gewählt ", check); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].CreatedBy != e.uid || !seen[0].Counted {
		t.Errorf("Angaben an die Prüfung: %+v", seen)
	}
	s, err := e.svc.GetStocktakeSession(ctx, sid)
	if err != nil || s.Status != StocktakeCancelled || s.CancelReason != "falschen Ort gewählt" || s.CancelledBy == nil || *s.CancelledBy != e.uid || s.CancelledAt == nil {
		t.Errorf("abgebrochen: %+v (%v)", s, err)
	}
	if got := e.text(t, `SELECT reason FROM inventory_session_events WHERE session_id = $1::uuid AND kind = 'cancelled'`, sid); got != "falschen Ort gewählt" {
		t.Errorf("Verlauf: %q", got)
	}
}

// booked: Inventur über n1 mit dem Teil (Soll 5), gezählt q, gebucht.
func (e *lockEnv) booked(t *testing.T, q float64) string {
	t.Helper()
	sid, items := e.stocktake(t, e.n1, e.n1)
	e.countAs(t, e.uid, sid, itemOf(t, items, e.part, e.n1).ID, q)
	e.confirm(t, sid, e.uid)
	if err := e.book(sid); err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestNachweisReverse(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	first := e.booked(t, 5) // nur count
	sid := e.booked(t, 8)
	e.wantStock(t, "gebucht", e.part, e.n1, 8)

	if _, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "kurz", ReverseStocktakeOpts{}); stocktakeStatusOf(err) != 400 {
		t.Errorf("ohne Grund: %v", err)
	}
	// solange am Bereich eine andere Inventur läuft, geht es nicht
	other, _ := e.stocktake(t, e.n1, e.n1)
	if _, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "falsches Regal gezählt", ReverseStocktakeOpts{}); stocktakeStatusOf(err) != 409 || !strings.Contains(err.Error(), "INV-") {
		t.Errorf("bei offener Inventur: %v", err)
	}
	if err := e.svc.CancelStocktake(ctx, other, e.uid, "nur zum Prüfen angelegt", allowCancel); err != nil {
		t.Fatal(err)
	}
	// inzwischen entnommen: das Storno ginge ins Minus und fragt nach
	if _, err := e.svc.Book(ctx, &BookMovementInput{PartID: e.part, Type: MovementOut, Qty: 7, StorageNodeID: e.n1}, e.uid); err != nil {
		t.Fatal(err)
	}
	var neg *NegativeStockError
	if _, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "falsches Regal gezählt", ReverseStocktakeOpts{}); !errors.As(err, &neg) {
		t.Fatalf("Minusbestand: %v", err)
	}
	e.wantStatus(t, sid, StocktakeBooked)
	moves, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "falsches Regal gezählt", ReverseStocktakeOpts{AllowNegative: true})
	if err != nil || len(moves) != 1 || moves[0].Type != MovementStorno {
		t.Fatalf("Storno: %v %v", moves, err)
	}
	e.wantStock(t, "storniert", e.part, e.n1, -2)
	e.wantStatus(t, sid, StocktakeReversed)
	s, err := e.svc.GetStocktakeSession(ctx, sid)
	if err != nil || s.ReversedReason != "falsches Regal gezählt" || s.ReversedBy == nil || s.ReversedAt == nil {
		t.Errorf("Angaben: %+v (%v)", s, err)
	}
	if got := e.text(t, `SELECT last_counted_session_id::text FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, e.part, e.n1); got != first {
		t.Errorf("zuletzt gezählt: %s, erwartet die ältere Inventur", got)
	}
	if _, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "noch einmal bitte", ReverseStocktakeOpts{}); stocktakeStatusOf(err) != 409 {
		t.Errorf("zweimal: %v", err)
	}
	// die reine Zählung lässt sich auch stornieren: nichts zu buchen
	moves, err = e.svc.ReverseStocktake(ctx, first, e.uid, "doppelt angelegt gewesen", ReverseStocktakeOpts{})
	if err != nil || len(moves) != 0 {
		t.Errorf("Storno ohne Abweichung: %v %v", moves, err)
	}
	if got := e.text(t, `SELECT COALESCE(last_counted_session_id::text, 'nie') FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, e.part, e.n1); got != "nie" {
		t.Errorf("zuletzt gezählt: %s", got)
	}
}

// Alte Inventur, deren Buchungen nicht zugeordnet sind (FE-33): nicht als Ganzes stornierbar.
func TestNachweisReverseLegacyRefused(t *testing.T) {
	e := newLockEnv(t)
	ctx := context.Background()
	e.put(t, e.part, e.n1, 5)
	sid, items := e.stocktake(t, e.n1, e.n1)
	e.countAs(t, e.uid, sid, itemOf(t, items, e.part, e.n1).ID, 2)
	e.text(t, `UPDATE inventory_sessions SET status = 'booked', booked_by = $2::uuid, booked_at = now() WHERE id = $1::uuid RETURNING id::text`, sid, e.uid)
	if _, err := e.svc.ReverseStocktake(ctx, sid, e.uid, "falsches Regal gezählt", ReverseStocktakeOpts{}); stocktakeStatusOf(err) != 409 || !strings.Contains(err.Error(), "nicht eindeutig zugeordnet") {
		t.Errorf("Altbestand: %v", err)
	}
	e.wantStatus(t, sid, StocktakeBooked)
}
