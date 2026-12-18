# Entwurf: Bereich „Vorgänge“ – Liste mit Detail (0.90.0 Teil 3)

Stand 26.11.2026 · Grundlage: Entwurf
`2026-11-25-einheitliche-oberflaeche-design.md` (Abschnitte 5.3, 10.1, 10.2,
10.8, 10.11, 11, 12) und die bestätigte Vorschau
`2026-11-26-rahmen-start-vorschau.html` (Ansichten Liste und Detail).
Anwender 26.11.2026 auf „Als Nächstes Teil 3 … mit ‚Geöffnet‘ und Listen mit
Detail“: „passt“. Mit „Vorschlag“ markierte Punkte hat Claude festgelegt.

## 1. Ziel

Im neuen Rahmen sehen alle Vorgangslisten gleich aus und verhalten sich gleich:
Anlage und Priorität ganz oben in jeder Zeile, Gruppen nach dem Anlagenbaum,
am breiten Bildschirm das Detail rechts daneben, alle Aktionen im Menüband.
Geöffnete Vorgänge erreicht man über „Geöffnet“ im Band „Start“. Der klassische
Rahmen bleibt, wie er ist.

## 2. Umfang

**Dabei (Vorschlag):** die fünf Arten, die schon den gemeinsamen Arbeitsbereich
nutzen (`WorkBoardPage`, `work_board.go`): **Störungen, Tickets, Aufgaben,
Wartung, Rüstzeiten.** Ein Baustein, fünf Listen.

**Danach (eigenes Paket, Vorschlag):** KVP und Projekte haben eigene Listen
(`kvp.gohtml`, `projects.gohtml`) und kommen mit dem nächsten Paket auf
denselben Baustein. Stillstände haben heute nur die Auswertung `/downtime`,
keine Einzelliste – bleiben, bis es eine gibt.

**Mit dabei:** die zwei Befunde am Leitstand (Abschnitt 8).

Keine Migration, kein neues Recht: Ansehen und Bearbeiten prüfen dieselben
Rechte wie heute (`faults.*`, `tickets.*`, `tasks.*`, `maintenance.*`,
`setup.*`, Abteilungssperre, `hasPermRec`).

## 3. Liste

Gilt für den Reiter „Vorgänge“ jeder Art (`wa-items`); Dashboard, Board,
Archiv und Regeln der Arten bleiben unverändert.

- **Zeile** (Vorschau „Liste“): oben **Anlage mit Pfad** („Werk › Halle 1 ›
  Linie 2 › Auslaufband“, am Handy vorn gekürzt mit „…“) und **Priorität** als
  Schild; darunter Titel und Nummer; rechts Status, Zuständig, Fällig
  (überfällig rot wie heute). Ohne Anlage: „ohne Anlage“.
- **Gruppieren: Infrastruktur | keine** (Umschalter im Band, Vorgabe
  Infrastruktur, je Benutzer im Browser gemerkt). Gruppen in der **Reihenfolge
  des Anlagenbaums** (wie die Seite Infrastruktur: `sortInfraNodes`),
  Unteranlagen eingerückt unter ihrer Anlage. Gruppenkopf: Pfad und Anzahl,
  aufklappbar. Vorgänge ohne Anlage am Ende.
- **Sortierung in der Gruppe** (Lesart 11.10): Priorität (kritisch → niedrig),
  dann Fälligkeit, dann Anlagedatum. Ohne Gruppierung dieselbe Reihenfolge über
  alles.
- **Ordner links** (ab 1024 px; darunter als Auswahlfeld wie heute): der
  Anlagenbaum mit Anzahl offener Vorgänge je Knoten. Auswahl filtert **immer
  mit Unteranlagen** (heute filtert `infra` nur die eine Anlage). Ersetzt das
  flache Auswahlfeld „Anlage“.
- **Filter-Reiter** über der Liste: die vorhandenen Chips (Alle offenen,
  Meine, Ohne Zuweisung, je Status, Überfällig …) mit Anzahl, unverändert in
  Inhalt und Zählung. Suche und Priorität bleiben.
- **Klassischer Rahmen:** Zeilen bekommen die Anlage mit Pfad und die neue
  Sortierung auch dort (gleicher Baustein, 5.6); Ordner, Gruppierung und
  Detail daneben nur im neuen Rahmen. *Frage A.*

## 4. Detail daneben

- **Ab 1200 px** steht neben der Liste das Detail des gewählten Vorgangs
  (Vorschau „Liste“ mit Detail). Darunter öffnet ein Klick wie heute die
  Detailseite; „Zurück zur Liste“ steht dann im Band „Start“.
- **Weg (Vorschlag, Frage B):** Ein Klick lädt die Seite neu – die Liste
  links bleibt an ihrer Stelle (Filter, Gruppe, Scrollstelle werden
  mitgegeben), rechts steht die **echte Detailseite** samt ihren Skripten, das
  Menüband zeigt die Aktionen dieses Vorgangs. Das folgt 10.2 („jeder
  Seitenwechsel lädt neu“) und vermeidet doppelte Skripte. Adresse
  `/faults?offen=<id>` (Liste mit Detail) neben `/faults/<id>` (nur Detail).
  Alternative: Detail ohne Neuladen als Ausschnitt nachladen – schneller beim
  Durchklicken, aber jedes Skript der fünf Detailseiten müsste dafür umgebaut
  werden.
- Ungespeicherte Änderungen im Detail lösen beim Wechsel die Nachfrage
  „Änderungen speichern?“ aus (11.12, vorhanden).

## 5. Aktionen im Menüband

Jede der fünf Detailseiten meldet ihre Aktionen **einmal** über `pageActions`
(10.1). Nur vorhandene Funktionen, nichts Neues:

| Band | Aktionen (je nach Recht und Zustand) |
|---|---|
| Liste (Band der Art) | Neu (öffnet den Neu-anlegen-Assistenten mit der Art), Gruppieren, Board, Archiv, Regeln |
| Detail (Band der Art) | **Fertigstellen** (`pdhComplete`; Rüstzeit: „Beenden“), Zuweisen (Reiter Bearbeiten › Beteiligte), Status (Ticket), Zeit starten am Vorgang, Protokoll/PDF (Wartung), Bearbeiten, Löschen (nur Bereichsadministrator) |
| Start | Hauptaktion der Seite: Detail „Fertigstellen“, Liste „Neu“ (11.10) |

- Im neuen Rahmen entfallen die doppelten Knöpfe im Inhalt (Karte `work-do`,
  Kopfknöpfe Bearbeiten/Löschen, `md-do`); im klassischen Rahmen bleiben sie
  unverändert (`TestClassicTopbarUnchanged`, Seiten pixelgleich).
- In der Liste bleiben die Knöpfe der Aufklappzeile (`data-rx-done` …) – wie
  am Terminal (10.11).
- `TestFrameHasWizards` prüft: jede der fünf Detailseiten hat im Menüband
  „Fertigstellen“, jede Liste „Neu“.

## 6. „Geöffnet“ im Band Start

- Dropdown **„Geöffnet“** (Entscheidung 11.8 Punkt 1): die zuletzt geöffneten
  Vorgänge, höchstens 10, neueste oben, je mit Art, Nummer, Titel und ×
  zum Schließen; „Alle schließen“.
- Gemerkt im Browser je Benutzer (lokaler Speicher, 10.2). Ein Vorgang, den
  man nicht mehr sehen darf oder der gelöscht ist, verschwindet beim Öffnen
  mit einer Meldung in der Statusleiste.
- Strg+K findet zusätzlich Vorgänge nach Nummer und Titel (heute nur Seiten
  und Anlagen), mit denselben Rechten wie die Listen.

## 7. Handy und Terminal

- Liste ohne Ordner, Gruppen bleiben (Gruppenkopf mit gekürztem Pfad), Detail
  als eigene Seite.
- Terminal und Easy bleiben unverändert.

## 8. Leitstand (Befunde vom 26.11.2026)

- Im neuen Rahmen ohne Anmeldung zeigt die eigene Kopfleiste des Leitstands
  rechts **nicht** mehr „Anmelden“ – nur die Ecke links unten (11.10).
- Die Ecke bekommt unten Platz (Abstand am Seitenende), damit sie nichts
  verdeckt, z. B. die Legende des Zeitstrahls.

## 9. Prüfung

- Tests: Zeilen mit Pfad, Gruppen in Baumreihenfolge mit Unteranlagen,
  Ordnerfilter mit Unteranlagen, Sortierung nach Priorität, Rechte (fremde
  Abteilung erscheint weder in Liste, Ordnerzahl, „Geöffnet“ noch Strg+K),
  Aktionen je Recht im Band, klassischer Rahmen unverändert, Wächter
  `TestFrameHasWizards`.
- Browser: fünf Arten, Liste und Detail daneben, Fiori/Fluent, hell/dunkel,
  320–1366 px, 120–160 %; beide Assistenten öffnen; Nachfrage beim Wechsel.
- Version: nächste Korrekturversion (0.82.69), Handbuch-Kapitel „Neue
  Oberfläche“ und die Kapitel der Arten, CHANGELOG.

## 10. Fragen an den Anwender

- **A.** Anlage mit Pfad und neue Sortierung (Priorität zuerst) auch im
  klassischen Rahmen? Vorschlag: ja – heute steht dort nur der Anlagenname
  und sortiert wird nach Fälligkeit.
- **B.** Detail daneben per Neuladen (Vorschlag) oder ohne Neuladen?
- **C.** KVP und Projekte im nächsten Paket (Vorschlag) oder gleich mit?
