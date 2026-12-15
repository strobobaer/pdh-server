package extsync

import (
	"context"
	"testing"
	"time"
)

func (f *inFix) purgeAll(refetch bool) {
	f.t.Helper()
	ctx := context.Background()
	_, err := f.sf.s.PurgeImports(ctx, f.p.ID, f.selectAll(), PurgeOptions{Refetch: refetch, Allowed: allowAll})
	must(f.t, err)
	must(f.t, f.sf.s.HaltForPurge(ctx, f.p.ID, "Importe gelöscht", refetch))
	p, err := f.sf.s.GetProfile(ctx, f.p.ID)
	must(f.t, err)
	f.p = p
}

func TestPurgeKeepLinkBlocksReimport(t *testing.T) {
	f := newInFix(t, fixOpt{target: RefTicket})
	f.row(1, "Anlage", "hoch", "offen")
	f.run(RunOptions{})
	f.purgeAll(false)
	if n := f.records(); n != 0 {
		t.Fatalf("nach dem Löschen noch %d", n)
	}
	f.row(1, "Anlage geändert", "hoch", "offen")
	f.run(RunOptions{})
	if n := f.records(); n != 0 {
		t.Fatalf("neu angelegt trotz Sperre: %d", n)
	}
	if l := f.link(k(1)); l.LastError != LinkErrPurged {
		t.Fatalf("Verknüpfung: %q", l.LastError)
	}
	// „Erneut versuchen“ lässt die Verknüpfung aus.
	rl, err := f.sf.s.RetryLinks(context.Background(), f.p.ID, 50)
	must(t, err)
	for _, l := range rl {
		if l.LastError == LinkErrPurged {
			t.Fatal("gesperrte Verknüpfung wird erneut versucht")
		}
	}
}

func TestPurgeRefetchReimports(t *testing.T) {
	ctx := context.Background()
	f := newInFix(t, fixOpt{target: RefTicket})
	f.row(1, "Anlage", "hoch", "offen")
	f.run(RunOptions{})
	f.purgeAll(true)
	if f.p.State != StateHalted || f.p.TestDryAt != nil || f.p.Cursor != "" {
		t.Fatalf("Profil: %s %v %q", f.p.State, f.p.TestDryAt, f.p.Cursor)
	}
	if err := f.sf.s.Arm(ctx, f.p.ID, time.Now()); err == nil {
		t.Fatal("Scharf schalten ohne neuen Trockenlauf")
	}
	f.run(RunOptions{})
	if n := f.records(); n != 1 {
		t.Fatalf("nicht neu eingelesen: %d", n)
	}
}
