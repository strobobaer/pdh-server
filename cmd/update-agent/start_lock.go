package main

// Startsperre des Einzelservers (docs/superpowers/specs/2027-01-02-update-rueckweg-design.md): Solange das Zurücksetzen
// Programm und Datenbank tauscht, startet systemd das PDH nicht (AssertPathExists). Die Datei nennt die zwei Paare, die
// zusammengehören, und wird nie geändert. Entfernt wird sie nur von startLockRelease: Gemessen wird, was wirklich da ist –
// nicht, was ein Auftrag dazu sagt. Ausnahme: pdh-restore.sh und pdh-ha-join.sh --voll ersetzen die Datenbank selbst.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"pdh/internal/ha"
)

// startPair: Programm und Datenbank, die zusammengehören.
type startPair struct {
	Program string `json:"program"` // SHA-256 von bin/pdh
	DB      string `json:"db"`      // OID der Datenbank; bleibt beim Umbenennen gleich
}

type startLock struct {
	Old     startPair `json:"old"`
	New     startPair `json:"new"`
	Hinweis string    `json:"hinweis"`
}

const (
	pairOld = "old"
	pairNew = "new"
)

var (
	programSumRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	dbOIDRe      = regexp.MustCompile(`^[1-9][0-9]*$`)
	dbOIDLineRe  = regexp.MustCompile(`(?m)^pdh-oid=([0-9]*)\r?$`)
)

func startLockFile() string { return filepath.Join(drStateDir(), "pdh-startsperre.json") }

func (l startLock) valid() error {
	for _, p := range []startPair{l.Old, l.New} {
		if !programSumRe.MatchString(p.Program) || !dbOIDRe.MatchString(p.DB) {
			return errors.New("Angaben zu Programm oder Datenbank fehlen")
		}
	}
	if l.Old.Program == l.New.Program || l.Old.DB == l.New.DB {
		return errors.New("bisheriger und neuer Stand sind nicht zu unterscheiden")
	}
	return nil
}

// startLockHint: der Weg heraus, für die Datei selbst und das Protokoll. Ohne „&“: JSON schriebe dafür \u0026.
func startLockHint() string {
	f := filepath.ToSlash(startLockFile())
	return "Das PDH startet nicht, solange " + f + " da ist: Programm und Datenbank passen noch nicht nachweislich zusammen. " +
		"Der Update-Agent prüft jede Minute und startet das PDH, sobald beides passt. Nächster Schritt am Server: " +
		"„sudo systemctl restart pdh-update-agent“, dann „sudo journalctl -u pdh-update-agent -n 50“. Nur wenn von Hand geprüft ist, dass " +
		"Programm und Datenbank zusammenpassen (Handbuch, Versionen und Updates): „sudo rm " + f + "“, dann „sudo systemctl start pdh“"
}

// startLockSet schreibt die Sperre einmal und dauerhaft (Datei und Ordner auf dem Datenträger).
func startLockSet(l startLock) error {
	if err := l.valid(); err != nil {
		return err
	}
	if _, present, _ := startLockGet(); present {
		return errors.New("es gibt schon eine Startsperre")
	}
	if l.Hinweis == "" {
		l.Hinweis = startLockHint()
	}
	return writeStateJSON(startLockFile(), l)
}

// startLockGet: present richtet sich wie systemd nur danach, ob es die Datei gibt. Unlesbar: present und err.
func startLockGet() (l startLock, present bool, err error) {
	b, err := os.ReadFile(startLockFile())
	if errors.Is(err, fs.ErrNotExist) {
		return l, false, nil
	}
	if err == nil {
		if err = json.Unmarshal(b, &l); err == nil {
			err = l.valid()
		}
	}
	if err != nil {
		return startLock{}, true, fmt.Errorf("Startsperre nicht lesbar: %w", err)
	}
	return l, true, nil
}

// Immer genau eine Zeile: So ist „gibt es nicht“ von „keine Antwort“ zu unterscheiden.
const jobDBOIDScript = jobRbPrelude + `pgsu psql -X -q -A -t -d postgres -v ON_ERROR_STOP=1 -v db="$PDH_UPD_DB" <<'SQL'
SELECT 'pdh-oid=' || coalesce((SELECT oid::text FROM pg_database WHERE datname = :'db'), '');
SQL
`

// dbOID: Kennung der Datenbank name; "" = gibt es nicht, Fehler = nicht feststellbar.
func (a *updateAgent) dbOID(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", errors.New("Name der Datenbank fehlt")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := a.jobHostOut(ctx, jobDBOIDScript, map[string]string{"PDH_UPD_DB": name})
	if err != nil {
		return "", fmt.Errorf("Datenbank nicht erreichbar: %w", err)
	}
	m := dbOIDLineRe.FindAllStringSubmatch(out, -1)
	if len(m) != 1 {
		return "", errors.New("Datenbank nicht erreichbar: unerwartete Antwort")
	}
	return m[0][1], nil
}

// startLockMatch misst bin/pdh und die Datenbank unter dem produktiven Namen: welches Paar liegt vor? "" = keines.
func (a *updateAgent) startLockMatch(ctx context.Context, l startLock) (string, error) {
	// erst auf den Datenträger: sonst gälte nach einem Stromausfall wieder das andere Programm, und die Sperre wäre fort
	if err := a.programSync(); err != nil {
		return "", err
	}
	sum := a.programSum()
	if sum == "" {
		return "", errors.New("bin/pdh nicht lesbar")
	}
	oid, err := a.dbOID(ctx, a.pdhEnv("PDH_DATABASE_NAME"))
	if err != nil {
		return "", err
	}
	switch (startPair{sum, oid}) {
	case l.Old:
		return pairOld, nil
	case l.New:
		return pairNew, nil
	}
	return "", nil
}

// startLockRelease: Freigabeprüfung. Ohne Sperre: true, "". Ein Fehler heißt: nicht feststellbar, die Sperre bleibt.
func (a *updateAgent) startLockRelease(ctx context.Context) (released bool, state string, err error) {
	l, present, err := startLockGet()
	if !present {
		return true, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if state, err = a.startLockMatch(ctx, l); err != nil || state == "" {
		return false, "", err
	}
	if err := os.Remove(startLockFile()); err != nil {
		return false, "", fmt.Errorf("Startsperre nicht entfernt: %w", err)
	}
	// Taucht sie nach einem Stromausfall wieder auf, entfernt die nächste Prüfung sie erneut.
	if err := syncPath(drStateDir()); err != nil {
		log.Printf("update: Ordner der Startsperre nicht auf den Datenträger geschrieben: %v", err)
	}
	log.Printf("update: Startsperre entfernt – Programm und Datenbank passen zusammen (%s)", state)
	return true, state, nil
}

func (a *updateAgent) programSync() error {
	p := filepath.Join(a.repoDir, "bin", "pdh")
	for _, f := range []string{p, filepath.Dir(p)} {
		if err := syncPath(f); err != nil {
			return fmt.Errorf("bin/pdh nicht auf den Datenträger geschrieben: %w", err)
		}
	}
	return nil
}

func syncPath(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

// startUnitCheckScript fragt systemd selbst: Steht die Bedingung in den wirksamen Asserts des Dienstes, ohne „|“ (dann
// genügte eine andere) und verneint? „systemctl show -p Asserts“ gibt nur „[unprintable]“ aus. Ausgabe von busctl
// (systemd 255 und 259): a(sbbsi) 1 "AssertPathExists" false true "/var/lib/…" 0
// NeedDaemonReload: Was auf dem Datenträger steht, muss systemd auch gelesen haben – nach einem Neustart gilt das.
const startUnitCheckScript = `set -euo pipefail
[ "$(systemctl show -p NeedDaemonReload --value pdh.service)" = no ]
asserts="$(busctl get-property org.freedesktop.systemd1 /org/freedesktop/systemd1/unit/pdh_2eservice org.freedesktop.systemd1.Unit Asserts)"
grep -qF "\"AssertPathExists\" false true \"$PDH_UPD_LOCK\" " <<<"$asserts"
`

// startUnitAddScript: fester Inhalt, nie aus dem Checkout (den kann der Dienstbenutzer ändern).
const startUnitAddScript = `set -euo pipefail
d="$PDH_UPD_UNIT_DIR/pdh.service.d"
f="$d/50-pdh-startsperre.conf"
mkdir -p "$d"
printf '[Unit]\n# Nicht starten, solange das Zurücksetzen Programm und Datenbank tauscht (Update-Agent)\nAssertPathExists=!%s\n' "$PDH_UPD_LOCK" > "$f.neu"
chmod 0644 "$f.neu"
sync "$f.neu"
mv -f "$f.neu" "$f"
sync "$d"
systemctl daemon-reload
`

// startLockArmed: nil nur, wenn der Dienst pdh die Sperre wirklich beachtet. Fehlt die Zusatzdatei, wird sie nachgezogen.
func (a *updateAgent) startLockArmed(ctx context.Context) error {
	env := map[string]string{"PDH_UPD_LOCK": filepath.ToSlash(startLockFile()), "PDH_UPD_UNIT_DIR": "/etc/systemd/system"}
	if a.jobHost(ctx, startUnitCheckScript, env) == nil {
		return nil
	}
	err := a.jobHost(ctx, startUnitAddScript, env)
	if err == nil && a.jobHost(ctx, startUnitCheckScript, env) == nil {
		return nil
	}
	const msg = "der Dienst pdh beachtet die Startsperre nicht (nachsehen: „systemctl cat pdh“)"
	if err != nil {
		return fmt.Errorf("%s: %w", msg, err)
	}
	return errors.New(msg)
}

// startLockLoop läuft beim Start des Agenten und danach jede Minute, solange die Sperre liegt.
func (a *updateAgent) startLockLoop(ctx context.Context) {
	for !a.startLockRecover(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// startLockRecover: true, wenn keine Sperre (mehr) liegt. Ein offenes Zurücksetzen kümmert sich selbst (job.go). Sonst
// zählt nur, was da ist: Passt kein Paar, kommt das aufgehobene Programm zurück, das zur vorhandenen Datenbank gehört.
// Die Datenbank wird hier nie geändert.
func (a *updateAgent) startLockRecover(ctx context.Context) bool {
	if !a.sj.rbMu.TryLock() {
		return false
	}
	defer a.sj.rbMu.Unlock()
	l, present, err := startLockGet()
	if !present {
		return true
	}
	a.sj.mu.Lock()
	j := a.sj.job.Job
	a.sj.mu.Unlock()
	if j.Phase == ha.UpRollback {
		return false
	}
	_, cluster, cerr := a.haCluster(ctx)
	single := cerr == nil && !cluster
	released, state := false, ""
	if err == nil {
		released, state, err = a.startLockRelease(ctx)
	}
	if !released && err == nil && jobEnded(j) && single {
		if err = a.startLockProgram(ctx, l); err == nil {
			released, state, err = a.startLockRelease(ctx)
		}
	}
	if !released {
		if err == nil {
			err = errors.New("Programm und Datenbank gehören zu keinem der beiden Stände")
		}
		log.Printf("update: ALARM: %v. %s", err, startLockHint())
		return false
	}
	msg := "Zurücksetzen unterbrochen: Die neue Version und ihre Datenbank sind vollständig und bleiben"
	if state == pairOld {
		msg = "Zurücksetzen unterbrochen: Bisheriges Programm und bisherige Datenbank sind wieder da"
		if c := keptCommit(l.Old.Program); c != "" && installUnfinished(c) {
			msg += ". Der Quelltext im PDH-Ordner steht noch auf der neuen Version. Nächster Schritt am Server, im PDH-Ordner: " +
				"„sudo PDH_UPDATE_MODE=systemd ./install_update.sh --rollback " + c + "“"
		}
	}
	if single {
		if err := a.jobHost(ctx, jobStartScript, nil); err != nil {
			msg += ". PDH nicht gestartet (" + err.Error() + ") – am Server: „sudo systemctl start pdh“"
		}
	} else {
		msg += ". Gestartet wird das PDH vom Ausfallschutz (pdh-ha); läuft er nicht: „sudo systemctl status pdh-ha“"
	}
	log.Printf("update: %s", msg)
	if jobEnded(j) {
		a.windowUpdate(func(ws *windowState) { ws.LastResult = msg })
	}
	return true
}

// startLockProgram setzt das Programm ein, das zur vorhandenen Datenbank gehört.
func (a *updateAgent) startLockProgram(ctx context.Context, l startLock) error {
	oid, err := a.dbOID(ctx, a.pdhEnv("PDH_DATABASE_NAME"))
	if err != nil {
		return err
	}
	for _, p := range []startPair{l.Old, l.New} {
		if p.DB == oid {
			return a.programTo(ctx, p.Program)
		}
	}
	return errors.New("die vorhandene Datenbank gehört zu keinem der beiden Stände")
}

// programTo setzt das aufgehobene Programm mit der Prüfsumme sum ein. Maßgeblich ist, was danach in bin/pdh liegt.
func (a *updateAgent) programTo(ctx context.Context, sum string) error {
	if a.programSum() == sum {
		return nil
	}
	commit := keptCommit(sum)
	if commit == "" {
		return errors.New("das passende Programm ist nicht (unverändert) aufgehoben")
	}
	err := a.jobScript(ctx, "--program-back", commit)
	switch {
	case a.programSum() == sum:
		return nil
	case err == nil:
		err = errors.New("in bin/pdh liegt danach ein anderes Programm")
	}
	return fmt.Errorf("Programm zu %s nicht eingesetzt: %s", shortSHA(commit), strings.TrimSpace(err.Error()))
}
