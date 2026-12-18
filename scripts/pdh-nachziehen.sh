#!/usr/bin/env bash
# Aufgabenliste für einen PDH-Server nach dem Update auf 0.82.263 oder höher.
#
#   sudo bash scripts/pdh-nachziehen.sh                 nur prüfen und anzeigen, was zu tun ist (ändert nichts)
#   sudo bash scripts/pdh-nachziehen.sh --ausfuehren    erledigt die sicheren Schritte (osslsigncode, nginx-WebSockets)
#   sudo bash scripts/pdh-nachziehen.sh --agent         zusätzlich install-update-agent.sh (startet pdh neu!)
#
# Im Testverbund erst am passiven, dann am aktiven Server. Vor jedem Lauf mit --agent am Einzelserver
# (10.10.0.202) zuerst in der Oberfläche eine Datensicherung machen.
set -uo pipefail

AUSFUEHREN=0
AGENT=0
for a in "$@"; do
  case "$a" in
    --ausfuehren) AUSFUEHREN=1 ;;
    --agent) AUSFUEHREN=1; AGENT=1 ;;
    -h|--help) sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "Unbekanntes Argument: $a" >&2; exit 2 ;;
  esac
done

if [ "$(id -u)" -ne 0 ]; then echo "Bitte mit sudo starten." >&2; exit 2; fi

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Liegt das Skript nicht im PDH-Ordner (z. B. aus /tmp gestartet), den Ordner des Dienstes nehmen.
if [ ! -f "$REPO/install_update.sh" ]; then
  for d in "${PDH_DIR:-}" "$(systemctl show -p WorkingDirectory --value pdh 2>/dev/null)" /opt/pdh-server /home/michael/pdh; do
    if [ -n "$d" ] && [ -f "$d/install_update.sh" ]; then REPO="$d"; break; fi
  done
fi
if [ ! -f "$REPO/install_update.sh" ]; then
  echo "PDH-Ordner nicht gefunden. Mit PDH_DIR=/pfad sudo -E bash $0 starten." >&2; exit 2
fi
OFFEN=0
ok()    { printf '  [ok]    %s\n' "$*"; }
offen() { printf '  [OFFEN] %s\n' "$*"; OFFEN=$((OFFEN+1)); }
info()  { printf '  [info]  %s\n' "$*"; }
kopf()  { printf '\n== %s\n' "$*"; }

vergleich() { # vergleich 0.82.263 0.82.262 -> 0 wenn $1 >= $2
  [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1)" = "$2" ]
}

# --- 1. Version und Rolle -----------------------------------------------------
kopf "1. Dieser Server"
VER="$(curl -fsS --max-time 5 http://127.0.0.1:8090/health 2>/dev/null | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')"
[ -n "$VER" ] || { VER="$(cat "$REPO/VERSION" 2>/dev/null || true)"; info "Health nicht erreichbar, Version aus VERSION: ${VER:-unbekannt}"; }
info "Version: ${VER:-unbekannt}, Ordner: $REPO"
ROLLE=""
if command -v pdh-ha >/dev/null 2>&1; then
  ROLLE="$(pdh-ha status 2>/dev/null | sed -n 's/^Dieser Server: .* – \(aktiv\|passiv\),.*/\1/p' | head -n1)"
  [ -n "$ROLLE" ] && info "Rolle im Verbund: $ROLLE"
  pdh-ha status 2>/dev/null | grep -E '^\s+[a-z0-9-]+ \((Server|Zeuge)\):' | sed 's/^/        /'
else
  info "Einzelserver (kein pdh-ha)"
fi
if [ -n "$VER" ] && vergleich "$VER" 0.82.263; then ok "Version 0.82.263 oder neuer"; else offen "Version unter 0.82.263 – erst das Update einspielen"; fi

# --- 2. Rechte im Programmordner (Voraussetzung für den Agenten-Lauf) ------------
kopf "2. Besitzer von bin/ und .env"
stat -c '  %U:%G %a  %n' "$REPO" "$REPO/bin" "$REPO/.env" 2>/dev/null || info "bin/ oder .env nicht gefunden"
DIENST="$(systemctl show -p User --value pdh 2>/dev/null)"
if [ -n "$DIENST" ] && [ -d "$REPO/bin" ]; then
  if [ "$(stat -c %U "$REPO/bin")" = "$(stat -c %U "$REPO")" ]; then ok "bin/ gehört dem Besitzer des Ordners"; else offen "bin/ gehört $(stat -c %U "$REPO/bin"), der Ordner $(stat -c %U "$REPO") – Update bricht sonst ab. Abhilfe: sudo chown -R $(stat -c %U:%G "$REPO") $REPO/bin"; fi
  if [ -f "$REPO/.env" ] && [ "$(stat -c %U "$REPO/.env")" != "$(stat -c %U "$REPO")" ]; then offen ".env gehört $(stat -c %U "$REPO/.env"). Abhilfe: sudo chown $(stat -c %U:%G "$REPO") $REPO/.env"; fi
fi

# --- 3. osslsigncode (Bildschirmschoner-Signatur) ------------------------------
kopf "3. osslsigncode (Signatur des Bildschirmschoners)"
if command -v osslsigncode >/dev/null 2>&1; then
  ok "installiert"
elif [ "$AUSFUEHREN" = 1 ]; then
  info "installiere ..."
  if apt-get update -qq && apt-get install -y osslsigncode >/dev/null; then ok "installiert"; else offen "Installation fehlgeschlagen"; fi
else
  offen "fehlt – installieren mit: sudo apt-get update && sudo apt-get install -y osslsigncode"
fi

# --- 4. nginx: WebSockets für Terminal, Grafana, Code-Editor, n8n, pgAdmin ----------
kopf "4. nginx-WebSockets (Linux-Terminal, Grafana live)"
if ! command -v nginx >/dev/null 2>&1; then
  info "kein nginx auf diesem Server – nichts zu tun"
else
  if nginx -T 2>/dev/null | grep -qE 'location \^~ /services/'; then
    ok "Block für /services/ vorhanden"
  elif nginx -T 2>/dev/null | grep -A12 -E 'proxy_pass[[:space:]]+https?://[^;[:space:]]*:8090' | grep -q 'proxy_set_header Upgrade'; then
    ok "Der Block zum PDH reicht WebSockets schon durch (Upgrade-Kopfzeile gesetzt) – nichts zu tun"
  elif [ "$AUSFUEHREN" = 1 ]; then
    info "trage ein (mit Sicherung und nginx -t) ..."
    if bash "$REPO/scripts/configure-pdh-nginx-websockets.sh" --paths "code n8n pgadmin grafana services"; then ok "eingetragen"; else offen "nginx-Skript endete mit Fehler (nichts geändert) – siehe Ausgabe oben"; fi
  else
    offen "fehlt – ausführen mit: sudo bash $REPO/scripts/configure-pdh-nginx-websockets.sh --paths \"code n8n pgadmin grafana services\""
  fi
fi

# --- 5. Update-Agent mit eigener Datei -------------------------------------------
kopf "5. Update-Agent (eigene Datei /etc/pdh/update-agent.env)"
if systemctl show -p Environment --value pdh-update-agent 2>/dev/null | grep -q 'PDH_UPDATE_AGENT_ENV='; then
  ok "Agent liest /etc/pdh/update-agent.env"
else
  offen "Agent läuft noch ohne eigene Datei"
  if [ "$AGENT" = 1 ]; then
    PARTNER="$(pdh-ha status 2>/dev/null | grep -cE '^\s+[a-z0-9-]+ \(Server\):' || true)"
    if [ "$ROLLE" = "aktiv" ] && [ "${PARTNER:-0}" -gt 0 ]; then
      info "Dies ist der AKTIVE Server – am Testverbund zuerst den passiven nehmen. Abbruch dieses Schritts."
    else
      info "starte install-update-agent.sh (pdh wird neu gestartet) ..."
      if bash "$REPO/install-update-agent.sh"; then ok "erledigt"; else offen "install-update-agent.sh endete mit Fehler"; fi
    fi
  else
    info "ausführen (startet pdh neu!): sudo bash $0 --agent   oder   cd $REPO && sudo ./install-update-agent.sh"
    info "Reihenfolge im Verbund: erst der passive, dann der aktive Server; beide müssen vorher 0.82.263 oder neuer haben."
  fi
fi

# --- 6. Hinweise, die nur du entscheiden kannst ----------------------------------
kopf "6. Zum Merken"
info "Wandbildschirme: Seit 0.82.264 brauchen sie Anmeldung, ein gekoppeltes Terminal, ein freigegebenes Kartennetz"
info "  oder den Rückfall (Verwaltung > Server > Security > Leitstand). Kommen sie über IPv6, gelten sie als 'außen'."
info "Schoner-PC (auf dem Windows-Rechner, PowerShell): Tailscale installieren und anmelden ODER in C:\\Windows\\System32\\drivers\\etc\\hosts"
info "  die Zeile  10.10.0.202 pdh.strobl-home.net  eintragen und im Schoner 'intern' wählen."
info "10.10.0.202: vor dem Update immer erst 'Jetzt sichern' in der Datensicherung."

printf '\n%s\n' "Ergebnis: $OFFEN offene Punkte."
[ "$OFFEN" -eq 0 ]
