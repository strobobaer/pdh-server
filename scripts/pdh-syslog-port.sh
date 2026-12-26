#!/usr/bin/env bash
# Erlaubt dem Dienst pdh (läuft als Benutzer pdh, nicht root), Ports unter 1024 zu öffnen – gebraucht für den
# Empfang der Geräte-Meldungen auf Port 514 (Syslog, standardmäßig aus). Nur dieses eine Recht, nur für diesen
# Dienst, als Zusatzdatei; pdh.service bleibt unverändert. Wirkt beim nächsten Start von pdh.
#   sudo bash scripts/pdh-syslog-port.sh [Ordner der Dienstdateien]
set -euo pipefail

unit_dir="${1:-/etc/systemd/system}"
[[ -f "$unit_dir/pdh.service" ]] || exit 0

dropin="$unit_dir/pdh.service.d"
file="$dropin/40-pdh-syslog.conf"
content='[Service]
# Geräte-Meldungen (Syslog) auf Port 514 empfangen
AmbientCapabilities=CAP_NET_BIND_SERVICE'
if [[ -f "$file" && "$(cat "$file")" == "$content" ]]; then
    exit 0
fi
mkdir -p "$dropin"
printf '%s\n' "$content" >"$file"
chmod 0644 "$file"
if [[ "$unit_dir" == /etc/systemd/system ]]; then
    systemctl daemon-reload
fi
