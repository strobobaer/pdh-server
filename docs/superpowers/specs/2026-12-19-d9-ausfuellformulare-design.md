# D9 Ausfüllformulare – Kurzentwurf

Stand 19.12.2026, Entwurf zur Bestätigung durch den Anwender (AGENTS.md: „D9 Ausfüllformulare erst Kurzentwurf, Anwender bestätigt“).
Baut auf dem Gesamtentwurf `2026-12-17-formular-designer-design.md` (Abschnitte 8.5, 15, 16 Nr. 9, 20 Nr. 11 und 20)
und auf `2026-12-19-rechte-hierarchie-design.md` (0.82.280) auf. Kein Code in diesem Schritt.

## 1. Ziel und Abgrenzung

**Ziel:** Ein Mensch füllt ein im Dokumenten-Designer gestaltetes Formular am Bildschirm aus (PC, Handy, Terminal, später
App), gibt es ab, und es liegt als **unveränderliche Instanz mit Fingerabdruck** vor, aus der jederzeit dasselbe PDF
entsteht. Bezug zu Anlage, Vorgang, Messmittel, Person oder Lagerort.

Beispiele: Übergabe-Checkliste, Begehung, Unterweisungsnachweis, Abnahme, Kurzprüfung ohne Wartungsplan.

**Was schon da ist (am Code geprüft, `internal/modules/document`, `internal/web/documents*.go`):**

- Dokumente mit Nummer `FB-0001`, Revisionen Entwurf → Prüfung → freigegeben (unveränderlich, Fingerabdruck über
  kanonisches JSON), Vererbung Firma/Abteilung/Person (D3), Auslöser-Modul `docdelivery` (D4), Ablage/Versand
  (`report_deliveries`), Renderer mit ISO-Kopf, Editor mit freier Fläche, Bedingungen, Ausblenden, Variablen (D2).
- Dokumentarten `protocol.*`, `slide`, `label.*`, Schichtplan, Mail, Scheine `form.issue/work/inspection` (D8).
  Scheine werden **aus Daten erzeugt** (Quellenverzeichnis, `Catalog`), nicht von Hand ausgefüllt.
- Rechte `forms.view/create/print/release/admin`; Entwurf 20 Nr. 20 erlaubt Lesern bereits „Ausfüllformulare ausfüllen“;
  Entwurf 20 Nr. 11 legt die Unterschrift am Bildschirm als Bild am Bericht fest (nicht Teil der Freigabe).

**Was fehlt (grep: kein `form_entries`, keine Eingabeobjekte, kein Unterschriftsobjekt, keine Dokumentart „Ausfüllformular“):**
Eingabeobjekte im Modell, Antwortspeicher, Ausfüllseite, Unterschrift, Fotos, Offline, Abgabe-Ablauf.

**Nicht dabei:** qualifizierte elektronische Unterschrift (Entwurf 15); frei programmierbare Regeln; ein zweites
Freigabemodell für ausgefüllte Formulare (die Vorlage wird freigegeben, die Antwort nur **abgegeben**); Ablösung der
Wartungs-Checklisten (bleiben eigener Weg); Automatik, die aus Antworten Vorgänge erzeugt (später, über D4).

## 2. Begriffe

- **Ausfüllformular**: neue Dokumentart `form.fill` (Klasse „Formular“), Vorlage wie jedes Dokument mit Revisionen.
- **Eingabeobjekt** (neue Objekttypen im Modell, nur in dieser Art erlaubt): `in.text` (kurz/mehrzeilig), `in.number`
  (Einheit, Min/Max), `in.date`, `in.choice` (Auswahl/Ja-Nein/Mehrfach, Liste fest oder aus Feldsatz), `in.check`,
  `in.photo` (1..n), `in.sign` (Name + Unterschriftsbild), `in.ref` (Anlage, Messmittel, Teil, Person – Auswahl mit Rechteprüfung).
  Jedes hat eine **Schlüsselkennung** (stabil über Revisionen), Pflicht ja/nein, Hilfetext, Bedingung „sichtbar wenn …“.
- **Instanz** (`form_instances`): ein ausgefülltes Formular, gebunden an **Dokument + Revision** (nie „aktuell“).
- **Abgabe**: Instanz wird festgeschrieben (Fingerabdruck über Revisions-Fingerabdruck + Antworten + Anhänge-Hashes).

## 3. Datenmodell (Migrationsvorschlag, nächste freie Nummer nach 421, zwei Dateien)

**422 `form_fill`:**

- `form_instances`: `id uuid` (UUIDv7, auch vom Gerät erzeugbar), `document_id`, `revision int`, `doc_fingerprint`,
  `state` (`draft`/`submitted`/`void`), `created_by`, `created_at`, `submitted_at`, `submitted_by`, `department_id`
  (Abteilung der Bezugsanlage bzw. des Erstellers, für die Rechte), `ref_type`/`ref_id` (Bezug, optional),
  `answers_fp` (Fingerabdruck), `pdf_attachment_id`, `void_reason`, `void_by`.
- `form_answers`: `instance_id`, `key` (Schlüsselkennung), `value jsonb`, `updated_at`; je Instanz und Schlüssel eine Zeile.
- `form_attachments`: `instance_id`, `key`, `attachment_id` (bestehendes Anhangsmodul), `sha256`.
- `form_signatures`: `instance_id`, `key`, `signer_user_id`, `signer_name`, `signed_at`, `image_sha256`, `attachment_id`.
- Auslöser: **abgegebene Instanz ist unveränderlich** (UPDATE/DELETE auf Instanz, Antworten, Anhänge, Unterschriften
  werden abgelehnt, wie bei Revisionen); Berichtigung nur durch **Stornieren** (`void`, mit Grund, Rolle `forms.admin`)
  und neues Ausfüllen. Fingerabdruck wird beim Abgeben in derselben Transaktion berechnet und geprüft.
- Idempotenz: `request_once` mit der Instanz-Kennung für Abgabe (Handy/Offline: zweimal Senden = genau einmal).

**423 `form_fill_rights`:** Aufräumen/Anlegen nur, was nicht schon da ist (siehe 5). Kein neues Recht geplant.

## 4. Seiten und Bedienung

- **`/forms`** (Liste „Ausfüllformulare“): freigegebene Vorlagen der Art `form.fill`, die die Person sehen darf; Taste
  „Ausfüllen“; darunter „Meine Entwürfe“ und „Abgegebene“ (Filter Anlage, Vorgang, Zeitraum, Person). Vorlage `list`.
- **`/forms/{id}/new?ref=<art>:<id>`** und **`/forms/instances/{iid}`**: Ausfüllseite, eine Spalte, große Felder
  (mindestens 44 px, am Terminal 64 px wie `terminal-wizard.js`), Fortschritt „5 von 12 Pflichtfeldern“, Entwurf wird
  beim Verlassen und alle 10 s gespeichert (nur Entwurf), Pflichtprüfung vor „Abgeben“ mit Sprung zum ersten Fehler.
  Unterschrift: Zeichenfläche mit Touch/Maus, Name aus Anmeldung, „Löschen/Neu“. Foto: Kamera oder Datei, Verkleinerung
  wie `pdh-image.js`, bis 20 MB je Datei.
- **Abgegebene Instanz**: Nur-Lesen-Ansicht nach dem Layout der Revision, PDF (Renderer D2 + Eingabeobjekte), Fingerabdruck,
  Taste „Stornieren“ (nur `forms.admin`), Verlauf.
- **Menüband** beider Rahmen: Gruppe „Formulare“ (Ausfüllen, Entwurf fortsetzen, Liste, PDF, Drucken mit `forms.print`);
  klassischer Rahmen: Menüeintrag unter Dokumente. Vorlagen-Editor bekommt eine Palette „Eingabefelder“ (nur bei `form.fill`).
- Fiori und Fluent, hell/dunkel, 320–1366 px, 130–160 %; nur Tokens, Wächter `TestColorLiteralsRatchet`; Handbuch-Kapitel
  mit Skizze, Änderungsprotokoll, Kontexthilfe, Seitenvorlage Liste/Detail (`pageTemplateDefs`).
- **Terminal/App:** Terminal-Assistent-Muster (eine Frage je Schritt) als zweite Darstellung desselben Formulars
  (Teilpaket D9d). Offline wie die PDH-App (Entwurf lokal, UUIDv7 vom Gerät, Abgabe mit `request_once`).

## 5. Rechte (keine neuen Rechte, Abteilungsebene und Hierarchie 0.82.280)

- **Ausfüllen und Abgeben:** `forms.view` an der Abteilung des Bezugs (Entwurf 20 Nr. 20: Leser dürfen ausfüllen); eigene
  Entwürfe sieht nur die Person selbst (und `forms.admin`).
- **Abgegebene sehen:** Ersteller immer; sonst `forms.view` in der Abteilung der Instanz; Bezugsobjekt-Sicht zusätzlich
  (Anlage/Vorgang nur bei Ansichtsrecht dort, Bau-Sperre `constructionSees`); Anzahl ohne Sicht nie anzeigen.
- **Drucken:** `forms.print` (zählt wie bisher); **Stornieren/Löschen von Entwürfen anderer:** `forms.admin` (Bereichsadmin,
  Löschen endgültig nur dort; abgegebene werden nie gelöscht, nur storniert).
- **Vorlage gestalten:** `forms.create`/`forms.release` wie bei jedem Dokument.
- Rechte-Hierarchie 0.82.280: `forms.create`/`.release` schließen `forms.view` ein, `forms.admin` alles – D9 darf daher
  nur über die eine Regel (`h.hasPermRec` mit Typ `form_instance`) prüfen, keine eigene Ableitung. Neue Routen in
  `gateRules`/`pageTemplateOf` eintragen (Wächter `TestAPIV1WritesAreGuarded`, `TestEveryPageExactlyOneTemplate`).
- Rückfall/Schalter: Einstellung `forms.fill.enabled` (Vorgabe an, Kern-Einstellungen → Dokumente); aus = Seiten 404, Daten bleiben.

## 6. Sicherheit

- **Eingaben:** serverseitig gegen das Eingabeschema der **festen Revision** validiert (Typ, Pflicht, Min/Max, Auswahlliste,
  Länge ≤ 10 000 Zeichen); Schlüssel nur aus dem Schema; unbekannte Schlüssel verworfen. Ausgabe überall maskiert, im PDF
  nur als Text gesetzt (keine Auswertung als Vorlage).
- **Referenzen** (`in.ref`) werden beim Speichern **und** Abgeben mit den Rechten der abgebenden Person geprüft; ein später
  entzogenes Recht ändert die abgegebene Instanz nicht, zeigt aber die Namen nur mit Sicht.
- **Anhänge/Fotos:** feste Typtabelle wie Sicherheitspaket 1 (`nosniff`, Größe 20 MB je Datei, 60 MB je Instanz, höchstens
  10 Anhänge), privat ausgeliefert über die Instanz-Route mit Rechteprüfung, Hash beim Abgeben im Fingerabdruck.
- **Unterschrift:** Bild + Name + Zeit der Anmeldung (Server setzt Name/Zeit, nicht das Gerät); am Terminal mit Karte zählt die
  Person der Karte (`systemBookOK`-Muster); Gerätekonto ohne Person kann nicht unterschreiben.
- **Vier-Augen:** nicht für Instanzen; wenn eine Vorlage `in.sign` zweimal enthält, müssen die Unterzeichner verschieden
  sein (Option je Objekt „Gegenzeichnung“). Selbstfreigabe-Regeln der Vorlage bleiben unberührt.
- **CSRF/Schreibwächter:** Spiegel nur lesen, Wartung 503, Einmal-Kennung; Entwurf-Speichern mit Versionszähler gegen
  gleichzeitiges Überschreiben (409 mit Stand, wie die Wartungspunkte 0.82.115).
- **Löschen:** abgegeben nie; Entwurf durch Ersteller oder `forms.admin`; Aufbewahrung 10 Jahre als Warnliste (Entwurf 20 Nr. 8).
- Protokollierung: Abgabe, Storno, PDF-Abruf im Verlauf der Instanz; keine Antworttexte im Server-Protokoll.

## 7. Teilpakete (Aufwand grob, jeweils mit Prüfung und Browserabnahme)

| Paket | Inhalt | Aufwand |
|---|---|---|
| D9a | Modell: Eingabeobjekte, Art `form.fill`, Schema/Validierung, Editor-Palette, Vorschau; Migration 422 nur Vorlagenseite | ca. 3–4 Tage |
| D9b | Instanzen: Tabellen, Auslöser, Ausfüllseite (Text/Zahl/Datum/Auswahl/Haken/Bezug), Entwurf, Abgabe, Fingerabdruck, Liste, Rechte, Handbuch | ca. 5–6 Tage |
| D9c | Fotos und Unterschrift, PDF-Ausgabe der Instanz, Ablage/Auslöser D4 („bei Abgabe PDF an Anlage/Laufwerk/Mail“) | ca. 3–4 Tage |
| D9d | Terminal-Assistent-Darstellung und Offline für App (Entwurf lokal, Wiederholung mit `request_once`) | ca. 4–5 Tage |

Reihenfolge a → b → c → d; nach b nutzbar am PC und Handy. Version je Paket eine Korrekturversion.

## 8. Risiken

- **PDF-Gleichheit:** fpdf nicht deterministisch → Nachweis über Strukturvergleich und Fingerabdruck der Daten, nicht Byte-Vergleich (Entscheidung 17.12.).
- **Schemaänderung nach Beginn:** Instanz ist an Revision gebunden; neue Revision ändert alte Instanzen nie; Entwürfe auf alter Revision
  dürfen zu Ende gebracht werden oder lassen sich „auf neue Revision übernehmen“ (Schlüssel gleich → Antworten bleiben).
- **Unsichere Verbindung am Terminal** (Kamera nur über https): Fotofeld entfällt dort (Muster Terminal-Assistent).
- **Datenmenge Fotos:** Speicherbedarf; Grenzen in 6, Hinweis in der Statistik.
- **Offline-Konflikte:** Instanzen sind je Person und Gerät neu, Konflikte nur bei „Entwurf auf zwei Geräten“ → letzter Stand mit Warnung.
- **Umfang:** Eingabeobjekte im Editor (Ziehen, Berührung) sind der größte Teil von D9a; Editor-Stufe 2 muss dafür gebaut sein (ist es seit 0.82.241).

## 9a. Antworten des Anwenders (19.12.2026)

1 Ja, 2 Ja, 3 Ja, 4 Ja, 6 Ja. **5 abweichend:** Es wird **keine Unterschrift gespeichert und nie wiederverwendet** –
jede Unterschrift wird bei jedem Formular selbst frisch und neu gezeichnet (kein Unterschriftenbild am Benutzer,
kein „Übernehmen“). Gegenzeichnung durch eine zweite Person bleibt offen (Frage 5 zweiter Teil). Fragen 7 und 8 sind
noch nicht beantwortet; D9a hängt davon nicht ab.

**Nachtrag (19.12.2026, „Deine Empfehlungen passen“):** 7 Ja (PDF bei Abgabe automatisch, am Bezug im Reiter
„Dokumente“ abgelegt; Netzlaufwerk und Mail nur über Regeln D4), 8 Ja (Reihenfolge D9a → b → c → d, Terminal und
Offline zuletzt), Gegenzeichnung durch eine zweite Person optional Ja (Unterschrift trotzdem nie wiederverwendet).

## 9. Entscheidungsfragen an den Anwender (Antwort „Passt/Ja/Nein“ genügt)

1. **Neue Dokumentart `form.fill`** mit eigenem Menüpunkt „Ausfüllformulare“ (statt die Scheine D8 zu erweitern)? Empfehlung: Ja.
2. **Keine neuen Rechte**: Ausfüllen/Abgeben mit `forms.view` an der Abteilung, Stornieren nur `forms.admin`? Empfehlung: Ja.
3. **Abgegebene Formulare sind nie veränderbar**, Berichtigung nur durch Stornieren und neu ausfüllen (kein Vier-Augen für die Antwort selbst)? Empfehlung: Ja.
4. **Bezug zu Anlage/Vorgang/Messmittel/Person/Lagerort** frei wählbar je Formular (Vorlage legt fest: Pflicht, erlaubt, keiner)? Empfehlung: Ja.
5. **Unterschrift** als Bild mit Name/Zeit vom Server und optionaler Gegenzeichnung durch eine zweite Person? Empfehlung: Ja.
6. **Fotos** bis 10 je Formular, 20 MB je Foto (verkleinert), an Terminals ohne Kamera entfällt das Feld? Empfehlung: Ja.
7. **Bei Abgabe** automatisch PDF erzeugen und am Bezug (Anlage/Vorgang, Reiter Dokumente) ablegen; Netzlaufwerk/Mail nur über Regeln (D4)? Empfehlung: Ja.
8. **Reihenfolge D9a → b → c → d** mit Terminal/Offline zuletzt (nach Bedarf auch später)? Empfehlung: Ja.
