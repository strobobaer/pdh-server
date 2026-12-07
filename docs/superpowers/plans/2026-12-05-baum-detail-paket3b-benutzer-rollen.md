# Baum und Detail – Paket 3b Benutzer, Abteilungen, Organigramm, Rollen: Implementation Plan

> **Für agentische Worker:** PFLICHT-SKILL: superpowers:subagent-driven-development (empfohlen)
> oder superpowers:executing-plans, um diesen Plan Aufgabe für Aufgabe umzusetzen. Schritte
> haben Kästchen (`- [ ]`) zum Abhaken.

- **Teil von:** Paket 3 Verwaltung. **Erst nach 3a bauen**
  (`docs/superpowers/plans/2026-12-05-baum-detail-paket3-verwaltung.md`, Aufgaben 1–14). Die
  Zählung der Aufgaben läuft weiter (15–21).
- **Entwurf:** `docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md`
  (3.1, 4, 6, 8 Paket 3, 10 A–E)
- **Arbeitsordner und Branch:** `D:/pdh-verwaltung`, `feature/baum-detail-verwaltung` (nach dem
  Merge von 3a auf main: neuer Branch `feature/baum-detail-benutzer` ab main)
- **Version:** nächste Korrekturversion nach 3a (vorläufig 0.82.117)
- **Migration:** keine. **Kein neues Recht.**

**Goal:** Im neuen Rahmen zeigen Benutzer, Abteilungen & Gruppen und Organigramm links einen
Abteilungsbaum mit Personen als Blättern; ein Klick auf eine Person klappt die Kurzansicht auf,
alle Knöpfe stehen im Menüband (grau mit Grund nach Rangfolge und Recht). Rollen & Rechte zeigt
links Rangstufen mit Rollen, in der Mitte die Rechte der gewählten Rolle. Der klassische Rahmen
bleibt Byte für Byte gleich.

**Architecture:** Vierter Anbieter des gemeinsamen Baums: `BaseData.People *peopleFrame`
(Arten `people` und `roles`), zentral in `baseData` angehängt wie der Einstellbaum aus 3a
(`attachPeopleTree` direkt nach `attachSettingsTree`, vor `ribbonFor`). Abteilungen kommen aus
`loadDepartments`/`sortDeptTree` (`org_units.go`), Personen aus `users.department_id`, Rollen
aus `rbac.ListRoles`. Die Kurzansicht nutzt den vorhandenen Mechanismus von `pdh-tree.js`
(`data-wa-brief`, `.wa-brief[data-wa-brief-for]`, `template.wa-brief-ribbon`).

**Tech Stack:** wie 3a.

**Global Constraints:** wie 3a; zusätzlich:
- Sicht im Baum nie weiter als die Seite heute: Personen nur mit `canManageUsers` oder als
  Unterstellte (`users.SubordinateIDs`) bzw. man selbst; Rollen nur mit `canManageRoles`.
- Tasten im Band prüfen dieselbe Bedingung wie der Schreibweg (`userAccess`,
  `mayManageAccount`, `outranksRole`, `mayGrant`); ohne Recht grau mit `Why`.

**Review Focus:**
1. Klassischer Rahmen gleich – `TestClassicPeopleContentUnchanged` (15, danach in jeder Aufgabe).
2. Niemand sieht im Baum, in der Kurzansicht oder in Strg+K eine Person, die er heute nicht
   sehen darf – `TestPeopleTreeSight`, `TestPeopleTreeSightIntegration` (16),
   `TestUserBriefSight` (17).
3. Band-Tasten grau genau dann, wenn der Schreibweg ablehnt – `TestPeopleBandMatchesWrites` (17),
   `TestRolesBandRank` (19).
4. Schreibwege der Benutzer prüfen selbst (Befund R5) – `TestUserWriteRoutesGuarded` (17).

---

## Vom Anwender entschieden (05.12.2026)

- Organigramm **beides**: Ansicht im Band „Ansichten“ der Personenseiten und Blatt im Baum
  (Aufgabe 18).
- Handy wie Vorgänge und Lager: erst der Baum, dann die Seite mit „Zurück“ (760 px).
- Plan bestätigt, Bau mit Subagenten.

## Festlegungen beim Planen

- **G1 Ein Baum für Personen und Abteilungen.** Benutzerliste, Person, Abteilungen & Gruppen
  und Organigramm teilen den Abteilungsbaum (Art `people`). *Grund:* Die Seiten zeigen dieselbe
  Struktur; getrennte Bäume würden dieselben Knoten doppelt pflegen.
- **G2 Rollen eigener Baum** (Art `roles`, Rangstufen → Rollen). *Grund:* Rollen hängen am Rang,
  nicht an der Abteilung; die Abteilung einer Rolle steht als Hinweis am Blatt.
- **G3 Knoten-Klick filtert die Liste** über den neuen Parameter `?abteilung=<id>` (samt
  Unterabteilungen, nach `users.department_id`). Der alte Textfilter `?dept=` (Name in
  `users.department`) bleibt für den klassischen Rahmen. *Grund:* Der Baum kennt Kennungen, der
  Textfilter vergleicht Namen.
- **G4 Feste Blätter oben im Baum:** „Abteilungen & Gruppen“ (`/admin/org-units`, mit
  `canManageUsers`), „Organigramm“ (`/admin/orgchart`, mit `canManageRoles`), Knoten „Ohne
  Abteilung“ für Personen ohne `department_id`. *Grund:* Entscheidung „beides“ und Entwurf 3.1.
- **G5 Departments ohne sichtbare Person** erscheinen nur mit `canManageUsers`. *Grund:* Wer nur
  Unterstellte sieht, soll die übrige Struktur nicht ablesen können.
- **G6 Reiter der Person** (`user_detail.gohtml` Zeile 28) werden im neuen Rahmen Band-Reiter wie
  `partDetailTabs` (`stock_types.go` Zeile 53); die Leiste fehlt dort ganz (sonst macht
  `pdh-tree.js` eine Auswahl daraus).
- **G7 Befund R2 bleibt offen, blockiert nicht:** `system.manage_users`/`system.manage_roles`
  wirken ohne Abteilungsebene. 3b ändert das nicht; die Frage steht in der Übergabe (Aufgabe 21).

## Architektur (geprüft am Code, Stand main 0.82.112)

- Routen (`handler.go`): `GET /users` 1094, `GET /users/{id}` 1095, Schreibwege 1096–1117,
  1181–1186 (u. a. `/users/save-web`, `/users/{id}/role-web`, `/users/{id}/master`,
  `/users/{id}/private`, `/users/{id}/password-change`, `/users/{id}/permissions`,
  `/users/{id}/groups`, `/users/{id}/terminal-pin`, `/users/{id}/terminal-code`,
  `/users/{id}/devices/{dev}/revoke|delete`), `/users/{id}/avatar` 584,
  `GET /admin/org-units` 1118, `GET /admin/roles` 1200, `GET /admin/orgchart` 1201,
  `POST /admin/roles…` 1290–1294.
- `Users` (`handler.go` 3849): `canFullyManage = canManageUsers`, sonst Unterstellte
  (`SubordinateIDs`), ohne beides Weiterleitung auf `/`; Filter `role`, `inactive`, `dept`
  (Name), `group`; Seite `users`, `<h1>` in `users.gohtml` Zeile 6.
- `UserDetailPage` (`user_detail.go` 135): `userAccess(r, id, role)` (121) liefert `view`,
  `editMaster`, `manage`, `self`; Seite `users`; `<h1>` Zeile 10, `.rec-tabs` Zeile 28.
- `mayManageAccount` (`handler.go` 4276) = `canManageUsers` und (selbst oder
  `outranksRole`); `canManageRoles` 4258; `RolesPage` 4289 (Matrix aller Rollen,
  `canGrant` je Recht über `mayGrant`, `RoleColumn.CanManage` über `Outranks`), `<h1>` in
  `roles.gohtml` Zeile 4.
- `org_units.go`: `deptView` (ID, Name, ParentID, Depth, MemberCount, RoleCount …),
  `sortDeptTree` 29, `loadDepartments` 83, `loadGroups` 118 (`MemberIDs`), `OrgUnitsPage` 182
  (`canManageUsers`), `<h1>` in `org_units.gohtml` Zeile 4.
- `orgchart.go`: `orgDeptTree` 30, `OrgChartPage` 81 (`canManageRoles`), `<h1>` in
  `orgchart.gohtml` Zeile 31.
- Kurzansicht: `pdh-tree.js` ab Zeile 299 lädt die Adresse aus `data-wa-brief` einer Zeile,
  erwartet `.wa-brief[data-wa-brief-for="<id>"]` und tauscht `template.wa-brief-ribbon` ins
  Band (Muster `stock_brief.go`, `stockBriefGroups` Zeile 102).

## Abhängigkeiten

```
15 ─ 16 ─┬─ 17 ─┐
         ├─ 18 ─┼─ 20 ─ 21
         └─ 19 ─┘
```

---

## Aufgaben 3b

### Aufgabe 15: Wächter „klassisch unverändert“ für Benutzer, Abteilungen, Organigramm, Rollen

**Files:**
- Create: `internal/web/people_classic_test.go`, Goldens
  `internal/web/testdata/classic_people_<fall>.golden`

**Interfaces:**
- Produces: `func TestClassicPeopleContentUnchanged(t *testing.T)` (Muster
  `TestClassicAdminContentUnchanged` aus 3a Aufgabe 1).

- [ ] **Test schreiben**, Fälle: `users/full` (`UsersPageData` mit drei Personen, Rollen,
  Filter, `CanPromoteAdmin`), `users/team` (`ScopedToOwnTeam`), `user_detail/manage` (alle
  Reiter, `manage`), `user_detail/self` (nur eigene Felder), `org_units/full` (zwei Ebenen
  Abteilungen, eine Gruppe), `orgchart/full` (zwei Stufen, Abteilungsbaum), `roles/full`
  (drei Rollen, Matrix mit `canGrant` gemischt). `NewFrame=false`.
- [ ] `PDH_GOLDEN_UPDATE=1 go test ./internal/web -run TestClassicPeopleContentUnchanged`, dann
  ohne Variable PASS; Goldens enthalten je Vorlage ihr `<h1` und bei `user_detail` `rec-tabs`.
- [ ] Handbuch, Übersetzungen, Register: nichts.
- [ ] Commit: `Wächter: Benutzer-, Abteilungs-, Organigramm- und Rollenseiten klassisch unverändert`

### Aufgabe 16: Personenbaum – Abteilungen mit Personen, Anbindung, Abteilungsfilter, Handy

**Files:**
- Create: `internal/web/people_tree.go`, `internal/web/people_tree_test.go`,
  `internal/web/people_tree_integration_test.go`
- Modify: `internal/web/handler.go` (`BaseData.People`, `SideTree`, `baseData`, `Users`:
  Filter `abteilung`), `web/templates/users.gohtml` (`<h1>` nur klassisch)

**Interfaces:**
- Produces:
  ```go
  type peopleFrame struct {
      Tree *treeView
      Kind string // "people" | "roles"
      Sel  string // gewähltes Blatt: "u:<id>", "org", "chart", "r:<key>"
      Dept string // gewählte Abteilung ("" = alle, "none" = ohne Abteilung)
  }
  type BaseData struct { /* bisher */ ; People *peopleFrame }
  // SideTree: Work, Stock, Settings, People
  type peopleRow struct{ ID, Name, DeptID, Role string; Active bool }
  func (h *Handler) peopleSight(r *http.Request) (all bool, ids map[string]bool) // all = canManageUsers
  func buildPeopleTree(depts []deptView, people []peopleRow, sel peopleFrame, canOrg, canChart, all bool, lang string) treeView
  func peopleLeafFor(path string, q url.Values) (sel string, ok bool)
  func (h *Handler) attachPeopleTree(r *http.Request, b *BaseData)
  func deptSubtree(depts []deptView, id string) map[string]bool // id samt Unterabteilungen
  ```

- [ ] **Tests zuerst:**
  - `TestPeopleLeafMatch`: `/users` → `""`; `/users/abc` → `u:abc`; `/users/me` → kein Blatt
    (Weiterleitung kommt vorher); `/admin/org-units` → `org`; `/admin/orgchart` → `chart`;
    `/admin/roles` → Art `roles`; `/users/abc/master` (POST, direkt gerendert) → `u:abc`;
    `/tickets` → `ok=false`.
  - `TestPeopleTreeBuild`: zwei Ebenen Abteilungen, Personen in beiden, eine ohne Abteilung →
    Knoten in Baumreihenfolge, Personen als Blätter unter ihrer Abteilung, Knoten „Ohne
    Abteilung“, feste Blätter „Abteilungen & Gruppen“ und „Organigramm“ nur mit `canOrg` bzw.
    `canChart`; Zahlen an den Knoten = sichtbare Personen.
  - `TestPeopleTreeSight`: `all=false`, sichtbar nur zwei Unterstellte → nur deren Abteilungen
    (samt Eltern als Pfad), keine leeren Abteilungen, kein „Ohne Abteilung“, wenn dort niemand
    sichtbar ist (G5).
  - `TestDeptSubtree`: Unterabteilungen eingeschlossen, fremde Äste nicht.
  - `TestUsersFilterAbteilung`: `Users` mit `?abteilung=<A>` zeigt Personen aus A und ihren
    Unterabteilungen, nicht aus B; `?abteilung=none` nur Personen ohne Abteilung; unbekannte
    Kennung → leere Liste, keine Fehlerseite.
  - `TestPeopleTreeSightIntegration` (`-tags integration`, neuer Rahmen): Person mit
    `system.manage_users` sieht alle; Vorgesetzte ohne Recht sieht nur Unterstellte; klassisch
    kein `class="wt-tree"`.
  - `TestUsersNewFrameNoH1`: `users.gohtml` mit `NewFrame` → kein `<h1`; klassisch Golden gleich.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:**
  - Personen: `SELECT id::text, first_name, last_name, COALESCE(department_id::text,''), role,
    active FROM users WHERE active` (inaktive nur mit `?inactive=1` wie die Liste), gefiltert
    über `peopleSight`.
  - `buildPeopleTree` über `assembleTree` (Knoten = Abteilungen als `treeFlat` mit `ParentID`,
    Blätter = Personen; Symbol `ti-user`; feste Blätter mit Symbol `ti-sitemap` bzw.
    `ti-hierarchy`); Knoten-Adresse `/users?abteilung=<id>`, Blatt-Adresse `/users?open=<id>`
    (Kurzansicht, Aufgabe 17), Wurzel `/users`.
  - `attachPeopleTree`: nur neuer Rahmen, kein `embed=1`, kein anderer Baum gesetzt; Art
    `roles` erst in Aufgabe 19 (hier nur `people`). `View`/`BackURL` wie 3a (`?baum=1`).
  - `Users`: Parameter `abteilung` über `deptSubtree` und `department_id` (Abfrage oder
    Zuordnung aus der Personenliste oben, keine zweite Datenbankrunde je Zeile).
  - `users.gohtml`: `<h1>` inline in `{{if not .NewFrame}}…{{end}}`.
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] **Handbuch:** Kapitel der Benutzerverwaltung (`id` in `help.gohtml` nachsehen,
  `data-pages` mit `users`): Kasten „Personen finden (neue Oberfläche)“ – links Abteilungen mit
  Personen, Klick auf eine Abteilung zeigt deren Personen samt Unterabteilungen, am Handy erst
  der Baum.
- [ ] **Übersetzungen:** „Ohne Abteilung“, „Abteilungen & Gruppen“, „Organigramm“, „Alle
  Personen“ (soweit neu). Register: nichts (keine neue Seite).
- [ ] Commit: `Personenbaum: Abteilungen mit Personen links, Filter nach Abteilung`

### Aufgabe 17: Kurzansicht einer Person, Menüband Personen, Schreibwege prüfen (R5)

**Files:**
- Create: `internal/web/user_brief.go`, `internal/web/user_brief_test.go`,
  `web/templates/widgets/user_brief.gohtml`, `internal/web/people_ribbon.go`,
  `internal/web/people_ribbon_test.go`, `internal/web/user_writes_integration_test.go`
- Modify: `internal/web/handler.go` (Route `GET /users/{id}/brief`), `web/templates/users.gohtml`
  (`data-wa-brief` je Zeile, nur neu), `web/templates/user_detail.gohtml` (`<h1>` und
  `.rec-tabs` nur klassisch, aktiver Reiter serverseitig), `internal/web/page_actions.go`,
  `internal/web/ribbon.go`, `web/static/ui/pdh-frame.js`

**Interfaces:**
- Produces:
  ```go
  func (h *Handler) UserBriefWeb(w http.ResponseWriter, r *http.Request) // GET /users/{id}/brief
  type peopleActs struct {
      View, EditMaster, Manage, Self, CanPassword, CanRole, CanPerms, CanDeactivate bool
      Why map[string]string // Taste → Grund, wenn grau
  }
  func (h *Handler) peopleActsFor(r *http.Request, targetID, targetRole string) peopleActs
  func peopleBandGroups(b *BaseData, a *peopleActs, target string) []ribbonGroup
  func userDetailTabs(a peopleActs) []workTab // Reiter der Person als Band-Reiter (G6)
  ```

- [ ] **Tests zuerst:**
  - `TestUserBriefSight`: fremde Person ohne Sicht (`userAccess.view` falsch) → 404 mit
    allgemeinem Text, kein Name in der Antwort; sichtbare Person → `.wa-brief` mit
    `data-wa-brief-for`, Name, Rolle, Abteilung, Vorgesetzte, Gruppen; private Daten nur mit
    `canPrivateData`.
  - `TestPeopleBandMatchesWrites`: Tabelle Akteur × Ziel (gleich, höher, tiefer, selbst,
    Unterstellt ohne Recht): „Bearbeiten“ aktiv genau bei `editMaster`; „Rolle ändern“,
    „Rechte“, „Deaktivieren“, „Kennwortwechsel verlangen“ aktiv genau bei `manage` (bzw. der
    Bedingung des Schreibwegs, im Code nachsehen); sonst grau mit `Why` („Diese Person hat
    einen gleichen oder höheren Rang.“, „Dafür fehlt das Recht ‚Benutzer verwalten‘.“).
  - `TestUserWriteRoutesGuarded` (`-tags integration`, R5): für jeden Schreibweg aus
    „Architektur“ eine Person ohne Recht bzw. mit niedrigerem Rang → Ablehnung und Datenbank
    unverändert (Stand vorher = nachher); mit Recht → Erfolg. Findet der Test eine Lücke: im
    Handler die Prüfung ergänzen (`userAccess`/`mayManageAccount`), Satz in
    `### Sicherheit` vormerken.
  - `TestUserDetailNewFrame`: `user_detail.gohtml` mit `NewFrame` → kein `<h1`, kein
    `class="rec-tabs"`, gewählter Reiter `active`; klassisch Golden gleich.
  - `TestUsersRowsBrief`: im neuen Rahmen trägt jede Zeile `data-wa-brief="/users/<id>/brief"`,
    klassisch nicht.
  - `TestRibbonActionsPeople`: neue Aktionen (Name nach Bedarf, z. B. `user-new`) in
    `ribbonActions` und `pdh-frame.js`.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** Kurzansicht nach `stock_brief.go`; Band-Gruppen „Person“ (Neu – vorhandener
  Dialog der Liste, Bearbeiten → `/users/{id}?tab=…`, Rolle, Rechte → `/users/{id}/permissions`,
  Deaktivieren, Kennwortwechsel verlangen) und „Abteilung“ (Abteilung anlegen, Gruppe anlegen →
  `/admin/org-units#…` bzw. `?neu=`); Reiter der Person ins Band (`userDetailTabs`); Zeilen der
  Liste mit `data-wa-brief` inline nur im neuen Rahmen.
- [ ] Laufen lassen → PASS; `go test ./internal/web` PASS.
- [ ] **Handbuch:** Kasten aus Aufgabe 16 ergänzen: Klick auf eine Person klappt die Kurzansicht
  auf, Doppelklick oder „Öffnen“ zeigt die ganze Seite; Knöpfe stehen im Menüband, grau mit
  Hinweis, wenn Rang oder Recht fehlen. Kapitel „Administration“: Hinweis auf die Rangfolge.
- [ ] Übersetzungen: neue Texte anhängen. Register: `/users/{id}/brief` ist ein Fragment wie
  `/inventory/{id}/brief` – wie dort behandeln (Register prüfen, `TestDetailPrintRoutesRegistered`).
- [ ] Commit: `Personen: Kurzansicht, Menüband mit Rangfolge, Schreibwege geprüft`

### Aufgabe 18: Organigramm als Ansicht und Blatt, Abteilungen & Gruppen im Baum

**Files:**
- Modify: `web/templates/orgchart.gohtml`, `web/templates/org_units.gohtml` (`<h1>` nur
  klassisch), `internal/web/page_actions.go` (Gruppe „Ansichten“), `internal/web/orgchart.go`
  (Abteilung aus dem Baum vormerken)
- Create: `internal/web/people_views_test.go`

**Interfaces:**
- Produces: `func peopleViewGroup(b *BaseData) ribbonGroup // „Ansichten“: Liste | Organigramm`

- [ ] **Tests zuerst:**
  - `TestPeopleViewGroup`: auf `users`, `org_units`, `orgchart` im neuen Rahmen Gruppe
    „Ansichten“ mit „Liste“ (`/users`) und „Organigramm“ (`/admin/orgchart`), die aktuelle
    Ansicht `On`; „Organigramm“ grau ohne `canManageRoles` mit Grund; ohne
    `canManageUsers` kein Eintrag „Abteilungen & Gruppen“.
  - `TestOrgChartNewFrame`: `orgchart.gohtml` und `org_units.gohtml` mit `NewFrame` → kein
    `<h1`; klassisch Goldens gleich; mit `?abteilung=<id>` trägt der Abteilungskasten die
    Markierung `on` (nur neu).
  - `TestPeopleTreeFixedLeaves`: Blatt „Organigramm“ aktiv auf `/admin/orgchart`, „Abteilungen &
    Gruppen“ aktiv auf `/admin/org-units`.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** Gruppe „Ansichten“ in `pageActionsByPage` für die drei Seiten (nur bei
  `b.People != nil`); Organigramm markiert die gewählte Abteilung (Knoten-Klick im Baum hängt
  auf dieser Seite `?abteilung=` an); `<h1>` inline nur klassisch.
- [ ] Laufen lassen → PASS.
- [ ] **Handbuch:** Kapitel Organigramm (`id` nachsehen): „In der neuen Oberfläche steht das
  Organigramm links im Baum und im Menüband unter ‚Ansichten‘.“
- [ ] Übersetzungen: „Ansichten“, „Liste“ (soweit neu). Register: nichts.
- [ ] Commit: `Organigramm als Ansicht und als Blatt im Personenbaum`

### Aufgabe 19: Rollen & Rechte – Rangstufen links, Rechte einer Rolle in der Mitte

**Files:**
- Create: `internal/web/roles_tree.go`, `internal/web/roles_tree_test.go`
- Modify: `internal/web/people_tree.go` (Art `roles` in `attachPeopleTree`),
  `internal/web/handler.go` (`RolesPage`: Parameter `rolle`), `web/templates/roles.gohtml`
  (`<h1>` nur klassisch, Matrix auf eine Spalte, nur neu), `internal/web/page_actions.go`

**Interfaces:**
- Produces:
  ```go
  func buildRolesTree(roles []*rbac.Role, actorRole string, sel string, lang string, out func(actor, role string) bool) treeView
  func rolesBandGroups(b *BaseData, sel *rbac.Role, canManage bool) []ribbonGroup
  type RolesPageData struct { /* bisher */ ; Sel string } // ?rolle=<key>, nur neuer Rahmen
  ```

- [ ] **Tests zuerst:**
  - `TestRolesTreeLevels`: Rollen nach `level` absteigend als Knoten „Rang <n>“, Rollen als
    Blätter (Abteilung als `Note`), gewählte Rolle `Active`.
  - `TestRolesPageOneColumn`: neuer Rahmen mit `?rolle=manager` → Matrix nur mit der Spalte
    `manager`; ohne `rolle` alle Spalten (wie heute); unbekannte Rolle → alle; klassisch Golden
    gleich.
  - `TestRolesBandRank`: „Rang ändern“, „Abteilung“, „Löschen“ aktiv genau bei
    `Outranks(actor, rolle)`, sonst grau mit „Diese Rolle hat einen gleichen oder höheren
    Rang.“; „Rolle anlegen“ mit `canManageRoles`. Schreibwege
    (`/admin/roles/{id}/level-web`, `department-web`, `delete-web`, `matrix-web`) lehnen ohne
    Rang ab (Integrationsfall, Datenbank unverändert).
  - `TestRolesNoNewFrameH1`: kein `<h1` im neuen Rahmen.
- [ ] Laufen lassen → FAIL.
- [ ] **Bauen:** wie beschrieben; Rechte-Häkchen bleiben Formulare der Matrix (Speichern über
  den vorhandenen Weg `matrix-web`; „Speichern nur im Band“ gilt hier nicht – Paket 5, wie F8
  in 3a; das Band zeigt „Speichern“ grau mit „Diese Seite speichert noch über ihre eigenen
  Knöpfe.“).
- [ ] Laufen lassen → PASS.
- [ ] **Handbuch:** Kapitel „Rollen & Rechte“ bzw. `admin`: Kasten „Rechte einer Rolle ansehen
  (neue Oberfläche)“ – links Rangstufen, Klick auf eine Rolle zeigt nur ihre Rechte; graue
  Tasten bei gleichem oder höherem Rang.
- [ ] Übersetzungen: „Rang %d“, neue `Why`-Texte. Register: nichts.
- [ ] Commit: `Rollen & Rechte: Rangstufen im Baum, Rechte der gewählten Rolle`

### Aufgabe 20: Handbuch-Skizze und Durchsicht

**Files:**
- Modify: `web/templates/widgets/help_figures.gohtml`, `web/templates/help.gohtml`

- [ ] **Test zuerst:** `TestHelpPeopleTreeFigure`: Skizze `hb-fig-peopletree` definiert und im
  Kapitel der Benutzerverwaltung eingebunden. → FAIL.
- [ ] **Bauen:** Skizze nach dem Muster `hb-fig-stocktree`: links Abteilungen mit Personen und
  die Blätter „Abteilungen & Gruppen“, „Organigramm“; Mitte Liste mit aufgeklappter
  Kurzansicht; Band mit „Person“ und „Ansichten“. Handbuch nach Stellen durchsuchen, die die
  Reiter der Personenseite oder Kacheln als einzigen Weg nennen; neuen Weg ergänzen.
- [ ] `go test ./internal/web -run 'Help'` PASS.
- [ ] Commit: `Handbuch: Personenbaum und Rollen mit Skizze`

### Aufgabe 21: Version, Änderungsprotokoll, AGENTS.md, voller Testlauf, Browserprüfung

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `AGENTS.md`

- [ ] main einarbeiten und Version nach AGENTS.md bestimmen (nächste Korrekturversion über main).
  Eintrag in `CHANGELOG.md`: `### Neu` „Neue Oberfläche: Personen stehen links nach Abteilungen;
  ein Klick klappt die Kurzansicht auf.“, „Rollen & Rechte zeigen links die Rangstufen und in der
  Mitte die Rechte der gewählten Rolle.“, „Organigramm im Baum und unter ‚Ansichten‘.“;
  `### Sicherheit` nur, wenn Aufgabe 17 eine Lücke geschlossen hat.
- [ ] `AGENTS.md`: Punkt „Paket 3b“ mit Stand, Befund R2 als Frage an den Anwender („Sollen
  ‚Benutzer verwalten‘ und ‚Rollen verwalten‘ auf die Abteilung begrenzt werden?“), nächster
  Schritt Paket 4 (Rastermodus).
- [ ] Voller Lauf: `go vet ./...`, `go test ./...`, `go test -tags integration ./internal/web/...`,
  `go build ./...`.
- [ ] **Browserprüfung** wie 3a Aufgabe 14 auf `/users`, `/users?abteilung=…`, `/users/<id>`,
  `/admin/org-units`, `/admin/orgchart`, `/admin/roles?rolle=…`; zusätzlich: Vorgesetzte ohne
  Recht sieht nur Unterstellte, Manager sieht Admin grau; Testpersonen und Testrollen danach
  entfernen, Prüfkonto sperren.
- [ ] Commit: `Baum und Detail Paket 3b Benutzer und Rollen (x.y.z): Version, Änderungsprotokoll, AGENTS.md`

---

## Selbstprüfung

- **Abdeckung:** Abteilungsbaum mit Personen (16), Kurzansicht und Band mit Rangfolge (17),
  Organigramm „beides“ (18), Rollen (19), R5 als Test (17), R2 als Frage (21), Handy (16),
  Handbuch (16–20), klassisch gleich (15).
- **Typen:** `peopleFrame`/`peopleSight`/`buildPeopleTree`/`attachPeopleTree`/`deptSubtree` (16),
  `UserBriefWeb`/`peopleActs`/`peopleBandGroups`/`userDetailTabs` (17), `peopleViewGroup` (18),
  `buildRolesTree`/`rolesBandGroups`/`RolesPageData.Sel` (19) – vor Gebrauch eingeführt.
  Vorhandene Namen: `userAccess`, `mayManageAccount`, `outranksRole`, `canPrivateData`,
  `loadDepartments`, `sortDeptTree`, `loadGroups`, `partDetailTabs`, `stockBriefGroups`,
  `rbac.Outranks`, `rbac.ListRoles`.
- **Rechte:** kein neues Recht, keine Migration; Sicht nie weiter als heute.
