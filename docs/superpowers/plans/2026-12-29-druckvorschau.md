# Bauplan Druckvorschau (vorläufig 0.82.503, Migration 580)

Entwurf mit der Tabelle „Weg → bisher → künftig“: `specs/2026-12-29-druckvorschau-design.md`.

1. **Druckauftrag** (`print_job.go`): `printRun` im Kontext, `printDone`, Kennung über `request_once` (anmelden, abschließen, wiederholen).
   Tests zuerst: Vorschau ohne Wirkung, gleiche Kennung sendet einmal, fremde Person, Fehler, hängender Auftrag.
2. **PDF-Vorschau** (`print_preview.go`, Vorlage, `pdh-print.js/.css`, pdf.js unter `static/vendor/pdfjs`): `printRoute`, Vorschauseite,
   Bestätigung für PC, Datei und Netzwerkdrucker.
3. **Wege umhängen:** Protokolle samt Auswahl, Scheine mit Vorlagenwahl, Formulare, Schichtplan, Support, Vorlagen, Inventur, Labor, Wartung.
4. **Etiketten und Kanban:** Leiste, Druckerbild, Kennung, PDF, Vermerk erst bei Bestätigung.
5. **Druckseiten und Seiten im Rahmen:** gemeinsame Leiste, `pdhPrint.page()`.
6. **Wächtertest, Handbuch, Skizze, Übersetzungen, Änderungsprotokoll, AGENTS.md.**
7. **Prüfung:** vet, Unit- und Integrationstests, Browser (Edge) mit Fangserver für Netzwerk- und Zebra-Drucker.
