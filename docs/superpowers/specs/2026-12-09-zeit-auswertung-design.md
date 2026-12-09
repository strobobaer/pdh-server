# Zeiten an Anlage, Fuhrpark, IT und Vorgang auswerten (0.82.143)

Stand 09.12.2026. Entwurf, noch nicht gebaut. Basis: 0.82.142 (`d25f95ff`),
Bestandsaufnahme `zeit143/karte.md`.

Auftrag des Anwenders (09.12.2026): „Die gebuchten Zeiten müssen gesamt und
einzeln in den Anlagen- oder Fuhrpark-Daten hinterlegt werden, dass eine Anlage
bzw. Fahrzeug, IT und Vorgang besser ausgewertet werden können.“
Entscheidung des Anwenders: **Option A** – wer den Datensatz sieht, sieht die
**Summe**; die **Einzelbuchungen anderer Personen** sehen nur Personen mit
`timetracking.view_all` (überall oder in der Abteilung), `timetracking.admin`
oder Vorgesetzte für Unterstellte; die eigenen sieht jeder immer.
Kein neues Recht, keine Migration.

## 1. Ziel und Nicht-Ziele

Ziel: An jedem Ziel einer Zeitbuchung steht die gebuchte Zeit – gesamt und
einzeln –, ohne dass man in `/time` filtern muss.

Ziele: Anlage, Fuhrpark (= Anlage mit Typgruppe `fleet`, kein eigener Zieltyp),
IT-Gerät, Störung, Ticket, Aufgabe, Wartungsauftrag.

Nicht-Ziele:
- **Rüstzeit und Stillstand weglassen.** Beide haben eigene Dauerfelder
  (`setup_times`, `downtimes`), keine `time_entries` (der Enum `time_ref_type`
  kennt kein `setup`). Ein Reiter wäre immer leer.
- Projekte und „Sonstiges“ (Kostenstelle): Kostenstellen-Auswertung
  (`costcenters_web.go`) bleibt der Weg; Projekte später.
- Kein Zeitbuchen, Ändern oder Freigeben im neuen Reiter (bleibt in `/time`
  und in den Start/Stopp-Knöpfen).
- Feld „Dauer“ am Wartungsauftrag (`maintenance_tasks.duration_min`) bleibt
  getrennt; kein Abgleich.
- Kurzansicht (`work_brief.go`) bekommt keine Zeile „Zeit gesamt“ (später).
- Die offene Schnittstelle `GET /api/v1/time/ref/{typ}/{id}` (zeigt heute
  Buchungen aller Personen ohne Recht) wird **nicht** hier geändert; sie bleibt
  Befund und braucht eine eigene Entscheidung (die App und Fremdprogramme
  könnten sie nutzen).

## 2. Bedienung

Neuer Reiter **„Zeitbuchungen“** (Symbol `ti-clock-hour-4`), im Menüband des
neuen Rahmens automatisch eine Reiter-Taste (jeder `rec-tab` wird dort Taste,
`pdh-frame.js`), im klassischen Rahmen ein normaler Reiter.

| Seite | Wo | Hinweis |
|---|---|---|
| Anlage, Fuhrpark | neuer Reiter nach „Vorgänge“ | Name „Zeitbuchungen“, nicht „Arbeitszeiten“ (das sind die geplanten Schichten der Anlage) |
| Wartungsauftrag | neuer Reiter „Zeit“ (heute keiner) | gleicher Inhalt wie bei Störung |
| Störung, Ticket, Aufgabe | Reiter „Zeit“ bleibt; Start/Stopp bleibt; die Liste darunter wird durch den neuen Baustein ersetzt | Zähler im Reiter = Anzahl aller Buchungen (nicht personenbezogen) |
| IT-Gerät | Karte „Gebuchte Zeit“ in der Seitenspalte (die Seite hat keine Reiter) | Karte lädt nach |

Der Baustein (`time-target-results`) von oben nach unten:

1. **Kopfzeile:** große Zahl „Summe gesamt“ in Stunden:Minuten (`durationText`),
   daneben „n Buchungen · m Personen · erste bis letzte Buchung“. Darunter,
   gedämpft: „+ a laufend · b unbestätigt (nicht in der Summe)“.
2. **Filterzeile:** Zeitraum als Schnellwahl „Dieser Monat | Dieses Jahr | Alles“
   plus Von/Bis; bei Anlage/Fuhrpark der Schalter „Unteranlagen einbeziehen“
   (wie im Reiter „Vorgänge“, Vorgabe an). Filter laden per htmx nach.
3. **Aufschlüsselung:**
   - je Monat (immer; Balkenreihe, Zahl am Balken),
   - bei Anlage/Fuhrpark zusätzlich „nach Ziel“: *Arbeit an der Anlage* ·
     *Vorgänge der Anlage* (Störung, Ticket, Aufgabe, Wartung) · *IT-Geräte an
     der Anlage*; die Zeilen ergeben zusammen genau die Summe,
   - je Person **nur mit Einzelrecht**, dann nur die einsehbaren Personen plus
     eine Zeile „weitere Personen (nicht einsehbar)“ mit der Restsumme.
4. **Einzelbuchungen:** Tabelle (Datum, Beginn–Ende, Dauer, Person,
   Beschreibung; bei Unteranlagen und Anlagen-Sicht zusätzlich Ziel/Vorgang mit
   Link und Anlagenpfad), neueste zuerst, 100 je Schritt, „Weitere laden“.
   Ohne Einzelrecht nur die eigenen, darüber ein Hinweis „Du siehst nur deine
   eigenen Buchungen; die Summe zählt alle.“
5. **Knöpfe:** „In Zeitbuchungen öffnen“ (Link nach `/time` mit Anlage/IT/
   Vorgang und Zeitraum; Zeitraum über 366 Tage wird auf das laufende Jahr
   gekürzt, mit Hinweis) und „CSV“ (Export der einsehbaren Zeilen, höchstens
   50 000).

Leerzustand: „Noch keine Zeit gebucht.“ (kein leerer Rahmen).

Am Handy (320 px): Kopfzahl über der Zeile, Filter untereinander, Monate als
Liste statt Balken, Tabelle als Karten (eine Zeile je Buchung, Person unter dem
Datum). Kein waagrechtes Scrollen der Seite.

## 3. Wie gerechnet wird

Gemeinsame Regeln für Summe, Aufschlüsselung und Einzelzeilen:

- **Zählt in die Summe:** beendete (`ended_at` und `duration_min` gesetzt) und
  bestätigte (`NOT pending`) Buchungen, wie `timeSums` und der Fertigstellen-
  Assistent. Laufende und unbestätigte nur als Zähler im Hinweis. Je Person
  überschneiden sich Buchungen nie (Trigger `trg_time_hard_rules`), also keine
  Doppelzählung über Personen.
- **Zeitraum** nach `started_at` in der Ortszeit (`localDate`, Wächter
  `TestNoUTCDayTruncate`); „Alles“ = ohne Grenze. Monate werden in der Ortszeit
  gebildet.
- **Ziel Vorgang:** `ref_type = <art> AND ref_id = <id>`.
- **Ziel IT-Gerät:** `it_asset_id = <id>` und `target_kind = 'it_asset'`.
- **Ziel Anlage mit Teilbaum** (Fallen aus der Karte):
  - *Vorgangsbuchungen ohne eigene Anlage* (Assistent, Board, „Zeit starten“)
    zählen über die Anlage des Vorgangs. Statt je Zeile
    `COALESCE(te.infrastructure_id, timeRecInfraSQL('te'))` zu rechnen, wird
    die Auswahl je Art als `UNION` aufgebaut (`timeRecScopeSets`, erzeugt aus
    derselben Tabelle `timeRefInfra` wie die Bau-Sperre; ein Test hält sie
    gegen den Enum): Buchungen mit eigener Anlage im Teilbaum **oder** ohne
    eigene Anlage, deren Vorgang im Teilbaum liegt. Das nutzt `idx_time_infra`
    und `idx_time_ref`.
  - *IT-Zeiten* tragen die Anlage des Geräts in `infrastructure_id`. Sie zählen
    in der Anlagen-Summe mit, aber in der Aufschlüsselung „nach Ziel“ getrennt
    (`target_kind`), damit niemand sie doppelt zählt, wenn er „je Anlage“ und
    „je IT-Gerät“ nebeneinander liest.
  - *Sonstiges* (`target_kind = 'other'`, Anlage = Kostenstelle) zählt nicht
    mit: eine Kostenstelle ist keine Arbeit an der Anlage.
  - *Teilbaum:* Anlage plus alle Unteranlagen (`infraScopeCTE`, `$2` =
    Schalter). Nur Unteranlagen, die die Person sehen darf (Abteilungssicht und
    Bau-Sperre, vorab je Anlage wie `vis` in `infraRecordsCTE`): eine Summe darf
    keine gesperrte oder fremde Unteranlage verraten. Schon das Weglassen ist
    der Schutz; ein Hinweis „n Unteranlagen nicht sichtbar“ erscheint **nicht**
    (er würde deren Existenz melden).
- **Wer die Summe sieht:** wer den Datensatz sehen darf (Anlage:
  `hasPermRec(r, "infrastructure.view", "infrastructure", id)`; IT:
  `canViewITRec`; Vorgang: dieselbe Sicht wie die Detailseite). Ein Zeitrecht
  braucht es dafür nicht.
- **Wer Einzelbuchungen anderer sieht:** genau die Regel von `/time`
  (`timeFilter.conds`, `timeScope`): `timetracking.view_all` überall oder in
  der Abteilung der **Buchung** (Anlage der Buchung, sonst Abteilung der
  Person), `timetracking.admin` (schließt `view_all` ein), Administratoren,
  Vorgesetzte für Unterstellte. Eigene immer. Bau-Sperre gilt für fremde
  Buchungen wie in `/time`. So zeigen Reiter und `/time` für dieselbe Person
  dieselben Zeilen.

## 4. Sicherheitsfragen

**Problem 1: Summe verrät Einzelwerte.** Hat an einem Ziel nur eine Person
gebucht, ist die Summe ihre Einzelzeit. Auch „m Personen = 1“ plus Summe zeigt
das. **Festlegung:** Das ist von Option A gewollt (die Summe ist für alle
Sehenden sichtbar). Aber: keine Namen und keine Aufschlüsselung je Person ohne
Einzelrecht. „Personen“ in der Kopfzeile bleibt als Zahl stehen (Zahl, kein
Name).

**Problem 2: Aufschlüsselung je Monat als Umweg.** Monatswerte sind nicht
personenbezogen; bei einer Person sind sie aber ihre Monatszeit. **Festlegung:**
zulässig, gleiche Begründung wie Problem 1. Nicht zulässig wäre je Tag oder je
Buchung ohne Einzelrecht; deshalb gibt es ohne Einzelrecht kein „je Tag“.

**Problem 3: Hinweiszähler „laufend“.** Er verrät, dass gerade jemand arbeitet,
ohne Namen. **Festlegung:** Zahl bleibt (nützlich: „Summe noch nicht
vollständig“), nie Namen.

**Problem 4: Summe an gesperrter oder fremder Unteranlage.** Siehe Abschnitt 3
(Teilbaum nur über sichtbare Anlagen).

**Problem 5: Rechenwege driften auseinander.** Summe (ohne Personenfilter) und
Einzelzeilen (mit Personenfilter) dürfen nicht zwei Abfragen mit eigener
Ziellogik sein. **Festlegung:** Eine Funktion baut die Zielbedingung
(`timeTargetConds`), beide Abfragen setzen darauf auf; ein Test prüft, dass
„Summe der Zeilen aller Sichtbaren + Rest“ gleich der Summe ist.

**Problem 6: Einsehbare Summe je Person.** Mit Einzelrecht in nur einer
Abteilung sind „weitere Personen (nicht einsehbar)“ die Restsumme
(Gesamtsumme minus sichtbare Personen). Sie enthält also keine Namen.

Wenn die Datenbank beim Laden der Sicht scheitert: Fragment meldet „Die Zeiten
konnten nicht geladen werden“ (nie leere Summe, nie „keine Einschränkung“);
Protokoll mit `componentLog("zeit")`. Fehlermeldungen nur über `plainErr`/
`database.UserError`.

## 5. Ansätze

**A – Ein Baustein, ein Abruf (gewählt).** Ein Fragment-Weg
`GET /time/ziel/{art}/{id}` liefert Kopf, Aufschlüsselung und die erste Seite
der Einzelzeilen; `?after=` lädt weiter; `…/csv` exportiert. Alle sieben Ziele
rufen denselben Handler mit der Art. Vorteil: eine Rechte- und Rechenlogik,
ein Test, eine Vorlage, beide Rahmen gleich. Nachteil: der Handler muss die
Sichtprüfung je Art kennen (kleine Tabelle `timeTargetKinds`).

**B – Ein Reiter je Seite mit eigener Abfrage.** Jede Detailseite lädt über ihr
Repository. Vorteil: nah am Bestand (`ListByRef`). Nachteil: sieben Kopien der
Rechenregeln, genau die Doppelungen, die der Anwender abbauen will; die Lücke
„Vorgangsbuchungen ohne Anlage“ würde mehrfach neu gelöst.

**C – Nur Verweis auf `/time` mit Filter.** Reiter ist ein Link auf
`/time?anlage=…`. Vorteil: fast nichts zu bauen. Nachteil: keine Summe am Datensatz
(der Auftrag verlangt sie dort), `/time` zeigt Summen nur über die Buchungen,
die der Person ohnehin offen stehen, also nicht die Option-A-Summe; der Filter
`anlage` fände Vorgangsbuchungen ohne Anlage nicht.

**Festlegung: A.** Dazu wird `/time` leicht angeglichen (Abschnitt 6), damit der
Link „In Zeitbuchungen öffnen“ dieselben Zeilen findet.

## 6. Änderungen an `/time`

- Filter `anlage` findet auch Vorgangsbuchungen ohne eigene Anlage (gleiche
  `UNION`-Auswahl wie der Baustein) – Lücke aus der Karte. Für die Arbeitszeiten
  (`work_sessions`, `entries = false`) bleibt alles wie heute.
- Neuer Filter `?it=<Gerät>` (Ziel IT-Gerät) und `?vorgang=<art>:<id>`.
- Der Anlagenfilter zählt Buchungen mit `target_kind = 'other'` weiter mit
  (Kostenstelle, so wie die Liste es heute zeigt); nur der Baustein schließt sie
  aus der Summe aus. Das steht im Handbuch.
- Fuhrpark gesamt: Filter `?typgruppe=fleet` (alle Anlagen der Typgruppe
  `fleet` samt Unteranlagen). Dadurch lässt sich „alle Fahrzeuge“ in `/time`
  auswerten; eine eigene Fuhrpark-Übersicht kommt nicht dazu.

## 7. Festlegungen (Übersicht)

1. Festlegung: Ansatz A, ein Fragment für alle sieben Ziele.
2. Festlegung: Summe für alle, die den Datensatz sehen; Einzelzeilen nach der
   Regel von `/time`; Aufschlüsselung je Person nur mit Einzelrecht.
3. Festlegung: In die Summe nur beendete und bestätigte Buchungen; laufende und
   unbestätigte als Zähler.
4. Festlegung: Standardzeitraum „Alles“ (der Auftrag will „gesamt“).
5. Festlegung: Anlagen-Summe = Arbeit an der Anlage + Vorgänge + IT-Geräte der
   Anlage; „Sonstiges“ (Kostenstelle) nicht.
6. Festlegung: Teilbaum nur über sichtbare Unteranlagen, ohne Hinweis auf
   verborgene.
7. Festlegung: Rüstzeit und Stillstand entfallen (keine `time_entries`).
8. Festlegung: IT-Karte statt Reiter (die Seite hat keine Reiter).
9. Festlegung: REST-Weg `time/ref` bleibt unverändert (eigene Entscheidung).
10. Festlegung: Keine Migration, kein neues Recht, keine Änderung an
    `time_entries`.

## 8. Oberfläche und Prüfung

- Beide Rahmen (klassisch und neu), Fiori und Fluent, hell und dunkel, 320,
  390, 768, 1024 und 1366 px, dazu 130/160 % Größe.
- Neue Regeln in `web/static/ui/pdh.css` (Klassen `tt-*`), nur Werte aus
  `tokens.css` (`--sp-*`, `--fs-*`, `--r-*`, `--accent`, `--muted`, `--border`;
  Balken `--accent`, Hinweise `--muted`/`--warn-soft`), keine festen Farben
  (`TestColorLiteralsRatchet` bleibt grün, die Zahl darf nicht steigen).
  Keine Vorlagen-Syntax in `web/static/ui/`; neue Texte der Skripte über
  `pdhT`/`pdh-boot`. Nachladen mit htmx (kein neues Skript nötig).
- Texte mit `{{t "…"}}`, Kataloge `web/i18n/en|ro|tr|mk.json`
  (`TestI18nCatalogsComplete`).
- Klassischer Rahmen: nur die Reiter kommen dazu; `TestClassicWorkContentUnchanged`
  und `TestClassicTopbarUnchanged` bleiben grün (Goldens ggf. bewusst
  aktualisieren: Reiter „Zeit“ am Wartungsauftrag).
- Tastatur: Filter und „Weitere laden“ per Tab erreichbar; Balken haben
  Textwerte (nicht nur Farbe).

## 9. Handbuch und Änderungsprotokoll

- Handbuch (`web/templates/help.gohtml`): Kapitel Zeiterfassung (neuer
  „So geht's“-Abschnitt „Zeit an einer Anlage, einem Fahrzeug, IT-Gerät oder
  Vorgang ansehen“, mit dem Satz, wer was sieht) und Kapitel Anlagen/
  Infrastruktur (Reiter „Zeitbuchungen“); `data-pages` der Kapitel um die Seiten
  ergänzen, die schon Kontexthilfe haben (keine neue Seite, also kein neues
  Kapitel). Kapitel „Administration“: Absatz, dass `timetracking.view_all`
  jetzt auch die Einzelbuchungen an Anlagen zeigt.
- `CHANGELOG.md` `## [0.82.143] – 2026-12-09`: `### Neu` (Reiter),
  `### Geändert` (`/time` findet Vorgangsbuchungen ohne eigene Anlage; Zeit-
  Reiter zeigt Summe), `### Sicherheit` (Einzelbuchungen anderer Personen am
  Vorgang nur noch mit Zeitrecht – bisher sah jeder, der den Vorgang öffnen
  konnte, alle Buchungen).

## 10. Offene Fragen an den Anwender

1. Soll die offene Schnittstelle `GET /api/v1/time/ref/{typ}/{id}` mit
   verengt werden? (Empfehlung ja, eigenes Paket, Folge für die App prüfen.)
2. Soll die Kurzansicht eines Vorgangs „Zeit gesamt“ zeigen? (Empfehlung ja,
   später.)
3. Eigene Fuhrpark-Übersicht (alle Fahrzeuge mit Summe je Fahrzeug)? Hier nur
   über den `/time`-Filter.
