#!/usr/bin/env bash
# PDH – Erstinstallation mit Dialogen: Voraussetzungen prüfen, Einstellungen
# abfragen, zusammenfassen und dann die vorhandenen Skripte aufrufen
# (pdh-install.sh bzw. pdh-ha-join.sh).
#
#   sudo bash pdh-erstinstallation.sh                 mit Dialogfenstern
#   sudo bash pdh-erstinstallation.sh --antworten F   Werte aus einer früheren Installation
#   bash pdh-erstinstallation.sh --pruefen            nur Voraussetzungen zeigen
#   bash pdh-erstinstallation.sh --antworten F --nur-plan   Befehle zeigen, nichts ändern
#
# Optionen:
#   --pruefen           nur die Voraussetzungen prüfen (ändert nichts)
#   --antworten DATEI   Vorbelegung (Zeilen schluessel=wert)
#   --ja                ohne Dialoge und Rückfrage (nur mit --antworten)
#   --nur-plan          zeigen, was ausgeführt würde
#   -h, --hilfe         Hilfe
#
# Hinter einem Proxy: sudo https_proxy=http://proxy:3128 bash pdh-erstinstallation.sh
# Zweiter Server/Zeuge ohne Dialoge: sudo PDH_HA_JOIN=<Code> bash … --ja --antworten F
#
# Rollen: einzel (ein Server), erster (erster Server eines Verbunds),
# zweiter (zweiter Server), zeuge. Die Dialoge merken sich die Antworten in
# /etc/pdh/erstinstallation.conf. Kennwörter, Token und Beitrittscodes werden
# nie gespeichert.

if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
set -uo pipefail
export LC_ALL=C.UTF-8
export PATH="${PATH:-/usr/bin:/bin}:/usr/local/sbin:/usr/sbin:/sbin"

REPO_URL="https://github.com/strobobaer/pdh-server.git"
SRC_DEFAULT="/opt/pdh-setup-src"
STORE="${PDH_ERST_CONF:-/etc/pdh/erstinstallation.conf}"
OS_RELEASE="${PDH_OS_RELEASE:-/etc/os-release}"
OPTIONAL="nginx docker grafana nextcloud n8n pgadmin code-server esphome"
KEYS="rolle rechnername zeitzone teile pdh_domain nextcloud_domain nextcloud_daten nextcloud_apps pgadmin_email proxy"
TITLE="PDH – Erstinstallation"

rolle=einzel rechnername="" zeitzone="Europe/Berlin" teile="$OPTIONAL"
pdh_domain="" nextcloud_domain="" nextcloud_daten="/var/ncdata" nextcloud_apps="calendar contacts deck"
pgadmin_email="admin@example.com" proxy=""

ANSWERS="" YES=0 PLAN=0 CHECK_ONLY=0 CODE="${PDH_HA_JOIN:-}"

die() { printf '\033[1;31mFehler:\033[0m %s\n' "$*" >&2; exit "${2:-2}"; }
log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
usage() { sed -n '2,24p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --antworten) [[ $# -ge 2 ]] || die "--antworten braucht eine Datei."; ANSWERS="$2"; shift 2 ;;
    --ja) YES=1; shift ;;
    --nur-plan) PLAN=1; shift ;;
    --pruefen) CHECK_ONLY=1; shift ;;
    -h|--hilfe|--help) usage; exit 0 ;;
    *) usage; die "Unbekannte Option: $1" ;;
  esac
done

# ── Antworten ────────────────────────────────────────────────────────────
# Nur bekannte Schlüssel übernehmen, die Datei wird nie ausgeführt.
load_answers() {
  local key val
  [[ -r "$1" ]] || die "Antwortdatei nicht lesbar: $1"
  while IFS='=' read -r key val || [[ -n "$key" ]]; do
    val="${val%$'\r'}"
    [[ -n "$key" && " $KEYS " == *" $key "* ]] || continue
    printf -v "$key" '%s' "$val"
  done < "$1"
}

validate() {
  case "$rolle" in einzel|erster|zweiter|zeuge) ;; *) die "Unbekannte Rolle: $rolle" ;; esac
  [[ -z "$rechnername" || "$rechnername" =~ ^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$ ]] || die "Ungültiger Rechnername: $rechnername"
  [[ "$zeitzone" =~ ^[A-Za-z0-9_+./-]+$ ]] || die "Ungültige Zeitzone: $zeitzone"
  local c
  for c in $teile; do [[ " $OPTIONAL " == *" $c "* ]] || die "Unbekannter Bestandteil: $c"; done
  [[ -z "$pdh_domain" || "$pdh_domain" =~ ^[A-Za-z0-9.-]+$ ]] || die "Ungültige PDH-Adresse: $pdh_domain"
  [[ -z "$nextcloud_domain" || "$nextcloud_domain" =~ ^[A-Za-z0-9.-]+$ ]] || die "Ungültige Nextcloud-Adresse: $nextcloud_domain"
  [[ "$nextcloud_daten" =~ ^/[^[:space:]\'\"]*$ ]] || die "Der Nextcloud-Datenordner braucht einen Pfad ohne Leerzeichen."
  nextcloud_apps="${nextcloud_apps//,/ }"
  for c in $nextcloud_apps; do [[ "$c" =~ ^[a-z0-9_]+$ ]] || die "Ungültige Nextcloud-App: $c (nur die Kennung, z. B. calendar)"; done
  [[ "$pgadmin_email" =~ ^[A-Za-z0-9._+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]] || die "Ungültige E-Mail-Adresse: $pgadmin_email"
  [[ -z "$proxy" || "$proxy" =~ ^https?://[^[:space:]\'\"]+$ ]] || die "Ungültiger Proxy (http://…): $proxy"
}

save_answers() {
  local k p="$proxy"
  # Zugangsdaten in der Proxy-Adresse nicht speichern
  [[ "$p" != *@* ]] || p=""
  mkdir -p "$(dirname "$STORE")" && (
    umask 077
    for k in $KEYS; do
      if [[ "$k" == proxy ]]; then printf 'proxy=%s\n' "$p"; else printf '%s=%s\n' "$k" "${!k}"; fi
    done > "$STORE"
  ) || printf 'Warnung: Antworten nicht gespeichert (%s)\n' "$STORE" >&2
}

# ── Voraussetzungen ──────────────────────────────────────────────────────
REQ="" REQ_STOP=0
req() { # Stand Name Einzelheit
  REQ+="$(printf '%-8s %-16s %s' "$1" "$2" "$3")"$'\n'
  [[ "$1" != FEHLT ]] || REQ_STOP=1
}
ver_ge() { [[ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n 1)" == "$2" ]]; }

check_requirements() {
  local role="$1" id="" ver="" name="unbekannt" cpu ram disk v
  REQ="" REQ_STOP=0
  if [[ -r "$OS_RELEASE" ]]; then
    id="$(sed -n 's/^ID=//p' "$OS_RELEASE" | tr -d '"')"
    ver="$(sed -n 's/^VERSION_ID=//p' "$OS_RELEASE" | tr -d '"')"
    name="$(sed -n 's/^PRETTY_NAME=//p' "$OS_RELEASE" | tr -d '"')"
  fi
  if [[ "$id" == ubuntu ]] && ver_ge "${ver:-0}" 24.04; then req OK Betriebssystem "$name"
  elif [[ "$id" == debian && "$role" == einzel ]] && ver_ge "${ver:-0}" 13; then req OK Betriebssystem "$name"
  elif [[ "$role" == einzel ]]; then req FEHLT Betriebssystem "$name – nötig: Ubuntu 24.04+ oder Debian 13+"
  else req FEHLT Betriebssystem "$name – ein Verbund braucht Ubuntu 24.04+ (alle Server gleich)"; fi

  case "$(uname -m)" in x86_64|aarch64) req OK Prozessorart "$(uname -m)" ;; *) req HINWEIS Prozessorart "$(uname -m) ist nicht erprobt" ;; esac
  cpu="$(nproc 2>/dev/null || echo 0)"
  if (( cpu >= 2 )) || [[ "$role" == zeuge ]]; then req OK Kerne "$cpu"; else req HINWEIS Kerne "$cpu (empfohlen: 2 oder mehr)"; fi
  ram="$(awk '/^MemTotal/{printf "%d", $2/1024}' /proc/meminfo 2>/dev/null)"
  if [[ "$role" == zeuge ]] || (( ${ram:-0} >= 7500 )); then req OK Arbeitsspeicher "${ram:-?} MB"
  else req HINWEIS Arbeitsspeicher "${ram:-?} MB (mit allen Diensten mindestens 8 GB)"; fi
  disk="$(df -Pm / 2>/dev/null | awk 'NR==2 {printf "%d", $4/1024}')"
  if (( ${disk:-0} >= 20 )); then req OK "Freier Platz" "${disk} GB"
  else req HINWEIS "Freier Platz" "${disk:-?} GB (mindestens 20 GB, mit Nextcloud-Daten mehr)"; fi
  if [[ -d /run/systemd/system ]]; then req OK systemd "läuft"; else req FEHLT systemd "läuft nicht (in einem Container nicht installierbar)"; fi
  if command -v curl >/dev/null 2>&1; then
    if curl -fsS -o /dev/null --max-time 8 https://github.com 2>/dev/null; then req OK Internet "github.com erreichbar"
    else req HINWEIS Internet "github.com nicht erreichbar (Proxy?)"; fi
  else req HINWEIS Internet "nicht geprüft (curl fehlt noch)"; fi
  v="$(timedatectl show -p NTPSynchronized --value 2>/dev/null || true)"
  if [[ "$v" == yes ]]; then req OK Uhrzeit "wird abgeglichen"; else req HINWEIS Uhrzeit "nicht abgeglichen (für den Verbund wichtig)"; fi
  if uses_dhcp; then req HINWEIS IP-Adresse "kommt per DHCP – fest einstellen oder im Router reservieren"
  elif command -v ip >/dev/null 2>&1; then req OK IP-Adresse "fest"; fi
}
uses_dhcp() { command -v ip >/dev/null 2>&1 && ip -4 route show default 2>/dev/null | grep -q 'proto dhcp'; }

# ── Dialoge ──────────────────────────────────────────────────────────────
box() { whiptail --title "$TITLE" "$@" 3>&1 1>&2 2>&3; }
cancel() { echo "Abgebrochen – nichts geändert."; exit 1; }
ask() { # Variable Frage
  local v
  v="$(box --inputbox "$2" 12 72 "${!1}")" || cancel
  printf -v "$1" '%s' "$v"
}

part_name() {
  case "$1" in
    nginx) echo "Webserver davor (HTTPS)" ;;
    docker) echo "Docker für die Zusatzdienste" ;;
    grafana) echo "Grafana – Statistiken" ;;
    nextcloud) echo "Nextcloud – Dateien, Kalender" ;;
    n8n) echo "n8n – Abläufe" ;;
    pgadmin) echo "pgAdmin – Datenbank ansehen" ;;
    code-server) echo "code-server – Editor im Browser" ;;
    esphome) echo "ESPHome – ESP-Geräte" ;;
  esac
}

dialogs() {
  local c on list=() sel
  rolle="$(box --default-item "$rolle" --menu "Was wird dieser Rechner?" 16 72 4 \
    einzel "Ein Server, allein" \
    erster "Erster Server eines Verbunds" \
    zweiter "Zweiter Server (Beitrittscode nötig)" \
    zeuge "Zeuge für den Verbund (Beitrittscode nötig)")" || cancel
  check_requirements "$rolle"
  box --scrolltext --msgbox "Voraussetzungen:

$REQ" 22 78 || cancel
  (( ! REQ_STOP )) || die "Voraussetzungen fehlen – siehe Liste." 1
  if uses_dhcp && command -v netplan >/dev/null 2>&1 && [[ -f "$SRC/scripts/pdh-static-ip.sh" ]] && (( ! PLAN )); then
    if box --defaultno --yesno "Die Adresse kommt per DHCP. Jetzige Adresse fest einstellen?

Das Skript fragt nach und stellt nach 120 Sekunden alles zurück, wenn du nicht bestätigst." 14 72; then
      bash "$SRC/scripts/pdh-static-ip.sh" || die "Feste Adresse nicht eingestellt." 1
    fi
  fi
  [[ -n "$rechnername" ]] || rechnername="$(hostname 2>/dev/null || echo pdh)"
  ask rechnername "Rechnername (jeder Server braucht einen eigenen):"
  ask zeitzone "Zeitzone:"
  ask proxy "Proxy für das Internet (leer = keiner):"
  if [[ "$rolle" == einzel || "$rolle" == erster ]]; then
    for c in $OPTIONAL; do
      on=OFF; [[ " $teile " != *" $c "* ]] || on=ON
      list+=("$c" "$(part_name "$c")" "$on")
    done
    sel="$(box --separate-output --checklist "Was soll mit installiert werden? (Leertaste wählt)
System, Firewall, Datenbank und PDH kommen immer." 20 76 8 "${list[@]}")" || cancel
    teile="$(tr '\n' ' ' <<<"$sel")"; teile="${teile% }"
    ask pdh_domain "Adresse des PDH, z. B. pdh.firma.example (leer = nur IP-Adresse):"
    if [[ " $teile " == *" nextcloud "* ]]; then
      ask nextcloud_domain "Adresse der Nextcloud (leer = IP dieses Servers):"
      ask nextcloud_daten "Datenordner der Nextcloud:"
      ask nextcloud_apps "Nextcloud-Apps (Kennungen, mit Leerzeichen), z. B. calendar contacts deck pdh (pdh = PDH in Nextcloud):"
    fi
    [[ " $teile " != *" pgadmin "* ]] || ask pgadmin_email "E-Mail für die Anmeldung an pgAdmin:"
  elif [[ -z "$CODE" ]] && (( ! PLAN )); then
    CODE="$(box --passwordbox "Beitrittscode aus dem PDH (Server-Einstellungen → Ausfallschutz).
Er gilt 30 Minuten und nur einmal." 12 72)" || cancel
  fi
}

# ── Plan ─────────────────────────────────────────────────────────────────
CMD=()
build_command() {
  local nur
  CMD=()
  case "$rolle" in
    einzel|erster)
      nur="system,firewall,pdh"
      [[ -z "$teile" ]] || nur+=",${teile// /,}"
      CMD=(bash "$SRC/scripts/pdh-install.sh" --installieren --ja --nur "$nur" --zeitzone "$zeitzone")
      [[ -z "$pdh_domain" ]] || CMD+=(--pdh-domain "$pdh_domain")
      if [[ " $teile " == *" nextcloud "* ]]; then
        [[ -z "$nextcloud_domain" ]] || CMD+=(--nextcloud-domain "$nextcloud_domain")
        CMD+=(--nextcloud-data "$nextcloud_daten")
        [[ -z "$nextcloud_apps" ]] || CMD+=(--nextcloud-apps "${nextcloud_apps// /,}")
      fi
      [[ " $teile " != *" pgadmin "* ]] || CMD+=(--pgadmin-email "$pgadmin_email")
      [[ -z "$proxy" ]] || CMD+=(--proxy "$proxy")
      ;;
    zweiter) CMD=(bash "$SRC/scripts/pdh-ha-join.sh" --voll) ;;
    zeuge) CMD=(bash "$SRC/scripts/pdh-ha-join.sh" --witness) ;;
  esac
}

hide_proxy() { sed -E 's#(://)[^/@ \\]*(\\?@)#\1***\2#'; }

summary() {
  printf 'Rolle:        %s\nRechnername:  %s\nZeitzone:     %s\n' "$rolle" "${rechnername:-unverändert}" "$zeitzone"
  [[ -z "$proxy" ]] || printf 'Proxy:        %s\n' "$(hide_proxy <<<"$proxy")"
  if [[ "$rolle" == einzel || "$rolle" == erster ]]; then
    printf 'Zusätzlich:   %s\nPDH-Adresse:  %s\n' "${teile:-nichts}" "${pdh_domain:-IP-Adresse}"
    if [[ " $teile " == *" nextcloud "* ]]; then
      printf 'Nextcloud:    %s, Daten in %s\n' "${nextcloud_domain:-IP-Adresse}" "$nextcloud_daten"
      printf 'Apps:         %s\n' "${nextcloud_apps:-keine}"
    fi
  fi
}

# pdh-install.sh hat einen Neustart des PDH offen gelassen, weil die Einrichtung im
# Browser schon lief: erst nach einem weiteren Aufruf zeigt das PDH die Zusatzdienste.
restart_open() { grep -qs '^PDH_NEUSTART_OFFEN=.' "${PDH_ERST_SECRETS:-/etc/pdh/install-geheim.env}"; }

next_steps() {
  echo
  log "So geht es weiter"
  case "$rolle" in
    einzel)
      echo "1. Im Browser http://<Adresse>:8090/setup öffnen und den Einrichtungscode eingeben"
      echo "   (anzeigen: sudo cat /opt/pdh-server/setup-code.txt). Ist das PDH schon eingerichtet, entfällt das."
      echo "2. Verwaltung → Gestaltung: Design, Farben und Startseite für alle festlegen."
      echo "3. Netzlaufwerk anlegen und unter Server-Einstellungen → Ausfallschutz die Sicherung einschalten." ;;
    erster)
      echo "1. Im Browser http://<Adresse>:8090/setup öffnen und den Einrichtungscode eingeben"
      echo "   (anzeigen: sudo cat /opt/pdh-server/setup-code.txt) – oder die Sicherung zurückspielen."
      echo "2. Server-Einstellungen → Ausfallschutz → Ausfallschutz einrichten."
      echo "3. Dort „Beitrittscode: zweiter Server“ wählen und dieses Skript auf dem zweiten Server starten."
      echo "4. Danach „Beitrittscode: Zeuge“ für den Zeugen."
      [[ " $teile " != *" nextcloud "* ]] || echo "5. Nextcloud in den Verbund: sudo bash $SRC/scripts/install-nextcloud-nginx-postgres.sh --verbund aktiv-vorhanden --install-dir /var/www/nextcloud --data-dir $nextcloud_daten" ;;
    zweiter)
      echo "1. Am aktiven Server prüfen: Spalte Datenbank zeigt „Standby“, darunter „synchron“."
      echo "2. Mit Nextcloud: den am ersten Server angezeigten Befehl „--verbund passiv …“ hier ausführen."
      echo "3. Datei-Spiegelung einschalten, dann einmal „Rollen tauschen“ und zurück." ;;
    zeuge)
      echo "Am aktiven Server prüfen: die Betriebsart steht auf „Trio“." ;;
  esac
  if (( ! PLAN )) && [[ "$rolle" == einzel || "$rolle" == erster ]] && restart_open; then
    echo "Wichtig: Nach der Einrichtung im Browser dieses Skript noch einmal mit denselben Angaben starten."
    echo "   Erst dann zeigt das PDH die Zusatzdienste (z. B. Grafana, n8n) an."
  fi
}

# ── Ablauf ───────────────────────────────────────────────────────────────
if [[ -n "$ANSWERS" ]]; then load_answers "$ANSWERS"
elif [[ -r "$STORE" ]]; then load_answers "$STORE"; fi
validate

if (( CHECK_ONLY )); then
  check_requirements "$rolle"
  printf 'Voraussetzungen für die Rolle „%s“:\n%s' "$rolle" "$REQ"
  exit "$REQ_STOP"
fi
(( ! YES )) || [[ -n "$ANSWERS" ]] || die "--ja nur zusammen mit --antworten."
(( PLAN )) || [[ $EUID -eq 0 ]] || die "Bitte als root ausführen: sudo bash $0"

# Proxy schon jetzt setzen: das Holen des Programmordners und apt brauchen ihn
export_proxy() {
  [[ -n "$proxy" ]] || return 0
  export http_proxy="$proxy" https_proxy="$proxy" HTTP_PROXY="$proxy" HTTPS_PROXY="$proxy"
}
(( PLAN )) || export_proxy

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." 2>/dev/null && pwd)"
if [[ ! -f "$SRC/scripts/pdh-install.sh" ]]; then
  SRC="$SRC_DEFAULT"
  if (( ! PLAN )) && [[ ! -f "$SRC/scripts/pdh-install.sh" ]]; then
    log "Programmordner holen ($SRC)"
    command -v git >/dev/null 2>&1 || { apt-get update -qq && apt-get install -y -qq git ca-certificates; } || die "git nicht installierbar." 1
    git clone --quiet "$REPO_URL" "$SRC" || die "Programmordner nicht geladen – Internet/Proxy prüfen." 1
  fi
elif (( ! PLAN )) && [[ "$SRC" == "$SRC_DEFAULT" ]]; then
  git -C "$SRC" pull --quiet --ff-only || log "Programmordner nicht aktualisiert – es bleibt beim vorhandenen Stand."
fi
if (( ! PLAN )) && [[ ! -f "$SRC/scripts/pdh-install.sh" ]]; then
  die "Programmordner $SRC ist unvollständig – Ordner löschen und erneut starten." 1
fi

# Dialoge: immer ohne --ja, außer bei --nur-plan mit fertiger Antwortdatei
if (( ! YES )) && ! { (( PLAN )) && [[ -n "$ANSWERS" ]]; }; then
  if ! command -v whiptail >/dev/null 2>&1; then
    apt-get update -qq && apt-get install -y -qq whiptail || die "whiptail fehlt." 1
  fi
  dialogs
fi
validate
build_command

if (( PLAN )); then
  summary
  printf 'Befehl:      %s\n' "$(printf ' %q' "${CMD[@]}" | hide_proxy)"
  next_steps
  exit 0
fi

check_requirements "$rolle"
if (( REQ_STOP )); then printf '%s' "$REQ" >&2; die "Voraussetzungen fehlen – siehe Liste." 1; fi
if (( ! YES )); then
  box --scrolltext --yesno "$(summary)

Jetzt installieren?" 20 76 || cancel
fi
if [[ "$rolle" == zweiter || "$rolle" == zeuge ]]; then
  [[ -n "$CODE" ]] || die "Beitrittscode fehlt (Umgebungsvariable PDH_HA_JOIN oder Dialog)." 1
fi
save_answers

if [[ -n "$rechnername" && "$rechnername" != "$(hostname)" ]]; then
  log "Rechnername: $rechnername"
  hostnamectl set-hostname "$rechnername" || die "Rechnername nicht gesetzt." 1
  grep -qw "$rechnername" /etc/hosts || printf '127.0.1.1 %s\n' "$rechnername" >> /etc/hosts
fi
if [[ "$rolle" == zweiter || "$rolle" == zeuge ]]; then
  timedatectl set-timezone "$zeitzone" || die "Zeitzone nicht gesetzt." 1
  export_proxy
  export PDH_HA_JOIN="$CODE"
fi

log "Installation läuft (dauert einige Minuten)"
"${CMD[@]}"
rc=$?
if (( rc != 0 )); then
  case "$rolle" in
    einzel|erster)
      # pdh-install meldet 1 auch bei „fertig, mit offenen Punkten“
      (( rc == 1 )) || die "Installation abgebrochen (Rückgabe $rc). Ursache oben bzw. in /var/log/pdh-install.log." 1
      next_steps
      echo
      die "Es sind Punkte offen (Liste oben, Protokoll /var/log/pdh-install.log). Nach dem Beheben erneut starten." 1 ;;
    zweiter)
      die "Nicht vollständig. Ist der Beitritt schon erfolgt (Server steht im PDH in der Tabelle), dann nicht neu beitreten, sondern: sudo bash $SRC/scripts/pdh-ha-join.sh --update <Commit> --voll (baut die Datenbank-Kopie neu auf)." 1 ;;
    zeuge) die "Beitritt nicht vollständig (Rückgabe $rc) – Ursache oben. Ggf. einen neuen Code erzeugen." 1 ;;
  esac
fi
next_steps
