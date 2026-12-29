-- Druckvorschau: PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker senden – eigenes Recht, ab Werk nur für
-- Administrator, Manager und Techniker, und nur soweit die Rolle Drucker überhaupt benutzen darf (printers.use, auch
-- dessen Abteilung). Etiketten bleiben bei „Direkt auf Drucker drucken“ (printers.use). Wiederholbar: Ein später
-- entzogenes Recht kommt nicht zurück, weil die Zuordnung nur beim ersten Anlegen des Rechts entsteht.
WITH neu AS (
    INSERT INTO permissions (key, label, category)
    VALUES ('printers.pages', 'PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker senden', 'Drucker')
    ON CONFLICT (key) DO NOTHING
    RETURNING id
)
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, neu.id, rp.department_id
FROM neu
CROSS JOIN role_permissions rp
JOIN permissions p ON p.id = rp.permission_id AND p.key = 'printers.use'
JOIN roles r ON r.id = rp.role_id AND r.key IN ('admin', 'manager', 'technician')
ON CONFLICT DO NOTHING;
