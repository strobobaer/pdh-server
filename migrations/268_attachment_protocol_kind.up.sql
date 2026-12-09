-- 0.82.134: Wartungsprotokolle sind als Art "protocol" gekennzeichnet (Dokumente der Anlage
-- als Baum nach Art). Neue Protokolle setzt maintenance_protocol.go selbst; vorhandene
-- einmalig über die Beschriftung nachtragen.
UPDATE attachments
   SET doc_kind = 'protocol'
 WHERE doc_kind IS NULL
   AND caption LIKE 'Wartungsprotokoll:%'
   AND mimetype = 'application/pdf';
