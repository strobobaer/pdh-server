-- Bereich „Design“ (Gemeinsamer Designer, Paket 0, 0.82.333): eigener Bereich der Seitenleiste mit Anzeigerecht und
-- fünf Rechten mit Abteilungsebene sowie dem Recht „Globale Dashboards freigeben“.
--
-- Neue Rechte (Kategorie „Design“):
--   design.view              Vorlagen und Dokumente der Bibliothek lesen, Vorschau
--   design.edit              gestalten, speichern (Entwurf), Bausteine, Import
--   design.release           prüfen und freigeben
--   design.delete            in den Papierkorb legen, archivieren (nicht endgültig)
--   design.admin             alles im Bereich, endgültig löschen, globale Kopf-/Fußvorlage, Einstellungen
--   design.dashboards_global globale Dashboards (ohne Abteilung) für Bilder freigeben
--   bereich.design           Bereich „Design“ in der Seitenleiste anzeigen (blendet nur aus, sperrt nichts)
--
-- Abbildung der bisherigen Rechte 1:1 (niemand wird ausgesperrt, niemand bekommt mehr als vorher), mit derselben
-- Abteilungsebene, denselben Erlaubnissen und Verboten – Vorbild Migration 416:
--   forms.create, forms.slides, forms.labels -> design.edit + design.view
--   forms.release                            -> design.release + design.view
--   forms.admin                              -> design.admin + design.delete
--   Rolle admin                              -> alle design.* (überall; die Stammabteilung gilt zur Laufzeit)
-- forms.view, forms.print und die Rechte ms.* bleiben unverändert und eigenständig. Die alten Zeilen bleiben stehen
-- (die alten Editoren prüfen sie bis zur Abschaltung weiter). Das Anzeigerecht bekommen Rollen und Personen, die
-- design.* erhalten. Wiederholbar: nur Zeilen, die es noch nicht gibt.

INSERT INTO permissions (key, label, category) VALUES
    ('design.view',              'Design: Vorlagen und Dokumente lesen, Vorschau',                     'Design'),
    ('design.edit',              'Design: gestalten und speichern (Entwurf), Bausteine, Import',        'Design'),
    ('design.release',           'Design: prüfen und freigeben',                                       'Design'),
    ('design.delete',            'Design: löschen (Papierkorb) und archivieren',                       'Design'),
    ('design.admin',             'Design: Administrator (endgültig löschen, Kopf-/Fußvorlage, Einstellungen)', 'Design'),
    ('design.dashboards_global', 'Globale Dashboards für Bilder freigeben',                            'Design'),
    ('bereich.design',           'Bereich Design anzeigen',                                            'Bereiche (nur Anzeige)')
ON CONFLICT (key) DO NOTHING;

-- Rollen: jede Zeile des alten Rechts (je Abteilungsebene) wird übernommen.
-- Eine Rolle hat je Recht genau eine Zeile (Schlüssel role_id + permission_id). Kommt dasselbe neue Recht aus mehreren alten
-- Rechten, gewinnt die weiteste Abteilungsebene (überall vor Abteilung), damit niemand weniger bekommt als vorher.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT ON (rp.role_id, pn.id) rp.role_id, pn.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions po ON po.id = rp.permission_id
  JOIN (VALUES ('forms.create', 'design.edit'), ('forms.create', 'design.view'),
               ('forms.slides', 'design.edit'), ('forms.slides', 'design.view'),
               ('forms.labels', 'design.edit'), ('forms.labels', 'design.view'),
               ('forms.release', 'design.release'), ('forms.release', 'design.view'),
               ('forms.admin', 'design.admin'), ('forms.admin', 'design.delete')) AS m(old_key, new_key) ON m.old_key = po.key
  JOIN permissions pn ON pn.key = m.new_key
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = rp.role_id AND x.permission_id = pn.id)
 ORDER BY rp.role_id, pn.id, (rp.department_id IS NOT NULL)
ON CONFLICT DO NOTHING;

-- Einzelrechte: Erlaubnis und Verbot mit derselben Abteilungsebene. Ein Verbot von forms.create oder forms.release gilt
-- für design.edit bzw. design.release, aber nicht für das Lesen (design.view): sonst verlöre jemand das Lesen, der es über
-- ein anderes Recht ausdrücklich hat. Je Recht gilt ein Verbot vor einer Erlaubnis, dann die weiteste Abteilungsebene.
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (up.user_id, pn.id) up.user_id, pn.id, up.granted, up.department_id
  FROM user_permissions up
  JOIN permissions po ON po.id = up.permission_id
  JOIN (VALUES ('forms.create', 'design.edit'), ('forms.create', 'design.view'),
               ('forms.slides', 'design.edit'), ('forms.slides', 'design.view'),
               ('forms.labels', 'design.edit'), ('forms.labels', 'design.view'),
               ('forms.release', 'design.release'), ('forms.release', 'design.view'),
               ('forms.admin', 'design.admin'), ('forms.admin', 'design.delete')) AS m(old_key, new_key) ON m.old_key = po.key
  JOIN permissions pn ON pn.key = m.new_key
 WHERE NOT EXISTS (SELECT 1 FROM user_permissions x WHERE x.user_id = up.user_id AND x.permission_id = pn.id)
   AND (up.granted OR pn.key <> 'design.view')
 ORDER BY up.user_id, pn.id, up.granted, (up.department_id IS NOT NULL)
ON CONFLICT DO NOTHING;

-- Rolle Administrator: alle Rechte des Bereichs, überall.
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT r.id, p.id, NULL::uuid
  FROM roles r CROSS JOIN permissions p
 WHERE r.key = 'admin'
   AND p.key IN ('design.view', 'design.edit', 'design.release', 'design.delete', 'design.admin', 'design.dashboards_global', 'bereich.design')
   AND NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = r.id AND x.permission_id = p.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;

-- Anzeigerecht: Rollen und Personen mit einem Recht des Bereichs sehen ihn (überall; blendet nur aus).
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT DISTINCT rp.role_id, pb.id, NULL::uuid
  FROM role_permissions rp
  JOIN permissions pd ON pd.id = rp.permission_id AND pd.key LIKE 'design.%'
  JOIN permissions pb ON pb.key = 'bereich.design'
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions x WHERE x.role_id = rp.role_id AND x.permission_id = pb.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT up.user_id, pb.id, TRUE, NULL::uuid
  FROM user_permissions up
  JOIN permissions pd ON pd.id = up.permission_id AND pd.key LIKE 'design.%' AND up.granted
  JOIN permissions pb ON pb.key = 'bereich.design'
 WHERE NOT EXISTS (SELECT 1 FROM user_permissions x WHERE x.user_id = up.user_id AND x.permission_id = pb.id AND x.department_id IS NULL)
ON CONFLICT DO NOTHING;
