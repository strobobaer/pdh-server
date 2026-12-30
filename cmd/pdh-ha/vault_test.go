package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/vaultnode"
	"pdh/internal/ha"
)

// Mit Kennwort-Tresor lässt sich ein Verbund einrichten; als zweiter Server beitreten geht nicht, seine Datenbank würde ersetzt.
func TestVaultClusterSetupAndJoin(t *testing.T) {
	old := vaultUnitFile
	defer func() { vaultUnitFile = old }()
	vaultUnitFile = filepath.Join(t.TempDir(), "pdh-tresor.service")
	if err := refuseVault(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultUnitFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := store{etc: t.TempDir(), state: t.TempDir()}
	if err := setupFiles(st, setupOpts{ID: "a", Addrs: []string{"127.0.0.1:7480"}}); err != nil || !configured(st) {
		t.Errorf("setup: %v", err)
	}
	if err := refuseVault(); err == nil || !strings.Contains(err.Error(), "zweiter Server") {
		t.Errorf("Beitritt: %v", err)
	}
}

func TestVaultRefusedByJoinScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	b, err := os.ReadFile("../../scripts/pdh-ha-join.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(s, "# Der Kennwort-Tresor des ersten")
	if i < 0 || i > strings.Index(s, "apt-get") {
		t.Fatal("Prüfung fehlt oder kommt zu spät")
	}
	part := s[i : i+strings.Index(s[i:], "\nfi\n")+4]
	for _, c := range []struct {
		vars   string
		refuse bool
	}{{`UPDATE="" WITNESS=0`, true}, {`UPDATE=abc WITNESS=0`, false}, {`UPDATE="" WITNESS=1`, false}, {`PDH_TRESOR_UNIT_FILE=/gibt/es/nicht UPDATE="" WITNESS=0`, false}} {
		cmd := exec.Command(bash, "-c", "set -euo pipefail\nfail() { echo \"$*\"; exit 1; }\nPDH_TRESOR_UNIT_FILE=/\n"+c.vars+"\n"+part)
		out, err := cmd.CombinedOutput()
		if c.refuse && !strings.Contains(string(out), "auch die des Tresors") {
			t.Errorf("Hinweis auf --voll fehlt: %s", out)
		}
		if (err != nil) != c.refuse || c.refuse && !strings.Contains(string(out), "Kennwort-Tresor") {
			t.Errorf("%s: %v %s", c.vars, err, out)
		}
	}
}

// vaultFake zählt, was mit dem Dienst geschah.
type vaultFake struct {
	started, stopped atomic.Int32
	active           atomic.Bool
	stop             func(ctx context.Context) error
}

func (f *vaultFake) Start(context.Context) error { f.started.Add(1); return nil }
func (f *vaultFake) Stop(ctx context.Context) error {
	f.stopped.Add(1)
	if f.stop != nil {
		return f.stop(ctx)
	}
	return nil
}
func (f *vaultFake) Restart(context.Context) error            { return nil }
func (f *vaultFake) Active(context.Context) bool              { return f.active.Load() }
func (f *vaultFake) SetAutostart(context.Context, bool) error { return nil }

func vaultActor(t *testing.T, v serviceCtl) (*pgActor, *eventLog) {
	t.Helper()
	ev := openEventLog(filepath.Join(t.TempDir(), "e.jsonl"), 1<<20, 2)
	return &pgActor{svc: noService{}, tun: noService{}, vault: v, ev: ev, now: time.Now}, ev
}

// Ein hängender oder fehlerhafter Tresor hält das Abgeben nur kurz auf und macht nie einen Fehler daraus.
func TestVaultStopNeverBlocksSwap(t *testing.T) {
	old := vaultStopWait
	defer func() { vaultStopWait = old }()
	vaultStopWait = 100 * time.Millisecond
	hang := make(chan struct{})
	defer close(hang)
	for n, stop := range map[string]func(context.Context) error{
		"hängt":  func(context.Context) error { <-hang; return nil }, // beachtet nicht einmal die Frist
		"Fehler": func(context.Context) error { return errors.New("x") },
	} {
		a, _ := vaultActor(t, &vaultFake{stop: stop})
		t0 := time.Now()
		if err := a.stopServices(context.Background()); err != nil {
			t.Errorf("%s: %v", n, err)
		}
		if d := time.Since(t0); d > 2*time.Second {
			t.Errorf("%s: %s gewartet", n, d)
		}
	}
	a, _ := vaultActor(t, nil)
	a.vault = nil
	if err := a.stopServices(context.Background()); err != nil {
		t.Error(err)
	}
}

type vaultRunner struct{ calls []string }

func (r *vaultRunner) Run(_ context.Context, argv []string, _ []string, _ []byte) ([]byte, error) {
	r.calls = append(r.calls, strings.Join(argv, " "))
	if argv[1] == "is-active" {
		return []byte("inactive\n"), errors.New("3")
	}
	return nil, nil
}

// Gestartet wird nur, wenn der Dienst hier bereitliegt und laut Datenbank laufen soll – und ohne zu warten.
func TestVaultStartOnlyWhenWanted(t *testing.T) {
	old := vaultUnitFile
	defer func() { vaultUnitFile = old }()
	vaultUnitFile = filepath.Join(t.TempDir(), "u")
	for _, c := range []struct {
		here, want bool
		start      string
	}{{false, true, ""}, {true, false, ""}, {true, true, "systemctl start --no-block pdh-tresor"}} {
		if c.here {
			_ = os.WriteFile(vaultUnitFile, nil, 0o600)
		}
		r := &vaultRunner{}
		v := vaultService{s: systemdService{r: r, unit: vaultnode.Unit}, r: r, want: func(context.Context) bool { return c.want }}
		if err := v.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(r.calls, ";"); c.start == "" && strings.Contains(got, " start") || c.start != "" && !strings.HasSuffix(got, c.start) {
			t.Errorf("%+v: %s", c, got)
		}
		r.calls = nil
		_ = v.SetAutostart(context.Background(), true)
		if (len(r.calls) == 1) != (c.here && c.want) {
			t.Errorf("Autostart %+v: %v", c, r.calls)
		}
	}
}

func TestVaultInfoExpires(t *testing.T) {
	old := vaultReadyFile
	defer func() { vaultReadyFile = old }()
	vaultReadyFile = filepath.Join(t.TempDir(), "bereit.json")
	var c vaultInfoCache
	now := time.Now()
	if c.refresh(); c.fresh(now) != nil {
		t.Error("ohne Datei")
	}
	_ = os.WriteFile(vaultReadyFile, []byte(`{"at":"`+now.UTC().Format(time.RFC3339)+`","ready":true,"programs":["1.38.0"]}`), 0o600)
	c.refresh()
	if n := c.fresh(now); n == nil || !n.Ready || n.Programs[0] != "1.38.0" {
		t.Error(n)
	}
	if c.fresh(now.Add(vaultnode.MaxAge+time.Minute)) != nil {
		t.Error("veraltete Meldung zählt noch")
	}
}

func vaultMirrorFix(t *testing.T) *mirrorFix {
	f := newMirrorFix(t)
	for _, p := range []string{vaultnode.DataDir, vaultnode.ConfDir} {
		f.files[p], f.full[p] = true, true
	}
	return f
}

func vaultLabel(argv []string) bool { return strings.Contains(argv[len(argv)-1], ":tresor") }

// Die Dateien des Tresors zählen nicht zum Abgleich: Ihr Fehler verzögert weder den Erstabgleich noch den Platzbedarf.
func TestVaultMirrorIsSoft(t *testing.T) {
	f := vaultMirrorFix(t)
	f.freeK, f.free, f.sizes = true, 1000, map[string]int64{vaultnode.DataDir: 1 << 40}
	var order []bool
	f.rs.fn = func(_ context.Context, argv []string) error {
		order = append(order, vaultLabel(argv))
		if vaultLabel(argv) {
			return errors.New("kaputt")
		}
		return nil
	}
	f.w.set(true, ha.Active, 1, mirrorSettings)
	ctx := context.Background()
	if err := f.w.runAll(ctx); err != nil {
		t.Fatal(err)
	}
	st := f.w.snapshot()
	if !st.FirstDone || st.Err != "" || st.PerLabel["tresor"].Err == "" || len(order) < 5 || order[0] || !order[len(order)-1] {
		t.Errorf("%+v %v", st, order)
	}
	if len(f.texts("alarm")) != 0 {
		t.Error(f.texts("alarm"))
	}
	f.advance(mirrorAlarmAfter(mirrorSettings) + time.Minute)
	_ = f.w.runAll(ctx)
	if al := strings.Join(f.texts("alarm"), "\n"); !strings.Contains(al, "Kennwort-Tresor") || strings.Contains(al, "gestört") {
		t.Errorf("Alarm nach der Frist: %s", al)
	}
	f.rs.fn = nil
	if _ = f.w.runAll(ctx); f.w.snapshot().PerLabel["tresor"].LastOK.IsZero() {
		t.Error("nicht nachgeholt")
	}
	// Leer geworden: nie den Bestand des Partners löschen
	f.full[vaultnode.DataDir] = false
	n := 0
	f.rs.fn = func(_ context.Context, argv []string) error {
		if strings.HasSuffix(argv[len(argv)-1], ":tresor") {
			n++
		}
		return nil
	}
	if err := f.w.runAll(ctx); err != nil || n != 0 {
		t.Error(err, n)
	}
}

// Beim Rollentausch bricht eine laufende Übertragung ab, und der letzte Abgleich gelingt auch, wenn der Tresor hängt.
func TestVaultMirrorNeverHoldsSwap(t *testing.T) {
	old := mirrorSoftFinal
	defer func() { mirrorSoftFinal = old }()
	mirrorSoftFinal = 100 * time.Millisecond
	f := vaultMirrorFix(t)
	started := make(chan struct{}, 10)
	f.rs.fn = func(ctx context.Context, argv []string) error {
		if vaultLabel(argv) {
			started <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	f.w.set(true, ha.Active, 1, mirrorSettings)
	done := make(chan error, 1)
	go func() { done <- f.w.runAll(context.Background()) }()
	<-started
	t0 := time.Now()
	if err := f.w.finalSync(context.Background(), 20*time.Second); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Errorf("%s gewartet", d)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if w := strings.Join(f.texts("warn"), "\n"); !strings.Contains(w, "beim Rollentausch nicht vollständig") || !strings.Contains(w, "/var/lib/.pdh-papierkorb/JJJJ-MM-TT/tresor") {
		t.Error(w)
	}
}

// Ohne den Benutzer am anderen Server ruhen die Quellen still; abweichende Nummern halten nur sie an.
func TestVaultMirrorUIDs(t *testing.T) {
	f := vaultMirrorFix(t)
	partner := "pdh=1:1"
	f.w.d.uids = func() (string, string) { return "pdh=1:1,pdh_tresor=990:990", partner }
	f.w.set(true, ha.Active, 1, mirrorSettings)
	run := func() (n int) {
		f.rs.fn = func(_ context.Context, argv []string) error {
			if vaultLabel(argv) {
				n++
			}
			return nil
		}
		f.advance(time.Minute)
		if err := f.w.runAll(context.Background()); err != nil {
			t.Error(err)
		}
		return n
	}
	if n := run(); n != 0 || len(f.texts("alarm")) != 0 {
		t.Error(n, f.texts("alarm"))
	}
	partner = "pdh=1:1,pdh_tresor=991:990"
	if n := run(); n != 0 || len(f.texts("alarm")) != 1 || f.w.snapshot().Err != "" {
		t.Error(n, f.texts("alarm"), f.w.snapshot().Err)
	}
	// Auch die Sofort-Übertragung hält an, ohne als gestört zu gelten
	f.w.d.lexists = func(string) bool { return true }
	n := f.rs.count()
	for _, l := range []string{vaultnode.DataLabel, vaultnode.ConfLabel} {
		if err := f.w.runPaths(context.Background(), l, []string{"a"}); !errors.As(err, new(uidHoldError)) {
			t.Errorf("%s: %v", l, err)
		}
	}
	f.w.onWatch(context.Background(), newMirrorWatch(nil, time.Hour, func(string, []string) {}, func() {}), vaultnode.DataLabel, []string{"a"})
	if f.rs.count() != n || f.w.snapshot().WatchErr != "" {
		t.Error("Sofort-Übertragung: ", f.rs.count()-n, f.w.snapshot().WatchErr)
	}
	partner = "pdh=1:1,pdh_tresor=990:990"
	if n := run(); n != 2 {
		t.Error(n)
	}
	if err := f.w.runPaths(context.Background(), vaultnode.DataLabel, []string{"a"}); err != nil {
		t.Error(err)
	}
}

// Auch der Empfänger nimmt die Dateien bei abweichender Nummer nicht an und rührt den Ordner nicht an.
func TestVaultMirrorRecvUIDs(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	on := mirrorSettings
	on.MirrorOn = true
	v := mirrorInboxView{Role: ha.Passive, Term: 1, Settings: on, UIDs: "pdh=1:1,pdh_tresor=970:970", PeerUIDs: "pdh=2:2,pdh_tresor=949:970"}
	in := newMirrorInbox(mirrorInboxDeps{ev: testEvents(t), repo: dir, statePath: filepath.Join(dir, mirrorInboxFile), view: func() mirrorInboxView { return v },
		sources: func(ha.Settings) []ha.MirrorSource {
			return []ha.MirrorSource{{Label: vaultnode.DataLabel, Path: dir + "/tresor", Soft: true}}
		}})
	_, _, r := in.Accept(context.Background(), "a", "node", mirrorRequest{Label: vaultnode.DataLabel, Term: 1})
	if !strings.Contains(r, "Benutzerkennung pdh_tresor: hier 970, Partner 949") {
		t.Error(r)
	}
	if _, err := os.Stat(dir + "/tresor"); err == nil {
		t.Error("Zielordner angelegt")
	}
	v.PeerUIDs = "pdh=2:2,pdh_tresor=970:970"
	if _, _, r = in.Accept(context.Background(), "a", "node", mirrorRequest{Label: vaultnode.DataLabel, Term: 1}); strings.Contains(r, "Benutzerkennung") {
		t.Error(r)
	}
}

// Übernahme ohne Tresor, danach eingerichtet: kein Alarm, und Gelöschtes verschwindet auch am Partner. Gab es ihn am Partner
// schon, bleibt es bei der Bestätigung.
func TestVaultMirrorSetupAfterPromote(t *testing.T) {
	for _, known := range []bool{false, true} {
		f := vaultMirrorFix(t)
		own, partner := "pdh=1:1", "pdh=1:1"
		if known {
			partner = "pdh=1:1,pdh_tresor=990:990"
		}
		f.w.d.proof = func(l string) (bool, bool) { return l != vaultnode.DataLabel && l != vaultnode.ConfLabel, false }
		f.w.d.uids = func() (string, string) { return own, partner }
		for _, p := range []string{vaultnode.DataDir, vaultnode.ConfDir} {
			f.files[p], f.full[p] = false, false
		}
		f.w.set(true, ha.Passive, 1, mirrorSettings)
		f.w.set(true, ha.Active, 2, mirrorSettings)
		if err := f.w.runAll(context.Background()); err != nil {
			t.Fatal(err)
		}
		own, partner = "pdh=1:1,pdh_tresor=990:990", "pdh=1:1,pdh_tresor=990:990"
		for _, p := range []string{vaultnode.DataDir, vaultnode.ConfDir} {
			f.files[p], f.full[p] = true, true
		}
		f.advance(time.Minute)
		if err := f.w.runAll(context.Background()); err != nil {
			t.Fatal(err)
		}
		if n := len(f.texts("alarm")); (n != 0) != known || f.w.unproven(vaultnode.DataLabel) != known {
			t.Errorf("Tresor am Partner %v: %v", known, f.texts("alarm"))
		}
	}
}

type hangRunner struct{ calls []string }

func (r *hangRunner) Run(ctx context.Context, argv []string, _ []string, _ []byte) ([]byte, error) {
	r.calls = append(r.calls, argv[1])
	if argv[1] == "stop" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil, ctx.Err()
}

// Hängt der Dienst, wird er hart beendet: Er darf nicht neben dem neuen aktiven Server weiterlaufen.
func TestVaultStopKillsHanging(t *testing.T) {
	old := vaultUnitFile
	defer func() { vaultUnitFile = old }()
	vaultUnitFile = filepath.Join(t.TempDir(), "u")
	if err := os.WriteFile(vaultUnitFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &hangRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	v := vaultService{s: systemdService{r: r, unit: "pdh-tresor.service"}, r: r}
	if err := v.Stop(ctx); err != nil || r.calls[len(r.calls)-1] != "kill" {
		t.Errorf("%v %v", err, r.calls)
	}
}
