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
  gebunden an Person, Weg, Drucker und Prüfsumme der Auswahl. Dieselbe Kennung sendet nie ein zweites Mal und nie etwas anderes: Der Server
  nennt das Ergebnis des ersten Auftrags. Kommt keine Antwort (Netz weg, 502, 504), behält die Seite die Kennung und fragt `/druck/stand`.
  Bleibt der Ausgang unklar, heißt es „am Drucker nachsehen“; ein neuer Auftrag entsteht nur mit „Erneut drucken“. Ohne Kennung: 400.
- **DYMO** druckt der Browser: Der Auftrag ist erst „bereitgestellt“, der Browser meldet „n von m“, gedruckt und vermerkt ist er mit dem letzten.
  Er gehört genau einem Fenster (Reservierung 2 min, mit jedem Etikett verlängert). Vor jedem Etikett holt das Fenster die Zusage des Servers; bleibt
  ein Etikett begonnen, entscheidet die Person („Gedruckt“ / „Nicht gedruckt“), gesendet wird es nie von selbst noch einmal.
- **Antwort nur zum gesehenen Stand:** Jeder Stand der DYMO-Übergabe hat eine Nummer. „Gedruckt“/„Nicht gedruckt“ nennt sie; passt sie nicht mehr,
  zeigt das Fenster den neuen Stand. DYMO Connect wird vor der Zusage gesucht, ihr Alter (30 s) direkt vor dem Druck geprüft.
- **Nicht angekommen:** Die Vorschau nennt Drucker und Anzahl; „Verwerfen“ meldet die Kennung als verbraucht an, ein verspäteter Auftrag druckt nicht.
- **Plätze:** vier zum Erzeugen, vor dem Senden wieder frei; gesendet wird je Drucker nur ein Auftrag gleichzeitig (`printerSlot`, danach „beschäftigt“).
  Eine einzelne Unterlage über 32 MB lässt sich ohne Vorschau öffnen (`?roh=1`) und speichern (`?ganz=1`, mit Vermerk; nicht am Spiegel und nicht
  ohne Druckrecht). Höchstens drei so große Dateien werden gleichzeitig übertragen (`printBigSlots`), die Vorschau wartet darauf nie.
- **Gezeigte Datei:** liegt nur im Speicher des Servers, der sie erzeugt hat (30 min, 32 MB je Datei, 96 MB gesamt). Fehlt sie, auch nach einem
  Rollentausch, kommt „Vorschau neu laden“; größere Dateien lehnt die Vorschau ab. Vor jeder Ausgabe prüft der Handler die Rechte neu.
- **Gezeigt = gedruckt.** Der Server hebt die gezeigte PDF 30 Minuten auf und gibt genau sie aus; danach verlangt er eine neue Vorschau.
  Etiketten, Kanban-Karten und das Ablegen des Laborprotokolls vergleichen eine Prüfsumme der Daten. Ausnahme: Das Original eines
  Inventurprotokolls ist bewusst ein anderes Bild als die Vorschau („Kopie“); seine Daten sind festgeschrieben.
- **Ablegen** aus der Vorschau gilt erst, wenn die Ablage und das Ergebnis in derselben Transaktion stehen; ein hängender Versuch wird nach
  drei Minuten übernommen. Vorher ausgegebene Protokolle tragen auf jeder Seite „Entwurf“ (Anwender 29.12.2026).
- **Rechte.** Vorschau und Bestätigung laufen durch denselben Handler. Etiketten auf Drucker des PDH: „Drucker benutzen“ (`printers.use`).
  PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker: eigenes Recht `printers.pages` (Migration 580), ab Werk Administrator, Manager, Techniker (soweit sie `printers.use` haben)
  (Anwender 29.12.2026). Protokolle drucken und speichern: „Formulare drucken“, ansehen ohne. Die Vorschau ist Bedienhilfe, keine Rechtegrenze.
- **Vorgewählt** ist der Standarddrucker für den Ausdruck, sonst „Dieses Gerät“ (Anwender 29.12.2026).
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
