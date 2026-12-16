#!/usr/bin/env bash
# Zeitbuchungen vor einem Stichtag entfernen – gedacht für den Umzug: erst die
# Datensicherung vollständig zurückspielen, dann dieses Skript einmal ausführen.
# Vorgänge samt Meldungen, Ursachen und Lösungen bleiben unverändert.
#
#   sudo bash pdh-zeiten-stichtag.sh 2026-12-10             nur zählen
#   sudo bash pdh-zeiten-stichtag.sh 2026-12-10 --loeschen  entfernen (fragt nach)
#
# Entfernt werden Zeitbuchungen (time_entries) und Terminal-Arbeitszeiten
# (work_sessions), deren Beginn vor dem Stichtag 0 Uhr (Europe/Berlin) liegt.
# Vorher werden genau diese Zeilen als CSV gesichert.
# Umgebung: PDH_DB (Datenbankname, Vorgabe pdh),
#           PDH_STICHTAG_ORDNER (Sicherung, Vorgabe /var/backups/pdh-stichtag).
set -euo pipefail

DB="${PDH_DB:-pdh}"
ORDNER="${PDH_STICHTAG_ORDNER:-/var/backups/pdh-stichtag}"

usage() { sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'; }
fehler() { echo "Fehler: $*" >&2; exit 2; }

TAG=""
LOESCHEN=0
for a in "$@"; do
    case "$a" in
        --loeschen) LOESCHEN=1 ;;
        -h | --hilfe | --help) usage; exit 0 ;;
        -*) fehler "unbekannte Angabe $a" ;;
        *) [ -z "$TAG" ] || fehler "nur ein Stichtag"; TAG="$a" ;;
    esac
done
[[ "$TAG" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || fehler "Stichtag als JJJJ-MM-TT angeben (z. B. 2026-12-10)"
[ "$(date -d "$TAG" +%F 2>/dev/null)" = "$TAG" ] || fehler "den Tag $TAG gibt es nicht"
[[ "$DB" =~ ^[a-zA-Z0-9_]+$ ]] || fehler "ungültiger Datenbankname"

# psql als Datenbank-Verwalter; PDH_PSQL ersetzt den Aufruf (Tests).
sql() {
    if [ -n "${PDH_PSQL:-}" ]; then
        $PDH_PSQL -X -q -v ON_ERROR_STOP=1 -At "$@" </dev/null
    else
        [ "$(id -u)" = 0 ] || fehler "bitte mit sudo starten"
        runuser -u postgres -- psql -X -q -v ON_ERROR_STOP=1 -At -d "$DB" "$@" </dev/null
    fi
}

GRENZE="(TIMESTAMP '$TAG 00:00' AT TIME ZONE 'Europe/Berlin')"

zaehlen() {
    sql -c "SELECT (SELECT count(*) FROM time_entries WHERE started_at < $GRENZE)
        || ' ' || (SELECT count(*) FROM work_sessions WHERE started_at < $GRENZE)"
}

stand="$(zaehlen)"
read -r ZEITEN ARBEIT <<<"$stand"
echo "Vor dem $TAG (Datenbank $DB):"
echo "  Zeitbuchungen:          $ZEITEN"
echo "  Terminal-Arbeitszeiten: $ARBEIT"

if [ "$LOESCHEN" != 1 ]; then
    echo "Nichts geändert. Zum Entfernen: dieselbe Zeile mit --loeschen."
    exit 0
fi
if [ "$ZEITEN" = 0 ] && [ "$ARBEIT" = 0 ]; then
    echo "Nichts zu entfernen."
    exit 0
fi

read -r -p "Diese Buchungen entfernen? Zum Bestätigen LOESCHEN eingeben: " antwort || antwort=""
[ "$antwort" = LOESCHEN ] || { echo "Abgebrochen, nichts geändert."; exit 1; }

# Erst sichern, dann löschen; ohne vollständige Sicherung wird nichts gelöscht.
umask 077
mkdir -p "$ORDNER"
STEMPEL="$(date +%Y%m%d-%H%M%S)"
for t in time_entries work_sessions; do
    ziel="$ORDNER/$t-vor-$TAG-$STEMPEL.csv"
    sql -c "COPY (SELECT * FROM $t WHERE started_at < $GRENZE ORDER BY started_at) TO STDOUT WITH (FORMAT csv, HEADER)" >"$ziel"
    echo "Gesichert: $ziel"
done

sql -c "BEGIN;
DELETE FROM work_sessions WHERE started_at < $GRENZE;
DELETE FROM time_entries WHERE started_at < $GRENZE;
COMMIT;"

stand="$(zaehlen)"
read -r ZEITEN ARBEIT <<<"$stand"
echo "Fertig. Noch vor dem $TAG: $ZEITEN Zeitbuchungen, $ARBEIT Terminal-Arbeitszeiten."
