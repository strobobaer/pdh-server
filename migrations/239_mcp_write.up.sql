-- 239_mcp_write.up.sql
-- KI-Zugang (MCP) mit schreibenden Werkzeugen (0.82.94, Entwurf
-- docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md): Zuordnungen und
-- Abgleich-Entwürfe anlegen und testen, Fremddatenbanken lesen, Vorlagen für den
-- Abgleich speichern, Feldsätze vorschlagen. Scharf schaltet immer ein Mensch im PDH.
--
-- Rechte: mcp.write und mcp.read_external bekommen die Rollen mit systemweiter
-- Rollenverwaltung (wie mcp.use). Die Werkzeuge sind neu – niemand verliert etwas.
-- Zugangsschlüssel bekommen eine Art (read | write); vorhandene bleiben „nur lesen“.
-- Nur hinzufügend.

INSERT INTO permissions (key, label, category) VALUES
    ('mcp.write', 'KI-Zugang (MCP): Zuordnungen und Abgleich-Entwürfe anlegen und testen', 'KI-Zugang'),
    ('mcp.read_external', 'KI-Zugang (MCP): Fremddatenbanken lesen – Daten gehen an den KI-Anbieter', 'KI-Zugang')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT DISTINCT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE p.key IN ('mcp.write', 'mcp.read_external') AND EXISTS (
    SELECT 1 FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id
    WHERE rp.role_id = r.id AND rp.department_id IS NULL AND o.key = 'system.manage_roles')
ON CONFLICT DO NOTHING;

-- Art des Zugangsschlüssels: nur lesen (Standard) oder lesen und schreiben.
ALTER TABLE mcp_tokens ADD COLUMN IF NOT EXISTS scope text NOT NULL DEFAULT 'read';
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'mcp_tokens_scope_check') THEN
        ALTER TABLE mcp_tokens ADD CONSTRAINT mcp_tokens_scope_check CHECK (scope IN ('read', 'write'));
    END IF;
END $$;

-- Protokoll der schreibenden Aufrufe und der Aufrufe an Fremddatenbanken (90 Tage).
-- args ohne Zellwerte; ok NULL = läuft noch, true = fertig, false = fehlgeschlagen.
-- request_id: einmalige Ausführung – je Person und Werkzeug gilt eine request_id nur einmal,
-- solange die Zeile aufbewahrt wird (auch nach einem Fehler oder unklarem Ausgang).
-- Derselbe erfolgreiche Auftrag innerhalb von 24 h liefert das erste Ergebnis (result)
-- zurück, ohne noch einmal zu schreiben.
CREATE TABLE IF NOT EXISTS mcp_calls (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    token_id   uuid REFERENCES mcp_tokens(id) ON DELETE SET NULL,
    user_id    uuid REFERENCES users(id) ON DELETE SET NULL,
    tool       varchar(80) NOT NULL,
    args       jsonb NOT NULL DEFAULT '{}'::jsonb,
    request_id varchar(120),
    ok         boolean,
    result_ref text NOT NULL DEFAULT '',
    result     text NOT NULL DEFAULT '',
    error      text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    done_at    timestamptz
);

CREATE INDEX IF NOT EXISTS idx_mcp_calls_created ON mcp_calls (created_at);
CREATE INDEX IF NOT EXISTS idx_mcp_calls_user ON mcp_calls (user_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_calls_request ON mcp_calls (user_id, tool, request_id)
    WHERE request_id IS NOT NULL;

-- Übertragbare Vorlagen für den Abgleich (ohne IDs; Anlagen als Pfad). Eine Vorlage
-- gehört zu ihrer Abteilung (NULL = für alle): wird die Abteilung gelöscht, geht die
-- Vorlage mit – sie darf nie ungefragt für alle sichtbar werden.
CREATE TABLE IF NOT EXISTS sync_templates (
    id            uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    name          varchar(120) NOT NULL,
    description   text NOT NULL DEFAULT '',
    department_id uuid REFERENCES departments(id) ON DELETE CASCADE,
    created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    version       int NOT NULL DEFAULT 1,
    payload       jsonb NOT NULL,
    source        varchar(20) NOT NULL DEFAULT 'ui'
);

CREATE INDEX IF NOT EXISTS idx_sync_templates_name ON sync_templates (lower(name));

-- Vorschläge des KI-Zugangs, die ein Mensch im PDH bestätigt (zuerst Feldsätze).
CREATE TABLE IF NOT EXISTS mcp_proposals (
    id         uuid PRIMARY KEY DEFAULT pdh_uuid_v7(),
    kind       varchar(20) NOT NULL CHECK (kind IN ('fieldset')),
    user_id    uuid REFERENCES users(id) ON DELETE CASCADE,
    payload    jsonb NOT NULL,
    summary    text NOT NULL DEFAULT '',
    link_ref   text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '7 days',
    applied_at timestamptz,
    applied_by uuid REFERENCES users(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_mcp_proposals_user ON mcp_proposals (user_id, created_at DESC);

-- Zu welchem Fremdsystem ein Feldsatz gehört (Verbindung oder Abgleich-Profil) und
-- unter welchem Namen es erscheint (z. B. „SAP PM“).
ALTER TABLE field_sets ADD COLUMN IF NOT EXISTS source_ref text;
ALTER TABLE field_sets ADD COLUMN IF NOT EXISTS source_label text;
