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

func TestSetupReportListsCleanEntries(t *testing.T) {
	f := newSetupFx(t)
	infra, reason, uid := f.infra("lst"), f.reason(), f.user()
	f.startClean(infra, 60, true)
	s, err := f.store.Create(f.ctx, ruesten.ManualInput{InfraID: infra, ReasonID: reason, StartedAt: time.Now().Add(-3 * time.Hour),
		EndedAt: func() *time.Time { t := time.Now().Add(-2 * time.Hour); return &t }()}, uid)
	f.must(err)
	var cleanID string
	f.must(f.pool.QueryRow(f.ctx, `SELECT id::text FROM setup_times WHERE infrastructure_id = $1::uuid AND kind = 'clean'`, infra).Scan(&cleanID))
	since := time.Now().Add(-24 * time.Hour)
	path := func(string) string { return "Halle › Presse" }
	clean, err := f.h.setupReportEntries(f.ctx, []string{infra}, since, ruesten.KindClean, path)
	f.must(err)
	if len(clean) != 1 || clean[0].ID != cleanID || clean[0].Path != "Halle › Presse" || !strings.HasPrefix(clean[0].Title, "Ordnung & Sauberkeit RZ-") || clean[0].Duration == "" {
		t.Fatalf("clean: %+v", clean)
	}
	setup, err := f.h.setupReportEntries(f.ctx, []string{infra}, since, ruesten.KindSetup, path)
	f.must(err)
	if len(setup) != 1 || setup[0].ID != s.ID {
		t.Fatalf("setup: %+v", setup)
	}
	html := renderPage(t, f.h.tmpl, "setup_report", SetupReportData{Art: ruesten.KindClean, Entries: clean})
	if !strings.Contains(html, `href="/setup/`+cleanID+`"`) {
		t.Error("Link zur Zeit fehlt in der Auswertung")
	}
}

func TestSetupLinkLabelClean(t *testing.T) {
	f := newSetupFx(t)
	infra := f.infra("lbl")
	f.startClean(infra, 5, false)
	found := false
	for _, it := range f.h.linkRecords(f.ctx, "infrastructure", infra).Items {
		found = found || strings.HasPrefix(it.Label, "Ordnung & Sauberkeit: ")
	}
	if !found {
		t.Error("Beschriftung „Ordnung & Sauberkeit:“ fehlt")
	}
}
