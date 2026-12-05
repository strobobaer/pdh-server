# Baum und Detail – Paket 3 Verwaltung: Implementation Plan

> **Für agentische Worker:** PFLICHT-SKILL: superpowers:subagent-driven-development (empfohlen)
> oder superpowers:executing-plans, um diesen Plan Aufgabe für Aufgabe umzusetzen. Schritte
> haben Kästchen (`- [ ]`) zum Abhaken.

- **Entwurf:** `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`
  (Abschnitte 3.1, 3.3, 4, 6, 7, 8 Paket 3, 10 Entscheidungen A–E)
- **Vorgänger:** `docs/superpowers/plans/2026-12-01-baum-detail-paket1.md` (Rahmen-Feld,
  `ribbonItem.Why`, Suche im Band), `docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md`
  (neutraler Baum `tree_frame.go`, zweiter Anbieter)
- **Arbeitsordner und Branch:** `D:/pdh-verwaltung`, `feature/baum-detail-verwaltung`
  (Stand: `main` mit 0.82.110, Migration 253)
- **Version:** 0.82.113 (vorläufig – beim Merge die nächste freie Korrekturversion nehmen)
- **Migration:** keine. Falls doch eine nötig wird: 256 (vorläufig).
- **Vor dem Bau main einarbeiten:** Vor diesem Paket werden 0.82.111 (Migration 254) und
  0.82.112 (Migration 255) gemergt. **0.82.112 ändert die Seite „Netzwerk“ (Haken „innerhalb“
  je Netz) und alle Anmeldewege.** Deshalb vor Aufgabe B1: `git fetch origin main`,
  `git merge origin/main`, danach die Tabelle „Einstellgruppen“ unten gegen `nav.go`,
  `server_config.go` und `core_settings.gohtml` von main abgleichen (neue Reiter, neue Karten,
  neue Navigationseinträge im Bereich „verwaltung“ ergänzen; sonst schlägt
  `TestSettingsTreeCoversAdminArea` fehl).

**Goal:** Im neuen Rahmen zeigen alle Einstellseiten des Bereichs „Verwaltung“ links einen
Einstellbaum (Gruppen → Einstellseiten), in der Mitte das Formular, im Menüband Speichern und
Verwerfen. Core- und Server-Einstellungen verlieren ihre Kachel- und Reiterleisten.
Der klassische Rahmen bleibt Byte für Byte gleich.

**Architecture:** Dritter Anbieter des gemeinsamen Baums: `BaseData.Settings *settingsFrame`
neben `Work` und `Stock`. Der Baum hat keine Datenbank-Hierarchie, sondern eine feste Liste in
Go (`settingsGroups`). Er wird **zentral in `baseData`** angehängt, sobald die Adresse zu einem
Blatt passt – die Handler der rund 30 Einstellseiten bleiben unberührt. Core-Einstellungen
zeigen per `?abschnitt=` nur noch eine Karte, Server-Einstellungen zeigen ihren Reiter `?tab=`
ohne Reiterleiste.

**Tech Stack:** Go 1.x, chi, pgx v5, `html/template`, htmx, reines JavaScript
(`web/static/ui/`), PostgreSQL (nur Integrationstests).

**Spec:** Entwurf Abschnitt 3.1 Zeile „Core- und Server-Einstellungen, Verwaltung |
Einstellgruppen | Einstellseiten; Mitte = Formular. Keine Kacheln mehr.“, 6.1 „Speichern,
Verwerfen, Rückgängig, Exportieren“, 6.2 „ausgegraut statt versteckt, Seiten ohne Sicht
unsichtbar“, 6.3 Suche, 4 „keine zweite `<h1>`“.

**Global Constraints:**
- Klassischer Rahmen unverändert: jede Vorlagenänderung als Zweig `{{if .NewFrame}}` bzw.
  `{{if not .NewFrame}}`, so gesetzt, dass bei `NewFrame=false` dieselben Bytes entstehen
  (Golden-Test aus B1). `TestClassicTopbarUnchanged`, `TestClassicWorkContentUnchanged`,
  `TestClassicStockContentUnchanged` bleiben grün.
- Kein neues Recht. Jede Taste und jedes Blatt nutzt die Prüfung, die die Seite heute schon hat.
- Texte aus Go über `tr(b.Lang, "…")`; neue Texte in `web/i18n/{en,mk,ro,tr}.json` **nur
  anhängen** (vor der schließenden Klammer, keine vorhandene Zeile ändern).
- Keine festen Farben (`TestColorLiteralsRatchet`), keine Vorlagen-Syntax in `web/static/ui/`
  (`TestUIFilesNoTemplateSyntax`), Stil nur in `web/static/ui/worktree.css` bzw. `frame.css`.
- Tests in Git Bash mit Labor-Datenbank (`PDH_TEST_DSN`); Integrationstests mit
  `-tags integration`. Jede Aufgabe endet mit einem lokalen Commit auf Deutsch.

**Review Focus (je mit Test in der zuständigen Aufgabe):**
1. Klassischer Rahmen Byte für Byte gleich – `TestClassicAdminContentUnchanged` (B1, in jeder
   Aufgabe erneut).
2. Ein Blatt ist nur sichtbar, wenn die Seite dahinter für die Person aufgeht –
   `TestSettingsTreeRights` (B3), `TestSettingsTreeRightsIntegration` (B4).
3. Nach dem Speichern bleibt der gewählte Abschnitt offen, ohne fremde Ziele –
   `TestCoreSettingsBackKeepsSection`, `TestCoreRedirectsKeepSection` (B6).
4. Speichern im Menüband sendet genau das Formular des Abschnitts, sonst grau mit Grund –
   `TestSettingsBandSave`, `TestRibbonActionsSettings` (B8).
5. Vorgangs- und Lagerbaum unverändert – vorhandene Tests in `work_tree_test.go`,
   `stock_tree_test.go`, dazu `TestAssembleTreeNoCountsDefault` (B2).

---

## Schnitt: 3a vollständig, 3b als Gliederung

Alles in einem Plan wären rund 15 Aufgaben. Deshalb:

- **3a (dieser Plan, Aufgaben B1–B10):** Einstellbaum für Core- und Server-Einstellungen und
  alle übrigen Einstellseiten des Bereichs „Verwaltung“ – ohne Benutzer, Abteilungen,
  Organigramm und Rollen.
- **3b (Gliederung am Ende, Aufgaben C1–C5):** Abteilungsbaum mit Personen für Benutzer und
  Abteilungen & Gruppen, Rollen & Rechte im selben Aufbau, Organigramm als Ansicht. Eigener
  Plan nach 3a, weil dort die Rangfolge (`outranksRole`, `mayManageAccount`) und die
  Abteilungsebene der Rechte mitspielen.

## Architektur (geprüft am Code, Stand 0.82.110)

1. **Rahmen.** `web/templates/frame.gohtml` Zeile 35 setzt um `{{with .SideTree}}` die Hülle
   `div.wt[data-wt-kind][data-wt-view]` mit Baum (`widgets/work_tree.gohtml`, `work-tree`),
   Griff und `wt-main`; Zeilen 11 und 61 laden `worktree.css` und `pdh-tree.js` nur mit Baum.
   `BaseData.SideTree()` (`internal/web/handler.go` Zeilen 169–177) kennt heute `Work` und
   `Stock`. **Erweiterung:** dritter Zweig `Settings`. `frame.gohtml` selbst bleibt gleich.
2. **Baum-Kern.** `assembleTree(treeAssembleInput)` in `internal/web/tree_frame.go` braucht
   nur flache Knoten (`treeFlat`) und Blätter je Knoten – das passt für eine feste Liste ohne
   Datenbank: Gruppen = Knoten ohne Eltern, Einstellseiten = Blätter. **Erweiterungen am
   Baustein (B2), weil der Baum keine Datenbank-Hierarchie hat:**
   - Zahlen ausblenden (`treeAssembleInput.NoCounts`, `treeNode.NoCount`, `treeView.NoCounts`):
     „5“ neben „Netzwerk & Fernzugang“ sagt nichts.
   - Symbol je Blatt (`treeLeaf.Icon`): Vorgänge und Teile haben keines, Einstellseiten schon.
   - Filter nur im Baum (`treeView.FilterLocal` → `data-wt-filter="local"`): Enter schickt
     nichts ab, weil die Einstellseiten das Feld `q` nicht kennen. Heute gibt es das nur mit
     `FilterNodes` (Knotennamen, `pdh-tree.js` Zeilen 165 und 209).
   - Knoten-Kennungen und Blatt-Kennungen sind feste Schlüssel (`g:…`, `core:…`, `srv:…`,
     `nav:…`) statt UUIDs; der Kern prüft keine Form, das reicht.
3. **Anbindung.** Paket 1 und 2 hängen ihren Baum im Handler an (`attachWorkTree`,
   `attachStockTree`, dort am Ende `b.Ribbon = ribbonFor(b)`). Für die Einstellseiten wäre das
   in rund 30 Handlern nötig. **Meine Festlegung:** `baseData` (`handler.go` Zeilen 1738–1746)
   ruft im Block `if b.NewFrame` **vor** `b.Ribbon = ribbonFor(&b)` die neue Funktion
   `h.attachSettingsTree(r, &b)`. Sie wählt das Blatt nur aus Pfad und Abfrage
   (`settingsLeafFor`). Kein Handler ändert sich; das Band wird nur einmal gebaut.
4. **Menüband.** `pageActions(b)` (`page_actions.go` Zeilen 18–144) verzweigt auf `Work`,
   `Stock`, dann `switch b.Page`. **Erweiterung:** Der heutige `switch`-Teil wird zur Funktion
   `pageActionsByPage(b)`; `pageActions` hängt bei `b.Settings != nil` vorn die Gruppe
   „Abschnitt“ an (`settingsBandGroups`). So bleiben Seiten mit eigenen Tasten
   (`ui-layout`, `leitstand`) unverändert. Aktionen stehen in `ribbonActions` (`ribbon.go`
   Zeilen 48–58) und als `'name': function` in `web/static/ui/pdh-frame.js`.
5. **Core-Einstellungen.** `CoreSettingsPage` (`core_settings.go` Zeilen 152–261) rendert eine
   lange Seite (`web/templates/core_settings.gohtml`, 16 Karten, dazu oben die Kachel-Karte
   „Verwaltung“ Zeilen 10–26 und die `<h1>` Zeile 4). Im neuen Rahmen: keine Kachel-Karte,
   keine `<h1>`, mit `?abschnitt=<schlüssel>` nur die gewählte Karte; ohne Abschnitt alle
   Karten untereinander (dann funktionieren alte Anker wie `#defaults` weiter).
6. **Server-Einstellungen.** `ServerConfigPage` (`server_config.go`) wählt den Reiter über
   `?tab=`; `server_config.gohtml` Zeilen 57–68 sind die Reiterleiste, Zeilen 30–41 Zurück-Knopf,
   `<h1>` und „Server neu starten“. Im neuen Rahmen: keine Reiterleiste, keine `<h1>`, kein
   Zurück-Knopf; „Server neu starten“ und „Protokoll ansehen“ wandern ins Menüband.
7. **Seitenvorlagen-Register.** Es entstehen keine neuen Routen. `pageTemplateOf`
   (`page_templates.go`) behält `core`, `serverconfig` usw. als `tplEinst`;
   `TestEveryPageExactlyOneTemplate` und `TestDetailPrintRoutesRegistered` bleiben unverändert
   grün. Die Abschnitte `?abschnitt=` sind Zustände derselben Seite, keine eigenen Seiten.

## Einstellgruppen (Vorschlag – siehe offene Frage 1)

Schlüssel der Blätter: `core:<abschnitt>` = Karte der Core-Einstellungen, `srv:<tab>` = Reiter
der Server-Einstellungen, `nav:<navKey>` = eigene Seite aus `nav.go`, `page:<name>` = eigene
Seite ohne Navigationseintrag (Zertifikate, Microsoft 365: Organisation, Grafana,
Netzlaufwerke, Feldsätze). „Recht“ = was die Seite
heute verlangt; das Blatt ist genau dann sichtbar.

| Gruppe | Seite | Adresse heute | Recht (heute) |
|---|---|---|---|
| **Allgemein** | Standards für alle | `/core/settings#defaults` → `?abschnitt=vorgaben` | `system.manage_roles` + `permDefaults` |
| | Standard-Fälligkeiten | `/core/settings` → `?abschnitt=faelligkeiten` | `system.manage_roles` |
| | Verantwortliche aus der Infrastruktur | → `?abschnitt=verantwortliche` | `system.manage_roles` |
| | Abschluss-Assistent | → `?abschnitt=abschluss` | `system.manage_roles` |
| | Easy-Mode | → `?abschnitt=easy` | `system.manage_roles` |
| | Erscheinungsbild | `/admin/server-config?tab=branding` | `canServerConfig` (Rolle admin + `system.server_config`) |
| **Anmeldung & Sicherheit** | Automatisch abmelden | `/core/settings#autologout` → `?abschnitt=abmelden` | `system.manage_roles` |
| | Kennwortregeln | `?tab=passwords` | `canServerConfig` |
| | Schlüssel | `?tab=security` | `canServerConfig` |
| | Zertifikate (Nextcloud) | `/core/settings/pki` | `canPKI` |
| | KI-Zugang (MCP) | `/mcp-zugang` | `mcp.use` oder `mcp.admin` |
| | KI-Vorschläge | `/ki-vorschlaege` | `mcp.use`, `mcp.admin`, `fieldsets.manage` oder `sync.edit` |
| **Server** | Server | `?tab=server` | `canServerConfig` |
| | Datenbank | `?tab=database` | `canServerConfig` |
| | Protokoll | `?tab=logging` | `canServerConfig` |
| | Ausfallschutz | `?tab=dr` | `canServerConfig` |
| **Mail & Benachrichtigungen** | E-Mail | `?tab=mail` | `canServerConfig` |
| | Push aufs Handy | `/core/settings#push` → `?abschnitt=push` | `system.manage_roles` |
| **Netzwerk & Fernzugang** | Netzwerk | `/admin/network` | `system.network` |
| | VPN | `?tab=vpn` | `canServerConfig` |
| | Cloudflare-Tunnel | `?tab=cloudflare` | `canServerConfig` |
| | UniFi | `?tab=unifi` | `canServerConfig` + `system.unifi` |
| | Omada | `?tab=omada` | `canServerConfig` + `system.omada` |
| | SNMP | `?tab=snmp` | `canServerConfig` + `system.snmp` (Bedingung von `SNMP.Can` in `snmp_web.go` übernehmen) |
| **Anbindungen** | Microsoft 365 | `?tab=microsoft` | `canServerConfig` |
| | Microsoft 365: Organisation | `/core/settings/microsoft` | `system.manage_roles` |
| | Nextcloud | `?tab=nextcloud` | `canServerConfig` |
| | Copilot (KI) | `?tab=copilot` | `canServerConfig` |
| | Übersetzung | `?tab=translate` | `canServerConfig` |
| | Grafana & Statistik | `/core/settings/grafana` | `system.manage_roles` |
| | Netzlaufwerke | `/core/settings/drives` | `system.manage_roles` |
| | ESPPDH | `?tab=esppdh` | `canServerConfig` |
| | Dienste verwalten | `/admin/dienste` | `CanServicesAdmin` |
| **Updates & Sicherung** | PDH-Updates | → `?abschnitt=updates` (Karten „GitHub-Updates“ und „Automatische Update-Prüfung“) | `system.manage_roles` |
| | Betriebssystem | → `?abschnitt=betriebssystem` | `system.manage_roles` (Karte nur mit `.OS`) |
| | Nextcloud-Updates | → `?abschnitt=nextcloud` | `system.manage_roles` (Karte nur mit `.NC`) |
| | Update-Agent & Sicherungsordner | `?tab=system` | `canServerConfig` |
| | Datensicherung | `/admin/backup` | `system.backup` |
| | Bereinigung | `/admin/cleanup` | `system.cleanup` |
| **Betrieb & Geräte** | Rüstzeiten | `/core/settings#setup` → `?abschnitt=ruestzeiten` | `system.manage_roles` + `setup.edit` |
| | Stillstände | `#downtime` → `?abschnitt=stillstaende` | `system.manage_roles` + `downtime.edit` |
| | Anlagenterminal | `#terminal-idle` → `?abschnitt=terminal` | `system.manage_roles` + `system.manage_users` |
| | Leitstand: Wer führt aus? | → `?abschnitt=leitstand` | `system.manage_roles` |
| | Störungen (Abläufe) | `?tab=faults` | `canServerConfig` |
| | Leitstände | `/leitstaende` | `CanManageLeitstand` |
| | Infobildschirm | `/terminal-slides` | `permTerminalSlides` |
| | Kiosk-Terminals | `/core/settings/kiosk-terminals` | `canManageKiosk` |
| | App-Geräte | `/app/devices` | `app.admin` |
| | Drucker | `/admin/printers` | `printers.manage` |
| **Stammdaten & Gestaltung** | Kostenstellen | `/core/costcenters` | `costcenters.manage` oder `system.manage_roles` |
| | Kategorien | `/categories` | lesen ohne Recht, schreiben `categories.manage` |
| | Feldsätze | `/core/fieldsets` | `canManageFieldSets` |
| | Symbole | `/admin/icons` | `system.manage_roles` |
| | Gestaltung | `/admin/gestaltung` | `system.ui_defaults` |
| | Seitenaufbau | `/admin/gestaltung/seitenaufbau` | `system.ui_defaults` |

Nicht im Baum (Festlegung): Quellcode (`/code/`, öffnet ein neues Fenster) wird eine Taste im
Menüband der Core-Einstellungen (nur Rolle admin, wie heute `CanCode`). Die Kacheln
„Benutzerverwaltung“, „Rollen & Rechte“, „Organigramm“ (3b), „Adressbuch“ (`/directory`,
Bereich Kontakte) und „Beschaffung & Einkauf“ (`/procurement`, Bereich Material) bleiben über
die Bänder ihrer Bereiche erreichbar.

## Rechte

Der Entwurf sagt „kein neues Recht“ – **bestätigt.** Jedes Blatt und jede Taste nutzt die
Prüfung der Seite bzw. des Speicherwegs.

| Stelle | heute | neu | Aussperren? |
|---|---|---|---|
| Blatt im Einstellbaum | – | sichtbar genau mit dem Recht der Seite (Tabelle oben) | nein |
| `/core/settings?abschnitt=…` | `canManageRoles`, Karte zusätzlich mit eigenem Recht | unverändert; unbekannter oder nicht freigegebener Abschnitt = alle Karten | nein |
| Speichern/Verwerfen im Band | – | nur Formular senden bzw. zurücksetzen; der Speicherweg prüft wie heute | nein |
| „Server neu starten“ im Band | Knopf mit `CanRestart`, Route prüft | gleiche Bedingung, gleiche Route | nein |
| Verweis „Startseite-Vorgaben“ (`areaSettings`) | `permDefaults` | `permDefaults` **und** `CanManageRoles` (sonst Sackgasse, Befund R1) | nein – heute endet er in einer Weiterleitung auf `/` |
| Strg+K findet Einstellseiten | – | nur sichtbare Blätter | nein |

**Befunde im Bestand (eigener Punkt, nicht in diesem Paket behoben):**
- **R1 Sackgasse „Startseite-Vorgaben“:** `areaSettings` (`ribbon.go` Zeile 241) zeigt den
  Verweis `/core/settings#defaults` schon mit `permDefaults`, `CoreSettingsPage` verlangt aber
  `system.manage_roles` und leitet sonst auf `/` um. Ebenso sehen Personen mit nur
  `setup.edit`, `downtime.edit` oder `system.manage_users` ihre Karten nie. B8 blendet nur den
  toten Verweis aus; ob die Seite für diese Rechte aufgehen soll, ist offene Frage 5.
- **R2 Verwaltung ohne Abteilungsebene:** `canManageUsers` und `canManageRoles` nutzen
  `HasPermissionForUser` – das Recht in irgendeiner Abteilung genügt. Wer
  `system.manage_users` nur in Abteilung A hat, verwaltet Abteilungen, Gruppen und Konten aller
  Abteilungen (begrenzt nur durch die Rangfolge). Gehört zu 3b, Frage an den Anwender dort.
- **R3 Server-Einstellungen nur Rolle admin:** `CanServerConfig` verlangt zusätzlich die Rolle
  `admin` (`handler.go` Zeile 1718). So gewollt (Geheimnisse), nur zur Kenntnis.
- **R4 Kategorien:** `/categories` und der Filter lesen ohne Recht (Eintrag `always`), Schreiben
  verlangt `categories.manage`. So gewollt; im Baum für alle sichtbar.
- **R5 nicht abschließend geprüft:** `UserSaveWeb`, `AvatarUploadWeb`, `TerminalPINWeb`,
  `UserTerminalPINWeb`, `UserQualificationDeleteWeb`, `TerminalPairCodeWeb`,
  `TerminalDeviceRevoke/Delete` prüfen nicht im Kopf des Handlers, sondern tiefer
  (`userAccess`, `mayManageAccount`). In 3b vor dem Bau einzeln lesen.

## Befunde und Risiken

- **Golden-Tests zuerst.** Die Goldens entstehen in B1 aus dem **unveränderten** Stand. Wer sie
  später neu schreibt, muss den Unterschied im Commit begründen.
- **Zentrales Anhängen.** Seiten, die nach einem POST direkt rendern (Adresse = POST-Route,
  z. B. `/admin/server-config/save`), treffen über das längste passende Pfad-Präfix trotzdem
  ihr Blatt. `?embed=1` bekommt nie einen Baum.
- **Andere Bereichszuordnung.** Verschiebt die Firma einen Eintrag (z. B. „Datensicherung“) in
  einen anderen Bereich (`nav_assignment.go`), bleibt er im Einstellbaum (Festlegung: der Baum
  ist eine Einstell-Übersicht, unabhängig vom Bereich).
- **`<h1>` auf den übrigen Einstellseiten.** In 3a verlieren nur Core- und
  Server-Einstellungen ihre `<h1>`. Die übrigen 20 Seiten behalten sie bis Paket 5
  („übrige Bereiche“); die Liste steht in der Übergabe (B10).
- **Nach dem Speichern.** Rund 32 Weiterleitungen führen heute auf `/core/settings…` (Dateien
  `core_settings.go` 16, `setup_catalog.go` 3, `terminal_settings.go` 2, `user_defaults.go` 2,
  je 1 in `completion.go`, `easy_mode.go`, `global_dashboard_actor.go`, `handler.go`,
  `maint_lock.go`, `maint_window.go`, `nextcloud_updates.go`, `os_updates.go`, `push.go`).
  Ohne B6 springt die Mitte nach jedem Speichern auf „alle Karten“.

## Abhängigkeiten

```
B1 ─┬─ B2 ── B3 ── B4 ─┬─ B5 ── B6
    │                  ├─ B7
    │                  └─ B8 (braucht B5 und B7)
    └──────────────────────────── B9 (Handbuch-Skizze, nach B4) ── B10
```

---

## Aufgaben 3a

### B1 – Wächter „klassisch unverändert“ für Core- und Server-Einstellungen

**Files:**
- Create: `internal/web/admin_classic_test.go`
- Create: `internal/web/testdata/classic_admin_core_settings.golden`,
  `internal/web/testdata/classic_admin_server_config.golden`

**Interfaces:**
- Consumes: `loadTestTemplates(t)`, `classicCase`, `classicVendorRe`, `firstDiff` (alle aus
  `stock_classic_test.go`/`work_classic_test.go`), `CoreSettingsPageData`, `ServerConfigData`.
- Produces: `func classicAdminCases(t *testing.T) map[string][]classicCase`,
  `func TestClassicAdminContentUnchanged(t *testing.T)`.

- [ ] **Test schreiben** nach dem Muster von `TestClassicStockContentUnchanged`
  (`stock_classic_test.go` Zeilen 116–155), Golden-Datei `testdata/classic_admin_<vorlage>.golden`,
  neu schreiben nur mit `PDH_GOLDEN_UPDATE=1`. Fälle:
  - `core_settings/full`: alle Schalter an (`CanManageUsers`, `CanManageRoles`, `CanCode`,
    `CanPKI`, `CanSetupEdit`, `CanDowntimeEdit`, `CanTerminalSettings`, `Defaults.Allowed`),
    `Notice`, `UpdateAsk` mit Hinweisen, `UpdateCluster`, `NC` und `OS` gesetzt.
  - `core_settings/minimal`: nur `CanManageRoles`, sonst Nullwerte.
  - `server_config/server`: `Tab: "server"`, `Groups` aus `envGroups`, `CanRestart`, `CanLogs`,
    `RestartPending`, `Unifi.Can`, `Omada.Can`, `SNMP.Can`.
  - `server_config/vpn_plain`: `Tab: "vpn"`, ohne Zusatzrechte, `FileWritable: false`.
  Felder, die die Vorlage nicht braucht, leer lassen. `NewFrame` bleibt `false`.
- [ ] Laufen lassen: `PDH_GOLDEN_UPDATE=1 go test ./internal/web -run TestClassicAdminContentUnchanged`
  (erzeugt die Goldens), danach ohne Variable: PASS.
- [ ] Prüfen, dass die Goldens `Core-Einstellungen`, `Verwaltung`, `rec-tabs` und
  `Server neu starten` enthalten (sonst fehlt ein Fall).
- [ ] Handbuch, Übersetzungen, Register: nichts (nur Test).
- [ ] Commit: `Wächter: Core- und Server-Einstellungen im klassischen Rahmen unverändert`

### B2 – Baustein: Zahlen ausblenden, Blatt-Symbol, Filter nur im Baum, dritter Anbieter

**Files:**
- Modify: `internal/web/tree_frame.go`, `web/templates/widgets/work_tree.gohtml`,
  `web/static/ui/pdh-tree.js`, `internal/web/handler.go` (`BaseData`, `SideTree`)
- Create: `internal/web/settings_types.go`, `internal/web/settings_types_test.go`

**Interfaces:**
- Produces:
  ```go
  // tree_frame.go
  type treeLeaf struct { /* bisher */ ; Icon string } // Symbol vor dem Titel ("" = keins)
  type treeNode struct { /* bisher */ ; NoCount bool } // Zahl nicht zeigen
  type treeView struct { /* bisher */ ; NoCounts bool; FilterLocal bool }
  type treeAssembleInput struct { /* bisher */ ; NoCounts bool } // setzt NoCount an allen Knoten

  // settings_types.go
  type settingsSel struct{ Leaf, Group string } // gewähltes Blatt (z. B. "srv:mail") und seine Gruppe
  type settingsFrame struct {
      Tree    *treeView
      Sel     settingsSel
      Section string // Abschnitt der Core-Einstellungen ("" = alle) – nur auf /core/settings
      Form    bool   // Abschnitt bzw. Reiter hat genau ein Einstellformular (Speichern im Band)
  }
  // handler.go
  type BaseData struct { /* bisher */ ; Settings *settingsFrame }
  func (b BaseData) SideTree() *treeView // Work, sonst Stock, sonst Settings, sonst nil
  ```

- [ ] **Tests zuerst** (`settings_types_test.go` bzw. vorhandene Testdateien ergänzen):
  - `TestAssembleTreeNoCountsDefault`: ohne `NoCounts` ist `NoCount` an keinem Knoten gesetzt
    (Vorgänge und Lager unverändert); mit `NoCounts` an allen, auch an Kindern und am Knoten
    „ohne …“.
  - `TestWorkTreeTemplateSettingsMarks`: Vorlage `work-tree` mit `treeView{NoCounts: true,
    FilterLocal: true}` und einem Blatt mit `Icon: "ti-mail"` rendern → kein `class="wt-n"`,
    `data-wt-filter="local"`, `<i class="ti ti-mail"`. Ohne die Felder → Ausgabe wie bisher
    (`data-wt-filter=""`, Zahlen da).
  - `TestSideTreeSettings`: `BaseData{Settings: &settingsFrame{Tree: &v}}.SideTree() == &v`;
    mit `Work` gesetzt gewinnt `Work`.
  - `TestTreeScriptLocalFilter`: `uiFile(t, "pdh-tree.js")` enthält
    `=== 'local'` und Enter wird bei `local` wie bei `nodes` abgefangen.
- [ ] Laufen lassen: `go test ./internal/web -run 'TestAssembleTreeNoCounts|TestWorkTreeTemplateSettingsMarks|TestSideTreeSettings|TestTreeScriptLocalFilter'` → FAIL.
- [ ] **Bauen:**
  - `assembleTree`: in `build` und beim Knoten „ohne …“ `NoCount: in.NoCounts` setzen.
  - `work_tree.gohtml`: Zeile 28 die Zahl der Wurzel `{{if not .NoCounts}}<b class="wt-n">…</b>{{end}}`,
    im Knoten die Zahl `{{if not .NoCount}}…{{end}}`; im Blatt vor dem Titel
    `{{with .Icon}}<i class="ti {{.}}" aria-hidden="true"></i>{{end}}`; Zeile 21
    `data-wt-filter="{{if .FilterNodes}}nodes{{else if .FilterLocal}}local{{end}}"`.
  - `pdh-tree.js`: `var localOnly = byNodes || (!!filt && filt.getAttribute('data-wt-filter') === 'local');`
    und Zeile 209 `localOnly` statt `byNodes`. Blätter filtern wie bisher (Zeile 179).
  - `settings_types.go` mit den Typen oben; `BaseData.Settings` und `SideTree()`.
  - `worktree.css`: Blatt-Symbol mit `var(--sp-1)` Abstand, Farbe `var(--muted)`.
- [ ] Laufen lassen: dieselben Tests PASS; dazu `go test ./internal/web -run 'Tree|Classic'` PASS.
- [ ] Handbuch, Übersetzungen, Register: nichts (keine sichtbare Änderung ohne Anbieter).
- [ ] Commit: `Baum-Baustein: ohne Zahlen, Symbol am Blatt, Filter nur im Baum, Einstellungen als dritter Anbieter`

### B3 – Register der Einstellgruppen und Aufbau des Baums (ohne Datenbank)

**Files:**
- Create: `internal/web/settings_tree.go`, `internal/web/settings_tree_test.go`

**Interfaces:**
- Consumes: `treeFlat`, `treeLeaf`, `assembleTree`, `navDefByKey`, `navItemFor`, `envGroups`.
- Produces:
  ```go
  // settingsCan: was die Person darf – einmal je Anfrage berechnet (B4), hier nur gelesen.
  type settingsCan struct {
      ManageRoles, ManageUsers, ServerConfig, PKI, FieldSets bool
      Nav  func(navKey string) bool // navDef.show(b) des Eintrags
      Perm func(perm string) bool   // b.navCan
  }
  type settingsLeafDef struct {
      Key, Label, Icon string // Key: "core:faelligkeiten" | "srv:mail" | "nav:backup"
      Href  string            // Ziel; bei nav: aus nav.go
      Show  func(c settingsCan) bool
  }
  type settingsGroupDef struct {
      Key, Label, Icon string // Key: "g:allgemein" …
      Leaves []settingsLeafDef
  }
  var settingsGroups []settingsGroupDef          // Reihenfolge = Tabelle oben
  var coreSectionKeys = []string{"vorgaben", "faelligkeiten", "verantwortliche", "abschluss",
      "easy", "abmelden", "push", "updates", "betriebssystem", "nextcloud", "ruestzeiten",
      "stillstaende", "terminal", "leitstand"}
  func settingsLeafFor(path string, q url.Values) (leaf string, ok bool)
  func buildSettingsTree(c settingsCan, sel settingsSel, lang string) treeView
  ```

- [ ] **Tests zuerst:**
  - `TestSettingsTreeCoversAdminArea`: jeder Eintrag von `navAreaDefs` im Bereich
    `verwaltung` außer `users`, `orgunits`, `orgchart`, `roles`, `core`, `serverconfig` steht
    genau einmal als `nav:<key>`; jede Gruppe aus `envGroups` genau einmal als `srv:<key>`;
    dazu `srv:branding`, `srv:passwords`, `srv:vpn`, `srv:unifi`, `srv:omada`, `srv:snmp`,
    `srv:esppdh`, `srv:dr`; jeder Schlüssel aus `coreSectionKeys` genau einmal als `core:<key>`;
    dazu `page:pki`, `page:microsoft`, `page:grafana`, `page:drives`, `page:fieldsets`.
    Kein Schlüssel doppelt.
  - `TestSettingsLeafMatch`: Tabelle Pfad+Abfrage → Blatt, u. a.
    `/core/settings?abschnitt=push` → `core:push`; `/core/settings` → `""`, `ok=true` (Wurzel);
    `/core/settings?abschnitt=unsinn` → `""`, `ok=true`; `/admin/server-config` → `srv:server`;
    `/admin/server-config?tab=mail` → `srv:mail`; `/admin/server-config/save` → `srv:server`;
    `/core/settings/pki` → `page:pki` (siehe Bauen); `/admin/dienste/123` →
    `nav:services-admin`; `/admin/backup` → `nav:backup`; `/tickets`, `/users`, `/admin/roles`
    → `ok=false`.
  - `TestSettingsTreeRights`: mit `settingsCan{}` (nichts) → keine Gruppe, `Total` 0; nur
    `ManageRoles` → Gruppen Allgemein, Anmeldung & Sicherheit, Mail & Benachrichtigungen,
    Anbindungen, Updates & Sicherung, Betrieb & Geräte, Stammdaten & Gestaltung mit genau den
    Blättern der Tabelle, keine `srv:`-Blätter; `ServerConfig` ohne `system.unifi` → kein
    `srv:unifi`; `ManageRoles` + `Perm("setup.edit")` → `core:ruestzeiten` da, ohne → weg.
    Gruppen ohne sichtbares Blatt fehlen (Entscheidung D: Seiten ohne Sicht unsichtbar).
  - `TestSettingsTreeSelection`: `sel.Leaf="srv:mail"` → Blatt `Active`, seine Gruppe offen
    (`Open`), `treeView.Selected == "srv:mail"`, `NoCounts`, `FilterLocal`, `Kind == "settings"`.
- [ ] Laufen lassen: `go test ./internal/web -run 'TestSettings(TreeCoversAdminArea|LeafMatch|TreeRights|TreeSelection)'` → FAIL.
- [ ] **Bauen:**
  - `settingsGroups` nach der Tabelle; Beschriftungen auf Deutsch im Code, übersetzt erst in
    `buildSettingsTree` über `tr(lang, …)`. Seiten ohne `nav.go`-Eintrag (`/core/settings/pki`,
    `/core/settings/microsoft`, `/core/settings/grafana`, `/core/settings/drives`,
    `/core/fieldsets`) als `page:pki`, `page:microsoft`, `page:grafana`, `page:drives`,
    `page:fieldsets` mit eigenem `Href` und `Show` aus `settingsCan` (`PKI`, `ManageRoles`,
    `FieldSets`).
  - `settingsLeafFor`: zuerst `/core/settings` (genau) mit `abschnitt` aus `coreSectionKeys`,
    dann `/admin/server-config` (und Unterpfade) mit `tab` (leer oder unbekannt = `server`),
    sonst das **längste** `Href`-Pfad-Präfix aller Blätter mit Grenze `/` (so gewinnt
    `/core/settings/pki` vor `/core/settings` und `/admin/gestaltung/seitenaufbau` vor
    `/admin/gestaltung`). Abfrage-Teil eines `Href` zählt nur für `srv:` und `core:`.
  - `buildSettingsTree`: Gruppen als `treeFlat{ID: g.Key, Name: …, Icon: …}`, Blätter je Gruppe
    nur mit `Show(c)`; `assembleTree` mit `NoCounts: true`, `Mark` = Gruppe des gewählten
    Blatts, `SelLeaf` = Blatt, `LeafLimit` = 100 (nie gekürzt). Danach den Knoten der gewählten
    Gruppe `Open` setzen. `treeView`: `Kind "settings"`, `Plural`/`TreeLabel` =
    `tr(lang, "Einstellungen")`, `RootLabel` = `tr(lang, "Alle Einstellungen")`,
    `RootIcon "ti-settings"`, `FilterLocal: true`, `NoCounts: true`, `Selected` = Blatt.
    `ListURL`: `/core/settings`, wenn `ManageRoles`, sonst `Href` des ersten sichtbaren Blatts.
- [ ] Laufen lassen: dieselben Tests PASS.
- [ ] **Übersetzungen:** alle Gruppen- und Blattnamen, die es in `web/i18n/en.json` noch nicht
  gibt (u. a. „Alle Einstellungen“, „Anmeldung & Sicherheit“, „Mail & Benachrichtigungen“,
  „Netzwerk & Fernzugang“, „Anbindungen“, „Updates & Sicherung“, „Betrieb & Geräte“,
  „Stammdaten & Gestaltung“, „Automatisch abmelden“, „Kennwortregeln“, „Schlüssel“,
  „PDH-Updates“, „Microsoft 365: Organisation“) in allen vier Dateien anhängen.
  `TestI18nCatalogsComplete` PASS.
- [ ] Handbuch, Register: nichts (noch nicht sichtbar).
- [ ] Commit: `Einstellbaum: feste Gruppen der Verwaltung, Aufbau ohne Datenbank`

### B4 – Anbindung in `baseData`, Handy-Ansicht

**Files:**
- Create: `internal/web/settings_frame.go`, `internal/web/settings_frame_test.go`,
  `internal/web/settings_frame_integration_test.go`
- Modify: `internal/web/handler.go` (`baseData`, Block `if b.NewFrame`)

**Interfaces:**
- Consumes: `settingsLeafFor`, `buildSettingsTree`, `h.canManageRoles`, `h.canManageUsers`,
  `h.canPKI`, `h.canManageFieldSets`, `navDefByKey`.
- Produces:
  ```go
  func (h *Handler) settingsCanFor(r *http.Request, b *BaseData) settingsCan
  func (h *Handler) attachSettingsTree(r *http.Request, b *BaseData)
  func settingsTreeView(path string, q url.Values) string // "tree" | "detail"
  ```

- [ ] **Tests zuerst:**
  - `TestAttachSettingsTreeOnlyNewFrame` (ohne DB, `Handler` mit Prüf-Haken wie in
    `work_frame_test.go`): `b.NewFrame=false` → `b.Settings == nil`; `NewFrame` +
    `/admin/backup` → `Settings.Sel.Leaf == "nav:backup"`; `?embed=1` → `nil`; `/tickets` →
    `nil`; `b.Work` gesetzt → `nil`.
  - `TestSettingsTreeViewMobile`: `/core/settings` ohne Abfrage → `tree`; mit `abschnitt` oder
    `notice` → `detail`; `/admin/backup` → `detail`; jede Seite mit `baum=1` → `tree`.
    `BackURL` = aktueller Pfad + `?baum=1`.
  - `TestSettingsTreeRightsIntegration` (`-tags integration`, `newSREnv(t)` wie
    `stock_frame_integration_test.go`, Benutzer mit `ui_frame='new'`): Person mit nur
    `system.backup` ruft `/admin/backup` → Antwort enthält `data-wt-kind="settings"`,
    das Blatt „Datensicherung“, **nicht** „Core-Einstellungen“-Blätter wie
    `abschnitt=faelligkeiten`; Person mit `system.manage_roles` ruft `/core/settings` → Blätter
    der Core-Abschnitte da, kein `tab=mail` (keine Rolle admin). Gleiche Person im klassischen
    Rahmen → kein `class="wt-tree"`.
- [ ] Laufen lassen: `go test ./internal/web -run 'TestAttachSettingsTree|TestSettingsTreeView'` → FAIL;
  `go test -tags integration ./internal/web -run TestSettingsTreeRightsIntegration` → FAIL.
- [ ] **Bauen:**
  - `settingsCanFor`: `ManageRoles = b.CanManageRoles`, `ManageUsers = b.CanManageUsers`,
    `ServerConfig = b.CanServerConfig`, `PKI = h.canPKI(r)`, `FieldSets = h.canManageFieldSets(r)`,
    `Nav = func(k) bool { d, ok := navDefByKey(k); return ok && d.show(b) }`, `Perm = b.navCan`.
  - `attachSettingsTree`: Abbruch, wenn nicht `NewFrame`, `Work`/`Stock` gesetzt,
    `embed=1` oder `settingsLeafFor` nicht trifft. Die Methode spielt keine Rolle (eine
    POST-Route, die direkt rendert, trifft ihr Blatt über das Pfad-Präfix). Sonst `buildSettingsTree`, `View`, `BackURL`,
    `Section` (nur auf `/core/settings`, nur ein sichtbarer Abschnitt, sonst `""`) und
    `b.Settings` setzen. **Nicht** `b.Ribbon` bauen – das macht `baseData` gleich danach.
  - `baseData`: im Block `if b.NewFrame` direkt vor `b.Ribbon = ribbonFor(&b)`
    `h.attachSettingsTree(r, &b)`.
- [ ] Laufen lassen: alle Tests der Aufgabe PASS; `go test ./internal/web` PASS (auch
  `TestClassicAdminContentUnchanged`).
- [ ] **Handbuch:** im Kapitel `admin` (`web/templates/help.gohtml`, `id="admin"`) einen
  Kasten `.hb-howto` „Einstellungen finden (neue Oberfläche)“: links der Einstellbaum mit
  Gruppen; oben im Baum filtern; ein Klick auf eine Seite zeigt sie in der Mitte; am Handy erst
  der Baum, „Zurück“ führt wieder hin. Nur Seiten, die man öffnen darf, stehen im Baum.
  Kapitel `server` (`id="server"`) einen Satz: „In der neuen Oberfläche sind die Reiter
  Einträge im Einstellbaum links.“ `TestHelpCoversAllPages`, `TestHelpChaptersMatch` PASS.
- [ ] **Übersetzungen:** neue Texte aus `tr(…)` anhängen. **Register:** nichts.
- [ ] Commit: `Einstellbaum im neuen Rahmen an allen Einstellseiten der Verwaltung`

### B5 – Core-Einstellungen in Abschnitten, ohne Kacheln und ohne zweite Überschrift

**Files:**
- Modify: `internal/web/core_settings.go` (`CoreSettingsPageData`, `CoreSettingsPage`),
  `web/templates/core_settings.gohtml`
- Create: `internal/web/core_sections_test.go`

**Interfaces:**
- Produces:
  ```go
  type CoreSettingsPageData struct { /* bisher */ ; Section string }
  // Sec: Karte zeigen? "" = alle (klassisch immer "").
  func (d CoreSettingsPageData) Sec(key string) bool
  ```

- [ ] **Tests zuerst:**
  - `TestCoreSectionsInTemplate`: `core_settings.gohtml` enthält für jeden Schlüssel aus
    `coreSectionKeys` genau einmal `{{if $.Sec "<key>"}}` (bzw. für `updates` genau zweimal:
    „GitHub-Updates“ samt Rückfrage und Verbund-Hinweis, „Automatische Update-Prüfung“).
  - `TestCoreSettingsSectionRender`: Vorlage mit `NewFrame: true, Section: "push"` → enthält
    „Push-Benachrichtigungen aufs Handy“, nicht „Standard-Fälligkeiten“, nicht die
    Kachel-Karte „Verwaltung“, kein `<h1`; `Section: ""` + `NewFrame` → alle Karten, keine
    Kachel-Karte, kein `<h1`; `Notice` steht in beiden Fällen oben.
  - `TestClassicAdminContentUnchanged` bleibt PASS (klassisch: `NewFrame=false`, `Section=""`).
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - `Sec`: `return d.Section == "" || d.Section == key`.
  - `CoreSettingsPage`: `data.Section = ""`; wenn `data.Settings != nil`, dann
    `data.Section = data.Settings.Section`.
  - Vorlage: Zeile 4 `{{if not .NewFrame}}<h1 …>…</h1>{{end}}`; Kachel-Karte Zeilen 10–26
    in `{{if not .NewFrame}}…{{end}}`; jede Karte mit `{{if $.Sec "<key>"}}` **am Anfang
    derselben Zeile** wie ihr öffnendes `<div class="card"` und `{{end}}` **direkt hinter** dem
    schließenden `</div>` (keine neue Zeile, kein Leerzeichen) – nur so bleiben die Bytes im
    klassischen Rahmen gleich. Karten mit eigener Bedingung (`{{with .Defaults}}{{if .Allowed}}`,
    `{{with .OS}}`, `{{with .NC}}`, `{{if .CanSetupEdit}}` …) bekommen die Abschnitt-Bedingung
    **außen** herum.
  - Zuordnung Karte → Schlüssel: Standards für alle → `vorgaben`; GitHub-Updates (samt
    Rückfrage, Verbund) und Automatische Update-Prüfung → `updates`; `os-update-card` →
    `betriebssystem`; Nextcloud-Updates → `nextcloud`; Standard-Fälligkeiten →
    `faelligkeiten`; Verantwortliche aus der Infrastruktur → `verantwortliche`; Rüstzeiten →
    `ruestzeiten`; Stillstände → `stillstaende`; Easy-Mode → `easy`; Anlagenterminal →
    `terminal`; Auto-Logout → `abmelden`; Push → `push`; Leitstand → `leitstand`;
    Abschluss-Assistent → `abschluss`.
- [ ] Laufen lassen → PASS; `go test ./internal/web -run 'Classic|Core|Help|I18n'` PASS.
- [ ] **Handbuch:** Kapitel `versions` (`data-pages` enthält `core-settings`): „Update prüfen“
  steht in der neuen Oberfläche unter Einstellbaum › Updates & Sicherung › PDH-Updates.
  Kapitel `drives`: Weg „Einstellbaum › Anbindungen › Netzlaufwerke“ ergänzen; der Weg über die
  Kachel „Netzlaufwerke“ gilt nur noch klassisch (Satz anpassen, nicht löschen).
- [ ] Übersetzungen: keine neuen Texte aus Go. Register: nichts.
- [ ] Commit: `Core-Einstellungen: ein Abschnitt je Blatt, ohne Kacheln und zweite Überschrift`

### B6 – Abschnitt bleibt nach dem Speichern

**Files:**
- Create: `internal/web/core_back.go`, `internal/web/core_back_test.go`
- Modify: die 13 Dateien aus „Befunde und Risiken“ (nur die Weiterleitungen),
  `web/static/ui/pdh-tree.js`

**Interfaces:**
- Produces:
  ```go
  // coreSettingsBack: Ziel nach dem Speichern. target beginnt mit "/core/settings";
  // ist im Formular "abschnitt" ein bekannter Schlüssel (coreSectionKeys), kommt er
  // als ?abschnitt= dazu (vor einem #Anker, neben vorhandenen Parametern). Sonst target.
  func coreSettingsBack(r *http.Request, target string) string
  ```

- [ ] **Tests zuerst:**
  - `TestCoreSettingsBackKeepsSection`: Formular `abschnitt=push`, Ziel
    `/core/settings?notice=Gespeichert#push` → `/core/settings?abschnitt=push&notice=Gespeichert#push`;
    unbekannter Schlüssel, leerer Wert, `abschnitt=//evil.example` → Ziel unverändert; Ziel ohne
    `/core/settings`-Anfang → unverändert.
  - `TestCoreRedirectsKeepSection`: Quelltext-Wächter über `internal/web/*.go` ohne `_test.go`:
    kein `Redirect(w, r, "/core/settings` und kein `Redirect(w, r, "/admin/settings` mehr außer
    in `coreSettingsBack`; jede Fundstelle ruft `coreSettingsBack(r, …)`.
  - `TestTreeScriptSectionField`: `pdh-tree.js` enthält das Anhängen von `abschnitt` an
    POST-Formulare in `.wt-main` nur bei `data-wt-kind="settings"` (Zeichenkette
    `name = 'abschnitt'`).
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - `coreSettingsBack` mit `url.Parse` auf das Ziel; Schlüssel nur aus `coreSectionKeys`.
  - Alle Fundstellen: `http.Redirect(w, r, coreSettingsBack(r, "<bisheriges Ziel>"), <Code>)`.
    Ziele mit Variablen (`"/core/settings?notice=" + url.QueryEscape(msg)`) genauso.
  - `pdh-tree.js`: beim `submit` eines Formulars mit `method=post` in `.wt-main`, wenn
    `wt.getAttribute('data-wt-kind') === 'settings'` und die Adresse `abschnitt` hat, ein
    verstecktes Feld `abschnitt` mit diesem Wert anhängen (nur wenn noch keins da ist).
    Klassisch läuft `pdh-tree.js` nicht – keine Änderung dort.
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] Handbuch: nichts (Verhalten wie erwartet). Übersetzungen, Register: nichts.
- [ ] Commit: `Core-Einstellungen: nach dem Speichern bleibt der Abschnitt offen`

### B7 – Server-Einstellungen ohne Reiterleiste

**Files:**
- Modify: `web/templates/server_config.gohtml`, `internal/web/server_config.go` (nur Kommentar
  und `Form`-Kennzeichen)
- Create: `internal/web/server_config_frame_test.go`

**Interfaces:**
- Consumes: `ServerConfigData.Tab`, `.CanRestart`, `.CanLogs`, `.RestartPending`.
- Produces: `func settingsTabHasForm(tab string) bool` (`settings_frame.go`): wahr für die
  Schlüssel aus `envGroups`; falsch für `branding`, `passwords`, `vpn`, `unifi`, `omada`,
  `snmp`, `esppdh`, `dr` (mehrere oder eigene Formulare). `attachSettingsTree` setzt damit
  `settingsFrame.Form`.

- [ ] **Tests zuerst:**
  - `TestServerConfigNewFrame`: Vorlage mit `NewFrame: true, Tab: "mail"` → kein
    `class="rec-tabs"`, kein `<h1`, kein `action="/admin/server-config/restart"`, der Hinweis
    zur Einstellungsdatei (`.EnvFile`) bleibt, Meldungen (`.Msg`, `.Err`, `.RestartPending`)
    bleiben.
  - `TestSettingsTabHasForm`: jede `envGroups`-Gruppe wahr, die acht anderen falsch.
  - `TestClassicAdminContentUnchanged` PASS.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** Zeile 31 (Zurück-Knopf), Zeile 33 (`<h1>`) und Zeilen 36–40 (Formular
  Neustart) je inline in `{{if not .NewFrame}}…{{end}}`; Zeilen 57–68 (`.rec-tabs`) in
  `{{if not .NewFrame}}…{{end}}`. Vorher prüfen, dass das Skript der Reiter (`data-tab`) den
  Reiter aus `?tab=` zeigt, auch wenn die Leiste fehlt; falls es die Leiste braucht, im neuen
  Rahmen die Leiste mit `hidden` statt ohne Markup ausgeben (dann den Test anpassen:
  `class="rec-tabs" hidden`).
- [ ] Laufen lassen → PASS.
- [ ] **Handbuch:** Kapitel `server`: Kasten „So geht's (neue Oberfläche)“ – Bereich
  Verwaltung › Einstellbaum › Gruppe wählen (z. B. „Mail & Benachrichtigungen › E-Mail“),
  Werte ändern, **Speichern** oben im Menüband oder unten im Formular; „Server neu starten“
  steht im Menüband. Kapitel `ausfallschutz` und `spiegelbetrieb`: Weg „Einstellbaum › Server ›
  Ausfallschutz“ ergänzen.
- [ ] Übersetzungen, Register: nichts.
- [ ] Commit: `Server-Einstellungen: Reiter als Blätter im Einstellbaum, ohne Reiterleiste`

### B8 – Menüband der Einstellseiten und Suche

**Files:**
- Modify: `internal/web/page_actions.go`, `internal/web/ribbon.go` (`ribbonActions`,
  `areaSettings`), `web/static/ui/pdh-frame.js`, `web/templates/core_settings.gohtml` und
  `web/templates/server_config.gohtml` (Kennzeichen am Formular), Palette (Datei mit
  `/api/palette`, Funktion `paletteParts` als Muster)
- Create: `internal/web/settings_ribbon.go`, `internal/web/settings_ribbon_test.go`

**Interfaces:**
- Produces:
  ```go
  func pageActionsByPage(b *BaseData) pageActs        // bisheriger switch, unverändert
  func settingsBandGroups(b *BaseData) []ribbonGroup  // Gruppe „Abschnitt“ (+ Seite)
  func paletteSettings(c settingsCan, lang, q string, max int) /* Treffer-Typ von paletteParts */ // sichtbare Blätter
  ```
  Neue Aktionen in `ribbonActions` und `pdh-frame.js`: `"settings-save"`, `"settings-reset"`.

- [ ] **Tests zuerst:**
  - `TestSettingsBandSave`: `b.Settings.Form=true` → Gruppe „Abschnitt“ mit „Speichern“
    (`Primary`, Aktion `settings-save`) und „Verwerfen“ (`settings-reset`), ohne `Why`;
    `Form=false` → beide grau mit `Why` = „Dieser Abschnitt speichert über seine eigenen
    Knöpfe.“; `b.Settings == nil` → keine Gruppe „Abschnitt“ (Seiten wie `dashboard`,
    `ui-layout` liefern dasselbe Band wie vorher – Vergleich gegen `pageActionsByPage`).
  - `TestSettingsBandServerConfig`: Seite `server-config` mit `CanRestart` → Taste „Server neu
    starten“ (`rec-post` an `/admin/server-config/restart`, `Confirm` = bisheriger Text aus der
    Vorlage); ohne `CanRestart` grau mit Grund; mit `CanLogs` Verweis „Protokoll ansehen“
    (`/admin/server-config/logs`). Core-Einstellungen mit Rolle admin: Taste „Quellcode“
    (`Href "/code/"`, `Blank`).
  - `TestRibbonActionsSettings`: beide Aktionen in `ribbonActions` und als `'settings-save': function`
    bzw. `'settings-reset': function` in `pdh-frame.js` (Muster `TestRibbonActionsStock`).
  - `TestSettingsFormMarked`: in `core_settings.gohtml` trägt das Formular jedes Abschnitts mit
    genau einem Einstellformular `{{if $.NewFrame}} data-settings-form{{end}}` (inline im
    `<form`-Tag); in `server_config.gohtml` das Formular der `envGroups`.
  - `TestPaletteSettings`: Suche „abmeld“ mit `ManageRoles` → Treffer „Automatisch abmelden“
    mit Adresse `/core/settings?abschnitt=abmelden`; ohne Recht kein Treffer.
  - `TestAreaSettingsNoDeadEnd`: `permDefaults` ohne `CanManageRoles` → kein Eintrag
    `set-defaults`; mit beiden → Eintrag mit `Href "/core/settings?abschnitt=vorgaben"`.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - `pageActions`: nach `Work`/`Stock` `pa := pageActionsByPage(b)`; wenn `b.Settings != nil`,
    `pa.Band = append(settingsBandGroups(b), pa.Band...)`.
  - `pdh-frame.js`: `'settings-save'` sucht in `.wt-main` `form[data-settings-form]`; genau
    eins → `form.requestSubmit()`, sonst Statusleiste „Kein Formular zum Speichern gefunden.“
    (`pdhT`, Eintrag im `"t"`-Teil von `pdh-boot`). `'settings-reset'`: `form.reset()`,
    Zustand „ungespeichert“ von `pdh-edit.js` zurücksetzen (vorhandene Funktion nutzen).
  - Palette: `paletteSettings` an der Stelle einhängen, an der `paletteParts` hängt, mit dem
    Treffer-Typ, den `paletteParts` liefert (Name im Code nachsehen, nicht neu erfinden).
    `settingsCan` dort mit `h.settingsCanFor(r, &b)` rechnen. Strg+K gibt es nur im neuen
    Rahmen – keine Sonderregel für klassisch.
  - `areaSettings` Bereich `start`: Bedingung `b.navCan(permDefaults) && b.CanManageRoles`,
    Adresse `/core/settings?abschnitt=vorgaben`.
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] **Handbuch:** Kapitel `admin` – Kasten aus B4 um zwei Schritte ergänzen: „Speichern“ und
  „Verwerfen“ oben im Menüband gelten für den gezeigten Abschnitt; grau mit Hinweis, wenn der
  Abschnitt eigene Knöpfe hat. Strg+K findet auch Einstellseiten.
- [ ] **Übersetzungen:** „Abschnitt“, „Verwerfen“, „Dieser Abschnitt speichert über seine
  eigenen Knöpfe.“, „Quellcode“, „Protokoll ansehen“, „Server neu starten“ (soweit neu) anhängen.
- [ ] Register: nichts.
- [ ] Commit: `Einstellseiten: Speichern und Verwerfen im Menüband, Einstellungen in Strg+K`

### B9 – Handbuch-Skizze und Durchsicht

**Files:**
- Modify: `web/templates/widgets/help_figures.gohtml`, `web/templates/help.gohtml`

- [ ] **Test zuerst:** `TestHelpSettingsTreeFigure`: `help.gohtml` bindet
  `{{template "hb-fig-settingstree" .}}` im Kapitel `admin` ein; `help_figures.gohtml`
  definiert `hb-fig-settingstree`. → FAIL.
- [ ] **Bauen:** Skizze `hb-fig-settingstree` nach dem Muster `hb-fig-stocktree`
  (Zeilen 788–827): links Baum mit drei Gruppen (Allgemein, Server, Updates & Sicherung), ein
  gewähltes Blatt, Mitte ein Formular mit zwei Feldern, oben Menüband mit „Speichern“,
  „Verwerfen“. Farben wie die anderen Skizzen (Ausnahme vom Farben-Wächter gilt dort).
- [ ] Alle Stellen im Handbuch suchen, die die Kacheln der Core-Einstellungen oder die Reiter
  der Server-Einstellungen als **einzigen** Weg nennen (`grep -n "Core-Einstellungen" help.gohtml`,
  „Reiter“ im Kapitel `server`), und den Weg der neuen Oberfläche dazuschreiben. Nichts löschen,
  was klassisch weiter gilt.
- [ ] Laufen lassen: `go test ./internal/web -run 'Help'` PASS.
- [ ] Übersetzungen, Register: nichts.
- [ ] Commit: `Handbuch: Einstellbaum der Verwaltung mit Skizze`

### B10 – Version, Änderungsprotokoll, AGENTS.md, voller Testlauf, Browserprüfung

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `AGENTS.md`

- [ ] `git fetch origin main`; liegt main über 0.82.112, die nächste freie Korrekturversion
  nehmen (Regel in AGENTS.md „Versionierung mitpflegen“). `VERSION` und neuer Eintrag
  `## [x.y.z] – JJJJ-MM-TT` oben in `CHANGELOG.md`:
  - `### Neu`: „Neue Oberfläche: Die Einstellungen der Verwaltung stehen links in einem
    Einstellbaum mit Gruppen; ein Klick zeigt die Seite in der Mitte.“; „Core-Einstellungen
    zeigen je Eintrag im Baum nur noch ihren Abschnitt; nach dem Speichern bleibt er offen.“;
    „Speichern und Verwerfen stehen im Menüband; Strg+K findet auch Einstellseiten.“
  - `### Geändert`: „Neue Oberfläche: Server-Einstellungen ohne Reiterleiste, Core-Einstellungen
    ohne Kacheln.“; „Der Verweis ‚Startseite-Vorgaben‘ erscheint nur noch, wenn die Seite auch
    aufgeht.“
  - `TestChangelogMatchesVersion` PASS.
- [ ] `AGENTS.md`, Liste der offenen Punkte: neuer Punkt „Baum und Detail Paket 3a
  Verwaltung = x.y.z“ mit Plan, Branch, Stand, Befunden R1–R5, Restliste `<h1>` der übrigen
  Einstellseiten, nächster Schritt 3b. Stand und Datum im Kopf der Liste anpassen.
- [ ] Voller Lauf in Git Bash: `go vet ./...`, `go test ./...`,
  `go test -tags integration ./internal/web/...` (bekannte rote Tests aus AGENTS.md nennen,
  keine neuen), `go build ./...`.
- [ ] **Browserprüfung** (lokal gerendert gegen die Labor-Datenbank, danach am Testverbund
  nach den Regeln in AGENTS.md „Browserprüfung auf dem Testverbund“; Edge über
  `playwright-core`, Prüfkonto danach wieder sperren):
  - Seiten: `/core/settings`, `/core/settings?abschnitt=push`, `/admin/server-config?tab=mail`,
    `/admin/server-config?tab=dr`, `/admin/backup`, `/admin/network`, `/categories`.
  - Fiori und Fluent, hell und dunkel, Breiten 320, 390, 768, 1024, 1366 px, dazu 120, 130
    und 160 % Größe: kein waagrechter Überlauf, keine Konsolenfehler, Uhr und Benutzerknopf ganz
    sichtbar, genau eine Überschrift (Titel oben) auf Core- und Server-Einstellungen.
  - Tastatur im Baum: Tab in den Baum, Pfeil hoch/runter, rechts/links klappt Gruppen,
    Enter öffnet die Seite, Filterfeld + Enter lädt nicht neu.
  - Handy (390 px): `/core/settings` zeigt zuerst den Baum; nach Wahl die Mitte mit „Zurück“.
  - Speichern im Band auf „Standard-Fälligkeiten“ (Wert ändern, Speichern, Abschnitt bleibt,
    Wert zurückstellen); auf „Standards für alle“ ist Speichern grau mit Hinweis.
  - Rolle ohne Rechte (Testrolle nur `system.backup`): im Baum nur „Datensicherung“, keine leere
    Gruppe; `/core/settings` leitet wie bisher auf `/`. Testrolle danach löschen.
  - Beide Rahmen: dieselben Seiten klassisch – Kacheln, Reiter und `<h1>` wie vorher.
  - Neu-anlegen- und Fertigstellen-Assistent im Menüband „Start“ öffnen sich auf einer
    Einstellseite (`TestFrameHasWizards` gilt weiter).
- [ ] Ergebnis der Prüfung in AGENTS.md (Punkt oben) eintragen.
- [ ] Commit: `Baum und Detail Paket 3a Verwaltung (x.y.z): Version, Änderungsprotokoll, AGENTS.md`

---

## 3b – Gliederung (eigener Plan nach 3a)

- **C1 Abteilungsbaum mit Personen** (`people_tree.go`): Knoten aus `loadDepartments` /
  `sortDeptTree` (`org_units.go`, `ParentID`, `Depth`) als `treeFlat`; Blätter = aktive
  Personen über `users.department_id`; Knoten „Ohne Abteilung“ für Personen ohne. Sicht wie
  `Users` heute (ohne `system.manage_users` nur Unterstellte). Anbindung an `/users`,
  `/users/{id}` (Detail, Reiter ins Band wie `partDetailTabs`), `/admin/org-units`.
- **C2 Menüband Personen:** Neu (Person), Abteilung anlegen, Gruppe anlegen, Bearbeiten,
  Deaktivieren, Kennwort ändern verlangen – grau mit Grund nach `userAccess` /
  `mayManageAccount` / Rangfolge. Kurzansicht einer Person unter der Zeile
  (`/users/{id}/brief`, Muster `work_brief.go`).
- **C3 Rollen & Rechte:** Baum Rangstufen (`roles.level`) → Rollen; Mitte = Rechte der
  gewählten Rolle (`?rolle=`, Matrix auf eine Spalte); Band: Rolle anlegen, Rang ändern,
  löschen (`system.manage_roles`, `mayGrant`).
- **C4 Organigramm** als Ansicht im Band „Ansichten“ der Personenseiten (offene Frage 4).
- **C5 Abschluss** wie B10; Goldens für `users`, `user_detail`, `org_units`, `roles`,
  `orgchart` vor dem ersten Umbau (wie B1).
- Vor dem Bau klären: Befund R2 (Abteilungsebene von `system.manage_users` /
  `system.manage_roles`), R5 (Schreibwege einzeln lesen).

---

## Offene Fragen an den Anwender (wichtigste zuerst)

1. **Gruppen des Einstellbaums:** Passen Namen und Reihenfolge der neun Gruppen in der Tabelle
   „Einstellgruppen“ (Allgemein; Anmeldung & Sicherheit; Server; Mail & Benachrichtigungen;
   Netzwerk & Fernzugang; Anbindungen; Updates & Sicherung; Betrieb & Geräte; Stammdaten &
   Gestaltung)? *Vorschlag:* so übernehmen. *Kostet:* nichts; Änderungen später sind eine Zeile
   je Eintrag in `settingsGroups`.
2. **Speichern im Menüband:** Sollen „Speichern“ und „Verwerfen“ im Band das Formular des
   gezeigten Abschnitts bedienen, während die Knöpfe im Formular bleiben? *Vorschlag:* ja,
   beides; Abschnitte mit mehreren Formularen (z. B. „Standards für alle“, VPN) zeigen die
   Tasten grau mit Hinweis. *Kostet:* B8 wie geplant; „nur Band, Knöpfe weg“ wären rund 20
   Vorlagenstellen mehr und ändert die Bedienung für alle.
3. **Core-Einstellungen ohne Auswahl:** Was zeigt die Mitte, wenn im Baum nichts gewählt ist?
   *Vorschlag:* alle Abschnitte untereinander wie heute, nur ohne Kacheln (alte Lesezeichen
   wie `#autologout` gehen weiter). *Kostet:* nichts. Alternative „erster Abschnitt“ kostet
   wenig, bricht aber alte Lesezeichen.
4. **Organigramm (für 3b):** Bleibt es eine eigene Seite? *Vorschlag:* ja, als Ansicht im Band
   „Ansichten“ der Benutzerseiten, nicht als Blatt im Baum. *Kostet:* nichts zusätzlich.
5. **Wer nur einzelne Karten darf:** Personen mit nur `setup.edit`, `downtime.edit`,
   `system.manage_users` oder dem Recht für „Standards für alle“ kommen heute nicht auf die
   Core-Einstellungen (verlangt `system.manage_roles`). Sollen sie ihre Abschnitte sehen?
   *Vorschlag:* ja – die Seite öffnet sich mit genau ihren Abschnitten (kein neues Recht, nur
   die Seitenprüfung lockern). *Kostet:* eine Zusatzaufgabe in 3a mit Rechte-Tests; bis zur
   Antwort blendet B8 nur den toten Verweis „Startseite-Vorgaben“ aus.
6. **Handy:** Am Handy erst der Einstellbaum, nach der Wahl die Seite mit „Zurück“?
   *Vorschlag:* ja, wie bei Vorgängen und Lager (Schwelle 760 px). *Kostet:* nichts.

---

## Selbstprüfung

- **Abdeckung des Auftrags:** Baum aus Einstellgruppen mit Einstellseiten als Blättern (B3,
  B4), Mitte = Formular ohne Kacheln (B5, B7), Menüband mit Funktionen, grau mit Grund (B8),
  Suche (B2 Filter, B8 Strg+K), klassischer Rahmen gleich (B1, Wächter in jeder Aufgabe),
  Wiederverwendung `tree_frame.go`/`pdh-tree.js`/Band-Bausteine mit benannten Erweiterungen
  (Architektur 2, B2), Tests zuerst, Handbuch, Übersetzungen und Register je Aufgabe, letzte
  Aufgabe mit Version, Änderungsprotokoll, AGENTS.md, Tests und Browserprüfung (B10). Benutzer
  und Abteilungen, Rollen & Rechte: 3b als Gliederung, Grund im Abschnitt „Schnitt“.
- **Schritte:** Jede Aufgabe hat Test → FAIL → Bauen → PASS → Commit; keine Funktionsrümpfe,
  jede Aufgabe einzeln prüfbar.
- **Typen:** `settingsFrame`, `settingsSel`, `settingsCan`, `settingsLeafDef`,
  `settingsGroupDef`, `coreSectionKeys`, `CoreSettingsPageData.Section`/`Sec` werden in B2–B5
  eingeführt und erst danach benutzt; Namen auf Kollisionen geprüft (`Settings`, `abschnitt`,
  `baum` sind im Code frei).
- **Review Focus:** fünf Punkte, je mit Test in B1, B2, B3/B4, B6, B8.
- **Rechte:** kein neues Recht bestätigt; Lücken R1–R5 als eigene Punkte.
- **Länge:** 10 Aufgaben für 3a, 5 Punkte Gliederung für 3b.
