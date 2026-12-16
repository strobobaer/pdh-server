-- Wissen › Rechtsquellen (Inventur Paket A, B10, Abschnitt 5, Entscheidung F4):
-- kleine Liste (Titel, Fundstelle, Link, abgerufen am, Kennzeichen, Art), Rechte legal.*, Startbestand
-- und die Muster-Inventurrichtlinie (FE-42) als Entwurf in den Managementsystemen. Wiederholbar.

CREATE TABLE IF NOT EXISTS legal_sources (
    id           UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    key          TEXT UNIQUE,               -- fester Schlüssel des Startbestands (Anker für das Handbuch)
    title        TEXT NOT NULL,
    citation     TEXT NOT NULL DEFAULT '',  -- Fundstelle
    url          TEXT NOT NULL DEFAULT '',
    retrieved_on DATE,                      -- abgerufen am
    mark         TEXT NOT NULL CHECK (mark IN ('G', 'V', 'S', 'U')),
    kind         TEXT NOT NULL CHECK (kind IN ('gesetz', 'verwaltung', 'praxis')),
    updated_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Rechte, Startbestand und Muster nur beim ersten Anlegen: Gelöschtes kommt bei erneutem Lauf
-- (Wiederherstellung) nicht zurück, entzogene Rechte bleiben entzogen.
DO $$
DECLARE pid uuid; sys ms_systems%ROWTYPE; num int; doc uuid;
BEGIN
    INSERT INTO permissions (key, label, category)
    VALUES ('legal.view', 'Rechtsquellen: ansehen', 'Managementsysteme')
    ON CONFLICT (key) DO NOTHING
    RETURNING id INTO pid;
    IF pid IS NULL THEN RETURN; END IF;

    INSERT INTO permissions (key, label, category) VALUES
        ('legal.edit',  'Rechtsquellen: anlegen und bearbeiten', 'Managementsysteme'),
        ('legal.admin', 'Rechtsquellen: Bereichsadministrator (alle Rechte, endgültig löschen)', 'Managementsysteme')
    ON CONFLICT (key) DO NOTHING;

    -- Wer heute Dokumente liest bzw. pflegt, darf die Rechtsquellen ebenso (dieselbe Abteilungsebene).
    INSERT INTO role_permissions (role_id, permission_id, department_id)
    SELECT DISTINCT ON (rp.role_id, n.id) rp.role_id, n.id, rp.department_id
      FROM (VALUES ('ms.view', 'legal.view'), ('ms.edit', 'legal.view'), ('ms.edit', 'legal.edit'), ('ms.admin', 'legal.admin')) m(old, new)
      JOIN permissions o ON o.key = m.old
      JOIN permissions n ON n.key = m.new
      JOIN role_permissions rp ON rp.permission_id = o.id
     ORDER BY rp.role_id, n.id, rp.department_id NULLS FIRST
    ON CONFLICT (role_id, permission_id) DO NOTHING;

    INSERT INTO role_permissions (role_id, permission_id)
    SELECT r.id, p.id FROM roles r CROSS JOIN permissions p
     WHERE r.key = 'admin' AND p.key IN ('legal.view', 'legal.edit', 'legal.admin')
    ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL;

    INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
    SELECT DISTINCT ON (up.user_id, n.id) up.user_id, n.id, true, up.department_id
      FROM (VALUES ('ms.view', 'legal.view'), ('ms.edit', 'legal.view'), ('ms.edit', 'legal.edit'), ('ms.admin', 'legal.admin')) m(old, new)
      JOIN permissions o ON o.key = m.old
      JOIN permissions n ON n.key = m.new
      JOIN user_permissions up ON up.permission_id = o.id AND up.granted
     ORDER BY up.user_id, n.id, up.department_id NULLS FIRST
    ON CONFLICT (user_id, permission_id) DO NOTHING;

    -- Startbestand: Entwurf Abschnitt 5, alle Links abgerufen am 09.12.2026.
    INSERT INTO legal_sources (key, title, citation, url, retrieved_on, mark, kind) VALUES
    ('hgb-239', 'HGB §239 – Führung der Handelsbücher',
     'HGB §239: Abs. 2 (vollständig, richtig, zeitgerecht, geordnet), Abs. 3 (keine Veränderung, die den ursprünglichen Inhalt nicht erkennen lässt), Abs. 4 (Datenträger, Lesbarkeit)',
     'https://www.gesetze-im-internet.de/hgb/__239.html', '2026-12-09', 'G', 'gesetz'),
    ('hgb-240', 'HGB §240 – Inventar',
     'HGB §240: Abs. 1 (genaues Verzeichnis, Wert der einzelnen Gegenstände), Abs. 2 (Inventar je Geschäftsjahr, höchstens 12 Monate); Hinweis Abs. 3 (Festwert, in der Regel alle drei Jahre körperliche Aufnahme)',
     'https://www.gesetze-im-internet.de/hgb/__240.html', '2026-12-09', 'G', 'gesetz'),
    ('hgb-241', 'HGB §241 – Inventurvereinfachungsverfahren',
     'HGB §241: Abs. 2 (anderes, den GoB entsprechendes Verfahren statt körperlicher Aufnahme zum Stichtag); Verweis Abs. 3 (vor- oder nachverlegte Inventur)',
     'https://www.gesetze-im-internet.de/hgb/__241.html', '2026-12-09', 'G', 'gesetz'),
    ('hgb-257', 'HGB §257 – Aufbewahrung',
     'HGB §257: Abs. 1 Nr. 1 (Inventare, Handelsbücher, Arbeitsanweisungen und Organisationsunterlagen), Abs. 3 (Datenträger), Abs. 4 (10 Jahre; Belege 8 Jahre), Abs. 5 (Fristbeginn: Schluss des Kalenderjahrs)',
     'https://www.gesetze-im-internet.de/hgb/__257.html', '2026-12-09', 'G', 'gesetz'),
    ('ao-146', 'AO §146 – Ordnungsvorschriften',
     'AO §146: Abs. 1 (vollständig, zeitgerecht, geordnet), Abs. 4 (Unveränderbarkeit)',
     'https://www.gesetze-im-internet.de/ao_1977/__146.html', '2026-12-09', 'G', 'gesetz'),
    ('ao-147', 'AO §147 – Aufbewahrung',
     'AO §147: Abs. 1 (Aufbewahrung), Abs. 2 (verfügbar, lesbar, maschinell auswertbar), Abs. 3 (Fristen, Ablaufhemmung), Abs. 4 (Fristbeginn); Abs. 6 (Datenzugriff) [U – noch nicht im Gesetzestext geprüft]',
     'https://www.gesetze-im-internet.de/ao_1977/__147.html', '2026-12-09', 'G', 'gesetz'),
    ('estg-4a', 'EStG §4a – Wirtschaftsjahr',
     'EStG §4a: Abs. 1 Satz 2 Nr. 2 (Umstellung des Wirtschaftsjahrs nur im Einvernehmen mit dem Finanzamt)',
     'https://www.gesetze-im-internet.de/estg/__4a.html', '2026-12-09', 'G', 'gesetz'),
    ('estr-5-3', 'R 5.3 EStR – Bestandsaufnahme des Vorratsvermögens',
     'EStR 2025 R 5.3: Abs. 1 (zeitnahe Inventur, in der Regel 10 Tage vor oder nach dem Stichtag), Abs. 3 (permanente Inventur unzulässig bei unkontrollierbarem Schwund und besonders wertvollen Gütern), Abs. 4 (wesentliche Mängel: Buchführung nicht ordnungsmäßig)',
     'https://www.steuerschroeder.de/steuergesetze/estr/5.3', '2026-12-09', 'V', 'verwaltung'),
    ('esth-5-3', 'H 5.3 EStH – Permanente Inventur',
     'EStH 2025 H 5.3 „Permanente Inventur“ (Zu- und Abgänge einzeln nach Tag, Art, Menge mit Beleg; Zähltag im Lagerbuch; Protokoll mit Zeitpunkt der Aufnahme, von den Aufnehmenden unterzeichnet; 10 Jahre)',
     'https://www.steuerschroeder.de/steuergesetze/esth/5.3', '2026-12-09', 'V', 'verwaltung'),
    ('gobd-unveraenderbarkeit', 'GoBD – Unveränderbarkeit',
     'GoBD Rz. 107–110 (BMF 28.11.2019): Rz. 107 (entspricht §146 Abs. 4 AO), Rz. 108 (keine Änderung ohne Kenntlichmachung), Rz. 109 (u. a. Vorerfassungen und Stapel), Rz. 110 (Unveränderbarkeit durch Sperren, Protokollierung, Berechtigungskonzept). Änderungsstände 2024/2025 [U – nicht im Original geprüft]',
     'https://www.haufe.de/id/norm/grundsaetze-zur-ordnungsmaessigen-fuehrung-und-aufbewahrung-8-unveraenderbarkeit-protokollierung-von-aenderungen-HI16886309_p8.html', '2026-12-09', 'V', 'verwaltung'),
    ('gobd-verfahrensdokumentation', 'GoBD – Verfahrensdokumentation',
     'GoBD Rz. 151 ff.: Verfahrensdokumentation',
     'https://www.ihk.de/wiesbaden/recht/rechtsberatung/steuern/gobd-was-ist-zu-tun--5277818', '2026-12-09', 'V', 'verwaltung'),
    ('muster-inventuranweisung', 'Muster-Inventuranweisung',
     'Muster-Inventuranweisung (IWW): Sperre des Bereichs, Zählliste, Protokoll, Unterschriften',
     'https://www.iww.de/bbp/archiv/muster-fuer-eine-inventuranweisung-inventuranweisung-fuer-die-stichtagsinventur-des-vorratsvermoegens-f24147', '2026-12-09', 'S', 'praxis')
    ON CONFLICT (key) DO NOTHING;

    -- Muster-Inventurrichtlinie (FE-42): ein Entwurf, den der Betrieb ausfüllt und freigibt.
    IF EXISTS (SELECT 1 FROM ms_documents WHERE title = 'Inventurrichtlinie (Muster)') THEN RETURN; END IF;
    SELECT * INTO sys FROM ms_systems WHERE active ORDER BY (code = 'IMS') DESC, sort_order, code LIMIT 1;
    IF NOT FOUND THEN RETURN; END IF;
    SELECT COALESCE(MAX(NULLIF(regexp_replace(substr(doc_no, length(sys.code || '-AA-') + 1), '\D', '', 'g'), '')::int), 0) + 1
      INTO num FROM ms_documents WHERE doc_no LIKE sys.code || '-AA-%';
    INSERT INTO ms_documents (doc_no, doc_type, system_id, title)
    VALUES (sys.code || '-AA-' || lpad(num::text, 3, '0'), 'instruction', sys.id, 'Inventurrichtlinie (Muster)')
    RETURNING id INTO doc;
    INSERT INTO ms_document_versions (document_id, version, status, title, content, change_note)
    VALUES (doc, 1, 'draft', 'Inventurrichtlinie (Muster)', $muster$
Muster zum Ausfüllen. Die Angaben mit ____ ergänzen, nicht Zutreffendes streichen, dann prüfen und freigeben lassen. Das Muster ersetzt keine Beratung durch Steuerberatung oder Wirtschaftsprüfung.

## 1 Zweck

Diese Richtlinie regelt, wie der Bestand im Lager aufgenommen, bewertet und nachgewiesen wird.

## 2 Geltungsbereich

- Lager und Lagerorte: ____
- Nicht erfasst (mit Begründung): ____

## 3 Rechtsgrundlagen

Die Quellen mit Kennzeichen und Abrufdatum stehen unter [Wissen › Rechtsquellen](/rechtsquellen). Unter anderem: HGB §240 (Inventar) [G], HGB §241 Abs. 2 (anderes Verfahren statt körperlicher Aufnahme zum Stichtag) [G], HGB §257 und AO §147 (Aufbewahrung) [G], R 5.3 EStR und H 5.3 EStH [V], GoBD [V].

## 4 Inventurart

- Verfahren: permanente Inventur / Stichtagsinventur zum ____
- Von der permanenten Inventur ausgenommen (R 5.3 Abs. 3 EStR [V]: unkontrollierbarer Schwund, besonders wertvolle Güter): ____
- Geschäftsjahr: Beginn am ____
- Turnus je Lagerbereich: ____

## 5 Zuständigkeiten

- Inventurleitung: ____
- Aufnehmende (Zählen): ____
- Buchen und Abbrechen: ____
- Stornieren (Sonderrecht): ____
- Aufsicht und Prüfung: ____

## 6 Ablauf

1. Inventur für einen Lagerort anlegen. Der Bereich ist bis zum Buchen oder Abbrechen für Lagerbuchungen gesperrt (Ausnahmen: siehe Handbuch).
2. Zählliste drucken oder am Gerät zählen. Jede Zählung steht im Verlauf.
3. Abweichungen nachzählen ab: ____ (Menge oder Wert)
4. Alle Zählenden bestätigen die Aufnahme.
5. Buchen. Die Differenzen werden als Korrekturbuchungen erfasst.
6. Protokoll drucken, von den Aufnehmenden unterschreiben lassen, Scan an der Inventur ablegen (Praxisempfehlung).

## 7 Bewertung

- Menge × Stückpreis zum Buchungszeitpunkt.
- Bewertung für den Jahresabschluss durch: ____
- Abschläge für schwer verwendbare Teile: ____

## 8 Aufbewahrung

Inventare und Organisationsunterlagen: frühestens 10 Jahre nach Schluss des Kalenderjahrs vernichten (HGB §257 Abs. 4 und 5, AO §147 Abs. 3 und 4 [G]), nicht solange die Steuerfestsetzung noch offen ist.

- Ablage der unterschriebenen Protokolle: ____
- Jährliche Archivsicherung durch: ____

## 9 Gültigkeit

Gültig ab ____. Änderungen nur als neue Fassung mit Freigabe.
$muster$, 'Muster aus dem Update');
END $$;
