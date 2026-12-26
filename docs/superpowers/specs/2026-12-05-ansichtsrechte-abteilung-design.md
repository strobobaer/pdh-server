# Ansichtsrechte mit Abteilungsebene für alle Vorgangsarten

> **Alle sechs Fragen vom Anwender am 08.12.2026 entschieden** (Abschnitt 9),
> jeweils mit der Empfehlung. Entwurf erstellt am 05.12.2026 auf `main`
> 0.82.112, am 08.12.2026 gegen `main` 0.82.120 geprüft und berichtigt.
> Bestandsaufnahme (Stand 05.12.2026, Zeilennummern können abweichen):
> `docs/superpowers/notes/2026-12-05-ansichtsrechte-bestandsaufnahme.md`.

## 1. Worum es geht

### Anlass

Unter Verwaltung → Rollen & Rechte kann man jedes Recht auf eine Abteilung
begrenzen, z. B. „Störungen ansehen – nur in Abteilung Montage“. Beim
**Bearbeiten** wirkt diese Begrenzung. Beim **Ansehen** wirkt sie heute fast
nirgends: Wer Störungen sieht, entscheidet allein die Abteilung der Rolle.
Wer gar kein Ansichtsrecht hat, sieht den Menüpunkt nicht, kann eine Störung
über ihre Adresse, die Anlage, den Kalender oder den Copilot aber trotzdem
öffnen.

Entscheidung des Anwenders (05.12.2026): Ein Recht wie „Störungen ansehen
nur in Abteilung A“ soll **überall** gelten – in Listen, Detailseiten und
Historie. Antwort: **„ja“**. Die Einzelheiten hat der Anwender am 08.12.2026
mit den Antworten in Abschnitt 9 festgelegt.

### Ziel

- Ein Vorgang ist nur sichtbar, wenn die Person ihn ansehen darf – an
  **jeder** Stelle gleich: Liste, Baum, Kurzansicht, Detailseite, Druck,
  Export, Anlage (Reiter „Vorgänge“, Historie, Verknüpfungen), Kalender,
  Startseite, Leitstand mit Anmeldung, Planer, Suche, Benachrichtigungen,
  Chat, Copilot, KI-Zugang, Schnittstellen, App, Terminal.
- Betroffen sind alle Vorgangsarten: Störungen, Tickets, Aufgaben, Wartung
  (Pläne und Aufträge), Rüstzeiten samt „Ordnung & Sauberkeit“, Stillstände.
- Niemand wird durch das Update von seiner Arbeit ausgesperrt: Wer an einem
  Vorgang beteiligt ist, sieht ihn weiter.
- Listen bleiben schnell: Die Prüfung steckt in der Datenbankabfrage, nicht
  im Nachfiltern.

### Nicht-Ziele

- **Leitstand und Infobildschirm ohne Anmeldung** bleiben, wie sie sind
  (öffentlich gewollt, im Handbuch beschrieben).
- **Zeitbuchungen** behalten ihre eigene Regel („Zeiten aller sehen“). Nur
  der Titel eines Vorgangs in der Zeitliste folgt der neuen Regel.
- **Projekte, KVP, IT-Geräte, Lager** haben schon eigene Ansichtsregeln
  (0.82.3, 0.82.100, 0.82.106) und werden nicht angefasst.
- **Abgleich mit Fremdsystemen** und geplante Datenexporte laufen als
  System und sehen weiter alles, was sie brauchen.
- Keine neuen Rechte. Die Ansichtsrechte gibt es für alle Arten schon
  („Störungen ansehen“, „Tickets ansehen“, „Aufgaben ansehen“, „Wartung
  ansehen“, „Rüstzeiten: ansehen“, „Stillstände: ansehen und auswerten“).

### Wäre ein Fehlschlag

- Eine Stelle zeigt den Titel eines Vorgangs, den die Person auf der
  Detailseite nicht öffnen darf.
- Eine Liste wird spürbar langsamer (Ziel: Störungsliste mit 50 000
  Störungen weiter unter 0,5 s).
- Ein Techniker sieht nach dem Update „seinen“ Auftrag nicht mehr.
- Bei einem Datenbankfehler zeigt eine Seite plötzlich alles.

## 2. Heutiger Stand (kurz)

Im PDH gibt es zwei Abteilungsregeln, die beim Ansehen nicht
zusammenspielen:

1. **Abteilung der Rolle.** Eine Rolle kann einer Abteilung gehören. Dann
   sieht sie nur Vorgänge an Anlagen dieser Abteilung samt
   Unterabteilungen. Rollen ohne Abteilung und Rollen in einer
   übergeordneten Abteilung (Instandhaltung, IT, Office, GL) sehen alles.
   Diese Regel gilt für jede Vorgangsart, egal welches Recht jemand hat.
2. **Abteilungsebene eines Rechts.** Jedes Recht einer Rolle oder einer
   Person gilt überall oder nur in bestimmten Abteilungen samt
   Unterabteilungen. Beim Bearbeiten, Abschließen, Zuweisen und Löschen
   wird sie geprüft. Beim Ansehen nur an wenigen Stellen.

Die Abteilung eines Vorgangs ist die Abteilung seiner Anlage (geerbt vom
nächsten übergeordneten Knoten). Beim Bearbeiten zählt zusätzlich die
Abteilung der zuständigen Gruppe.

**Wo heute schon richtig geprüft wird:** Terminal (Person mit Karte), App
(Einzelansicht), Suche Strg+K, Lagerbewegungen, Stillstände-Auswertung,
Rüstzeit-Detailseite, Wartungstermine im Jahresplan.

**Seit 0.82.113 bis 0.82.120 neu (Stand `main` 0.82.120):**

- Die **Anlagen-Historie** nimmt nur noch Arten, für die die Person das
  Ansichtsrecht hat (`infraHistoryAllowedKinds`, dieselbe Regel wie im
  Reiter „Vorgänge“ der Anlage), und setzt die Abteilungsgrenze **in der
  Abfrage** (`infraHistoryScope`, `recScopeAt`), nicht mehr nach dem
  Abschneiden. Projekte regelt `hiddenProjectIDs`. Die Lücke „filtert erst
  nach dem Abschneiden“ ist damit geschlossen; offen bleibt, dass das Recht
  nur „irgendwo“ gilt (`hasPerm`), nicht in der Abteilung des Vorgangs.
- **Bäume auf allen Seiten** (0.82.98 Vorgänge, 0.82.100 Lager, 0.82.120):
  Der Vorgangsbaum (`work_tree.go`, `buildWorkTree`) nimmt seine Zeilen aus
  den schon abteilungsgefilterten Listen; er prüft kein Ansichtsrecht
  selbst und ist mit Teilpaket 1 mit zu ändern.
- **Projektmodus B1 mit „Bau-Sicht“** ist noch nicht auf `main`. Sobald er
  dort ist, muss er dieselbe Regel nutzen (Vorgänge eines Projekts nur
  sichtbar, wenn die Person sie sehen darf); beim Merge auf Dopplungen
  prüfen.

**Die weitesten Lücken (unverändert offen):**

1. **Störungen, Tickets, Aufgaben und Wartung prüfen beim Ansehen gar kein
   Recht** – weder Liste noch Baum, Detailseite (`FaultDetail`,
   `TicketDetail`), Kurzansicht, Historie (`historyLogin` = jeder
   Angemeldete), Kommentare, Druck, Export oder Schnittstelle. Das Menü
   blendet nur den Eintrag aus (`nav.go`). Folge: Ein Recht „nur in
   Abteilung A“ an einer Rolle ohne Abteilung sieht alles; eine Rolle ganz
   ohne Ansichtsrecht öffnet jede Störung über ihre Adresse.
2. **An der Anlage:** Der Reiter „Verknüpfungen“ („Offene Vorgänge an der
   Anlage“, verknüpfte Vorgänge, Projekttitel; `linkRecords`) prüft
   **nichts**, nicht einmal die Abteilung der Rolle. Der Reiter „Vorgänge“
   und die Historie prüfen das Recht je Art nur „irgendwo“
   (`infraRecordKindsVisible`).
3. **Kalender, Benachrichtigungen, Chat:** Der Kalender prüft nur „Kalender
   ansehen“ und die Rollen-Abteilung, kein Recht je Art. Die Push-Alarmseite
   (`push.go`) prüft das Recht nur irgendwo und keine Abteilung. Ein
   Chat-Verweis zeigt den Titel jeder Störung und jedes Tickets. Die
   Rüstzeiten-Liste zeigt mehr als die Rüstzeit-Detailseite erlaubt.

Dazu: Startseiten-Widgets, Planer, Zuweisungs-Board, Copilot und KI-Zugang
nutzen nur die Rollen-Abteilung oder das Recht irgendwo.

## 3. Geprüfte Wege

### Weg A – Recht in der Abteilung **und** Abteilung der Rolle (empfohlen)

Ein Vorgang ist sichtbar, wenn das Ansichtsrecht der Art in seiner
Abteilung gilt **und** die Abteilung der Rolle ihn zulässt – oder wenn die
Person beteiligt ist.

- **Für:** Niemand sieht nach dem Update mehr als vorher, nur weniger oder
  gleich viel. Genau so arbeiten schon Projekte (0.82.3). Ansehen und
  Bearbeiten folgen derselben Doppelregel – wer einen Vorgang bearbeiten
  darf, kann ihn auch öffnen. Die vorhandenen Bausteine für Projekte,
  Lagerbewegungen und Suche lassen sich übernehmen.
- **Gegen:** Ein Recht „Störungen ansehen in Abteilung B“ an einer Rolle der
  Abteilung A bringt nichts – die Rollen-Abteilung sperrt B weiter. Wer
  das will, muss die Rolle ohne Abteilung anlegen und alles über die Rechte
  steuern. Zwei Stellschrauben bleiben, das Handbuch muss das erklären.

### Weg B – nur noch das Recht in der Abteilung

Die Abteilung der Rolle zählt beim Ansehen von Vorgängen nicht mehr; allein
die Abteilungsebene des Rechts entscheidet.

- **Für:** Eine einzige Stellschraube, leicht zu erklären.
- **Gegen:** Rollen mit Abteilung, deren Rechte „überall“ gelten, sähen
  nach dem Update **mehr** als vorher (alle Abteilungen). Vor dem Update
  müssten alle Rollen umgestellt werden. Die Abteilung der Rolle sperrt
  heute auch Schreibwege – sie dort zu behalten und beim Ansehen
  abzuschalten, ergäbe Vorgänge, die man sieht, aber trotz Recht nicht
  bearbeiten kann. Großer Umbau ohne Vorbild im Code.

### Weg C – nur nachbessern, wo es auffällt

Nur die offenen Stellen (Verknüpfungen, Kalender, Push, Chat) bekommen eine
Prüfung, Listen und Detailseiten bleiben bei der Rollen-Abteilung.

- **Für:** Klein, schnell gebaut.
- **Gegen:** Erfüllt die Entscheidung „überall“ nicht. Das Recht „nur in
  Abteilung A“ wirkt weiter nicht auf Listen und Detailseiten.

### Empfehlung

**Weg A.** Die Regel in einem Satz:

> **Einen Vorgang sieht, wer das Ansichtsrecht seiner Art in der Abteilung
> des Vorgangs hat oder daran beteiligt ist; die Abteilung der Rolle
> begrenzt zusätzlich, wie heute.**

Abteilung des Vorgangs = Abteilung der Anlage oder der zuständigen Gruppe
(wie beim Bearbeiten). Vorgang ohne Abteilung: Ansichtsrecht irgendwo
genügt.

## 4. Verhalten im Einzelnen

### 4.1 Wer darf ansehen

- **Ansichtsrecht der Art** in der Abteilung des Vorgangs.
- **Bearbeiten, Abschließen oder Bereichsadministrator der Art** in der
  Abteilung des Vorgangs zählen als Ansehen (Frage 2). Der
  Bereichsadministrator (z. B. „Störungen: Bereichsadministrator“) schließt
  heute schon alle Rechte des Bereichs ein; ein ausdrückliches Verbot des
  Ansichtsrechts an der Person geht vor.
- **Beteiligt** (Frage 3): angelegt, verantwortlich, zugewiesen oder Mitglied
  der zuständigen Gruppe. Beteiligte sehen den Vorgang immer, unabhängig
  von Recht und Rollen-Abteilung – so wie heute.
- **Vorgänge ohne Anlage oder an Anlagen ohne Abteilung** (Frage 4): wer das
  Ansichtsrecht der Art irgendwo hat.

### 4.2 Was man ohne Ansichtsrecht sieht

An Stellen, die auf einen fremden Vorgang verweisen (Verknüpfungen,
Lagerbewegungen, Zeitbuchungen, Material am Lager, „wurde umgewandelt“),
steht ein Platzhalter „Vorgang einer anderen Abteilung“ ohne Titel und ohne
Verweis (Frage 6). Detailseite, Kurzansicht, Druck und Schnittstelle
antworten mit „Kein Zugriff“ (403) – gleich, ob der Vorgang existiert oder
nur fremd ist, dort wo das heute schon so ist. Zahlen auf Kacheln und
Reitern zählen nur sichtbare Vorgänge.

### 4.3 Terminal, Leitstand, App, KI

- **Terminal:** unverändert – es zählt die Person mit Karte. Ohne Karte
  zählt der Systembenutzer des Terminals (Rolle „terminal“, hat heute
  „Störungen/Tickets/Rüstzeiten ansehen“).
- **Leitstand ohne Anmeldung, Infobildschirm:** unverändert (Nicht-Ziel).
  **Leitstand mit Anmeldung** und Startseite folgen der neuen Regel.
- **App:** prüft schon so; Aufgaben bekommen das Recht „Aufgaben ansehen“
  (heute ohne Recht).
- **Copilot und KI-Zugang (MCP):** sehen genau das, was die Person sieht.
  Suchen, Zählen und Zusammenfassen nur über sichtbare Vorgänge.
- **Benachrichtigungen:** Push und Mail gehen wie bisher an Zuständige und
  Empfänger der Regeln. Die Alarmseite, die eine Benachrichtigung öffnet,
  prüft die neue Regel.

### 4.4 Tempo

Listen, Baum, Kalender, Widgets, Historie und Zählungen bekommen die Regel
als Bedingung **in der Datenbankabfrage**, nach dem Vorbild der
Lagerbewegungen. Kein Laden aller Kennungen und kein Nachfiltern nach dem
Abschneiden einer Seite (das heute die Anlagen-Historie leer wirken lässt).
Die Abteilungen der Person werden einmal je Anfrage ermittelt.
Messung vor und nach dem Umbau mit 50 000 Störungen in der Labor-Datenbank.

### 4.5 Fehlerfall

Kann die Abteilung oder das Recht nicht gelesen werden (Datenbankfehler),
zeigt die Stelle **nichts** bzw. „Kein Zugriff“ und schreibt den Grund ins
Server-Protokoll – nie „alles“. Heute lassen einige Helfer bei einem Fehler
offen (Bestand); auf den Ansehen-Wegen werden sie durch die geschlossenen
Gegenstücke ersetzt.

## 5. Übergang und Migration

- **Rechte, die Bearbeiten oder Abschließen erlauben, schließen Ansehen
  ein** (Frage 2) – dafür ändert sich an den Daten nichts.
- **Rollen ohne jedes Recht einer Art** (Frage 5, entschieden 08.12.2026:
  „Nichts automatisch, vorher Bericht“): Es gibt **keine Migration und keine
  automatische Vergabe**. Diese Rollen sehen den Menüpunkt heute schon nicht;
  das Ausblenden war gewollt. Sie sehen danach weiter alles, woran sie
  beteiligt sind. Vor dem Einspielen zeigt die Prüfabfrage unten, wen das
  betrifft; der Anwender entscheidet je Rolle.

### Prüfabfrage vor dem Einspielen (nur lesend)

Zeigt, wer nach dem Update **weniger** sieht: (1) Rollen ohne Ansichts-,
Bearbeiten-, Abschließen- und Administratorrecht einer Art, (2) Rollen und
Personen, deren Ansichtsrecht auf Abteilungen begrenzt ist.

```sql
-- (1) Rollen ohne jedes Recht einer Vorgangsart
WITH arten(art) AS (VALUES ('faults'), ('tickets'), ('tasks'),
                           ('maintenance'), ('setup'), ('downtime'))
SELECT r.key AS rolle, r.label, a.art,
       (SELECT count(*) FROM users u
         WHERE u.role::text = r.key AND u.active) AS aktive_benutzer
  FROM roles r CROSS JOIN arten a
 WHERE NOT EXISTS (
        SELECT 1 FROM role_permissions rp
          JOIN permissions p ON p.id = rp.permission_id
         WHERE rp.role_id = r.id
           AND p.key LIKE a.art || '.%')
 ORDER BY r.key, a.art;

-- (2) Ansichtsrechte, die nur in Abteilungen gelten
SELECT 'Rolle' AS art_der_vergabe, r.key AS wer, p.key AS recht,
       d.name AS abteilung, rd.name AS abteilung_der_rolle
  FROM role_permissions rp
  JOIN roles r ON r.id = rp.role_id
  JOIN permissions p ON p.id = rp.permission_id
  JOIN departments d ON d.id = rp.department_id
  LEFT JOIN departments rd ON rd.id = r.department_id
 WHERE p.key IN ('faults.view', 'tickets.view', 'tasks.view',
                 'maintenance.view', 'setup.view', 'downtime.view')
UNION ALL
SELECT 'Person', u.username, p.key, d.name, NULL
  FROM user_permissions up
  JOIN users u ON u.id = up.user_id
  JOIN permissions p ON p.id = up.permission_id
  JOIN departments d ON d.id = up.department_id
 WHERE up.granted
   AND p.key IN ('faults.view', 'tickets.view', 'tasks.view',
                 'maintenance.view', 'setup.view', 'downtime.view')
 ORDER BY 1, 2, 3;
```

Benutzer ohne Anmeldung als Person (`is_bot`, `is_system_user`) beim Bau
gegebenenfalls ausblenden. Das Ergebnis gehört in den Merge-Text und vor dem Einspielen auf dem
produktiven Testserver in die Rückfrage an den Anwender.

## 6. Tests und Wächter

- Tabellentest der Regel: Recht überall / nur in A / nur in B, Rolle mit
  und ohne Abteilung, beteiligt, ohne Anlage, Anlage ohne Abteilung,
  Gruppe in B, Bereichsadministrator, Verbot an der Person, Datenbankfehler.
- Je Stelle aus der Bestandsaufnahme ein Integrationstest „fremder Vorgang
  erscheint nicht“ (Liste, Detail, Kurzansicht, Druck, CSV, Historie,
  Verknüpfungen, Kalender, Widget, Push-Seite, Chat-Verweis, Copilot,
  `/api/v1`).
- **Wächter 1:** Jede Art der Rollen-Abteilung hat ein Ansichtsrecht in der
  zentralen Liste.
- **Wächter 2:** Jede lesende Route eines Vorgangs ruft die gemeinsame
  Prüfung auf (wie `TestDetailPrintRoutesRegistered`).
- **Wächter 3:** Auf Ansehen-Wegen keine Helfer, die bei Fehler offen
  lassen.
- Zeitmessung der Störungsliste mit 50 000 Störungen vor und nach dem Umbau.

## 7. Handbuch und Änderungsprotokoll

- Kapitel „Administration“: Abschnitt „Rechte je Abteilung“ um das Ansehen
  ergänzen (das Handbuch verspricht das Beispiel „Störungen sehen überall“
  schon heute); Zusammenspiel Rolle mit Abteilung / Recht mit Abteilung in
  zwei Sätzen und einem „So geht's“: „Ein Team soll nur seine Störungen
  sehen“.
- Kapitel der Vorgangsarten: Satz „Sie sehen Vorgänge, für die Sie das
  Ansichtsrecht haben oder an denen Sie beteiligt sind.“
- Änderungsprotokoll je Teilpaket unter `### Sicherheit`.

## 8. Teilpakete

Jedes Teilpaket ist eine eigene Korrekturversion mit Handbuch,
Änderungsprotokoll und Schlussprüfung. Reihenfolge:

1. **Regel und Kern:** gemeinsame Prüfung (Einzelvorgang und
   Abfrage-Bedingung), Störungen, Tickets, Aufgaben, Wartung: Liste, Baum,
   Board, Kurzansicht, Vorschau, Detailseite, Druck, CSV, Anhänge und
   Kommentare, `/api/v1`; keine Migration (Frage 5); Wächter 1–3.
2. **Anlage und Planung:** Reiter „Vorgänge“ und Anlagen-Historie (Recht in
   der Abteilung statt „irgendwo“; die Abfrage-Grenze gibt es seit 0.82.113),
   Verknüpfungen; Kalender, Startseiten-Widgets, Leitstand mit
   Anmeldung, Planer, Zuweisungs-Board; Bau-Sicht des Projektmodus, falls
   dann auf `main`.
3. **Rest und Angleich:** Copilot, KI-Zugang, Push-Alarmseite,
   Chat-Verweise, Neu-anlegen-Assistent, Kategorien- und Partner-Zählung,
   „wurde umgewandelt“, Titel in Zeitbuchungen; App-Aufgaben mit „Aufgaben
   ansehen“; Rüstzeiten-Liste wie Detailseite; „beteiligt“ bei Rüstzeiten
   und Stillständen angleichen (Frage 3).

## 9. Entschieden am 08.12.2026

Der Anwender hat alle sechs Fragen mit der jeweiligen Empfehlung
beantwortet. Damit gilt:

1. **Rolle und Recht: Beides (Weg A).** Man sieht nur, was das Recht **und**
   die Abteilung der Rolle erlauben. Niemand sieht nach dem Update mehr als
   vorher. Für „Recht in einer anderen Abteilung als die Rolle“ wird die
   Rolle ohne Abteilung angelegt.
2. **Bearbeiten schließt Ansehen ein: Ja.** Wer in einer Abteilung
   bearbeiten, abschließen oder als Bereichsadministrator verwalten darf,
   sieht dort auch, ohne extra Ansichtsrecht. Ein ausdrückliches Verbot des
   Ansichtsrechts an der Person geht vor.
3. **Beteiligte sehen ihren Vorgang immer: Ja, alle Arten gleich.** Angelegt,
   verantwortlich, zugewiesen oder zur zuständigen Gruppe gehörend – auch
   ohne Recht. Bei Rüstzeiten zählt künftig auch die Gruppe, bei Stillständen
   auch Verantwortliche (Teilpaket 3).
4. **Vorgänge ohne Anlage oder an Anlagen ohne Abteilung:** sichtbar für wen
   das Ansichtsrecht der Art **irgendwo** hat.
5. **Rollen ganz ohne Ansichtsrecht beim Update: nichts automatisch, vorher
   Bericht.** Keine Migration zur Rechtevergabe; die Prüfabfrage in
   Abschnitt 5 liefert den Bericht, der Anwender entscheidet je Rolle.
6. **Verweis auf einen nicht sichtbaren Vorgang: Platzhalter** „Vorgang einer
   anderen Abteilung“ ohne Titel und ohne Verweis; Summen und Mengen bleiben
   stimmig (wie bei den Lagerbewegungen).

## 9a. Entschieden am 26.12.2026

- **Projektmitglieder** sehen die Vorgänge an den Anlagen ihres Projekts, solange diese im Bau sind,
  auch ohne Ansichtsrecht.
- **Vorgänge ohne Zuständigen:** „nur noch mit Ansichtsrecht, Wahlschalter in den
  Systemeinstellungen“ – `rights.unassigned_open`, Vorgabe aus.

## 10. Für den Bau

Stand `main` 0.82.120; Zeilennummern ändern sich, die Namen zählen.

- Gemeinsame Prüfung: `viewRights` (`internal/web/view_rights.go`, heute nur
  Projekt und KVP) um fault, ticket, task, maintenance_task, maintenance_plan,
  setup, downtime erweitern; `canViewRec`/`canViewRecAs` prüfen dann von
  selbst an allen Stellen, die sie schon aufrufen (Gate in `perm_gate.go`,
  `canViewRecord` in `record_links.go`, Chat). Bearbeiten/Abschließen/
  Bereichsadministrator in derselben Abteilung als Ansehen werten (Frage 2) –
  zentral in `canViewRec`, nicht je Stelle. `involvedSource` kennt heute nur
  Projekt, KVP und IT-Asset; es braucht die Beteiligung der neuen Arten aus
  `scopeTables` (`dept_scope.go`).
- Abfrage-Bedingung: neuer Baustein nach dem Vorbild `movesRefVisibleSQL`
  (`movement_ref.go`), `scopeCond` (`dept_scope.go`) und `recScopeAt`
  (`infra_records.go`, seit 0.82.113 in Reiter „Vorgänge“ und Anlagen-
  Historie); `viewFilter`/`tableIDs` (`view_rights.go`) nicht für Vorgänge
  verwenden (laden ganze Tabellen). Abteilung des Vorgangs wie
  `recordDeptQuery` (`perm_gate.go`) bzw. `recordDeptSource`: Anlage über
  `infrastructure_department` ∪ Gruppe.
- Listen und Bäume laden bisher über `scopeAllowedIDs`/`allowedIDsFor`
  (`dept_scope.go`) alle erlaubten Kennungen; der Vorgangsbaum
  (`workTreeFor` in `work_frame.go`) bekommt seine Karten schon gefiltert
  (`workTreeInput`). Beides auf die neue Abfrage-Bedingung umstellen.
- Rollen-Abteilung (`DepartmentScopeMiddleware`, `APIDepartmentScope`)
  bleibt; das Ansichtsrecht kommt dazu (Weg A, wie Projekte in
  `dept_scope.go`, Abschnitt `viewType`).
- Fehlerfall: nur `deptScopeForErr`, `recordDepartmentsErr`,
  `viewDepartments`, `mayOnRecord` auf Ansehen-Wegen.
- `scopeTables.people` (`dept_scope.go`) und `involvedSource`
  (`view_rights.go`) zu einer Quelle für „beteiligt“ zusammenführen
  (Frage 3).
- Anlagen-Historie und Reiter „Vorgänge“: Abfrage-Grenze gibt es schon
  (0.82.113); nur das Recht „irgendwo“ (`infraRecordKindsVisible`,
  `infraRecordViewPerm`) durch das Recht in der Abteilung ersetzen
  (Teilpaket 2).
- `linkRecords` (`record_links.go`) bekommt erstmals überhaupt eine
  Prüfung (Teilpaket 2).
- App: `appViewPerm` für Aufgaben (`app_work.go`, heute `""`) auf
  `tasks.view` (Teilpaket 3).
- **Keine Migration** (Frage 5), kein neues Recht. Falls beim Bau doch eine
  nötig wird: nächste freie Nummer zum Zeitpunkt des Baus (heute 259),
  `migrations/checksums.txt` nachziehen.
- Projektmodus B1 („Bau-Sicht“) ist noch nicht auf `main`; beim Merge auf
  Doppelungen und dieselbe Regel prüfen.
- Bekannte offene Bestandspunkte, die angrenzen und mit Teilpaket 1
  geschlossen werden sollten: `/api/v1/attachments/{id}` und
  `/api/v1/time/{id}` prüfen die Abteilung des Vorgangs nicht.