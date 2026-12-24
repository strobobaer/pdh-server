# Produktionszeit: Dauern, Zeitbuchungen, Ausnahmen kopieren

Stand 24.12.2026 · vom Anwender bestätigt (mit der Änderung zu Punkt 4)

## Worum es geht

Dauern sollen die Zeit zählen, in der die Anlage produzieren sollte. Wochenenden und Feiertage zählen nicht.
Arbeit in der produktionsfreien Zeit bleibt möglich und wird anders gewertet (Anwender 24.12.2026).

## Stand heute

- Arbeitszeiten je Anlage mit Schichten, Pausen, Ausnahmen, Vererbung (`internal/web/work_times.go`).
- Die Stillstandsauswertung im PDH zählt schon nur innerhalb dieser Zeiten; ohne Zeiten rechnet sie die ganze Zeit.
- Feiertage und Betriebsruhe kennt `internal/core/workdays`, die Arbeitszeiten nutzen sie nicht.
- Grafana (`stat.downtimes`) rechnet rund um die Uhr.
- Kopieren gibt es je Wochentag, nicht für Ausnahmen.

## 1. Produktionszeit (eine Regel für alles)

Für eine Anlage gilt an einem Tag, in dieser Reihenfolge:

1. **Ausnahme** der Anlage (oder geerbt) für das Datum: geschlossen oder abweichende Schichten.
2. Sonst **Feiertag** (Bundesland aus den Einstellungen) oder **Betriebsruhe**: keine Produktionszeit.
3. Sonst die **Wochenzeiten** der Anlage, geerbt von oben. Sind dort Samstag oder Sonntag eingetragen, zählen sie.
4. Ohne jede Eintragung die **Vorgabe**: Mo–Fr 07:00–14:30, Pause 12:00–12:30.

- Die Vorgabe ist in den Einstellungen änderbar.
- Eine Schicht über Mitternacht endet vor einem Feiertag um Mitternacht (wie heute bei „geschlossen“).
- Anlagen, die an Feiertagen laufen, brauchen dafür eine Ausnahme.
- Datensätze ohne Anlage rechnen mit der Vorgabe.

## 2. Dauern

- Stillstände und Vorgänge (Störung, Ticket, Auftrag) zeigen zwei Werte: **Produktionszeit** (vorn, gilt in
  Auswertungen) und **Dauer nach Uhrzeit** (daneben). Zeitstempel bleiben unverändert.
- Gilt für Detailseiten, Listen, Auswertungen, Widgets und die Grafana-Dashboards.

## 3. Zeitbuchungen

- Jede Buchung wird automatisch geteilt in **während der Produktion** und **produktionsfrei**. Anlage: die der
  Buchung, sonst die des Vorgangs, sonst die Vorgabe.
- **Faktoren** für produktionsfreie Stunden: werktags, Samstag, Sonntag, Feiertag. Vorgabe überall 100 %
  (ohne Wirkung, bis jemand etwas einträgt).
- Die Faktoren wirken auf „gewertete Stunden“ und Kosten in den Auswertungen. **Zeitkonto und Anwesenheit
  bleiben unverändert** (Vorschlag, bitte prüfen).

## 4. Kennzeichen „geplant in produktionsfreier Zeit“

- Am Vorgang setzbar. Er zählt dann nicht als Störung, sondern wird als „geplant“ getrennt ausgewiesen.
- Reicht die Arbeit in die Produktionszeit, ist das **nicht von selbst ein Stillstand** (Anwender 24.12.2026).
  Als Stillstand zählt nur, was als Stillstand erfasst ist, und davon der Teil in der Produktionszeit.
- Die Zeitbuchungen der Arbeit werden trotzdem nach Punkt 3 in „während der Produktion“ und „produktionsfrei“
  geteilt.

## 5. Ausnahmen kopieren

- Im Reiter „Arbeitszeiten“ je Ausnahme: **Auf weitere Daten kopieren** – einzelne Daten oder ein Zeitraum
  (von–bis, mit Wochentagsauswahl).
- Vorhandene Ausnahmen an den Zieltagen werden nach Rückfrage ersetzt.

## Rechte

- Vorgabe-Zeiten: Instandhaltungs-Administrator. Faktoren: Zeiterfassungs-Administrator.
- Kennzeichen „geplant“: eigenes neues Recht, anfangs für alle Rollen, die Vorgänge bearbeiten dürfen.
- Ausnahmen kopieren: wie Arbeitszeiten ändern.

## Nicht Ziel

- Keine Änderung an gebuchten Zeiten, am Zeitkonto oder an Zeitstempeln.
- Kein Lohn- oder Zuschlagsmodul; die Faktoren dienen den Auswertungen.

## Wege und Wahl

| Weg | Dafür | Dagegen |
|---|---|---|
| A: Produktionsminuten an jedem Datensatz speichern | einfache Abfragen | bei jeder Änderung der Zeiten alles nachrechnen |
| B: Rechenfunktion in der Datenbank | immer aktuell | Regel zweimal (Datenbank und Programm), Feiertage fehlen dort |
| **C: PDH schreibt einen Kalender der Produktionszeiträume, alle lesen ihn** | eine Regel, auch für Grafana | Kalender muss bei Änderungen neu aufgebaut werden |

Gewählt: **C** (Entscheidung von Claude; die Bedienung ändert sich dadurch nicht). Neu aufgebaut wird bei
Änderung von Arbeitszeiten, Anlagenbaum, Bundesland, Betriebsruhe oder Vorgabe und einmal nachts.

**Folge:** Ändern sich Arbeitszeiten, ändern sich auch zurückliegende Auswertungen (wie heute bei der
Stillstandsauswertung).

## Pakete

1. Produktionszeit samt Vorgabe und Feiertagen, Dauern im PDH, Ausnahmen kopieren.
2. Grafana-Dashboards auf Produktionszeit.
3. Zeitbuchungen: Aufteilung und Faktoren.
4. Kennzeichen „geplant in produktionsfreier Zeit“.

Jedes Paket mit Handbuch, Änderungsprotokoll und Tests (Feiertag, Wochenende, Sommerzeit, Mitternachtsschicht,
Vererbung, ohne Eintragung).
