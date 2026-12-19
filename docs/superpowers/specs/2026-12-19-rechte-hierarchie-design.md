# Rechte-Hierarchie: Bearbeiten schließt Lesen ein, Bereichsadministrator schließt alles ein

> Entwurf vom 19.12.2026 auf `main` 0.82.277 (`d547511f`), Branch `docs/rechte-hierarchie`.
> Sicherheitspaket 6 (0.82.278, Branch `feature/sicherheit-paket6`, Migration 420) ist mitgelesen,
> aber noch nicht auf `main`. Zeilennummern können sich ändern, die Namen zählen.
> **Noch nicht bestätigt** – die Fragen stehen in Abschnitt 6.

## 1. Worum es geht

### Wunsch des Anwenders (19.12.2026, wörtlich)

> „Passe die Rechte so an, dass das Bearbeiten-Recht automatisch auch lesen kann und das
> Bereichsadmin-Recht Lesen und Bearbeiten beinhaltet durch alle Rechte.“

### Anlass

Eine Rolle mit nur „Tickets bearbeiten“, „Störungen abschließen“ oder „Wartung abschließen“
sieht den Menüpunkt und öffnet die Seite. An vielen Stellen dahinter wird aber nur das
Ansichtsrecht geprüft – dort kommt „Kein Zugriff“ (403) oder ein Teil fehlt still. Beispiele
mit nur `maintenance.complete`:

| Stelle | Prüfung heute | Wirkung |
|---|---|---|
| Menü „Wartung“ | `nav.go:71` – view **oder** edit **oder** complete | sichtbar |
| Checklisten-Vorlagen und Protokoll am Auftrag (Schnittstelle) | `dept_scope.go:629`, `:642` – nur `maintenance.view` | 403 „Kein Zugriff“ |
| Ebene „Wartung geplant“ im Kalender | `calendar_board.go:283` | fehlt still |
| Reiter „Vorgänge“ und Historie an der Anlage | `infra_records.go:232` | Wartungen fehlen |
| Kacheln „Wartung fällig“, „Wartungen nächste 7 Tage“ | `dashboard_widgets.go:69`, `:83` | nicht wählbar |

Mit nur `tickets.edit`: Kachel „Offene Tickets“ (`dashboard_widgets.go:67`), Schnellaktion
„Ticket anlegen“ (`:804`), Copilot (`copilot_data.go:29`), Alarmseite einer Benachrichtigung
(`push.go:590`), Weiterleitung nach dem Umwandeln (`record_moved.go:65`) – alles nur mit
`tickets.view`.

### Ziel

- **Eine** Regel an **einer** Stelle (`internal/core/rbac`): Wer in einem Bereich etwas tun darf,
  darf dort auch lesen. Der Bereichsadministrator darf im Bereich alles. Jede Prüfung im ganzen
  Programm (Web, Schnittstelle, Terminal, App, KI-Zugang, Empfängerlisten) bekommt das
  automatisch.
- Die Abteilungsebene bleibt erhalten: „Bearbeiten in Abteilung A“ heißt „Lesen in Abteilung A“.
- Ein ausdrückliches Verbot an der Person geht weiter vor.
- Keine Datenänderung, kein Aussperren, niemand verliert ein Recht.
- Die heute verstreuten Ausnahmen („view **oder** edit“ an rund 20 Stellen) verschwinden danach.

### Nicht-Ziele

- Keine neuen Fachrechte. Welche Rechte es gibt, bleibt gleich (Ausnahme: Frage 10d, eigenes
  Teilpaket nur auf Wunsch).
- Die Sicht nach Abteilung der **Rolle** (`requestScope`, `deptScopeFor`) und die Bau-Sperre des
  Projektmodus ändern sich nicht. Sie wirken nach dem Recht, wie heute.
- Das Paket „Ansichtsrechte mit Abteilungsebene“ (Entwurf
  `docs/superpowers/specs/2026-12-05-ansichtsrechte-abteilung-design.md`, Bauplan
  `docs/superpowers/plans/2026-12-08-ansichtsrechte-teil1.md`, beide bestätigt, nicht gebaut)
  wird nicht ersetzt. Seine Frage 2 („Bearbeiten schließt Ansehen ein: Ja“, 08.12.2026) wird hier
  für **alle** Bereiche umgesetzt; danach braucht es dort keine eigene Liste `viewPerms` mehr.

### Wäre ein Fehlschlag

- Jemand sieht nach dem Update etwas, das er bewusst nicht sehen sollte (z. B. Lagerbestand am
  Terminal, Prüfaufträge im Labor, Fremddatenbanken über den KI-Zugang).
- Ein Verbot „Störungen ansehen“ an einer Person wirkt nicht mehr, weil sie Störungen bearbeiten
  darf.
- Die Rechteverwaltung zeigt etwas anderes, als tatsächlich gilt.
- Eine neue Berechtigung wird angelegt und niemand entscheidet, in welche Kette sie gehört.

## 2. Bestandsaufnahme

### 2.1 Wie Rechte heute wirken

**Datenhaltung.** `permissions` (Schlüssel, Bezeichnung, Kategorie), `role_permissions`
(Rolle × Recht, `department_id` NULL = überall) und `user_permissions` (Einzelrecht der Person:
`granted` true = Erlaubnis, false = Verbot, Erlaubnis mit Abteilung, Verbot immer überall,
`rbac.go:356-369`). Kategorien und ihre Reihenfolge in der Matrix: `permCategoryOrder`
(`rbac_guard.go:74-80`).

**Zwischenspeicher.** `rbac.Service` hält alles im Speicher (`rbac.go:394-405`):
Rolle → Recht → Abteilung, Person → Einzelrecht, Abteilungsbaum, Rangstufen.
`RefreshCache` (`rbac.go:421-469`) lädt alles neu – nach jeder Änderung über die Oberfläche.
Rechte, die per SQL gesetzt werden, greifen erst nach der nächsten Änderung über die Oberfläche
oder einem Neustart (bekannt, AGENTS.md Punkt 59).

**Die zentrale Prüfung** ist `Scope(userID, roleKey, permissionKey)` (`scope.go:40-77`):

1. Einzelrecht der Person geht vor der Rolle (Erlaubnis mit Abteilung, Verbot = nichts).
2. Sonst die Rolle.
3. Dazu der Bereichsadministrator `AreaAdminKey(perm)` (`scope.go:28-34`) =
   `<Teil vor dem ersten Punkt>.admin`, außer für `.admin` selbst und `notInAreaAdmin`. Ein
   **Verbot des Einzelrechts** schlägt auch den Bereichsadministrator (`scope.go:68-71`).

Darauf bauen auf: `HasPermissionForUser`, `HasPermission` (nur Rolle),
`HasPermissionInDepartment` (`scope.go:91-108`, Datensätze ohne Abteilung gelten für alle mit dem
Recht irgendwo), `Denied` (`scope.go:81-86`), im Web `hasPerm` (`fieldsets.go:65-74`),
`hasPermIn` (`rbac_guard.go:56-62`), `hasPermRec` (`perm_gate.go:214-226`, Abteilung des
Datensatzes und Bau-Sperre über `recordPermFor`), `hasPermEverywhere`
(`terminal_slides.go:628-638`), `isAreaAdmin` (`perm_gate.go:450-453`, Löschen) und die
Schreibsperre `PermissionGateMiddleware` mit `gateRules` (`perm_gate.go:494-837`).

**Rolle „admin“.** Sie hat jedes Recht als Datenzeile (jede Migration mit neuem Recht gibt es ihr)
und wird an einigen Stellen zusätzlich am Rollennamen erkannt: `actorIsAdmin`
(`handler.go:5063`, in `mayGrant`), `hasPermEverywhere`, `gateEverywhereOK` (`perm_gate.go:990`).
Davon ändert dieser Entwurf nichts.

**Weitergabe.** `mayGrant` / `mayGrantIn` (`rbac_guard.go:35-52`): Wer kein Administrator ist,
vergibt nur, was er selbst hat – geprüft über `hasPerm` bzw. `Scope`. **Heute zählt dabei schon
das abgeleitete Recht des Bereichsadministrators** (Vorbild für Frage 7).

**Anzeige.** Die Rollenmatrix zeigt nur gespeicherte Zeilen (`MatrixDepartments`). Die Seite
„Einzelrechte“ zeigt „von der Rolle“ über `HasPermission` (`user_permissions.go:113`) – da ist
der Bereichsadministrator **schon eingerechnet, aber nicht als abgeleitet erkennbar**.

**Prüfungen an der Zwischenschicht vorbei.** Einige Empfängerlisten fragen die Tabellen direkt
per SQL und kennen weder Bereichsadministrator noch Abteilung:
`usersWithPerm` (`ms.go:884-895`), `absenceApprovers` (`planner_absences.go:296-312`),
`legalAdmins` (`legal_updates.go:494-503`, hier unschädlich, es ist selbst das Admin-Recht),
Vorauswahl `terminal_pick.go:89-95`, Notzugang-Prüfung `sso_holders.go:92-113`.

**Tests mit `hasPermHook`.** Viele Web-Tests ersetzen die Prüfung durch einen Haken
(`fieldsets.go:69`). Dort wirkt heute weder der Bereichsadministrator noch künftig die Kette.

### 2.2 Rechte je Bereich

Quelle: alle `INSERT INTO permissions` der Migrationen bis 417 (rund 218 Rechte, ohne die 7
abgelösten `protocols.*`, `terminal.slides.edit`, `labels.design` und die 10 Anzeigerechte
`bereich.*`). Spalte „Admin“: gibt es `<präfix>.admin`?

| Bereich (Präfix) | Lesen | Bearbeiten / Anlegen | Abschließen, Freigeben, Sonstiges | Admin |
|---|---|---|---|---|
| Störungen `faults` | view | edit | resolve, reopen | ja |
| Tickets `tickets` | view | edit | resolve, reopen | ja |
| Aufgaben `tasks` | view | edit | reopen | ja |
| Projekte `projects` | view | edit | – | ja |
| Wartung `maintenance` | view | edit | complete, reopen | ja |
| Rüstzeiten `setup` | view | edit | reopen | ja |
| Stillstände `downtime` | view | edit | reopen | ja |
| KVP `kvp` | view | manage | – | ja |
| Formulare `forms` | view | create | print, release, labels, slides* | ja |
| Infrastruktur `infrastructure` | view | edit | obligations, readings, cyber, watch, construction, invest | ja |
| IT `it` | view | edit | categories, netsync | ja |
| Lager `inventory` | view | create, edit | book, correct, storno, audit, review | ja |
| Beschaffung `procurement` | view | contracts, kanban | order, purchase, receive, invoice | ja |
| Hersteller & Lieferanten `directory` | view | edit | credentials | ja |
| Messmittel `gauges` | view | edit | issue, calibrate | ja |
| Labor `lab` | view | edit, test | request, release | ja |
| Rechtsquellen `legal` | view | edit | – | ja |
| Managementsysteme `ms` | view | edit, manage | approve | ja |
| Energie `energy` | view | edit | thresholds | ja |
| ESPPDH `esppdh` | view | edit | ota, values | ja |
| Abgleich `sync` | view | edit | run | ja |
| Datennetz `datanet` | view | edit | – | ja |
| Dienste `services` | view | – | terminal* | ja |
| Schichten `shifts` | view | edit | duties | ja |
| Anwesenheit `attendance` | view | edit | correct_own | **nein** |
| HMI `hmi` | view | manage | control, kiosk | **nein** |
| Import `import` | read | write | execute, tia | **nein** |
| Export `export` | read | write | execute | **nein** |
| Betriebsmittelausgabe `bm` | **–** | issue | order, approve | ja |
| Abwesenheit `absences` | **–** (view_all) | – | request, approve | ja |
| Leitstand `leitstand` | **–** | manage | upload | ja |
| Zeiterfassung `timetracking` | **–** (view_all) | – | – | ja |
| App `app` | use | create | cockpit, sensors.view | ja |
| KI-Zugang `mcp` | use | write | read_external | ja |
| VPN `vpn` | use | manage | – | **nein** |
| Drucker `printers` | use | manage | – | **nein** |
| Bildschirmschoner `screensaver` | – | assign, release, windows | – | **nein** |
| Terminal `terminal` | – | – | selectable (Kennzeichen), test | **nein** |
| Geräteidentitäten `devices` | – | – | – | nur admin |
| System `system` | – | 30 Einzelrechte (manage_users, manage_roles, network, certs, snmp, file_mirror, sso, security …) | – | **nein**, nur Unterrechte `certs_admin`, `snmp_admin`, `network_admin`, `file_mirror_admin` |
| Einzelrechte ohne Bereich | calendar.view, statistics.view | categories.manage, costcenters.manage, company.edit, fieldsets.manage/options, trainings.manage, m365.templates.manage, pki.manage, support.manage, chat.use, work.board_move, users.private_data, users.system | – | **nein** |

\* `forms.slides` und `services.terminal` stehen in `notInAreaAdmin` (siehe 2.5).

**Bereiche ohne eigenes Leserecht:** bm, absences (nur „Grund aller sehen“), leitstand,
timetracking (nur „Zeiten aller sehen“), screensaver, terminal, devices, system. Dort gibt es
nichts abzuleiten – die Seiten prüfen die Tätigkeitsrechte selbst.

**Bereiche ohne Bereichsadministrator:** attendance, hmi, import, export, vpn, printers,
screensaver, terminal, system (nur Unterrechte) und die Einzelrechte ohne Bereich. AGENTS.md
verlangt „Jeder Bereich hat einen Bereichsadministrator“ – das ist heute nicht überall erfüllt
(Frage 10d).

### 2.3 Wo „Bearbeiten ⇒ Lesen“ heute schon gilt – jedes Mal von Hand

| Stelle | Datei:Zeile |
|---|---|
| Menüeinträge: view **oder** edit/resolve/complete/create/book … | `nav.go:69-72`, `:75-76`, `:78-79`, `:83-84`, `:97`, `:99`, `:106`, `:142`, `:161` |
| Infrastruktur ansehen = view oder edit | `terminal_location.go:26-29` (`canViewInfra`) |
| Partner ansehen = view oder edit | `partners.go:29-31` (`canViewPartners`) |
| IT ansehen = view oder edit | `asset_info.go:97-98`, `it_perm.go:33` (`itViewIn`) |
| Rechtsquellen = view oder edit | `legal.go:90-91` |
| Kalender Prüfpflichten = view, edit oder obligations | `calendar_board.go:121` |
| Planer Wartung = view oder edit | `planner.go:264` |
| Feldsätze, Historie, Verknüpfungen = ViewPerm oder EditPerm | `record_links.go:629`, `categories.go:185` |
| Störungen am Stillstand = view oder edit | `downtime_list.go:29-31` |
| Formulare: „Erstellen schließt Lesen ein“, Verbot geht vor | `forms_rights.go:40-104` (`formsAny`, `formsAll`, `formsHas` mit `Denied`) |
| Suche Strg+K Aufgaben | `palette.go:191` |
| Ersatzrechte der Schreibsperre | `perm_gate.go:965-972` (`gateAltPerms`: certs ⇐ certs_admin, snmp ⇐ snmp_admin, readings ⇐ infrastructure.edit, audit/review ⇐ book) |
| Lesewege der Schnittstelle (Paket 6, noch nicht auf `main`) | `api_read_guard.go` `apiWorkViewPerms`: view, edit, resolve/complete |

### 2.4 Wo es heute **nicht** gilt (Beleg)

| Stelle | Datei:Zeile |
|---|---|
| Ausdrücklich: „bearbeiten schließt ansehen nicht ein“ (Projekt, KVP) | `perm_gate.go:907-908`, `view_rights.go:16-17`, `record_links.go:613-614` |
| Reiter „Vorgänge“ und Anlagen-Historie | `infra_records.go:231-234` (`infraRecordViewPerm`) |
| Startseiten-Kacheln, Trend, Schnellaktionen | `dashboard_widgets.go:67-83`, `:482`, `:563`, `:803-809` |
| Kalender-Kachel und Kalender | `dashboard_widgets_calendar.go:96-98`, `:135`; `calendar_board.go:283` |
| Copilot | `copilot_data.go:28-31`, `copilot_suggest.go:94-95` |
| App | `app_work.go:164`, `:235`; `app_scan.go:147` |
| Alarmseite einer Benachrichtigung | `push.go:590` |
| „wurde umgewandelt“ | `record_moved.go:65-67` |
| Importe verwalten | `sync_purge_perm.go:52-54` |
| Checklisten (Schnittstelle), Wartungs-Checklisten-Seite | `dept_scope.go:629`, `:642`; `handler.go:6338` |
| Wartung: Termine, Anlagen-Auswahl, Messwerte, Protokoll | `maintenance_visits.go:335`, `maintenance_web.go:912`, `readings_web.go:546`, `protocol_access.go:112` |
| Terminal und Leitstand | `terminal_global.go:376-406`, `:565-567`; `terminal_page.go:252-253`; `terminal_wartung.go:37`, `:86`; `terminal_plan.go:162`; `terminal_aufgaben.go:237` |
| Empfängerlisten per SQL (kennen nicht einmal den Bereichsadministrator) | `ms.go:884`, `planner_absences.go:296`, `terminal_pick.go:89` |

### 2.5 Was `<bereich>.admin` heute einschließt – und die Lücken

**Heute:** Über `Scope` schließt `<präfix>.admin` **jedes** Recht mit demselben Präfix ein, in
seiner Abteilung bzw. überall. Das gilt überall, wo über `Scope` geprüft wird (also fast überall).
Der Wunsch „Bereichsadmin beinhaltet Lesen und Bearbeiten“ ist damit **im Kern schon erfüllt**.
Die Lücken:

1. **`notInAreaAdmin`** (`scope.go:24`) nimmt bewusst zwei Rechte heraus:
   - `services.terminal` – Shell auf dem Linux-Host (entspricht root). Gibt es nur einzeln und
     nur überall, nur für die Rolle admin (Migration 393).
   - `forms.slides` – Folien des Infobildschirms gestalten. Es löste `terminal.slides.edit` 1:1 ab
     (Migration 416); das alte Recht hatte keinen Bereichsadministrator. Folien erscheinen ohne
     Anmeldung an Wandbildschirmen und im Bildschirmschoner, deshalb „nur ausdrücklich vergeben“
     und seit Migration 417 nur überall. **Beide Ausnahmen sollen bleiben.**
2. **Unterrechte mit `_admin` statt `.admin`** werden nicht erkannt: `system.certs_admin`,
   `system.snmp_admin`, `system.network_admin`, `system.file_mirror_admin`. Für Zertifikate und
   SNMP hilft `gateAltPerms` an der Schreibsperre. **`system.network_admin` ohne
   `system.network` öffnet die Seite „Netzwerk“ nicht** (`network.go:169`) – obwohl er dort
   löschen dürfte. Ebenso `system.file_mirror_admin` ohne `system.file_mirror`
   (`server_config.go:350`).
3. **`system.admin` gibt es nicht** als Recht (keine Migration legt es an), der Code fragt es aber
   ab (`handler.go:5331`, `user_permissions.go:186`, `sso_holders.go:92-113`). Diese Abfragen
   treffen nie. Damit gibt es für die Verwaltung keinen Bereichsadministrator – was gewollt sein
   sollte (manage_roles, security, sso gehören nicht in ein Sammelrecht).
4. **Bereiche ohne `.admin`** (Tabelle 2.2): Anwesenheit, HMI, Import, Export, VPN, Drucker,
   Bildschirmschoner, Terminal und die Einzelrechte.
5. **SQL-Empfängerlisten** (2.1) übergehen den Bereichsadministrator: Wer nur `ms.admin` hat,
   bekommt keine Freigabe-Aufforderung für Managementsystem-Dokumente; wer nur
   `absences.admin` hat, ist kein Genehmiger für Abwesenheiten.
6. **Heikle Rechte, die der Bereichsadministrator heute mitbringt** (so gebaut, aber nirgends
   ausdrücklich entschieden): `mcp.admin` ⇒ `mcp.read_external` (Fremddatenbanken lesen, Daten
   gehen an den KI-Anbieter) und `mcp.write`; `directory.admin` ⇒ `directory.credentials`
   (Portal-Zugangsdaten); `infrastructure.admin` ⇒ `infrastructure.construction` und
   `.invest` (Projektmodus); `inventory.admin` ⇒ `inventory.storno`. Frage 10c.
7. **Kleinigkeit Projektmodus:** `recordPermDecideFor` (`perm_gate.go:292-297`) hebt mit
   „Investitionen“ die Abteilungsgrenze nur für Rechte auf, deren **Name** nicht auf `.admin`
   endet. Kommt `faults.edit` nur über `faults.admin` in Abteilung A, hebt „Investitionen“ die
   Grenze trotzdem auf. Gilt heute schon, durch die Kette auch für Lesen. Wird im Bau mitgeprüft
   (Abschnitt 3.7).

## 3. Zielmodell

### 3.1 Die Regel in einem Satz

**Lesen ist die unterste Stufe eines Bereichs. Jedes Tätigkeitsrecht eines Bereichs schließt das
Lesen desselben Bereichs in derselben Abteilung ein. Der Bereichsadministrator schließt jedes
Recht seines Bereichs ein. Ein Verbot an der Person geht immer vor.**

### 3.2 Ketten je Aktionsart (Vorschlag)

| Aktionsart | schließt ein | Begründung |
|---|---|---|
| bearbeiten (`edit`, `manage`, `write`) | Lesen | Wer ändert, muss den Datensatz sehen. |
| anlegen (`create`) | Lesen | wie Formulare heute (`forms_rights.go:40`). |
| abschließen, erledigen (`resolve`, `complete`) | Lesen | Der Anlass des Wunsches. |
| zurückholen (`reopen`) | Lesen | Archivierte Vorgänge muss man sehen, um sie zu holen. |
| freigeben, prüfen (`release`, `approve`) | Lesen | Freigeben ohne Lesen ist sinnlos. |
| buchen, berichtigen, stornieren, zählen (`book`, `correct`, `storno`, `audit`, `review`) | Lesen (Lager) | Buchende sehen Teil und Bestand. Siehe Frage 4 (Terminal). |
| ausgeben, kalibrieren (`issue`, `calibrate`) | Lesen (Messmittel) | |
| drucken (`print`), Etiketten gestalten (`labels`) | Lesen (Formulare) | Lesen schließt Drucken weiter **nicht** ein. |
| ausführen (`execute`) | Lesen (`import.read`, `export.read`) | |
| bedienen, einrichten (`hmi.control`, `hmi.manage`) | `hmi.view` | Bedienen ohne Bild geht nicht. |
| Fachrechte der Infrastruktur (`obligations`, `cyber`, `watch`, `readings`) | `infrastructure.view` | heute teils schon so (`calendar_board.go:121`). |
| Fachrechte der Beschaffung (`contracts`, `kanban`, `order`, `purchase`, `receive`, `invoice`) | `procurement.view` | |
| Unter-Administrator (`system.network_admin` usw.) | sein Grundrecht (`system.network` …) | schließt Lücke 2.5 (2). |
| `system.nextcloud_drives_write` | `system.nextcloud_drives` | Schreiben schließt Lesen ein. |
| `<bereich>.admin` | alle Rechte des Bereichs (wie heute) | samt Lesen und Bearbeiten über die Kette. |

**Nicht** eingeschlossen (Seitwärts-Rechte bleiben getrennt):

- Abschließen ⇏ Bearbeiten und Bearbeiten ⇏ Abschließen (eine Rolle „darf abschließen, aber
  nicht umplanen“ ist üblich; Frage 2).
- Lesen ⇏ irgendetwas (Lesen ist unten).
- Zwischen Bereichen nichts (`absences.approve` ⇏ `shifts.view`, `bm.issue` ⇏ `inventory.view`).
  Ausnahme bleibt der bestehende Ersatz `infrastructure.edit` ⇒ `infrastructure.readings`
  (`gateAltPerms`) – gleicher Bereich, wird als Kettenglied geführt.

### 3.3 Ausnahmen (bleiben getrennt, keine Ableitung in **keine** Richtung über das Heutige hinaus)

| Recht | Grund |
|---|---|
| `services.terminal` | Shell als root; nur einzeln, nur überall (bleibt in `notInAreaAdmin`). |
| `forms.slides` | Öffentliche Anzeige ohne Anmeldung; nur ausdrücklich, nur überall (bleibt in `notInAreaAdmin`); schließt auch `forms.view` nicht ein. |
| `lab.request` ⇏ `lab.view` | Antragsteller sollen nicht alle Prüfaufträge der Abteilung sehen; ihre eigenen sehen sie als Beteiligte. |
| `app.*` | `app.use` ist der Zugang eines Telefons; `app.create` ⇏ `app.use`. |
| `mcp.*` | `mcp.write`/`mcp.read_external` ⇏ `mcp.use`: der Zugangsschlüssel ist Außenwirkung und wird bewusst vergeben. |
| `vpn.manage` ⇏ `vpn.use` | eigene Zugänge ins Maschinennetz bewusst vergeben. |
| `hmi.kiosk`, `terminal.selectable`, `terminal.test` | Kennzeichen von Geräten bzw. Prüfzugang, keine Lesestufe. |
| `esppdh.values` | eigenes Leserecht für Sensorwerte am Terminal; `esppdh.edit` ⇏ `values`. |
| `attendance.correct_own`, `absences.request` | betreffen nur die eigene Person. |
| `infrastructure.construction`, `infrastructure.invest` | Sonderrechte des Projektmodus; wirken nur zusammen mit einem Fachrecht. |
| `bereich.*` | blenden nur Bereiche der Seitenleiste aus (`area_rights.go`), nie Teil einer Kette. |
| `system.*` (außer 3.2) | keine gemeinsame Lesestufe; kein `system.admin` (Frage 10b). |
| `timetracking.view_all`, `absences.view_all` | sind selbst Lesestufen für **fremde** Daten; nichts schließt sie ein außer dem Bereichsadministrator (heute so). |
| Löschen | bleibt beim Bereichsadministrator (`isAreaAdmin`, Löschregeln in `gateRules`); keine Kette führt zu „löschen“. |

### 3.4 Abteilungsebene

`Scope(perm)` wird zur **Vereinigung** über alle Rechte, die `perm` einschließen:

```
Scope(Person, tickets.view) = direkt(tickets.view) ∪ direkt(tickets.edit) ∪ direkt(tickets.resolve)
                              ∪ direkt(tickets.reopen) ∪ direkt(tickets.admin)
```

Jedes Glied bringt seine Abteilung mit. „Bearbeiten in A“ + „Lesen in B“ = Lesen in A und B.
„Bearbeiten überall“ = Lesen überall. Die Abteilung der Rolle (`requestScope`) begrenzt danach wie
heute.

### 3.5 Verbote

- **Verbot des Lesens an der Person schlägt jede Ableitung** – auch Bearbeiten und
  Bereichsadministrator. So steht es schon in `Denied` (`scope.go:79-86`), in `formsAny` und im
  bestätigten Ansichtsrechte-Entwurf (Frage 2 vom 08.12.2026). Folge: Wer „Tickets ansehen“
  verboten, aber „Tickets bearbeiten“ hat, kann Tickets nicht mehr öffnen – das Verbot gewinnt.
  Die Rechteverwaltung warnt dann (Teilpaket 3).
- **Verbot eines Tätigkeitsrechts nimmt das Lesen nicht**, solange es von woanders kommt.
- Wie heute: Ein Verbot gilt immer überall; ein Verbot eines Einzelrechts schlägt den
  Bereichsadministrator für genau dieses Recht.

### 3.6 Umsetzung im Code

- Neue Datei `internal/core/rbac/hierarchy.go`:
  - `var permImplies = map[string][]string{ "tickets.edit": {"tickets.view"}, … }` – eine
    lesbare Tabelle je Bereich, nur direkte Glieder.
  - `var permStandalone = map[string]string{ "lab.request": "Antrag, keine Lesestufe", … }` –
    jedes Recht ohne Kette mit **Begründung**.
  - Beim Start einmal die Hülle berechnen: `impliedBy[perm]` = alle Rechte, die `perm` direkt oder
    über mehrere Stufen einschließen (inkl. `<präfix>.admin` nach `AreaAdminKey`).
- `Scope` ruft für `perm` und jedes Recht aus `impliedBy[perm]` das heutige `add` auf; vorher
  einmal `if Denied(perm) → nichts`. Das ersetzt den Sonderweg für den Bereichsadministrator
  (`scope.go:67-72`) durch dieselbe Tabelle. `AreaAdminKey` erkennt zusätzlich die
  `_admin`-Unterrechte über die Tabelle, nicht über den Namen.
- `func Impliers(perm string) []string` für SQL (`p.key = ANY($1)`), damit die Empfängerlisten
  (2.1) dieselbe Regel nutzen.
- `func ImpliedVia(userID, roleKey, perm string) (direct bool, via []string)` für die Anzeige
  („durch Tickets bearbeiten“).
- Schalter `rights.hierarchy` in `app_settings` (`report` | `on` | `off`), im Zwischenspeicher
  mitgeladen. `report`: Prüfungen liefern das Alte, berechnen das Neue und schreiben je Person
  und Recht **einmal je Prozess** eine Zeile ins Server-Protokoll („Rechte-Hierarchie: würde neu
  erlauben“, Person, Recht, durch). Kein Knopf in der Oberfläche; nur Rückfall (Frage 12).

**Leistung.** `Scope` bleibt im Speicher. Statt einer werden bis zu etwa acht Kartenzugriffe
gemacht (Ketten sind kurz). Rollen-Ergebnisse lassen sich in `RefreshCache` vorab ausrechnen
(Rolle → Recht → Abteilungen, schon vereinigt); Einzelrechte bleiben live. Messung im Test:
`BenchmarkScope` vorher/nachher, Ziel unter 1 µs je Prüfung.

### 3.7 Wirkung an den Sonderstellen

| Stelle | Wirkung |
|---|---|
| Rechteverwaltung – Rollenmatrix | Abgeleitete Rechte als **ausgegrautes Häkchen** mit Hinweis „durch ‚Tickets bearbeiten‘“ (Abteilung dazu). Nicht gespeichert. Ein Klick darauf speichert das Recht ausdrücklich (z. B. mit anderer Abteilung). |
| Einzelrechte der Person | Spalte „von der Rolle“ unterscheidet „direkt“ und „abgeleitet durch …“; „Verbieten“ bleibt bei jedem Recht möglich. Beim Verbot eines Lesens, das abgeleitet wäre, ein Hinweis: „Die Person kann dann auch mit ‚Tickets bearbeiten‘ keine Tickets öffnen.“ |
| Entziehen in der Matrix | Hinweis, wenn das Recht abgeleitet bleibt: „Lesen bleibt durch ‚Bearbeiten‘ erhalten.“ |
| `mayGrant` / Weitergabe | geht über `Scope` – abgeleitete Rechte zählen (wie heute beim Bereichsadministrator, Frage 7). |
| Rolle kopieren | kopiert nur gespeicherte Zeilen; die Ableitung entsteht in der Kopie von selbst. |
| Migration | keine Datenänderung (Frage 8). |
| `hasPermHook` in Tests | Haken bekommt die Kette über einen Test-Helfer `withHierarchy(hook)`, sonst prüfen Tests das alte Verhalten. |
| Projekt, KVP (`viewRights`) | Über `Scope` sehen künftig `projects.edit` und `kvp.manage` mit; die Gate-Prüfung `perm_gate.go:907` wird damit für diese Personen erfüllt. Hebt die Festlegung von 0.82.3 auf – Frage 3. Beteiligte sehen weiter wie heute. |
| `directory.view` | wie heute (`canViewPartners`); die Bankdaten der Schnittstelle bleiben an `directory.edit` (Paket 6) – keine Änderung. |
| Bau-Sperre, Projektmodus | unverändert: Die Sperre wirkt nach dem Recht. Mitglieder ohne Fachrecht bekommen nichts dazu. Lücke 2.5 (7): `recordPermDecideFor` prüft künftig, ob das Recht **nur** über `.admin` kommt (`ImpliedVia`), und hebt dann die Abteilungsgrenze nicht auf. |
| Lesewege der Schnittstelle (Paket 6, `api_read_guard.go`) | `apiWorkViewPerms` schrumpft auf das Leserecht; das Ergebnis bleibt gleich. |
| Terminal, Leitstand, App, KI-Zugang | gehen über `Scope` und bekommen die Regel automatisch. `terminalFreePerms` (`terminal_free.go:22-30`) braucht seine Paare nicht mehr, bleibt aber als Obergrenze. |
| Empfängerlisten per SQL | nutzen `Impliers` – wer nur `ms.admin` hat, wird künftig als Freigebender benachrichtigt. Mehr Mails an Bereichsadministratoren (gewollt). |
| Zwischenspeicher | Rechte per SQL gesetzt greifen weiter erst nach `RefreshCache` – unverändert. |

### 3.8 Sicherheitsprüfung: Wer sieht danach mehr?

Gewollt mehr sehen Personen, deren Rolle ein Tätigkeitsrecht ohne das Leserecht desselben
Bereichs hat. Ungewollt wäre es bei:

| Fall | Einschätzung |
|---|---|
| Rolle `terminal` (Systembenutzer der Terminals) hat `inventory.book` (Migration 240), aber nicht `inventory.view` | sähe Lagerlisten und Bestände über Schnittstelle, Suche und Copilot, soweit das Terminal-Token diese Wege erreicht. **Frage 4.** |
| Rollen mit `lab.request` | ausgenommen (3.3). |
| Personen mit `projects.edit` ohne `projects.view` (bewusst seit 0.82.3?) | sähen alle Projekte ihrer Abteilung. **Frage 3.** |
| `kvp.manage` ohne `kvp.view` | sähe alle Vorschläge. **Frage 3.** |
| `import.execute`, `export.execute` ohne `read` | sähen die Verbindungen (Zugangsdaten bleiben verdeckt). Unkritisch. |
| `forms.print` ohne `forms.view` | sähen die Formularliste. Unkritisch. |
| Bildschirmschoner-Systembenutzer | bekommen heute gezielt nur Leserechte (`screensaver_profiles.go:31-32`); keine Tätigkeitsrechte, also keine Änderung. |
| Rolle viewer | hat nur Leserechte – keine Änderung. |

**Prüfabfrage vor dem Einspielen** (nur lesend, auf Testverbund und – durch den Anwender –
auf 10.10.0.202). Sie zeigt je Rolle und Person, welches Leserecht künftig dazukommt. Genau
ist erst der Bericht aus dem Modus `report` (Teilpaket 1), der die Tabelle aus dem Code nutzt;
diese Abfrage ist die Näherung über das Präfix:

```sql
-- Rollen: Tätigkeitsrecht eines Bereichs ohne dessen Leserecht
WITH ausnahme(k) AS (VALUES ('lab.request'), ('forms.slides'), ('services.terminal'),
       ('attendance.correct_own'), ('absences.request'), ('hmi.kiosk'), ('esppdh.values'),
       ('infrastructure.construction'), ('infrastructure.invest'), ('terminal.selectable'),
       ('terminal.test')),
     lesen AS (SELECT key, split_part(key, '.', 1) AS bereich FROM permissions
                WHERE key ~ '^[a-z_]+\.(view|read)$' AND key NOT LIKE 'bereich.%'
                  AND split_part(key, '.', 1) NOT IN ('app', 'mcp', 'calendar', 'statistics'))
SELECT r.key AS rolle,
       l.key AS neues_leserecht,
       string_agg(p.key || COALESCE(' @' || d.name, ''), ', ' ORDER BY p.key) AS durch,
       (SELECT count(*) FROM users u WHERE u.role::text = r.key AND u.active) AS aktive
  FROM roles r
  JOIN role_permissions rp ON rp.role_id = r.id
  JOIN permissions p ON p.id = rp.permission_id
  LEFT JOIN departments d ON d.id = rp.department_id
  JOIN lesen l ON l.bereich = split_part(p.key, '.', 1) AND l.key <> p.key
 WHERE p.key NOT IN (SELECT k FROM ausnahme)
   AND NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions px ON px.id = x.permission_id
                    WHERE x.role_id = r.id AND px.key = l.key AND x.department_id IS NULL)
 GROUP BY r.key, l.key
 ORDER BY r.key, l.key;

-- Personen: Verbote eines Leserechts bei gleichzeitigem Tätigkeitsrecht (Verbot gewinnt künftig sichtbar)
SELECT u.username, p.key AS verbotenes_leserecht
  FROM user_permissions up
  JOIN users u ON u.id = up.user_id
  JOIN permissions p ON p.id = up.permission_id
 WHERE NOT up.granted AND p.key ~ '\.(view|read)$'
 ORDER BY 1, 2;
```

Das Ergebnis gehört in den Merge-Text von Teilpaket 2 und vor dem Einspielen auf 10.10.0.202 in
die Rückfrage an den Anwender.

### 3.9 Tests und Wächter

- **Tabellentest der Regel** (`rbac`): Recht überall / nur A / nur B; edit in A ⇒ view in A, nicht
  in B; edit in A + view in B ⇒ beide; admin in A ⇒ view und edit in A; Verbot view + edit
  überall ⇒ kein view; Verbot edit + admin ⇒ view ja, edit nein; `notInAreaAdmin` bleibt;
  Ausnahmen aus 3.3 bleiben getrennt; Modus `off`/`report`/`on`.
- **Wächter „jede Berechtigung ist eingeordnet“** `TestPermHierarchyCoversAllPermissions`: liest
  alle Schlüssel aus den Migrationen (wie `TestMigrationsFrozen`) bzw. aus der Labor-Datenbank;
  jedes Recht steht als Glied in `permImplies`, als Spitze (`.admin`) oder in `permStandalone`
  mit Begründung. Ein neues Recht ohne Einordnung lässt den Test scheitern – AGENTS.md
  „Rechte mitpflegen“ bekommt dazu einen Satz.
- **Wächter „Ketten sind sauber“**: keine Schleifen, kein Glied in einen anderen Bereich (außer
  ausdrücklich erlaubten Einträgen), keine Kette endet bei einem Lösch- oder Sicherheitsrecht.
- **Wächter „keine Handarbeit mehr“** (`TestNoAdHocViewOrEdit`, Ratsche wie
  `TestColorLiteralsRatchet`): zählt Muster wie `hasPerm(r, "x.view") || hasPerm(r, "x.edit")`
  und `needs("x.view", "x.edit")`; die Zahl darf nur sinken, am Ende von Teilpaket 4 ist sie 0.
- **Integration**: Rolle nur `maintenance.complete` → Checklisten (Schnittstelle) 200,
  Kalender-Ebene da, Reiter „Vorgänge“ zeigt Wartungen; Rolle nur `tickets.edit` in A → Ticket in
  B bleibt 403; Verbot `tickets.view` + `tickets.edit` → 403; `system.network_admin` allein →
  Seite „Netzwerk“ öffnet; Empfängerliste mit nur `ms.admin`.
- **Leistung**: `BenchmarkScope`.

## 4. Risiken

| Risiko | Gegenmittel |
|---|---|
| Unbeabsichtigte Ausweitung (Terminal-Rolle mit `inventory.book`, Projekte, KVP) | Fragen 3 und 4; Ausnahmenliste 3.3; Modus `report` eine Version lang mit Bericht; Prüfabfrage 3.8. |
| Rollen, die „Bearbeiten ohne Lesen“ **bewusst** so haben | Bericht zeigt sie; wer es wirklich so will, setzt künftig ein **Verbot** des Leserechts an den Personen. Für Rollen gibt es kein Verbot – Frage 6b. |
| Verbot des Lesens sperrt plötzlich Bearbeiter aus (heute konnten sie wenigstens schreiben) | Prüfabfrage 3.8 (zweiter Teil); Hinweis in der Rechteverwaltung. |
| Anzeige und Wirklichkeit weichen ab | Matrix und Einzelrechte nutzen `ImpliedVia` – dieselbe Tabelle. |
| Neue Rechte werden nicht eingeordnet | Wächter `TestPermHierarchyCoversAllPermissions`. |
| Tests mit `hasPermHook` prüfen das Alte | Test-Helfer `withHierarchy`; Wächter, dass neue Rechte-Tests ihn nutzen (Stichprobe). |
| Mehr Benachrichtigungen an Bereichsadministratoren | gewollt; im Änderungsprotokoll nennen. |
| Rückwärtsverträglichkeit | keine Datenänderung; `rights.hierarchy = off` stellt das alte Verhalten her; ein Zurückspielen der Programmversion braucht nichts. |
| Zusammenspiel mit dem geplanten Paket „Ansichtsrechte mit Abteilungsebene“ | Reihenfolge (Frage 11): erst dieses Paket, dann wird dort `viewPerms` zu einem Aufruf von `Scope`. |

## 5. Teilpakete

Versionsnummern sind Platzhalter (nächste freie Korrekturversion beim Merge). Migrationen nur in
Teilpaket 5, Nummer ab **421/422** (420 ist von Paket 6 belegt; vor dem Bau gegen `origin/main`
prüfen).

| Nr. | Inhalt | Version | Aufwand | Risiko | Tests |
|---|---|---|---|---|---|
| 1 | **Regel und Bericht, ohne Verhaltensänderung:** `hierarchy.go` mit `permImplies`, `permStandalone`, Hülle, `Impliers`, `ImpliedVia`; Schalter `rights.hierarchy` mit Vorgabe `report`; Protokollzeile „würde neu erlauben“; Wächter Einordnung und Ketten; Benchmark. Handbuch: noch nichts für Anwender; Änderungsprotokoll ein Satz unter „Geändert“ (Vorbereitung). | 0.82.280 | M (1–2 Tage) | niedrig | Tabellentest, Wächter, Benchmark |
| 2 | **Umschalten:** Vorgabe `on`; `Scope` vereinigt; Sonderweg Bereichsadministrator in die Tabelle; `_admin`-Unterrechte als Spitze; SQL-Empfängerlisten über `Impliers`; Lücke Investitionen (2.5 (7)); Handbuch „Administration“ (Abschnitt „Was schließt was ein“ mit Tabelle, „So geht's: Jemand soll nur bearbeiten, aber nicht alles sehen“ = Verbot); Änderungsprotokoll `### Sicherheit`. Vorher Bericht aus Testverbund und 202 (lesend). | 0.82.281 | M | **mittel** | Integration aus 3.9, voller Lauf |
| 3 | **Rechteverwaltung zeigt es:** Matrix mit ausgegrauten abgeleiteten Häkchen und Hinweis, Einzelrechte mit „abgeleitet durch …“, Hinweise beim Entziehen und Verbieten; beide Rahmen, Fiori/Fluent, hell/dunkel, 320–1366 px; Handbuch-Skizze der Matrix. | 0.82.282 | M | niedrig | Vorlagen-Test, Browserprüfung |
| 4 | **Aufräumen:** alle Handarbeiten aus 2.3 auf ein Recht zurückführen (`needs(...)` mit nur noch dem Leserecht, `canViewInfra`, `canViewPartners`, `canViewIT`, `canLegalView`, `planner`, `calendar_board`, `record_links`, `categories`, `downtime_list`, `formsAny/All/Has`, `palette`, `apiWorkViewPerms`, `gateAltPerms`-Einträge certs/snmp/readings/audit/review); Phantom `system.admin` entfernen (`handler.go`, `user_permissions.go`, `sso_holders.go`); Ratsche auf 0. Verhalten gleich. | 0.82.283 | M | niedrig–mittel | Ratsche, bestehende Tests grün |
| 5 | **Optional, nur auf Wunsch:** fehlende Bereichsadministratoren (Frage 10d) und/oder heikle Rechte aus dem Bereichsadministrator herausnehmen (Frage 10c) – mit Migration 421/422, die heutigen Inhabern das Herausgenommene **ausdrücklich** gibt (niemand verliert etwas). | 0.82.284 | S–M | mittel | Migration zweimal gegen echte DB, Rechte-Test |

Teilpaket 1 und 2 können auf Wunsch in einer Version zusammen gehen (Frage 9).

## 6. Entscheidungsfragen

Antwort je Frage mit „Ja“, „Nein“ oder „Passt“ genügt; die Empfehlung steht dabei.

1. **Grundregel:** Jedes Tätigkeitsrecht eines Bereichs (bearbeiten, anlegen, abschließen,
   erledigen, zurückholen, freigeben, buchen, ausgeben, kalibrieren, drucken, ausführen …)
   schließt das Lesen desselben Bereichs in derselben Abteilung ein (Tabelle 3.2).
   **Empfehlung: Ja.**
2. **Seitwärts bleibt getrennt:** Abschließen schließt Bearbeiten nicht ein und umgekehrt;
   Bereiche schließen sich gegenseitig nichts ein. **Empfehlung: Ja.**
3. **Projekte und KVP:** „Projekte bearbeiten“ schließt „Projekte ansehen“ ein, „KVP steuern“
   schließt „KVP ansehen“ ein. Das hebt die Festlegung von 0.82.3 („bearbeiten schließt ansehen
   nicht ein“) auf; heute kann so jemand ohne Ansichtsrecht ohnehin nichts an fremden Projekten
   tun (`perm_gate.go:907`). **Empfehlung: Ja.**
4. **Lager und Terminal:** „Material buchen“ (`inventory.book`) schließt „Lager ansehen“ ein –
   auch für die Rolle `terminal`. **Empfehlung: Ja für Personen; für die Rolle `terminal` vorher
   den Bericht ansehen und, falls ungewollt, dort `inventory.view` per Verbot an den
   Terminal-Benutzern sperren** (Rollen haben kein Verbot, siehe 6b).
5. **Ausnahmen** aus 3.3 (Antrag im Labor, App, KI-Zugang, VPN, Geräte-Kennzeichen,
   Sensorwerte, Eigenes, Projektmodus-Sonderrechte, Bereichs-Anzeige, Verwaltung ohne
   Sammelrecht, Löschen, `services.terminal`, `forms.slides`) bleiben getrennt.
   **Empfehlung: Passt.**
6. **Verbote:**
   a. Ein Verbot des Lesens an der Person geht jeder Ableitung vor, auch dem Bearbeiten und dem
      Bereichsadministrator. **Empfehlung: Ja.**
   b. Für Rollen gibt es weiter **kein** Verbot; wer „Bearbeiten ohne Lesen“ für eine ganze Rolle
      braucht, nimmt Einzelverbote an den Personen. **Empfehlung: Ja** (Rollen-Verbote wären ein
      eigenes Paket).
7. **Weitergabe:** Ein abgeleitetes Recht darf man weitergeben (wer „Tickets bearbeiten“ hat,
   darf „Tickets ansehen“ vergeben) – wie heute beim Bereichsadministrator.
   **Empfehlung: Ja.**
8. **Nur Prüflogik, keine Datenübernahme:** Die Ableitung wird beim Prüfen berechnet, nicht in
   `role_permissions` geschrieben. Vorteil: Entziehen von „Bearbeiten“ nimmt das abgeleitete
   Lesen sauber mit, kein Datenmüll, Rückfall per Schalter. Nachteil: Wer direkt in die Datenbank
   schaut, sieht die Ableitung nicht (die Oberfläche zeigt sie). **Empfehlung: Ja.**
9. **Einführung in zwei Schritten:** erst eine Version „nur melden“ (Protokoll und Bericht vom
   Testverbund, 202 lesend), dann umschalten. **Empfehlung: Ja** (Alternative: beides in einer
   Version, wenn der Bericht der Prüfabfrage 3.8 vor dem Bau unauffällig ist).
10. **Bereichsadministrator:**
    a. Die Unter-Administratoren der Verwaltung schließen ihr Grundrecht ein
       (`system.network_admin` ⇒ `system.network`, ebenso Zertifikate, SNMP,
       Datei-Spiegelung). **Empfehlung: Ja.**
    b. Es gibt **kein** Sammelrecht `system.admin` für die ganze Verwaltung; die drei
       toten Abfragen darauf werden entfernt. **Empfehlung: Ja.**
    c. Heikle Rechte bleiben im Bereichsadministrator wie heute (`directory.credentials`,
       `inventory.storno`, `infrastructure.construction`/`.invest`, `mcp.write`) – **außer**
       `mcp.read_external` (Daten gehen an den KI-Anbieter): herausnehmen, heutige Inhaber von
       `mcp.admin` bekommen es per Migration ausdrücklich (niemand verliert etwas).
       **Empfehlung: Ja** (Teilpaket 5).
    d. Fehlende Bereichsadministratoren (Anwesenheit, HMI, Import, Export, VPN, Drucker,
       Bildschirmschoner) **jetzt nicht** anlegen, erst bei Bedarf. **Empfehlung: Ja.**
11. **Reihenfolge:** Dieses Paket vor dem bestätigten Paket „Ansichtsrechte mit
    Abteilungsebene“; dessen Teilpaket 1 nutzt dann die gemeinsame Regel statt einer eigenen
    Liste. **Empfehlung: Ja.**
12. **Rückfall:** Einstellung `rights.hierarchy` (an / nur melden / aus) nur in der Datenbank,
    ohne Knopf, bis zur nächsten Nebenversion. **Empfehlung: Ja.**
13. **Anzeige:** In Rollenmatrix und Einzelrechten erscheinen abgeleitete Rechte ausgegraut mit
    „durch ‚…‘“ (Teilpaket 3). **Empfehlung: Ja.**

## 6a. Antworten des Anwenders (19.12.2026) und Zusatz Administrator

Alle 13 Fragen mit „Passt“ bestätigt (Empfehlungen gelten). Dazu ein Zusatz:

**Administrator mit Stammabteilung (Wortlaut des Anwenders):** „Der Administrator hat alle Rechte,
gehört aber primär einer Abteilung an. Für ihn gilt: er sieht seine Abteilung. Für den Aufruf einer
anderen Abteilung ist eine erneute Passwortabfrage erforderlich.“

Folgerung für den Entwurf (noch zu bestätigen, Fragen A–D unten):

- Rechte bleiben „überall“; neu ist die **Sicht**: Ein Administrator bekommt standardmäßig nur die
  Datensätze seiner Stammabteilung samt Unterabteilungen (wie eine Rolle mit Abteilungsgrenze).
- Der Wechsel in eine andere Abteilung (Filter, Aufruf eines fremden Datensatzes) verlangt eine
  **frische Kennwort-Bestätigung** (Muster `sso_reauth.go`, Sitzung höchstens 10 Minuten alt); danach gilt
  die fremde Abteilung für eine begrenzte Zeit in dieser Sitzung.
- Karte, PIN und SSO ersetzen das Kennwort nicht.
- Gilt für die Rolle `admin` mit gesetzter Stammabteilung; ohne Stammabteilung wie bisher alles.

Antworten (19.12.2026): A, B, C "Passt" (Empfehlungen gelten); D: "gleich" - der Zusatz wird im selben Paket mitgebaut, nicht danach.

Früher offene Fragen:

- **A:** Nur Rolle `admin` oder alle Personen mit „überall“-Rechten? Empfehlung: nur `admin`.
- **B:** Wie lange gilt die Freigabe einer fremden Abteilung nach der Kennwortabfrage?
  Empfehlung: 15 Minuten, je Abteilung, danach erneut.
- **C:** Systemweite Seiten ohne Abteilung (Einstellungen, Rechte, Benutzer, Netzwerk) bleiben ohne Abfrage?
  Empfehlung: ja; die Abfrage gilt nur für Datensätze und Listen einer anderen Abteilung.
- **D:** Eigenes Teilpaket nach dem Kern der Rechte-Hierarchie, weil es die Sichtregel (`deptScopeFor`)
  und eine Kennwort-Abfrage in beiden Rahmen berührt. Empfehlung: ja.

## 6b. Entscheidung zur Abteilungssicht des Administrators (19.12.2026)

Prüfbefund W3: Die Stammabteilung wirkt bisher nur als Sichthilfe (Detailseiten und Listen der Oberfläche).
Entscheidung des Anwenders („Deine Empfehlungen passen“): Sie wird eine **echte Sicherheitsgrenze** in einem
eigenen Folgepaket nach dem Merge der Rechte-Hierarchie: Schnittstelle `/api/v1` und Sitzungs-Cookie, KI-Zugang
(`/mcp`), Schreibwege (POST/PUT/DELETE), Lager und Messmittel (`stockPermAll`, `actorIsAdmin`), Listen-Filter auf
fremde Abteilungen mit Abfrage, und Schutz der eigenen Stammabteilung (Ändern nur mit Kennwort-Abfrage).
Umfang rund 1,5 bis 2 Tage.

## 7. Handbuch, Änderungsprotokoll, AGENTS.md

- Handbuch, Kapitel „Administration“: Abschnitt „Was schließt was ein“ mit kurzer Tabelle
  (Bearbeiten → Lesen, Bereichsadministrator → alles, Verbot geht vor) und „So geht's: Jemand
  soll bearbeiten, aber nicht alles sehen“. Der automatisch erzeugte Rechte-Abschnitt
  (`internal/web/help.go`) zeigt je Recht „schließt ein: …“ aus derselben Tabelle.
- Änderungsprotokoll je Teilpaket; Teilpaket 2 unter `### Sicherheit`.
- AGENTS.md, „Rechte mitpflegen“: „Jedes neue Recht wird in `internal/core/rbac/hierarchy.go`
  eingeordnet (Kette oder Einzelrecht mit Begründung); Lesen prüft nur das Leserecht, nie
  ‚Lesen oder Bearbeiten‘ von Hand.“
