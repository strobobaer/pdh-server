# Druckvorschau überall (Kurzentwurf)

Auftrag des Anwenders vom 29.12.2026: Ein Ausdruck soll zuerst in die Vorschau gehen und dann durch „Drucken“ gedruckt oder durch
„Abbrechen“ abgebrochen werden – auch beim Erstellen einer PDF. Drucker, Anzahl und Vorlage bzw. Format sind in der Vorschau wählbar.

## Grundsatz

Ein Baustein, drei Formen – gleiche Leiste, gleiche Tasten (Esc = Abbrechen), gleiche Texte:

1. **PDF-Vorschau** (`print_preview.go`, `print_preview.gohtml`, `pdh-print.js`). Jeder Weg, der eine PDF zeigt, wird mit `h.printRoute`
   eingehängt. Im Browser geöffnet zeigt er die Vorschauseite (Seiten als Bild über das mitgelieferte pdf.js), nicht mehr die PDF selbst.
   Gedruckt, gespeichert oder an einen Netzwerkdrucker gesendet wird erst mit `POST <Weg>/drucken`.
2. **Druckseite** (Etiketten, Kanban, A3-Report, Kataster, Gesamtprotokoll, Support): Die Seite ist selbst die Vorschau und bekommt die
   gemeinsame Leiste. Etiketten und Kanban wählen den Drucker in der Leiste; das Bild passt sich seinem Etikett an.
3. **Seite drucken** (Listen, Detailseiten, Handbuch): `pdhPrint.page()` öffnet ein Fenster mit dem Druckbild der Seite, Hoch- oder
   Querformat wählbar. Gedruckt wird über den Druckdialog des Browsers.

## Regeln

- **Die Vorschau ändert nichts.** Sie läuft mit `printRun` im Zustand „Vorschau“: kein Verwendungsvermerk, keine Ablage, und das einmalige
  Original eines Inventurprotokolls bleibt unverbraucht (die Vorschau trägt „Kopie“). Vermerke laufen über `printDone`.
- **Genau einmal senden.** Die Vorschauseite erzeugt je Auftrag eine Kennung (UUID). `POST` meldet sie in `request_once` an (Weg `druck:…`),
  gebunden an die Person. Dieselbe Kennung sendet nie ein zweites Mal: Der Server nennt das Ergebnis des ersten Auftrags. Blieb der Auftrag
  hängen, sagt er „am Drucker nachsehen“. Noch einmal drucken geht nur bewusst („Noch einmal drucken“, neue Kennung). Ohne Kennung: 400.
- **Rechte unverändert.** Vorschau und Bestätigung laufen durch denselben Handler wie bisher. Einen Drucker des PDH wählt nur, wer
  „Drucker benutzen“ (`printers.use`) hat. Kein neues Recht, keine Migration (die Tabelle `request_once` gibt es).
- **Word und Excel** (`?datei=…`) sind Dateien zum Weiterbearbeiten und laden wie bisher.
- **Spiegel** (nur lesen): Vorschau, Drucken am PC und Speichern gehen ohne Vermerk; Drucker des PDH sind dort nicht wählbar.
- **Automatische Wege** (Zeitplan, Mail, Regeln, Ablage beim Abschluss) laufen ohne Vorschau weiter.
- **Anzahl** gilt für Drucker des PDH; am PC stellt man sie im Druckdialog ein (das PDH kann ihn nicht vorbelegen).
- **Klassischer Rahmen:** Das Aussehen bleibt, das Verhalten gilt auch dort (dieselben Wege und Knöpfe).

## Wege

| Weg | bisher | künftig |
|---|---|---|
| Protokoll `/protocols/{id}/pdf` | PDF im Browser | PDF-Vorschau; die eingebettete Ansicht im Protokoll bleibt |
| Protokolle, Auswahl „Drucken“ | ZIP bzw. PDF sofort | `/protocols/druck?id=…`: eine Vorschau mit allen, Speichern bei mehreren als ZIP |
| Wartung „Drucken“ (abgelegtes Protokoll) | Datei unter `/uploads` | `/maintenance/tasks/{id}/protokoll`: PDF-Vorschau |
| Ausgabe-, Arbeits-, Lieferschein, Prüfprotokoll | PDF, Vermerk beim Ansehen | PDF-Vorschau mit Vorlagenwahl, Vermerk erst beim Drucken/Speichern |
| Ausfüllformular `/forms/instances/{id}/pdf` | PDF | PDF-Vorschau |
| Vorlagen-Vorschau `/documents/…/preview.pdf` | PDF | PDF-Vorschau (Mailvorlagen wie bisher) |
| Schichtplan `/planner/pdf` | Download | PDF-Vorschau, Format A4 hoch/quer/A3 wählbar |
| Support-Unterlagen | Download bzw. Druckseite | PDF-Vorschau bzw. Druckseite |
| Inventur: Zählliste, Protokoll, Unterlagen | PDF, Original beim Ansehen verbraucht | PDF-Vorschau („Kopie“), Original erst beim Drucken |
| Labor „Protokoll erzeugen“ | legt sofort ab | Vorschau, dann „Am Auftrag ablegen“, Drucken, Speichern oder Abbrechen |
| Inventur „Protokoll nachträglich erstellen“ | legt sofort ab | Vorschau, dann „Protokoll ablegen“ |
| Etiketten `/inventory/labels`, `/a/labels` | Druckseite, daneben „Direkt drucken“ | eine Leiste: Drucker, Kopien, Vorlage, Format; Drucken/PDF/Abbrechen |
| Kanban-Karten | wie Etiketten | wie Etiketten, auch auf Netzwerkdruckern |
| A3-Report, Kataster, Gesamtprotokoll | Druckseite, teils ohne Knopf | Druckseite mit gemeinsamer Leiste |
| Listen, Detailseiten, `?print=1`, Handbuch, Schulung, Dokument, ESPPDH-Anleitung | Druckdialog sofort | Druckbild im Fenster |

## Bewusst nicht umgestellt

Word-, Excel- und CSV-Dateien; Ansehen vorhandener Anhänge; Testdruck der Druckerverwaltung; automatische Zustellung; Freigeben und Senden
von Protokollen (die Vorschau steht auf der Seite); Abgeben von Ausfüllformularen; Exportläufe (eigene Vorschauseite); Strg+P des Browsers.
Am Terminal gibt es bisher keinen Druckknopf; die Vorschau ist trotzdem für Finger gebaut (Knöpfe mindestens 44 px).

## Wächter

`TestPrintOnlyViaPreview`: `print()` steht nur in `pdh-print.js`; jeder Weg, der eine PDF liefert, ist mit `printRoute` eingehängt oder mit
Begründung ausgenommen; Drucker spricht nur die bekannte Liste von Funktionen an.
