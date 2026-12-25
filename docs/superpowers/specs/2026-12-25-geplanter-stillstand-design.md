# Geplanter Stillstand bei Wartung und Aufgabe

Stand 25.12.2026 · bestätigt (Punkte 1–4 vom Anwender; die Festlegungen unten stammen von Claude)

## Wunsch

„Kannst du bei geplanten Wartungen, Aufgaben und Generalüberholungen einen geplanten Stillstand mit einbauen, dass bei
der Anlage eine Produktions-Stillstandsabfrage eingebaut wird.“

## Vom Anwender bestätigt

1. Bei Wartung und Aufgabe setzt man „Anlage steht dafür“ mit Zeitraum. Eine Generalüberholung ist eine große
   Wartung – keine neue Vorgangsart.
2. Die Anlage (Stamm) und der Kalender zeigen die geplanten Stillstände.
3. Beim Arbeitsbeginn fragt PDH „Steht die Anlage jetzt?“ – bei Ja beginnt ein echter Stillstand. Beim Abschluss
   fragt es „Läuft sie wieder?“ – bei Ja endet er.
4. Auswertungen (auch Grafana) trennen geplante und ungeplante Stillstände.

## Festlegungen von Claude

**Daten** (Migration 468)
- `maintenance_tasks` und `tasks`: `stop_from`, `stop_to` (beide leer oder beide gesetzt, Ende nach Beginn).
  Folgeaufträge eines Wartungsplans übernehmen den Zeitraum nicht.
- `downtimes`: `planned_kind`/`planned_id` (Vorgang) und `planned`. Ein Stillstand ist **geplant**, wenn er aus
  einem Vorgang begonnen wurde oder den Grund „Geplanter Stillstand“ hat. Die Datenbank setzt `planned` selbst.
- `planned_stop_answers`: ein „Nein“ je Vorgang, Frage und Person.

**Abfrage** – eine Regel für alle Wege, statt jeden Start- und Abschlussweg einzeln zu erweitern: PDH leitet die
offene Frage aus dem Stand ab und zeigt sie nach der Aktion bzw. beim nächsten Seitenaufruf.
- „Steht die Anlage jetzt?“: Vorgang mit Zeitraum und Anlage; an ihm läuft die eigene Zeit, oder er ist „In Arbeit“ und der Person
  zugewiesen (auf Detailseite und Terminal genügt „In Arbeit“ bzw. eine laufende Zeit); zu ihm gab es noch keinen Stillstand; an der Anlage läuft keiner.
- „Läuft sie wieder?“: Vorgang abgeschlossen, sein Stillstand läuft noch.
- Gefragt wird, wer an dieser Anlage Stillstände erfassen darf (`downtime.edit`, mit Abteilung). Außerhalb der
  Detailseite zusätzlich nur, wer an dem Vorgang Zeit gebucht oder den Stillstand begonnen hat.
- „Nein“ wird je Person gemerkt. „Später“ merkt nur im Browser, für eine halbe Stunde. Die Frage erscheint immer **nach** der Aktion
  und hält sie nie auf.
- Die Detailseite hat zusätzlich feste Knöpfe „Stillstand jetzt beginnen“ / „Anlage läuft wieder“ (auch für
  mehrtägige Arbeiten).
- Terminal: dieselben Fragen als Kasten, für Vorgänge an den Anlagen des Terminals.
- Grund des Stillstands ist „Geplanter Stillstand“, auch wenn er der Anlage nicht zugeordnet ist.
- Läuft an der Anlage schon ein Stillstand, entsteht kein zweiter.

**Zeitraum setzen:** im Vorgang (Detailseite), Recht zum Bearbeiten der Art. Er ist eine Planung und erzeugt für
sich allein keinen Stillstand.

**Anzeige:** Detailseite, Anlagenseite (Übersicht, mit Unteranlagen; laufende und kommende), Kalender (eigene Ebene
„Geplante Stillstände“).

**Auswertungen:** Seite „Stillstände“ (Summen geplant/ungeplant, Kennzeichen in der Liste, CSV), Infobildschirm,
Grafana über die neue Sicht `stat.downtimes_planned` (die vorhandenen Sichten bleiben unverändert, sonst scheitert
das erneute Anwenden der alten Migrationen nach einer Wiederherstellung).

## Nicht enthalten

App, Leitstand-Bildschirm (die Frage erscheint dort erst beim nächsten Aufruf im PDH bzw. am Terminal), Zeitraum
schon im Assistenten „Neu anlegen“, Verschieben des Zeitraums per Ziehen im Kalender.
