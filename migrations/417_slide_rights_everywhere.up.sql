-- Folien des Infobildschirms: Das Recht „Folien gestalten“ (forms.slides) gilt nur überall, nie in einer Abteilung
-- (Entscheidung des Anwenders 18.12.2026). Rollen- und Einzelrechte, die bisher mit Abteilung vergeben waren
-- (Übernahme aus terminal.slides.edit, Migration 416), werden auf „überall“ gehoben.
-- Verbote bleiben Verbote: Gibt es für eine Person Erlaubnis und Verbot, gilt danach nur das Verbot.
-- Wiederholbar: nach dem ersten Lauf gibt es keine Zeilen mit Abteilung mehr.

-- Rollen: Gibt es das Recht schon überall, entfällt die Zeile mit Abteilung; sonst bleibt je Rolle genau eine
-- Zeile, die auf „überall“ gehoben wird.
DELETE FROM role_permissions rp
 USING permissions p
 WHERE p.id = rp.permission_id AND p.key = 'forms.slides'
   AND rp.department_id IS NOT NULL
   AND EXISTS (SELECT 1 FROM role_permissions x
                WHERE x.role_id = rp.role_id AND x.permission_id = rp.permission_id AND x.department_id IS NULL);

DELETE FROM role_permissions rp
 USING permissions p
 WHERE p.id = rp.permission_id AND p.key = 'forms.slides'
   AND rp.department_id IS NOT NULL
   AND rp.ctid <> (SELECT min(x.ctid) FROM role_permissions x
                    WHERE x.role_id = rp.role_id AND x.permission_id = rp.permission_id AND x.department_id IS NOT NULL);

UPDATE role_permissions rp
   SET department_id = NULL
  FROM permissions p
 WHERE p.id = rp.permission_id AND p.key = 'forms.slides' AND rp.department_id IS NOT NULL;

-- Einzelrechte: Ein Verbot (granted = false) einer Person schlägt jede Erlaubnis; die Erlaubnis entfällt dann.
DELETE FROM user_permissions up
 USING permissions p
 WHERE p.id = up.permission_id AND p.key = 'forms.slides'
   AND up.granted
   AND EXISTS (SELECT 1 FROM user_permissions x
                WHERE x.user_id = up.user_id AND x.permission_id = up.permission_id AND NOT x.granted)
   AND EXISTS (SELECT 1 FROM user_permissions y
                WHERE y.user_id = up.user_id AND y.permission_id = up.permission_id AND y.department_id IS NOT NULL);

DELETE FROM user_permissions up
 USING permissions p
 WHERE p.id = up.permission_id AND p.key = 'forms.slides'
   AND up.department_id IS NOT NULL
   AND EXISTS (SELECT 1 FROM user_permissions x
                WHERE x.user_id = up.user_id AND x.permission_id = up.permission_id
                  AND x.department_id IS NULL AND x.granted = up.granted);

DELETE FROM user_permissions up
 USING permissions p
 WHERE p.id = up.permission_id AND p.key = 'forms.slides'
   AND up.department_id IS NOT NULL
   AND up.ctid <> (SELECT min(x.ctid) FROM user_permissions x
                    WHERE x.user_id = up.user_id AND x.permission_id = up.permission_id
                      AND x.department_id IS NOT NULL AND x.granted = up.granted);

UPDATE user_permissions up
   SET department_id = NULL
  FROM permissions p
 WHERE p.id = up.permission_id AND p.key = 'forms.slides' AND up.department_id IS NOT NULL;
