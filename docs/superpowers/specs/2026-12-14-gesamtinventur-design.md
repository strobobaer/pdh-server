# Entwurf: Gesamtinventur mit Abteilungsteilen und Stichprobe (14.12.2026)

Vom Anwender am 14.12.2026 freigegeben („Passt“). Gebaut wird nach der Freigabe des Inventur-Nachweises.

Baut auf „Inventur Paket A – Nachweis“ (`2026-12-09-inventur-nachweis-design.md`) auf. Alle Regeln von dort gelten
weiter (festgeschriebenes Lagerbuch, Nummern, Bestätigung der Zählenden, Protokoll, Original und Kopie).

## Zweck (Ablauf des Anwenders)

Jede Abteilung zählt ihren Teil und lädt ihn hoch. Der Inventurprüfer prüft stichprobenartig wertvolle Positionen.
Danach werden die Differenzen gebucht und die Buchungssperre des Bereichs aufgehoben. Ist alles gescannt und
gebucht, beendet der Prüfer die Inventur und legt den nächsten Termin fest.

## Entschieden vom Anwender

- **Weg A:** eine Gesamtinventur als Klammer mit einem Teil je Abteilung.
- **Stichprobe:** zufällig aus den Positionen ab einer Wertgrenze; Wertgrenze und Anteil stellt der Prüfer ein.
  0 € und 100 % heißt alles; 500 € und 10 % heißt 10 % der Positionen ab 500 € Positionswert.
- Nach der Prüfung Differenzen buchen und Sperre aufheben; der Prüfer beendet und setzt den nächsten Termin.

## Ansätze

| Ansatz | Bewertung |
|---|---|
| **A: Klammer mit Teilen; ein Teil ist eine Inventur wie heute** | Gewählt (Anwender): Sperre, Buchung, Protokoll und Siegel bleiben je Teil. |
| B: eine Inventur, die bereichsweise gebucht wird | Verworfen: Buchungskern neu, Protokoll in Stücken. |

## Ablauf

1. **Anlegen** (Prüfer): Bezeichnung, **Stichtag** (Vorgabe heute), Wertgrenze (€) und Anteil (%). PDH zeigt die
   Teile: je Abteilung alle Lagerorte, die ihr heute zugeordnet sind (vererbt; ein Unterort mit eigener anderer
   Abteilung gehört zu jener). Lagerorte ohne Abteilung bilden den Teil „ohne Abteilung“. Noch ist nichts gesperrt.
2. **Teil starten und zählen** (Abteilung): Jede Abteilung startet ihren Teil selbst. Erst dann wird das Soll
   festgehalten und sind die Lagerorte des Teils gesperrt; gezählt wird wie heute. Ist ein Lagerort schon in einer
   offenen Inventur, startet der Teil nicht und der Ort wird genannt.
3. **Teil abgeben** (Abteilung): wenn alles gezählt ist und die Zählenden bestätigt haben. Ein unterschriebener Scan
   kann angehängt werden. Danach lässt sich nicht mehr zählen.
4. **Prüfen** (Prüfer): PDH lost beim Abgeben die Stichprobe aus. Der Prüfer zählt jede ausgeloste Position selbst
   – **blind**: Er sieht weder den Sollbestand noch die Menge der Abteilung – und kann weitere Positionen von Hand
   dazunehmen. Er kann den Teil mit Begründung **zurückgeben** (die Abteilung
   zählt nach und gibt erneut ab).
5. **Buchen**: erst möglich, wenn alle ausgelosten Positionen geprüft sind. Die Differenzen werden gebucht, die
   Sperre dieses Teils endet, das Protokoll des Teils entsteht – auch wenn andere Teile noch zählen.
6. **Beenden** (Prüfer): ab dem Stichtag, wenn jeder Teil gebucht oder mit Begründung ausgelassen ist (auch nie
   gestartete Teile). Er trägt den
   **nächsten Termin** ein. Danach entsteht das Gesamtprotokoll (Teile, Werte, Differenzen, Stichproben,
   Abbrüche) mit Prüfsumme, nach der Regel Original/Kopie.

## Stichtag

- Zeitnah gezählt ist höchstens **10 Tage vor oder nach dem Stichtag** (R 5.3 Abs. 1 EStR, „in der Regel“). Wird
  außerhalb gestartet oder gezählt, warnt PDH und verlangt eine Begründung; das Protokoll kennzeichnet den Teil.
- Das Gesamtprotokoll rechnet je Position den **Bestand zum Stichtag**: gezählte Menge, bereinigt um die
  Bewegungen aus dem Lagerbuch zwischen Zählung und Stichtag.

## Vollständigkeit

Das Gesamtprotokoll listet jeden nicht gezählten Lagerort mit Grund und ist dann deutlich als **„unvollständig“**
gekennzeichnet. Es nennt, was die Inventur nicht erfasst: ausgegebene Betriebsmittel und an Anlagen gebuchte Teile.

## Stichprobe

- Sie ist eine **Kontrolle der Zählung**, keine Stichprobeninventur nach § 241 Abs. 1 HGB: Gezählt wird immer
  alles. Protokoll und Handbuch sagen das so.

- **Positionswert** = Menge × Preis, dabei die größere Menge aus Soll und gezählt, damit ein Fehlbestand die
  Position nicht aus der Prüfung nimmt (Festlegung des Bauenden). Teile ohne Preis haben den Wert 0 € und sind nur
  bei Wertgrenze 0 dabei.
- Gezogen wird je Teil: der Anteil der Positionen mit Wert ≥ Wertgrenze, **aufgerundet** (mindestens eine, wenn es
  solche gibt und der Anteil über 0 ist).
- Die Ziehung geschieht genau einmal, serverseitig mit Zufall, und wird mit Wertgrenze, Anteil, Grundmenge und
  Zeitpunkt festgeschrieben. Nach Zurückgeben bleiben die gezogenen Positionen; neue Ziehung gibt es nicht.
- Wertgrenze und Anteil ändert der Prüfer, solange noch kein Teil abgegeben ist; jede Änderung steht im Verlauf.
- Vor dem Abgeben ist nicht zu sehen, was geprüft wird.
- Der Prüfer zählt blind.
- **Abweichung:** Zählt der Prüfer etwas anderes, gilt seine Menge beim Buchen; beide Werte stehen im Protokoll.
- Wer eine Position selbst gezählt hat, darf sie nicht prüfen.

## Nächster Termin

Datum am Abschluss. Die Inventurübersicht zeigt ihn, und wer das Prüfrecht überall hat, bekommt 30 Tage vorher eine
Benachrichtigung (einstellbar unter den Inventur-Einstellungen bzw. am Termin selbst). Das PDH legt die nächste
Inventur nicht von selbst an.

## Rechte

- Neu `inventory.review` („Inventur prüfen“), mit Abteilungsebene. Zunächst bei Administrator und
  Lager-Administratoren.
  Anlegen, Wertgrenze/Anteil und Beenden brauchen es überall; Prüfen und Zurückgeben eines Teils in dessen
  Abteilung.
- Zählen, Abgeben und Scan: wie heute `inventory.book` an den Orten des Teils.
- Buchen eines Teils: wie heute (`inventory.book` an allen Orten, `inventory.correct` je Differenz); zusätzlich muss
  die Prüfung abgeschlossen sein.

## Einzel-Inventuren

Eine Inventur eines einzelnen Lagerorts ohne Klammer bleibt möglich wie heute, ohne Abgeben und Stichprobe
(Festlegung des Bauenden).

## Nachweis

Ziehung, Prüfmengen, Abgeben, Zurückgeben und Beenden sind nur fortschreibbar wie die
Zähleinträge und gehen in Verlauf und Siegel ein. Der nächste Termin wird beim Beenden festgelegt und mit dem
Bericht festgeschrieben (Datenbank-Auslöser, Migration 346); eine Terminänderung gibt es nicht – die Erinnerung
nennt den Termin aus dem Bericht. Wird später ein früherer Termin nötig, legt man die nächste Gesamtinventur an.

## Nicht-Ziele

Inventurplan mit rollierender Inventur und Abdeckung (Paket B), schwundanfällige Teile, Hochrechnung des
Stichprobenfehlers, automatisches Anlegen zum Termin.

## Oberfläche

Übersicht zeigt Gesamtinventuren mit Stand je Teil; Seite der Gesamtinventur (Teile, Stichprobe, Beenden); am Teil
die Zählliste mit „Abgeben“ und Prüfspalte. Handscanner und Handy wie bei der Zählliste. Beide Rahmen, Fiori/Fluent
hell und dunkel, Handbuch, Änderungsprotokoll, Übersetzungen. Migration nach den reservierten Nummern (ab 286,
beim Merge prüfen).

## Festlegungen nach der Gegenprüfung (Bauender, vom Anwender änderbar)

- **Zurückgeben:** Die Prüfmengen des Teils verfallen (bleiben im Verlauf), dieselben Positionen werden erneut
  geprüft. Später ergänzte Positionen werden nicht nachgelost, der Prüfer kann sie von Hand dazunehmen.
- **Abgebrochener Teil** kann in derselben Gesamtinventur neu angelegt werden.
- **Storno eines gebuchten Teils** vor dem Beenden: Der Teil gilt wieder als offen (neu zählen oder mit Grund
  auslassen). Nach dem Beenden entsteht ein Nachtrag zum Gesamtprotokoll.
- **Teil „ohne Abteilung“:** zählen und buchen nur mit Recht überall.
- **Selbst gezählt** heißt: irgendein Zähleintrag der Person an der Position; dann prüft ein anderer Prüfer.
- **Prüfmengen** werden getrennt von den Zählmengen gespeichert; beim Buchen gilt die wirksame Menge.
- **Preis** für den Positionswert: Stammpreis bei der Ziehung, mit Menge und Wert festgeschrieben.
- **Bestätigung** mit Ausnahmegrund geschieht beim Abgeben und wird beim Buchen nicht erneut verlangt.
- **Zuschnitt** (Lagerorte und Abteilungsname) wird beim Anlegen des Teils gespeichert.
- **Prüfpflicht** gilt für jeden Buchungsweg (Seite, Fenster, Schnittstelle).
- **Erinnerung:** Vorlauf als Feld beim Beenden (Vorgabe 30 Tage); eine neuere Gesamtinventur erledigt den Termin.

## Was der Umbau berührt

Größer als eine Klammer: Die Buchungssperre muss je Ort die **nächstliegende** Inventur nehmen (heute sperrt ein
Oberort alle Unterorte), neue Zustände und Tabellen brauchen Ergänzungen in den Auslösern und Siegeln, und der
Prüfer braucht eigene Zugriffswege.

## Dem Bauenden überlassen

Tabellenaufbau; wie ein Teil mit mehreren getrennten Lagerortästen als eine Inventur angelegt wird (heute:
von–bis eines Bereichs, gespeichert als Liste der Orte); Gestaltung der Seiten.
