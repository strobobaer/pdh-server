-- 0.82.134: Wartungsprotokolle sind als Art "protocol" gekennzeichnet (Dokumente der Anlage
-- als Baum nach Art). Neue Protokolle setzt maintenance_protocol.go selbst; vorhandene
-- einmalig nachtragen: nur die PDF, die dieses Programm am Wartungsauftrag und als Kopie an
-- der Anlage ablegt (Beschriftung "Wartungsprotokoll: ...", Name "Wartungsprotokoll ...").
UPDATE attachments
   SET doc_kind = 'protocol'
 WHERE doc_kind IS NULL
   AND ref_type IN ('maintenance_task', 'infrastructure')
   AND caption LIKE 'Wartungsprotokoll:%'
   AND filename LIKE 'Wartungsprotokoll %'
   AND mimetype = 'application/pdf';

-- Die Anlagen-Kopie nennt den Auftrag, zu dem sie gehört (die Auftrags-Kopie wird im Baum der
-- Dokumente dann nicht noch einmal gezeigt).
ALTER TABLE attachments
    ADD COLUMN IF NOT EXISTS protocol_task_id UUID REFERENCES maintenance_tasks(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_attach_protocol_task ON attachments(protocol_task_id) WHERE protocol_task_id IS NOT NULL;

-- Altbestand nur bei eindeutigem Paar: genau eine Anlagen-Kopie passt zu genau einer Auftrags-Kopie
-- (Anlage des Auftrags, Name, Größe, Beschriftung, Ersteller, Zeit innerhalb 60 s). Sonst bleibt
-- die Verknüpfung leer und beide Kopien erscheinen einzeln.
WITH pairs AS (
    SELECT i.id AS iid, t.id AS tid, t.ref_id AS task_id
      FROM attachments i
      JOIN attachments t ON t.ref_type = 'maintenance_task' AND t.doc_kind = 'protocol'
      JOIN maintenance_tasks mt ON mt.id = t.ref_id
     WHERE i.ref_type = 'infrastructure' AND i.doc_kind = 'protocol' AND i.protocol_task_id IS NULL
       AND mt.infrastructure_id = i.ref_id
       AND i.filename = t.filename AND i.size_bytes = t.size_bytes
       AND COALESCE(i.caption, '') = COALESCE(t.caption, '')
       AND i.created_by = t.created_by
       AND abs(extract(epoch FROM i.created_at - t.created_at)) <= 60
)
UPDATE attachments a
   SET protocol_task_id = p.task_id
  FROM pairs p
 WHERE a.id = p.iid
   AND (SELECT count(*) FROM pairs q WHERE q.iid = p.iid) = 1
   AND (SELECT count(*) FROM pairs q WHERE q.tid = p.tid) = 1;