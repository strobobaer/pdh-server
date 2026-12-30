package main

// Schutz vor vollem Datenträger (docs/superpowers/specs/2026-12-29-wal-schutz-design.md):
// Fehlt das Netzlaufwerk, wüchse der Zwischenspeicher ohne Grenze. Das Skript
// hinter archive_command hält die Archivierung deshalb selbst an, bevor der
// Datenträger voll ist – auch wenn der Agent gerade nicht läuft. Reihenfolge:
// erst den Vermerk dauerhaft schreiben, dann „erledigt“ melden. Ein Fehler an
// Postgres hielte das WAL in pg_wal fest, auf demselben Datenträger.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	drGuardPath  = "/usr/local/lib/pdh/pdh-wal-spool.sh"
	drHaltName   = "luecke/angehalten" // unter dem Zwischenspeicher
	drSpoolMin   = int64(1) << 30      // darunter bringt Anhalten nichts
	drFloor      = int64(1) << 30      // Notgrenze: anhalten, sobald sich etwas staut (drFloorSpool)
	drFloorSpool = int64(256) << 20    // so viel gilt als Stau; weniger holt der Agent in einer Minute ab
	drFloorHard  = int64(512) << 20    // darunter immer anhalten
	drResumeFree = drFloor + drFloor/2 // erst ab hier wieder weiter
	drReserveMin = int64(5) << 30
	drReserveMax = int64(50) << 30
)

// drDisk: freier und gesamter Platz (Tests setzen eigene Werte).
var drDisk = diskSpaceOS

// drReserve: so viel bleibt auf dem Datenträger frei – 10 %, 5 bis 50 GB.
// Gleiche Rechnung wie im Skript (TestDRGuardScript).
func drReserve(total int64) int64 {
	return min(max(total/10, drReserveMin), drReserveMax)
}

func drGB(n int64) string {
	return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/(1<<30)), ".", ",", 1)
}

// drGuardScript läuft als postgres: $1 = Quelldatei (%p), $2 = Name (%f).
// Ende 0 = Postgres darf die Datei wegräumen.
var drGuardScript = drGuardHead + drGuardProtect + "ablegen\n"

// drGuardPlain: dasselbe ohne Anhalten, für Agenten, die es nicht kennen (drBeforeRollback).
var drGuardPlain = drGuardHead + "ablegen\n"

var drGuardHead = `#!/bin/sh
# PDH Ausfallschutz – vom Update-Agenten verwaltet, nicht von Hand ändern.
# Legt WAL-Dateien in den Zwischenspeicher und hält an, bevor der Datenträger voll ist.
set -u
umask 077
src=$1
name=$2
spool=` + drSpool + `
halt="$spool/` + drHaltName + `"
platz="$spool/luecke/platz"
mkdir -p "$spool/luecke" || exit 1
# Sperre bis zum Ende dieses Aufrufs: Der Agent hebt das Anhalten nur auf, wenn
# kein Aufruf dazwischen steckt (gleiche Sperre in drClearHalt).
exec 9<"$spool" || exit 1
flock -w 60 9 || exit 1

ablegen() {
  if [ -f "$spool/$name" ]; then
    # nach einem Abbruch schon da: gleicher Inhalt ist erledigt, anderer ein Fehler
    cmp -s "$src" "$spool/$name"
    return
  fi
  # Zeit der Quelle erhalten: letzter Schreibzugriff = Stand des Inhalts
  cp --preserve=timestamps "$src" "$spool/$name.part" && sync "$spool/$name.part" && mv "$spool/$name.part" "$spool/$name" && sync "$spool" && return 0
  rm -f "$spool/$name.part"
  return 1
}
`

var drGuardProtect = `
# Verlauf der Zeitlinien: winzig, für jede Wiederherstellung nötig. Erledigt erst, wenn er
# wirklich liegt; dafür ist ein kleines Stück Platz vorgehalten.
case "$name" in
  *.history)
    ablegen && exit 0
    rm -f "$platz"
    ablegen && exit 0
    echo "PDH: $name nicht abgelegt" >&2
    exit 1 ;;
esac
[ -f "$halt" ] && exit 0

set -- $(df -Pk "$spool" | awk 'NR==2 { print $2, $4 }')
total=${1:-} frei=${2:-}
# nur was aufs Laufwerk wartet, also ohne Unterordner (Quarantäne)
belegt=$(du -Sk -d 0 "$spool" 2>/dev/null | awk '{ print $1 }')
case "$total$frei$belegt" in
  ''|*[!0-9]*) ;; # Platz nicht lesbar: wie ohne Schutz ablegen
  *)
    reserve=$((total / 10))
    [ "$reserve" -ge ` + kb(drReserveMin) + ` ] || reserve=` + kb(drReserveMin) + `
    [ "$reserve" -le ` + kb(drReserveMax) + ` ] || reserve=` + kb(drReserveMax) + `
    # Ohne Rückstau brächte Anhalten keinen Platz und kostete nur die Lücke
    if [ "$frei" -lt ` + kb(drFloorHard) + ` ] ||
       { [ "$belegt" -ge ` + kb(drFloorSpool) + ` ] && [ "$frei" -lt ` + kb(drFloor) + ` ]; } ||
       { [ "$belegt" -ge ` + kb(drSpoolMin) + ` ] && [ "$frei" -lt "$reserve" ]; }; then
      # .backup und .partial braucht keine Wiederherstellung: weglassen, keine Lücke
      case "$name" in *.*) exit 0 ;; esac
      # erst dauerhaft vermerken, dann verwerfen; ohne Vermerk nichts verwerfen
      neu="$spool/luecke/.neu"
      printf 'wal=%s\nzeit=%s\nfrei_kb=%s\nspool_kb=%s\n' "$name" "$(date +%s)" "$frei" "$belegt" >"$neu" &&
        sync "$neu" && mv "$neu" "$halt" && sync "$spool/luecke" && sync "$spool" || { rm -f "$neu"; exit 1; }
      echo "PDH: Archivierung angehalten ab $name - Datentraeger fast voll ($frei KB frei)" >&2
      exit 0
    fi
    [ -f "$platz" ] || head -c 1048576 /dev/zero >"$platz" || rm -f "$platz" ;;
esac
`

func kb(n int64) string { return strconv.FormatInt(n>>10, 10) }

// drHalt: Vermerk des Skripts.
type drHalt struct {
	WAL   string
	At    time.Time
	Free  int64
	Spool int64
}

// drReadHalt liest den Vermerk. Der Zwischenspeicher gehört postgres, der Agent
// läuft als root: nur über os.Root, nur eine kleine normale Datei, streng geprüft.
// ok=false ohne Fehler: es gibt sicher keinen Vermerk.
func drReadHalt(spool string) (h drHalt, ok bool, err error) {
	root, err := drOpenSpool(spool)
	if err != nil {
		return h, false, err
	}
	defer root.Close()
	fi, err := root.Lstat(drHaltName)
	if errors.Is(err, os.ErrNotExist) {
		return h, false, nil
	}
	if err != nil {
		return h, false, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 4<<10 {
		return h, false, errors.New("Vermerk „angehalten“ ist keine normale Datei")
	}
	f, err := root.OpenFile(drHaltName, os.O_RDONLY|sshNoFollow|sshNonBlock, 0)
	if err != nil {
		return h, false, err
	}
	defer f.Close()
	if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) {
		return h, false, errors.New("Vermerk „angehalten“ hat sich währenddessen geändert")
	}
	h.At = fi.ModTime().UTC()
	sc := bufio.NewScanner(io.LimitReader(f, 4<<10))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		if k == "wal" {
			if _, valid := drWALTimeline(v); valid {
				h.WAL = v
			}
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 || n > 1<<50 {
			continue
		}
		switch k {
		case "zeit":
			h.At = time.Unix(n, 0).UTC()
		case "frei_kb":
			h.Free = n << 10
		case "spool_kb":
			h.Spool = n << 10
		}
	}
	return h, true, nil
}

// drClearHalt entfernt den Vermerk – ab dann legt das Skript wieder ab. Unter
// der Sperre des Skripts: Danach ist kein Aufruf mehr unterwegs, der noch verwirft.
func drClearHalt(spool string) error { return drClearHaltAfter(spool, nil) }

// drClearHaltAfter ruft vorher unter derselben Sperre save auf; scheitert es, bleibt der Vermerk.
func drClearHaltAfter(spool string, save func() error) error {
	root, err := drOpenSpool(spool)
	if err != nil {
		return err
	}
	defer root.Close()
	unlock, err := drLockSpool(root)
	if err != nil {
		return err
	}
	defer unlock()
	if save != nil {
		if err := save(); err != nil {
			return err
		}
	}
	if err := root.Remove(drHaltName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// drOpenSpool öffnet den Zwischenspeicher. Sein Elternordner gehört postgres:
// Der Ordner selbst darf keine Verknüpfung sein, und geöffnet ist genau der
// geprüfte. Alles Weitere läuft über dieses eine Handle, nie über den Pfad.
func drOpenSpool(spool string) (*os.Root, error) {
	parent, err := os.OpenRoot(filepath.Dir(spool))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name := filepath.Base(spool)
	fi, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("Zwischenspeicher %s ist kein Ordner", name)
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if now, err := root.Stat("."); err != nil || !os.SameFile(fi, now) {
		root.Close()
		return nil, fmt.Errorf("Zwischenspeicher %s hat sich währenddessen geändert", name)
	}
	return root, nil
}

// drOpenPlain öffnet eine Datei aus dem Zwischenspeicher: keine Verknüpfung,
// kein Gerät – sonst ließe sich eine fremde Datei aufs Laufwerk kopieren.
func drOpenPlain(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|sshNoFollow|sshNonBlock, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("%s ist keine normale Datei", name)
	}
	return f, fi, nil
}

// drPGHelpers: gemeinsamer Anfang der Postgres-Skripte. conf.d und
// Zwischenspeicher gehören postgres; dort schreibt nur postgres selbst, nie root.
const drPGHelpers = `psqlq() { runuser -u postgres -- psql -XAtqc "$1"; }
put_conf() { # Inhalt nach $f, atomar
  printf '%s' "$1" | runuser -u postgres -- sh -c 'umask 022; rm -f "$1.tmp"; cat > "$1.tmp" && mv "$1.tmp" "$1"' sh "$f"
}
get_conf() { runuser -u postgres -- cat "$f"; echo x; } # x: Zeilenende am Schluss erhalten
install_guard() { # Ordner und Skript gehören root
  local g=` + drGuardPath + `
  if [ -f "$g" ] && [ "$(cat "$g"; echo x)" = "$(printf '%s' "$PDH_DR_GUARD"; echo x)" ]; then return 0; fi
  install -d -o root -g root -m 755 "$(dirname "$g")"
  printf '%s' "$PDH_DR_GUARD" > "$g.neu"
  chown root:root "$g.neu"; chmod 755 "$g.neu"; sync "$g.neu"; mv "$g.neu" "$g"
}
wait_cmd() { # bis die neue Einstellung nach dem Neuladen gilt
  local i
  for i in $(seq 1 40); do
    [[ "$(psqlq 'SHOW archive_command' 2>/dev/null || true)" == *"$1"* ]] && return 0
    sleep 0.25
  done
  return 1
}
`

// drRefreshScript bringt Skript und Einstellung auf den Stand des Agenten, wenn
// die Sicherung eingeschaltet ist: nach dem Update, nach einem Abbruch beim
// Umschalten oder wenn die Einstellung fehlt. Nur neu laden, nie neu starten.
const drRefreshScript = `set -Eeuo pipefail
` + drPGHelpers + `
conf_file=$(psqlq 'SHOW config_file') || { echo "Postgres nicht erreichbar"; exit 1; }
f="$(dirname "$conf_file")/conf.d/pdh-ausfallschutz.conf"
if [ "$(psqlq 'SHOW archive_mode')" = off ]; then
  echo "archive_mode ist aus – Ausfallschutz aus- und wieder einschalten (startet die Datenbank einmal neu)"; exit 1
fi
install_guard
old=""
if [ -f "$f" ]; then old=$(get_conf); old=${old%x}; fi
if [ "$old" != "$PDH_DR_CONF" ]; then put_conf "$PDH_DR_CONF"; fi
psqlq 'SELECT pg_reload_conf()' >/dev/null
if ! wait_cmd '` + drGuardPath + `'; then
  if [ -n "$old" ]; then put_conf "$old"; else runuser -u postgres -- rm -f "$f"; fi
  psqlq 'SELECT pg_reload_conf()' >/dev/null || true
  echo "archive_command ist anderswo gesetzt (ALTER SYSTEM bzw. postgresql.auto.conf) – dort entfernen"; exit 1
fi
echo REFRESH=ok
`

// drRefreshEvery: so oft prüft der Agent, ob Skript und Einstellung noch stimmen.
const drRefreshEvery = time.Hour

// drRefreshGuard (Aufrufer hält a.dr.switchMu). Nach einem Fehler im nächsten
// Takt erneut; gemeldet wird erst der zweite – beim Start ist Postgres oft noch nicht da.
func (a *updateAgent) drRefreshGuard(ctx context.Context, c drConfig, now time.Time) {
	if !c.Enabled || a.drRollingBack() || (!a.dr.guardAt.IsZero() && now.Sub(a.dr.guardAt) < drRefreshEvery) {
		return
	}
	if err := a.drRunRefresh(ctx, c); err != nil {
		a.drFailTwice("guard", fmt.Errorf("Schutz vor vollem Datenträger nicht eingerichtet: %w", err))
		return
	}
	a.dr.guardAt = now
	a.drOK("guard")
}

func (a *updateAgent) drRunRefresh(ctx context.Context, c drConfig) error {
	if a.drRefresh != nil {
		return a.drRefresh(ctx, c)
	}
	if !a.drSupported() {
		return errors.New(drUnsupportedMsg)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := a.hostCommandEnv(ctx, false, drRefreshScript, drScriptEnv(c)).CombinedOutput()
	if text := strings.TrimSpace(string(out)); err != nil || !strings.HasSuffix(text, "REFRESH=ok") {
		return errors.New(drLastLine(text, err))
	}
	return nil
}

// drPG: was in Postgres gerade wirklich gilt.
type drPG struct {
	Mode, Command string
	WAL           string // Datei der Schreibposition; leer am Standby
}

func (p drPG) ours() bool { return p.Mode == "on" && strings.Contains(p.Command, drGuardPath) }

// legacy: Einstellung einer Version vor 0.82.510. Sie archiviert, hält aber nie an.
func (p drPG) legacy() bool {
	return p.Mode == "on" && strings.HasPrefix(p.Command, "test ! -f "+drSpool+"/%f && cp %p ")
}

// drProbeScript: +1, weil pg_walfile_name genau auf der Grenze noch die Datei
// davor nennt – die kann schon verworfen sein.
const drProbeScript = `runuser -u postgres -- psql -XAtF' ' -c "SELECT current_setting('archive_mode'), CASE WHEN pg_is_in_recovery() THEN '-' ELSE pg_walfile_name(pg_current_wal_lsn() + 1) END, current_setting('archive_command')"`

func (a *updateAgent) drProbePG(ctx context.Context) (drPG, error) {
	if a.drProbe != nil {
		return a.drProbe(ctx)
	}
	if !a.drSupported() {
		return drPG{}, errors.New(drUnsupportedMsg)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := a.hostCommandEnv(ctx, false, drProbeScript, nil).Output()
	if err != nil {
		return drPG{}, err
	}
	f := strings.SplitN(strings.TrimSpace(string(out)), " ", 3)
	if len(f) < 2 {
		return drPG{}, errors.New("Antwort der Datenbank unverständlich")
	}
	p := drPG{Mode: f[0], WAL: strings.Trim(f[1], "-")}
	if len(f) == 3 {
		p.Command = f[2]
	}
	return p, nil
}

func drScriptEnv(c drConfig) map[string]string {
	return map[string]string{"PDH_DR_CONF": drPostgresConf(c.WALMaxMinutes), "PDH_DR_GUARD": drGuardScript}
}

func drLastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if msg := strings.TrimSpace(lines[len(lines)-1]); msg != "" || err == nil {
		return msg
	}
	return err.Error()
}
