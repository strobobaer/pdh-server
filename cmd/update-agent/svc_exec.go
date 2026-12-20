package main

// Zusatzdienste: die Naht zum Rechner für Updates (svcExec). Alles, was etwas verändert, läuft über
// „systemd-run --wait --collect --quiet“ außerhalb der Sandbox des Agenten (execUnit, unit_exec.go): feste Programme mit
// fest verdrahteten Argumenten (argv, nie eine Shell-Zeichenkette aus erkannten Werten), Ausgabe in eine Datei unter
// /run/pdh-svc, nie über eine Pipe an den Agenten. Ins Journal gehen nur feste Texte und der Exit-Code – nie die
// Rohausgabe (sie kann Namen, Pfade oder Zugangsdaten enthalten). Tests setzen eine Attrappe ein (svc_job_test.go).

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// svcExec: alles, was der Auftrag am Rechner tut.
type svcExec interface {
	// Run führt ein festes Programm aus (argv[0] mit Pfad oder Name); env als „NAME=Wert“. label ist ein fester Text für
	// das Protokoll. Fehler: *svcOutErr (Exit-Code steht schon im Protokoll).
	Run(ctx context.Context, label string, env []string, argv ...string) error
	// Stat: gibt es den Pfad, und ist er ein Ordner? (ohne Symlinks zu folgen)
	Stat(path string) (exists, isDir bool)
	// NotReal: der Pfad ist ein Ordner, der selbst oder über einen Teil des Pfades ein Symlink ist (Dateien und Sockets: nein).
	NotReal(path string) bool
	// WaitIdle wartet, bis keine Einheit dieses Auftrags (pdh-svc-…) mehr läuft – vor dem Rückfall.
	WaitIdle(ctx context.Context)
	DirSize(ctx context.Context, path string) (int64, error)
	// FileSHA256: Prüfsumme einer Datei (hex, 64 Zeichen) – bindet die Datenbanksicherung an den Auftrag.
	FileSHA256(ctx context.Context, path string) (string, error)
	// DumpDBName: der Datenbankname im Kopf eines pg_dump-Archivs („pg_restore -l“, Zeile „dbname:“).
	DumpDBName(ctx context.Context, path string) (string, error)
	ReadFile(path string) ([]byte, error)
	ReadDir(path string) ([]string, error)
	// Stage legt Inhalt in einer Zwischendatei ab (für „cp“ durch eine Einheit); der Name steht fest.
	Stage(name string, data []byte) (string, error)
}

const (
	svcOutDirDefault = "/run/pdh-svc"
	svcStepTimeout   = 45 * time.Minute // einzelner Schritt (Laden, Bauen, Sichern)
)

func (a *updateAgent) svcXOf() svcExec {
	if a.svcX != nil {
		return a.svcX
	}
	return svcRealExec{a: a}
}

type svcRealExec struct{ a *updateAgent }

var svcLabelRe = regexp.MustCompile(`[^a-z0-9]+`)

func (r svcRealExec) outDir() string {
	if r.a.osOutDir != "" {
		return filepath.Join(r.a.osOutDir, "svc")
	}
	return svcOutDirDefault
}

func (r svcRealExec) Run(ctx context.Context, label string, env []string, argv ...string) error {
	if len(argv) == 0 || argv[0] == "" || strings.HasPrefix(argv[0], "-") {
		return svcFixed("Ungültiger Befehl")
	}
	for _, a := range argv {
		if strings.ContainsRune(a, 0) {
			return svcFixed("Ungültiger Befehl")
		}
	}
	unit := fmt.Sprintf("pdh-svc-%s-%d-%d", strings.Trim(svcLabelRe.ReplaceAllString(strings.ToLower(label), "-"), "-"), time.Now().Unix(), r.a.os.unitSeq.Add(1))
	r.a.svc.unitMu.Lock()
	r.a.svc.units = append(r.a.svc.units, unit)
	r.a.svc.unitMu.Unlock()
	out, err := r.a.execUnit(ctx, unitCall{Unit: unit, OutFile: filepath.Join(r.outDir(), unit+".out"), Label: label,
		Env: env, Argv: argv, Timeout: svcStepTimeout})
	_ = out // die Rohausgabe wird nie ausgewertet oder protokolliert
	if err == nil {
		return nil
	}
	var ur *osUnitRunning
	if errors.As(err, &ur) {
		// Zeit überschritten, die Einheit läuft noch: erst abwarten, dann als Fehler melden (die Sperre bleibt gehalten)
		for i := 0; i < 240; i++ {
			actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			active := r.a.osUnitIsActive(actx, unit)
			cancel()
			if !active {
				break
			}
			r.a.sleepFn()(10 * time.Second)
		}
		log.Printf("zusatzdienste: Schritt „%s“ hat die Frist überschritten", label)
		return &svcOutErr{}
	}
	log.Printf("zusatzdienste: Schritt „%s“ fehlgeschlagen (Exit-Code %d)", label, osExitCode(err))
	return &svcOutErr{}
}

func (svcRealExec) NotReal(path string) bool {
	res, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if res == path {
		return false
	}
	fi, err := os.Stat(res)
	return err == nil && fi.IsDir()
}

// WaitIdle: höchstens 40 Minuten; danach gilt es als „nicht mehr abwartbar“ (der Rückfall läuft trotzdem).
func (r svcRealExec) WaitIdle(ctx context.Context) {
	r.a.svc.unitMu.Lock()
	units := r.a.svc.units
	r.a.svc.units = nil
	r.a.svc.unitMu.Unlock()
	for _, u := range units {
		for i := 0; i < 240 && ctx.Err() == nil; i++ {
			actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			active := r.a.osUnitIsActive(actx, u)
			cancel()
			if !active {
				break
			}
			r.a.sleepFn()(10 * time.Second)
		}
	}
}

func (svcRealExec) Stat(path string) (bool, bool) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, false
	}
	return true, fi.IsDir()
}

func (r svcRealExec) DirSize(ctx context.Context, path string) (int64, error) {
	out, err := svcShell{a: r.a}.out(ctx, `du -sb -- "$SVC_P"`, map[string]string{"SVC_P": path}, nil)
	if err != nil {
		return 0, err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return 0, svcFixed("Die Größe eines Ordners ließ sich nicht lesen")
	}
	n, perr := strconv.ParseInt(f[0], 10, 64)
	if perr != nil || n < 0 {
		return 0, svcFixed("Die Größe eines Ordners ließ sich nicht lesen")
	}
	return n, nil
}

var (
	svcDumpDBRe = regexp.MustCompile(`(?m)^;\s+dbname:\s*(\S+)\s*$`)
)

func (r svcRealExec) FileSHA256(ctx context.Context, path string) (string, error) {
	out, err := svcShell{a: r.a}.out(ctx, `sha256sum -- "$SVC_P"`, map[string]string{"SVC_P": path}, nil)
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) == 0 || !svcSHARe.MatchString(f[0]) {
		return "", svcFixed("Die Prüfsumme einer Datei ließ sich nicht lesen")
	}
	return f[0], nil
}

func (r svcRealExec) DumpDBName(ctx context.Context, path string) (string, error) {
	out, err := svcShell{a: r.a}.out(ctx, `runuser -u postgres -- pg_restore -l < "$SVC_P"`, map[string]string{"SVC_P": path}, nil)
	if err != nil {
		return "", err
	}
	m := svcDumpDBRe.FindStringSubmatch(out)
	if m == nil {
		return "", svcFixed("Der Datenbankname der Sicherung ließ sich nicht lesen")
	}
	return m[1], nil
}

func (svcRealExec) ReadFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
		return nil, svcFixed("Datei nicht lesbar")
	}
	return os.ReadFile(path)
}

func (svcRealExec) ReadDir(path string) ([]string, error) {
	es, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names, nil
}

func (r svcRealExec) Stage(name string, data []byte) (string, error) {
	dir := r.outDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, filepath.Base(name))
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return "", err
	}
	return p, nil
}
