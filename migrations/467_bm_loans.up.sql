-- 467_bm_loans.up.sql
-- Rückgabedatum bei Betriebsmitteln (0.82.413, Entwurf 2026-12-25-rueckgabedatum). Nur hinzufügend.
--
-- Art am Teil: Rückgabeartikel (spare_parts.returnable, wie bisher „Rücknahme“), Hilfsmittel (Vorgabe)
-- oder Hilfsstoff (bm_consumable); beim Rückgabeartikel eine Leihdauer in Tagen (loan_days).
-- Eine Ausgabe eines Rückgabeartikels ist eine Leihe (Zeile in bm_loans zur Lagerbewegung): keine
-- Kosten bei der Ausgabe, dafür ein Rückgabedatum. Kosten entstehen erst bei Bruch oder Schwund
-- (bm_issues, kind = 'loss', ohne Lagerbewegung – der Bestand ist schon bei der Ausgabe abgegangen).
-- Alte Ausgaben haben keine Zeile in bm_loans und bleiben, wie sie gebucht sind.

ALTER TABLE spare_parts ADD COLUMN IF NOT EXISTS bm_consumable BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE spare_parts ADD COLUMN IF NOT EXISTS loan_days INTEGER;
ALTER TABLE spare_parts DROP CONSTRAINT IF EXISTS spare_parts_loan_days_chk;
ALTER TABLE spare_parts ADD CONSTRAINT spare_parts_loan_days_chk CHECK (loan_days IS NULL OR loan_days BETWEEN 1 AND 730);

-- verantwortliche Person der Ausgabestelle (leer: die Betriebsmittel-Administratoren)
ALTER TABLE storage_nodes ADD COLUMN IF NOT EXISTS bm_responsible_id UUID REFERENCES users(id) ON DELETE SET NULL;

-- Rückgabedatum je Ausgabe-Bewegung (bm_issues ist festgeschrieben, das Datum lässt sich verlängern)
CREATE TABLE IF NOT EXISTS bm_loans (
    movement_id  UUID PRIMARY KEY REFERENCES stock_movements(id) ON DELETE CASCADE,
    due_on       DATE,
    reminded_for DATE, -- Termin, zu dem die leihende Person erinnert wurde
    overdue_on   DATE, -- Tag der letzten Überfällig-Meldung (danach wöchentlich)
    extended_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    extended_at  TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_bm_loans_due ON bm_loans (due_on) WHERE due_on IS NOT NULL;

ALTER TABLE bm_issues ALTER COLUMN movement_id DROP NOT NULL;
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS loss_of UUID REFERENCES stock_movements(id); -- Ausgabe, auf die ausgebucht wird
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS loss_charged BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE bm_issues ADD COLUMN IF NOT EXISTS loss_note TEXT;
ALTER TABLE bm_issues DROP CONSTRAINT IF EXISTS bm_issues_kind_check;
ALTER TABLE bm_issues ADD CONSTRAINT bm_issues_kind_check CHECK (kind IN ('issue', 'return', 'loss'));
ALTER TABLE bm_issues DROP CONSTRAINT IF EXISTS bm_issues_loss_chk;
ALTER TABLE bm_issues ADD CONSTRAINT bm_issues_loss_chk CHECK (
    (kind = 'loss' AND movement_id IS NULL AND loss_of IS NOT NULL) OR
    (kind <> 'loss' AND movement_id IS NOT NULL AND loss_of IS NULL));
CREATE INDEX IF NOT EXISTS idx_bm_issues_loss_of ON bm_issues (loss_of) WHERE loss_of IS NOT NULL;
