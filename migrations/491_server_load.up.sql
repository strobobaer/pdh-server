-- 491_server_load.up.sql
-- Serverauslastung Stufe 1 (0.82.436, Entwurf 2026-12-26-serverauslastung-design.md): Messwerte je Server.
-- Je Wert eine Zeile (metric = „cpu“, „mem.pct“, „disk.pct:/“ …), damit Zwischenspeicher und Nextcloud
-- (Stufe 2) und Grafana (Stufe 3) ohne Umbau dazukommen. Keine id-Spalten: Schlüssel ist (Server, Wert, Zeit).
-- Nicht Teil des Änderungsverlaufs. Wiederholbar.

CREATE TABLE IF NOT EXISTS server_load_minute (
    node   text             NOT NULL,
    metric text             NOT NULL,
    at     timestamptz      NOT NULL,
    value  double precision NOT NULL,
    PRIMARY KEY (node, metric, at)
);
CREATE INDEX IF NOT EXISTS idx_server_load_minute_at ON server_load_minute (at);

CREATE TABLE IF NOT EXISTS server_load_hour (
    node   text             NOT NULL,
    metric text             NOT NULL,
    at     timestamptz      NOT NULL,
    avg    double precision NOT NULL,
    max    double precision NOT NULL,
    n      integer          NOT NULL,
    PRIMARY KEY (node, metric, at)
);
CREATE INDEX IF NOT EXISTS idx_server_load_hour_at ON server_load_hour (at);

-- Letzte Messung je Server (Jetzt-Werte mit Namen der Laufwerke und Dienste).
CREATE TABLE IF NOT EXISTS server_load_node (
    node   text        PRIMARY KEY,
    host   text        NOT NULL DEFAULT '',
    at     timestamptz NOT NULL,
    sample jsonb       NOT NULL
);

-- Stand der Warnungen, damit ein Neustart nicht erneut meldet.
CREATE TABLE IF NOT EXISTS server_load_alert (
    node      text        NOT NULL,
    key       text        NOT NULL,
    red_since timestamptz,
    ok_since  timestamptz,
    last_seen timestamptz NOT NULL,
    active    boolean     NOT NULL DEFAULT false,
    pending_body text,        -- noch zu verschickende Meldung
    pending_to   text[],      -- nur an diese (NULL = alle Berechtigten)
    pending_at   timestamptz,
    PRIMARY KEY (node, key)
);
