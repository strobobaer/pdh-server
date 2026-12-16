# Vorgänge: Lesebereich wie Outlook, Meldungen ergänzen – Entwurf

Stand 08.12.2026, Branch `feature/vorgang-lesebereich`.

Bestätigt vom Anwender am 08.12.2026 („passt“).

## Anlass (Anwender 08.12.2026, wörtlich)

- „in der listendarstellung der Vorgönge fehlen die Kommentare, mitteilungen meldungen massnahmen ursachen als liste wenn ein vorgang ausgewählt ist“
- Auf die Frage nach „Mitteilungen“: „als spalte neben dem Vorgang typen der meldungen farblich gekennzeichnet. wie in outlook eben“, gemeint sind Chat-Nachrichten zum Vorgang, Verlauf (Historie) und verknüpfte Störmeldungen. Darstellung: „Abschnitte untereinander“.
- „es soll auch wenn ich im Kachelmodus bin bei angewählter kachel unten die möglichkeit bestehen eine Meldung zu ergänzen und alle zum Vorgang gehörenden Meldungen sollen dort wie eben beschrieben aufgeführt werden (text, zeitpunkt, art, meldender)“. Kachelmodus heißt dabei „beides“: das Board und die Kacheln (Widgets) auf Startseite und Leitstand.
- „Meldung ergänzen“ mit den Arten: Kommentar, Maßnahme, Ursache.
- Nachtrag: „auch soll der Kachelmodus in den cockpits im Anlagen stamm in der Infrastruktur, bei eingabe einer Lösung nachfragen ob der Vorgang beendet werden soll dann den assistenten dafür starten bei nein nicht“

## Bestand

- Im neuen Rahmen klappt die Vorgangsliste eine Kurzansicht unter der Zeile auf (`work_brief.go`, `widgets/work_brief.gohtml`, `pdh-tree.js`, seit 0.82.99). Sie zeigt Eckdaten, die Beschreibung und die letzten 3 Maßnahmen.
- Die Tabellen dazu:
  - Maßnahmen: `fault_actions`, `ticket_actions`, `task_actions`, `maintenance_task_actions`.
  - Kommentare: nur `fault_comments` und `ticket_comments`.
  - Ursache: Feld `root_cause` am Vorgang (Störung, Ticket, Aufgabe; prüfen, ob Wartung es hat).
  - Dazu kommen der Chat (`chat_message_links`), die Historie (Reiter Historie, seit 0.82.2 sortierbar) und Verknüpfungen zwischen Vorgängen.
- Board: `work_board.go` und `pdh-board.js`, Karten in Spalten, Auswahl und Ziehen seit 0.82.93.

## Ziel

### Ein Baustein „Meldungen des Vorgangs“

Der Baustein heißt `widgets/work_feed.gohtml` mit `work_feed.go` und wird überall gleich eingesetzt.

- Kopf: Status, Priorität, Anlage, Zuständig, Termin und Beschreibung.
- Abschnitte untereinander, jeweils mit Anzahl und den neuesten Einträgen zuerst:
  1. Maßnahmen
  2. Ursache und Lösung
  3. Kommentare
  4. Chat-Nachrichten zum Vorgang
  5. Verknüpfte Störmeldungen und Vorgänge
  6. Verlauf
- Jeder Eintrag zeigt Text, Zeitpunkt, Art als farbiges Schild und Meldenden.
- Je Abschnitt erscheinen 20 Einträge, danach „Weitere laden“.
- Leere Abschnitte werden zusammengeklappt mit „keine“ gezeigt.
- Die Farben der Schilder kommen nur aus den Tokens: Maßnahme `--ok`, Ursache `--warn`, Kommentar `--info`, Störmeldung `--err`, Verlauf `--muted`, Chat mit einem eigenen Token in `tokens.css`. Sie gelten in beiden Stilen und hell und dunkel.

### „Meldung ergänzen“ am Fuß des Bausteins

Das Feld steht unter dem Baustein, aber nur, wenn die Person schreiben darf (siehe Rechte).

- Bedienelemente: Auswahl der Art (Kommentar | Maßnahme | Ursache | Lösung), ein Textfeld und „Hinzufügen“.
- Danach lädt der Baustein neu und der neue Eintrag steht oben.
- Kommentar und Maßnahme legen je einen neuen Eintrag an.
- Ursache ergänzt das Feld `root_cause`. Vorhandener Text bleibt erhalten, der neue Text kommt in einer eigenen Zeile mit Datum und Name dazu. Die Änderung steht im Verlauf.
- Lösung ergänzt das Feld Lösung des Vorgangs, genau wie die Ursache: mit Datum und Name, im Verlauf. Danach fragt das PDH „Vorgang jetzt beenden?“.
  - **Ja** öffnet den Fertigstellen-Assistenten dieses Vorgangs, mit der eingetragenen Lösung vorbelegt. Der Assistent prüft wie bisher Recht, Material und Zeit.
  - **Nein** schließt nur die Frage, der Vorgang bleibt offen.
  - Ohne Recht zum Fertigstellen und bei einem schon erledigten Vorgang entfällt die Frage.
- Kommentare auch bei Aufgaben und Wartung: neue Tabellen `task_comments` und `maintenance_task_comments` per Migration, gleich gebaut wie `fault_comments`. Rüstzeiten bekommen keine Meldungen, dort entfällt das Feld.
- An archivierten Vorgängen gibt es kein Feld, dort gilt der Schreibschutz 423 wie bisher.
- Am Spiegel und während der Wartung gilt `mirrorGate`.

### Wo der Baustein erscheint

1. **Vorgangsliste, ab 1200 px Breite:** eine eigene Spalte rechts neben der Liste wie der Lesebereich in Outlook.
   - Ein Klick auf eine Zeile füllt die Spalte, ein Doppelklick oder „Öffnen“ zeigt die Detailseite.
   - Schmaler als 1200 px klappt der Baustein wie heute unter der Zeile auf.
2. **Board:** Eine angewählte Karte zeigt den Baustein in einem Bereich unten.
   - Bei Mehrfachauswahl zeigt der Bereich „N Vorgänge gewählt“, keinen Baustein.
3. **Cockpit der Anlage (Infrastruktur):** Die Vorgänge einer Anlage, im Cockpit und im Reiter „Vorgänge“, zeigen den Baustein in der Kachel- bzw. Kartenansicht unten, wie im Board.
4. **Kacheln auf Startseite und Leitstand:** Ein Klick auf einen Vorgang in einem Listen-Widget zeigt den Baustein unten im Widget bzw. darunter.
   - Ohne Anmeldung (Leitstand als Gast) gibt es nur den Lesebereich, wenn die Sicht des Leitstands es heute schon erlaubt, und nie das Feld „Meldung ergänzen“.

## Rechte

Kein neues Recht.

- **Lesen:** dieselbe Sicht wie auf der Detailseite (`recordInScope`, `canViewRec`, `workKindViewOK`).
  - Chat-Nachrichten nur, wenn die Person sie im Chat sehen darf.
  - Verknüpfte Vorgänge nur mit Sicht auf deren Art und Abteilung.
  - Der Verlauf folgt der Regel der Historie.
- **Schreiben:** dieselben Rechte wie die vorhandenen Wege auf der Detailseite für Kommentar, Maßnahme und Ursache (je Art, `hasPermRec` bzw. Beteiligung).
  - Die neuen Kommentar-Tabellen für Aufgaben und Wartung bekommen die Regel der Maßnahmen ihrer Art.
  - Graue Tasten erhalten einen Grund.

## Nicht-Ziele

- Keine Knöpfe im Lesebereich außer „Meldung ergänzen“. Alles andere bleibt im Menüband.
- Kein neues Benachrichtigungssystem. Neue Kommentare melden sich so, wie die vorhandenen Kommentare es heute tun.
- Der klassische Rahmen bleibt unverändert (Goldens).

## Version und Ablauf

- Nächste Korrekturversion beim Merge, eine Migration (Kommentare für Aufgaben und Wartung).
- Handbuch (Vorgänge, Board, Startseite) und Änderungsprotokoll werden nachgezogen.
- Browserprüfung in Fiori/Fluent, hell/dunkel, 320–1366 px, ab 1200 px auch der Lesebereich.

## Dem Bauenden überlassen

- Genaue Abfragen je Abschnitt.
- Seitenmarke für „Weitere laden“.
- Wie `pdh-tree.js` und `pdh-board.js` den Baustein laden. Vorgabe: ein Weg `GET /work/{kind}/{id}/feed` und ein Weg `POST /work/{kind}/{id}/feed`.
