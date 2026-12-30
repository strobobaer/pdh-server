package main

// Kennwort-Tresor im Ausfallschutz-Verbund (Etappe 2, Entwurf 2026-12-29-kennwort-tresor-design.md, Abschnitt 6).
//
// Der Dienst läuft nur am aktiven Server; Starten und Stoppen beim Rollentausch macht pdh-ha. Der Agent
//   - führt Aufträge nur am aktiven Server aus,
//   - hält am passiven Server Programm, Benutzer, Einheit und nginx-Seite bereit und meldet das (vaultnode.NodeInfo),
//   - prüft nach einem Wechsel, ob alles mitgekommen ist.
//
// Was gewollt ist, steht in PostgreSQL (vaultnode.Stand) und wandert mit der Replikation. Der eigene Zustand
// (zustand.json) ist nur eine Kopie davon: Weicht der Zähler ab, gilt die Datenbank. An der Datenbank ändert der
// passive Server nie etwas.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/vaultdist"
	"pdh/internal/core/vaultnode"
)

type vaultRole int32

const (
	vaultAlone   vaultRole = iota // Einzelserver
	vaultHere                     // aktiver Server
	vaultThere                    // passiver Server
	vaultBetween                  // unklar: Rollentausch, abgeschottet oder pdh-ha antwortet nicht
)

const (
	vaultOffFile   = "/run/pdh-tresor-aus" // abgeschaltet, auch wenn es sich in der Datenbank nicht vermerken ließ
	vaultStartGate = vaultOptDir + "/startpruefung"
	vaultMoveMsg   = "Während des Auftrags hat der andere Server übernommen. Welcher Stand jetzt gilt, steht dort beim Kennwort-Tresor. Verloren ist nichts: Ein ersetzter Stand liegt dort oder hier bei den Sicherungen."
)

var (
	vaultNextWait  = 10 * time.Minute // so lange darf der andere Server das neue Programm laden
	vaultNextEvery = 5 * time.Second
)

func (a *updateAgent) vaultRoleNow(ctx context.Context) (vaultRole, haVerbund) {
	if a.vault.role != nil {
		return a.vault.role(ctx)
	}
	st, in, err := a.haCluster(ctx)
	switch {
	case err != nil:
		return vaultBetween, st
	case !in:
		return vaultAlone, st
	case st.active():
		return vaultHere, st
	case st.Self.Role == "passiv" && st.Self.PG == "standby":
		return vaultThere, st
	}
	return vaultBetween, st
}

// vaultMay: Aufträge laufen am Einzelserver oder am aktiven. Gefragt wird beim Annehmen und noch einmal unmittelbar vor der
// Änderung.
func (a *updateAgent) vaultMay(ctx context.Context) error {
	if err := a.vaultMayNot(ctx); err != nil {
		return errVaultNotHere{err}
	}
	return nil
}

// errVaultNotHere: abgelehnt, bevor sich etwas geändert hat.
type errVaultNotHere struct{ error }

func (a *updateAgent) vaultMayNot(ctx context.Context) error {
	if a.ha.status().Running {
		return errors.New("Auf diesem Server wird gerade der Ausfallschutz-Verbund eingerichtet. Bitte danach erneut versuchen.")
	}
	switch r, _ := a.vaultRoleNow(ctx); r {
	case vaultThere:
		return errors.New("Dieser Server ist im Ausfallschutz-Verbund gerade nicht der aktive. Der Kennwort-Tresor wird am aktiven Server verwaltet.")
	case vaultBetween:
		return errors.New("Welcher Server im Ausfallschutz-Verbund der aktive ist, lässt sich gerade nicht feststellen. Bitte später erneut versuchen.")
	}
	return nil
}

// ── Stand in der Datenbank ────────────────────────────────────────────────

var errVaultDB = errors.New("Der Stand des Tresors ließ sich in der Datenbank nicht vermerken")

func (a *updateAgent) vaultSQL(ctx context.Context, q string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return a.certRun(ctx, "runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-c", q)
}

func (a *updateAgent) vaultDB(ctx context.Context) (vaultnode.DB, error) {
	if a.vault.db != nil {
		return a.vault.db(ctx)
	}
	out, err := a.vaultSQL(ctx, vaultnode.Query)
	if err != nil {
		return vaultnode.DB{}, vaultnode.ErrStand
	}
	for _, l := range strings.Split(out, "\n") { // daneben können Warnungen stehen
		if strings.Count(l, "|") == 5 {
			return vaultnode.ParseRow(l)
		}
	}
	return vaultnode.DB{}, vaultnode.ErrStand
}

func (a *updateAgent) vaultDBSet(ctx context.Context, st vaultnode.Stand) error {
	c, err := st.Comment()
	if err != nil {
		return err
	}
	if a.vault.dbSet != nil {
		return a.vault.dbSet(ctx, c)
	}
	_, err = a.vaultSQL(ctx, "COMMENT ON ROLE "+vaultnode.User+" IS '"+c+"'")
	return err
}

// vaultEnvSum: Prüfsumme der tresor.env ("" = nicht lesbar).
func (a *updateAgent) vaultEnvSum() string {
	b, err := os.ReadFile(a.vaultPath(vaultEnvPath))
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// vaultIDs: Benutzer- und Gruppennummer (0 = gibt es nicht).
func (a *updateAgent) vaultIDs() (uid, gid int) {
	num := func(p string) int {
		b, _ := os.ReadFile(a.vaultPath(p))
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Split(l, ":"); len(f) > 2 && f[0] == vaultnode.User {
				n, _ := strconv.Atoi(f[2])
				return n
			}
		}
		return 0
	}
	return num("/etc/passwd"), num("/etc/group")
}

func vaultUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// vaultWant: der Stand der Datenbank mit den eigenen Angaben.
func (a *updateAgent) vaultWant(ctx context.Context, d vaultnode.DB, st vaultState) vaultnode.Stand {
	n := d.Stand
	n.Version = ""
	n.Name, n.Live, n.Rev, n.MailRev, n.TestRev, n.TestAt, n.Next = st.Name, st.Live, st.Rev, st.MailRev, st.TestRev, vaultUnix(st.TestAt), st.Next
	if p := a.vaultPort(); p != 0 {
		n.Port = p
	}
	if u, g := a.vaultIDs(); u != 0 && g != 0 {
		n.UID, n.GID = u, g
	}
	if st.Env != "" {
		n.Env = st.Env
	} else if n.Env == "" {
		n.Env = a.vaultEnvSum()
	}
	switch {
	case st.Off:
		n.Soll = vaultnode.Off
	case n.Soll == "": // eingerichtet, bevor es den Vermerk gab
		n.Soll = vaultnode.Off
		if out, _ := a.certRun(ctx, "systemctl", "is-enabled", "pdh-tresor.service"); strings.TrimSpace(out) == "enabled" || a.vaultActive(ctx) {
			n.Soll = vaultnode.On
		}
	}
	return n
}

// vaultPush schreibt den eigenen Stand in die Datenbank, wenn er abweicht. Geht das nicht, holt der nächste Durchgang es nach.
// first = seit einem Wechsel auf diesen Server noch nicht abgeglichen: Dann gelten zuerst die Angaben des anderen. Nach einem
// Auftrag, der abgeglichen begonnen hat, gilt das eigene Ergebnis (seine Skripte zählen den Stand selbst weiter).
// Der Aufrufer hält die gemeinsame Sperre.
func (a *updateAgent) vaultPush(ctx context.Context, first bool) error {
	d, err := a.vaultDB(ctx)
	if err == nil && !d.Role {
		return nil
	}
	if err == nil && d.ReadOnly {
		err = errVaultDB
	}
	st := a.vaultLoad()
	if err == nil && first && st.Passive && d.Soll != "" && d.Nr != st.Nr {
		if err := a.vaultAdopt(d, true); err != nil {
			return err
		}
		st = a.vaultLoad()
	}
	if err == nil {
		old := d.Stand
		old.Version = ""
		n := a.vaultWant(ctx, d, st)
		if n != old {
			n.Nr = max(old.Nr, st.Nr) + 1
			err = a.vaultDBSet(ctx, n)
		}
		if err == nil {
			if st.Nr == n.Nr && !st.Unsent && !st.Off && st.Env == n.Env {
				return nil
			}
			return a.vaultChange(func(s *vaultState) { s.Nr, s.Env, s.Unsent, s.Off = n.Nr, n.Env, false, false })
		}
	}
	if !st.Unsent {
		_ = a.vaultChange(func(s *vaultState) { s.Unsent = true })
	}
	return errVaultDB
}

// vaultAdopt übernimmt den Stand der Datenbank. own = ein hier verlangtes, dort noch nicht vermerktes Abschalten oder Schließen
// bleibt bestehen.
func (a *updateAgent) vaultAdopt(d vaultnode.DB, own bool) error {
	return a.vaultChange(func(s *vaultState) {
		off, shut := own && s.Off, own && s.Unsent && !s.Live && d.Live
		if !own {
			s.Halt, s.Autostart = false, false
		}
		s.Nr, s.Name, s.Live, s.Rev, s.MailRev, s.TestRev, s.Env = d.Nr, d.Name, d.Live && !shut, d.Rev, d.MailRev, d.TestRev, d.Env
		s.Next, s.Unsent, s.Off = "", off || shut, off
		s.TestAt = time.Time{}
		if d.TestAt != 0 {
			s.TestAt = time.Unix(d.TestAt, 0)
		}
	})
}

// vaultSync gleicht eigenen Zustand und Datenbank ab. Eigene, noch nicht vermerkte Änderungen gehen vor. Der Aufrufer hält die
// gemeinsame Sperre.
func (a *updateAgent) vaultSync(ctx context.Context) error {
	d, err := a.vaultDB(ctx)
	if err != nil || !d.Role || d.ReadOnly {
		return err
	}
	a.vaultOffCheck(d)
	st := a.vaultLoad()
	if d.Soll != "" && d.Nr != st.Nr && !st.Passive && !st.Unsent && !st.Off {
		return a.vaultAdopt(d, false)
	}
	return a.vaultPush(ctx, true)
}

// vaultOffWrite sperrt den Start, noch bevor etwas gestoppt ist. Die Datei liegt im Arbeitsspeicher: Das geht auch bei vollem
// Datenträger. Ihr Inhalt sagt, welcher Stand der Datenbank damit überholt ist.
func (a *updateAgent) vaultOffWrite() {
	if err := os.WriteFile(a.vaultPath(vaultOffFile), []byte(strconv.FormatInt(a.vaultLoad().Nr, 10)), 0o600); err != nil {
		log.Printf("kennwort-tresor: %s nicht geschrieben: %v", vaultOffFile, err)
	}
}

// vaultOffCheck: Liegt die Sperre noch, obwohl die Datenbank „an“ sagt? Wurde seither (am anderen Server) wieder eingeschaltet,
// fällt sie; sonst fehlt der Vermerk des Abschaltens noch.
func (a *updateAgent) vaultOffCheck(d vaultnode.DB) {
	b, err := os.ReadFile(a.vaultPath(vaultOffFile))
	if err != nil || d.Soll != vaultnode.On {
		return
	}
	if nr, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); d.Standby || d.Nr > nr {
		_ = os.Remove(a.vaultPath(vaultOffFile))
	} else if !a.vaultLoad().Off {
		_ = a.vaultChange(func(s *vaultState) { s.Off = true })
	}
}

// ── Am passiven Server ────────────────────────────────────────────────────

func (a *updateAgent) vaultReadyWrite(n vaultnode.NodeInfo) {
	if !a.vaultExists(vaultMetaDir) {
		return
	}
	b, _ := json.Marshal(n.Clip())
	if err := vaultWriteFile(a.vaultPath(vaultnode.ReadyFile), b); err != nil {
		log.Printf("kennwort-tresor: Meldung für den Verbund nicht geschrieben: %v", err)
	}
}

// vaultReadyRead: die eigene Meldung (nil = keine, z. B. am aktiven Server).
func (a *updateAgent) vaultReadyRead() *vaultnode.NodeInfo {
	var n vaultnode.NodeInfo
	b, err := os.ReadFile(a.vaultPath(vaultnode.ReadyFile))
	if err != nil || json.Unmarshal(b, &n) != nil {
		return nil
	}
	return &n
}

func (a *updateAgent) vaultHas(version string) bool {
	return vaultdist.ValidVersion(version) && a.vaultExists(vaultOptDir+"/"+version+"/vaultwarden")
}

func (a *updateAgent) vaultPrograms() (out []string) {
	es, _ := os.ReadDir(a.vaultPath(vaultOptDir))
	for _, e := range es {
		if a.vaultHas(e.Name()) {
			out = append(out, e.Name())
		}
	}
	slices.SortFunc(out, vaultdist.Compare)
	return out
}

// vaultUnitRev: Fassung von Einheit und Startprüfung.
func vaultUnitRev() string {
	h := sha256.Sum256([]byte(vaultUnitInner))
	return hex.EncodeToString(h[:8])
}

// vaultRunNow führt f gleich als Auftrag aus. false = die gemeinsame Sperre ist belegt.
func (a *updateAgent) vaultRunNow(rec vaultJobRec, f func(ctx context.Context, out io.Writer) error) (ran bool, err error) {
	if a.vaultBegin() != nil {
		return false, nil
	}
	if err = a.vaultRunJob(rec, f); err != nil {
		log.Printf("kennwort-tresor: %s: %v", rec.What, err)
	}
	return true, err
}

// vaultLoadProgram lädt ein fehlendes Programm. Das geht ohne die gemeinsame Sperre: Es liegt danach nur daneben.
func (a *updateAgent) vaultLoadProgram(ctx context.Context, v string, now time.Time, try map[string]time.Time) error {
	if a.vaultHas(v) {
		return nil
	}
	if key := "programm " + v; now.Sub(try[key]) >= 10*time.Minute {
		try[key] = now
		fctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
		defer cancel()
		if err := a.vaultFetch(fctx, v, io.Discard); err != nil {
			log.Printf("kennwort-tresor: Programm %s nicht geladen: %v", v, err)
			return fmt.Errorf("Das Programm %s ließ sich nicht laden: %w", v, err)
		}
		return nil
	}
	return fmt.Errorf("Das Programm %s ist noch nicht geladen", v)
}

var errVaultChanged = errors.New("Der Stand hat sich inzwischen geändert, das PDH beginnt neu")

// vaultSame: Gilt der gelesene Stand noch, und hat dieser Server noch dieselbe Aufgabe?
func (a *updateAgent) vaultSame(ctx context.Context, d vaultnode.DB) bool {
	n, err := a.vaultDB(ctx)
	return err == nil && n.Standby == d.Standby && n.Version == d.Version && n.UID == d.UID && n.GID == d.GID && n.Soll == d.Soll
}

// vaultPrepare stellt den Tresor hier bereit, ohne ihn zu starten.
func (a *updateAgent) vaultPrepare(ctx context.Context, d vaultnode.DB, now time.Time, try map[string]time.Time) error {
	if d.Version == "" || d.UID == 0 || d.GID == 0 {
		return errors.New("Der aktive Server hat seinen Stand noch nicht vermerkt")
	}
	if err := a.vaultLoadProgram(ctx, d.Version, now, try); err != nil {
		return err
	}
	// Das Laden kann lange dauern: Inzwischen kann dieser Server aktiv oder die Datenbank auf einem anderen Stand sein
	if !a.vaultSame(ctx, d) {
		return errVaultChanged
	}
	uid, gid := a.vaultIDs()
	rev := vaultUnitRev()
	if a.vaultInstalled() && a.vaultCurrent() == d.Version && uid == d.UID && gid == d.GID && !a.vaultPending() &&
		a.vaultExists(vaultStartGate) && a.vaultLoad().UnitRev == rev {
		return nil
	}
	if now.Sub(try["bereitstellen"]) < 5*time.Minute {
		return errors.New("Das Bereitstellen ist noch nicht gelungen, das PDH versucht es weiter")
	}
	ran, err := a.vaultRunNow(vaultJobRec{What: "Bereitstellen für den Verbund", Kind: "standby"}, func(ctx context.Context, out io.Writer) error {
		if !a.vaultSame(ctx, d) {
			return errVaultChanged
		}
		if err := a.vaultExec(ctx, vaultStandbyInner, map[string]string{"PDH_TRESOR_VERSION": d.Version, "PDH_TRESOR_ARG": strconv.Itoa(d.UID) + ":" + strconv.Itoa(d.GID)}, "", out); err != nil {
			return err
		}
		return a.vaultChange(func(s *vaultState) { s.UnitRev, s.Passive = rev, true })
	})
	if !ran {
		return errors.New("Das Bereitstellen wartet auf einen anderen Vorgang")
	}
	if errors.Is(err, errVaultChanged) {
		return err
	}
	try["bereitstellen"] = now
	if err != nil {
		return errors.New(vaultJobError(err, a.vaultLog()))
	}
	return nil
}

// vaultSiteThere: Die nginx-Seite liegt schon bereit, sonst käme nach einem Wechsel niemand an den Tresor.
func (a *updateAgent) vaultSiteThere(ctx context.Context, d vaultnode.DB) error {
	own := a.vaultOwnSites()
	if !d.Live || d.Soll != vaultnode.On {
		if len(own) > 0 {
			return a.vaultRemoveSites(ctx)
		}
		return nil
	}
	if !a.certNginxPresent() {
		return errors.New("Auf diesem Server gibt es kein nginx")
	}
	if err := a.vaultCertOK(d.Name); err != nil {
		return err
	}
	if slices.ContainsFunc(own, func(p string) bool { return strings.HasSuffix(p, vaultSiteName(d.Name)) }) && a.vaultTunnelPort() == 0 {
		return nil
	}
	return a.vaultWriteSite(ctx, d.Name, d.Port, 0) // der Eingang des Tunnels gehört nur an den aktiven Server
}

func (a *updateAgent) vaultStandbyTick(ctx context.Context, now time.Time, try map[string]time.Time) {
	d, err := a.vaultDB(ctx)
	if err != nil || !d.Standby {
		return // die Datenbank startet gerade oder wechselt
	}
	if d.Soll == vaultnode.Gone || !d.Role {
		if a.vaultInstalled() && now.Sub(try["entfernen"]) >= 10*time.Minute {
			ran, err := a.vaultRunNow(vaultJobRec{What: "Entfernen (am aktiven Server entfernt)", Kind: "standby"}, func(ctx context.Context, out io.Writer) error {
				if err := a.vaultRemoveSites(ctx); err != nil {
					return err
				}
				return a.vaultExec(ctx, vaultStandbyGoneInner, nil, "", out)
			})
			if !ran {
				return
			}
			if try["entfernen"] = now; err == nil {
				_ = a.vaultRemoveDone()
			}
		}
		if !a.vaultInstalled() {
			_ = os.Remove(a.vaultPath(vaultnode.ReadyFile))
		}
		return
	}
	a.vaultOffCheck(d)
	if d.Soll == "" {
		return // der aktive Server vermerkt seinen Stand gleich
	}
	var problems []string
	add := func(err error) {
		if err != nil {
			problems = append(problems, err.Error())
		}
	}
	add(a.vaultPrepare(ctx, d, now, try))
	if d, err = a.vaultDB(ctx); err != nil || !d.Standby || !d.Role || d.Soll != vaultnode.On && d.Soll != vaultnode.Off {
		return // inzwischen aktiv oder entfernt: Der nächste Durchgang beginnt mit dem neuen Stand
	}
	if a.vaultInstalled() {
		if st := a.vaultLoad(); !st.Passive || st.Nr != d.Nr {
			_ = a.vaultAdopt(d, false)
			_ = a.vaultChange(func(s *vaultState) { s.Passive, s.Tunnel, s.TunnelTerm = true, 0, 0 })
		}
		switch sum := a.vaultEnvSum(); {
		case sum == "":
			add(errors.New("Die Einstellungen des Tresors sind noch nicht angekommen (Datei-Spiegelung im Ausfallschutz)"))
		case d.Env != "" && sum != d.Env:
			add(errors.New("Die Einstellungen des Tresors sind auf diesem Server veraltet (Datei-Spiegelung im Ausfallschutz)"))
		}
		if d.Soll == vaultnode.On && !a.vaultExists(vaultnode.DataDir+"/rsa_key.pem") {
			add(errors.New("Der Schlüssel der Anmeldungen ist noch nicht angekommen (Datei-Spiegelung im Ausfallschutz)"))
		}
		add(a.vaultSiteThere(ctx, d))
	}
	if d.Next != "" { // Update am aktiven Server angekündigt
		_ = a.vaultLoadProgram(ctx, d.Next, now, try)
		if n, err := a.vaultDB(ctx); err != nil || !n.Standby {
			return
		}
	}
	a.vaultReadyWrite(vaultnode.NodeInfo{At: time.Now(), Ready: len(problems) == 0, Problem: strings.Join(problems, ". "), Programs: a.vaultPrograms()})

	if st := a.vaultLoad(); a.vaultInstalled() && d.Soll == vaultnode.On && vaultBackupDue(st.BackupAt, now) && now.Sub(try["sicherung"]) >= vaultRetryEvery {
		if ran, _ := a.vaultRunNow(vaultJobRec{What: "Tägliche Sicherung (zweiter Server)", Kind: "backup"}, func(ctx context.Context, out io.Writer) error {
			return a.vaultBackupDone(a.vaultExec(ctx, vaultStandbyBackupInner, nil, "", out))
		}); ran {
			try["sicherung"] = now
		}
	}
}

// ── Am aktiven Server ─────────────────────────────────────────────────────

// vaultMoved: Dieser Server war passiv und ist jetzt aktiv. Gestartet hat ihn pdh-ha; hier wird geprüft, ob alles da ist.
func (a *updateAgent) vaultMoved(ctx context.Context, out io.Writer) error {
	a.vault.cookie.drop()
	if err := a.vaultExec(ctx, vaultMovedInner, nil, "", out); err != nil {
		return err
	}
	missing := 0
	if b, err := os.ReadFile(a.vaultPath(vaultMetaDir + "/fehlende-dateien")); err == nil {
		missing, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	st := a.vaultLoad()
	if st.Live {
		if port := a.vaultPort(); port != 0 {
			if err := a.vaultCertOK(st.Name); err != nil {
				return err
			}
			if !slices.ContainsFunc(a.vaultOwnSites(), func(p string) bool { return strings.HasSuffix(p, vaultSiteName(st.Name)) }) || a.vaultTunnelPort() != 0 {
				if err := a.vaultWriteSite(ctx, st.Name, port, 0); err != nil {
					return err
				}
			}
		}
	}
	if err := a.vaultChange(func(s *vaultState) {
		s.Passive, s.Missing, s.MovedAt, s.Tunnel, s.TunnelTerm = false, missing, time.Now(), 0, 0
	}); err != nil {
		return err
	}
	_ = os.Remove(a.vaultPath(vaultnode.ReadyFile))
	if st.Live {
		return a.vaultGateCheck(ctx, out)
	}
	return nil
}

// vaultPartner: der andere Server im Verbund (nil = es gibt keinen).
func vaultPartner(hs haVerbund) *haPeer {
	for i, p := range hs.Peers {
		if p.Kind == "node" {
			return &hs.Peers[i]
		}
	}
	return nil
}

// vaultAnnounce kündigt die neue Version an und wartet, bis sie am anderen Server geprüft bereitliegt. Sonst stünde der Tresor nach
// einem Ausfall: Eine ältere Version darf auf den neuen Tabellen nicht starten.
func (a *updateAgent) vaultAnnounce(ctx context.Context, version string, out io.Writer) error {
	role, hs := a.vaultRoleNow(ctx)
	if role == vaultAlone || role == vaultHere && vaultPartner(hs) == nil {
		return nil
	}
	absent := errors.New("Der andere Server im Verbund ist nicht erreichbar. Das Update wartet, bis beide Server da sind: Sonst könnte er den Tresor danach nicht übernehmen.")
	if p := vaultPartner(hs); p == nil || !p.Seen {
		return absent
	}
	if err := a.vaultChange(func(s *vaultState) { s.Next = version }); err != nil {
		return err
	}
	if err := a.vaultPush(ctx, false); err != nil {
		return err
	}
	fmt.Fprintln(out, "### Der andere Server lädt und prüft Version "+version)
	for end := time.Now().Add(vaultNextWait); time.Now().Before(end); {
		select {
		case <-ctx.Done():
			return errVaultTimeout
		case <-time.After(vaultNextEvery):
		}
		role, hs = a.vaultRoleNow(ctx)
		if role != vaultHere {
			continue
		}
		p := vaultPartner(hs)
		if p == nil || !p.Seen {
			return absent
		}
		if p.Vault != nil && slices.Contains(p.Vault.Programs, version) {
			fmt.Fprintln(out, "### Version "+version+" liegt am anderen Server bereit")
			return nil
		}
	}
	return errors.New("Der andere Server hat Version " + version + " nicht rechtzeitig bereitgelegt. Es wurde nichts verändert. Bitte dort Internetzugang und PDH-Version prüfen, dann erneut versuchen.")
}

type vaultPartnerInfo struct {
	Name    string `json:"name"`
	Seen    bool   `json:"seen"`
	Known   bool   `json:"known"` // er hat sich zum Tresor gemeldet
	Ready   bool   `json:"ready"`
	Problem string `json:"problem"`
}

func vaultPartnerStatus(hs haVerbund) *vaultPartnerInfo {
	p := vaultPartner(hs)
	if p == nil {
		return nil
	}
	i := &vaultPartnerInfo{Name: p.ID, Seen: p.Seen}
	if p.Vault != nil {
		i.Known, i.Ready, i.Problem = true, p.Vault.Ready, p.Vault.Problem
	}
	return i
}
