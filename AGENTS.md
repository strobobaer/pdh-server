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

### Offene Punkte (Stand 08.12.2026, 0.82.129 auf main, 0.82.130 auf Branch feature/betriebsmittel)

1. **Netz-Abgleich im Browser mit zwei Quellen:** 0.80.25 ist auf `main`
   und dem Testverbund; die Vorschlagsliste mit zwei eingeschalteten
   Quellen ist nur automatisch getestet (auf dem Testverbund sind alle
   Quellen aus).
2. **0.81.0 Rüstzeit in „Neu anlegen“ und 0.81.1 Tagesgrenzen/Zeitumstellung**
   – auf `main` und dem Testverbund (mit 0.81.4 eingespielt). Offen:
   Browserprüfung (Assistent mit Kachel Rüstzeit, Wartung „heute fällig“
   nicht überfällig, Sicherungs-Formular mit 03:00).
3. **0.81.2 Terminal-Paket** (Kiosk-Terminals, Anlagenterminal, Kopplung,
   Kartensitzung, Anmeldung ohne Karte) – auf `main`, Migrationen
   169–176 (vorher 155–162 auf den Branches `feat/kiosk-terminal`,
   `feat/anlagenterminal`, `feat/kartensitzung`, `feat/terminal-kopplung`;
   diese Branches nicht mehr mergen). Neu: `migrations/checksums.txt` –
   neue Migrationen mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database
   -run TestMigrationsFrozen` eintragen. Auf dem Testverbund (mit 0.81.4
   eingespielt). Offen: Browserprüfung, Abnahme am Raspberry Pi mit Kartenleser.
4. **0.81.3 SFTP mit Schlüssel** (Efficio-Export) und **0.81.4 Seite
   „Netzwerk“** (VLANs und WLANs, Migrationen 177 und 178, Rechte
   `system.network` und `system.network_admin`) – auf `main` und dem
   Testverbund, im Browser geprüft (18.11.2026).
5. **0.81.5 Fingerabdruck bricht um, Netzwerk-Kennungen** (Efficio-Export
   auf schmalen Bildschirmen; neue Kennungen mit `pdh_uuid_v7()`,
   Migration 178) – auf `main` und dem Testverbund (18.11.2026).
6. **ESPPDH Paket 1 = Version 0.82.0** (vom Anwender festgelegt): auf `main`
   (19.11.2026; Migrationen 179 bis 181, Rechte `esppdh.view`, `esppdh.edit`,
   `esppdh.admin`; Entwurf `docs/superpowers/specs/2026-11-18-esppdh-design.md`,
   Plan `docs/superpowers/plans/2026-11-18-esppdh-paket1.md`). **0.82.0 bis
   0.82.10 sind auf dem Testverbund** (zuletzt 21.11.2026, Verbund-Update auf
   `72a0e3e`; beide Server 0.82.10, Migrationen 179–185 da, aktiv
   jetzt `pdh` 10.10.0.14). Offen: am Testverbund auf der Seite „Netzwerk“ den
   Haken „Für ESPPDH-Geräte nutzbar“ am Geräte-WLAN setzen, auf beiden Servern
   die Umgebung einrichten, ein Gerät bauen, die Rollen umschalten, die
   Firmware am zweiten Server herunterladen und im Browser prüfen. Paket 2 und
   3 sind nicht begonnen. Geparkt aus der Schlussprüfung: Bau ohne
   `ionice`/Speicherschutz (am Testverbund beobachten), eigener Benutzer für
   den Bau, gekürzter Gerätename bei Kennungen über 24 Zeichen, gespeicherte
   Statusnachricht bleibt nach dem Löschen eines Geräts am Broker.
   **0.82.1: ESPHome hält sich selbst aktuell** – Entwurf
   `docs/superpowers/specs/2026-11-19-esphome-aktuell-design.md`, Plan
   `docs/superpowers/plans/2026-11-19-esphome-aktuell.md` (vom Anwender am
   19.11.2026 freigegeben). Auf `main` (19.11.2026, Merge `ad75fb0`; keine
   Migration, kein neues Recht); auf dem Testverbund. Offen am Testverbund
   (zusammen mit 0.82.0): Umgebung einrichten, „Jetzt
   prüfen“ auf beiden Servern, „Zurück zur vorigen Version“ am Spiegel, eine
   Probe während `systemctl restart pdh`, Reiter „ESPPDH“ im Browser in Fiori
   und Fluent, hell/dunkel, 320–1366 px. Geparkt: Hinweis am Gerät bleibt alt,
   wenn der Schalter aus ist und ein PDH-Update die Grundumgebung anhebt;
   PlatformIO-Zwischenspeicher wächst mit verworfenen Versionen (beobachten);
   Uhrzeit der täglichen Prüfung liegt 24 h nach der letzten (kann in die
   Schicht fallen).
   **Danach 0.82.2: Sortieren in Historie, Maßnahmen und Kommentaren** –
   Entwurf `docs/superpowers/specs/2026-11-19-sortierung-design.md` am
   19.11.2026 freigegeben (vier Festlegungen dort), Plan
   `docs/superpowers/plans/2026-11-19-sortierung.md` (8 Aufgaben, Migration
   182, Branch `feature/sortierung` ab `main` mit 0.82.1). Der Plan behebt
   zwei Lücken im Bestand mit: Löschen einer Maßnahme prüft den Datensatz
   nicht; Historie von Projekt, KVP, Anlage und Lagerort ist ohne
   Ansichtsrecht abrufbar. Auf `main` (19.11.2026, Merge `1cfbe6e`;
   Migration 182, kein neues Recht); auf dem Testverbund, im Browser
   geprüft (19.11.2026: Störung, Ticket, KVP, Anlage, zwei Protokolle,
   Netzwerk, ESPPDH; Fiori/Fluent, hell/dunkel, 320–1366 px; kein
   Überlauf, keine Konsolenfehler; „Weitere laden“ mangels langer Historie
   nicht gesehen). Kosmetische Befunde, mit 0.82.3 behoben: Fiori-Knopf
   mit 2 px Unterrand; KVP-Karte „Do“ bricht die Leiste auf 2–3 Zeilen um;
   Einzelzeile direkt unter einer aufgeklappten Gruppe ohne Abstand;
   Server-Protokoll: Feld „Stufe“ überlappt „bis“ (vermutlich Bestand).
   Auswahlfeld am Handy volle Breite – passt. Testdaten: Ticket und
   KVP-Idee gelöscht; Störung „Abnahme Sortierung Störung“
   (`01a1f566-b4d2-783f-b0f7-e6e42ee3deae`) ist noch da – Störungen haben
   keine Löschfunktion; löschen nur per Datenbank mit Freigabe.
   Geparkt aus der Schlussprüfung (klein): Test zur gemischten Gruppe in der
   Anlagen-Historie greift den Fehlerfall nicht; Hinweis „neueste N“ fehlt,
   wenn der Abteilungsfilter alle geladenen Zeilen entfernt, und liest sich
   mit der Anzahl widersprüchlich; Namen nur aus Satzzeichen sortieren bei
   „Nach Person“ nach vorn; Umlaute sortieren in Listen aus der Datenbank
   anders als in Listen aus dem Programm; Gruppen laden alle Einzeleinträge
   (bis 5000) mit; Gruppentitel der Historie nur deutsch.
   **Nächste Pakete (Entscheidungen des Anwenders vom 19.11.2026):**
   (a) **0.82.3 Rechte:** eigenes Ansichtsrecht für Projekte und für KVP
   (ja); Historie von Aufgaben und Wartungsaufträgen sieht jeder, der den
   Vorgang öffnen kann (ja). Branch `feature/rechte-projekte-kvp`. Entwurf
   `docs/superpowers/specs/2026-11-19-rechte-projekte-kvp-design.md` (mit
   zwei Sicherheitspunkten: Leitstand-Kalender für Gäste, Ordnerlisten unter
   `/uploads/`) – am 19.11.2026 freigegeben („Passt“). Gebaut auf dem Branch
   `feature/rechte-projekte-kvp` (Migration 183, Rechte `projects.view`,
   `kvp.view`). Auf `main` (20.11.2026, Merge `9ee7ac8`) und dem
   Testverbund (Verbund-Update auf `f64c940`; Migration 183, beide Rechte
   bei allen 6 Rollen). Am Testverbund geprüft (20.11.2026): Leitstand-
   Kalender als Gast mit veränderter Adresse liefert dasselbe wie ohne;
   `GET /uploads/` → 404; Rolle ohne die neuen Rechte (Betrachter ohne
   `projects.view`/`kvp.view`, fremdes Projekt und fremder Vorschlag):
   Menü ohne „Projekte“, Liste „Meine Projekte“ ohne das fremde Projekt,
   KVP nur „Meine Vorschläge“ und „Regeln & Vorlagen“ mit „Idee
   einreichen“, Detailseiten und KVP-Druck 403; Fiori/Fluent, hell/dunkel,
   320–1366 px ohne Überlauf. Testdaten und Testrolle entfernt. Der
   Kleinpunkt „Neues Projekt“ ohne `projects.edit` ist mit 0.82.9 behoben.
   Geparkt:
   Copilot-Suche über alle Vorgangsarten scheitert an einem Feld der
   Störungen (Bestand); Partner-Auswahl zeigt höchstens 500 Vorgänge vor dem
   Rechtefilter; KVP-Kennzahlen für Rollen mit Recht nur in einer Abteilung
   ausgeblendet (Erweiterung möglich); Kalender-Personenzeilen lassen
   Vorgänge von Personen außerhalb der Leitstand-Abteilung weg (Bestand);
   `recordDepartments` und `deptScopeFor` geben bei Datenbankfehlern „keine
   Einschränkung“ zurück (Bestand; betrifft Bearbeiten-Rechte im Gate und die
   Abteilungssperre); Benutzer, deren Rolle gelöscht wurde, sehen nach 0.82.3
   nur noch eigene Projekte/Vorschläge – vor dem Einspielen prüfen (am
   Testverbund geprüft: keiner). Aus der Schlussprüfung geparkt: Schreibt
   jemand mit abgelaufener Anmeldung über eine gesperrte Route, kommt eine
   Textmeldung „Bitte neu anmelden“ statt der Weiterleitung (sperrend lassen,
   nur das Aussehen wie `authMiddleware`); `webActor` prüft die bei Wartung
   zurückgezogenen Sitzungen nicht (Bestand); Pfad-Aufteilung auf `/api/v1/`
   enger fassen; `middleware.Auth` prüft nicht, ob der Benutzer noch aktiv
   ist – Schlüssel deaktivierter Benutzer gelten an Schnittstellen-Wegen ohne
   Rechte-Regel bis zum Ablauf (Bestand, Systembenutzer 10 Jahre).
   Vorschlag für später: Anhänge nur mit Anmeldung.
   (b) **0.82.4 Seite „Netzwerk“:** Netze und WLANs aus UniFi und Omada
   vorschlagen, der Anwender bestätigt nur noch; WLAN-Kennwörter werden mit
   übernommen (ja, Handeingabe als Rückfall); Karte „Dieser Server“ mit
   Adresse, Gateway, DNS, fest/automatisch, „Jetzige Adresse fest einstellen“
   und DNS ändern (Stufe 1 reicht, ja). Eine andere Adresse vergeben (Stufe 2)
   ist kein Auftrag. Entwurf
   `docs/superpowers/specs/2026-11-19-netzwerk-vorschlaege-server-design.md`
   – am 19.11.2026 freigegeben („Passt“). Gebaut auf dem Branch
   `feature/netzwerk-vorschlaege` (auf 0.82.3; Migration 184, kein neues
   Recht; pdh-ha meldet `net` und `maint_seq`; Schlussprüfung mit Fix-Welle
   am 20.11.2026 erledigt). Auf `main` (20.11.2026, Merge `f64c940`) und
   dem Testverbund (Migration 184, `net` beider Server und `maint_seq` im
   Status). Am Testverbund geprüft (20.11.2026): Karte beider Server in
   Fiori/Fluent, hell/dunkel, 320–1366 px ohne Überlauf und
   Konsolenfehler; „DNS ändern“ am Spiegel (gleiche Werte, netplan mit
   `00-installer-config.yaml` + `90-pdh-static.yaml`) angewendet nach 3 s,
   bestätigt, keine Ausfälle, keine Wartung am Spiegel; ohne Bestätigung
   nach 2 Minuten zurückgestellt (Dateien wie vorher, Karte meldet es);
   am aktiven Server über die eigene Adresse: Wartung an/aus
   (`maint_seq` 25 → 26 → 27), gemeinsame Adresse rund 2 s weg (IPv4 und
   IPv6 danach wieder da). Der Kleinpunkt „schnelles Bestätigen, bevor die
   gemeinsame Adresse zurück ist“ ist mit 0.82.9 behoben.
   Offen: Vorschläge mit
   echtem UniFi/Omada (Kennwort im Klartext?, Feldnamen, Versionen) – am
   Testverbund sind die Quellen aus. Geparkt: Gemeinsamer Wartungszähler:
   gleichzeitige Änderungen an beiden Servern (später `if_seq` in
   `POST /v1/maintenance`); Konsolen-Dialog nimmt keine Sperre und löscht beim
   Zurücksetzen eine vorher vorhandene cloud-init-Datei (Bestand); WPA2 mit
   mehreren Schlüsseln (UniFi `presharedKeys`) und Omada-PPSK werden nicht
   übernommen; scheitert bei UniFi die Einzelabfrage eines WLANs, gilt
   „versteckt“ als „nein“ (Angleichen könnte den Haken entfernen – „unbekannt“
   wäre richtig); gleiche SSID auf zwei VLANs (zweite wird NEU, Übernehmen
   scheitert sauber); fehlendes `totalCount` bei UniFi liest nur Seite 1;
   netplan-Zusammenführung mit einer festen Adresse in einer anderen Datei
   (`00-installer-config`/`50-cloud-init`) nur am echten System prüfbar – vor
   dem Einsatz auf 10.10.0.202 `/etc/netplan` nur lesend ansehen;
   Bestätigen-Frist 30 s kürzer als der schlimmste Fall des Skripts (Web liest
   neu).
   (c) **0.82.5 Netzlaufwerk-Test und Zeuge** – auf `main` (20.11.2026,
   Merge `7388415`) und dem Testverbund (beide Server und Zeuge 0.82.5; der
   Zeuge zog selbst nach und sieht beide Server): „Testen“ nennt den echten Grund,
   wenn PDH nicht schreiben kann; Bau-Rezept des Zeugen kopiert
   `internal/hostnet` (seit 0.82.4 scheiterte der Bau, der Helfer setzte den
   Zeugen auf 0.82.2 zurück; `TestDockerfileCopiesAllPdhHaPackages`);
   SMB-Laufwerke gehören dem Benutzer der Einheit `pdh` (`User=`/`Group=`
   per `systemctl show`, Rückfall Benutzer „pdh“, sonst 10001, nie root;
   `PDH_MOUNT_UID` hat Vorrang; **0.82.6**: eine gesetzte `PDH_MOUNT_GID`
   gilt auch dann – auf `main`, Merge `bd22fe9`, und dem Testverbund, Zeuge
   selbst nachgezogen). Anlass: Meldung „pdhnas: erreichbar, aber
   PDH darf nicht schreiben“ – am Testverbund schreibt PDH auf „pdhnas“
   (`//10.10.0.202/pdh-nas`) einwandfrei; vermutet auf 10.10.0.202: Dienst
   läuft dort nicht als „pdh“ (prüft der Anwender selbst nur lesend; nach
   dem Einspielen dort das Laufwerk öffnen und „Speichern“ – nicht „Trennen“,
   das schaltet „automatisch einbinden“ aus). **Am 20.11.2026 auf 202
   bestätigt:** `User=michael`, Laufwerk `uid=10001,gid=10001`. **0.82.7**:
   Hinweis in Handbuch und CHANGELOG berichtigt – auf `main` (Merge
   `5154bda`) und dem Testverbund. Auf 10.10.0.202 erledigt (20.11.2026,
   vom Anwender): „pdhnas“ ist verbunden – Punkt abgeschlossen.
   (d) **0.82.8 Einstellungsdatei** – auf `main` (Merge `b303fd4`) und dem
   Testverbund: Seite „Server-Einstellungen“ nennt, warum die Einstellungsdatei
   nicht beschreibbar ist (Besitzer und Dienstbenutzer, auch der Ordner für
   `<datei>.tmp`), samt Befehl, und warnt bei Rechten über 600
   (`internal/web/envfile_check.go`). Anlass: auf 10.10.0.202 gehörte
   `/home/michael/pdh/.env` seit 15.11.2026 04:09 `root:root` mit 644 (vom
   Anwender am 20.11.2026 auf `michael:michael` 600 gestellt); kein Skript im
   Repository legt die Datei so an – vermutlich von Hand als root neu
   geschrieben. Die beiden Meldungen sind nur im Seitentest gesehen (am
   Testverbund ist die Datei in Ordnung, sie erscheinen dort nicht).
   (e) **0.82.9 Reste** – Branch `fix/reste-0829`: Tagesgrenzen mit reinem
   Datum über `localDate` (heutiger Ortstag als Mitternacht UTC, wie pgx
   DATE liefert), Startseiten-Liste über `localDayStart`, Wächter
   `TestNoUTCDayTruncate`; „Neues Projekt“ nur mit `projects.edit`
   (`mayCreateProject` = Rechte-Regel), Migration 185 benennt das Recht in
   „Projekte bearbeiten“ um; „Einstellung behalten“ am aktiven Server erst,
   wenn die gemeinsame Adresse zurück ist (`VIPMissing`, auch im Handler).
   Auf `main` (21.11.2026, Merge `d244bc4`) und dem Testverbund. Am
   Testverbund geprüft (21.11.2026): als Administrator Knopf und Formular
   „Neues Projekt“ da, Recht heißt unter „Rollen & Rechte“ „Projekte
   bearbeiten“; mit einer Rolle ohne `projects.edit` fehlen Knopf und
   Formular; Startseite, Schulungen, Rahmenverträge, Bestellungen,
   Netzwerk und Handbuch in Fiori/Fluent, hell/dunkel, 320–1366 px ohne
   Überlauf und Konsolenfehler; „DNS-Server ändern“ am aktiven Server
   (gleiche Werte): Hinweis „Die gemeinsame Adresse … ist noch nicht
   zurück“ rund 4,5 s, danach erst „Einstellung behalten“, bestätigt,
   Wartung wieder aus. Testrolle entfernt, Prüfkonto gesperrt. Nicht im
   Browser gesehen: Tagesgrenzen zwischen 0 und 1 Uhr (nur automatisch
   getestet). 10.10.0.202 hat der Anwender am 21.11.2026 um 07:20 selbst
   über „Update installieren“ auf 0.82.9 gebracht (`d244bc4`,
   `migrations_ok`; „Sicherung vor Update ausgelassen – Rückfallkopie
   vorhanden“, also Sicherung durch den Update-Agenten).
   Geparkt (Tests, klein): Laufen alle Pakete gleichzeitig gegen die
   Labor-Datenbank, kann ein Test ein Gerät `w-test-…` auf den
   Lasttest-Benutzer `last01` buchen; dann scheitert
   `TestSetupAndCleanupLab` am Aufräumen (einzeln grün; Reste mit
   `go run ./deploy/lab/last -dsn "$PDH_TEST_DSN" -cleanup` entfernen).
   (f) **0.82.10 Bestellliste** – Branch `fix/lagerbestand-widget`: Das
   Startseiten-Widget `list_stock` fragte noch `spare_parts.storage_location`
   ab (seit Migration 027 `storage_location_legacy`) und scheiterte überall;
   Lagerort jetzt aus `spare_part_stock` mit Pfad (`storagePaths`). Gefunden
   im Server-Protokoll von 10.10.0.202 (14× in 3 Tagen). Auf `main`
   (21.11.2026, Merge `72a0e3e`) und dem Testverbund; im Browser geprüft
   (Katalog „Bestellliste“ hinzufügen ohne Speichern, Testteil mit Pfad
   „Lager › Fach 7“ und rot; Fiori/Fluent, hell/dunkel, 320–1366 px, am
   Handy Pfad mit „…“ gekürzt; keine Konsolenfehler, keine Widget-Warnung
   im Protokoll; Testdaten entfernt, Prüfkonto gesperrt). Offen: 202 per
   „Update installieren“ (Anwender). Weitere Befunde dort
   (21.11.2026, nur gelesen), nicht behoben: MQTT-Wertübernahme will bei
   jedem Start einen Broker auf `127.0.0.1:1883`, der nicht läuft (PDH-Broker
   lauscht auf 1888 – Einstellung der Verbindung, Anwender); Grafana-Live
   `/grafana/api/live/ws` antwortet 400 (nginx ohne WebSocket-Weiterleitung,
   vgl. `scripts/configure-pdh-nginx-websockets.sh`); Leitstand meldet
   abgebrochene Anfragen (`context canceled`) als ERR und 500 (nur
   Protokoll-Lärm). SSH an 202 geht als `michael` ohne `sudo -n`
   (Kennwort nötig); Datenbank dort von hier nicht lesbar.
7. **0.81.6 Nummern ab 10000** (Rüstzeit, KVP, Bestellung und Partner waren auf
   vier Stellen abgeschnitten) – mit 0.82.0 auf `main`; der lokale Branch
   `fix/ruestzeit-nummer` ist damit erledigt.
8. **Tagesgrenzen aufräumen:** erledigt mit 0.82.9 (siehe 6 (e)).
9. **Efficio klein:** FTPS ist ungetestet. (Abbruch der Zustellung nach dem
   ersten Fehler ist Absicht – Reihenfolge der Dateien; kein offener Punkt.)
10. **MQTT klein:** Bei älterem Update-Agenten versucht der tägliche Lauf
    die nginx-Seite jeden Tag neu (harmlos).
11. **Abnahmen durch den Anwender:** SNMP an echten Geräten, Omada an
    echtem Controller, TIA-Baustein in PLCSIM, Datennetz mit echtem Tailnet,
    SFTP mit Schlüssel an einem echten Server; ESPPDH an echter Hardware
    (USB-Flash auf einer echten Platine, ein echter Sensor je Baustein, Gerät
    im eigenen VLAN).
12. **Zeitzone im Docker-Testsystem** (Vorschlag, kein Auftrag): Container
    laufen in UTC, Produktion (systemd) in Europe/Berlin. Umstellung nur als
    Paket: `TZ` für app und updater in `compose.yaml`, `time/tzdata` in
    `cmd/server` und `cmd/update-agent`, Postgres-Sitzungszone über pgx
    `RuntimeParams["timezone"]`; nie nur `TZ` an der App, kein `PGTZ`.
13. **Internet-Abhängigkeit der Oberfläche (klein):** Mit 0.82.57 (Branch
    `feature/seitenaufbau`, noch nicht auf `main`) sind htmx, Sortable,
    Gantt, Chart.js, Excel-/Word-Vorschau und alle Schriften der Darstellung
    mitgeliefert (`web/static/vendor/`, `/vendor/<Version>/…`; Wächter
    `TestNoExternalAssets`). Offen bleibt die Content-Security-Policy.
14. **UUID-Regel (klein):** `go test -tags integration ./pkg/database -run
    TestUUIDv7Policy` schlägt auf `main` fehl für `energy_readings`,
    `energy_export_runs`, `datanet_events`, `sync_outbox` (Zahlenfolge) und
    `sync_profiles`, `sync_field_maps`, `sync_links`, `sync_runs`
    (`gen_random_uuid()`). Die ESPPDH-Tabellen halten die Regel ein.
    Umstellen per Migration oder in die Ausnahmen des Tests aufnehmen –
    Entscheidung offen.
15. **Zurückgestellt (kein Auftrag):** Abteilungsfeinheiten Rüstzeiten,
    Datennetz Paket 2/3, Buchungssystem/Lizenzen.
16. **ESPPDH: alle Sensoren, Webserver, Werte an Anlage und Terminal,
    Handshake, Plausibilität** (Wünsche des Anwenders vom 21.11.2026) –
    Entwurf `docs/superpowers/specs/2026-11-21-esppdh-sensoren-webserver-design.md`
    auf Branch `feature/esppdh-sensoren`, **Teil 1 und 2 freigegeben
    (21.11.2026)**, Handshake auf der Anlagen-Schnellübersicht. Drei
    Teile: 0.82.11 Webserver v3 (ohne Durchreiche – Anmelde-Cookie
    `pdh_token` ist im Browser lesbar), Adressmeldung, Reiter „ESPPDH“,
    Sensorwerte am Anlagenterminal (neues Recht `esppdh.values`),
    Handshake-Zähler überall; danach Sensorkatalog aus ESPHome (Ansatz C,
    nicht mehr 0.82.12 – die Nummer ging an Lizenz und Name, siehe 18);
    danach Plausibilität mit Betriebszeiten der Anlage – noch zu besprechen
    (Quelle der Betriebszeiten, „Minimal- und Maximalzeit“). Bauplan Teil 1:
    `docs/superpowers/plans/2026-11-21-esppdh-teil1.md` (8 Aufgaben,
    Migration 186; Werte-Speicher im Broker statt eigenem Abo, weil
    `reconcileMqttConsumer` alle Abos löscht). **Teil 1 (0.82.11) auf
    `main`** (21.11.2026, Merge `be6f57c`) und dem Testverbund, im Browser
    geprüft (20 Ansichten: Reiter „ESPPDH“, Terminal mit und ohne Karte,
    Schnellübersicht; Fiori/Fluent, hell/dunkel). 14 kleine Befunde der
    Schlussprüfung stehen im Ledger `.superpowers/sdd/2026-11-21-esppdh-teil1/`.
    Wichtig: `web_server` braucht `ota: false` – ESPHome lädt sonst über
    `captive_portal` von selbst `ota.web_server` (mit `esphome config`
    2026.10.2 per Docker geprüft). Terminal-Tests laufen mit
    `-tags integration`. Offen: Soll der Kasten einer Unteranlage auf der
    Schnellübersicht gelb werden, wenn ihr Handshake steht? (Anwender);
    Bestand: Karte bei 320 px, Reiterleiste, Punkt in Fiori bei 768 px;
    echte Platine (Anwender). Danach Teil 2.
17. **Eigenes Projekt: ESPPDH-Vorlagen für Messaufgaben** (Wunsch des
    Anwenders vom 21.11.2026, vom Anwender ausdrücklich als separates
    Projekt eingeordnet, noch nicht begonnen): eigene Vorlagen „mit Hilfe“
    erstellen, z. B. Plattenstärke mit zwei Abstandssensoren (Eingabe
    Sollstärke und Toleranz, Kalibrierfunktion, Inbetriebnahmeanleitung mit
    Piktogrammen) oder Längenmessung. Entschieden (21.11.2026, „B“):
    Vorlagen-Editor in ESPPDH, der Copilot im PDH schlägt Sensoren,
    Rechnung und Anleitung vor, der Anwender bestätigt – ohne Update.
    Offen: wer Vorlagen anlegen darf; Vorschlag: Gerät misst, das PDH rechnet und bewertet (kein
    `lambda` auf dem Gerät). Baut auf 16 (Teil 1 und 2) auf.
18. **0.82.12 Lizenz und Name** (Entscheidungen des Anwenders vom
    21.11.2026: „lizenz A“, „pdh pulse data hub“, „Ip Adressen Xx en“):
    AGPL-3.0-or-later mit Ausnahme für erzeugte Ausgaben
    (`LICENSE-EXCEPTION.md`), Lizenzen der Fremdbestandteile in
    `THIRD_PARTY_LICENSES.md`; Name „PDH – Pulse Data Hub“ (Kurzname „PDH“
    in der Kopfleiste bleibt); interne Adressen in allen Dateien außer
    dieser durch Beispieladressen ersetzt (`10.10.0.x` → `192.0.2.x`,
    IPv6-Präfix → `2001:db8::`, `/home/michael` → `/home/pdh`). Hier in
    AGENTS.md bleiben die echten Adressen. **Lastprüfung:** vor Läufen
    gegen den Testverbund `export PDH_LAST_PRODUCTION=10.10.0.202` setzen –
    ohne die Angabe lässt `deploy/lab/last` nur Ziele auf diesem Rechner zu,
    eine Angabe, die keine IP-Adresse ist, stoppt den Lauf, Rechnernamen
    werden aufgelöst. **Auf `main`** (21.11.2026, Merge `0cb3b6e`, Sperre
    `2523579`) und dem Testverbund (beide Server und Zeuge 0.82.12, aktiv
    jetzt `pdh` 10.10.0.14, Spiegelung läuft, Anmeldeseite zeigt „PDH –
    Pulse Data Hub“).
    Offen vor einer Veröffentlichung: private Domain in 29 Dateien (u. a.
    Nextcloud-App), Name/Benutzer in Tests, Handbuch-Skizze und
    `tiamqtt/testdata/Daten.db`, VLAN-Beispiele `10.10.x.0/24` (echte
    Netze?), Git-Verlauf (ZIPs), AGENTS.md und `docs/superpowers`; vier
    Lizenzfragen (englischer Text maßgeblich, Link „Quellcode“ in der
    Oberfläche, `go-modules-licenses.txt` behalten, Test für die
    Vollständigkeit von `THIRD_PARTY_LICENSES.md`); Markenprüfung
    „Pulse Data Hub“ angeboten.
19. **Firmenstammdaten = 0.82.21, Korrektur 0.82.22** (0.82.21 legte nach dem Öffnen des Reiters „Firma“ alle Seiten mit 500 lahm – `h.tmpl` direkt ausgeführt; Wächter `TestNoDirectSharedTemplateExecute`) (Wunsch des Anwenders vom 21.11.2026; 0.82.16 und 0.82.18 gingen an andere Pakete, zuletzt die PDH-App):
    Fenster am obersten Knoten der Infrastruktur; die Daten gelten
    unternehmensweit im Mail- und Postverkehr, der angemeldete Benutzer ist
    Ansprechpartner. Entschieden: „A jetzt, B danach“ (A: alle Mails mit
    Absendername und Fußzeile samt Pflichtangaben, Briefkopf in Druck und
    Wartungsprotokoll, {Firma} der M365-Signaturen; B: Bestellung als PDF an
    den Lieferanten als eigenes Paket); Variante 1: eine Firma, Werke werden
    untergeordnet (eigene Angaben eines Werks später mit B am Werk-Knoten).
    M365: {Firma} bleibt `%%Company%%` („B“), neue Platzhalter als fester
    Text. Entwurf `docs/superpowers/specs/2026-11-21-firmenstammdaten-design.md`,
    Plan `docs/superpowers/plans/2026-11-21-firmenstammdaten.md` (beide vom
    Anwender bestätigt), gebaut auf `feature/firmenstammdaten` (Migration 193,
    Recht `company.edit`, lokal; Schlussprüfung mit Fix-Welle erledigt). Offen: Freigabe Push/Merge,
    Verbund-Update, Browserprüfung (Reiter, Druckkopf, Mail-Fußzeile,
    Wartungsprotokoll, M365-Seite). Danach Paket B (Bestellung als PDF). Befund: mehrere oberste Knoten
    möglich, kein Typ „Unternehmen“, keine eigenen Adress-, Steuer- oder
    Bankdaten; Firmenname liegt doppelt (`branding.app_name`,
    `m365_company_name`).
20. **0.82.15 MQTT-Name sicher einrichten** – Anlass: Störung auf 10.10.0.202
    am 21.11.2026 12:36 (nach Port-Änderung und Name `mqtt.strobl-home.net`:
    MQTT-Seite des Agenten mit `listen [::]:443`, Seite `pdh` nur IPv4, Tunnel
    `https://localhost:443` → `::1` → falsches Zertifikat → 502; Tunnel-Zeile
    MQTT blieb auf Port 8083). Sofort-Hilfe auf 202 erledigt (Zeile
    `listen [::]:443 ssl;` in `/etc/nginx/sites-enabled/pdh`, Sicherung
    `/root/nginx-pdh.bak-20261121`); vorübergehende sudo-Regel
    `/etc/sudoers.d/90-claude-wartung` – vom Anwender am 24.11.2026
    gelöscht. Offen auf 202: Tunnel-Zeile
    MQTT im Reiter Cloudflare-Tunnel nachziehen (Anwender). Entwurf
    `docs/superpowers/specs/2026-11-21-mqtt-name-sicher-design.md`, Plan
    `docs/superpowers/plans/2026-11-21-mqtt-name-sicher.md`, Branch
    `fix/mqtt-name-sicher` (lokal): Agent prüft Zertifikate anderer Namen
    vor/nach dem Neuladen (Rückfall IPv4, sonst Rücknahme), IPv6 nur wenn alle
    anderen 443-Seiten IPv6 haben, Tunnel-Ziele `127.0.0.1`, neue/geänderte
    Namen „vorgemerkt“ (`int_public_pending`) bis Zertifikat und Firewall
    grün, dann scharf (nginx + Tunnel), Port-Änderung zieht Tunnel nach. Kein
    neues Recht, keine Migration. **Auf `main`** (21.11.2026, Merge `a44e091`,
    Schlussprüfung mit Fix-Welle) und dem Testverbund (beide Server und Zeuge
    0.82.15, aktiv jetzt `pdh-server` 10.10.0.17; alle nginx-Seiten dort mit
    IPv6). **0.82.17**: Name im Haus ist keine Pflicht mehr zum Scharfschalten
    (Anwender: „MQTT ohne DNS ok“), nur Hinweis. Offen: Browserprüfung der
    Prüfliste, Einspielen auf 202 (Anwender, mit Sicherung). Geparkte kleine
    Befunde der Schlussprüfung: Seite fehlt bis zum Tageslauf, wenn der
    Zertifikatsauftrag beim Scharfschalten noch läuft; gleichzeitiges Speichern
    kann die Vormerkung zurückholen; schon veraltete Tunnel-Zeile wird nicht
    nachgezogen (Prüfliste zeigt sie); Tunnel-Ziel ohne Sperre; Knopf am
    Spiegel/in Wartung stumm; IPv6-Erkennung je Datei statt je server-Block;
    Knopf bis ca. 75 s.
21. **0.82.25 ESPPDH: Firmware übers Netz aufspielen** (Anwender 22.11.2026:
    „PDH schiebt sie“, „a + b“, „1a 2a“; 0.82.23 und 0.82.24 gingen auf `main` an die
    Rüsttasten am Terminal und die PDH-App). Entwurf
    `docs/superpowers/specs/2026-11-22-esppdh-ota-design.md`, Plan
    `docs/superpowers/plans/2026-11-22-esppdh-ota.md`, Branch
    `feature/esppdh-ota` (lokal): Firmware mit `ota: platform esphome`
    (Kennwort je Gerät, `ota_password_enc`), `safe_mode` und Info-Wert
    `info/firmware` (Kennung des Baus, nicht im `ConfigHash`); Knopf
    „Firmware aufspielen“ (Recht `esppdh.ota` am Gerät; nur bestätigte
    Adresse in freigegebenem Netz mit Adressbereich, Erfolg erst bei
    Meldung der neuen Kennung, bis 3 min); Sammelaktion „Alle veralteten
    Geräte aktualisieren“ (Recht überall; veraltet = Konfiguration geändert
    oder andere Kennung gemeldet). Migration 194, Aufträge in
    `esppdh_ota_runs`, ausgeführt vom Bau-Arbeiter. Dazu: Startseite zeigt
    Firma und Ort aus den Firmenstammdaten statt fest „Werk Augsburg“. **Auf
    `main`** (22.11.2026, Merge `cc80dbc`) und dem Testverbund (beide Server
    und Zeuge 0.82.25, Migration 194, aktiv jetzt `pdh` 10.10.0.14). Im
    Browser geprüft: Startseite mit und ohne Firmendaten, ESPPDH-Übersicht,
    Handbuch; Fiori/Fluent, hell/dunkel, 320–1366 px ohne Überlauf und
    Konsolenfehler; Testdaten entfernt, Prüfkonto gesperrt. Nicht im Browser
    gesehen (am Testverbund kein ESPPDH-Gerät, ESPPDH aus): Karte „Firmware
    übers Netz“ und Sammelaktion – nur automatisch getestet. Offen: Abnahme
    an echter Platine (einmal USB, dann übers Netz, Port 3232/8266 in der
    Firewall); 10.10.0.202 einspielen (Anwender, mit Sicherung).
    **0.82.29 Freigabe in UniFi** (Anwender 22.11.2026: „Auf Knopfdruck“,
    „Ist kein Eintrag möglich Ticket an it“; Entwurf
    `docs/superpowers/specs/2026-11-22-esppdh-unifi-freigabe-design.md`,
    Plan `docs/superpowers/plans/2026-11-22-esppdh-unifi-freigabe.md`,
    Branch `feature/esppdh-unifi-freigabe`): Knopf beim Netz der Seite
    „Netzwerk“ legt die Regel „PDH – ESPPDH-Update <Netz>“ über die offizielle
    UniFi-Schnittstelle an (`firewall/zones`, `firewall/policies`, ab Network
    10; Felder aus developer.ui.com 10.6.106), sonst Ticket an die IT
    (Empfänger der IT-Netz-Alarme, Schlagwort `esppdh-freigabe:<netz>`).
    Recht `system.network_admin`, keine Migration. **Auf `main`** (22.11.2026,
    Merge `a9c0e89`) und dem Testverbund (beide Server und Zeuge 0.82.29,
    aktiv jetzt `pdh-server` 10.10.0.17); Seite „Netzwerk“ mit Testnetz im
    Browser geprüft (Fiori/Fluent, hell/dunkel, 320–1366 px, kein Überlauf,
    keine Konsolenfehler; Knopf nicht gedrückt – sonst Mail an die IT;
    Testdaten entfernt, Prüfkonto gesperrt). Offen: Abnahme an einem
    echten UniFi-Controller (Feldnamen, besonders `protocol.name: tcp`, sind
    nur nach der Dokumentation gebaut – am Testverbund sind die Quellen aus);
    Omada nur Ticket. Hinweis:
    der oberste Infrastruktur-Knoten heißt am Testverbund noch „Werk
    Augsburg“ (Beispielknoten aus Migration 005). Geparkt aus der
    Schlussprüfung: erneutes Aufspielen desselben Baus meldet sofort „ok“;
    Beenden während des Wartens heißt „nach 3 min nicht gemeldet“;
    Sammelaktion bei ausgeschaltetem ESPPDH „fehlgeschlagen“ statt
    „abgebrochen“; Arbeiter-Kontext kann beim Start nil sein; StopESPPDH
    wartet nicht auf die Sammelaktion; Liste der Sammelaktion langsam;
    Adresswechsel während des Uploads (Restrisiko); anonymer Broker kann
    Bau-Kennung vortäuschen.
22. **PDH-App (Android/iOS):** Entwurf
    `docs/superpowers/specs/2026-11-21-pdh-app-design.md` am 21.11.2026
    freigegeben (Branch `feature/pdh-app`): eine Installations-App für alle
    Server (Domain-Abfrage), Flutter, Zugang per APP-Ticket und
    gerätegebundenem Token, Rechte `app.*`, Offline mit Schritten und
    UUIDv7 vom Telefon, zentraler Push-Dienst `pdh-push`, sieben Pakete.
    **Paket 1 (Server-Grundlage, 0.82.18) auf `main`** (21.11.2026, Merge `98d41ff`; Testverbund und 10.10.0.202 noch nicht eingespielt): Migration 189 (`189_app_grundlage`),
    Rechte `app.use`, `app.create`, `app.cockpit`, `app.sensors.view`, `app.admin` (Gruppe
    „App-Administratoren“), Schnittstelle `/api/app/v1`, Seiten
    „App-Konfiguration“ und „App-Geräte“, „App installieren“ im
    Benutzermenü, Kapitel „PDH-App“ im Handbuch. Nächster Schritt: Testverbund aktualisieren und im Browser prüfen,
    dann **Paket 2 (Flutter-App)**. Für Paket 2 merken:
    Die App erzeugt nach einer Sperre oder dem Zurücksetzen einen neuen
    Schlüssel; die erste schreibende App-Route muss `mirrorGate` und den
    Rückzug der Sitzungen bei Wartung beachten.
    **Paket 2 (Server-Schnittstellen, 0.82.24)** auf Branch
    `feature/pdh-app-paket2` (noch nicht auf `main`): Vorgänge, Scannen,
    Störung melden, Schreibwächter (Spiegel nur lesen, Wartung, einmalige
    Ausführung per `X-PDH-Once`), Handbuch „Mit der App arbeiten“. Die App
    liegt im privaten Repository `strobobaer/pdh-app` (lokal
    `C:\workplace\pdh-app`, Branch `master`; offene Punkte in
    `docs/offene-punkte.md`); iOS ist nicht gebaut (braucht einen Mac). Geparkt: Begrenzung
    je Gerät, Aufbewahrung von `request_once` gegen Offline (Paket 3),
    Fehlertypen im App-Modul, doppelter `assetOpenItems`-Code,
    Signierschlüssel für Releases.
    **Paket 3 (Arbeiten ohne Verbindung), Server fertig auf Branch
    `feature/pdh-app-paket3` (0.82.37, noch nicht auf `main`):** Migration 205
    (`205_app_offline`, ursprünglich 194, dann 195, wegen Kollisionen mit
    `194_esppdh_ota` und `195`–`204` auf `main` umnummeriert), Schritte
    genau einmal 90 Tage (`app_steps`), Kennungs-Aliase,
    Störung mit Telefon-`id` und `offline` (an offene Störung der Anlage
    angehängt), Zusammenführ-Regeln mit Stand (`base`), Hinweis und Nachtrag,
    `GET /api/app/v1/assets` (Anlagenliste für den Offline-Speicher), Handbuch
    „Mit der App ohne Verbindung arbeiten“. **Die App (Teil A, Branch
    `feature/paket3` in `pdh-app`, Version 1.1.0+2) folgt.** Testdatenbank
    `pdh_test_app` hat 194 noch als `194_app_offline` vermerkt (nicht von Hand
    geändert); `194_esppdh_ota` ist dort nicht eingespielt. Für die Prüfung
    nach dem Merge mit main dient die frische Labor-DB `pdh_test_app4`.
    Entschieden (Anwender, 21.11.2026: „Manager passt“): Manager behalten
    `app.admin` in allen Abteilungen (Freigabe/Sperre bleibt durch die
    Rangfolge begrenzt).
    Geparkt aus der Schlussprüfung (klein): Indizes auf
    `tickets.app_request_id`/`app_devices.request_id` (nur per neuer
    Migration); ein freigegebenes Gerät könnte den Nonce-Speicher (100 000 je
    10 min) füllen → Begrenzung je Gerät; Nonce-Speicher und Begrenzer liegen
    je Server (vor schreibenden Routen klären); keine Obergrenze offener
    Anfragen; `/me` liefert keine Abteilungs-ID; `last_seen_at`-Schreiben am
    Spiegel; `appStoreConfigured` je Seite ohne Zwischenspeicher; Render-Test
    für `/app/setup` ohne Integrations-Tag; Pfad-Präfix im `pdh://`-Link;
    `CloseTx` ohne Prüfung der betroffenen Zeilen; Testlabor: eigene
    Datenbank `pdh_test_app` (in `pdh_test` liegen fremde Migrationen).
23. **0.82.32 Herkunft und Kachelfarbe** (Wunsch des Anwenders vom 22.11.2026,
    Entwurf `docs/superpowers/specs/2026-11-22-herkunft-kachelfarbe-design.md`,
    Plan `docs/superpowers/plans/2026-11-22-herkunft-kachelfarbe.md`, bestätigt
    „Sonst war alles ok“; Branch `feature/herkunft-kachelfarbe`, lokal):
    Spalten `origin`/`origin_label` an Tickets und Störungen (Migration 202,
    vorher 201 – die Nummer ging an die Terminal-Funktionen), Paket
    `internal/core/origin`, jeder Anlege-Weg setzt sie; Anzeige über
    `record_origin.go` (Kachelzeile „davon …“, Schilder, Detailseite;
    Profilname nur mit `sync.view`); Kachelfarbe als `bg` in der
    Widget-Einstellung (acht helle Töne, dunkel gedämpft). **Auf `main`**
    (22.11.2026, Merge `6b6524a`) und dem Testverbund (beide Server und Zeuge
    0.82.32, aktiv jetzt `pdh` 10.10.0.14; Nachtrag: 7 Abgleich-Tickets,
    keine Änderungsmeldungen). Im Browser geprüft: farbige Kacheln,
    Herkunftszeile „davon 6 aus Störmeldungen ERP (Abnahme) · 1 aus der App ·
    1 vom Terminal“, Schilder in der Ticket-Liste, Herkunft auf der
    Ticket-Seite; Fiori/Fluent, hell/dunkel, 320–1366 px ohne Überlauf und
    Konsolenfehler; Test-Tickets still entfernt, Startseite des Prüfkontos
    zurückgesetzt, Prüfkonto gesperrt. Beim Terminal steht dessen Anlage,
    nicht der Gerätename. Geparkt: REST-Anlage ohne Herkunft, Texte nur
    deutsch, Herkunft in der JSON-Schnittstelle nur beim Anlegen,
    Zählabfrage bei vielen Abgleich-Vorgängen, Fehltreffer im Nachtrag bei
    kopiertem Terminal-Text. 10.10.0.202 hat der Anwender selbst auf 0.82.32
    gebracht (22.11.2026: „202 ist uptodate“).
24. **Copilot beim Anlegen und Zuordnen** (Wunsch 22.11.2026: „C“,
    „Anthropic“, dazu MySQL, InfluxDB, SQLite, Vorlagen aus dem Internet,
    berechnete Werte mit Formelgenerator und Gültigkeit von/bis; Entwurf
    `docs/superpowers/specs/2026-11-22-copilot-zuordnen-design.md`, bestätigt
    „Sonst war alles ok“). Pakete: 1 Zuordnen (Vorschläge am Formular ohne
    Sprachmodell + Assistent mit Änderungsliste), 2 berechnete Werte, 3
    InfluxDB, 4 Anlegen von Verbindungen und Abgleich. InfluxDB: alle
    Versionen (1.x InfluxQL, 2.x Flux, 3.x SQL; Anwender 22.11.2026:
    „influxdb alle möglich“). **Paket 1 = 0.82.35** (geplant als 0.82.33; main hatte inzwischen 0.82.34 „Folie Website“ mit Migration 203) auf Branch
    `feature/copilot-zuordnen` gebaut (23.11.2026, lokal; Plan
    `docs/superpowers/plans/2026-11-22-copilot-zuordnen-paket1.md`, 9 Aufgaben,
    Migration 204 `copilot_proposals` (vorher 203), kein neues Recht): Knopf „Zuordnungen
    vorschlagen“ im Reiter Zuordnungen/Felder (Rechenkern
    `internal/core/mapsuggest`), Sammel-Anlage `…/mappings/bulk`,
    Copilot-Werkzeuge auf der Verbindungsseite (`copilot_mapping.go`),
    Änderungsliste mit „Übernehmen“ (`POST /copilot/proposals/{id}/apply`),
    Websuche nach Vorlagen. Neu für alle Wege (von Hand, Vorschlagsliste,
    Copilot, TIA-Baustein, „Vorlage anwenden“, Löschen): Zuordnen nur an
    Anlagen der eigenen Abteilung (`assetGuardFor`); doppelte Zuordnung von
    Hand wird gemeldet. Mit behoben: „Vorlage anwenden“ legte keine
    Zuordnungen an (Abfrage ohne Typangaben). Schlussprüfung mit Fix-Welle
    erledigt (23.11.2026); geparkte kleine Befunde im Bericht
    `.superpowers/sdd/2026-11-22-copilot-zuordnen-paket1/final-review.md`
    (u. a. Einheit „kW“ nur geraten, MQTT-Mitschnitt 3 s).
    **0.82.35 auf `main`** (23.11.2026, Merge `3034875a`) und dem Testverbund
    (beide Server und Zeuge 0.82.35, Migrationen 203 und 204 da, aktiv jetzt
    `pdh-server` 10.10.0.17, Spiegelung läuft). Am Testverbund im Browser
    geprüft (23.11.2026): Knopf „Zuordnungen vorschlagen“ an „MQTT-Broker
    Test“ liefert den Hinweis „In 3 Sekunden kam keine Nachricht“ (dort
    sendet nichts), 20 Ansichten ohne Überlauf und Konsolenfehler; Prüfkonto
    gesperrt, keine Testdaten. **Der Copilot läuft am Testverbund mit Ollama
    (nicht erreichbar)** – Änderungsliste, „Übernehmen“ und Websuche sind dort
    nicht echt gelaufen, nur automatisch getestet und an einer lokal
    gerenderten Seite angesehen (20 Ansichten). **0.82.36 auf `main`**
    (23.11.2026, Merge `e111380f`) und dem Testverbund (beide Server und
    Zeuge 0.82.36, aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft):
    Vorschlagsliste bis 900 px Breite untereinander statt breiter Tabelle;
    Anthropic-Hinweis nur mit Claude (`copilotConnRef`); **Internetsuche
    technisch getrennt**: nur mit Haken „Im Internet nach einer Vorlage
    suchen“, als eigener Aufruf ohne PDH-Werkzeuge
    (`faults.AskWithWebTemplate`; Websuche zusammen mit eigenen Werkzeugen
    lehnt `AskWithToolsOpts` ab). Am Testverbund im Browser geprüft
    (23.11.2026): Vorschlagsliste in 20 Ansichten ohne Überlauf und
    Konsolenfehler, Hinweis und Haken fehlen dort richtig (Ollama); Prüfkonto
    gesperrt, keine Testdaten. Offen: Abnahme des Copilot mit echtem
    Anthropic-Schlüssel (Anwender, z. B. auf 10.10.0.202: Auftrag „Ordne … zu“,
    Änderungsliste, „Übernehmen“, Haken für die Vorlage aus dem Internet);
    Vorschlagsliste mit echten MQTT-Themen und OPC-UA-Knoten; 10.10.0.202
    einspielen (Anwender, mit Sicherung – erst ab 0.82.36). Geparkt (Tests):
    `go run ./deploy/lab/last -cleanup` scheitert an
    `it_assets_created_by_fkey`, Reste des Lasttests liegen in der
    Labor-Datenbank.
    **Paket 2 (berechnete Werte = virtuelle Messwerte):** Anwender
    23.11.2026: „verschiedenste Berechnungen … als virtuellen Messwert“,
    „A passt“ (Weg A: berechneter Wert ist eine Zuordnung an der eingebauten
    Quelle „Berechnete Werte“). Entwurf
    `docs/superpowers/specs/2026-11-23-berechnete-werte-design.md` auf Branch
    `feature/berechnete-werte` (lokal, geprüft von einem unabhängigen
    Prüfer) – **vom Anwender am 23.11.2026 bestätigt („passt“)**. Damit
    entschieden: Schnitt 2a (jetzt) und 2b (Gültigkeit und rückwirkendes
    Neurechnen für die berechneten Energie-Messstellen danach, eigener
    kurzer Entwurf); Schnellübersicht bleibt bei der heutigen Regel; kein
    neues Recht; Energie-Messstellen behalten in 2a ihren Rechenumfang.
    Bauplan `docs/superpowers/plans/2026-11-23-berechnete-werte.md`
    (9 Aufgaben). **Paket 2a = 0.82.45** auf Branch
    `feature/berechnete-werte` gebaut (23.11.2026; geplant als 0.82.37 mit
    Migration 205 – `main` hatte inzwischen 0.82.44 und die Migrationen 205
    bis 210, deshalb **Migration 211** `211_calc_values`; Push und Merge vom
    Anwender für 0.82.45 freigegeben): Rechenkern in `internal/core/formula`
    (Namen ohne Klammern, Vergleiche, `^`, Funktionen; die Energie-Messstellen
    lehnen den neuen Umfang ab, `ErrFormulaScope`); Modul
    `internal/modules/calc` (Speicher mit Fassungen, Rechenwerk alle 10 s und
    nach jedem Anstoß); alle Konnektoren schreiben Werte nur noch über
    `storeMappingValue` (Wächter `TestMappingValueSingleWriter`); Seite der
    eingebauten Verbindung „Berechnete Werte“ (`calc_values.go`, Wege
    `/import/calc/…`); genutzte Eingangswerte sind auf allen drei Löschwegen
    geschützt (Wächter `TestMappingDeletesGuarded`); Copilot-Werkzeuge
    `calc_values`, `calc_inputs`, `propose_calc` (`calc_copilot.go`). Kein
    neues Recht. Offen: Freigabe Push/Merge, Verbund-Update, Browserprüfung
    am Testverbund (Seite, Formular am Handy, Änderungsliste des Copilot –
    dort läuft der Copilot mit Ollama, also wieder nur lokal ansehbar),
    10.10.0.202 (Anwender). Danach Paket 2b (Gültigkeit und rückwirkendes
    Neurechnen für die berechneten Energie-Messstellen, eigener kurzer
    Entwurf; dort auch klären, ob Messstellen den neuen Rechenumfang
    bekommen). Kleine Befunde der Schlussprüfung stehen im Ledger
    `.superpowers/sdd/2026-11-23-berechnete-werte/`.
    **0.82.45 ist auf `main`** (23.11.2026, Merge `d935c5e9`, vom Anwender
    freigegeben) und dem Testverbund (beide Server 0.82.45, Migration 211);
    im Browser geprüft (23.11.2026, 40 Ansichten ohne Überlauf und
    Konsolenfehler; Prüfkonto gesperrt, keine Testdaten). Offen: 10.10.0.202
    (Anwender, mit Sicherung), Copilot-Abnahme mit Anthropic-Schlüssel.
    **Paket 2b (Fassungen der Messstellen-Formel, rückwirkendes Neurechnen):**
    Entwurf `docs/superpowers/specs/2026-11-24-energie-fassungen-design.md`
    auf Branch `feature/energie-fassungen`, vom Anwender am 24.11.2026
    bestätigt („2b: 1 Vorschlag, 2a, 3–5 passt“): rückwirkend bis zum
    ältesten gespeicherten Wert; nicht verschickte Efficio-Dateien neu
    erzeugen, verschickte bleiben und werden gelistet; geplante Fassungen mit
    `energy.edit`, vergangene nur `energy.admin`; erweiterter Rechenumfang
    nur für Momentanwerte; Copilot schlägt nur vor, nie eine vergangene
    Fassung. Bauplan `docs/superpowers/plans/2026-11-24-energie-fassungen.md`
    (8 Aufgaben; geplant als Migration 214, Version 0.82.50 – `main` hatte
    inzwischen 0.82.53 und die Migrationen 214 bis 217 der Terminal-Teile,
    deshalb **0.82.54, Migrationen 218 und 219**). **Gebaut** (24.11.2026,
    Anwender: „Selbst“; Freigabe Push/Merge erteilt):
    Migrationen 218 (`energy_formula_versions`, `energy_recalc_runs`,
    `first_end`/`last_end`/`fetched_at` an den Efficio-Dateien) und 219
    (`energy_rebases`, Zeitpunkte der Basis-Verschiebung); kein neues Recht.
    Labor-Datenbank `pdh_test`: Einträge 214/215 → 218/219 umgeschrieben (Schema war da).
    Ein Rechenweg je Minute (`evalMinute`), Sperre `minuteLock` für Minutentakt
    und Schlussschritt, Neurechnung Tag für Tag (`recalc.go`), Efficio-Dateien
    neu erzeugen (`rebuild.go`), Oberfläche „Fassungen“ an der Messstelle
    (`energy_versions.go`, `widgets/energy_meter_versions.gohtml`).
    Schlussprüfung mit Korrekturrunde erledigt (W1 Übergabe unter der Sperre,
    W2 Basis-Verschiebungen, W3 Warnung bei späten Bezügen, K4 Formular behält
    geltende Formel, K5 Werte vor der ersten Fassung bleiben); kleine Befunde
    K1–K3, K6–K10 und alle Rulings im Ledger
    `.superpowers/sdd/2026-11-24-energie-fassungen/` (`final-review.md`).
    Fragment lokal gerendert in 20 Ansichten geprüft (Fiori/Fluent, hell/dunkel,
    320–1366 px, kein Seitenüberlauf). **Auf `main`** (24.11.2026, Merge
    `c2352abe`; Prüfung: main stand bei 0.82.53, eingearbeitet, Nummern
    umgestellt) und dem Testverbund (Verbund-Update auf `c2352abe`; beide Server
    und Zeuge 0.82.54, Migrationen 214–219, aktiv jetzt `pdh-server` 10.10.0.17,
    Spiegelung läuft). Damit sind auch die Terminal-Teile 0.82.50–0.82.53 der
    anderen Sitzung am Testverbund. Im Browser geprüft (Testmessstellen
    EVTEST-A/-V per SQL): Fragment „Fassungen“ in 20 Ansichten ohne Überlauf,
    geplante Fassung anlegen und löschen, „Prüfen“ (Vorschau 3 Tage, 1 Messstelle),
    „Neu rechnen“ nach 10 s fertig, Werte stimmen (V = 1 + 2 × Zuwachs A);
    Testdaten entfernt, Prüfkonto gesperrt. Offen: 10.10.0.202 (Anwender, mit
    Sicherung).
    **Danach (Anwender 24.11.2026):** (1) „Copilot soll das können ja“ –
    Copilot schlägt Fassungen vor (Änderungsliste, „Übernehmen“, nie in der
    Vergangenheit); eigenes Paket, erst Entwurf. (2) „Es muss schneller Seiten
    aufbauen, vielleicht die Icons nicht immer laden, sondern erst ohne und im
    laufenden Betrieb nachladen“ – Befund: `tabler-icons.min.css` 1,4 MB mit
    eingebetteter Schrift blockiert das Zeichnen, dazu htmx von unpkg.com und
    die Schrift von Google Fonts (siehe Punkt 13). Gemessen am Testverbund
    (24.11.2026, Edge, angemeldet): im Zwischenspeicher 0,06–0,1 s (4× gedrosselt
    0,35–0,4 s); **erster Aufruf mit Symbolen 6,7–7,0 s, 4× gedrosselt 29–33 s**;
    erster Aufruf ohne Symbole 0,14–0,2 s (0,46–0,53 s). Die Datei lädt in
    0,04 s – die Zeit geht ins Entpacken der eingebetteten Schrift (5 918 Symbole,
    genutzt werden einige Hundert). **Teil 1 (Seitenaufbau) = 0.82.57**
    gebaut auf Branch `feature/seitenaufbau` (24.11.2026, lokal; keine
    Migration, kein neues Recht): Symbole als SVG-Masken statt der
    Symbolschrift (`internal/web/iconcss.go`), Bibliotheken und Schriften
    mitgeliefert, Messskript `deploy/lab/seitenaufbau/messung.js`.
    Schlussprüfung (Claude Opus, dann Korrekturrunde: Rückfall-Maske gegen
    gefüllte Quadrate, gewählte Symbole sofort eingebettet, fremde Version
    302 `no-store` statt 404, `/vendor/` leise im Protokoll) und
    Codex-Prüfung erledigt; kleine Befunde und alle Entscheidungen im
    Ledger `docs/superpowers/notes/2026-11-24-seitenaufbau-ledger.md`
    (u. a. HEAD für `/vendor` 405, `gzip;q=0` nicht beachtet, Infoleiste
    lädt Einzel-SVG, `adoptGrafana` ohne `iconChoicesChanged`). **Auf
    `main`** (24.11.2026, Merge `f808cecf`, Dauerfreigabe) und dem
    Testverbund (beide Server und Zeuge 0.82.57, aktiv jetzt `pdh-server`
    10.10.0.17). Abnahme am Testverbund (Bericht
    `docs/superpowers/notes/2026-11-24-seitenaufbau-abnahme.md`): erster
    Aufruf 1× CPU load 0,23–0,28 s, Symbole 0,29–0,44 s (vorher 6,7–7,0 s)
    – Ziel erfüllt; 4× CPU Symbole 1,32–1,83 s (vorher 29–33 s) – Ziel
    1,5 s auf `/`, `/energy/meters`, `/tickets` knapp verfehlt; nur Host
    10.10.0.15:8090, 605 `/vendor`-Antworten alle 200; 120 Ansichten ohne
    Überlauf, Konsolenfehler oder Symbol ohne Maske; unbekannter Name in der
    Symbolauswahl ohne Quadrat; Kontrastmodus und Druck mit Symbolen; alte
    Adressen 302 `no-store`. Stildatei 590 KB roh, 64 KB gzip. Offen:
    10.10.0.202 über die Cloudflare-Adresse (Anwender; nach dem Einspielen
    offene Seiten einmal neu laden).
    **0.82.58 Symbole nachladen** (Anwender „Ja“; Entwurf
    `docs/superpowers/specs/2026-11-24-symbole-nachladen-design.md`): Hauptdatei
    `icons-<key>.css` nur Grundregeln + eingebettete Symbole (187 KB roh,
    22 KB gzip), Restdatei `/vendor/<ver>/icons-rest.css` mit
    `:where(.ti-x)`-Verweisen für alle 5 918 Symbole (unabhängig von der
    Auswahl, nach `load` nachgeladen, `<noscript>`-Rückfall). Auf `main`
    (24.11.2026, Merge `63682850`) und dem Testverbund (aktiv jetzt `pdh`
    10.10.0.14). Messung danach (Median aus 3, erster Aufruf): 1× load
    0,26–0,46 s, Symbole 0,34–0,53 s; 4× load 1,06–1,46 s (alle ≤ 1,5 s),
    Symbole 1,25–1,66 s (enthält 200 ms Ruhefenster des Messskripts). Der
    Rest liegt nicht mehr an den Symbolen: `base.gohtml` schickt bei jedem
    Aufruf rund 72 KB CSS und 130 KB JavaScript inline mit, nicht
    zwischenspeicherbar – Auslagern in versionierte Dateien gehört zur
    Gestaltungsgrundlage (0.90.0 Teil 2).
    **Tempo (Anwender 24.11.2026):** Dauerfreigabe Testverbund (siehe
    „Prüfung vor jedem Merge“); **ein** gemeinsamer Entwurf für die Teile
    Gestaltungsgrundlage, gleiche Bausteine und Navigation mit klickbarer
    Vorschau; Stammdaten und Betriebssystem-Updates parallel (eigener
    Arbeitsordner; Codex kann hier nicht bauen, Claude baut, Codex prüft);
    Folien wie PowerPoint erst nach 0.90.0 (0.90.x).
    Bestandsaufnahme für „Stammdaten zusammenführen“:
    `docs/superpowers/notes/2026-11-24-stammdaten-bestandsaufnahme.md`.
    (3) **Einheitliche Oberfläche** (Anwender 24.11.2026, auf den Vorschlag
    „kein Menüband wie Word/Excel, sondern Fiori-Muster plus Schnellstart“):
    „Zusammenfassen was zusammen gehört und trennen was getrennt werden muss,
    überall gleich. Gleiche Funktionen und Buttons. Mit Ingress-Funktion für
    Addons und Optionalem wie Nextcloud … das wäre dann Stand 0.9.0“. Inhalt:
    Suchzeile „Was möchtest du tun?“ (Strg+K), Schnellstart-Kacheln je Rolle,
    gleiche Seitenmuster (Liste mit Filterleiste, Detailseite mit Kopf und
    Reitern, Aktionen immer an derselben Stelle), Ingress für Zusatzdienste
    (Nextcloud, Grafana … im PDH-Rahmen hinter der PDH-Anmeldung). Großes
    Paket: erst Entwurf, in Teilpakete geschnitten. Version: **0.90.0**
    (Anwender 24.11.2026: „2 ja 0.90.0“); die Teile kommen vorher als
    Korrekturversionen. Mitliefern statt Internet: ja („1 ja mitliefern“).
    Vorschau (Entwurfsfläche „PDH – neue Oberfläche: Vorschau Fiori und
    Outlook“, A Fiori-Muster, B Outlook-Aufbau). **Richtung entschieden**
    (24.11.2026): „SAP Grundgerüst und Outlook Listen usw. In SAP viele Widgets
    die einfach zu kombinieren sind“ – Rahmen und Seitenmuster nach Fiori,
    Vorgangslisten am breiten Bildschirm mit Ordnern links und Detail rechts
    (Handy/Terminal: Detailseite), Start- und Übersichtsseiten aus
    gleich gebauten, frei kombinierbaren Widgets im Raster, je Rolle vorbelegt.
    Teile: 1 schneller Seitenaufbau (Entwurf
    `docs/superpowers/specs/2026-11-24-seitenaufbau-design.md`, Weg 1 „Symbole
    als SVG“ gewählt), 2 gleiche Bausteine, 3 Ordnung der Navigation,
    4 Schnellstart und Widgets, 5 Ingress für Zusatzdienste, 6 Folien wie
    PowerPoint. Weitere Vorgaben (Anwender 24.11.2026): „Copilot wie in
    Microsoft rechte Seitenleiste. Reiter für Untermenüs wie die Tabs von Edge.
    Navigation wie die Nennleistung in Microsoft, Ingress als Mittelframe,
    Filter wie Tabs und Folien wie PowerPoint-Präsentation und erstellen wie in
    PowerPoint mit viel Schnickschnack zum Einblenden und Überblenden, bedienbar
    per Touch und herkömmlich“. Nachgefragt und entschieden: Navigation
    „Beides – Menüband für Funktionen wie Speichern, Öffnen, Einstellungen,
    Ansichten, Anpassung, Darstellungsbearbeitung“ (links Navigationsleiste für
    die Bereiche, oben Menüband mit den Funktionen der Seite); Reiter wie Edge
    „Beides“ (Unterseiten als feste Reiter, geöffnete Vorgänge als eigene,
    schließbare Reiter). Vorschau C „So wird es“ auf der Entwurfsfläche.
    Weitere Vorgaben (Anwender 24.11.2026): „Alle Bremsklötze und Doubletten in
    Datenbank und Ansicht ausmerzen, zusammenführen und so weiter – Lieferant
    und Hersteller nur einmal, Kostenstelle nur einmal usw. Alle Auswahlfelder
    sollen über einen Menübandeintrag erweitert/gefüllt werden können.
    Berechtigung blendet ein oder aus. Designauswahl verfeinern.“ Bestandsaufnahme
    der Doppelungen läuft (Lese-Agent), daraus Teil „Stammdaten zusammenführen“.
    Statusleiste (Anwender 24.11.2026): „Den Fortschrittsbalken weiterhin
    verwenden, nur soll er auch beim Update den Status anzeigen, Bearbeitungen
    und Warnungen als Text ausgeben“ – die vorhandene Fußleiste
    (`global-status-footer` in `base.gohtml`) zeigt künftig Update-Stand
    (Einzelserver und Verbund, Neustart ohne „Netzwerkfehler“), jede Aktion in
    Klartext mit echtem Fortschritt bei langen Läufen und dauerhafte Warnungen
    (Wartung, Spiegel, Verbindung); Text auch am Handy/Terminal, Tippen zeigt die
    letzten Meldungen. Gehört zu Teil „gleiche Bausteine“.
    Gestaltung (Anwender 24.11.2026): „Mache die Gestaltung so, dass es nicht
    nach KI aussieht, sondern einfach nur besser als SAP und Microsoft, aber
    trotzdem echt, und das fixiert, dass alles neu aufgebaut werden kann.“ –
    eigener Teil **Gestaltungsgrundlage** vor den Bausteinen: Gestaltungswerte
    als Datei im Repository (Farben Fiori/Fluent × hell/dunkel, Abstände 4/8 px,
    eine Schrift mit wenigen Größen, Rundungen, Schatten nur für Schwebendes),
    Bausteinkatalog mit Regeln, Tests erzwingen „nur Werte und Bausteine aus
    der Grundlage“; zum Ansehen auch im Design System des Anwenders in Claude.
    Kein KI-Look: keine Verläufe, Glas, bunten Schatten, Deko, Emojis,
    Seitenstreifen-Karten, Fülltexte; Farbe nur mit Bedeutung; echte Dichte.
    Listen (Anwender 24.11.2026: „ganz wichtig, bei der Sortierung sollte auch
    die Infrastruktur erscheinen“): jede Vorgangsliste sortiert und gruppiert
    nach Infrastruktur in Reihenfolge des Anlagenbaums (Unteranlagen unter
    ihrer Anlage), Gruppenköpfe mit Anlagenpfad und Anzahl, aufklappbar; jede
    Zeile zeigt die Anlage mit Pfad (am Handy gekürzt); Infrastruktur auch als
    Filter-Reiter/Ordner, immer mit Unteranlagen. Gehört zu „gleiche Bausteine“.
25. **0.82.48 Wartung: Jahresplan im Kalender, Auftrag mit Vorlauf** (Wunsch des
    Anwenders vom 23.11.2026: Personalplanung; Knopf „Jahresplan erzeugen“,
    nur der nächste Termin wird 5 Arbeitstage vorher automatisch zum
    Durchführungsauftrag, einstellbar unter „Wartungsregeln“; geplante
    Termine verschieb- und besetzbar „Ja“; Einzelheiten „Passt“; Weg A
    eigene Tabelle; nach der Prüfung „1a 2a 3a 4a“). Entwurf
    `docs/superpowers/specs/2026-11-23-wartung-jahresplan-design.md` auf
    Branch `feature/wartung-jahresplan` (vom Anwender bestätigt „Passt“), Plan
    `docs/superpowers/plans/2026-11-23-wartung-jahresplan.md` (11 Aufgaben),
    gebaut (23.11.2026, lokal). Geplant als 0.82.46 mit Migration 212 –
    `main` hatte inzwischen 0.82.47 und `212_terminal_free_user`, deshalb
    **0.82.48, Migration 213** (`213_maintenance_yearplan`; Tabelle
    `maintenance_visits`, `lead_workdays`, `upcoming_from` u. a.; kein neues
    Recht – Jahresplan und Termine mit `maintenance.edit` am Plan,
    Wartungsregeln mit `maintenance.admin` überall). Eine Feiertagsliste
    `internal/core/workdays`. Der Folgeauftrag entsteht erst mit dem Vorlauf
    (Test `TestBoardMaintenanceFlowIntegration` angepasst). Ledger mit allen
    Entscheidungen: `.superpowers/sdd/2026-11-23-wartung-jahresplan/`.
    Schlussprüfung erledigt (1 kritisch, 3 wichtig – behoben mit Tests;
    13 kleine im Ledger zurückgestellt, Bericht `final-review.md`).
    **Auf `main`** (24.11.2026, vom Anwender freigegeben, Merge `859d2db9`).
    Der Merge-Commit trägt versehentlich die Nachricht des Merges von
    0.82.36 (alte Nachrichtendatei); Inhalt und Eltern stimmen, nicht per
    Force-Push berichtigt. Richtiges Prüfergebnis: origin/main 0.82.47
    eingearbeitet, Migration 212 → 213, Version → 0.82.48, keine Dopplungen,
    Tests grün. Künftig die Nachrichtendatei vor dem Merge neu schreiben.
    Auf dem Testverbund (24.11.2026, Verbund-Update auf `859d2db9`; beide
    Server und Zeuge 0.82.48, Migrationen 212 und 213, aktiv jetzt
    `pdh-server` 10.10.0.17, Spiegelung läuft). Im Browser geprüft:
    Plan anlegen, „Jahresplan erzeugen“ („12 Termine geplant“), Plan-Editor,
    Pläne, Wartungsregeln, Jahresplan, Kalender, Planer – je 20 Ansichten
    (Fiori/Fluent, hell/dunkel, 320–1366 px) ohne Überlauf, keine
    Konsolenfehler; Fenster zum Besetzen öffnet bei 1366 und 390 px und passt;
    Zeitstrahl am Leitstand zeigt die Termine. Testplan entfernt, Prüfkonto
    gesperrt. Offen: 10.10.0.202 (Anwender, mit Sicherung). Labor-Datenbank
    `pdh_test`: Eintrag 212 → 213 umgeschrieben (Schema war schon da).
    **0.82.49 Nacharbeit** auf Branch `fix/wartung-nacharbeit` (24.11.2026,
    lokal; keine Migration, kein neues Recht): die drei Befunde der
    Browserprüfung (Titel des Besetzen-Fensters ohne Zieh-Hinweis über
    `data-tip`; Fenster mittig – `base.gohtml` setzt alle Ränder auf 0,
    deshalb `margin:auto`; Leitstand `/global` bricht die Kopfzeile bis
    1050 px um) und aus der Schlussprüfung M2 (Planer merkt „von Hand
    besetzt“ nur bei wirklich anderer Person, keine zweite Nachricht), M3
    (Termin inzwischen beauftragt wird gemeldet, `visitChanged`), M4
    (`pdhGridPost` liefert true/false, Fenster bleibt nach Fehler offen), M9
    (ein Plan mit Fehler hält den stündlichen Abgleich nicht auf) und M13
    (Verlauf mit Namen, `staffText`). **Auf `main`** (24.11.2026, vom
    Anwender freigegeben, Merge `1da297fe`; Prüfung: origin/main unverändert,
    keine Dopplungen) und dem Testverbund (beide Server und Zeuge 0.82.49,
    aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft). Im Browser geprüft
    (angemeldet): Leitstand in 20 Ansichten (Fiori/Fluent, hell/dunkel,
    320–1366 px) ohne Überlauf; Besetzen-Fenster im Kalender bei 390 und
    1366 px mittig, Titel ohne Zieh-Hinweis, bleibt bei einem Fehler offen
    („Nicht gespeichert – das Fenster bleibt offen.“), schließt nach dem
    Speichern; keine Konsolenfehler außer dem absichtlich erzeugten.
    Testplan entfernt, Prüfkonto gesperrt. Offen: 10.10.0.202 (Anwender,
    mit Sicherung). Weiter zurückgestellt (Ledger): M1, M5 bis M8, M10 bis
    M12.
26. **Betriebssystem-Updates im PDH** (Anwender 24.11.2026: „Eigener Knopf +
    Haken“, „Wie beim PDH-Update“, „Ja, bei Sicherheitsupdates“, Entwurf
    „Passt“): Karte „Betriebssystem“ in den Core-Einstellungen, Knopf
    „Betriebssystem aktualisieren“ und Haken „beim PDH-Update mit
    aktualisieren“; Einzelserver wie das PDH-Update (Countdown, Sperre,
    Rückfallkopie, Pakete, Neustart nur bei `/var/run/reboot-required`,
    `/health`), im Verbund nur am passiven Server mit Rollentausch;
    Wartungsfenster spielt mit Haken Sicherheitsupdates auch ohne PDH-Update
    ein; neues Recht `system.os_update`. Entwurf
    `docs/superpowers/specs/2026-11-24-betriebssystem-updates-design.md` auf
    Branch `feature/os-update` im Arbeitsordner `D:/pdh-os-update` (ab
    `main` 0.82.56). **Teil A (Einzelserver, Karte, Recht) = 0.82.59 auf
    `main`** (24.11.2026, Merge `a2d61851`, Dauerfreigabe) und dem
    Testverbund (beide Server 0.82.59, Migration 222, Recht da, aktiv jetzt
    `pdh-server` 10.10.0.17). Wartungsfenster (Anwender 24.11.2026: „Dann alle
    offenen Pakete“): sind Sicherheitsupdates offen, spielt es mit Haken alle
    offenen Pakete ein. „Neustart nötig“ ohne offene Pakete: der Knopf startet
    geordnet neu. apt läuft entkoppelt vom Agenten (Ausgabe nach
    `/run/pdh-os/`, kein `--pipe`). Schlussprüfung: Codex + Claude-Gegenprüfung,
    Schlusskorrektur nachgeprüft; Ledger
    `docs/superpowers/notes/2026-11-24-betriebssystem-updates-teil-a-ledger.md`.
    **Wichtig:** Das erste Update auf 0.82.59 läuft noch mit dem alten
    `install_update.sh` und installiert `/usr/local/sbin/pdh-os-update` noch
    nicht (erst ab dem nächsten Update von selbst; bis dahin meldet die Karte
    „veraltet“). Am Testverbund am 24.11.2026 von Hand eingespielt
    (`sudo install -m 0755 -o root -g root /opt/pdh-server/scripts/pdh-os-update
    /usr/local/sbin/pdh-os-update`). Auf 10.10.0.202 nach dem Update auf
    0.82.59 (Anwender, mit Sicherung):
    `sudo install -m 0755 -o root -g root /home/michael/pdh/scripts/pdh-os-update
    /usr/local/sbin/pdh-os-update`. Im Verbund zeigt die Karte nur den Hinweis
    „kommt mit einer späteren Version“ (noch kein Paketstand) – mit Teil B
    nachziehen. Zurückgestellt (Ledger): Einmal-Token nicht an die Art
    gebunden, Migration ohne Einzelrechte, „Letzter Lauf: 0 Pakete … ok“ nach
    jedem PDH-Update mit Haken, Warten im Wartungsfenster hält `drTick` bis
    15 min, `StandardOutput=append:` braucht systemd ≥ 240. **Teil B
    (Verbund: nur am passiven Server mit Rollentausch) ist nicht begonnen.**
    **0.82.60 Neustart unter Debian, zurückgehaltene Pakete** (Anwender
    25.11.2026: „Ja, 0.82.60 bauen“, NVIDIA „Zurückhalten“; Anlass: Prüfung
    von 10.10.0.202): Skript Version 3 meldet „Neustart nötig“ auch bei einem
    strikt neueren installierten Kernel derselben Variante (Debian legt keine
    `/var/run/reboot-required` an), zählt `apt-mark hold` getrennt
    (`held_count`, je Architektur) und spielt sie nicht ein. Ohne eingespielte
    Pakete startet nur der Knopf neu (`osSteps.AllowBareReboot`, Nullwert =
    nie), nie das PDH-Update mit Haken oder das Wartungsfenster. Keine
    Migration, kein neues Recht. Codex zweimal, alle wichtigen Befunde behoben;
    zurückgestellt: `sort -V` wertet „045“ und „45“ gleich, Variante bei Namen
    wie `6.12.118-rt2-amd64`. Ledger
    `.superpowers/sdd/2026-11-25-os-neustart-debian/`. Auf `main`
    (25.11.2026, Merge `a58186c6`) und dem Testverbund (beide Server und
    Zeuge 0.82.60, aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft). Das Update hat
    `/usr/local/sbin/pdh-os-update` Version 3 auf beiden Servern **von selbst**
    eingespielt – ab einem Stand mit 0.82.59 entfällt die Handarbeit.
27. **10.10.0.202 Stand 25.11.2026** (Prüfung auf Wunsch des Anwenders):
    Port 443 ist im Haus wieder erreichbar (Firewall vom Anwender). Im Haus
    zeigen `pdh.strobl-home.net` und `cloud.strobl-home.net` per DNS (IPv4)
    direkt auf 202, IPv6 weiter auf Cloudflare. Die Seite `pdh` nutzt jetzt
    das Let's-Encrypt-Zertifikat des PDH über
    `/etc/nginx/snippets/pdh-le-ssl.conf` statt `cloudflare-ssl.conf`
    (Origin-Zertifikat, Browser vertrauen ihm nicht; Gitea nutzt es weiter;
    Sicherung `/root/nginx-pdh.bak-20261125`). Die Nextcloud-Seite
    `nextcloud-cloudflare.conf` lauscht zusätzlich auf `443`/`[::]:443`
    (Sicherung `/root/nginx-nextcloud.bak-20261125`) – im Haus ohne
    Gerätezertifikat, nur Anmeldung; `scripts/repair-nextcloud-cloudflare-origin.sh`
    würde die beiden Zeilen wieder entfernen. Beides vom Anwender eingetragen,
    im Browser „sicher“. NVIDIA: Quadro P400 (Pascal) wird vom installierten
    Treiber 620 (CUDA-Archiv, nur 615/620 verfügbar) nicht mehr unterstützt
    („No such device“); `nvidia-persistenced` abgeschaltet, Ollama läuft auf
    dem Prozessor. Debians Treiber 550 (Bereich `non-free`) könnte die Karte –
    nur auf Wunsch. 202 steht inzwischen auf 0.82.65 (26.11.2026 gelesen, vom
    Anwender eingespielt). Offen (Stand 25.11.2026): 57 offene Pakete (2
    Sicherheitsupdates `zstd`, `libzstd1`; Docker-Pakete starten Container neu).
    **Tests:** `TestITNetRunOnceNotConfigured` und
    `TestTerminalGlobalSlidesJSON` sind auf `main` rot (auch einzeln, gegen die
    Labor-Datenbank `pdh_test`; vermutlich Testdaten) – mit 0.82.113 unabhängig von Resten in der Labor-Datenbank.
    `TestITNetRecipientsFallback` ist im vollen Lauf ab und zu rot (einzeln
    grün; parallele Tests legen `it.admin`-Benutzer in `pdh_test` an).
    Labor-Datenbank: Am 25.11.2026 stand dort eine alte `223_ui_defaults_permission`
    (abgebrochener Testlauf vor dem Umnummerieren) – Eintrag gelöscht, danach
    `223_terminal_shift_plan` und `224` eingespielt.
28. **0.90.0 Einheitliche Oberfläche** (Anwender 25.11.2026: Übergang „A und
    beides bleibt“ – „bis alles fertig ist“, Menüs „Bereiche gleich,
    Favoriten“, Entwurf „OK“, Plan „passt“): Entwurf
    `docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`
    (9 Bereiche, Menüband, Reiter wie Edge, Strg+K, Statusleiste, Listen nach
    Infrastruktur, Startseite je Rolle, Dienste im Mittelrahmen; Festlegungen
    in Abschnitt 10), klickbare Vorschau
    `docs/superpowers/specs/2026-11-25-oberflaeche-vorschau.html` („Das sieht
    doch spitze aus“), sieben Teilpakete. **Teil 1 Gestaltungsgrundlage =
    0.82.62** (Plan `docs/superpowers/plans/2026-11-25-gestaltungsgrundlage.md`,
    Ledger `.superpowers/sdd/2026-11-25-gestaltungsgrundlage/`; geplant als
    0.82.61 mit Migration 223 – `main` hatte inzwischen 0.82.61 Terminal mit
    `223_terminal_shift_plan`, deshalb Migration 224, Recht
    `system.ui_defaults`): **auf `main`** (25.11.2026, Merge `52633bb3`) und dem
    Testverbund (beide Server und Zeuge 0.82.62, aktiv jetzt `pdh-server`
    10.10.0.17, Spiegelung läuft). Abnahme: 4 gerenderte Seiten alt/neu
    verglichen, 8640 berechnete Stilwerte in Fiori/Fluent × hell/dunkel ×
    390/1366 px ohne Unterschied (nur die Uhrzeit beim Rendern); HTML je Seite
    rund 164 KB kleiner; am Testverbund 58 Menüseiten × 2 Breiten ohne
    Konsolen- oder Skriptfehler und ohne Überlauf; Seite „Gestaltung“ geprüft;
    Prüfkonto wieder gesperrt. Regeln siehe Abschnitt „Gestaltungsgrundlage
    (seit 0.82.62)“. Zurückgestellt (Ledger): `pdh-boot` ohne try/catch,
    Cache-Schlüssel nur die Version (einmalig beim Rollentausch 404 auf
    `/vendor/…/ui/` möglich), Farben-Wächter zählt `ui/*.js` nicht,
    Inline-Budget 16 KB großzügig, Katalog-Test ohne Route mit Recht,
    `color-mix()` erst ab Chromium 111, `widgets/kvp.gohtml` ganz ausgenommen,
    alte Seite + neue Skripte während eines Updates (ein Seitenaufruf).
    „Darstellung verfeinern“ (Dichte, Modus wie System) kommt mit Teil 2.
    Nicht gemessen: 4×-Drosselung mit `deploy/lab/seitenaufbau/messung.js`.
    **Teil 2 „Neuer Rahmen hinter dem Schalter“ = 0.82.65** (gebaut als 0.82.63; main hatte inzwischen 0.82.64 mit Migration 225, deshalb 0.82.65 und Migration 226) (Plan
    `docs/superpowers/plans/2026-11-25-rahmen-neu.md`, Ledger
    `.superpowers/sdd/2026-11-25-rahmen-neu/`; Migration 226 `users.ui_frame`,
    `users.ui_areas`; kein neues Recht, Firmenvorgabe mit `system.ui_defaults`):
    zweite Wurzelvorlage `frame.gohtml` (Auswahl `frameTemplateName`, Wächter
    `TestNoDirectBaseRender`), gemeinsame Teile `widgets/frame_shared.gohtml`;
    Bereichsleiste mit 9 Bereichen (`nav_areas.go`, Vorgabe Start, Vorgänge,
    Anlagen, Material …), Favoriten und Reihenfolge je Benutzer (Firmenvorgabe nur
    Reihenfolge), Reiter, Menüband (`ribbon.go`), Strg+K (`/api/palette`,
    Anlagen mit `hasPermRec`), Statusleiste mit Meldungen und Update-Stand
    (`pdh:maint`). Schalter im Benutzermenü (klassisch / neu / wie
    Firmenvorgabe), nicht am Terminal des Systembenutzers (auch am Server
    gesperrt); Firmenvorgabe unter Verwaltung → Gestaltung. Schlussprüfung durch
    Claude und Codex, danach vier Korrekturrunden mit Gegenprüfung (Sicherheit, CSS, JS)
    und Browser-Nachmessung (lokal gerendert, Edge: rund 500 Ansichten, 320–1366
    px, 70–160 %, Fiori/Fluent, hell/dunkel; Kopfleiste: Uhr und Benutzermenü
    immer ganz sichtbar; klassischer Rahmen pixelgleich). Zurückgestellt
    (Ledger): Version/Logo fehlen im neuen Rahmen, feste Ecken/Abstände in
    `frame.css`, Strg+K ohne „Lädt …“/Zeitlimit und mit Rechteabfrage je
    Treffer, gleiche Fehler in „Letzte Meldungen“ nicht zusammengefasst,
    „Update läuft“ schon in der Nachfrage-Phase, Strg+K im eingebetteten
    iframe. Bestand (auch klassisch): Statusleiste und Kopfleiste mit langem
    Titel bei 768 px und Größe 130–160 %. **Auf `main`** (25.11.2026, Merge
    `0943c7f8`) und dem Testverbund (beide Server und Zeuge 0.82.65, Migrationen
    225 und 226, aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft). Am Testverbund
    im Browser geprüft (246 Ansichten): klassisch → neu → klassisch → wie
    Firmenvorgabe; alle 55 Unterseiten der Bereichsleiste bei 390/1366 px ohne
    Fehler und Überlauf; Startseite, Störungen, Anlagen-Detail, Server-Einstellungen
    bei 320–1366 px in Fiori/Fluent, hell/dunkel, dazu 130/160 %; Strg+K mit
    Anlagenpfad, Favorit, Bereiche ordnen, „Wie System“, Statusleiste und
    simulierter Countdown; Neu-anlegen- und Fertigstellen-Assistent geöffnet;
    Prüfkonto zurückgestellt und gesperrt, keine Testdaten. Kleinbefunde (mit Teil 3
    beheben): Balkenbeschriftung „Fertig100 %“ ohne Abstand (frame.css
    `display:block` nimmt das `gap`), „Verwaltung“ in der Leiste gekürzt,
    Statusleiste am Handy ohne Text (pdh.css blendet Status und Fehler aus –
    Entwurf 5.2 verlangt Text), Neu-anlegen-Assistent schließt nach Öffnen über
    „Neu“ nicht per Esc (Fokus außerhalb, Bestand), Schatten der eingeklappten
    rechten Leiste ragt bis 1024 px in den Rand (Bestand). **Nächster Schritt: Teil 3** (Listen
    mit Detail, Vorgangs-Reiter, Vorgänge in Strg+K, „Fertigstellen“ im
    Menüband – Punkt 10.11 des Entwurfs). 10.10.0.202 ist auf 0.82.65
    (26.11.2026 gelesen: Commit `bf7da911`, `migrations_ok`; vom Anwender
    eingespielt).

29. **Rundgang/Wartung pausieren und auf anderem Gerät fortsetzen** (Wunsch des
    Anwenders vom 25.11.2026: „wenn dieses aus mehreren Stationen besteht
    zwischendurch zu pausieren und an einem anderen Terminal, App, Smartphone
    oder in pdh selbst weiter zu machen bis zum Ende“). Erst Entwurf. Bestand
    (Erkundung 25.11.2026): Rundgang = Plan mit `is_round`, Stationen an
    `maintenance_plan_checklists.infrastructure_id`/`maintenance_task_steps.station_infra_id`;
    jeder Punkt, Foto und Material wird sofort gespeichert, der
    Fertigstellen-Assistent springt beim Wiederöffnen zum ersten offenen Punkt.
    Lücken: kein Zustand „pausiert“ („Geht noch weiter“ verlangt Kommentar und
    legt eine Maßnahme an), Zeit/Team/Kommentar nur im Browser bis zum Absenden,
    Terminal findet Rundgänge nur über die Bereichs-Anlage (nicht die Station),
    Terminal-Token 5 min und Kartenwechsel verwirft den Assistenten, App ohne
    Stationen und ohne Zeitbuchung, Schritte werden bis zum ersten Wert bei
    jedem Öffnen neu angelegt (zweites Gerät, Spiegel), keine Sperre (letzter
    Schreiber gewinnt), Zeit an drei Stellen (Timer, `work_sessions`, App).
    Entschieden (Anwender 26.11.2026): **jeder darf weitermachen**, nicht nur
    dieselbe Person (Schichtwechsel). Entwurf und Teil 1 (0.82.115): siehe
    Punkt 60.
31. **0.82.66 Abmelden zieht das Token am Server zurück** (Anwender 25.11.2026:
    „2 ok“; bei der Abnahme von 0.82.65 gefunden: `/logout` löschte nur die
    Cookies, ein kopiertes Token galt bis zum Ablauf). Fingerabdruck (SHA-256
    über Kopf und Inhalt des Tokens, ohne Signatur) in `session_revocations`
    (Migration 227) bis zu dessen Ablauf, gemeinsam für beide Server; 30 s
    Zwischenspeicher je Server (`session_revoke.go`). Geprüft wird in der
    Oberfläche (`sessionToken`, `webActor`) **und an der Schnittstelle**
    (`middleware.Auth` über `SetSessionRevokedCheck`, angemeldet in
    `terminalRoutes`; `apiTokenClaims`). Zurückgezogen wird bei „Abmelden“, bei
    „Zurück zum Systemnutzer“ und am Ende der Kurzsitzung aus dem Leitstand;
    das Token, zu dem zurückgekehrt wird, nie. Jedes Token hat seitdem eine
    zufällige Kennung (`jti`). Nur dieses Gerät, andere bleiben angemeldet; am
    Spiegel (nur lesen) kennt nur dieser Server den Rückzug. Kein neues Recht.
    Schlussprüfung (26.11.2026, Claude und Codex in zwei Runden) fand drei
    wichtige Lücken – Schnittstelle prüfte nicht, Fingerabdruck hing an der
    Schreibweise der Signatur, Schutz des Rückkehr-Tokens verglich den ganzen
    String – alle behoben. **Auf `main`** (26.11.2026, Merge `96d11792`,
    Dauerfreigabe) und dem Testverbund (beide Server 0.82.66, Migration 227,
    aktiv jetzt `pdh-server` 10.10.0.17, Spiegelung läuft, keine Fehler im
    Protokoll). Am Testverbund abgenommen (ohne Browser, mit dem Prüfkonto):
    zwei Anmeldungen ergeben verschiedene Tokens; nach dem Abmelden gilt das
    kopierte Token weder in der Oberfläche (302) noch an der Schnittstelle
    (401, als Bearer und als Cookie), auch nicht mit anderer Schreibweise der
    Signatur und auch nicht direkt am Spiegel; das zweite Gerät bleibt
    angemeldet; Handbuch zeigt den neuen Satz; Prüfkonto wieder gesperrt.
    Zurückgestellt (klein): über 10 000 gleichzeitig geltende Rückzüge im
    Zwischenspeicher eines Servers (dann fragt jede Prüfung die Datenbank);
    Prüfung je Prozess statt je Handler (wie die Terminal-Prüfungen); vor dem
    Update in derselben Sekunde ausgestellte gleiche Tokens; offene
    Live-Verbindungen laufen nach dem Abmelden weiter, bis sie getrennt
    werden. „Überall abmelden“ wäre ein eigener Wunsch. Offen: 10.10.0.202
    (Anwender, mit Sicherung). Tests: `TestUpdateSaveFailsBacksOff` und
    `TestITNetRecipientsFallback` waren nach einem abgebrochenen Testlauf
    einmal rot (Reste in `pdh_test`), danach auf Branch und `main` je dreimal
    grün.
32. **Vorgaben zum neuen Rahmen (Anwender 26.11.2026, „Was unbedingt in die
    neue Optik rein muss“):** Kopfzeile nur noch Logo, Überschrift, Uhr;
    Benutzermenü und Anmelden immer fest links unten; keine Reiterleiste über
    dem Menüband – die Unterseiten eines Bereichs sind Bänder des Menübands;
    Aufteilung `Start` (immer links, Standardfunktionen für alle als Taste
    oder Dropdown: Neu, Suche, Copilot) | Bänder des Bereichs | `Ansicht`
    (Dropdowns Darstellung und Anpassen) | `Einstellungen` (Core- und
    Server-Einstellungen dem Bereich zugeordnet) | `Hilfe`; Reiter
    „Zuweisung“ entfällt (Zuweisen steht in „Start“); Dashboard und Leitstand
    sind Bänder mit Bearbeiten, Speichern, „Als Standard für alle setzen“ je
    nach Recht; der Leitstand erscheint immer ohne Anmeldung und wird im
    mittleren Feld bearbeitet; Copilot und Suche aus „Start“; Zahl der
    angemeldeten Benutzer in der Fußzeile rechts neben der Versionsnummer.
    Ergänzung Zeiterfassung (gleicher Tag): „Zeit starten“ und „Manuell
    erfassen“ immer als Tasten im Band „Start“ (heute nur über die Uhr); die
    Übersicht ist ein neuer Menüpunkt direkt rechts neben „Start“, nur in den
    Bereichen Start und Planung, gegebenenfalls als Verweis (Entwurf 11.9;
    offen: Tasten in jedem Bereich oder nur im Bereich Start).
    **Seitenvorlagen (gleicher Tag):** wenige Vorlagen, die immer wieder
    verwendet werden – Cockpit (Infocockpit), Liste, Detail, Einstellungen,
    Planung/Kalender, dazu als Vorschlag Baum und Dienst; jede Seite gehört
    zu genau einer Vorlage (erste Zuordnung in Entwurf 12.2). Zuordnen unter
    „Ansicht › Anpassen“ wie „Menüband anpassen“ bei Microsoft, dazu eine
    Verwaltungsseite unter „Ansicht“ (Recht `system.ui_defaults`) – ändert
    Festlegung 10.3. **Gebaut wird mit dem Bereich Start zuerst**, danach
    Bereich für Bereich (Entwurf Abschnitt 12; offen: darf jeder Benutzer
    umhängen oder nur die Firma; Vorlagenliste vollständig?).
    **Vorschau bestätigt (26.11.2026: „Passt“)**:
    `docs/superpowers/specs/2026-11-26-rahmen-start-vorschau.html`; dazu
    Rückgängig im Band Start, Nachfrage vor dem Verwerfen, PDH als App ohne
    Browserleisten (Entwurf 11.10–11.12). **Bauplan** `docs/superpowers/plans/2026-11-26-rahmen-start.md`
    (9 Aufgaben, keine Migration, kein neues Recht) – gebaut als **0.82.68**
    (main hatte inzwischen 0.82.67 IT-Abteilungsrechte) auf Branch
    `feature/rahmen-start` („Zeit starten“ fragt „Woran arbeitest du?“ und bucht
    als Zeit ohne Vorgang, weil der Server ein Ziel verlangt; Menüeintrag Leitstand
    öffnet `/leitstand` im selben Fenster, klassisch weiter auf `/global/`).
    Schlussprüfung durch Claude und Codex mit Korrekturrunde. **Auf `main`**
    (26.11.2026, Merge `bd5330d5`) und dem Testverbund (beide Server und Zeuge
    0.82.68, aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft). Am Testverbund im
    Browser geprüft (196 Ansichten: Startseite, Zeiterfassung, Leitstand, Störungen,
    Tickets, Core-Einstellungen, Netzwerk; 320–1366 px, Fiori/Fluent, hell/dunkel,
    160 %): kein Überlauf, keine Skript- oder Konsolenfehler, Uhr und Benutzerknopf
    immer ganz sichtbar, Fußzeile „V0.82.68 · 1/2“; Band Start mit Rückgängig, Neu,
    Zeit starten, Manuell erfassen, Suchen, Copilot; Neu-anlegen-Assistent öffnet,
    Fertigstellen vorhanden; Leitstand eingebettet ohne eigenen Kopf. Die Ecke
    „Anmelden“ für Gäste erscheint erst mit der Firmenvorgabe „neu“ (am Testverbund
    klassisch – nur automatisch getestet). Prüfkonto gesperrt, keine Testdaten.
    Zurückgestellt (klein): Fehlertexte teils technisch, Startseiten-Vorgabe hängt am
    Recht `manage_roles`, langer Firmenname bei 320 px, Zählung der Angemeldeten unter
    Sperre, Schritttexte von Rückgängig nicht übersetzt, Anmelde-Ecke an
    Wandbildschirmen ohne `vollbild=1`, Leerzustand nach Rückgängig, Benutzermenü bei
    320 px und 160 %; nach Weiterblättern im eingebetteten Leitstand trifft „Als
    Standard“ den zuerst gezeigten. Firmenvorgabe am Testverbund seit 26.11.2026
    „neu“ (Anwender: „neu oberfläche ja“); Gäste sehen den Leitstand mit
    „Anmelden“ links unten (390 und 1366 px geprüft). Befunde dabei (mit Teil 3):
    Kopfleiste des Leitstands zeigt rechts noch den alten Knopf „Anmelden“; die
    Ecke deckt am Rand die Legende des Zeitstrahls. 10.10.0.202: Update vom
    Anwender am 26.11.2026 gestartet.
    Als Abschnitt 11 im Entwurf
    `docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md`
    (geht 5.2 vor), Branch `docs/oberflaeche-rahmen-nachtrag` (lokal). Folge:
    **Teilpaket 2b „Rahmen-Umbau“ vor Teil 3**; vorher die klickbare Vorschau
    anpassen und bestätigen lassen. Offen (Anwender): Wohin mit den
    geöffneten Vorgängen als schließbare Reiter (Vorschlag: Dropdown
    „Geöffnet“ in „Start“); Leitstand an Wandbildschirmen weiter Vollbild ohne
    Rahmen?; Benachrichtigungen und Chat in „Start“, Sprache im Benutzermenü?;
    Benutzerzahl für alle sichtbar? Die Regeln im Abschnitt „Kopfleiste“ oben
    gelten bis zum Umbau weiter (klassischer Rahmen: dauerhaft).
30. **Vorgabe Assistenten (Anwender 25.11.2026):** Neu-anlegen- und
    Fertigstellen-Assistent dürfen in keinem Teil der neuen Oberfläche fehlen
    (Entwurf 0.90.0 Abschnitt 10.11, `TestFrameHasWizards`).
33. **0.82.69 Datenbank durchsuchen bei SQL Server** (Anwender 26.11.2026: „ja
    bitte mach das sofort mit vorlagen zum auslesen“; Anlass: auf 202 scheiterte
    die Vorschau von `FaultAreas` mit „Falsche Syntax in der Nähe von "20"“, die
    Verbindung über VPN nach 10.1.3.13 meldete vorher Fehler 18452 „nicht
    vertrauenswürdige Domäne“ mit Benutzer `DOMAIN\user`): TOP statt LIMIT
    (Vorschau und „Werte aktualisieren“), Tabellen immer mit Schema
    (`dbo.Artikel`) samt Sichten, Schlüssel über `OBJECT_ID`, Quelle „Tabelle.Spalte“
    am kürzesten bekannten Anfang zerlegt (alte Zuordnungen lesen wie vorher),
    vier Vorlagen zum Auslesen vorn unter Abfragen › Vorlagen, Hinweis bei 18452
    (`sql_dialect.go`). Labor-SQL-Server: `erp.Artikel` und Sicht
    `dbo.MeldungenOffen` (`deploy/lab/mssql/seed.sql`), Test `TestMssqlBrowseLab`.
    Kein neues Recht, keine Migration. Codex zweimal; zurückgestellt (klein):
    Schemanamen mit Punkt (`[erp.alt]`) bleiben mehrdeutig; neue Zuordnung an
    einer Tabelle mit Punkt im Namen, wenn es zugleich eine Tabelle mit dem
    Anfang davor gibt; MySQL-Vorlagen nur ohne echten MySQL-Server geprüft.
    **Auf `main`** (26.11.2026, Merge `eb661f3f`) und dem Testverbund; 202 hat der
    Anwender selbst eingespielt (0.82.69, `eb661f3f`).
    **0.82.70 Abgleich mit `datetimeoffset`** (Anwender 26.11.2026: „datetimeoffset
    kann nicht verändert werden“ – die Zeitspalte des Fremdsystems auf 202 hat diesen
    Typ, der Abgleich erkannte sie nicht): neue Dialekt-Eigenschaft `InstantColumn`;
    Änderungsspalte gelesen als `CONVERT(datetime2(7), SWITCHOFFSET(…, '+00:00'))`,
    verglichen mit `CAST(@p AS datetimeoffset(7))` (Zeitpunkt, nicht Uhrzeit der
    Zone); Anlagedatum nie über die Zeitzone des Profils umgerechnet
    (`createdInstant`). Labor: `dbo.MeldungenZone`, Test `TestDatetimeoffsetPagingLab`.
    Auf `main` (Merge `221f63e2`) und dem Testverbund.
    **0.82.71 Abgleich-Schritte nach dem Test** (Meldung des Anwenders 26.11.2026:
    „von Test zurück zu Zuordnung … Seite nicht erreichbar“): Test und Schreibversuch
    zeigen ihr Ergebnis unter der Formular-Adresse (`/sync/<id>/test-dry-web`), die
    Reiter verwiesen relativ auf `?tab=…` → GET auf eine POST-Route. Alle 13
    Verweise in den Abgleich-Vorlagen fest auf `/sync/{{$p.ID}}?tab=…`; Wächter
    `TestSyncLinksAbsolute`. Gleiches Muster kann es auf anderen Seiten geben, die
    nach einem Formular direkt rendern statt weiterzuleiten (nicht untersucht).
    Auf `main` (Merge `2850a8fe`) und dem Testverbund (beide Server 0.82.71).
    Offen (Anwender): Quelle aus **mehreren Tabellen** (JOIN oder Sicht) – Abgleich
    liest weiter genau eine Tabelle; Spaltenliste vom Fremdsystem erbeten.
    Danach: Teil 3 „Vorgänge – Liste mit Detail“ (Entwurf
    `docs/superpowers/specs/2026-11-26-vorgaenge-liste-detail-design.md` auf Branch
    `feature/vorgaenge-liste`, lokal; Fragen A–C an den Anwender offen).
34. **Bäume per Ziehen ordnen** (Wunsch des Anwenders 26.11.2026: „im
    Infrastruktur, Lager und IT Stamm per Drag and drop die Topologie
    verschieben“; entschieden: IT = Netzwerk-Topologie, „Sofort nach Nachfrage“,
    „Wer bearbeiten darf“). Entwurf
    `docs/superpowers/specs/2026-11-26-baum-ziehen-design.md` auf Branch
    `feature/baum-ziehen` (lokal): gemeinsamer Baustein `pdh-tree-drag.js`,
    Routen `…/move` bzw. `/it/{id}/uplink`, Rechte `infrastructure.edit`,
    `inventory.edit`, `it.edit` am Knoten und am Ziel (`hasPermRec`); Teil A
    Infrastruktur + Lager ohne Migration, Teil B IT-Netzplan mit `uplink_id`,
    `uplink_port`. Entschieden (26.11.2026: „C A schnell und B später uplink
    ausgelesen bleibt fix … wenn lesen nicht geht manuell … wieder gehen
    nachfragen“): nur umhängen; gelesener Uplink fest, sonst von Hand, beim
    Wiederlesen nachfragen; erst Teil A. **Teil A = 0.82.72 auf `main`** (Merge
    `539fb18a`, Dauerfreigabe; Codex zwei Runden: Wettlauf über Kreuz → Sperre
    `treeMoveMu` für Verschiebungen und die Bearbeiten-Formulare, per `defer`)
    und dem Testverbund (beide Server 0.82.72, aktiv jetzt `pdh` 10.10.0.14). Am
    Testverbund im Browser geprüft (Testknoten `ZZ-…`, danach gelöscht; Prüfkonto
    gesperrt): Infrastruktur ziehen → Nachfrage → verschoben → „Rückgängig“ in
    neuem und klassischem Rahmen; Lager „Verschieben nach …“ mit Suche bzw. Ziehen;
    Fiori/Fluent, hell/dunkel, 390/1366 px. Zurückgestellt (klein): „Rückgängig“
    prüft nur den jetzigen Elternknoten (weg- und zurückverschoben wird nicht
    erkannt); Formular-Wege der Schnittstelle (`/api/v1/…`) nehmen die Sperre
    nicht; nach Wechsel 1366 → 390 px auf derselben Seite kurz Überlauf durch die
    eingeklappte rechte Leiste (frisch geladen keiner). Teil B (IT-Netzplan) später.
35. **Abgleich mit Nachschlagetabellen** (Anwender 26.11.2026: Fault + Tabellen für
    Anlage, Anlagenteil, Stillstandsgrund, Art, Kommentare; Ziel je Ja/Nein-Spalte;
    Meldender als Text; „der Datenimport muss auch schnell durchgehen“). Entwurf
    `docs/superpowers/specs/2026-11-26-abgleich-nachschlagen-design.md`, vom
    Anwender bestätigt („Ok“): Nachschlagen, Ziel je Zeile, Zuordnungslisten für
    Anlage/Anlagenteil/Kategorie/Stillstandsgrund mit Vorschlag, Meldender
    (`reporter_name`), Kommentare herein, Vorlage, Tempo-Ziele (10 000 Zeilen
    < 60 s, Folgelauf < 2 s). Drei Teile – gebaut als **0.82.74** (andere
    Sitzung, 29.11.2026). **0.82.79** (30.11.2026, Merge `9b11d5ac`): die Spalte
    `faults.downtime_reason_id` fehlte (Migration 233) – jeder Abgleich in
    Störmeldungen scheiterte seit 0.82.74; auf 202 vom Anwender einspielen.
    **0.82.80 Störungsregel** (Merge `cd365647`, Migration 234
    `row_target_rule`; auf main und Testverbund): Gruppen mit UND, untereinander
    ODER, Prüfungen wahr/falsch/eins von/keins von/leer/nicht leer, Werte zum
    Ankreuzen über `/sync/{id}/rule-values`; alte Ja/Nein-Profile über
    `EffectiveRowRule`; verknüpfte Zeilen behalten ihre Art (vorher „gelöscht“).
    **0.82.81 Stillstand mit Beginn und Ende** (Branch
    `feature/abgleich-stillstand`, Migration 235: `downtimes.fault_id`, Herkunft
    „sync“): Zielfelder Stillstand Beginn/Ende an der Störmeldung, je Störmeldung
    ein Eintrag in `downtimes` (`syncDowntimeTx`), Ende nachgeführt, ein schon
    gesetztes Ende (Terminal) wird nie geleert; ohne Anlage oder bei laufendem
    Stillstand der Anlage nur Vermerk; die gewünschten Zeiten stehen in
    `faults.sync_downtime_start/_end` und werden nachgeholt. 0.82.80 und 0.82.81
    auf `main` (Merge `80547e91`) und dem Testverbund. **0.82.82**: Karte
    Störungsregel zeigt bei festem Ziel nur einen Hinweis, bei nicht lesbarer
    Quelle eine Warnung (Merge `9b7c3c44`, Testverbund). Im Browser geprüft
    (30.11.2026, Reiter Ziel in 20 Ansichten ohne Überlauf und Konsolenfehler;
    Prüfkonto gesperrt). Am Testverbund ist die Quelle des einzigen Profils nicht
    lesbar und das Profil ein Ticket-Profil: Editor mit Spalten, „Werte aus der
    Quelle laden“ und die Felder Stillstand Beginn/Ende sind dort nicht zu sehen –
    nur automatisch getestet (auch gegen den Labor-SQL-Server). Offen: Abnahme
    auf 10.10.0.202 mit dem echten Fremdsystem (Anwender, mit Sicherung; dort ist
    ab 0.82.79 erst der Abgleich in Störmeldungen wieder lauffähig); echte
    Spaltennamen (Anwender); Frage A/B des Entwurfs. Bekannt: `go vet
    -tags integration ./internal/web` baute seit 0.82.76 nicht (`itoa` doppelt,
    mit 0.82.81 behoben). Test-Hinweis: `jq` für Windows (seit 27.11.2026 installiert) gibt
    CRLF aus – die Zeugen-Tests nutzen `jq --binary`.
36. **Ziel des Anwenders (30.11.2026):** „ein funktionierendes System, welches
    wie beschrieben im neuen Design glänzt, eine Grundeinstellung, die mit
    Widgets angepasst werden kann, Symbolleisten mit Schnellstart-Funktionen,
    die für jeden Bereich eigens ausgewählt werden können“. Checkliste aller
    offenen und teilweise umgesetzten Punkte:
    `docs/superpowers/notes/2026-11-30-checkliste-offene-punkte.md` (dort
    pflegen; Neues am Ende unter D). **0.82.83 Schnellstart je Bereich**
    (`quickstart.go`, Seite `/quickstart`, eigene Auswahl in `users.ui_areas`
    Feld `quick`, Firmenvorgabe `defaults.quickstart` mit `system.ui_defaults`,
    keine Migration). **0.82.84** eigene Symbole je Neu-Art, „Fertig 100 %“.
    **0.82.85 Startseite je Rolle** (`dashboard_roles.go`; eigene → Rolle → Firma →
    Code; Gestaltung → Startseite je Rolle, Recht `system.ui_defaults`; Rolle
    löschen räumt die Vorgabe mit auf). **0.82.86 Widget „Schnellstart“**
    (Schnellstart eines Bereichs als Kacheln). Alle auf `main` und dem
    Testverbund, im Browser geprüft (30.11.2026; Prüfkonto gesperrt, keine
    Testdaten). **0.82.87** Strg+K findet Störungen und Tickets (Abteilungsfilter
    in der Abfrage), Startseiten-Vorschläge je Rolle (nur per Knopf
    „Vorschlag des PDH übernehmen“). **0.82.88/0.82.89** Dropdown „Geöffnet“ im
    Band Start (im Browser je Person, beim Abmelden geleert). Alle auf `main`
    und dem Testverbund, im Browser geprüft. **0.82.90 Dienste im Mittelrahmen**
    (`services.go`, Migration 236, Rechte `services.view`/`services.admin`;
    Codex vier Runden) auf `main` (Merge `94301306`) und dem Testverbund, im
    Browser geprüft (anlegen, Bereich Dienste 390/1366 px ohne Überlauf, Dienst
    im Rahmen, böse Adresse abgewiesen, löschen). Nächstes laut Checkliste:
    Leitstand im Raster und Bereichsübersichten (B), Rückgängig über das
    Dashboard hinaus, übrige Bereiche auf die Seitenvorlagen, feste Farben.
37. **0.82.91 KI-Zugang (MCP)** (Auftrag des Anwenders 30.11.2026: „baue einen mcp
    Agent für das pdh“): das PDH ist MCP-Server – `POST /mcp` (Streamable HTTP ohne
    Ereignisstrom, JSON-RPC, Versionen 2025-06-18 und 2025-03-26) mit den acht
    lesenden Copilot-Werkzeugen, ausgeführt mit Rechten und Abteilungssicht der
    Person (`mcp.go`); persönliche Zugangsschlüssel `pdhmcp_…` auf der Seite
    Verwaltung → KI-Zugang (MCP) (`mcp_tokens.go`, nur SHA-256 gespeichert, 30–365
    Tage, höchstens 20 je Person, 60 Abfragen/min). Migration 237 `mcp_tokens`,
    Rechte `mcp.use`, `mcp.admin` (Kategorie „KI-Zugang“, nur Rollen mit
    `system.manage_roles`). Nur https oder Firmennetz, nie mit `Origin` (Browser).
    Mit behoben: Copilot-Suche scheiterte an `faults.symptoms` (jsonb). Entwurf
    `docs/superpowers/specs/2026-11-30-mcp-zugang-design.md` (mit Prüfergebnis
    und bekannter Grenze: Proxy auf anderem Rechner im Firmennetz). Codex drei
    Runden. **Auf `main`** (Merge `362f0a7c`) und dem Testverbund (beide Server
    0.82.91, Migration 237, Rechte bei admin); abgenommen (Seite in 20 Ansichten,
    Schlüssel anlegen, `initialize`/`tools/list`/`tools/call` über
    `http://10.10.0.15:8090/mcp`, Origin → 403, alte Version → 400, nach
    Zurückziehen 401; Testschlüssel entfernt, Prüfkonto gesperrt). Offen
    (Anwender): Entwurf bestätigen (Rechte nur für admin-Rollen, Laufzeiten,
    Grenze 60/min); Abnahme mit echtem Claude Desktop/Claude Code; 10.10.0.202
    einspielen (mit Sicherung). Später: Stufe 2 schreibende Werkzeuge, OAuth für
    claude.ai-Connectors.
38. **0.82.92 Anlagen-Auswahl überall** (Meldung des Anwenders 30.11.2026: geänderte
    Anlage im Ticket wurde nicht übernommen, „prüfe das durchwegs in allen Fenstern“,
    überall der Infra-Picker): Ursache `type=hidden` + `defaultValue` in `pdhRecSave`
    (jetzt `data-initial`, Picker meldet `change`). Mit behoben: Wartungsauftrag (Anlage
    Pflicht, Kostenstelle blieb nicht), Infobildschirm-Folie und Efficio (Wahl ging ohne
    Knopf verloren), Abgleich-Zuordnungslisten (Speichern löschte Zuordnungen außerhalb der
    Auswahl), Copilot-Messwerte ohne `import.read`. Picker neu in Rundgang-Stationen,
    Leitstand „Neu anlegen“ (eigener Baum aus `/global/data`), Infrastruktur
    (Übergeordnet), Zeiterfassung (Eintrag bearbeiten), Filter „Anlage“ (kompakte Form),
    Projekte (Karte „Anlage“, `POST /projects/{id}/infrastructure`), Import-Zuordnungen
    („Anlage ändern“, `POST …/mappings/{mid}/infrastructure`). Rechte der Ziel-Anlage je
    Abteilung überall; Anlage ganz entfernen nur mit Recht überall oder Gruppe mit
    Abteilung. Keine Migration. Codex fünf Runden; bekannte Grenzen: `/api/v1`-Wege ohne
    `treeMoveMu`, Abteilungswechsel im selben Augenblick wie das Löschen einer Zeitbuchung,
    Abgleich-Profil und Feldzuordnungen außerhalb der Listen-Transaktion, Liste der
    Zeiterfassung zeigt mit „Zeiten aller sehen“ in einer Abteilung weiter alle Buchungen
    (Bearbeiten/Löschen fremder Abteilungen wird abgelehnt). **Auf `main`** (Merge
    `11160ad1`) und dem Testverbund (beide 0.82.92); abgenommen (Anlage im Ticket ändern →
    gespeichert, Historie mit Pfaden; 9 Seiten × 3 Breiten × Fiori/Fluent × hell/dunkel =
    108 Ansichten ohne Überlauf und Konsolenfehler; Testdaten entfernt, Prüfkonto gesperrt).
    Offen: 10.10.0.202 (Anwender, mit Sicherung).
39. **0.82.93 Board per Ziehen** (Wunsch 30.11.2026; Entscheidungen „1 h bei jedem
    Verschieben“, neues Recht `work.board_move` für Admin und Manager, eigene = zugewiesen/
    verantwortlich/Gruppe, Abfrage: Text und Zeit Pflicht, Material beim Abschließen):
    Entwurf `docs/superpowers/specs/2026-11-30-board-ziehen-design.md`. Migration 238,
    Routen `/work/{kind}/{id}/move` und `/work/{kind}/move` (`work_move.go`),
    `pdh-board.js`, Assistent mit Ziel (`completion.go`), bedingter Abschluss
    `ResolveFrom`/`ErrAlreadyClosed`, Ersatzteile in einer Transaktion
    (`inventory.BookInTx`) und fester Reihenfolge. Codex vier Runden. **Auf `main`**
    (Merge `ba8cdea6`) und dem Testverbund (beide 0.82.93, aktiv `pdh-server` .17, Recht
    bei admin und manager); abgenommen (Ziehen nach „In Arbeit“, Mehrfachauswahl zweier
    Karten nach „Wartet“, je 1 h gebucht = 180 min, 20 Ansichten ohne Überlauf und
    Konsolenfehler; Testdaten entfernt). Nicht im Browser gesehen: Weg ohne Recht über den
    Assistenten und Ziehen nach „Erledigt“ (nur automatisch getestet), Touch an echtem
    Gerät. Bekannte Grenzen: Sperre je Prozess, ConsumeReservations in eigener
    Transaktion, Kopien der Board-Maßnahme in verknüpften Vorgängen bleiben bei einer
    Rücknahme. Tests auf `main` rot (Integration, nicht aus diesem Paket):
    `TestTerminalPlanMaintenance*`, `TestTerminalRolePermissions`. Offen: 10.10.0.202.
40. **MCP hilft bei Import/Export** (Wunsch 30.11.2026): Bestandsaufnahme fertig (Werkzeuge
    der Verbindungsseite, Vorschläge mit „Übernehmen“ im PDH, Schwärzen der Zugangsdaten).
    Entschieden (Anwender 30.11.2026): Zuordnungen direkt anlegen, Fremddatenbank lesen
    (freies SELECT nur mit Nur-lesen-Login), Abgleich-Vorlage für beide Richtungen mit
    Vorschlägen, Trockenlauf und Schreibversuch (außer Fremd-Trigger), Scharfschalten durch
    einen Menschen im PDH; neue Zeilen im Fremdsystem später; keine Tabellen durch die KI,
    stattdessen Feldsätze vorschlagen (benannt nach dem Fremdsystem) und Feldwerte setzen.
    Entwurf `docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md` = **0.82.94**, gebaut auf
    `feature/mcp-abgleich` (Migration 239 `mcp_write`: Rechte `mcp.write`, `mcp.read_external`,
    `mcp_tokens.scope`, Tabellen `mcp_calls`, `sync_templates` (ON DELETE CASCADE je Abteilung),
    `mcp_proposals`, `field_sets.source_ref/source_label`). Werkzeug-Verzeichnis `mcp_registry.go`
    (jede Datei meldet ihre Werkzeuge per `mcpRegister` an; Sichtbarkeit nach Schlüssel-Art und
    Rechten, Takt 60/10/20, Protokoll mit Erlaubnisliste aus dem Schema, `request_id` je Person und
    Werkzeug innerhalb der Aufbewahrung einmalig); `mcp_io.go` (Import/Export, `io_mappings_create`),
    `mcp_db.go` (Fremddatenbank; freies SQL nur mit bei jedem Aufruf geprüftem Nur-lesen-Login,
    Sichtprüfung fail-closed), `mcp_sync.go` + `sync_templates.go` (Vorlagen auch in der Oberfläche,
    Entwurf, Vorschläge, Tests, Freigabe-Anfrage – alles mit Fremd-DB braucht `mcp.read_external`;
    `Store.Arm` nur aus `sync_ops.go`), `mcp_fieldsets.go` (Vorschlag → Seite `/ki-vorschlag/{id}`,
    `fieldset_values_set`); Protokollansicht auf `/mcp-zugang` mit `mcp.admin` überall. Codex fünf
    Runden. Bekannte Grenzen: `request_id` freiwillig; Wiederholung liefert die eigene frühere
    Antwort ohne neue Datensatzprüfung; Feld `error` von Trockenlauf/Schreibversuch kann
    Treibermeldungen enthalten; Wartungsbeginn mitten im Stapel (höchstens eine gemeldete Zeile);
    Restfenster zwischen Prüfung `import.read` und INSERT einer Export-Zuordnung (eine Zeile, ganz
    schließen nur mit `FOR SHARE` in `bulkExportMappings`); Sichtprüfung im Zweifel zu streng, keine
    Tabellenwertfunktionen/Synonyme; Geheimnisse anderer Quellverbindungen in `export_sources`;
    kein Labor-MySQL (MySQL-Regeln nur per Unit-Test). Mit behoben: Farbvergabe der Anlagen
    (`plantColors`) suchte ab rund 300 Anlagen endlos – Leitstand und Kennzahlen-Folien hingen
    (`TestTerminalStatsSlides` hing auf `main`). **Auf `main`** (Merge `3c9a84de`) und dem
    Testverbund (beide 0.82.94, Migration 239, Rechte da, aktiv `pdh-server` .17); abgenommen
    (Schlüssel „nur lesen“ 27 Werkzeuge, „lesen und schreiben“ 36; Leseschlüssel lehnt
    `fieldset_propose` ab; Vorschlag über `/ki-vorschlag/{id}` angesehen und verworfen; Knopf „Als
    Vorlage speichern“ am Profil; Protokoll ohne Klartext der Angaben; 80 Ansichten ohne Überlauf und
    Konsolenfehler; Schlüssel zurückgezogen → 401, Prüfkonto gesperrt). Offen: Abnahme mit echtem
    Claude Desktop/Code, 10.10.0.202 (Anwender, mit Sicherung).
41. **Paket „Vorlagen und Buchung“** (Anwender 30.11.2026: „Vorlagenliste und Buchungsseite –
    alles zusammen“, Schnitt in acht Teilpakete ab 0.82.95 „Passt“; „Funktion und Optik … an das
    PDH 0.90.0 Artefakt halten“): Seitenaufbau-Liste, Baustein Liste mit Lagerbewegungen und
    Zeitbuchungen, Material buchen, weitere Aktion-Seiten, Vorlagen (Inhalt), Korrektur mit Grund
    und echtes Umbuchen/Storno, Zuordnen mit „wer und wann“, danach Freigabe der Zeiten, Inventur,
    Druck, Textbausteine, Ressourcen buchen und Lizenzen (zu entscheiden). Entwurf
    `docs/superpowers/specs/2026-11-30-vorlagen-buchung-design.md` und klickbare Vorschau im
    Artefakt „PDH 0.90.0 – klickbare Vorschau“ (Version 2 mit den neuen Seiten). **Vom Anwender am
    30.11.2026 bestätigt („Passt“) – alle elf Empfehlungen aus Abschnitt 6 gelten** (ein Weg
    Material buchen; Terminal mit `inventory.book`; altes Checklisten-Modul entfällt nach
    Datenübernahme; Umbuchen `inventory.book`, Storno `inventory.correct`; Freigabe der Zeiten
    später; Zuordnen = Menüeinträge, Bänder, Seitenaufbau je Seite, Schnellstart, „wer und wann“
    ohne Verlauf; Ressourcen Räume/Fahrzeuge/Geräte/Messmittel ohne Freigabe; Lizenzen =
    Software-Lizenzen; Vorlagen löscht der Bereichsadministrator der Fachseite, `templates.admin`
    nur für Office/Signaturen; Bewegungen ohne Anlage für `inventory.view` überall; Nachtragen
    7 Tage mit `inventory.book`, älter `inventory.correct`, Grund Pflicht). Der Rahmen bleibt wie
    am 26.11. gebaut, nur die Inhaltsseiten folgen dem Artefakt.
    **Paket 1 = 0.82.95 Seitenaufbau-Liste** auf Branch `feature/seitenaufbau-liste`: Register
    `pageTemplateDefs`/`pageTemplateOf`/`pageExtraUses` (jede Seite genau eine Vorlage, auch Detail,
    Aktion, Druck; `TestEveryPageExactlyOneTemplate`), Seite Verwaltung → Seitenaufbau
    (`/admin/gestaltung/seitenaufbau`, `ui_layout.go`, Recht `system.ui_defaults`), Menü Ansicht →
    Oberfläche, toter Weg `POST /inventory/book-web` entfernt (`TestNoBookWebRoute`). Keine
    Migration, kein neues Recht. Vorlage einer Seite nach Adresse (`templateForRequest`,
    `BaseData.reqPath`); `TestDetailPrintRoutesRegistered` verlangt jede Detail-/Druck-/Buchungsroute
    im Register. Codex zwei Runden, Workflow-Prüfung (4 Blickwinkel, Gegenprüfung). **Auf `main`**
    (Merge `cc55ff2a`) und dem Testverbund (beide 0.82.95, aktiv `pdh` .14); abgenommen (60 Ansichten
    ohne Überlauf und Konsolenfehler, Menüband behält `?v=`, Hinweis Rüstzeiten-Auswertung „Cockpit“;
    Prüfkonto gesperrt).
    **Paket 2 = 0.82.96** Baustein Liste, Lagerbewegungen, Zeitbuchungen auf Branch
    `feature/baustein-liste` (keine Migration, kein neues Recht): Baustein `list_block.go`
    (Zeitraum `listDateRange`, Gruppen `groupRowsByInfra` – auch für die Vorgangsliste –,
    CSV `writeListCSV` mit Zahlen ohne Formelschutz, Menüband-Gruppe `listBandGroup` mit den
    Tasten der Vorlage Liste, `pdh-list.js` Spalten/Drucken, Druck ohne Rahmen), Seite
    `GET /inventory/movements` (`stock_movements_list.go`; Abteilung über die Anlage der
    Buchung oder ihres Vorgangs, ohne Anlage nur mit Recht überall, eigene immer;
    Vorgangstitel nur mit Recht für die Art in dessen Abteilung und Vorgangssicht), `/time`
    neu (`time_list.go`; Sichtbarkeit in der Abfrage, Bearbeiten je Buchung, Summen per SQL
    über alle Buchungen, Reiter Läuft/Unbestätigt/Vergessen, Export auch der vergessenen
    Arbeit, Export über 50 000 Zeilen abgewiesen), Menü „Zeitbuchungen“, Verweis auf der
    Teileseite. Codex drei Runden, Workflow-Prüfung (4 Blickwinkel, 19 bestätigte Befunde,
    alle eingearbeitet). Bekannt: die Gruppe *Buchen* im Menüband der Lagerbewegungen kommt
    mit Paket 3; Herkunft „App“ fehlt (die App bucht keine Zeiten); Sicht auf Vorgänge nutzt
    `deptScopeFor` (bei Datenbankfehler offen, Bestand); `TestAlarmRecipients` ist im vollen
    Lauf ab und zu rot (einzeln grün, Restdaten). **Auf `main`** (01.12.2026, Merge
    `5bf2663d`, Dauerfreigabe) und dem Testverbund (beide 0.82.96, aktiv jetzt `pdh-server` .17);
    abgenommen: Zeitbuchungen mit 13 echten Buchungen (Gruppe, Summen, alle Reiter, Zeitstrahl-
    Hinweis bei einem Jahr, Druckansicht ohne Rahmen), Lagerbewegungen nur leer (am Testverbund
    keine Ersatzteile – Liste mit Daten, Detail daneben und Verweis von der Teileseite nur
    automatisch getestet), Spaltenwahl samt Merken und Fokus, Exporte; je 20 Ansichten ohne
    Überlauf und Konsolenfehler; Prüfkonto gesperrt. Offen: 10.10.0.202 (Anwender, mit
    Sicherung).
    **Paket 3 = 0.82.97 Material buchen** (Entscheidungen 01.12.2026: Nachtragen
    entfällt; Terminal-Recht, Karte bucht; Dialog weg, Schnittstelle gehärtet;
    Rückgabe auch bis 90 Tage nach Abschluss): Seite `GET/POST /inventory/book`
    (`material_book.go`, `pdh-book.js`), Buchungskern `inventory.BookBatch`
    (alle Positionen in einer Transaktion, Teile in fester Reihenfolge gesperrt,
    Inventursperre `pg_advisory_xact_lock` gegen den Inventurstart, Einmal-Kennung
    in `request_once`), Terminal mit Schalter `fn_material` und Karte
    (`systemBookOK` auf allen Buchungswegen), alte Wege umgeleitet bzw. entfernt,
    `POST /api/v1/inventory/book` über `InventoryBookAllowed`. Migration 240
    (`inventory.book` für die Rolle terminal und für Inhaber von `inventory.edit`).
    Workflow-Prüfung (30 Befunde) und Codex in sechs Runden, alles Wichtige
    behoben. **Auf `main`** (Merge `d953d3cc`) und dem Testverbund (beide 0.82.97,
    aktiv jetzt `pdh` .14, Migration 240 und Recht da); abgenommen mit Testteil
    `ZZ-MB97` (Scan → Zugang 3 gebucht, Entnahme 99 gesperrt, Verlauf zeigt die
    Buchung; 60 Ansichten ohne Überlauf und Konsolenfehler; Testdaten entfernt,
    Prüfkonto gesperrt). Nicht im Browser gesehen: Terminal mit Karte, Rückgabe
    und Reservierung (nur automatisch getestet). Kleinbefunde: die Seite hat noch
    eine eigene Überschrift; die Statusleiste zeigt eine Warnung mit „100 %“-Balken.
    Bekannt rot im vollen Lauf, einzeln grün: `TestCategories`,
    `TestWatchUnknownNoAlarm`. Offen: 10.10.0.202 (Anwender, mit Sicherung).
    **Danach zuerst (Anwender 01.12.2026, nach Paket 2): Umbau aller Seiten auf
    „Baum und Detail“** – Entwurf
    `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`,
    Vorschau-Artefakt „PDH – Seitenaufbau Baum und Detail“: links der Baum der
    Seite mit den Einträgen als Blättern (Vorgänge → Infrastruktur, Lager →
    Lagerorte, Core → Einstellgruppen, keine Kacheln), Mitte das Detail
    (bearbeitbar nach Recht), Menüband mit allen Funktionen (ohne Recht
    ausgegraut, Bereiche ohne Sicht unsichtbar), Reiter im Band und als Auswahl,
    Standard immer die Liste, keine doppelte Überschrift, globales Suchfeld im
    Menüband. Entschieden: Raster umfasst **auch Baum und Detail**; Baum **immer
    vollständig**, Kürzen nur auf Wunsch; erst dieser Umbau (Pakete 1 Baustein +
    Vorgänge, 2 Material, 3 Verwaltung, 4 Rastermodus, 5 übrige Bereiche), danach
    die Pakete 4–8 von „Vorlagen und Buchung“. Nächstes: Plan für Paket 1.
42. **Baum und Detail Paket 1 = 0.82.98** (Baustein + Vorgänge; Plan
    `docs/superpowers/plans/2026-12-01-baum-detail-paket1.md` mit Gegenprüfung,
    Branch `feature/baum-detail`, lokal; keine Migration, kein neues Recht): im
    neuen Rahmen zeigen Störungen, Tickets, Aufgaben, Wartung und Rüstzeiten links
    den Anlagenbaum mit den offenen Vorgängen (`work_tree.go`, `buildWorkTree`,
    Vorlage `widgets/work_tree.gohtml`, `pdh-tree.js`, `worktree.css`), die Mitte
    Liste oder Vorgang; Liste ist Standard (`workRouteFrame`), Dashboard/Board/Regeln
    unter *Ansichten*. Menüband je Vorgang (`work_ribbon.go`, Rechte in
    `work_frame.go`/`buildWorkRecActs` wie der Server: Fertigstellen =
    `EditPerm ∨ completionInvolved`, Zuweisen/Status = Gate mit `recordInvolved`
    über `k.Module`); graue Tasten mit Grund (`ribbonItem.Why`, per Tab
    erreichbar), Suchfeld im Band (`searchCtl` in `pdh-frame.js`) samt Ersatzteilen
    (`paletteParts`), *Ansicht › Baum: Vollständig | Nur Anlagen* je Benutzer
    (`users.ui_areas` Schlüssel `tree`), Gruppe *Liste* mit Spalten/Drucken/CSV.
    Klassischer Rahmen Byte für Byte gleich (`TestClassicWorkContentUnchanged`,
    Goldens `testdata/classic_work_*.golden`; einzige bewusste Änderung:
    `data-rec-field` an Zuständig/Status). **Auf `main`** (02.12.2026, Merge
    `1e791567`, Dauerfreigabe) und dem Testverbund (beide Server 0.82.98, aktiv jetzt
    `pdh` 10.10.0.14, Spiegelung läuft, keine Fehler im Protokoll). Lokal im Browser
    geprüft (780 Ansichten ohne Befund); am Testverbund nur `/health` und Protokoll,
    keine eigene Browserprüfung. Schlussprüfung Claude + Codex mit Korrekturrunde. Befunde (Bestand, nicht behoben): Papierkorb am Ticket
    (`hx-delete="/tickets/{id}"`) hat keine Route – im Band nicht angeboten,
    Entscheidung des Anwenders offen (entfernen oder Löschen für `tickets.admin`);
    Löschen bei Störung/Aufgabe gibt es im Web nicht (im Band weggelassen);
    `/time/start-web` und `/<art>/{id}/time/start` prüfen kein Recht am Vorgang;
    `workInfraLabel` nennt den Pfad aus `?infra=` ohne Sichtprüfung (klassisch).
    Lücken (später, Vorschlag mit Paket 4): Felder ohne Recht schreibgeschützt mit
    Hinweis, Nachladen ohne Neuladen, 12-Spalten-Raster zum Anpassen.
    Startseite (Bestand, nicht aus diesem Paket): ein Widget zeichnet ein SVG mit
    Breite −20 (Konsolenfehler „<rect> attribute width: A negative value“), bei
    1366 und 320 px gesehen.
    **0.82.99 Kurzdetail aufklappen** (auf `main`, 02.12.2026, Merge `7e248f39`, und dem Testverbund: beide Server 0.82.99, aktiv jetzt `pdh-server` 10.10.0.17; Branch `feature/kurzdetail`) (Anwender 02.12.2026: „Die
    Detailansicht soll immer unter dem Listeneintrag aufklappen, Schaltflächen
    befinden sich in der Symbolleiste“; gewählt „Nur Kurzdetail aufklappen“ und
    „Erst mergen, dann 0.82.99“): Klick auf eine Zeile der Liste bzw. einen Vorgang
    im Baum klappt unter der Zeile eine Kurzansicht auf (Eckdaten, Beschreibung,
    letzte Maßnahmen); die volle Detailseite per Doppelklick oder „Öffnen“ im
    Menüband; alle Knöpfe im Menüband für die aufgeklappte Zeile. Umsetzung:
    `/work/{art}/{id}/brief` (`work_brief.go`, Sicht wie die Detailseite) liefert
    Kurzansicht und die Band-Gruppen „Bearbeiten“/„Vorgang“ (`frame-ribbon-group`),
    `pdh-tree.js` tauscht sie im Band `data-ribbon-page` und stellt sie beim Zuklappen
    wieder her; Blätter → `?tab=items&open=<id>` (`workLeafURL`); Bearbeiten/Zuweisen/
    Drucken/Reiter führen zur Detailseite (`?tab=edit`, `?print=1`). Kein neues
    Recht, keine Migration. Vor Paket 2.
    Mit 0.82.99 auch die **Ansichtslücke im Lager** schließen (Anwender: „Sofort“):
    `Inventory`, `PartDetailPage`, `StoragePage` prüfen am Server kein Ansichtsrecht.
    **Paket 2 Material** (Bestandsaufnahme
    `docs/superpowers/notes/2026-12-02-material-bestandsaufnahme.md`), entschieden
    02.12.2026: Lagerorte bekommen eine Abteilung (vererbt, Migration), Teile gelten
    dort, wo sie liegen; Umbuchen und Inventur als eigene Aktion-Seiten im Band
    „Buchen“.
43. **Rechtskataster im Bereich Wissen** (Wunsch des Anwenders 02.12.2026, als Ziel
    aufgenommen, nicht begonnen): Startbestand Maschinen – Maschinenrichtlinie
    2006/42/EG (bis 19.01.2027) und Maschinenverordnung (EU) 2023/1230 (ab
    20.01.2027) –, erweiterbar um DGUV-Vorschriften (früher BGV), VDE, BetrSichV,
    TRBS und Abnahmen; Feld „Grundlage“ der Prüfpflichten wählt einen Eintrag.
    Entschieden (02.12.2026, „1ok, 2ok, 3ok“): eigene Rechte `legal.view`,
    `legal.edit`, `legal.admin`; das PDH liefert Einträge mit (EU-Recht mit Link,
    DIN/VDE nur Verweis und Kurzfassung, kein Normtext); gebaut im Umbau „Baum und
    Detail“ Paket 5 als Baum-und-Detail-Seite. Erinnerung an die verantwortliche
    Person je Vorschrift (aus dem Benutzerstamm), Zeitpunkt nach Prüfzyklus
    einstellbar wie bei den Prüfpflichten der Anlagen. Einzelheiten in der Checkliste
    `docs/superpowers/notes/2026-11-30-checkliste-offene-punkte.md`, Abschnitt F.
    Erst Entwurf, vom Anwender bestätigen lassen.

44. **Baum und Detail Paket 2 Material = 0.82.100** (Plan
    `docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md`, Ledger
    `.superpowers/sdd/2026-12-02-baum-detail-paket2-material/`, Branch
    `feature/baum-detail-material`; Migration 241: `storage_nodes.department_id`,
    Sichten `storage_department` und `spare_part_department`; kein neues Recht):
    Ersatzteile, Lager und Lagerbewegungen zeigen im neuen Rahmen links den
    Lagerortbaum (gemeinsamer Baum `tree_frame.go`, `stock_*.go`), ein Klick auf ein
    Teil klappt die Kurzansicht `/inventory/{id}/brief` auf, Menüband „Lager“,
    Lagerorte per Ziehen ordnen, Abteilung der Lagerorte (vererbt, Teile gelten dort,
    wo sie liegen), Export und Spaltenwahl der Teileliste. Rechte je Datensatz mit
    `hasPermRec` (Sicht in Liste, Baum, Kurzansicht, Detail, Bewegungen, Strg+K,
    Etiketten, Inventur; Buchen in der Abteilung des Orts). Entscheidungen des
    Anwenders 02.12.2026 (Plan-Ende, Entwurf Abschnitt 7): Feld „Abteilung“ in beiden
    Oberflächen; Bestand an Orten fremder Abteilungen als Menge mit „Lagerort einer
    anderen Abteilung“ ohne Pfad; Lagerbewegungen sichtbar, wenn Anlage oder Ort in
    der eigenen Abteilung liegt; oberster Lagerort ohne Abteilung nur mit Recht
    überall (mit `inventory.create` in der Abteilung genügt es sonst); Startseiten-
    Widgets mit Abteilungsfilter. **Auf `main`** (02.12.2026, Merge `1d229f3b`,
    Dauerfreigabe) und dem Testverbund (beide Server 0.82.100, Migration 241, aktiv
    jetzt `pdh` 10.10.0.14, Spiegelung läuft, keine Fehler im Protokoll); lokal im
    Browser geprüft (Prüfdatenbank mit eingeschränkter Testrolle), am Testverbund keine
    eigene Browserprüfung (dort keine Ersatzteile und keine Rolle mit Lagerrecht nur in
    einer Abteilung). Offen: 10.10.0.202 (Anwender, mit Sicherung; vorher dort Rollen
    mit Lagerrechten nur in einer Abteilung ansehen). Bekannte Befunde, nicht behoben (die
    Lesewege der Schnittstelle sowie Copilot und KI-Zugang sind mit 0.82.106 geschützt,
    Punkt 50): Kanban, Beschaffung und Bestellvorschlag prüfen mit `hasPerm` statt
    `hasPermRec`; der Lieferschein bucht mit `inventory.edit`; die schreibenden
    Prüfungen mit `hasPermRec` lassen bei einem Datenbankfehler offen (Bestand).
    Schlussprüfung (Claude und Codex) mit Nachbesserung erledigt (Bericht
    `.superpowers/sdd/2026-12-02-baum-detail-paket2-material/final-fix-report.md`):
    Schnittstelle legt Lagerorte nur mit Recht in der Abteilung an (Gate-Regeln,
    oberster Ort `gateEverywhere`), Inventur buchen je Teil wie Einzelbuchung
    (`StocktakeBookAllowed`), Buchen-Taste mit festem Ort nach `bookAllowedAt`,
    Kopie ganz oben und Anlage am Teil entfernen nur mit Recht überall. Geparkt:
    Wettläufe zwischen Prüfung und Schreiben bei paralleler Umorganisation (Abteilung
    oder Lage eines Orts ändert sich zwischen Rechteprüfung und Buchung bzw.
    Inventur-Buchung; Sperre `treeMoveMu` nur für Verschieben/Bearbeiten, je Prozess);
    Inventur buchen prüft die Zeilen vor `BookStocktakeSession` ohne Sperre – wer
    parallel selbst zählt, kann im engen Fenster eine Zeile umsetzen (mit 0.82.103
    behoben: prüfen und buchen in einer Transaktion über gesperrten Zeilen);
    Tiefengrenze 50 in den Sichten `storage_department`/`infrastructure_department`
    (tiefere Ketten erben keine Abteilung). Mit 0.82.106 erledigt: Anlage eines Teils
    über die Schnittstelle, Namen fremder Orte in `checkStructure`, `isError` im
    klassischen Lager.
    **0.82.103** (Umbuchen und Inventur als eigene Seiten, `inventory.book` zum
    Zählen, `inventory.correct` zum Buchen der Differenzen) ist gebaut, siehe Punkt 47.

45. **0.82.102 Archivierte Vorgänge an der Anlage, zurückholen** (Wunsch des
    Anwenders 02.12.2026: „archivierte Vorgänge sollen weiterhin im Anlagenstamm
    sichtbar sein, nun eben nicht bearbeitbar; Admins und Manager können den Status
    ändern, um sie aus dem Archiv zurückzuholen und nachträglich zu bearbeiten“).
    Entschieden (02.12.2026, alle Empfehlungen): sichtbar auf der Anlagenseite (neuer
    Reiter „Vorgänge“, offen und archiviert, filterbar) **und** im Vorgangsbaum (Ansicht
    „Archiv“ zeigt abgeschlossene unter ihrer Anlage), nur lesend; neues Recht
    „Vorgänge aus dem Archiv zurückholen“ je Art (Störungen, Tickets, Aufgaben,
    Wartung) mit Abteilungsebene, per Migration an Admin und Manager; beim
    Zurückholen Status wählen (z. B. Offen, In Arbeit) und Grund eintragen, beides in
    der Historie, danach normal bearbeitbar. Kommt nach dem Abgleich (0.82.101, Punkt 46) und **vor**
    Umbuchen/Inventur (0.82.103). Dazu (Anwender 02.12.2026): **automatische Archivierung** – ein
    abgeschlossener Vorgang wird nach einer je Vorgangsart einstellbaren Zahl von Tagen
    archiviert (setzt `archived_at`, das es an Störungen, Tickets, Aufgaben, Wartung,
    Rüstzeiten schon gibt), Vorgabe **10 Tage**; Einstellung vermutlich unter „Regeln &
    Einstellungen“ der Art (im Entwurf klären: Recht, 0 = nie, Lauf im Tagesjob, nicht
    am Spiegel). **Gebaut auf Branch `feature/archiv-zurueckholen`** (02.12.2026, lokal;
    Migration 248 `248_archive_reopen`, Rechte `tickets.reopen`, `faults.reopen`,
    `tasks.reopen`, `maintenance.reopen`, `setup.reopen`, `downtime.reopen` an Admin und
    Manager; Tage bis Archiv je Art, Vorgabe 10, 0 = nie; Ledger
    `.superpowers/sdd/2026-12-02-archiv-zurueckholen/`). Schlussprüfung (Claude und
    Codex) mit Schlusskorrektur und zwei Zusatzrunden erledigt; dabei mit behoben:
    Zuweisen, Board-Verschieben, Planer und Checklisten prüfen jetzt die Abteilung des
    Vorgangs (vorher gar nicht – Rollen mit Rechten nur in einer Abteilung am Testverbund
    beobachten). Geparkt (Ledger): Fenster zwischen Archivprüfung und Schreiben (der
    Tageslauf archiviert genau dazwischen); Archivstatus über eine bekannte Anhangs- oder
    Zeitbuchungs-Kennung erkennbar; 503-Zweig der Sperre ohne eigenen Test. **Auf `main`**
    (03.12.2026, Merge `646f2312`) und dem Testverbund (beide Server 0.82.102, Migration
    248, 6 Rechte bei admin und manager, aktiv jetzt `pdh` 10.10.0.14). Im Browser
    geprüft (72 Ansichten ohne Überlauf und Konsolenfehler; Schreibschutz 423, Reiter
    „Vorgänge“ an der Anlage, Ansicht „Archiv“, beide Wege des Zurückholens samt Historie,
    Tage bis Archiv überall 10; Testdaten entfernt, Prüfkonto gesperrt). Kleine Befunde,
    mit 0.82.103 behandelt: Die Taste „Archivieren“ gibt es seit 01.10.2026 in keinem
    Rahmen mehr (nur noch die Route `POST /records/{art}/{id}/archive`) – **entschieden
    (Anwender 03.12.2026: „Lassen wir so“): Sie kommt nicht zurück**, das Handbuch nennt
    sie nicht mehr; sofort archiviert nur das Verwerfen im Leitstand und das Verwerfen
    einer Aufgabe, sonst der nächtliche Lauf. Reiter „Vorgänge“ bei 390 px: Zeilen stehen
    jetzt untereinander, nichts mehr abgeschnitten. Nicht im Browser gesehen: Nachtlauf 02:30,
    Zurückholen bei den übrigen Arten, Rolle ohne Zurückhol-Recht. Offen: 202 (Anwender,
    mit Sicherung). Bestand, nicht aus diesem Paket:
    Kalender-Verschieben von Tickets, Störungen und Wartung scheitert (Postgres 42883; mit 0.82.113 behoben);
    die Anlagen-Historie zeigt Vorgänge ohne Ansichtsrecht der Art (mit 0.82.113 behoben); die Schnittstellen
    `/api/v1/attachments/{id}` und `/api/v1/time/{id}` prüfen die Abteilung des Vorgangs
    nicht (auch bei offenen Vorgängen). Frage an den Anwender: einmalige Nachtragsfrist
    für Vorgänge, die in den 10 Tagen vor dem Update erledigt wurden (Empfehlung ja)?

46. **0.82.101 Abgleich: Regel-Liste je Zielart, rückwirkend umwandeln, Beendigung,
    Zuständigkeit nach Kategorie, Kommentare** (Wünsche des Anwenders 02.12.2026,
    „Direkt nach 0.82.100“): Entwurf
    `docs/superpowers/specs/2026-12-02-abgleich-zielart-design.md` (Abschnitte 1–7
    entschieden), Bestand `docs/superpowers/notes/2026-12-02-abgleich-zielart-bestand.md`.
    Regel-Liste (erste passende Regel) für Störung, Ticket, Rüstzeit, Stillstand und
    „Ordnung & Sauberkeit“ (wie Rüstzeit, getrennt ausgewertet, ohne Höchstdauer);
    rückwirkend umwandeln mit Vorschau (alles mitnehmen, alter Vorgang mit
    Weiterleitung, still); „Beendet am“ aus dem Fremdsystem setzt fertig mit diesem
    Datum ohne Material/Zeit, Reservierungen frei, geleertes Datum öffnet wieder;
    Kategorie → Gruppe/Abteilung/Person an der Kategorie und in der Zuordnungsliste
    (Liste geht vor); Kommentare aus zweiter Tabelle (Störungs-ID, Benutzer, Zeit)
    über eine Regel je Spalte → Maßnahme/Ursache/Kommentar (Vorgabe Kommentar).
    **Gebaut** (02.12.2026) auf Branch `feature/abgleich-zielart` (lokal;
    Migrationen 242–247 – 247 `sync_profiles.comments_from` für stille alte
    Kommentare nach dem Update und Index der gesendeten Kommentare –, kein neues
    Recht; Schlusskorrektur `.superpowers/sdd/2026-12-02-abgleich-zielart/final-fix-report.md`; Plan
    `docs/superpowers/plans/2026-12-02-abgleich-zielart.md`, Ledger
    `.superpowers/sdd/2026-12-02-abgleich-zielart/`; Handbuch, Änderungsprotokoll
    und Übersetzungen nachgezogen). Schlussprüfung (Claude und Codex) mit
    Schlusskorrektur, Zusatzrunde und letzter Runde erledigt. Lokal im Browser
    geprüft gegen den Labor-SQL-Server (192 Ansichten, Fiori/Fluent, hell/dunkel,
    390/1366 px, kein Überlauf, keine Konsolenfehler). **Auf `main`** (02.12.2026,
    Merge `5c694cbd`, Dauerfreigabe) und dem Testverbund (beide Server 0.82.101,
    Migration 247, aktiv jetzt `pdh-server` 10.10.0.17, Spiegelung läuft, keine
    Fehler im Protokoll). Offen: 10.10.0.202 (Anwender, mit Sicherung; der erste
    Lauf übernimmt erstmals Fremdkommentare – ältere still; vorher Kommentartabelle
    und „Schreiben erlaubt“ am Profil ansehen). Bekannte Grenzen (Ledger):
    Kommentar-Übernahme nicht atomar (Absturz genau dazwischen), Umwandeln vor dem
    Zeilen-Abgleich festgeschrieben, Randfälle Ende/Anlagenwechsel bei Rüstzeit und
    Stillstand, „1 Rüstzeiten“, Wartezeit zählt in die 2 h des Auftrags. Frage an den
    Anwender: Der Kommentar-Import verlangt noch „Schreiben erlaubt“ an der
    Verbindung – soll das entfallen?

47. **0.82.103 Umbuchen und Inventur** (Entwurf
    `docs/superpowers/specs/2026-12-02-baum-detail-paket2-material-design.md`, Abschnitte 4,
    5 und 7; Plan `docs/superpowers/plans/2026-12-03-umbuchen-inventur.md`, vom Anwender am
    03.12.2026 freigegeben („Passt“); Ledger
    `.superpowers/sdd/2026-12-03-umbuchen-inventur/`). **Gebaut** (03.12.2026) auf Branch
    `feature/umbuchen-inventur` (lokal; Migrationen 249 `249_stock_transfer_id` und 250
    `250_reservation_return_stocktake`, kein neues Recht): Seite
    `/inventory/transfer` (mehrere Teile, beide Seiten mit derselben
    `transfer_id` in einer Transaktion, `inventory.book` an beiden Orten, Skript
    `pdh-book.js` wie „Material buchen“, am Terminal mit dessen Schalter und Karte); Seiten
    `/inventory/stocktake` und `/inventory/stocktake/{id}` (ein Lagerort samt Unterorten,
    Scannen, zu mehreren zählen ohne stilles Überschreiben, `pdh-stocktake.js`); Buchen der
    Inventur in einer Transaktion, genau einmal, mit `inventory.book` an allen Orten und
    `inventory.correct` an mindestens einem Ort und je Differenz. Entscheidungen im Ledger
    (Rulings 1–22), u. a.: Bestand direkt an Orten mit Unterorten wird mitgezählt; eine Menge
    ohne Teil lehnt das Buchen ab; am Anlagenterminal gibt es keine Inventur; bleibt beim
    Buchen die Antwort aus, sperrt die Seite und lässt den Stand neu laden. Mit behoben:
    Inventur-Fenster (seit 0.82.100) und `POST /api/v1/inventory/book` (seit 0.82.97) prüften
    an der Schnittstelle einen Gast und lehnten jede Person ab (`stockAPIReq`). Skripttests
    mit Node: `TestStocktakeScriptBehaviour`, `TestBookScriptBehaviour`. Lokal im Browser
    geprüft (Prüfdatenbank im Labor, Fiori/Fluent, hell/dunkel, 390/1366 px, beide Rahmen).
    Schlussprüfung (Claude und Codex) mit Korrekturrunde erledigt
    (`final-fixes.md`, `final-fix-report.md` im Ledger-Ordner): Der Trigger
    `pdh_reservation_return` nimmt jetzt die geteilte Inventursperre (Name
    `storage.StocktakeLockName`, Wächter `TestReservationTriggerLockName`), lehnt eine
    Rückbuchung an einem gezählten Lagerort ab (P0001) und sperrt das Teil vor dem Lagerplatz.
    Das trifft jeden Weg, der Reservierungen ohne Verbrauch entfernt (Zurückbuchen, Merkliste,
    Löschen, Verwerfen, Überspringen, Abgleich); Ablehnungen aus Triggern kommen in Go als
    `database.Refusal` (409 mit deren Text, `response.Fail`). Lagerorte mit laufender Inventur
    (auch an einem Unterort) sind nicht löschbar, nicht vormerkbar und nicht deaktivierbar:
    Jede Stelle, die `storage_nodes.active` auf false setzt oder Orte löscht, nimmt
    `storage.GuardStocktake`. `DELETE /api/v1/storage/{id}` fängt schon
    `ChangeTrackingMiddleware` ab (Löschvormerkung), nicht `storage.Handler.Delete`.
    **Auf `main`** (03.12.2026, Merge `e805a3c1`, Dauerfreigabe) und dem Testverbund (beide
    Server 0.82.103, Migrationen 249 und 250, aktiv jetzt `pdh-server` 10.10.0.17,
    Spiegelung läuft, keine Fehler im Protokoll). Dort im Browser geprüft (Umbuchen,
    Schnittstelle, Inventur mit zwei Sitzungen, Sperren während der Inventur, klassisches
    Fenster, Reiter „Vorgänge“ bei 390 px; 32 Ansichten ohne Überlauf; Testdaten entfernt,
    Prüfkonto gesperrt). Die vier kleinen Befunde daraus (HTML und „HTTP 409“ in der
    Statusleiste, Menüband, rohe Kennung als Bezug) sind mit 0.82.106 behoben. 10.10.0.202
    läuft auf 0.82.103 (04.12.2026 gelesen).
    Nicht gesehen: echter Handscanner, Terminal mit Karte im Browser, Konto ohne
    Korrektur-Recht am Testverbund,
    fremdsprachige Oberfläche (ro, tr, mk nicht von Muttersprachlern geprüft). Testreste in
    `pdh_test` bleiben stehen (Anwender 03.12.2026). Bekannte Grenzen: Ein
    verknüpfter Vorgang mit Reservierung an einem gezählten Lagerort wird nicht mit
    abgeschlossen und auch später nicht von selbst (Grund im Verlauf); schließt jemand einen
    Vorgang mit mehreren reservierten Teilen ohne Verbrauch, sperrt der Trigger sie in der
    Reihenfolge der Merkliste – mit einer gleichzeitigen Buchung derselben Teile kann PostgreSQL
    einen der beiden abbrechen (Bestand seit Migration 090, nichts geht verloren); das klassische
    Inventur-Fenster speichert immer alle ausgefüllten Zeilen und hat keinen Schutz vor dem
    Überschreiben (Handbuch: alle dieselbe Oberfläche); an einem leeren Lagerort mit
    Unterorten kann während der Inventur gebucht werden (er hat keine Zeile); Fehlertexte aus dem Buchungskern sind nur deutsch. Bestand, nicht aus diesem
    Paket: `mayClearProjectInfra` (`internal/web/projects_handler.go`) prüft an
    `POST /api/v1/projects/{id}/edit` ebenfalls einen Gast – eine leere Anlage wird auch mit
    `projects.edit` überall abgelehnt; die Projektseite ist nicht betroffen;
    „Sofort endgültig löschen“ (`record_state.go`) lässt bei jedem Fehler einen
    ausgeblendeten Datensatz mit Vormerkung „failed“ zurück (auch Anlagen, Teile, Firmen;
    Lagerorte mit laufender Inventur werden vorher abgelehnt).

48. **0.82.104 Archivfrist bei Importen** (Hotfix, Entwurf
    `docs/superpowers/specs/2026-12-04-archiv-importe-design.md`, Branch
    `fix/archiv-importe`), gebaut und zweimal geprüft (Claude und Codex, 04.12.2026). Migration 251:
    `closed_seen_at` an den sechs Arten (Auslöser), Frist ab der Erledigung im PDH;
    Historie (im Fremdsystem vor dem Stichtag des Profils beendet) geht weiter nach
    ihrem Enddatum ins Archiv – Regel allein in der Datenbankfunktion
    `pdh_import_history` (Anwender: Historie soll an der Anlage sichtbar bleiben, ohne
    200er-Grenze mit 0.82.105). Zu früh Archiviertes kommt
    einmalig nach „Erledigt“ zurück. „Auf alle bisherigen Importe anwenden“ wirkt auf
    automatisch Archiviertes (`retro_archive.go`, je Zeile eine Transaktion, Vorschau =
    Ausführung mit Rücknahme). Dazu: Namen statt Kennungen bei Kategorie und Gründen
    (`refnames.go`), `ref_type` der Verknüpfung passt immer zum Datensatz. Auf 202 nach
    dem Einspielen: Vorgabewert „Stillstand Geplant“ im Profil prüfen (der Status ist
    dort nicht mehr zugeordnet). Geparkt (klein): Vorschau zählt bei laufenden
    Stillständen in zwei seltenen Fällen anders als die Ausführung (Störung mit laufendem
    Stillstand umgewandelt; zweiter abgeleiteter Stillstand an derselben Anlage); Titel,
    Beschreibung und Priorität haben keinen Verlauf, Handänderungen daran sind nicht
    erkennbar.

49. **0.82.105 KI-Vorschlag für Unteranlagen und Zuordnungsliste, Reiter „Vorgänge“ ohne
    Grenze** (Anwender 04.12.2026: Wahl „B“ und „Die Historie soll in der Anlage immer
    sichtbar bleiben“; Entwurf `docs/superpowers/specs/2026-12-04-ki-zuordnung-design.md`,
    Branch `feature/ki-zuordnung`, gebaut, Korrekturrunde nach der Prüfung durch Claude und
    Codex erledigt). Werkzeug `sync_map_propose` (Schreib-Schlüssel, `sync.edit` am Profil,
    öffnet die Fremddatenbank nicht) speichert nur einen Vorschlag (`mcp_proposals`, Art
    `sync_map`, **Migration 252**); die Seite `/ki-vorschlag/{id}` zeigt neue Anlagen und
    Nummern „Bisher → Neu“, `POST /ki-vorschlag/{id}/uebernehmen` legt an und ändert in einer
    Transaktion (`mcp_syncmap.go`, `mcp_syncmap_page.go`, `extsync/mapentries_tx.go`). Kein
    neues Recht: `sync.edit` am Profil, je Anlage `infrastructure.edit`; Feldsatz-Vorschläge
    behalten ihre Route und `fieldsets.manage`. Entscheidungen: Das Profil ist danach immer
    Entwurf (wie beim Speichern der Zuordnungen), auch ein scharfes; seit dem Vorschlag
    geänderte Nummern und vorhandene Anlagen mit anderem Typ sind nicht vorausgewählt; ohne
    Recht am Profil nur der Vorschlag ohne jetzigen Stand; bei einer Verklemmung ein zweiter
    Versuch. Reiter „Vorgänge“ (`infra_records.go`): Zahlen je Zustand zur Filterung, „Weitere
    laden“ je 200 über eine Seitenmarke, Abteilungssicht einmal je Anlage (3000 Vorgänge rund
    25 ms). Dazu: Kästen im Handbuch, Änderungshinweis beim Archivieren. Geparkt (klein): Eine
    Wartung wandert beim Erledigen nach oben und fehlt dann zwischen zwei Seiten bis zum
    Neuladen; ein laufender Trockenlauf kann das Profil nach dem Übernehmen wieder auf
    „Getestet“ setzen (`MarkTest`, Bestand); im Pfad einer sichtbaren Anlage stehen die Namen
    ihrer Vorfahren auch aus anderen Abteilungen (Bestand); jede neue Zwischenebene braucht
    eine Nummer im Fremdsystem.

50. **0.82.106 Material-Sicht** (Entwurf
    `docs/superpowers/specs/2026-12-03-material-sicht-design.md`, Weg „A“ und Plan
    `docs/superpowers/plans/2026-12-03-material-sicht.md` vom Anwender am 03.12.2026
    freigegeben; Ledger `.superpowers/sdd/2026-12-03-material-sicht/`; Branch
    `feature/material-sicht`, lokal; geplant als 0.82.104 – die Nummern 104 und 105 gingen an
    die Pakete aus Punkt 48 und 49; keine Migration, kein neues Recht). **Gebaut**
    (04.12.2026): eine Regel für Material am Vorgang (`record_material.go`: Auswahl
    `/api/v1/material/{art}/{id}`, Reservieren, Entfernen; `pdh-material.js` für Störung,
    Ticket, Aufgabe und Assistent); Lesewege der Lager-Schnittstelle mit Lager-Recht und
    Abteilung (`stockscope.Sight`, `stock_api_read.go`, ohne Verdrahtung 503); Vorgänge in
    Bewegungen nur mit Sicht (`movement_ref.go`); Statusleiste mit Grund (`pdhErrText`,
    Kopfzeile `X-PDH-Error`); Bänder schieben sich (`tabsShow`). **Fehler für die Anzeige
    immer über `database.UserError`** (bzw. `errText`, `plainErr`, `response.Fail`): Texte der
    Datenbank werden zum allgemeinen Satz und stehen im Protokoll, Ablehnungen aus Triggern
    behalten ihren Text. Entscheidungen des Anwenders: Betrachter reservieren nie, Nachtragen
    erst nach dem Wiederöffnen, Material auch aus dem Lager der übergeordneten Abteilung.
    Festlegungen beim Bau (Rulings 1–13 im Ledger), u. a.: Am Leitstand und Terminal zählt die
    Person im Token, die Sicht auf den Vorgang ist dort wie beim Assistenten; ein
    Systembenutzer ohne Token nimmt nur mit Bearbeiten-Recht oder Beteiligung Material;
    Zurückbuchen an archivierten Vorgängen 423; Teil an eine Anlage ohne Abteilung hängen bleibt
    wie in den Stammdaten; eine fremde Anlage heißt in den Lagerbewegungen „Anlage einer anderen
    Abteilung“; Vorgänge in Bewegungen verlangen das Ansichtsrecht der Art (strenger als die
    Vorgangsseite); Suche in Lagerbewegungen rund 0,5 s bei 50 000 Bewegungen hingenommen;
    Zurückbuchen und Verbrauchen an Anlagen mit `inventory.book` in deren Abteilung.
    Schlussprüfung (Claude und Codex) mit Korrekturrunde (`final-fixes.md`,
    `final-fix-report.md` im Ledger): Verbrauchen am Vorgang wie Reservieren
    (`reservationConsumeOK`), an der Anlage auch mit Schalter und Karte des Terminals;
    Abschluss auf allen Wegen über `closeErrText`; Copilot und KI-Zugang mit der Lagersicht
    (`limitStock` – ohne den Aufruf zeigt ein `copilotData` kein Lager); Einmal-Kennung beim
    Reservieren (`inventory.OnceContext`, `request_once`). Lokal im
    Browser geprüft (Prüfdatenbank im Labor, beide Rahmen, Fiori/Fluent, hell/dunkel, 390 und
    1366 px; Menüband in allen neun Bereichen bei 1024–1366 px und 100–130 %). **Auf `main`**
    (04.12.2026, Merge `aaabcee4`, Dauerfreigabe) und dem Testverbund (beide Server und Zeuge
    0.82.106, aktiv jetzt `pdh` 10.10.0.14). Offen: 10.10.0.202 (Anwender, mit Sicherung; vorher prüfen, ob
    dort ein Fremdprogramm die Lager-Schnittstelle liest – es braucht jetzt ein Lager-Recht).
    Nicht gesehen: echter Handscanner, echtes Handy, Karte am Leitstand, zwei verschiedene
    Personen nacheinander am Leitstand, fremdsprachige Oberfläche.
    Geparkt: Reservierung in `BookBatch` gegen gleichzeitiges Verwerfen (Verklemmung, „offen“
    ohne Sperre); eine Reservierung zwischen Verbrauch und Schließen wird zurückgebucht; beim
    Wartungsauftrag bleibt eine Reservierung liegen, die genau während des Abschlusses entsteht
    (sie lässt sich am erledigten Auftrag entfernen); Wettlauf Abteilungswechsel eines Lagerorts
    gegen die Buchung; zwei Ablehnungen im selben Augenblick zeigen in der Statusleiste nur eine;
    die Tasten „Verbraucht“ und „Zurückbuchen“ an Anlagen verlangen auch das Recht am
    Lagerort, der Server nicht (so gewollt); wird das Reservieren-Fenster nach dem Zeitlimit
    geschlossen und neu geöffnet, bekommt die Buchung eine neue Einmal-Kennung; am Terminal
    mit Karte steht beim Zurückbuchen an einer Anlage der Systembenutzer als Buchender;
    `GET …/pending-parts` unterscheidet fremd (403) und unbekannt (200 leer); Teileseite prüft
    das Recht je Vorgang mit offener Reservierung einzeln; die Suche kennt in anderen Sprachen
    nur die deutschen Arten; 400 ms Wartezeit vor Enter in „Menge“ gilt nach jeder Auswahl;
    multipart/form-data an der Lager-Schnittstelle liest leere Felder; Wettlauf „Anlage eines
    Teils entfernen“ gegen „letzter Bestand geht“. Bestand, nicht behoben: Die Assistenten
    „Neu anlegen“ und „KVP“ liefern auf jeder Seite den ganzen Anlagenbaum mit Namen und
    Kennungen aus, auch aus fremden Abteilungen; Erfolgsmeldung und Verlauf nach dem
    Verschieben eines Lagerorts (auch über „Bearbeiten“) nennen den Elternort einer fremden
    Abteilung beim Namen; `checkDeletable` schreibt bei einem Datenbankfehler dessen Text in den
    Hinweis „Noch verwendet – …“; `mayClearProjectInfra` und „Sofort endgültig löschen“ siehe
    Punkt 47; die Seite „Messstellen“ läuft bei 1024 px (mit 120 und 130 % Größe bis 1280 px)
    waagrecht über; am Ticket und an der Rüstzeit neben dem Baum ragt bei 768 px die Karte
    „Details“ hinaus.

51. **Alle importierten Einträge eines Fremdsystems löschen** (Wunsch des Anwenders
    04.12.2026: „zentrale löschfunktion um alle importierten Einträge eines fremdsystems zu
    löschen“; nicht begonnen, erst Entwurf). Anlass: Auf 202 war am Profil „Instandhaltung“ ein
    Parameter falsch, es kamen zu viele fehlerhafte Vorgänge herein. Bestand: Ein Profil zu
    löschen lässt die Vorgänge stehen (Verknüpfungen in `sync_links` weg, Herkunft „sync“
    bleibt); Störungen und Tickets haben keine Löschfunktion; Importe liegen in `faults`,
    `tickets`, `setup_times` und `downtimes` samt Kommentaren, Maßnahmen, Kategorien und
    Historie. Prüfen, ob das rückwirkende Anwenden seit 0.82.104 schon reicht. Dazu die
    Klarstellung vom selben Tag: Wer normal angelegte Vorgänge sieht, soll importierte genauso
    sehen – keine Sonderregel für alle.
    **Gebaut als 0.82.195** (Branch `feature/importe-loeschen`, lokal, nicht gepusht; Entwurf
    `docs/superpowers/specs/2026-12-05-importe-loeschen-design.md`, Plan
    `docs/superpowers/plans/2026-12-05-importe-loeschen.md`; Migration 341 `sync_purge`, kein neues Recht):
    Seite „Importe verwalten“ (`/sync/imports`, `sync_imports.go`, Auftrag `sync_purge.go`, Rechte
    `sync_purge_perm.go`, Kern `extsync/purge*.go`, `recmove.DeleteRecord`): Auswahl, Vorschau, Nachfrage mit
    Zahl und Grund, Pflicht-Datensicherung vorher, dann Löschen je Vorgang in eigener Transaktion; Profil bleibt
    angehalten, gelöschte Verknüpfungen sind gesperrt (kein stilles Neueinlesen) oder auf Wunsch frei; Protokoll
    (auch CSV), auch für Profile, die es nicht mehr gibt (Recht überall). Zeit- und Materialbuchungen sperren
    das Löschen immer (Lagerbewegungen sind festgeschrieben, auch Reservierungen). Tempo: 3000 Störungen
    Vorschau rund 37 s, Löschen rund 41 s (Test `TestPurgeThreeThousandUnderMinute`, Docker unter Windows;
    Prüfungen und Löschen laufen als Stapel). Offen: Browserprüfung am Testverbund, Merge, 202 (Anwender).
    Bekannt: Deck-Karten in Nextcloud und Outlook-Termine bleiben stehen; Sicherungen „Vor Importe löschen“
    räumt niemand automatisch ab; kein Test für verknüpftes Ticket/Störung-Paar im selben Auftrag;
    `TestPurgeRealBackup` überspringt ohne `pg_dump`.

52. **0.82.107 Sicherheit der Schnittstelle** (Hotfix 05.12.2026, Branch
    `fix/benutzer-schnittstelle`; keine Migration, kein neues Recht). `/api/v1/users` war für jede
    angemeldete Person offen: `PUT /{id}` entfernt, Lesen/Anlegen/Deaktivieren nur mit
    `system.manage_users` und Rang, Kartennummer nie im JSON, leeres Passwort und leere Karte
    melden nie an (`GetByRFID`, `VerifyPassword`). Das Konto hinter einem Token wird je 30 s
    geprüft (aktiv, jetzige Rolle; `api_guard.go`). **Regel für alle neuen Wege:** Ein
    schreibender Weg unter `/api/v1` braucht eine Regel in `gateRules` oder einen begründeten
    Eintrag in `apiV1OpenWrites`, sonst antwortet er 404 (`TestAPIV1WritesAreGuarded` nennt ihn).
    Schreibende Aufrufe brauchen überall einen eindeutigen Pfad (`plainWritePath`,
    `uuid_path.go`). Geprüft von Claude (Freigabe nach Korrektur) und Codex (zwei Runden; übrig
    nur theoretische Wettläufe: Recht, Rang oder Archivstatus ändert sich im selben Augenblick,
    voller Zwischenspeicher – hingenommen).
    Offen (Bestand): `GET /api/v1/maintenance/{checklists,plans,tasks}`,
    `/api/v1/attachments/{art}/{id}`, `/api/v1/time/ref/…` und `/api/v1/directory` (samt IBAN
    und Konditionen) prüfen kein Ansichtsrecht; `POST /api/v1/costcenters` (das „+“ der
    Kostenstellen-Auswahl) darf jede angemeldete Person – Entscheidung des Anwenders;
    `POST /checklists` und `/checklists/task/{id}/log` sind mit 0.82.108 geschützt; beim Anlegen eines
    Wartungsplans wird die Abteilung der Ziel-Anlage nicht geprüft (auch in der Oberfläche);
    `recordDepartments` lässt bei einem Datenbankfehler offen; `/infrastructure/{id}` öffnet
    Anlagen fremder Abteilungen. Test `TestBuildKeepsLastThreeAndDeleteRemoves` ist ab und zu rot
    (Wettlauf im Test: `esppdhPrune` räumt erst nach der Meldung „ok“ auf).

53. **0.82.108 KI-Vorschläge, Reste der Browserprüfung, Vorgesetzte** (05.12.2026; drei
    Branches zusammengeführt: `feature/ki-vorschlagsliste`, `fix/material-reste`,
    `fix/vorgesetzte-konten`; keine Migration, kein neues Recht).
    (a) Seite *Verwaltung → KI-Vorschläge* (`/ki-vorschlaege`; Anwender: „Baue noch unter mcp
    einen festen link zu ki Vorschlagsseite ein“), öffnet, wer `mcp.use` oder `mcp.admin` hat;
    Zahl der offenen auf *KI-Zugang (MCP)*.
    (b) Reste: „Wieder öffnen“ an erledigten, nicht archivierten Störungen und Aufgaben
    (`record_open_again.go`; verknüpfte archivierte Vorgänge nie mitgeändert); abgelaufene
    Anmeldung in `pdh-app.js` (401 = Abmeldung, `pdhOkSeq`, Probe alle 60 s); „Material buchen“
    und „Umbuchen“ bei unklarem Ausgang gesperrt, „Unverändert erneut senden“ mit derselben
    Einmal-Kennung, Abfrage `GET /inventory/book/once?once=…[&art=transfer]`; „Neue Buchung
    beginnen“ verwirft die erste Buchung verbindlich (`POST /inventory/book/once/close`, Eintrag
    `<Pfad>:closed` in `request_once`, wartet höchstens 15 s auf eine noch laufende Buchung), erst
    danach neue Kennung (auch `_once` der Doppel-Absende-Sperre); ältere Checklisten mit Rechten
    (`perm_gate.go`, Einträge aus `apiV1OpenWrites` entfernt). Codex sechs Runden; hingenommen:
    „Unverändert erneut senden“ trägt `_once` weiter, `window.stop()` beim Neustart, Terminal mit
    abgelaufener Karte meldet 403 ohne Kartenhinweis, Wartezeit über 15 s → „unklar“.
    (c) Vorgesetzte ohne `system.manage_users` ändern nur Name, Telefon, Abteilung,
    Vorgesetzte/n, Schichtplan-Kennzeichen und Nachweise (`user_team.go`, `saveTeamProfile` in
    einer Transaktion); Rücksprünge nur mit festem Kennzeichen `?note=` (`no_master`,
    `team_moved`, `account_gone`). Codex drei Runden. Bestand, nicht umgestellt:
    `/users/{id}?msg=/err=` zeigt weiter freien Text aus der Adresse (maskiert). Hingenommen:
    Wettläufe beim gleichzeitigen Umhängen (kein Rechtegewinn). Offene Fragen an den Anwender:
    Darf ein Vorgesetzter jemanden in „keine Abteilung“ versetzen (Empfehlung: nein)? Historie
    zeigt Vorgesetzte/n, Name und Abteilung nicht als eigene Zeilen (R1–R3).
    Offen: Testverbund, Browserprüfung, 10.10.0.202 (Anwender, mit Sicherung).
    **Weitere Entwürfe und Wünsche (05.12.2026):** KI-Zugang als Connector (OAuth „Weg 1“, mehr
    Rechte: Vorlagen, Exporte, Signaturen, Einstellungen; Anmeldung innen per Karte, Terminals
    übers Tailnet, außen Passkey „A“) – Entwurf
    `docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md` im Arbeitsordner
    `D:/pdh-mcp`, Bestätigung offen. Cybersecurity/Pflichtenhefte je Anlage und **Projektmodus**
    (Anlage im Bau nur für Projektmitglieder) – erst Entwurf; offen: unsichtbar oder Vermerk
    „Im Bau“. Rückmeldung ins Fremdsystem = 0.82.109 (Branch `feature/abgleich-rueckmeldung`,
    Migration 253, im Bau).

54. **Rückmeldung ins Fremdsystem = 0.82.109 (geplant als 0.82.107), Bereiche und Nummern = eigenes Paket** (Wünsche des
    Anwenders 04.12.2026: „wird ein vorgang beendet so soll das auch ins fremdsystem übertragen
    werden“, „es sollen aber auch kommentare übertragen werden“, „Können wir die Zahlen auch im
    Infrastruktur als feldsätze hinterlegen“; Reihenfolge „Ok so machst du es“). Entwurf
    `docs/superpowers/specs/2026-12-04-abgleich-rueckmeldung-design.md`, Bauplan für Teil A
    `docs/superpowers/plans/2026-12-05-abgleich-rueckmeldung.md` (7 Aufgaben, Migration 253, kein
    neues Recht), Branch `feature/abgleich-rueckmeldung` (lokal). **Teil A (Rückmeldung) ist als 0.82.109 gebaut, siehe Punkt 55;
    Teil B (Bereiche und Nummern) ist ein anderes Paket.** Stand 10.10.0.202 (05.12.2026, nur gelesen): 0.82.105, der
    KI-Vorschlag mit 8 Anlagen und 20 Nummern ist übernommen, das Profil „Instandhaltung“ ist
    nach Trockenlauf und Schreibversuch scharf. Offen dort (Anwender): „Auf alle bisherigen Importe
    anwenden“ (erst Vorschau), den alten Schlüssel des KI-Zugangs zurückziehen; Feldsatz-Werte an
    den 8 neuen Anlagen fehlen noch (neuer Schlüssel oder Teil B).

55. **0.82.109 Rückmeldung ins Fremdsystem** (Abgleich; Ledger `.superpowers/sdd/2026-12-05-abgleich-rueckmeldung/`; Branch `feature/abgleich-rueckmeldung`, lokal; geplant als 0.82.107 – 0.82.107 und 0.82.108 gingen an andere Pakete). Migration 253, kein neues Recht (`sync.edit` am Profil). Neuer Schritt 5 „Rückmeldung“ (`POST /sync/{id}/feedback-web`), die Schrittleiste hat sieben Schritte. Erledigt eine Person einen verknüpften Vorgang, geht Beenden (Erledigt-Spalte, Beendet am/von, „Nur wenn …“) über die Warteliste ins Fremdsystem, beim Wiederöffnen wieder offen; Maßnahmen gehen als Kommentar hinaus, die Lösung nur einmal (Spalte „Lösung“ im Schritt Kommentare, ohne Text „Im PDH erledigt“); Beenden frühestens 5 s später; im Entwurf sammeln sich Rückmeldungen. Trockenlauf und Schreibversuch zeigen sie, Vorlagen und KI-Zugang kennen sie. Festlegungen (Rulings P1–P11 im Ledger): von der Überwachung beendete Rüstzeit und Stillstand an einer Störung gehen nicht eigens hinaus; im Fremdsystem nachbearbeitete Zeile bleibt beim Wiederöffnen unberührt; „Beteiligt:“ und Terminal-Zusatz zählen nicht als eigener Inhalt. Bekannte Grenzen (Ledger, „minor (deferred)“): Kommazahlen in Ganzzahlspalten schreiben jeden Lauf neu; „Schreiben nicht erlaubt“ sperrt das Speichern aller Zuordnungen, solange die Rückmeldung an ist (im Handbuch erklärt); `SaveProfile` am Store erlaubt Maßnahmen ohne Kommentartabelle (nur `Arm` lehnt ab); „alle Haken heraus“ speichert Spaltennamen ungeprüft; Go-Texte nicht übersetzt; Fremd-DB-Fehlertexte im Wortlaut; wird ein Vorgang wieder geöffnet und neu beendet, bevor das Wiederöffnen hinausging, bleibt der erste Lösungstext stehen (P6); wartende Kommentare eines inzwischen umgewandelten Vorgangs gehen hinaus (P8); das bedingte Schreiben vergleicht mit der Kollation der Fremdspalte (ändert jemand im Fremdsystem nur die Groß-/Kleinschreibung eines Werts, gilt die Zeile als unverändert); Spalten der alten Typen `text` und `ntext` lassen sich nicht vergleichen, nach einem Verbindungsabbruch kann dort der Lösungskommentar ausbleiben; zwischen dem Prüfen des Abschluss-Zeitpunkts und dem Schreiben bleibt ein Fenster von Millisekunden, ebenso zwischen dem eigenen Schreiben und dem Zurücklesen; hing ein Beenden unsicher im Versand und wurde der Vorgang inzwischen wieder geöffnet und erneut beendet, bleibt im Fremdsystem der erste Abschluss mit seinem Lösungskommentar stehen, das spätere Beenden schreibt dann nichts Neues. Schlussprüfung (Claude und Codex) mit Korrekturrunde erledigt (`final-fix-report.md` im Ledger): Beenden und Wiederöffnen schreiben nur, wenn die Zeile im Fremdsystem noch so ist wie gelesen (sonst neu bewertet); verglichen wird mit dem, was das Fremdsystem zurückliefert; Maßnahmen warten nur auf ein noch offenes Beenden; die Auslöser der Migration 253 brechen nie das Speichern eines Vorgangs ab; ein überholtes Beenden schickt nicht den Text eines späteren Abschlusses; ohne gespeicherten Schritt „Rückmeldung“ zählt die Spalte „Lösung“ nicht (Fingerabdruck, Vorlage, Befehl wie vorher); der Schreibversuch prüft Beenden und Wiederöffnen. Entschieden (Anwender 05.12.2026: „rückmeldung ausschalten schaltet nur die rückmeldung aus“): Nur Ausschalten lässt das Profil in seinem Zustand (scharf bleibt scharf, ohne neuen Test); offene Rückmeldungen der Warteliste (Beenden, Wiederöffnen, Maßnahmen- und Lösungskommentare) werden dabei verworfen und gehen auch nach dem Wiedereinschalten nie hinaus; die Spalte „Lösung“ bleibt gespeichert, gewöhnliche Kommentare schreiben dort weiter „nein“ (Festlegung 05.12.2026: sie dürfen nicht an einer Pflichtspalte scheitern), Lösungskommentare gehen erst nach dem Wiedereinschalten wieder hinaus. Einschalten und jede Änderung setzen weiter auf Entwurf. Nachprüfung in drei Runden (Codex: Freigabe ja): nicht vergleichbare Spaltentypen (geography, hierarchyid, uniqueidentifier, sql_variant, rowversion, xml) weist schon das Einrichten ab; der Schreibversuch plant die Rückmeldung mit dem Stand in der Transaktion neu und zeigt den wirklich gesendeten Befehl. Prüfung vor dem Merge: main stand bei 0.82.108, eingearbeitet, keine Dopplungen (Migration 253 frei, Punkte 52/53 von main übernommen). **Auf `main`** (05.12.2026, Merge `1924de7b`, Dauerfreigabe) und dem Testverbund (beide Server und Zeuge, Migration 253). Am Testverbund im Browser geprüft (05.12.2026, zusammen mit 0.82.110): Die Schritte „4 Kommentare“ und „5 Rückmeldung“ laden am Profil „Störmeldungen ERP (Abnahme)“ in beiden Rahmen ohne Fehler, die Quelle (Labor-ERP) ist lesbar. Nicht ausgeführt: Rückmeldung speichern, Trockenlauf und Schreibversuch am Testverbund – nur automatisch gegen den Labor-SQL-Server getestet. Offen: Abnahme am echten SQL-Server (Echo mit `rowversion`), 10.10.0.202 nur mit dem Anwender und mit Sicherung.

56. **0.82.110 Reste** (05.12.2026, Branch `fix/reste-0110`; keine Migration, kein neues Recht;
    nach 0.82.109 gemergt). Schlussprüfung durch Claude und Codex mit einer kleinen
    Korrekturrunde (Meldungstext, Handbuch, Einordnung unter „Sicherheit“, drei Tests). Für
    Kostenstellen gilt ersatzweise `system.manage_roles` – an der Anzeige (`CanCostCenters`)
    wie am Server (`gateAltPerms`), festgehalten in `TestAPIV1CostCentersAltPerm`. Warnkasten
    und Fußzeile hat der Bau nicht im Browser gesehen – bei der Abnahme ansehen.
    Entscheidungen des Anwenders:
    Vorgesetzte: „nein keine versetzung, nur personal darf das“ – Klarstellung: nur „keine
    Abteilung“ ist gesperrt, Umsetzen in eine andere Abteilung bleibt (`saveTeamProfile`,
    403 mit Satz; das Formular bietet „– keine –“ nur Verwaltung oder einer Person ohne
    Abteilung an; Reiter „Feldsätze“ nur mit `userFieldsViewable`, sonst fragte die Seite
    `/records/fields/user/<id>` und bekam 403). Kostenstellen: `POST /api/v1/costcenters`
    verlangt `costcenters.manage` („ja“; Eintrag aus `apiV1OpenWrites` entfernt, Regel in
    `perm_gate.go`; die Auswahl `cost-center-picker` zeigt „+“ nur mit `Can` =
    `CanCostCenters`). Warnkasten der Buchungsseiten (`.mb-unsure`, `.mb-refnote`) in `pdh.css`
    mit Tokens (`.w11-infobar` ist nur in `work_board.gohtml` gestaltet); Warnung doppelt in der
    klassischen Fußzeile behoben. Bekannt: Nach abgelaufener Anmeldung bleibt die Konsolenzeile
    „Response Status Error Code 200 from …“ – htmx meldet jedes `isError` (von `pdh-app.js`
    absichtlich gesetzt, damit `event.detail.successful` falsch ist) selbst mit `console.error`;
    ohne `isError` ginge die Auswertung `successful` der Seiten verloren. Ein inaktiver
    Mitarbeiter fehlt in der Liste des Vorgesetzten, weil `Users` Inaktive nur mit
    „Inaktive anzeigen“ (`?inactive=1`) zeigt – Absicht, gilt für alle.
    **Auf `main`** (05.12.2026, Merge `3a8fbf84`, Dauerfreigabe) und dem Testverbund (beide
    Server und Zeuge 0.82.110, aktiv `pdh` 10.10.0.14, Spiegelung läuft). Am Testverbund im
    Browser geprüft (05.12.2026): Kostenstellen-„+“ mit Recht da, als Techniker weder Taste
    noch Fenster, `POST /api/v1/costcenters` ohne Recht 403; Warnkasten der Buchungsseiten mit
    Rahmen und Hintergrund aus den Tokens (Material buchen und Umbuchen, beide Rahmen);
    klassische Fußzeile zeigt die Warnung einmal; Vorgesetzter: Mitarbeiter mit Abteilung ohne
    „– keine –“, Person ohne Abteilung mit „– keine –“, ein leeres Feld ändert nichts und
    nennt den Grund, Reiter „Feldsätze“ fehlt, kein 403 mehr; 80 Ansichten (Fiori/Fluent,
    hell/dunkel, 390/1366 px) ohne Überlauf und Konsolenfehler; Testdaten entfernt, Prüfkonto
    gesperrt. Kleinbefunde (Bestand, nicht behoben): Im neuen Rahmen steht eine Warnung in der
    Fußzeile zweimal und der Balken ist dabei grün; ein Techniker bekommt an der Störung 403
    auf `/copilot/suggest` (nur eine Konsolenzeile); der Benutzername unten links ist am Handy
    gekürzt. `TestBuildKeepsLastThreeAndDeleteRemoves` und `TestWatchGrace` sind im vollen
    Lauf ab und zu rot, einzeln grün. Offen: 10.10.0.202 (Anwender, mit Sicherung).
57. **Teil A Cybersecurity und Pflichtenhefte je Anlage** (05.12.2026; Entwurf
    `docs/superpowers/specs/2026-12-05-projektmodus-pflichtenhefte-design.md`, Plan
    `docs/superpowers/plans/2026-12-05-pflichtenhefte-cybersecurity.md`, Branch
    `feature/projektmodus` (lokal), Ledger `.superpowers/sdd/2026-12-05-pflichtenhefte-cybersecurity/`;
    Migration 254 und Version 0.82.111 vorläufig, vor dem Merge gegen main prüfen; Recht
    `infrastructure.cyber`). Reiter „Prüfungen & Nachweise“ mit vier Arten (Prüfpflicht,
    Gefährdungsbeurteilung, Cybersecurity, Pflichtenheft), Rechte je Eintrag, Dateien an Einträgen
    und Nachweisen. Festlegungen: Ein freigegebenes oder abgenommenes Pflichtenheft ist gesperrt
    (nur Erledigen mit Nachweis bleibt), eine ersetzte Fassung ist nur lesbar und nirgends fällig.
    Die Historie der Cybersecurity-Einträge liegt unter `ref_type='obligation'` und wird nirgends
    angezeigt. Die Erinnerung an einen fälligen Cybersecurity-Eintrag nennt den Titel und geht an
    die eingetragene verantwortliche Person. Dateien an Einträgen hängen in derselben
    Transaktion wie die Prüfung (`attachments.NewRepositoryTx`); scheitert nur die Datei beim
    Erledigen, bleibt der Nachweis (Sicherungspunkt). Nach einem Fehler des Commits werden
    Dateien nur entfernt, wenn `pg_xact_status` „aborted“ meldet – im Zweifel bleibt eine Datei
    ohne Zeile, nie eine Zeile ohne Datei. Schlussprüfung (Claude und Codex) mit fünf
    Korrekturrunden erledigt (Ledger: `final-fixes*.md`, `final-fix-report.md`). **Auf `main`**
    (05.12.2026, Merge `a3c8b39b`) und dem Testverbund (beide Server 0.82.111, Migration 254,
    Recht `infrastructure.cyber` bei allen Rollen außer viewer, aktiv jetzt `pdh-server`
    10.10.0.17). Im Browser abgenommen (alle vier Arten, Dateien, Status-Sperren, Konto ohne
    Cybersecurity-Recht, 32 Ansichten ohne Überlauf und Konsolenfehler; Testdaten entfernt,
    Prüfkonto gesperrt). Nicht gesehen: mehrere Dateien auf einmal, Dateien über 20 MB oder nicht
    erlaubte Typen, Erinnerungsnachricht, Rolle nur in einer Abteilung. Offen: 10.10.0.202
    (Anwender, mit Sicherung). Zurückgestellt (klein):
    kein Test mit Verbindungsabbruch während des Wartens auf den Spiegel (Stellvertreter: offene
    Transaktion); Fall „Transaktionsnummer zu alt“ (NULL) ohne eigenen Test; `AfterSave` startet
    für gespiegelte Arten vor dem Commit des Aufrufers (heute ohne Aufrufer mit Transaktion).

58. **0.82.112 KI-Connector Teil 1 – innen/außen, Bremse** (05.12.2026; Entwurf
    `docs/superpowers/specs/2026-12-05-mcp-connector-schreiben-design.md`, Paket 0a; Branch
    `feature/mcp-schreiben` im Arbeitsordner `D:/pdh-mcp`, lokal; Ledger
    `.superpowers/sdd/2026-12-05-mcp-connector/` mit `progress.md` und Berichten je Aufgabe).
    Migration 255 (`255_auth_origin`: Haken „innerhalb“ und „Karten erlaubt“ sowie weitere
    Bereiche je Netz, `auth_throttle`, `terminal_devices.last_origin`), kein neues Recht
    (`system.server_config`, `system.network`, `system.network_admin`). Gebaut: eine Funktion für
    die Herkunft einer Anfrage (`auth_origin.go`; Absender nur aus dem rechtesten Nicht-Loopback-
    Eintrag von `X-Forwarded-For`, `CF-Connecting-IP` nur Merkmal, im Zweifel außerhalb);
    innen/außen und Kartennetze an der Seite „Netzwerk“ (`auth_nets.go`; ohne Haken gilt jede
    private Adresse als innerhalb); Bremse je Konto (innen und außen getrennt) und je Absender
    (`auth_throttle.go`), eine Prüfung für Passwörter auf allen Wegen (`checkPassword`,
    `auth_check.go`, Wächter `TestCredentialChecksCentral`), je Absender und Konto nacheinander
    mit höchstens 8 Wartenden (`auth_serial.go`); Karten und Namensauswahl am Leitstand nur an
    erlaubten Orten (`checkCard`, `cardPlaceRule`); Terminals melden ihre Herkunft, Schalter
    „Karten nur über das Tailnet“ (`auth_card_mode.go`, `POST /admin/network/card-mode`);
    Hinweis „Du kommst gerade aus“ auf Netzwerk, Server- und Core-Einstellungen. **Für den
    Betrieb:** Hinter einem Proxy ohne `X-Forwarded-For` (auch Cloudflare-Tunnel ohne die
    Kopfzeile) teilen sich alle Anmeldungen von außen einen Absender – Bremse und Warteschlange
    (8) gelten dann für alle zusammen, ab der zehnten gleichzeitigen Anmeldung heißt es „gebremst“.
    Systembenutzer melden sich nicht mehr per Karte über `/login/rfid` an (vorher 10-Jahres-Token)
    – vor dem Einspielen auf 10.10.0.202 prüfen, ob dort Systembenutzer eine Karte haben. Den
    Schalter „Karten nur über das Tailnet“ erst einschalten, wenn Tailscale auf jedem Server
    angemeldet ist und die Terminals über das Tailnet kommen. Schlussprüfung (Claude und Codex)
    mit fünf Korrekturrunden erledigt (Berichte `final-*.md` im Ledger): öffentliche IPv6 je /128
    und zusätzlich je /64 (Grenze 100, höchstens 16 gleichzeitige Prüfungen); Spiegel antwortet
    Nicht-Administratoren bei richtigem und falschem Kennwort gleich (auch `/api/v1/users/login`);
    Speicher am Spiegel begrenzt (laufende Sperren nie verdrängt, echte Konten immer Platz,
    unbekannte Namen und Karten neuer Adressen bei vollem Speicher ohne Prüfung abgewiesen);
    gestörte Netz-Einstellung sperrt Karten; Kartennetze bleiben gewählt, bis ein Administrator
    den letzten Haken selbst abwählt; Längen von Name und Karte begrenzt. Hingenommen: Am vollen
    Spiegel ist ablesbar, ob ein Konto existiert. Für den Volllauf von `internal/web` mit
    Integration ist `-timeout 30m` nötig. Offen: Testverbund mit Browserabnahme, 10.10.0.202
    (Anwender, mit Sicherung).
    **Teile 2–7 des KI-Connectors sind nicht begonnen** (Entwurf, Abschnitte nach Paket 0a).
    Zurückgestellte Kleinpunkte stehen in `progress.md` („minor (deferred)“).
59. **0.82.113 Reste** (05.12.2026, Branch `fix/reste-0114`; keine Migration, kein neues
    Recht): Kalender-Verschieben von Tickets, Störungen und Wartung rechnet die Tage mit
    Intervall (vorher Postgres 42883); die Historie einer Anlage zeigt Vorgänge, Maßnahmen,
    Kommentare und Teile nur mit dem Ansichtsrecht der Art (Art jeder Zeile aus der
    SQL-Quelle, `infraHistoryAllowedKinds`, Filter vor Zählung und Seitengrenze; Kommentare
    an Rüstzeit und Stillstand mit `setup.view` bzw. `downtime.view`); zwei Tests laufen
    unabhängig von Resten in der Labor-Datenbank. Schlussprüfung Claude und Codex (drei
    Runden). **Sichtmodell (Bestand, am Code belegt):** Für Störungen, Tickets, Aufgaben,
    Wartung und Rüstzeiten zählt beim Ansehen in der Oberfläche das Recht „irgendwo“ plus die
    Abteilung der ROLLE (`requestScope`, `deptScopeFor`); die Abteilungsebene eines einzelnen
    Ansichtsrechts gilt nur bei Projekten und KVP (`viewRights`). Der Anwender hat dazu am
    05.12.2026 ein eigenes Paket beauftragt („1 ja“): Entwurf
    `docs/superpowers/specs/2026-12-05-ansichtsrechte-abteilung-design.md` mit Bestandsaufnahme
    `docs/superpowers/notes/2026-12-05-ansichtsrechte-bestandsaufnahme.md` (Branch
    `docs/ansichtsrechte-abteilung`, Arbeitsordner `D:/pdh-ansicht`, lokal) – sechs Fragen an
    den Anwender offen, Bau erst nach Bestätigung. Voller Testlauf: rot nur die bekannten
    `TestUUIDv7Policy` und `TestSetupAndCleanupLab`.
    Am Testverbund abgenommen (05.12.2026; beide Server und Zeuge 0.82.113, aktiv
    `pdh-server` 10.10.0.17): Kalender-Verschieben von Ticket, Störung und Wartung per Anfrage
    geprüft (nicht per Maus – der Kalender zeigt Vorgänge nur in Personenzeilen), Historie und
    CSV mit einer Rolle ohne `faults.view`/`maintenance.view` ohne deren Vorgänge; 32 Ansichten
    ohne Überlauf und Konsolenfehler; Testdaten entfernt, Prüfkonto gesperrt.
    **0.82.114** (Branch `fix/historie-bezug`): Auswahlfeld „Bezug zu einem Vorgang“ und
    Filter-Haken der Anlagen-Historie folgen derselben Regel; Projekte-Zähler nur mit Sicht; die
    Abteilungsgrenze der Rolle wirkt in der Abfrage der Anlagen-Historie (auch Ersatzteile,
    Maßnahmen, Kommentare mit Bezug, Zähler, Suche, CSV) statt in einem Nachfilter; abgelehnte
    Bezüge haben eine einheitliche Meldung und nehmen denselben Weg wie unbekannte
    (`infraCommentRefCheckSQL`, eine Abfrage). Projektname einer Aufgabe nur mit Projektsicht
    (Bedingung in der Verknüpfung Aufgabe → Projekt); Bearbeiten, Anheften und Löschen eines
    Kommentars prüfen Verfasser bzw. `system.manage_users` und die Sicht in der Schreib-Abfrage
    (`infraCommentModerate`, auch für den Verfasser; unbekannt, nicht sichtbar und Fehler
    antworten gleich); Speichern meldet Datenbankfehler; Lesefehler bei angehefteten Kommentaren
    und der Ersatzteil-Auswertung brechen ab. Entschieden (Ledger): Beteiligung lockert die
    Abteilungsgrenze auch innerhalb des Anlagenbaums (Regel aus `scopeCond`).
    Korrekturrunde 3: Ein Kommentar ist als Verfasser bzw. mit Moderationsrecht genau dann
    änderbar, wenn ihn die Historie dieser Anlage der Person zeigt – Liste, angeheftete Kommentare
    und Ändern nutzen dieselbe Bedingung `infraCommentVisibleSQL` (NULL-fest, freie Kommentare
    bleiben änderbar).
    Frage an den Anwender: Das Kennzeichen „Rüsten“/„Störung durch Rüsten“ im Kopf der
    Anlagenseite erscheint auch ohne `setup.view` (Zustand der Anlage) – so lassen oder an das
    Recht binden? Bestand, offen: Detailseiten der Vorgänge prüfen kein Ansichtsrecht (Paket
    „Ansichtsrechte mit Abteilungsebene“, Entwurf wartet auf Antworten); Rechte, die per SQL
    gesetzt werden, greifen erst nach einer Rechteänderung über die Oberfläche
    (Zwischenspeicher).
    **0.82.114 auf `main`** (05.12.2026, Merge `1744d758`) und dem Testverbund (beide
    Server und Zeuge 0.82.114, aktiv `pdh` 10.10.0.14); im Browser abgenommen (Bezug,
    Filter, Kommentare ändern/anheften/löschen, Fall mit Abteilungsgrenze; 32 Ansichten
    ohne Überlauf und Konsolenfehler; Testdaten entfernt, Prüfkonto gesperrt, neun
    Nextcloud-Testkonten gelöscht). Befunde dabei (Bestand): Ohne `faults.view` zeigt
    `/faults` im neuen Rahmen Titel, und `/faults/{id}` sowie
    `/maintenance/tasks/{id}` antworten 200 (gehört zum Paket „Ansichtsrechte“); ein
    Benutzer mit Abteilungsgrenze öffnet die Seite einer Unteranlage fremder Abteilung;
    die Statusleiste meldet „Keine Fehler“ bei einem abgelehnten Kommentar. Offen:
    10.10.0.202 (Anwender, mit Sicherung).

60. **0.82.115 Wartung und Rundgang: Prüfpunkte stabil (Rundgang pausieren, Teil 1)**
    (Punkt 29; Anwender 05.12.2026: „Rundgang und Wartung unterbrechen gleich mitbauen“;
    Entwurf `docs/superpowers/specs/2026-12-05-rundgang-pausieren-design.md`, Plan
    `docs/superpowers/plans/2026-12-05-rundgang-pausieren-teil1-2.md`, Ledger
    `.superpowers/sdd/2026-12-05-rundgang-pausieren-teil1-2/`, Branch
    `feature/rundgang-pausieren`; **Migration 256** `256_maintenance_steps_stable`
    (gebaut als 260), kein neues Recht). Ansehen einer Wartung schreibt nichts mehr
    (Vorschau-Kennungen, auch am Spiegel); der Aufbau der Prüfpunkte gleicht mit dem Plan
    ab statt zu löschen und neu anzulegen, unter einer Sperre je Auftrag
    (`maintenance.LockTask`, in der Transaktion; **Sperrreihenfolge Plan → Auftrag →
    Punkt**, nie eine Plansperre unter der Auftragssperre); Punkte sind je Auftrag
    eindeutig (Index; die Migration räumt Doppel auf, behält Wert und Foto, weggefallene
    Kennungen bleiben über eine Alias-Tabelle auflösbar); jeder Punkt hat eine Version,
    ein veralteter Stand mit anderem Wert gibt 409 mit dem gespeicherten Wert, wer und
    wann (gleicher Wert nie ein Konflikt; ein leerer Punkt nie; ohne Version – ältere App,
    REST – berichtigt man nur den eigenen Wert, der Assistent der Oberfläche ist streng).
    „Plan deaktivieren“ und das Entfernen einer Zusatz-Checkliste löschen nichts, an dem
    ein Wert, Foto oder Anhang hängt; `UpdatePlan` speichert in einer Transaktion
    (`updatePlanTx`, liest Vorlauf und Feiertage über dieselbe Transaktion –
    `workdays.Querier`, Varianten mit `Q`); ein archivierter Auftrag antwortet der App mit
    423 `app_archived`. Schlussprüfung Claude und Codex mit drei Korrekturwellen, beide
    geben frei. Festlegungen (Ledger): Folgeplanung erst nach dem Commit; Punkte mit Foto
    oder Messwert werden nie still gelöscht. Zurückgestellt (klein, Ledger): Die App kennt
    `app_archived` noch nicht (zeigt den allgemeinen Fehler); eine geänderte Prüfanweisung
    zwischen Ansehen und erstem Speichern (Wert kann unter geänderter Einheit landen);
    „12,4“ und „12.4“ gelten als verschieden; ein neuer Auftrag genau zwischen Lesen und
    Löschen in `UpdatePlan` (verwaiste Pflichtpunkte, kein Datenverlust); kein Test mit
    echten gleichzeitigen Anfragen. **Teil 2 (Unterbrechen mit Abschnitten, Übergabe,
    Weitermachen an einem anderen Gerät) ist geplant und nicht begonnen** – er hängt an
    der Zeitbuchung (Paket „Zeit 1“, Sperrreihenfolge dann Plan → Auftrag → Person; die
    Pause-Regel im Entwurf ist durch die Entscheidungen zu Zeit 1 überholt).
    **Auf `main`** (06.12.2026, Merge `2c3a175c`, Dauerfreigabe) und dem Testverbund (beide
    Server und Zeuge 0.82.115, Migration 256, aktiv jetzt `pdh-server` 10.10.0.17, Spiegelung
    läuft, keine Fehler im Protokoll). Am Testverbund im Browser abgenommen (06.12.2026,
    Bericht im Scratchpad `abnahme115/bericht.md`): Ansehen schreibt nichts (auch am Spiegel
    gelesen), zwei und drei Geräte gleichzeitig ohne doppelte Punkte, Konflikt 409 mit Dialog
    „Übernehmen / Meinen Wert speichern“ (beide Wege, gleicher Wert ohne Dialog), Checkliste
    im Plan ergänzt → leerer Auftrag zeigt und verlangt sie sofort, Plan ruhen lassen → leerer
    Auftrag weg, Auftrag mit Wert oder nur mit Foto bleibt; Abschluss über den Assistenten;
    rund 140 Ansichten (beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px) ohne Überlauf
    und Konsolenfehler; Testdaten entfernt, Prüfkonto an beiden Servern gesperrt
    (nachgeprüft). Kleinbefunde (mit Teil 2 beheben): Handbuch nennt nicht, dass eine
    geänderte Plan-Checkliste sofort für noch leere offene Aufträge gilt; Rückfrage und
    Handbuchsatz zum Ruhenlassen sagen nicht, dass begonnene Aufträge bleiben; bei einem
    Konflikt zeigt die Statusleiste zusätzlich rot „Nicht ausgeführt“ (wirkt wie ein Fehler).
    Bestand: Menüband im neuen Rahmen bei 320 px am Rand abgeschnitten. Nicht gesehen:
    Wettlauf Deaktivieren gegen erstes Speichern, gescheitertes Speichern eines Plans (nur
    automatisch getestet), echte Geräte. Rest am Testverbund: Die Nextcloud-Kopie eines
    Testfotos (`maint_check_result/…/zz-a115.png`, 70 Byte) liegt noch im Nextcloud-Datenordner
    – das PDH räumt gespiegelte Anhänge dort nicht ab, wenn der Anhang per SQL gelöscht wird.
    Offen: 10.10.0.202 (Anwender, mit Sicherung). Teil 2 hängt an Zeit 1.

61. **0.82.116 Terminal-Assistent Paket 1** (Wunsch des Anwenders 05.12.2026, Entscheidungen im Entwurf Abschnitt 11, bestätigt „Passt, Plan und Bau“; Entwurf `docs/superpowers/specs/2026-12-05-terminal-assistent-design.md`, Plan `docs/superpowers/plans/2026-12-05-terminal-assistent-paket1.md`, Ledger `.superpowers/sdd/2026-12-05-terminal-assistent-paket1/`; Branch `feature/terminal-assistent`; geplant als 0.82.114 (die Nummer stand nie in einem Commit), vorläufig 0.82.116, weil 0.82.115 an den Rundgang ging; **keine Migration, kein neues Recht**): Störung, Ticket, Stillstand, Rüsten und Rüstzeit nachtragen am Anlagenterminal als Assistent auf einem Bildschirm – eine Frage je Schritt, große Tasten (mindestens 64 px), kein Scrollen (lange Listen blättern „1 / n“), Kopf mit Anlage, Schrittpunkten, Person (Karte, Abmelden, Anmelden) und Uhr, Fuß mit Abbrechen (fragt „Alles verwerfen?“ – Verwerfen/Weitermachen – nur, wenn schon etwas gewählt oder eingegeben ist), Zurück, Weiter; bei bis 520 px Breite und im Hochformat steht der Fuß zweizeilig, mit offener Bildschirmtastatur (Klasse `tw-kb`) einzeilig ohne Blätterleiste; „Anmelden“ im Kopf nur, wenn die Anmeldung von Hand erlaubt ist, sonst „Karte vorhalten“. Adressen `/terminal/assistent/stoerung|ticket|stillstand|rusten` mit Leseroute `…/anlage` (je am Schalter `fn_*` der Funktion, Tor und Rechte wie die Altwege), Skript `web/static/terminal-wizard.js`, Server `terminal_wizard.go`; die Schreibwege der Altseiten antworten bei `Accept: application/json` mit Schritt und Text (`terminalReportFail`, `terminalDowntimeReply`, `terminalSetupReply`), ohne Accept unverändert mit Weiterleitung. Einmal-Kennung `once` je Adresse, Anlage und Taste bzw. Stillstandsgrund (`terminal_once.go`; der Server speichert sie je Route und Anlage, ohne gültige Kennung lehnt der JSON-Weg mit 400 ab; wartet bis 10 s auf einen laufenden ersten Versuch), „Nochmal“ nach einer Netzstörung meldet nichts doppelt, Eingaben bleiben bei Fehler, Kartenwechsel (kein Neuladen; es zählt die Person beim Absenden) und Netzstörung stehen; „Noch da?“ 20 s vor der Rückkehr; Foto-Schritt (bis 3, verkleinert) nur mit erkennbarer Kamera, an Handy und Tablet auch ohne Schnittstelle; Rüsten: Tippen auf eine Rüsttaste startet sofort, eine andere beendet die laufende, „Fertig“; Nachtragen (letzte Kachel hinter den Rüsttasten) mit fester Auswahl für Beginn (vor 15 min bis vor 8 h) und Dauer, der Server prüft Listenwerte und Dauer ≤ Beginn (auch die Altseite `/terminal/rusten` nimmt nur noch Werte aus den Listen); Stillstand: Grund antippen startet, „Ende“ beendet. Handbuch (Kapitel „Anlagenterminal“, Skizze `hb-fig-terminal-assistent`) und Änderungsprotokoll nachgezogen; Test `TestTerminalWizardWritesRefusedAtMirror`/`…InMaintenance` belegt, dass die JSON-Schreibwege am Spiegel und in der Wartung abgewiesen werden. Jede Aufgabe von Claude geprüft, Korrekturrunden bis „clean“; Aufgabe 7 endete bei der Nachprüfung mit „Needs fixes“ (gofmt, veralteter Kommentar), behoben mit der Nacharbeit `4aac95a5`, vom Controller mechanisch nachgeprüft. Aufgabe 8: Prüfung fand den Überlauf des Fußes bei 480 px und 240 px sichtbarer Höhe (behoben, Korrekturrunde 1). Schlussprüfung (Claude: 0 kritisch, 1 wichtig, 9 klein; Codex: 0 kritisch, 11 wichtig, 4 klein) mit einer Korrekturwelle (Ledger `final-fixes.md`, `final-fix-report.md`): Kennung beim Stillstand je Grund, am Server an Route und Anlage gebunden, ohne Kennung 400, Festhalten nur des eigenen Eintrags mit Fristen, Panik vor dem Speichern gibt die Kennung frei; Weiter/Melden gesperrt, solange ein Foto vorbereitet wird; kein Rücksprung zur Startseite, solange gesendet wird; steht „Keine Verbindung“ an, kehrt das Terminal erst 10 Minuten nach der letzten Berührung zurück (Anwender 07.12.2026: „10 minuten obergrenze passt“); „Nochmal“ beim Rüsten wiederholt auch einen Tastenwechsel; Nachtragen nennt Beginn bzw. Dauer; Dateiname der Fotos nach Format. Korrekturrunde 2 nach der Nachprüfung (Ledger `final-fixes-2.md`, Bericht `final-fix-report.md` Abschnitt „Runde 2“): „unklar“ bleibt unklar; wurde unter einer Kennung mit anderen Eingaben gesendet, heißt es neutral „Schon gespeichert – vielleicht mit einer früheren Eingabe. Bitte in der Liste nachsehen.“; ohne gültige Kennung 400 vor allen Fachprüfungen; Rüsten und Stillstand geben die Kennung bei einer Panik vor dem ersten Speichern frei; Fotos, die das Terminal nicht lesen kann (HEIC, TIFF, ohne Bildtyp), lehnt der Assistent mit „Dieses Bildformat kann das Terminal nicht verarbeiten.“ ab, statt sie still zu verlieren. Korrekturrunde 3 (Ledger `final-fixes-3.md`): Bei „Keine Verbindung“ kehrt das Terminal genau 10 Minuten nach der letzten Berührung zurück (jede Berührung, auch „Weitermachen“, startet die Frist neu und hält wieder an; das Zeitlimit des Sendens verschiebt sie nicht; eine längere Rückkehrzeit gilt, ausgeschaltet keine Rückkehr); die Schreibmarke steht unmittelbar vor dem schreibenden Speicheraufruf (Wächter `TestTerminalOnceWritingMark`); freie Fotoplätze nur mit angenommenen Fotos; ein getauschtes Foto zählt als geänderte Eingabe. Bleibt bewusst: Anlagenbaum mit Unteranlagen ohne Recht (wie das alte Formular, Leseroute `can:false`), Personenprüfung über den Anzeigenamen und „Ende“/„Fertig“ gelten dem laufenden Vorgang (Paket 2), Anspruch, Fachänderung und Erfolgsvermerk nicht in einer Transaktion. Der Fotoschritt entfällt an Geräten ohne Kamera (Entwurf Festlegung 4, am Bau verfeinert: ohne Kamera-Schnittstelle gibt es ihn an Handy und Tablet, nie an fest montierten Terminals). Browserprüfung lokal (Edge, gerenderte Seiten, 1020 + 434 Schritte in 7 Größen hell/dunkel mit und ohne Karte, dazu Foto-Vorschau und Textschritt bei 240 px Höhe): kein Scrollen, keine Konsolenfehler. **Offen:** Abnahme am echten Gerät (Tastatur, Kartenleser, Berührung, Kamera – Anwender); Terminals über http statt https und ihre Kameras (nur das Handy/Tablet-Muster ist belegt – Frage an den Anwender, welche Terminals welche Adresse nutzen); die **Altseiten** `/terminal/rusten` und `/terminal/stillstand` (und die Formularwege von Störung/Ticket) bleiben als Rückweg, sind nicht mehr verlinkt und entfallen mit der nächsten Nebenversion; Paket 2 (Vorgänge, Vorgangsleiste, Fertigstellen-Assistent im Rahmen, Wartungen starten und fertig melden, Zeiterfassung, HMI-Auswahl, Schichtplan); **Ausblick:** eigener kurzer Assistent „Entnahme für diese Anlage“ für Material. Zurückgestellt (klein): Schritt „foto“ auch bei Status 400; urlencoded-Formulare bis 46 MiB; nach 409 mit Person zieht die Kartenleiste nicht sofort nach; feste px-Werte im Stilblock des Terminals; fast quadratische Querformat-Fenster von 650 bis 740 px mit rund 12 px Überlauf im Fotoschritt; `:has()` in einer Medienregel (alte Browser: nur kein Platzgewinn); „Höchstdauer überschritten“ nur als Fließtext im Kasten; „Ende“ eines Stillstands nicht an den angezeigten Stillstand gebunden (Bestand); kein eigener Text für den Lesebetrieb am Spiegel (die Meldung heißt dort allgemein „Das hat nicht geklappt“); Nachtragen nach einer Netzstörung verschiebt den Beginn um die Wartezeit; bei 320×568 eine Kachel je Seite (Idee: Kacheln mit `here` fest auf jeder Seite); die Grenze 30 Vorgänge je 10 min zählt jeder Server für sich; am Textschritt mit 240 px Höhe ist das Feld nur teilweise sichtbar (Fuß bleibt ganz). **Auf `main`** (07.12.2026, Merge `ebcf3068`, Dauerfreigabe; voller Lauf: nur `TestUUIDv7Policy` bekannt rot, unter Last rote Tests einzeln grün) und dem Testverbund (beide Server und Zeuge 0.82.116, aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft). Am Testverbund abgenommen (07.12.2026, 13 Punkte: je ein Vorgang über Störung, Ticket, Stillstand, Rüsten und Nachtragen; Wiederholung mit derselben Kennung legt nichts an, ohne Kennung 400; Abbrechen; Fehlerfall behält die Eingaben; bei Netzstörung auch mit verlorener Antwort genau ein Vorgang; am Spiegel entsteht nichts; 270 Ansichten in 9 Größen, hell und dunkel; Altseiten; Handbuch; keine ERR/FTL im Protokoll; Testdaten entfernt, Prüfkonto gesperrt). Befund: Im Querformat 844×390 ist im Prüfschritt das Feld „Kürzel/Name (freiwillig)“ nur zur Hälfte sichtbar (mit Paket 2 beheben). Nicht gesehen: echter Raspberry Pi mit Kartenleser und Kartenwechsel, Bildschirmtastatur, Kamera an einem festen Terminal, Meldung des Assistenten am Spiegel (dort gibt es keine Gerätesitzung), Rückkehr nach 10 Minuten und „Noch da?“ nach der Wartezeit, Doppel-Schutz an Stillstand und Rüsten. Offen: 10.10.0.202 (Anwender, mit Sicherung).

62. **0.82.117 Zeit 1 – harte Regeln und eine Schreibstelle** (Branch `feature/regelarbeitszeit`
    im Arbeitsordner `D:\pdh-zeit`, vom Anwender am 05.12.2026 beauftragt, Nachtrag mit 7a/7b am
    selben Tag). Entwurf `docs/superpowers/specs/2026-12-05-regelarbeitszeit-wochenende-design.md`
    (Abschnitt 12 und Nachtrag 13), Plan `docs/superpowers/plans/2026-12-05-zeit1-harte-regeln.md`,
    Befund `docs/superpowers/notes/2026-12-05-zeit-nachtrag-befund.md`, Ledger
    `.superpowers/sdd/2026-12-05-zeit1-harte-regeln/`. **Migration 257** (`257_time_hard_rules`:
    Auslöser an `time_entries`, Einstellung, Recht), neues Recht **`timetracking.admin`**
    „Zeiterfassung verwalten“ (Kategorie Zeiterfassung; an Rollen und Einzelrechte mit
    `system.manage_roles`, schließt `timetracking.view_all` ein), Einstellung
    `time_regular_day_minutes` (Vorgabe 480, Core-Einstellungen → „Zeiterfassung: Regelarbeitszeit“).
    Festlegungen:
    - **Eine Schreibstelle:** `internal/core/timecheck` (`Writer`: Create, Change, Stop, StopRunning,
      Reopen, Delete, Confirm; Modi Strict, FitGap, FitEdit). Außer dort schreibt nur `completion.go`
      und `work_move.go` (über den Writer) in `time_entries`; Wächter `TestTimeEntriesSingleWriter`,
      `TestWorkSessionsStartOnlyAtTerminal`, `TestWorkSessionsWriteSites`
      (`internal/web/time_single_writer_test.go`). `work_sessions` ohne Auslöser, nur Terminal und
      Anwesenheit schreiben dort.
    - **Sperre:** je Person `timecheck.Lock` (Schlüssel `'zeit:'` + Kennung als `uuid::text`), mehrere
      Personen sortiert; erst die Person, dann die Zeilen, `app_settings` (Nachfrage) zuletzt. `recmove`
      sperrt vor dem Umhängen die betroffenen Personen (8a). Die Sperre je Wartungsauftrag
      (`maintenance.LockTask`, 0.82.115) kommt, wo beide nötig sind, vor der Person; heute nimmt keine
      Transaktion beide.
    - **Eine laufende Zeit je Person** (Zeiterfassung und Terminal-Arbeit gegenseitig): Start beendet
      die laufende Zeit; mehrere laufende Altzeiten enden als Kette, nie hinter dem Beginn der neuen.
      Derselbe Start noch einmal: Zeit läuft weiter („Die Zeit läuft schon.“, API 200). Zweiter Stopp
      409 „Die Zeit läuft nicht mehr.“, fremde/ungültige Kennung 404.
    - **Vergessene Zeit** (über 18 h): beim Start eines Neuen nur bis zur Regelarbeitszeit gebucht,
      **einmal, ab dem Beginn**, mit Vermerk `timecheck.StaleNote`; wer selbst „Stopp“ drückt, bucht die
      volle Dauer. Vergessene Terminal-Arbeit endet wie bisher ohne Zeitbuchung (Prüfen im Reiter
      „Vergessen“).
    - **Prüfungen:** Ende vor Beginn, mehr als 5 Minuten Zukunft, Überschneidung (mit Satz, der die
      andere Buchung nennt); alte Überschneidungen bleiben, geprüft wird beim Ändern der Zeit. Board und
      Terminal buchen nur die freie Zeit (FitGap) und sagen es; Fertigstellen-Assistent und „Manuell
      erfassen“ sind streng (Ablehnung, Kollegin wird beim Namen genannt). Der Auslöser lehnt Schreiben
      außerhalb von READ COMMITTED ab.
    - **7a Terminal Gehen/Pause:** erst buchen, dann fragen („Macht jemand weiter?“,
      `zfrage:<Terminal>:<Person>` in `app_settings`); Übernehmen genau einmal (bedingtes Beanspruchen
      in derselben Transaktion wie der Start), „Nein“ geht auch ohne Karte (zieht nur den Ablauf vor),
      Ablauf nach 5 Minuten wie „Nein“ per Hintergrundlauf (`StartZeitAskExpiry`, alle 30 s, nicht am
      Spiegel/in der Wartung), „wartet“ nur beim Gehen und nur aus „In Arbeit“ mit NOT EXISTS
      (Restfenster „Start im selben Augenblick“ hingenommen; Schließen ginge mit `FOR SHARE` auf der
      Vorgangszeile im Startweg). Das Fenster zeigt Vorgang und Namen nur einer Karte, die den Vorgang
      sehen darf.
    - **7b Korrektur:** Eine korrigierte Zeitbuchung wird in die **längste** freie Strecke eingepasst,
      bei gleicher Länge die späteste (FitEdit; Wechsel auf „späteste“ = eine Zeile `longestGap` →
      `latestGap`); Hinweis und Verlauf nennen die gebuchte Strecke („(gebucht: …)“); ohne Lücke
      Ablehnung „Keine freie Lücke …“. Die Arbeitszeit (Sitzung) wird nicht eingepasst.
    **Die fünf Fragen F1–F5 (Entwurf 13.6) sind Vorschläge der Sitzungsleitung, nicht vom Anwender
    beantwortet** – gebaut ist jeweils der Vorschlag: F1 Nachfrage auch für die Terminal-Arbeit; F2
    Pause: Nachfrage ja, „Nein“ lässt den Vorgang in Arbeit; F3 keine Antwort wie „Nein“; F4 längste
    freie Strecke (bei gleicher Länge die späteste); F5 Vorgänge außerhalb des Terminals/Projekte: Zeit
    endet mit Hinweis ohne Nachfrage. Das Handbuch beschreibt den gebauten Stand.
    **Stand:** gebaut, Schlussprüfung (Claude und Codex) mit Korrekturwelle und Korrekturrunde 2
    erledigt; origin/main (0.82.116) eingearbeitet (Migration 257 frei, keine Dopplungen, keine neue
    Schreibstelle von Zeiten auf `main`); auf `main`/Testverbund: offen.
    **Vor dem Einspielen auf 10.10.0.202** (nur lesen): `SHOW default_transaction_isolation;` (muss
    `read committed` sein – der Auslöser lehnt sonst jedes Schreiben von Zeiten ab); Anzahl Personen mit
    mehreren laufenden Zeiten und mit Zeiten über 18 h:
    `SELECT count(*) FILTER (WHERE n > 1) AS mehrere, count(*) FILTER (WHERE alt) AS vergessen FROM (SELECT user_id, count(*) n, bool_or(started_at < now() - interval '18 hours') alt FROM time_entries WHERE ended_at IS NULL GROUP BY user_id) x;`
    und wie oft eine Person eine laufende Zeit im PDH und zugleich eine laufende Arbeit am Terminal hat:
    `SELECT count(*) FROM time_entries t JOIN work_sessions w ON w.user_id = t.user_id WHERE t.ended_at IS NULL AND w.ended_at IS NULL;`
    – bei jedem Treffer beendet der erste Stopp oder Start nach dem Update eine der beiden; die andere
    wird auf die freie Lücke gekürzt oder endet, wenn keine bleibt, mit 0 Minuten („ohne Buchung“, im PDH
    nachtragbar; abgelehnt wird nichts, Test `TestLegacyClockAndWorkResolve`). Die Migration bildet für
    schon parallel laufende Zeiten keine Kette (gewollt).
    Bekannte Grenzen und Geparktes (Einzelheiten im Ledger `progress.md` und den Prüfberichten):
    - Ablehnungssätze der Schreibstelle sind **zusammengesetzt** („Die Zeit überschneidet sich mit
      deiner …“, „Bei … überschneidet sich …“) und bleiben in en/mk/ro/tr deutsch (7b K5); die festen
      Sätze (Zukunft, Ende vor Beginn, „läuft nicht mehr“, „Keine freie Lücke …“) sind übersetzt.
      Terminal-Verlaufstexte sind nur deutsch.
    - 7b/Aufgabe 7: K2/K6 Mitwirkende bei gekürzter bzw. übersprungener eigener Zeit still weggelassen
      (Entscheidung des Anwenders); K3 „schon anders gebucht“ statt „inzwischen beendet“, wenn die Uhr
      zwischendurch beendet wurde.
    - Aufgabe 6: `stop_ohne` an Anlage/IT/Sonstiges bleibt nach einer Korrektur ohne Buchung (am Vorgang
      nicht); unerwartete Ablehnung am Terminal nennt „schon anders gebucht“; `start_zeit_vergessen`
      ohne Namen bei mehreren Personen am Terminal.
    - Aufgabe 4: 409-Meldung bei vergangenem Beginn nennt die laufende Zeit „von … bis jetzt“, obwohl
      sie weiterläuft; die Stopp-Antwort nennt als Kette beendete ältere Zeiten nicht; Einstellung
      `time_regular_day_minutes` ist global (Test `service_integration_test.go` kann bei parallelen
      Paketen flackern).
    - 7a: N2 Löschen der Nachfrage und „wartet“ nicht in einer Transaktion (Restrisiko); N3
      `LIKE 'zfrage:%'` alle 30 s.
    - 8a: K-1 Quelltext-Wächter `recmoveLocksPeople` prüft nur die Zeichenkette; K-3 `work_sessions`
      ohne Index auf `(ref_type, ref_id)` (Umwandeln liest die Tabelle zweimal ganz; Index nur per eigener
      Migration); K-4 Kommentar an `Convert`.
    - Aufgabe 1/2: `DISABLE TRIGGER` in Tests wirkt datenbankweit; Rechte-Test prüft nur admin überall;
      Lesefehler der Regelarbeitszeit in `core_settings.go` fällt still auf 8:00.
    - Aus der Schlussprüfung: Verklemmung zwischen direktem SQL-UPDATE und `Writer.Change` nur mit
      direktem SQL; „Stopp“ von Hand ohne 18-h-Kappung (Entwurf); 5 min Zukunft = Uhrentoleranz;
      Restfenster gleichzeitiges Gehen (wie 7a); Kartenwechsel am Namen → Terminal-Paket.
    - Aus Korrekturrunde 2 (klein): Die Rücknahme im Fertigstellen-Assistenten vergleicht die Anlage
      nicht (enges Fenster); `TestTerminalWeiterDeadlinePassesWhileLocked` wartet auf eine echte Frist
      von 1,5 s (kann unter Last rot werden); `TestCompletionUndoOwnBookingWithoutStart` erzwingt keinen
      Rest unter der Mikrosekunde; `Reopen` tut still nichts, wenn das Ende der gestoppten Uhr nicht mehr
      passt.
    Offen: Merge, Testverbund, 10.10.0.202 (Anwender, mit Sicherung; vorher die Lesebefehle oben),
    Anwender-Antworten zu F1–F5.
63. **0.82.118 Zeit 1 – Nacharbeit aus der Abnahme** (Branch `fix/zeit1-nacharbeit`, keine Migration, kein neues Recht;
    Abnahme von 0.82.117 am Testverbund 07.12.2026 bestanden, Bericht im Scratchpad `abnahme117/bericht.md`):
    Laufzeit-Anzeige auf /time rechnet aus `data-started` (Unix-Millisekunden) statt „NaN“, nie negativ; Fenster
    Starten/Manuell/Bearbeiten der Seite /time passen auf kleine Bildschirme (`te-modal` in `pdh.css`, `100dvh`,
    Knopfzeile bleibt sichtbar); „Ende vor Beginn“ meldet in der Oberfläche 409 „Das Ende liegt vor dem Beginn.“ wie
    die Schnittstelle; „1 Minute“ in der Einzahl; Monatsdiagramme laden leise und melden echte Fehler („Diagramme
    nicht geladen“); Handbuch: Board bucht die späteste freie Lücke ab 1 Minute. Prüfregel für das Server-Protokoll
    findet jetzt auch das JSON-Format (`"level":"error"`). Schlussprüfung Claude und Codex grün. Offen: Browserprüfung
    am Testverbund (Fenster bei 390 px, Laufzeit-Anzeige), 10.10.0.202 (Anwender, mit Sicherung). Bekannt: Ein Hinweis
    steht nach dem Neuladen zweimal in „Letzte Meldungen“. **Auf `main`** (07.12.2026, Merge `7861440e`, Dauerfreigabe)
    und dem Testverbund (beide Server 0.82.118, aktiv jetzt `pdh` 10.10.0.14); im Browser abgenommen (Fenster bei 390 px
    rollbar mit sichtbarem Speichern, Laufzeit ohne NaN, 409-Meldung, Einzahl, Diagramme, 32 Ansichten ohne Befund;
    Testdaten entfernt, Prüfkonto gesperrt). Offen: 10.10.0.202 (Anwender, mit Sicherung).

64. **Baum und Detail Paket 3a Verwaltung = 0.82.119** (Plan
    `docs/superpowers/plans/2026-12-05-baum-detail-paket3-verwaltung.md`, Ledger
    `.superpowers/sdd/2026-12-05-baum-detail-paket3-verwaltung/`, Branch
    `feature/baum-detail-verwaltung`, Arbeitsordner `D:\pdh-verwaltung`; Migration 258
    `258_user_widget_layouts`, kein neues Recht): Im neuen Rahmen stehen die Einstellungen der
    Verwaltung links in einem Einstellbaum mit Gruppen (`settings_tree.go`, `settings_frame.go`), die
    Mitte zeigt die Seite; Server-Einstellungen ohne Reiterleiste, Core-Einstellungen ohne Kacheln;
    Speichern und Verwerfen nur im Menüband (`settings_ribbon.go`, `pdh-settings.js`, Nachfrage bei
    ungespeicherten Änderungen); Core-Einstellungen ohne Auswahl zeigen ein Cockpit aus Widgets auf
    dem Raster der Startseite (`cockpit.go`, `user_widget_layouts`, Firmenvorgabe mit
    `system.ui_defaults`); Personen mit Einzelrechten sehen genau ihre Abschnitte
    (`coreSectionAllowed`), firmenweite Werte nur mit Recht überall; ohne Cockpit-Widget führt
    `/core/settings` aufs erste sichtbare Blatt (Hinweis, Fehler und `baum=1` bleiben erhalten);
    Strg+K findet Einstellseiten; Handbuch mit Skizze `hb-fig-settingstree`. Klassischer Rahmen
    unverändert (Goldens, `TestClassicTopbarUnchanged`; einzige Änderung der Goldens beim Merge: die
    Karte „Zeiterfassung: Regelarbeitszeit“ von 0.82.117). Beim Merge mit 0.82.117 bekam diese Karte
    den Abschnitt `zeiterfassung` (Einstellbaum › Betrieb & Geräte › Zeiterfassung, Recht
    `timetracking.admin` überall über `coreTimeAdmin`, Speichern im Band, Rücksprung
    `?abschnitt=zeiterfassung`; der Schreibweg lehnt jetzt auch am Terminal und in der Kurzsitzung am
    Leitstand ab). Korrekturrunde nach der Schlussprüfung (Ledger `final-fixes.md`,
    `final-fix-report.md`): F1 „Speichern“ im Band sendet nie ein Aktionsformular (nur markierte
    Einstellformulare, sonst Hinweis „‚…‘ hat einen eigenen Knopf.“); F2 der Abruf der
    Betriebssystem-Karte behält den Abschnitt; F3 ein veralteter oder nicht erlaubter `?abschnitt=`
    führt aufs erste eigene Blatt; F4 ein Lesefehler setzt im Cockpit nie die Programmvorgabe als
    Firmenvorgabe („Nicht gespeichert.“); F5 ein zweites geändertes Formular bleibt nach dem Speichern
    „ungespeichert“ (Nachfrage mit dem PDH-Dialog, Rückgängig); F6 während eine Speicher-Anfrage läuft,
    sendet kein zweites Formular („Speichern läuft …“, Antworten der eigenen Anfrage zugeordnet); F7 der
    Abruf (`every`) ersetzt keine getippten Eingaben; F8 Vorlagenfehler in SNMP und ESPPDH setzen
    `X-PDH-Error` vor dem ersten Byte (`writePanel`); F9 Kommentar in `ui_frame.go`, K5 über den Handler
    getestet, Skizzen-Test prüft alle Feldnamen und die Überschrift. Wächter
    `TestSettingsScriptTextsInBoot` (alle Texte von `pdh-settings.js` in `pdh-boot` und den Katalogen).
    Bekannte Grenzen: N4 `/core/settings` ohne jeden eigenen Abschnitt führt im neuen Rahmen auf
    „Kategorien“ (nur über eine eingetippte Adresse); C-A1b/C-A2b Rechte „nur überall“ auch im
    klassischen Rahmen (Menüeintrag Core-Einstellungen, Standards für alle) – gewollt, Entscheidung des
    Anwenders; Bestand, nicht aus diesem Paket: C-A1c Datenbanktext im Hinweis von
    `CompletionSettingsWeb`, C-A2a `widgetsSave` gibt auf der Startseite den Datenbankfehler aus, C-Bb
    `SaveCoreSettings`, `SaveDueDateSettings`, `SetupSettingsWeb` schreiben ohne Transaktion; die Texte
    von `pdh-edit.js` (z. B. „Gespeichert“, „Änderungen speichern?“) sind seit 0.82.68 nur deutsch, ebenso
    „Die Anzeige ist fehlgeschlagen.“; widerlegt: C-Cc, C-D1a, C-D1b. Befunde im Bestand: R1 Sackgasse
    „Startseite-Vorgaben“ behoben; R2 `canManageUsers`/`canManageRoles` lassen das Recht in irgendeiner
    Abteilung genügen (gehört zu 3b, mit Frage an den Anwender); R3 Server-Einstellungen nur Rolle
    admin (so gewollt); R4 Kategorien lesen ohne Recht (so gewollt); R5 Schreibwege der Benutzer einzeln
    prüfen (3b Aufgabe 17). Restliste für Paket 5: die übrigen Einstellseiten haben noch eine eigene
    `<h1>` und eigene Knöpfe (Seitenvorlagen); kleine Befunde aus den Prüfungen stehen in `progress.md`
    („minor“). Browserprüfung lokal mit echtem htmx: siehe `task-14-report.md` (vor der Korrekturrunde);
    am Testverbund noch nicht geprüft. Lokale Browserprüfung nach der Korrekturrunde (`browser-local.md`) fand W1:
    „Speichern“ im Band schlug bei UniFi, Omada, Zertifikaten und SNMP-Profil fehl (Formular verwies mit
    `hx-disabled-elt="find button"` auf den im neuen Rahmen fehlenden Knopf); behoben in den Vorlagen (Attribut nur
    unter `{{if not .NewFrame}}`, Wächter `hx_relative_test.go`), ein zuerst gebauter globaler htmx-Wächter wurde auf
    Einwand von Codex zurückgenommen. **Auf `main`** (07.12.2026, Merge `42d29005`, Dauerfreigabe) und dem
    Testverbund (beide Server 0.82.119, Migration 258, aktiv jetzt `pdh-server` 10.10.0.17, keine Fehler im
    Protokoll); im Browser abgenommen (Speichern im Band bei UniFi, Omada, Cloudflare und Zeiterfassung,
    F1–F7, klassischer Rahmen, 16 Ansichten ohne Befund; die Betriebssystem-Aktion ist im Verbund nicht
    prüfbar; Prüfkonto gesperrt). Offen: 10.10.0.202 (Anwender, mit Sicherung). Nächster Schritt: 3b
    (Benutzer, Rollen, Abteilungen, Rechte).
65. **Bäume auf allen Seiten, Teil 1 = 0.82.120 (vorläufig)** (Anwender 07.12.2026; Plan
    `docs/superpowers/plans/` laut Ledger `.superpowers/sdd/2026-12-07-baeume-alle-seiten/`,
    Branch `feature/baum-detail-bereiche`; keine Migration, kein neues Recht; vorläufige Nummer, die
    endgültige setzt der Koordinator beim Merge, 0.82.118/0.82.119 sind anderen Paketen vorgemerkt).
    Baum-Baustein mit Symbol am Blatt, zweiter Zeile (Zuständig, Fälligkeit/überfällig) und
    Status-Marke, Knöpfe „Alle aufklappen/zuklappen“, Filter auch über die zweite Zeile; Lagerorte
    mit Ersatzteil-Symbol, Nummer, Menge und Marke (Niedrig/Kritisch/Leer/Gesperrt). Art-Symbol in
    gemischten Listen (Reiter „Vorgänge“ an der Anlage, „Geöffnet“, Zeitbuchungen).
    **Ruling: ein Symbol je Vorgangsart gilt für alle Stellen** – `recordIcon(art)`/Vorlagenfunktion
    `kindIcon` sind die einzige Quelle (Register `record.<modul>`, /admin/icons); Menüeinträge folgen
    ihr, solange `nav.<Schlüssel>` nicht ausdrücklich gesetzt ist. Wächter:
    `TestNoFixedKindSymbolsInSources` findet jedes Vorgabesymbol im Quelltext (Muster aus dem Register,
    plus `kindSymbolExtra`); erlaubte Fundstellen mit Begründung je Zeile in
    `internal/web/testdata/kind_symbol_exceptions.txt` (neue feste Symbole umstellen oder dort mit
    Satz eintragen; tote Einträge lassen den Test scheitern). Weitere Wächter:
    `TestKindIconsRenderedFollowRegister`, `TestKindIconsAgree`, `TestStaticScriptsParse` (node --check).
    Beim Einmerge von 0.82.117 (Zeit 1) fanden sich zwei neue feste Symbole im Handbuch (Rüsten,
    Stillstand) und vier „So meldest du …“ mit dem Störungs-Dreieck – umgestellt.
    Bekannte Grenzen (klein, nicht behoben): der Zähler der Ausnahmen kennt nur die ersten 30 Zeichen
    ab dem Symbol (K-1); Migrationen (`.sql`) werden nicht durchsucht, einzige Stelle ist
    `migrations/159_setup_times.up.sql:85` (K-2); der Wächter sucht die Vorgaben, nicht die von der
    Firma geänderten Symbole; `TestStaticScriptsParse` und `TestOpenedKindsFromBoot` überspringen
    ohne `node`; die Ausnahmenliste ist je Symbolbedeutung begründet (Warnung, Taste, Zustand), nicht
    je Zeile einzeln formuliert.
    Korrekturrunde nach der Schlussprüfung (`final-fix-report.md` im Ledger): Tonfarbe der Blattsymbole
    (`.wt-row > .ti:not(.wt-ic)`), Status-Pille mit Rahmen im Kontrastmodus, Symbol-Wächter mit Grenze
    vor `-` und Test über `buildWorkAreaFrame`. **Grenzen, bewusst:** „Geöffnet“ (seit 0.82.88) merkt
    Titel im Browser der Person (Schlüssel `openedUserKey`, beim Abmelden geleert) und prüft die
    Sicht nicht neu – nach einem Rechte- oder Abteilungswechsel bleibt der Titel bis zum Schließen
    stehen, die Seite selbst prüft den Zugriff; K1 `node` fehlt → Skripttests (`TestTreeJSExpandAll`,
    `TestStaticScriptsParse`, `TestOpenedKindsFromBoot`) überspringen; K2 „Alle aufklappen“ setzt den
    Fokus in den Baum. Die Status-Marke am Lagerblatt folgt dem Gesamtbestand des Teils wie Liste,
    Statusfilter und Startseiten-Widgets (Teil-Eigenschaft, kein Bestand je Ort).
    Offen: Merge, Testverbund, Browserprüfung (Aufgabe 1.11: Baum, Reiter „Vorgänge“, Geöffnet,
    Zeitbuchungen bei 390/1366 px in beiden Rahmen, Fiori/Fluent, hell/dunkel; Symbolwechsel unter
    /admin/icons), 10.10.0.202 (Anwender, mit Sicherung).
    Auf `main` (08.12.2026, Merge `6f206bcf`) und dem Testverbund (beide Server 0.82.120, aktiv `pdh` 10.10.0.14);
    Abnahme im Browser bestanden. Kleinbefunde: Titel in „Geöffnet“ beginnt mit „PDH – “; an der Anlage › Vorgänge
    sehen erledigt und niedrig gleich aus; Kurzansicht trägt nicht in „Geöffnet“ ein; Ticket-Baum zeigt das
    Prioritätssymbol; `/chat/api/bootstrap` einmal 500; beim Update startete 0.82.119 viermal mit neuen Vorlagen (fatal
    `kindIcon`) – beim nächsten Update beobachten.

66. **0.82.121 Projektmodus B1 (Grundlage)** (Wunsch des Anwenders 05.12.2026; Entwurf
    `docs/superpowers/specs/2026-12-05-projektmodus-pflichtenhefte-design.md`, Plan
    `docs/superpowers/plans/2026-12-05-projektmodus-b1.md`, Ledger
    `.superpowers/sdd/2026-12-05-projektmodus-b1/`; Branch `feature/projektmodus`, lokal, nicht gepusht; Migrationen 259
    `infra_construction` und 260 `infra_construction_lock` (umnummeriert, 258 ging an `user_widget_layouts`); Rechte `infrastructure.construction` („Anlagen im Bau –
    Sonderrecht“) und `infrastructure.invest` („Investitionen“), per Migration nur an die Rolle Administrator): Projekte
    haben eine Mitgliederliste (Karte „Mitglieder“, Mitglieder sehen das Projekt; pflegen: Projektleitung oder
    Sonderrecht); eine Anlage kann „im Bau“ sein – Nicht-Mitglieder sehen nur den obersten Knoten mit „Im Bau“ und eine
    Hinweisseite, Mitglieder und Inhaber des Sonderrechts sehen alles, Administratoren immer. Eine Regel `constructionSees`
    für Sicht, Benachrichtigungen und Empfänger, Sicht in allen Listen über `sightSQL`/`sightCond` (Wächter
    `TestSightSQLEverywhere`, `TestConstructionSightCoverage` mit Tempo-Test, `TestConstructionFailsClosed`). Der Schalter
    „Projektmodus“ (Karte im Reiter Stammdaten der Anlage, Haken „als Anlage im Bau anlegen“) ist **bis B2 verborgen**:
    ohne `PDH_CONSTRUCTION_PREVIEW=1` in der Einstellungsdatei liefern Karte und Schalter-Wege 404. Antworten des
    Anwenders vom 05.12.2026 (wörtlich „1-alle nur ausgegraut, 2 ja mit recht investitionen, 3 ja, 4 ja, 5 ja., 6 passt,
    7 ja“, berichtigt „mit sonderrech ansehen und bearbeiten, Administatoren dürfen alles“, „2 passt“): ohne Mitgliedschaft
    nur ausgegraut, mit Sonderrecht ansehen und bearbeiten; „Investitionen“ lässt Mitglieder über die Abteilungsgrenze
    bearbeiten; Nicht-Mitglieder sehen nur den obersten Knoten; Wartungspläne im Bau ruhen (B2); Übergabe warnt und
    verlangt einen Grund (B2); Cybersecurity-Recht wie empfohlen; „Abnahme“ als Art mit Teil C. Dazu die vier Antworten zu
    B1: Mitgliederliste sofort nutzbar auch ohne Schalter (A), IT-Geräte und Messstellen „sichtbar mit Fachrecht“ (als
    Anlage nur „… – Im Bau“), Entfernen eines Mitglieds mit offenen Vorgängen lässt die Zuweisung stehen und meldet es der
    Projektleitung (A), Testverbund darf mit Vorschau laufen (Antwort 4; danach Variable wieder entfernen). Handbuch (Kapitel
    „Aufgaben & Projekte“, „So nimmst du jemanden ins Projekt auf“) und Änderungsprotokoll nachgezogen; Abschnitt
    `#construction` und Skizze folgen mit B2. **Offene Fragen an den Anwender:** (1) Ruling 1 aus dem Ledger:
    „Investitionen“ hebt die Abteilungsgrenze an **IT-Gerät und Messstelle nicht** auf (Fachrecht plus Abteilung wie ohne
    Bau; der Entwurf schweigt dazu) – soll es das tun? (2) Bestand: `POST /api/v1/faults` prüft beim Anlegen die
    Abteilung des Ziels nicht (auch ohne Bau; die Sperre des Baus greift) – so lassen oder schließen? **Merge-Hinweis:** `origin/main` (0.82.118) ist eingearbeitet; die neue Anlagen-Historie von main (`infra_history.go`) nimmt
    jetzt dieselbe Sicht samt Bau-Sperre wie der Reiter „Vorgänge“ (`infraSightSets`: sichtbare und nicht gesperrte Anlagen
    einmal je Aufruf aus `sightInfraCond`/`sightLockCond`, `recScopeAt`/`histInlineCond`; Platzhalter jetzt vier statt drei,
    `$7–$10`); `scopeCond` und `scopeFreeCTE` entfallen. Test `TestConstructionTimeEntryAccess` an die harten Zeitregeln
    von main (Migration 257, keine Überschneidung) angepasst. **Stand 08.12.2026: auf dem
    Branch `feature/projektmodus`, Merge ausstehend** (origin/main 0.82.120 eingearbeitet, Version 0.82.121, Migrationen 259/260;
    Schlussprüfung grün: Claude kein Befund, Codex Freigabe). Geparkte Rulings in Kurzform (Ledger
    `.superpowers/sdd/2026-12-05-projektmodus-b1/progress.md`): Leitstand-/Terminal-Token liest und reserviert Material an
    Vorgängen im Bau (K2, bleibt B2); Zeitbuchungen unter Bau-Sperre (Teamleitungen ohne Mitgliedschaft sehen Zeiten an
    Anlagen im Bau nicht mehr, Summen kleiner); „Investitionen“ hebt die Abteilungsgrenze an IT-Gerät/Messstelle nicht auf;
    Mitgliedschaft erweitert die Abteilungssicht nicht (Entwurf 4.2 wörtlich); Empfänger der Bau-Hinweise = wer den
    Datensatz im Bau sehen darf; App-Anlagenliste bleibt B2. **Offen:** Browserprüfung, Testverbund mit Vorschau (beide Server, danach Vorschau-Variable
    entfernen und 404 prüfen), Schlussprüfung, Teil B2 (Schalter sichtbar, Wartungspläne ruhen, Übergabe), Teil C.
    **Auf `main`** (08.12.2026, Merge `93222742`) und dem Testverbund (beide Server 0.82.121, Migration 260, aktiv `pdh-server` 10.10.0.17). Am Testverbund im Browser abgenommen (384 Ansichten, beide Rahmen, Fiori/Fluent, hell/dunkel, 390/1366 px; Nicht-Mitglied sieht keine Namen oder Titel verborgener Anlagen und Bau-Störungen, Zählzeile ohne verborgene Anlagen; Vorschau-Schalter danach entfernt, Prüfkonto gesperrt, Testdaten entfernt). Offen: 10.10.0.202 (Anwender, mit Sicherung).
67. **cloudflared aktuell halten, Teil 1 = 0.82.122** (Anwender 07.12.2026: „baue noch eine claudflared update funktion mit ein“; Entwurf `docs/superpowers/specs/2026-12-07-cloudflared-update-design.md`, Plan `docs/superpowers/plans/2026-12-07-cloudflared-update-teil1.md`, Ledger `.superpowers/sdd/2026-12-07-cloudflared-update-teil1/`; Branch `feature/cloudflared-update`, ab `main` 0.82.115). **Stand:** 0.82.122, lokal, Merge folgt (origin/main 0.82.121 eingearbeitet, keine Dopplungen); keine Migration, kein neues Recht (`system.cloudflare` überall plus Server-Einstellungen). Inhalt: Karte „cloudflared auf diesem Server“ im Reiter „Cloudflare-Tunnel“ (Update-Agent `GET /v1/cloudflared/status`, Aktionen Prüfen, Aktualisieren, Zurück, Tunnel neu starten, Abbrechen), `.deb` von GitHub mit zwei Prüfsummen, Rückfall mit Prüfung des Tunnels, gemeinsame Sperre (`lockCloudflared`, kurzer Besitzer), Auftrag übersteht Neustart des Agenten, Warnung „Tunnel gestört“ in der Statusleiste beider Rahmen und Meldung an die Berechtigten, Handbuch (Kapitel „Server“, „Versionen & Updates“, „Administration“). Nicht in Teil 1: Schalter „automatisch aktuell halten“ mit Karenz im Wartungsfenster (Teil 2), Verbund mit Spiegel zuerst (Teil 3); im Verbund zeigt die Karte den Hinweis „kommt mit einer späteren Version“.
    **Automatisch getestet:** Agent (Erkennung, Download und Prüfsummen, Schritte, Rückfall, Wiederaufnahme, Sperre; `-race` im Linux-Container), Web (Karte je Zustand, Rechte, Rückfrage, Wächter, Handbuch `TestHelpCloudflaredUpdate`), Skript der Fußleiste mit Node (`TestClassicFooterShowsCfdWarn`, frische Erfolgsmeldung bleibt einen Abruf lang stehen). **Nur lokal gesehen:** Karte in 16 Zuständen × Fiori/Fluent × hell/dunkel × 320, 390, 768, 1024, 1366 px (Vorschau mit `PDH_CFD_PREVIEW=<Ordner> go test ./internal/web -run TestCloudflaredCardPreview`, 342 Ansichten in Edge): kein waagrechter Überlauf, keine Konsolenfehler, Befehle und Knöpfe brechen um, Rückfrage per Tab und Enter bedienbar; Statusleiste mit Warnung bei 320 und 390 px. Der Zustandstext der Karte nimmt seit der Vorschau die Textfarbe (nur das Symbol ist farbig), weil Amber auf Hell nur rund 3:1 hat. Die globalen Knöpfe (`btn-primary` auf Dunkel rund 3,2:1) sind nicht Teil dieses Pakets. **Nicht gesehen:** die echte Seite mit echten Symbolen, ein echtes Update, der Rückfall an einem echten Server, die Rückfrage mit htmx.
    **Auf `main`** (08.12.2026, Merge `30957f4d`, Dauerfreigabe) und dem Testverbund (beide Server 0.82.122, aktiv jetzt `pdh` 10.10.0.14, Spiegelung läuft, keine Fehler im Protokoll). Im Browser abgenommen (20 Ansichten, beide Rahmen, Fiori/Fluent, hell/dunkel, 390–1366 px, kein Überlauf, keine Konsolenfehler): Karte zeigt „Paket (.deb), vom PDH aktualisiert“, installiert/läuft 2026.10.6 mit 4 Tunnelverbindungen, im Verbund den Hinweis „kommt mit einer späteren Version“ und nur „Jetzt prüfen“ (gedrückt: neueste 2026.12.0); Prüfkonto gesperrt. Klein: die Karte lädt nach dem Seitenaufbau einige Sekunden nach („wird geladen …“). Nicht gesehen (im Verbund nicht erreichbar): Aktualisieren, Zurück, Neustart, Fortschritt. **Offen:** 10.10.0.202 nur durch den Anwender, mit Sicherung (dort läuft ein echter Tunnel; Weg B über das `.deb` von GitHub trotz Paketquelle von Cloudflare).
    **Geparkt (klein):** Gesamtdauer der gemeinsamen Sperre im schlimmsten Fall rund 16 Minuten, das Wartungsfenster gibt nach 15 auf (Teil 2: bei der Automatik klären); 99 s im Zeitlimit-Zweig knapp unter den 100 s von Cloudflare; gleiche Meldung wird nicht erneut vorgelesen; Rückfrage-Token ist nicht an die Art der Aktion gebunden (gleiches Recht für alle Aktionen); Warnung und Meldungen stehen nur deutsch; Erfolgstexte der Fußleiste werden erst beim zweiten Abruf (bis 15 s) durch die Warnung ersetzt; Texte der Karte nur deutsch wie der übrige Reiter.

68. **0.82.123 Bildschirmschoner (Weg 1)** (Wunsch des Anwenders 05.12.2026; Entwurf und Plan `docs/superpowers/specs/` bzw. `docs/superpowers/plans/2026-12-05-bildschirmschoner-weg1.md`, Ledger `.superpowers/sdd/2026-12-05-bildschirmschoner-weg1/`; Branch `feature/bildschirmschoner`, gebaut als 0.82.113, mit dem Merge auf 0.82.123 und die Migrationen 256/259 auf **261 `261_screensaver`** und **262 `262_saver_pass_lock`** umgestellt, Merge-Bericht `merge-123-report.md` im Ledger-Ordner): Nach einer einstellbaren Zeit ohne Bedienung zeigt das PDH die für den Bildschirmschoner freigegebenen Folien des Infobildschirms (installierte App und Browser, Skript `pdh-saver.js`, Anzeige `pdh-schoner.js`); beim Anspringen ist die Person abgemeldet, mit nicht gespeicherten Eingaben wird gesperrt und nur dieselbe Person entsperrt (Kennwort, Karte nur wo erlaubt, Wartezeit nach Fehlversuchen). Profile mit Abteilung unter Verwaltung → Gestaltung, Zuordnung eines PCs unter Verwaltung › Einstellungen › Stammdaten & Gestaltung › „Bildschirmschoner dieses Geräts“ (seit 0.82.125; die Gruppe „Oberfläche“ unter Ansicht entfällt), Freigabe je Folie auf der Seite „Infobildschirm“. Neue Rechte `screensaver.release` (Folien freigeben) und `screensaver.assign` (Browser einem Profil zuordnen), Kategorie „Leitstand & Dashboards“. Schlussprüfung (Claude und Codex) mit mehreren Korrekturrunden erledigt. **Merge vom Anwender freigegeben (08.12.2026, „1-mergen“) mit zwei bekannten Grenzen angenommen:** eine verspätete Antwort kann nach dem Entsperren ein neues Token löschen, und eine übernommene Sperre kann ein paralleles Entsperren überleben (Wirkung nur: einmal mehr anmelden bzw. entsperren). **Grafana-Folien sind im Schoner ausgelassen** (er läuft ohne Anmeldung, Grafana kennt keine Abteilungen). **Auf `main`** (08.12.2026, Merge `4264104f`) und dem Testverbund (beide Server und Zeuge 0.82.123, Migrationen 261 und 262, aktiv jetzt `pdh-server` 10.10.0.17). Im Browser abgenommen (32 Ansichten Fiori/Fluent, hell/dunkel, 390/1366 px ohne Überlauf und Konsolenfehler; Testfolie „ZZ-S123“ nach 62 s im Schoner, mit ungespeicherter Eingabe gesperrt und nach dem Entsperren erhalten, ohne Eingabe abgemeldet – in beiden Rahmen; Handbuch in der Du-Form; Testdaten entfernt, Prüfkonto gesperrt). Nicht gesehen: Touch am echten Gerät, Profil mit Abteilung, zugeordnetes Gerät, Karte am Leser, Rollentausch beim Entsperren. Offen: 10.10.0.202 (Anwender, mit Sicherung).
69. **0.82.124 Term 3 Terminals über Tailscale** (Anwender 08.12.2026; Entwurf und Plan in `D:/hmi-kiosk-pi-entwurf/`, Ledger `.superpowers/sdd/2026-12-08-term3/`; Branch `feature/term3-tailnet`, lokal, nicht gepusht; `origin/main` 0.82.123 eingearbeitet, keine Migration, kein neues Recht): Tailnet-Name je Server in Core-Einstellungen → Terminal (`terminal_tailnet.go`, Schlüssel `terminal.tailnet_url.<Servername>`, `POST /core/settings/terminal/tailnet`, Recht `system.manage_users` überall); `GET /api/terminal/v1/device` meldet gekoppelten aktiven Geräten den `tailnet_url` des antwortenden Servers (nie über `/pair`); Kamera-Tasten verschwinden am Terminal ohne Kamera (`pdh-camera.js`); Hinweis „nur Firmennetz seit über 3 Tagen“ in der Kiosk-Liste (`terminal.tailnet_seen.<Gerät>`). Schlussprüfung Claude + Codex in sieben Runden erledigt. Terminal-Repository `hmi-kiosk-pi`, Branch `feat/term3-tailscale`, noch nicht gepusht. **Auf `main`** (08.12.2026, Merge `b65691df`) und dem Testverbund (beide Server 0.82.124, aktiv jetzt `pdh` 10.10.0.14). Im Browser abgenommen: Karte „Kiosk-Terminals: Tailnet-Name der Server“ unter Core-Einstellungen › Terminal mit beiden Feldern, Name speichern und wieder leeren (Automatik frei), 16 Ansichten Fiori/Fluent, hell/dunkel, 390/1366 px ohne Überlauf und Konsolenfehler, Handbuch in der Du-Form; `GET /api/terminal/v1/device` ohne Zugang 401; Prüfkonto gesperrt. Nicht gesehen: Widerspruch-Hinweis (kein Terminal mit Tailnet-Herkunft). **Offen:** Tailscale auf dem Testverbund einrichten (der Anwender gibt den Schlüssel), Abnahme am echten Raspberry Pi mit `tailscale serve` (`last_origin` prüfen), Push des Terminal-Branches nach Prüfung, 10.10.0.202 (Anwender, mit Sicherung).
70. **Baum und Detail Paket 3b Benutzer, Abteilungen, Organigramm, Rollen und Verwaltung-Reiter = 0.82.125** (Plan
    `docs/superpowers/plans/2026-12-05-baum-detail-paket3b-benutzer-rollen.md`, Aufgaben 15–21, dazu Aufgabe 22 aus dem Entwurf
    `docs/superpowers/specs/2026-12-08-verwaltung-reiter-tailnet-design.md` Teil A; Ledger
    `.superpowers/sdd/2026-12-08-baum-detail-benutzer/progress.md`; Branch `feature/baum-detail-benutzer` ab main 0.82.121; keine
    Migration, kein neues Recht): Personenbaum (`people_tree.go`: Abteilungen samt Unterabteilungen mit ihren Personen, Filter
    `?abteilung=`, nur Personen, die die Liste auch zeigt – alle mit „Benutzer verwalten“, sonst Unterstellte; Abteilungen
    ohne sichtbare Person nur mit dem Recht), Kurzansicht einer Person (`GET /users/{id}/brief`, Sicht wie die Detailseite),
    Menüband mit Person, Abteilung, Ansichten (`people_ribbon.go`; graue Tasten mit Grund nach Recht und Rang), Organigramm
    als Ansicht und als Blatt, Rollenbaum mit Rangstufen (`roles_tree.go`, `?rolle=`, Matrix auf die gewählte Rolle),
    Skizze `hb-fig-peopletree`; klassischer Rahmen Byte für Byte gleich (`TestClassicPeopleContentUnchanged`, Goldens
    `classic_people_*.golden`). Befund R5 (Schreibwege prüfen Recht und Rang): kein Mangel, als Wächter
    `TestUserWriteRoutesGuarded` festgeschrieben. **Frage an den Anwender (Befund R2):** Sollen „Benutzer verwalten“
    und „Rollen verwalten“ auf die Abteilung begrenzt werden können? Heute wirken beide überall (`system.manage_users`,
    `system.manage_roles` ohne Abteilungsebene); 3b ändert das nicht. **Nächster Schritt: Paket 4 (Rastermodus).**
    Zurückgestellt: „Deaktivieren“ im Band führt zur Übersicht der Person (Knopf dort), eigene Person nicht im Baum.
    **Auf `main`** (08.12.2026, Merge `5373a57f`) und dem Testverbund (beide Server 0.82.125, aktiv `pdh-server` 10.10.0.17), im Browser abgenommen (Reiter, Bäume, Kurzansicht, klassischer Rahmen; 140 Ansichten ohne Überlauf und Konsolenfehler; Prüfkonto gesperrt). Kleinbefunde offen: K1 Kontexthilfe Rollen zeigt die Skizze des Einstellbaums, K2 `/users` bei 768/1024 px Tabelle nur per Scrollen und Band abgeschnitten, K3 Rollenseite bei 390 px Spalte Abteilung abgeschnitten, K4 Personenseite: Band-Reiter laufen aus dem Band.
    **0.82.128 Kleinbefunde K1–K4 behoben** (Branch `fix/benutzer-kleinbefunde`, keine Migration, kein neues Recht):
    Rollen-Skizze `hb-fig-rolestree`, Benutzerliste und Rollentabelle per Container Queries (`frame.css`, nur
    `html.frame-ui`), Funktionen unter dem Band schiebbar mit Auslaufrand (`pdh-frame.js`, auch Mausrad nur über dem
    Band). Codex zwei Runden (Freigabe in Runde 2). Offen (klein): schmale Rollentabelle ohne Spaltenköpfe (Zähler
    „Benutzer“ ohne eigenes `aria-label`), Status „inaktiv“ nur über Deckkraft, Feld „Rang“ ohne sichtbare Beschriftung.
71. **0.82.126 GitHub-Abfragegrenze** (Meldung des Anwenders 08.12.2026: „GitHub antwortet mit
    HTTP 403“; Branch `fix/github-abfragegrenze`, keine Migration, kein neues Recht): Ursache war
    die Grenze der GitHub-Schnittstelle (60 Abfragen je Stunde und Adresse ohne Anmeldung). Die
    Update-Prüfung merkt sich den Zeitpunkt (`update_github_retry_at`, Zeitpunkt und Art
    „secondary“ in einem Wert), fragt bis dahin nicht an, liest die Version weiter über
    raw.githubusercontent.com und nennt den Grund mit Uhrzeit (`github_limit.go`); die
    cloudflared-Prüfung des Update-Agenten ebenso (`cfdLimitError`, Sperre 1 min bis 2 h).
    `install_update.sh` ruft git mit HOME des Besitzers auf (keine Warnungen über
    `/root/.config/git/`). Codex drei Runden, Rest der dritten Runde selbst behoben. Zurückgestellt (klein): Löschen der Sperre ist Lesen-Vergleichen-Schreiben, nicht atomar über beide Server; während eines Verbund-Updates liest ein alter Server die Sperre mit „ secondary“ nicht (fragt bis zum Ende des Updates ggf. an), ein alter Wert `update_github_retry_kind` bleibt ungenutzt stehen.
72. **0.82.127 Seite „Tailnet“** (Branch `feature/tailnet-seite`, keine Migration, kein neues
    Recht): `/admin/network/tailnet` (`tailnet_page.go`, `tailnet_status.go`) bündelt den Zustand
    dieses Servers im Tailnet (nur lesend per `tailscale status --json --peers=false` und
    `serve status`, 15 s Zwischenspeicher), die Tailnet-Namen, den Kartenschalter und die Terminals
    mit Weg. Rechte über `tailnetRights` (Zustand/Karte `system.network`, Namen Benutzer verwalten
    überall, Terminals zusätzlich `hmi.manage`); am Spiegel nur lesen. Funnel-Warnung je Port mit
    Hinweis zum Wiederherstellen; Vordergrund vor Hintergrund je Host:Port; Proxy-Ziel nur Schema,
    Host, Port. Alte Routen bleiben (Formulare senden `back=tailnet`). Codex acht Runden (Freigabe
    in Runde 8). **Auf `main`** (08.12.2026, Merge `82f0aa29`) und dem Testverbund (beide Server
    0.82.127, aktiv jetzt `pdh-server` 10.10.0.17); im Browser abgenommen (88 Ansichten: Tailnet,
    Netzwerk, Core-Einstellungen, Handbuch; beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px;
    kein Überlauf, keine Konsolenfehler; echter Zustand „angemeldet“, `serve`-Ziel „dieses PDH“;
    am Spiegel keine Formulare; Prüfkonto gesperrt). Offen: 202 (Anwender, mit Sicherung).
    Test-Hinweis: `TestPeopleTreeSightIntegration` wird in einer wiederverwendeten Prüfdatenbank
    mit vielen Restbenutzern rot, auf frischer Datenbank grün.
73. **0.82.129 Fotos verkleinern, Grenzen melden** (Branch `feature/bilder-verkleinern`, gebaut als
    0.82.127; keine Migration, kein neues Recht): `web/static/ui/pdh-image.js` verkleinert JPEG-Fotos
    ab 1 MB vor dem Hochladen auf 2560 px (EXIF entfernt, Drehung beachtet; Inhaltsprüfung statt
    Dateiname, HEIC unverändert, über 50 Megapixel unverändert), prüft Einzel- und Gesamtgrenze
    (20 MB je Datei, 60 MB zusammen) und meldet sie mit Dateinamen in der Statusleiste;
    `submitForm` lädt Teilebild, Profilbild und Logo ohne Seitenwechsel (Sperre je Formular).
    Server antwortet bei zu großen Anhängen mit 413 und Grund (`internal/modules/attachments`).
    `scripts/configure-pdh-nginx-websockets.sh` trägt genau einmal `client_max_body_size 64m` in
    `location /` des PDH-Server-Blocks ein (bricht bei `include`, mehreren Treffern oder eigener
    Grenze ab, nimmt bei `nginx -t`-Fehler alles zurück); das Update setzt die Grenze nicht selbst –
    bestehende Server einmal von Hand einrichten. Codex sieben Runden (Freigabe in Runde 7).

74. **0.82.130 Lesebereich „Meldungen des Vorgangs“** (Branch
    `feature/vorgang-lesebereich`; Entwurf `docs/superpowers/specs/2026-12-08-vorgang-lesebereich-design.md`,
    Plan `docs/superpowers/plans/2026-12-08-vorgang-lesebereich.md`, Ledger
    `.superpowers/sdd/2026-12-08-vorgang-lesebereich/`; Migration 263 `work_comments`, kein neues
    Recht): Baustein `GET/POST /work/{kind}/{id}/feed`
    (`work_feed.go`, `work_feed_write.go`, `pdh-feed.js`) – Sicht wie die Detailseite (fremd = 404),
    Schreiben wie die vorhandenen Wege, archiviert 423; Lesebereich der Liste ab 1200 px, Board,
    Reiter „Vorgänge“, Kacheln, Leitstand (nur angemeldet oder Karte, Gast nie); Lösung eintragen →
    „Vorgang jetzt beenden?“. Klassischer Rahmen unverändert (Goldens). Schlussprüfung (Claude,
    Codex in vier Runden) erledigt; Festlegungen: Kurzsitzung am Leitstand zählt als Person (Feed
    ohne Chat), htmx-Ablehnung 200 mit Meldung (ohne htmx 423), Verlauf nach der Regel der
    Detailseite, nach einer Ablehnung unter der Sperre neu geladen mit frischer Sichtprüfung
    (`loadWorkFeed`; letzter Codex-Befund damit widerlegt). Ursache/Lösung bleiben beim Abschluss
    erhalten (`feedtext`), kein Chat mit Token. **Auf `main`** (08.12.2026, Merge `26c18b7b`; ein
    erster Merge `c9524506` nahm den veralteten Branchnamen und brachte einen halben Stand mit
    0.82.129 – das Verbund-Update setzte sich selbst zurück, der zweite Merge berichtigte es) und dem
    Testverbund (beide 0.82.130, Migration 263, aktiv `pdh` .14). Im Browser abgenommen zusammen
    mit 0.82.129 (56 Ansichten, Fiori/Fluent, hell/dunkel, 390/1366 px, kein Überlauf, keine
    Konsolenfehler; großes JPEG 11,7 MB mit EXIF-Drehung → 2,6 MB richtig gedreht; 25-MB-Datei →
    Grenzmeldung; Testdaten entfernt, Prüfkonto gesperrt). **0.82.131**: Auswahl und Textfeld
    „Meldung ergänzen“ im dunklen Modus nicht mehr weiß (`pdh-feed.css`). Kleinbefunde (später):
    Liste neben offenem Lesebereich bei 1366 px nur waagrecht verschiebbar (Spalte „Termin“
    angeschnitten); Eckdaten unter dem Board untereinander statt nebeneinander; bei 390 px öffnet
    die Störungsliste keinen Lesebereich (so gewollt, ab 1200 px). Offen: 10.10.0.202 (Anwender,
    mit Sicherung). Nicht umgesetzt: Cockpit-Widgets (haben keine Vorgangsliste), Rüstzeiten.
75. **Betriebsmittel Teil 1 = 0.82.132** (Entwurf `docs/superpowers/specs/2026-12-08-betriebsmittel-design.md`, Plan `docs/superpowers/plans/2026-12-08-betriebsmittel-teil1.md`, Branch `feature/betriebsmittel`, lokal; Migrationen 264 (Typen), 265 (Recht `fieldsets.options`, „+“ an Auswahlfeldern), 266 (`asset_links`, Feldsätze); vorher 263–265, umnummeriert weil main 263_work_comments hat; kein weiteres neues Recht): acht neue Anlagentypen, Reiter je Typgruppe, `?new=<Typ>`, Verknüpfungen Standort/„Gehört zu“/„Versorgt“ mit Sicht je Ende, Reiter „Verknüpfungen“ mit Gegenrichtung, vier mitgelieferte Feldsätze, Handbuch mit Skizze; Ersatzteile am Gerät (`uses_part` mit Menge und Einbauort, Teile-Suche `GET /infrastructure/{id}/parts-search`, `pdh-usespart.js`; Rechte `infrastructure.edit` am Gerät und Lagersicht auf das Teil) und „Verwendet in“ auf der Teileseite. origin/main (0.82.131) eingearbeitet. Schlussprüfung: je Aufgabe ein Prüfer, Codex drei Runden (Freigabe in Runde 3). Festlegungen (Ledger `.superpowers/sdd/2026-12-08-betriebsmittel-teil1/`): „verfügbar“ = `stock_qty`, weil Reservierungen schon abgebucht sind; Pfad im Picker mit Vorfahren anderer Abteilungen wie überall (Bestand); Sperren `FOR KEY SHARE` am Ziel, `FOR NO KEY UPDATE` am Gerät, Advisory-Sperre zuerst; `fieldsets.options` nur aus Rechten überall. **Auf `main`** (08.12.2026, Merge `9401b769`) und dem Testverbund (beide 0.82.132, Migration 266, aktiv `pdh` .14); im Browser abgenommen (44 Ansichten, Fiori/Fluent, hell/dunkel, 390/1366 px, dazu klassisch; anlegen mit `?new=`, Standort mit Gegenseite, Kreis abgelehnt, Ersatzteil am Schlauch mit „Verwendet in“, „+“ an der Bauform; kein Überlauf, keine Konsolenfehler; Testdaten entfernt, Prüfkonto gesperrt). Kleinbefund: Reiter „Verwendung“ der Teileseite zählt nur Vorgänge, nicht „Verwendet in“. Offen: 10.10.0.202 (Anwender, mit Sicherung), Teil 2–4 und Schritt B, Umstellen aller übrigen Auswahlfelder auf das „+“ (Bestandsaufnahme 08.12.2026: rund 15 Felder mit „+“ – Kostenstelle, Hersteller/Lieferant/Servicepartner, Feldsatz-Werte –, rund 140 Auswahlen und 50 Anlagen-Auswahlen ohne; das „+“ bei Hersteller/Lieferant/Servicepartner erscheint auch ohne Recht `directory.edit`).
76. **0.82.133 Anlagen am Ersatzteil wählen, Menge freiwillig, „+“ nur mit Recht** (Wunsch des Anwenders 09.12.2026: im Materialstamm unter „Verwendung“ mehrere Anlagen wählen, verbaute Stückzahl optional; Zusatz: neue Zeilen mit 1 vorbelegt, leer = ohne Menge). Gebaut auf Branch `feature/teil-verwendung` (lokal, ab 0.82.132; **Migration 267** `267_asset_links_qty_optional`: CHECK `asset_links_qty` erlaubt bei `uses_part` NULL oder > 0; kein neues Recht). Teileseite Reiter „Verwendung“: Karte „Verwendet in“ mit Anlagenbaum-Auswähler (`pdh-usedin.js`), jede Wahl wird eine Zeile (Menge 1, Einbauort), ein Speichern `POST /inventory/{id}/used-in` (`asset_links_part.go`, `savePartUses` teilt `saveAssetUses`; Recht `infrastructure.edit` je Anlage mit `hasPermRec`, Bau-Sperre, Geräte sortiert `FOR NO KEY UPDATE`, dann Teil `FOR KEY SHARE`; Rechte-Regel im Gate „irgendwo“). Menge leer = NULL überall (`parseLinkQty`, `sameNumber`, Stand-beim-Öffnen, Historie „ohne Menge“). Das „+“ des `directory-picker` erscheint nur mit `directory.edit` (`BaseData.CanDirectoryEdit`, Aufrufer übergeben `"CanAdd" $.CanDirectoryEdit`). Handbuch, Änderungsprotokoll und Übersetzungen nachgezogen. Codex eine Runde: Befund „Weiterleitung statt 409/403“ verworfen (Formular meldet wie die Anlagenseite per Weiterleitung mit Text); geparkt (klein): Zeilen-ID einer inzwischen unsichtbaren Anlage verrät deren Fortbestand; über 300 sichtbare Zuordnungen lassen sich nicht mehr speichern (Grenze `used_shown`). **Auf `main`** (09.12.2026, Merge `e892e532`) und dem Testverbund (beide Server 0.82.133, Migration 267, aktiv jetzt `pdh-server` 10.10.0.17). Im Browser abgenommen: Testteil, zwei Anlagen über den Baum gewählt (beide mit 1 vorbelegt), eine Menge geleert, gespeichert → in der Datenbank 1 und NULL; 30 Ansichten (Fiori/Fluent, hell/dunkel, 390/1366 px, klassisch) ohne Überlauf, Konsolen- oder HTTP-Fehler; Testdaten entfernt, Prüfkonto gesperrt. Kleinbefunde: Reiter heißt weiter „Verwendung 0“ (zählt nur Verbräuche, nicht die Anlagen); Platzhalter „Menge (freiwillig)“ im schmalen Feld abgeschnitten. Nicht im Browser gesehen: „+“ ohne `directory.edit` (nur automatisch getestet). Offen: 10.10.0.202 (Anwender, mit Sicherung).
77. **0.82.134 Dokumente der Anlage als Baum** (Wunsch des Anwenders 09.12.2026, Entwurf
    `docs/superpowers/specs/2026-12-09-dokumente-baum-design.md`, „passt“; Branch
    `feature/dokumente-baum`, Stand: gebaut, lokal; Migration 268 `268_attachment_protocol_kind`
    – Wartungsprotokolle bekommen `attachments.doc_kind = 'protocol'`, vorhandene über die
    Beschriftung nachgetragen; kein neues Recht): Reiter „Dokumente“ der Anlage zeigt unter der
    Bilderleiste einen Baum Art (Protokoll, Foto, Datenblatt, Handbuch, Sonstige) › (Unter-)Anlage
    mit Pfad › Datei, neueste zuerst; Quellen sind die Anhänge der Anlage samt Unteranlagen und
    ihrer Störungen, Tickets, Aufgaben, Wartungsaufträge und Rüstzeiten (Sicht wie im Reiter
    „Vorgänge“: `infraRecordsCTE`, Abteilung, Bau-Sperre, Ansichtsrecht der Art; eine Abfrage, keine
    Prüfung je Datei). Weg `GET /infrastructure/{id}/documents` (`infra_documents.go`, Vorlage
    `widgets/infra_documents.gohtml`), Filter Art, Von/Bis, Dateiname, Reihenfolge, „Weitere laden“
    je Art mit Seitenmarke (200 je Schritt). Das Protokoll am Auftrag wird ausgeblendet, wenn die
    Kopie an der Anlage sichtbar ist (eindeutig über `attachments.protocol_task_id`, ebenfalls
    Migration 268; ältere Protokolle nur bei eindeutigem Paar nachgetragen). Nach dem Hochladen lädt
    der Baum neu. Codex drei Runden (keine Doppelten nach Name und Größe, Tagesgrenzen in Ortszeit,
    „Weitere laden“ ohne Doppelte, Nachtrag der Migration eng gefasst). Geparkt: Anhänge von
    Stillständen gibt es nicht; Dateien öffnen über `/uploads/…` wie die Bilderleiste; im Pfad einer
    sichtbaren Unteranlage stehen Namen der Vorfahren (Bestand). **Auf `main`** (09.12.2026, Merge
    `dcbfdfc3`) und dem Testverbund (beide 0.82.134, Migration 268, aktiv `pdh` .14). Im Browser
    abgenommen (10 Ansichten: neuer Rahmen Fiori/Fluent, hell/dunkel, 390/1366 px, dazu klassisch):
    Baum mit Unteranlage, Ticket-Anhang, Herkunft, neueste zuerst, Filter nach Dateiname; kein
    Überlauf, keine Konsolen- oder HTTP-Fehler; Testdaten entfernt, Prüfkonto gesperrt. Offen:
    10.10.0.202 (Anwender, mit Sicherung).
78. **Messmittel und Kalibrierung = 0.82.135** (Entwurf `docs/superpowers/specs/2026-12-09-messmittel-design.md`, Branch `feature/messmittel`; Migration 269 `269_gauges`; Rechte `gauges.view`, `gauges.edit`, `gauges.issue`, `gauges.calibrate`, `gauges.admin`, Kategorie „Messmittel“; Rechte aus den Lager-Rechten der Rollen übernommen, nicht die der einzelnen Personen). Teil 1: Stamm (`gauge_kinds`, `gauges`, `gauge_calibrations`, `gauge_moves`, Sicht `gauge_department`), zehnter Bereich „Messmittel“, Liste mit Kurzansicht, Detailseite, Reiter „Messmittel“ an der Anlage, Strg+K. Teil 2: Kalibrierung mit Schein (privat, `/gauges/{id}/files/{aid}`), Frist = Datum + Intervall, Fristen-Lauf alle 6 h mit genau einer Aufgabe je Messmittel (`calib_task_id`, `gauges_job.go`), Widget „Fällige Messmittel“, Ticket bei „außerhalb der Toleranz“. Teil 3: Ausgeben (Person oder RFID-Karte), Zurücknehmen, Versenden an die Kalibrierstelle, Zurück ohne Kalibrierung, Ausmustern (`gauges_move.go`, alles unter Zeilensperre, Historie in `gauge_moves`). Handbuch-Kapitel `messmittel`. Festlegungen: gesperrt = Frist abgelaufen (ohne Frist nicht gesperrt); Versand nur aus „verfügbar“; ein von Hand geschlossener Fristen-Auftrag wird nicht neu angelegt, bis kalibriert oder ausgemustert; Löschen nur `gauges.admin` (endgültig). Codex drei Runden (Freigabe in Runde 3; dabei: Ticket aus der Kalibrierung nur mit `gauges.calibrate` und `tickets.edit` an der Anlage, ohne Anlage in der Abteilung des Messmittels, für genau die angezeigte Kalibrierung über `calibration_id`, je Kalibrierung höchstens ein Ticket über `gauge_calibrations.ticket_id`; Einzelrechte der Personen mit übernommen; Nummern `MM-00001` über `gauge_next_number()`). Ein geändertes Intervall gilt ab der nächsten Kalibrierung. Meldetexte (Erfolg/Fehler) nur deutsch. Umwandeln eines Tickets aus einer Kalibrierung ist gesperrt (`recmove`). **Auf `main`** (09.12.2026, Merge `db0d04bf`) und dem Testverbund (beide 0.82.135, Migration 269, fünf `gauges`-Rechte bei admin, aktiv `pdh-server` .17). Im Browser abgenommen (09.12.2026): anlegen (Nummer `MM-00001`), Kalibrierung „außerhalb der Toleranz“ → „Ticket anlegen“ → „Ticket anzeigen“ (genau eine Verknüpfung), ausgeben und zurücknehmen (zwei Bewegungen), Reiter „Messmittel“ an der Anlage, Suche in der Liste; 50 Ansichten (neuer Rahmen Fiori/Fluent, hell/dunkel, 390/1366 px, dazu klassisch) ohne Überlauf, Konsolen- oder HTTP-Fehler; Testdaten entfernt, Prüfkonto gesperrt. Kleinbefund: bei 390 px rollt der aktive Reiter („Ausgaben und Verlauf“) aus dem Bild. Offen: 10.10.0.202 (Anwender, mit Sicherung).
79. **Grafana-Statistiken für alle Bereiche** (Wunsch des Anwenders 09.12.2026: „für alle einzelnen
    bereiche brauchen wir noch grafana statistiken die wie das vorhandene auswählbar sind“; nicht
    begonnen, erst Entwurf). Bestand: Seite Statistik (`internal/web/grafana.go`, Tabelle
    `grafana_dashboards` mit Titel, Symbol, Farbe, Öffnen-Art, Aktualisierung, Kiosk; Recht
    `statistics.view`), mitgeliefert nur `grafana/provisioning/dashboards/pdh-overview.json`;
    Dashboards sind am Leitstand, an Infobildschirm-Folien und in der Statistik auswählbar. Ziel: je
    Bereich ein mitgeliefertes Dashboard (Vorgänge/Störungen, Tickets, Aufgaben, Wartung und
    Prüfpflichten, Rüstzeiten/Stillstände, Material und Lager, Betriebsmittelausgabe, Messmittel,
    Fuhrpark/Betriebsmittel, Energie, Zeiterfassung, KVP, Projekte, IT), per Provisioning angelegt und
    automatisch in `grafana_dashboards` eingetragen, damit es wie die vorhandenen auswählbar ist
    (Statistik, Leitstand, Folien); möglichst auch aus dem Menüband des jeweiligen Bereichs erreichbar.
    Zu klären im Entwurf: Grafana kennt keine Abteilungen (heute nur mit `statistics.view`, nie am
    Bildschirmschoner) – Bereichs-Dashboards je Abteilung filtern (Variable) oder nur für Rechte
    überall; Kennzahlen je Bereich mit dem Anwender abstimmen.
82. **0.82.139 Lesebereich in drei Spalten, neue Meldung als Fenster** (Wunsch des Anwenders
    09.12.2026; Entwurf `docs/superpowers/specs/2026-12-09-lesebereich-spalten-design.md`,
    Branch `feature/lesebereich-spalten`, lokal; Migration 272 `record_seen`, kein neues Recht):
    der Baustein „Meldungen des Vorgangs“ (`work_feed.go`, `feed_columns.go`, `widgets/work_feed.gohtml`,
    `pdh-feed.js`/`.css`) hat drei Spalten (Infos | Meldungen | Verlauf, Container-Breite ab 760 px),
    je höchstens x Zeilen (3/5/10/20; eigene Wahl in `users.ui_areas` Feld `feedrows`, Firmenvorgabe
    `defaults.feed_rows` mit `system.ui_defaults` unter Gestaltung › Lesebereich, sonst 5); „…“ öffnet
    die Detailseite im passenden Reiter mit geprüftem `?back=` (`feedBackSafe`) und „Zurück“, am
    Gerät/Leitstand lädt es die Spalte nach (`?all=msgs|hist`); „Neue Meldung“ ist ein Fenster
    (`dialog`) und schreibt über `POST /work/{kind}/{id}/feed`. Der rechte Lesebereich ab 1200 px, „Weitere
    laden“ und `?link=1` sind entfallen. **Gerätekonto** (Systembenutzer ohne Personen-Token): nur Maßnahme
    und Kommentar, Ursache/Lösung 403, Autor = zugewiesene → verantwortliche Person → Gerätekonto mit
    „(am Gerät …)“, 30/min je Gerät. **Gast über den Link des Leitstands** (`feed_guest.go`,
    `GET/POST /global/feed/{kind}/{id}`): Infos und Meldungen der vom Leitstand gezeigten Vorgänge, nur
    Maßnahme und Kommentar, Autor immer „Gast“ (Systembenutzer) mit Marke „über Link, ohne Anmeldung“ im
    Text (`feedGuestTag`), Firmenschalter `defaults.feed_guest_link` (Vorgabe an), 10/min je Absenderadresse
    (`easyClient`) und 200/h für alle, Text bis 2000 Zeichen, Adresse nur im Server-Protokoll. **„Neu“ auf
    Kacheln** (`feed_seen.go`, `GET /work/unseen`, Tabelle `record_seen`): fremde Meldung oder neuer
    Vorgang seit dem letzten Öffnen (Aufklappen/Detailseite), beim ersten Mal nur jünger als 24 h, Geräte
    30 min ohne Speicher (am Leitstand `GET /global/unseen`). Gäste schreiben als eigener Benutzer „Gast“
    (feste Kennung `pdhGuestUserID`, Migration 272) mit `origin` = `guest_link`, gesetzt in derselben
    INSERT-Anweisung wie die Meldung (Kontext `rowtag.WithOrigin`); das Kennzeichen „über Link, ohne
    Anmeldung“ steht in Vorgang, Lesebereich und Anlagen-Historie (Bildschirm und CSV-Spalte „Herkunft“).

83. **Direktlinks (gehört zu 0.82.139, zusammen mit Punkt 82 als 0.82.139)** (Wunsch des Anwenders
    09.12.2026: „einen directlink … als Startseite im Browser auffindbar unter Verwaltung,
    Einstellungen“): Seite `/admin/direktlinks` (`direktlinks.go`, Register `directLinkDefs`, Vorlage
    Einstellungen, Recht `system.ui_defaults`, keine Migration, kein neues Recht) mit fertigen
    Adressen, Kopieren, Öffnen und QR-Code; Grundadresse in fester Reihenfolge `PDH_PUBLIC_URL`,
    Cloudflare-Name (`PDH_CLOUDFLARE_HOSTNAME`), Aufruf der Seite (Schema aus der Verbindung, `Host`
    der Anfrage; nie `X-Forwarded-*`), bei mehreren Auswahl `?adresse=`. Im Browser lokal geprüft
    (beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px und 130 %, QR-Code per Decoder gelesen). Optionaler Eintrag Betriebsmittelausgabe
    (`/bm`) erscheint nur, wenn die Route registriert ist (Branch `feature/bm-ausgabe`).
    Gebaut auf Branch `feature/direktlinks` (lokal). Entwurf
    `docs/superpowers/specs/2026-12-09-direktlinks-design.md`. Offen: Browserprüfung, Merge mit
    Punkt 82. Abweichung vom Entwurf: `/display/docs` ist ein JSON-Weg, keine Geräte-Seite, und
    Infobildschirm und Anlagenterminal teilen die Adresse `/terminal` – ein gemeinsamer Eintrag.
80. **Betriebsmittelausgabe = 0.82.136** (Entwurf
    `docs/superpowers/specs/2026-12-09-betriebsmittelausgabe-design.md`, vom Anwender am 09.12.2026
    bestätigt; Branch `feature/bm-ausgabe`; Migration 270, Rechte `bm.issue`, `bm.order`,
    `bm.approve`, `bm.admin`). Seite `/bm` (`internal/web/bm.go`, `web/templates/bm.gohtml`), Kern
    `internal/modules/inventory/bm_issue.go` (Ausgabe/Rückgabe/Zu- und Abgang, je Position Lagerbewegung
    plus Zeile in `bm_issues`, eine Transaktion). Teil 1 Ausgabestelle (`storage_nodes.issue_point`,
    Haken `spare_parts.returnable`), Teil 2 Terminal-Lager mit Min/Max und `fn_bm`, Teil 3 Bestellung als
    Umbuchungsauftrag mit Freigabe, Min/Max-Automatik und Übersicht – Stand siehe Bericht des Baus.
    Teil 2 gebaut (`internal/web/bm_terminal.go`: Reiter „Terminal-Lager“, `/bm/store`, `/bm/levels`,
    `/bm/terminal`; Terminal sieht nur sein Lager und nur Ausgabe/Rückgabe). **Teil 3 ist nicht
    gebaut** (Bestellung mit Freigabe, Min/Max-Automatik). Codex vier Runden; Festlegungen: offene
    Menge, „Wer hat noch was“ und Rückgabe je Ausgabestelle; Karteninhaber einmal je Anfrage (beendete
    Kartensitzung = 403); Sperren in fester Reihenfolge (Terminal-Benutzer, Lagerorte nach Kennung,
    Bezugslager `FOR SHARE`), `made_issue_point` fällt nie von wahr auf falsch; Gutschrift exakt
    (`big.Rat`) und kumulativ gerundet, Summe nie über dem Ausgabewert. Der letzte Codex-Punkt
    (Groß-/Kleinschreibung der Kennungen) trifft nicht zu: beide werden klein geschrieben und nur in
    der 36-Zeichen-Form angenommen. Offen: Merge, Testverbund, Browserprüfung, Teil 3, 10.10.0.202
    (Anwender, mit Sicherung).
81. **0.82.138 Updates der Zusatzdienste: nur melden** (Wunsch des Anwenders 09.12.2026: „Baue auch eine
    Updatefunktion für Grafana, Codeserver, n8n usw ein“; Entscheidung 09.12.2026 nach Codex Runde 3: „Jetzt nur
    melden, Knöpfe nach 12.12.“ und „Melden mit kompletten Befehl für die Aktualisierung“; Entwurf
    `docs/superpowers/specs/2026-12-09-dienste-update-design.md`, Branch `feature/dienste-update` im
    Arbeitsordner `D:/pdh-dienste-update`, gebaut auf `origin/main` mit 0.82.136, **nicht gemergt, nicht
    gepusht, nicht auf dem Testverbund**; Migration 271 `271_service_update`, Recht `system.service_update`
    („Updates der Zusatzdienste sehen“, nur überall, an alle Rollen und Einzelrechte mit `system.cloudflare` ohne
    Abteilung). Das PDH **meldet** neue Versionen für alle erkannten Dienste (Agent `cmd/update-agent/svc_*.go`,
    Web `service_update.go`, `service_update_watch.go`; Karte „Zusatzdienste und Updates“ im Reiter
    „Cloudflare-Tunnel“, Schild auf der Seite „Dienste“, Hinweis in der Statusleiste nur für Personen, die auch die
    Karte sehen) und zeigt je Dienst mit neuer Version den **fertigen Befehl** für diesen Server (Compose: Ordner,
    Version in der `image:`-Zeile von Hand, `pull`/`up`, optionale Sicherung; Grafana und code-server: Installationsskript
    mit echtem Pfad und Version, code-server über `sed` auf die `FROM`-Zeile der Dockerfile; Ollama: offizielles
    `install.sh` mit `OLLAMA_VERSION` und `systemctl restart`) mit „Kopieren“; erzeugt vom Agenten (`svc_cmd.go`,
    alle erkannten Werte in einfachen Anführungszeichen, Steuerzeichen → „Befehl nicht sicher darstellbar“), nie
    ausgeführt. **Entfernt, nicht versteckt:** Aktualisieren, Zurück, Rückfrage mit Einmal-Token, Auftragsspeicher,
    Sicherung, `systemd-run`, Ollama-Download, `docker pull`/Bau/Tag, alle Wege `/services/start|rollback|ask-cancel`.
    Behoben: gemeinsame GitHub-Hostliste (auch `release-assets.githubusercontent.com`), Prüfsummenformat, „Prüfung
    fehlgeschlagen“ statt „aktuell“, Ollama-Pfad aus `ExecStart`, Vergleich mit der laufenden Image-ID, alle erkannten
    Updates zählen für das Schild, nie rohe Ausgaben oder `Config.Cmd`. Tests: `go test ./cmd/update-agent -run Svc`
    (`svc_report_test.go`, `svc_fake_test.go`), `go test ./internal/web -run 'ServiceUpdate|Svu'`. **Ausblick (nach dem
    12.12.2026, nicht begonnen, nicht im Änderungsprotokoll):** Aktualisieren per Knopf, Compose-Updates durch das PDH,
    Rückfall, Automatik im Wartungsfenster (Wartungsdienst). Offen: Prüfung gegen echtes Docker und echtes Internet
    (nur mit Attrappen getestet), Browserprüfung am Testverbund, Migrationsnummer 271 vor dem Merge gegen
    `origin/main` prüfen; die Texte des Agenten (Zustände, Meldungen) sind nur deutsch.
85. **Betriebsmittelausgabe im Kiosk-Stil = 0.82.141** (Entwurf
    `docs/superpowers/specs/2026-12-09-bm-kiosk-design.md`; Branch `feature/bm-kiosk` ab 0.82.136,
    gebaut, lokal; Migration 274 `bm_reservations`, kein neues Recht – `bm.issue`/`bm.order`/`bm.approve`/
    `bm.admin`). Seite `/bm` Reiter „Ausgabe“ (`internal/web/bm_kiosk.go`, `web/templates/bm.gohtml`,
    `web/static/ui/pdh-bm.css`/`pdh-bm.js`): drei Schritte als zustandsloser GET/POST-Ablauf (Korb in der
    Adresse als `q_<Teil>`, Karte nie), Kacheln mindestens 64 px, „Häufig genutzt“ = Ausgaben der letzten
    90 Tage an der Stelle, ohne JavaScript bedienbar. Reservierung als Lagerbewegung „reserve“ (Bestand ist
    überall der freie Bestand; Sicht `spare_part_reservations` um Art `bm` erweitert), Abholen in `BMBook`
    (`BMItem.ReservationID`), Stornieren `POST /bm/reservation/cancel`, Verfall stündlich
    (`StartBMExpiry`, Einstellung `bm.reserve_days`, Vorgabe 7). Kostenstelle aus der Anlage
    (`inventory.infraCostCenter`, auch nächste übergeordnete Anlage; Anlage geht vor Handwahl; fehlt
    beides `ErrBMNoCostCenter`) – im Dienst, also auch für die Schnittstelle. Offen: Merge,
    Testverbund, Browserprüfung, 10.10.0.202 (Anwender, mit Sicherung). Bekannt: Abholen nimmt die ganze
    reservierte Menge (Rest geht frei); Verfall zählt ab Abholtag; ein Migration-274-Zusammenstoß mit
    anderen Sitzungen (Sicht `spare_part_reservations`) beim Merge prüfen.
    **Nacharbeit der Schlussprüfung (Rechte am buchenden Unterort):** Ausgabestelle = aktiver Lagerort, Bestand =
    Lagerort samt aktiver Unterorte (`inventory.BMSubtree`); Orte, an denen die Person das Recht nicht hat
    (`hasPermRec` am Ort, `bm_nodes.go` `bmExcluded`/`bmScope`, Ausschlussliste per `inventory.WithBMExcluded`),
    zählen weder zum Bestand noch zur Auswahl und werden beim Buchen, Reservieren, Abholen und Stornieren
    nie genommen. Mengen werden auf mehrere Orte verteilt (`bmPickNodes`, je Ort eine Buchung bzw.
    Reservierung, Reservierungen tragen `book_node_id`); Rückgabeort nach Person, Teil, Ausgabestelle und
    Kostenstelle/Anlage. Migration 274: FK `RESTRICT`, `expire_failed_at` (Verfall hängt nicht an denselben
    500), Terminal-Lager werden mit verschoben (gleiche Abteilung, aktiv), ganze Datei zweimal ausführbar
    (`TestBMFix1MigrationWholeTwiceAndGuards`). Entscheidungen: Reservierungen der Art `bm` bleiben in den
    Summen der Sicht, nicht in der Liste je Reservierung; die Kostenstellenliste bleibt für Inhaber von
    `bm.issue` sichtbar (es gibt kein Lese-Recht, wie `time_list.go`); die Reiter-Optik bleibt in
    `pdh-bm.css`, weil nur diese Seite sie nutzt. Tests: `bm_fix1_integration_test.go`.

Docker Desktop startet nach einem Neustart des Windows-Rechners nicht von
selbst – ohne ihn fehlen der Zeuge und die Labor-Datenbank für die Tests.

84. **Labor Teil 1 = 0.82.140** (Entwurf `docs/superpowers/specs/2026-12-09-labor-design.md`, Branch `feature/labor`, lokal; Migration 273 `273_lab`, Rechte `lab.view/request/test/release/edit/admin`): Prüfpläne mit Merkmalen, Prüfaufträge LA-00001 mit fest kopierten Merkmalen, Werte von Hand und per CSV/Excel-Import, Auswertung je Stück/Mittelwert/Statistik (s, Cp, Cpk), Vier-Augen-Freigabe, Messmittel je Merkmal (gesperrte werden abgelehnt), PDF-Protokoll samt Kopie auf das Netzlaufwerk, Strg+K, Bereich „Labor“ in der Leiste. Spalten für Teil 2 (Auslöser, Folgen bei n.i.O., Anforderung, `ticket_id`) sind da, die Logik noch nicht.

87. **0.82.143 Zeiten an Anlage, Fuhrpark, IT-Gerät und Vorgang** (Entwurf `docs/superpowers/specs/2026-12-09-zeit-auswertung-design.md`, Plan `docs/superpowers/plans/2026-12-09-zeit-auswertung.md`, Branch `feature/zeit-auswertung`, lokal; keine Migration, kein neues Recht): Baustein `time_target.go` (`GET /time/ziel/{art}/{id}` samt `/csv`, Fragment `time-target-results`) als Reiter „Zeitbuchungen“ an der Anlage, Karte am IT-Gerät, Reiter „Zeit“ an Störung, Ticket, Aufgabe und Wartungsauftrag; Vorgangsbuchungen ohne eigene Anlage zählen über die Anlage des Vorgangs (`timeRecScopeSets`), IT nicht doppelt, „Sonstiges“ nie. Sicht (Anwender, Option A): Summe, wer den Datensatz sehen darf; Einzelbuchungen und Personen nur mit `timetracking.view_all` (überall/Abteilung), `timetracking.admin` oder als Vorgesetzter, eigene immer; Fehler = Fehlerfragment, nie eine leere Summe. `/time` mit Filtern `it`, `vorgang`, `typgruppe`, Anlagenfilter samt Vorgangszeiten. Die alten Zeitlisten an Störung, Ticket und Aufgabe zeigten jedem alles (Sicherheitsänderung).

86. **0.82.142 Zeit manuell erfassen** (Entwurf `docs/superpowers/specs/2026-12-09-zeit-manuell-design.md`,
    Plan `docs/superpowers/plans/2026-12-09-zeit-manuell.md`, Branch `feature/zeit-manuell`, lokal; keine
    Migration, kein neues Recht): Fenster im Band Start (`frame_new.gohtml`, `pdh-time-manual.js`, CSS
    `.ft-time` in `frame.css`) mit Tag, eigenen Einträgen und freien Bereichen (`GET /time/day`,
    `time_day.go`, `timecheck.Busy`/`FreeGaps`), großen Uhrzeitfeldern, Grobauswahl Vorgang
    (`GET /time/refs`, `time_refs.go`), Anlage, Fuhrpark (Anlagen-Picker mit `Lazy`/`Types`), IT und
    Sonstiges; ein freier Bereich übernimmt Von und Bis ganz. Buchen ohne Neuladen, „Rückgängig“ über
    `X-PDH-Time-Id`. Sicherheit: Zeit auf einen Vorgang nur mit Sicht auf ihn (`timeRefInput`, auch
    `/time/start-web`). Mit behoben: unvollständige Skizze `hb-fig-lab` (Vorlagen luden nicht).
    Nachbesserung der Prüfung: Anlage/Fuhrpark nur aktiv und mit `infrastructure.view`/`.edit` an der
    Anlage (`zeitInfraAllowed`); Lücken mit Sekunden aufgerundet, Lücke bis 24:00 bucht bis 00:00
    (`stamp`), doppelte Stunde der Rückstellung ohne falsche Lücke; Wochenpfeile am Handy, Ecken wie
    `.btn`, Fokus bleibt beim Neuzeichnen (`swap`), „Heute“ nach dem Serverabstand beim Laden. Offen:
    Merge, Testverbund, Browserprüfung am Testverbund, echtes Handy; feste deutsche Texte im
    Anlagen-Picker selbst (Platzhalter, „Lade Baum...“) sind Bestand.
88. **0.82.173 Terminal-Testzugriff per Direktlink** (Anwender 14.12.2026: „jeder User“, echte
    Buchungen an einer Testanlage, keine Ortsprüfung; Entwurf
    `docs/superpowers/specs/2026-12-14-terminal-testzugriff-design.md`, Migration 285, Recht
    `terminal.test`): Seite `/terminal/test/{id}` samt Karte „Testzugriff“ (Link und QR) am
    Terminal-Benutzer, Hinweisleiste auf allen Terminalseiten. Auf `main` (14.12.2026).
    Offen: Browserprüfung am Testverbund, 10.10.0.202 (Anwender, mit Sicherung).
89. **0.82.174 Inventur-Nachweis** (Entwurf `docs/superpowers/specs/2026-12-14-inventur-nachweis-design.md`,
    Migrationen 282 und 283; Prüfnotizen `docs/superpowers/notes/2026-12-14-inventur-schlusspruefung.md`):
    Lagerbuchungen und Inventuren sind unveränderlich. **Tests räumen nur noch über
    `testdb.PurgeStock` / `testdb.ExecFrozen` auf** (Wächter `TestNoFrozenStockSQLOutsideHelper`).
    Prüfdatenbanken mit einem alten Stand der Migration 282 neu anlegen. Geparkt aus der letzten
    Nachprüfung (klein): `pdh_storno_transfer_pair` (282) achtet nicht auf die Menge (nur per SQL
    erreichbar); Summe und Abzug verdeckter Teile in `stocktake_list.go` sind zwei Abfragen; nach
    Verbindungsabbruch beim Abschluss kann ein zweites „Original“ entstehen
    (`stocktake_docs.go`); Sperre und Verbindung bleiben während des Schreibens belegt
    (`stocktake_stamp.go`). Bekannte Grenzen: Manche alten Sammel-Umbuchungen lassen sich nicht
    stornieren; das Zurückspielen einer Sicherung von vor 282 datiert Betriebsmittel-Ausgaben auf den
    Tag des Zurückspielens. Wer nur prüfen darf, verbraucht beim Abruf das „Original“ (so gewollt).
    Offen: 10.10.0.202 (Anwender, mit Sicherung).
90. **0.82.175 bis 0.82.177** (14.12.2026): Lagerpfad auf Lagerplatz-Etiketten; Prüfpflicht mit
    Auftrag und Schlauchliste (Fuhrpark Teil 2, Migration 300); Messstellen und Schnellübersicht
    mit Anlagenbaum. Seit 0.82.183 steht der Lagerpfad auch auf kleinen Etiketten und im
    Standarddruck (Netzwerk, Zebra, DYMO). Offen (klein): am Leitstand
    und in der App bleibt eine Maßnahme stehen, wenn das Abschließen am fehlenden Prüfergebnis
    scheitert; Material wird vor dem Nachweis gebucht; die Quellen-Auswahl im
    Messstellen-Formular und die Kartenpfade der Schnellübersicht nennen fremde Anlagen.
    Entscheidungen Fuhrpark Teil 2 hat der Anwender am 15.12.2026 bestätigt (verantwortliche Person
    bekommt den Auftrag, Haken „Auftrag“ an außer bei Maschinen, Schlauch 12/72 Monate und
    30 Tage, ohne Ergebnis kein Abschluss, alter Schlauch beim Tausch inaktiv).
91. **0.82.178 und 0.82.179** (14.12.2026): Stillstandsliste wie Störungen, Grünton für Erledigtes
    (`--done-tint`, Verwaltung → Gestaltung), Selbstauffrischen offener Ansichten; Fremdkommentare
    an allen verknüpften Vorgängen (Migration 295), Erledigt/Archiv als Liste, Gelöstes 24 Stunden
    sichtbar, Fehler der klassischen Vorgangsliste behoben. **0.82.183** (15.12.2026, Anwender
    bestätigt): Nach Wiederöffnen und erneutem Abschluss geht der ganze Lösungsverlauf ins
    Fremdsystem (Tests angepasst, doppelte Maßnahme behoben); Gelöste stehen auch am Leitstand und
    Terminal 24 Stunden. Offen (Entscheidung Anwender): Ist der Verlauf länger als die Fremdspalte,
    wird hinten abgeschnitten – die neueste Lösung geht zuerst verloren (Vorschlag: älteste
    weglassen); wird erneut abgeschlossen, bevor das Wiederöffnen gesendet ist, geht die neue Lösung
    nicht als Lösung hinaus. Offen (klein): `dt` in `/wartung/status` ist ohne Anmeldung lesbar (nur
    „ein Stillstand begann oder endete“); jeder Abgleichlauf liest alle Kommentare aller
    Verknüpfungen; bei 768 px drückt ein sehr langes Wort im Titel die Tabelle über den Rand.
92. **0.82.180 Rechtsquellen aktuell halten** (15.12.2026, Branch
    `feature/vorschriften-aktualisierung`, Migration 310, lokal; Gegenprüfung durch Codex
    eingearbeitet). Offene Reste: Eine Meldung wird vor dem Versand als erledigt vermerkt (geht
    der Versand schief, kommt sie nicht wieder); die XML-Datei wird nur bis zu den Kopfangaben
    gelesen; wird die Nachfolgerin gelöscht, ist die ersetzte Vorschrift wieder aktiv; ein offener
    Vorschlag verdeckt „nicht prüfbar“; ändert sich im Katalog ein Eintrag, dessen Nachfolger noch
    nur vorgeschlagen ist, verschwindet der Vorschlag „ersetzt“ und kommt nicht wieder (noch ohne
    Wirkung, der Katalog ersetzt bisher nichts). Sechs Tests zu Prüfpflichten und Bau-Kalender
    waren zwischen 0 und 1 Uhr rot – Verdacht Ortstag gegen UTC-Tag, noch nicht untersucht.
    Abweichungen vom Wunsch: Der erste Abruf füllt „Ausgabe / Stand“ nicht; verglichen wird je
    Gesetz statt je Paragraf; kein Sammelbestätigen; kein „Jetzt prüfen“.
93. **0.82.187 Protokollierung Stufe 1** (15.12.2026; Entwurf
    `docs/superpowers/specs/2026-12-15-protokollierung-design.md`, Plan
    `docs/superpowers/plans/2026-12-15-protokollierung-stufe1.md`, Branch
    `feature/protokollierung`, Migrationen 330 und 331, Rechte `protocols.view`, `.create`,
    `.release`, `.send`, `.admin`, lokal): Wartungs- und Zeitprotokoll mit Liste, Freigeben,
    Senden, Automatik, Zeitplan, Trigger; Vorlagen als Daten (`internal/modules/protocol`).
    Festlegungen beim Bau: nur Entwürfe löschbar; höchstens ein Entwurf je Nummer; die
    verantwortliche Person darf ohne Recht ansehen und freigeben, nicht senden; ohne Automatik
    entsteht kein PDF; Zeitpläne legen nur Entwürfe an, gesendet wird nur über Trigger; kein
    Zeitprotokoll ohne Buchungen; unklarer Versand wird nie wiederholt; Regeln laufen mit den
    Rechten der Person, die sie zuletzt gespeichert hat. Offen: Merge, Testverbund,
    10.10.0.202, Versand mit echtem Mailanbieter; danach Stufe 2 bis 4.
94. **0.82.188 Etiketten-Designer** (15.12.2026, Branch `feature/etiketten-designer-bau`, Migration
    320, Recht `labels.design`, lokal; Entwurf
    `docs/superpowers/specs/2026-12-14-etiketten-designer-design.md`, Plan
    `docs/superpowers/plans/2026-12-15-etiketten-designer.md`). Offen: Abnahme an echten Zebra- und
    DYMO-Druckern, Freigabe Merge. Kleine Reste: „Mitgeliefert“ trägt in der Liste auch dann
    „Standard“, wenn für eine Größe eine eigene Vorgabe gilt; das Ausgangslayout für Lagerplatz-Etiketten überlappt bei vielen eigenen Größen (die festen Formate bleiben unverändert); ein reiner IT-Administrator ohne `labels.design`
    erreicht den Designer nicht. Danach: Formular-Designer mit automatischen Berichten (erst
    Entwurf).
95. **0.82.190 Verwaltung → Support** (15.12.2026, Branch `feature/support-seite`, Migration 340,
    Recht `support.manage` nur für admin, lokal). Vertrag und Haftungsausschluss liegen als Kopie
    der Vorlagen in `internal/web/support_docs/` (bei Änderungen der Vorlagen neu kopieren); die
    Anfrage geht an die Adresse des Anbieters über den Mailversand des PDH. Offen: noch kein
    Spendenlink; Umsatzsteuer-ID in der Vorlage ist ein offenes Feld.
96. **0.82.191 Startseite: offene Vorgänge als Tabelle, Kacheln oder Board** (15.12.2026, Branch
    `feature/dashboard-ansichten`, lokal; keine Migration, kein neues Recht; Wahl je Person in
    `users.ui_areas` Schlüssel `vgview`). Das Board ist nur Anzeige (kein Ziehen: es mischt alle
    Vorgangsarten). Offen: Merge, Testverbund; der Leitstand zeigt an den Kacheln die Priorität
    noch als englisches Wort (Bestand). Zusatz: Schalter „Erledigte“ (Schlüssel `vgdone`, Vorgabe aus;
    erledigte, nicht archivierte der letzten 14 Tage, bis dahin als archiviert gewertet) und rot
    hinterlegte neue Störungen (Regel von „davon neu gemeldet“: Status `detected`, nicht die
    personenbezogene „Neu“-Marke aus `feed_seen.go`).
97. **0.82.192 bis 0.82.199** (15./16.12.2026, auf `main`): 192 Benutzerverwaltung mit „Speichern“
    und „Kopieren“, E-Mail freiwillig; 193 später fällige Aufgaben hinter Filter; 194 Zeitstrahl und
    Überschneidungsprüfung im Fertigstellen-Assistenten; 195 Importe verwalten (Punkt 51); 196
    Gesamtinventur (Migration 346, Recht `inventory.review`); 197 Optik; 198 und 199
    Terminal-Assistent Vorgänge, Wartungen, Zeiterfassung, HMI, Schichtplan. Offen: die alten
    Terminalseiten `hmi`, `schichtplan` und `zeit` entfallen mit der nächsten Nebenversion (vergibt
    nur der Anwender).
98. **0.82.200 bis 0.82.211** (16.12.2026; Entwürfe `docs/superpowers/specs/2026-12-16-*`): 200
    Projekt-Meilensteine; 201 Schichtplan als PDF; 202 SSH-Zugang über Cloudflare; 203
    Wiedervorlage; 204 mehrere Zuständige; 205 Anlagen-Messwerte in der Wartung; 206 zwei Fehler aus
    der Abnahme; 207 „Warten“ im Fertigstellen-Assistenten; 208 Monatsauswertung (CSV); 209
    Schichtplaner mit Abteilungswahl und Externen (Migration 352); 210 Kostenstelle auch über
    Vorgang und Anlage. 198 bis 210 sind auf `main` und dem Testverbund. **211**
    (Bereitschaftsnummern unter dem Namen, Mobil/Festnetz mit Durchwahl, Migration 353, Branch
    `feature/schichtplan-rufnummern`) ist auf `main`. 10.10.0.202 spielt der
    Anwender selbst ein. Offen:
    - SSH über Cloudflare: keine Probe am echten Konto (seit 0.82.214 setzt das PDH
      `originRequest.access`; prüfen: Anmeldung mit `cloudflared access ssh` klappt, Team-Name und
      AUD werden mit den echten Token-Rechten gelesen). Die Karte braucht den Update-Agenten ab
      0.82.202 (`/v1/ssh/status`); für die Access-Prüfung selbst ist kein neuer Agent nötig.
    - Browserprüfung 205–209 ohne Funktionsfehler; Kleinigkeiten: Urlaub am Leitstand nicht
      gekennzeichnet, lange Namen im A4-PDF abgeschnitten, Urlaubsmarke am Bildschirm orange, im PDF
      grün. Nicht geprüft: Ticket bei Grenzwert, Terminal „Fertig melden“.
    - Wartungspläne ruhen im Projektmodus noch nicht (B2).
    - Nächste Ausbaustufen: Messwert-Import, Meilensteine Paket 2, Zuständige Paket 2, SSH im
      Verbund.
    - Testverbund: Nextcloud-Testreste `zz-b1-fremd`, `zz-tz1`, `zz-tz2`.
    - Tests: rot bzw. wackelig sind `TestUUIDv7Policy`, `TestMirrorTrashEmptyFromPeer`,
      `TestStaticIPResume`, `TestStaticIPNetplanHangs`, `TestBuildKeepsLastThreeAndDeleteRemoves`,
      `TestTerminalPairCode`. Skripttests nur in Git Bash, die übrigen Pakete mit `-p 1`.
101. **0.82.218 Anmeldung per SSO (OpenID Connect)** (Entwurf
    `docs/superpowers/specs/2026-12-09-sso-oidc-design.md`, Plan `docs/superpowers/plans/2026-12-09-sso-oidc.md`,
    Branch `feature/sso-oidc` im Arbeitsordner `D:/pdh-sso`, gebaut als 0.82.143 mit Migration 276, dann 355 und 356, jetzt
    **Migration 357** `357_sso_oidc` (355 ist `milestone_auto`, 356 `screensaver_windows`), Recht `system.sso`; lokal, nicht auf `main`;
    Sicherheitsprüfung nach Korrektur freigegeben): Anbieter Microsoft (Entra, Bindung
    tid+oid mit Graph-Prüfung) und weitere OIDC-Anbieter (iss+sub); Seite Verwaltung → Anmeldung per SSO; „Nur SSO“
    zentral in `verifyPassword` (`ssoPasswordRules`; Override gesperrt, Terminal-„PDH öffnen“ nach
    Kennwort-Anmeldung gesperrt, Karte/PIN/Bildschirmsperre frei; „Angemeldet bleiben“ nur für Ausnahmen;
    Zeitarbeitskräfte nach `externalAllows`). Erste Verbindung nie über eine gleiche E-Mail-Adresse, nur selbst unter
    Mein Konto oder über eine **Vormerkung** des Administrators (`sso_expected`, einmalig; Route
    `/users/{id}/sso/expected`, gilt 30 Tage, Ersteller wird beim Verbrauch auf Recht und Rang geprüft; Rollen- oder
    Rechtewechsel löscht Vormerkungen, Beförderung löst Bindungen aus Vormerkungen). Verbinden, Lösen, Vormerken und
    erstes Kennwort nur mit Kennwort oder frischer Sitzung (≤ 10 min, `sso_reauth.go`). Schutz vor Aussperren: bei
    „Nur SSO“ bleibt immer ein Notzugang (Ausnahme mit Kennwort und `system.sso` überall; `sso_holders.go`,
    `ssoMod`, Sperre `pdh_sso_holders`). Ausfall-Wächter `ssoWatchOnce` (nur
    Verbindungsfehler/Zeitüberschreitungen, 3× und 5 min). **Entschieden (Anwender 16.12.2026: „Ja“): Das Vormerken
    durch Administratoren bleibt** (ergänzt Entwurf F1, der „keine Bindung durch Dritte“ vorsah). Offen:
    SSH-Bestätigung (`sshPasswordCheck`) verlangt auch bei „Nur SSO“ das alte Kennwort; Abnahme mit echtem Entra;
    Merge, Testverbund, 10.10.0.202.

99. **0.82.216 Meilensteine Paket 2** (Branch `feature/meilensteine-2`, lokal; Entwurf
    `docs/superpowers/specs/2026-12-16-projekt-meilensteine-design.md` Abschnitt 8; Migration 355, kein
    neues Recht): Reiter „Zeitplan“ am Projekt (`project_plan.go`, Raute ziehen/Pfeiltasten ändert die
    Prognose) und Verknüpfung Meilenstein ↔ Aufgaben. Die Automatik „erreicht, wenn alle verknüpften
    Aufgaben erledigt“ liegt allein in der Datenbank (`pdh_milestone_eval` mit Auslösern); Wächter
    `TestMilestoneSingleWriter`. Offen: Merge, Testverbund, echtes Gerät (Berührung); Paket 3.

100. **0.82.217 Bildschirmschoner für Windows (Weg 2)** (16.12.2026; Plan
    `docs/superpowers/plans/2026-12-05-bildschirmschoner-weg2.md`, Ledger
    `.superpowers/sdd/2026-12-05-bildschirmschoner-weg2/`; Branch `feature/bildschirmschoner-weg2` im
    Arbeitsordner `D:\pdh-schoner2`, lokal, nicht gepusht; Migration 356, Recht `screensaver.windows`). Programm
    `cmd/pdh-schoner` (`.scr`, WebView2), Server: Koppeln mit Verteilcode, Anmelden mit Ausweis-Cookie
    `pdh_saver`, Abmelden, Programmdatei nur für gekoppelte PCs, Einmal-Download (15 min) für den PowerShell-Befehl,
    Seite Verwaltung › Bildschirmschoner für Windows (`screensaver_pc_admin.go`). Entscheidungen des Anwenders: kein
    gekauftes Zertifikat – das PDH erstellt ein eigenes Code-Signatur-Zertifikat (nicht von der PDH-CA, ohne
    Sperrliste, 10 Jahre; Karte auf der Zertifikatsseite) und signiert serverseitig mit `osslsigncode` (fehlt es,
    bleibt die Datei unsigniert, die Seite nennt den Befehl; auf systemd-Servern installiert das Update es nicht
    selbst). Selbst-Update nur bei gleichem Unterzeichner; mit Sperrliste im Zertifikat zusätzlich Widerrufsprüfung
    in den letzten 30 Tagen (Variante A). Offen: Abnahme an einem echten Windows-PC (Vertrauen, Signaturprüfung von
    Windows, Selbst-Update, Gruppenrichtlinie, Befehl). **Entschieden (Anwender 16.12.2026: „Ja“): Ein von Hand
    gesperrter PC bleibt gesperrt, bis er entfernt wird** – auch über denselben Rechnernamen kommt er nie von selbst
    zurück, erst „Entfernen“ gibt ihn frei (so gebaut).
    Nacharbeit der Sicherheitsprüfung (W1–W3, K1–K4, K6): signiert wird nur der Bau, den `install_update.sh` als
    root in `/var/lib/pdh-build/bildschirmschoner.txt` festgehalten hat (SHA-256, Commit, Pfad; Docker: beim
    Image-Bau, root gehörend) – **das erste Update auf 0.82.217 läuft noch mit dem alten Skript**, die Seite meldet
    bis zum nächsten Update „nicht vom Update festgehalten“. Schlüssel in `code_sign_keys` (für Grafana gesperrt),
    nur Stammzertifikat (kein TrustedPublisher), Befehle nur über https mit Prüfung von Fingerabdruck,
    Verwendung und Unterzeichner; Testkopie entfernt Code-Signatur und sperrt PCs. Gebaut wird der festgehaltene
    Commit aus `git archive` in einem Ordner, der nur root gehört; in `bin/` schreibt das Skript nur mit den
    Rechten des Checkout-Besitzers. K5 aus der Sicherheitsprüfung (die Sperre nach Rechnername wirkt über
    Abteilungen hinweg): Der Anwender hat am 16.12.2026 bestätigt, dass von Hand gesperrte PCs gesperrt bleiben;
    nach der Wirkung über Abteilungen wurde nicht eigens gefragt.

102. **Stand 17.12.2026: 0.82.213 bis 0.82.218 auf `main` und dem Testverbund** (beide Server 0.82.218; ersetzt
    die Angaben „lokal“ / „nicht auf main“ in den Punkten 99 bis 101): 213 Erstinstallation mit Dialogen und
    Stichtag-Skript, 214 Nextcloud-App `pdh` in der Erstinstallation, 215 SSH-Zugang (Access-Prüfung am Ziel,
    Einzelserver mit pdh-ha), 216 Meilensteine Paket 2 (Migration 355), 217 Bildschirmschoner für Windows
    (356), 218 SSO (357). 10.10.0.202 spielt der Anwender selbst ein (mit Sicherung). Umzug auf eine neue VM
    (evtl. 22.12.2026): `docs/superpowers/plans/2026-12-16-erstinstallation-umzug.md`. Offen:
    - Abnahmen an echten Systemen: SSH am echten Cloudflare-Konto; Bildschirmschoner auf einem echten
      Windows-PC (auf systemd-Servern vorher `osslsigncode` installieren); SSO mit echtem Anbieter (Anwender
      nennt ihn noch); Zeitplan am Handy.
    - `scripts/install_update.sh` schreibt weiter als root in den Checkout (Bestand, als eigene Aufgabe
      vorgeschlagen).
    - `TestVorgaengeWartenBehaeltZuweisung` und `TestWaitQueriesAndCalendarMove` scheitern zwischen 0 und 1 Uhr
      (Ortstag gegen UTC-Tag, auch ohne die neuen Pakete; als eigene Aufgabe vorgeschlagen).
    - Zurückgestellt (klein): drei Härtungspunkte beim SSH-Zustand „nicht eingerichtet“/Rolle von pdh-ha.

103. **Formulare und Dokumente D1a = 0.82.237** (Branch `feature/dokumente-d1`, lokal; Entwurf
    `docs/superpowers/specs/2026-12-17-formular-designer-design.md`, Plan
    `docs/superpowers/plans/2026-12-17-dokumenten-designer-d1.md`; Migrationen 396 `documents` und 397
    `forms_permissions`; Rechte `forms.view/create/print/release/admin` lösen `protocols.*` ab – die alten Zeilen
    bleiben, werden nirgends geprüft und sind in der Rechteverwaltung ausgeblendet). Dokumente mit Nummer FB-0001,
    Revisionen Entwurf → Prüfung → freigegeben (unveränderlich, Fingerabdruck über kanonisches JSON), Seiten
    `/documents`, `/documents/{id}`, `/documents/settings`; Firmendokumente nur mit Recht überall ändern/freigeben,
    Vier-Augen mit Selbstfreigabe-Ausnahme. **D1b = 0.82.238** (Protokolle entstehen aus der freigegebenen Revision des Standarddokuments, `protocols.document_id/document_revision/pdf_sha256`, Rückfallschalter `forms.fallback.protocols`; Gleichheitsnachweis = Strukturvergleich (DeepEqual) plus Seitenzahl und PDF-Länge, **nicht** byteweise, weil fpdf nicht deterministisch ist – Entscheidung 17.12.2026). **0.82.239**: Renderer mit ISO-/Kompaktkopf, Änderungshistorie, Seitenzahl, Datum (`render_doc.go`, `DocStamp`, `RenderOptions{CreationDate}`), Vorschau-PDF `/documents/{id}/revisions/{rev}/preview.pdf`, einmaliger Entwurf Revision 2 mit ISO-Kopf (`EnsureISOHeaderDrafts`, Merker `forms.iso_rev2_done`), Menüband-Gruppe, `forms.print` im Protokoll-PDF und Sammeldruck, Meldung der Selbstfreigabe an alle mit `forms.admin` überall; Skizze `hb-fig-dokkopf`. Bekannt: ein Einzelverbot von `protocols.send` wird nicht übernommen; persönliche Dokumente sind noch nicht anlegbar; bestehende Protokollentwürfe behalten ihre Vorlage, bis sie neu erzeugt werden. **D2 Stufe 1 = 0.82.240**: Listen-Editor für Entwürfe (`documents_edit.go`, `document_edit.gohtml`, `GET/POST /documents/{id}/revisions/{rev}/edit`; Teile Kopf/Inhalt/Fuß, Elemente mit Art, Text, Feld, Quelle, Lage, Größe, Fett, Ausrichtung; Kopfstil; Änderungsvermerk; Schutz gegen veralteten Stand über `edited`); ****0.82.242 Nachbesserung nach unabhängiger Prüfung** (Migration 398 `documents_hardening`: `editors`, Auslöser; Migration 397 vor dem Merge geändert: Verbot `protocols.send` -> `forms.release`, Rollen-ORDER BY; Verbot `protocols.create` + Erlaubnis `protocols.send` lässt `forms.create` verboten – bewusst, Verbote bleiben Verbote); K7 (Datenbankfehler nicht verschlucken), K8, K9 nicht bearbeitet. **D2 Stufe 2 = 0.82.241**: freie Fläche (`pdh-docedit.js/.css`, Ziehen, Einrasten, Pfeiltasten, Berührung), Seitenarten und Master, Tabellenspalten, Bedingung, Ausblenden, Variablen-Einfügehilfe; der Protokoll-Zeichner druckt nur die erste Seitenart, es gibt kein eigenes Wiederholbereich-Objekt (Tabellen wiederholen sich selbst).
104. **Stand 17.12.2026 abends: 0.82.232 bis 0.82.244 auf `main` und dem Testverbund** (beide Server 0.82.244, aktiv
    jetzt `pdh-server` 10.10.0.17; 10.10.0.202 spielt der Anwender selbst ein, mit Sicherung):
    - 232 Messwerte: Zeitabstand und Pflicht beim Anlegen; 233 Arbeitszeiten auf andere Wochentage kopieren;
      234 **Terminal zum Linux-Host** (Migration 393, Recht `services.terminal` nur überall und nur Rolle admin;
      Seite `/services/terminal`, Update-Agent mit PTY über `systemd-run`; auf 202 erst den Update-Agenten
      einspielen, bevor das Terminal öffnet; `sudo` verlangt am Testverbund ein Kennwort).
    - 235/236 **Messwerte: Plausibilität und Plan-Zuordnung** (Migrationen 394, 395): Rückfrage mit Grund bei
      unplausiblem Wert (Formular, Feldsatz, REST `409 ask:"implausible"`); Quellen, Dateiimport, Tankung, App und
      KI-Zugang kennzeichnen nur; „Zurückgestellt“ ohne Plan, „Pausiert“ bei ruhendem Plan, „Stamm-Checkpunkte
      aufnehmen“ ab dem 2. Plan. Im Browser geprüft (Rückfrage, rote Darstellung, 320–1366 px); nicht gesehen: Plan-Editor
      mit zwei Plänen, Rückfrage im Fertigstellen-Assistenten. Offen: Texte der Rückfragen nur deutsch; kein Test
      für Feldsatz-Rückfrage und REST-ask.
    - 237–243 **Formulare und Dokumente** (Migrationen 396–398, siehe Punkt 103): D1 und D2 Stufe 1/2 gebaut, unabhängige
      Prüfung und Nachprüfung (alle wichtigen Befunde behoben; Trigger-Versand an externe Adressen und Freigabe ohne
      Fingerabdruck geschlossen). 244: Taste „Bearbeiten“ am Entwurf fehlte (Editor war unerreichbar) – behoben und im
      Browser gesehen. **Zur Bestätigung durch den Anwender:** `protocols.send` wird auf `forms.release` abgebildet – wer
      nur versenden durfte, darf jetzt auch freigeben; vor dem Einspielen auf 202 die Einzelverbote von
      `protocols.send` ansehen (wer sie hat, verliert die Freigabe ganz). Kleinbefunde: Reiter „Kopf/Inhalt/Fuß“
      im Editor ohne Abstand, Menüband-Speichern im Editor nicht belegt, `{doc_scope}` leer, `{doc_state}` roh,
      NaN in der Grenzprüfung, Selbstfreigabe-Meldung vor dem Commit. Nicht gebaut: D2-Rest (Wiederholbereiche, mehrere
      Seitenarten im Druck), D3 (Firmenvorlagen, Vererbung), D4 (Auslösermodul), D5–D9.
    - Bekannt rot im vollen Lauf: `TestUUIDv7Policy` (Punkt 14), `TestDirTargetAtomic` (Windows, Netzlaufwerk).

105. **Stand 18.12.2026: 0.82.251 bis 0.82.266 auf `main` und dem Testverbund** (beide Server 0.82.266, Migration 402,
    aktiv `pdh-server` 10.10.0.17; 10.10.0.202 steht nach einem selbst zurückgesetzten Versuch sauber auf 0.82.263 –
    nachziehen auf 0.82.266 macht der Anwender mit Sicherung):
    - 251/256 Anmeldemaske: Auge am Passwortfeld, Kartenfeld nur per Leser (keine Handeingabe, Anzeige „Karte erkannt“ /
      „Access denied“, keine Kartennummer sichtbar).
    - 257/258 Formular-Designer D3 (Migration 399, Firmenvorlagen/Vererbung) und D4 (Migration 400, Auslöser-Modul
      `docdelivery`). 260/261 SSH-Schlüssel, Widgets nur auf Smartphone/Tablet oder PC (`dev`).
    - 259 Sicherheitspaket 1: Uploads mit fester Typtabelle, `nosniff`, CSP; Sitzungs-Cookie immer HttpOnly.
    - 262 Geräteidentität Pipinet (Migration 401, Recht `devices.admin`, eigene CA, Signaturprüfung vor Datenbank).
    - 263 Sicherheitspaket 3: Update-Agent liest `/etc/pdh/update-agent.env` (root 0600), Bau aus `git archive $target`,
      Abbruchmeldungen „Abbruch, nichts geaendert“ (`ha.InstallUnchanged` ohne Groß-/Kleinschreibung), neue
      Bibliotheken (Go 1.27.5). **Nach dem Update einmal je Server `sudo ./install-update-agent.sh`**, passiv zuerst;
      Hilfe: `sudo bash scripts/pdh-nachziehen.sh` (prüft, `--ausfuehren`, `--agent`).
    - 264 Sicherheitspaket 2 (Leitstand): Aktionen brauchen Nachweis (Sitzung, Kurzsitzung oder Karte an erlaubtem Ort),
      Sicht je Vorgang, Gäste von außen sehen nichts, im Haus gekürzt; Namensauswahl ohne Karte standardmäßig aus.
    - 265 Sicherheitspaket 4 (Migration 402, Recht `system.security`): Seite Verwaltung → Server → Security, globale
      CSRF-Prüfung (`csrf.go`), Kopfzeilen/CSP (Vorgabe „Nur melden“), CORS ohne `*` außer `/api/app`, Leitstand-Schalter
      `security.board_pick_without_card` / `board_public` / `board_public_outside` (gespeichert als `1`/`0`, kein Eintrag =
      sichere Vorgabe).
    - 266 Hotfix: Migration 402 hatte `NULL` ohne Typ in `SELECT DISTINCT` (uuid-Spalte) – das Update auf 0.82.265 brach ab
      und setzte sich zurück. **Lehre:** neue Migrationen immer gegen eine echte Datenbank laufen lassen (zweimal
      hintereinander), nicht nur `TestMigrationsFrozen`. 402 wurde dafür ausnahmsweise geändert, weil sie nirgends gelaufen war.
    - Offen: Sicherheitsbefunde aus dem Audit, die niemand beauftragt hat (SSRF bei Web-Push/REST-Import, Grafana
      umgeht Abteilungen, Passwort-Reset zieht Sitzungen nicht zurück, Benutzerverwalter → Systembenutzer, `PDH_DATA_KEY`,
      TLS für SQL Server/SMTP, Word-/Excel-Vorschau ohne Bereinigung); Formulare D5–D9; `TestTerminalDeviceLogin` rot
      (auch auf `main` vor Paket 2); Skripttests nur in Git Bash; `TestNoFrozenStockSQLOutsideHelper` liest
      `.claude/worktrees` mit. Handarbeit des Anwenders: nginx-WebSockets auf 202, `osslsigncode`, Wandbildschirme
      (Rückfallschalter prüfen, IPv6 gilt als „außen“), Schoner-PC (Tailscale oder hosts-Eintrag).

106. **Stand 18.12.2026 abends: 0.82.267 bis 0.82.274 auf `main` und dem Testverbund** (beide Server 0.82.274,
    Migrationen bis 416, aktiv jetzt `pdh-server` 10.10.0.17; 10.10.0.202 spielt der Anwender selbst ein, mit
    Sicherung, derzeit 0.82.266):
    - 267 Sicherheitspaket 5a (SSRF-Schutz, Pfadschutz, Größengrenzen der Wiederherstellung); 269 Paket 5c
      (Datenschlüssel `pkg/datakey`, TLS/SMTP-Härtung, `dataKeyMinVersion` bleibt fest 0.82.269); 270 D5
      Etiketten als Dokumente (Recht `forms.labels`, Migration 410); 271 D6 Folien (Recht `forms.slides`, nicht in
      `forms.admin` enthalten, nur überall; Migrationen 415/416; wer `terminal.slides.edit` nur in einer Abteilung
      hatte, verliert den Zugang); 272 D7 Schichtplan, Mail, Briefkopf (`document.IsSpecial`); 273 D8 Scheine
      (Ausgabe-/Übergabeschein, Arbeitsschein, Prüfprotokoll); 274 Paket 5b (Sitzungsgrenze
      `users.tokens_valid_after`, Recht `users.system`, Grafana nur überall, bcrypt Faktor 12, Migrationen 404–406).
    - Im Browser abgenommen (18.12.2026): 40 Ansichten ohne Überlauf und Konsolenfehler, Listen und Einstellungen
      der Dokumente, Karte „Datenschlüssel“. Nicht ausgeführt, nur angesehen: Rotation des Datenschlüssels, Beenden
      aller Anmeldungen, Folien freigeben, Scheine drucken.
    - **Entscheidungen des Anwenders 18.12.2026 (Folgepakete, noch nicht gebaut):** Folien: Rechte mit Abteilung
      per neuer Migration auf „überall“ heben (416 ist eingespielt, nicht ändern) und endgültiges Löschen einer
      Folie nur mit `forms.slides`; D7: getrennte Rückfallschalter (gebaut) und Benachrichtigungstexte als
      Mail-Dokumente; 5c: einmalige automatische Übernahme von `PDH_SMTP_INSECURE` und Schalter „Zertifikat
      vertrauen“ für SQL Server; 5b: Systembenutzer-Laufzeit 365 Tage bleibt, Karten-HMAC kein eigenes Paket.
      **Das Sicherheitsaudit gehört zur Reihe der Sicherheitspakete** (Anwender): Sicherheitspaket 6 für die noch
      offenen Audit-Punkte (u. a. Word-/Excel-Vorschau ohne Bereinigung); Stand der Liste in Punkt 105 vorher
      mit dem Code abgleichen.
    - Vor dem Einspielen auf 202 dort nur lesend ansehen: Rollen mit `terminal.slides.edit` nur in einer Abteilung,
      Relais ohne TLS mit Anmeldung, SSO-Vormerkungen (Migration 410 löscht sie bei Einzelrecht `labels.design`),
      relative Importpfade (`SELECT id,name,config->>'file_path',config->>'source_path' FROM import_export_connections
      WHERE coalesce(config->>'file_path',config->>'source_path','') !~ '^/';`), Rollen mit `hmi.manage`.
    - Offen: D9 Ausfüllformulare (erst Kurzentwurf, Anwender bestätigt), dann 0.90.0 (Nummer vergibt nur der
      Anwender).

107. **Stand 19.12.2026: 0.82.275 bis 0.82.279 auf `main` und dem Testverbund** (beide Server und Zeuge 0.82.279,
    Commit `f09c25b8`, Migrationen bis 421, aktiv jetzt `pdh` 10.10.0.14; 10.10.0.202 spielt der Anwender selbst ein,
    mit Sicherung, derzeit 0.82.266):
    - 275 Folien-Rechte nur überall (Migration 417); 276 Benachrichtigungs-Mails als Mail-Dokumente (`mail.notify`,
      `mail.reset`, `mail.test`; Rückfallschalter `forms.fallback.special`); 277 Sicherheitspaket 5c-Folge
      (`smtp.insecure_auth` aus `PDH_SMTP_INSECURE` übernommen, Haken „Zertifikat vertrauen“ je SQL-Server-/MySQL-Verbindung);
      278 Sicherheitspaket 6 (Lesewege der Schnittstelle mit Rechten, `security.csp_mode` Vorgabe `frame`, Firmennetz-Client
      für Webhooks/Drucker/Ollama ohne Loopback, Geheimnisse gesiegelt, Passwort-vergessen-Bremse, Migration 420);
      279 Sicherheitspaket 7 `/uploads` (Modus `security.uploads_mode` aus/melden/durchsetzen, **Vorgabe melden**, Zähler
      auf Verwaltung → Security, Ordnersperre immer, `private, no-store` bei Ablehnung, Migration 421).
    - Am Testverbund im Browser abgenommen (19.12.2026): 52 Ansichten (13 Seiten × hell/dunkel × 390/1366 px) ohne
      Überlauf und Konsolenfehler; Pfadtricks gegen `/uploads` (Backslash, `%5c`, Großschreibung, gesperrte Ordner,
      Ordnerliste) antworten 404 mit `private, no-store`. Die SMTP-Karte erscheint nur bei abgeschalteter Prüfung
      (am Testverbund nicht zu sehen). Prüfkonto wieder gesperrt (beide Server nachgeprüft), Nextcloud-Testreste
      `zz-b1-fremd`, `zz-tz1`, `zz-tz2` sind alt.
    - **Vor dem Umschalten von `/uploads` auf „durchsetzen“ (Anwender):** einige Tage bei „Nur melden“ die Zähler lesen
      (ohne Anmeldung, ohne Sicht, verwaist, nicht prüfbar); danach Cloudflare-Cache leeren und prüfen, dass keine
      Cache-Regel `/uploads` überstimmt; nginx darf kein eigenes `location /uploads` haben. Notbremse:
      `UPDATE app_settings SET value='off' WHERE key='security.uploads_mode';` (wirkt nach höchstens 10 s). Gäste am
      Leitstand bekommen Dokumente nur über `/global/doc/…`.
    - **Vor dem Einspielen auf 202:** Rollen mit `terminal.slides.edit` nur in einer Abteilung, Relais ohne TLS mit
      Anmeldung, Loopback-Ziele von Webhooks/Druckern (gehen nicht mehr), `security.csp_mode` (gespeichertes `report`
      bleibt), Nextcloud-Einbettung braucht exakte `PDH_NEXTCLOUD_BASEURL`.
    - Geparkt (klein): im Modus „aus“ fehlt `Cache-Control` an `/uploads`; Bearer-Weg von `uploadsActor` prüft
      Gerätesitzung und widerrufene Terminal-Sitzung nicht; `http.ServeFile` in `InventoryScanFile` ohne Ordnerprüfung;
      fehlende Tests (Datenbankfehler bei „durchsetzen“, Cache-Control bei 401/302); Wettlauf `forget()` und Hinweistext
      „übernommen“ bei 277; `/uploads` Teil 4 (Durchsetzen als Vorgabe nach 14 Tagen Messzeit) nicht gebaut.
    - **Wartet auf den Anwender:** Entwurf Rechte-Hierarchie (`docs/superpowers/specs/2026-12-19-rechte-hierarchie-design.md`
      auf Branch `docs/rechte-hierarchie`, 13 Fragen, Bau erst nach Bestätigung; Bearbeiten schließt Lesen ein,
      `<bereich>.admin` schließt den Bereich ein, Rückfallschalter `rights.hierarchy`).

## Sprache

Antworten, Handbuch, Änderungsprotokoll, Commit-Nachrichten und
Pull-Request-Texte auf **Deutsch**, für Anwender im Betrieb verständlich.
