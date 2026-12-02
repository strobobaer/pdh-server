package ruesten

import (
	"errors"
	"testing"
	"time"
)

func TestCleanAndSetupRunInParallel(t *testing.T) {
	f := newFx(t)
	infra, btn, usr := f.infra("par", nil), f.button("P"), f.user(false)
	if _, err := f.s.Start(f.ctx, infra, btn.ID, usr, OriginEasy); err != nil {
		t.Fatal(err)
	}
	tx, err := f.s.DB.Begin(f.ctx)
	must(t, err)
	defer tx.Rollback(f.ctx)
	in := ManualInput{InfraID: infra, Kind: KindClean, StartedAt: time.Now().Add(-time.Minute), Origin: OriginSync}
	c, err := f.s.CreateTx(f.ctx, tx, in, usr)
	must(t, err)
	if c.Kind != KindClean || c.Origin != OriginSync {
		t.Fatalf("%+v", c)
	}
	if _, err := f.s.CreateTx(f.ctx, tx, in, usr); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("zweite clean: %v", err)
	}
	// Transaktion bleibt nach dem Konflikt benutzbar.
	if _, err := getEntry(f.ctx, tx, c.ID); err != nil {
		t.Fatal(err)
	}
	must(t, tx.Commit(f.ctx))
	if r, _ := f.s.Running(f.ctx, infra); r == nil || r.Kind != KindSetup {
		t.Fatalf("Running liefert nicht die Rüstzeit: %+v", r)
	}
}

func TestCleanDefaultReason(t *testing.T) {
	f := newFx(t)
	infra, usr := f.infra("def", nil), f.user(false)
	tx, err := f.s.DB.Begin(f.ctx)
	must(t, err)
	defer tx.Rollback(f.ctx)
	e, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, Kind: KindClean, StartedAt: time.Now().Add(-time.Hour)}, usr)
	must(t, err)
	if e.ReasonID != f.reasonKey(ReasonCleanDefault) {
		t.Fatalf("Grund %s", e.ReasonName)
	}
	if _, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, StartedAt: time.Now()}, usr); err == nil {
		t.Fatal("Rüstzeit ohne Grund muss scheitern")
	}
	rs, err := f.s.Reasons(f.ctx)
	must(t, err)
	for _, r := range rs {
		if r.Key == ReasonCleanDefault {
			t.Fatal("clean_default darf nicht im Katalog erscheinen")
		}
	}
	if err := f.s.DeleteReason(f.ctx, f.reasonKey(ReasonCleanDefault)); !errors.Is(err, ErrReasonInUse) {
		t.Fatalf("Löschen: %v", err)
	}
}

func TestOverdueIgnoresCleanAndSync(t *testing.T) {
	f := newFx(t)
	usr := f.user(false)
	mk := func(kind, origin string) string {
		infra := f.infra("od-"+kind+origin, nil)
		tx, err := f.s.DB.Begin(f.ctx)
		must(t, err)
		in := ManualInput{InfraID: infra, Kind: kind, Origin: origin, StartedAt: time.Now().Add(-5 * time.Hour)}
		if kind == KindSetup {
			in.ReasonID = f.reasonKey("changeover")
		}
		e, err := f.s.CreateTx(f.ctx, tx, in, usr)
		must(t, err)
		must(t, tx.Commit(f.ctx))
		return e.ID
	}
	clean, sync, setup := mk(KindClean, OriginManual), mk(KindSetup, OriginSync), mk(KindSetup, OriginManual)
	list, err := f.s.Overdue(f.ctx, time.Now())
	must(t, err)
	got := map[string]bool{}
	for _, e := range list {
		got[e.ID] = true
	}
	if got[clean] || got[sync] || !got[setup] {
		t.Fatalf("clean=%v sync=%v setup=%v", got[clean], got[sync], got[setup])
	}
}

func TestSetEndTxReopenAndChange(t *testing.T) {
	f := newFx(t)
	infra, usr := f.infra("end", nil), f.user(false)
	tx, err := f.s.DB.Begin(f.ctx)
	must(t, err)
	defer tx.Rollback(f.ctx)
	start := time.Now().Add(-3 * time.Hour)
	e, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, Kind: KindClean, StartedAt: start}, usr)
	must(t, err)
	end := start.Add(time.Hour)
	must(t, f.s.SetEndTx(f.ctx, tx, e.ID, &end, usr, ""))
	g, _ := getEntry(f.ctx, tx, e.ID)
	if g.Status != StatusDone || g.EndedAt == nil {
		t.Fatalf("%+v", g)
	}
	end2 := start.Add(2 * time.Hour)
	must(t, f.s.SetEndTx(f.ctx, tx, e.ID, &end2, usr, ""))
	g, _ = getEntry(f.ctx, tx, e.ID)
	if !sameTime(*g.EndedAt, end2) {
		t.Fatalf("Ende nicht geändert: %v", g.EndedAt)
	}
	// zweite laufende clean anlegen, dann die erste öffnen → Konflikt
	other, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, Kind: KindClean, StartedAt: time.Now()}, usr)
	must(t, err)
	if err := f.s.SetEndTx(f.ctx, tx, e.ID, nil, usr, ""); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("erwartet ErrAlreadyRunning: %v", err)
	}
	otherEnd := time.Now().Add(time.Minute)
	must(t, f.s.SetEndTx(f.ctx, tx, other.ID, &otherEnd, usr, "")) // Transaktion noch brauchbar
	must(t, f.s.SetEndTx(f.ctx, tx, e.ID, nil, usr, ""))
	g, _ = getEntry(f.ctx, tx, e.ID)
	if g.Status != StatusRunning || g.EndedAt != nil {
		t.Fatalf("nicht wieder laufend: %+v", g)
	}
}

// Schlusskorrektur A9: ein Fehler in einer der Anweisungen von CreateTx,
// SetEndTx oder SetKindTx (z. B. eine ungültige Kennung) macht die Transaktion
// des Aufrufers nicht unbrauchbar.
func TestTxUsableAfterBadInput(t *testing.T) {
	f := newFx(t)
	infra, usr := f.infra("sp", nil), f.user(false)
	tx, err := f.s.DB.Begin(f.ctx)
	must(t, err)
	defer tx.Rollback(f.ctx)
	ok, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, Kind: KindClean, StartedAt: time.Now().Add(-time.Hour)}, usr)
	must(t, err)
	end := time.Now()
	steps := map[string]func() error{
		"CreateTx": func() error {
			_, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: "kaputt", Kind: KindClean, StartedAt: time.Now()}, usr)
			return err
		},
		"SetEndTx":  func() error { return f.s.SetEndTx(f.ctx, tx, "kaputt", &end, usr, "") },
		"SetKindTx": func() error { return f.s.SetKindTx(f.ctx, tx, "kaputt", KindSetup, f.reasonKey("changeover"), usr) },
	}
	for name, step := range steps {
		if err := step(); err == nil {
			t.Fatalf("%s mit ungültiger Kennung ohne Fehler", name)
		}
		if _, err := getEntry(f.ctx, tx, ok.ID); err != nil {
			t.Fatalf("%s: Transaktion unbrauchbar: %v", name, err)
		}
	}
}

// Schlusskorrektur A10: der Grund muss zur Art passen – beim Anlegen nach der
// gewünschten, beim Bearbeiten nach der gespeicherten Art.
func TestReasonMustMatchKind(t *testing.T) {
	f := newFx(t)
	infra, usr := f.infra("grp", nil), f.user(false)
	clean, setup := f.reasonKey(ReasonCleanDefault), f.reasonKey("changeover")
	tx, err := f.s.DB.Begin(f.ctx)
	must(t, err)
	defer tx.Rollback(f.ctx)
	if _, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, Kind: KindSetup, ReasonID: clean, StartedAt: time.Now()}, usr); !errors.Is(err, ErrReasonKind) {
		t.Fatalf("Rüstzeit mit Grund „Ordnung & Sauberkeit“: %v", err)
	}
	if _, err := f.s.CreateTx(f.ctx, tx, ManualInput{InfraID: infra, Kind: KindClean, ReasonID: setup, StartedAt: time.Now()}, usr); !errors.Is(err, ErrReasonKind) {
		t.Fatalf("Ordnung & Sauberkeit mit Rüstgrund: %v", err)
	}
	must(t, tx.Rollback(f.ctx))
	start := time.Now().Add(-2 * time.Hour)
	e, err := f.s.Create(f.ctx, ManualInput{InfraID: infra, ReasonID: setup, StartedAt: start}, usr)
	must(t, err)
	// gespeicherte Rüstzeit: in.Kind spielt keine Rolle, der Grund bleibt Pflicht
	if err := f.s.Update(f.ctx, e.ID, ManualInput{InfraID: infra, Kind: KindClean, StartedAt: start, Note: "x"}, usr); err == nil {
		t.Fatal("Rüstzeit ohne Grund gespeichert")
	}
	if err := f.s.Update(f.ctx, e.ID, ManualInput{InfraID: infra, ReasonID: clean, StartedAt: start}, usr); !errors.Is(err, ErrReasonKind) {
		t.Fatalf("Rüstzeit mit Grund „Ordnung & Sauberkeit“ bearbeitet: %v", err)
	}
	if g, _ := f.s.Get(f.ctx, e.ID); g.ReasonID != setup || g.Note != "" {
		t.Fatalf("trotzdem geändert: %+v", g)
	}
}

// Schlusskorrektur A11: zurück zur Rüstzeit nur mit Rüstgrund; der alte
// Rüstgrund steht beim Wechsel zu Ordnung & Sauberkeit im Verlauf.
func TestSetKindTxReason(t *testing.T) {
	f := newFx(t)
	infra, usr := f.infra("kind", nil), f.user(false)
	setup := f.reasonKey("changeover")
	start := time.Now().Add(-2 * time.Hour)
	end := start.Add(time.Hour)
	e, err := f.s.Create(f.ctx, ManualInput{InfraID: infra, ReasonID: setup, StartedAt: start, EndedAt: &end}, usr)
	must(t, err)
	tx, err := f.s.DB.Begin(f.ctx)
	must(t, err)
	defer tx.Rollback(f.ctx)
	must(t, f.s.SetKindTx(f.ctx, tx, e.ID, KindClean, "", usr))
	var msg string
	must(t, tx.QueryRow(f.ctx, `SELECT old_value FROM record_history WHERE ref_type = 'setup' AND ref_id = $1::uuid AND field_name = 'reason_id'
		ORDER BY created_at DESC LIMIT 1`, e.ID).Scan(&msg))
	if msg != e.ReasonName {
		t.Fatalf("alter Rüstgrund nicht im Verlauf: %q, erwartet %q", msg, e.ReasonName)
	}
	if err := f.s.SetKindTx(f.ctx, tx, e.ID, KindSetup, "", usr); !errors.Is(err, ErrReasonMissing) {
		t.Fatalf("zurück ohne Grund: %v", err)
	}
	if err := f.s.SetKindTx(f.ctx, tx, e.ID, KindSetup, f.reasonKey(ReasonCleanDefault), usr); !errors.Is(err, ErrReasonKind) {
		t.Fatalf("zurück mit Grund „Ordnung & Sauberkeit“: %v", err)
	}
	must(t, f.s.SetKindTx(f.ctx, tx, e.ID, KindSetup, setup, usr))
	g, err := getEntry(f.ctx, tx, e.ID)
	must(t, err)
	if g.Kind != KindSetup || g.ReasonID != setup {
		t.Fatalf("zurück zur Rüstzeit: %+v", g)
	}
}
