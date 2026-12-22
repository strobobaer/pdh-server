-- 437_slide_text_style.up.sql
-- Textfolien: Hintergrund, Schriftfarbe und Schriftart wählbar. Nur hinzufügend und wiederholbar.
-- Leer = Standard (Hintergrund Schwarz, Schrift Hellgrau, Systemschrift); bestehende Folien bleiben leer
-- und zeigen deshalb den Standard. Der Server prüft die Werte (Farbe #rrggbb, Schriftart aus fester Liste);
-- die Beschränkung hier ist nur ein zweiter Riegel gegen fremde Zeichen.
ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS text_bg   text NOT NULL DEFAULT '' CHECK (text_bg   = '' OR text_bg   ~ '^#[0-9a-f]{6}$');
ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS text_fg   text NOT NULL DEFAULT '' CHECK (text_fg   = '' OR text_fg   ~ '^#[0-9a-f]{6}$');
ALTER TABLE terminal_slides ADD COLUMN IF NOT EXISTS text_font text NOT NULL DEFAULT '' CHECK (text_font IN ('', 'system', 'arial', 'verdana', 'serif', 'mono'));
