//go:build integration

// Buchungen des Werkzeugarchivs gegen eine echte Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/core/tooling/
package tooling

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

type env struct {
	t                  *testing.T
	pool               *pgxpool.Pool
	user, infra, store string
	kind, other        string
	change, retire     string
	place, place2      string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunMigrations(ctx, pool, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, pool: pool, user: "00000000-0000-4000-8000-00000000d0d1"}
	e.infra = e.id(`INSERT INTO infrastructure (name, type) VALUES ('WZ-Säge ' || gen_random_uuid(), 'plant') RETURNING id::text`)
	e.store = e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('WZ-Regal ' || gen_random_uuid(), 'regal', $1) RETURNING id::text`, e.user)
	e.kind = e.id(`INSERT INTO tooling_kinds (name) VALUES ('Band ' || gen_random_uuid()) RETURNING id::text`)
	e.other = e.id(`INSERT INTO tooling_kinds (name, sharpenable) VALUES ('Bohrer ' || gen_random_uuid(), false) RETURNING id::text`)
	e.change = e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('change', 'Nagel ' || gen_random_uuid()) RETURNING id::text`)
	e.retire = e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('retire', 'Riss ' || gen_random_uuid()) RETURNING id::text`)
	e.place = e.newPlace("Band oben")
	e.place2 = e.newPlace("Band unten")
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM tooling_order_items WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id IN ($1, $2))`,
			`DELETE FROM tooling_events WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id IN ($1, $2))`,
			`DELETE FROM tooling_uses WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id IN ($1, $2))`,
			`DELETE FROM tooling_items WHERE kind_id IN ($1, $2)`,
			`DELETE FROM tooling_places WHERE kind_id IN ($1, $2)`,
			`DELETE FROM tooling_kinds WHERE id IN ($1, $2)`,
		} {
			if _, err := pool.Exec(ctx, q, e.kind, e.other); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
		_, _ = pool.Exec(ctx, `DELETE FROM tooling_reasons WHERE id IN ($1, $2)`, e.change, e.retire)
		_, _ = pool.Exec(ctx, `DELETE FROM infrastructure WHERE id = $1`, e.infra)
		_, _ = pool.Exec(ctx, `DELETE FROM storage_nodes WHERE id = $1`, e.store)
	})
	return e
}

func (e *env) id(q string, args ...any) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&id); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	return id
}

func (e *env) newPlace(name string) string {
	return e.id(`INSERT INTO tooling_places (infrastructure_id, name, kind_id) VALUES ($1, $2, $3) RETURNING id::text`, e.infra, name, e.kind)
}

func (e *env) tx(fn func(pgx.Tx) error) error {
	ctx := context.Background()
	return pgx.BeginFunc(ctx, e.pool, fn)
}

func (e *env) item(in NewItem) string {
	e.t.Helper()
	if in.Name == "" {
		in.Name = "Testband"
	}
	if in.KindID == "" {
		in.KindID = e.kind
	}
	if in.StorageID == "" {
		in.StorageID = e.store
	}
	in.By = e.user
	var id string
	if err := e.tx(func(tx pgx.Tx) (err error) { id, err = Create(context.Background(), tx, in); return }); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) change1(in ChangeInput) (ChangeResult, error) {
	in.By = e.user
	if in.PlaceID == "" {
		in.PlaceID = e.place
	}
	if in.Stamp == "" {
		in.Stamp = e.stamp(in.ExpectUse)
	}
	var res ChangeResult
	err := e.tx(func(tx pgx.Tx) (err error) { res, err = Change(context.Background(), tx, in); return })
	return res, err
}

func (e *env) stamp(use string) string {
	if use == "" {
		return ""
	}
	s, err := UseStamp(context.Background(), e.pool, use)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// last: Kennung des letzten Schritts, wie sie ein Formular mitschickt.
func (e *env) last(item string) string {
	e.t.Helper()
	var s Step
	if err := e.tx(func(tx pgx.Tx) (err error) { s, err = LastStep(context.Background(), tx, item); return }); err != nil {
		e.t.Fatal(err)
	}
	return s.ID
}

func (e *env) mustChange(in ChangeInput) ChangeResult {
	e.t.Helper()
	res, err := e.change1(in)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *env) status(item string) string {
	return e.id(`SELECT status FROM tooling_items WHERE id = $1`, item)
}

func (e *env) wantStatus(item, want string) {
	e.t.Helper()
	if got := e.status(item); got != want {
		e.t.Fatalf("Zustand %q, erwartet %q", got, want)
	}
}

func refused(err error) bool { var r *database.Refusal; return errors.As(err, &r) }

func ago(h int) time.Time { return time.Now().Add(-time.Duration(h) * time.Hour) }

func TestChangeLifecycle(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{}), e.item(NewItem{})
	r1 := e.mustChange(ChangeInput{In: a, At: ago(10)})
	e.wantStatus(a, InUse)
	if r1.InUse == "" || r1.OutUse != "" || r1.InfraID != e.infra {
		t.Fatalf("Ergebnis %+v", r1)
	}
	r2 := e.mustChange(ChangeInput{ExpectUse: r1.InUse, In: b, At: ago(5), Unplanned: true, ReasonID: e.change, OutTo: ToWaiting})
	e.wantStatus(a, Waiting)
	e.wantStatus(b, InUse)
	if r2.OutUse != r1.InUse || r2.OutItem != a {
		t.Fatalf("Ergebnis %+v", r2)
	}
	if e.id(`SELECT (unplanned AND reason_id = $2 AND ended_by = $3)::text FROM tooling_uses WHERE id = $1`, r1.InUse, e.change, e.user) != "true" {
		t.Fatal("Ausbau ohne Grund oder Benutzer gespeichert")
	}
	last := e.last(a)
	if err := e.tx(func(tx pgx.Tx) error {
		return Sharpened(context.Background(), tx, SharpenedInput{ItemID: a, Expect: last, At: ago(3), StorageID: e.store, Size: ptr(118.5), Cost: ptr(12), By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Stock)
	if e.id(`SELECT (sharpen_count = 1 AND last_size = 118.5 AND sharp_since IS NOT NULL)::text FROM tooling_items WHERE id = $1`, a) != "true" {
		t.Fatal("Schärfung nicht gezählt")
	}
	// Nichts einbauen: die Einsatzstelle bleibt leer
	e.mustChange(ChangeInput{ExpectUse: r2.InUse, At: ago(1), OutTo: ToStock, StorageID: e.store})
	e.wantStatus(b, Stock)
}

func ptr(f float64) *float64 { return &f }

func TestChangeRules(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{})
	bohrer := e.item(NewItem{KindID: e.other})
	waiting := e.item(NewItem{Status: Waiting})
	for name, in := range map[string]ChangeInput{
		"Zukunft":         {In: a, At: time.Now().Add(time.Hour)},
		"falsche Art":     {In: bohrer, At: ago(1)},
		"nicht im Lager":  {In: waiting, At: ago(1)},
		"nichts zu tun":   {At: ago(1)},
		"unbekannter Weg": {In: a, At: ago(1), ExpectUse: "", OutTo: "x", PlaceID: "00000000-0000-4000-8000-000000000001"},
	} {
		if _, err := e.change1(in); !refused(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r := e.mustChange(ChangeInput{In: a, At: ago(10)})
	for name, in := range map[string]ChangeInput{
		"vor dem Einbau":              {ExpectUse: r.InUse, At: ago(11), OutTo: ToWaiting},
		"außerplanmäßig ohne Grund":   {ExpectUse: r.InUse, At: ago(1), OutTo: ToWaiting, Unplanned: true},
		"Grund der falschen Liste":    {ExpectUse: r.InUse, At: ago(1), OutTo: ToWaiting, Unplanned: true, ReasonID: e.retire},
		"ausmustern ohne Grund":       {ExpectUse: r.InUse, At: ago(1), OutTo: ToRetire},
		"ohne Ziel":                   {ExpectUse: r.InUse, At: ago(1)},
		"dasselbe Werkzeug rein+raus": {ExpectUse: r.InUse, In: a, At: ago(1), OutTo: ToStock, StorageID: e.store},
	} {
		if _, err := e.change1(in); !refused(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	e.wantStatus(a, InUse)
	if _, err := e.change1(ChangeInput{ExpectUse: "", In: waiting, At: ago(1)}); !errors.Is(err, ErrStale) {
		t.Errorf("veralteter Stand: %v", err)
	}
}

// Zwei Personen wechseln gleichzeitig an derselben Einsatzstelle: genau eine Buchung gewinnt.
func TestChangeConcurrentSamePlace(t *testing.T) {
	e := newEnv(t)
	first := e.item(NewItem{})
	r := e.mustChange(ChangeInput{In: first, At: ago(10)})
	const n = 8
	items := make([]string, n)
	for i := range items {
		items[i] = e.item(NewItem{})
	}
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range items {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = e.change1(ChangeInput{ExpectUse: r.InUse, In: items[i], At: ago(1), OutTo: ToWaiting})
		}()
	}
	close(start)
	wg.Wait()
	won := 0
	for i, err := range errs {
		if err == nil {
			won++
			e.wantStatus(items[i], InUse)
			continue
		}
		if !errors.Is(err, ErrStale) {
			t.Errorf("unerwarteter Fehler: %v", err)
		}
		e.wantStatus(items[i], Stock)
	}
	if won != 1 {
		t.Fatalf("%d Buchungen gewonnen, erwartet 1", won)
	}
	if got := e.id(`SELECT COUNT(*)::text FROM tooling_uses WHERE place_id = $1 AND ended_at IS NULL AND voided_at IS NULL`, e.place); got != "1" {
		t.Fatalf("%s offene Einsätze", got)
	}
}

// Dasselbe Werkzeug gleichzeitig an zwei Einsatzstellen: nur eine bekommt es. Gegenläufige Wechsel
// (A raus/B rein und B raus/A rein) dürfen sich nicht verklemmen.
func TestChangeConcurrentSameItem(t *testing.T) {
	e := newEnv(t)
	for range 10 {
		it := e.item(NewItem{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, p := range []string{e.place, e.place2} {
			wg.Add(1)
			go func() { defer wg.Done(); _, errs[i] = e.change1(ChangeInput{PlaceID: p, In: it, At: ago(0)}) }()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("Ergebnis %v / %v", errs[0], errs[1])
		}
		for i, p := range []string{e.place, e.place2} {
			if errs[i] == nil {
				use := e.id(`SELECT id::text FROM tooling_uses WHERE place_id = $1 AND ended_at IS NULL AND voided_at IS NULL`, p)
				e.mustChange(ChangeInput{PlaceID: p, ExpectUse: use, At: ago(0), OutTo: ToWaiting})
			} else if !refused(errs[i]) {
				t.Fatalf("Fehlertext: %v", errs[i])
			}
		}
	}
}

func TestOpenUseIndexes(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{}), e.item(NewItem{})
	e.mustChange(ChangeInput{In: a, At: ago(2)})
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `INSERT INTO tooling_uses (item_id, place_id, infrastructure_id, started_at) VALUES ($1, $2, $3, NOW())`, b, e.place, e.infra); err == nil {
		t.Error("zweiter offener Einsatz an der Einsatzstelle")
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO tooling_uses (item_id, place_id, infrastructure_id, started_at) VALUES ($1, $2, $3, NOW())`, a, e.place2, e.infra); err == nil {
		t.Error("zweiter offener Einsatz des Werkzeugs")
	}
}

func (e *env) undo(item string, admin bool) error {
	return e.tx(func(tx pgx.Tx) error {
		if err := LockTasks(context.Background(), tx, nil, []string{item}); err != nil {
			return err
		}
		last, err := LastStep(context.Background(), tx, item)
		if err != nil {
			return err
		}
		return undoErr(Undo(context.Background(), tx, UndoInput{ItemID: item, EventID: last.ID, By: e.user, Note: "vertippt", Admin: admin}))
	})
}

func TestUndo(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{}), e.item(NewItem{})
	r1 := e.mustChange(ChangeInput{In: a, At: ago(10)})
	e.mustChange(ChangeInput{ExpectUse: r1.InUse, In: b, At: ago(5), OutTo: ToWaiting})
	if err := e.undo(a, false); !refused(err) {
		t.Fatalf("Ausbau zurückgenommen, obwohl die Stelle besetzt ist: %v", err)
	}
	if err := e.undo(b, false); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(b, Stock)
	if err := e.undo(a, false); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, InUse)
	if e.id(`SELECT (ended_at IS NULL AND ended_by IS NULL)::text FROM tooling_uses WHERE id = $1`, r1.InUse) != "true" {
		t.Fatal("Einsatz nicht wieder offen")
	}
	if n := e.id(`SELECT COUNT(*)::text FROM tooling_events WHERE item_id = $1 AND undone_at IS NOT NULL AND undo_note = 'vertippt'`, a); n != "1" {
		t.Fatalf("Verlauf: %s zurückgenommen", n)
	}
	// Schärfen und Ausmustern
	e.mustChange(ChangeInput{ExpectUse: r1.InUse, At: ago(4), OutTo: ToWaiting})
	ctx := context.Background()
	last := e.last(a)
	if err := e.tx(func(tx pgx.Tx) error {
		return Sharpened(ctx, tx, SharpenedInput{ItemID: a, Expect: last, At: ago(3), StorageID: e.store, By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.undo(a, false); err != nil {
		t.Fatal(err)
	}
	if e.id(`SELECT (status = 'waiting' AND sharpen_count = 0 AND sharp_since IS NULL)::text FROM tooling_items WHERE id = $1`, a) != "true" {
		t.Fatal("Schärfung nicht vollständig zurückgenommen")
	}
	last = e.last(a)
	if err := e.tx(func(tx pgx.Tx) error {
		return Retire(ctx, tx, RetireInput{ItemID: a, Expect: last, At: ago(1), ReasonID: e.retire, By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.undo(a, false); !refused(err) {
		t.Fatalf("Ausmusterung ohne Bereichsadministrator zurückgenommen: %v", err)
	}
	if err := e.undo(a, true); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Waiting)
}

// Der Schritt, den die Person gesehen hat, muss noch der letzte sein.
func TestUndoStale(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{})
	r := e.mustChange(ChangeInput{In: a, At: ago(10)})
	var seen Step
	_ = e.tx(func(tx pgx.Tx) (err error) { seen, err = LastStep(context.Background(), tx, a); return })
	e.mustChange(ChangeInput{ExpectUse: r.InUse, At: ago(5), OutTo: ToWaiting})
	err := e.tx(func(tx pgx.Tx) error {
		return undoErr(Undo(context.Background(), tx, UndoInput{ItemID: a, EventID: seen.ID, By: e.user, Note: "x"}))
	})
	if !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
}

func TestProposeAndDecide(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.item(NewItem{})
	r := e.mustChange(ChangeInput{In: a, At: ago(10)})
	e.mustChange(ChangeInput{ExpectUse: r.InUse, At: ago(5), OutTo: ToPropose, RetireReasonID: e.retire, Note: "krumm"})
	e.wantStatus(a, Proposed)
	last := e.last(a)
	if err := e.tx(func(tx pgx.Tx) error { return Decline(ctx, tx, a, last, e.user, "geht noch") }); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Waiting)
	last = e.last(a)
	if err := e.tx(func(tx pgx.Tx) error {
		return Propose(ctx, tx, RetireInput{ItemID: a, Expect: last, At: ago(0), ReasonID: e.retire, By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	last = e.last(a)
	if err := e.tx(func(tx pgx.Tx) error {
		return Retire(ctx, tx, RetireInput{ItemID: a, Expect: last, At: ago(0), ReasonID: e.retire, By: e.user})
	}); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(a, Retired)
	if e.id(`SELECT (proposed_by IS NULL AND proposed_reason_id IS NULL)::text FROM tooling_items WHERE id = $1`, a) != "true" {
		t.Fatal("Vorschlag steht noch am Werkzeug")
	}
}

func TestCreateMountedAndDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.item(NewItem{PlaceID: e.place, Since: ago(24 * 90), StartSharpenings: 4})
	e.wantStatus(a, InUse)
	del := func(id string) error {
		return e.tx(func(tx pgx.Tx) error { _, err := Delete(ctx, tx, id, e.user); return err })
	}
	if err := del(a); !refused(err) {
		t.Fatalf("Werkzeug mit Einsatz gelöscht: %v", err)
	}
	if err := e.undo(a, false); err != nil {
		t.Fatal(err)
	}
	if err := del(a); err != nil {
		t.Fatalf("nach Rücknahme des Einbaus: %v", err)
	}
	if err := e.tx(func(tx pgx.Tx) error {
		_, err := Create(ctx, tx, NewItem{Name: "x", KindID: e.kind, By: e.user})
		return err
	}); !refused(err) {
		t.Fatalf("ohne Lagerort angelegt: %v", err)
	}
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// Ein beendeter Einsatz läuft nicht weiter, wenn seither ein anderes Werkzeug an der Stelle war oder es Stelle oder
// Anlage nicht mehr gibt.
func TestUndoUnmountGuards(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{}), e.item(NewItem{})
	r1 := e.mustChange(ChangeInput{In: a, At: ago(10)})
	r2 := e.mustChange(ChangeInput{ExpectUse: r1.InUse, In: b, At: ago(8), OutTo: ToWaiting})
	e.mustChange(ChangeInput{ExpectUse: r2.InUse, At: ago(6), OutTo: ToWaiting}) // Stelle ist wieder leer
	if err := e.undo(a, false); !refused(err) {
		t.Fatalf("Einsatz überlappt mit dem Nachfolger: %v", err)
	}
	for _, table := range []string{"tooling_places", "infrastructure"} {
		id := map[string]string{"tooling_places": e.place, "infrastructure": e.infra}[table]
		e.exec(`UPDATE `+table+` SET active = false WHERE id = $1`, id)
		if err := e.undo(b, false); !refused(err) {
			t.Fatalf("%s stillgelegt, trotzdem zurückgenommen: %v", table, err)
		}
		e.exec(`UPDATE `+table+` SET active = true WHERE id = $1`, id)
	}
	if err := e.undo(b, false); err != nil { // hier war danach nichts mehr
		t.Fatal(err)
	}
	e.wantStatus(b, InUse)
}

// Anlage stillgelegt: Ausbauen geht, Einbauen nicht.
func TestChangeInfraGone(t *testing.T) {
	e := newEnv(t)
	a, b := e.item(NewItem{}), e.item(NewItem{})
	r := e.mustChange(ChangeInput{In: a, At: ago(10)})
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1`, e.infra)
	if _, err := e.change1(ChangeInput{ExpectUse: r.InUse, In: b, At: ago(1), OutTo: ToWaiting}); !refused(err) || StepOf(err) != StepIn {
		t.Fatalf("Einbau in eine stillgelegte Anlage: %v (%q)", err, StepOf(err))
	}
	e.mustChange(ChangeInput{ExpectUse: r.InUse, At: ago(1), OutTo: ToRetire, RetireReasonID: e.retire})
	e.wantStatus(a, Retired)
}

// Dieselbe Buchung zweimal mit demselben gesehenen Schritt: Die zweite wird abgelehnt.
func TestStepsBookOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.item(NewItem{})
	seen := e.last(a)
	sharp := func() error {
		return e.tx(func(tx pgx.Tx) error {
			return Sharpened(ctx, tx, SharpenedInput{ItemID: a, Expect: seen, At: time.Now(), By: e.user})
		})
	}
	if err := sharp(); err != nil {
		t.Fatal(err)
	}
	if err := sharp(); !errors.Is(err, ErrStale) {
		t.Fatalf("zweite Schärfung: %v", err)
	}
	if n := e.id(`SELECT sharpen_count::text FROM tooling_items WHERE id = $1`, a); n != "1" {
		t.Fatalf("%s Schärfungen gezählt", n)
	}
	for name, fn := range map[string]func(pgx.Tx) error{
		"umlagern": func(tx pgx.Tx) error { return Move(ctx, tx, a, seen, Waiting, "", "", e.user, time.Now()) },
		"ausmustern": func(tx pgx.Tx) error {
			return Retire(ctx, tx, RetireInput{ItemID: a, Expect: seen, At: time.Now(), ReasonID: e.retire})
		},
		"vorschlagen": func(tx pgx.Tx) error {
			return Propose(ctx, tx, RetireInput{ItemID: a, Expect: seen, At: time.Now(), ReasonID: e.retire})
		},
		"nicht aus...": func(tx pgx.Tx) error { return Decline(ctx, tx, a, seen, e.user, "") },
	} {
		if err := e.tx(fn); !errors.Is(err, ErrStale) {
			t.Errorf("%s mit altem Stand: %v", name, err)
		}
	}
}

// Fehler nennen den Schritt des Assistenten.
func TestChangeErrorSteps(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{})
	r := e.mustChange(ChangeInput{In: a, At: ago(10)})
	for want, in := range map[string]ChangeInput{
		StepWhen: {ExpectUse: r.InUse, At: ago(11), OutTo: ToWaiting},
		StepOut:  {ExpectUse: r.InUse, At: ago(1), OutTo: ToWaiting, Unplanned: true},
		StepIn:   {ExpectUse: r.InUse, At: ago(1), OutTo: ToWaiting, In: e.item(NewItem{Status: Waiting})},
	} {
		if _, err := e.change1(in); !refused(err) || StepOf(err) != want {
			t.Errorf("%s: %v (%q)", want, err, StepOf(err))
		}
	}
}

// Ein Werkzeug ohne eigene Abteilung an einem Lagerort ohne Abteilung gehört zur Abteilung des letzten Einsatzorts.
func TestDepartmentFallsBackToLastPlace(t *testing.T) {
	e := newEnv(t)
	a := e.item(NewItem{})
	r := e.mustChange(ChangeInput{In: a, At: ago(5)})
	want := e.id(`SELECT COALESCE(string_agg(department_id::text, ',' ORDER BY department_id), '') FROM infrastructure_department WHERE infrastructure_id = $1`, e.infra)
	if want == "" {
		dep := e.id(`INSERT INTO departments (name) VALUES ('WZ-Abt ' || gen_random_uuid()) RETURNING id::text`)
		e.exec(`UPDATE infrastructure SET department_id = $2 WHERE id = $1`, e.infra, dep)
		t.Cleanup(func() {
			e.exec(`UPDATE infrastructure SET department_id = NULL WHERE id = $1`, e.infra)
			e.exec(`DELETE FROM departments WHERE id = $1`, dep)
		})
		want = dep
	}
	e.mustChange(ChangeInput{ExpectUse: r.InUse, At: ago(4), OutTo: ToStock})
	if got := e.id(`SELECT COALESCE(string_agg(department_id::text, ',' ORDER BY department_id), '') FROM tooling_department WHERE item_id = $1`, a); got != want {
		t.Fatalf("Abteilung %q, erwartet %q", got, want)
	}
}

func undoErr(_ []*inventory.StockMovement, err error) error { return err }
