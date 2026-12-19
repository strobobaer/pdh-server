-- Sicherheitspaket 7 (0.82.279): Dateien unter /uploads nur mit Anmeldung und Sichtprüfung je Datei.
-- Teil 1 misst: Der Schalter security.uploads_mode (aus / nur melden / durchsetzen) steht in app_settings
-- (kein Eintrag = „nur melden“); gezählt wird je Tag, Klasse und Grund – ohne Personen und Dateinamen.

-- Die Prüfung sucht die Zeile einer Datei über ihren Pfad (Schrägstriche vereinheitlicht).
CREATE INDEX IF NOT EXISTS idx_attachments_filepath_norm ON attachments (replace(filepath, E'\\', '/'));

CREATE TABLE IF NOT EXISTS security_uploads_hits (
    day       date    NOT NULL,
    class     text    NOT NULL,            -- public | record | shared | orphan | private
    reason    text    NOT NULL,            -- ok | anon | nosight | orphan | unchecked | blocked
    ref_type  text    NOT NULL DEFAULT '', -- Art des Datensatzes (nur bekannte Arten, sonst leer)
    hits      integer NOT NULL DEFAULT 1,
    PRIMARY KEY (day, class, reason, ref_type)
);
