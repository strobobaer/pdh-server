# pdh-ha als Container: Zeuge (Standardziel) und Knoten im Testlabor (Ziel lab).
# Build-Kontext ist die Repo-Wurzel:
#   docker build -f deploy/ha-witness/Dockerfile --build-arg COMMIT=$(git rev-parse HEAD) .
FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
# alle eigenen Pakete von pdh-ha (go list -deps ./cmd/pdh-ha; TestDockerfileCopiesAllPdhHaPackages)
COPY internal/ha ./internal/ha
COPY internal/hostnet ./internal/hostnet
COPY internal/inet ./internal/inet
COPY internal/core/sysload ./internal/core/sysload
COPY internal/core/listenport ./internal/core/listenport
COPY internal/core/sshnode ./internal/core/sshnode
COPY internal/core/vaultnode ./internal/core/vaultnode
COPY pkg/datakey ./pkg/datakey
COPY cmd/pdh-ha ./cmd/pdh-ha
COPY VERSION ./
ARG VERSION=""
ARG COMMIT=""
RUN v="${VERSION:-$(tr -d '[:space:]' < VERSION)}" \
    && CGO_ENABLED=0 go build -buildvcs=false -trimpath \
       -ldflags "-s -w -X main.version=${v} -X main.commit=${COMMIT}" \
       -o /out/pdh-ha ./cmd/pdh-ha

FROM debian:bookworm-slim AS base
LABEL org.opencontainers.image.licenses="AGPL-3.0-or-later"
RUN apt-get update \
    && apt-get install -y --no-install-recommends iputils-ping \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/pdh-ha /usr/local/bin/pdh-ha
COPY deploy/ha-witness/entrypoint.sh /usr/local/bin/pdh-ha-entrypoint
# Lizenz (AGPL-3.0-or-later), Ausnahme für Ausgaben und Lizenzen der Fremdbestandteile
COPY LICENSE COPYING.md LICENSE-EXCEPTION.md THIRD_PARTY_LICENSES.md /usr/share/licenses/pdh/
COPY third_party/notices /usr/share/licenses/pdh/notices
# Windows-Checkout (CRLF) darf den Start nicht verhindern
RUN sed -i 's/\r$//' /usr/local/bin/pdh-ha-entrypoint \
    && chmod 0755 /usr/local/bin/pdh-ha-entrypoint \
    && install -d -m 0700 /etc/pdh/ha \
    && install -d -m 0700 /var/lib/pdh-ha
VOLUME ["/etc/pdh/ha", "/var/lib/pdh-ha"]
EXPOSE 7480/tcp
ENTRYPOINT ["/usr/local/bin/pdh-ha-entrypoint"]

# Testlabor: zusätzlich curl für Handbefehle über den Socket (Rollentausch)
FROM base AS lab
RUN apt-get update \
    && apt-get install -y --no-install-recommends curl \
    && rm -rf /var/lib/apt/lists/*

# Testlabor mit PostgreSQL (Ubuntu wie in der Produktion); pdh als Platzhalter.
# iproute2 und iputils-arping für die mitwandernde Adresse (wie in der
# Produktion; nicht das Paket arping – das hat andere Schalter)
FROM ubuntu:26.04 AS lab-pg
LABEL org.opencontainers.image.licenses="AGPL-3.0-or-later"
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
       postgresql postgresql-contrib iputils-ping iputils-arping iproute2 curl ca-certificates socat rsync \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/pdh-ha /usr/local/bin/pdh-ha
COPY deploy/ha-lab/pdh-dummy.sh /usr/local/bin/pdh-dummy
COPY deploy/ha-lab/nc-dummy.sh /usr/local/bin/nc-dummy
COPY deploy/ha-lab/lab-agent.sh /usr/local/bin/lab-agent
COPY deploy/ha-lab/lab-pg-entrypoint.sh /usr/local/bin/pdh-ha-entrypoint
COPY VERSION /usr/local/share/pdh-lab/VERSION
COPY LICENSE COPYING.md LICENSE-EXCEPTION.md THIRD_PARTY_LICENSES.md /usr/share/licenses/pdh/
COPY third_party/notices /usr/share/licenses/pdh/notices
RUN sed -i 's/\r$//' /usr/local/bin/pdh-dummy /usr/local/bin/nc-dummy /usr/local/bin/lab-agent /usr/local/bin/pdh-ha-entrypoint \
    && chmod 0755 /usr/local/bin/pdh-dummy /usr/local/bin/nc-dummy /usr/local/bin/lab-agent /usr/local/bin/pdh-ha-entrypoint \
    && install -d -m 0700 /etc/pdh/ha /var/lib/pdh-ha \
    && install -d -m 0755 /var/lib/pdh-lab /opt/pdh-server /var/www
# Update im Verbund: Agent und pdh-Platzhalter (lab-agent, pdh-dummy), Stand
# je Takt aus der Datei, /health auf 8090. Nextcloud als Attrappe (wirkt nur mit
# occ im Programmordner und eingeschaltetem „Nextcloud mitnehmen“).
ENV PDH_HA_SERVICE_CMD=/usr/local/bin/pdh-dummy \
    PDH_HA_AGENT_CMD=/usr/local/bin/lab-agent \
    PDH_HA_NC_CMD=/usr/local/bin/nc-dummy \
    PDH_HA_COMMIT_FILE=/var/lib/pdh-lab/commit \
    PDH_SERVER_PORT=8090
EXPOSE 7480/tcp 5432/tcp
ENTRYPOINT ["/usr/local/bin/pdh-ha-entrypoint"]

# Standardziel (zuletzt): Zeuge
FROM base AS witness
