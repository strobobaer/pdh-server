//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pdh/internal/schoner"
)

// fakeClock setzt die Uhr der Wartezeiten fest; über den Zeiger lässt sie sich weiterstellen.
func fakeClock(t *testing.T, at time.Time) *time.Time {
	t.Helper()
	now := at
	old := updateNow
	updateNow = func() time.Time { return now }
	t.Cleanup(func() { updateNow = old })
	return &now
}

// deferTarget: eigenes Ziel mit „ALT“ unter einem Test-LocalAppData.
func deferTarget(t *testing.T) (target, la string) {
	t.Helper()
	la = fakeLocal(t)
	target = filepath.Join(la, "Programs", "PDH", schoner.FileName)
	writeFile(t, target, "ALT")
	return target, la
}

// deferEnv: Angebot offer (Version 9.0.0); fetch und verify nach Wunsch, Ladevorgänge in *fetches gezählt.
func deferEnv(target, la string, offer []byte, fetches *int, fetch func(ctx context.Context, w io.Writer) error,
	verify func(ctx context.Context) error, ctx context.Context) updateEnv {
	return updateEnv{
		plan: planInstall(target, la, `C:\Program Files`, `C:\Windows`), own: "1.0.0",
		offer:  &schoner.ProgramInfo{Version: "9.0.0", SHA256: shaHex(offer), Size: int64(len(offer)), Signed: true},
		signed: func(string) error { return nil },
		fetch: func(c context.Context, w io.Writer, max int64) error {
			*fetches++
			return fetch(c, w)
		},
		verify: func(string, string, string) error {
			if verify == nil {
				return nil
			}
			return verify(ctx)
		},
	}
}

func deliver(b []byte) func(context.Context, io.Writer) error {
	return func(_ context.Context, w io.Writer) error { _, err := w.Write(b); return err }
}

// W-N2-1, W-N2-2, K-N2-3: Vorübergehende Fehler beim Bereitlegen werden nie als „abgelehnt“ vermerkt. Nach vollständigem
// Laden (falsche Prüfsumme, falsche Länge, Prüfung vorübergehend gescheitert) wird dieselbe Datei 1 h zurückgestellt;
// bricht das Laden mitten im Strom ab oder endet die Anzeige (Kontext beendet), wird nichts zurückgestellt und der
// nächste Lauf lädt sofort.
func TestStageTransientDeferred(t *testing.T) {
	data := []byte("NEUE-PROGRAMMDATEI")
	chain := func(context.Context) error {
		return candidateTrustErr(trustError(syscall.Errno(windows.CERT_E_CHAINING)))
	}
	for _, c := range []struct {
		name     string
		fetch    func(context.Context, io.Writer) error
		verify   func(context.Context) error
		cancel   bool // die Anzeige endet während der Prüfung
		deferred bool
	}{
		{name: "Prüfsumme falsch", fetch: deliver([]byte("ANDERE-PROGRAMMDAT")), deferred: true}, // gleiche Länge
		{name: "zu kurz", fetch: deliver(data[:10]), deferred: true},
		{name: "zu lang", fetch: deliver(append(append([]byte(nil), data...), "XYZ"...)), deferred: true},
		{name: "Kette nicht aufbaubar", fetch: deliver(data), verify: chain, deferred: true},
		{name: "Zeitlimit", fetch: deliver(data), verify: func(context.Context) error {
			return candidateTrustErr(errTrustTimeout)
		}, deferred: true},
		{name: "Abbruch im Laden", fetch: func(_ context.Context, w io.Writer) error {
			if _, err := w.Write(data[:7]); err != nil {
				return err
			}
			return errors.New("Probe: Verbindung abgebrochen")
		}},
		{name: "Kontext beendet", fetch: deliver(data), verify: chain, cancel: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := fakeClock(t, time.Date(2026, 12, 5, 8, 0, 0, 0, time.Local))
			target, la := deferTarget(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			verify := c.verify
			if c.cancel {
				inner := verify
				verify = func(ctx context.Context) error { cancel(); return inner(ctx) }
			}
			fetches := 0
			staged, err := runUpdate(ctx, deferEnv(target, la, data, &fetches, c.fetch, verify, ctx))
			if staged || err == nil || isFinal(err) || fetches != 1 {
				t.Fatalf("%v %v endgültig=%v %d", staged, err, isFinal(err), fetches)
			}
			if exists(target+newSuffix) || exists(target+loadSuffix) || exists(target+rejectSuffix) ||
				exists(target+deferSuffix) != c.deferred {
				t.Fatalf(".neu=%v .laden=%v Vermerk=%v zurückgestellt=%v", exists(target+newSuffix), exists(target+loadSuffix),
					exists(target+rejectSuffix), exists(target+deferSuffix))
			}
			good := deferEnv(target, la, data, &fetches, deliver(data), nil, context.Background())
			if c.deferred {
				staged, err := runUpdate(context.Background(), good)
				if staged || !errors.Is(err, errDeferred) || fetches != 1 || !strings.Contains(err.Error(), "09:00") {
					t.Fatalf("in der Wartezeit geladen: %v %v %d", staged, err, fetches)
				}
				*now = now.Add(time.Hour + time.Second)
			}
			if staged, err := runUpdate(context.Background(), good); !staged || err != nil || fetches != 2 {
				t.Fatalf("nächster Lauf lädt nicht: %v %v %d", staged, err, fetches)
			}
			if exists(target + deferSuffix) {
				t.Fatal("Wartezeit nach Erfolg nicht gelöscht")
			}
		})
	}
}

// W-N2-2: Wartezeit 1 h nach dem ersten Fehler, 24 h ab dem zweiten in Folge; Erfolg löscht sie.
func TestDeferralTimes(t *testing.T) {
	data := []byte("NEUE-PROGRAMMDATEI")
	t0 := time.Date(2026, 12, 5, 8, 0, 0, 0, time.Local)
	now := fakeClock(t, t0)
	target, la := deferTarget(t)
	fetches := 0
	fail := deferEnv(target, la, data, &fetches, deliver(data), func(context.Context) error {
		return candidateTrustErr(errTrustTimeout)
	}, context.Background())
	good := deferEnv(target, la, data, &fetches, deliver(data), nil, context.Background())
	step := func(at time.Duration, e updateEnv, wantStaged bool, wantErr error, wantFetches int) {
		t.Helper()
		*now = t0.Add(at)
		staged, err := runUpdate(context.Background(), e)
		if staged != wantStaged || (wantErr == nil) != (err == nil) || (wantErr != nil && !errors.Is(err, wantErr)) ||
			fetches != wantFetches {
			t.Fatalf("nach %v: %v %v %d", at, staged, err, fetches)
		}
	}
	step(0, fail, false, errTrustTimeout, 1)                       // erster Fehler
	step(59*time.Minute, good, false, errDeferred, 1)              // 1 h
	step(61*time.Minute, fail, false, errTrustTimeout, 2)          // zweiter Fehler in Folge
	step(61*time.Minute+23*time.Hour, good, false, errDeferred, 2) // jetzt 24 h
	step(61*time.Minute+24*time.Hour+time.Second, fail, false, errTrustTimeout, 3)
	step(61*time.Minute+47*time.Hour, good, false, errDeferred, 3) // dritter: weiter 24 h
	step(61*time.Minute+48*time.Hour+2*time.Second, good, true, nil, 4)
	if exists(target + deferSuffix) {
		t.Fatal("Wartezeit nach Erfolg nicht gelöscht")
	}
	// nach dem Erfolg zählt ein neuer Fehler wieder als erster (1 h)
	_ = removeOwnFile(target + newSuffix)
	step(72*time.Hour, fail, false, errTrustTimeout, 5)
	step(72*time.Hour+61*time.Minute, good, true, nil, 6)
}

// W-N2-2: Die Wartezeit gilt nur für genau diese Prüfsumme; eine Zeit mehr als 1 h in der Zukunft (Uhr zurückgestellt)
// gilt als abgelaufen; eine kaputte Datei ist keine Wartezeit.
func TestDeferralScope(t *testing.T) {
	data := []byte("NEUE-PROGRAMMDATEI")
	t0 := time.Date(2026, 12, 5, 8, 0, 0, 0, time.Local)
	fakeClock(t, t0)
	for _, c := range []struct {
		name     string
		content  string
		deferred bool
	}{
		{"gleiche Prüfsumme", fmt.Sprintf("%s %d 1", shaHex(data), t0.Unix()), true},
		{"zweiter Fehler", fmt.Sprintf("%s %d 2", shaHex(data), t0.Add(-23*time.Hour).Unix()), true},
		{"Zukunft bis 1 h", fmt.Sprintf("%s %d 1", shaHex(data), t0.Add(59*time.Minute).Unix()), true},
		{"andere Prüfsumme", fmt.Sprintf("%s %d 3", shaHex([]byte("ANDERE")), t0.Unix()), false},
		{"abgelaufen", fmt.Sprintf("%s %d 1", shaHex(data), t0.Add(-61*time.Minute).Unix()), false},
		{"Zukunft über 1 h", fmt.Sprintf("%s %d 5", shaHex(data), t0.Add(2*time.Hour).Unix()), false},
		{"Unsinn", "kein Eintrag", false},
		{"Anzahl 0", fmt.Sprintf("%s %d 0", shaHex(data), t0.Unix()), false},
		{"Anzahl negativ", fmt.Sprintf("%s %d -1", shaHex(data), t0.Unix()), false},
		{"Zeit unlesbar", fmt.Sprintf("%s gestern 1", shaHex(data)), false},
		{"zu lang", fmt.Sprintf("%s %d 1%s", shaHex(data), t0.Unix(), strings.Repeat(" ", 200)), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			target, la := deferTarget(t)
			writeFile(t, target+deferSuffix, c.content)
			fetches := 0
			staged, err := runUpdate(context.Background(), deferEnv(target, la, data, &fetches, deliver(data), nil, context.Background()))
			if c.deferred {
				if staged || !errors.Is(err, errDeferred) || fetches != 0 {
					t.Fatalf("%v %v %d", staged, err, fetches)
				}
				return
			}
			if !staged || err != nil || fetches != 1 {
				t.Fatalf("%v %v %d", staged, err, fetches)
			}
		})
	}
}

// W-N2-2: Erfolgreiches Einsetzen löscht die Wartezeit; Verwerfen (gesperrtes Gerät) lässt sie stehen.
func TestDeferralClearedByApply(t *testing.T) {
	data := []byte("NEUE-PROGRAMMDATEI")
	fakeClock(t, time.Date(2026, 12, 5, 8, 0, 0, 0, time.Local))
	target, _ := deferTarget(t)
	writeFile(t, target+deferSuffix, fmt.Sprintf("%s %d 1", shaHex([]byte("FRUEHER")), updateNow().Unix()))
	if err := discardStaged(target); err != nil || !exists(target+deferSuffix) {
		t.Fatalf("Verwerfen: %v %v", err, exists(target+deferSuffix))
	}
	writeFile(t, target+newSuffix, string(data))
	if applied, err := applyStagedWith(target, okCheck); !applied || err != nil {
		t.Fatalf("%v %v", applied, err)
	}
	if exists(target + deferSuffix) {
		t.Fatal("Wartezeit nach dem Einsetzen nicht gelöscht")
	}
}
