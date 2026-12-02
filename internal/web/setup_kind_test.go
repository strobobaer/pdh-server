package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/ruesten"
)

// startClean legt eine laufende Ordnung & Sauberkeit an der Anlage an.
func (f *setupFx) startClean(infra string, minutesAgo int, ended bool) {
	f.t.Helper()
	tx, err := f.pool.Begin(f.ctx)
	f.must(err)
	defer tx.Rollback(f.ctx)
	in := ruesten.ManualInput{InfraID: infra, Kind: ruesten.KindClean, StartedAt: time.Now().Add(-time.Duration(minutesAgo) * time.Minute)}
	if ended {
		end := time.Now().Add(-time.Minute)
		in.EndedAt = &end
	}
	_, err = f.store.CreateTx(f.ctx, tx, in, "")
	f.must(err)
	f.must(tx.Commit(f.ctx))
}

func TestPlantStateIgnoresClean(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("clean")
	f.startClean(infra, 10, false)
	if s := f.h.setupPlantStates(f.ctx, []string{infra})[infra]; s != "" {
		t.Fatalf("Ordnung & Sauberkeit zählt nicht als Rüsten, Zustand %q", s)
	}
}

func TestSetupReportOnlyKind(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("rep")
	f.startClean(infra, 90, true)
	since := time.Now().Add(-24 * time.Hour)
	setup, err := f.h.setupAggregate(f.ctx, []string{infra}, since, ruesten.KindSetup)
	f.must(err)
	if len(setup) != 0 {
		t.Fatalf("Rüsten enthält clean: %+v", setup)
	}
	clean, err := f.h.setupAggregate(f.ctx, []string{infra}, since, ruesten.KindClean)
	f.must(err)
	if len(clean) != 1 || clean[0].Minutes < 80 {
		t.Fatalf("clean: %+v", clean)
	}
}

func TestSetupTitleClean(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("title")
	f.startClean(infra, 5, false)
	var title string
	f.must(f.pool.QueryRow(f.ctx, `SELECT `+setupTitleSQL+` FROM setup_times s WHERE s.infrastructure_id = $1::uuid`, infra).Scan(&title))
	if !strings.HasPrefix(title, "Ordnung & Sauberkeit RZ-") {
		t.Fatalf("Titel %q", title)
	}
}
