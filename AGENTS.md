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
  `pdhTopbarFit()` (in `base.gohtml`) Knöpfe nach `data-tb-hide` aus,
  kleinste Zahl zuerst: 1 Im Chat teilen, 2 Copilot, 3 Hell/Dunkel,
  4 Chat, 5 rechte Seitenleiste, 6 Sprache (soll möglichst bleiben).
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
laufen `go vet ./...`, `go test ./...` und die Integrationstests bis auf die
bekannten roten, darf ohne weitere Rückfrage gemergt, gepusht und der
Testverbund aktualisiert werden. **Nicht davon gedeckt:** 10.10.0.202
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

## Stand und offene Punkte (bereinigt 19.12.2026, 0.82.279 auf main und dem Testverbund)

Der ausführliche Verlauf aller Pakete bis 0.82.279 (Entscheidungen des Anwenders im Wortlaut, Prüfergebnisse,
bekannte Grenzen, geparkte Kleinbefunde) steht unverändert in
`docs/archiv/agents-offene-punkte-bis-2026-12-19.md`. **Nur nachschlagen**, wenn ein Thema bearbeitet wird
(z. B. `grep -n "Zeiterfassung" docs/archiv/agents-offene-punkte-bis-2026-12-19.md`). Neue Pakete erhalten hier nur
einen kurzen Eintrag (Version, Merge, was offen ist); den Rest in ein Ledger unter `.superpowers/sdd/` oder
`docs/superpowers/notes/`. Erledigtes sofort streichen, nicht stehen lassen.

### Stand der Umgebungen

- **Designer Paket 6 „Aufräumen“ (0.82.358, Branch design-6-aufraeumen, lokal):** Statt Löschen: Bestandsmigration im Arbeitsplatz
  (`design_migrate.go`, Karte „Alte Vorlagen übernehmen“, Gleichheitsnachweis, neue Revision statt Überschreiben) und Schalter
  „Alte Editoren ausblenden“ (`design.hide_old_editors`, nur bei neue Editoren aktiv UND alles migriert, wirkt nur solange). Alte Editoren,
  Rückfall-Schalter und `label_templates` bleiben, bis der Anwender nach der Browserabnahme das Entfernen freigibt. Offen: Browserabnahme.
- **Telegram M2 + QR-Kopplung (0.82.369, Branch telegram-m2, lokal):** `/melden`, `/status`, Antwort = Kommentar
  (`internal/web/messenger_cmd.go`, Migration 452 mit Recht `messenger.report` und Herkunft „telegram“), QR-Code in „Meine
  Kanäle“ (`messenger.StartLink`/`QRSVG`). Offen: Browserabnahme der Seite, Test mit echtem Bot/Handy, Fotos im Chat werden nicht
  übernommen, Betriebsrat/Datenschutzbeauftragte vor echtem Einsatz fragen.
- **Eingereiht 22.12.2026 (Anwender):** Telegram M2 (`/melden`, `/status`, Antwort = Kommentar; nur Telegram, WhatsApp
  wird nicht gebaut); Browserabnahme stößt der Anwender selbst an, wenn „alles steht und wieder läuft“ (Testverbund/`pipi`).
  Mail-Eingang E2 und Designer Pakete 3–6 folgen nach den laufenden Paketen.
- **Stand 22.12.2026 (mittags):** `main` = 0.82.342, gepusht; Testverbund aus, **keine Browserabnahme** der Pakete 0.82.302–342.
  Seit 0.82.322: 0.82.328 Reiter mit Haken (`rec_pins`, ersetzt die Kartenreihe von 0.82.321), 0.82.330 Messwert-Info,
  0.82.331 Textfolie Farben/Schrift, 0.82.332 Aufklappzeile, 0.82.333 „Umbau“ im Meldetext = Rüstzeit, 0.82.334 Designer
  Paket 0 (Entwurf `docs/superpowers/specs/2026-12-22-folien-designer-design.md`, Bereich Design, Migrationen 438/439; Folien-Recht
  heißt seit Migration 416 `forms.slides`, nicht mehr `terminal.slides.edit`), 0.82.336 Abgleich-Takt 1–30 Minuten,
  0.82.339 pgAdmin-Anmeldung über das PDH (Migration 440, Recht `system.pgadmin_sso`, Schalter aus), 0.82.340
  Eingangsbestätigung im Abgleich (Migration 441), 0.82.341 Chat-Nachrichten archivieren, Löschen nur über das Archiv
  (Migration 442), 0.82.342 Kostenstelle in der Zeitbuchungen-CSV. Offen: Designer Paket 1 (Anwender startet),
  Messenger-Entwurf (`entwurf-messenger`, wartet auf Bestätigung), Umbau-Rückfragen (Kategorie-Spalte, Rüstgrund),
  Handbuch-Skizzen, `pipi` auf 0.82.314.
- **Stand 22.12.2026 (früh):** `main` = 0.82.322 (gepusht, Testverbund aus, Browserabnahmen stehen aus). Seit 0.82.318 gemergt:
  0.82.319 Abgleich legt einen neuen Stillstand an einer importierten Störung nur an, wenn Beschreibung oder Kommentar ein
  Stillstandswort nennen (`mentionsDowntime`, `downtime_words.go`, geprüft in `syncDowntimeTx`; bestehende Stillstände werden
  weiter nachgeführt); 0.82.320 RFID-Altfeld `users.rfid_uid` entfernt (Migration 435 übernimmt nach `user_cards`, Abbruch bei
  doppelter Karte; Recht `people.cards.add`; Benutzer löscht eigene Karten auf „Meine Karten“ und lernt sie am Terminal neu an,
  Verwaltende lernen auf der Personenseite an; einen Pepper gibt es nicht); 0.82.321 Vorgangsseiten (Störung, Ticket, Aufgabe,
  Wartungsauftrag): Kartenreihe Maßnahmen/Meldungen/Kommentare/Dokumente/Ursachen links neben den Details
  (`widgets/rec_side_tabs.gohtml`, `pdh-side.js`, `.rec-ov-grid`), Reiter wie Browser-Tabs mit Haken „Dauerhaft anzeigen“
  (localStorage `pdh.pins.<art>`), Auswahlliste „Reiter“ entfällt, `.rec-split` entfernt; 0.82.322 Stillstandszeit im
  Abschluss-Assistenten der Störung (`completion_downtime.go`, Recht `downtime.edit` an der Anlage, leer/0 = nichts; kein zweiter
  Stillstand bei vorhandenem oder überschneidendem). Dazu `scripts/reset-pdh-pgadmin.sh` (pgAdmin-Kennwort, Sperren und
  Verbindung „PDH“ zurücksetzen). Offen: Browserabnahme der Kartenreihe/Haken (320–1366 px, Fiori/Fluent hell/dunkel), der
  Karten-Kästen (RFID) und des Feldes „Stillstandszeit“; Handbuch-Skizze zur Kartenreihe fehlt; Stillstandszeit fehlt noch an
  `/faults/{id}/resolve`, `/api/v1/faults/{id}/resolve` und in der App; Zeitarbeitskräfte nur mit Karte lernen nicht selbst an;
  Update eines Bestands mit doppelter Karte bricht bis zur Bereinigung ab; Integrationstests von 0.82.318–322 nicht auf
  frischer Postgres im Gesamtlauf; `pipi` (10.10.0.3) läuft noch auf 0.82.314 (Update stößt der Anwender an).
- **Stand 21.12.2026 (abends):** `main` = 0.82.316. Seit 0.82.309 gemergt: Anlagen-Scan Teil C (309), Reiter
  „Meldungen“ und „Ersatzteile“ im Vorgangsstamm (310), Kiosk-Terminals über Cloudflare (311, Migration 431), Dokumente statt
  Verlauf in der dritten Spalte des Lesebereichs (312; Gäste behalten den Verlauf), Stücklisten für Ersatzteile (313/314,
  Migrationen 432/433, Recht `inventory.bom`, Seite Material → Stücklisten, Kasten im Reiter „Ersatzteile“), Vorgänge: Dokumente/Meldungen links neben den Eigenschaften (315, `.rec-split`), Stücklisten Paket 3 an der Anlage (316, Migration 434, Reiter „Ersatzteile“ am Anlagenstamm, Bestätigung Originalteil/Alternativartikel), Stücklisten-Import aus XLSX/CSV mit Vorschau (317, mit Integrationstest), Reiter „Ersatzteile“ am Wartungsauftrag, „Im Lager anlegen“ mit Vorbelegung und App-Scan mit Auswahl `choice=1` (318). Offen: Browserabnahme
  der Dokumentenspalte und des Stücklisten-Kastens, Integrationslauf auf frischer Postgres für 432/433.
- **Stand 21.12.2026 (früher):** `main` = 0.82.308. Seit 0.82.302 gemergt: Klänge (302), Abteilungsgrenze Paket A mit Schalter
  (303), Passwort-Knopf im Benutzermenü (304), Kachel „Offene Vorgänge“ nutzt die Kachelhöhe (305), RFID-Karten einlernen
  (306, Migration 429, Seite `/cards`; Folgepaket: Pepper und altes Feld `users.rfid_uid` entfernen), Zusatzrolle Keyuser und
  Zusatz-Administrator (307, Migration 430, Erlaubnisliste in `internal/core/rbac/extra.go`; Vorgesetzte setzt nur ein
  Administrator ohne Stammabteilung), Anlagen-Scan Gast-Kommentar und Fertigmelden mit Anmeldesprung (308, Cookie `pdh_jump`).
  In Arbeit: Kiosk-Terminals über Cloudflare (Entwurf `2026-12-21-kiosk-cloudflare-design.md`) und Anlagen-Scan Teil C
  (angemeldet scannen, Tafel/`/api/v1` am Fertigmelden-Gate). Browserabnahmen aller neuen Pakete und das Verbund-Update
  stehen aus (Testverbund aus). `pipi` (10.10.0.3) läuft auf 0.82.301 – Update stößt der Anwender an.

- `main` = 0.82.293 (Merge `91bcb237`, gepusht 19.12.2026). Testverbund (`pdh` 10.10.0.14, `pdh-server` 10.10.0.17, Zeuge): beide Server
  0.82.292, Migration 425, **VMs aus** (Anwender schaltet sie zum Testen ab); Verbund-Update auf 0.82.293 und Browserabnahme (Karte
  „Zwischenspeicher“) stehen aus, sobald sie laufen. **10.10.0.202 steht auf 0.82.292** (Anwender hat es eingespielt), Valkey dort
  auf Debian 13 installiert (8.1.1), Zustand „aus“.
- **Umzug 202 (Plan 19.12.2026):** Endziel Firmenserver mit Hyper-V, `/srv/pdh-nas` als eigene Freigabe (Dateiserver/NAS); Generalprobe auf
  dem MiniWin (Ubuntu-VM, interner Switch, `scripts/new-pdh-hyperv-vm.ps1`, Restore mit `pdh-restore.sh` aus dem Ausfallschutz).
  Die Sicherung liegt bisher **auf 202 selbst** (`/srv/pdh-nas/PDH-Ausfallschutz`); Kopie nach MiniWin (`D:\pdh-nas-sync`) läuft.
- **Umzug auf `pipi` (Stand 20.12.2026):** Neue VM `pipi` = 10.10.0.3 (Ubuntu 26.04, PG 18, PDH in `/opt/pdh`, 0.82.294) hat 202
  abgelöst: PDH, n8n, Nextcloud (mit Collabora, Valkey, ClamAV), Gitea (Unterpfad `https://pdh.strobl-home.net/git/`, Port 3001,
  nginx-Snippet `/etc/nginx/snippets/pdh-git.conf`; Grafana belegt 3000), Firewall (`pdh-firewall.sh`, LAN 10.10.0/10/20 + Tailnet),
  Tunnel nur noch auf `pipi` (`cloudflared` auf 202 aus). Sicherung: Netzlaufwerk `pdh-nas` → MiniWin `\\10.10.0.130\pdh-pipi`
  (`/mnt/pdh/pdhnas`, Ausfallschutz-Dateiabgleich lief nach dem Neustart neu an, Abschluss offen). Offen: Halle-Verbindungen auf
  `10.10.0.3:1898` umstellen, `/var/tmp/apps-neu` und `~/umzug` aufräumen, `git.strobl-home.net` auf 202 abschalten oder umleiten,
  Gitea-SSH-Domain, n8n-Daten mit externer Datenbank (Update nur von Hand). 202 bleibt als Rückweg gestoppt (nur der Anwender ändert dort).
- **VM-Umzug (0.82.297):** `scripts/export-pdh-vm.ps1` / `import-pdh-vm.ps1` (USB-Laufwerk, alte oder neue IP, nur von Hand),
  Handbuch Kapitel „Ausfallschutz“; nicht auf echtem Hyper-V getestet. Folgepunkt: Anzeige „letzte VM-Sicherung“ im PDH.
- **Zusatzdienste selbst aktualisieren (0.82.296):** Knopf + Haken (Vorgabe aus), Recht `system.service_update_run`, Migration 426.
  Nicht auf einem echten Server abgenommen (Verbundtest wartet, bis der Verbund läuft). Folgepunkte aus der Codex-Prüfung:
  Skripte aus der Arbeitskopie laufen als Root (Vertrauensquelle `git HEAD`), Compose-Projekt aus Container-Labels,
  Namen laufender Einheiten nur im Arbeitsspeicher, vollständige Mount-Inventur bei geteilten Pfaden, Zielversion bei beweglichen Tags.
- **Stand 20.12.2026 (spät):** `pipi` läuft auf 0.82.299; auf `main` zusätzlich 0.82.298 (Gitea im Ausfallschutz), 0.82.299
  (`scripts/setup-pdh-server.ps1`: Windows Server mit Hyper-V und vier Freigaben `Datensicherung`, `Daten`, `Dokumentenablage`,
  `Import_Export`), 0.82.300 (n8n mit lokaler Postgres-Datenbank: Sicherung und Rückspielen im Zusatzdienste-Update) und 0.82.301
  (Hintergrundbild der Anmeldeseite). Pläne des Anwenders: 202 wird ein Windows Server (Testversion 180 Tage, 1,9-TB-Platte:
  C 150 GB, D 450 GB VM, E Rest) nur mit der PDH-VM und den Freigaben; Umzug der VM per USB-Export (430 GB), danach Rücksicherungsprobe
  auf MiniWin; zweites Sicherungsziel bleibt Pflicht. Neu gewünscht, Entwurf bestätigt (Frage 1 offen): Willkommensklang nach der
  Anmeldung und Störungsklang bei neuer Störung, je Benutzer ein-/ausschaltbar (Vorgabe Willkommen an, Störung aus).
- **Folgepunkte n8n-Datenbank-Sicherung (Codex-Prüfung):** zwei PostgreSQL-Cluster auf demselben Port (Endpunkt der Befehle nicht an
  den des Containers gebunden), Datenbank zwischen Sicherung und Rückfall ausgetauscht, Stoppnachweis nur als Momentaufnahme (von Hand
  gestartete Compose-Sitzung), gemischtes Schema nach `--clean`, keine Platzprüfung für den Dump. Voraussetzung im Handbuch: ein Cluster.
- 10.10.0.202: 0.82.282 – Einspielen nur der Anwender, mit Sicherung.
- **Abteilungsgrenze Paket A (0.82.303, Branch abt-a, lokal):** Probelauf meldet Listen/Live-Verbindungen mit Zugangsweg; Schalter in Verwaltung → Security (Recht `system.admin_home_switch`, Migration 428, Kennwort nötig); Ersteinstellung „aus“, bestehende Installationen „report“. Folgepunkte der Liste „vor dem Einschalten“ bleiben.
- **Anlagen-Scan Teil C (0.82.309, Branch scan-c, lokal):** Widget „Scannen“ → `/a/<id>?scan=1` mit Auswahl Kommentar / Fertigmelden / Neu (`scan_widget.go`, `pdh-scan.js`, kurze Meldung `POST /a/{id}/report`); strenge Fertigmelde-Regel jetzt auch auf der Tafel (`workMoveOne`) und an `/api/v1/(faults|tickets)/{id}/(resolve|status)` (`permissionGate`); automatische Abmeldung (`/logout?auto=1`) hält ein gemerktes Gerät an statt es zu vergessen. Offen: App-Scan (`/api/app/v1/scan`) kennt `?scan=1` noch nicht, Browser-Abnahme der Karte in Fiori/Fluent hell/dunkel, IT-Assets zeigen die Auswahl nicht (nur Anlagen), ein angehaltenes Gerät wird nur durch Karte/SSO wieder angeschaltet (Kennwort-Anmeldung legt ein neues an).
- Seit 19.12.2026 gemergt: 0.82.283 D9b Ausfüllseite, 0.82.285 Netz-intern (Automatik „eigenes Netz innen“, UniFi/Omada-Übernahme),
  0.82.286 IP-Adressen des Servers bearbeiten (im Verbund nur am passiven Server, DHCP im Verbund gesperrt; **Abnahme nur am
  passiven Testserver**: echtes netplan/DHCP, Wecker-Rückfall, `arping`, Rollentausch/Update während eines Auftrags),
  0.82.287 D9b-Korrekturen (Migration 424), 0.82.288 Abteilungsgrenze des Administrators (`rights.admin_home` bleibt „nur melden“).
- **Folgepunkte vor dem Einschalten von `rights.admin_home` (Pflicht):** Inhaltsprüfung der Schnittstelle am endgültigen Ziel statt
  am Eingang; Leitstand, App und Export mit je einem erlaubten und einem fremden Datensatz testen; Live-Verbindungen (Chat,
  Explorer, HMI, Terminal-Ereignisse) werden nach dem Aufbau nicht neu geprüft; eigene Zeitbuchungen an fremden Anlagen sind in der
  Eigenansicht sichtbar (Festlegung nötig); Benutzerspeicherung mit Sitzungssperre statt gleicher Transaktion; weitere Stellen mit
  Recht „überall“ ohne Datensatz (Inventurkampagne-Empfänger, leere Auswahl, Einstellungsseiten); Kennwortfelder der
  Abteilungsformulare und Entsperr-Seite im Browser ansehen; Test-Fixture soll `auth_auto_nets` zurücksetzen.
- **Folgepunkte Server-IP:** Eigentümer-Reservierung der HA-Wartung (`pdh-ha maintenance` kennt nur an/aus, gleichzeitiger
  Rollentausch/Update/zweiter Auftrag am Partner nicht ausgeschlossen); harte Sperre der Bestätigung bei DNS-Fehler; vollständige
  netplan-Hierarchie (`/lib`, `/run`) in der Vorzustandskopie; Policy-Routing nur Hauptroutentabelle bei Netz-intern.
- **Folgepunkte Ausfüllformulare:** Browser-Regressionstest Unterschrift + verzögerter Autosave. (D9c, 0.82.289: erledigt –
  `formMayFile` folgt `apiAttachmentView`, Foto-Versuche zählen je Datei, Seiten-Rendering mit echten Vorlagen im Test
  `TestFormPagesRenderIntegration`.) Ablage/Versand bei Abgabe läuft über das Ereignis `form_submitted` im Auslöser-Modul
  (`forms_deliver.go`, Regeln unter Verwaltung → Protokolle → Trigger); Ziele Netzlaufwerk, Mail, Drucker – kein neues Recht.
- **Zeuge zieht nicht nach – Ursache gefunden (0.82.293):** Dem Bau-Rezept `deploy/ha-witness/Dockerfile` fehlte `COPY pkg/datakey`
  (`TestDockerfileCopiesAllPdhHaPackages` war rot); behoben, **noch nicht auf dem Zeugen geprüft** (Abnahme: nach dem Verbund-Update
  meldet der Zeuge die neue Version). Ältere Beobachtung (19.12.2026): `pdh-ha-witness-witness-1` meldet 0.82.267, obwohl beide Server auf 0.82.288 stehen; im Protokoll
  des Helfers `pdh-ha-witness-updater-1` stehen Aufbauten „Zeuge wird von … gebracht“ nur bis 10.12.2026, heute nur „Alter Stand
  39520b1d… wieder aufgebaut“ (10:34). Der Zeuge sieht beide Server und die Amtszeit stimmt (307) – Ursache des Stillstands des
  Helfers klären (Updater-Skript im Verbund-Update, Quelle des Soll-Commits).
- **Valkey (0.82.293 vollendet, bewusst ohne Verbraucher):** Leeren nach Wiederherstellung, Läufer-Namensraum (kopierte Datenbank teilt nichts), `/health` nur ein Wort; Begründung und Folgepunkte in `docs/superpowers/notes/2026-12-19-valkey-fertig.md`. Debian 13 (Valkey 8.1.1) belegt. Ältere Beschreibung (0.82.290): Entwurf `docs/superpowers/specs/2026-12-19-valkey-zwischenspeicher-design.md`. Gebaut:
  `internal/core/cache` (eigener RESP2-Client, zufällige Bereichs-Kennzeichen, 80 ms, Schutzschalter), Reiter „Zwischenspeicher“
  in den Server-Einstellungen, Installation als eigene Einheit `valkey-pdh` über den Update-Agenten (Unix-Socket, ACL), Feld
  `valkey` in `/health`. **Dauerregel: nie Berechtigungsentscheidungen im Cache** (Freigaben, Dateisicht, Netze – Codex hat die
  Vertrauensgrenze mehrfach beanstandet; Wächter `TestNoPermissionDecisionsInCache`). Verbraucher gibt es noch keine – Nutzung
  für unkritische Daten folgt. Abnahme offen: `apt-cache policy valkey-server` auf .14/.17/.202 (202 nur mit dem Anwender),
  Skript und Socket auf einem echten Ubuntu (Zugriff des Benutzers `pdh` erst nach PDH-Neustart), TLS-Gegenstelle, Browser.
  Folgepunkte: kopierte Datenbank mit derselben Installationskennung an einem gemeinsamen externen Valkey; Schutz von `/health`.
- Auf `main` seit 19.12.2026: 0.82.280 Rechte-Hierarchie (`rights.hierarchy`) und Abteilungssicht des Administrators
  (`rights.admin_home`) – **beide Schalter stehen auf „nur melden“**, wirken also noch nicht; Umschalten nur in der
  Datenbank nach Auswertung des Server-Protokolls („Rechte-Hierarchie: würde neu erlauben“, „Stammabteilung: würde nach
  dem Kennwort fragen“) und mit Freigabe des Anwenders; 0.82.281 Sicherheitspaket 8 (Skript-Regel mit Nonce nur melden,
  `security.csp_script_mode`); 0.82.282 D9a Ausfüllformulare (Modell und Editor, Art `form.fill`, Seite `/forms`).
- Als Nächstes: D9d (Terminal, Offline). D9c (Ablage und Versand bei Abgabe, 0.82.289) ist gemergt; Folgepunkte: Mischbetrieb alter
  Worker mit offenen Formularereignissen, Storno während des Versands, Symlinks im Netzlaufwerk.
- Entschieden 19.12.2026: Die Abteilungssicht des Administrators wird eine **echte Sicherheitsgrenze** (Folgepaket:
  Schnittstelle `/api/v1`, KI-Zugang, Schreibwege, Lager/Messmittel, Schutz der eigenen Stammabteilung); offene Punkte der
  Rechte-Hierarchie: Investitionen (K5), `printers.manage ⇒ printers.use` bestätigen (K7), Terminal-Rolle und
  `inventory.book ⇒ inventory.view` vor „an“ ansehen (K8), Last des Gates (K10), Teilpaket „Aufräumen“.

### Wartet auf den Anwender

1. **10.10.0.202 auf 0.82.279 bringen** (mit Sicherung). Vorher lesend prüfen: Rollen mit `terminal.slides.edit` nur in
   einer Abteilung; Relais ohne TLS mit Anmeldung; Loopback-Ziele von Webhooks/Druckern (gehen nicht mehr);
   `security.csp_mode`; `PDH_NEXTCLOUD_BASEURL`; relative Importpfade
   (`SELECT id,name,config->>'file_path',config->>'source_path' FROM import_export_connections WHERE coalesce(config->>'file_path',config->>'source_path','') !~ '^/';`);
   Rollen mit `hmi.manage`; SSO-Vormerkungen (Migration 410 löscht sie bei Einzelrecht `labels.design`); Einzelverbote von
   `protocols.send` (0.82.244 bildet es auf `forms.release` ab); Fremdprogramme an der Lager-Schnittstelle (brauchen ein
   Lager-Recht); `SHOW default_transaction_isolation;` (muss `read committed` sein); Zeiten: mehrere laufende
   (`SELECT count(*) FILTER (WHERE n > 1), count(*) FILTER (WHERE alt) FROM (SELECT user_id, count(*) n, bool_or(started_at < now() - interval '18 hours') alt FROM time_entries WHERE ended_at IS NULL GROUP BY user_id) x;`).
   Nach dem Update: Update-Agent einmal mit `sudo ./install-update-agent.sh` einrichten (`scripts/pdh-nachziehen.sh` hilft),
   `/usr/local/sbin/pdh-os-update` kommt von selbst (Version 3); nginx-WebSockets für Grafana-Live
   (`scripts/configure-pdh-nginx-websockets.sh`), `client_max_body_size 64m`, `osslsigncode` für den Bildschirmschoner;
   Tunnel-Zeile MQTT im Cloudflare-Tunnel; „Auf alle bisherigen Importe anwenden“ (erst Vorschau); alten KI-Schlüssel
   zurückziehen; Vorgabewert „Stillstand Geplant“ im Profil „Instandhaltung“ prüfen.
2. **`/uploads` auf „durchsetzen“ schalten** (Sicherheitspaket 7, Vorgabe „Nur melden“): einige Tage die Zähler auf
   Verwaltung → Security lesen (ohne Anmeldung, ohne Sicht, verwaist, nicht prüfbar); danach Cloudflare-Cache leeren, keine
   Cache-Regel für `/uploads`, in nginx kein eigenes `location /uploads`. Notbremse:
   `UPDATE app_settings SET value='off' WHERE key='security.uploads_mode';` (wirkt nach höchstens 10 s).
3. **Entscheidungen:**
   - Lösungsverlauf länger als die Fremdspalte: Vorschlag, die ältesten weglassen (bisher geht die neueste zuerst verloren).
   - Kommentar-Import: soll „Schreiben erlaubt“ an der Verbindung dafür entfallen?
   - Papierkorb am Ticket (`hx-delete="/tickets/{id}"` ohne Route): entfernen oder Löschen für `tickets.admin`?
   - Kennzeichen „Rüsten“ im Anlagenkopf ohne `setup.view` sichtbar lassen oder an das Recht binden?
   - Zeiterfassung: die Vorschläge F1–F5 (Entwurf Regelarbeitszeit 13.6) sind nicht beantwortet.
   - Vorgänge-Liste mit Detail (Entwurf `2026-11-26-vorgaenge-liste-detail-design.md`): Fragen A–C offen.
   - Projektmodus: unsichtbar oder Vermerk „Im Bau“? Wird B2 gebaut (Schalter sichtbar, Wartungspläne ruhen, Übergabe mit Grund)?
   - Veröffentlichung: Lizenzfragen, Markenprüfung „Pulse Data Hub“, private Domain in 29 Dateien.
4. **Nummern:** 0.90.0 vergibt nur der Anwender.

### Geplante Pakete (Reihenfolge)

1. Rechte-Hierarchie + Abteilungssicht des Administrators (0.82.280, im Bau; danach unabhängige Prüfung, Merge,
   Verbund-Update, Browserabnahme).
2. Ansichtsrechte mit Abteilungsebene (Entwurf bestätigt, baut auf 1 auf; Detailseiten der Vorgänge prüfen heute kein
   Ansichtsrecht).
3. D9 Ausfüllformulare (zuerst Kurzentwurf, Anwender bestätigt); D2-Rest (Wiederholbereiche, mehrere Seitenarten im Druck).
4. Sicherheitspaket 8: Word-/Excel-Vorschau bereinigen, `script-src` mit Nonce, Rest des Audits (Benutzerverwalter →
   Systembenutzer, `middleware.Auth` ohne Aktiv-Prüfung, Bearer-Weg von `/uploads` ohne Terminal-Sitzungsprüfung,
   Cache-Control im Modus „aus“, `http.ServeFile` in `InventoryScanFile`).
5. KI-Connector Teile 2–7 (Entwurf `2026-12-05-mcp-connector-schreiben-design.md`), Messenger (Telegram, dann WhatsApp),
   Bereichs-Dashboards in Grafana (Entwurf fehlt).
6. Weitere Ausbaustufen: Projektmodus B2, Meilensteine Paket 3, Zuständige Paket 2, Betriebsmittel Teil 2–4,
   Rückgabedatum Betriebsmittelausgabe, Anlagen-Stückliste, ESPPDH-Vorlagen für Messaufgaben, Rechtskataster
   (Wissen), Protokollierung Stufe 2–4, Messwert-Import, SSH im Verbund, Copilot schlägt Energie-Fassungen vor,
   Folien wie PowerPoint (0.90.x).

### Abnahmen an echten Systemen (zählen nach 0.90.0, kein Blocker)

SSO mit echtem Anbieter; SSH über das echte Cloudflare-Konto; Bildschirmschoner auf einem Windows-PC; Terminal am
Raspberry Pi (Kartenleser, Kamera, Tailscale, Bildschirmtastatur, Rückkehr nach 10 min); Zebra und DYMO; ESPPDH an einer
echten Platine (USB, dann Firmware übers Netz, Freigabe in UniFi); UniFi/Omada am echten Controller; Copilot mit
Anthropic-Schlüssel; Claude Desktop/Code am KI-Zugang; SQL Server mit `rowversion`; SFTP mit Schlüssel; Datennetz mit
Tailnet; TIA-Baustein in PLCSIM; SNMP an echten Geräten; Handscanner, Handy, Touch.

### Tests (bekannt rot oder wackelig)

- Rot: `TestUUIDv7Policy` (Zahlenfolge/`gen_random_uuid()` bei `energy_readings`, `sync_*` – Umstellen per Migration oder
  Ausnahme, Entscheidung offen), `TestDirTargetAtomic` (Windows), `TestTerminalDeviceLogin`.
- Zwischen 0 und 1 Uhr (Ortstag gegen UTC-Tag): `TestConstructionLists`, `TestConstructionNotifyObligationsOnce`,
  `TestProtocolTimeSightAndRulesIntegration`, `TestProtocolSourceGoneIntegration`, `TestVorgaengeWartenBehaeltZuweisung`,
  `TestWaitQueriesAndCalendarMove`.
- Im vollen Lauf ab und zu rot, einzeln grün: `TestITNetRecipientsFallback`, `TestBuildKeepsLastThreeAndDeleteRemoves`,
  `TestWatchGrace`, `TestAlarmRecipients`, `TestStaticIPResume`, `TestStaticIPNetplanHangs`,
  `TestMirrorTrashEmptyFromPeer`, `TestPeopleTreeSightIntegration` (nur mit vielen Restbenutzern).
- Vorbereitung: Integrationstests laufen mit `-tags integration`, web-Integration mit `-timeout 45m`, auf **frischer**
  Datenbank (Dokumentenmodul-Tests setzen Trigger-Funktionen zurück); Skripttests nur in Git Bash; übrige Pakete mit `-p 1`.

### Dauerregeln aus den Paketen (gelten weiter)

- **Migrationen:** nie ändern oder löschen (Ausnahme: wirklich nie gelaufen); jede neue vor dem Merge zweimal
  hintereinander gegen eine echte frische Postgres (Docker, zufälliger Port, danach entfernen) laufen lassen, nicht nur
  `TestMigrationsFrozen`. Nummern vor dem Merge gegen `origin/main` prüfen (Umnummerieren ist üblich).
- **Schnittstelle:** ein schreibender Weg unter `/api/v1` braucht eine Regel in `gateRules` oder einen begründeten Eintrag in
  `apiV1OpenWrites`, sonst 404 (`TestAPIV1WritesAreGuarded`); lesende Wege ebenso (`apiV1OpenReads`,
  `TestAPIV1ReadsAreGuarded`). Schreibende Aufrufe brauchen einen eindeutigen Pfad.
- **Fehlertexte für die Anzeige:** immer über `database.UserError` (`errText`, `plainErr`, `response.Fail`); nie
  Datenbanktexte an Anwender.
- **Zeiten:** nur über `internal/core/timecheck` (`Writer`) schreiben (Wächter `TestTimeEntriesSingleWriter`); Sperrreihenfolge
  Plan → Auftrag → Person → Zeilen.
- **Material:** Bewegungen sind unveränderlich; Tests räumen nur über `testdb.PurgeStock`/`testdb.ExecFrozen` auf. Buchen nur
  über `inventory.BookBatch`/`BookInTx`.
- **Symbole:** ein Symbol je Vorgangsart aus `recordIcon`/`kindIcon` (Wächter `TestNoFixedKindSymbolsInSources`).
- **Rahmen:** jede Seite gehört zu genau einer Vorlage (`pageTemplateDefs`, `TestEveryPageExactlyOneTemplate`); Seiten mit
  Detail-/Druck-/Buchungsroute im Register (`TestDetailPrintRoutesRegistered`); Assistenten „Neu anlegen“ und „Fertigstellen“
  nie entfernen (`TestFrameHasWizards`); klassischer Rahmen unverändert (Goldens, `TestClassicTopbarUnchanged`).
- **Rechte:** Prüfung nach `hasPermRec`; Sicht auf Anlagen im Bau über `constructionSees`/`sightSQL`; neue Rechte in
  `internal/core/rbac` einordnen (ab 0.82.280 in `hierarchy.go`).
- **Docker Desktop** startet nach einem Neustart des Windows-Rechners nicht von selbst – ohne ihn fehlen der Zeuge und die
  Labor-Datenbank für die Tests. Lastprüfung gegen den Testverbund nur mit `export PDH_LAST_PRODUCTION=10.10.0.202`.
- **Hauptordner sauber halten:** Agenten schreiben nur in ihren Worktree (`D:\pdh-*`); vor jedem Merge `git status` im
  Hauptordner. Stördateien (leere `model.go` o. Ä.) entfernen; `scripts/import-local-ai-skills.ps1` ist eine fremde Datei.
- **Prüfkonto** `abnahme-abgleich` nach jeder Abnahme sperren (`password_hash='!gesperrt'`, `active=false`) und an beiden
  Servern nachprüfen; Nextcloud-Testkonten `zz-*` mit `occ user:delete` entfernen (Reste `zz-b1-fremd`, `zz-tz1`, `zz-tz2`
  sind alt und können weg).

## Sprache

Antworten, Handbuch, Änderungsprotokoll, Commit-Nachrichten und
Pull-Request-Texte auf **Deutsch**, für Anwender im Betrieb verständlich.
