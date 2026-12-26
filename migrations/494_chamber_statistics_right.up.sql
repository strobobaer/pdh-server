-- Statistik Trockenkammern (0.82.440): neues Recht „Statistik Trockenkammern ansehen“.
-- Es bekommt, wer heute Anlagen ansieht (oder bearbeitet) UND Auswertungen sieht (statistics.view),
-- und zwar in der engeren der beiden Abteilungen samt Unterabteilungen; liegen sie getrennt, gar
-- nicht. Die Bereichsverwaltung der Anlagen (infrastructure.admin) schließt es ohne eigene Zeile ein.
-- Einzelverbote auf Anlagen ansehen oder Auswertungen gelten weiter. Je Rolle bzw. Person gibt es
-- nur eine Zeile: bei mehreren Schnitten die höchste Abteilung (überall zuerst), nie eine zufällige.
-- Wiederholbar: nur Zeilen, die es noch nicht gibt.

INSERT INTO permissions (key, label, category) VALUES
    ('infrastructure.statistics', 'Statistik Trockenkammern ansehen', 'Infrastruktur & Anlagen')
ON CONFLICT (key) DO NOTHING;

WITH RECURSIVE
anc(id, up) AS ( -- jede Abteilung mit sich selbst und allen darüber
    SELECT id, id FROM departments
    UNION
    SELECT a.id, d.parent_id FROM anc a JOIN departments d ON d.id = a.up WHERE d.parent_id IS NOT NULL
),
keys(id, key) AS (
    SELECT id, key FROM permissions
     WHERE key IN ('infrastructure.view', 'infrastructure.edit', 'statistics.view', 'statistics.admin', 'infrastructure.admin')
),
role_src AS (
    SELECT rp.role_id AS who, k.key, rp.department_id AS dept
      FROM role_permissions rp JOIN keys k ON k.id = rp.permission_id
),
-- Personen mit eigener Einstellung zu einem der Rechte: ihre wirksamen Rechte (Einzelrecht vor Rolle)
own AS (
    SELECT DISTINCT up.user_id AS who, r.id AS role_id
      FROM user_permissions up
      JOIN keys k ON k.id = up.permission_id AND k.key <> 'infrastructure.admin'
      JOIN users u ON u.id = up.user_id
      LEFT JOIN roles r ON r.key = u.role::text
),
user_src AS (
    SELECT o.who, k.key, up.department_id AS dept
      FROM own o CROSS JOIN keys k
      JOIN user_permissions up ON up.user_id = o.who AND up.permission_id = k.id AND up.granted
    UNION ALL
    SELECT o.who, s.key, s.dept
      FROM own o JOIN role_src s ON s.who = o.role_id
     WHERE NOT EXISTS (SELECT 1 FROM user_permissions up JOIN keys k ON k.id = up.permission_id
                        WHERE up.user_id = o.who AND k.key = s.key)
),
src AS (
    SELECT 'role' AS kind, who, key, dept FROM role_src
    UNION ALL
    SELECT 'user', who, key, dept FROM user_src
),
cut AS ( -- Schnitt Anlagenrecht × Auswertungsrecht: die engere Abteilung
    SELECT i.kind, i.who,
           CASE WHEN i.dept IS NULL THEN s.dept
                WHEN s.dept IS NULL THEN i.dept
                WHEN EXISTS (SELECT 1 FROM anc a WHERE a.id = i.dept AND a.up = s.dept) THEN i.dept
                ELSE s.dept END AS dept
      FROM src i JOIN src s ON s.kind = i.kind AND s.who = i.who
     WHERE i.key IN ('infrastructure.view', 'infrastructure.edit')
       AND s.key IN ('statistics.view', 'statistics.admin')
       AND (i.dept IS NULL OR s.dept IS NULL
            OR EXISTS (SELECT 1 FROM anc a WHERE a.id = i.dept AND a.up = s.dept)
            OR EXISTS (SELECT 1 FROM anc a WHERE a.id = s.dept AND a.up = i.dept))
),
pick AS (
    SELECT DISTINCT ON (c.kind, c.who) c.kind, c.who, c.dept
      FROM cut c
     ORDER BY c.kind, c.who, (c.dept IS NOT NULL), (SELECT COUNT(*) FROM anc a WHERE a.id = c.dept), c.dept
),
new_perm AS (SELECT id FROM permissions WHERE key = 'infrastructure.statistics'),
ins_role AS (
    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT p.who, n.id, p.dept FROM pick p CROSS JOIN new_perm n WHERE p.kind = 'role'
    ON CONFLICT (role_id, permission_id) DO NOTHING
    RETURNING role_id
),
user_new AS (
    -- ausdrückliches Verbot: bleibt ein Verbot
    SELECT DISTINCT up.user_id AS who, false AS granted, NULL::uuid AS dept
      FROM user_permissions up JOIN keys k ON k.id = up.permission_id
     WHERE NOT up.granted AND k.key IN ('infrastructure.view', 'statistics.view')
    UNION ALL
    -- eigene Einstellung ergibt eine andere Abteilung als die Rolle
    SELECT o.who, true, p.dept
      FROM own o
      JOIN pick p ON p.kind = 'user' AND p.who = o.who
      LEFT JOIN pick rp ON rp.kind = 'role' AND rp.who = o.role_id
     WHERE (rp.who IS NULL OR rp.dept IS DISTINCT FROM p.dept)
    UNION ALL
    -- eigene Einstellung nimmt weg, was die Rolle gäbe
    SELECT o.who, false, NULL::uuid
      FROM own o
      JOIN pick rp ON rp.kind = 'role' AND rp.who = o.role_id
     WHERE NOT EXISTS (SELECT 1 FROM pick p WHERE p.kind = 'user' AND p.who = o.who)
       AND NOT EXISTS (SELECT 1 FROM user_src s WHERE s.who = o.who AND s.key = 'infrastructure.admin')
)
INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
SELECT DISTINCT ON (u.who) u.who, n.id, u.granted, u.dept
  FROM user_new u CROSS JOIN new_perm n
 ORDER BY u.who, u.granted -- ein Verbot geht vor
ON CONFLICT (user_id, permission_id) DO NOTHING;
