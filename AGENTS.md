# Agent Guidance

This repo uses RunQL for SQL workflows and schema exploration.

<!-- RUNQL:BEGIN -->
# RunQL Context

This workspace stores RunQL files locally under this project folder.

RunQL storage root:

./RunQL

Useful paths:

- Queries: ./RunQL/queries
- Query index: ./RunQL/system/queries/queryIndex.json (auto-updated when a query is saved)
- Schemas: ./RunQL/schemas
- Connection profiles: ./RunQL/system/connections.json
- Prompt templates: ./RunQL/system/prompts

## Required Workflow (SQL Queries)

1. Search for existing queries first — check the query index and `./RunQL/queries` (including subdirectories).
2. If nothing relevant exists, read the schema and docs under `./RunQL/schemas`. Use `./RunQL/schemas/<connection>/manifest.json` to find available schemas, then read only the relevant `./RunQL/schemas/<connection>/<schema>/schema.json` and `description.json`. Ignore `./RunQL/schemas/deleted/` and `*_deleted` folders unless the user asks for archived content.
3. Only then create a new SQL query file. Prefer to reuse or extend existing patterns. Put saved SQL under `./RunQL/queries/<connection>/`.

## Required Workflow (Documentation Requests)

1. **SQL query documentation:** follow `./RunQL/system/prompts/markdownDoc.txt`. Output goes in the same directory as the query with the same base name and a `.md` extension (e.g., `olympic_gold.sql` → `olympic_gold.md`).
2. **Schema description:** follow `./RunQL/system/prompts/describeSchema.txt`. Output goes to the matching bundle folder as `./RunQL/schemas/<connection>/<schema>/description.json`.
3. **Inline SQL comments:** follow `./RunQL/system/prompts/inlineComments.txt`.

Secrets are stored in VS Code SecretStorage and are not present in these files.
<!-- RUNQL:END -->

## Handbuch (In-App-Hilfe) mitpflegen

Das Benutzerhandbuch liegt in der Anwendung unter `/help` (Navigation → Handbuch;
Kontexthilfe im Hilfe-Reiter der rechten Seitenleiste). **Jede Anpassung oder
Änderung an Funktionen, Oberfläche oder Abläufen muss im selben Schritt in
Handbuch und Hilfe nachgezogen werden: Neues ergänzen, Geändertes anpassen,
Entfallenes oder Veraltetes bereinigen (entfernen).**

- Texte: `web/templates/help.gohtml` – ein `<section class="hb-ch" id="…" data-pages="…">`
  je Kapitel. `data-pages` listet die `BaseData.Page`-Kennungen, für die das
  Kapitel als Kontexthilfe erscheint. Neue Kapitel zusätzlich in
  `helpChapterIDs` (`internal/web/help.go`) eintragen.
- Illustrationen: `web/templates/widgets/help_figures.gohtml` (schematische SVGs) –
  bei geänderter Oberfläche die passende Skizze anpassen.
- Automatisch aktuelle Abschnitte (Berechtigungen, Feldsatz-Module, Feldtypen,
  Etikettenformate, Version) kommen aus `internal/web/help.go` und müssen nicht
  von Hand gepflegt werden.
- Schreibstil: für Anwender im Betrieb, kurze Sätze, „So geht's“-Schritte
  (`.hb-howto` / `.hb-steps`) statt Funktionslisten.
- `TestHelpCoversAllPages` schlägt fehl, wenn eine neue Seite kein Kapitel hat;
  `TestHelpChaptersMatch` prüft Kapitel-IDs und Bildschirmfoto-Bereiche.

## Versionierung mitpflegen

Die Versionsnummer steht **nur** in `VERSION` (x.y.z), die Änderungen in
`CHANGELOG.md`. Beide werden ins Programm eingebettet (`version.go`) und
erscheinen in der Kopfzeile, unter `/health`, in Sicherungen, im
Server-Protokoll, im Handbuch-Kapitel „Versionen & Updates“ und bei der
Update-Prüfung (Core-Einstellungen liest `VERSION`/`CHANGELOG.md` von GitHub main).

- Jede für Anwender sichtbare Änderung bekommt einen Stichpunkt in
  `CHANGELOG.md` unter `### Neu`, `### Geändert`, `### Behoben` oder
  `### Sicherheit` – in Anwendersprache, ein Satz je Punkt.
- Ist die aktuelle Version schon auf GitHub (`git show origin/main:VERSION`
  gleich `VERSION`), eine neue Version anlegen: **immer die nächste
  Korrekturversion** (0.76.3 → 0.76.4 → 0.76.5), auch bei neuen Funktionen.
  Nebenversionen (0.77.0, 0.78.0 …) vergibt nur der Anwender selbst –
  0.77.0 ist für den Spiegelserver reserviert. Sonst in den obersten, noch
  nicht veröffentlichten Eintrag ergänzen.
- Kommt während der Arbeit ein weiteres Funktionspaket dazu, das der
  Anwender als eigene Version nennt, bekommt es die nächste
  Korrekturversion mit eigenem Eintrag.
- Neuer Eintrag: `## [x.y.z] – JJJJ-MM-TT` ganz oben, `VERSION` gleichzeitig ändern.
- `TestChangelogMatchesVersion` prüft, dass `VERSION` und oberster Eintrag
  übereinstimmen und die Versionen absteigend sortiert sind.

## Design-Stil (Fiori/Fluent) mitpflegen

Die Oberfläche hat zwei Design-Stile: **Fiori** (wie SAP, Standard) und
**Fluent** (wie Windows 11). Logik in `internal/web/ui_style.go`, Aussehen
allein in CSS über `html[data-style="fiori"]` bzw. `"fluent"`.

- Neue oder geänderte Oberfläche in **beiden Stilen und hell/dunkel**
  prüfen. Farben, Ecken und Schatten über die Variablen (`--bg`, `--bg2`,
  `--text`, `--muted`, `--border`, `--accent`, `--shadow-card`) statt fester
  Werte, dann passen beide Stile automatisch.
- Seiten mit **eigenem Seitenkopf** (nicht `base.gohtml`, z. B.
  `login.gohtml`, `easy.gohtml`, `global_dashboard.gohtml`) müssen
  `document.documentElement.dataset.style` setzen und eine Fiori-Variante
  ihrer Regeln haben.
- Der Akzent kommt immer aus dem Farbschema (`--accent`), nie aus dem Stil.

## Gestaltungsgrundlage (seit 0.82.62)

- Stil und Skripte des Rahmens liegen in `web/static/ui/`
  (`tokens.css` = Gestaltungswerte, `pdh.css`, `pdh-*.js`) und kommen über
  `uiURL` als `/vendor/<Version>/ui/<Datei>` (ein Jahr zwischengespeichert).
  Neue Regeln und Skripte dorthin, **nicht** inline in `base.gohtml`
  (`TestBaseInlineBudget`, höchstens 16 KB inline).
- **Keine Vorlagen-Syntax in `web/static/ui/`** (`TestUIFilesNoTemplateSyntax`):
  Werte kommen aus dem Datenblock `pdh-boot` im Kopf von `base.gohtml`
  (`window.PDH_BOOT`, Eintrag im `dict` ergänzen), Texte über `pdhT("…")`
  mit Eintrag im `"t"`-Teil desselben Blocks.
- Farben, Abstände, Schriftgrößen, Ecken und Schatten nur aus `tokens.css`
  (`--sp-*`, `--fs-*`, `--r-*`, `--ok/--warn/--err/--info` samt `-soft`).
  `TestColorLiteralsRatchet`: feste Farbwerte je Datei dürfen nur sinken
  (`internal/web/testdata/color_literals.txt`; nach dem Entfernen senken mit
  `PDH_COLOR_BASELINE_UPDATE=1 go test ./internal/web -run TestColorLiteralsRatchet`).
  Ausnahmen: E-Mails, Druckblätter, Handbuch-Skizzen. Übersicht im PDH unter
  Verwaltung → Gestaltung.
- Tests, die Code des Rahmens suchen: `baseWithUI(t)` (Quelltext samt
  `web/static/ui/`), `withUIScripts(t, seite)` (Seite samt eingebundener
  Skripte), `bootValue(t, seite, schlüssel)` (Wert aus `pdh-boot`).

## Kopfleiste

- **Uhr und Benutzermenü müssen immer ganz sichtbar sein** – auf jedem
  Gerät, bei jeder Vergrößerung. Sie schrumpfen nie.
- Wird es eng, kürzt sich zuerst der Seitentitel; danach blendet
  `pdhTopbarFit()` (in `web/static/ui/pdh-app.js`) Knöpfe nach `data-tb-hide` aus,
  kleinste Zahl zuerst: 1 Im Chat teilen, 2 Copilot, 3 Hell/Dunkel,
  4 Chat, 5 rechte Seitenleiste, 6 Sprache (soll möglichst bleiben),
  7 Verlaufspfeile (gehen als Letzte; Tasten Alt+Umschalt+←/→/↓ bleiben).
- Neue Kopfleisten-Knöpfe: nur Symbol, Erklärung im `title`-Tooltip und
  `aria-label`, kein Text neben dem Knopf; eine passende `data-tb-hide`-Zahl
  vergeben. Was ausgeblendet werden kann, muss anders erreichbar bleiben
  (Eintrag im Benutzermenü, sichtbar über `html.tb-off-N`, oder Reiter in
  der rechten Seitenleiste).
- Änderungen an der Kopfleiste bei 320, 390, 768, 1024 und 1366 px Breite
  sowie mit 120–160 % Größe prüfen.
- **Neuer Rahmen** (`frame.gohtml`, Schalter im Benutzermenü; seit 0.82.68 nach
  Entwurf 0.90.0 Abschnitt 11): Kopfzeile nur Logo, Seitentitel und Uhr
  (`frame-top` in `widgets/frame_new.gohtml`), Benutzermenü fest links unten
  (`frame-user`), alle Funktionen im Menüband (`ribbon.go`, Seitenaktionen in
  `page_actions.go`). Uhr und Benutzerknopf schrumpfen nie, der Titel kürzt sich.
  Keine neuen Knöpfe in die Kopfzeile – neue Funktionen gehören ins Menüband.
  **Einzige Ausnahme (Anwender 23.12.2026):** die Verlaufspfeile Zurück/Vor und
  „Zuletzt geöffnet“ links neben dem Logo (`ui-history` in `frame_shared.gohtml`,
  `pdh-history.js`; im klassischen Rahmen `data-tb-hide="7"`, im neuen unter 480 px
  ausgeblendet), zusätzlich im Menüband „Ansicht“ → „Verlauf“.
  Gemeinsame Teile beider Rahmen nur in `frame_shared.gohtml`; der klassische
  Rahmen (`base.gohtml`) muss unverändert aussehen (`TestClassicTopbarUnchanged`).

## Alles Buchbare ist im Stamm sichtbar (Anwender 09.12.2026)

**Was gebucht werden kann, muss im Stamm des Datensatzes sichtbar sein** – auch
wenn dort nur verlinkt wird. Gilt für Zeit, Material (Lagerbewegungen),
Betriebsmittel, Ressourcen und alles, was später dazukommt.

- Neue Buchungsart oder neues Buchungsziel: im selben Paket an der Stammseite
  des Ziels (Anlage, Fuhrpark, IT-Gerät, Vorgang, Teil, Lagerort, Person …)
  einen Reiter oder eine Karte „Buchungen“ ergänzen: **Summe gesamt und
  Einzelbuchungen**, oder mindestens ein Link in die gefilterte Liste
  (z. B. `/time?anlage=<id>`).
- Summe und Liste müssen dieselben Buchungen meinen wie die Auswertung
  (laufende und unbestätigte zählen nicht; Vorgangsbuchungen ohne eigene Anlage
  über die Anlage des Vorgangs; nichts doppelt zählen).
- Sicht wie bei den Rechten: alle, die den Datensatz sehen, sehen die Summe;
  Einzelbuchungen anderer nur mit dem Recht für fremde Buchungen
  (`h.hasPermRec`, Abteilung des Ziels).
- Beide Rahmen (klassisch und neu), Handbuch-Kapitel und Änderungsprotokoll
  mitpflegen. Fehlt der Stamm-Eintrag, ist das Paket nicht fertig.

## Rechte mitpflegen

- **Alles neu Hinzugefügte braucht ein Recht.** Neue Seiten, Widgets,
  Aktionen und Schnittstellen prüfen ein Recht (`h.hasPerm`, für einen
  bestimmten Datensatz `h.hasPermRec`); das Recht per Migration anlegen
  (`permissions`, passende Kategorie aus `permCategoryOrder`) und den
  Rollen geben, die es bisher stillschweigend durften – niemand soll
  durch ein Update ausgesperrt werden.
- **Rechte haben eine Abteilungsebene.** Ein Recht gilt überall oder nur
  in einer Abteilung samt Unterabteilungen (`role_permissions.department_id`,
  `user_permissions.department_id`, `internal/core/rbac/scope.go`). Bei
  Aktionen an einem Datensatz immer `h.hasPermRec(r, recht, typ, id)`
  statt `h.hasPerm` verwenden, damit die Abteilung zählt.
- **Alle neuen Datensatzwege laufen über die zentrale Abteilungsregel**
  (`hasPermRec` → `recordPermFor`, Sicht über `sightCond`/`deptScopeForErr`).
  Die Stammabteilung eines Administrators (`rights.admin_home`, Modus „on“)
  ist eine echte Grenze: Neue Datensatzpfade tragen sich in
  `adminHomeRecordRe`/`adminHomeRefType` (`admin_home_gate.go`) ein, neue
  Lager-/Messmittel-Abkürzungen für „admin“ gibt es nicht
  (`permScopeOf`, `stockPermAll`). Hintergrundläufe und Benachrichtigungen
  haben keinen Anfrage-Akteur (`withAdminActor`) und bleiben frei. Jeder neue
  Weg, auf dem eine Person handelt (neue Anmeldeart, Middleware vor der
  Anmeldung der Route), setzt den Akteur (`adminActorCtx`, Cookie: Sitzung,
  Bearer/App/Karte: ohne Freigabe). Kurzschlüsse „Administrator = überall“
  bei Datensätzen nutzen `adminHomeLimit`/`scopeHome` (schneiden mit der
  Stammabteilung, `adminHomeCut`); Rechte an Abteilungen immer über `hasPermIn`,
  nie `rbac.HasPermissionInDepartment` direkt. Ausnahmen wie „beteiligt“
  gelten erst innerhalb der Grenze (`adminHomeRecordBlocked`); eine nicht
  aufgelöste Abteilung ist nie „abteilungslos“ (`adminHomeBlocksResolved`);
  Änderungen am Abteilungsbaum und an Stammabteilungen unter
  `adminHomeLockTx`/`adminHomeLockConn`, `adminHomeCacheClear` erst nach dem Commit.
- **Jeder Bereich hat einen Bereichsadministrator** (`<bereich>.admin`). Er
  hat alle Rechte des Bereichs und darf als Einziger endgültig löschen
  (`h.isAreaAdmin`, Löschrouten in `gateRules`, `perm_gate.go`). Neue
  Bereiche bekommen ein eigenes `.admin`-Recht, neue Lösch-Aktionen prüfen es.
- Rechte nur weitergeben, die man selbst hat (`mayGrant` / `mayGrantIn`).
- **Jedes neue Recht wird in `internal/core/rbac/hierarchy.go` eingeordnet**
  (Tätigkeitsrecht → Leserecht desselben Bereichs, oder begründet „eigenständig“;
  `TestPermHierarchyCoversAllPermissions` schlägt sonst fehl). Eine Seite prüft
  zum Lesen nur das Leserecht, nie „Lesen oder Bearbeiten“ von Hand.
- **Bereiche der Seitenleiste** haben je ein Anzeigerecht `bereich.<bereich>`
  (`area_rights.go`, „Start“ ausgenommen). Es blendet nur aus und sperrt nichts.
  Ein neuer Bereich braucht sein Recht per Migration; eine Migration, die eine
  anmeldbare Rolle anlegt, gibt ihr auch die `bereich.*`-Rechte.
- Handbuch-Kapitel „Administration“ und das Änderungsprotokoll (`### Sicherheit`)
  mitpflegen.

## Prüfung vor jedem Merge (GitHub main ist führend)

Der Branch `main` auf GitHub ist **immer führend**. Es arbeiten mehrere
Sitzungen gleichzeitig am PDH-Server. Deshalb vor **jedem** Merge prüfen,
ob es Dopplungen oder Abweichungen zum aktuellen Stand gibt:

1. `git fetch origin main` und den eigenen Branch auf den neuesten Stand
   von `origin/main` bringen (mergen). Konflikte zugunsten von `main`
   auflösen und die eigene Änderung darauf neu aufsetzen.
2. **Dopplungen suchen:** Gibt es auf `main` schon dieselbe oder eine
   ähnliche Funktion, Route, Migration, Recht, Vorlage, Hilfsfunktion
   oder denselben Handbuch-Abschnitt? Dann das Vorhandene nutzen bzw.
   erweitern statt doppelt anlegen (`git diff origin/main...HEAD`,
   `grep` nach Namen, Routen und Rechte-Schlüsseln).
3. **Abweichungen klären:**
   - Migrationsnummern dürfen nicht doppelt vergeben sein; sonst die
     eigene umnummerieren.
   - `VERSION` und `CHANGELOG.md` müssen über `main` liegen; sonst die
     nächste Korrekturversion nehmen und den Eintrag nach oben setzen.
   - Geänderte Funktionen, Signaturen und Vorlagen von `main` übernehmen
     und den eigenen Code daran anpassen.
4. Gefundene Dopplungen und Abweichungen **gleich beheben** und
   einarbeiten, nicht nur melden.
5. Danach Tests (`go test ./...`), Build und ggf. Browser-Prüfung erneut
   laufen lassen und erst dann mergen.
6. Im Pull-Request-Text kurz festhalten, was die Prüfung ergeben hat
   (z. B. „keine Dopplungen“ oder „Migration 152 → 154 umnummeriert“).

Push, Merge und Einspielen nur mit ausdrücklicher Freigabe des Anwenders –
mit einer **Dauerfreigabe für `main` und den Testverbund** (Anwender
24.11.2026): Ist die Schlussprüfung eines Pakets grün (keine offenen
kritischen oder wichtigen Befunde, auch nicht aus der Codex-Prüfung) und
laufen `go vet ./...`, `go test ./...` und die Integrationstests, darf ohne weitere Rückfrage
gemergt, gepusht und der Testverbund aktualisiert werden. **Nicht davon gedeckt:** 10.10.0.202
(Einspielen nur mit dem Anwender und mit Sicherung), Force-Push, Löschen
von Migrationen.
Ist `gh` nicht verfügbar, wird wie bisher lokal gemergt:
`git checkout main && git merge --ff-only origin/main && git merge --no-ff <branch> -m "Merge: <Thema> (x.y.z)"`,
das Prüfergebnis kommt dann in den Text des Merge-Commits, danach
`git push origin main`.

## Testverbund aktualisieren

Testverbund: `pdh` 10.10.0.14 und `pdh-server` 10.10.0.17 (Server, gemeinsame
Adresse 10.10.0.15), Zeuge als Docker-Container auf dem Windows-Rechner
(10.10.0.231). **10.10.0.202 ist eine produktive Testversion** (Festlegung
des Anwenders vom 21.11.2026): Einspielen ist dort erlaubt, aber **nur mit
einer Sicherung vorher** (siehe „10.10.0.202 aktualisieren“). Andere
Änderungen an 202 (Einstellungen, Daten, Netz, Dateien am Server) weiterhin
nur nach Rückfrage.

1. Aktiven Server feststellen (nur lesend):
   `ssh michael@10.10.0.14 'sudo -n pdh-ha status'` bzw. `…@10.10.0.17`.
   Vorher mit `sudo -n pdh-ha update status` prüfen, dass kein Auftrag einer
   anderen Sitzung läuft – das gilt auch vor jedem Neustart eines Servers.
2. Am **aktiven** Server das Verbund-Update starten:
   `sudo -n pdh-ha update start <voller Commit von main> --version x.y.z`.
3. Verlauf mit `sudo -n pdh-ha update status` verfolgen, bis
   „Update auf x.y.z abgeschlossen“. Die Zeile „Fehlerhafte Versionen: …“
   nennt alte, zurückgesetzte Stände und ist kein Fehler des laufenden
   Updates. Die Server tauschen dabei die Rollen.
   **Währenddessen keine schweren Testläufe auf dem Entwicklungsrechner** (er trägt die VM `pdh-server`; Überlast löst eine Übernahme aus).
4. Danach prüfen: beide Server melden die neue Version; Migration und neue
   Rechte sind da (`sudo -n -u postgres psql -d pdh …`); die Spiegelung
   läuft wieder (ein rsync-Fehler direkt nach dem Rollentausch ist
   vorübergehend).
5. Der Zeuge (`pdh-ha-witness-witness-1`) zieht über seinen Helfer-Container
   `pdh-ha-witness-updater-1` innerhalb von etwa 5 Minuten selbst nach.
   Kein SSH nötig; Stand: `docker exec pdh-ha-witness-witness-1 pdh-ha status`.

## 10.10.0.202 aktualisieren

202 ist ein Einzelserver (systemd, kein `pdh-ha`). Erst einspielen, wenn die
neue Version auf `main` und dem Testverbund geprüft ist.

1. Stand lesen: `curl -s http://10.10.0.202:8090/health` (Version, Commit,
   `migrations_ok`).
2. **Sicherung vorher:** in der Oberfläche von 202 unter Datensicherung
   „Jetzt sichern“ und abwarten, bis der Lauf erfolgreich ist. Ohne
   erfolgreiche Sicherung nicht einspielen. Zusätzlich legt der
   Update-Agent beim Update selbst eine Rückfallkopie der Datenbank an
   (Server-Protokoll: „Sicherung vor Update ausgelassen – Rückfallkopie
   vorhanden“).
3. Einspielen: Core-Einstellungen → „Update prüfen“, dann „Update
   installieren“. Der Agent baut, zählt herunter, startet neu, prüft und
   setzt bei einem Fehler selbst zurück.
4. Prüfen: `/health` meldet die neue Version und den Commit von `main`;
   `ssh michael@10.10.0.202 "journalctl -u pdh --since '-15 min' --no-pager | grep -E ' (ERR|FTL) |\"level\":\"(error|fatal|panic)\"'"`
   zeigt keine neuen Fehler.

Zugang von hier: SSH als `michael` geht, `sudo -n` verlangt dort ein
Kennwort, das Dienstprotokoll ist ohne `sudo` lesbar. Die Zugangsdaten aus
der `.env` (Datenbank, Update-Agent) nicht auslesen. Eine Anmeldung an der
Oberfläche von 202 ist von hier nicht eingerichtet – die Knöpfe in Schritt 2
und 3 drückt bis auf Weiteres der Anwender.

## Browserprüfung auf dem Testverbund

- Das PDH ist im Testverbund unter `http://10.10.0.15:8090` erreichbar
  (`https://10.10.0.15` ist Nextcloud). Ist kein Chrome installiert:
  Edge über `playwright-core` (`channel: 'msedge'`) aus einem eigenen
  Ordner im Scratchpad steuern; auf das Laden der Seite warten, nicht auf
  „networkidle“ (Live-Verbindungen bleiben offen).
- Anmeldung mit dem Prüfkonto `abnahme-abgleich` (Rolle admin). Es ist
  außerhalb von Prüfungen gesperrt (`active = false`, Kennwort-Hash
  durch einen Sperrwert ersetzt).
- Zum Prüfen am aktiven Server entsperren: zufälliges Einmal-Kennwort
  erzeugen, bcrypt-Hash (`bcrypt.DefaultCost`) setzen, `active = true`.
  Kennwort nur im Scratchpad ablegen, nie in Dateien des Repositorys,
  Commits oder Antworten.
- Prüfen in Fiori und Fluent, hell und dunkel, bei den in diesem Dokument
  genannten Breiten. Testdaten, die dabei entstehen, danach entfernen.
- Danach das Konto **wieder sperren** (alten Sperrwert zurückschreiben,
  `active = false`) und die Sperre an **beiden** Servern selbst nachprüfen.
- Der Nextcloud-Abgleich legt für Testbenutzer Konten in Nextcloud an und
  löscht sie nie. Nach jeder Abnahme am aktiven Server nachsehen
  (`sudo -n -u www-data php /var/www/nextcloud/occ user:list | grep -i zz`)
  und Reste mit `occ user:delete <name>` entfernen.

## Arbeitsweise und offene Punkte

- Zu Beginn die **Liste der offenen Punkte** unten lesen und mit dem
  tatsächlichen Stand abgleichen (`git status`, `git fetch origin main`,
  `VERSION`, Testverbund nur lesend).
- Die Punkte **Schritt für Schritt** abarbeiten wie ein Programmierer:
  erst am Code prüfen, ob der Punkt noch stimmt, dann bauen, testen
  (`go vet ./...`, `go test ./...` in Git Bash mit Labor-Datenbank),
  Handbuch und Änderungsprotokoll nachziehen, lokal committen.
- **Nachfragen**, wenn eine Entscheidung dem Anwender gehört (Umfang,
  Bedienung, Rechte, alles mit Wirkung nach außen). Bis zur Antwort mit
  dem weitermachen, was davon nicht abhängt.
- Größere Pakete: erst Entwurf (`docs/superpowers/specs/`), vom Anwender
  bestätigen lassen, dann Plan und Bau.
- Die Liste **im selben Schritt pflegen**: Erledigtes streichen, Neues
  eintragen, Stand und Datum anpassen.
- **Codex** (Anwender 24.11.2026: „Prüfer + zweite Sitzung“, sparsames
  Modell): zusätzlicher Prüfer jedes Pakets vor dem Merge und Bauender
  abgegrenzter Pakete in einem eigenen Arbeitsordner (Entwurf und Auftrag
  schreibt Claude, Claude prüft). Modell `gpt-6.2-sol` (`spark` geht mit
  dem ChatGPT-Konto nicht). Die Sandbox von Codex kann hier weder Dateien
  lesen noch `git` ausführen – den Diff deshalb in den Auftrag legen
  (`codex-companion.mjs task --model gpt-6.2-sol --prompt-file <datei>`).
  Code geht dabei an OpenAI; nie Zugangsdaten, nie 10.10.0.202.
- **Betriebssystem-Updates (apt):** Auf 10.10.0.14, 10.10.0.17 und
  10.10.0.202 liegt `/usr/local/sbin/pdh-os-update` (nur `check` und
  `install`, Protokoll `/var/log/pdh-os-update.log`, startet keine Dienste
  neu, meldet „NEUSTART NÖTIG“). Auf 202 erlaubt
  `/etc/sudoers.d/91-pdh-os-update` beide Aktionen ohne Kennwort;
  `install` dort nur mit Freigabe des Anwenders und Sicherung. Im
  Testverbund erst der passive Server (Pakete, Neustart, warten bis die
  Übernahmesperre weg ist), dann der aktive (Pakete, Neustart → der
  andere übernimmt) – vorher `pdh-ha update status`.

## Stand und offene Punkte (bereinigt 24.12.2026)

Der Verlauf bis 0.82.279 steht in `docs/archiv/agents-offene-punkte-bis-2026-12-19.md`, der Abschnitt bis
0.82.384 im Wortlaut (Umzüge, Folgepunkte, Grenzen) in `docs/archiv/agents-offene-punkte-bis-2026-12-23.md`,
Einzelheiten zu 0.82.343–367 in `docs/superpowers/notes/2026-12-23-stand-0-82-367.md`. **Nur nachschlagen**,
wenn ein Thema bearbeitet wird. Neue Pakete erhalten hier nur einen kurzen Eintrag; Erledigtes sofort streichen.

### Stand der Umgebungen

- **`main`:** 0.82.555 (Impressum & Lizenzen; davor E-Mail-Signatur aus dem Designer und Übernahme aus Microsoft 365; davor Grafana-Dashboards Störungen,
  Wartung, Material (0.82.553) und Update-Rückweg (0.82.550); dazwischen Web-App-Pakete der anderen Sitzung (0.82.544–552); davor Antworten vom 01.01.2027; davor Anmeldung per QR-Code; davor Anmeldeseite bei dunklem Farbschema wieder lesbar; davor Tresor „Zum Besitzer machen“, Mail-Verweise beim Umwandeln; davor Rundgang und Wartung unterbrechen (0.82.539), Labor Teil 2 (0.82.538); davor Vorgangsnummer in Widgets, Leitstand, Historie, Projektbaum und Kalender (Gäste ohne Nummer), Sortieren über den Spaltenkopf, Tests am Monatsersten datumsfest; davor Terminals über Cloudflare: Anzeige des Wegs und eindeutige Absage nach dem Sperren; davor Kleine Funde aus der Browserprüfung von 0.82.534; davor Eigenes Zertifikat für den Proxy, SSH im Verbund, Cloudflare-Terminals; davor Funde aus der Browserprüfung von 0.82.530; davor Browserfunde 0.82.530; davor ESPPDH-Vorlagen Etappe 2–4, Werkzeugauswertung, Internetzugang im Verbund; davor Browserfunde 0.82.524 (0.82.525); davor Passwortwechsel später höchstens dreimal, Anlagen-QR-Aushang, Größe 70–200 % und geteilte Tabellen; davor Internetzugang Etappe 2 (Proxy), Kennwort-Tresor Etappe 3, Werkzeugarchiv 5a, kleine Browserfunde, Supportvertrag; davor Terminal-Formulare über http, Schalter Werkzeugwechsel, Adresse des anderen Servers; davor Browserfunde 0.82.508 (KVP-Schritte, Ausdrucke, Drucker); davor Werkzeugarchiv Paket 4 (Terminal, Schärfkosten nachtragen, Etiketten); davor Schutz vor vollem Datenträger ohne Netzlaufwerk; davor Kennwort-Tresor Etappe 2 (Verbund); davor Druckfunde, Internetzugang mit Stammzertifikat, Browserfunde, Kennwort-Tresor Etappe 1; davor SNMP v1, v2c und v3 zur Auswahl; davor Druckvorschau überall; davor Browserfunde 0.82.497; davor IT-Assets samt Vorgängen löschen; davor Update am Einzelserver: Tausch erst nach dem Countdown; davor Etikettenvorlagen: Text passt ganz hinein; davor Team-Gerät der PDH-App; davor Werkzeugarchiv 3, betriebliche Pflichten, Browserfunde; davor Skript für den IP-Wechsel; davor Update-Paket: Start während des Bauens, wartender Server; davor PDH-App Nachschlagen, Ersatzteile, Abschluss, Zeiten, Schichtplan, Chat (0.82.493, 0.82.494; offen Browser- und App-Probe); davor SSH im Verbund, ESPPDH-Vorlagen, Rechtskataster, Werkzeugarchiv, Fehler aus der Browserprüfung; davor Kleinpaket: Anhänge aufräumen, tägliche Datei für weitere Betriebsmittel, Ersatzcode meldet App ab; davor KI-Zugang für Wartung, Material und Zeiten; davor Lageplan-Auswahl am Terminal; davor EU-Maschinenverordnung in den Rechtsquellen; davor Mehrere Zuständige in Planer, Leitstand, Teams und App; davor Schriften und Import im Design-Arbeitsplatz; davor Mehrere Zuständige bei Wartung, Rüstzeit, Projekt und IT-Gerät; davor App für Android zum Herunterladen, `app_package.go`, und Personenwahl bei der App-Freigabe; offen Browserprüfung am Testverbund und Probe mit einem Telefon; davor Energie-Vorschläge im Copilot; davor QR-Codes scannen auf iPhone und iPad; davor Formular-Freigabe im Designer; davor Meilensteine über Schnittstelle und KI-Zugang; davor Passkeys; davor Abschluss-Fehler Wartung und KI-Zugang; davor Kopplung mit domainctl; davor Serverauslastung Stufe 3; davor Betriebsmittel Teil 3; davor Zwei-Faktor-Anmeldung; davor Betriebsmittel Teil 2; davor Designer-Umzug Paket 4; davor Schutz vor belegtem Port; davor Designer-Umzug Paket 3; davor Sperre aus domainctl aufheben, Verknüpfung lösen; davor domainctl-Schnittstelle; davor Designer-Umzug Paket 2; davor Startseite Betriebsmittel; davor Designer-Umzug Paket 1; davor Lageplan-Auswahl; davor Betriebsmittel Teil 1, Hinweis während eines Updates; davor Vorlagen und Firmenkopf direkt im neuen Designer bearbeiten; davor Designer Seitenbedingung/Gruppierung, BM-Bestellung mit Min/Max und Übersicht; davor Fälligkeiten Paket 2, KI „Einrichten“ b und c; davor Rückfrage-Umbau, Verbund-Update-Fix, Protokollierung 3, Projektmodus C; davor KI-Zugang „Einrichten“ Teil a, Ansichtsrechte-Folge, Designer D2-Rest, Löschsperre Wartungsaufträge; davor Fälligkeiten an Arbeitstagen Teil 1; davor Serverauslastung Stufe 2; davor Ansichtsrechte mit Abteilungsebene; davor Übersicht aller Anlagen, Statistik Trockenkammern; davor nOK mit Ticket erledigt, Serverauslastung Stufe 1, Formular-Schnittstelle der App; davor deutsche Namen im KI-Zugang, Syslog, Fehlerpaket Aufgaben/Kostenstellen; davor Projektressourcen, Projektbudget, Löschen über den KI-Zugang; davor Export Word/Excel, KI-Zugang; davor Firmenkopf, Wochenbericht und Vorgangsplanung; davor Generalüberholung Teil 1; davor Logs Zusatzdienste, Projektmodus-Schalter sichtbar, Prüfliste alte Editoren; davor Widget Protokollfehler, Grafana „geplant“, Tailnet-Knopf, Lösungsverlauf, Übersichten, Geplanter Stillstand, Update-Prüfung, Logs „Dienste am Server“, Projektmodus B2, Rückgabedatum).
- **`pipi`** (seit 29.12.2026 im neuen Netz: 10.90.90.21, Gateway und DNS 10.90.90.1; noch Testbetrieb, produktiv etwa ab 10.01.2027): aktuell (Anwender 01.01.2027; Version von hier nicht abrufbar). Adresse ist **`https://pipi.online`**
  (Tunnelziel `http://localhost:8090`). Der PDH-Port muss **8090** bleiben: mit 443 aus den Server-Einstellungen startete das PDH am 27.12.
  nicht (nginx belegt den Port); seither steht `PDH_SERVER_PORT=8090` in `/etc/pdh/pdh.env` (hat Vorrang vor der Oberfläche).
- **Testverbund** (`pdh`, `pdh-server`, Zeuge): 0.82.554 (02.01.2027; Grafana dort nicht aktiv), Automatik an; Nextcloud 35.0.4, Kernel 7.0.0-56.
- **10.10.0.202:** am 28.12.2026 vom Anwender neu aufgesetzt (eigenes PDH, 0.82.484, Einrichtung abgeschlossen); ändert nur der Anwender.
- Browserabnahme der Pakete ab 0.82.302 vom Anwender bestätigt (25.12.2026).

### Offen am Betrieb (24.12.2026)

- `core.pipi.online` (Nextcloud): funktioniert (Anwender 25.12.2026).
- `mqtt.pipi.online`: Tunnelziel muss `http://localhost:8093` sein (nicht https).
- MCP-Server „pdh“ steht auf `https://pipi.online/mcp`; offen: neuer Zugangsschlüssel von `pipi` (Anwender).
- **Port-Schutz** mit 0.82.466 gebaut (`internal/core/listenport`, `cmd/server/listen.go`): belegter Port wird nicht gespeichert, der Start weicht aus – nicht bei `PDH_SERVER_PORT` aus der Umgebung (so auf `pipi`); offen Browserprüfung und Probe an einem Linux-Server.
- **Gemeldeter Fehler:** Cloudflare-Tunnel, „Speichern“ im Menüband speichert nicht (klassischer Knopf schon).
  Lokal mit 0.82.386 nicht nachstellbar; vom Anwender fehlen Feld und Meldung der Statusleiste.

### Offene Pakete

Nur Sicherheitspaket 8 ist am Code abgeglichen; vor jedem anderen Paket erst prüfen, was schon gebaut ist.

0a. **Firmenkopf und Fuß, Export Word/Excel:** mit 0.82.426 und 0.82.428 gebaut; offen Browserprüfung (neuer Rahmen, Fluent, dunkel, Breiten).
0. **Generalüberholung** (Entwurf `2026-12-25-generalueberholung-design.md`, bestätigt): Teil 1 mit 0.82.424 gebaut, Teil 2 Budget mit 0.82.430
    (Browserprüfung offen); Teil 3 Ressourcen mit 0.82.431 gebaut (Browserprüfung offen).
1. **D9d** Ausfüllformulare: Terminal gebaut, Server-Schnittstelle der App mit 0.82.437 (`docs/app-formulare-api.md`).
   Offen: die App selbst (pdh-app, freigegeben 25.12.2026), Probe mit ihr und Browserprüfung am PC.
2. **D2-Rest:** mit 0.82.446 gebaut (`protocol/repeat.go`, `protocol/pages.go`, `document/print.go`, Schalter `all_pages`),
    Seitenbedingung („Seite nur wenn …“) und Gruppierung mit Zwischensummen mit 0.82.454 (`protocol/group.go`).
    Offen: Browserprüfung.
3. **Ansichtsrechte mit Abteilungsebene:** 0.82.441, Folgepaket (Rüstzeiten/Stillstände, Titel in Zeiten und Lager, Menü/Kacheln/App)
    mit 0.82.445 gebaut; offen Browserprüfung. **Vor dem Einspielen** die Abfrage aus
    `notes/2026-12-26-ansichtsrechte-stand.md` laufen lassen (wer Sicht verliert). Titel fremder Vorgänge nur über
    `time_titles.go`; Menü und Übersichten über `seesKind` (`view_menu.go`).
4. **KI-Zugang** (0.82.427): Anmeldung und Vorgänge gebaut; „Einrichten“ Teil a mit 0.82.444 (`mcp_setup*.go`, feste Bereichsliste; neue
    Bereiche nur dort). Teil b und c mit 0.82.452
    (`mcp_setup_areas_b.go`, `_c.go`; „nur Vorschlag“ über `ProposeOnly`/`NeedsProposal`). Rechte, Benutzer und Stammdaten
    (Abteilungen, Anlagen, Lagerorte, Teile) gehören nach dem Entwurf **nicht** zu „Einrichten“. Offen: Browserprüfung, Abnahme mit claude.ai.
    **Wartung, Material und Zeiten** (Entwurf und Plan `2026-12-28-ki-zugang-wartung-material-zeiten`) mit 0.82.486 gebaut (Migrationen 553, 554;
    `mcp_areas.go`, `mcp_maint.go`, `mcp_booking.go`, `mcp_time.go`, `mcp_stock.go`), alle drei Schalter ab Werk aus; offen Browserprüfung und
    Probe mit claude.ai. Dauerregeln: Die KI bucht Zeit und Material nie selbst, nur über `mcpBookingAdd`; gebucht wird auf der Seite in derselben
    Transaktion wie `mcpBookingClaim`. Einzelheiten (Namen, Uhrzeiten, Teile, Mengen) nur in `mcpDetailError.detail`, nie in Antworten oder
    Meldungen, die ins KI-Protokoll gehen. Löschen von Aufgaben mit Bestätigung und Kennwort im PDH: mit 0.82.429 gebaut, offen Browserprüfung.
5. **Projektmodus:** seit 0.82.421 mit sichtbarem Schalter. Teil C gebaut (0.82.451, Migration 503: Übergabe mit Prüfliste,
   ruhende Wartungspläne, Gruppe „Projekt“, Zuweisungs-Warnung, Art „Abnahme“, Widget); offen Browserprüfung. Die
   Zuweisungs-Prüfung gilt nur für Eingaben (nicht Gruppen, Pläne, Abgleich, Verschieben im Kalender).
6. **Betriebsmittel Teil 2–4** (Kurzentwurf nötig); Rückgabedatum ist mit 0.82.413 gebaut, am Kiosk-Terminal
   noch nicht im Browser geprüft. Bestellung beim Zentrallager, Min/Max-Automatik und Übersicht mit 0.82.455 gebaut
   (Migration 530, `bm_order.go`, `bm_orders.go`); offen Browserprüfung. Rest als Kurzentwurf `2026-12-27-betriebsmittel-rest-design.md` (ein Bereich, Fristenliste, Erfassen samt Terminal,
   Fuhrpark-CSV auf den Messwerten; bestätigt 27.12.). Teil 1 (Bereich „Betriebsmittel“, Geräte & Fahrzeuge, Prüffristen) mit
   0.82.458 gebaut (Migration 531); offen Browserprüfung. Startseite des Bereichs samt Widgets mit 0.82.461 (`equipment_overview.go`); offen Browserprüfung. Teil 2 (Erfassen,
   Erfasste Werte, Terminal) mit 0.82.468 gebaut; offen Browserprüfung. Teil 3 (tägliche Datei „Fuhrpark“ für das
   Energiemanagement) mit 0.82.470 gebaut (Migration 540, `energie/daily.go`, `daily_keys.go`, `export_fuhrpark.go`); offen
   Browserprüfung und Probe mit echtem Ziel. Dauerregeln: Kennungen nur über `assignDailyKeys`/`SaveDailyKeys`; neue
   Wege an Export-Verbindungen prüfen die geladene Einrichtung mit `fleetCfgAllowed`, Änderungen laufen über `fleetLocked`/`fleetSave`.
   Weitere Arten (Druckgeräte, Gebäude …) mit 0.82.487 wählbar: `equipment_types`, leer = Fahrzeuge und Anhänger; Auswahl nur über `fleetTypes`.
7. **Protokollierung:** Stufe 2 (Wochenbericht, Vorgangsplanung, 0.82.425) und Stufe 3 (Projekt-/Meilensteinprotokoll,
   0.82.450) gebaut, offen Browserabnahme. Stufe 4 (Designer) ist durch den Dokumenten-Designer erledigt – dort gibt es
   Vorlagen für Wartungs- und Zeitprotokoll; Wochenbericht, Planung und Projektprotokoll nutzen die mitgelieferte Vorlage.
8. Meilensteine Paket 3: Widget, Folie und Erinnerungen mit 0.82.450 gebaut (offen Browserprüfung); Schnittstelle
   (`milestones_api.go`, `docs/meilensteine-api.md`, Migration 543) und lesendes KI-Werkzeug `milestones` mit 0.82.475. Schreibende
   KI-Werkzeuge schließt der Entwurf aus. Änderungen an Meilensteinen nur über `msCreate`/`msUpdate`/`msSetStatus`/`msSetTasks`/`msDelete`. Zuständige Paket 2 (Wartung samt
   Plan, Rüstzeit, Projekt, IT-Gerät) mit 0.82.480 gebaut (Migration 544), offen Browserprüfung; Paket 3 (Planer, Kalender, Leitstand, Teams,
   App `docs/app-vorgaenge-api.md`, Terminal, geplante Termine; Migration 547) mit 0.82.482 gebaut, offen Browserprüfung und die App
   selbst. Dauerregel: Zuständige nur über `core/assignees` (eine Person besetzen = `SetMain`, die weiteren bleiben; Termine folgen dem
   Plan mit `VisitsFollowPlan`), „meine“ und Beteiligung nur mit `assignees.Cond`
   (`TestSingleAssigneeWritersKnown`, `TestAssignedToConditionsKnown`). Weitere kleinere Ausbaustufen: Rechtskataster, ESPPDH-Vorlagen für
   Messaufgaben, SSH im Verbund. Energie-Vorschläge im Copilot
   (`energy_copilot.go`, Migration 545) mit 0.82.478 gebaut; offen Browserprüfung und Probe mit Claude. Dauerregel: Vorschläge
   für Messstellen nur über `CheckVersion`/`SaveVersion` mit `Expect` (Stand), frühestens ab morgen, je Vorschlag eine Zeile je Messstelle.
   **Folien: mitgelieferte Schriften und Import-Seite** (`design_import.go`, Migration 546) mit 0.82.481 gebaut; offen Browserprüfung.
   Dauerregeln: Schriften nur über `ttf.Rebuild`, Designpakete nur über `designpack.Read` einlesen; wer Schriften in Vorlagen speichert,
   ruft `document.LockFonts` in derselben Transaktion; fremde Datenbezüge gelten nur am selben Objekt weiter.
9. **Knopf „Tailnet-Zugang einrichten“:** mit 0.82.418 gebaut; offen Browserabnahme und Probe an einem echten
   Server mit Tailscale.
10. **Alle Logs unter „Protokoll ansehen“** (Anwender 24.12.2026, Entwurf `2026-12-24-protokoll-alle-quellen-design.md`
    bestätigt): drei Pakete – Dienste am Server, Zusatzdienste, Geräte im Netz (Syslog, auch am IT-Asset).
    Teil 1 (Dienste am Server samt Nextcloud) mit 0.82.411 gebaut, Teil 2 (Zusatzdienste) mit 0.82.420, Teil 3 (Syslog) mit 0.82.433; offen Browserprüfung aller drei und Probe mit echten Geräten samt Port 514 an einem Linux-Server.
11. **Serverauslastung** (Entwurf `2026-12-26-serverauslastung-design.md`, bestätigt 26.12.2026): Stufe 1 (0.82.438) und
    Stufe 2 (0.82.442: Zwischenspeicher, Nextcloud, Kachel „Optimierung“ – an der Datenbank ändert das PDH nichts) gebaut;
    Stufe 3 (0.82.471, Grafana-Dashboard, Migration 539, `grafana_load.go`) gebaut; offen Browserprüfung aller Stufen und Probe an
    echtem Linux-Server samt Verbund (Valkey umstellen, `occ`, „serverinfo“, Dashboard nach Rollentausch). Messwerte liest in
    Grafana nur `pdh_stat_load` über `stat_load` (neue `server_load*`-Tabellen sind für „PDH“ von selbst gesperrt).
    Andere Rechner (SNMP) später. Legt das PDH künftig etwas im Zwischenspeicher ab, den Hinweis
    „legt bisher nichts ab“ entfernen (`TestLoadCacheHasNoConsumerYet`).
13. **Anhänge gelöschter Aufgaben und Projekte:** mit 0.82.449 werden sie mitgelöscht (Zeilen im selben Schritt, Dateien nach dem
    Commit). Altbestände: Seite „Anhänge aufräumen“ mit 0.82.487 gebaut (Migrationen 559/560, `attachments_cleanup.go`; nur Administratoren
    ohne Grenze der Stammabteilung, nur von Hand); offen Browserprüfung am Testverbund. Dauerregel: Als verwaist zählen nur die
    Vorgangsarten in `attachCleanupKinds`. Verweise in Texten, JSON und
    Kennungsspalten findet `attachments.Linked` von selbst aus dem Schema; neue Binärspalten und Spaltentypen meldet
    `TestAttachCleanupColumnTypesKnown`.
14. **Übersichtsseite Anlagen und Statistik Trockenkammern** (0.82.440, Migration 494, `plant_overview.go`,
    `chamber_stats.go`): gebaut, offen Browserprüfung (neuer Rahmen, Fiori/Fluent, hell/dunkel, Handy). Dauerregel:
    Ampelzahlen nur über `watchStatsSQL`; Ausfälle je Bauteil = `infra_nok_tickets` ohne verworfene Meldungen.

15. **Fälligkeiten nur an Arbeitstagen** (Entwurf `2026-12-26-faelligkeit-arbeitstage-design.md`, bestätigt 26.12.2026): immer
    vorverlegen, auch bei Abwesenheit; freie Tage nur von Hand nach Rückfrage. **Störungen und Maschinenstillstand sind ausgenommen.**
    Paket 1 (Tickets, Aufgaben, Wartung; `internal/core/duedate`, Migration 495, Seite `/faelligkeiten`) mit 0.82.443, Paket 2
    (Prüfpflichten, Messmittel, Leihen, Meilensteine, KVP, Dokumentenprüfung, Wiedervorlage; `kinds.go`, Migration 517) mit
    0.82.453 gebaut; offen Browserprüfung. Dauerregeln: Wer eine Fälligkeit einer Art aus `duedate/kinds.go` neu schreibt, prüft
    Handeingaben mit `duedate.Hand` (Merker mit `Remember` in derselben Transaktion) und ruft nach dem Anlegen `duedate.Apply`
    (Wächter `TestDueDateWriters`, `TestDueDateKindWriters`). Bei Prüfpflichten und Messmitteln bleibt `next_due` die Frist, der
    Arbeitstag steht nur in `due_shifts`. Von Hand gesetzte Meilenstein-, KVP- und Wiedervorlage-Tage werden nie von selbst
    verlegt. Planaufträge an freien Tagen stehen an dem Tag nicht am Terminal – so lassen (Anwender 26.12.2026).

16. **Verbund-Update, Fund 26.12.2026:** mit 0.82.449 behoben (Prüfung vor Einspielen und Neustart, „Partner nachziehen“, Hinweise
    mit nächstem Schritt). Offen: Probe am Testverbund. **0.82.449 selbst nur mit „Automatik aus“ einspielen** (danach wieder an,
    kein „Übernahme erzwingen“): der Schutz wirkt erst beim Update danach.
    Auslöser war Überlast: `pdh-server` ist eine VM auf dem Entwicklungsrechner.

17. **Fehler aus der Browserprüfung** (0.82.448): behoben. Dauerregeln: **kein neues `confirm(`** (`TestNoNewConfirmCalls`) –
    `data-pdh-confirm`, `hx-confirm`, `await pdhConfirm(…)` (`null` = mit Esc geschlossen) oder, wenn die Frage erst beim
    Absenden feststeht, `onsubmit="return pdhSubmitAsk(event, …)"`. Ereignisse werden nie erneut ausgelöst.
    Vorgangs-Detailseiten haben keine Standardgruppe: „Speichern“ sendet dort nur Formulare mit `data-band-save`;
    anlegende Formulare auf Seiten mit Standardgruppe bekommen `data-band-action`. „überfällig“ gegen den Ortstag
    (`listToday()`), nicht `CURRENT_DATE`.

18. **„PulseWerk“ (bisher „Shop“) als eigenes Programm** (Name vom Anwender bestätigt 27.12., noch nicht bei DPMA/Domains geprüft) (Anwender 27.12.: eigene Software im selben Code-Bestand, eigene Datenbank, nur per
    Schnittstelle mit dem PDH verbunden, läuft auch ohne PDH; Anmeldung, Oberfläche und Designer mitbenutzen. Ersetzt das
    Zusatzmodul: Entwurf und Plan vor dem Bau umschreiben. Name „Shop“, nicht „Verkauf“; Entwurf und Plan heißen noch so); spätere Ausbaustufe: Online-Shop (eigener Entwurf, öffentlich erreichbar getrennt absichern); einmaliger Umzug aus Papierkram über dessen API (Kunden, Leistungen, alte Rechnungen; kein laufender Abgleich) (Entwurf `2026-12-27-verkauf-modul-design.md` und Bauplan Paket 1 im Zweig `verkauf`, bestätigt
    27.12.2026): Angebote, Rechnungen, Rechnungseingang, kleine Buchhaltung (SKR04, Bilanz zuschaltbar). **Ganz hinten einreihen:** Bau erst, wenn die anderen Pakete fertig sind (Anwender 27.12.2026).
    **Erweitert (Anwender 27.12.): Software für das Elektrohandwerk.** Genannt: Schnittstelle zu Lieferanten,
    Software-Programmierung für Kunden und Industrie
    (KNX, Siemens TIA Portal, WAGO, Linux), Leistungsstamm. Großhändler: Sonepar, FEGA & Schmitt, RS Components, Conrad,
    Reichelt. Wünsche sammeln, dann neuer Entwurf. Vorbild im Funktionsumfang:
    Powerbird (Hausmann & Wynen); eigene Software, nichts davon übernehmen (Oberfläche, Texte, Kataloge).
    **Stufen (Anwender 27.12. bestätigt, Reihenfolge von 2/3 noch offen):** 1 Kunden, Leistungsstamm, Angebot,
    Ausgangsrechnung mit E-Rechnung und Belege erfassen · 2 Programmierprojekte mit Zeiten (vorgeschlagen) · 3 Großhandel
    (Datanorm, IDS/OCI) · danach Aufträge/Termine/App, Prüfprotokolle und Kundenanlagen, Buchhaltung mit Bilanz, DATEV,
    GAEB, Online-Shop. **Lohnabrechnung nicht.** Gekaufte Leistungskataloge (z. B. KFE) nur einlesen, getrennt von eigenen
    halten und nie an KI geben (Lizenz an der Quelle prüfen).
    **Weitere Wünsche (27.12.):** E-Rechnung, Wartungsverträge, Software-Pflegeverträge, wiederkehrende Rechnungen,
    Lizenzgebühren; Leistungsstamm auch für IT-Themen und IT-Arbeiten. Erster Vorschlag:
    `docs/superpowers/notes/2026-12-27-shop-leistungsliste-it.md`.

19. **Alles in den neuen Designer** (Anwender 27.12.2026): alles, was heute nur der alte Editor kann (Ableitungen, mehrere Master,
    gesperrte Vorlagen, Prüfen/Freigeben …), zieht um; danach werden die alten Editoren nicht mehr benötigt. Dazu je Vorlagenart
    mindestens eine Vorlage in Hoch- und Querformat, im neuen Designer. **Als Nächstes dran** (Anwender 27.12.: vor Betriebsmittel Teil 2/3). Entwurf bestätigt 27.12.
    (`2026-12-27-designer-umzug-design.md`, fünf Pakete). Paket 1 (Fehler und kleine Lücken,
    `plans/2026-12-27-designer-umzug-paket1.md`) mit 0.82.460 gebaut; offen Browserprüfung. Paket 2 (`plans/2026-12-27-designer-umzug-paket2.md`: Anlegen, Prüfen, Freigeben im Designer) mit 0.82.462, Paket 3 (Sperren, Ableitungen, Seitengestaltungen; `design_keep.go`) mit 0.82.465 gebaut; offen Browserprüfung. Dauerregel: Die Fläche schickt Unverändertes wörtlich zurück (`keepOriginals`, `designKeep`).
    Paket 4 (`plans/2026-12-28-designer-umzug-paket4.md`: Hoch- und Querformat, mitgelieferte Vorlagen, Schichtplan „A4 hoch“,
    Etiketten hochkant) mit 0.82.467 gebaut, keine Migration; offen Browserprüfung und Probe eines Hochkant-Etiketts am echten
    Drucker. Dauerregeln: Go und Zeichenfläche rechnen gleich um (`document/testdata/reformat.json`); mitgelieferte Vorlagen
    legt nur `document.EnsureShipped` an (Merker `forms.shipped.*`); was zum Ausfüllen angeboten wird, entscheidet nur `formFillable` (`forms_fill.go`);
    eine Ableitung merkt sich das Format ihrer Basis (`Overlay.BaseFormat`, fehlt = A4 hoch).
    Freigeben im Designer und Schalter „Vier-Augen-Prinzip“ (`forms.four_eyes`, Vorgabe an) mit 0.82.476 gebaut, keine Migration;
    offen Browserprüfung. Dauerregel: Aus dem Entwurf freigeben nur über `Store.SubmitRelease` mit dem Stand aus `DraftStamp`
    („edited“ allein genügt nicht: bei Ableitungen ändert auch die Basis den Inhalt); den Stand immer vor der wirksamen Fassung lesen.

20. **Lageplan-Auswahl** (Entwurf `2026-12-27-lageplan-design.md`, bestätigt 27.12.): Stufe 1 mit 0.82.459 gebaut
    (Migration 532, `siteplan_*.go`, `pdh-siteplan*.js`); offen Browserprüfung (Zeichnen, Touch, kompakte Auswahl, Widget).
    Sicht: Auswahlbaum plus Stammabteilung eines Administrators (strenger als der Baum).
    Stufe 2 (Terminal und Kiosk, `plans/2026-12-28-lageplan-stufe2.md`) mit 0.82.484 gebaut (Migration 557, `terminal_siteplan.go`,
    `pdhSitePlanTouch`, `pdh-siteplan-touch.css`); offen Probe am echten Terminal (Raspberry Pi, Handschuhe). Dauerregeln: Terminals bekommen
    Pläne und Bilder nur über `terminalSitePlansFor` (Baum des Terminals, Gerätesitzung); ein Plan oberhalb der Terminal-Anlage
    nur mit ausdrücklicher Wahl für genau diese Terminal-Anlage (`site_plan_above_for`). Gezeichnet wird nur in `pdh-siteplan.js` (`shapes`), Treffer nur über `pdhSitePlanHit`.

21. **Schnittstelle zu domainctl** (Entwurf `2026-12-27-domainctl-schnittstelle-design.md`, vom Anwender übergeben und samt zwei
    Ergänzungen bestätigt 27.12.2026): Zustand „Kopie“, Verknüpfung und Schlüssel, `/api/directory/v1`; später Ausfallwarnung
    und Reservepasswort. Nur fürs PDH zu Hause, Vorgabe aus. Paket 1–3 mit 0.82.463 gebaut (parallel zum Designer, Migration 533); offen Browserprüfung und Probe mit domainctl, danach Paket 5.
    Knopf „Sperre aufheben“ auf der Verwaltungsseite (Sperre aus domainctl ohne domainctl lösen) mit 0.82.464 gebaut; offen
    Browserprüfung. Dauerregel: Wer im PDH ein Konto deaktiviert, leert `directory_lock` (Vorrang vor domainctl). Ebenfalls dort
    „Verknüpfung lösen“ für geschützte Konten.
    **Kopplung und Paket 4 (Ausfallwarnung)** mit 0.82.472 gebaut (Migration 541, `directory_pair.go`, `directory_couple_*.go`,
    `directory_alive.go`); offen Browserprüfung und Probe mit echtem domainctl. Die Übernahme per Knopf gehört zu Paket 5
    (Reservepasswort). Dauerregeln: Koppeln, Lösen und Alleinlöschen nur über `directoryMayPair`; Schlüssel nur unter der
    Zeilensperre `lockDirectoryCoupling` ändern; Ende nach 5 Tagen ist fest, Warn- und Ticketzeit sind einstellbar.
    **Offen (Anwender 28.12.):** eigener Commit `gofmt -w .` (die Prüfung auf GitHub bricht daran ab), erst wenn kein anderer
    Zweig offen ist.

22. **Zwei-Faktor-Anmeldung** (Entwurf `2026-12-28-zwei-faktor-design.md`, „gleich bauen“ 28.12.): TOTP (Microsoft Authenticator),
    mindestens ein Administrator Pflicht, ohne 2FA nur Rechte der Stammabteilung (Schalter ab Werk aus), SSO 24 h. Mit 0.82.469
    gebaut (Migration 536, `twofa*.go`, `core/totp`, `rbac/twofa.go`); offen Browserprüfung. Dauerregeln: Personen einer
    Anfrage nur über `loadPerson`/`roleOf` laden, das verwaltete oder sich anmeldende Konto über `loadAccount`
    (`twofa_person.go`, Wächter `TestPersonsLoadedInOnePlace`). Vergleiche mit „admin“, die etwas **einschränken**, und SQL
    mit `roles.key` nehmen die Grundrolle (`Role.Base()`, `rbac.BaseRole`); solche, die etwas erlauben, bleiben streng.
    Jedes neue Recht in `rbac/twofa.go` als erlaubt oder gesperrt einordnen. Codes nur über `totpCheckAt` prüfen. Neue
    Anmelde- oder Kopplungswege legen fest, ob sie als „mit zweitem Faktor“ zählen (`tfaFull`/`tfaLimit`); der Start aus
    Nextcloud zählt nicht.
    **Passkeys** (Entwurf `2026-12-28-passkeys-design.md`) mit 0.82.474 gebaut (Migration 542, `passkey*.go`,
    `pdh-passkey.js`); offen Browserprüfung und Probe mit iPhone, Android und Windows Hello. Dauerregeln: erlaubte
    Adressen nur über `passkeyRPFor` (nie aus dem Host-Kopf), jede Prüfung eines zweiten Faktors hinter `factorBrake`,
    Zurücksetzen und Ersatzcode nehmen die Passkeys mit.
    **Anmeldung per QR-Code** (Entwurf und Plan `2027-01-01-qr-anmeldung`, Schnittstelle `docs/app-qr-anmeldung-api.md`):
    Server, Anmeldeseite und installierte Webseite mit 0.82.542 gebaut (Migration 770, `qr_login*.go`, `pdh-qr-login.js`,
    Schalter `security.qr_login` ab Werk aus); offen Browserprüfung am Testverbund, Probe mit echten Handys und der App-Teil
    (andere Sitzung). Der QR-Code ersetzt nur den zweiten Faktor. Dauerregeln: Geeignet sind App-Geräte nur über
    `qrAppReady` (persönlich, mit zweitem Faktor, selbst verknüpft mit Authenticator-Code – nie Team-Geräte); Gerät, Status
    und Frist werden in derselben Transaktion unter Sperre geprüft (`clock_timestamp()`, nie `now()`); wer Handys entfernt oder
    den zweiten Faktor zurücksetzt, verwirft offene Anfragen (`qrDropOpen`). Der PC meldet sich nur über die eigene Seite an
    (POST mit Herkunftsprüfung), nie durch die Adresse. Ablehnen im Web geht aus jeder Sitzung des Kontos (bewusst: es sperrt nur).
    Kachel „Meine verknüpften Handys“ mit 0.82.543. Offen beim Anwender: höchstens 20 QR-Codes in gut 10 Minuten, neuer Code nach
    einem Fehlschlag nur per Knopf.

23. **Werkzeugarchiv** (Bereich „Werkzeuge“; Entwurf `2026-12-28-werkzeugarchiv-design.md`, Antworten in Abschnitt 17, Festlegungen aus
    der Prüfung in 18): Paket 1 und 2 (Akte, Einsatzstellen, Wechsel, Reihenerfassung, „geschärft zurück“, Ausmustern, Laufleistung,
    Intervalle, Meldungen; Migrationen 548–550) mit 0.82.489 gebaut (`core/tooling`, `tooling*.go`); offen Browserprüfung am
    Testverbund. Paket 3 (Schärfauftrag, Versand, Lieferschein, Kosten; Migration 551, `tooling_orders*.go`, `completion_tooling.go`)
    mit 0.82.497 gebaut; offen Browserprüfung am Testverbund. Paket 4 (Terminal, Scannen,
    Etikett „Werkzeug“, Kosten nachtragen; Migrationen 630/631, `terminal_tooling.go`, `tooling_scan.go`, `tooling_labels.go`, `tooling_costs.go`) mit
    0.82.511 gebaut; offen Browserprüfung am Testverbund und Probe am echten Terminal samt Etikettendrucker. Paket 5a (Kleinteile als Menge,
    „Aus dem Lager übernehmen“; Migration 640, `core/tooling/parts.go`, `part_roles.go`, `tooling_parts*.go`) mit 0.82.516 gebaut; Paket 5b (Kopf, Messersatz, lose Messer im Kopf;
    Migrationen 642/643, `core/tooling/heads.go`, `tooling_heads.go`) mit 0.82.520; offen Browserprüfung beider am Testverbund. Paket 6 (Werkzeugauswertung mit CSV und Druckblatt; Migration 690, `core/tooling/stats.go`,
    `tooling_stats*.go`, Dokumentart `form.tooling`) mit 0.82.527 gebaut; offen Browserprüfung am Testverbund. Dauerregeln dazu: Gerechnet wird nur in `tooling.Stats` (ohne Datenbank, jede Kennzahl mit
    Zahlenbeispiel im Test); Seite, CSV, Druckblatt und Widget nehmen dieselben Zeilen (`toolingStatLines`). Es zählen nur Endstände (`noted_at = ended_at`), Fehlendes wird genannt, nie geschätzt; nie über Arten,
    Ausführungen oder Einheiten summieren; keine Auswertung nach Personen. Was an einer nicht sichtbaren Anlage geschah (Einsatz, Schärfung, Ausmusterung), zählt nie im Zeitraum, der Hinweis nennt es; ohne Kostenrecht bleibt offen, ob ein Preis da ist; alles, woraus sich der Stundensatz ergibt (Arbeitszeit in Euro, Summe Schärfkosten, „Satz fehlt“, Kosten je Einheit), nur mit `tooling.cost_view` (`LaborSeen`; Anwender 31.12.2026), das auch `tooling.admin` nicht einschließt (`notInAreaAdmin`); der Betrag einer Ausmusterung ist nur als Ergebnis eines Schärfauftrags Schärfkosten – überall nur über `tooling.SharpCost`/`SharpCostSQL`/`SharpCostPartSQL`; ein ungültiger Filter in der Adresse wird genannt, nie still verworfen (`Dropped`). Wer aus `toolingPlacesFor` rechnet, prüft `err`. Dauerregeln: Was in einem Kopf steckt, bewegt nur
    `Change` mit dem Kopf oder `HeadChange`; der Inhalt hat einen eigenen Einsatz (`parent_use_id`), seine Schritte tragen `main_event_id`, zurückgenommen wird nur am Kopf. Wer Werkzeuge sperrt, nimmt den
    Inhalt mit (`lockWithContent`); wer neu etwas aus dem Haus oder aus dem Bestand gibt, prüft `apart`. Offene Einsätze zählt man je Einsatzstelle ohne die mit `parent_use_id`. Lose Messer laufen im selben Kopf seit dem Einsetzen weiter (`sinceSharp`); „wartet auf Schärfen“ zeigt nur `ToSharpen()`. Der Ausbau eines Kopfs fragt nichts zur Schärfe und sperrt nichts; gesperrt ist er ab dem Einsetzen neuer Messer und nach „Messer ersetzen“ am Satz im Kopf (`KnivesOpen`; dieser Schritt am Kopf hängt an dem des Satzes, `lockWithHead`), bis `ReportSharp` („Messer scharf melden“, Recht „Schärfen buchen“ am Kopf und an den Messern, `toolingSharpMay`) sie freigibt – sonst hebt nichts die Sperre auf, auch nicht „geschärft zurück“ (Anwender 30.12.2026). Laufleistung für den Inhalt nimmt der Server nur mit Wechselrecht an den Messern (`toolingInsideMay`, Sehen genügt nicht). Ob ein Lagerort zum Zustand passt, prüft nur `newHome`. Der Mindestbestand zählt jedes Stück im Besitz (scharf, eingebaut,
    stumpf, außer Haus; Anwender 30.12.2026). Die Warnung „zu wenig einsatzbereit“ (`tooling_ready.go`, Migration 641) ist davon getrennt: je Art an und mit Zahl, je Teil änderbar (0 = aus), gezählt wird
    nur Scharfes, gemeldet einmal je Unterschreiten (`ready_alerted_at`); ob sie gilt, sagt nur `ReadyMin()`. Kleinteile haben keinen zweiten Bestand: ihr Zustand ist der Lagerort (`tooling_node_roles`), gebucht wird nur über
    `Change`, `PartStep`, `UndoPart` und `takeFromStock` des Kerns, der über `inventory` bucht; jede Bewegung steht in `tooling_stock_moves` und lässt sich im Lager nicht stornieren.
    Am Ort „im Einsatz“ weist `bookTx` fremde Buchungen ab (`checkToolingInUse`; Inventuren und Berichtigungen zur eingebauten Menge hin sind frei); zurückgenommen wird nur an einen Ort mit derselben Aufgabe wie beim Buchen (`FromRole`).
    Sperrreihenfolge mit Lager: Inventursperre (geteilt, `LockStockFirst`), Anlagen und Lagerorte, Einsatzstellen, Aufgaben, Werkzeuge, Einsätze, Schärfaufträge, Gravur, zuletzt Ersatzteile
    (`inventory.LockStock`), Kleinteile (`tooling_parts`, `lockPartKind`) und Bestand; Meldungen des Lagers (`PublishBooked`) erst nach dem Commit. Buchen verlangt zusätzlich `inventory.book` an jedem Lagerort (`toolingPartNodesAllowed`). Weiter: Einsätze und Zustände nur über `internal/core/tooling` buchen (Sperre
    Einsatzstelle, dann Aufgaben, dann Werkzeuge nach ID), aus der Oberfläche nur über `toolingBook` (Rechte vor der Transaktion, Grundlage darin
    neu gelesen) und mit gesehenem Stand (`UseStamp`, `letzter`); der Zähler der Anlage ist nur ein Vorschlag und macht nie
    „fällig“; Einsatzstellen werden stillgelegt, nicht gelöscht; Kosten zeigen nur über `toolingCostSQL`/`toolingCostIDs`; der
    Posten eines Auftrags schließt nur in `step()` des Kerns. Aufgaben löschen für Personen nur über `tasks.Service.Delete` (`DeleteGuard`).
    Kosten nach dem Ergebnis nur über `tooling.SetCosts`; der Schritt `cost` zählt nie als letzter Schritt und in keiner Summe. Terminal und PC buchen den
    Wechsel nur über `toolingChangeBook`, das Terminal immer mit Karte und nur im eigenen Baum. Gescannte Werkzeuge erkennt nur `toolingHits`. Ein Scan löscht immer die
    bisherige Auswahl und wählt nur bei genau einem Treffer. Kosten verteilt das PDH nie als 0,00 („kostenlos“ trägt nur die Person ein).
    Ein Scan ohne eindeutigen Treffer löscht jede unpassende Auswahl (`filter()` in `pdh-tooling.js`, Handscanner in `pdh-tooling-scan.js`). „Rechnungsbetrag
    gesamt“ ist die ganze Rechnung (vorläufige Festlegung, der Anwender kann widersprechen): verteilt wird nur der Rest, nur mit Recht an jedem Werkzeug des Auftrags und mit allen gesehenen Beträgen
    (`CostsComplete`). Beträge liest nur `toolingEuro`. Weiterleitungen tragen nie Listen von Kennungen (`toolingRowSame`).
    Etikettentext steht überall in Arial, mit deren Breiten `label_fit.go` rechnet (`TestLabelPagesUseFitFont`).

24. **Antworten des Anwenders vom 28.12.2026:** KI-Zugang Wartung/Material/Zeiten bestätigt (Zweig `ki-zugang-rest`, im Bau): Material **und** Zeiten nur als
    Vorschlag mit Bestätigung im PDH, Kollegen „war dabei“ nur unbestätigt, Prüfpflichten schließt nur der Mensch ab, Schalter ab Werk aus. Rüstzeit: Beteiligte
    ändern Zuständige nicht ohne Recht. Start einer Wartung am Terminal macht hauptzuständig (so lassen). Mit 0.82.487 gebaut (offen
    Browserprüfung am Testverbund): Ersatzcode meldet auch die PDH-App ab (App-Geräte nur über `endAppDevices` gesammelt beenden); „Folie
    duplizieren“ lehnt nicht sichtbare Verweise ab; tägliche Datei auch für andere Betriebsmittel; Aufräum-Seite für Anhänge. Offen: Lageplan Stufe 2 (Terminal/Kiosk) gleich bauen. Danach je ein Kurzentwurf für
    Rechtskataster, ESPPDH-Vorlagen für Messaufgaben und SSH im Verbund (alle drei gewünscht). Entwürfe
    geschrieben und Fragen beantwortet 28.12. (Zweig `kurzentwuerfe-1228`): Kataster mit Vorschlägen samt Quelle, eine Person bestätigt, Pflichten ohne
    Anlage als eigene Etappe, **Maschinenverordnung vorgezogen** (gilt ab 20.01.2027; mit 0.82.483 gebaut, keine Migration, offen Browserprüfung am Testverbund und EUR-Lex-Nachtrag, sobald die Änderung aus 2025/0134/COD im Amtsblatt steht); ESPPDH beginnt mit Energie/Zähler/Stückzahl; SSH-Schlüssel an beiden
    Servern, Cloudflare-Zugang bei jedem Rollentausch **immer schließen**, nur der aktive Server, höchstens 24 Stunden. Lageplan am Terminal: Plan oberhalb
    der eigenen Anlage nur nach ausdrücklicher Wahl mit Warnhinweis.
    **Rechtskataster Etappe 1 und 2** mit 0.82.490 gebaut (Migration 561, `legal_register.go`, `legal_duties*.go`, `legal_apply.go`); offen Browserprüfung am
    Testverbund. **Etappe 3 (betriebliche Pflichten ohne Anlage)** mit 0.82.497 gebaut (Migrationen 562/563, `legal_company*.go`, Seite
    `/rechtsquellen/betrieb`); offen Browserprüfung am Testverbund. Dauerregeln dazu: Sperrreihenfolge Vorschrift → Pflicht → Anlage →
    Prüfpflicht; Ändern nur mit dem gezeigten Stand (`rev`), Anlegen und „Erledigt“ nur einmal je Formular (Kennung und Prüfsumme); wer die Frist schreibt, setzt `companyMarkerSet` dazu (leert die Erinnerungsmerker); Nachweise sind unveränderlich, deshalb
    ist eine Pflicht mit Nachweis nur zu beenden, nie zu löschen. Dauerregeln: mitgelieferte Pflichten nur in `legal_duties_catalog.go`; Gesetze und Verordnungen nur
    selbst gelesen, DGUV und ASR nur mit den Katalogangaben und dem Hinweis `legalUnread`; geänderter Inhalt braucht einen neuen Schlüssel. Sperren immer
    Vorschrift → Pflicht (`lockLegalDuty`) → Anlage/Prüfpflicht, verknüpfen an der Anlage nur über `dutyLink`; das Kataster ändert nie eine Prüfpflicht außer der Verknüpfung `legal_duty_id`.

25. **SSH im Verbund** (Entwurf `2026-12-28-ssh-verbund-design.md`): Etappen 1 bis 3 mit 0.82.492 gebaut, keine Migration
    (`core/sshnode`, `cmd/pdh-ha/ssh_*.go`, `web/ssh_nodes.go`, `ssh_verbund.go`). **Etappe 4 (Freigabe im Verbund,
    höchstens 24 Stunden)** mit 0.82.533 gebaut (keine Migration, `ssh_cluster_open.go`), nur gegen nachgestelltes Cloudflare und Verbund
    geprüft. Offen: Probe aller Etappen am Testverbund mit echtem Cloudflare; laufende SSH-Sitzungen überleben Frist und Ausschalten
    (nur der Rollentausch beendet sie). Dauerregeln: Geöffnet wird im Verbund nur von Hand mit Kennwort und Haken; neue Voraussetzungen
    kommen in `sshClusterBlock`/`sshClusterBad` (Ausfallschutz, gespeicherter Token) oder `sshConnectors`/`sshOriginCheckBad` (Cloudflare), im Zweifel zu.
    Wer am Tunnel hängt, sagt nur der Vergleich der Kennungen (`client_id` bei Cloudflare gegen `connectorId` des eigenen cloudflared, Agent `GET /v1/ssh/connector`), nie die Zahl;
    fremd oder mehrere = sofort zu, unklar (auch ein Eintrag ohne `client_id`) = höchstens `sshUnreadMax` Läufe im Minutentakt. Im Verbund keine selbst angelegte Access-Anwendung (`sshOwnAppBad`). Ein gescheitertes
    Schließen oder Lesen setzt immer `sshSoon`; ohne lesbaren Stand löscht nur `sshCloseBlind` (Frist um oder seit dem Start `sshUnreadMax` Läufe nie lesbar, Eigentum bei Cloudflare belegt); als eigen gilt nur `sshOwnTarget`, andere Schreibweisen (`sshLocalTarget`) sperren nur; der Grund des Schließens steht in `closing_why`/`closed_why` (`sshWhyText`), nie fest „Rollentausch“.
    Der Hinweis „nicht erprobt“ in Karte und Handbuch fällt erst nach bestandener Probe. Hintergrundläufe schließen nur, sie öffnen nie;
    Schlüsselaufträge an den anderen Server nur über `POST /v1/ssh/keys` von pdh-ha (nie über die Datenbank); ein Rollentausch
    wartet auf Cloudflare höchstens die feste Frist (`sshCloseHook`, läuft neben dem Kontext der Aktion). Bei Cloudflare löscht das
    Nachsehen nur, was `sshScan` je Ressource als belegt eigen liefert (Ziel und Anwendung nur zusammen über die AUD), Unklares wird nur gemeldet; offene Aufträge fallen nie aus der Liste.
    Etappe 4 mit 0.82.533 gebaut. Laufende SSH-Sitzungen enden nicht mit Fristende oder Ausschalten – **so lassen** (Anwender 31.12.2026); Hinweis und Befehle stehen in Karte und Handbuch.

26. **ESPPDH-Vorlagen** (Entwurf `2026-12-28-esppdh-vorlagen-design.md`): Etappe 1 (Energie, Zähler, Stückzahl, Stundengrenzen; Migrationen
    565–567, `esppdh_template.go`, `esppdh_limits.go`) mit 0.82.491 gebaut; offen Browserprüfung, Probe an echter Platine und im echten Grafana.
    **Etappe 2** (DS18B20, Raumklima SHT3x/BME280, 4–20 mA; Plan mit Quellen `plans/2026-12-31-esppdh-vorlagen-2.md`, keine Migration) mit 0.82.528 gebaut, mit ESPHome
    2026.10.2 geprüft; offen Browserprüfung am Testverbund und Probe mit echten Sensoren. Dauerregeln dazu: 4–20 mA nur über den ADS1115 (Messwiderstand höchstens 150 Ω, Schutz im Anschluss), nie an einen Pin des ESP;
    Schaltungsangaben nur aus Herstellerunterlagen, Quelle in den Plan; Werte und Einheiten eines Geräts nur über `Template.For` (in `d.template()` schon enthalten) bzw. `valuesOf`. Schutzdioden nur mit belegtem kleinem Sperrstrom (1N5711).
    Ob ein Messwert zur gespeicherten Einstellung passt, sagt nur `esppdhMeasured.of` (`esppdh_fwstate.go`): Bau aus `info/firmware` gegen `esppdh_builds.blocks` (Migration 703) **und** Wert aus derselben Verbindung (`TopicValue.Session`), nie nach Uhrzeit; im Zweifel gilt er nicht.
    Ohne das nie „in Toleranz“, kein Kalibrieren und kein berechneter Wert. Bauten ohne `blocks` weist die Prüfsumme nach (`esppdhProve`). Messstellen direkt auf dem Rohwert samt Zähler-Messstelle über dem Rohstand
    zeichnen auch Werte alter Firmware weiter auf (Anwender 31.12.2026: so lassen). Gelungene Läufe löscht `esppdhPrune` nie, nur ihren Verlauf: Sie sind der Nachweis für die Firmware auf dem Gerät.
    **Etappe 3** (Laser-Abstandssensor, Plattenstärke, Kalibrieren; Plan mit Quellen `plans/2026-12-31-esppdh-vorlagen-3.md`, Migration 700, `esppdh_calibrate.go`) mit 0.82.529 gebaut; offen
    Browserprüfung am Testverbund, Probe mit echten Sensoren und die **Messung an echten Platten** (bis dahin steht überall „Genauigkeit nicht geprüft“, nichts versprechen). Dauerregeln: Hauptgröße,
    die das PDH rechnet, nur über `Template.Derived`; `esppdh_calibrations` nur anhängen, die Formel ändert nur `esppdhSaveFormula` (von Hand geänderte nie); ohne gültige Kalibrierung nie „in Toleranz“ und keine Meldung (`esppdhCalWhy`).
    Kalibriert wird nur mit passender Firmware und dem gesehenen Wert, geprüft unter der Sperre (`esppdhLockSame`). Angezeigt wird mit `corr` (0, solange die Kalibrierung nicht gilt), in der Formel steht `storedCorr`;
    was ein berechneter Wert liefern darf, prüft allein der Wächter `esppdhCalcGuard` (`calc.Engine.Guard`) bei jedem Lauf neu; nichts davon wird gespeichert, ein Fehler dabei schreibt nichts.
    Er hält nur an, was am Baustein der Vorlage hängt (andere Themen des Geräts nie, auch bei ungültiger Vorlage), lädt nur Geräte, mit denen gerechnet wird, liest lange Nachrichten über `TopicValue.Content()`, und vor dem Schreiben prüft
    `Guard.Still` unter Sperre der Gerätezeile, ob die Angaben noch dieselben sind (`esppdhCalcStand`): Wer etwas ergänzt, wovon berechnete Werte abhängen, nimmt es dort auf und sperrt beim Ändern zuerst die Gerätezeile. `esppdhSaveFormula` prüft auch den Eingangswert (`esppdhReadsMain`).
    **Etappe 4** (eigene Vorlagen, Copilot; Plan `plans/2026-12-31-esppdh-vorlagen-4.md`, Migrationen 701–703, `modules/esppdh/own.go`, `esppdh_own.go`, `esppdh_copilot.go`, Recht `esppdh.templates`) mit 0.82.530 gebaut;
    offen Browserprüfung am Testverbund und Probe mit Claude. Dauerregeln: Eine eigene Vorlage ergänzt immer eine mitgelieferte (`Own.Compose`), nie Sensor, Pins, Anschluss oder Gefahrenhinweise; freie Texte stehen nur in `Template.Extra` und überall getrennt mit dem Hinweis „vom PDH nicht geprüft“; freigegebene Fassungen sind unveränderlich,
    das Gerät lädt seine mit (`Tpl.Own`), Vorlagen eines Geräts nur über `d.template()`; Felder samt fest vorgegebenen nur über `Template.With`; „kalibrierbar“ fragt `Calibrates()`, nicht `Derived != nil`. Der Copilot legt nur Entwürfe an.
    Mitgelieferte Vorlagen nie entfernen, solange eigene darauf bauen; eine ungültige Vorlage ergibt die Ampel „broken“, nie einen fehlenden Eintrag.
    Vorhandene S0-Geräte brauchen neu gebaute Firmware, damit die Leistung auf 0 zurückgeht. Dauerregel: Stundenwerte
    zählen nur über die mit dem Gerät verbundene Zuordnung an seiner Anlage.

27. **Browserprüfung am Testverbund mit 0.82.487** (28.12.2026, alle Seiten, zwei Prüfer): Funde mit 0.82.488 behoben. Offen:
    Etiketten 62 × 29 quer und Kanban 90 × 128 schnitten Text ab (mit 0.82.499 behoben, keine Migration; offen Browserprüfung und Probe an echten Druckern. Dauerregeln: mitgelieferte Etiketten bekommen Texte nur mit kleinster Schrift (`Min`), umbrochen allein in `labelElement.fit` und `fitText`, gemeinsame Tests `testdata/label_fit.json` und `TestLabelFitFuzzJS`; eine Zahl wird nie zerschnitten (`fitSeg.numberEnd`); umbenannte Vorlagen erneuert ein Update nicht; wer eine mitgelieferte Etikettenvorlage ändert, zählt `labelShippedRev` hoch und trägt die bisherigen Prüfsummen in `labelShippedOld` nach), Freigeben von
    Vorlagen und Ausfüllformulare am PC nicht geprüft.
    Funde vom 29.12.2026 (0.82.492) mit 0.82.497 behoben, keine Migration. Dauerregeln: Projektstatus nur über `projects.SetStatus`;
    Projekte haben kein Archiv, mit Zeit darauf löscht `projects.Delete` nicht. Antworten einer Seite auf das Absenden tragen `data-answer="ok|err"`
    (dauerhafte Hinweise nie; `TestAnswersMarked`). IP-Adressen prüft `it.CheckIP`. Lehnt eine Seite eine Eingabe ab, nennt sie das Feld
    (`inField`/`setFieldHead` in `form_error.go`, `data-refuse-stay` am Formular); fehlende mitgelieferte Vorlagen legt nur
    `document.RestoreShipped` wieder an.
    **Browserprüfungen 0.82.499 und 0.82.502** (29.12.2026): keine kritischen Funde; behoben mit 0.82.506, keine Migration (offen Browserprüfung am
    Testverbund). `/inventory/labels` am Handy (Breite, Kontrast) löst die Druckvorschau (Punkt 31), die die Seite neu baut. Nicht geprüft: Team-Gerät
    mit echtem Telefon, IT-Löschen ohne `it.admin`, mit SSO, Tageslauf, Rollentausch währenddessen. Dauerregeln: gefüllte Knöpfe nur mit `--ok-fill`/`--err-fill` samt `--on-fill`; „Endgültig löschen“ nennt den
    Namen (`askNamed`, `TestFinalDeleteAsksWithName`); „sch“, „ch“ und „ck“ trennt nur die gemeinsame Regel in `labelSyllable` und `syllable`;
    „aufgehoben“ bei Vormerkungen steht nirgends in der Tabelle, sondern kommt aus dem heutigen Stand (`it_deletion_state.go`).
    **Browserprüfung 0.82.508** (30.12.2026): Funde mit 0.82.512 behoben, keine Migration; offen Browserprüfung am Testverbund und echte Drucker. Dauerregeln:
    Hängt SQL-Text von einem Fall ab, werden die Werte mit dem Text zusammen angehängt (Wächter `TestSQLFixedArgsAlwaysUsed`, Ausnahmen dort begründet); jeden
    KVP-Übergang prüft `TestKVPEveryStep`. Ein Filter, den nur die Adresse kennt, bekommt `data-pp-filter` (Filterzeile); gemeinsame Vorlagen
    des klassischen Rahmens bleiben unverändert, dort blendet `pdh-print.css`/`offPaper` über vorhandene Klassen aus. Adressen des anderen Servers kennt `haPeerServers`
    (für die Druckersperre samt Namen und IPv6: `learnClusterPeers`). Rollende Kästen mit Tabelle öffnet im Druckbild nur `unroll` (`pdh-print.js`), vor dem Messen.
    Eine Ausnahme des Wächters gilt für genau eine Abfrage samt Prüfsumme ihrer Textteile: Ändert sie sich, neu prüfen.
    **Browserprüfung 0.82.530** (31.12.2026): Funde mit 0.82.531 behoben, keine Migration; offen Browserprüfung am Testverbund. Dauerregeln: Mengen je Angabe rechnet nur `BuyParts`
    (`Part.Per`), nie „je Sensor“ im Text; Rechenbeispiele nur über `Template.Example`. Arbeitszeit in Euro rundet die Auswertung erst bei der Anzeige. Ohne Firmenstandard bietet die Druckvorschau
    die freigegebenen Firmenvorlagen an (`Choices`). Nachgeladene Kacheln bringen kein `<script>` mit, sondern `data-dw-run` (Liste der erlaubten Namen in `pdh-app.js`).
    **Browserprüfung 0.82.534** (31.12.2026): sechs kleine Funde mit 0.82.535 behoben, keine Migration; offen Browserprüfung am Testverbund. Dauerregeln: Gehört ein Kapitel oder eine Anleitung zu einem Reiter
    (`?tab=`), trägt es `data-tabs` (Auswahl nur in `pdhHelpChapter`, `pdh-viewer.js`); farbige Schrift nur mit `--ok-text`/`--warn-text`/`--err-text`. Unbrauchbare Angaben in der Adresse der Werkzeugauswertung stehen in `Report.Invalid`.
    **Browserprüfung 0.82.524** (30.12.2026): Funde mit 0.82.525 behoben, keine Migration; offen Browserprüfung am Testverbund. Dauerregeln: Größe und Lage des QR-Codes auf einem Bild
    kommen immer aus der ersten bekannten Lage (`followImage` mit Merker, `pdh-designer-label.js`), nie aus dem letzten Zwischenstand; mehrere Objekte auf einmal ändert `updateEach` in einem Rückgängig-Schritt.
    Geteilte Tabellen nennen ihre Titelspalte mit `data-split-title`. „Messer getauscht“ heißt überall alte heraus und neue hinein (`toolingKnifeStep`).
    **Browserprüfung 0.82.518** (30.12.2026): Funde mit 0.82.521 behoben, keine Migration; offen Browserprüfung am Testverbund (auch Terminal). Dauerregeln: Der Inhalt
    einer Kachel (`.dw-body`) rollt am Schirm und wächst im Ausdruck, nie abschneiden. Lagerort eines Einzelwerkzeugs nur über `tooling.CheckHome`, Auswahl über
    `toolingHomeStorages`. Ganze Stück verlangt nur `tooling.Pieces`. Ohne Tresor antworten die Kennwort-Seiten 404 mit `vault-off`, ohne Recht immer 403 (verrät nicht, ob es einen Tresor gibt).

28. **IT-Assets samt Vorgängen löschen** (Entwurf und Plan `2026-12-29-it-assets-loeschen`): mit 0.82.501 gebaut (Migrationen 570–574,
    `core/itdelete`, `it_deletion*.go`), im Browser geprüft 29.12.; offen Probe mit zwei Servern. Dauerregeln: Gelöscht wird nur über einen
    Auftrag mit Übersicht, Grund und Kennwort (`itDelConfirm`) und `itdelete.Resolve`/`itDeleteTx`, und nur, was die Übersicht gezeigt hat
    (`Record.Stand`, `AssetStand` unter den Sperren verglichen); im Zweifel bleibt das Gerät. Sperren immer Plan → Vorgang → Personen → Gerät → Tabellen
    (`itdelete.Lock`) → Vormerkung → Auftrag. Ein laufender Auftrag gehört einem Server (`owner`, `itDelHeld` in jeder Transaktion). Neue Tabellen mit
    Bezug auf IT-Assets in `itDeleteRefs`, neue Verweise auf Vorgänge in `itdelete` einordnen (`TestITDeleteCoversForeignKeys`,
    `TestITDeleteCoversRecordReferences`). Zeiten bleiben mit Vermerk (`gone_*`): Auswertungen lesen ihn mit, die Sicht richtet sich nach ihm.
    Vorgänge mit PDF- oder Office-Datei werden archiviert (Anwender 29.12.; `officeFile`); geplanter Stillstand, Verknüpfung, Ausfallticket von domainctl und
    Aufgabe eines Schärfauftrags halten den Vorgang (bestätigt). Bezüge ohne Fremdschlüssel ordnet `TestITDeleteCoversLooseReferences` ein. Der
    Tageslauf kennt nur `it_deletion_marks`, nie `deletion_requests`; die Netz-Sperre fällt nur mit „Wieder zulassen“.

29. **Kennwort-Tresor für jeden Benutzer (Vaultwarden)** (Anwender 29.12.2026, Entwurf `2026-12-29-kennwort-tresor-design.md`; **Etappe 1 „Dienst“ gebaut** (0.82.505, Migration 585, `core/vaultdist`, `cmd/update-agent/vault*.go`, `web/vault*.go`), im Labor und lokal im Browser geprüft, offen Probe mit echter Domain. **Etappe 2 „Verbund“** mit 0.82.509 gebaut (keine Migration, `core/vaultnode`, `update-agent/vault_ha.go`, `pdh-ha/vault.go`, `mirror_soft.go`), im Labor mit zwei Servern samt Zeuge geprüft; offen Probe am Testverbund (beide Server zuerst auf 0.82.509). **Etappe 3a „Personen und Abteilungen“** und **3b „Zugang von außen“** mit 0.82.517 gebaut (siehe unten). Dauerregeln: Geheimnisse gehen nur über stdin an die Skripte; `/admin` und `/api/public` bleiben an jedem Eingang gesperrt (`vaultGateCheck` schließt den Zugang); geschlossen **Probe später** (Anwender 01.01.2027).
    wird nur über `vaultShut` (misst nach, stoppt im Zweifel den Dienst), Aufträge laufen nur über `vaultStart`/`vaultRunJob` (gemeinsame Sperre `lockVault`, Wiederaufnahme
    `vaultResume`), neue Arten auch in `vaultFinish`. Erst schließen, dann speichern; in den Skripten `settle` immer vor `journal_end`. Was gewollt ist, steht als Kommentar an Rolle und Datenbank
    `pdh_tresor` (`vaultnode.Stand`, nie Geheimnisse) und gilt vor `zustand.json`; geschrieben nur über `vaultPush` und `soll_set`, nie am passiven Server. Gestartet wird nur
    durch die Startprüfung der Einheit (`gate_write`): beschreibbare Datenbank, im Verbund Bestätigung durch `pdh-ha`, `soll=an`, Programm passt zum Stand der Tabellen. Ein Rollentausch wartet nie auf den Tresor
    (Spiegelquellen mit `Soft`, Fristen in `pdh-ha/vault.go`; ein hängender Dienst wird nach 2 s beendet). „Entfernen“ lässt `/etc/pdh-tresor/.pdh-mirror-id` stehen. `rsa_key*` geht nur zum anderen Server, nie aufs Netzlaufwerk. Vermerke halber Aufträge gelten nur in der Zeitlinie der Datenbank, in der sie entstanden (`recover_stale`); Sicherungen mit fehlenden Anhängen tragen `fehlend`. **Bevor Anhänge oder Sends eingeschaltet werden:** in `recover_stale` den weggestellten Ordner bei gescheiterter Sicherung behalten, `sends` mitnehmen und nur fertig entpackte Ordner übernehmen; Anhangsliste und Sicherung aus demselben Datenbankstand lesen. Offen: Proxy (Punkt 35), Sicherung außer Haus erst mit dem neuen NAS erprobbar. Entschieden: auch über Cloudflare erreichbar, 2–3 Hauptverwalter und je Abteilung eigene, Kontowiederherstellung Pflicht, gesperrte Konten 90 Tage behalten):
    Bitwarden-kompatibler Server als abschaltbarer Zusatzdienst auf dem eigenen Server, zuerst im Testverbund; persönliche Tresore und
    gemeinsame Kennwörter je Abteilung. Das PDH lädt Benutzer ein, sperrt beim Ausscheiden, bietet den Menüpunkt „Kennwörter“; es kann
    die Kennwörter nie lesen, das Master-Kennwort bleibt je Person nötig. Im Entwurf zu klären: was die Schnittstelle von Vaultwarden
    (Einladen, Sperren, Sammlungen) wirklich erlaubt, Anmeldung über das PDH (OpenID Connect, das PDH ist bisher kein Anbieter dafür),
    eigene Adresse mit Zertifikat, Sicherung, Umzug im Verbund, Updates, vergessenes Master-Kennwort, Lizenz (AGPL, nur als eigener Dienst).
    **Etappe 3a** (Plan `2026-12-30-kennwort-tresor-etappe3.md`, Migrationen 660/661, `core/vaultpeople`, `update-agent/vault_people.go`, `web/vault_people*.go`, Seiten
    `/kennwoerter` und `/kennwoerter/verwalten`): gegen einen echten Vaultwarden 1.38.0 und im Browser geprüft; offen Browserprüfung am Testverbund und Probe mit echten
    Personen (vorher Datenschutz/Betriebsrat klären). Dauerregeln: Was geschieht, entscheidet nur `vaultpeople.Make` (reine Planung mit Tests); gehandelt wird nur an Konten, deren Kennung in `vault_people`
    steht (`origin` „eingeladen“ oder „zugeordnet“), nie über eine gleiche E-Mail-Adresse; im Zweifel ein Hinweis (`Note`) statt einer Handlung. Jeder Durchgang und jede
    Handlung läuft unter `vaultPeopleLock`, nur am aktiven Server. Gelöscht wird im Tresor nur von Hand. Der Agent liest die Tabellen des Tresors nur
    (`vaultPeopleSQL`) und ändert nur über dessen Schnittstelle; danach wird nachgelesen, ob es wirkt. Eine neue Version des Tresors mit anderem Aufbau hält den Abgleich an.
    Neue Handlungen an einer Person nur in `vaultActs`; ausgeführt wird nur, was unter der Sperre neu gelesen noch gilt.
    Wiedererkannt wird ein Mitglied nur an der Kennung (`Member.External`), auch bei Ausgeschiedenen; ist sie doppelt oder ohne Person, wird gemeldet und von Hand zugeordnet. Die Bremse (`brake`) gilt für
    Sperren, Entziehen und Gruppen gemeinsam über 24 Stunden (`State.Lost`, vor dem Ausführen gespeichert), bestätigt sind nur die gezeigten Konten (`Held`, `LocksOK`). Den letzten Besitzer mit Zugang sperrt nur ein Mensch (`Plan.Keep`); er zählt nicht als Hauptverwalter für den Zugang von außen (`State.Kept`, `vaultCFPeopleBad`). „Zum Besitzer machen“ (0.82.540, `vault.admin` ohne Abteilungsgrenze, Kennwort, nie sich selbst): nach der Änderung Rolle und zweiten Faktor nachmessen, auch nach einer Fehlerantwort; ein ungewisser Ausgang wird den Verwaltern gemeldet. Rücknahme am echten Vaultwarden nicht geprobt. Handlungen gelten nur dem gezeigten Konto (`?konto=`), eine Übernahme braucht das Recht auch an der früheren Person und hebt nichts auf, was von Hand gesperrt ist. Ein eingerichtetes Konto löscht nur „loeschen“ (gesperrt, `vault.admin`, Kennwort); „erneut“
    löscht nie. Was einen neuen Durchgang braucht, setzt `vaultPeopleAgain`; der Fingerabdruck kommt aus dem Stand der letzten Planung. Die Namen der Richtlinien und Menüpunkte folgen der deutschen Oberfläche des Tresors (`web-vault/locales/de`).
    **Etappe 3b** (Plan `2026-12-30-kennwort-tresor-etappe3b.md`, keine Migration, `update-agent/vault_tunnel.go`, `web/vault_cf*.go`): Zugang über den Cloudflare-Tunnel, ab Werk aus; mit nachgestelltem
    Cloudflare geprüft, offen Probe mit echtem Cloudflare, Handy-App und Erweiterung. Dauerregeln: Geöffnet wird nur von Hand (`vaultCFOpenStart`, mit Kennwort), jeder Hintergrundlauf schließt nur; „offen“ gilt erst
    nach bestandener Prüfung von außen. Der Tunnel führt nur zum eigenen Eingang des Agenten auf 127.0.0.1 (`vaultCFService`), nie zum Dienst; die allgemeine Tunnelpflege fragt `vaultCFGuard`. Port und Amtszeit stehen nur in
    `zustand.json`, nach einem Rollentausch ist der Eingang zu, und der Tausch wartet nicht darauf. Bei Cloudflare löscht das PDH nur Eigenes (`ownIngress` mit dem gemerkten Anschluss, `ownRecord`, `ownRule`), sonst meldet es.
    Ein fremdes Ziel zum Dienst (`vaultCFForeign`, auch die Auffangregel) hält den Zugang zu. `vaultCFGate` wertet zuerst den Fehler des Auftrags, dann den Anschluss. Vor jedem Schreiben bei Cloudflare `vaultCFActive`. Ohne
    gelungene Prüfung von außen schließt der Lauf nach 24 Stunden (`vaultCFGiveUp`, vorläufig festgelegt), bei `GateErr` sofort. Geschlossen melden nur, wenn die Phase wirklich leer ist.

30. **Update am Einzelserver, Folgepaket** (Plan `2026-12-29-update-tausch-nach-countdown.md`): mit 0.82.500 gebaut, keine Migration; offen Probe am
    Testverbund und an einem echten Einzelserver. Der Schutz wirkt erst beim Update **nach** 0.82.500 (davor bauen altes Skript und alter Agent).
    Dauerregeln: `bin/pdh` ersetzt im Update nur `swap_in`, unmittelbar vor dem Neustart; was bereitliegt oder läuft, sagen die Prüfsummen in
    `/var/lib/pdh-build/stage` (`.bereit`, `.eingesetzt`, `.rueckweg`; Agent liest sie in `stage.go`), nie Dateinamen oder der Quelltext;
    `.bereit` fällt erst am Ende des Abschlusses, erst dann gilt `.built-commit` (= vollständig). Dateien in `bin/` öffnet root nie selbst
    (`owner_read`); eingesetzt wird die Kopie aus der Ablage (`programm.neu`, `programm.rueckweg`). Wer `bin/pdh` ersetzt, nimmt die Sperre
    `/run/pdh-install-update.lock` und lehnt bei offenem Auftrag ab. Neuer Ablauf zwischen Agent und Skript: `PDH_UPDATE_AGENT_PROTO` erhöhen.
    **Update-Rückweg mit Startsperre** (Entwurf und Plan `2027-01-02-update-rueckweg`) mit 0.82.550 gebaut, keine Migration; der Tausch ist
    in Containern mit systemd 255/259 und PostgreSQL 16/18 geprüft, **offen: Probe in der Wegwerf-VM** (`deploy/lab/rueckweg/README.md`; Anwender: erst ohne Probe
    mergen). Dauerregeln: Vor dem Tausch ändert ein Fehler nichts, die neue Version bleibt (`jobRollbackEnd`); eingespielt und getauscht wird nur unter der Sperre (`jobRestoreLocked`, `jobSwap`): zweite Datenbank leer
    anlegen, sperren, einspielen; `rbSwap` ist erst gespeichert, wenn ganz eingespielt ist. **Erst
    speichern, wie es weitergeht, dann freigeben oder starten** (`jobKeep`, `jobSwapped`): Ist „neue Version bleibt“ (`rbKeep`) entschieden oder fehlt eine
    schon gesetzte Sperre (`RbOldDB`), wird nie mehr eingespielt. Die Sperre (`/var/lib/pdh-dr/pdh-startsperre.json`) nennt die zwei gültigen Paare (Prüfsumme, OID) und wird nie aus dem Auftrag
    gedeutet; ersetzt wird sie nur in einem Zug (`startLockSet`). Entfernt wird sie nur von `startLockRelease`, das unter `/run/pdh-install-update.lock` misst, was da ist (die Sperre nie halten, während der Agent
    `install_update.sh` aufruft). Ausnahme: `pdh-restore.sh` und `pdh-ha-join.sh --voll` legen vor dem ersten zerstörenden Schritt immer eine Wartungssperre **ohne
    Paare** ab (`maintenance_begin`), die der Agent nie anfasst; `install-update-agent.sh` räumt sie am Ende ab. Eine Grundsicherung hat dieselbe OID wie die Datenbank
    vorher – die OID allein beweist nach einer Wiederherstellung nichts. Ohne lesbaren Auftrag ändert der Agent nie eine Datenbank (`startLockRecover`). Ein ausstehender
    Start steht in `pdh-start-offen.json`, bis das PDH läuft (nicht speicherbar: trotzdem freigeben, vorher die zweite Datenbank entfernen). Ob Verbund, sagt `haMember` (notfalls `cluster.json`); nicht feststellbar ist nie „Verbund“ und nie
    „Einzelserver“. Aufträge von vor 0.82.550 bringt `jobLegacy` zu Ende. Löschen nur die selbst angelegte zweite Datenbank (`RbMadeDB`). Ob systemd die Sperre
    beachtet, sagt nur `busctl` (`startLockArmed`); `systemctl show -p Asserts` nennt sie nicht. Wer `bin/pdh` ersetzt, lehnt bei Sperre ab (außer `--program-back`).
    Jede neue Stelle läuft durch `TestRollbackSurvivesPowerLossAnywhere` und `TestRollbackKeepIsFinal`.

31. **Druckvorschau überall** (Entwurf und Plan `2026-12-29-druckvorschau`) mit 0.82.503 gebaut (Migration 580, Recht
    `printers.pages`; `print_job.go`, `print_preview.go`, `print_seen.go`, `label_send.go`, `pdh-print.js`, pdf.js mitgeliefert); offen Browserprüfung am Testverbund und Probe an echten Druckern samt Handy.
    Dauerregeln: neue PDF- und Druckwege nur über `h.printRoute` (Weg auch in `printConfirmRe`), Seiten im Rahmen über `pdhPrint.page()`, reine
    Druckseiten mit `print-sheet-bar`; `print()` steht nur in `pdh-print.js`. An Drucker senden nur über `printOnce` (Kennung je Auftrag);
    Vermerke und Ablagen nur in `printDone` bzw. nach der Bestätigung (Wächter `TestPrintOnlyViaPreview`, `TestPrintRoutesKnown`). Die Kennung hängt an Person, Weg, Drucker und Auswahl
    (`printTarget`); jede Ablehnung nennt über `printFail` den Zustand, denn ohne Zustand fragt die Seite nach (`/druck/stand`) statt neu zu senden.
    Gedruckt wird die gezeigte Datei (`printSeenPages`), Etiketten und Ablagen vergleichen den Stand (`dataStand`); fehlt sie, heißt es „Vorschau neu laden“, nie
    eine andere Datei. Der Handler läuft vor jeder Ausgabe (Rechte). DYMO (`print_hand.go`): ein Auftrag gehört einem Fenster, vor jedem Etikett holt es die
    Zusage („weiter“), ein begonnenes Etikett klärt nur die Person, und ihre Antwort gilt nur für die gesehene Nummer des Standes (`hand_stand`).
    „Verwerfen“ meldet die Kennung als verbraucht an (`PrintDropWeb`). Ablagen aus der Vorschau über `printDepositClaim`, Ergebnis in derselben Transaktion
    (`printDepositIn`); nach einem Commit-Fehler erst `printDeposited` fragen, dann aufräumen.
    Browserfunde mit 0.82.508 behoben (keine Migration); offen erneute Browserprüfung am Testverbund und echte Drucker. Dauerregeln: Was nur Bedienung ist, bekommt im Ausdruck
    `lb-noprint` oder steht in `OFF`/`pdh-print.css` (`offPaper` in `pdh-print.js`); Verbindungen zu Druckern nur über `printer_conn.go` (`printerDial`,
    `printerFault` mit `sent`); Zahlen der Druckansicht über `printCount`, nie `clampInt`; gleicher Parameter in Spalte und Vergleich bekommt einen Typ
    (`$1::text`; Wächter `TestSQLParameterTypes`, sieht nur fest geschriebene Abfragen).
    Gespeicherte Werte zählen im Ausdruck immer als Angabe; ein bloßer Vorgabewert in einem Neu-Formular (heutiges Datum, „1“) bekommt am Feld `data-pp-default`. Nach dem Senden
    gilt nur eine eindeutige Ablehnung als „nichts gedruckt“ (`httpRefused`, IPP `0x04xx`), sonst „unklar“; auch die automatische Zustellung (`delivPrintError`).
    Kleine Funde aus 0.82.512 mit 0.82.515 behoben (keine Migration); offen Browserprüfung am Testverbund, Rollentausch ohne Fehlalarm. Dauerregeln: Was sich im Druckbild rollen
    lässt, verkleinert `fit`, Kacheln der Startseite öffnet `tiles` (`pdh-print.js`). Verbund: `pg_lsclusters` nennt einen Spiegel `online,recovery` (läuft); „Daten unsicher“
    meldet `rewindAlarmLocked` erst mit frischem Datenbankstand, spätestens nach einer Minute. Der Anmeldelink von tsnet gehört in kein Protokoll,
    auch nicht mit Debug (`logLine`). `promote` prüft nach jedem Warten Rolle und Datenstand neu; `recopyUnsafe` stoppt einen hängenden Spiegel nur mit Rewind-Datei und
    `standby.signal`, `strandedGuard` verlangt davor den führenden Partner. Eine Seite nimmt nur ihre eigene Meldung zurück (`pdhSave.withdraw`). Fremde Zeiten zeigt der
    Assistent am Terminal nur mit Nachweis durch Karte oder Kennwort (`/complete/…/time-day`, Claim `picked`). PDH-Seiten rufen unter `/terminal/` nur `/terminal/lageplan/daten`
    auf: Jeder andere Aufruf dort beendet die Sitzung aus „PDH öffnen“ (`pdhHandoffLeave`).

32. **IP-Wechsel mit einem Skript** (Anwender 29.12.2026): `scripts/pdh-ip-wechsel.sh` mit 0.82.496 gebaut (Adresse mit Rückfallfrist,
    Firewall samt aller VLANs aus „Netzwerk“ (`net_segments`), nginx, Nextcloud; Test `TestIPWechselScript`), nur für Einzelserver; offen Probe an
    einem echten Server (`pipi`, nur mit dem Anwender). Dauerregel: Die Adresse ändert es nur über `pdh-static-ip.sh`, Firewall-Regeln kommen nur dazu.

33. **Schutz vor vollem Datenträger ohne Netzlaufwerk** (Entwurf `2026-12-29-wal-schutz-design.md`): mit 0.82.510 gebaut, keine Migration
    (`dr_guard.go`, `dr_gap.go`); Labor mit PostgreSQL 18 bestanden, offen Browserprüfung und Probe am Testverbund. Dauerregeln: Anhalten
    entscheidet nur das Skript hinter `archive_command` und erst nach dem Vermerk `luecke/angehalten`; nur `drRelease` hebt es auf, unter der Sperre
    des Skripts und erst, wenn die Lücke auf dem Laufwerk steht. Wer die Archivierung unterbricht, führt eine Lücke; im Zweifel gilt sie als offen.
    Geschlossen wird sie nur über WAL-Positionen (`ResumedWAL` ≤ Beginn der Grundsicherung, gleiche Zeitlinie), nie über Uhrzeiten. Jeder Server
    schreibt nur `luecken-<Server>.json`; von der neuesten Grundsicherung an muss jede WAL-Datei da sein (`drCheckChain`). Umschalten, Auffrischen und
    Anhalten nur unter `switchMu`, **nie bei einem Zugriff aufs Netzlaufwerk** (`drTickLocal`/`drTickDrive`; sonst sperrt ein hängendes Laufwerk das
    Ausschalten). Als Rückstau zählt nur, was direkt im Zwischenspeicher liegt. Vor `--rollback` stellt `drBeforeRollback` auf ein Skript ohne Anhalten um
    und meldet eine offene Lücke so, dass auch der alte Agent sie zeigt (`Errors["base"]`, `base_needed`); gelingt das nicht, hält es an (`drRollbackHeld`).
    Was vom Laufwerk kommt, geht nur über `drIfSame` in den Zustand, die Quelle im Zwischenspeicher fällt nur dort. Im Zwischenspeicher arbeitet root nur über `drOpenSpool`. Von Hand auf eine Version vor 0.82.510 zurück: Ausfallschutz
    vorher aus-, danach wieder einschalten. Vor einer Datei, die ein anderes Programm auf 0 Byte füllt, schützt das nicht.
    Offen beim Anwender: Schwellen einstellbar? Knopf „Zwischenspeicher leeren“, wenn das Laufwerk für immer weg ist? Kurz vor 0 Byte den Zwischenspeicher opfern?

34. **SNMP v1, v2c und v3 mit und ohne Anmeldung** (Anwender 29.12.2026): mit 0.82.504 gebaut (Migration 590, `internal/integrations/snmp`,
    `snmp_store.go`, `pdh-snmp.js`; Nachtrag im Entwurf `2026-11-17-it-snmp-design.md`), im Browser geprüft 29.12.; offen Probe an echten
    Geräten. Dauerregeln: Welche Angaben eine Art braucht, steht nur in `snmp.Modes`; die Community ist ein Geheimnis wie die Kennwörter; bei
    v1/v2c zählt „hat schon geantwortet“ nur mit derselben Community (`access` in `it_net_snmp.go`). Wer ein Gerät mit einem v1/v2c-Profil
    verbinden oder umadressieren darf, steht nur in `snmpBindErr` (`system.snmp`; **vorläufig, der Anwender kann es noch ändern**); neue Wege
    zu einer Abfrage prüfen dort. Profile ändern nur mit dem gezeigten Stand (`Stand`). Unvollständige Antworten (`Detail.Partial`)
    überschreiben nie Angaben eines vorhandenen Assets. Ein benutztes v3-Profil wird nur mit bestätigter Geräteliste zu v1/v2c
    (`snmpOpenList`, samt „Abfrage aus“); wer `enabled` eines Ziels ändert, sperrt vorher mit `netsync.LockSNMPTargets`. Grenzen: Bei Gerätenamen bindet die Regel den Namen, nicht die IP (wer den DNS im Haus ändert, lenkt die Community um);
    v2c auf v3 **und** neue Adresse geht ohne `system.snmp` nur in zwei Schritten.

35. **Proxy-Zertifikat für den Internetzugang** (Anwender 29.12.2026): eigenes Stammzertifikat des Proxys im PDH hinterlegen; bisher nur
    Proxy-Adresse aus der Umgebung (`HTTPS_PROXY`), kein Zertifikat. Entschieden: Zertifikat **und** Proxy-Adresse im PDH eintragen, gilt
    für den ganzen Server (PDH, Updates, apt, Nextcloud, Zusatzdienste), im Verbund auf beiden. Vier Etappen.
    Zweck: Die Firewall „netbox“ vor `pipi` soll das PDH als berechtigt erkennen. Sicher gebraucht wird ihr Stammzertifikat; vorsehen auch
    eigenes Zertifikat des PDH (mit Schlüssel) und Benutzer/Kennwort. Am 29.12.2026 brach sie auf `pipi` noch keine Verbindungen auf.
    Entwurf `2026-12-29-proxy-zertifikat-design.md` bestätigt 29.12. (Zweig `proxy-zertifikat`), **Etappe 1** (Stammzertifikat, „Verbindung prüfen“,
    Freigabeliste; Einzelserver) mit 0.82.507 gebaut, keine Migration (`internal/inet`, `update-agent/internet.go`, `internet_script.sh`,
    `web/internet_access.go`, Labor `deploy/lab/proxy`); offen Browserprüfung am Testverbund und Probe auf `pipi` (nur mit dem Anwender). **Etappe 2**
    (Proxy-Adresse, Ausnahmen, Anmeldung; Einzelserver) mit 0.82.518 gebaut, keine Migration (`inet/proxy.go`, `inet/relay.go`,
    `update-agent/internet_proxy.go`, `web/internet_proxy.go`, `labor-proxy.sh`); offen Browserprüfung und Probe an einem echten Proxy. **Etappe 3**
    (Verbund; Plan `2026-12-31-proxy-etappe3.md`) mit 0.82.526 gebaut, keine Migration (`inet/node.go`, `pdh-ha/inet_job.go`,
    `update-agent/internet_node.go`, `web/internet_cluster.go`, `labor-verbund.sh`), im Labor mit zwei Servern geprüft; offen Probe am Testverbund samt Zeuge und Nextcloud (beide Server
    zuerst auf 0.82.526). **Etappe 4** (eigenes Zertifikat des PDH mit Schlüssel, PEM und .p12/.pfx, auch im Verbund; Plan `2026-12-31-proxy-etappe4.md`) mit
    0.82.532 gebaut, keine Migration (`inet/client.go`, `web/internet_ident.go`, `labor-ausweis.sh`), im Labor geprüft; offen Browserprüfung am Testverbund und
    Probe an der echten Firewall (ob sie so arbeitet, ist unbekannt; Betreuer fragen). PDH-Ziele soll die Firewall nicht aufbrechen.
    Dauerregeln: Geändert wird nur im Skript `pdh-internet` (Wecker steht, bevor geschrieben wird; angefasst wird nur Eigenes); maßgeblich ist der
    Server, nie die Datenbank; geprüft wird immer in einem frischen Prozess und nur gegen feste Kennungen aus `inet.Targets`/`AptTargets`; neue
    Dienste mit Ziel im Internet dort eintragen; neue Sätze von Agent und Skript in `inetAgentTexts`.
    Neue lange Aufträge als Kind des Agenten fragen `inetBlocks` und stehen in `inetOther`. Den Zustand schreibt nur, wer die Sperre des Skripts
    hält; Ablehnungen gehen in die Datei `hinweis`. Dauerregeln
    zum Proxy: Zertifikate und Proxy sind ein gemeinsamer Stand (`set_state`, `copy_proxy`; neue Dateien in `PROXYFILES` und `inet.ProxyRender`).
    Das Kennwort steht nur in `/etc/pdh-internet/login` und geht einmal mit „Prüfen“ zum Agenten; angewendet wird nur dessen Entwurf (`draft`).
    Mit Anmeldung oder `https://` kennen alle Programme nur den Vermittler (`pdh-internet.service`, 127.0.0.1). Das gespeicherte Kennwort gilt
    nur für dieselbe Adresse und denselben Benutzer. Von Hand Eingetragenes (`inetFound`) sperrt und wird nie überschrieben. Der Ordner
    `/etc/pdh-internet` liegt absichtlich neben `/etc/pdh` (Sicherung, Spiegelung, ältere Fassungen räumen dort ab). Der Vermittler läuft aus einer
    eigenen Programmkopie (`/usr/local/lib/pdh-internet`), damit ein Rückweg des PDH ihn nicht abschaltet; nach einem Update gleicht `inetSync`
    sie ab. Ziele des Vermittlers entscheidet nur `inet/outside.go`; mit Auflösung und Verbindungsaufbau bleibt er unter der Zeit der Probe
    (10 s); ein Tunnel ohne Daten endet nach 10 Minuten. Nextcloud ändert das Skript nur, wenn es den jetzigen Stand lesen kann (`nc_get`).
    `ALL_PROXY` wird nie gesetzt, `pdh-ha` bekommt keinen Proxy.
    Dauerregeln zum eigenen Zertifikat: Es geht nur mit einem `https://`-Proxy und nur über den Vermittler; gezeigt wird es nur dem Proxy, nie einem Ziel dahinter
    (`identPair`, `proxyConn`). Zertifikat und Schlüssel stehen nur in `/etc/pdh-internet/conf` (Zeile `ident=`), nie in einer eigenen Datei: Ältere Fassungen kopieren nur die ihnen bekannten Dateien. Mit Zertifikat startet der Vermittler aus `inet.RelayExeIdent` (`ausweis`), denn ältere Fassungen ersetzen `vermittler` durch ihr Programm, das sich nicht ausweist. Angaben zum Proxy liest nur `inet.ReadProxyStand` (ein Stand auf einmal, begrenzt), beurteilt nur über `Secrets()`/`Whole()`; das Skript fragt dafür den Agenten (`internet-angaben`). Ändern und Entfernen müssen auch mit beschädigtem Zertifikat gehen. Nennt der Dienst `ausweis`, ohne dass `cert=` da ist (`IdentLost`), gilt der Stand als beschädigt, nie als „ohne Zertifikat“. Hochladen nur über https (Anwender 31.12.2026): `requestIsHTTPS`, nie `requestHTTPS`; auch `http://localhost` zählt nicht. Das Kennwort einer .p12-Datei
    verwirft die Seite gleich nach dem Öffnen, zum Agenten geht nur der entschlüsselte Inhalt. Ein gespeichertes Zertifikat gilt nur für dieselbe Adresse. Fehlt die Datei
    oder passt sie nicht, startet der Vermittler nicht (nie ohne Ausweis weiter). Neue Proxy-Dateien in `inet.ProxyFiles` und `PROXYFILES`. Kennt der andere Server das Zertifikat
    noch nicht (`NodeInfo.Ident`), lehnt der Verbund ab. Von Hand auf eine Fassung vor 0.82.532 zurück: Der Ausweis bleibt, solange dort niemand den Proxy ändert.
    Dauerregeln zum Verbund: Aufträge führt nur `pdh-ha` am aktiven Server (erst drüben, dann hier; der Stand samt Kennwort nur im Speicher, in `internet.json`
    nie Angaben); angewendet wird an jedem Server nur vom eigenen Agenten und Skript, mit eigenem Wecker. Den Fortschritt sagen die Zustandsdateien
    (`inet.ReadNode`), nie die Antwort eines Aufrufs. Bestätigt und zurückgenommen wird zuerst hier, dann zieht `pdh-ha` drüben nach. Von selbst nachgeholt wird nur
    eine bestätigte Änderung, einmal und in derselben Amtszeit (Ausnahme nach einem Ausfall: `inetHeal`, nur bei gleicher Kennung mit verschiedenem Ausgang); was jemand am Server entfernt, kommt nur über „Angleichen“ zurück. Verglichen wird
    `Bundle.Key`, nie etwas aus dem Kennwort. Ein Rollentausch wartet nie, und der Auftrag schaltet nie die Wartung ein (der andere Server übernähme sonst nicht). Aufträge
    tragen Absender und Amtszeit, der Agent fragt sie unmittelbar vor dem Start ab (`inetMay`). Annahme und Update-Start schließen sich unter `daemon.mu` aus. `busy` stellt nur `inetBusy`, das den Stand unter `inet.mu` selbst liest. Drüben bestätigt wird nur, was am aktiven Server schon bestätigt ist. Ein nicht lesbarer
    Verbund ist nie ein Einzelserver (`ClusterView.Err`). `/etc/pdh/internet/` wird nicht gespiegelt und kommt nicht ins Beitrittsarchiv; hinterlegt, aber nicht (oder nicht so) eingetragen = `NodeInfo.Loose`, verglichen wird der Inhalt der verteilten Dateien; Merker zu Nextcloud liegen im Verbund unter
    `/etc/pdh/internet-nextcloud` (gespiegelt), dort ändert nur der aktive Server. Neue Meldungen von `pdh-ha` heißen `inetMsg…` und stehen in `inetAgentTexts`. Neue
    eigene Pakete von `pdh-ha` ins `Dockerfile` des Zeugen.
    Etappe 4 (eigenes Zertifikat, Hochladen nur über https) mit 0.82.532 gebaut. Die Firewall des Anwenders verlangt kein Zertifikat (31.12.2026) – dort nichts weiter prüfen.
    **Proxy wird momentan nicht benötigt** (Anwender 01.01.2027): die offenen Proben ruhen.

36. **Cloudflare WARP** (Entwurf `2026-12-30-cloudflare-warp-design.md`, sechs Etappen, neben Tailscale nutzbar): **Etappe 1** (Handys und PCs über den
    vorhandenen Tunnel, Seite „Cloudflare-Geräte“) mit 0.82.519 gebaut (Migrationen 650/651, `warp*.go`, `core/cfaccess`,
    `integrations/cloudflare/devices.go`), gegen ein nachgestelltes Cloudflare geprüft; offen Probe mit echtem Konto und Geräten (Anwender). **Etappe 2**
    (Terminals ohne Person, Dienst-Token je Terminal, Karten als zweite Stufe) mit 0.82.534 gebaut (Migrationen 730/731, `warp_lane.go`, `warp_term*.go`,
    `integrations/cloudflare/service_tokens.go`, Vertrag `docs/terminal-cloudflare-api.md`), nur gegen ein nachgestelltes Cloudflare geprüft; offen die
    Terminal-Software (eigenes Repository), Probe mit echtem Konto, Raspberry Pi und Kartenleser; Etappen 3–6 erst nach dieser Probe. Dauerregeln Etappe 2: Beide Zugänge laufen über
    `warpLane` (`warpDev`, `warpTerm`) mit eigenem Namen, eigener Regel und eigenem Stand, nie vermischen. Hinein kommt ein Terminal nur mit Dienst-Token **und** Sitzung desselben
    Geräts (`warpTermSession`); neue Wege, die ein Geräte-Geheimnis prüfen, fragen danach `warpTermSame`. Beenden immer zuerst im PDH (`warpTermMark`), dann Regel, dann Token;
    gelöscht wird bei Cloudflare nur ein Token mit gemerkter Kennung und unverändertem Namen. Das Geheimnis verlässt das PDH nur über `TerminalCloudflareAPI`. Erneuert wird nur, was
    das Terminal bestätigt hat; ein unklares Erneuern wird nie blind wiederholt. Karten von außen nur über `cardPlaceRule`: über Cloudflare-Geräte (`viaWarp`) nie von selbst, auch nicht wenn „nur Tailnet“ aus ist, sondern nur an einem Terminal mit eigenem Zugang und zweiter Stufe. Neue Texte dazu in die Liste in `i18n_test.go`. Der Eingang lässt nur
    herein, was in `Proven` steht (Regel nachgelesen **und** von außen geprobt; schreibt nur `warpOpenSteps`/`warpProve`, der Lauf kürzt nur), und fragt je Anfrage `warpTermCurrent` (Gerät, Token **und** gespeicherter Stand samt `Proven`, nie die gemerkte Sicht). Wer ein Terminal-Gerät sperrt oder löscht, ruft in
    derselben Transaktion `warpTermRevoke`; Sperrreihenfolge Gerät → Zugang, wie beim Abholen (`warpTermHand`). `cf_off` setzt der Lauf nur, zurück geht es nur mit `warpTermAgain` oder `warpTermReplace`. 401 statt 403 gibt der Eingang nur über `warpTermEnded`
    (0.82.536, Migration 732; offen Browserprüfung und Probe mit echtem Terminal): nur bei der Statusabfrage, nur für eine Zeile mit `blocked_at` und Grund aus `warpTermEnds` und nur ohne neuen Zugang desselben Terminals, immer mit `"code":"cloudflare_gesperrt"` – danach löscht das Terminal das
    Geheimnis, mit dem es gefragt hat. Ein leerer `host` heißt „kein Name bekannt“, nie Wechsel. Ersetzen sperrt den alten und legt den neuen Zugang in einer Transaktion an (`warpTermNew`). `X-Terminal-Route` ist nur Anzeige; die Seite „Kein Zugang“ beginnt immer mit `<title>PDH</title><h1>`. Verlängern und neues Geheimnis nur nach
    `warpTermCheck` (Konto, Kennung, Name) und mit bedingter Vormerkung. Fehlversuche an Terminal-Wegen zählen nur über `terminalFailKey`, Koppeln über `terminalPairKeys`, nie über `clientIP`. Eine Testkopie nimmt den Stand beider Zugänge nicht mit. Dauerregeln: Von selbst wird nur geschlossen oder verengt, nie geöffnet; Eingang im PDH erst nach
    Regel und Probe von außen, beim Ausschalten zuerst zu. Jede Anfrage unter dem internen Namen prüft `WarpMiddleware` (Nachweis über
    `cfaccess.Verify`, Person aus `warp_people`), im Zweifel zu; die Herkunft `viaWarp` ist immer außerhalb. Bei Cloudflare gilt als eigen nur Name samt
    Marke (Tunnel-Ziel: Name samt AUD); anderes nur melden. Kontoweite Einstellungen liest das PDH nur. Ein Rollentausch wartet nie auf Cloudflare. Neue Wege,
    die Tunnel-Ziele oder DNS schreiben, fragen `warpGuard` **und** `vaultCFGuard` (Tunnel: `sshGuardTunnelEdit`, DNS: `cfGuardRecord`); ein Name gehört nur einem der beiden Zugänge. Den Stand schreibt nur `warpSave` (bedingt über `Rev`, `errWarpMoved` = andere sind weiter);
    vor jedem Schreiben bei Cloudflare `warpStill`/`warpMine`. Benutzte Namen bleiben reserviert bis „Namen freigeben“; bei seit dem Start unlesbarem Stand
    ist über Cloudflare alles außer `PublicURL` zu. Ausschalten gilt erst als erfolgt, wenn es gespeichert ist (`warpShut`). Ausschalten entfernt nur
    Tunnel-Ziel und DNS-Name; Anwendung und Regel bleiben als Schutz des Namens stehen (`Kept`) und werden beim Wiedereinschalten benutzt (`warpHave`). Entfernt werden
    sie nur in `warpRelease` („Namen freigeben“, Kennwort): im Konto, in der Domain und im Tunnel, zu denen sie gehören, nur das eindeutig Eigene (`onlyOurs`). Offene
    Verbindungen enden mit der Zulassung (`warpHold`): Neue Dauerverbindungen achten auf den Kontext der Anfrage; wer etwas ändert, das die Zulassung
    betrifft, ruft `warpGateForget`. Eine Zulassung ist Konto samt Zeitpunkt (`warpWho`, `Since`): Wer entfernt und neu zugelassen wird, braucht eine neue Verbindung;
    unlesbarer Stand beendet sie. Ob sonst noch ein Weg hierher führt, beurteilt das PDH nie (`warpPaths` nennt Einträge genau unter dem Namen, `warpWild` beim Freigeben auch passende Platzhalter); den Rest sieht der Mensch nach. `warpUnguard` liest erst alles, nimmt der Anwendung dann die Regeln und löscht sie zuletzt.

37. **Größe 70–200 % und geteilte Tabellen** (Anwender 30.12.2026): mit 0.82.522 gebaut, keine Migration (`pdh-tables.js`/`.css`, `pdh-hold.js`);
    offen Browserprüfung am Testverbund und echte Handys. Dauerregeln: Listen brauchen nichts Eigenes, sie teilen sich von selbst nach gemessener Breite; ein neues Raster
    (Kalender, Matrix) kommt in `OFF` oder bekommt `data-split="off"`, was in der Seite sonst übersteht, bricht über `data-fit` (`fitBox`) um, keine eigenen Regeln je Seite; eine falsch gewählte Titelspalte `data-split-title` an der Überschrift. Neue
    −/+-Knöpfe bekommen `data-hold`. Ganze Tabellen misst `pdh-tables.js` nur bei geänderter Breite, Größe oder Spaltenzahl, eine geänderte
    Zeile trägt nur `markRow` neu ein; solange gehalten wird (`PDH_HOLDING`), misst nichts. `display` geteilter Tabellen steht nur in `:where()`, ohne `!important`. Unter 240 px wirksamer Breite gilt `html.ui-tiny`: Uhr und Benutzerknopf bleiben ganz sichtbar.

38. **Aushang für Anlagen-QR in A5, A4 und A3** (Anwender 30.12.2026): mit 0.82.523 gebaut (keine Migration, `label_poster.go`, mitgelieferte
    Vorlage „Aushang A4 mit Bild“); offen Browserprüfung am Testverbund und Probe an echten Druckern (A3). Dauerregeln: Bilder des Anwenders kommen
    nie ins Repository, in Tests oder in mitgelieferte Vorlagen; Anlage, Linie und Gerät bestimmt nur `assetLevels`; Bilder tragen nur Etiketten
    der Arten Anlage und IT (`labelImages`); ganze Blätter stehen in `posterSizes`, nicht in `labelSizes`. Bilder dekodiert `imaging` nur über
    `decode` (Farbumfang von WebP). Was auf einem Bild liegt (QR-Code, Kasten), folgt dem
    sichtbaren Bild (`imageUnder`, `scaleLayout`, `followImage`; Go und Zeichenfläche rechnen gleich: `testdata/label_image_scale.json`).
    Bilder für Etiketten legt nur `saveDesignImage` ab, einmal druckfertig gemacht (`imaging.Printable`); beim Drucken wird nichts dekodiert. PDF von
    Etiketten nur über `labelOutput.render` (`printSlot`). Der Freitext hat je Art einen Parameter (`labelTextParam`).
    Hintergrundbilder von Anmeldung und Arbeitsfläche: Darstellung nur über `Branding.LoginBGFit`/`WorkFit()`.

39. **Passwortwechsel „Später“** mit 0.82.524 gebaut (Migration 670, `password_policy.go`, Anzahl `later_max` in der Richtlinie, Vorgabe 3); offen
    Browserprüfung. Dauerregeln: `password_assigned` (vom Administrator vergeben, sofort wechseln) setzt nur `storePassword`, eine Aufforderung ändert es nie;
    es gilt bei jedem fälligen Wechsel, bis die Person selbst ein Passwort wählt; gezählt wird nur über `users.UseLater` mit `password_later_seq` aus dem
    Wechsel-Token (steigt nur, nie zurücksetzen); der Zähler beginnt nur nach einem echten Passwortwechsel von vorn, nie durch Verlangen oder Erlassen. „Später“ gibt es nur auf der
    Wechselseite, alle anderen Wege prüfen weiter `passwordChangeDue`. Terminal (Anwender 30.12.2026): mit Passwort angemeldet geht Stempeln und Buchen weiter,
    „PDH öffnen“ erst nach dem Wechsel (`pdhHandoffGate`, beide Schritte), auch wenn er verschoben wurde; neue Wege vom Terminal ins PDH laufen darüber.

40. **Labor Teil 2** (0.82.538, Migrationen 740/741) und **Rundgang/Wartung unterbrechen** (0.82.539, Migrationen 750/751): gebaut; offen Browserprüfung am Testverbund, Probe mit echter Waage und am
    echten Terminal, App-Seite. Dauerregeln: „Übernehmen“ von Gerätewerten überschreibt nie einen gespeicherten Wert, derselbe Wert nur nach Bestätigung; Nachrichten des Labors höchstens
    einmal je Person (Merker in der Transaktion); jede neue Teilabfrage der Anlagen-Historie trägt die Spalte der Vorgangsnummer. Unterbrechen verwirft nie eine fremde Uhr; am Terminal
    ohne Karte wird keine fremde Zeit beendet oder genannt; ein Auftrag steht nie auf „unterbrochen“, solange jemand daran arbeitet.

41. **Antworten vom 01.01.2027** (Plan `2027-01-01-antworten.md`, 0.82.543, Migration 780): Labor-Hinweis am Leitstand ohne Anmeldung,
    Schichtbeginn je Abteilung (`departments.shift_model_id`), „Punkte hier“ für den freien Terminal-Benutzer, unterbrochene Wartung
    zählt überfällig (`PausedCond`), Abschnitte im Protokoll-PDF (Schalter), kürzerer Rücksprung vor dem Bildschirmschoner, KI ohne
    Zeiten im Vormonat, Kachel „Meine verknüpften Handys“; offen Browserprüfung am Testverbund (Rücksprung samt Leitstand und Vollbild),
    Probe „Punkte hier“ am echten Terminal, App („late“). Dauerregeln: Der Rücksprung darf die Sperre nie hinauszögern oder aufheben und
    nie Eingaben verlieren – im Zweifel nicht springen (`saver_dom.js`); der freie Terminal-Benutzer sieht und schreibt an fremden
    Rundgängen nur die Stationen seiner Anlage.

42. **Grafana-Dashboards je Bereich** (0.82.553, Migration 800, `grafana_area.go`, `grafana_sqlsource.go`): gebaut; offen Probe mit echtem Grafana
    und Browser (Testverbund ohne aktives Grafana; auf `pipi` eigene Dashboards auf Lager-/Kostenzahlen prüfen). Dauerregeln: Lager-, Bestell-,
    Messmittel- und Werkzeugkostenzahlen nur mit dem Fachrecht (über „PDH“ überall); neue Tabellen mit Bezug darauf in `grafanadb` einordnen
    (Wächtertests), sonst sind sie nicht lesbar; Momentaufnahmen gelten nur als nachgewiesen, wenn allein `stat`-Sichten und erlaubte Funktionen vorkommen.

43. **E-Mail-Signatur** (0.82.554, Migration 805): gebaut; offen Probe mit echtem Microsoft 365 und Browserprüfung. Anwender: Signaturen bleiben in
    CodeTwo, PDH-Mails bekommen die im PDH-Designer gestaltete. Offen: Feldnamen Phone/MobilePhone/WindowsEmailAddress im Export-Skript (nur am
    echten Mandanten prüfbar).

44. **Designer-Folgepakete** (Anwender 02.01.2027 eingereiht): Wissensseiten; Ausgabeprotokoll (`doc_outputs`).

45. **Impressum & Lizenzen** (0.82.555, `imprint*.go`, Seite `/impressum`): gebaut; offen Browserprüfung. Dauerregeln: Angaben zu Diensten und
    Tarifen nur mit gelesener Herstellerquelle, das Datum erst setzen, wenn alle geprüft sind; Lizenzliste nur über `go run ./scripts/thirdpartylicenses`
    (`TestLicenseListMatchesGoMod`); ohne Anmeldung keine Firmendaten, solange der Schalter aus ist; keine internen Bewertungen auf der Seite.
46. **Bild- und Datenblattsuche** (Anwender 02.01.2027): DuckDuckGo nur noch als Link in neuem Fenster (kein Einbetten); Openverse bleibt im PDH,
    mit dem Hinweis, dass die Anwendung Openverse nutzt und nicht von Openverse geprüft ist. Noch nicht gebaut.

### Wartet auf den Anwender

1. Alte Editoren und `label_templates`: Claude testet (automatisch und im Browser an lokaler Testinstanz) und legt eine
   Prüfliste vor; **entfernt wird erst nach dem OK des Anwenders** (25.12.2026). Stand 26.12.2026: **bleiben vorerst**.
2. `/uploads` steht auf „durchsetzen“ (Anwender 26.12.2026; am Server nicht nachgesehen). Notbremse:
   `UPDATE app_settings SET value='off' WHERE key='security.uploads_mode';`
3. Vor dem Scharfschalten von `rights.admin_home` und `rights.hierarchy`: Folgepunkte im Archiv 2026-12-23.
4. Entscheidungen: Vorgänge-Liste mit Detail (Fragen B, C). Veröffentlichung noch nicht geplant (nichts ändern).
   Entschieden 25.12.2026: Kennzeichen „Rüsten“ bleibt für alle sichtbar; zu langer Lösungsverlauf verliert die
   **ältesten** Einträge; `rights.admin_home`/`rights.hierarchy` werden **nach Abarbeitung der offenen Pakete** scharf
   geschaltet (vorher Punkt 3); Projektmodus: offene Wege prüfen und schließen, dann Schalter sichtbar machen.
5. Zweites Sicherungsziel: **kommt mit dem neuen NAS** (Anwender 26.12.2026). **Netzlaufwerk-Sicherung im Testverbund ist seit
   29.12.2026 aus** (Anwender; das alte Laufwerk ist weg, die WAL-Dateien stauten sich): bis zum neuen NAS kein Zurück auf einen
   früheren Zeitpunkt, die Spiegelung läuft weiter. Wieder an unter Server-Einstellungen → Ausfallschutz (startet PostgreSQL neu,
   vorher Wartung im Verbund einschalten). Weiter: Datenschutz/Betriebsrat (noch zu klären) vor Telegram-/Mail-Einsatz und Personenauswertungen;
   Telegram-Bot-Token und Mail-Eingang einrichten.
6. **Nummern:** 0.90.0 vergibt nur der Anwender.
7. Antworten vom 01.01.2027 (Umsetzung als Paket 0.82.543): nach Ruhe **erst Rücksprung**, dann Bildschirmschoner; „Labor n.i.O.“ am
   Leitstand ohne Anmeldung **nur als Hinweis ohne Details**; „Schichtbeginn“ nach den Schichten der **Abteilung der Anlage**; Tresor:
   niemand macht sich selbst zum Besitzer (so lassen); „Freier Terminal-Benutzer“ gilt bei Rundgängen außerhalb **nur für die eigene
   Station**; unterbrochene Wartungen **zählen als überfällig**; Abschnitte je Station im Protokoll-PDF als **Schalter, ab Werk aus**; die KI
   schlägt am Monatsersten **keine** Nachtschicht des Vormonats vor.
   Nachträge 01.01.2027 (mit im Paket 0.82.543): Ruhe am PC = **eigene, kürzere Rücksprungzeit** vor dem Schoner, nur ohne
   ungespeicherte Eingaben; die KI legt auch beim Abschließen **keinen** Zeitvorschlag mit Beginn im Vormonat an; gebuchte Zeit
   bleibt im abgelegten Protokoll-PDF weg; für verknüpfte Handys (QR-Anmeldung) **Widget nachbauen**.

8. Reihenfolge (Anwender 01.01.2027): nach QR-Anmeldung (0.82.542) und Antworten (0.82.543) **Update-Rückweg** (mit 0.82.550 gebaut). Grafana-Dashboards zuerst für **Störungen und Stillstand, Wartung und Termine, Material und Lager**. Die App-Farben
   (`D:\pdh-app`, Zweig `claude/vorgangsfarben`, nur lokal) gehen **zusammen mit der QR-Anmeldung** der App zu GitHub.

9. Aufteilung App (Anwender 01.01.2027): Die **Erstanmeldung der App per QR-Code** (angemeldet im PDH einen QR-Code zeigen, die App
   richtet sich für die Person ein) baut samt Server-Teil die **andere Claude-Sitzung** („Macos auf Elitebook“) – hier nicht bauen;
   dort ab Version 0.82.544 und Migration 790. Den **App-Teil der Anmeldung am PC** (0.82.542) baut ebenfalls sie; hier nur der
   Server-Teil, Beschreibung in `docs/app-qr-anmeldung-api.md` (auch in pdh-app).

### Abnahmen an echten Systemen (zählen nach 0.90.0, kein Blocker)

SSO mit echtem Anbieter; SSH über das echte Cloudflare-Konto; Bildschirmschoner auf einem Windows-PC; Terminal am
Raspberry Pi (Kartenleser, Kamera, Tailscale, Bildschirmtastatur, Rückkehr nach 10 min); Zebra und DYMO; ESPPDH an einer
echten Platine (USB, dann Firmware übers Netz, Freigabe in UniFi); UniFi/Omada am echten Controller; Copilot mit
Anthropic-Schlüssel; Claude Desktop/Code am KI-Zugang; SQL Server mit `rowversion`; SFTP mit Schlüssel; Datennetz mit
Tailnet; TIA-Baustein in PLCSIM; SNMP an echten Geräten; Handscanner, Handy, Touch.

### Tests (bekannt rot oder wackelig)

- **Regel (Anwender 24.12.2026): gepusht wird erst, wenn alles grün ist.** Seit 0.82.391 gibt es keine bekannten
  dauerhaft roten Tests mehr; ein roter Test wird vor dem Push behoben.
- UUIDv7: Ausnahmen stehen mit Begründung im Test (Zähler- und Einzeilen-Tabellen); neue Tabellen nehmen `pdh_uuid_v7()`.
- Nur auf Windows bzw. zeitweise: `TestDirTargetAtomic`, `TestTerminalDeviceLogin`, unter Last `TestValkeyTuneInterruptedIsRecovered`
  und `TestTargetPolicy` (`core/cache`).
- Zwischen 0 und 1 Uhr (Ortstag gegen UTC-Tag): `TestConstructionLists`, `TestConstructionNotifyObligationsOnce`,
  `TestProtocolTimeSightAndRulesIntegration`, `TestProtocolSourceGoneIntegration`, `TestVorgaengeWartenBehaeltZuweisung`,
  `TestWaitQueriesAndCalendarMove`, `TestObligationSightLists`, `TestObligationOrderGenerator`,
  `TestObligationOrderCompleteRecordsProof`, `TestObligationOrderClosedByDirectDone`, `TestToolingOrderOverdue`.
- Im vollen Lauf ab und zu rot, einzeln grün: `TestITNetRecipientsFallback`, `TestBuildKeepsLastThreeAndDeleteRemoves`,
  `TestWatchGrace`, `TestAlarmRecipients`, `TestStaticIPResume`, `TestStaticIPNetplanHangs`,
  `TestMirrorTrashEmptyFromPeer`, `TestValkeyTuneRollbackStaysWithinBudget`, `TestStaticIPCommandsBounded` (Zeitgrenze),
  `TestStaticIPDHCPLeaseChecks`, `TestStaticIPAutoChecksBeforeNetplan`, `TestNCLoadScriptStaysWithinBudget`, `TestRunnerTimeoutKillsChildren`, `TestDeviceErrorsTimeoutIsPartial`,
  `TestNetEditRealRouter`,
  `TestPeopleTreeSightIntegration` (nur mit vielen Restbenutzern).
- Integrationstests: web mit `-timeout 45m` auf **frischer** Datenbank (Dokumentenmodul-Tests setzen
  Trigger-Funktionen zurück); Skripttests nur in Git Bash; übrige Pakete mit `-p 1`.

### Dauerregeln aus den Paketen (gelten weiter)

- **Migrationen:** nie ändern oder löschen (Ausnahme: wirklich nie gelaufen); jede neue vor dem Merge zweimal
  hintereinander gegen eine echte frische Postgres (Docker, zufälliger Port, danach entfernen) laufen lassen, nicht nur
  `TestMigrationsFrozen`. Nummern vor dem Merge gegen `origin/main` prüfen (Umnummerieren ist üblich).
- **Programmdateien:** Der Server liest Vorlagen, Übersetzungen, Migrationen und Skripte nie aus dem Quellordner (der ist beim
  Update schon weiter), sondern eingebettet: Seiten über `parsePages` (`internal/web/program_files.go`), sonst
  `pdh.Files()`/`pdh.Migrations()` (`programfiles.go`; Wächter `TestNoRuntimeReadsFromSourceTree`). Seiten ohne neuen Bau
  ändern: `PDH_DEV_FILES=.` – nur zur Entwicklung; mit `PDH_SERVER_ENV=production` wirkungslos.
- **Schnittstelle:** ein schreibender Weg unter `/api/v1` braucht eine Regel in `gateRules` oder einen begründeten Eintrag in
  `apiV1OpenWrites`, sonst 404 (`TestAPIV1WritesAreGuarded`); lesende Wege ebenso (`apiV1OpenReads`,
  `TestAPIV1ReadsAreGuarded`). Schreibende Aufrufe brauchen einen eindeutigen Pfad.
- **Fehlertexte für die Anzeige:** immer über `database.UserError` (`errText`, `plainErr`, `response.Fail`); nie
  Datenbanktexte an Anwender.
- **Zeiten:** nur über `internal/core/timecheck` (`Writer`) schreiben (Wächter `TestTimeEntriesSingleWriter`); Sperrreihenfolge
  Plan → Auftrag → Person → Zeilen.
- **Aufgaben endgültig löschen** nur über `tasks.DeleteIn` (Sperren, keine gebuchte Zeit, keine offene Terminal-Arbeit);
  wer neu auf Aufgaben bucht, prüft nach dem Schreiben mit `timecheck.TargetGone`; wer Anhänge an Aufgaben anlegt,
  über `attachments.Repository.Save` oder danach in derselben Transaktion mit `attachments.CheckTarget`.
- **Wartungsaufträge endgültig löschen** nur über `maintenance.Repository` (`DeleteTask`, `DropNewTask`; Sperren in
  `maintenance/delete.go`, keine gebuchte Zeit, keine offene Terminal-Arbeit); auch „Plan ruhen lassen“ lässt solche stehen.
  Wer neu auf Wartungsaufträge bucht, prüft nach dem Schreiben mit `timecheck.TargetGone`.
- **Material:** Bewegungen sind unveränderlich; Tests räumen nur über `testdb.PurgeStock`/`testdb.ExecFrozen` auf. Buchen nur
  über `inventory.BookBatch`/`BookInTx`.
- **Symbole:** ein Symbol je Vorgangsart aus `recordIcon`/`kindIcon` (Wächter `TestNoFixedKindSymbolsInSources`).
- **Rahmen:** jede Seite gehört zu genau einer Vorlage (`pageTemplateDefs`, `TestEveryPageExactlyOneTemplate`); Seiten mit
  Detail-/Druck-/Buchungsroute im Register (`TestDetailPrintRoutesRegistered`); Assistenten „Neu anlegen“ und „Fertigstellen“
  nie entfernen (`TestFrameHasWizards`); klassischer Rahmen unverändert (Goldens, `TestClassicTopbarUnchanged`).
- **Rechte:** Prüfung nach `hasPermRec`; Sicht auf Anlagen im Bau über `constructionSees`/`sightSQL`; neue Rechte in
  `internal/core/rbac` einordnen (ab 0.82.280 in `hierarchy.go`).
- **Zusammenführen nacheinander:** Nach jedem Merge `main` in den nächsten Zweig einführen. Konflikte nach dem üblichen Muster lösen: `VERSION` = eigene Nummer, `CHANGELOG.md` eigener Eintrag oben, checksums beide Zeilen in Nummernreihenfolge, i18n beide Blöcke mit Komma; danach vollen Lauf.
- **Neue Wünsche des Anwenders:** erst fragen, ob einreihen oder gleich bauen.
- **Docker Desktop** startet nach einem Neustart des Windows-Rechners nicht von selbst – ohne ihn fehlen der Zeuge und die
  Labor-Datenbank für die Tests. Lastprüfung gegen den Testverbund nur mit `export PDH_LAST_PRODUCTION=10.10.0.202`.
- **Hauptordner sauber halten:** Agenten schreiben nur in ihren Worktree (`D:\pdh-*`); vor jedem Merge `git status` im
  Hauptordner. Stördateien (leere `model.go` o. Ä.) entfernen – bei Parallelarbeit legen Agenten manchmal leere Dateien im Hauptordner an, deshalb vor jedem Merge `git status --short`; `scripts/import-local-ai-skills.ps1` ist eine fremde Datei.
- **Prüfkonto** `abnahme-abgleich` nach jeder Abnahme sperren (`password_hash='!gesperrt'`, `active=false`) und an beiden
  Servern nachprüfen; Nextcloud-Testkonten `zz-*` mit `occ user:delete` entfernen (Reste `zz-b1-fremd`, `zz-tz1`, `zz-tz2`
  sind alt und können weg).

## Neues nur im neuen Rahmen, mit Widget (Anwender 25.12.2026)

- Neue Oberfläche nur noch für den neuen Rahmen (Menüband) bauen, prüfen und beschreiben. Der klassische
  Rahmen bleibt unverändert bestehen; diese Regel ersetzt für Neues die Angaben „beide Rahmen“ oben.
- Zu allem Neuen gehört ein passendes Dashboard-Widget (`widgetDefs`, `dashboard_widgets.go`), mit
  derselben Sicht und Abteilungsgrenze wie die Seite.

## Sprache

Antworten, Handbuch, Änderungsprotokoll, Commit-Nachrichten und
Pull-Request-Texte auf **Deutsch**, für Anwender im Betrieb verständlich.
