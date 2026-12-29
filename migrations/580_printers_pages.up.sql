-- Druckvorschau: PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker senden – eigenes Recht, ab Werk nur für
-- Administrator, Manager und Techniker. Etiketten bleiben bei „Direkt auf Drucker drucken“ (printers.use). Wiederholbar:
-- Ein später entzogenes Recht kommt nicht zurück, weil die Zuordnung nur beim ersten Anlegen des Rechts entsteht.
WITH neu AS (
    INSERT INTO permissions (key, label, category)
    VALUES ('printers.pages', 'PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker senden', 'Drucker')
    ON CONFLICT (key) DO NOTHING
    RETURNING id
)
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, neu.id FROM roles r CROSS JOIN neu
WHERE r.key IN ('admin', 'manager', 'technician')
ON CONFLICT DO NOTHING;
