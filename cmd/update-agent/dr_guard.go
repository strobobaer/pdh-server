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
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	drGuardPath  = "/usr/local/lib/pdh/pdh-wal-spool.sh"
	drHaltName   = "luecke/angehalten" // unter dem Zwischenspeicher
	drSpoolMin   = int64(1) << 30      // darunter bringt Anhalten nichts
	drFloor      = int64(1) << 30      // Notgrenze: immer anhalten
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
var drGuardScript = `#!/bin/sh
# PDH Ausfallschutz – vom Update-Agenten verwaltet, nicht von Hand ändern.
# Legt WAL-Dateien in den Zwischenspeicher und hält an, bevor der Datenträger voll ist.
set -u
umask 077
src=$1
name=$2
spool=` + drSpool + `
halt="$spool/` + drHaltName + `"
mkdir -p "$spool" || exit 1

ablegen() {
  if [ -f "$spool/$name" ]; then
    # nach einem Abbruch schon da: gleicher Inhalt ist erledigt, anderer ein Fehler
    cmp -s "$src" "$spool/$name"
    return
  fi
  cp "$src" "$spool/$name.part" && sync "$spool/$name.part" && mv "$spool/$name.part" "$spool/$name" && sync "$spool" && return 0
  rm -f "$spool/$name.part"
  return 1
}

# History-Dateien sind winzig und werden für jede Wiederherstellung gebraucht
case "$name" in
  *.history) if ablegen || [ -f "$halt" ]; then exit 0; fi; exit 1 ;;
esac
[ -f "$halt" ] && exit 0

set -- $(df -Pk "$spool" | awk 'NR==2 { print $2, $4 }')
total=${1:-} frei=${2:-}
belegt=$(du -sk "$spool" 2>/dev/null | awk '{ print $1 }')
case "$total$frei$belegt" in
  ''|*[!0-9]*) ;; # Platz nicht lesbar: wie ohne Schutz ablegen
  *)
    reserve=$((total / 10))
    [ "$reserve" -ge ` + kb(drReserveMin) + ` ] || reserve=` + kb(drReserveMin) + `
    [ "$reserve" -le ` + kb(drReserveMax) + ` ] || reserve=` + kb(drReserveMax) + `
    if [ "$frei" -lt ` + kb(drFloor) + ` ] || { [ "$belegt" -ge ` + kb(drSpoolMin) + ` ] && [ "$frei" -lt "$reserve" ]; }; then
      # erst dauerhaft vermerken, dann verwerfen; ohne Vermerk nichts verwerfen
      neu="$spool/luecke/.neu"
      mkdir -p "$spool/luecke" &&
        printf 'wal=%s\nzeit=%s\nfrei_kb=%s\nspool_kb=%s\n' "$name" "$(date +%s)" "$frei" "$belegt" >"$neu" &&
        sync "$neu" && mv "$neu" "$halt" && sync "$spool/luecke" && sync "$spool" || { rm -f "$neu"; exit 1; }
      echo "PDH: Archivierung angehalten ab $name - Datentraeger fast voll ($frei KB frei)" >&2
      exit 0
    fi ;;
esac
ablegen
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
	root, err := os.OpenRoot(spool)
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

// drClearHalt entfernt den Vermerk – ab dann legt das Skript wieder ab.
func drClearHalt(spool string) error {
	root, err := os.OpenRoot(spool)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(drHaltName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// drOpenPlain öffnet eine Datei aus dem Zwischenspeicher: keine Verknüpfung,
// kein Gerät – sonst ließe sich eine fremde Datei aufs Laufwerk kopieren.
func drOpenPlain(p string) (*os.File, error) {
	root, err := os.OpenRoot(filepath.Dir(p))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Base(p), os.O_RDONLY|sshNoFollow|sshNonBlock, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s ist keine normale Datei", filepath.Base(p))
	}
	return f, nil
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

// drRefreshScript: Bestehende Server bekommen das Skript nach dem Update ohne
// Zutun – nur neu laden, nie neu starten, und nur wenn die Einstellung von uns ist.
const drRefreshScript = `set -Eeuo pipefail
` + drPGHelpers + `
conf_file=$(psqlq 'SHOW config_file') || { echo "Postgres nicht erreichbar"; exit 1; }
f="$(dirname "$conf_file")/conf.d/pdh-ausfallschutz.conf"
if [ ! -f "$f" ] || [ "$(psqlq 'SHOW archive_mode')" = off ] || [[ "$(psqlq 'SHOW archive_command')" != *pdh-wal-spool* ]]; then
  echo REFRESH=none; exit 0
fi
install_guard
if [ "$(get_conf)" = "$(printf '%s' "$PDH_DR_CONF"; echo x)" ]; then echo REFRESH=ok; exit 0; fi
old=$(get_conf); old=${old%x}
put_conf "$PDH_DR_CONF"
psqlq 'SELECT pg_reload_conf()' >/dev/null
if ! wait_cmd '` + drGuardPath + `'; then
  put_conf "$old"; psqlq 'SELECT pg_reload_conf()' >/dev/null || true
  echo "archive_command ist anderswo gesetzt (ALTER SYSTEM bzw. postgresql.auto.conf) – dort entfernen"; exit 1
fi
echo REFRESH=ok
`

// drRefreshEvery: so oft prüft der Agent, ob Skript und Einstellung noch stimmen.
const drRefreshEvery = time.Hour

func (a *updateAgent) drRefreshGuard(ctx context.Context, c drConfig, now time.Time) {
	a.dr.mu.Lock()
	due := c.Enabled && a.dr.Archiving && !a.dr.switching && (a.dr.guardAt.IsZero() || now.Sub(a.dr.guardAt) >= drRefreshEvery)
	if due {
		a.dr.guardAt = now
	}
	a.dr.mu.Unlock()
	if !due || !a.drSupported() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := a.hostCommandEnv(ctx, false, drRefreshScript, drScriptEnv(c)).CombinedOutput()
	if err != nil {
		a.drFail("guard", errors.New("Schutz vor vollem Datenträger nicht eingerichtet: "+drLastLine(string(out), err)))
		return
	}
	a.drOK("guard")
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

// drSpoolOwn: Der Zwischenspeicher selbst darf keine Verknüpfung sein – sonst
// verschöbe root Dateien aus einem fremden Ordner.
func drSpoolOwn(spool string) error {
	fi, err := os.Lstat(spool)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("Zwischenspeicher %s ist kein Ordner", path.Base(filepath.ToSlash(spool)))
	}
	return nil
}
