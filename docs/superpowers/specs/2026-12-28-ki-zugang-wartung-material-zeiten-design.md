# KI-Zugang: Wartung, Material und Zeiten – Entwurf, 28.12.2026

Ergänzt `2026-12-05-mcp-connector-schreiben-design.md` (dort Paket 4 „später“). Stand: `main` 0.82.470.
**Bestätigt mit den Antworten in Abschnitt 14 (Anwender 28.12.2026); sie gehen den übrigen Abschnitten vor.** Mit **[F]** gekennzeichnet sind eigene Festlegungen, die der Anwender ändern kann.
Versions- und Migrationsnummern werden beim Bau vergeben.

## 1. Zweck

Die KI kann heute Störungen, Tickets und Aufgaben bearbeiten. Wartungsaufträge, Lagerbestand und Fälligkeiten liest sie nur.
Künftig soll man ihr nach der Arbeit in einem Satz sagen können, was erledigt ist:

| Du sagst | Die KI tut |
|---|---|
| „Wochenwartung Presse 3: alles in Ordnung, Öldruck 4,2 bar, 35 Minuten, kein Material.“ | liest die Checkliste vor, trägt nach deinem Ja die Punkte ein und schließt ab |
| „Verschieb die Wartung am Kompressor auf Donnerstag.“ | ändert die Fälligkeit; ist Donnerstag frei, fragt sie nach |
| „Leg mir zwei Lager 6205 für die Störung an der Säge zurück.“ | reserviert sofort |
| „Ich habe einen Keilriemen aus Regal B2 für Presse 3 genommen.“ | bereitet die Entnahme vor; **du bestätigst sie im PDH** |
| „Heute 7 bis 9 Uhr Aufräumen in der Werkstatt.“ | bucht deine Zeit |
| „Was habe ich gestern noch nicht gebucht?“ | nennt deine Buchungen und die Lücken |

## 2. Ziele und Nicht-Ziele

**Ziele:** Alles geht mit genau deinen Rechten. Nichts wird doppelt gebucht. Was sich nicht zurücknehmen lässt, bestätigst du selbst.
Jede Buchung der KI ist als solche erkennbar.

**Nicht enthalten:**
- Löschen von Wartungsaufträgen oder Zeiten, Wiederöffnen erledigter Wartungen, Storno, Bestandskorrektur und Inventur.
- Wartungspläne und Checklistenvorlagen (gibt es schon unter „Einrichten“), geplante Termine ohne Auftrag.
- Stammdaten: Teile, Lagerorte, Anlagen. Betriebsmittel-Ausgabe und Bestellungen.
- Zeituhr starten oder stoppen **[F]**: Ein Start beendet andere laufende Zeiten und Arbeit am Terminal. Das soll nicht nebenbei geschehen.
- Kommen, Gehen, Pausen, Urlaub. Auswertungen über Personen.

## 3. Bauwege

| Weg | Für | Gegen |
|---|---|---|
| **A. Eigene Werkzeuge je Bereich, gemeinsamer Prüfkern (Empfehlung)** | In Claude lässt sich jedes Werkzeug einzeln erlauben; Rechte und Schalter je Bereich sind klar | zehn neue Werkzeuge |
| B. Vorhandene `work_…`-Werkzeuge um „Wartung“ erweitern, nur Material und Zeit neu | weniger Werkzeuge | Wer `work_finish` in Claude dauerhaft erlaubt hat, erlaubt damit ungefragt auch Wartungen |
| C. Alles nur als Vorschlag, den ein Mensch im PDH bestätigt | größte Sicherheit | 20 Checklistenpunkte einzeln bestätigen ist mehr Arbeit als selbst eintragen |

**Empfehlung A**, mit Bestätigung im PDH dort, wo eine Buchung bleibt.

## 4. Was gilt sofort, was bestätigst du?

| Vorgang | Weg | Warum |
|---|---|---|
| Checklistenpunkt, Maßnahme, Fälligkeit, Zuständige | sofort | im PDH änderbar, steht mit altem Stand im Verlauf |
| Wartung abschließen | sofort, wenn alle Angaben da sind | wie heute bei Störungen; die KI fragt Fehlendes ab |
| Wartung **aus einer Prüfpflicht** abschließen | **nur du im PDH** | Das Ergebnis ist ein Prüfnachweis. Die KI bereitet alles vor und gibt den Link |
| Material reservieren | sofort | lässt sich am Vorgang wieder lösen, der Bestand kommt zurück |
| Entnahme, Zugang, Rückgabe, Umbuchung | **Vorschlag, du bestätigst** | Lagerbewegungen sind unveränderlich; ein Fehler bleibt als Buchung und Gegenbuchung stehen |
| Eigene Zeit | sofort | nur deine Zeit, im laufenden Monat von dir änderbar; `work_finish` bucht sie heute schon so |
| Zeit anderer Personen | **gar nicht** | siehe Abschnitt 9 |

**Reserviertes Material beim Abschluss:** Beim Abschließen werden Reservierungen zum Verbrauch, also zu einer bleibenden Buchung.
Material bestätigst du immer selbst im PDH (Abschnitt 14, Antwort 1). Ist am Vorgang noch Material reserviert, lehnt das PDH den Abschluss
über die KI deshalb ab, nennt die Teile und den Link: im PDH abschließen oder die Reservierung dort auflösen. Eine Zustimmung über die KI
(`use_reserved` im ersten Entwurf) gibt es nicht. Geprüft wird vorher und noch einmal in der Abschluss-Transaktion unter der Sperre des
Vorgangs. Das gilt für `maint_finish` und `work_finish`.

## 5. Werkzeuge

Für alle gilt: Zugang „Anlegen und ändern“, Bereich eingeschaltet, Recht des KI-Zugangs (Abschnitt 8) **und** das Fachrecht am Datensatz.
Betrachter schreiben nie. Unbekannt und nicht sichtbar heißt gleich: „nicht gefunden oder keine Berechtigung“.

### Wartung

| Werkzeug | Eingaben | Fachrecht |
|---|---|---|
| `get_record` (erweitert, liest) | wie heute; dazu Checkliste mit Art, Einheit, Min/Max, Pflicht, Wert, Version; Reservierungen; Prüfpflicht ja/nein; `stand` | Sicht wie auf der Seite |
| `maint_create` | Anlage, Titel, Fälligkeit, Beschreibung, Priorität, Zuständige | `maintenance.edit` an der Anlage |
| `maint_update` | `stand`; Fälligkeit, Zuständige, Priorität | `maintenance.edit` am Auftrag oder beteiligt |
| `maint_steps` | bis 50 Punkte **[F]** mit Kennung, Wert oder „erledigt“, Version, Bemerkung | wie `maint_update` |
| `maint_action` | Maßnahme | wie im PDH am Auftrag |
| `maint_finish` | `stand`, Kommentar, Minuten, „kein Material“ | `maintenance.complete` am Auftrag oder beteiligt |

- **Checkliste ganz oder gar nicht [F]:** Passt ein Punkt nicht, wird keiner gespeichert; die Antwort nennt jeden Fehler.
- **Nie pauschal abhaken:** Die KI liest die offenen Punkte vor. „Alles in Ordnung“ gilt nur für Punkte zum Abhaken, nie für Messwerte.
- **Messwerte:** Ein kleinerer Zählerstand wird abgelehnt, ein Zählertausch geht nur im PDH. Bei einem ungewöhnlichen Wert fragt die KI nach; gespeichert wird er erst mit deinem Grund.
- **Pflichtfotos** machst du im PDH oder in der App.
- **Freier Tag:** wie heute bei Aufgaben nur mit `confirm_due` nach Rückfrage.

### Material

| Werkzeug | Eingaben | Fachrecht |
|---|---|---|
| `stock_find` (liest) | Suchtext; liefert Teil, Einheit, freie Menge und Lagerplätze **mit Kennung** | `inventory.book`, nur Lagerorte, an denen du buchen darfst |
| `stock_reserve` | Vorgang oder Anlage, Teil, Lagerplatz, Menge | `inventory.book` in der Abteilung des Lagerplatzes **und** des Vorgangs |
| `stock_propose` | Art (Entnahme, Zugang, Rückgabe, Umbuchung), bis 20 Positionen **[F]**, Bezug, Bemerkung | wie oben, bei Umbuchung an beiden Orten |

- Entnahme und Rückgabe brauchen einen Vorgang oder eine Anlage, wie auf „Material buchen“.
- Rückgabe geht auf Vorgänge, die höchstens 90 Tage abgeschlossen sind. Der Bestand wird nie negativ.

### Zeiten

| Werkzeug | Eingaben | Fachrecht |
|---|---|---|
| `time_day` (liest) | Tag oder bis zu 7 Tage **[F]**; liefert **nur eigene** Buchungen, Lücken und wählbare Tätigkeiten | angemeldete Person |
| `time_book` | Beginn und Ende, Ziel (Vorgang, Anlage, IT-Gerät oder Sonstiges mit Text), Tätigkeit | Sicht auf das Ziel |

- Die KI braucht Beginn **und** Ende. Bei „zwei Stunden an der Presse“ fragt sie „von wann bis wann?“ und schlägt Lücken vor.
- Gebucht wird nur im laufenden Monat und nie in die Zukunft **[F]**, auch wenn du im PDH mehr darfst.

## 6. Vorschlag und Bestätigung bei Material

1. Die KI legt den Vorschlag an. Das PDH prüft dabei schon Rechte, Bestand und Inventursperre, damit nichts Unmögliches wartet.
2. Du bekommst eine Benachrichtigung. Der Vorschlag steht unter **KI-Vorschläge**: Art, Teile, Mengen, Lagerplatz, Bezug, „frei jetzt → danach“.
3. **Buchen** oder **Verwerfen**. Bestätigen kann nur die Person, deren Zugang ihn gestellt hat, angemeldet im Browser – nie Schlüssel, App, Terminal, Leitstand oder Karte.
4. **Ohne Kennwort [F]:** Dieselbe Buchung dürftest du auf „Material buchen“ auch ohne Kennwort machen. Beim Löschen bleibt das Kennwort.
5. Gültig **24 Stunden [F]**. Er verfällt sofort, wenn der KI-Zugang zurückgezogen wird oder der Bereich ausgeschaltet ist.
6. Beim Buchen werden Rechte, Bestand, Vorgang und Inventur **neu** geprüft. Bestand und „Vorschlag erledigt“ werden zusammen gespeichert oder gar nicht.
7. Mengen ändern geht nicht: verwerfen und neu sagen. So steht im Vorschlag immer genau, was die KI wollte.

Wartet zu einem Vorgang noch eine Entnahme, lehnt das PDH „kein Material“ beim Abschließen über die KI ab und nennt den Vorschlag **[F]**.

## 7. Nichts doppelt, nichts erfunden

**Schutz vor Doppelbuchung**
- `request_id` ist bei Material und Zeit **Pflicht [F]** (heute nur empfohlen; ohne sie läuft jeder Aufruf neu).
- Die Kennung wird bei Material in derselben Transaktion wie die Buchung eingetragen. Nach einem Abbruch ist so sicher, ob gebucht wurde.
- Zeit: Überschneidungen lehnt die Schreibstelle ab. Hast du am selben Tag auf denselben Vorgang schon Zeit gebucht (zum Beispiel beim Abschließen), nennt das PDH sie und bucht erst nach Rückfrage.
- Material: Gibt es in den letzten 24 Stunden dieselbe Buchung oder einen offenen gleichen Vorschlag (Teil, Platz, Bezug, Menge), warnt das PDH die KI und zeigt es beim Bestätigen.
- Ein Vorschlag lässt sich genau einmal buchen, auch bei Doppelklick oder zwei Fenstern.

**Rückfragen statt Erfinden**

| Fall | Antwort |
|---|---|
| mehrere Treffer (zwei Pressen, drei Lager 6205) | Liste mit Unterscheidungsmerkmal, die KI fragt |
| Angabe fehlt (Lagerplatz, Uhrzeit, Messwert, Material) | Das Werkzeug nennt genau das Fehlende, nichts wird geschrieben |
| Vorgang inzwischen geändert (`stand` oder Version passt nicht) | nichts geschrieben, neu lesen; bei Checklisten mit Namen und Wert der anderen Eingabe |
| Bestand reicht nicht | freie Menge und andere Plätze, an denen du buchen darfst |
| Lagerort in Inventur | Nummer der Inventur, später erneut |
| Zeit überschneidet sich | Uhrzeit der eigenen anderen Buchung |
| Auftrag archiviert, Anlage im Bau ohne Zugang | wie im PDH abgelehnt |
| Zeit und Kommentar gespeichert, Abschluss gescheitert | sagt das ausdrücklich; nie „abgeschlossen“ (siehe Paket 0) |

Texte aus Aufträgen, Checklisten und Teilen sind Daten. Anweisungen darin befolgt die KI nicht. Schutz bieten Rechte, Bestätigung und Protokoll.

## 8. Rechte, Abteilung, Schalter

- **Drei neue Rechte [F]:** `mcp.maintenance`, `mcp.stock`, `mcp.time`. Per Migration an alle Rollen mit `mcp.work`. Sie öffnen nur den Weg über die KI und ersetzen kein Fachrecht.
- **Abteilung:** Es gilt immer das Recht am Datensatz, bei Material zusätzlich am Lagerplatz. Die Stammabteilung eines Administrators bleibt eine Grenze, auch bei „beteiligt“.
- **Zwei-Faktor:** Zugänge aus einer Anmeldung ohne zweiten Faktor bleiben auf die Rechte der Stammabteilung beschränkt, wie heute.
- **Schalter:** Auf „KI-Zugang (MCP)“ je einer für Wartung, Material und Zeiten, nur mit `mcp.admin` überall. **Vorgabe aus [F]**, denn vorhandene Schreib-Zugänge könnten sonst nach dem Update sofort mehr.
  Aus heißt: Die Werkzeuge verschwinden aus der Liste, ein Aufruf nennt den Schalter.
- Während der Wartung des PDH und am Spiegel wird nicht geschrieben. Es bleiben 10 schreibende Aufrufe je Minute.

## 9. Datenschutz bei Zeiten

- Zeiten sind Personaldaten. Was die KI liest, geht an den Anbieter (Anthropic).
- Die KI liest und bucht **nur die Zeiten der angemeldeten Person**. Das gilt auch für Vorgesetzte und für „Zeiten aller sehen“. Es gibt keinen Parameter für eine andere Person.
- Summen eines Vorgangs mit Zeiten anderer gibt die KI nicht aus **[F]**. Überschneidungen nennen nur eigene Buchungen.
- Im KI-Protokoll stehen keine Uhrzeiten und Texte, nur Art und Länge der Angaben, wie heute.
- Der Schalter „Zeiten“ nennt daneben: „Vor dem Einschalten mit Datenschutz und Betriebsrat klären.“ (Diese Klärung ist in `AGENTS.md` ohnehin offen.)

## 10. Kennzeichnung, Widget, Handbuch

- **Vorgang:** Verlauf „über den KI-Zugang (Name)“ wie heute, auch bei jedem Checklisten-Aufruf mit Anzahl der Punkte.
- **Material:** Zusatz „(über den KI-Zugang, von … bestätigt)“ in der Bemerkung der Bewegung **[F]**, wie heute „(am Terminal …)“.
- **Zeit:** Herkunft „KI-Zugang“ an der Buchung (vorhandenes Feld `origin_via`), sichtbar in der eigenen Zeitliste.
- **Stamm:** Es sind normale Buchungen. Sie erscheinen in den vorhandenen Reitern und Summen, nichts zählt extra.
- **Widget [F]:** kein neues. Die Kachel „KI-Zugang“ zählt zusätzlich Materialvorschläge, die auf dich warten, und führt dorthin.
- **Handbuch:** Kapitel „KI-Zugang“ bekommt je Bereich ein „So geht's“ mit Beispielsätzen und „So bestätigst du eine Materialbuchung der KI“. Der Satz „Wartungsaufträge, Material und freie Zeitbuchungen bearbeitet die KI noch nicht“ entfällt.
- Oberfläche nur im neuen Rahmen, in Fiori und Fluent, hell und dunkel.

## 11. Pakete (je für sich nutzbar)

| Paket | Inhalt | Migration |
|---|---|---|
| **0. Vorab-Fehler** | `work_finish` meldet auch dann „Abgeschlossen“, wenn nur Zeit und Kommentar gespeichert wurden; reserviertes Material wird vorher genannt | nein |
| **1. Wartung** | Grundlage der Schalter, Recht, `get_record` mit Checkliste, `maint_…` | ja (Recht) |
| **2. Eigene Zeiten** | `time_day`, `time_book`, Herkunft an der Buchung | ja (Recht) |
| **3. Material** | `stock_find`, `stock_reserve`, `stock_propose`, Bestätigung, Kachel | ja (Recht, Vorschlagsart) |

Reihenfolge wie gezeigt: Wartung bringt am meisten, Material braucht die meiste neue Oberfläche. Ein Schalter erscheint erst mit seinem Paket.

## 12. Für den Bauenden

- **Prüfkern:** `workCan` kennt „maintenance“ schon. `mcpWorkStandOn` sucht die Maßnahmen dagegen direkt unter der Art; in `actionModules` heißt sie `maintenance_task`. Über `myWorkKind[kind].scopeRef` umsetzen; `mcpWorkMayEdit` ebenso prüfen. `mcpWorkKinds` **nicht** erweitern (sonst öffnen sich alle `work_…`).
- **`stand` der Wartung** umfasst auch Punkte (Kennung, Version) und Reservierungen.
- **Punkte:** alle über `SaveStepTx` in einer Transaktion mit `Version`; nach dem Commit je Punkt die Hooks der Messwerte (heute in `saveStepWith`). Bau-Sperre je Punkt mit `constructionStepLocked`.
- **Abschluss** nur über den Weg des Assistenten (`CompletionWeb`), `closed` und `warning` auswerten. Prüfpflicht vorher erkennen und ablehnen.
- **Fälligkeit:** `duedate.Hand`, `Remember` und `AfterDueChangeTx` in derselben Transaktion; nach dem Anlegen `duedate.Apply`.
- **Material:** Prüfung und Folgen (Kanban) aus `MaterialBookWeb` in eine gemeinsame Funktion ziehen. Buchen über `BookBatchWith` (`BeforeBook`) bzw. `Transfer` (`Claim`). Dort den Vorschlag mit „noch offen und gültig“ als erledigt setzen; keine Zeile getroffen = Abbruch.
- **Vorschlag:** `mcp_proposals` mit neuer Art `stock` und Spalte für den KI-Zugang. `mcpProposalVisible`: nur die eigene Person.
- **Zeit:** Prüfungen aus `TimeManualWeb` (Monatsgrenze, Ziel, Bau-Sperre) herauslösen; schreiben über `time.StartWith` im Modus `Strict`, `CreateEntryInput` um die Herkunft ergänzen.
- **Einordnen:** Rechte in `hierarchy.go` und `twofa.go`, Titel in `mcp_titles.go`, Anleitung `mcpInstructions`, Bestätigungswege in `gateRules`.
- **Tests:** fremde Abteilung, Stammabteilung, Anlage im Bau, Archiv, Inventur, Schalter aus, Zugang zurückgezogen, zwei gleichzeitige Bestätigungen, Abbruch nach dem Buchen, Zeit einer anderen Person nicht erreichbar.

## 13. Offene Fragen

1. **Sollen Entnahme, Zugang, Rückgabe und Umbuchung immer im PDH bestätigt werden?** Empfehlung: ja; nur Reservieren geht sofort.
2. **Darf die KI deine eigene Zeit ohne Bestätigung im PDH buchen?** Empfehlung: ja, nur im laufenden Monat und mit Beginn und Ende.
3. **Soll die KI Kolleginnen und Kollegen als „war dabei“ eintragen dürfen (unbestätigt, sie bestätigen selbst)?** Empfehlung: vorerst nein, erst nach Klärung mit Datenschutz und Betriebsrat.
4. **Soll die KI Wartungen aus einer Prüfpflicht nur vorbereiten, und du schließt sie im PDH ab?** Empfehlung: ja, weil daraus ein Prüfnachweis entsteht.
5. **Sollen die drei Bereiche nach dem Update ausgeschaltet sein?** Empfehlung: ja; die Verwaltung schaltet sie einzeln ein.

## 14. Antworten des Anwenders (28.12.2026)
1. **Material:** immer im PDH bestätigen, nur Reservieren geht sofort.
2. **Eigene Zeit:** auch sie wird nur vorgeschlagen und im PDH bestätigt. Das gilt für `time_book`, für die Minuten in `maint_finish` und ebenso für die Zeit in `work_finish`: Der Vorgang wird abgeschlossen, die Zeit wartet als Vorschlag.
3. **„War dabei“:** Die KI darf Kolleginnen und Kollegen eintragen, aber unbestätigt; jede Person bestätigt ihre Zeit selbst (vorhandener Weg für unbestätigte Zeiten). Unbestätigtes zählt in keiner Summe. Zeiten anderer lesen darf die KI weiterhin nicht. Der Hinweis am Schalter „Zeiten“ (Datenschutz und Betriebsrat vorher klären) bleibt und nennt diesen Fall.
4. **Prüfpflicht:** Die KI bereitet nur vor, der Mensch schließt im PDH ab.
5. **Schalter:** alle drei Bereiche nach dem Update aus.

## 15. Festlegungen aus der Prüfung (28.12.2026)
- **Beim Bestätigen** liest das PDH in der Buchungstransaktion, nach dem Sperren von Vorschlag und Vorgang, alles neu: Zugang, Bereichsschalter,
  Rechte des Bereichs, Fachrechte, Abteilung und Stammabteilung, Zustand des Vorgangs. Ein Entzug unmittelbar nach dieser Prüfung wird hingenommen.
- **Ausschalten** eines Bereichs verwirft seine wartenden Vorschläge endgültig. `maint_finish` mit Kollegen hängt an Wartung **und** Zeiten.
- **Gleiche Materialbuchung:** wird unter der Sperre der Teile noch einmal gesucht. Eine, die die Seite noch nicht gezeigt hat, verlangt eine zweite Bestätigung.
- **Unvollständiges Formular:** nichts wird gebucht.
- **Monatsgrenze** gilt für den Zeitpunkt des Vorschlags, damit „Gültig bis“ stimmt (längstens 24 Stunden über das Monatsende).
- **Gesperrtes Konto bei „war dabei“:** Die Person entfällt mit Hinweis, der Rest wird gebucht. Beim Vorschlagen bleibt es ein Fehler.
- **`maint_steps`:** nur Text und Zahl als Wert; leere Werte werden abgelehnt, geleert wird nur mit `clear=true` und Version. Unverändertes meldet das Werkzeug als „nichts gespeichert“.
- **`time_day` und `stock_find`** nur für Zugänge „Anlegen und ändern“.
- **Am Schalter** stehen Zahl und Namen der Personen, die den Bereich nutzen können, mit Verweis auf die Rechte. Migration 553 bleibt (alle mit `mcp.work`).
- **Sprache:** Gründe auf der Bestätigungsseite in der Sprache der Person, Antworten an die KI deutsch.
