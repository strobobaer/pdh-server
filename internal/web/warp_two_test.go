package web

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
	"pdh/internal/integrations/cloudflare"
)

// Störungen und zwei Server: Wer darf wann schließen, löschen und schreiben?

// Lässt sich das Ausschalten nicht speichern, bleibt der Eingang zu, die Person erfährt es, und der Lauf holt es nach.
func TestWarpCloseNotSaved(t *testing.T) {
	for _, name := range []string{"lesen", "speichern"} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			_ = l.h.warpGateNow(ctx)
			store := l.h.warpStore
			broken := true
			l.h.warpStore = func(set *warpState) (warpState, error) {
				l.mu.Lock()
				b := broken
				l.mu.Unlock()
				if b && (set != nil || name == "lesen") {
					return warpState{}, errors.New("Datenbank weg")
				}
				return store(set)
			}
			l.out = nil
			if err := l.h.warpCloseStart(ctx, ""); err == nil || !strings.Contains(err.Error(), "nicht speichern") {
				t.Errorf("Erfolg gemeldet: %v", err)
			}
			l.wait()
			open := func() bool {
				v := l.h.warpGateNow(ctx)
				_, why := l.h.warpDev().warpAdmit(warpReq("intern.firma.de", ""), warpGateView{Open: v.Open && l.h.warpStop.Load() == 0 && l.h.warpShut.Load() == 0})
				return why != warpNoOff
			}
			l.mu.Lock()
			broken = name == "speichern" // wieder lesbar: Der gespeicherte Stand heißt noch „offen“
			l.mu.Unlock()
			l.h.warpGateForget()
			if open() {
				t.Error("Eingang nach dem Ausschalten wieder offen")
			}
			l.mu.Lock()
			broken = false
			l.mu.Unlock()
			l.h.warpOnce(ctx, time.Now())
			if l.now().Active() || l.h.warpShut.Load() != 0 {
				t.Errorf("nicht nachgeholt: %+v", l.now())
			}
			l.clean(t)
		})
	}
}

// warpPair: zwei Server mit demselben Stand und demselben Cloudflare. active schaltet die Rolle um.
func warpPair(t *testing.T) (a, b *warpLab, active func(node string)) {
	a, b = newWarpLab(t), newWarpLab(t)
	b.h.warpStore, b.h.sshCFHook, b.f = a.h.warpStore, a.h.sshCFHook, a.f
	role := "a"
	st := func(node string, term func() uint64) func(context.Context) (haStatus, error) {
		return func(context.Context) (haStatus, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			s := haStatus{Mode: "duo"}
			s.Self.ID, s.Self.Term, s.Self.Role = node, term(), string(ha.Passive)
			if role == node {
				s.Self.Role = string(ha.Active)
			}
			return s, nil
		}
	}
	term := func() uint64 {
		if role == "a" {
			return 1
		}
		return 2
	}
	a.h.netHAHook, b.h.netHAHook = st("a", term), st("b", term)
	yes := true
	a.h.mlock.cluster, b.h.mlock.cluster = func() bool { return yes }, func() bool { return yes }
	return a, b, func(node string) { a.mu.Lock(); role = node; a.mu.Unlock() }
}

// Rollentausch mitten im Einschalten: Der neue aktive Server räumt ab, der alte ändert bei Cloudflare nichts mehr und
// überschreibt den Stand nicht.
func TestWarpTwoServersOpening(t *testing.T) {
	a, b, active := warpPair(t)
	var before int
	a.out = func(n int, _ warpState) warpOutside {
		if n == 1 {
			active("b")
			b.h.warpOnce(context.Background(), time.Now())
			if b.now().Active() {
				t.Error("der neue Server räumt nicht ab")
			}
			a.f.mu.Lock()
			before = len(a.f.calls)
			a.f.mu.Unlock()
		}
		return warpOutside{}
	}
	_ = a.open(t)
	if before == 0 {
		t.Fatal("die Probe lief nicht")
	}
	if a.now().Active() {
		t.Errorf("Stand überschrieben: %+v", a.now())
	}
	if got := a.f.calls[before:]; len(got) != 0 {
		t.Errorf("der alte Server ändert noch bei Cloudflare: %v", got)
	}
	b.clean(t)
}

// Nur der sicher aktive Server lässt herein und schreibt.
func TestWarpPassiveServer(t *testing.T) {
	a, b, active := warpPair(t)
	if err := a.open(t); err != nil || !a.now().Open() {
		t.Fatal(err, a.now())
	}
	ctx := context.Background()
	n := len(a.f.calls)
	if b.h.warpGateNow(ctx).Open {
		t.Error("der passive Server lässt herein")
	}
	if b.h.warpRewrite(ctx) == nil || b.h.warpCloseStart(ctx, "") == nil {
		t.Error("der passive Server schreibt")
	}
	b.wait()
	if len(a.f.calls) != n || !a.now().Open() {
		t.Errorf("geändert: %v", a.f.calls[n:])
	}
	active("b") // übernommen: Der Stand gilt weiter, der alte Server ist zu
	b.h.warpShut.Store(0)
	a.h.warpGateForget()
	b.h.warpGateForget()
	if a.h.warpGateNow(ctx).Open || !b.h.warpGateNow(ctx).Open {
		t.Error("nach dem Rollentausch")
	}
}

// Ein überholter Stand wird nie zurückgeschrieben: Ausschalten auf dem einen Weg, Prüfen auf dem anderen.
func TestWarpStaleSave(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	old := l.now()
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	l.h.warpDev().warpRuleCheck(context.Background(), &old, time.Now())
	if l.now().Active() {
		t.Error("„offen“ wieder zurückgeschrieben")
	}
}

// Gilt die eigene Anwendung inzwischen auch für fremde Namen, bleibt sie samt Regel stehen und wird gemeldet.
func TestWarpKeepsWidenedApp(t *testing.T) {
	for name, change := range map[string]func(x *cloudflare.AccessApp){
		"Name": func(x *cloudflare.AccessApp) { x.SelfHostedDomains = append(x.SelfHostedDomains, "wiki.firma.de") },
		"Ziel": func(x *cloudflare.AccessApp) {
			_ = json.Unmarshal([]byte(`{"destinations":[{"type":"public","uri":"wiki.firma.de"}]}`), x)
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newWarpLab(t)
			if err := l.open(t); err != nil {
				t.Fatal(err)
			}
			l.f.mu.Lock()
			change(&l.f.apps[0])
			l.f.mu.Unlock()
			for range 2 { // schließen, dann nach Resten sehen
				l.h.warpOnce(context.Background(), time.Now().Add(6*time.Minute))
			}
			c := l.now()
			if c.Active() || len(l.f.ingress) != 2 || len(l.f.records) != 1 {
				t.Errorf("nicht geschlossen: %+v", c)
			}
			if len(l.f.apps) != 1 || len(l.f.reusable) != 1 || !slices.ContainsFunc(c.Rest, func(s string) bool { return strings.Contains(s, "Anwendung") }) {
				t.Errorf("fremder Schutz gelöscht: %+v %+v %v", l.f.apps, l.f.reusable, c.Rest)
			}
			if err := l.release(); err != nil || len(l.f.apps) != 1 || len(l.f.reusable) != 1 || len(l.now().Rest) == 0 {
				t.Errorf("beim Freigeben: %v %+v %+v", err, l.f.apps, l.now().Rest)
			}
		})
	}
}

// Hängt die Regel an einer weiteren Anwendung, ändert das PDH sie nie, weder von Hand noch im Lauf.
func TestWarpKeepsSharedRule(t *testing.T) {
	l := newWarpLab(t)
	if err := l.open(t); err != nil {
		t.Fatal(err)
	}
	l.f.mu.Lock()
	l.f.links["fremd"] = []string{l.f.reusable[0].ID} // die Anwendung selbst ist nicht zu sehen
	l.f.mu.Unlock()
	l.setPeople("b@firma.de")
	l.h.warpOnce(context.Background(), time.Now())
	if err := l.h.warpRewrite(context.Background()); err == nil || !strings.Contains(err.Error(), "anderen Anwendung") {
		t.Errorf("neu geschrieben: %v", err)
	}
	if n := l.f.count("PUT rule"); n != 0 || len(l.f.reusable[0].Include) != 2 {
		t.Errorf("%d Änderungen an einer gemeinsamen Regel", n)
	}
	if c := l.now(); !c.Open() || c.RuleNote == "" || slices.Contains(l.h.warpGateNow(context.Background()).Emails, "a@firma.de") {
		t.Errorf("Stand: %+v", c)
	}
	l.h.warpCloseStart(context.Background(), "")
	l.wait()
	if err := l.release(); err != nil {
		t.Error(err)
	}
	if l.f.count("DELETE rule") != 0 || l.now().Active() {
		t.Error("gemeinsame Regel gelöscht oder nicht geschlossen")
	}
}

// Eine Störung beim Nachsehen schließt nicht sofort, aber nach wenigen Wiederholungen; danach öffnet erst eine gelungene Prüfung.
func TestWarpFailedChecksClose(t *testing.T) {
	ctx := context.Background()
	open := func(l *warpLab) bool { l.h.warpGateForget(); return l.h.warpGateNow(ctx).Open }
	t.Run("Probe", func(t *testing.T) {
		l := newWarpLab(t)
		if err := l.open(t); err != nil {
			t.Fatal(err)
		}
		l.out = func(int, warpState) warpOutside { return warpOutside{Err: "keine Antwort"} }
		for i := range 3 {
			if !open(l) {
				t.Errorf("schon nach %d Fehlern zu", i)
			}
			l.set(func(c *warpState) { c.CheckAt = time.Time{} })
			l.h.warpOnce(ctx, time.Now())
		}
		if open(l) {
			t.Error("nach drei misslungenen Proben noch offen")
		}
		l.out = nil
		l.set(func(c *warpState) { c.CheckAt = time.Time{} })
		l.h.warpOnce(ctx, time.Now())
		if !open(l) {
			t.Error("nach gelungener Probe noch zu")
		}
	})
	t.Run("Regel", func(t *testing.T) {
		l := newWarpLab(t)
		if err := l.open(t); err != nil {
			t.Fatal(err)
		}
		l.f.fail["GET policies"] = true
		l.set(func(c *warpState) { c.RuleTry = time.Time{} })
		l.h.warpOnce(ctx, time.Now())
		if !open(l) {
			t.Error("kurzer Aussetzer schließt")
		}
		l.set(func(c *warpState) { c.RuleAt = time.Now().Add(-16 * time.Minute) })
		if open(l) {
			t.Error("nach einer Viertelstunde ohne Prüfung noch offen")
		}
		l.f.fail["GET policies"] = false
		l.h.warpOnce(ctx, time.Now()) // nach einem Fehler jede Minute, nicht erst nach fünf
		if !open(l) {
			t.Error("nach gelungener Prüfung noch zu")
		}
	})
}
