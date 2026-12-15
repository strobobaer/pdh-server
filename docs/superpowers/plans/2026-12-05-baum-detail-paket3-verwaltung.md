# Baum und Detail – Paket 3a Verwaltung (Einstellungen): Implementation Plan

> **Für agentische Worker:** PFLICHT-SKILL: superpowers:subagent-driven-development (empfohlen)
> oder superpowers:executing-plans, um diesen Plan Aufgabe für Aufgabe umzusetzen. Schritte
> haben Kästchen (`- [ ]`) zum Abhaken.

- **Entwurf:** `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`
  (Abschnitte 3.1, 3.3, 4, 5, 6, 7, 8 Paket 3, 10 Entscheidungen A–E), dazu Entwurf 0.90.0
  `docs/superpowers/specs/2026-11-25-einheitliche-oberflaeche-design.md` Abschnitt 11.12
  (Rückgängig, Speichern, Verwerfen, Nachfrage „Änderungen speichern?“)
- **Vorgänger:** `docs/superpowers/plans/2026-12-01-baum-detail-paket1.md` (Rahmen-Feld,
  `ribbonItem.Why`, Suche im Band), `docs/superpowers/plans/2026-12-02-baum-detail-paket2-material.md`
  (neutraler Baum `tree_frame.go`, zweiter Anbieter)
- **Teil 3b** (Benutzer, Abteilungen, Organigramm, Rollen) steht als vollständiger eigener Plan in
  `docs/superpowers/plans/2026-12-05-baum-detail-paket3b-benutzer-rollen.md` (Aufgaben 15–21,
  Zählung läuft weiter). 3b baut auf 3a auf.
- **Arbeitsordner und Branch:** `D:/pdh-verwaltung`, `feature/baum-detail-verwaltung`
  (main mit 0.82.112 und Migration 255 ist eingearbeitet: Merge `2851b66c`, ohne Konflikte)
- **Version:** 0.82.116 (vorläufig; 0.82.113 Bildschirmschoner, 0.82.114 Terminal-Assistent,
  0.82.115 Zeit 1 sind vergeben – beim Merge die nächste freie Korrekturversion nehmen)
- **Migration:** ja, eine: **258** (vorläufig; 256 Bildschirmschoner und 257 Zeit 1 sind im
  Bau) – Tabelle `user_widget_layouts` für das Cockpit je Person (Aufgabe 12, Begründung in
  „Festlegungen beim Planen“). Beim Merge die nächste freie Nummer nehmen.

**Goal:** Im neuen Rahmen zeigen alle Einstellseiten des Bereichs „Verwaltung“ links einen
Einstellbaum (Gruppen → Einstellseiten), in der Mitte das Formular, im Menüband Speichern und
Verwerfen – die Speichern-Knöpfe in den Formularen entfallen im neuen Rahmen. Core-Einstellungen
ohne Auswahl zeigen ein Cockpit aus Widgets auf demselben Raster wie die Startseite. Personen mit
einzelnen Rechten (`setup.edit`, `downtime.edit`, `system.manage_users`, `system.defaults`) sehen
genau ihre Abschnitte. Der klassische Rahmen bleibt Byte für Byte gleich.

**Architecture:** Dritter Anbieter des gemeinsamen Baums: `BaseData.Settings *settingsFrame`
neben `Work` und `Stock`. Der Baum hat keine Datenbank-Hierarchie, sondern eine feste Liste in
Go (`settingsGroups`). Er wird **zentral in `baseData`** angehängt, sobald die Adresse zu einem
Blatt passt – die Handler der rund 30 Einstellseiten bleiben unberührt. Core-Einstellungen
zeigen per `?abschnitt=` eine Karte, ohne Abschnitt das Cockpit; Server-Einstellungen zeigen
ihren Reiter `?tab=` ohne Reiterleiste. Speichern im Band bedient die mit `data-settings-form`
markierten Formulare über ein neues Skript `pdh-settings.js`, das auf `pdh-edit.js` aufsetzt.

**Tech Stack:** Go 1.x, chi, pgx v5, `html/template`, htmx, reines JavaScript
(`web/static/ui/`), PostgreSQL (Integrationstests und Migration).

**Global Constraints:**
- Klassischer Rahmen unverändert: jede Vorlagenänderung als Zweig `{{if .NewFrame}}` bzw.
  `{{if not .NewFrame}}` (in Unter-Vorlagen über das Feld `NewFrame` der jeweiligen Sicht),
  so gesetzt, dass bei `NewFrame=false` dieselben Bytes entstehen. Wächter:
  `TestClassicAdminContentUnchanged` (Aufgabe 1), `TestClassicTopbarUnchanged`,
  `TestClassicWorkContentUnchanged`, `TestClassicStockContentUnchanged`; die Startseite bleibt
  gleich (`TestDashboardGridUnchanged`, Aufgabe 11).
- Kein neues Recht. Jede Taste, jedes Blatt, jeder Abschnitt und jedes Cockpit-Widget prüft das
  Recht seines Abschnitts (Tabelle „Einstellgruppen“); Schreibwege prüfen weiter selbst.
- Texte aus Go über `tr(b.Lang, "…")`, aus `web/static/ui/` über `pdhT("…")` mit Eintrag im
  `"t"`-Teil von `pdh-boot` (`base.gohtml`); neue Texte in `web/i18n/{en,mk,ro,tr}.json` **nur
  anhängen** (vor der schließenden Klammer, keine vorhandene Zeile ändern).
- Keine festen Farben (`TestColorLiteralsRatchet`), keine Vorlagen-Syntax in `web/static/ui/`
  (`TestUIFilesNoTemplateSyntax`), Stil nur in `web/static/ui/worktree.css` bzw. `frame.css`,
  Werte aus `tokens.css`.
- Neue Migration mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`
  in `migrations/checksums.txt` eintragen; nie eine vorhandene Migration ändern.
- Tests in Git Bash mit Labor-Datenbank (`PDH_TEST_DSN`); Integrationstests mit
  `-tags integration`. Jede Aufgabe endet lauffähig mit einem lokalen Commit auf Deutsch.

**Review Focus (je mit Test in der zuständigen Aufgabe):**
1. Klassischer Rahmen Byte für Byte gleich – `TestClassicAdminContentUnchanged` (Aufgabe 1, in
   jeder Aufgabe erneut), Startseite gleich – `TestDashboardGridUnchanged` (Aufgabe 11).
2. Blatt, Abschnitt und Cockpit-Widget nur mit dem Recht dahinter – `TestSettingsTreeRights`
   (3), `TestSettingsTreeRightsIntegration` (4), `TestCoreSectionRights` und
   `TestCoreSettingsSingleRightsIntegration` (8), `TestCockpitWidgetRights` (12).
3. Nach dem Speichern bleibt der gewählte Abschnitt offen, ohne fremde Ziele –
   `TestCoreSettingsBackKeepsSection`, `TestCoreRedirectsKeepSection` (6).
4. Speichern im Menüband sendet genau ein Formular, mehrere geänderte Teile werden gemeldet,
   Verlassen fragt nach – `TestSettingsScriptBehaviour` (9 und 10, Node).
5. Speichern-Knöpfe nur noch klassisch, alle übrigen Aktionen bleiben – `TestSettingsSaveOnlyInBand` (10).
6. Cockpit speichert je Person, Firmenvorgabe nur mit `system.ui_defaults` –
   `TestCockpitStoreIntegration`, `TestCockpitDefaultGate` (12).

---

## Vom Anwender entschieden (05.12.2026)

1. **Gruppen des Einstellbaums:** die neun Gruppen wie vorgeschlagen (Tabelle unten).
2. **Speichern nur im Menüband:** Im neuen Rahmen verschwinden die Speichern-Knöpfe der
   Formulare; Speichern und Verwerfen stehen nur im Band. Der klassische Rahmen behält seine
   Knöpfe. Vor dem Verlassen mit ungespeicherten Änderungen fragt die Seite nach (Entwurf 0.90.0
   Abschnitt 11.12, vorhandener Baustein `pdh-edit.js`). Regel für mehrere Formulare und für
   Aktionen siehe „Festlegungen beim Planen“ F2–F5.
3. **Core-Einstellungen ohne Auswahl:** Cockpit „Frei aus Widgets“ auf demselben Raster wie die
   Startseite, eigener Seitenschlüssel, Firmenvorgabe mit `system.ui_defaults`, „Auf Vorgabe
   zurücksetzen“. Startsatz: Version/Update-Stand, letzte Sicherung, Verbund/Spiegel,
   Mailversand, Zertifikate, offene Warnungen; jedes Widget prüft das Recht seines Abschnitts.
   Alte Lesezeichen wie `#autologout` führen auf ihren Abschnitt.
4. **Organigramm:** beides – Ansicht im Band „Ansichten“ der Personenseiten **und** Blatt im
   Baum (3b, Aufgabe 18).
5. **Einzelrechte:** Personen mit nur `setup.edit`, `downtime.edit`, `system.manage_users` oder
   `system.defaults` sehen genau ihre Abschnitte; kein neues Recht, Seitenprüfung gelockert, jede
   Karte, jeder Schreibweg und jedes Cockpit-Widget prüft sein eigenes Recht (Aufgabe 8).
6. **Handy:** wie Vorgänge und Lager – erst der Baum, nach der Wahl die Seite mit „Zurück“
   (Schwelle 760 px, wie `worktree.css`).
7. **Plan bestätigt**, gebaut wird sofort mit Subagenten; 3b als eigener vollständiger Plan.

## Festlegungen beim Planen

- **F1 Was „Einstellformular“ heißt.** Ein Formular, das Werte speichert (Felder ändern, dann
  „Speichern“), heißt Einstellformular und trägt im neuen Rahmen `data-settings-form="<Titel>"`.
  Alles andere ist eine Aktion (Prüfen, Testen, Installieren, Einschalten, Hinzufügen,
  Entfernen, Übernehmen, Zertifikat anfordern, „Meine als Standard“, Werksvorgabe …).
  *Grund:* Speichern im Band braucht ein eindeutiges Ziel; Aktionen lösen etwas aus und brauchen
  keinen Speichern-Schritt.
- **F2 Nur der Speichern-Knopf geht.** Im neuen Rahmen entfällt in Einstellformularen nur der
  Knopf „Speichern“. Aktionsknöpfe bleiben im Abschnitt – auch innerhalb eines
  Einstellformulars (z. B. „Testen“ neben den Mail-Feldern). *Grund:* Sie beziehen sich auf einen
  bestimmten Eintrag oder ein Feld daneben; im Band wären sie fern vom Gegenstand und je
  Abschnitt verschieden.
- **F3 Seitenweite Aktionen ins Band.** „Server neu starten“, „Protokoll ansehen“, „Quellcode“
  und die Verwaltungswerkzeuge (n8n, pgAdmin aus `AdminTools`) stehen im neuen Rahmen im Band
  der Seite (Gruppe „Seite“). *Grund:* Sie gelten nicht für einen Abschnitt; ihre bisherigen
  Orte (Kopf der Server-Einstellungen, Kachel-Karte) entfallen im neuen Rahmen.
- **F4 Mehrere Einstellformulare in einem Abschnitt** (Erscheinungsbild, Ausfallschutz, je nach
  Stand VPN, ESPPDH, SNMP): Ziel von „Speichern“ ist das geänderte Formular. Werden zwei Teile
  geändert, meldet die Statusleiste sofort beim zweiten: „Auch ‚<Teil>‘ hat ungespeicherte
  Änderungen – Speichern sichert immer nur einen Teil.“ Speichern mit zwei geänderten Teilen
  fragt mit `window.confirm`: „‚<A>‘ wird gespeichert. Die Änderungen in ‚<B>‘ gehen dabei
  verloren. Weiter?“ – A ist der Teil mit dem Fokus, sonst der zuletzt geänderte. *Grund:* Die
  Speicherwege melden Erfolg und Fehler gleich (Weiterleitung mit `?notice=`); ein
  Hintereinander-Senden per `fetch` kann Fehler nicht sicher erkennen.
- **F5 Nachfrage beim Verlassen** über `pdh-edit.js`: „Speichern“ im Fenster sendet das
  geänderte Formular normal ab; die Seite bleibt auf dem Abschnitt und zeigt das Ergebnis, die
  gewünschte Navigation muss danach erneut angeklickt werden. *Grund:* wie F4 – ob gespeichert
  wurde, zeigt erst die neue Seite.
- **F6 Kleine Erweiterung von `pdh-edit.js`:** `api.commit()` (Schritte als gespeichert
  markieren, ohne Rückgängig) und das Merkmal `data-edit-free` (Eingaben darin sind keine
  Schritte, Absenden wird trotzdem bewacht). *Grund:* Ohne `commit()` fängt der eigene
  Absende-Wächter das Speichern ab; ohne `data-edit-free` würden Eingaben in Aktionsformularen
  (z. B. VPN-Teilnehmer hinzufügen) als ungespeicherte Einstellung zählen.
- **F7 Enter** in einem Feld eines Einstellformulars nimmt denselben Weg wie „Speichern“ im Band
  (kein zweiter Weg). Der Haken „Verantwortliche aus der Infrastruktur“ speichert nur klassisch
  sofort (`onchange`), im neuen Rahmen wie alle anderen über das Band.
- **F8 Umfang „nur im Band“ in 3a:** Core- und Server-Einstellungen samt ihren Unter-Vorlagen
  (`os_update_card`, `dr`, `vpn`, `esppdh_settings`, `snmp`, `unifi`, `omada`). Die übrigen
  Einstellseiten (eigene Seiten wie Datensicherung, Netzwerk, Drucker …) behalten ihre Knöpfe;
  „Speichern“ im Band ist dort grau mit „Diese Seite speichert noch über ihre eigenen Knöpfe.“
  Umbau in Paket 5. *Grund:* rund 20 weitere Seiten mit eigener Logik; sonst sprengt es 3a.
- **F9 Cockpit-Raster:** kleinste Verallgemeinerung des vorhandenen Rasters – ein Wert
  `widgetBoard` (Schlüssel, Grundadresse, Widget-Liste, Kategorien, Vorgabe, Speicher) statt der
  fest verdrahteten Startseite; die Startseite ist `startBoard` und bleibt Byte für Byte gleich.
  Keine Rollen-Vorgaben fürs Cockpit (kommt mit dem Rastermodus, Paket 4). Ehrlicher Umfang:
  verallgemeinert werden Laden, Prüfen (`sanitizeWidgets`), Katalog, Widget-Fragment, Speichern
  und die Grundadresse im Skript – **nicht** Notizzettel, Schnellstart-Kachel und Rollen-Vorgaben,
  die bleiben Startseite.
- **F10 Speicher des Cockpits: Migration 258**, Tabelle `user_widget_layouts(user_id, page,
  widgets, updated_at)`. *Grund:* `users.dashboard_widgets` gehört der Startseite,
  `users.ui_areas` trägt schon zwei angehängte Schlüssel mit eigenem SQL (`quick`, `tree`), die
  App-Einstellungen sind firmenweit; Entwurf Abschnitt 5/7 plant für Paket 4 ohnehin einen
  Speicher je Seite – die Tabelle ist dafür gebaut (`page` als Schlüssel).
- **F11 Wer das Cockpit sieht:** im neuen Rahmen jede Person mit mindestens einem sichtbaren
  Blatt im Einstellbaum; im klassischen Rahmen öffnet `/core/settings` nur, wer mindestens einen
  Core-Abschnitt darf (Aufgabe 8). Ein unbekannter oder nicht erlaubter `?abschnitt=` zeigt das
  Cockpit.
- **F12 Alte Anker** (`#defaults`, `#setup`, `#downtime`, `#terminal-idle`, `#autologout`,
  `#push`, `#nextcloud-updates`): `pdh-settings.js` leitet auf `?abschnitt=` um (Zuordnung in
  einer Tabelle im Skript, ein Go-Test vergleicht sie mit den `id`s der Vorlage). Eigene Verweise
  im Code auf `/core/settings#…` werden auf `?abschnitt=` umgestellt.
- **F13 Kontexthilfe:** keine neuen Seiten-Kennungen (`BaseData.Page` bleibt `core-settings`,
  `server-config` …), deshalb kein neues Kapitel und kein Eintrag in `helpChapterIDs`.

## Architektur (geprüft am Code, Stand main 0.82.112)

1. **Rahmen.** `web/templates/frame.gohtml` Zeile 35 setzt um `{{with .SideTree}}` die Hülle
   `div.wt[data-wt-kind][data-wt-view]` mit Baum (`widgets/work_tree.gohtml`, `work-tree`),
   Griff, Zurück-Verweis (`BackURL`, wenn `View` ≠ `tree`) und `wt-main`; Zeile 11 lädt
   `worktree.css`, Zeilen 60–62 `pdh-frame.js`, `pdh-tree.js` (nur mit Baum) und `pdh-edit.js`.
   `BaseData.SideTree()` (`internal/web/handler.go` Zeilen 169–177) kennt `Work` und `Stock`.
   **Erweiterung:** dritter Zweig `Settings`; `frame.gohtml` bekommt nur eine Zeile für
   `pdh-settings.js` (`{{if .Settings}}`, nach `pdh-edit.js`).
2. **Baum-Kern.** `assembleTree(treeAssembleInput)` in `internal/web/tree_frame.go` braucht nur
   flache Knoten (`treeFlat`) und Blätter je Knoten. `finishWorkNodes` (`work_tree.go` Zeile
   300) setzt `Open` bei Knoten mit Kindern oder Blättern schon selbst; das Auf- und Zuklappen
   merkt sich `pdh-tree.js` (sessionStorage). **Erweiterungen (Aufgabe 2):** Zahlen ausblenden,
   Symbol je Blatt, Filter nur im Baum (`data-wt-filter="local"`, Enter schickt nichts ab;
   heute nur bei `nodes`, `pdh-tree.js` Zeilen 165 und 209).
3. **Anbindung.** `baseData` (`handler.go` ab Zeile 1683) baut im Block `if b.NewFrame`
   (Zeilen 1758–1766) das Band mit `b.Ribbon = ribbonFor(&b)` (Zeile 1763). Direkt davor ruft
   es künftig `h.attachSettingsTree(r, &b)`; das Blatt kommt nur aus Pfad und Abfrage.
4. **Menüband.** `pageActions(b)` (`page_actions.go`) verzweigt auf `Work`, `Stock`, dann
   `switch b.Page`. Der `switch` wird zu `pageActionsByPage(b)`; bei `b.Settings != nil` kommen
   die Gruppen „Abschnitt“ und „Seite“ dazu. `ribbonFor` (`ribbon.go` ab Zeile 73) hängt das
   Seitenband an den Reiter mit `it.Page == b.Page` und hat einen Rückfall-Reiter „seite“ nur für
   `Work`/`Stock` (Zeilen 156–160) – **Erweiterung:** auch für `Settings`. Aktionen stehen in
   `ribbonActions` (Zeilen 48–58) und als `'name': function` in `web/static/ui/pdh-frame.js`.
5. **Core-Einstellungen.** `CoreSettingsPage` (`core_settings.go` Zeilen 153–263, Prüfung
   `canManageRoles` Zeile 154) rendert `web/templates/core_settings.gohtml`: `<h1>` Zeile 4,
   `origin_hint` Zeile 6 (bleibt auch im neuen Rahmen), Kachel-Karte „Verwaltung“ Zeilen 11–29
   (samt `AdminTools`, Kiosk, PKI, Quellcode), „Standards für alle“ 31–78, GitHub-Updates
   81–128, `os-update-card` 130, Nextcloud-Updates 132–157, Fälligkeiten 159–171,
   Verantwortliche 173–182, Rüstzeiten 184–206 (`id="setup"`), Stillstände 208–222
   (`id="downtime"`), Easy-Mode 224–231, Terminal 233–240 (`id="terminal-idle"`), Auto-Logout
   242–258 (`id="autologout"`, Ziel `/admin/settings`), Push 260–283 (`id="push"`), Leitstand
   285–292, Abschluss 294–304, Automatische Update-Prüfung 306–322.
6. **Server-Einstellungen.** `ServerConfigPage` wählt den Reiter über `?tab=`;
   `server_config.gohtml`: Zurück-Knopf 31, `<h1>` 33, `origin_hint` 35, Neustart-Formular
   37–41, Meldungen 44–51, Übernahme 53–56, `.rec-tabs` 58–69 (mit „Protokoll ansehen“ Zeile
   68), Reiter als `<div class="rec-pane" data-pane="{{.Key}}">` (alle im Markup, das Skript
   zeigt einen). `recTab` in `web/static/ui/pdh-viewer.js` (Zeilen 137–155) braucht die Leiste;
   ohne Leiste ist kein Reiter `active`. `pdh-tree.js` (Zeilen 266–293) macht aus einer
   `.rec-tabs`-Leiste in `.wt-main` eine Auswahl „Reiter“ – die Leiste muss im neuen Rahmen
   **fehlen**, nicht nur versteckt sein, und der gewählte Reiter wird serverseitig `active`.
7. **Bearbeiten-Baustein.** `web/static/ui/pdh-edit.js`: `begin(opts)` (opts.name, opts.save,
   opts.discard), `active`, `dirty`, `step`, `undo`, `save` (genau ein Speichervorgang), `cancel`,
   `guard`; Nachfrage „Änderungen speichern?“ mit Speichern/Verwerfen; Wächter an Links und
   Formularen außerhalb `[data-edit-keep]`; Strg+Z. Statusleiste über `window.setGlobalStatus`.
8. **Raster der Startseite.** `widget_grid.go` (12 Spalten, `layoutWidgets`),
   `dashboard_widgets.go` (`WidgetDef` mit `load func(h, ctx, uid, inst, can)`,
   `widgetDefs`, `widgetCategories`, `defaultWidgets`, `userWidgets` Zeile 123,
   `sanitizeWidgets` 148, `dashboardWidgetViews` 303, `DashboardWidgetWeb` 349,
   `DashboardWidgetsSaveWeb` 391), Routen `handler.go` 1188/1194/1195, Vorlage
   `widgets/dashboard_widgets.gohtml` (`dw-grid`, `<div id="dw-root">` Zeile 163, im Skript fest
   `/dashboard/w/` 204, `/dashboard/widgets` 520, `/dashboard/w/{id}/note` 306,
   `window.dwReset`, `dwOpenCatalog`), Firmenvorgabe `user_defaults.go`
   (`keyDefaultWidgets`, `saveJSONDefault`), Rollen `dashboard_roles.go`. `pdhDashboardEdit`
   (`pdh-nav.js` Zeilen 28–31) bearbeitet an Ort und Stelle, wenn `#dw-root` da ist.
9. **Seitenvorlagen-Register.** Neue Routen sind nur Fragmente bzw. POST
   (`/core/settings/cockpit/…`), wie `/dashboard/w/{id}` nicht im Register;
   `TestEveryPageExactlyOneTemplate` und `TestDetailPrintRoutesRegistered` bleiben grün.

## Einstellgruppen (vom Anwender bestätigt)

Schlüssel der Blätter: `core:<abschnitt>` = Karte der Core-Einstellungen, `srv:<tab>` = Reiter
der Server-Einstellungen, `nav:<navKey>` = eigene Seite aus `nav.go`, `page:<name>` = eigene
Seite ohne Navigationseintrag. „Recht“ = was Blatt, Abschnitt und Cockpit-Widget verlangen.

| Gruppe | Seite | Adresse | Recht |
|---|---|---|---|
| **Allgemein** | Standards für alle | `/core/settings?abschnitt=vorgaben` | `system.defaults` (`permDefaults`) |
| | Standard-Fälligkeiten | `?abschnitt=faelligkeiten` | `system.manage_roles` |
| | Verantwortliche aus der Infrastruktur | `?abschnitt=verantwortliche` | `system.manage_roles` |
| | Abschluss-Assistent | `?abschnitt=abschluss` | `system.manage_roles` |
| | Easy-Mode | `?abschnitt=easy` | `system.manage_roles` |
| | Erscheinungsbild | `/admin/server-config?tab=branding` | `canServerConfig` (Rolle admin + `system.server_config`) |
| **Anmeldung & Sicherheit** | Automatisch abmelden | `?abschnitt=abmelden` | `system.manage_roles` |
| | Kennwortregeln | `?tab=passwords` | `canServerConfig` |
| | Schlüssel | `?tab=security` | `canServerConfig` |
| | Zertifikate (Nextcloud) | `/core/settings/pki` | `canPKI` |
| | KI-Zugang (MCP) | `/mcp-zugang` | wie `nav.go` (`mcp`) |
| | KI-Vorschläge | `/ki-vorschlaege` | wie `nav.go` (`mcp-proposals`) |
| **Server** | Server | `?tab=server` | `canServerConfig` |
| | Datenbank | `?tab=database` | `canServerConfig` |
| | Protokoll | `?tab=logging` | `canServerConfig` |
| | Ausfallschutz | `?tab=dr` | `canServerConfig` |
| **Mail & Benachrichtigungen** | E-Mail | `?tab=mail` | `canServerConfig` |
| | Push aufs Handy | `?abschnitt=push` | `system.manage_roles` |
| **Netzwerk & Fernzugang** | Netzwerk | `/admin/network` | wie `nav.go` (`network`) |
| | VPN | `?tab=vpn` | `canServerConfig` |
| | Cloudflare-Tunnel | `?tab=cloudflare` | `canServerConfig` |
| | UniFi | `?tab=unifi` | `canServerConfig` + Bedingung von `Unifi.Can` |
| | Omada | `?tab=omada` | `canServerConfig` + Bedingung von `Omada.Can` |
| | SNMP | `?tab=snmp` | `canServerConfig` + Bedingung von `SNMP.Can` (`snmp_web.go`) |
| **Anbindungen** | Microsoft 365 | `?tab=microsoft` | `canServerConfig` |
| | Microsoft 365: Organisation | `/core/settings/microsoft` | `system.manage_roles` |
| | Nextcloud | `?tab=nextcloud` | `canServerConfig` |
| | Copilot (KI) | `?tab=copilot` | `canServerConfig` |
| | Übersetzung | `?tab=translate` | `canServerConfig` |
| | Grafana & Statistik | `/core/settings/grafana` | `system.manage_roles` |
| | Netzlaufwerke | `/core/settings/drives` | `system.manage_roles` |
| | ESPPDH | `?tab=esppdh` | `canServerConfig` |
| | Dienste verwalten | `/admin/dienste` | wie `nav.go` (`services-admin`) |
| **Updates & Sicherung** | PDH-Updates | `?abschnitt=updates` (GitHub-Updates + Automatische Update-Prüfung) | `system.manage_roles` |
| | Betriebssystem | `?abschnitt=betriebssystem` | `system.manage_roles` (Karte nur mit `.OS`) |
| | Nextcloud-Updates | `?abschnitt=nextcloud` | `system.manage_roles` (Karte nur mit `.NC`) |
| | Update-Agent & Sicherungsordner | `?tab=system` | `canServerConfig` |
| | Datensicherung | `/admin/backup` | wie `nav.go` (`backup`) |
| | Bereinigung | `/admin/cleanup` | wie `nav.go` (`cleanup`) |
| **Betrieb & Geräte** | Rüstzeiten | `?abschnitt=ruestzeiten` | `setup.edit` (`setupCan(r, permSetupEdit, "")`) |
| | Stillstände | `?abschnitt=stillstaende` | `downtime.edit` |
| | Anlagenterminal | `?abschnitt=terminal` | `system.manage_users` (`canManageUsers`) |
| | Leitstand: Wer führt aus? | `?abschnitt=leitstand` | `system.manage_roles` |
| | Störungen (Abläufe) | `?tab=faults` | `canServerConfig` |
| | Leitstände | `/leitstaende` | wie `nav.go` (`leitstaende`) |
| | Infobildschirm | `/terminal-slides` | wie `nav.go` (`terminal-slides`) |
| | Kiosk-Terminals | `/core/settings/kiosk-terminals` | wie `nav.go` (`kiosk`) |
| | App-Geräte | `/app/devices` | wie `nav.go` (`appdevices`) |
| | Drucker | `/admin/printers` | wie `nav.go` (`printers`) |
| **Stammdaten & Gestaltung** | Kostenstellen | `/core/costcenters` | wie `nav.go` (`costcenters`) |
| | Kategorien | `/categories` | wie `nav.go` (lesen für alle, R4) |
| | Feldsätze | `/core/fieldsets` | `canManageFieldSets` |
| | Symbole | `/admin/icons` | wie `nav.go` (`icons`) |
| | Gestaltung | `/admin/gestaltung` | wie `nav.go` (`ui-catalog`) |
| | Seitenaufbau | `/admin/gestaltung/seitenaufbau` | wie `nav.go` (`ui-layout`) |

Neu gegenüber dem ersten Stand: Die vier Abschnitte mit Einzelrecht (Standards für alle,
Rüstzeiten, Stillstände, Anlagenterminal) verlangen **nicht mehr zusätzlich**
`system.manage_roles` (Entscheidung 5). Nicht im Baum: Quellcode und Verwaltungswerkzeuge
(Band, F3); Benutzer, Abteilungen & Gruppen, Organigramm, Rollen (3b); Adressbuch und
Beschaffung (Bänder ihrer Bereiche).

## Rechte

| Stelle | heute | neu | Aussperren? |
|---|---|---|---|
| Blatt im Einstellbaum | – | sichtbar genau mit dem Recht der Tabelle | nein |
| `GET /core/settings` | `system.manage_roles` | klassisch: mindestens ein Core-Abschnitt; neuer Rahmen: mindestens ein Blatt (Cockpit) | nein – nur gelockert |
| Karte eines Abschnitts | Seite + teils eigenes Recht | genau das Recht des Abschnitts (`coreSectionAllowed`) | nein (mit allen Rechten dieselben Karten) |
| Daten der Seite (Update-Agent, GitHub-Stand) | immer geladen | nur mit `system.manage_roles` geladen | nein |
| Schreibwege der Core-Abschnitte | eigene Prüfung im Handler bzw. `perm_gate.go` | unverändert (Aufgabe 8 prüft jede einzeln mit Test) | nein |
| Speichern/Verwerfen im Band | – | sendet bzw. setzt nur zurück; der Speicherweg prüft | nein |
| „Server neu starten“, „Protokoll ansehen“ im Band | Knopf mit `CanRestart`/`CanLogs` | gleiche Bedingung, gleiche Route | nein |
| Cockpit-Widget | – | Recht des Abschnitts, auf den es zeigt | nein |
| Cockpit speichern (eigenes) | – | angemeldet + mindestens ein Blatt | nein |
| Cockpit als Firmenvorgabe | – | `system.ui_defaults` (Gate-Regel) | nein |
| Verweis „Startseite-Vorgaben“ (`areaSettings`) | `permDefaults`, Ziel öffnet nur mit `manage_roles` (R1) | `permDefaults`, Ziel `?abschnitt=vorgaben` öffnet jetzt | nein – R1 behoben |
| Strg+K findet Einstellseiten | – | nur sichtbare Blätter | nein |

**Befunde im Bestand:**
- **R1 Sackgasse „Startseite-Vorgaben“:** mit Aufgabe 8 behoben (Abschnitt öffnet mit `permDefaults`).
- **R2 Verwaltung ohne Abteilungsebene:** `canManageUsers`/`canManageRoles` nutzen
  `HasPermissionForUser` – das Recht in irgendeiner Abteilung genügt. Gehört zu 3b
  (dort als Befund mit Frage, nicht blockierend).
- **R3 Server-Einstellungen nur Rolle admin:** `CanServerConfig` verlangt zusätzlich die Rolle
  `admin` (`handler.go` Zeile 1738). So gewollt.
- **R4 Kategorien:** lesen ohne Recht, schreiben `categories.manage`. So gewollt.
- **R5:** Schreibwege der Benutzer einzeln prüfen – in 3b Aufgabe 17.

## Befunde und Risiken

- **Golden-Tests zuerst** (Aufgabe 1) aus dem unveränderten Stand; Neuschreiben nur mit
  Begründung im Commit.
- **Zentrales Anhängen.** Seiten, die nach einem POST direkt rendern, treffen über das längste
  Pfad-Präfix ihr Blatt. `?embed=1` bekommt nie einen Baum.
- **Bereichszuordnung.** Verschiebt die Firma einen Eintrag in einen anderen Bereich
  (`nav_assignment.go`), bleibt er im Einstellbaum.
- **`<h1>` der übrigen Einstellseiten** bleibt bis Paket 5 (Liste in der Übergabe, Aufgabe 14).
- **Weiterleitungen nach dem Speichern** (Aufgabe 6): `completion.go` 718, `core_settings.go`
  282–398 (mehrere), `easy_mode.go` 401, `global_dashboard_actor.go` 135, `handler.go` 4509,
  `maint_lock.go` 609, `maint_window.go` 382, `nextcloud_updates.go` 170, `os_updates.go` 234,
  `push.go` 794, `setup_catalog.go` 437/445/460, `terminal_settings.go` 120/128,
  `user_defaults.go` 167/187.
- **Lockerung der Seitenprüfung** (Aufgabe 8) darf keine Daten zeigen, die vorher nur mit
  `system.manage_roles` sichtbar waren: Update-Stand, Agent-Ausgabe, Abteilungsliste
  (`DepartmentOptions`) nur mit `ManageRoles` laden; Kachel-Karte nur mit `ManageRoles`.
- **Cockpit und Startseite teilen Skript und Vorlage `dw-grid`.** Jede Änderung dort muss mit
  `TestDashboardGridUnchanged` (Aufgabe 11) die Startseite gleich lassen.

## Abhängigkeiten

```
1 ─ 2 ─ 3 ─ 4 ─┬─ 5 ─ 6 ─ 8 ─┐
               ├─ 7 ─────────┼─ 9 ─ 10 ─┐
               │             └──────────┼─ 12 ─ 13 ─ 14
               └─ 11 (unabhängig ab 1) ─┘
```

---

## Aufgaben 3a

### Aufgabe 1: Wächter „klassisch unverändert“ für Core- und Server-Einstellungen

**Files:**
- Create: `internal/web/admin_classic_test.go`
- Create: `internal/web/testdata/classic_admin_core_settings_full.golden`,
  `…_core_settings_minimal.golden`, `…_server_config_server.golden`,
  `…_server_config_vpn_plain.golden`

**Interfaces:**
- Consumes: `loadTestTemplates(t)`, `classicCase`, `classicVendorRe`, `firstDiff` (aus
  `stock_classic_test.go`/`work_classic_test.go`), `CoreSettingsPageData`, `ServerConfigData`.
- Produces: `func classicAdminCases(t *testing.T) map[string][]classicCase`,
  `func TestClassicAdminContentUnchanged(t *testing.T)`.

- [ ] **Test schreiben** nach dem Muster von `TestClassicStockContentUnchanged`
  (`stock_classic_test.go`), neu schreiben nur mit `PDH_GOLDEN_UPDATE=1`. Fälle:
  - `core_settings/full`: alle Schalter an (`CanManageUsers`, `CanManageRoles`, `CanCode` mit
    zwei `AdminTools`, `CanPKI`, `CanSetupEdit`, `CanDowntimeEdit`, `CanTerminalSettings`,
    `CanKioskTerminals`, `Defaults.Allowed`), `Notice`, `Origin`, `UpdateAsk` mit Hinweisen,
    `UpdateCluster`, `NC` und `OS` gesetzt, `InfraRespDefault` an.
  - `core_settings/minimal`: nur `CanManageRoles`, sonst Nullwerte.
  - `server_config/server`: `Tab: "server"`, `Groups` aus `envGroups`, `CanRestart`, `CanLogs`,
    `RestartPending`, `Origin`, `Unifi.Can`, `Omada.Can`, `SNMP.Can`, ESPPDH und Ausfallschutz
    mit Daten (alle Reiter stehen im Markup – so deckt ein Fall alle Unter-Vorlagen ab).
  - `server_config/vpn_plain`: `Tab: "vpn"`, ohne Zusatzrechte, `FileWritable: false`.
  `NewFrame` bleibt überall `false`.
- [ ] Laufen lassen: `PDH_GOLDEN_UPDATE=1 go test ./internal/web -run TestClassicAdminContentUnchanged`
  (erzeugt die Goldens), danach ohne Variable: PASS.
- [ ] Prüfen, dass die Goldens „Core-Einstellungen“, „Verwaltung“, `rec-tabs`,
  „Server neu starten“ und mindestens fünf Knöpfe „Speichern“ enthalten (sonst fehlt ein Fall).
- [ ] Handbuch, Übersetzungen, Register: nichts (nur Test).
- [ ] Commit: `Wächter: Core- und Server-Einstellungen im klassischen Rahmen unverändert`

### Aufgabe 2: Baustein – Zahlen ausblenden, Blatt-Symbol, Filter nur im Baum, dritter Anbieter

**Files:**
- Modify: `internal/web/tree_frame.go`, `web/templates/widgets/work_tree.gohtml`,
  `web/static/ui/pdh-tree.js`, `web/static/ui/worktree.css`, `internal/web/handler.go`
  (`BaseData`, `SideTree`)
- Create: `internal/web/settings_types.go`, `internal/web/settings_types_test.go`

**Interfaces:**
- Produces:
  ```go
  // tree_frame.go – Felder ergänzen
  type treeLeaf struct { /* bisher */ ; Icon string }                     // "" = kein Symbol
  type treeNode struct { /* bisher */ ; NoCount bool }                    // Zahl nicht zeigen
  type treeView struct { /* bisher */ ; NoCounts bool; FilterLocal bool }
  type treeAssembleInput struct { /* bisher */ ; NoCounts bool }          // setzt NoCount überall

  // settings_types.go
  type settingsSel struct{ Leaf, Group string } // z. B. "srv:mail", "g:mail"
  type settingsFrame struct {
      Tree    *treeView
      Sel     settingsSel
      Section string // Abschnitt der Core-Einstellungen ("" = Cockpit) – nur auf /core/settings
      Form    bool   // gezeigter Abschnitt/Reiter hat mindestens ein Einstellformular
      Cockpit bool   // Mitte zeigt das Cockpit (ab Aufgabe 12)
  }
  // handler.go
  type BaseData struct { /* bisher */ ; Settings *settingsFrame }
  func (b BaseData) SideTree() *treeView // Work, sonst Stock, sonst Settings.Tree, sonst nil
  ```

- [ ] **Tests zuerst:**
  - `TestAssembleTreeNoCountsDefault`: ohne `NoCounts` ist an keinem Knoten `NoCount` gesetzt
    (Vorgänge und Lager unverändert); mit `NoCounts` an allen, auch an Kindern und am Knoten
    „ohne …“.
  - `TestWorkTreeTemplateSettingsMarks`: `work-tree` mit `treeView{NoCounts: true,
    FilterLocal: true}` und einem Blatt `Icon: "ti-mail"` → kein `class="wt-n"`,
    `data-wt-filter="local"`, `<i class="ti ti-mail"`; ohne die Felder → wie bisher
    (`data-wt-filter=""`, Zahlen da).
  - `TestSideTreeSettings`: `BaseData{Settings: &settingsFrame{Tree: &v}}.SideTree() == &v`; mit
    `Work` gesetzt gewinnt `Work`; `Settings` mit `Tree == nil` → `nil`.
  - `TestTreeScriptLocalFilter`: `uiFile(t, "pdh-tree.js")` enthält `=== 'local'`, und Enter
    wird bei `local` wie bei `nodes` abgefangen (Zeichenkette `localOnly`).
- [ ] Laufen lassen: `go test ./internal/web -run 'TestAssembleTreeNoCounts|TestWorkTreeTemplateSettingsMarks|TestSideTreeSettings|TestTreeScriptLocalFilter'` → FAIL.
- [ ] **Bauen:**
  - `assembleTree`: in `build` und beim Knoten „ohne …“ `NoCount: in.NoCounts`.
  - `work_tree.gohtml`: Zahl der Wurzel (Zeile 28) in `{{if not .NoCounts}}…{{end}}`, Zahl im
    Knoten (Zeile 46) in `{{if not .NoCount}}…{{end}}`; im Blatt vor dem Titel
    `{{with .Icon}}<i class="ti {{.}}" aria-hidden="true"></i>{{end}}`; Zeile 21
    `data-wt-filter="{{if .FilterNodes}}nodes{{else if .FilterLocal}}local{{end}}"`. Inline, so
    dass Vorgangs- und Lagerbaum dieselben Bytes erzeugen.
  - `pdh-tree.js`: `var localOnly = byNodes || (!!filt && filt.getAttribute('data-wt-filter') === 'local');`
    und Zeile 209 `localOnly` statt `byNodes`.
  - `settings_types.go`, `BaseData.Settings`, `SideTree()`.
  - `worktree.css`: Blatt-Symbol mit Abstand `var(--sp-1)`, Farbe `var(--muted)`.
- [ ] Laufen lassen: dieselben Tests PASS; `go test ./internal/web -run 'Tree|Classic'` PASS.
- [ ] Handbuch, Übersetzungen, Register: nichts (ohne Anbieter keine sichtbare Änderung).
- [ ] Commit: `Baum-Baustein: ohne Zahlen, Symbol am Blatt, Filter nur im Baum, Einstellungen als dritter Anbieter`

### Aufgabe 3: Register der Einstellgruppen, Rechte je Abschnitt, Aufbau des Baums

**Files:**
- Create: `internal/web/settings_tree.go`, `internal/web/settings_tree_test.go`

**Interfaces:**
- Consumes: `treeFlat`, `treeLeaf`, `assembleTree`, `navDefByKey`, `envGroups`.
- Produces:
  ```go
  // settingsCan: was die Person darf – einmal je Anfrage berechnet (Aufgabe 4).
  type settingsCan struct {
      ManageRoles, ManageUsers, ServerConfig, PKI, FieldSets bool
      Defaults, SetupEdit, DowntimeEdit                      bool
      Unifi, Omada, SNMP                                     bool // Bedingungen der Reiter
      Nav func(navKey string) bool                           // navDef.show(b) des Eintrags
  }
  type settingsLeafDef struct {
      Key, Label, Icon string // Key: "core:faelligkeiten" | "srv:mail" | "nav:backup" | "page:pki"
      Href string
      Show func(c settingsCan) bool
  }
  type settingsGroupDef struct {
      Key, Label, Icon string // "g:allgemein" …
      Leaves []settingsLeafDef
  }
  var settingsGroups []settingsGroupDef // Reihenfolge = Tabelle
  var coreSectionKeys = []string{"vorgaben", "faelligkeiten", "verantwortliche", "abschluss",
      "easy", "abmelden", "push", "updates", "betriebssystem", "nextcloud", "ruestzeiten",
      "stillstaende", "terminal", "leitstand"}
  func coreSectionAllowed(key string, c settingsCan) bool // eine Quelle für Baum, Seite, Karte, Nav
  func settingsLeafVisible(key string, c settingsCan) bool
  func settingsAny(c settingsCan) bool                     // mindestens ein Blatt sichtbar
  func settingsLeafFor(path string, q url.Values) (leaf string, ok bool)
  func buildSettingsTree(c settingsCan, sel settingsSel, lang string) treeView
  ```

- [ ] **Tests zuerst:**
  - `TestSettingsTreeCoversAdminArea`: jeder Eintrag von `navAreaDefs` im Bereich
    `verwaltung` außer `users`, `orgunits`, `orgchart`, `roles`, `core`, `serverconfig` genau
    einmal als `nav:<key>`; jede Gruppe aus `envGroups` genau einmal als `srv:<key>`; dazu
    `srv:branding`, `srv:passwords`, `srv:vpn`, `srv:unifi`, `srv:omada`, `srv:snmp`,
    `srv:esppdh`, `srv:dr`; jeder Schlüssel aus `coreSectionKeys` genau einmal als `core:<key>`;
    dazu `page:pki`, `page:microsoft`, `page:grafana`, `page:drives`, `page:fieldsets`. Kein
    Schlüssel doppelt.
  - `TestSettingsLeafMatch`: Pfad+Abfrage → Blatt: `/core/settings?abschnitt=push` →
    `core:push`; `/core/settings` → `""`, `ok=true`; `/core/settings?abschnitt=unsinn` → `""`,
    `ok=true`; `/admin/server-config` → `srv:server`; `?tab=mail` → `srv:mail`;
    `/admin/server-config/save` → `srv:server`; `/core/settings/pki` → `page:pki`;
    `/admin/dienste/123` → `nav:services-admin`; `/admin/gestaltung/seitenaufbau` →
    `nav:ui-layout`; `/admin/backup` → `nav:backup`; `/tickets`, `/users`, `/admin/roles` →
    `ok=false`.
  - `TestCoreSectionRights`: Tabelle Recht → erlaubte Abschnitte: nur `Defaults` → genau
    `vorgaben`; nur `SetupEdit` → `ruestzeiten`; nur `DowntimeEdit` → `stillstaende`; nur
    `ManageUsers` → `terminal`; nur `ManageRoles` → alle übrigen zehn; alles → alle 14.
  - `TestSettingsTreeRights`: `settingsCan{}` → keine Gruppe, `Total` 0, `settingsAny` falsch;
    nur `ManageRoles` → Blätter der Tabelle mit diesem Recht, keine `srv:`-Blätter; `ServerConfig`
    ohne `Unifi` → kein `srv:unifi`; nur `SetupEdit` → genau Gruppe „Betrieb & Geräte“ mit
    „Rüstzeiten“. Gruppen ohne sichtbares Blatt fehlen.
  - `TestSettingsTreeSelection`: `sel.Leaf="srv:mail"` → Blatt `Active`,
    `treeView.Selected == "srv:mail"`, `NoCounts`, `FilterLocal`, `Kind == "settings"`,
    `ListURL == "/core/settings"`.
- [ ] Laufen lassen: `go test ./internal/web -run 'TestSettings(TreeCoversAdminArea|LeafMatch|TreeRights|TreeSelection)|TestCoreSectionRights'` → FAIL.
- [ ] **Bauen:**
  - `settingsGroups` nach der Tabelle; Beschriftungen auf Deutsch im Code, übersetzt in
    `buildSettingsTree` über `tr(lang, …)`. `nav:`-Blätter nehmen `Href`, Symbol und Sicht aus
    `navDefByKey` (`Show = c.Nav(key)`).
  - `coreSectionAllowed`: `vorgaben` → `Defaults`; `ruestzeiten` → `SetupEdit`;
    `stillstaende` → `DowntimeEdit`; `terminal` → `ManageUsers`; übrige → `ManageRoles`.
  - `settingsLeafFor`: zuerst `/core/settings` (genau) mit `abschnitt` aus `coreSectionKeys`,
    dann `/admin/server-config` (und Unterpfade) mit `tab` (leer oder unbekannt = `server`),
    sonst das **längste** `Href`-Pfad-Präfix aller Blätter mit Grenze `/`.
  - `buildSettingsTree`: Gruppen als `treeFlat`, Blätter mit `Show(c)` und `Icon`;
    `assembleTree` mit `NoCounts: true`, `SelLeaf` = Blatt, `LeafLimit` 100 (nie gekürzt);
    `treeView`: `Kind "settings"`, `TreeLabel` = `tr(lang, "Einstellungen")`, `RootLabel` =
    `tr(lang, "Alle Einstellungen")`, `RootIcon "ti-settings"`, `FilterLocal`, `NoCounts`,
    `Selected`, `ListURL "/core/settings"` (Wurzel = Cockpit, F11).
- [ ] Laufen lassen: dieselben Tests PASS.
- [ ] **Übersetzungen:** neue Gruppen- und Blattnamen (u. a. „Alle Einstellungen“, „Anmeldung &
  Sicherheit“, „Mail & Benachrichtigungen“, „Netzwerk & Fernzugang“, „Anbindungen“, „Updates &
  Sicherung“, „Betrieb & Geräte“, „Stammdaten & Gestaltung“, „Automatisch abmelden“,
  „Kennwortregeln“, „Schlüssel“, „PDH-Updates“, „Microsoft 365: Organisation“) anhängen,
  soweit noch nicht in `web/i18n/en.json`. `TestI18nCatalogsComplete` PASS.
- [ ] Handbuch, Register: nichts (noch nicht sichtbar).
- [ ] Commit: `Einstellbaum: feste Gruppen der Verwaltung, Rechte je Abschnitt, Aufbau ohne Datenbank`

### Aufgabe 4: Anbindung in `baseData`, Handy-Ansicht

**Files:**
- Create: `internal/web/settings_frame.go`, `internal/web/settings_frame_test.go`,
  `internal/web/settings_frame_integration_test.go`
- Modify: `internal/web/handler.go` (`baseData`, Block `if b.NewFrame`), `nav.go` (keine
  Änderung an `show`, nur Lesezugriff über `navDefByKey`)

**Interfaces:**
- Consumes: `settingsLeafFor`, `buildSettingsTree`, `coreSectionAllowed`, `h.canPKI`,
  `h.canManageFieldSets`, `h.setupCan`, `b.navCan`, `navDefByKey`.
- Produces:
  ```go
  func (h *Handler) settingsCanFor(r *http.Request, b *BaseData) settingsCan
  func (h *Handler) attachSettingsTree(r *http.Request, b *BaseData)
  func settingsTreeView(path string, q url.Values) string // "tree" | "detail"
  ```

- [ ] **Tests zuerst:**
  - `TestAttachSettingsTreeOnlyNewFrame` (ohne DB, Prüf-Haken wie in `work_frame_test.go`):
    `NewFrame=false` → `b.Settings == nil`; `NewFrame` + `/admin/backup` →
    `Settings.Sel.Leaf == "nav:backup"`; `?embed=1` → `nil`; `/tickets` → `nil`; `b.Work`
    gesetzt → `nil`; `/core/settings?abschnitt=push` ohne `ManageRoles` → `Section == ""`.
  - `TestSettingsTreeViewMobile`: `/core/settings` ohne Abfrage → `tree`; mit `abschnitt` oder
    `notice` → `detail`; `/admin/backup` → `detail`; jede Seite mit `baum=1` → `tree`;
    `BackURL` = aktueller Pfad + `?baum=1`.
  - `TestSettingsTreeRightsIntegration` (`-tags integration`, `newSREnv(t)` wie
    `stock_frame_integration_test.go`, Benutzer mit `ui_frame='new'`): Person mit nur
    `system.backup` ruft `/admin/backup` → `data-wt-kind="settings"`, Blatt „Datensicherung“,
    kein `abschnitt=faelligkeiten`; Person mit `system.manage_roles` ruft `/core/settings` →
    Core-Blätter da, kein `tab=mail`; gleiche Person klassisch → kein `class="wt-tree"`.
- [ ] Laufen lassen → FAIL (Einheits- und Integrationstests).
- [ ] **Bauen:**
  - `settingsCanFor`: `ManageRoles = b.CanManageRoles`, `ManageUsers = b.CanManageUsers`,
    `ServerConfig = b.CanServerConfig`, `PKI = h.canPKI(r)`, `FieldSets =
    h.canManageFieldSets(r)`, `Defaults = b.navCan(permDefaults)`, `SetupEdit =
    h.setupCan(r, permSetupEdit, "")`, `DowntimeEdit = b.navCan(permDowntimeEdit)`,
    `Unifi`/`Omada`/`SNMP` nach den Bedingungen von `Unifi.Can`, `Omada.Can`, `SNMP.Can`
    (Quelltext ansehen, dieselben Aufrufe), `Nav = func(k) bool { d, ok := navDefByKey(k); return ok && d.show(b) }`.
  - `attachSettingsTree`: Abbruch, wenn nicht `NewFrame`, `Work`/`Stock` gesetzt, `embed=1`
    oder `settingsLeafFor` nicht trifft. Sonst Baum, `View`, `BackURL`, `Section` (nur auf
    `/core/settings` und nur wenn `coreSectionAllowed`, sonst `""`) setzen. Nicht das Band
    bauen – das macht `baseData` gleich danach.
  - `baseData`: im Block `if b.NewFrame` direkt vor `b.Ribbon = ribbonFor(&b)` der Aufruf.
  - `ribbonFor`: Rückfall-Reiter „seite“ auch bei `b.Settings != nil` (wie `Work`/`Stock`,
    Zeilen 156–160), damit das Band der Seite auch an Einstellseiten ohne eigenen Reiter hängt.
- [ ] Laufen lassen: alle Tests der Aufgabe PASS; `go test ./internal/web` PASS (auch Aufgabe 1).
- [ ] **Handbuch:** Kapitel `admin` (`web/templates/help.gohtml`, `id="admin"`), Kasten
  `.hb-howto` „Einstellungen finden (neue Oberfläche)“: links der Einstellbaum mit Gruppen; oben
  filtern; Klick zeigt die Seite in der Mitte; am Handy erst der Baum, „Zurück“ führt wieder hin;
  nur erlaubte Seiten stehen im Baum. Kapitel `server`: „In der neuen Oberfläche sind die Reiter
  Einträge im Einstellbaum links.“ `TestHelpCoversAllPages`, `TestHelpChaptersMatch` PASS.
- [ ] **Übersetzungen:** neue Texte anhängen. **Register:** nichts.
- [ ] Commit: `Einstellbaum im neuen Rahmen an allen Einstellseiten der Verwaltung`

### Aufgabe 5: Core-Einstellungen in Abschnitten, ohne Kacheln und ohne zweite Überschrift

**Files:**
- Modify: `internal/web/core_settings.go` (`CoreSettingsPageData`, `CoreSettingsPage`),
  `web/templates/core_settings.gohtml`
- Create: `internal/web/core_sections_test.go`

**Interfaces:**
- Produces:
  ```go
  type CoreSettingsPageData struct { /* bisher */ ; Section string; secOK map[string]bool }
  // Sec: Karte zeigen? Abschnitt passt ("" = alle) und secOK[key] (nil = alle erlaubt).
  func (d CoreSettingsPageData) Sec(key string) bool
  ```

- [ ] **Tests zuerst:**
  - `TestCoreSectionsInTemplate`: `core_settings.gohtml` enthält für jeden Schlüssel aus
    `coreSectionKeys` genau einmal `{{if $.Sec "<key>"}}` (für `updates` genau zweimal).
  - `TestCoreSettingsSectionRender`: `NewFrame: true, Section: "push"` → „Push-Benachrichtigungen
    aufs Handy“, nicht „Standard-Fälligkeiten“, nicht die Kachel-Karte, kein `<h1`,
    `origin_hint` und `Notice` stehen oben; `NewFrame: true, Section: ""` → alle Karten ohne
    Kachel-Karte und ohne `<h1` (Zwischenstand bis Aufgabe 12, dort Cockpit).
  - `TestClassicAdminContentUnchanged` PASS.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - `Sec`: `(d.Section == "" || d.Section == key) && (d.secOK == nil || d.secOK[key])`.
  - `CoreSettingsPage`: `data.Section = data.Settings.Section`, wenn `data.Settings != nil`.
  - Vorlage: Zeile 4 `{{if not .NewFrame}}<h1 …>…</h1>{{end}}`; Kachel-Karte Zeilen 11–29 in
    `{{if not .NewFrame}}…{{end}}`; jede Karte mit `{{if $.Sec "<key>"}}` am Anfang derselben
    Zeile wie ihr öffnendes `<div class="card"` und `{{end}}` direkt hinter dem schließenden
    `</div>` – nur so bleiben die Bytes gleich. Karten mit eigener Bedingung bekommen die
    Abschnitt-Bedingung außen herum. Zuordnung: Standards für alle → `vorgaben`; GitHub-Updates
    (samt Rückfrage, Verbund) und Automatische Update-Prüfung → `updates`; `os-update-card` →
    `betriebssystem`; Nextcloud-Updates → `nextcloud`; Fälligkeiten → `faelligkeiten`;
    Verantwortliche → `verantwortliche`; Rüstzeiten → `ruestzeiten`; Stillstände →
    `stillstaende`; Easy-Mode → `easy`; Terminal → `terminal`; Auto-Logout → `abmelden`; Push
    → `push`; Leitstand → `leitstand`; Abschluss → `abschluss`.
- [ ] Laufen lassen → PASS; `go test ./internal/web -run 'Classic|Core|Help|I18n'` PASS.
- [ ] **Handbuch:** Kapitel `versions`: „Update prüfen“ steht in der neuen Oberfläche unter
  Einstellbaum › Updates & Sicherung › PDH-Updates. Kapitel `drives`: Weg „Einstellbaum ›
  Anbindungen › Netzlaufwerke“ ergänzen; der Weg über die Kachel gilt nur klassisch (Satz
  anpassen, nicht löschen).
- [ ] Übersetzungen: keine neuen Texte. Register: nichts.
- [ ] Commit: `Core-Einstellungen: ein Abschnitt je Blatt, ohne Kacheln und zweite Überschrift`

### Aufgabe 6: Abschnitt bleibt nach dem Speichern

**Files:**
- Create: `internal/web/core_back.go`, `internal/web/core_back_test.go`
- Modify: die Dateien aus „Befunde und Risiken“ (nur die Weiterleitungen),
  `web/static/ui/pdh-tree.js`

**Interfaces:**
- Produces:
  ```go
  // coreSettingsBack: Ziel nach dem Speichern. target beginnt mit "/core/settings"; ist im
  // Formular "abschnitt" ein bekannter Schlüssel (coreSectionKeys), kommt er als ?abschnitt=
  // dazu (vor einem #Anker, neben vorhandenen Parametern). Sonst target.
  func coreSettingsBack(r *http.Request, target string) string
  ```

- [ ] **Tests zuerst:**
  - `TestCoreSettingsBackKeepsSection`: Formular `abschnitt=push`, Ziel
    `/core/settings?notice=Gespeichert#push` →
    `/core/settings?abschnitt=push&notice=Gespeichert#push`; unbekannter Schlüssel, leerer Wert,
    `abschnitt=//evil.example` → unverändert; Ziel ohne `/core/settings`-Anfang → unverändert.
  - `TestCoreRedirectsKeepSection`: Quelltext-Wächter über `internal/web/*.go` ohne `_test.go`:
    kein `Redirect(w, r, "/core/settings` mehr außer in `coreSettingsBack`; jede Fundstelle ruft
    `coreSettingsBack(r, …)` (auch `SettingsWeb`, Ziel `/core/settings#autologout`).
  - `TestTreeScriptSectionField`: `pdh-tree.js` hängt `abschnitt` an POST-Formulare in
    `.wt-main` nur bei `data-wt-kind="settings"` an (Zeichenkette `name = 'abschnitt'`).
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** `coreSettingsBack` mit `url.Parse`; alle Fundstellen
  `http.Redirect(w, r, coreSettingsBack(r, "<bisheriges Ziel>"), <Code>)`; `pdh-tree.js` hängt
  beim `submit` eines POST-Formulars in `.wt-main` ein verstecktes Feld `abschnitt` an, wenn die
  Adresse eins hat und das Formular noch keins trägt.
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] Handbuch, Übersetzungen, Register: nichts.
- [ ] Commit: `Core-Einstellungen: nach dem Speichern bleibt der Abschnitt offen`

### Aufgabe 7: Server-Einstellungen ohne Reiterleiste

**Files:**
- Modify: `web/templates/server_config.gohtml`
- Create: `internal/web/server_config_frame_test.go`

**Interfaces:**
- Consumes: `ServerConfigData.Tab`, `.CanRestart`, `.CanLogs`, `.RestartPending`, `.NewFrame`.

- [ ] **Tests zuerst:**
  - `TestServerConfigNewFrame`: `NewFrame: true, Tab: "mail"` → kein `class="rec-tabs"`, kein
    `<h1`, kein `action="/admin/server-config/restart"`, kein Zurück-Knopf; `origin_hint`,
    Hinweis zur Einstellungsdatei und Meldungen (`.Msg`, `.Err`, `.RestartPending`) bleiben;
    genau der Reiter `mail` trägt `class="rec-pane active"`, alle anderen nicht.
  - `TestClassicAdminContentUnchanged` PASS.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** Zeile 31 (Zurück), 33 (`<h1>`), 37–41 (Neustart-Formular) und 58–69
  (`.rec-tabs`) je inline in `{{if not .NewFrame}}…{{end}}`; Reiter-Hülle
  `class="rec-pane{{if and $.NewFrame (eq $.Tab .Key)}} active{{end}}"` (ebenso bei den
  festen Reitern `branding`, `passwords`, `vpn`, `unifi`, `omada`, `snmp`, `esppdh`, `dr` mit
  ihrem Schlüssel) – klassisch dieselben Bytes, weil der Zusatz nur im neuen Rahmen entsteht.
- [ ] Laufen lassen → PASS.
- [ ] **Handbuch:** Kapitel `server`: Kasten „So geht's (neue Oberfläche)“ – Bereich Verwaltung
  › Einstellbaum › Gruppe wählen (z. B. „Mail & Benachrichtigungen › E-Mail“), Werte ändern,
  Speichern oben im Menüband (Text gilt ab Aufgabe 10; bis dahin auch unten im Formular – der
  Satz wird in Aufgabe 10 berichtigt). Kapitel `ausfallschutz` und `spiegelbetrieb`: Weg
  „Einstellbaum › Server › Ausfallschutz“ ergänzen.
- [ ] Übersetzungen, Register: nichts.
- [ ] Commit: `Server-Einstellungen: Reiter als Blätter im Einstellbaum, ohne Reiterleiste`

### Aufgabe 8: Einzelrechte – jede Person sieht genau ihre Abschnitte

**Files:**
- Modify: `internal/web/core_settings.go` (`CoreSettingsPage`), `internal/web/nav.go` (Eintrag
  `core`: `show`), `internal/web/handler.go` (`BaseData.CanCoreSettings` in `baseData`),
  `web/templates/core_settings.gohtml` (nur falls eine Karte noch außen `CanManageRoles`
  voraussetzt), `internal/web/ribbon.go` (`areaSettings`, Verweis `set-defaults`), alle Stellen
  mit `/core/settings#…` im Go-Code und in Vorlagen außerhalb `core_settings.gohtml`
- Create: `internal/web/core_rights_test.go`, `internal/web/core_rights_integration_test.go`

**Interfaces:**
- Consumes: `coreSectionAllowed`, `settingsCanFor`, `CoreSettingsPageData.secOK`.
- Produces:
  ```go
  type BaseData struct { /* bisher */ ; CanCoreSettings bool } // mindestens ein Core-Abschnitt
  func (h *Handler) coreSectionsFor(r *http.Request, b *BaseData) map[string]bool // Schlüssel → erlaubt
  ```

- [ ] **Tests zuerst:**
  - `TestCoreSettingsSingleRightsIntegration` (`-tags integration`, klassisch und neu, je eine
    Person): nur `setup.edit` → Seite 200, Karte „Rüstzeiten“ da, keine andere Karte, keine
    Kachel-Karte, kein Update-Stand, keine Abteilungsliste; nur `downtime.edit` → nur
    „Stillstände“; nur `system.manage_users` → nur „Anlagenterminal“; nur `system.defaults` →
    nur „Standards für alle“; ohne eines davon → Weiterleitung auf `/` (klassisch) bzw. Cockpit
    nur mit anderem Blatt (neu, ab Aufgabe 12; bis dahin `/`); mit `system.manage_roles` und
    allen Einzelrechten → Inhalt wie vorher (Vergleich mit dem Golden-Fall `full` über die
    gleiche Datenfüllung).
  - `TestCoreWriteRoutesKeepChecks`: Tabelle aller Schreibwege der Core-Abschnitte mit dem
    Recht, das sie verlangen – `/core/settings` (Update-Prüfung), `/core/settings/due-dates`,
    `/core/settings/infra-responsible`, `/core/settings/completion`,
    `/core/settings/easy-mode`, `/core/settings/board-pick`, `/core/settings/push`,
    `/core/settings/check-update`, `/core/settings/install-update`, `/core/settings/nextcloud/*`,
    `/admin/settings` → `system.manage_roles`; `/core/settings/terminal` →
    `system.manage_users`; `/core/settings/defaults` → `system.defaults`; `setup-web` →
    `setup.edit`; `downtime-web` → `downtime.edit`; `/core/settings/os-update/*` →
    `system.os_update`. Je Route mit einer Person **ohne** dieses Recht, aber mit einem anderen
    Einzelrecht: 403 bzw. Weiterleitung ohne Änderung (Wert in der Datenbank vorher = nachher).
  - `TestNavCoreShowsForSingleRights`: Eintrag `core` in `nav.go` sichtbar mit
    `CanCoreSettings`, unsichtbar ohne.
  - `TestAreaSettingsNoDeadEnd`: `permDefaults` → Eintrag `set-defaults` mit
    `Href "/core/settings?abschnitt=vorgaben"`; ohne → kein Eintrag.
  - `TestNoCoreSettingsHashLinks`: Quelltext-Wächter – kein `/core/settings#` mehr in
    `internal/web/*.go` und `web/templates/**` außer in `core_settings.gohtml` (eigene `id`s).
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - `coreSectionsFor`: je Schlüssel `coreSectionAllowed(key, h.settingsCanFor(r, b))`.
  - `baseData`: `CanCoreSettings` = irgendein Wert aus `coreSectionsFor` wahr (nur dort
    berechnen, wo `navCan` schon steht; einmal je Anfrage).
  - `CoreSettingsPage`: Prüfung `canManageRoles` → `CanCoreSettings`; im neuen Rahmen ab
    Aufgabe 12 zusätzlich `settingsAny` (Cockpit). `data.secOK = coreSectionsFor(…)`; Laden
    von Update-Stand, Agent, Vergleich, Rückfrage, `DepartmentOptions`, `NC`, `OS` nur, wenn
    `secOK` den zugehörigen Abschnitt erlaubt (Update/Agent/Rückfrage → `updates`,
    `DepartmentOptions` → `abschluss`, `NC` → `nextcloud`, `OS` → `betriebssystem`). Mit allen
    Rechten bleibt alles wie vorher geladen.
  - Kachel-Karte (klassisch) nur mit `CanManageRoles` (inline `{{if .CanManageRoles}}`, bei
    vollen Rechten dieselben Bytes).
  - Jede Schreibroute aus dem Test einzeln lesen; fehlt eine Prüfung oder prüft sie nur die
    Seite, die eigene Prüfung ergänzen (heute geprüft: `completion.go` 703, `core_settings.go`
    271/286/315/351, `easy_mode.go` 389, `global_dashboard_actor.go` 123, `maint_window.go` 389,
    `nextcloud_updates.go` 175/209/232, `push.go` 757, `terminal_settings.go` 114,
    `SettingsWeb` 4498, `user_defaults.go` über `canSetDefaults`, Gate-Regeln für `setup-web`,
    `downtime-web`, `os-update`).
  - `nav.go` Eintrag `core`: `show` = `b.CanCoreSettings`.
  - `areaSettings` (Bereich `start`): Bedingung `b.navCan(permDefaults)`, Adresse
    `/core/settings?abschnitt=vorgaben`.
  - Verweise `/core/settings#<anker>` im Code auf `?abschnitt=<schlüssel>` umstellen (Tabelle in
    F12).
- [ ] Laufen lassen → PASS; `go test ./internal/web` und `go test -tags integration ./internal/web -run 'Core'` PASS.
- [ ] **Handbuch:** Kapitel `admin`: Satz „Wer nur einzelne Rechte hat (z. B. Rüstzeiten
  einstellen), sieht in den Core-Einstellungen genau diese Abschnitte.“ Kapitel „Administration“
  Rechte-Teil: kein neues Recht, nur Hinweis.
- [ ] **Änderungsprotokoll** (für Aufgabe 14 merken): `### Sicherheit` – „Core-Einstellungen
  zeigen Personen mit Einzelrechten nur ihre Abschnitte; Update-Stand und Abteilungsliste
  bleiben der Verwaltung vorbehalten.“
- [ ] Übersetzungen: nichts Neues aus Go. Register: nichts.
- [ ] Commit: `Core-Einstellungen: Abschnitte nach Einzelrecht, Verweis „Startseite-Vorgaben“ ohne Sackgasse`

### Aufgabe 9: Menüband der Einstellseiten – Speichern, Verwerfen, Nachfrage, Seiten-Tasten, Suche

**Files:**
- Modify: `internal/web/page_actions.go`, `internal/web/ribbon.go` (`ribbonActions`),
  `web/static/ui/pdh-frame.js`, `web/static/ui/pdh-edit.js`, `web/templates/frame.gohtml`
  (eine Zeile), `web/templates/base.gohtml` (`pdh-boot`, Teil `"t"`),
  `web/templates/core_settings.gohtml` und `web/templates/server_config.gohtml` (Merkmal am
  Formular), `internal/web/palette.go`
- Create: `internal/web/settings_ribbon.go`, `internal/web/settings_ribbon_test.go`,
  `web/static/ui/pdh-settings.js`, `internal/web/settings_script_test.go`

**Interfaces:**
- Produces:
  ```go
  func pageActionsByPage(b *BaseData) pageActs           // bisheriger switch, unverändert
  func settingsBandGroups(b *BaseData) []ribbonGroup     // „Abschnitt“ (+ „Seite“)
  func settingsLeafHasForm(leaf string) bool              // Einstellformular vorhanden (F1)
  func paletteSettings(c settingsCan, lang, q string, max int) []paletteItem
  ```
  ```js
  // pdh-edit.js – Ergänzung
  pdhEdit.commit()          // Schritte als gespeichert markieren, ohne Rückgängig, cur bleibt
  // Merkmal data-edit-free: Eingaben darin sind keine Schritte, Absenden wird bewacht
  // pdh-settings.js
  window.pdhSettings = { save: function () {}, reset: function () {} }
  ```
  Neue Aktionen in `ribbonActions` und `pdh-frame.js`: `"settings-save"`, `"settings-reset"`.

- [ ] **Tests zuerst:**
  - `TestSettingsBandSave`: `b.Settings.Form=true` → Gruppe „Abschnitt“ mit „Speichern“
    (`Primary`, Aktion `settings-save`) und „Verwerfen“ (`settings-reset`) ohne `Why`;
    `core:vorgaben` (`Form=false`) → beide grau, `Why` = „Dieser Abschnitt hat nur Aktionen –
    nichts zu speichern.“; `nav:`/`page:`-Blatt → grau, `Why` = „Diese Seite speichert noch
    über ihre eigenen Knöpfe.“; `b.Settings == nil` → Band wie `pageActionsByPage` (Vergleich
    für `dashboard`, `ui-layout`, `leitstand`).
  - `TestSettingsLeafHasForm`: wahr für alle `envGroups`-Reiter, `srv:passwords`,
    `srv:branding`, `srv:dr`, `srv:vpn`, `srv:esppdh`, `srv:unifi`, `srv:omada`, `srv:snmp` und
    alle `core:`-Abschnitte außer `vorgaben`; falsch für `core:vorgaben`, `nav:*`, `page:*`.
    (Liste vor dem Bauen an den Vorlagen prüfen und hier festschreiben.)
  - `TestSettingsBandServerConfig`: `server-config` mit `CanRestart` → Gruppe „Seite“ mit
    „Server neu starten“ (`rec-post` an `/admin/server-config/restart`, `Confirm` = Text aus
    `server_config.gohtml` Zeile 37–41); ohne `CanRestart` grau mit Grund; mit `CanLogs`
    „Protokoll ansehen“ (`/admin/server-config/logs`). Core-Einstellungen mit `CanCode`:
    „Quellcode“ (`/code/`, `Blank`) und je `AdminTools`-Eintrag ein Verweis.
  - `TestRibbonActionsSettings`: beide Aktionen in `ribbonActions` und als
    `'settings-save': function` bzw. `'settings-reset': function` in `pdh-frame.js`.
  - `TestSettingsFormMarked`: in `core_settings.gohtml` trägt jedes Einstellformular
    `{{if $.NewFrame}} data-settings-form="…"{{end}}` inline im `<form`-Tag; in
    `server_config.gohtml` das Formular `#sc-{{.Key}}`, `password-policy`, die drei
    Erscheinungsbild-Formulare (Farben, Zeitstrahl, Einstellungen); Klassisch-Golden unverändert.
  - `TestSettingsScriptBehaviour` (Node, Muster `TestBookScriptBehaviour`, kleines DOM-Gerüst):
    (a) Seite mit einem Einstellformular, keine Änderung → `pdhSettings.save()` meldet „Keine
    Änderungen zu speichern.“ und sendet nichts; (b) Feld geändert → `save()` ruft
    `reportValidity`, `pdhEdit.commit`, `requestSubmit` genau einmal; (c) ungültiges Pflichtfeld
    → nichts gesendet, Schritte bleiben; (d) `reset()` → Feld wieder alt, `pdhEdit.cancel`
    gerufen; (e) Klick auf einen Link mit Änderung → Nachfrage, „Speichern“ sendet das Formular,
    die Navigation unterbleibt; (f) Eingabe in einem Formular ohne `data-settings-form` →
    kein Schritt (`data-edit-free`), dessen Absenden mit offener Änderung → Nachfrage;
    (g) Abschnitt `#autologout` in der Adresse → Umleitung auf `?abschnitt=abmelden` (F12);
    (h) Testen-Knopf (`hx-post`) im Einstellformular löst keinen Wächter aus.
  - `TestSettingsAnchorMap`: Tabelle der Anker in `pdh-settings.js` = `id`s der Karten in
    `core_settings.gohtml` (`defaults`, `setup`, `downtime`, `terminal-idle`, `autologout`,
    `push`, `nextcloud-updates`), Ziel je ein Schlüssel aus `coreSectionKeys`.
  - `TestPaletteSettings`: „abmeld“ mit `ManageRoles` → Treffer „Automatisch abmelden“,
    Adresse `/core/settings?abschnitt=abmelden`; ohne Recht kein Treffer; nur `SetupEdit` →
    „Rüstzeiten“.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - `pageActions`: nach `Work`/`Stock` `pa := pageActionsByPage(b)`; bei `b.Settings != nil`
    `pa.Band = append(settingsBandGroups(b), pa.Band...)`. `Form` setzt `attachSettingsTree`
    über `settingsLeafHasForm`.
  - `pdh-edit.js`: `commit` (steps leeren, `paint()`, `cur` bleibt) und `data-edit-free` in den
    Listenern `focusin`/`change` (keine Schritte), Absende-Wächter unverändert.
  - `pdh-settings.js` (nur mit `Settings` geladen): beim Laden Anker umleiten (F12);
    `pdhEdit.begin({name: <Titel des Abschnitts>, save: …, discard: …})`; alle Formulare in
    `.wt-main` ohne `data-settings-form` bekommen `data-edit-free`; je Einstellformular
    „geändert“ merken (`input`/`change`). `save` sucht das Ziel (F4; in Server-Einstellungen nur
    im aktiven `.rec-pane`), prüft `reportValidity`, ruft `pdhEdit.commit()` und
    `requestSubmit()` und gibt ein nie erfülltes Versprechen zurück (die Seite wechselt);
    ungültig → `false` (Fenster der Nachfrage bleibt offen). `reset`: `pdhEdit.cancel()` und
    `form.reset()` aller geänderten Formulare.
  - `pdh-frame.js`: `'settings-save': function () { window.pdhSettings && window.pdhSettings.save(); }`,
    `'settings-reset'` entsprechend.
  - `frame.gohtml`: `{{if .Settings}}<script src="{{uiURL "pdh-settings.js"}}" defer></script>{{end}}`
    nach `pdh-edit.js` (Schreibweise der Nachbarzeilen übernehmen).
  - Texte für `pdhT` im `"t"`-Teil von `pdh-boot`: „Keine Änderungen zu speichern.“, „Auch
    ‚%s‘ hat ungespeicherte Änderungen – Speichern sichert immer nur einen Teil.“, „‚%s‘ wird
    gespeichert. Die Änderungen in ‚%s‘ gehen dabei verloren. Weiter?“ (die beiden letzten für
    Aufgabe 10 schon anlegen).
  - Palette: `paletteSettings` dort einhängen, wo `paletteParts` hängt; Treffer wie
    `palettePartItems` gebaut; `settingsCan` mit `h.settingsCanFor(r, &b)`.
  - Formular-Merkmal `data-settings-form` in beiden Vorlagen (Titel = Kartenüberschrift bzw.
    Reitername).
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] **Handbuch:** Kapitel `admin` – Kasten aus Aufgabe 4 ergänzen: „Speichern“ und
  „Verwerfen“ oben im Menüband gelten für den gezeigten Abschnitt; Strg+Z nimmt die letzte
  Eingabe zurück; wer mit ungespeicherten Änderungen weggeht, wird gefragt; Strg+K findet auch
  Einstellseiten. Kapitel `server`: „Server neu starten“ und „Protokoll ansehen“ stehen im
  Menüband.
- [ ] **Übersetzungen:** „Abschnitt“, „Seite“, „Verwerfen“, die drei `Why`-Texte, „Quellcode“,
  „Protokoll ansehen“, „Server neu starten“ und die `pdhT`-Texte, soweit neu, anhängen.
- [ ] Register: nichts.
- [ ] Commit: `Einstellseiten: Speichern, Verwerfen und Nachfrage im Menüband, Einstellungen in Strg+K`

### Aufgabe 10: Speichern nur im Menüband

**Files:**
- Modify: `web/templates/core_settings.gohtml`, `web/templates/server_config.gohtml`,
  `web/templates/widgets/os_update_card.gohtml`, `widgets/dr.gohtml`, `widgets/vpn.gohtml`,
  `widgets/esppdh_settings.gohtml`, `widgets/snmp.gohtml`, `widgets/unifi.gohtml`,
  `widgets/omada.gohtml` (Dateinamen vor dem Bauen nachsehen), die Go-Typen ihrer Sichten
  (Feld `NewFrame`, gesetzt in `CoreSettingsPage` bzw. `ServerConfigPage`),
  `web/static/ui/pdh-settings.js`
- Create: `internal/web/settings_saveonly_test.go`

**Interfaces:**
- Produces: Feld `NewFrame bool` in den Sichten der Unter-Vorlagen (z. B. der Typ hinter
  `.OS`, `.Unifi`, `.Omada`, `.SNMP`, ESPPDH, Ausfallschutz, VPN – Namen im Code nachsehen).

- [ ] **Tests zuerst:**
  - `TestSettingsSaveOnlyInBand`: Core- und Server-Einstellungen mit allen Rechten im neuen
    Rahmen rendern → in keinem `form[data-settings-form]` ein Absende-Knopf mit Beschriftung
    „Speichern“ (auch nicht `icon-button` mit `Action "save"`); die Aktionsknöpfe bleiben:
    „Update prüfen“, „Update installieren“, „Testen“, „Prüfen“, VPN „Hinzufügen“, „Jetzt
    sichern“ (Ausfallschutz), „Zertifikat …“, „Meine als Standard“ (Zählung vorher/nachher je
    Beschriftung gleich außer „Speichern“).
  - `TestSettingsMarkedEverywhere`: jedes Formular, das im klassischen Rahmen einen Knopf
    „Speichern“ hat, trägt im neuen Rahmen `data-settings-form` (sonst bliebe es ohne
    Speichern-Weg).
  - `TestSettingsScriptBehaviour` erweitert: (i) zwei markierte Formulare, beide geändert →
    beim zweiten Statusmeldung „Auch ‚…‘ …“; `save()` fragt mit `window.confirm` und sendet bei
    „OK“ das Formular mit dem Fokus (sonst das zuletzt geänderte), bei „Abbrechen“ nichts;
    (j) Enter in einem Textfeld eines Einstellformulars ruft denselben Weg wie `save()`;
    (k) der Haken „Verantwortliche“ sendet im neuen Rahmen nicht sofort.
  - `TestClassicAdminContentUnchanged` PASS (alle Knöpfe klassisch da).
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - Jeder Speichern-Knopf eines Einstellformulars inline in `{{if not $.NewFrame}}…{{end}}`
    (in Unter-Vorlagen `{{if not .NewFrame}}` über das neue Feld); ist ein Knopf wegen
    `FileWritable` gesperrt, bekommt das Formular `data-settings-why="<Grund>"` und das Band
    zeigt „Speichern“ grau mit diesem Grund (`pdh-settings.js` liest es beim Laden und setzt
    die Taste über die vorhandene Band-Schnittstelle grau; Name im Code nachsehen).
  - „Verantwortliche“: `onchange="this.form.submit()"` nur klassisch
    (`{{if not $.NewFrame}} onchange="…"{{end}}`).
  - Markierung der Formulare in den Unter-Vorlagen (wie Aufgabe 9).
  - `pdh-settings.js`: Warnung beim zweiten geänderten Teil, Rückfrage beim Speichern (F4),
    Enter-Weg (F7): `keydown` Enter in `input` (nicht `textarea`) eines markierten Formulars →
    `preventDefault` und `save()`.
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] **Handbuch:** Kapitel `admin` und `server`: Speichern steht in der neuen Oberfläche nur
  oben im Menüband (Satz aus Aufgabe 7 berichtigen); bei zwei geänderten Teilen erscheint ein
  Hinweis, gespeichert wird immer ein Teil; Aktionen wie „Testen“ oder „Update prüfen“ bleiben
  im Abschnitt.
- [ ] Übersetzungen: soweit neu. Register: nichts.
- [ ] Commit: `Einstellseiten: Speichern nur noch im Menüband, Aktionen bleiben im Abschnitt`

### Aufgabe 11: Raster der Startseite verallgemeinern (ohne sichtbare Änderung)

**Files:**
- Modify: `internal/web/dashboard_widgets.go`, `web/templates/widgets/dashboard_widgets.gohtml`,
  `web/static/ui/pdh-nav.js`
- Create: `internal/web/widget_board.go`, `internal/web/widget_board_test.go`,
  `internal/web/testdata/dashboard_grid.golden`

**Interfaces:**
- Produces:
  ```go
  type widgetBoard struct {
      Key        string // "start" | "cockpit"
      Base       string // "/dashboard" | "/core/settings/cockpit"
      Defs       []WidgetDef
      Categories []string
      Default    func() []WidgetInstance
      Load       func(h *Handler, ctx context.Context, uid string) []WidgetInstance  // eigene → Vorgabe
      Store      func(h *Handler, ctx context.Context, uid string, list []WidgetInstance) error // nil-Liste = zurücksetzen
  }
  var startBoard widgetBoard // heutige Startseite: widgetDefs, widgetCategories, userWidgets, users.dashboard_widgets
  func (wb widgetBoard) def(t string) (WidgetDef, bool)
  func sanitizeWidgetsFor(wb widgetBoard, in []WidgetInstance) ([]WidgetInstance, error)
  func (h *Handler) widgetViewsFor(r *http.Request, wb widgetBoard, can func(string) bool) ([]DashboardWidgetView, []WidgetCatalogGroup, string)
  func (h *Handler) widgetFragment(w http.ResponseWriter, r *http.Request, wb widgetBoard, can func(string) bool)
  func (h *Handler) widgetsSave(w http.ResponseWriter, r *http.Request, wb widgetBoard)
  ```
  Vorlage: `<div id="dw-root"{{with .WidgetBase}} data-dw-base="{{.}}"{{end}}>`; Skript nimmt
  `root.dataset.dwBase || '/dashboard'` für `…/w/`, `…/widgets`; die Notiz-Adresse bleibt
  `/dashboard/w/{id}/note` (Notizzettel gibt es nur auf der Startseite).

- [ ] **Tests zuerst:**
  - `TestDashboardGridUnchanged`: Startseite (`dw-grid`) mit festen Widgets, klassisch und neu,
    gegen das Golden aus dem **unveränderten** Stand (zuerst mit `PDH_GOLDEN_UPDATE=1` erzeugen
    und committen, dann bauen).
  - `TestSanitizeWidgetsForBoard`: `sanitizeWidgets(x) == sanitizeWidgetsFor(startBoard, x)`
    für die vorhandenen Testeingaben; ein Typ aus einem anderen Board wird verworfen.
  - `TestWidgetBoardScriptBase`: das Skript in `dashboard_widgets.gohtml` enthält keine feste
    `'/dashboard/w/'`- und `'/dashboard/widgets'`-Zeichenkette mehr außer über `dwBase`
    (Notiz-Adresse ausgenommen); `pdh-nav.js`: `pdhDashboardEdit` bearbeitet an Ort und Stelle
    nur, wenn `#dw-root` **kein** `data-dw-base` trägt.
  - Vorhandene Tests der Startseite (`go test ./internal/web -run 'Dashboard|Widget'`) PASS.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** Rümpfe von `sanitizeWidgets`, `dashboardWidgetViews`, `DashboardWidgetWeb`,
  `DashboardWidgetsSaveWeb` in die `…For`-Hilfen verschieben; die alten Funktionen rufen sie
  mit `startBoard` (gleiche Antworten, gleiche Fehlertexte). `DashboardData` bekommt kein neues
  Pflichtfeld – `WidgetBase` bleibt leer, deshalb bleibt das Markup der Startseite gleich.
- [ ] Laufen lassen → PASS.
- [ ] Handbuch, Übersetzungen, Register: nichts (keine sichtbare Änderung).
- [ ] Commit: `Widget-Raster: Startseite als erstes Board, Grundadresse im Skript`

### Aufgabe 12: Cockpit der Core-Einstellungen aus Widgets

**Files:**
- Create: `migrations/258_user_widget_layouts.up.sql`, `internal/web/cockpit.go`,
  `internal/web/cockpit_widgets.go`, `internal/web/cockpit_test.go`,
  `internal/web/cockpit_integration_test.go`, `web/templates/widgets/cockpit_widgets.gohtml`
- Modify: `migrations/checksums.txt`, `internal/web/handler.go` (Routen),
  `internal/web/perm_gate.go` (Regel Firmenvorgabe), `internal/web/core_settings.go`
  (`CoreSettingsPageData`: `Widgets`, `WidgetCatalog`, `WatchBoards`, `WidgetBase`,
  `CoreSettingsPage`: Cockpit ohne Abschnitt), `web/templates/core_settings.gohtml`,
  `internal/web/page_actions.go`, `internal/web/ribbon.go` (`ribbonActions`),
  `web/static/ui/pdh-frame.js`

**Interfaces:**
- Produces:
  ```go
  // Migration 258 (Kommentar in der Datei auf Deutsch):
  //   CREATE TABLE user_widget_layouts (
  //     user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  //     page text NOT NULL CHECK (page ~ '^[a-z][a-z0-9-]{0,39}$'),
  //     widgets jsonb NOT NULL,
  //     updated_at timestamptz NOT NULL DEFAULT now(),
  //     PRIMARY KEY (user_id, page));
  const keyDefaultCockpit = "defaults.widgets.cockpit"
  var cockpitBoard widgetBoard // Key "cockpit", Base "/core/settings/cockpit"
  var cockpitDefs []WidgetDef   // Perm = "leaf:<blatt>"
  func (h *Handler) cockpitCan(r *http.Request, b *BaseData) func(string) bool // "leaf:…" über settingsLeafVisible
  func (h *Handler) CockpitWidgetWeb(w http.ResponseWriter, r *http.Request)    // GET  /core/settings/cockpit/w/{id}
  func (h *Handler) CockpitWidgetsSaveWeb(w http.ResponseWriter, r *http.Request) // POST /core/settings/cockpit/widgets
  func (h *Handler) CockpitDefaultWeb(w http.ResponseWriter, r *http.Request)   // POST /core/settings/cockpit/default (action=set|reset)
  ```
  Neue Aktionen: `"grid-edit"` (Bearbeiten), `"cockpit-standard"` (Firmenvorgabe).

- [ ] **Tests zuerst:**
  - `TestCockpitDefs`: sechs Widgets – `cockpit_version` (`leaf:core:updates`),
    `cockpit_backup` (`leaf:nav:backup`), `cockpit_cluster` (`leaf:srv:dr`), `cockpit_mail`
    (`leaf:srv:mail`), `cockpit_certs` (`leaf:page:pki` bzw. die Zertifikate der
    Server-Einstellungen – je Quelle eigenes Recht), `cockpit_warnings` (ohne festes Blatt,
    sammelt nur aus erlaubten Quellen); jedes hat einen Verweis auf seinen Abschnitt.
  - `TestCockpitWidgetRights`: Person nur mit `system.backup` → Katalog und Ansicht nur
    „Letzte Sicherung“ und „Offene Warnungen“ (nur Sicherungs-Warnungen); Fragment eines
    fremden Widgets → „Keine Berechtigung.“.
  - `TestCockpitStoreIntegration` (`-tags integration`): Speichern legt eine Zeile
    `(user, 'cockpit')` an, Startseite (`users.dashboard_widgets`) unverändert; Zurücksetzen
    löscht die Zeile → Firmenvorgabe → Code-Vorgabe; Löschen der Person entfernt die Zeile.
  - `TestCockpitDefaultGate`: `matchGate("POST", "/core/settings/cockpit/default")` verlangt
    `permUIDefaults`; ohne Recht 403 und `app_settings` unverändert.
  - `TestCoreSettingsCockpitRender`: neuer Rahmen ohne Abschnitt → `data-dw-base="/core/settings/cockpit"`,
    keine Karte; mit Abschnitt → Karte, kein Cockpit; klassisch → wie Golden (Aufgabe 1).
  - `TestCockpitBand`: Seite `core-settings` ohne Abschnitt → Gruppe „Cockpit“ mit
    „Bearbeiten“ (`grid-edit`), „Widget hinzufügen“, „Speichern“ (`When` editing), „Abbrechen“,
    „Auf Vorgabe zurücksetzen“, mit `permUIDefaults` „Als Standard für alle“
    (`cockpit-standard`); keine Gruppe „Abschnitt“; `RibbonActions` und `pdh-frame.js` kennen
    beide neuen Aktionen.
  - `TestMigrationsFrozen` PASS nach dem Eintrag.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - Migration schreiben, eintragen: `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
  - `cockpitBoard.Load`: Zeile aus `user_widget_layouts` → sonst `keyDefaultCockpit` (wie
    `companyWidgets`) → sonst Code-Vorgabe (alle sechs). `Store`: `INSERT … ON CONFLICT
    (user_id, page) DO UPDATE`, `nil` = `DELETE`.
  - Lader der sechs Widgets: Daten aus den vorhandenen Quellen (Update-Stand wie
    `CoreSettingsPage` über `getUpdateSetting`/`loadUpdateCheck`; Sicherung aus der Seite
    Datensicherung; Verbund aus `updateCluster`/`h.Mirror()`; Mail aus der Mail-Einstellung;
    Zertifikate aus `pki_web.go` und den Zertifikat-Wegen der Server-Einstellungen – Funktionsnamen
    im Code nachsehen, nichts neu abfragen, was es schon gibt). „Offene Warnungen“ ruft die
    anderen fünf Lader mit derselben `can` und sammelt deren Warnungen. Fehler eines Laders
    → „Konnte nicht geladen werden.“ wie bei der Startseite.
  - Routen in `handler.go` neben `/core/settings`; jede Route prüft `settingsAny` (sonst 403);
    Gate-Regel für `/core/settings/cockpit/default` mit `permUIDefaults`.
  - `CoreSettingsPage`: im neuen Rahmen ohne Abschnitt `Settings.Cockpit = true`, Widgets über
    `widgetViewsFor(r, cockpitBoard, cockpitCan)`, `WidgetBase = "/core/settings/cockpit"`;
    Seitenprüfung neu: klassisch `CanCoreSettings`, neu `CanCoreSettings || settingsAny`.
  - Vorlage: im neuen Rahmen ohne Abschnitt `{{template "dw-grid" .}}` statt der Karten.
  - Band: Gruppe „Cockpit“ nach dem Muster der Startseite (`page_actions.go`, Fall
    `dashboard`); `grid-edit` ruft die Bearbeiten-Funktion des Rasters (`window.dwEdit`);
    `cockpit-standard` mit `confirmPost` an `/core/settings/cockpit/default`.
- [ ] Laufen lassen → PASS; `go test ./internal/web`, `go test -tags integration ./internal/web -run 'Cockpit|Core'`, `go test ./pkg/database -run TestMigrationsFrozen` PASS.
- [ ] **Handbuch:** Kapitel `admin`, Kasten „Cockpit der Einstellungen“: ohne Auswahl im Baum
  zeigen die Core-Einstellungen Widgets (Version, Sicherung, Verbund, Mail, Zertifikate,
  Warnungen); „Bearbeiten“ im Menüband ordnet und ergänzt; „Auf Vorgabe zurücksetzen“; mit dem
  Recht „Oberflächen-Vorgaben“ „Als Standard für alle“. Jedes Widget führt per Klick in seinen
  Abschnitt; man sieht nur Widgets, deren Abschnitt man öffnen darf.
- [ ] **Übersetzungen:** Widget-Namen und Beschreibungen, „Cockpit“, „Auf Vorgabe zurücksetzen“,
  „Als Standard für alle“ (soweit neu) anhängen.
- [ ] Register: nichts (nur Fragmente und POST).
- [ ] Commit: `Core-Einstellungen: Cockpit aus Widgets auf dem Raster der Startseite (Migration 258)`

### Aufgabe 13: Handbuch-Skizze und Durchsicht

**Files:**
- Modify: `web/templates/widgets/help_figures.gohtml`, `web/templates/help.gohtml`

- [ ] **Test zuerst:** `TestHelpSettingsTreeFigure`: `help.gohtml` bindet
  `{{template "hb-fig-settingstree" .}}` im Kapitel `admin` ein; `help_figures.gohtml`
  definiert `hb-fig-settingstree`. → FAIL.
- [ ] **Bauen:** Skizze nach dem Muster `hb-fig-stocktree`: links Baum mit drei Gruppen
  (Allgemein, Server, Updates & Sicherung), ein gewähltes Blatt, Mitte ein Formular mit zwei
  Feldern **ohne** Speichern-Knopf, oben Menüband mit „Speichern“ und „Verwerfen“; zweite kleine
  Ansicht: Cockpit mit drei Kacheln. Farben wie die anderen Skizzen (Ausnahme vom Wächter).
- [ ] Alle Stellen im Handbuch suchen, die Kacheln der Core-Einstellungen, Reiter der
  Server-Einstellungen oder einen Speichern-Knopf im Formular als **einzigen** Weg nennen
  (`grep -n "Core-Einstellungen\|Speichern" web/templates/help.gohtml`), den Weg der neuen
  Oberfläche dazuschreiben; nichts löschen, was klassisch weiter gilt.
- [ ] Laufen lassen: `go test ./internal/web -run 'Help'` PASS.
- [ ] Übersetzungen, Register: nichts.
- [ ] Commit: `Handbuch: Einstellbaum, Cockpit und Speichern im Menüband mit Skizze`

### Aufgabe 14: Version, Änderungsprotokoll, AGENTS.md, voller Testlauf, Browserprüfung

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `AGENTS.md`

- [ ] `git fetch origin main`, `git merge origin/main`; Version und Migration nach AGENTS.md
  „Prüfung vor jedem Merge“ prüfen (liegt main über 0.82.115 bzw. ist 258 vergeben: nächste
  freie Korrekturversion bzw. Nummer, Migration umbenennen, `checksums.txt` neu eintragen).
  `VERSION` und neuer Eintrag oben in `CHANGELOG.md` (Überschrift „[x.y.z] – JJJJ-MM-TT“ mit
  zwei Rauten):
  - `### Neu`: „Neue Oberfläche: Die Einstellungen der Verwaltung stehen links in einem
    Einstellbaum mit Gruppen; ein Klick zeigt die Seite in der Mitte.“; „Core-Einstellungen
    zeigen ohne Auswahl ein Cockpit aus Widgets, das man sich zusammenstellen kann.“; „Strg+K
    findet auch Einstellseiten.“
  - `### Geändert`: „Neue Oberfläche: Speichern und Verwerfen stehen nur noch im Menüband; wer
    mit ungespeicherten Änderungen weggeht, wird gefragt.“; „Server-Einstellungen ohne
    Reiterleiste, Core-Einstellungen ohne Kacheln; nach dem Speichern bleibt der Abschnitt
    offen.“; „Wer nur einzelne Rechte hat, sieht in den Core-Einstellungen genau seine
    Abschnitte.“
  - `### Sicherheit`: Satz aus Aufgabe 8.
  - `TestChangelogMatchesVersion` PASS.
- [ ] `AGENTS.md`, offene Punkte: neuer Punkt „Baum und Detail Paket 3a Verwaltung = x.y.z“ mit
  Plan, Branch, Migration, Stand, Befunden R1–R5 (R1 behoben), Restliste `<h1>` und eigene
  Knöpfe der übrigen Einstellseiten (Paket 5), nächster Schritt 3b. Stand und Datum im Kopf.
- [ ] Voller Lauf in Git Bash: `go vet ./...`, `go test ./...`,
  `go test -tags integration ./internal/web/... ./pkg/database/...` (bekannte rote Tests aus
  AGENTS.md nennen, keine neuen), `go build ./...`.
- [ ] **Browserprüfung** (lokal gegen die Labor-Datenbank, danach am Testverbund nach AGENTS.md
  „Browserprüfung auf dem Testverbund“; Prüfkonto danach wieder sperren):
  - Seiten: `/core/settings` (Cockpit), `?abschnitt=push`, `?abschnitt=faelligkeiten`,
    `/admin/server-config?tab=mail`, `?tab=dr`, `?tab=branding`, `/admin/backup`,
    `/admin/network`, `/categories`, alter Anker `/core/settings#autologout`.
  - Fiori/Fluent, hell/dunkel, 320, 390, 768, 1024, 1366 px, dazu 120, 130 und 160 %: kein
    Überlauf, keine Konsolenfehler, Uhr und Benutzerknopf ganz sichtbar, genau eine Überschrift.
  - Tastatur im Baum (Tab, Pfeile, rechts/links, Enter; Filter + Enter lädt nicht neu).
  - Handy (390 px): erst der Baum, nach Wahl die Mitte mit „Zurück“.
  - Speichern: Fälligkeit ändern → Band „Speichern“ → Abschnitt bleibt, Wert zurückstellen;
    Änderung + Klick auf ein anderes Blatt → Nachfrage; Erscheinungsbild: zwei Teile ändern →
    Hinweis und Rückfrage; „Standards für alle“ → Speichern grau mit Hinweis; „Update prüfen“
    funktioniert weiter im Abschnitt.
  - Cockpit: Widget hinzufügen, verschieben, speichern, zurücksetzen; Startseite unverändert.
  - Testrollen (nur `system.backup`; nur `setup.edit`): Baum und Cockpit zeigen nur ihre
    Teile, keine leere Gruppe; Testrollen danach löschen.
  - Beide Rahmen: klassisch Kacheln, Reiter, `<h1>` und Speichern-Knöpfe wie vorher.
  - Neu-anlegen- und Fertigstellen-Assistent im Band „Start“ öffnen sich auf einer
    Einstellseite (`TestFrameHasWizards`).
- [ ] Ergebnis in AGENTS.md (Punkt oben) eintragen.
- [ ] Commit: `Baum und Detail Paket 3a Verwaltung (x.y.z): Version, Änderungsprotokoll, AGENTS.md`

---

## Selbstprüfung

- **Abdeckung der Antworten:** 1 Gruppen (Tabelle, Aufgabe 3); 2 Speichern nur im Band mit
  Regel für mehrere Formulare und Aktionen (F1–F8, Aufgaben 9 und 10), klassisch unverändert
  (Aufgabe 1), Nachfrage beim Verlassen mit `pdh-edit.js` (Aufgabe 9); 3 Cockpit (F9–F11,
  Aufgaben 11 und 12), alte Anker (F12, Aufgaben 8 und 9); 4 Organigramm (3b Aufgabe 18);
  5 Einzelrechte (Aufgabe 8 mit Rechte-Tests, Schreibwege einzeln); 6 Handy (Aufgabe 4); 7 3b als
  eigener Plan.
- **Reihenfolge:** Cockpit und „nur im Band“ kommen erst in Aufgabe 10–12; nach jeder Aufgabe
  ist der Stand lauffähig (bis Aufgabe 10 bleiben die Knöpfe im Formular, bis Aufgabe 12 zeigt
  die Wurzel alle Karten).
- **Typen:** `settingsFrame` (2), `settingsCan`/`coreSectionAllowed`/`settingsAny` (3),
  `settingsCanFor`/`attachSettingsTree` (4), `Sec`/`secOK` (5), `coreSettingsBack` (6),
  `CanCoreSettings`/`coreSectionsFor` (8), `settingsBandGroups`/`settingsLeafHasForm`/
  `paletteSettings`/`pdhEdit.commit`/`pdhSettings` (9), `NewFrame` der Unter-Sichten (10),
  `widgetBoard`/`startBoard` (11), `cockpitBoard`/`cockpitCan` (12) – jeweils eingeführt, bevor
  sie benutzt werden. `paletteItem` ist der vorhandene Treffer-Typ (`palette.go`).
  `settingsFrame.Cockpit` entsteht in Aufgabe 2, wird erst in 12 gesetzt (Nullwert vorher
  korrekt).
- **Code-Stand:** Zeilen und Namen gegen main 0.82.112 geprüft (`CoreSettingsPage` 153–263,
  `origin_hint`, `baseData`-Block 1758–1766, Kachel-Karte 11–29, `canPKI`, `canManageFieldSets`,
  `setupCan`, `permDefaults = "system.defaults"`, `permUIDefaults`, `paletteParts`).
- **Rechte:** kein neues Recht; neue Routen prüfen vorhandene Rechte, Firmenvorgabe über
  Gate-Regel.
- **Länge:** 14 Aufgaben für 3a; 3b mit 7 Aufgaben (15–21) im eigenen Plan.
