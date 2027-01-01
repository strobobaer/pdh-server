-- Verweise aus Mail-Eingang und Messenger ziehen beim Umwandeln eines Vorgangs mit (0.82.539,
-- internal/core/recmove/tables.go). Hier einmalig für Vorgänge, die schon umgewandelt sind: record_moved nennt
-- immer den letzten Stand. Ordnung & Sauberkeit („clean“) heißt in Verweisen „setup“.
UPDATE mailin_messages m
   SET ref_type = CASE mv.new_type WHEN 'clean' THEN 'setup' ELSE mv.new_type END, ref_id = mv.new_id
  FROM record_moved mv
 WHERE mv.old_id = m.ref_id AND CASE mv.old_type WHEN 'clean' THEN 'setup' ELSE mv.old_type END = m.ref_type
   AND mv.new_id <> mv.old_id;
UPDATE messenger_outbox o
   SET ref_type = CASE mv.new_type WHEN 'clean' THEN 'setup' ELSE mv.new_type END, ref_id = mv.new_id
  FROM record_moved mv
 WHERE mv.old_id = o.ref_id AND CASE mv.old_type WHEN 'clean' THEN 'setup' ELSE mv.old_type END = o.ref_type
   AND mv.new_id <> mv.old_id;
