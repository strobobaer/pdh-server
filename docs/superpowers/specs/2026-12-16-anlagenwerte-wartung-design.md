# Anlagenwerte in der Wartung – Entwurf

Stand 16.12.2026. Status: **vom Anwender bestätigt, mit Änderungen** (F2, F4, F5, F6 – siehe
Abschnitt 8). Migration 351 und Version 0.82.204 (vorläufig, beim Zusammenführen prüfen).

## 1. Wunsch

> „Was noch benötigt wird ist eine Verknüpfung von Anlage Wartung Checkliste Werteingabe die
> vorzulaufen im Anlagenstamm eigener Feldsatz gespeichert wird, der Anlage zugewiesen z.B.
> Betriebsstunden, Ölstand usw. Also einen anlagenspezifischen Feldsatz, der bei
> Wartungsaufträgen abgefragt wird, sortiert nach Zyklus.“

## 2. Modell

Feldsätze werden wiederverwendet: Ein Feld eines Anlagen-Feldsatzes wird mit „In der Wartung
abfragen“ zur **Messgröße**. Der aktuelle Wert bleibt in den Feldsätzen, neu ist der Verlauf
(`asset_readings`, ein Speicher für Wartung, Handeintrag, Betriebsstunden und Tankungen).

Angaben je Messgröße (Vorgabe am Feld, je Anlage überschreibbar oder abschaltbar):

- **Art:** Zählerstand (nur steigend), Messwert, Zustand (Auswahl, Ja/Nein), Verbrauch
  (z. B. Tankung), Text.
- Einheit (vom Feld), Min/Max, bei Zustand die auffälligen Werte, beim Zählerstand der größte
  Anstieg je Tag.
- **Zyklus, wählbar:** bei jeder Wartung, **Zeitintervall** (alle N Tage/Wochen/Monate/Jahre)
  **oder Zählerwert** einer Zähler-Messgröße derselben Anlage (alle 500 Betriebsstunden,
  alle 10 000 m).
- **Pflicht** (Vorgabe nein).
- **Ticket erzeugen** (Vorgabe nein) und zuständige Gruppe.

## 3. Ablauf im Wartungsauftrag

- Das PDH hängt die **fälligen** Messgrößen der Anlage (beim Rundgang: je Station) als Punkte an:
  Gruppe „Anlagenwerte“, sortiert von kurzem zu langem Zyklus. Fällig ist: bei jeder Wartung;
  Zeitintervall seit dem letzten Wert abgelaufen; Zähler seit dem letzten Wert um N gestiegen;
  oder noch kein Wert.
- Ein Checklisten-Punkt kann zusätzlich gezielt auf ein Feld zeigen; dann erscheint die
  Messgröße nicht doppelt.
- Am Punkt stehen Vorwert, Datum, Person, Grenzen.
- Speichern je Punkt wie bisher; dabei entsteht oder ändert sich genau ein Verlaufseintrag.
- Pflichtpunkte sperren das Fertigstellen.
- Terminal und Leitstand nutzen den Fertigstellen-Assistenten; die App bekommt die Punkte über
  die vorhandene Schnittstelle.

## 4. Zählerbasierte Wartung (Änderung F2)

Ein Wartungsplan richtet sich nach **Zeit oder Zähler**:

- **Alle N:** fällig, wenn der Zähler seit dem Ausgangswert um N gestiegen ist.
- **Ab Wert** (Abnutzung): fällig, wenn der Wert N erreicht; erneut erst, nachdem er darunter lag.

Der Auftrag entsteht wie beim Zeitintervall (höchstens ein offener je Plan), sofort beim
Eintragen des Werts oder beim stündlichen Abgleich. Beim Erledigen wird der Ausgangswert auf den
letzten Stand fortgeschrieben. Zählerpläne haben keinen Jahresplan.

**Plausibilität:** Ein Zähler wird nie kleiner. Ausweg ist „Zähler getauscht oder
zurückgesetzt“ mit Grund; der bis dahin gelaufene Anteil bleibt am Plan erhalten. Ein Anstieg
über dem Höchstwert je Tag fragt nach.

## 5. Grenzverletzung (Änderung F4)

Werte außerhalb der Grenzen werden gespeichert und rot markiert. Hat die Messgröße den Haken
„Ticket erzeugen“, legt das PDH selbst ein Ticket an der Anlage an: höchstens ein offenes je
Anlage und Messgröße (eine weitere Verletzung wird als Kommentar vermerkt), mit Herkunft und
Verlauf. Gruppe: die an der Messgröße gewählte, nur ohne sie die an der Anlage, sonst die
Instandhaltung (Vorgabe unter Verwaltung → Feldsätze, sonst eine Gruppe mit „Instandhaltung“ im Namen).

## 5a. Fällige Messung löst allein einen Auftrag aus

Je Messgröße (Vorgabe aus), je Anlage übersteuerbar, nur bei Zeit- oder Zählerzyklus. Stündlich und
nach jedem neuen Wert: Ist die Messung fällig und fragt sie kein offener Auftrag und kein Plantermin
der nächsten 7 Tage ab, entsteht ein Wartungsauftrag (Inspektion, fällig heute, Gruppe wie beim
Ticket). Höchstens ein offener je Anlage. Ein Abschluss ohne Wert zählt wie eine Messung, damit er
nicht sofort wiederkommt. Am Spiegel und in der Wartungssperre läuft nichts; inaktive Anlagen und
Anlagen im Bau (auch über eine übergeordnete) ruhen.

## 6. Anlagenstamm und Rechte

Reiter „Messwerte“: je Größe letzter Wert, Liste mit Differenz und Quelle, Diagramm mit Grenzen,
CSV, „Wert eintragen“, „Ungültig“ (Storno mit Grund), Einstellungen je Anlage.

| Tätigkeit | Recht (je Anlage) |
|---|---|
| Messangaben definieren | `fieldsets.manage` |
| Angaben je Anlage | `infrastructure.edit` |
| Werte im Auftrag | wie die übrigen Prüfpunkte |
| Werte von Hand, Zählertausch, eigene Werte stornieren | neu `infrastructure.readings` oder `infrastructure.edit` |
| Fremde Werte stornieren | `infrastructure.edit` |
| Ansehen | wer die Anlage sieht (Abteilung, „Im Bau“) |

## 7. Später

Werte aus Konnektoren (Import-Vorbelegung), Export ins Energiemanagement, eigene Anzeige in der
App (Vorwert, Auswahl).

## 8. Entscheidungen des Anwenders

- F1 Vorwert beim Eingeben und Verlauf an der Anlage.
- F2 (geändert) Zyklus wählbar: Zeitintervall oder Zählerwert; Fälligkeit auch zählerbasiert.
- F3 Fällige Werte erscheinen automatisch in jedem Wartungsauftrag der Anlage.
- F4 (geändert) Bei Grenzverletzung automatisch ein Ticket, je Messgröße einstellbar.
- F5 Pflicht je Messgröße, Vorgabe nein.
- F6 Betriebsstunden und Tankungen gehören dazu; ein Speicher.
- F7 Eine fällige Messung kann allein einen Auftrag auslösen, je Messwert wählbar (Vorgabe aus).
- F8 Ticket an die Instandhaltung; die Gruppe ist im Messwert-Stamm auswählbar.
