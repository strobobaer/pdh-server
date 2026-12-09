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