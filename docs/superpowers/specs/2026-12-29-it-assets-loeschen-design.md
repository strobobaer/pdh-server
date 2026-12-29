# IT-Assets samt Vorgängen löschen (Kurzentwurf, 29.12.2026)

**Status: bestätigt (Anwender 29.12.2026, Antworten in Abschnitt 12).** Stand: `main` 0.82.492 (`b5aa6c679`), am Code und am Schema einer Labor-Datenbank
(Migration 567) gelesen, nichts ausprobiert.

**Entschieden (Anwender 29.12.2026):** einzeln, mehrere angekreuzte oder alle gefilterten Geräte; zugehörige Tickets, Störungen, Aufgaben
und Wartungen gehen mit; „Sofort löschen“ und „Zum Löschen vormerken“ (aufhebbar bis zuletzt, nach 30 Tagen automatisch); vorher Übersicht; bei „alle“ die
Anzahl eintippen; gebuchte Zeiten bleiben mit Vermerk „gelöschtes IT-Asset“ samt Namen; nur Bereichsadministrator IT (`it.admin`).

## 1. Was da ist und was fehlt

| Baustein | Heute | Folge |
|---|---|---|
| `it_delete.go` (`itDeleteTx`) | löscht nur, wenn an 17 Stellen nichts hängt | bleibt der letzte Schritt je Gerät, nachdem die Vorgänge weg sind |
| `tasks.DeleteIn`, `maintenance.DeleteTask` | lehnen gebuchte Zeit und offene Terminal-Arbeit ab; mit Lagerbuchung wird **archiviert statt gelöscht** | Schalter „Zeit behalten“ nur für diesen Weg; alle anderen Wege lehnen weiter ab. `DeleteTask` braucht eine Fassung für eine laufende Transaktion |
| `recmove.DeleteRecord` | löscht Tickets und Störungen samt Bezügen; bisher nur für „Importe löschen“ | wird mitbenutzt, die Bezugsliste (`tables.go`) bleibt die einzige |
| „Importe löschen“ (`sync_purge.go`, Migration 341) | Auftrag im Hintergrund, Vorschau mit Fingerabdruck, Pflichtsicherung, Protokoll | Vorbild für den Ablauf |
| `record_state.go` | Vormerkung für Teil, Partner, Anlage, Lagerort; setzt `active`/`hidden_at` voraus | `it_assets` hat diese Spalten nicht: eigener Zweig nötig |
| **Bereinigungslauf** | startet **nur von Hand** (Recht `system.cleanup`), es gibt keinen Zeitplan | bleibt für die übrigen Stammdaten so; IT-Assets bekommen einen eigenen Tageslauf (Abschnitt 7) |

**Lücken, die mit diesem Paket gefährlich würden** und deshalb in Etappe 1 gehören: `timecheck.TargetGone` prüft Aufgabe, Wartung und
IT-Gerät, aber nicht Ticket und Störung; `attachments.CheckTarget` prüft Ticket, Störung und Wartung nicht. Wer während des Löschens bucht
oder hochlädt, hinge sonst an einem Vorgang, den es nicht mehr gibt.

## 2. Was mit jedem Vorgang geschieht

Je Vorgang gilt die erste zutreffende Zeile. Die Übersicht zeigt das Ergebnis vorher, je Gruppe mit Anzahl.

| Nr. | Lage | Ergebnis |
|---|---|---|
| 1 | Zeit läuft, Terminal-Arbeit läuft oder ist als vergessen offen | **Gerät bleibt ganz stehen**, Hinweis „erst beenden oder nachtragen“ |
| 2 | Vorgang liegt außerhalb des Rechts der Person (Abteilung, Anlage im Bau, Stammabteilung) | **Gerät bleibt ganz stehen**; genannt wird nur die Anzahl, kein Titel |
| 3 | gehört auch woanders hin (Abschnitt 3) | Vorgang **bleibt**, nur die Verbindung zum Gerät wird gelöst |
| 4 | Lagerbuchung oder Nachweis (Abschnitt 5) | Vorgang wird **abgeschlossen und archiviert**, Verbindung gelöst |
| 5 | alles Übrige, auch mit gebuchter Zeit | **gelöscht**, Zeiten bleiben mit Vermerk |

In den Zeilen 3 und 4 steht im Verlauf des Vorgangs: „IT-Asset ‚Name‘ gelöscht am … von …“. Zeile 1 und 2 werden für das ganze Gerät
geprüft, bevor der erste Vorgang gelöscht wird.

## 3. Vorgänge, die auch woanders hingehören

Ein Vorgang hat höchstens ein IT-Gerät (`it_asset_id`), aber zusätzlich Anlage, Projekt und Verknüpfungen. **Bleiben** sollen:

- Vorgang an einer **anderen Anlage** als der des Geräts. Keine oder dieselbe Anlage zählt nur als Standort: wird gelöscht.
- Störung mit Anlagenstillstand oder verknüpfter Rüstzeit/Stillstand: sonst stimmten die Ausfallzahlen der Anlage nicht mehr.
- Aufgabe eines Projekts oder Meilensteins, Wartung als Überholung eines Projekts: Budget und Ressourcen rechnen über den Vorgang.
- Wartung aus einem **Wartungsplan** oder einer Prüfpflicht. Pläne hängen immer an Anlagen, nie am IT-Gerät, und bleiben unberührt.
  Gelöscht würde der Termin wieder „geplant“ und käme erneut.
- Vorgang, an dem ein anderes Modul hängt (`BlockRefs`: Kalibrierung, Laborauftrag, App-Anfrage, nOK-Meldung, Energie-Alarm …) sowie Aufgaben,
  auf die Messmittel oder Werkzeuge verweisen. Steht eine Buchung des Vorgangs in einem Zeitprotokoll (`protocol_entries`), gilt das als Nachweis
  (Zeile 4): Die Sicht auf das Protokoll hängt am Vorgang.

**Ausnahme:** Der Alarmstand des Netz-Wächters (`it_net_alarm_state`) gehört zum Gerät und verhindert das Löschen seines Tickets nicht.
Verknüpfte Partner (Ticket ↔ Störung ↔ Aufgabe) ohne dieses Gerät bleiben; nur der Verweis entfällt, mit Verlaufseintrag.

## 4. Zeiten bleiben

`time_entries` hat keinen Fremdschlüssel auf den Vorgang; die Zeile überlebt von selbst. Verloren gingen aber Titel, Anlage und
Kostenstelle, denn die Auswertung liest sie **live aus dem Vorgang** (`timeCostCenterSQL`, `timeRecInfraSQL`). Außerdem hielte `time_titles.go`
den fehlenden Vorgang für fremd und zeigte anderen „Vorgang einer anderen Abteilung“.

**Neue Spalten an `time_entries`:** `gone_label` (Vermerk mit Name des Geräts), `gone_infrastructure_id` und `gone_cost_center_id` (Stand des
Vorgangs beim Löschen). Die drei zentralen Bausteine nehmen diese Werte genau an der Stelle, an der sie bisher den Vorgang fragten.
So ändert sich keine Summe. Die vorhandenen Spalten `infrastructure_id` und `cost_center_id` zu füllen wäre einfacher, verschöbe
aber die Rangfolge (Tätigkeit vor Anlage vor Vorgang) und damit Beträge.

- Person, Beginn, Ende, Dauer, Tätigkeit, Beschreibung und „unbestätigt“ bleiben. Unbestätigte Zeiten lassen sich weiter bestätigen.
- Direkt auf das Gerät gebuchte Zeit (`target_kind = 'it_asset'`) bekommt denselben Vermerk.
- Geschrieben wird nur in `internal/core/timecheck` (neue Funktion; Wächter `TestTimeEntriesSingleWriter`). Beendete Terminal-Arbeit bleibt.
- **Anzeige:** eigene Zeit „gelöschtes IT-Asset ‚Name‘“ ohne Link. Bei fremden Zeiten steht der Name nur für Personen mit `it.view` in der
  Abteilung, sonst nur „gelöschtes IT-Asset“. Gilt in Liste, Tag, Monat, CSV und Protokollquellen.
- Projektzuordnung braucht keine Spalte: Projektvorgänge bleiben (Abschnitt 3).
- `gone_cost_center_id` gehört in die Liste für „Stammdaten zusammenführen“ (`masterdata.go`).

## 5. Was nicht verschwinden darf

| Was | Schutz heute | Umgang |
|---|---|---|
| **Lagerbewegungen** | unveränderlich, Fremdschlüssel `RESTRICT` auf alle vier Vorgangsarten | Vorgang archivieren; Bestand und Wert ändern sich nicht |
| **Reservierungen** | beim Auflösen bucht ein Auslöser die Rückgabe, also entsteht eine Bewegung | erst auflösen (Material ist wieder frei), dann archivieren; sperrt eine laufende Inventur die Rückgabe, bleibt das Gerät stehen |
| **Abgegebene Formulare** | Auslöser verbietet das Löschen | am Vorgang: archivieren. Am Gerät selbst: Formular bleibt mit gespeicherter Bezeichnung und PDF |
| **Freigegebene Protokolle** | Auslöser verbietet das Löschen | Vorgang archivieren; Entwürfe gehen mit |
| **Verwendungsvermerke** (`document_uses`) | nur anhängen | bleiben stehen; Dokumente selbst werden nie gelöscht |
| Dateien am Gerät und an gelöschten Vorgängen | keiner | gehen mit; Datei erst nach dem Festschreiben (`attachments.RemoveFiles`) |

Rechtlicher Rahmen, gelesen am 29.12.2026 auf gesetze-im-internet.de (keine Rechtsberatung):

- [§ 16 Abs. 2 ArbZG](https://www.gesetze-im-internet.de/arbzg/__16.html): Nachweise über Mehrarbeit mindestens zwei Jahre.
- [§ 14 Abs. 7 BetrSichV](https://www.gesetze-im-internet.de/betrsichv_2015/__14.html): Prüfergebnisse mindestens bis zur nächsten Prüfung.
- [§ 147 AO](https://www.gesetze-im-internet.de/ao_1977/__147.html): Buchungsbelege acht Jahre. Ob eine Lagerbuchung im Betrieb einer ist, klärt
  die Buchhaltung.

**PDF- und Office-Dateien** (Entscheidung des Anwenders vom 29.12.2026): Ob eine Datei ein Prüfbericht ist, kann das PDH nicht erkennen. Hängt an einem Vorgang
(auch an einem Prüfschritt) eine Datei mit der Endung pdf, doc/docx, xls/xlsx, ppt/pptx, odt/ods/odp oder dem passenden Inhaltstyp, wird er **archiviert** statt
gelöscht und behält seine Dateien (Grund „enthält Dateien“). Die Makro-Varianten docm, xlsm, xlsb und pptm zählen mit. Bilder und andere Dateien zählen nicht. Dateien direkt am
Gerät gehen mit dem Gerät; darauf weist die Übersicht hin.

## 6. Fremdsysteme und Netzwerksuche

- **Datenbank-Abgleich:** Im Fremdsystem wird nichts gelöscht und nichts geschlossen. Die Transaktion läuft still (`pdh.sync_origin`,
  `pdh.sync_silent`), offene Sendungen werden als erledigt vermerkt, die Verknüpfung bleibt mit `LinkErrPurged`. Dieser Endzustand
  verhindert schon heute, dass die Meldung neu eingelesen wird. Er gilt für jedes Profil des Vorgangs.
- **Kalender (Microsoft):** Den Termin entfernt der nächste Kalenderlauf, aber nur, solange die Zeile in `microsoft_calendar_links`
  steht. `DeleteRecord` löscht sie heute mit; auf diesem Weg muss sie bleiben.
- **Netzwerksuche:** UniFi, Omada und SNMP legen ein gelöschtes Netzgerät beim nächsten Lauf (Vorgabe 60 Sekunden) **neu an**
  (`netsync.upsertDevice`). Übernommene Clients kommen nur als Vorschlag zurück.
  Lösung: Sperrliste `it_net_blocked` (Quelle, Kennung, MAC, Name, wer, wann), im selben Schritt wie das Löschen geschrieben. Sie verhindert
  nur das Neuanlegen und Vorschlagen und fällt nur mit „Wieder zulassen“ weg, auch wenn jemand das Gerät von Hand neu anlegt. Die Seite
  „Netz-Abgleich“ zeigt die Liste mit „Wieder zulassen“. Ein SNMP-Ziel wird zusätzlich abgeschaltet, sonst fragt das PDH es weiter ab.

## 7. Ablauf, Sperren, Abbruch

1. **Übersicht:** Der Server löst Auswahl oder Filter selbst auf, prüft das Recht je Gerät und speichert die Liste als Auftrag im Zustand
   „Vorschau“ (30 Minuten, nur für diese Person) mit Fingerabdruck je Gerät. Später dazugekommene Geräte sind nie dabei.
2. **Start:** ein Wechsel „Vorschau → läuft“. Zweites Absenden, Zurück-Taste oder zweiter Reiter treffen denselben Auftrag und zeigen seinen
   Stand. Höchstens ein Auftrag läuft gleichzeitig (eindeutiger Index wie Migration 341).
3. **Sicherung:** ab zehn Geräten oder bei „alle“ vorher eine Sicherung wie bei „Importe löschen“; schlägt sie fehl, wird nichts gelöscht.
4. **Je Gerät:** Recht und Fingerabdruck erneut prüfen. Geändert → Gerät bleibt mit Grund. Dann **je Vorgang eine Transaktion**, zuletzt
   das Gerät mit `itDeleteTx`.

**Warum so klein:** `LockForDelete` sperrt `time_entries`, `work_sessions` und `attachments` ganz. Eine große Transaktion hielte jede Buchung im
Betrieb an. Der Preis: Kommt mitten in einem Gerät etwas dazwischen, fehlen ihm schon Vorgänge. Das Gerät bleibt dann stehen und
das Protokoll sagt „teilweise“; ein neuer Lauf macht den Rest.

**Sperrreihenfolge:** Wartungsplan → Vorgang → beteiligte Personen (aufsteigend, `timecheck.Lock`) → Buchungstabellen (ohne Warten in der Schlange) →
Zeilen. Danach wird erneut gezählt; ist eine Person dazugekommen, beginnt der Vorgang von vorn. Besetzt → bis zu drei Versuche, dann bleibt das Gerät.

**Abbruch:** „Anhalten“ wirkt nach dem laufenden Vorgang. Nach Neustart oder Rollentausch steht der Auftrag auf „abgebrochen“; er läuft **nie von
selbst** weiter, „Rest löschen“ verlangt eine neue Übersicht. Am Spiegel und in der Wartungssperre startet nichts.

**Vormerken:** dieselbe Übersicht, derselbe Grund, dasselbe Kennwort wie „Sofort löschen“. Die Seite nennt das Datum: „wird am TT.MM.JJJJ mit
allen Vorgängen gelöscht“ (30 Tage ab der Vormerkung). Eine **eigene Tabelle** `it_deletion_marks` merkt Fälligkeit, bisherigen Status und die bestätigten
Vorgänge samt Ergebnis; `deletion_requests` der übrigen Stammdaten kennt der Tageslauf nicht. Vorgemerkt wird nur, was sich auch sofort löschen
ließe (keine laufende Arbeit, keine fremden Vorgänge). Geht das Gerät wieder in Betrieb, ist die Vormerkung aufgehoben. Das Gerät geht auf „Außer Dienst“ (der Netz-Wächter meldet nicht mehr); Aufheben stellt den alten Status wieder her und geht
bis zuletzt. Vorgänge bleiben bis zum Lauf unverändert.

**Tageslauf (nur IT-Assets):**

- Nur am aktiven Server, je Gerät höchstens einmal am Tag. Bricht er ab, macht der nächste Lauf mit den übrigen Geräten weiter.
- Gelöscht wird nur, was in `it_deletion_marks` steht. Vormerkungen aus der Zeit vor dem Update stehen dort nie. Der
  Bereinigungslauf der übrigen Stammdaten bleibt von Hand und lässt IT-Assets aus.
- **Vorher Bescheid** 7 Tage und 1 Tag davor an die vormerkende Person und die Bereichsadministratoren IT. Ohne diesen Bescheid wird nicht gelöscht:
  War der Server aus, geht er nachträglich raus und der Lauf wartet noch einen Tag.
- **Alles neu geprüft:** Konto der vormerkenden Person aktiv, Recht am Gerät und an jedem Vorgang, laufende Arbeit.
- **Neue Vorgänge** seit der Bestätigung, oder ein Vorgang, der laut Bestätigung bleiben sollte und jetzt gelöscht würde: nicht löschen, melden, „neu
  bestätigen“. Neu bestätigen heißt neu vormerken, also wieder 30 Tage. Ebenso bei verlorenem Recht oder gesperrtem Konto.
- Vorübergehende Gründe (Arbeit läuft, Inventur, gerade besetzt, Sicherung fehlgeschlagen): einmal melden, am nächsten Tag wieder versuchen.
- **Sicherung immer**, auch bei einem einzigen Gerät; ohne Sicherung kein Löschen. Protokoll: „automatisch, vorgemerkt von …“.

## 8. Protokoll

`it_deletions` (wer, wann, Auswahl, Grund, Sicherung, Zustand, Summen) und `it_deletion_items` (Gerät mit Name, Seriennummer, MAC; je Vorgang Art, Nummer,
Titel, Ergebnis, Grund, Zahl der Zeiten, Minuten und Dateien). Keine Namen von Personen, die gebucht haben, keine Beschreibungen. Ohne
Fremdschlüssel, damit es bestehen bleibt. Sichtbar für `it.admin` in den eigenen Abteilungen. Grund ist Pflicht (höchstens 300 Zeichen).

## 9. Rechte und Bestätigung

- `it.admin` am Gerät (`isAreaAdmin`, samt Stammabteilung), je Gerät geprüft, in der Übersicht und unmittelbar vor dem Löschen. Kein neues Recht.
- Für die Vorgänge genügt `it.admin` in deren Abteilung; `tickets.admin` oder `tasks.admin` sind nicht zusätzlich nötig (so entschieden:
  „nur Bereichsadministrator IT“). Außerhalb davon gilt Zeile 2.
- **Kennwort** bei jedem „Sofort löschen“ und jedem Vormerken (`checkPersonPassword`, mit Bremse), auch einzeln, weil Vorgänge mitgehen. Wer kein Kennwort hat (SSO), braucht
  eine frische Anmeldung (`freshLogin`, 10 Minuten). Aufheben geht ohne Kennwort.
- Nur im Browser an der eigenen Sitzung; nie über Schnittstelle, KI-Zugang, App, Terminal oder Leitstand (Muster `mcpDeleteSessionBlock`).
- Neue Pfade in `gateRules`; der Sammelweg prüft jede Kennung selbst.

## 10. Oberfläche (nur neuer Rahmen)

- **Menüband Detailseite:** „Löschen …“ öffnet die Übersicht (dort auch „Zum Löschen vormerken“); „Vormerkung aufheben“ und Kennzeichen am Gerät.
- **Liste:** Taste „Auswählen“ blendet Kästchen ein; „Alle gefilterten“ nimmt den Filter (Kategorie, nur offline), nicht nur die sichtbaren Zeilen.
  Unten steht „12 ausgewählt · Löschen …“; vorgemerkt wird auf der Übersicht. Ohne Recht bleibt die Taste ausgegraut mit Grund.
- **Übersicht als eigene Seite** (kein Fenster, damit sie am Handy lesbar ist): Summen oben, darunter je Gerät aufklappbar, was gelöscht wird, was
  bleibt und warum. Dann Grund, bei „alle“ die Anzahl, Kennwort, Knöpfe „Endgültig löschen“ und „Zum Löschen vormerken“ mit Datum.
- **Fortschritt** auf derselben Seite (Gerät x von y, Anhalten), danach das Ergebnis.
- **Handy:** Karten statt Tabelle, Kästchen mindestens 44 px, Leiste unten fest. Fiori/Fluent, hell/dunkel, 320 bis 1366 px.
- **Widget** „IT: Löschungen“: vorgemerkte Geräte mit Datum, was neu zu bestätigen ist, und letzter Auftrag, Recht `it.admin`, gleiche Abteilungsgrenze.
- **Handbuch:** Kapitel „Infrastruktur & IT“ (So geht's: löschen, vormerken, aufheben; was bleibt), „Zeitbuchungen“ (Vermerk), „Administration“ (Bereinigung);
  vier Sprachen, Änderungsprotokoll.

## 11. Etappen

| Etappe | Inhalt | Aufwand |
|---|---|---|
| **1 Grundlage** | Zeitvermerk und Auswertung, Lücken aus Abschnitt 1, Löschkern `internal/core/itdelete`, noch ohne Knopf | etwa 18 Dateien, 1 Migration (`time_entries`) |
| **2 Einzeln sofort** | Übersicht, Kennwort, Protokoll, Sperrliste der Netzwerksuche | etwa 16 Dateien, 1 Migration (`it_deletions`, `_items`, `it_net_blocked`) |
| **3 Mehrere und alle** | Auswahl in der Liste, Auftrag im Hintergrund, Sicherung, Anhalten | etwa 10 Dateien, keine Migration |
| **4 Vormerken** | Vormerken, Aufheben, Tageslauf nach 30 Tagen, Benachrichtigungen, Widget | etwa 12 Dateien, 1 Migration (`it_deletion_marks`) |

Nummern ab 570, vor dem Merge gegen `origin/main` prüfen. Etappe 1 allein ändert nichts Sichtbares; ausgeliefert wird frühestens mit Etappe 2.

**Tests (Integration, frische Datenbank):**

- Summen je Person, Monat, Anlage, Kostenstelle und Tätigkeit sind vor und nach dem Löschen gleich; Projektbudget unverändert.
- Jede Zeile aus Abschnitt 2 je Vorgangsart, dazu jeder Punkt aus Abschnitt 3; Lagerbestand und Bewegungen unverändert.
- Gleichzeitig buchen, hochladen, stempeln: entweder Buchung oder Löschung, nie ein Verweis ins Leere; keine Verklemmung.
- Doppelt absenden, Abbruch mitten im Gerät, Neustart, geänderte Daten nach der Übersicht, entzogenes Recht zwischen Vormerken und Lauf.
- Fremde Abteilung und Stammabteilung: Anzahl ja, Titel nein. Name im Zeitvermerk nur mit `it.view`.
- Netz-Lauf nach dem Löschen legt nichts an, „Wieder zulassen“ schon; Abgleich liest nichts neu ein und sendet nichts.
- Wächter: neue Spalten auf `it_assets` oder Vorgänge müssen eingeordnet sein (`TestITDeleteCoversForeignKeys`, `TestReferenceListComplete`;
  letzterer kennt bisher keine Bezüge auf Aufgaben und Wartungen und wird erweitert).

### Nachbesserung nach zwei Prüfungen (29.12.2026, Migration 573)

Grundsatz: Gelöscht wird nur, was die bestätigte Übersicht konkret gezeigt hat; im Zweifel bleibt der Datensatz stehen.

- **Stand:** Fingerabdruck je Vorgang (Text, Status, Kommentare, Kennungen von Dateien und Zeiten, Prüfpunkte, Formulare) und je Gerät (Dateien,
  direkte Zeiten, Formulare, Kommentare). Er gehört zur Übersicht und zur Vormerkung und wird unter den Sperren verglichen. Fristen, Zuständige und
  Archiv zählen nicht.
- **Sperrreihenfolge (ersetzt Abschnitt 7):** Wartungsplan → Vorgang → Personen (aufsteigend) → Gerät → Buchungs- und Kindtabellen (alle auf einmal, ohne
  Warten) → Vormerkung → Auftrag. Danach wird neu eingeordnet. „Aufheben“ und Statuswechsel sperren ebenfalls erst das Gerät.
- **Behalten** auch bei Verknüpfung mit einem Vorgang, der bleibt (beide Richtungen), geplantem Stillstand (auch noch nicht begonnen), Freigabe eines
  Bauteils und dem Ausfall-Ticket von domainctl. **Archivieren** auch bei ausgefüllten Prüfpunkten, Messwerten und Protokollentwurf am erledigten Auftrag.
- **Verbund:** Ein laufender Auftrag gehört einem Server (`owner`) und meldet sich alle 20 Sekunden; nach 2 Minuten ohne Meldung gilt er als
  abgebrochen. Besitz und „Anhalten“ werden in jeder Transaktion geprüft, auch in der letzten am Gerät; Rechte vor jeder Transaktion.
- **Vormerkung:** Jede Änderung am Stand verlangt eine neue Bestätigung. Bescheide laufen getrennt vom Löschen und gelten nur für die Fassung der
  Vormerkung, die sie gelesen haben. Dauerhafte Gründe versprechen keinen Versuch am nächsten Tag.
- **Sicht auf gebliebene Zeiten:** Text nach dem Recht am gelöschten Vorgang (Anlage und Gruppe stehen in der Buchung), Gerätename nach `it.view` an
  der Anlage des Geräts.

## 12. Antworten des Anwenders (29.12.2026)

1. **Lagerbuchung oder Nachweis:** Vorgang archivieren (abschließen), Gerät trotzdem löschen.
2. **Vorgang gehört auch zu anderer Anlage, Projekt oder Wartungsplan:** behalten, nur das IT-Asset lösen.
3. **Vorgang in einer Abteilung ohne Recht der Person:** Gerät stehen lassen, die Übersicht nennt nur die Anzahl.
4. **Vorgemerkte Geräte:** nach 30 Tagen **automatisch** löschen (abweichend von der Empfehlung), Regeln in Abschnitt 7.
5. **Netzwerksuche:** gelöschte Geräte bleiben gesperrt, bis jemand „Wieder zulassen“ drückt.

### Zweite Nachbesserung (29.12.2026, Migration 574)

- **Verknüpfungen am selben Gerät:** Soll ein Vorgang gelöscht werden, wird unter den Sperren die ganze Kette der mit ihm verknüpften Vorgänge neu eingeordnet und mit
  der Übersicht verglichen; ihre Zeilen bleiben bis zum Ende gesperrt (ohne zu warten). Hat sich einer geändert, bleibt alles stehen.
- **Vormerkung** gilt auch nur für Anlage und Abteilungen des Geräts, wie sie beim Vormerken waren. Fehlt die Angabe, ist neu zu bestätigen.
- **Bescheid:** nennt den frühesten Termin und was mit den Vorgängen geschieht. Zwischen dem letzten Bescheid und dem Löschen liegen mindestens 24 Stunden
  (`told1_at`). Jeder Versand hat eine eigene Kennung (`telling_id`), geprüft vor jeder Nachricht und beim Abschluss.
- **Auftrag:** höchstens sechs Stunden; Panik oder Hänger beenden nur den Auftrag. „Neu prüfen“ übernimmt „alle gefilterten“ samt Anzahl und Sicherung. Ein Fehler an einem
  vorgemerkten Gerät hält die übrigen nicht auf.
- **Geplanter Stillstand:** `downtimes` wird beim Löschen mit gesperrt; wer dort einen Stillstand zu einem Vorgang beginnt, prüft danach, ob es ihn noch gibt.
