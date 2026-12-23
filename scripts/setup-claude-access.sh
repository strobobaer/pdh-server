#!/usr/bin/env bash
set -Eeuo pipefail

# Zugang für Claude (KI-Assistent bei der Entwicklung) auf einem PDH-Server einrichten – nur lesen und drei Dienste neu starten.
#
# Legt den Benutzer „claude“ ohne Kennwort an (Anmeldung nur mit dem unten eingetragenen öffentlichen SSH-Schlüssel),
# nimmt ihn in die Gruppen systemd-journal und adm auf (Protokolle lesen, ohne sudo) und erlaubt ihm per sudo genau diese Befehle:
#   docker restart pdh-grafana (bzw. systemctl restart grafana-server) | systemctl restart pdh | systemctl reload nginx
# Alles andere (Dateien ändern, Pakete, andere Dienste, Datenbank) bleibt ihm verwehrt. Der private Schlüssel liegt nur auf dem
# Entwicklungsrechner, hier steht allein der öffentliche Teil.
#
# Aufruf auf dem Server als Benutzer mit sudo-Recht:
#   sudo bash setup-claude-access.sh             einrichten (wiederholbar)
#   sudo bash setup-claude-access.sh --pruefen   nur den Stand anzeigen
#   sudo bash setup-claude-access.sh --entfernen Benutzer, Schlüssel und sudo-Regel wieder entfernen
#   sudo bash setup-claude-access.sh --schluessel "ssh-ed25519 AAAA… kommentar"   anderen öffentlichen Schlüssel eintragen

USER_NAME="claude"
SUDOERS_FILE="/etc/sudoers.d/92-claude"
PUBKEY='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINCw0RGaYvbOmmoyfwQkj1bhSMXm/OeUrIWRSonzLLbD claude-pdh-pipi'
MODE="setup"

while [ $# -gt 0 ]; do
  case "$1" in
    --pruefen) MODE="check" ;;
    --entfernen) MODE="remove" ;;
    --schluessel) shift; PUBKEY="${1:-}" ;;
    -h|--help) sed -n '3,17p' "$0"; exit 0 ;;
    *) echo "Unbekannte Option: $1" >&2; exit 2 ;;
  esac
  shift
done

if [ "$(id -u)" -ne 0 ]; then
  echo "Bitte mit sudo ausführen: sudo bash $0" >&2
  exit 1
fi

case "$PUBKEY" in
  ssh-ed25519\ *|ssh-rsa\ *|ecdsa-sha2-*\ *) ;;
  *) echo "Der öffentliche Schlüssel sieht nicht richtig aus." >&2; exit 2 ;;
esac

show_state() {
  echo "--- Stand ---"
  if id "$USER_NAME" >/dev/null 2>&1; then
    echo "Benutzer:      vorhanden ($(id -nG "$USER_NAME"))"
  else
    echo "Benutzer:      nicht vorhanden"
  fi
  if [ -s "/home/$USER_NAME/.ssh/authorized_keys" ]; then
    echo "SSH-Schlüssel: eingetragen ($(wc -l < "/home/$USER_NAME/.ssh/authorized_keys") Zeile)"
  else
    echo "SSH-Schlüssel: nicht eingetragen"
  fi
  if [ -f "$SUDOERS_FILE" ]; then
    echo "sudo-Regel:    vorhanden"
    sed 's/^/               /' "$SUDOERS_FILE"
  else
    echo "sudo-Regel:    nicht vorhanden"
  fi
}

if [ "$MODE" = "check" ]; then
  show_state
  exit 0
fi

if [ "$MODE" = "remove" ]; then
  rm -f "$SUDOERS_FILE"
  if id "$USER_NAME" >/dev/null 2>&1; then
    pkill -u "$USER_NAME" 2>/dev/null || true
    deluser --remove-home "$USER_NAME" >/dev/null
  fi
  echo "Zugang für „$USER_NAME“ entfernt."
  show_state
  exit 0
fi

# Einrichten
if ! id "$USER_NAME" >/dev/null 2>&1; then
  adduser --disabled-password --gecos "Claude" "$USER_NAME" >/dev/null
  echo "Benutzer „$USER_NAME“ angelegt."
fi
usermod -aG systemd-journal,adm "$USER_NAME"

install -d -m 700 -o "$USER_NAME" -g "$USER_NAME" "/home/$USER_NAME/.ssh"
printf '%s\n' "$PUBKEY" > "/home/$USER_NAME/.ssh/authorized_keys"
chown "$USER_NAME:$USER_NAME" "/home/$USER_NAME/.ssh/authorized_keys"
chmod 600 "/home/$USER_NAME/.ssh/authorized_keys"

# sudo-Regel erst in einer Zwischendatei prüfen, damit eine fehlerhafte Regel nie sudo lahmlegt
TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT
SYSTEMCTL="$(command -v systemctl)"
RULES="$SYSTEMCTL restart pdh, $SYSTEMCTL reload nginx"
# Grafana läuft je nach Installation als Docker-Container pdh-grafana oder als Dienst grafana-server
DOCKER="$(command -v docker || true)"
if [ -n "$DOCKER" ] && "$DOCKER" inspect pdh-grafana >/dev/null 2>&1; then
  RULES="$DOCKER restart pdh-grafana, $RULES"
  echo "Grafana: Docker-Container pdh-grafana gefunden."
elif "$SYSTEMCTL" cat grafana-server >/dev/null 2>&1; then
  RULES="$SYSTEMCTL restart grafana-server, $RULES"
  echo "Grafana: Dienst grafana-server gefunden."
else
  echo "Grafana: weder Container pdh-grafana noch Dienst grafana-server gefunden – keine Neustart-Regel für Grafana."
fi
printf '%s ALL=(root) NOPASSWD: %s\n' "$USER_NAME" "$RULES" > "$TMP"
if ! visudo -cf "$TMP" >/dev/null; then
  echo "Die sudo-Regel ist fehlerhaft – nichts geändert." >&2
  exit 1
fi
install -m 440 -o root -g root "$TMP" "$SUDOERS_FILE"

show_state
echo
echo "Fertig. Entfernen jederzeit mit: sudo bash $0 --entfernen"
