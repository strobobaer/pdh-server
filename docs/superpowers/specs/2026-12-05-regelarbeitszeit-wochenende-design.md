# Regelarbeitszeit, Prüfung beim Buchen und Wochenende als Sonderdienst – Entwurf

Stand: 05.12.2026, auf `main` 0.82.110. Wunsch des Anwenders vom 05.12.2026.
**Vom Anwender am 05.12.2026 bestätigt („passt“)** – samt der Vergabe der drei
neuen Rechte (Abschnitt 11) und der Grundlage „Beides“ (Antwort „C“).

## 1. Anlass und Ziel

Wörtlich (Anwender):

- Zeiterfassung: „eine Regelarbeitszeit hinterlegt … Eine max Schwelle und eine
  Warnungsschwelle. Überschreiten der Regel- und Max-Zeiten bedarf eine
  zusätzliche Bestätigung und wird dem Vorgesetzten mitgeteilt zur Genehmigung.“
- „Beim Buchen der Arbeitszeit auf Plausibilität prüfen.“
- Termine: „bei Wartung und Vorgängen ist das Wochenende als Sonderdienst zu
  berücksichtigen. An diesen Tagen werden nur Aufgaben erlaubt, Störungen werden
  erfasst, allerdings erst am nächsten Wochenarbeitstag als Termin gesetzt.“

Ziel: Niemand bucht unbemerkt mehr als vereinbart, unsinnige Buchungen fallen
beim Buchen auf, und am Wochenende wird nur geplant, was als Sonderdienst
gewollt ist.

**Nicht-Ziele:** Lohnabrechnung, Überstundenkonto, Zuschläge, Schichtmodelle je
Person, gesetzliche Pausenregeln.

**Was das Paket zum Fehlschlag machen würde:** Eine Zeit geht verloren, weil
eine Prüfung sie abweist und niemand es merkt. Ein Vorgang lässt sich am
Wochenende nicht erfassen. Ein Update verlangt plötzlich von allen
Bestätigungen, ohne dass jemand Werte eingestellt hat.

## 2. Bestand (Erhebung 05.12.2026)

- **Zeitbuchungen** (`time_entries`) entstehen an sechs Stellen und werden an
  rund zehn geändert: Zeiterfassung (Start, Stopp, manuell, bearbeiten),
  Fertigstellen-Assistent (auch für Kolleginnen und Kollegen, dann
  „unbestätigt“), Board („1 h“ beim Verschieben), Terminal (Arbeit starten und
  beenden über `work_sessions`), Anwesenheit korrigieren, Schnittstelle
  `/api/v1/time`. Eine gemeinsame Prüfung gibt es nicht. Eine Person kann
  mehrere laufende Zeiten haben; über die Schnittstelle geht „Ende vor Beginn“.
- **Anwesenheit** am Terminal: `attendance_events` (Kommen, Gehen, Pause Beginn,
  Pause Ende) mit eigener Zustandsprüfung; unabhängig von den Zeitbuchungen.
- **Regelarbeitszeit je Person:** gibt es nicht. Es gibt nur Arbeitszeiten je
  Anlage.
- **Vorgesetzte:** `users.manager_id`. Muster „beantragen, genehmigen,
  ablehnen“ bei Abwesenheiten (`planner_absences.go`, Genehmigende: erst der
  Vorgesetzte, sonst Personen mit dem Recht).
- **Termine** werden an mindestens acht Stellen gesetzt: Anlegen (Standardfrist
  aus den Einstellungen), Detailseite, Kalender-Ziehen, Planer,
  Leitstand-Zeitstrahl, Wiedervorlage, Wartungsintervall und Jahresplan,
  Abgleich. Keine gemeinsame Stelle.
- **Arbeitstage:** `internal/core/workdays` kennt Mo–Fr, Feiertage (Bundesland
  einstellbar) und Betriebsruhe, rechnet aber nur rückwärts (Vorlauf). Einen
  „nächsten Arbeitstag“ gibt es nicht.
- **Rechte im Bereich Zeit:** nur `timetracking.view_all`, `attendance.view`,
  `attendance.edit`. Keine Einstellungen zur Zeiterfassung.

## 3. Entscheidungen des Anwenders (05.12.2026)

1. Regelarbeitszeit, Warnschwelle und Höchstgrenze **je Tag**; dazu eine
   **Höchstgrenze je Woche**.
2. Werte gelten **firmenweit**, abweichende Werte **je Person** im
   Benutzerstamm.
3. Über der Regel- oder Höchstzeit: **Bestätigung**, die Zeit wird **sofort
   gebucht** und „wartet auf Genehmigung“; der **Vorgesetzte** genehmigt. Bei
   Ablehnung geht sie zurück zur Korrektur.
4. Plausibilität: Ende vor Beginn und Zeiten in der Zukunft abgelehnt;
   **Überschneidung nie erlaubt**; Einzelbuchung über 12 Stunden, Buchung
   während einer Abwesenheit laut Planer und Nachtrag älter als 7 Tage brauchen
   eine Bestätigung.
5. Wartungstermine, die auf ein Wochenende fallen, rücken auf den **nächsten
   Arbeitstag**.
6. Terminieren von Wartung, Tickets und Störungen am Wochenende ist
   **gesperrt**; Ausnahme mit dem neuen Recht „Sonderdienst planen“ nach
   Nachfrage. Aufgaben bleiben erlaubt.
7. Zeitbuchung am Wochenende und an Feiertagen wie an einem normalen Tag.
8. Bauweg **3 (gemischt)**: Was nie erlaubt ist, sperrt die Datenbank; was eine
   Bestätigung braucht, prüft eine Stelle im Programm.
9. Grundlage der Tagessumme **„Beides“** (Antwort „3“ auf die Auswahl A/B/C, als
   dritte Möglichkeit gelesen): die Anwesenheit, wo es sie an dem Tag gibt,
   sonst die Zeitbuchungen.
10. Zur Zusammenfassung „Passt“: Feiertage wie Wochenende; Tickets wie
    Störungen; Vorgesetzter aus dem Benutzerstamm, sonst die Personen mit dem
    Recht.

## 4. Wege zum Bauen

| Weg | Inhalt | Urteil |
|---|---|---|
| 1 – Eine Prüfstelle im Programm | Alle Buchungswege rufen dieselbe Prüfung; ein Test verbietet Schreiben daran vorbei. | Ein vergessener Weg umgeht auch das Verbot der Überschneidung. |
| 2 – Alles in der Datenbank | Die Datenbank lehnt regelwidrige Buchungen ab. | Die Datenbank kann nicht nachfragen; Bestätigung und Genehmigung gehen so nicht. |
| **3 – Gemischt (gewählt)** | Harte Regeln als Sperre in der Datenbank, weiche Regeln mit Nachfrage im Programm. | Regeln an zwei Orten; dafür greift das Verbot überall, auch an Terminal und Schnittstelle. |

Für die Termine gibt es nur einen sinnvollen Weg: eine gemeinsame Stelle
„Termin setzen“ im Programm. Die Regel hängt an einem Recht und an einer
Nachfrage; beides kennt die Datenbank nicht.

## 5. Teil A – Zeit

### 5.1 Harte Regeln (Datenbank)

Ein Auslöser an `time_entries` (Anlegen und Ändern von Beginn, Ende oder Person)
lehnt ab:

- Ende vor Beginn,
- Beginn oder Ende mehr als 5 Minuten in der Zukunft,
- Überschneidung mit einer anderen Zeitbuchung derselben Person; eine laufende
  Buchung belegt die Zeit ab ihrem Beginn. Eine laufende Arbeit am Terminal
  (`work_sessions` ohne Ende) zählt dabei wie eine laufende Buchung.

Die Ablehnung kommt als verständlicher Satz an (Muster `database.Refusal`,
Antwort 409), z. B. „Die Zeit überschneidet sich mit deiner Buchung von 10:00
bis 11:30.“ Geprüft wird nur, was neu angelegt oder geändert wird; alte
Überschneidungen bleiben stehen. Gleichzeitige Buchungen derselben Person
laufen nacheinander (Sperre je Person im Auslöser).

Folgen für die Wege (Festlegungen Claude):

- **Start einer neuen Zeit** beendet die laufende Zeit derselben Person
  (Zeiterfassung und Terminal gegenseitig). Hinweis in der Statusleiste.
- **Wege, an denen jemand die Zeit eingibt** (manuell, bearbeiten, Assistent,
  Anwesenheit korrigieren, Schnittstelle): Die Ablehnung wird angezeigt, die
  Person korrigiert. Im Assistenten nennt die Meldung die betroffene Person,
  wenn die Buchung einer Kollegin oder eines Kollegen kollidiert; der Abschluss
  wartet, bis die Zeit passt oder die Person aus der Liste genommen ist.
- **Wege, an denen das PDH die Zeit selbst ableitet** (Board „1 h“, Stopp am
  Terminal): Die Buchung wird auf die freie Lücke gekürzt. Bleibt nichts übrig,
  läuft die Aktion ohne Zeitbuchung durch und sagt das in der Meldung. Eine
  Aktion scheitert nie nur an der Zeit.

### 5.2 Weiche Regeln (Programm)

Eine Stelle im Programm (`internal/core/timecheck`) rechnet und entscheidet;
alle Wege benutzen sie. Ein Wächter-Test verbietet, an ihr vorbei in
`time_entries` zu schreiben (Muster `TestMappingValueSingleWriter`).

**Werte** (firmenweit in den Einstellungen, je Person überschreibbar):

| Wert | Vorschlag beim Einschalten |
|---|---|
| Regelarbeitszeit je Tag | 8:00 h |
| Warnschwelle je Tag | 9:00 h |
| Höchstgrenze je Tag | 10:00 h |
| Höchstgrenze je Woche (Mo–So) | 48:00 h |

Nach dem Update sind die vier Werte **leer = aus**. Wer das Recht
„Zeiterfassung verwalten“ hat, schaltet sie ein. Jeder Wert kann einzeln leer
bleiben. Die harten Regeln aus 5.1 gelten sofort. *(Regelarbeitszeit je Tag:
geändert durch den Nachtrag in Abschnitt 12 – sie kommt mit Zeit 1 und hat die
Vorgabe 8 Stunden.)*

**Tagessumme einer Person** (Ortstag, Buchungen über Mitternacht werden
geteilt):

- Hat die Person an dem Tag eine Anwesenheit (ein „Kommen“): Zeit zwischen
  Kommen und Gehen abzüglich der gestempelten Pausen. Eine offene Anwesenheit
  zählt bis jetzt.
- Sonst: Summe ihrer Zeitbuchungen des Tages. „Unbestätigte“ Buchungen (von
  Kolleginnen und Kollegen eingetragen) zählen erst nach der Bestätigung,
  abgelehnte Tage siehe 5.3.

Die Wochensumme ist die Summe der Tagessummen von Montag bis Sonntag.

**Was eine Bestätigung braucht:**

| Grund | Bestätigung | Folge |
|---|---|---|
| Tagessumme über der Regelarbeitszeit | ja | Tag wartet auf Genehmigung |
| Tagessumme über der Warnschwelle | ja, mit Hinweis auf die Höchstgrenze | Tag wartet auf Genehmigung |
| Tagessumme über der Höchstgrenze je Tag | ja, **Grund Pflicht** | Tag wartet auf Genehmigung |
| Wochensumme über der Höchstgrenze je Woche | ja, **Grund Pflicht** | Tag wartet auf Genehmigung |
| Einzelbuchung länger als 12 Stunden | ja | nur Vermerk |
| Buchung an einem Tag mit genehmigter Abwesenheit laut Planer | ja | Hinweis an den Vorgesetzten |
| Nachtrag, Beginn älter als 7 Tage | ja, **Grund Pflicht** | nur Vermerk |

**Ablauf mit Nachfrage** (Zeiterfassung manuell und bearbeiten, Assistent):
Die Person schickt ab. Braucht die Buchung eine Bestätigung, kommt das Formular
zurück mit den Gründen in Klartext („Damit liegst du heute bei 9:15 h, Regel
8:00 h. Die Buchung geht zur Genehmigung an Anna Beispiel.“), einem Feld
„Grund“ und der Taste „Trotzdem buchen“. Erst damit wird gebucht.

**Schnittstelle** (`/api/v1/time`): wie ein Formular. Braucht die Buchung eine
Bestätigung, antwortet sie mit 409 und den Gründen; mit `confirm=true` (und
`reason`, wo ein Grund Pflicht ist) wird gebucht. Stopp über die Schnittstelle
läuft wie jeder Stopp ohne Nachfrage.

**Ablauf ohne Nachfrage** (Stopp einer laufenden Zeit, „Gehen“ und Arbeit am
Terminal, Board „1 h“, Buchung für Kolleginnen und Kollegen im Assistenten):
Es wird gebucht. Entsteht dadurch Mehrarbeit, wartet der Tag
ohne weitere Frage auf Genehmigung; die Person bekommt einen Hinweis (am
Terminal auf dem Bildschirm, sonst als Benachrichtigung).

### 5.3 Genehmigung

Genehmigt wird **der Tag einer Person**, nicht die einzelne Buchung – so passt
es für Anwesenheit und Zeitbuchungen gleich.

- Neue Tabelle (Arbeitsname `time_day_reviews`): Person, Tag, Grundlage
  (Anwesenheit oder Zeitbuchungen), Minuten, geltende Werte, Gründe, Grund der
  Person, Zustand `pending` | `approved` | `rejected`, wer, wann, Bemerkung.
  Höchstens eine Zeile je Person und Tag.
- Nach **jeder** Änderung an Zeitbuchungen oder Anwesenheit einer Person rechnet
  das Programm deren Tag (und bei Wochengrenze die Woche) neu:
  - nicht über Regel oder Grenze → eine wartende oder abgelehnte Zeile entfällt;
  - über Regel oder Grenze und noch nicht entschieden → `pending`, Nachricht an
    die Genehmigenden (einmal je Tag, nicht je Buchung);
  - schon genehmigt und die Summe ist nicht gestiegen → bleibt genehmigt;
    gestiegen → wieder `pending`.
- **Wer genehmigt:** der eingetragene Vorgesetzte der Person (direkt oder
  darüber) und Personen mit dem Recht „Mehrarbeit genehmigen“ in der Abteilung
  der Person. Die Nachricht geht zuerst an den Vorgesetzten; ist keiner
  eingetragen, an die Personen mit dem Recht (höchstens 20, wie bei
  Abwesenheiten). Den eigenen Tag genehmigt niemand selbst.
- **Genehmigen** oder **Ablehnen** mit Bemerkung (bei Ablehnung Pflicht). Die
  Person bekommt eine Nachricht.
- **Abgelehnt:** Der Tag steht bei der Person unter „Zur Korrektur“. Seine
  Zeitbuchungen zählen nicht in Summen und Export, bis der Tag korrigiert (dann
  rechnet das PDH neu) oder doch genehmigt ist. Gelöscht wird nichts.
- **Wartend:** Die Zeit ist gebucht und zählt; sie trägt das Zeichen „wartet
  auf Genehmigung“.

### 5.4 Oberfläche

- **Zeitbuchungen** (`/time`): neue Reiter „Wartet auf Genehmigung“ und „Zur
  Korrektur“ (eigene Tage), für Genehmigende „Zu genehmigen“ mit Anzahl; je Tag
  eine Zeile mit Person, Summe, Regel, Gründen, Grund der Person und den Tasten
  im Menüband (Genehmigen, Ablehnen). Beide Rahmen.
- **Einstellungen:** „Regeln & Einstellungen“ der Zeiterfassung mit den vier
  Werten; im Benutzerstamm eine Karte „Arbeitszeit“ mit abweichenden Werten.
- **Terminal:** Nach „Gehen“ oder „Arbeit beenden“ steht der Hinweis auf dem
  Bildschirm („9:15 h heute – geht zur Genehmigung“). Keine zusätzliche Frage.
- **Startseite:** vorhandene Benachrichtigungen; kein neues Widget.

So sieht die Nachfrage aus:

```
┌ Zeit erfassen ───────────────────────────────────────────┐
│ ⚠ Damit liegst du heute bei 9:15 h (Regel 8:00 h).       │
│   Ab 10:00 h ist die Höchstgrenze erreicht.              │
│   Die Buchung geht zur Genehmigung an Anna Beispiel.     │
│                                                          │
│ Grund  [ Pressenstillstand, Werkzeug getauscht        ]  │
│                                                          │
│                      [ Abbrechen ]  [ Trotzdem buchen ]  │
└──────────────────────────────────────────────────────────┘
```

### 5.5 Rechte

| Recht | Zweck | Abteilungsebene | Vergabe per Migration |
|---|---|---|---|
| `timetracking.approve` „Mehrarbeit genehmigen“ | Tage anderer genehmigen oder ablehnen | ja (Abteilung der Person) | Rollen mit `absences.approve` |
| `timetracking.admin` „Zeiterfassung verwalten“ | Werte firmenweit und je Person; Bereichsadministrator | ja | Rollen mit `system.manage_roles` |

Der eingetragene Vorgesetzte darf die Tage seiner Mitarbeitenden auch ohne das
Recht entscheiden (wie bei Abwesenheiten). Rechte nur weitergeben, die man
selbst hat.

## 6. Teil B – Termine an freien Tagen

„Freier Tag“ = Samstag, Sonntag, Feiertag (eingestelltes Bundesland) und
Betriebsruhe aus dem Planer (so rechnet `workdays.FreeDays` heute schon).

Neu in `internal/core/workdays`: „nächster Arbeitstag“ ab einem Tag. Neu eine
gemeinsame Stelle „Termin setzen“, die alle Wege aus Abschnitt 2 benutzen; ein
Wächter-Test verbietet, die Terminfelder an ihr vorbei zu schreiben.

| Fall | Verhalten |
|---|---|
| **Aufgabe** auf einen freien Tag | erlaubt, wie heute |
| **Störung oder Ticket anlegen**, die Frist fiele auf einen freien Tag (auch: am Wochenende erfasst) | wird erfasst; der Termin steht auf dem nächsten Arbeitstag. Keine Frage. |
| **Wartungstermin gerechnet** (Intervall, Jahresplan, Folgeauftrag) fällt auf einen freien Tag | rückt auf den nächsten Arbeitstag |
| **Von Hand** einen Termin von Wartung, Ticket oder Störung auf einen freien Tag setzen oder ziehen (Detailseite, Kalender, Planer, Leitstand, Wiedervorlage), **ohne** Recht | abgelehnt mit dem Vorschlag „nächster Arbeitstag: Mo 07.12.“ zum Übernehmen |
| dasselbe **mit** Recht „Sonderdienst planen“ | Nachfrage „Samstag, 12.12. ist ein freier Tag. Als Sonderdienst planen?“ – nach Bestätigung gesetzt |
| Termin aus dem **Abgleich** (Fremdsystem) | bleibt, wie das Fremdsystem ihn liefert (Festlegung Claude: das Fremdsystem ist führend) |
| **Vorhandene** Termine an freien Tagen | bleiben stehen; gerechnete Wartungstermine rücken beim nächsten Neuberechnen |

Ein Termin von Wartung, Ticket oder Störung an einem freien Tag trägt in
Kalender, Planer und Liste das Zeichen „Sonderdienst“ (abgeleitet aus dem Tag,
keine neue Spalte).

Neues Recht `shifts.special_duty` „Sonderdienst planen“ (Termine an freien
Tagen setzen), mit Abteilungsebene, geprüft am Vorgang (`hasPermRec`); per
Migration an die Rollen mit `shifts.duties`.

## 7. Schnitt in Baupakete

1. **Zeit 1 – Harte Regeln und eine Schreibstelle:** Auslöser in der Datenbank,
   alle Wege über `timecheck`, Start beendet die laufende Zeit, Kürzen auf die
   Lücke, Wächter-Test. Ohne neue Oberfläche außer den Meldungen – und, nach
   dem Nachtrag in Abschnitt 12, der firmenweiten Einstellung
   „Regelarbeitszeit je Tag“ mit dem Recht „Zeiterfassung verwalten“.
2. **Zeit 2 – Werte, Bestätigung, Genehmigung:** übrige Einstellungen und Werte je
   Person, Tagessumme (Anwesenheit oder Zeitbuchungen), Nachfrage, Tabelle der
   Tage, Reiter und Tasten, Benachrichtigungen, beide Rechte.
3. **Termine – freie Tage:** nächster Arbeitstag, gemeinsame Stelle „Termin
   setzen“, Recht „Sonderdienst planen“, Zeichen in Kalender und Planer.

Jedes Paket ist eine eigene Korrekturversion mit Handbuch (Kapitel
Zeiterfassung, Terminal, Wartung, Kalender, Administration), Änderungsprotokoll
und Übersetzungen. Migrationen und Versionsnummern vergibt der Plan nach dem
Stand von `main`.

## 8. Nicht dabei (später möglich)

- Hinweis an die Person, **während** eine Zeit oder Anwesenheit läuft („seit 9 h
  angemeldet“).
- Prüfung „Zeitbuchung liegt außerhalb der Anwesenheit“.
- Überstundenkonto, Ausgleich, Zuschläge, Auswertung der Mehrarbeit.
- Arbeitstage je Person oder Abteilung (Samstag als Regelarbeitstag einer
  Schicht).
- Die App bucht heute keine Zeiten; kommt das dazu, läuft es über `timecheck`.

## 9. Was dem Bau überlassen ist

- Namen der Tabellen, Spalten, Funktionen und Routen im Rahmen der
  Projektregeln (`pdh_uuid_v7()`, Fehlertexte über `database.UserError`,
  Rechte je Datensatz mit `hasPermRec`, Ortstag über `localDate`).
- Ob der Auslöser die Überschneidung über eine Abfrage mit Sperre je Person
  oder über eine Ausschluss-Bedingung prüft – ohne neue Datenbank-Erweiterung,
  wenn es vermeidbar ist.
- Wie jeder der sechs Anlege- und zehn Änderungswege an `timecheck` hängt und
  wie das Kürzen auf die Lücke je Weg aussieht.
- Texte der Meldungen, solange sie die Regel und die Zahl nennen.

## 10. Festlegungen von Claude (zum Gegenlesen)

Diese Punkte hat der Anwender nicht einzeln entschieden:

1. Nach dem Update sind Regelzeit und Grenzen **aus**, bis jemand Werte
   einträgt (5.2). Vorschlagswerte 8 / 9 / 10 / 48 Stunden.
2. Genehmigt wird der **Tag**, nicht die einzelne Buchung (5.3).
3. Ein **abgelehnter** Tag zählt nicht in Summen und Export, bis er korrigiert
   oder genehmigt ist.
4. Board „1 h“ und Stopp am Terminal **kürzen** auf die freie Lücke statt zu
   scheitern (5.1).
5. Im Assistenten **wartet der Abschluss**, wenn die Zeit einer Kollegin oder
   eines Kollegen kollidiert.
6. Anwesenheit zählt **abzüglich gestempelter Pausen**; keine automatischen
   Pausenabzüge.
7. Rechte: `timetracking.approve` an Rollen mit `absences.approve`,
   `timetracking.admin` an Rollen mit `system.manage_roles`,
   `shifts.special_duty` an Rollen mit `shifts.duties`.
8. **Betriebsruhe** aus dem Planer gilt als freier Tag wie Wochenende und
   Feiertag.
9. Termine aus dem **Abgleich** bleiben unverändert.
10. Vorhandene Überschneidungen und vorhandene Termine an freien Tagen bleiben
    stehen; es gibt keine rückwirkende Bereinigung.
11. Die Punkte aus Abschnitt 11 (Klarstellungen nach der Gegenprüfung).

## 11. Klarstellungen nach der Gegenprüfung (Festlegungen Claude)

**Zeit**

- **Werte je Person:** je Wert drei Möglichkeiten – „wie Firma“ (Vorgabe),
  eigener Wert, „aus“ (für diese Person keine Prüfung dieses Werts). Beim
  Firmenwert heißt leer „aus“.
- **Ab wann:** Die Werte gelten ab dem Tag des Einschaltens (Stichtag an der
  Einstellung). Tage davor werden nie bewertet, auch nicht, wenn jemand sie
  später ändert.
- **Wochengrenze:** Der Grund „über der Höchstgrenze je Woche“ liegt auf dem
  Tag, an dem die laufende Wochensumme die Grenze überschreitet, und auf jedem
  weiteren Tag der Woche mit Zeit. Ändert sich ein Tag, rechnet das PDH diesen
  Tag und alle späteren Tage derselben Woche neu.
- **Terminal-Arbeit:** Eine laufende Arbeit am Terminal ist eine eigene Zeile
  (`work_sessions`); die Zeitbuchung entsteht erst beim Beenden. Der Start
  einer Arbeit am Terminal beendet eine laufende Zeit der Zeiterfassung, der
  Start einer Zeit in der Zeiterfassung beendet die laufende Arbeit am Terminal
  (mit Zeitbuchung). Der Auslöser an `time_entries` zählt eine laufende Arbeit
  als belegte Zeit; beim Beenden wird auf die freie Lücke gekürzt.
- **Abgelehnter Tag bei Anwesenheit:** Der Tag trägt das Zeichen „abgelehnt –
  Anwesenheit prüfen“. Die Anwesenheit selbst wird nie ausgeblendet. Korrigiert
  wird sie wie heute von Personen mit `attendance.edit`; danach rechnet das PDH
  neu. Die Zeitbuchungen eines abgelehnten Tags zählen bis dahin nicht in
  Summen und Export – gleich, auf welcher Grundlage der Tag bewertet wurde.
- **Niemand zum Genehmigen:** Gibt es weder einen Vorgesetzten noch eine andere
  Person mit „Mehrarbeit genehmigen“ in der Abteilung, geht die Nachricht an
  die Personen mit „Zeiterfassung verwalten“; sie dürfen dann entscheiden. Bis
  dahin bleibt der Tag wartend und zählt.
- **KI-Zugang (MCP):** hat heute kein Werkzeug, das Zeiten bucht oder Termine
  setzt. Kommt eines dazu, läuft es über dieselben Stellen.

**Termine**

- **Welche Felder:** die Fälligkeit bzw. der Termin eines Vorgangs –
  `faults.due_date`, `tickets.due_date`, `maintenance_tasks.due_date` (samt
  `planned_for`), `maintenance_visits.day` und `calc_day`,
  `maintenance_plans.next_due_at`. Aufgaben (`tasks.due_date`, `start_date`)
  sind ausgenommen. Es gibt keine Zeitspannen: geprüft wird der eine Tag des
  Termins. Rückt ein Termin auf den nächsten Arbeitstag, bleibt die Uhrzeit.
- **Gerechnet** (rückt von selbst): Standardfrist beim Anlegen, Intervall und
  nächste Fälligkeit eines Plans, Folgeauftrag, Jahresplan erzeugen und
  verlängern, Neuberechnen der geplanten Termine.
- **Von Hand** (gesperrt bzw. Nachfrage mit Recht): Termin auf der
  Detailseite, Wartungsauftrag bearbeiten, Ziehen im Kalender, Verschieben
  eines geplanten Wartungstermins, Speichern im Planer (Auftrag und geplanter
  Termin), Zeitstrahl am Leitstand und auf der Startseite, Wiedervorlage,
  „Wartet bis“.
- **Schnittstelle** (`…/due-date`, `…/edit`): gilt als „von Hand“. Ohne Recht
  409 mit dem nächsten Arbeitstag im Text; mit Recht nur mit
  `special_duty=true`, sonst ebenfalls 409.

## 12. Nachtrag 05.12.2026 (Antworten des Anwenders zum Plan „Zeit 1“)

Der Anwender hat die drei offenen Fragen des Plans
`docs/superpowers/plans/2026-12-05-zeit1-harte-regeln.md` beantwortet und den
Plan bestätigt („Passt, mit Subagenten bauen“). Für den Entwurf bindend:

1. **Vergessene Zeit beim Start einer neuen Zeit** (eine laufende Zeit der
   Zeiterfassung, die länger als 18 Stunden läuft und durch den Start einer
   neuen Zeit beendet wird) – wörtlich: „Es wird nur bis zur
   Regelarbeitszeit gebucht danach Vermerk“. Gebucht wird also nicht 0
   Minuten und nicht die volle Dauer, sondern **höchstens die
   Regelarbeitszeit**; der Rest entfällt. Die Buchung bekommt den Vermerk
   „vergessen – nur bis zur Regelarbeitszeit gebucht, Ende bitte
   nachtragen“, die Person sieht dazu eine Meldung. Ein **Stopp von Hand**
   bucht weiter die volle Dauer.
2. Dafür wird die **firmenweite Einstellung „Regelarbeitszeit je Tag“
   (Vorgabe 8 Stunden) nach Zeit 1 vorgezogen** – mit dem Recht
   „Zeiterfassung verwalten“ (`timetracking.admin`, Abschnitt 5.5), das damit
   schon mit Zeit 1 kommt. Abweichende Werte je Person, Warnschwelle,
   Höchstgrenzen, Wochenhöchstzeit, Bestätigung und Genehmigung bleiben in
   Zeit 2.

Festlegungen Claude dazu (zum Gegenlesen):

- **Einmal ab Beginn:** Läuft eine vergessene Zeit über Mitternacht oder über
  mehrere Tage, wird einmal die Regelarbeitszeit ab ihrem Beginn gebucht,
  nicht die Regelarbeitszeit je Kalendertag. Maßgeblich ist der Wert beim
  Beenden.
- **Kürzen auf die Lücke** gilt auch hier: Ist ein Teil der Strecke schon
  anders gebucht, bleibt die späteste freie Strecke; bleibt nichts, endet die
  Zeit mit 0 Minuten und demselben Vermerk.
- **Vorgabe statt „aus“:** Abweichend von 5.2 ist die Regelarbeitszeit nach
  dem Update nicht leer, sondern 8 Stunden (Eingabe 1 bis 16 Stunden). Dass
  ein Update keine Bestätigungen verlangt (Abschnitt 1), sichert in Zeit 2
  der Schalter mit Stichtag aus Abschnitt 11 („Ab wann“): Bestätigung und
  Genehmigung gelten erst ab dem Tag, an dem jemand sie einschaltet. Die
  übrigen drei Werte bleiben nach dem Update leer = aus.
- **Ort:** Die Einstellung steht als Karte „Zeiterfassung“ in den
  Core-Einstellungen (wie die Karten „Rüstzeiten“ und „Stillstände“), weil
  die Zeiterfassung noch keine Seite „Regeln & Einstellungen“ hat; Zeit 2 kann
  die Werte dorthin ziehen. Gespeichert wird in `app_settings` wie die übrigen
  firmenweiten Werte.
- Vergessene **Arbeit am Terminal** (`work_sessions`) bleibt wie heute: ohne
  Zeitbuchung beendet, Reiter „Vergessen“.
- Mehrere laufende Zeiten aus der Zeit vor dem Update und zweimal „Zeit
  starten“ auf denselben Vorgang: wie im Plan vorgeschlagen und vom Anwender
  bestätigt (Kette beim nächsten Start oder Stopp; „Die Zeit läuft schon.“).

**Rechte in der Standardverteilung** (so stehen die Bezugsrechte heute in den
Migrationen): „Mehrarbeit genehmigen“ und „Sonderdienst planen“ bekommen
Administrator und Manager, „Zeiterfassung verwalten“ der Administrator. Wer die
Bezugsrechte anders verteilt hat, bekommt die neuen Rechte entsprechend.

## 13. Nachtrag 05.12.2026 – vom Anwender entschieden

Dieser Abschnitt ergänzt den Entwurf „Regelarbeitszeit und Wochenende“ (Zeit 1). Er geht den Abschnitten 5.2 („Gehen“ ohne Nachfrage) und 5.4 (Terminal-Hinweis ohne zusätzliche Frage) vor.

### 13.1 Vom Anwender entschieden

Wortlaut vom 05.12.2026: „1-ja mit Nachfrage ob jemand weiter macht, 2 automatische einpassung“. Zur Nachfrage: „Beides“.

1. **Gehen und Pause beenden die laufende Zeit.** Wer am Terminal „Gehen“ oder „Pause Beginn“ bucht, dessen laufende Zeit in der Zeiterfassung endet. Läuft sie an einem Vorgang, fragt das Terminal: **„Macht jemand weiter?“**
   - **Ja:** Eine andere Person übernimmt. Mit Karte hält sie ihre Karte vor, ohne Karte wird sie gewählt. Ihre Zeit am selben Vorgang beginnt sofort.
   - **Nein:** Der Vorgang geht auf **„Wartet“**.
2. **Eine Korrektur wird eingepasst statt abgelehnt.** Ändert jemand eine Zeitbuchung und überschneidet sie sich mit einer anderen Buchung derselben Person, setzt das PDH sie automatisch in die freie Lücke.

### 13.2 Was sich am Terminal ändert (Gehen und Pause)

So geht's – Gehen, wenn noch eine Arbeit läuft:

1. Am Terminal „Gehen“ (oder „Pause Beginn“) drücken.
2. Das Terminal bucht das Gehen **sofort**. Die laufende Zeit endet **jetzt**. Gebucht wird nur die freie Zeit, wie heute beim Beenden der Arbeit.
3. Lief die Zeit an einem Vorgang, erscheint das Fenster „Macht jemand weiter?“ mit dem Vorgang (Art, Titel, Anlage).
4. **Niemand macht weiter:** „Nein – Vorgang wartet“ drücken. Der Vorgang steht danach auf „Wartet“, der Verlauf nennt Person, Uhrzeit und Terminal.
5. **Jemand macht weiter:**
   - Die Person hält ihre Karte vor. Das Fenster zeigt jetzt ihren Namen: „Eva Huber macht an „Pumpe 3 undicht“ weiter“. Sie drückt „Übernehmen“.
   - Ohne Karte (Betriebsart „ohne Karte“) wird die Person aus der Liste gewählt und „Übernehmen“ gedrückt.
   - Ihre Arbeit am Vorgang beginnt sofort. Der Vorgang bleibt „In Arbeit“. Der Verlauf nennt „übernommen von Eva Huber (von Max Maier beim Gehen)“.
6. Nach dem Übernehmen oder dem „Nein“ geht das Fenster zu. Die Meldung oben nennt, was passiert ist.

Am Bildschirm im PDH ändert sich für Gehen und Pause nichts. Dort gibt es kein Gehen, nur den Nachtrag unter „Anwesenheit & Arbeitszeit“. Der ändert weiterhin keine Zeiten.

Meldungen am Terminal (Wortlaut, Vorschlag):

- „Gehen gebucht – die laufende Zeit wurde beendet.“
- „Pause Beginn gebucht – die laufende Zeit wurde beendet.“
- „Gehen gebucht – die vergessene Zeit wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen.“ (bei Pause entsprechend)
- Nach „Nein“: „Der Vorgang wartet.“
- Nach „Übernehmen“: „Eva Huber hat übernommen – die Arbeit läuft.“
- Fenstertext: „Macht jemand weiter?“ – darunter: „Karte der Person vorhalten, die weitermacht – oder „Nein – Vorgang wartet“.“

### 13.3 Was sich im PDH ändert (Korrektur einer Zeitbuchung)

So geht's – eine Zeit korrigieren, die sich mit einer anderen überschneidet:

1. Unter „Zeitbuchungen“ (oder unter „Anwesenheit & Arbeitszeit“ bei Arbeit am Terminal) die Buchung öffnen und Beginn oder Ende ändern.
2. „Speichern“ drücken.
3. Überschneidet sich die Zeit mit einer anderen Buchung derselben Person, setzt das PDH sie in die **längste freie Strecke** des gewünschten Zeitraums.
4. Die Statusleiste nennt, was gebucht ist, z. B. „Die Zeit wurde in die freie Lücke eingepasst: gebucht ist Sa 05.12. 08:00–11:00.“
5. Ist im ganzen Zeitraum keine Minute frei, wird nichts geändert. Die Meldung nennt die Buchung, die im Weg ist: „Keine freie Lücke – im gewünschten Zeitraum ist schon alles gebucht. Die Zeit überschneidet sich mit deiner Buchung von Sa 05.12. 10:00 bis 11:30.“

Das gilt auch für die Arbeit am Terminal unter „Anwesenheit & Arbeitszeit“. Wurde eine Arbeit beim Beenden nur gekürzt gebucht, lässt sich die Korrektur jetzt speichern. Die Zeitbuchung wird wieder in die freie Strecke gesetzt, die Arbeitszeit selbst bleibt wie eingegeben.

„Manuell erfassen“ (eine neue Zeit) lehnt eine Überschneidung weiterhin ab. Wer eine neue Zeit einträgt, soll sie selbst richtig setzen.

### 13.4 Sonderfälle

| Fall | Was passiert |
|---|---|
| Keine Zeit läuft | Gehen bzw. Pause wird wie bisher gebucht, **keine** Nachfrage (Festlegung). |
| Die laufende Zeit gehört zu keinem Vorgang (Anlage, IT-Asset, Sonstiges) | Sie endet ohne Nachfrage, die Meldung nennt es. |
| Die Zeit war vergessen (älter als 18 Stunden) | Sie wird nur bis zur Regelarbeitszeit gebucht. Danach folgt die Nachfrage für den Vorgang wie sonst. |
| Mehrere laufende Zeiten (Uhr im PDH und Arbeit am Terminal, Altbestand) | Alle enden. Das Fenster fragt **je Vorgang** einmal. Eine übernehmende Person kann nur einen Vorgang übernehmen; ihre eigene laufende Sache endet dabei. |
| An dem Vorgang arbeitet noch eine andere Person | Keine Nachfrage für diesen Vorgang, er bleibt „In Arbeit“. Die Meldung sagt: „An „…“ arbeitet noch Eva Huber – der Vorgang läuft weiter.“ |
| Die übernehmende Person hat selbst eine laufende Zeit oder Arbeit | Sie endet beim Übernehmen (eine Person, eine laufende Sache), gebucht wird nur die freie Zeit. Die Meldung nennt es. |
| Die übernehmende Person ist in Pause | Abgelehnt: „In der Pause beginnt keine Arbeit – bitte zuerst Pause Ende buchen.“ Das Fenster bleibt offen. |
| Überschneidung bei der übernehmenden Person | Kann nicht entstehen: Ihre Arbeit beginnt jetzt, frühere laufende Zeiten enden vorher. |
| Die übernehmende Person darf den Vorgang nicht bearbeiten oder nicht sehen | Abgelehnt: „Keine Berechtigung für diesen Vorgang.“ Das Fenster bleibt offen für eine andere Person oder „Nein“. |
| Die gehende Person hält ihre eigene Karte noch einmal vor | „Du hast eben Gehen gebucht – bitte die Karte der Person vorhalten, die weitermacht.“ |
| Karte unbekannt | Wie heute: „Karte nicht registriert“. Das Fenster bleibt offen. |
| Keine Antwort, Zeitlimit (5 Minuten) oder das Terminal kehrt zum Schoner zurück | Das Gehen ist schon gebucht. Der Vorgang geht nach Ablauf auf „Wartet“ (Vorschlag, siehe Frage 3), sobald das Terminal das nächste Mal mit dem PDH spricht. Der Verlauf nennt: „Niemand hat übernommen“. |
| Der Vorgang hat sich inzwischen geändert (erledigt, schon wartend, von jemand anderem gestartet) | Bei „Nein“ bleibt der Status, der Verlauf nennt die Antwort. Bei „Übernehmen“ startet die Arbeit nur, wenn der Vorgang noch offen ist. |
| Vorgang ohne Status „Wartet“ (Projekt) | Status bleibt, die Antwort steht nur im Verlauf (Festlegung). Siehe Frage 5. |
| Die gehende Person darf „Wartet“ nicht setzen | Status bleibt, die Antwort steht im Verlauf: „Niemand macht weiter – Status nicht geändert (keine Berechtigung).“ |
| Pause Ende | Startet nichts von selbst. Siehe Frage 2. |
| Spiegel (nur lesen) | Gehen, Antwort und Übernehmen werden wie jede Buchung am Spiegel abgewiesen: „Dieser Server ist der Spiegel – nur lesen. …“ |
| Wartung des Servers / Rollentausch | Die Nachfrage liegt in der Datenbank. Nach dem Rollentausch zeigt das Terminal sie am anderen Server weiter, bis sie abläuft. |
| Zwei Terminals | Die Nachfrage gehört zu dem Terminal, an dem gegangen wurde. Ein anderes Terminal zeigt sie nicht. |

### 13.5 Festlegungen (Vorschlag der Sitzungsleitung, nicht vom Anwender)

1. Erst buchen, dann fragen: Gehen bzw. Pause und das Ende der Zeit werden sofort gebucht. Die Frage kommt danach. So geht beim Weggehen vom Terminal keine Buchung verloren.
2. Ohne laufende Zeit an einem Vorgang gibt es keine Nachfrage.
3. „Wartet“ setzt das Terminal, wenn die **gehende Person** den Vorgang heute verschieben dürfte. Eine der drei Regeln genügt:
   - Wie am Board: Recht „Vorgänge im Board verschieben“ **und** Bearbeiten-Recht der Art, beide in der Abteilung des Vorgangs.
   - Sie ist dem Vorgang zugewiesen, verantwortlich, in der zugewiesenen Gruppe oder (bei Aufgaben) Mitwirkende.
   - Sie ist am Terminal am Vorgang eingetragen.

   Gilt keine, bleibt der Status und der Verlauf nennt die Antwort.
4. Arten ohne Status „Wartet“ behalten ihren Status, die Antwort steht nur im Verlauf.
5. „Wartet“ nur aus „In Arbeit“, wie die Taste „Wartet“ am Terminal. Steht der Vorgang anders, bleibt der Status.
6. Einpassen: Gibt es keine freie Lücke, wird mit einem klaren Satz abgelehnt. Nach dem Einpassen nennt ein Hinweis die tatsächlich gebuchte Strecke.
7. Einpassen nimmt die **längste** freie Strecke im gewünschten Zeitraum, bei gleicher Länge die späteste, mindestens 1 Minute. Siehe Frage 4.
8. Die Arbeitszeit am Terminal (Beleg) wird nicht eingepasst. Überschneidet sie sich mit einer anderen Arbeit am Terminal derselben Person, lehnt die Korrektur weiter ab („Die Zeit überschneidet sich mit einer anderen Arbeit der Person.“). Eingepasst wird nur die Zeitbuchung dazu.
9. „Manuell erfassen“ und die Zeiten im Fertigstellen-Assistenten bleiben streng (Ablehnung). Sie sind neue Zeiten, keine Korrekturen.
10. Sperren: erst die Person bzw. Personen (`timecheck.Lock`, mehrere sortiert), dann die Zeilen. Der Status des Vorgangs wird erst nach dem Speichern der Zeit gesetzt, ohne Personensperre. Das passt zu „Rundgang pausieren“ (Plan → Auftrag → Person).
11. Kein neues Recht, keine Migration. Die offene Nachfrage steht in den Einstellungen der Datenbank (`app_settings`), wie das Abschluss-Token des Terminals.
12. Die Nachfrage gibt es nur für Vorgänge im Anlagenbaum dieses Terminals (Störung, Ticket, Aufgabe, Wartung). Läuft die Zeit an einem Vorgang außerhalb, endet sie mit Hinweis, ohne Nachfrage. Siehe Frage 5.

### 13.6 Offene Fragen an den Anwender

1. **Gilt die Nachfrage auch für die „Arbeit am Terminal“?** Heute beendet Gehen die am Terminal begonnene Arbeit schon, aber ohne Frage. Die Entscheidung spricht von der Zeit der Zeiterfassung (Uhr im PDH).
   *Vorschlag: ja, für beide gleich – sonst fragt das Terminal nur bei einer Uhr aus dem PDH und nicht bei der eigenen Arbeit.*
2. **Pause: Soll „Nein“ den Vorgang auch bei einer Pause auf „Wartet“ setzen, und was macht „Pause Ende“?**
   *Vorschlag: Bei der Pause gibt es die Nachfrage auch. „Nein“ setzt aber kein „Wartet“, der Vorgang bleibt „In Arbeit“. „Pause Ende“ zeigt die Taste „Weiter an „…““, die die Arbeit am selben Vorgang wieder beginnt. Von selbst startet nichts.*
3. **Was passiert, wenn niemand antwortet (5 Minuten, Terminal kehrt zum Schoner zurück)?**
   *Vorschlag: wie „Nein“ – der Vorgang geht auf „Wartet“, der Verlauf sagt „niemand hat übernommen“.*
4. **Beim Einpassen: längste oder späteste freie Strecke?** Beispiel: Gewünscht 08:00–12:00, schon gebucht 11:00–11:15. Die späteste Lücke wäre 11:15–12:00 (45 Minuten), die längste 08:00–11:00 (3 Stunden).
   *Vorschlag: die längste, bei gleicher Länge die späteste.*
5. **Projekte und Vorgänge außerhalb dieses Terminals:** Läuft die Uhr an einem Projekt oder an einem Vorgang einer anderen Anlage, kann am Terminal niemand übernehmen.
   *Vorschlag: Die Zeit endet mit Hinweis, ohne Nachfrage. Der Verlauf nennt „beim Gehen am Terminal beendet“.*
