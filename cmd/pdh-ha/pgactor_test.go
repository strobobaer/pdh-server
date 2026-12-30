package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// svcLog: Dienst-Aufrufe landen als "<name> <op>" (svc = pdh, tun = Tunnel)
// im fakeRunner (eine Reihenfolge).
type svcLog struct {
	r        *fakeRunner
	name     string
	active   bool
	startErr error // Start scheitert (pdh dauerhaft „failed“)
}

func (s *svcLog) log(op string) { _, _ = s.r.Run(context.Background(), []string{s.name, op}, nil, nil) }
func (s *svcLog) Start(context.Context) error {
	s.log("start")
	s.active = s.startErr == nil
	return s.startErr
}
func (s *svcLog) Stop(context.Context) error               { s.log("stop"); s.active = false; return nil }
func (s *svcLog) Restart(context.Context) error            { s.log("restart"); s.active = true; return nil }
func (s *svcLog) Active(context.Context) bool              { return s.active }
func (s *svcLog) SetAutostart(context.Context, bool) error { return nil }

// tunOf: der Tunnel-Fake eines testActor.
func tunOf(a *pgActor) *svcLog { return a.tun.(*svcLog) }

const (
	stPrimary = "f|0/100|1|off|pdh_ha_b|"
	stStandby = "t|0/100|1|off||streaming"
)

func testActor(t *testing.T, r *fakeRunner) (*pgActor, *svcLog) {
	t.Helper()
	pg := testPG(r)
	pg.c.DataDir, pg.c.ConfDir = t.TempDir(), t.TempDir()
	svc := &svcLog{r: r, name: "svc", active: true}
	tun := &svcLog{r: r, name: "tun", active: true}
	ev := openEventLog(filepath.Join(t.TempDir(), "events.jsonl"), 5<<20, 3)
	a := newPGActor(pg, svc, tun, ev, func() pgEnv {
		return pgEnv{SelfID: "a", PartnerID: "b", PartnerAddrs: []string{"10.0.0.2"}, CAFile: "/ca.crt",
			Listen: []string{"10.0.0.1"}, SlotKeepMB: 20480, DataCurrent: true}
	})
	a.wait, a.poll = 100*time.Millisecond, 10*time.Millisecond
	return a, svc
}

// seq prüft, dass want in dieser Reihenfolge in got vorkommt (Präfixe).
func seq(t *testing.T, got []string, want ...string) {
	t.Helper()
	i := 0
	for _, g := range got {
		if i < len(want) && strings.HasPrefix(g, want[i]) {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("Reihenfolge: fehlt ab %q\nbekommen:\n  %s", want[i], strings.Join(got, "\n  "))
	}
}

func has(got []string, prefix string) bool {
	for _, g := range got {
		if strings.HasPrefix(g, prefix) {
			return true
		}
	}
	return false
}

func confText(t *testing.T, a *pgActor) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(a.pg.c.ConfDir, "conf.d", "pdh-ha.conf"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDemoteOrder(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", stPrimary, nil).
		on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
	a, _ := testActor(t, r)
	a.pushCfg = func(context.Context) error {
		_, _ = r.Run(context.Background(), []string{"push"}, nil, nil)
		return nil
	}
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemote, Term: 3, Manual: true}); err != nil {
		t.Fatal(err)
	}
	seq(t, r.list(), "push", "svc stop", "chown", "pg_ctlcluster 18 main reload", "psql: SELECT pg_terminate_backend",
		"pg_ctlcluster 18 main stop -m fast", "chown", "chown", "pg_ctlcluster 18 main start")
	if _, err := os.Stat(filepath.Join(a.pg.c.DataDir, "standby.signal")); err != nil {
		t.Fatal("standby.signal fehlt")
	}
	c := confText(t, a)
	if !strings.Contains(c, "primary_conninfo = 'host=10.0.0.2 port=5432 user=pdh_replica application_name=pdh_ha_a") ||
		!strings.Contains(c, "primary_slot_name = 'pdh_ha_a'") || strings.Contains(c, "password") {
		t.Fatalf("Standby-Konfiguration:\n%s", c)
	}
}

func TestDemotePushFailsKeepsAll(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil)
	a, _ := testActor(t, r)
	a.pushCfg = func(context.Context) error { return errors.New("Partner weg") }
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemote}); err == nil {
		t.Fatal("Fehler erwartet")
	}
	if l := r.list(); len(l) != 0 {
		t.Fatalf("nichts darf passieren: %v", l)
	}
}

// R51: Auch nach der RÃ¼cknahme durch den Step hebt der Aktor nicht selbst auf.
func TestDemoteTimeoutStaysFenced(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", stPrimary, nil).
		on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/80|sync", nil)
	a, svc := testActor(t, r)
	a.phase = func(uint64) swapPhase { return phaseWithdrawn } // der Step hat zurückgenommen (R42)
	err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemote})
	if err == nil || !strings.Contains(err.Error(), "Partner hat nicht aufgeholt") {
		t.Fatalf("Frist: %v", err)
	}
	if has(r.list(), "pg_ctlcluster 18 main stop") || svc.active {
		t.Fatalf("nach Frist nichts gestoppt, pdh bleibt aus: %v", r.list())
	}
	if !strings.Contains(confText(t, a), "default_transaction_read_only") {
		t.Fatal("Abschottung vom Aktor zurückgenommen")
	}
}

func TestPromoteOrder(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", stStandby, nil).
		on("runuser", "SELECT pg_promote", "t", nil).
		on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
	a, svc := testActor(t, r)
	svc.active = false
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4}); err != nil {
		t.Fatal(err)
	}
	seq(t, r.list(), "psql: SELECT pg_promote(true, 60)", "psql: SELECT pg_is_in_recovery()",
		"psql: SELECT pg_create_physical_replication_slot('pdh_ha_b')", "chown", "pg_ctlcluster 18 main reload", "svc restart", "tun start")
	if c := confText(t, a); !strings.Contains(c, "synchronous_standby_names = 'pdh_ha_b'") || strings.Contains(c, "primary_conninfo") {
		t.Fatalf("Konfiguration:\n%s", c)
	}
}

// Nach dem Hochstufen pdh neu starten (lief als Spiegel, nicht auf den
// Wächter warten), danach erst den Tunnel.
func TestPromoteRestartsPDH(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", stStandby, nil).
		on("runuser", "SELECT pg_promote", "t", nil).
		on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
	a, _ := testActor(t, r)
	tunOf(a).active = false
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4}); err != nil {
		t.Fatal(err)
	}
	var svc []string
	for _, l := range r.list() {
		if strings.HasPrefix(l, "svc ") || strings.HasPrefix(l, "tun ") {
			svc = append(svc, l)
		}
	}
	if strings.Join(svc, ",") != "svc restart,tun start" {
		t.Fatalf("Dienste: %v", svc)
	}
}

func TestPromoteRefusesPrimary(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil)
	a, _ := testActor(t, r)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Manual: true}); err == nil || err.Error() != "Datenbank ist kein Standby" {
		t.Fatalf("%v", err)
	}
	if has(r.list(), "psql: SELECT pg_promote") {
		t.Fatal("darf nicht hochstufen")
	}
}

func TestPromoteRefusesStaleUnlessManual(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", stStandby, nil).
		on("runuser", "SELECT pg_promote", "t", nil).
		on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
	a, _ := testActor(t, r)
	env := a.env
	a.env = func() pgEnv { e := env(); e.DataCurrent = false; return e }
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote}); err == nil || err.Error() != "Datenstand nicht aktuell" {
		t.Fatalf("automatisch: %v", err)
	}
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Manual: true}); err != nil {
		t.Fatalf("erzwungen: %v", err)
	}
}

// Ein Spiegel, der erst hochfährt: Was sich während des Wartens ändert (Datenstand, Rolle), zählt vor dem Hochstufen.
func TestPromoteChecksAgainAfterWaiting(t *testing.T) {
	for _, c := range []struct {
		name          string
		manual        bool
		stale, noRole bool // ab dem Ende des Wartens
		want          string
	}{
		{name: "nichts geändert"},
		{name: "Datenstand überholt", stale: true, want: "Datenstand nicht aktuell"},
		{name: "Datenstand überholt, von Hand", stale: true, manual: true},
		{name: "Rolle verloren", noRole: true, want: promoteRoleError{}.Error()},
		{name: "Rolle verloren, von Hand", noRole: true, manual: true, want: promoteRoleError{}.Error()},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := 0
			r := (&fakeRunner{}).
				onFn("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", func(fakeCall) (string, error) {
					if asked++; asked == 1 {
						return "", errors.New("the database system is starting up")
					}
					return stStandby, nil
				}).
				on("pg_lsclusters", "", "18 main 5432 online,recovery", nil).
				on("runuser", "SELECT pg_promote", "t", nil).
				on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
			a, _ := testActor(t, r)
			if err := os.WriteFile(filepath.Join(a.pg.c.DataDir, "standby.signal"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			env := a.env
			a.env = func() pgEnv { e := env(); e.DataCurrent = !c.stale || asked < 2; return e }
			a.stillActive = func() bool { return !c.noRole || asked < 2 }
			err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4, Manual: c.manual})
			if got := fmt.Sprint(err); c.want == "" && err != nil || c.want != "" && got != c.want {
				t.Fatalf("%v, erwartet %q", err, c.want)
			}
			if asked < 2 {
				t.Fatal("nicht gewartet")
			}
			if has(r.list(), "psql: SELECT pg_promote") != (c.want == "") {
				t.Fatalf("Hochstufen: %v", r.list())
			}
		})
	}
}

// Eine eingefrorene Datenbank, die schon als Primary startet: Ist die Rolle dann weg, bleibt sie nur lesend.
func TestPromoteFromStoppedRoleLost(t *testing.T) {
	a, r := stoppedActor(t, stPrimary)
	a.stillActive = func() bool { return !has(r.list(), "pg_ctlcluster 18 main start") }
	err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4})
	var nm interface{ noMaint() }
	if !errors.As(err, &nm) || !strings.Contains(err.Error(), promoteRoleError{}.Error()) {
		t.Fatal(err)
	}
	if !strings.Contains(confText(t, a), "default_transaction_read_only") || has(r.list(), "svc restart") || has(r.list(), "tun start") {
		t.Fatalf("nicht abgeschottet: %v", r.list())
	}
}

func TestFenceOrder(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil)
	a, svc := testActor(t, r)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActFence}); err != nil {
		t.Fatal(err)
	}
	seq(t, r.list(), "tun stop", "svc stop", "chown", "pg_ctlcluster 18 main reload", "psql: SELECT pg_terminate_backend")
	if svc.active || tunOf(a).active || !strings.Contains(confText(t, a), "default_transaction_read_only = on") {
		t.Fatal("nicht abgeschaltet")
	}
	for _, c := range r.calls {
		if strings.Contains(c.stdin, "pg_terminate_backend") && !strings.Contains(c.stdin, "backend_type = 'client backend'") {
			t.Fatalf("Replikation darf nicht beendet werden: %s", c.stdin)
		}
	}
}

func TestUnfence(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil)
	a, svc := testActor(t, r)
	svc.active, tunOf(a).active = false, false
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActUnfence}); err != nil {
		t.Fatal(err)
	}
	seq(t, r.list(), "svc start", "tun start")
	if !svc.active || !tunOf(a).active || strings.Contains(confText(t, a), "default_transaction_read_only") {
		t.Fatal("nicht zurückgenommen")
	}
	r2 := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	a2, _ := testActor(t, r2)
	if err := a2.Do(context.Background(), ha.Action{Kind: ha.ActUnfence}); err == nil {
		t.Fatal("Standby kann nicht wieder aktiv werden")
	}
}

// Passiv mit Standby: pdh läuft als Spiegel, der Tunnel nie.
func TestReconcilePassiveStandbyStartsPDH(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	a, svc := testActor(t, r)
	svc.active = false
	a.reconcile(context.Background(), ha.Passive)
	if !svc.active || tunOf(a).active || !has(r.list(), "svc start") || !has(r.list(), "tun stop") || has(r.list(), "tun start") {
		t.Fatalf("passiv + Standby: pdh an, Tunnel aus: %v", r.list())
	}
	a.reconcile(context.Background(), ha.Passive)
	n := 0
	for _, e := range a.ev.since(0, 0) {
		if e.Text == "PDH als Spiegel gestartet" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("Ereignis nur beim Wechsel von aus nach an: %d", n)
	}
	// aktiv, aber Datenbank Standby (noch nicht hochgestuft): nichts starten
	r2 := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	a2, svc2 := testActor(t, r2)
	svc2.active, tunOf(a2).active = false, false
	a2.reconcile(context.Background(), ha.Active)
	if svc2.active || tunOf(a2).active {
		t.Fatal("Abgleich darf am aktiven Knoten ohne schreibbare Datenbank nichts starten")
	}
}

// countEvents: Ereignisse mit Text-Präfix.
func countEvents(a *pgActor, prefix string) int {
	n := 0
	for _, e := range a.ev.since(0, 0) {
		if strings.HasPrefix(e.Text, prefix) {
			n++
		}
	}
	return n
}

// Ein pdh, das nach jedem Start gleich wieder aus ist (oder gar nicht
// startet), darf das Protokoll nicht alle 30 s füllen: gleicher Ausgang nur
// einmal, nach einer Stunde erneut, bei Änderung sofort.
func TestReconcileMirrorStartNoFlood(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	a, svc := testActor(t, r)
	now := time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		svc.active = false // gleich wieder abgestürzt
		a.reconcile(ctx, ha.Passive)
		now = now.Add(30 * time.Second)
	}
	if n := countEvents(a, "PDH als Spiegel gestartet"); n != 1 || countPrefix(r.list(), "svc start") != 3 {
		t.Fatalf("Start ok mehrfach: %d Ereignisse, Aufrufe %v", n, r.list())
	}
	svc.startErr = errors.New("start request repeated too quickly")
	for i := 0; i < 5; i++ {
		svc.active = false
		a.reconcile(ctx, ha.Passive)
		now = now.Add(30 * time.Second)
	}
	if n := countEvents(a, "PDH als Spiegel nicht gestartet"); n != 1 {
		t.Fatalf("gleicher Fehler: genau ein Alarm, nicht %d", n)
	}
	now = now.Add(time.Hour)
	a.reconcile(ctx, ha.Passive)
	if n := countEvents(a, "PDH als Spiegel nicht gestartet"); n != 2 {
		t.Fatalf("nach einer Stunde erneut melden: %d", n)
	}
	svc.startErr = nil
	a.reconcile(ctx, ha.Passive)
	if n := countEvents(a, "PDH als Spiegel gestartet"); n != 2 {
		t.Fatalf("wieder gestartet: melden (%d)", n)
	}
	// bewusst gestoppt (Rückführung) und danach wieder Spiegel: erneut melden
	if err := a.stopServices(ctx); err != nil {
		t.Fatal(err)
	}
	a.reconcile(ctx, ha.Passive)
	if n := countEvents(a, "PDH als Spiegel gestartet"); n != 3 {
		t.Fatalf("nach bewusstem Stopp erneut melden: %d", n)
	}
}

// Passiv ohne Standby (abgeschottet, gestoppt, Fehler): pdh aus.
func TestReconcilePassiveFencedStopsPDH(t *testing.T) {
	cases := map[string]*fakeRunner{
		"nur lesend": (&fakeRunner{}).on("runuser", "pg_is_in_recovery", "f|0/100|1|on|pdh_ha_b|", nil),
		"gestoppt": (&fakeRunner{}).
			on("runuser -u postgres -- psql", "", "", errors.New("läuft nicht")).
			on("pg_lsclusters", "", stStoppedLs, nil),
		"Fehler": (&fakeRunner{}).
			on("runuser -u postgres -- psql", "", "", errors.New("kaputt")).
			on("pg_lsclusters", "", "18 main 5432 online postgres /d /l", nil),
	}
	for name, r := range cases {
		a, svc := testActor(t, r)
		a.reconcile(context.Background(), ha.Passive)
		if svc.active || tunOf(a).active || has(r.list(), "svc start") {
			t.Fatalf("%s: pdh und Tunnel aus: %v", name, r.list())
		}
		if has(r.list(), "psql: SELECT pg_terminate_backend") {
			t.Fatalf("%s: nicht erneut abschotten: %v", name, r.list())
		}
	}
}

// Nach einem Neustart des aktiven Servers (Beobachtung: Rolle bleibt, kein
// unfence) startet der Abgleich pdh und Tunnel – sonst blieben sie aus.
func TestReconcileActiveStartsServices(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil)
	a, svc := testActor(t, r)
	svc.active, tunOf(a).active = false, false
	a.reconcile(context.Background(), ha.Active)
	if !svc.active || !tunOf(a).active {
		t.Fatal("aktiv mit schreibbarer Datenbank: pdh bzw. Tunnel nicht gestartet")
	}
	ro := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", "f|0/100|1|on|pdh_ha_b|", nil)
	a2, svc2 := testActor(t, ro)
	svc2.active = false
	a2.reconcile(context.Background(), ha.Active)
	if svc2.active {
		t.Fatal("Datenbank nur lesend (abgeschaltet): pdh darf nicht starten")
	}
}

func TestReconcileWritableNotActiveFences(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil)
	a, _ := testActor(t, r)
	a.reconcile(context.Background(), ha.Passive)
	if !strings.Contains(confText(t, a), "default_transaction_read_only = on") {
		t.Fatal("schreibbare Datenbank nicht abgeschaltet")
	}
	found := false
	for _, e := range a.ev.since(0, 0) {
		found = found || e.Text == "Nicht aktiver Server mit schreibbarer Datenbank – abgeschaltet"
	}
	if !found {
		t.Fatalf("Alarm fehlt: %+v", a.ev.since(0, 0))
	}
}

func TestReconcileNeverPromotes(t *testing.T) {
	for _, role := range []ha.Role{ha.Passive, ha.Fenced, ha.Rejoin, ha.Active} {
		r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
		a, _ := testActor(t, r)
		a.reconcile(context.Background(), role)
		if has(r.list(), "psql: SELECT pg_promote") {
			t.Fatalf("%s: Abgleich hat hochgestuft", role)
		}
	}
}

func TestReconcileStandbyFollowsActive(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	a, _ := testActor(t, r)
	a.reconcile(context.Background(), ha.Passive)
	if !strings.Contains(confText(t, a), "host=10.0.0.2") || !has(r.list(), "pg_ctlcluster 18 main reload") {
		t.Fatalf("Standby nicht auf den aktiven Knoten gestellt: %v", r.list())
	}
	n := len(r.list())
	a.reconcile(context.Background(), ha.Passive)
	for _, l := range r.list()[n:] {
		if strings.HasPrefix(l, "pg_ctlcluster") || strings.HasPrefix(l, "chown") {
			t.Fatalf("unverändert: kein Schreiben/Neuladen: %v", r.list()[n:])
		}
	}
}

// Der Abgleich läuft in der Aktions-Warteschlange, nie neben einer Aktion.
func TestReconcileSkipsWhenBusy(t *testing.T) {
	fn := newFakeNet()
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Passive, Term: 1}, fn)
	release := make(chan struct{})
	ctx := context.Background()
	d.act = blockActor{release}
	d.enqueueActions(ctx, []ha.Action{{Kind: ha.ActFence}})
	waitFor(t, 2*time.Second, "Aktion läuft", d.busy.Load)
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	pa, _ := testActor(t, r)
	d.mu.Lock()
	d.act = pa
	d.maybeReconcileLocked(ctx, time.Minute)
	d.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	if len(r.list()) != 0 {
		t.Fatalf("Abgleich lief neben der Aktion: %v", r.list())
	}
	close(release)
	waitFor(t, 2*time.Second, "Abgleich gelaufen", func() bool { return d.actionsIdle() && len(r.list()) > 0 })
}

// TestKeepAutostartOff: wieder eingeschalteter Autostart (Tunnel-Skript aus
// dem PDH) wird abgeschaltet und gemeldet, ein abgeschalteter bleibt in Ruhe.
func TestKeepAutostartOff(t *testing.T) {
	r := &fakeRunner{}
	r.on("systemctl list-unit-files", "", "cloudflared.service enabled enabled\n", nil)
	r.on("systemctl is-enabled pdh", "", "disabled\n", nil)
	r.on("systemctl is-enabled cloudflared", "", "enabled\n", nil)
	a, _ := testActor(t, r)
	a.svc = systemdService{r: r, unit: "pdh"}
	a.tun = tunnelService{s: systemdService{r: r, unit: tunnelUnit}}
	a.keepAutostartOff(context.Background())
	if !has(r.list(), "systemctl disable cloudflared") || has(r.list(), "systemctl disable pdh") {
		t.Fatalf("Aufrufe: %v", r.list())
	}
	if countEvents(a, "Autostart von Tunnel wieder abgeschaltet") != 1 {
		t.Fatal("Abschalten nicht gemeldet")
	}
	r2 := &fakeRunner{}
	r2.on("systemctl is-enabled", "", "disabled\n", nil)
	a.svc = systemdService{r: r2, unit: "pdh"}
	a.tun = tunnelService{s: systemdService{r: r2, unit: tunnelUnit}}
	a.keepAutostartOff(context.Background())
	if has(r2.list(), "systemctl disable") {
		t.Fatalf("abgeschalteter Autostart erneut abgeschaltet: %v", r2.list())
	}
}

// --- Einfrieren, Aufgeben, Hochstufen aus gestopptem Zustand ---

const stoppedLs = "18 main 5432 down postgres /d /l\n"

func TestDemoteFreezeStopsWithoutStandby(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", stPrimary, nil).
		on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
	a, _ := testActor(t, r)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemoteFreeze, Term: 3}); err != nil {
		t.Fatal(err)
	}
	l := r.list()
	seq(t, l, "tun stop", "svc stop", "pg_ctlcluster 18 main reload", "psql: SELECT pg_terminate_backend", "pg_ctlcluster 18 main stop -m fast")
	if has(l, "pg_ctlcluster 18 main start") {
		t.Fatalf("eingefroren heißt gestoppt: %v", l)
	}
	if _, err := os.Stat(filepath.Join(a.pg.c.DataDir, "standby.signal")); err == nil {
		t.Fatal("standby.signal darf nicht entstehen")
	}
	if strings.Contains(confText(t, a), "primary_conninfo") {
		t.Fatal("kein Standby-Betrieb beim Einfrieren")
	}
}

func TestDemoteFreezeWaitsForCatchUp(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", stPrimary, nil).
		on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/80|sync", nil)
	a, _ := testActor(t, r)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemoteFreeze}); err == nil {
		t.Fatal("Frist erwartet")
	}
	if has(r.list(), "pg_ctlcluster 18 main stop") {
		t.Fatal("ohne Gleichstand nicht stoppen")
	}
}

func TestAbandonSkipsCatchUp(t *testing.T) {
	// Partner hat nicht aufgeholt – Aufgeben wartet trotzdem nicht darauf.
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", stPrimary, nil).
		on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/80|sync", nil)
	a, svc := testActor(t, r)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActAbandon, Term: 3}); err != nil {
		t.Fatal(err)
	}
	l := r.list()
	seq(t, l, "tun stop", "svc stop", "pg_ctlcluster 18 main stop -m fast")
	if svc.active || has(l, "pg_ctlcluster 18 main start") {
		t.Fatalf("nur stoppen: %v", l)
	}
	if _, err := os.Stat(filepath.Join(a.pg.c.DataDir, "standby.signal")); err == nil {
		t.Fatal("standby.signal darf nicht entstehen")
	}
}

func TestFreezeStopsStandby(t *testing.T) {
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stStandby, nil)
	a, _ := testActor(t, r)
	sig := filepath.Join(a.pg.c.DataDir, "standby.signal")
	if err := os.WriteFile(sig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.freeze(context.Background()); err != nil {
		t.Fatal(err)
	}
	l := r.list()
	if !has(l, "pg_ctlcluster 18 main stop -m fast") || has(l, "pg_ctlcluster 18 main start") {
		t.Fatalf("Befehle: %v", l)
	}
	if _, err := os.Stat(sig); err != nil {
		t.Fatal("standby.signal muss bleiben")
	}
}

// stoppedActor: Cluster steht, nach "start" meldet PostgreSQL den Zustand state.
func stoppedActor(t *testing.T, state string) (*pgActor, *fakeRunner) {
	t.Helper()
	up := false
	r := (&fakeRunner{}).
		onFn("pg_ctlcluster 18 main start", "", func(fakeCall) (string, error) { up = true; return "", nil }).
		onFn("pg_lsclusters", "", func(fakeCall) (string, error) {
			if up {
				return "18 main 5432 online postgres /d /l\n", nil
			}
			return stoppedLs, nil
		}).
		onFn("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", func(fakeCall) (string, error) {
			if !up {
				return "", errors.New("läuft nicht")
			}
			return state, nil
		}).
		on("runuser", "SELECT pg_promote", "t", nil).
		on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
	a, _ := testActor(t, r)
	return a, r
}

func TestPromoteFromStoppedPrimary(t *testing.T) {
	a, r := stoppedActor(t, stPrimary)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4}); err != nil {
		t.Fatal(err)
	}
	l := r.list()
	if !has(l, "pg_ctlcluster 18 main start") || has(l, "psql: SELECT pg_promote") {
		t.Fatalf("start ja, pg_promote nein: %v", l)
	}
	seq(t, l, "pg_ctlcluster 18 main start", "chown", "pg_ctlcluster 18 main reload", "svc restart", "tun start")
	if c := confText(t, a); !strings.Contains(c, "synchronous_standby_names = 'pdh_ha_b'") || strings.Contains(c, "default_transaction_read_only") {
		t.Fatalf("Konfiguration:\n%s", c)
	}
}

func TestPromoteFromStoppedStandby(t *testing.T) {
	a, r := stoppedActor(t, stStandby)
	if err := os.WriteFile(filepath.Join(a.pg.c.DataDir, "standby.signal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4}); err != nil {
		t.Fatal(err)
	}
	seq(t, r.list(), "pg_ctlcluster 18 main start", "psql: SELECT pg_promote(true, 60)", "svc restart", "tun start")
}

func TestPromoteStaleStoppedDoesNotStart(t *testing.T) {
	a, r := stoppedActor(t, stPrimary)
	env := a.env
	a.env = func() pgEnv { e := env(); e.DataCurrent = false; return e }
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote}); err == nil || err.Error() != "Datenstand nicht aktuell" {
		t.Fatalf("Fehler erwartet: %v", err)
	}
	if has(r.list(), "pg_ctlcluster 18 main start") {
		t.Fatalf("abgelehntes Hochstufen darf nicht starten: %v", r.list())
	}
}

func TestDemoteFreezeIdempotentWhenStopped(t *testing.T) {
	a, r := stoppedActor(t, stPrimary)
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemoteFreeze, Term: 3}); err != nil {
		t.Fatal(err)
	}
	l := r.list()
	if has(l, "pg_ctlcluster") || has(l, "svc ") || has(l, "tun ") {
		t.Fatalf("nichts zu tun: %v", l)
	}
}

// finalLog: mirrorFinal-Fake, das seinen Aufruf in der Reihenfolge des fakeRunner festhält.
func finalLog(r *fakeRunner, err error) func(context.Context) error {
	return func(context.Context) error {
		_, _ = r.Run(context.Background(), []string{"mirrorfinal"}, nil, nil)
		return err
	}
}

// Der letzte Dateiabgleich läuft nach dem Abschotten (Dienste aus, nur lesend)
// und vor dem Warten auf den Gleichstand – so kann nach ihm nichts Neues kommen.
func TestDemoteRunsFinalSyncAfterFence(t *testing.T) {
	for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActDemoteFreeze} {
		t.Run(string(kind), func(t *testing.T) {
			r := (&fakeRunner{}).
				on("runuser", "pg_is_in_recovery", stPrimary, nil).
				on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
			a, _ := testActor(t, r)
			a.pushCfg = func(context.Context) error {
				_, _ = r.Run(context.Background(), []string{"push"}, nil, nil)
				return nil
			}
			a.mirrorFinal = finalLog(r, nil)
			if err := a.Do(context.Background(), ha.Action{Kind: kind, Term: 3, Manual: true}); err != nil {
				t.Fatal(err)
			}
			seq(t, r.list(), "push", "svc stop", "psql: SELECT pg_terminate_backend", "mirrorfinal",
				"psql: SELECT application_name", "pg_ctlcluster 18 main stop")
		})
	}
}

// Scheitert der letzte Abgleich, wird zurückgenommen wie bei fehlendem Gleichstand.
func TestDemoteFinalSyncFails(t *testing.T) {
	for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActDemoteFreeze} {
		t.Run(string(kind), func(t *testing.T) {
			r := (&fakeRunner{}).
				on("runuser", "pg_is_in_recovery", stPrimary, nil).
				on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
			a, svc := testActor(t, r)
			a.phase = func(uint64) swapPhase { return phaseWithdrawn } // der Step hat zurückgenommen (R42)
			a.mirrorFinal = finalLog(r, errors.New("rsync 23"))
			err := a.Do(context.Background(), ha.Action{Kind: kind, Term: 3, Manual: true})
			if err == nil || err.Error() != "Letzter Abgleich der Dateien nicht fertig: rsync 23" {
				t.Fatalf("Fehler: %v", err)
			}
			l := r.list()
			if has(l, "pg_ctlcluster 18 main stop") {
				t.Fatalf("nach dem Fehler darf nichts mehr abgegeben werden: %v", l)
			}
			if svc.active || tunOf(a).active {
				t.Fatal("Dienste vom Aktor wieder gestartet (R51)")
			}
			if !strings.Contains(confText(t, a), "default_transaction_read_only") {
				t.Fatalf("Abschottung vom Aktor zurückgenommen:\n%s", confText(t, a))
			}
			if _, serr := os.Stat(filepath.Join(a.pg.c.DataDir, "standby.signal")); serr == nil {
				t.Fatal("Rolle verändert: standby.signal liegt da")
			}
		})
	}
}

// abandon (Rücktausch ohne Rückweg) und die Übernahme am Partner kennen keinen letzten Abgleich.
func TestAbandonNoFinalSync(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", stStandby, nil).
		on("runuser", "SELECT pg_promote", "t", nil).
		on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
	a, _ := testActor(t, r)
	a.mirrorFinal = finalLog(r, errors.New("darf nicht laufen"))
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActAbandon, Term: 3}); err != nil {
		t.Fatal(err)
	}
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4, Manual: true}); err != nil {
		t.Fatal(err)
	}
	if has(r.list(), "mirrorfinal") {
		t.Fatalf("letzter Abgleich bei abandon/Übernahme: %v", r.list())
	}
}

// C1: Hat der Partner übernommen (Rücknahme nicht mehr erlaubt), bleibt der
// Server abgeschottet – auch wenn der letzte Abgleich oder der Gleichstand scheitern.
func TestDemoteNoUndoWhenRoleGone(t *testing.T) {
	for _, c := range []struct {
		name string
		mod  func(a *pgActor, r *fakeRunner)
	}{
		{"letzter Abgleich", func(a *pgActor, r *fakeRunner) { a.mirrorFinal = finalLog(r, errors.New("abgebrochen")) }},
		{"Gleichstand", func(a *pgActor, r *fakeRunner) {}},
	} {
		for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActDemoteFreeze} {
			t.Run(c.name+"/"+string(kind), func(t *testing.T) {
				lag := "pdh_ha_b|streaming|0/100|0/100|sync"
				if c.name == "Gleichstand" {
					lag = "pdh_ha_b|streaming|0/100|0/80|sync"
				}
				r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil).on("runuser", "pg_stat_replication", lag, nil)
				a, svc := testActor(t, r)
				c.mod(a, r)
				marked := false
				a.phase = func(uint64) swapPhase { return phaseTaken }
				a.refused = func() { marked = true }
				err := a.Do(context.Background(), ha.Action{Kind: kind, Term: 3, Manual: true})
				// N3: auf dem Fehlerpfad derselbe Fehlertyp wie vor dem Stopp, sonst setzt der Dienst Wartung
				var taken swapTakenError
				if !errors.As(err, &taken) {
					t.Fatalf("swapTakenError erwartet: %T %v", err, err)
				}
				if has(r.list(), "svc start") || has(r.list(), "tun start") || svc.active || tunOf(a).active {
					t.Fatalf("Dienste trotz verlorener Rolle wieder an: %v", r.list())
				}
				if !strings.Contains(confText(t, a), "default_transaction_read_only = on") {
					t.Fatal("Datenbank trotz verlorener Rolle wieder schreibbar")
				}
				// die Marke „Rücknahme verweigert“ setzt nur demote, nicht demote_freeze (R32.4)
				if marked != (kind == ha.ActDemote) {
					t.Fatalf("Marke gesetzt=%v bei %s", marked, kind)
				}
			})
		}
	}
}

// Ungewisser Stand der Rolle (etwa abgeschaltet): keine Rücknahme, keine Marke, der ursprüngliche
// Fehler bleibt; demote stoppt nicht. demote_freeze hält wie bisher nur ein zurückgenommener Tausch auf.
func TestDemotePhaseUnknownStaysFenced(t *testing.T) {
	for _, c := range []struct {
		name string
		lag  string
		mod  func(a *pgActor, r *fakeRunner)
		want string
	}{
		{"letzter Abgleich", "pdh_ha_b|streaming|0/100|0/100|sync", func(a *pgActor, r *fakeRunner) { a.mirrorFinal = finalLog(r, errors.New("abgebrochen")) }, "Letzter Abgleich"},
		{"Gleichstand", "pdh_ha_b|streaming|0/100|0/80|sync", func(*pgActor, *fakeRunner) {}, "nicht aufgeholt"},
	} {
		for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActDemoteFreeze} {
			t.Run(c.name+"/"+string(kind), func(t *testing.T) {
				r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil).on("runuser", "pg_stat_replication", c.lag, nil)
				a, svc := testActor(t, r)
				c.mod(a, r)
				marked := false
				a.phase = func(uint64) swapPhase { return phaseUnknown }
				a.refused = func() { marked = true }
				err := a.Do(context.Background(), ha.Action{Kind: kind, Term: 3, Manual: true})
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("Fehler: %v", err)
				}
				if has(r.list(), "svc start") || svc.active || tunOf(a).active || marked {
					t.Fatalf("Dienste oder Marke trotz ungewisser Rolle: Marke=%v %v", marked, r.list())
				}
				if !strings.Contains(confText(t, a), "default_transaction_read_only = on") {
					t.Fatal("Datenbank trotz ungewisser Rolle wieder schreibbar")
				}
				ungewiss := false
				for _, e := range a.ev.since(0, 100) {
					ungewiss = ungewiss || strings.Contains(e.Text, "ungewiss")
				}
				if !ungewiss {
					t.Fatal("kein Alarm „Abschottung bleibt“")
				}
			})
		}
	}
	// vor dem Stopp: demote lässt die Datenbank nur lesend und stoppt nicht
	r := (&fakeRunner{}).on("runuser", "pg_is_in_recovery", stPrimary, nil).on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
	a, _ := testActor(t, r)
	a.phase = func(uint64) swapPhase { return phaseUnknown }
	err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemote, Term: 3, Manual: true})
	var nm interface{ noMaint() }
	if !errors.As(err, &nm) || has(r.list(), "pg_ctlcluster 18 main stop") || has(r.list(), "svc start") {
		t.Fatalf("Fehler=%v: %v", err, r.list())
	}
}

// M3: Ist der Tausch vor dem Stoppen schon zurückgenommen (handing false), wird nicht gestoppt.
func TestDemoteChecksHandoverBeforeStop(t *testing.T) {
	for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActDemoteFreeze} {
		t.Run(string(kind), func(t *testing.T) {
			r := (&fakeRunner{}).
				on("runuser", "pg_is_in_recovery", stPrimary, nil).
				on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
			a, svc := testActor(t, r)
			a.phase = func(uint64) swapPhase { return phaseWithdrawn } // Step hat zurückgenommen
			if err := a.Do(context.Background(), ha.Action{Kind: kind, Term: 3, Manual: true}); err == nil {
				t.Fatal("Fehler erwartet")
			}
			if has(r.list(), "pg_ctlcluster 18 main stop") {
				t.Fatalf("gestoppt trotz zurückgenommenem Tausch: %v", r.list())
			}
			if svc.active || !strings.Contains(confText(t, a), "default_transaction_read_only = on") {
				t.Fatal("vom Aktor zurückgenommen (R51)")
			}
		})
	}
}

// R31.2: Übernahme von Hand nimmt einen laufenden, nur lesenden Primary an und schaltet ihn schreibbar;
// ohne Handbefehl bleibt es bei der Ablehnung.
func TestPromoteManualReadOnlyPrimary(t *testing.T) {
	ro := "f|0/100|1|on|pdh_ha_b|"
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", ro, nil).
		onFn("runuser", "SELECT pg_is_in_recovery()", func(c fakeCall) (string, error) {
			if strings.Contains(c.stdin, "pg_last_wal") {
				return ro, nil
			}
			return "f", nil
		})
	a, svc := testActor(t, r)
	svc.active = false
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 3}); err == nil {
		t.Fatal("ohne Handbefehl muss das Hochstufen abgelehnt werden")
	}
	if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 3, Manual: true}); err != nil {
		t.Fatalf("Übernahme von Hand: %v", err)
	}
	if has(r.list(), "psql: SELECT pg_promote") {
		t.Fatal("pg_promote auf einem Primary")
	}
	if strings.Contains(confText(t, a), "default_transaction_read_only") || !svc.active || !tunOf(a).active {
		t.Fatal("nicht schreibbar oder Dienste aus")
	}
}

// R32.3: Hat der Partner übernommen, stoppt demote nicht und wird nicht Standby: die Datenbank
// bleibt nur lesend, die Marke wird gesetzt (Wiederanbindung über pg_rewind). demote_freeze
// läuft wie bisher zu Ende, ohne Marke.
func TestDemoteTakenOverStaysReadOnly(t *testing.T) {
	for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActDemoteFreeze} {
		t.Run(string(kind), func(t *testing.T) {
			r := (&fakeRunner{}).
				on("runuser", "pg_is_in_recovery", stPrimary, nil).
				on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
			a, _ := testActor(t, r)
			marked := false
			a.phase = func(uint64) swapPhase { return phaseTaken }
			a.refused = func() { marked = true }
			err := a.Do(context.Background(), ha.Action{Kind: kind, Term: 3, Manual: true})
			stopped := has(r.list(), "pg_ctlcluster 18 main stop")
			if kind == ha.ActDemote {
				var nm interface{ noMaint() }
				if err == nil || !errors.As(err, &nm) || stopped || !marked || has(r.list(), "svc start") {
					t.Fatalf("demote: Fehler=%v gestoppt=%v Marke=%v: %v", err, stopped, marked, r.list())
				}
				if !strings.Contains(confText(t, a), "default_transaction_read_only = on") {
					t.Fatal("nicht mehr nur lesend")
				}
				return
			}
			if err != nil || !stopped || marked {
				t.Fatalf("demote_freeze: Fehler=%v gestoppt=%v Marke=%v", err, stopped, marked)
			}
		})
	}
}

// R31.4: „Rollentausch wurde inzwischen abgebrochen“ setzt wie der letzte Abgleich keine Wartung.
func TestWithdrawnSwapErrorNoMaintenance(t *testing.T) {
	r := (&fakeRunner{}).
		on("runuser", "pg_is_in_recovery", stPrimary, nil).
		on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
	a, _ := testActor(t, r)
	a.phase = func(uint64) swapPhase { return phaseWithdrawn }
	err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemote, Term: 3, Manual: true})
	var nm interface{ noMaint() }
	if err == nil || !errors.As(err, &nm) {
		t.Fatalf("Fehler ohne Wartung erwartet: %v", err)
	}
}
