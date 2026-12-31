#!/bin/bash
# Einheiten des Labor-Servers. /labor enthält die beiden Linux-Programme (pdh, pdh-update-agent).
set -e
useradd -r -m -d /opt/pdh pdh
mkdir -p /etc/pdh /opt/pdh/data
chown pdh /opt/pdh/data
cat >/etc/pdh/pdh.env <<'E'
PDH_SERVER_ENV=production
PDH_SERVER_PORT=8090
PDH_DATABASE_HOST=172.31.77.5
PDH_DATABASE_PORT=5432
PDH_DATABASE_USER=postgres
PDH_DATABASE_PASSWORD=labor
PDH_DATABASE_NAME=pdh
PDH_DATABASE_SSLMODE=disable
PDH_AUTH_JWTSECRET=labor-jwt-secret-0123456789abcdefghijklmnopqrstuv
PDH_SETTINGS_KEY=labor-settings-key-0123456789abcdefghijklmnopqrs
PDH_SKIP_UPDATE_BACKUP=1
PDH_UPDATE_AGENT_URL=http://127.0.0.1:8091
PDH_UPDATE_AGENT_TOKEN=labor-token-0123456789abcdefghijklmnop
E
cat >/etc/systemd/system/lab-route.service <<'E'
[Unit]
Description=Labor: alles ins Internet geht über die Firewall
Before=pdh.service pdh-update-agent.service
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/sbin/ip route replace default via 172.31.77.2
[Install]
WantedBy=multi-user.target
E
cat >/etc/systemd/system/pdh.service <<'E'
[Unit]
Description=PDH
After=lab-route.service lab-bin.service
[Service]
User=pdh
WorkingDirectory=/opt/pdh
EnvironmentFile=/etc/pdh/pdh.env
ExecStart=/usr/local/bin/pdh
Restart=always
RestartSec=2
[Install]
WantedBy=multi-user.target
E
cat >/etc/systemd/system/pdh-update-agent.service <<'E'
[Unit]
Description=PDH Update Agent
After=lab-route.service lab-bin.service
[Service]
Type=simple
EnvironmentFile=/etc/pdh/pdh.env
Environment=PDH_UPDATE_AGENT_ENV=/etc/pdh/pdh.env
Environment=PDH_UPDATE_LISTEN=127.0.0.1:8091
Environment=PDH_UPDATE_MODE=systemd
Environment=PDH_UPDATE_REPO_DIR=/opt/pdh
ExecStart=/usr/local/bin/pdh-update-agent
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ReadWritePaths=/opt/pdh /usr/local/bin /run
[Install]
WantedBy=multi-user.target
E
cat >/etc/systemd/system/lab-bin.service <<'E'
[Unit]
Description=Labor: Programme übernehmen
Before=pdh.service pdh-update-agent.service
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/bash -c 'install -m 755 /labor/pdh /labor/pdh-update-agent /usr/local/bin/'
[Install]
WantedBy=multi-user.target
E
cat >/etc/systemd/system/lab-mount.service <<'E'
[Unit]
Description=Labor: Einhängepunkte teilen wie auf einem echten Server (sonst fehlen Diensten ihre Zugangsdateien)
DefaultDependencies=no
Before=sysinit.target
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/mount --make-rshared /
[Install]
WantedBy=sysinit.target
E
systemctl enable lab-mount lab-route lab-bin pdh pdh-update-agent
[[ -n ${VERBUND:-} ]] || exit 0

# Verbund: Datenbank am Server selbst, dazu pdh-ha wie von scripts/install-pdh-ha.sh eingerichtet
groupadd -f --system pdh; install -d -m 700 /etc/pdh/ha; mkdir -p /opt/pdh/uploads; chown pdh:pdh /opt/pdh/uploads
sed -i 's/^PDH_DATABASE_HOST=.*/PDH_DATABASE_HOST=127.0.0.1/' /etc/pdh/pdh.env
cp /etc/pdh/pdh.env /opt/pdh/.env; chmod 600 /opt/pdh/.env /etc/pdh/pdh.env; chown pdh /opt/pdh/.env
sed -i 's#install -m 755 /labor/pdh /labor/pdh-update-agent#install -m 755 /labor/pdh /labor/pdh-update-agent /labor/pdh-ha#; s/^Before=.*/& pdh-ha.service/' /etc/systemd/system/lab-bin.service
cat >/etc/systemd/system/pdh-ha.service <<'E'
[Unit]
Description=PDH Ausfallschutz (pdh-ha)
After=network-online.target lab-bin.service
Wants=network-online.target
[Service]
Type=simple
Environment=PDH_REPO=/opt/pdh
ExecStart=/usr/local/bin/pdh-ha run
Restart=always
RestartSec=2
RuntimeDirectory=pdh-ha
RuntimeDirectoryMode=0750
RuntimeDirectoryPreserve=yes
StateDirectory=pdh-ha
[Install]
WantedBy=multi-user.target
E
systemctl enable pdh-ha
