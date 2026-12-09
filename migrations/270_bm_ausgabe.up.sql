-- 270_bm_ausgabe.up.sql
-- Betriebsmittelausgabe (0.82.136, Entwurf 2026-12-09-betriebsmittelausgabe): Handschuhe, Schürzen,
-- Spachteln … an Mitarbeiter ausgeben. Nur hinzufügend; ältere Server ignorieren Spalten, Tabellen
-- und Rechte.
--
-- Teil 1  Ausgabestelle (storage_nodes.issue_point), „Rücknahme“ am Teil (spare_parts.returnable),
--         Ausgabe und Rückgabe mit Person, Kostenstelle oder Anlage und Kosten (bm_issues).
-- Teil 2  Terminal-Lager mit Mindest- und Höchstbestand (storage_part_levels, bm_stores,
--         terminal_settings.fn_bm/bm_node_id).
-- Teil 3  Bestellung als Umbuchungsauftrag mit Freigabe und Reservierung (bm_orders, bm_order_items).
--
-- Rechte (Kategorie „Betriebsmittelausgabe“, mit Abteilungsebene wie die Rechte, aus denen sie
-- hervorgehen – niemand wird ausgesperrt):
--   bm.issue    ausgeben, zurücknehmen, Zu- und Abgang an Ausgabestellen   ← inventory.book (und Terminal)
--   bm.order    bestellen                                                  ← inventory.view (und Terminal)
--   bm.approve  Bestellungen freigeben und stornieren                      ← inventory.edit
--   bm.admin    Ausgabestellen, Terminal-Lager, Min/Max, endgültig löschen ← inventory.admin

INSERT INTO permissions (key, label, category) VALUES
    ('bm.issue',   'Betriebsmittel ausgeben und zurücknehmen (auch Zu- und Abgang an Ausgabestellen)', 'Betriebsmittelausgabe'),
    ('bm.order',   'Betriebsmittel bestellen (Terminal-Lager auffüllen)', 'Betriebsmittelausgabe'),
    ('bm.approve', 'Betriebsmittel-Bestellungen freigeben und stornieren', 'Betriebsmittelausgabe'),
    ('bm.admin',   'Betriebsmittelausgabe verwalten (Ausgabestellen, Terminal-Lager, Mindest- und Höchstbestand; endgültig löschen; schließt alle Rechte des Bereichs ein)', 'Betriebsmittelausgabe')
ON CONFLICT (key) DO NOTHING;

-- Rollen: wer das Ausgangsrecht in einer Abteilung (oder überall) hat, bekommt das neue dort.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id
  JOIN permissions p ON (o.key, p.key) IN (
        ('inventory.book',  'bm.issue'),
        ('inventory.view',  'bm.order'),
        ('inventory.edit',  'bm.approve'),
        ('inventory.admin', 'bm.admin'))
ON CONFLICT DO NOTHING;

-- Die eingebaute Rolle „terminal“: ausgeben und bestellen (der Schalter am Terminal begrenzt es).
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'terminal' AND p.key IN ('bm.issue', 'bm.order')
ON CONFLICT DO NOTHING;

-- Einzelrechte je Benutzer genauso – auch ausdrückliche Einzelverbote (granted = false), damit
-- niemand durch die neuen Rechte mehr darf als vorher.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT up.user_id, p.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions o ON o.id = up.permission_id
  JOIN permissions p ON (o.key, p.key) IN (
        ('inventory.book',  'bm.issue'),
        ('inventory.view',  'bm.order'),
        ('inventory.edit',  'bm.approve'),
        ('inventory.admin', 'bm.admin'))
ON CONFLICT DO NOTHING;

-- ── Teil 1: Ausgabestellen, Rücknahme-Artikel, Ausgaben ──────────────────────────────────────

ALTER TABLE storage_nodes ADD COLUMN IF NOT EXISTS issue_point BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE spare_parts   ADD COLUMN IF NOT EXISTS returnable  BOOLEAN NOT NULL DEFAULT false;

-- Je Ausgabe oder Rückgabe eine Zeile, in derselben Transaktion wie die Lagerbewegung.
-- cost: Menge × Teilepreis zum Zeitpunkt der Ausgabe (Rückgabe: negativ).
CREATE TABLE IF NOT EXISTS bm_issues (
    id                UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    movement_id       UUID NOT NULL REFERENCES stock_movements(id) ON DELETE CASCADE,
    kind              TEXT NOT NULL CHECK (kind IN ('issue', 'return')),
    part_id           UUID NOT NULL REFERENCES spare_parts(id) ON DELETE CASCADE,
    storage_node_id   UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE CASCADE,
    person_id         UUID NOT NULL REFERENCES users(id),
    cost_center_id    UUID REFERENCES cost_centers(id) ON DELETE SET NULL,
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    qty               NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    unit_price        NUMERIC(10,2) NOT NULL DEFAULT 0,
    cost              NUMERIC(14,2) NOT NULL DEFAULT 0,
    created_by        UUID NOT NULL REFERENCES users(id),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT bm_issues_one_movement UNIQUE (movement_id)
);
CREATE INDEX IF NOT EXISTS idx_bm_issues_person ON bm_issues (person_id, part_id);
CREATE INDEX IF NOT EXISTS idx_bm_issues_node   ON bm_issues (storage_node_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bm_issues_time   ON bm_issues (created_at DESC);

-- ── Teil 2: Terminal-Lager, Mindest- und Höchstbestand ───────────────────────────────────────

-- Mindest- und Höchstbestand je Artikel und Lagerort (Min/Max-Automatik).
CREATE TABLE IF NOT EXISTS storage_part_levels (
    part_id         UUID NOT NULL REFERENCES spare_parts(id) ON DELETE CASCADE,
    storage_node_id UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE CASCADE,
    min_qty         NUMERIC(12,3) NOT NULL CHECK (min_qty >= 0),
    max_qty         NUMERIC(12,3) NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (part_id, storage_node_id),
    CONSTRAINT storage_part_levels_order CHECK (max_qty >= min_qty AND max_qty > 0)
);

-- Eigenschaften eines Terminal-Lagers: Bezugs-Ausgabestelle (Zentrallager), Schalter „Freigabe nötig“
-- und die Anlage, deren Verantwortlicher die Nachricht bekommt.
CREATE TABLE IF NOT EXISTS bm_stores (
    storage_node_id   UUID PRIMARY KEY REFERENCES storage_nodes(id) ON DELETE CASCADE,
    source_node_id    UUID REFERENCES storage_nodes(id) ON DELETE SET NULL,
    approval_required BOOLEAN NOT NULL DEFAULT true,
    infrastructure_id UUID REFERENCES infrastructure(id) ON DELETE SET NULL,
    -- true: der Lagerort wurde erst durch das Terminal-Lager zur Ausgabestelle (beim Aufheben zurücknehmen)
    made_issue_point  BOOLEAN NOT NULL DEFAULT false,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Terminalfunktion „Betriebsmittel-Lager“ (nur in PDH einstellbar, Grundwert aus) und das
-- Terminal-Lager des Terminals.
ALTER TABLE terminal_settings
    ADD COLUMN IF NOT EXISTS fn_bm BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS fn_bm_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS bm_node_id UUID REFERENCES storage_nodes(id) ON DELETE SET NULL;

-- ── Teil 3: Bestellung als Umbuchungsauftrag ─────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS bm_orders (
    id               UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    source_node_id   UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE CASCADE,
    target_node_id   UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE CASCADE,
    status           TEXT NOT NULL CHECK (status IN ('pending', 'released', 'booked', 'cancelled')),
    origin           TEXT NOT NULL CHECK (origin IN ('terminal', 'manual', 'auto')),
    note             TEXT NOT NULL DEFAULT '',
    requested_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    approved_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    approved_at      TIMESTAMPTZ,
    closed_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    closed_at        TIMESTAMPTZ,
    transfer_id      UUID,
    CONSTRAINT bm_orders_nodes CHECK (source_node_id <> target_node_id)
);
CREATE INDEX IF NOT EXISTS idx_bm_orders_open ON bm_orders (status, created_at DESC) WHERE status IN ('pending', 'released');
CREATE INDEX IF NOT EXISTS idx_bm_orders_target ON bm_orders (target_node_id, created_at DESC);

-- Positionen. reserved_qty: so viel ist im Quell-Lager reserviert (aus dem freien Bestand genommen).
-- is_open/is_auto/target_node_id stehen hier mit, damit die Datenbank selbst verhindert, dass es zu einem
-- Artikel und Lager zwei offene Automatik-Aufträge gibt (auch bei zwei gleichzeitigen Läufen).
CREATE TABLE IF NOT EXISTS bm_order_items (
    id              UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    order_id        UUID NOT NULL REFERENCES bm_orders(id) ON DELETE CASCADE,
    part_id         UUID NOT NULL REFERENCES spare_parts(id) ON DELETE CASCADE,
    qty             NUMERIC(12,3) NOT NULL CHECK (qty > 0),
    reserved_qty    NUMERIC(12,3) NOT NULL DEFAULT 0 CHECK (reserved_qty >= 0),
    target_node_id  UUID NOT NULL REFERENCES storage_nodes(id) ON DELETE CASCADE,
    is_auto         BOOLEAN NOT NULL DEFAULT false,
    is_open         BOOLEAN NOT NULL DEFAULT true,
    UNIQUE (order_id, part_id)
);
CREATE INDEX IF NOT EXISTS idx_bm_order_items_part ON bm_order_items (part_id, target_node_id) WHERE is_open;
CREATE UNIQUE INDEX IF NOT EXISTS uq_bm_order_items_auto_open ON bm_order_items (part_id, target_node_id) WHERE is_auto AND is_open;
