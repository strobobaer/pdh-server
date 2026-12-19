-- Rechte-Hierarchie (Entwurf 2026-12-19, Frage 10c): Der Bereichsadministrator „KI-Zugang“ (mcp.admin)
-- schließt „Fremddatenbanken lesen“ (mcp.read_external) nicht mehr ein, weil die Daten an den KI-Anbieter
-- gehen. Damit niemand etwas verliert, bekommt jede Rolle und jede Person, die mcp.admin ausdrücklich hat,
-- mcp.read_external jetzt ausdrücklich – mit derselben Abteilung. Wiederholbar (ON CONFLICT DO NOTHING).
-- Ein vorhandener Eintrag der Person (auch ein Verbot) bleibt unverändert.

-- Wer mcp.admin ausdrücklich verboten bekam, bekäme über die Rollen-Erlaubnis unten mcp.read_external neu. Darum
-- zuerst (vor der Rollen-Anweisung): ein ausdrückliches Verbot für Personen, deren Rolle mcp.admin hat, mcp.read_external
-- aber noch NICHT ausdrücklich (Migration 239 gab es allen Rollen mit system.manage_roles – wer es heute über die
-- Rolle hat, behält es) und die noch keinen eigenen Eintrag dafür haben (Verbote bleiben Verbote).
INSERT INTO user_permissions (user_id, permission_id, granted, department_id, updated_at)
SELECT up.user_id, ext.id, false, up.department_id, NOW()
  FROM user_permissions up
  JOIN permissions adm ON adm.id = up.permission_id AND adm.key = 'mcp.admin' AND NOT up.granted
  JOIN users u ON u.id = up.user_id
  JOIN roles ro ON ro.key = u.role
  JOIN role_permissions rpa ON rpa.role_id = ro.id AND rpa.permission_id = adm.id
  JOIN permissions ext ON ext.key = 'mcp.read_external'
 WHERE NOT EXISTS (SELECT 1 FROM role_permissions rpe WHERE rpe.role_id = ro.id AND rpe.permission_id = ext.id)
ON CONFLICT DO NOTHING;
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, ext.id, rp.department_id
  FROM role_permissions rp
  JOIN permissions adm ON adm.id = rp.permission_id AND adm.key = 'mcp.admin'
  JOIN permissions ext ON ext.key = 'mcp.read_external'
ON CONFLICT DO NOTHING;

INSERT INTO user_permissions (user_id, permission_id, granted, department_id, updated_at)
SELECT up.user_id, ext.id, true, up.department_id, NOW()
  FROM user_permissions up
  JOIN permissions adm ON adm.id = up.permission_id AND adm.key = 'mcp.admin' AND up.granted
  JOIN permissions ext ON ext.key = 'mcp.read_external'
ON CONFLICT DO NOTHING;
