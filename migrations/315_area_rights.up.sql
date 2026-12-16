-- Bereichsrechte (0.82.184): je Bereich der Seitenleiste ein Recht zum Anzeigen. Nur
-- Ausblenden – Seiten und Schnittstellen bleiben durch ihre bisherigen Rechte geschützt.
-- „Start“ ist immer sichtbar und hat kein Recht. Alle vorhandenen Rollen bekommen alle
-- Rechte, damit niemand durch das Update Bereiche verliert. Ausnahme: die technische Rolle
-- „bildschirmschoner“ (nicht anmeldbar, ohne Menü, bewusst ohne Rollenrechte).
-- Vergeben wird nur beim ersten Anlegen: ein erneuter Lauf gibt Entzogenes nicht zurück.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM permissions WHERE key = 'bereich.vorgaenge') THEN
        RETURN;
    END IF;

    INSERT INTO permissions (key, label, category) VALUES
        ('bereich.vorgaenge',  'Bereich Vorgänge anzeigen',   'Bereiche (nur Anzeige)'),
        ('bereich.anlagen',    'Bereich Anlagen anzeigen',    'Bereiche (nur Anzeige)'),
        ('bereich.material',   'Bereich Material anzeigen',   'Bereiche (nur Anzeige)'),
        ('bereich.messmittel', 'Bereich Messmittel anzeigen', 'Bereiche (nur Anzeige)'),
        ('bereich.labor',      'Bereich Labor anzeigen',      'Bereiche (nur Anzeige)'),
        ('bereich.planung',    'Bereich Planung anzeigen',    'Bereiche (nur Anzeige)'),
        ('bereich.wissen',     'Bereich Wissen anzeigen',     'Bereiche (nur Anzeige)'),
        ('bereich.daten',      'Bereich Daten anzeigen',      'Bereiche (nur Anzeige)'),
        ('bereich.verwaltung', 'Bereich Verwaltung anzeigen', 'Bereiche (nur Anzeige)'),
        ('bereich.dienste',    'Bereich Dienste anzeigen',    'Bereiche (nur Anzeige)')
    ON CONFLICT (key) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT r.id, p.id, NULL
      FROM roles r CROSS JOIN permissions p
     WHERE p.key IN ('bereich.vorgaenge', 'bereich.anlagen', 'bereich.material', 'bereich.messmittel',
                     'bereich.labor', 'bereich.planung', 'bereich.wissen', 'bereich.daten',
                     'bereich.verwaltung', 'bereich.dienste')
       AND r.key <> 'bildschirmschoner'
    ON CONFLICT (role_id, permission_id) DO NOTHING;
END $$;
