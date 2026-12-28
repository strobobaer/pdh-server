# Bauplan: Mitgelieferte Schriften und Import im Design-Arbeitsplatz (0.82.481)

Entwurf: `docs/superpowers/specs/2026-12-22-folien-designer-design.md` (0a Nr. 5/6, 0c, 4a Paket 1, 5c).

## Schon vorhanden

Zeichenfläche, Elemente, Datenobjekte, Übernahme, Bild-Assets, feste Schriftliste (nur Systemschriften).
Als Webschrift liegen Inter, Roboto, Source Sans, DM Sans und Atkinson im Programm (nur für die Oberfläche).

## Schritt 1 – Mitgelieferte Schriften

- **Inter** und **Roboto** (beide OFL, decken Deutsch, Türkisch, Rumänisch und Mazedonisch ab). DM Sans und Atkinson
  haben kein Kyrillisch; Source Sans hat einen geschützten Namen, abgeleitete Dateien dürften nicht so heißen.
- Bildschirm: die vorhandenen woff2-Dateien. PDF: daraus erzeugte TTF (normal, fett) in `internal/modules/protocol/fonts`.
- Schlüssel `inter`, `roboto` in `document.FontKeys`, Zeichenteil, Textfolie, Prüfungen; Migration 546 weitet den CHECK.
- PDF nimmt `Style.Font`; ohne Angabe bleibt alles wie bisher (Goldens unverändert).

## Schritt 2 – Prüfung und Ablage des Imports (Migration 546)

- `design_fonts`: weitere Schriften (TTF, höchstens 2 MB, Inhalt geprüft und neu aufgebaut, Lizenz aus der Datei).
- `design_library`: Bausteine und Formatvorlagen als geprüfte Daten.
- Paket `internal/modules/designpack`: Dateiformat „PDH-Designpaket“ (JSON, Schema, Prüfsumme, Bilder mit Prüfsumme);
  unbekannte Felder, Verweise nach außen und alles über den Grenzen werden abgelehnt.

## Schritt 3 – Seite „Import“ und Nutzung

- `/design/import` im neuen Rahmen, Taste im Menüband des Arbeitsplatzes. Vorlage wird immer eine ausgeschaltete Folie.
- Folie als Designpaket herunterladen (Menü „Datei“).
- Bausteine und Formatvorlagen im Folien-Designer, weitere Schriften in Designer, Terminal, Bildschirmschoner und PDF.

## Rechte

Seite und Vorlagen: `design.edit` überall und `forms.slides` überall. Schriften, Bausteine und Formatvorlagen gelten für
alle, deshalb `design.admin` überall (Entwurf 0c). Kein neues Recht.

## Kein Widget

Der Entwurf sieht keines vor; es gibt keinen laufenden Stand, den man anzeigen könnte.

## Schluss

Handbuch, Änderungsprotokoll, `VERSION`, Übersetzungen, AGENTS.md; vet, Unit- und Integrationstests, Programmgröße.
