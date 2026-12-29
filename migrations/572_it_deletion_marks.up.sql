-- IT-Assets zum Löschen vormerken (Entwurf 2026-12-29-it-assets-loeschen, Abschnitt 7). Eigene Tabelle statt deletion_requests:
-- Vormerkungen der übrigen Stammdaten – auch alte – kann der Tageslauf so nie erreichen. Wiederholbar.
CREATE TABLE IF NOT EXISTS it_deletion_marks (
    id             UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    asset_id       UUID NOT NULL UNIQUE REFERENCES it_assets(id) ON DELETE CASCADE,
    due_on         DATE NOT NULL,
    reason         TEXT NOT NULL CHECK (reason <> ''),
    prev_status    TEXT NOT NULL,                 -- Status vor dem Vormerken, „Aufheben“ stellt ihn wieder her
    marked_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    marked_name    TEXT NOT NULL DEFAULT '',
    marked_role    TEXT NOT NULL DEFAULT '',      -- wirksame Rolle beim Vormerken (ohne zweiten Faktor beschränkt)
    marked_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    confirmed      JSONB NOT NULL DEFAULT '{}',   -- bestätigte Vorgänge: Art:Kennung → Ergebnis
    told7_on       DATE,                          -- Bescheid 7 Tage vorher
    told1_on       DATE,                          -- Bescheid 1 Tag vorher; ohne ihn wird nicht gelöscht
    needs_confirm  BOOLEAN NOT NULL DEFAULT false,
    hold           TEXT NOT NULL DEFAULT '',      -- warum zuletzt nicht gelöscht wurde (einmal gemeldet)
    last_try       DATE                           -- höchstens ein Versuch am Tag
);
CREATE INDEX IF NOT EXISTS idx_it_deletion_marks_due ON it_deletion_marks (due_on) WHERE NOT needs_confirm;
