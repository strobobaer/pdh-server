-- 238_work_board_move.up.sql
-- Vorgänge-Board per Ziehen (0.82.93): Wer das Recht work.board_move hat, verschiebt
-- Tickets, Störungen, Aufgaben und Wartungen auf dem Board ohne Abfrage in eine andere
-- Spalte oder nach „Erledigt“ – auch mehrere auf einmal. Ohne das Recht verschiebt man
-- nur eigene Vorgänge, und zwar über den Fertigstellen-Assistenten (Zeit, Mitwirkende,
-- Text, beim Abschluss Material).
--
-- Das Recht bekommen die Rollen Administrator und Manager (Entscheidung des Anwenders
-- vom 30.11.2026). Das Verschieben ist neu – niemand verliert etwas, weitere Rollen
-- schaltet der Administrator frei. Nur hinzufügend.

INSERT INTO permissions (key, label, category) VALUES
    ('work.board_move', 'Vorgänge auf dem Board ohne Abfrage verschieben (auch mehrere)', 'Vorgänge')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
WHERE r.key IN ('admin', 'manager') AND p.key = 'work.board_move'
ON CONFLICT DO NOTHING;
