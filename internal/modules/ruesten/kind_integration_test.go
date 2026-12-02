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
