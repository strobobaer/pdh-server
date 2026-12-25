# Generalüberholung: Wartung und Projekt verbunden, mit Budget und Ressourcen

Stand 25.12.2026, **bestätigt** (Anwender: „passt so mit den vier Empfehlungen“).

## Ziel

Eine Generalüberholung ist eine große Wartung. Die Arbeit läuft in der Wartung, Planung und Kosten laufen im
Projekt. Beide gehören zusammen und zeigen sich gegenseitig.

Wunsch des Anwenders (25.12.2026): „Generalüberholung eine checkbox in Wartung und Projekt da verschmelzen Wartung
und Projekt zueinander unter Wartung wird ein Projekt dazu angelegt Budget Planung und resourcenpkanung“.

## Was es heute gibt

- Wartungsaufgaben mit Checkliste, Schritten, Zuständigen, geplantem Stillstand (0.82.414).
- Projekte mit Anlage, Verantwortlichem, Kostenstelle, Meilensteinen, Aufgaben und Mitgliedern.
- Zeit wird auf Wartung, Projekt und Aufgabe gebucht; Material auf den Vorgang.
- Externe Firmen aus den Partner-Stammdaten lassen sich an Vorgängen eintragen.
- **Nicht vorhanden:** Verbindung Wartung–Projekt, Budget, Ressourcenplanung am Projekt.

## Ansätze

1. **Verknüpfen (empfohlen):** Wartung und Projekt bleiben eigene Datensätze, verbunden über ein Feld am Projekt.
   Alles Bestehende (Checklisten, Meilensteine, Buchungen, Rechte) arbeitet unverändert weiter.
2. **Eigene Vorgangsart „Generalüberholung“:** eine Seite für alles, aber neue Liste, Rechte, Widgets, App und
   Schnittstelle – sehr viel Doppeltes. Verworfen, auch weil du keine neue Vorgangsart willst.
3. **Budget direkt an der Wartung, ohne Projekt:** einfacher, aber keine Meilensteine und keine Planung über
   mehrere Wartungen.

Empfehlung: Ansatz 1.

## Aufbau

### Teil 1 – Verbindung (erste Version)

- Haken **Generalüberholung** an der Wartung: legt ein Projekt an (Anlage, Titel, Verantwortlicher, Termine aus dem
  geplanten Stillstand) oder verknüpft ein vorhandenes.
- Haken am Projekt: legt eine Wartung an oder verknüpft eine vorhandene derselben Anlage.
- Ein Projekt hat höchstens eine Generalüberholung, eine Wartung höchstens ein Projekt.
- Beide Seiten zeigen die Verbindung oben mit Link und Stand.
- Haken entfernen löst nur die Verbindung; nichts wird gelöscht.
- Recht: „Wartung bearbeiten“ und „Projekte bearbeiten“, je in der Abteilung des Datensatzes. Wer die Gegenseite
  nicht sehen darf, sieht nur „verbunden“, ohne Titel und Zahlen.

### Teil 2 – Budget (zweite Version)

Reiter **Budget** am Projekt, für jedes Projekt (nicht nur Generalüberholungen):

| Kostenart | Plan | Ist |
|---|---|---|
| Material | von Hand | Materialbuchungen auf Wartung, Projekt und dessen Aufgaben |
| Eigene Arbeitszeit (Stunden und €) | von Hand | Zeitbuchungen auf dieselben Vorgänge, mit dem hinterlegten Stundensatz |
| Fremdfirmen | von Hand, je Firma | von Hand (Rechnungsbetrag, Datum, Notiz) |
| Sonstiges | von Hand | von Hand |

- Jede Buchung zählt genau einmal; laufende und unbestätigte Zeiten zählen nicht.
- Ampel: ab 80 % gelb, ab 100 % rot.
- Recht: neu „Projektbudget sehen“ und „Projektbudget bearbeiten“. Ohne Recht fehlt der Reiter.

### Teil 3 – Ressourcen (dritte Version)

Reiter **Ressourcen** am Projekt:

- Eintrag: Person, Abteilung oder Fremdfirma, Zeitraum, geplante Stunden.
- Daneben die bereits gebuchten Stunden.
- Der Planer zeigt diese Einträge und weist auf Doppelbelegung und Abwesenheit hin. Er sperrt nichts.
- Rechte wie beim Projekt; fremde Personen nur innerhalb der eigenen Abteilungsgrenze.

### Widgets

- **Generalüberholungen:** laufende und kommende mit Termin und Budget-Ampel.
- **Budget über Plan:** Projekte ab 80 %.

Beide nur mit dem jeweiligen Recht und innerhalb der Abteilungsgrenze.

## Nicht dabei

Bestellwesen, Rechnungseingang, Angebote, Gantt-Diagramm, Übernahme ins Fremdsystem.

## Entschieden (Empfehlungen bestätigt)

1. **Stundensatz:** Woher kommt der Euro-Wert der eigenen Arbeit? *Empfehlung: ein Stundensatz je Kostenstelle;
   fehlt er, zeigt das PDH nur Stunden.*
2. **Fertigstellen:** Darf die Wartung abgeschlossen werden, während das Projekt noch offen ist? *Empfehlung: ja, mit
   Hinweis; das Projekt wird von Hand abgeschlossen.*
3. **Wiederkehrende Pläne:** Soll ein Wartungsplan den Haken mitbringen können, sodass jeder Lauf ein Projekt
   anlegt? *Empfehlung: nein, der Haken wird je Wartung gesetzt.*
4. **Fremdfirmen-Kosten:** Reicht die Eingabe von Hand? *Empfehlung: ja.*

## Reihenfolge

Teil 1, Teil 2, Teil 3 – jeder als eigene Version, geprüft und gepusht.
