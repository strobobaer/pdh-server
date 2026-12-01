-- 240_material_terminal.up.sql
--
-- Material buchen (0.82.97, Entwurf 2026-11-30-vorlagen-buchung 4.3, Entscheidung des Anwenders
-- vom 01.12.2026): am Anlagenterminal gilt das Recht des Terminals, als Buchender steht die Person
-- mit der Karte. Nur hinzufügend; ältere Server ignorieren Spalte und Recht.
--
-- role_permissions: die eingebaute Rolle „terminal“ bekommt inventory.book (wie ihre übrigen Rechte
--   ohne Abteilung = Vorlage; der Betreiber begrenzt sie wie die anderen auf eine Abteilung).
-- terminal_settings.fn_material: Funktionsschalter „Material buchen“ je Terminal, Grundwert aus
--   (nur in PDH einstellbar, wie fn_zeiterfassung).

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key = 'terminal' AND p.key = 'inventory.book'
ON CONFLICT DO NOTHING;

ALTER TABLE terminal_settings
    ADD COLUMN IF NOT EXISTS fn_material BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS fn_material_at TIMESTAMPTZ;
