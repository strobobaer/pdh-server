#!/usr/bin/env bash
# Umzug mit Stichtag: erst die Datensicherung vollständig zurückspielen, dann
# dieses Skript einmal ausführen.
#
#   sudo bash pdh-zeiten-stichtag.sh 2026-12-10                 nur zählen
#   sudo bash pdh-zeiten-stichtag.sh 2026-12-10 --loeschen      Zeitbuchungen entfernen
#   sudo bash pdh-zeiten-stichtag.sh 2026-12-10 --abschliessen  offene Vorgänge erledigen
#   (beide Angaben zusammen sind möglich; vor jeder Änderung wird nachgefragt)
#
# --loeschen: Zeitbuchungen und Terminal-Arbeitszeiten mit Beginn vor dem
# Stichtag 0 Uhr (Europe/Berlin) werden entfernt.
# --abschliessen: offene Störungen, Tickets, Aufgaben, Rüstzeiten und
# Stillstände von vor dem Stichtag gelten als erledigt, als Benutzer „System“,
# ohne Zeitbuchung, ohne Benachrichtigung und ohne Rückmeldung ins Fremdsystem.
# Wartungsaufträge bleiben offen.
# Die betroffenen Zeilen werden vorher als CSV gesichert.
# Umgebung: PDH_DB (Datenbankname, Vorgabe pdh),
#           PDH_STICHTAG_ORDNER (Sicherung, Vorgabe /var/backups/pdh-stichtag).
set -euo pipefail

DB="${PDH_DB:-pdh}"
ORDNER="${PDH_STICHTAG_ORDNER:-/var/backups/pdh-stichtag}"

usage() { sed -n '2,21p' "$0" | sed 's/^# \{0,1\}//'; }
fehler() { echo "Fehler: $*" >&2; exit 2; }

TAG=""
LOESCHEN=0
ABSCHLIESSEN=0
for a in "$@"; do
    case "$a" in
        --loeschen) LOESCHEN=1 ;;
        --abschliessen) ABSCHLIESSEN=1 ;;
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

# Offen und von vor dem Stichtag (Bedingung je Art).
O_FAULTS="status::text NOT IN ('resolved','closed') AND archived_at IS NULL AND COALESCE(detected_at, created_at) < $GRENZE"
O_TICKETS="status::text NOT IN ('resolved','closed') AND archived_at IS NULL AND created_at < $GRENZE"
# Aufgaben der Messmittel-Kalibrierung bleiben offen: Der Fristen-Lauf legt sie nicht neu an.
O_TASKS="status NOT IN ('resolved','closed') AND archived_at IS NULL AND created_at < $GRENZE AND NOT EXISTS (SELECT 1 FROM gauges g WHERE g.calib_task_id = tasks.id)"
O_SETUP="ended_at IS NULL AND started_at < $GRENZE"
O_DOWN="ended_at IS NULL AND started_at < $GRENZE"

vorgaenge() {
    sql -c "SELECT (SELECT count(*) FROM faults WHERE $O_FAULTS)
        || ' ' || (SELECT count(*) FROM tickets WHERE $O_TICKETS)
        || ' ' || (SELECT count(*) FROM tasks WHERE $O_TASKS)
        || ' ' || (SELECT count(*) FROM setup_times WHERE $O_SETUP)
        || ' ' || (SELECT count(*) FROM downtimes WHERE $O_DOWN)"
}

# Reservierte Teile dieser Vorgänge gehen beim Erledigen ins Lager zurück.
R_FAULTS="reserved AND fault_id IN (SELECT id FROM faults WHERE $O_FAULTS)"
R_TICKETS="reserved AND ticket_id IN (SELECT id FROM tickets WHERE $O_TICKETS)"
R_TASKS="reserved AND task_id IN (SELECT id FROM tasks WHERE $O_TASKS)"
RESERVIERT="$(sql -c "SELECT (SELECT count(*) FROM fault_pending_parts WHERE $R_FAULTS)
    + (SELECT count(*) FROM ticket_pending_parts WHERE $R_TICKETS)
    + (SELECT count(*) FROM task_pending_parts WHERE $R_TASKS)")"

stand="$(zaehlen)"
read -r ZEITEN ARBEIT <<<"$stand"
stand="$(vorgaenge)"
read -r STOER TICK AUFG RUEST STILL <<<"$stand"
echo "Vor dem $TAG (Datenbank $DB):"
echo "  Zeitbuchungen:          $ZEITEN"
echo "  Terminal-Arbeitszeiten: $ARBEIT"
echo "  Offene Störungen:       $STOER"
echo "  Offene Tickets:         $TICK"
echo "  Offene Aufgaben:        $AUFG"
echo "  Laufende Rüstzeiten:    $RUEST"
echo "  Laufende Stillstände:   $STILL"
echo "  Reservierte Teile:      $RESERVIERT (gehen beim Erledigen ins Lager zurück)"

if [ "$LOESCHEN" != 1 ] && [ "$ABSCHLIESSEN" != 1 ]; then
    echo "Nichts geändert. Zum Ändern: dieselbe Zeile mit --loeschen und/oder --abschliessen."
    exit 0
fi
[ "$ZEITEN $ARBEIT" != "0 0" ] || LOESCHEN=0
[ "$STOER $TICK $AUFG $RUEST $STILL" != "0 0 0 0 0" ] || ABSCHLIESSEN=0
if [ "$LOESCHEN" != 1 ] && [ "$ABSCHLIESSEN" != 1 ]; then
    echo "Nichts zu tun."
    exit 0
fi

# Läuft das PDH, könnten Abgleich oder Benutzer zwischen Sicherung und Änderung
# schreiben. Deshalb nur bei angehaltenem Dienst.
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet "${PDH_DIENST:-pdh}"; then
    fehler "das PDH läuft noch. Zuerst: sudo systemctl stop ${PDH_DIENST:-pdh}"
fi

[ "$LOESCHEN" != 1 ] || echo "Die Zeitbuchungen werden entfernt."
[ "$ABSCHLIESSEN" != 1 ] || echo "Die offenen Vorgänge werden als erledigt gemeldet."
read -r -p "Zum Bestätigen JA eingeben: " antwort || antwort=""
[ "$antwort" = JA ] || { echo "Abgebrochen, nichts geändert."; exit 1; }

# Erst sichern, dann ändern; ohne vollständige Sicherung wird nichts geändert.
umask 077
mkdir -p "$ORDNER"
STEMPEL="$(date +%Y%m%d-%H%M%S)"
sichern() { # Tabelle Bedingung
    local ziel="$ORDNER/$1-vor-$TAG-$STEMPEL.csv"
    sql -c "COPY (SELECT * FROM $1 WHERE $2) TO STDOUT WITH (FORMAT csv, HEADER)" >"$ziel"
    echo "Gesichert: $ziel"
}

SYSTEM="(SELECT id FROM users WHERE id = '00000000-0000-4000-8000-00000000d0d1')"
befehl="BEGIN;
SELECT set_config('pdh.sync_silent', '1', true), set_config('pdh.sync_origin', '1', true);"
if [ "$LOESCHEN" = 1 ]; then
    sichern time_entries "started_at < $GRENZE"
    sichern work_sessions "started_at < $GRENZE"
    befehl+="
DELETE FROM work_sessions WHERE started_at < $GRENZE;
DELETE FROM time_entries WHERE started_at < $GRENZE;"
fi
if [ "$ABSCHLIESSEN" = 1 ]; then
    sichern fault_pending_parts "$R_FAULTS"
    sichern ticket_pending_parts "$R_TICKETS"
    sichern task_pending_parts "$R_TASKS"
    # Erst der Verlaufseintrag (solange die Bedingung noch zutrifft), dann der Stand.
    for art in "fault faults resolved O_FAULTS" "ticket tickets resolved O_TICKETS" \
        "task tasks resolved O_TASKS" "setup setup_times ended O_SETUP" "downtime downtimes ended O_DOWN"; do
        read -r ref tabelle aktion name <<<"$art"
        wo="${!name}"
        sichern "$tabelle" "$wo"
        befehl+="
INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
SELECT '$ref', id, '$aktion', 'Beim Umzug als erledigt gemeldet (Stichtag $TAG, ohne Zeitbuchung)', $SYSTEM FROM $tabelle WHERE $wo;"
    done
    # Laufende Zeiten enden eine Minute nach Beginn, damit keine falschen Dauern entstehen.
    befehl+="
UPDATE faults SET status = 'resolved', resolved_at = now(), updated_at = now(), plant_stopped = false,
    wait_until = NULL, wait_reason = NULL WHERE $O_FAULTS;
UPDATE tickets SET status = 'resolved', resolved_at = now(), updated_at = now(), plant_stopped = false,
    wait_until = NULL, wait_reason = NULL WHERE $O_TICKETS;
UPDATE tasks SET status = 'resolved', resolved_at = now(), updated_at = now(),
    wait_until = NULL, wait_reason = NULL WHERE $O_TASKS;
UPDATE setup_times SET status = 'done', ended_at = started_at + interval '1 minute', updated_at = now() WHERE $O_SETUP;
UPDATE downtimes SET ended_at = started_at + interval '1 minute' WHERE $O_DOWN;"
fi
sql -c "$befehl
COMMIT;" >/dev/null

stand="$(zaehlen)"
read -r ZEITEN ARBEIT <<<"$stand"
stand="$(vorgaenge)"
read -r STOER TICK AUFG RUEST STILL <<<"$stand"
echo "Fertig. Noch vor dem $TAG: $ZEITEN Zeitbuchungen, $ARBEIT Terminal-Arbeitszeiten;"
echo "offen: $STOER Störungen, $TICK Tickets, $AUFG Aufgaben, $RUEST Rüstzeiten, $STILL Stillstände."
