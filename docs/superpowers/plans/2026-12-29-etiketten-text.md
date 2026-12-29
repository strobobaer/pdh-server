# Etiketten: Texte passen ganz hinein (0.82.497)

Entscheidung des Anwenders (29.12.2026): „ja, Etikettenvorlagen anpassen, damit der Text ganz hineinpasst ja wenn nötig
zweizeilig die lesbarkeit ist auch wichtig“.

## Ursache

- Die mitgelieferten Vorlagen haben je Feld eine feste Schrift und meist eine Zeile; was länger ist, wird abgeschnitten.
- Browser, PDF, Zebra, DYMO und Zeichenfläche brechen jeweils anders um.
- Der Druck ohne Vorlage („mitgeliefert“) hat vier eigene, feste Zeichner mit eigenen Grenzen.

## Bau

1. **Neue Eigenschaft „kleinste Schrift“** (`minsize`, im Dokument `min_size`) an Feld und Freitext. Ist sie gesetzt, rechnet
   `label_fit.go` Zeilen und Schrift aus: erst volle Schrift mit den erlaubten Zeilen, dann kleiner in Schritten von 0,25 pt bis zur
   kleinsten Schrift, dann Trennen langer Wörter, erst zuletzt „…“. Nummern werden nie gekürzt, Pfade vorn. Ohne die Eigenschaft
   bleibt alles Zeichen für Zeichen wie bisher (Gleichheitsnachweis mit eingefrorenen alten Vorlagen).
2. **Alle Ausgaben nehmen diese Zeilen**: Browser, PDF, ZPL, DYMO; die Zeichenfläche rechnet in JS mit derselben Breitentabelle
   (`internal/web/testdata/label_fit.json` prüft beide Seiten).
3. **Neue Aufteilung** der festen Größen (`label_rows.go`): jede Zeile bekommt so viel Höhe, dass sie in der kleinsten Schrift die
   nötigen Zeilen fasst; der Rest vergrößert die Schrift. Mindestschrift: Hauptzeile 7 pt, übrige 6 pt; Kanban-Karte 12 und 9 pt.
   Höchstens 8 statt 4 Zeilen je Feld.
4. **Druck ohne Vorlage** zeichnet nach demselben Ausgangslayout statt mit eigenen Zeichnern.
5. **Bestand:** `Shipped.Rev` und `Shipped.Old` (Prüfsummen früherer Auslieferungen). `EnsureShipped` gibt einer unveränderten
   Vorlage einmal eine neue Revision; Geändertes, Ausgeblendetes und Gelöschtes bleibt. Keine Migration.
6. Handbuch, Änderungsprotokoll, Übersetzungen, KI-Zugang „Einrichten“ (Feld `minsize`), Vergleichsbilder.
