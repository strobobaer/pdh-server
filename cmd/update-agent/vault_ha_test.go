package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/vaultnode"
)

const vaultHAName = "tresor.example.org"

// vaultPassive: zweiter Server, auf dem noch nichts eingerichtet ist; am aktiven läuft der Tresor.
func vaultPassive(t *testing.T) *vaultFixture {
	t.Helper()
	old := certSettle
	certSettle = time.Millisecond
	t.Cleanup(func() { certSettle = old })
	f := newVaultFixture(t, false)
	f.role, f.down = vaultThere, true
	f.cert(t, vaultHAName)
	f.agent.vault.fetch = func(_ context.Context, v string, _ io.Writer) error {
		f.write(t, vaultOptDir+"/"+v+"/vaultwarden", "x")
		return nil
	}
	f.db = vaultnode.DB{ReadOnly: true, Standby: true, Role: true, Exists: true, Stand: vaultnode.Stand{Nr: 7, Soll: vaultnode.On, Live: true,
		Name: vaultHAName, Port: 8222, Rev: "ab", MailRev: "m", TestRev: "m", UID: 990, GID: 991, Version: "1.38.0"}}
	run := f.agent.vault.run
	f.agent.vault.run = func(ctx context.Context, s string, env map[string]string, stdin string, out io.Writer) error {
		err := run(ctx, s, env, stdin, out)
		switch vaultScriptName(s) {
		case "standby":
			if env["PDH_TRESOR_VERSION"] != f.db.Version || env["PDH_TRESOR_ARG"] != "990:991" || env["PDH_TRESOR_HA"] != "1" {
				t.Errorf("Angaben: %v", env)
			}
			f.write(t, vaultMetaDir+"/managed", "x")
			f.write(t, vaultUnitPath, "x")
			f.write(t, vaultStartGate, "x")
			f.write(t, "/etc/passwd", "pdh_tresor:x:990:991::/:/x\n")
			f.write(t, "/etc/group", "pdh_tresor:x:991:\n")
			_ = os.Remove(f.real(vaultOptDir + "/current"))
			if err := os.Symlink(f.db.Version, f.real(vaultOptDir+"/current")); err != nil {
				t.Skip("keine Verknüpfungen: ", err)
			}
		case "gone":
			_ = os.Remove(f.real(vaultUnitPath))
		}
		return err
	}
	return f
}

func (f *vaultFixture) ready(t *testing.T) (n vaultnode.NodeInfo) {
	t.Helper()
	b, err := os.ReadFile(f.real(vaultnode.ReadyFile))
	if err != nil || json.Unmarshal(b, &n) != nil {
		t.Fatal("keine Meldung: ", err)
	}
	return n
}

func (f *vaultFixture) mirrored(t *testing.T) { // Datei-Spiegelung
	f.write(t, vaultEnvPath, "DOMAIN=\"https://"+vaultHAName+"\"\nROCKET_PORT=\"8222\"\n")
	f.write(t, vaultnode.DataDir+"/rsa_key.pem", "x")
	f.db.Env = f.agent.vaultEnvSum()
}

func TestVaultStandbyPreparesAndReports(t *testing.T) {
	f := vaultPassive(t)
	ctx, now, try := context.Background(), time.Now(), map[string]time.Time{}
	f.agent.vaultTick(ctx, now, try)
	if n := f.ready(t); n.Ready || !strings.Contains(n.Problem, "Einstellungen") || !slices.Contains(n.Programs, "1.38.0") {
		t.Fatalf("%+v", n)
	}
	f.mirrored(t)
	f.agent.vaultTick(ctx, now.Add(time.Minute), try)
	if n := f.ready(t); !n.Ready {
		t.Fatalf("%+v", n)
	}
	st := f.agent.vaultLoad()
	if !st.Passive || !st.Live || st.Name != vaultHAName || st.Rev != "ab" || st.Nr != 7 || !st.mailOK() {
		t.Errorf("%+v", st)
	}
	if len(f.agent.vaultOwnSites()) != 1 {
		t.Error("nginx-Seite liegt nicht bereit")
	}
	if !f.down || f.dbSets != 0 || slices.Contains(f.scripts, "start") {
		t.Error("am passiven Server gestartet oder die Datenbank geändert: ", f.scripts)
	}
	if n := slices.Index(f.scripts, "standby-backup"); n < 0 || st.BackupAt.IsZero() {
		t.Error("keine Sicherung am zweiten Server: ", f.scripts)
	}
	n := len(f.scripts)
	f.agent.vaultTick(ctx, now.Add(2*time.Minute), try)
	if len(f.scripts) != n {
		t.Error("ohne Anlass erneut: ", f.scripts[n:])
	}
	// Eine alte Datei zählt als veraltet
	f.db.Env = strings.Repeat("0", 64)
	f.agent.vaultTick(ctx, now.Add(3*time.Minute), try)
	if n := f.ready(t); n.Ready || !strings.Contains(n.Problem, "veraltet") {
		t.Errorf("%+v", n)
	}
	// Angekündigtes Update: Das Programm liegt danach daneben, das laufende bleibt
	f.db.Next = "1.39.0"
	f.agent.vaultTick(ctx, now.Add(4*time.Minute), try)
	if n := f.ready(t); !slices.Contains(n.Programs, "1.39.0") || f.agent.vaultCurrent() != "1.38.0" {
		t.Errorf("%+v", n)
	}
	// Abgeschaltet am aktiven: Seite weg; entfernt: Einheit weg
	f.db.Nr, f.db.Soll, f.db.Live = 8, vaultnode.Off, false
	f.agent.vaultTick(ctx, now.Add(5*time.Minute), try)
	if len(f.agent.vaultOwnSites()) != 0 {
		t.Error("Seite bleibt")
	}
	f.db.Nr, f.db.Soll = 9, vaultnode.Gone
	f.agent.vaultTick(ctx, now.Add(6*time.Minute), try)
	if f.agent.vaultInstalled() || f.exists(vaultnode.ReadyFile) || !f.exists(vaultnode.DataDir+"/rsa_key.pem") {
		t.Error("Entfernen: ", f.scripts)
	}
}

// Wechselt während des Ladens die Rolle oder der Stand, wird nichts mehr mit dem alten Stand bereitgestellt.
func TestVaultStandbyChangedWhileLoading(t *testing.T) {
	for name, change := range map[string]func(*vaultFixture){
		"aktiv":   func(f *vaultFixture) { f.db.Standby, f.db.ReadOnly = false, false },
		"Version": func(f *vaultFixture) { f.db.Version = "1.39.0" },
	} {
		f := vaultPassive(t)
		load := f.agent.vault.fetch
		once := false
		f.agent.vault.fetch = func(ctx context.Context, v string, out io.Writer) error {
			err := load(ctx, v, out)
			if !once {
				once = true
				change(f)
			}
			return err
		}
		now, try := time.Now(), map[string]time.Time{}
		f.agent.vaultTick(context.Background(), now, try)
		if len(f.scripts) != 0 || len(f.agent.vaultOwnSites()) != 0 {
			t.Errorf("%s: %v", name, f.scripts)
		}
		if name == "Version" {
			f.mirrored(t)
			f.agent.vaultTick(context.Background(), now.Add(time.Minute), try)
			if f.agent.vaultCurrent() != "1.39.0" {
				t.Error("nicht nachgeholt: ", f.scripts)
			}
		}
	}
}

func TestVaultStandbyWithoutProgram(t *testing.T) {
	f := vaultPassive(t)
	n := 0
	f.agent.vault.fetch = func(context.Context, string, io.Writer) error { n++; return errors.New("kein Netz") }
	now, try := time.Now(), map[string]time.Time{}
	for i := range 11 {
		f.agent.vaultTick(context.Background(), now.Add(time.Duration(i)*time.Minute), try)
	}
	if n != 2 || len(f.scripts) != 0 {
		t.Error("Versuche: ", n, f.scripts)
	}
}

// Nach dem Wechsel gilt der Stand der Datenbank, und die Dateien werden geprüft.
func TestVaultMovedToActive(t *testing.T) {
	f := vaultPassive(t)
	ctx, now, try := context.Background(), time.Now(), map[string]time.Time{}
	f.mirrored(t)
	f.agent.vaultTick(ctx, now, try)
	f.role, f.down, f.db.ReadOnly, f.db.Standby = vaultHere, false, false, false
	f.db.Nr, f.db.Rev = 12, "cd"
	f.write(t, vaultMetaDir+"/fehlende-dateien", "2\n")
	f.agent.vaultTick(ctx, now.Add(time.Minute), try)
	st := f.agent.vaultLoad()
	if st.Passive || st.Missing != 2 || st.Rev != "cd" || !st.Live || f.db.Rev != "cd" || f.db.Soll != vaultnode.On || !slices.Contains(f.scripts, "moved") || f.exists(vaultnode.ReadyFile) {
		t.Fatalf("%+v %v %s", st, f.scripts, f.jobErr())
	}
}

// Der Server wird aktiv, bevor hier etwas bereitlag: Das Bereitstellen wird nachgeholt, der Stand der Datenbank bleibt.
func TestVaultActiveWithoutPreparation(t *testing.T) {
	f := vaultPassive(t)
	f.role, f.db.ReadOnly, f.db.Standby = vaultHere, false, false
	f.write(t, vaultEnvPath, "ROCKET_PORT=\"8222\"\n")
	f.db.Env = f.agent.vaultEnvSum()
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if i, j := slices.Index(f.scripts, "standby"), slices.Index(f.scripts, "moved"); i < 0 || j < i {
		t.Fatal(f.scripts, f.jobErr())
	}
	if f.db.Name != vaultHAName || f.db.Rev != "ab" || !f.db.Live || f.db.Soll != vaultnode.On {
		t.Errorf("%+v", f.db)
	}
}

func TestVaultBetweenDoesNothing(t *testing.T) {
	f := vaultLive(t)
	f.role = vaultBetween
	f.write(t, vaultMetaDir+"/update.pending", "x")
	n, sets := len(f.scripts), f.dbSets
	f.agent.vaultTick(context.Background(), time.Now().Add(48*time.Hour), map[string]time.Time{})
	if len(f.scripts) != n || f.dbSets != sets || f.agent.vaultResume() {
		t.Error("im Übergang gehandelt: ", f.scripts[n:])
	}
}

// Abschalten bei angehaltener Datenbank: gestoppt, gemeldet, später vermerkt.
func TestVaultDisableWithoutDatabase(t *testing.T) {
	f := vaultLive(t)
	if f.db.Soll != vaultnode.On || !f.db.Live {
		t.Fatalf("%+v", f.db)
	}
	f.dbErr = errors.New("weg")
	_, _ = f.call(t, "POST", "/v1/vault/disable", "")
	if !f.down || !f.exists(vaultOffFile) || !strings.Contains(f.jobErr(), "Der Dienst ist gestoppt") || !strings.Contains(f.jobErr(), "Datenbank") {
		t.Fatal(f.jobErr())
	}
	f.dbErr = nil
	f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	if f.db.Soll != vaultnode.Off || f.db.Live || f.agent.vaultLoad().Unsent {
		t.Errorf("%+v", f.db)
	}
}

// Lässt sich der Dienst nicht stoppen, wiederholt es jeder Durchgang von selbst.
func TestVaultHaltRepeats(t *testing.T) {
	for _, reachable := range []bool{false, true} {
		f := vaultLive(t)
		f.stuck, f.open = true, reachable
		_, _ = f.call(t, "POST", "/v1/vault/disable", "")
		if st := f.agent.vaultLoad(); f.down || !st.Halt || f.db.Soll != vaultnode.Off {
			t.Fatalf("%+v %s", st, f.jobErr())
		}
		now, try := time.Now(), map[string]time.Time{}
		f.agent.vaultTick(context.Background(), now, try)
		f.stuck = false
		f.agent.vaultTick(context.Background(), now.Add(time.Minute), try)
		if st := f.agent.vaultLoad(); !f.down || st.Halt || st.Live {
			t.Errorf("nicht nachgeholt: %+v", st)
		}
	}
}

// Die Startsperre fällt nur, wenn seither wieder eingeschaltet wurde.
func TestVaultOffFile(t *testing.T) {
	f := newVaultFixture(t, true)
	f.db.Nr, f.db.Soll = 5, vaultnode.On
	f.write(t, vaultOffFile, "4")
	f.agent.vaultOffCheck(f.db)
	if f.exists(vaultOffFile) {
		t.Error("Sperre bleibt trotz neuem Einschalten")
	}
	f.write(t, vaultOffFile, "5")
	f.agent.vaultOffCheck(f.db)
	if !f.exists(vaultOffFile) || !f.agent.vaultLoad().Off {
		t.Error("Abschalten ginge verloren")
	}
}

func TestVaultOpenUnsavedStaysClosed(t *testing.T) {
	f := newVaultFixture(t, true)
	f.cert(t, vaultHAName)
	if err := os.MkdirAll(f.real(vaultMetaDir+"/zustand.json.neu"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.agent.vaultOpen(context.Background(), vaultHAName, io.Discard); err == nil || f.agent.vaultLoad().Live || len(f.agent.vaultOwnSites()) != 0 {
		t.Error("gilt als geöffnet: ", err)
	}
}

func TestVaultUpdateWaitsForPartner(t *testing.T) {
	oldW, oldE := vaultNextWait, vaultNextEvery
	vaultNextWait, vaultNextEvery = 200*time.Millisecond, time.Millisecond
	defer func() { vaultNextWait, vaultNextEvery = oldW, oldE }()
	set := func(t *testing.T, p haPeer) *vaultFixture {
		f := newVaultFixture(t, true)
		f.db.Soll = vaultnode.On
		f.write(t, vaultOptDir+"/1.37.5/x", "")
		if err := os.Symlink("1.37.5", f.real(vaultOptDir+"/current")); err != nil {
			t.Skip("keine Verknüpfungen: ", err)
		}
		f.role, f.hs = vaultHere, haVerbund{Peers: []haPeer{{ID: "z", Kind: "witness", Seen: true}, p}}
		_, _ = f.call(t, "POST", "/v1/vault/update", `{"version":"1.38.0"}`)
		if f.db.Next != "" || f.agent.vaultLoad().Next != "" {
			t.Error("Ankündigung bleibt stehen")
		}
		return f
	}
	if f := set(t, haPeer{ID: "b", Kind: "node"}); len(f.scripts) != 0 || !strings.Contains(f.jobErr(), "nicht erreichbar") {
		t.Error(f.scripts, f.jobErr())
	}
	if f := set(t, haPeer{ID: "b", Kind: "node", Seen: true, Vault: &vaultnode.NodeInfo{Programs: []string{"1.37.5"}}}); len(f.scripts) != 0 || !strings.Contains(f.jobErr(), "nichts verändert") {
		t.Error(f.scripts, f.jobErr())
	}
	if f := set(t, haPeer{ID: "b", Kind: "node", Seen: true, Vault: &vaultnode.NodeInfo{Programs: []string{"1.38.0"}}}); strings.Join(f.scripts, ",") != "update" || f.jobErr() != "" {
		t.Error(f.scripts, f.jobErr())
	}
}

// Ältere Installationen: Einheit samt Startprüfung und Stand in der Datenbank kommen nach.
func TestVaultUnitRefreshedOnce(t *testing.T) {
	f := newVaultFixture(t, true)
	f.state(t, func(s *vaultState) { s.UnitRev, s.LatestAt, s.BackupAt = "", time.Now(), time.Now() })
	for range 2 {
		f.agent.vaultTick(context.Background(), time.Now(), map[string]time.Time{})
	}
	if strings.Join(f.scripts, ",") != "unit" || f.db.Soll != vaultnode.On || f.db.Port != 8222 || f.dbSets != 1 {
		t.Errorf("%v %+v %d", f.scripts, f.db, f.dbSets)
	}
}

func TestVaultStatusPartner(t *testing.T) {
	f := newVaultFixture(t, true)
	f.role, f.hs = vaultHere, haVerbund{Peers: []haPeer{{ID: "b", Kind: "node", Seen: true, Vault: &vaultnode.NodeInfo{Problem: "x"}}}}
	_, m := f.call(t, "GET", "/v1/vault/status", "")
	p, _ := m["partner"].(map[string]any)
	if m["cluster"] != true || m["standby"] != false || p["name"] != "b" || p["known"] != true || p["ready"] != false || p["problem"] != "x" {
		t.Errorf("%v", m)
	}
}

// Einschalten gleich nach dem Wechsel: Die Skripte zählen den Stand selbst weiter, trotzdem gilt danach das eigene Ergebnis.
func TestVaultEnableRightAfterMove(t *testing.T) {
	f := vaultPassive(t)
	ctx, now, try := context.Background(), time.Now(), map[string]time.Time{}
	f.mirrored(t)
	f.db.Live, f.db.Soll = false, vaultnode.Off
	f.agent.vaultTick(ctx, now, try)
	f.role, f.db.ReadOnly, f.db.Standby = vaultHere, false, false
	run := f.agent.vault.run
	f.agent.vault.run = func(ctx context.Context, s string, env map[string]string, stdin string, out io.Writer) error {
		err := run(ctx, s, env, stdin, out)
		if f.db.Soll != vaultnode.On {
			f.db.Nr, f.db.Soll = f.db.Nr+1, vaultnode.On
		}
		return err
	}
	_, _ = f.call(t, "POST", "/v1/vault/enable", "")
	if st := f.agent.vaultLoad(); f.jobErr() != "" || !st.Live || !f.db.Live || f.db.Soll != vaultnode.On || st.Nr != f.db.Nr {
		t.Fatalf("%s %+v %+v", f.jobErr(), st, f.db.Stand)
	}
}

// Mitten in der Prüfung beginnt ein Rollentausch: Der gestoppte Dienst macht aus der Sperre keine offene.
func TestVaultGateDuringMove(t *testing.T) {
	f := vaultLive(t)
	f.gate = vaultGate{Open: true, Err: "HTTP 502"}
	f.role, f.down = vaultBetween, true
	if err := f.agent.vaultGateCheck(context.Background(), io.Discard); err == nil {
		t.Error("kein Fehler")
	}
	if st := f.agent.vaultLoad(); !st.Live || st.GateOpen || !f.agent.vault.recheck.Load() || len(f.agent.vaultOwnSites()) == 0 {
		t.Errorf("%+v", st)
	}
	f.down = false // läuft er noch, wird wie sonst geschlossen
	_ = f.agent.vaultGateCheck(context.Background(), io.Discard)
	if st := f.agent.vaultLoad(); st.Live || !st.GateOpen {
		t.Errorf("%+v", st)
	}
}
