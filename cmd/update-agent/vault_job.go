package main

// Kennwort-Tresor: Aufträge. Das Skript läuft als eigene systemd-Einheit und schreibt in eine Datei; was zu tun ist, steht
// in tresor-auftrag.json. So übersteht ein Auftrag den Neustart des Agenten: Der neue Agent liest mit, bis die Einheit
// endet, und erledigt den Rest (vaultResume). Bleibt trotzdem ein halber Auftrag liegen, räumt vaultTick ihn weg.
//
// Während eines Auftrags gehört dem Tresor die gemeinsame Sperre des Agenten (lockVault). PDH-, Betriebssystem- und andere
// Updates warten solange, und umgekehrt beginnt daneben kein Auftrag. Die Skripte halten zusätzlich die Sperre von
// install_update.sh.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	vaultJobTimeout     = 45 * time.Minute
	vaultRecoverTimeout = 15 * time.Minute
	vaultEndMark        = "@ENDE "
)

var (
	errVaultBusy    = errors.New("Es läuft bereits ein Auftrag für den Kennwort-Tresor")
	errVaultCut     = errors.New("Der Vorgang wurde unterbrochen")
	errVaultRestart = errors.New("Der Vorgang wurde durch einen Neustart des Update-Agenten unterbrochen. Bitte erneut starten.")
	errVaultScript  = errors.New("Der Vorgang ist fehlgeschlagen")
	errVaultTimeout = errors.New("Der Vorgang dauerte zu lange und wurde abgebrochen")
)

// vaultJobRec: der laufende Auftrag, ohne Geheimnisse.
type vaultJobRec struct {
	What    string    `json:"what"` // Anzeige
	Kind    string    `json:"kind"`
	Unit    string    `json:"unit,omitempty"`    // zuletzt gestartete Einheit
	Recover bool      `json:"recover,omitempty"` // … räumt nur auf
	Name    string    `json:"name,omitempty"`
	Rev     string    `json:"rev,omitempty"`
	MailRev string    `json:"mail_rev,omitempty"`
	Version string    `json:"version,omitempty"`
	At      time.Time `json:"at"`
}

func (a *updateAgent) vaultJobFile(ext string) string {
	dir := drStateDir()
	if a.vault.root != "" {
		dir = a.vaultPath("/var/lib/pdh-dr")
	}
	return filepath.Join(dir, "tresor-auftrag"+ext)
}

// vaultWriteFile schreibt dauerhaft: erst neben das Ziel, auf die Platte, dann umbenennen.
func vaultWriteFile(p string, b []byte) error {
	f, err := os.OpenFile(p+".neu", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(p+".neu", p)
	}
	if err == nil {
		if d, derr := os.Open(filepath.Dir(p)); derr == nil {
			_ = d.Sync()
			d.Close()
		}
	}
	return err
}

func (a *updateAgent) vaultRecSave() error {
	b, _ := json.Marshal(a.vault.rec)
	p := a.vaultJobFile(".json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return errors.New("Der Auftrag ließ sich nicht festhalten")
	}
	if err := vaultWriteFile(p, b); err != nil {
		return errors.New("Der Auftrag ließ sich nicht festhalten")
	}
	return nil
}

func (a *updateAgent) vaultRecLoad() (vaultJobRec, bool) {
	var rec vaultJobRec
	b, err := os.ReadFile(a.vaultJobFile(".json"))
	if err != nil || json.Unmarshal(b, &rec) != nil || rec.Kind == "" {
		return rec, false
	}
	return rec, true
}

// vaultBegin belegt den einzigen Platz und die gemeinsame Sperre.
func (a *updateAgent) vaultBegin() error {
	j := &a.vault.job
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.running {
		return errVaultBusy
	}
	release, busy := a.lockTryExclusive(lockVault)
	if busy != "" {
		return newLockBusy(busy)
	}
	a.vault.release = release
	j.running, j.done, j.err, j.log = true, false, "", nil
	return nil
}

func (a *updateAgent) vaultEnd(what string, err error) {
	_ = os.Remove(a.vaultJobFile(".json"))
	j := &a.vault.job
	j.mu.Lock()
	defer j.mu.Unlock()
	a.vault.release()
	j.running, j.done = false, true
	if err != nil {
		j.err = what + ": " + vaultJobError(err, string(j.log))
	}
}

// vaultJobError: Meldet das Skript den Grund („FEHLER: …“), zählt der und nicht der Rückgabewert.
func vaultJobError(err error, out string) string {
	var ee *exec.ExitError
	if !errors.Is(err, errVaultScript) && !errors.Is(err, errVaultCut) && !errors.As(err, &ee) {
		return err.Error()
	}
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if _, msg, ok := strings.Cut(lines[i], "FEHLER: "); ok {
			return strings.TrimSpace(msg)
		}
	}
	if ee != nil { // von außen beendet: ohne eigene Meldung des Skripts
		return errVaultCut.Error()
	}
	return err.Error()
}

// vaultPending: Liegt ein Auftrag halb da?
func (a *updateAgent) vaultPending() bool {
	for _, n := range []string{"update", "rueckspielen", "einstellen"} {
		if a.vaultExists(vaultMetaDir + "/" + n + ".pending") {
			return true
		}
	}
	return false
}

// vaultJobMust: Diese Aufträge laufen auch, wenn sie sich nicht festhalten lassen. Nach einem Neustart fehlt nur die Wiederaufnahme.
func vaultJobMust(kind string) bool { return kind == "disable" || kind == "gate" || kind == "recover" || kind == "tunnel-zu" }

// vaultOwnDB: Dieser Server darf den Stand in der Datenbank pflegen.
func (a *updateAgent) vaultOwnDB(ctx context.Context) bool {
	r, _ := a.vaultRoleNow(ctx)
	return r == vaultAlone || r == vaultHere
}

// vaultRunJob führt f aus; der Platz ist schon belegt. Bleibt danach ein halber Auftrag liegen, räumt er gleich auf.
func (a *updateAgent) vaultRunJob(rec vaultJobRec, f func(ctx context.Context, out io.Writer) error) error {
	j := &a.vault.job
	rec.At = time.Now()
	a.vault.rec = rec
	a.vault.since.Store(rec.At.Unix())
	defer a.vault.since.Store(0)
	synced := rec.Kind == "disable" // vermerkt selbst
	err := a.vaultRecSave()
	if err != nil && vaultJobMust(rec.Kind) {
		fmt.Fprintf(j, "HINWEIS: %v (Datenträger voll oder nicht beschreibbar?). Es geht trotzdem weiter.\n", err)
		err = nil
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), vaultJobTimeout)
		if rec.Kind != "disable" && a.vaultInstalled() && a.vaultOwnDB(ctx) {
			synced = a.vaultSync(ctx) == nil // auf dem Stand der Datenbank beginnen
		}
		err = f(ctx, j)
		cancel()
	}
	if own := a.vaultOwnDB(context.Background()); !own {
		if early := (errVaultNotHere{}); err != nil && !errors.As(err, &early) && rec.Kind != "standby" && rec.Kind != "backup" && rec.Kind != "disable" && rec.Kind != "tunnel-zu" {
			if msg := vaultJobError(err, a.vaultLog()); !strings.Contains(a.vaultLog(), msg) {
				fmt.Fprintf(j, "FEHLER: %s\n", msg)
			}
			err = errors.New(vaultMoveMsg)
		}
	} else if err != nil && rec.Kind != "recover" && a.vaultPending() {
		msg := vaultJobError(err, a.vaultLog())
		if rerr := a.vaultCleanUp(j); rerr != nil {
			err = errors.New(msg + " – das Aufräumen ist noch offen und wird wiederholt")
		} else {
			err = errors.New(msg)
		}
		fmt.Fprintf(j, "FEHLER: %s\n", err)
	}
	if rec.Kind == "update" && a.vaultLoad().Next != "" {
		_ = a.vaultChange(func(s *vaultState) { s.Next = "" })
	}
	// War die Datenbank am Anfang nicht da, entscheidet erst der nächste Durchgang, welcher Stand der neuere ist
	if (synced || rec.Kind == "setup") && rec.Kind != "standby" && a.vaultInstalled() && a.vaultOwnDB(context.Background()) {
		if perr := a.vaultPush(context.Background(), !synced || rec.Kind == "disable"); perr != nil {
			fmt.Fprintf(j, "HINWEIS: %v. Das PDH holt es nach.\n", perr)
		}
	}
	a.vaultEnd(rec.What, err)
	return err
}

// vaultCleanUp hat eine eigene Frist: Die des Auftrags kann schon abgelaufen sein.
func (a *updateAgent) vaultCleanUp(out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), vaultRecoverTimeout)
	defer cancel()
	a.vault.rec.Recover = true
	return a.vaultExec(ctx, vaultRecoverInner, nil, "", out)
}

func (a *updateAgent) vaultLog() string {
	a.vault.job.mu.Lock()
	defer a.vault.job.mu.Unlock()
	return string(a.vault.job.log)
}

// ── Skript ausführen ──────────────────────────────────────────────────────

func (a *updateAgent) vaultExec(ctx context.Context, script string, env map[string]string, stdin string, out io.Writer) error {
	e := map[string]string{"PDH_TRESOR_VERSION": "", "PDH_TRESOR_PORT": "", "PDH_TRESOR_ARG": "", "PDH_TRESOR_HA": ""}
	if r, _ := a.vaultRoleNow(ctx); r != vaultAlone {
		e["PDH_TRESOR_HA"] = "1"
	}
	for k, v := range env {
		e[k] = v
	}
	if a.vault.run != nil {
		return a.vault.run(ctx, script, e, stdin, out)
	}
	unit := "pdh-tresor-job-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	// Die Ausgabe geht in eine Datei, nicht durch den Agenten: Endet er, schreibt das Skript weiter
	f, err := os.OpenFile(a.vaultJobFile(".log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return errors.New("Der Verlauf ließ sich nicht anlegen")
	}
	a.vault.rec.Unit = unit // erst nach dem Leeren der Datei: Ein altes Ergebnis darf nie zur neuen Einheit gehören
	if err := a.vaultRecSave(); err != nil {
		f.Close()
		return err
	}
	e["PDH_TRESOR_SCRIPT"], e["PDH_TRESOR_UNIT"] = script, unit
	cmd := a.hostCommandEnv(ctx, false, vaultScriptWrapper, e)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout, cmd.Stderr = f, f
	err = cmd.Start()
	f.Close()
	if err != nil {
		return errors.New("Das Skript ließ sich nicht starten")
	}
	gone := make(chan struct{})
	go func() { _ = cmd.Wait(); close(gone) }()
	return a.vaultFollow(ctx, unit, gone, out)
}

// vaultFollow liest den Verlauf mit, bis die Einheit endet. gone = der Aufrufer von systemd-run ist fertig (nil = es gibt
// ihn nicht mehr); erst danach fragt die Schleife systemd selbst.
func (a *updateAgent) vaultFollow(ctx context.Context, unit string, gone <-chan struct{}, out io.Writer) error {
	t := vaultTail{path: a.vaultJobFile(".log")}
	for {
		t.copy(out)
		wait := vaultFollowEvery
		if gone != nil {
			select {
			case <-gone:
				gone = nil
				continue
			case <-ctx.Done():
			case <-time.After(wait):
				continue
			}
		} else if ctx.Err() == nil {
			if a.vaultUnitEnded(ctx, unit, t.code != "") {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(4 * wait):
				continue
			}
		}
		if ctx.Err() != nil { // Frist abgelaufen: Die Einheit liefe sonst weiter und hielte die Sperre
			for i := 0; ; i++ { // der Platz wird erst frei, wenn sie nachweislich zu Ende ist
				sctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				_, _ = a.certRun(sctx, "systemctl", "stop", unit+".service")
				t.copy(out)
				ended := a.vaultUnitEnded(sctx, unit, t.code != "")
				cancel()
				if ended {
					return errVaultTimeout
				}
				if i == 0 {
					fmt.Fprintln(out, "HINWEIS: Der Vorgang lässt sich noch nicht beenden, das PDH versucht es weiter.")
				}
				time.Sleep(100 * vaultFollowEvery)
			}
		}
	}
	t.copy(out)
	switch t.code {
	case "0":
		return nil
	case "":
		return errVaultCut
	}
	return errVaultScript
}

var vaultFollowEvery = 300 * time.Millisecond

// vaultUnitEnded: Nur eine klare Antwort von systemd zählt als Ende. Bleibt sie aus, läuft die Einheit noch – außer das Skript
// hat sein Ergebnis schon geschrieben (marked).
func (a *updateAgent) vaultUnitEnded(ctx context.Context, unit string, marked bool) bool {
	out, _ := a.certRun(ctx, "systemctl", "is-active", unit+".service")
	switch strings.TrimSpace(out) {
	case "inactive", "failed", "unknown":
		return true
	case "active", "activating", "deactivating", "reloading":
		return false
	}
	return marked
}

// vaultTail gibt neue ganze Zeilen der Datei weiter und merkt sich das Ergebnis.
type vaultTail struct {
	path string
	off  int64
	code string
}

func (t *vaultTail) copy(out io.Writer) {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return
	}
	b, _ := io.ReadAll(io.LimitReader(f, 4<<20))
	b = b[:bytes.LastIndexByte(b, '\n')+1]
	t.off += int64(len(b))
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if c, ok := strings.CutPrefix(l, vaultEndMark); ok {
			t.code = strings.TrimSpace(c)
		} else if l != "" {
			_, _ = io.WriteString(out, l)
		}
	}
}

// ── Nach einem Neustart des Agenten ───────────────────────────────────────

// vaultResume führt einen offenen Auftrag zu Ende. false = die gemeinsame Sperre ist noch belegt, später erneut versuchen.
func (a *updateAgent) vaultResume() bool {
	rec, ok := a.vaultRecLoad()
	r, _ := a.vaultRoleNow(context.Background())
	if (ok || a.vaultPending()) && r == vaultBetween && rec.Kind != "disable" {
		return false // erst wissen, welcher Server der aktive ist
	}
	if !ok || a.vault.resumed.Load() {
		return a.vaultRecoverPending()
	}
	if err := a.vaultBegin(); err != nil {
		return false
	}
	if rec, ok := a.vaultUnfinished(); ok {
		a.vaultResumeJob(rec)
	} else {
		a.vaultEnd("", nil)
	}
	return true
}

// vaultUnfinished liefert den Auftrag von vor dem Agentenstart, und zwar genau einmal. Der Platz muss belegt sein.
func (a *updateAgent) vaultUnfinished() (vaultJobRec, bool) {
	if a.vault.resumed.Swap(true) {
		return vaultJobRec{}, false
	}
	return a.vaultRecLoad()
}

func (a *updateAgent) vaultResumeJob(rec vaultJobRec) {
	log.Printf("kennwort-tresor: Auftrag „%s“ läuft weiter", rec.What)
	// rec.Recover bleibt bis zum Ende stehen: Startet der Agent noch einmal neu, zählt das Aufräumen nicht als Erfolg des Auftrags
	unit, aufgeraeumt := rec.Unit, rec.Recover
	err := a.vaultRunJob(rec, func(ctx context.Context, out io.Writer) error {
		var err error
		if unit != "" {
			err = a.vaultFollow(ctx, unit, nil, out)
		}
		switch {
		case aufgeraeumt && err == nil:
			return errVaultCut
		case err != nil:
			if rec.Kind == "backup" {
				return a.vaultBackupDone(err)
			}
			return err
		}
		if r, _ := a.vaultRoleNow(ctx); r == vaultThere && rec.Kind != "standby" && rec.Kind != "backup" && rec.Kind != "disable" && rec.Kind != "tunnel-zu" && rec.Kind != "tunnel" {
			return errVaultCut // inzwischen passiv: hier ist nichts mehr zu tun
		}
		return a.vaultFinish(ctx, rec, unit != "", out)
	})
	if err != nil {
		log.Printf("kennwort-tresor: %s: %v", rec.What, err)
	}
}

// vaultFinish: was nach dem Skript noch zu tun ist. ran = das Skript lief und gelang; sonst kam es nicht mehr dazu.
func (a *updateAgent) vaultFinish(ctx context.Context, rec vaultJobRec, ran bool, out io.Writer) error {
	switch rec.Kind {
	case "disable":
		return a.vaultDisable(ctx, out)
	case "recover", "standby":
		return nil
	case "moved":
		return a.vaultMoved(ctx, out)
	case "tunnel-zu":
		return a.vaultTunnelShut(ctx, out)
	case "tunnel": // halb geöffnet bleibt nichts stehen
		if err := a.vaultTunnelShut(ctx, out); err != nil {
			return err
		}
		return errVaultRestart
	case "gate":
		if a.vaultLoad().Live {
			return a.vaultGateCheck(ctx, out)
		}
		return nil
	}
	if !ran {
		return errVaultRestart
	}
	switch rec.Kind {
	case "setup":
		return a.vaultSetupDone(rec)
	case "enable":
		return a.vaultOpen(ctx, rec.Name, out)
	case "update":
		return a.vaultUpdateDone(ctx, rec.Version, out)
	case "backup":
		return a.vaultBackupDone(nil)
	case "remove":
		return a.vaultRemoveDone()
	}
	return nil
}

// vaultRecoverPending räumt einen halben Auftrag weg, falls einer da ist. false = die Sperre ist belegt.
func (a *updateAgent) vaultRecoverPending() bool {
	if !a.vaultPending() || !a.vaultOwnDB(context.Background()) { // am passiven räumt das Bereitstellen auf
		return true
	}
	if a.vaultBegin() != nil {
		return false
	}
	err := a.vaultRunJob(vaultJobRec{What: "Aufräumen nach einem Abbruch", Kind: "recover"}, func(ctx context.Context, out io.Writer) error {
		if err := a.vaultExec(ctx, vaultRecoverInner, nil, "", out); err != nil {
			return errors.New(vaultJobError(err, a.vaultLog()))
		}
		return nil
	})
	if err != nil {
		log.Printf("kennwort-tresor: unterbrochener Auftrag nicht zurückgenommen, nächster Versuch folgt: %v", err)
	} else {
		log.Printf("kennwort-tresor: unterbrochener Auftrag aufgeräumt")
	}
	return true
}
