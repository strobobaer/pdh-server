-- 459_system_role_rights.up.sql
-- Die Migrationen 444, 448 und 452 haben ihre Rechte „allen Rollen“ gegeben – auch den beiden eingebauten
-- Systemrollen. „bildschirmschoner“ hat nie Rechte (261, 315); „terminal“ hat nur die Rechte für die Arbeit am
-- Terminal. Eigene Messenger-Kanäle koppeln und die eigene Startseite wählen gehören zu Personen, nicht zu einem
-- gemeinsam benutzten Terminal. Wiederholbar.
DELETE FROM role_permissions
 WHERE role_id IN (SELECT id FROM roles WHERE key IN ('bildschirmschoner', 'terminal'))
   AND permission_id IN (SELECT id FROM permissions WHERE key IN ('messenger.use', 'messenger.report', 'profile.start_choice'));
