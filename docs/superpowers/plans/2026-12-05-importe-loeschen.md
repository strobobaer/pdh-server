# Importe eines Fremdsystems löschen – Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or
> superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Auf einer zentralen Seite „Importe verwalten“ lassen sich die Vorgänge, die ein Abgleich-Profil angelegt
hat (auch eines gelöschten Profils), nach Auswahl und Vorschau gesammelt endgültig löschen – mit Pflichtsicherung
vorher, ohne je einen normal angelegten Vorgang, eine Zeit- oder Materialbuchung oder das Fremdsystem zu berühren.

**Architecture:** Ein neuer Löschkern in `internal/modules/extsync` (Auswahl über Herkunft, Schutzprüfung, Löschen je
Vorgang in eigener Transaktion mit `pdh.sync_origin`/`pdh.sync_silent`) stützt sich auf eine um „Verhalten beim
Löschen“ erweiterte Referenzliste in `internal/core/recmove`. Ein Hintergrund-Auftrag in `internal/web` nach dem
Muster von `sync_retro.go` legt erst die Datensicherung an, hält das Profil an, belegt die Verbindung über
`Runner.Exclusive` und schreibt ein eigenes Protokoll (`sync_purges`, `sync_purge_items`), das das Löschen des Profils
überlebt. Vorschau = derselbe Kern mit Rücknahme.

**Tech Stack:** Go 1.x, chi, pgx/v5, PostgreSQL, html/template + htmx, vorhandene Bausteine `extsync`, `recmove`,
`archive`, `rbac`, Datensicherung (`backup.go`).

**Spec:** `docs/superpowers/specs/2026-12-05-importe-loeschen-design.md` (Entscheidungen des Anwenders vom
05.12.2026 in Abschnitt 11). Gebaut wird nach dem 12.12.2026.

---

## Global Constraints

- **Version und Migration nicht fest vergeben.** Beim Bau gegen `origin/main` prüfen: Migration = nächste freie
  Nummer (auf `main` liegt 255, andere Branches nutzen 256–258 – im Plan heißt sie `NNN_sync_purge`), Version =
  nächste Korrekturversion über `main` (`git show origin/main:VERSION`). Neue Migration in
  `migrations/checksums.txt` eintragen: `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
  Neue Kennungen mit `pdh_uuid_v7()`.
- **Kein neues Recht.** Alle neuen Schreib-Routen stehen in `gateRules` (`internal/web/perm_gate.go`) mit
  `sync.admin`; je Vorgang zusätzlich der Bereichsadministrator seiner Art in dessen Abteilung.
- **Anti-Ziele mit Wächtertests** (jeweils in der Aufgabe, die den Code besitzt):
  nie ein von Hand angelegter Vorgang (Aufgabe 3), Zeit- und Materialbuchungen bleiben (Aufgaben 2 und 6), nie am
  Spiegel oder in der Wartungssperre (Aufgabe 8), nie ins Fremdsystem schreiben, keine Warteliste, keine Hinweise
  (Aufgabe 6), nie löschen ohne fertige Sicherung (Aufgabe 8).
- **Tests** laufen gegen die Labor-Datenbank über `PDH_TEST_DSN` (ohne die Angabe überspringen sie sich wie die
  vorhandenen Integrationstests) und räumen ihre Testdaten selbst auf (`t.Cleanup`). Aufruf in Git Bash:
  `& 'C:\Program Files\Git\bin\bash.exe' -lc "cd /d/pdh-server && go test ./internal/modules/extsync -run TestPurge -count=1"`
  (`PDH_TEST_DSN` kommt aus der Umgebung, nie in Dateien schreiben).
- **Fehlertexte für die Anzeige** nur über `database.UserError` / `plainErr`; Ablehnungen aus Auslösern
  (`database.Refusal`, P0001) behalten ihren Text.
- **Oberfläche:** neue Seite in beiden Rahmen, Fiori/Fluent, hell/dunkel; Farben, Abstände, Schriftgrößen nur aus
  `web/static/ui/tokens.css`; Skripte nach `web/static/ui/`, keine Vorlagen-Syntax dort, Texte über `pdhT("…")`.
- **Sprache:** Oberfläche, Handbuch, CHANGELOG, Commit-Nachrichten Deutsch.
- Nur am aktiven Server: `h.syncRunner == nil` heißt Spiegel; Wartung `h.MaintLocked()`.

## Review Focus

Fünf Eingaben bzw. Fehlerfälle, die die Prüfung besonders ansehen soll – jeder mit einem Test in der Aufgabe, der den
Code gehört:

1. **Normal angelegter Vorgang mit gleicher Anlage, gleichem Titel, gleichem Zeitraum** sowie ein importierter
   Vorgang eines **anderen** Profils werden nie ausgewählt – auch nicht, wenn das andere Profil gelöscht ist.
   Test: `TestPurgeSelectNeverManualOrForeignProfile` (Aufgabe 3).
2. **Vorgang mit Zeitbuchung oder verbrauchtem Material, in der Vorschau angekreuzt**, bleibt stehen; der Kern
   `recmove.DeleteRecord` verweigert ihn auch bei direktem Aufruf. Tests: `TestDeleteRecordNeverWithBookings`
   (Aufgabe 2), `TestPurgeTickedKeepsBookings` (Aufgabe 6).
3. **Sicherung scheitert** (oder läuft schon eine andere Sicherung und endet mit Fehler): nichts gelöscht, Profil nicht
   angehalten, Protokoll „fehlgeschlagen: Sicherung“. Test: `TestPurgeJobBackupFails` (Aufgabe 8).
4. **Spiegel, Wartungssperre beim Start und Wartung, die mitten im Auftrag beginnt**: abgewiesen bzw. Stopp nach dem
   laufenden Vorgang, Protokoll „abgebrochen nach n von m“. Test: `TestPurgeJobMirrorAndMaintenance` (Aufgabe 8).
5. **Rechte je Vorgang im Hintergrund**: `faults.admin` nur in Abteilung A → Störungen aus B bleiben „kein Recht“;
   Recht wird nach dem Start entzogen → ab dem nächsten Vorgang „kein Recht“; gelöschtes Profil ohne `sync.admin`
   überall → 403. Tests: `TestPurgePermPerRecord`, `TestPurgeOrphanNeedsEverywhere` (Aufgabe 9).

## Festlegungen des Planers

1. **Eigene Protokolltabellen `sync_purges`/`sync_purge_items` ohne Fremdschlüssel aufs Profil.** Grund:
   `sync_runs` hängt mit `ON DELETE CASCADE` am Profil; Protokolle gelöschter Profile gingen sonst verloren.
   Solange das Profil besteht, gibt es zusätzlich einen Eintrag in `sync_runs` mit Richtung `loeschen`.
2. **„Nummer“ im Protokoll = Fremdschlüssel.** Grund: Tickets, Störungen, Stillstände haben im PDH keine eigene
   Nummernspalte; der Fremdschlüssel ist die Nummer, die der Anwender aus dem Fremdsystem kennt. Rüstzeiten
   bekommen zusätzlich `ruesten.Number`.
3. **Zeitraum der Übernahme = `created_at` des `sync_origin`-Verlaufseintrags**, sonst `created_at` des Vorgangs.
   Grund: Bei Historien-Importen liegt `created_at` des Vorgangs in der Vergangenheit des Fremdsystems.
4. **Schlüssel der Quelle werden mit Filter, aber ohne Zeitfenster (`window_days`) gelesen.** Grund: Mit Zeitfenster
   gälten alle älteren Zeilen als „nicht mehr geliefert“ und würden gelöscht.
5. **Vorgänge, die zusätzlich mit einem anderen Profil verknüpft sind, bleiben immer** („bleibt: anderes Profil“).
   Grund: Das andere Profil würde sie sonst als „Datensatz im PDH nicht mehr vorhanden“ melden.
6. **Abgeleitete Stillstände** (`downtimes.origin = 'sync'`, `fault_id` = Störung im Auftrag, selbst unbearbeitet)
   gehen mit der Störung und zählen als Stillstand. Andere Stillstände an der Störung machen sie „bearbeitet“.
7. **Ein Auftrag gleichzeitig im ganzen Server** (nicht je Profil wie Retro). Grund: Jeder Auftrag legt eine
   Sicherung an; zwei gleichzeitige Sicherungen und Löschläufe bringen nichts und belasten den Server.
8. **Sicherung über ein ersetzbares Feld `Handler.purgeBackupHook`** (Standard: `createBackup` mit Art `imports`
   unter `backupMu.Lock`). Grund: Tests laufen ohne `pg_dump`; der echte Weg wird einmal in Aufgabe 8 mit der
   Labor-Datenbank geprüft, sofern `pg_dump` vorhanden ist (sonst `t.Skip` mit Grund).
9. **Anhänge in der Sicherung nur, wenn ein angekreuzter Vorgang Anhänge hat** – bis der Anwender Frage 1 anders
   entscheidet. Grund: Unbearbeitete Importe haben keine Anhänge, es wird also keine Datei gelöscht; das Anhangsverzeichnis
   kann sehr groß sein.
10. **Gelöschte Profile über eigene Routen `/sync/imports/orphan/{id}/…` mit `gateEverywhere`.** Grund: Ein fehlendes
    Profil hat keine Abteilung; `rbac.HasPermissionInDepartment` erlaubt dann jede Abteilungsbefugnis – zu weit.
11. **Fingerabdruck** = Einrichtung (`syncRetroFingerprint`, bei gelöschtem Profil leer) + Auswahl + sortierte Liste
    (Art, Kennung, `updated_at`) der zu löschenden und angekreuzten Vorgänge, SHA-256. Grund: Jede Änderung zwischen
    Vorschau und Ausführung führt zum Abbruch vor dem ersten Löschen.
12. **Rechte im Hintergrund über `h.permRecFor(ctx, actor, perm, refType, id)`** mit Benutzer-ID und Rolle,
    gleichwertig zu `hasPermRec` (Admin-Rolle wie `actorIsAdmin`). Grund: Der Auftrag hat keinen Request; ein Test
    vergleicht beide für dieselben Fälle.
13. **Gesperrte Verknüpfung als neue Konstante `LinkErrPurged`** („Vorgang im PDH gelöscht – wird nicht neu
    eingelesen“) in `terminalLinkErrors`; Zulauf, Retro und Kommentar-Übernahme überspringen sie immer (anders als
    `LinkErrRecordGone`, der bei geänderter Zeile erneut geprüft wird).
14. **Profil nach dem Löschen:** `Store.HaltForPurge` setzt `angehalten`, leert `test_dry_at`/`test_write_at` und bei
    „neu einlesen“ den Cursor – in einem Schritt **nach** der Sicherung und **vor** dem ersten Löschen.

## Offene Fragen an den Anwender

Gebaut wird jeweils nach der Empfehlung, bis der Anwender anders entscheidet.

1. **Sicherung mit oder ohne Anhänge?**
   a) Immer Datenbank und Anhänge (sicher, kann bei großem Anhangsordner lange dauern).
   b) Datenbank immer, Anhänge nur, wenn ein angekreuzter Vorgang Anhänge hat.
   *Empfehlung: b* – unbearbeitete Importe haben keine Anhänge, gelöscht werden Dateien nur bei Angekreuztem.
2. **Wie lange bleiben die Sicherungen „Vor Importe löschen“?**
   a) Wie manuelle Sicherungen: nie automatisch gelöscht, man räumt sie unter Datensicherung selbst weg.
   b) Nach 30 Tagen automatisch gelöscht.
   c) Die letzten drei bleiben.
   *Empfehlung: a* – gleiche Regel wie heute, kein neuer Aufräumlauf.
3. **Zählen eine Aktion am Leitstand oder ein Kommentar an der Anlage, der den Vorgang nennt, als „bearbeitet“?**
   a) Ja (Vorgang bleibt standardmäßig, ankreuzbar).
   b) Nein (wird mitgelöscht, der Verweis verschwindet).
   *Empfehlung: a* – lieber einmal zu viel ankreuzen als eine Arbeit still verlieren.

---

### Aufgabe 1: Migration – Protokoll und Richtung `loeschen`

**Files:**
- Create: `migrations/NNN_sync_purge.up.sql`
- Modify: `migrations/checksums.txt`
- Create: `internal/modules/extsync/purge_store.go`
- Test: `internal/modules/extsync/purge_store_integration_test.go`

**Interfaces:**
- Consumes: `extsync.Store` (`internal/modules/extsync/store.go`), Testhilfen `newInFix`, `cleanupProfileRecords`
  (`inbound_integration_test.go`).
- Produces:
  ```go
  const DirPurge = "loeschen"
  type Purge struct {
      ID, ProfileID, ProfileName, UserID, UserName, Reason, Selection, BackupName, State, Message string
      Refetch                                                                                     bool
      Deleted, Kept                                                                               map[string]int // je Art
      StartedAt                                                                                   time.Time
      FinishedAt                                                                                  *time.Time
  }
  type PurgeItemRow struct{ Kind, RefID, ForeignKey, Title, Asset, Result, Reason string }
  func (s *Store) StartPurge(ctx context.Context, p Purge) (string, error)
  func (s *Store) FinishPurge(ctx context.Context, id, state, message string, deleted, kept map[string]int) error
  func (s *Store) AddPurgeItems(ctx context.Context, purgeID string, items []PurgeItemRow) error
  func (s *Store) Purges(ctx context.Context, profileID string, limit int) ([]Purge, error) // "" = alle
  func (s *Store) PurgeItems(ctx context.Context, purgeID string) ([]PurgeItemRow, error)
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPurgeStoreRoundTrip(t *testing.T) {
      f := newInFix(t, fixOpt{})
      ctx := context.Background()
      id, err := f.sf.s.StartPurge(ctx, Purge{ProfileID: f.p.ID, ProfileName: f.p.Name, UserID: systemUser,
          Reason: "Test", Selection: `{"kinds":["ticket"]}`, Refetch: true})
      must(t, err)
      t.Cleanup(func() { _, _ = f.sf.pool.Exec(context.Background(), `DELETE FROM sync_purges WHERE id = $1::uuid`, id) })
      must(t, f.sf.s.AddPurgeItems(ctx, id, []PurgeItemRow{{Kind: "ticket", RefID: newUUID(t), ForeignKey: "7",
          Title: "Lager", Result: "geloescht"}}))
      must(t, f.sf.s.FinishPurge(ctx, id, "fertig", "", map[string]int{"ticket": 1}, map[string]int{}))
      // Protokoll überlebt das Löschen des Profils
      must(t, f.sf.s.DeleteProfile(ctx, f.p.ID))
      got, err := f.sf.s.Purges(ctx, f.p.ID, 10)
      must(t, err)
      if len(got) != 1 || got[0].State != "fertig" || got[0].Deleted["ticket"] != 1 || !got[0].Refetch {
          t.Fatalf("Protokoll: %+v", got)
      }
      items, err := f.sf.s.PurgeItems(ctx, id)
      must(t, err)
      if len(items) != 1 || items[0].ForeignKey != "7" {
          t.Fatalf("Vorgänge: %+v", items)
      }
  }

  func TestSyncRunsAcceptPurgeDirection(t *testing.T) {
      f := newInFix(t, fixOpt{})
      if _, err := f.sf.s.StartRun(context.Background(), f.p.ID, DirPurge); err != nil {
          t.Fatalf("Richtung loeschen: %v", err)
      }
  }
  ```
  (`newUUID` – kleine Hilfe im Testpaket, falls nicht vorhanden: `SELECT pdh_uuid_v7()::text`.)

- [ ] **Schritt 2: ROT** – `go test ./internal/modules/extsync -run 'TestPurgeStoreRoundTrip|TestSyncRunsAcceptPurgeDirection' -count=1`
  scheitert (Tabelle fehlt, Prüfregel lehnt `loeschen` ab).

- [ ] **Schritt 3: Umsetzung** – Migration:

  ```sql
  -- NNN_sync_purge.up.sql
  -- Importe eines Fremdsystems löschen (Entwurf 2026-12-05-importe-loeschen, Abschnitt 8).
  -- Protokoll ohne Fremdschlüssel aufs Profil: es bleibt nach dem Löschen des Profils lesbar.
  ALTER TABLE sync_runs DROP CONSTRAINT IF EXISTS sync_runs_direction_check;
  ALTER TABLE sync_runs ADD CONSTRAINT sync_runs_direction_check
    CHECK (direction IN ('herein','hinaus','test','umstellen','loeschen')) NOT VALID;

  CREATE TABLE IF NOT EXISTS sync_purges (
      id            UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
      profile_id    UUID NOT NULL,
      profile_name  TEXT NOT NULL DEFAULT '',
      user_id       UUID REFERENCES users(id) ON DELETE SET NULL,
      user_name     TEXT NOT NULL DEFAULT '',
      reason        TEXT NOT NULL CHECK (reason <> ''),
      selection     JSONB NOT NULL DEFAULT '{}',
      refetch       BOOLEAN NOT NULL DEFAULT true,
      backup_name   TEXT NOT NULL DEFAULT '',
      state         TEXT NOT NULL CHECK (state IN ('laufend','fertig','fehlgeschlagen','abgebrochen')),
      message       TEXT NOT NULL DEFAULT '',
      deleted       JSONB NOT NULL DEFAULT '{}',
      kept          JSONB NOT NULL DEFAULT '{}',
      started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
      finished_at   TIMESTAMPTZ
  );
  CREATE INDEX IF NOT EXISTS idx_sync_purges_profile ON sync_purges (profile_id, started_at DESC);
  -- Höchstens ein laufender Auftrag im ganzen Server (Festlegung 7).
  CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_purges_running ON sync_purges ((true)) WHERE state = 'laufend';

  CREATE TABLE IF NOT EXISTS sync_purge_items (
      id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
      purge_id    UUID NOT NULL REFERENCES sync_purges(id) ON DELETE CASCADE,
      kind        TEXT NOT NULL CHECK (kind IN ('ticket','fault','setup','clean','downtime')),
      ref_id      UUID NOT NULL,
      foreign_key TEXT NOT NULL DEFAULT '',
      title       TEXT NOT NULL DEFAULT '',
      asset       TEXT NOT NULL DEFAULT '',
      result      TEXT NOT NULL CHECK (result IN ('geloescht','bleibt')),
      reason      TEXT NOT NULL DEFAULT ''
  );
  CREATE INDEX IF NOT EXISTS idx_sync_purge_items_purge ON sync_purge_items (purge_id);
  ```
  `purge_store.go` mit den Methoden oben (JSON für `deleted`/`kept` über `encoding/json`). Prüfsumme eintragen:
  `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.

- [ ] **Schritt 4: GRÜN** – beide Tests und `go test ./pkg/database -run TestMigrationsFrozen` grün.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Protokolltabellen und Laufart loeschen (Migration)"`

### Aufgabe 2: recmove – Verhalten beim Löschen je Tabelle und `DeleteRecord`

**Files:**
- Modify: `internal/core/recmove/tables.go` (Feld `OnDelete` an `fkRef` und `polyRef`, Konstanten, `NeverRefs`)
- Create: `internal/core/recmove/delete.go`
- Modify: `internal/core/recmove/recmove_integration_test.go` (`TestReferenceListComplete`)
- Create: `internal/core/recmove/delete_integration_test.go`

**Interfaces:**
- Consumes: `fkRefs`, `polyRefs`, `Excluded`, `GuardColumns`, `Covered`, `histRef`/`family` (`recmove.go`),
  Testhilfen `testPool`, `newInfra`, `newSyncLink`, `count`, `must`, `systemUser`.
- Produces:
  ```go
  const (
      DelCascade = "cascade" // Fremdschlüssel mit ON DELETE CASCADE erledigt es
      DelSetNull = "setnull" // Fremdschlüssel SET NULL; ob das zulässig ist, entscheidet die Schutzprüfung vorher
      DelRows    = "rows"    // DeleteRecord löscht die Zeilen (polymorphe Bezüge, record_moved)
      DelNever   = "never"   // gibt es Zeilen, wird der Vorgang nie gelöscht (Zeit, Material)
  )
  var ErrNeverDelete = errors.New("recmove: Vorgang hat Zeit- oder Materialbuchungen")
  // NeverRefs: "tabelle.spalte" aller DelNever-Bezüge (für die Schutzprüfung in extsync).
  func NeverRefs() []string
  // DeleteRecord löscht einen Vorgang (kind: ticket, fault, setup, clean, downtime) samt DelRows-Bezügen und
  // record_moved-Einträgen in tx. Gibt es DelNever-Zeilen, kommt ErrNeverDelete und nichts ist gelöscht.
  func DeleteRecord(ctx context.Context, tx pgx.Tx, kind, id string) (Deleted, error)
  type Deleted struct{ Rows map[string]int; Attachments []string } // Dateipfade für das Löschen nach dem Commit
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  // Jede Referenz hat ein Verhalten beim Löschen; Zeit und Material sind DelNever.
  func TestReferenceListHasDeleteBehaviour(t *testing.T) {
      for _, r := range fkRefs {
          if r.OnDelete == "" {
              t.Errorf("%s.%s: OnDelete fehlt", r.Table, r.Column)
          }
      }
      for _, r := range polyRefs {
          if r.OnDelete == "" {
              t.Errorf("%s: OnDelete fehlt", r.Table)
          }
      }
      never := strings.Join(NeverRefs(), " ")
      for _, want := range []string{"time_entries.ref_id", "work_sessions.ref_id", "stock_movements.ticket_id", "stock_movements.fault_id"} {
          if !strings.Contains(never, want) {
              t.Errorf("%s muss DelNever sein (Anti-Ziel: Buchungen bleiben)", want)
          }
      }
  }

  func TestDeleteRecordNeverWithBookings(t *testing.T) {
      pool := testPool(t)
      ctx := context.Background()
      tid := newTicket(t, pool) // Hilfe wie newInfra: INSERT … origin='sync', Cleanup
      _, err := pool.Exec(ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at)
          VALUES ($1::uuid, 'ticket', $2::uuid, now() - interval '1 hour', now())`, systemUser, tid)
      must(t, err)
      tx, err := pool.Begin(ctx)
      must(t, err)
      defer tx.Rollback(ctx) //nolint:errcheck
      if _, err := DeleteRecord(ctx, tx, KindTicket, tid); !errors.Is(err, ErrNeverDelete) {
          t.Fatalf("erwartet ErrNeverDelete, bekam %v", err)
      }
  }

  func TestDeleteRecordLeavesNoOrphans(t *testing.T) {
      pool := testPool(t)
      ctx := context.Background()
      for _, kind := range []string{KindTicket, KindFault, KindSetup, KindClean, KindDowntime} {
          id := newRecord(t, pool, kind) // mit Verlauf, Kategorie, Feldwert, record_moved-Eintrag, Reservierungsbewegung
          tx, err := pool.Begin(ctx)
          must(t, err)
          if _, err := DeleteRecord(ctx, tx, kind, id); err != nil {
              t.Fatalf("%s: %v", kind, err)
          }
          must(t, tx.Commit(ctx))
          left, err := Leftovers(ctx, pool, id)
          must(t, err)
          if len(left) != 0 {
              t.Errorf("%s: Waisen %v", kind, left)
          }
          if n := count(t, pool, `SELECT count(*) FROM record_moved WHERE old_id = $1::uuid OR new_id = $1::uuid`, id); n != 0 {
              t.Errorf("%s: record_moved bleibt", kind)
          }
      }
  }
  ```
  In `TestReferenceListComplete` zusätzlich: jede von `Covered` gefundene Spalte hat ein `OnDelete` (Ausnahmen in
  `Excluded` ausgenommen).

- [ ] **Schritt 2: ROT** – `go test ./internal/core/recmove -run 'TestReferenceList|TestDeleteRecord' -count=1`
  kompiliert nicht (`OnDelete`, `DeleteRecord` fehlen).

- [ ] **Schritt 3: Umsetzung** – `OnDelete` je Eintrag nach Entwurf 3.4 setzen: Kommentare, Maßnahmen,
  `*_pending_parts` `DelCascade`; `stock_movements.*` `DelNever` mit Bedingung `type NOT IN ('reserve','unreserve')`
  (Feld `NeverWhere`), `tasks.linked_*`, `tickets.linked_fault_id`, `faults.linked_ticket_id`, `setup_times.fault_id`,
  `downtimes.fault_id`, `energy_threshold_state`, `it_net_alarm_state`, `app_requests` `DelSetNull`;
  `time_entries`/`work_sessions` `DelNever`; alle übrigen polymorphen Bezüge `DelRows`. `DeleteRecord`:
  1. `DelNever` zählen (je Tabelle mit `NeverWhere`) → `ErrNeverDelete`;
  2. Dateipfade der Anhänge lesen, dann alle `DelRows` löschen (Typwerte über dieselbe Abbildung wie `mover.poly`,
     d. h. `histRef(kind)` bzw. `family(kind)`);
  3. `DELETE FROM record_moved WHERE old_id = $1 OR new_id = $1`;
  4. Zeile des Vorgangs löschen (`tickets`, `faults`, `setup_times` mit `kind`, `downtimes`).

- [ ] **Schritt 4: GRÜN** – alle drei Tests und `TestReferenceListComplete` grün; `go test ./internal/core/recmove -count=1`.

- [ ] **Schritt 5: Commit** – `git commit -m "recmove: Verhalten beim Löschen je Bezug und DeleteRecord"`

### Aufgabe 3: Auswahl der Importe

**Files:**
- Create: `internal/modules/extsync/purge_select.go`
- Test: `internal/modules/extsync/purge_select_integration_test.go`

**Interfaces:**
- Consumes: `archive.Kinds` (`internal/core/archive/archive.go`: `Table`, `HistoryRef`, `DoneCond`), Verlaufseintrag
  `actionOrigin` mit Text `<Profil>|<Fremdschlüssel>|…` in `record_history.message`, `sync_links`.
- Produces:
  ```go
  type PurgeFilter struct {
      ProfileID string
      Kinds     []string        // ticket, fault, setup, clean, downtime; leer = alle
      From, To  time.Time       // Übernahme (Festlegung 3); Nullwert = offen
      States    []string        // offen, erledigt, archiviert; leer = alle
      Missing   map[string]bool // nur diese Fremdschlüssel (Haken „nicht mehr geliefert“); nil = Haken aus
  }
  type PurgeItem struct {
      Kind, ID, ForeignKey, Title, Asset, DeptID string
      ImportedAt, UpdatedAt                       time.Time
      OtherProfile                                bool // auch mit einem anderen Profil verknüpft (Festlegung 5)
  }
  func SelectImports(ctx context.Context, db dbConn, f PurgeFilter) ([]PurgeItem, error)
  // ImportCounts: Zahl je Profil und Art (offen/erledigt/archiviert), auch gelöschter Profile (Seite, Aufgabe 10).
  type ImportCount struct{ ProfileID, ProfileName, Kind string; Open, Done, Archived int; ProfileGone bool }
  func ImportCounts(ctx context.Context, db dbConn) ([]ImportCount, error)
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPurgeSelectNeverManualOrForeignProfile(t *testing.T) {
      f := newInFix(t, fixOpt{target: RefTicket})
      g := newInFix(t, fixOpt{target: RefTicket}) // zweites Profil
      f.row("1", map[string]any{"Titel": "Lager heiß"})
      f.run()
      g.row("1", map[string]any{"Titel": "Lager heiß"})
      g.run()
      manual := f.manualTicket("Lager heiß") // gleiche Anlage, gleicher Titel, gleicher Zeitpunkt, origin = ''
      must(t, g.sf.s.DeleteProfile(context.Background(), g.p.ID)) // auch gelöschte fremde Profile zählen nicht
      items, err := SelectImports(context.Background(), f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
      must(t, err)
      if len(items) != 1 || items[0].ForeignKey != "1" {
          t.Fatalf("Auswahl: %+v", items)
      }
      for _, it := range items {
          if it.ID == manual {
              t.Fatal("normal angelegter Vorgang ausgewählt")
          }
      }
  }

  func TestPurgeSelectFilters(t *testing.T) {
      // Art, Zeitraum der Übernahme (sync_origin), Zustand offen/erledigt/archiviert, Missing-Menge
  }

  func TestPurgeSelectDeletedProfile(t *testing.T) {
      // Profil löschen → Auswahl über sync_origin findet dieselben Vorgänge; OtherProfile = false
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/modules/extsync -run TestPurgeSelect -count=1` kompiliert nicht.

- [ ] **Schritt 3: Umsetzung** – je Art eine Abfrage über `archive.Kinds[kindKey]`:
  `origin = 'sync'` **und** (`EXISTS sync_links l WHERE l.profile_id = $1 AND l.ref_type = $kind AND l.ref_id = r.id`
  **oder** `EXISTS record_history h WHERE h.ref_type = $histRef AND h.ref_id = r.id AND h.action = 'sync_origin'
  AND left(h.message, 37) = $1 || '|'`); für `setup`/`clean` zusätzlich `r.kind`. Fremdschlüssel aus der Verknüpfung,
  sonst zweites Feld des Verlaufstexts. Zustand: `archived_at IS NOT NULL` = archiviert, sonst `DoneCond` = erledigt,
  sonst offen. `OtherProfile` = Verknüpfung mit `profile_id <> $1`. Abteilung über die Anlage (wie
  `recordDeptSource`). Sortierung nach Art, `ImportedAt`, Kennung.

- [ ] **Schritt 4: GRÜN** – drei Tests grün.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Auswahl über die Herkunft des Profils"`

### Aufgabe 4: Schutzprüfung „von Hand bearbeitet“

**Files:**
- Create: `internal/modules/extsync/purge_guard.go`
- Test: `internal/modules/extsync/purge_guard_integration_test.go`

**Interfaces:**
- Consumes: `personSQL` (`retro_archive.go`), `recmove.NeverRefs()`, `sync_comment_imports`, Verlauf
  `action = 'sync'`, `field_name = 'action'`, `new_value` = Text der Maßnahme (`addImportedTx`, `target.go`).
- Produces:
  ```go
  const (
      KeepBooked  = "Zeit oder Material gebucht"      // nie ankreuzbar
      KeepOther   = "auch mit einem anderen Profil verknüpft" // nie ankreuzbar
      KeepEdited  = "von Hand bearbeitet"             // ankreuzbar
      KeepNoPerm  = "kein Recht"
      KeepInvent  = "Inventur"                        // Text aus dem Auslöser
  )
  type GuardResult struct{ Hard string; Edited []string } // Hard = KeepBooked/KeepOther; Edited = Gründe 1–3, 5
  // purgeGuard prüft einen Vorgang in tx (Zeile vorher FOR UPDATE gesperrt). inJob: Kennungen des Auftrags (Fall 5).
  func purgeGuard(ctx context.Context, tx pgx.Tx, it PurgeItem, inJob map[string]bool) (GuardResult, error)
  ```

- [ ] **Schritt 1: Test zuerst** – Tabellentest, je Fall ein frisch importierter Vorgang und genau eine Änderung:

  ```go
  func TestPurgeGuardCases(t *testing.T) {
      cases := []struct {
          name   string
          setup  func(f *inFix, id string)
          hard   string
          edited bool
      }{
          {"unbearbeitet", func(*inFix, string) {}, "", false},
          {"Status durch Person", func(f *inFix, id string) { f.personHistory(id, "status") }, "", true},
          {"Kommentar einer Person", func(f *inFix, id string) { f.personComment(id) }, "", true},
          {"übernommener Kommentar (Systembenutzer)", func(f *inFix, id string) { f.importComment(id) }, "", false},
          {"übernommene Maßnahme mit zugeordnetem Benutzer", func(f *inFix, id string) { f.importActionAs(id, f.person) }, "", false},
          {"übernommene Maßnahme nach Löschen des Profils", func(f *inFix, id string) { f.importActionAs(id, f.person); f.dropProfile() }, "", false},
          {"Anhang", func(f *inFix, id string) { f.attachment(id) }, "", true},
          {"Reservierung", func(f *inFix, id string) { f.reserve(id) }, "", true},
          {"verknüpfte Aufgabe", func(f *inFix, id string) { f.linkedTask(id) }, "", true},
          {"Leitstand-Aktion", func(f *inFix, id string) { f.dashboardAction(id) }, "", true},
          {"automatisch archiviert", func(f *inFix, id string) { f.autoArchive(id) }, "", false},
          {"Zeitbuchung", func(f *inFix, id string) { f.timeEntry(id) }, KeepBooked, false},
          {"Materialverbrauch", func(f *inFix, id string) { f.consume(id) }, KeepBooked, false},
          {"zweites Profil", func(f *inFix, id string) { f.linkOtherProfile(id) }, KeepOther, false},
      }
      // je Fall: Import, setup, purgeGuard in Transaktion, Hard und len(Edited) > 0 prüfen
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/modules/extsync -run TestPurgeGuardCases -count=1` scheitert.

- [ ] **Schritt 3: Umsetzung** – eine Abfrage je Gruppe:
  - **Hard:** `recmove.NeverRefs()` (mit `NeverWhere`) → `KeepBooked`; Verknüpfung anderer Profile → `KeepOther`.
  - **Edited:** Verlauf mit `personSQL("h.created_by")`; Kommentare, deren `user_id` keine Person ist oder die in
    `sync_comment_imports` stehen, zählen nicht; Maßnahmen zählen nicht, wenn `sync_comment_imports` sie nennt oder ein
    Verlaufseintrag `action = 'sync' AND field_name = 'action' AND new_value = description` des Systembenutzers existiert;
    Anhänge, Reservierungen (`*_pending_parts`), `tasks.linked_*`, `record_external_parties`,
    `chat_message_links`, `microsoft_calendar_links`, `global_dashboard_actions`, `terminal_vorgang_people`,
    `infrastructure_comments`, `app_steps`; verknüpftes Ticket/Störung, Rüstzeit oder Stillstand außerhalb `inJob`
    (abgeleitete Stillstände nach Festlegung 6 zählen nicht).
  Ein Wächtertest `TestPurgeGuardCoversNeverRefs` vergleicht die geprüften „never“-Bezüge mit `recmove.NeverRefs()`.

- [ ] **Schritt 4: GRÜN** – `go test ./internal/modules/extsync -run TestPurgeGuard -count=1`.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Schutzprüfung bearbeiteter Vorgänge"`

### Aufgabe 5: Schlüssel der Quelle lesen („nicht mehr geliefert“)

**Files:**
- Create: `internal/modules/extsync/purge_keys.go`
- Test: `internal/modules/extsync/purge_keys_test.go` (mit `fakeForeign`), Labor-Test in
  `internal/modules/extsync/dialect_mssql_integration2_test.go` ergänzen

**Interfaces:**
- Consumes: `Foreign.Describe`, `Foreign.Query`, `Dialect.SelectRows`, `Dialect.NextCursor`, `Dialect.KeyValues`,
  `EncodeKey` (`model.go`), `Profile.FilterSQL`, `Profile.KeyColumns`.
- Produces:
  ```go
  var ErrKeysIncomplete = errors.New("abgleich: Quelle nicht vollständig gelesen")
  // SourceKeys liest alle Fremdschlüssel der Quelle mit Filter, ohne Zeitfenster (Festlegung 4), seitenweise nach
  // Schlüssel. Bricht das Lesen ab, kommt ErrKeysIncomplete – dann darf nichts als „nicht geliefert“ gelten.
  func SourceKeys(ctx context.Context, p *Profile, f Foreign, d Dialect, progress func(n int)) (map[string]bool, error)
  // MissingKeys: verknüpfte Fremdschlüssel des Profils, die nicht in keys stehen.
  func MissingKeys(linked []string, keys map[string]bool) map[string]bool
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestSourceKeysIgnoresWindowAndPages(t *testing.T) {
      ff := newFakeForeign(t, 2500) // Zeilen 1..2500, Zeile 3..10 älter als window_days
      p := &Profile{KeyColumns: []string{"Nr"}, FilterSQL: "Werk = 'A'", WindowDays: 30, SourceTable: "Meldungen"}
      keys, err := SourceKeys(context.Background(), p, ff, fakeDialect{}, nil)
      must(t, err)
      if len(keys) != ff.countFiltered() {
          t.Fatalf("%d Schlüssel, erwartet %d", len(keys), ff.countFiltered())
      }
      if ff.lastWindowDays != 0 {
          t.Fatal("Zeitfenster darf beim Lesen der Schlüssel nicht gelten")
      }
  }

  func TestSourceKeysIncomplete(t *testing.T) {
      ff := newFakeForeign(t, 2500)
      ff.failAfter = 1 // zweite Seite scheitert
      if _, err := SourceKeys(context.Background(), &Profile{KeyColumns: []string{"Nr"}}, ff, fakeDialect{}, nil); !errors.Is(err, ErrKeysIncomplete) {
          t.Fatalf("erwartet ErrKeysIncomplete, bekam %v", err)
      }
  }
  ```
  Labor-SQL-Server: `TestSourceKeysLab` liest `erp.Artikel` mit Filter und vergleicht mit `COUNT(*)`.

- [ ] **Schritt 2: ROT** – `go test ./internal/modules/extsync -run TestSourceKeys -count=1` kompiliert nicht.

- [ ] **Schritt 3: Umsetzung** – Schleife mit `d.SelectRows(t, nil, p.KeyColumns, "", "none", cursor, p.FilterSQL, 0, 1000)`,
  `d.KeyValues` → `EncodeKey`, `d.NextCursor` bis eine Seite kürzer als 1000 ist; jeder Fehler → `fmt.Errorf("%w: %v",
  ErrKeysIncomplete, err)`.

- [ ] **Schritt 4: GRÜN** – Tests grün, Labor-Test grün (übersprungen ohne Labor-SQL-Server).

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Schlüssel der Quelle ohne Zeitfenster lesen"`

### Aufgabe 6: Löschkern je Vorgang (Vorschau und Ausführung)

**Files:**
- Create: `internal/modules/extsync/purge.go`
- Test: `internal/modules/extsync/purge_integration_test.go`

**Interfaces:**
- Consumes: `SelectImports`, `purgeGuard`, `recmove.DeleteRecord`, `withRowTx`/`connOf` (`retro_archive.go`),
  `database.IsRefusal`/`UserError`.
- Produces:
  ```go
  type PurgeOptions struct {
      Dry      bool
      Ticked   map[string]bool                         // angekreuzte bearbeitete Vorgänge (Kennung)
      Refetch  bool                                    // true = Verknüpfung entfernen, false = LinkErrPurged
      Allowed  func(ctx context.Context, it PurgeItem) bool // Recht je Vorgang (Aufgabe 9)
      Stop     func() error                            // vor jedem Vorgang: Wartung/Abbruch (Aufgabe 8)
      Progress func(done, total int)
  }
  type PurgeOutcome struct {
      Item   PurgeItem
      Result string // geloescht | bleibt
      Reason string
      Edited []string
  }
  type PurgeResult struct {
      Outcomes        []PurgeOutcome
      Deleted, Kept   map[string]int
      OutboxDone      int
      Files           []string // nur Ausführung: nach dem Commit zu löschen
      Stopped         error
  }
  func (s *Store) PurgeImports(ctx context.Context, profileID string, items []PurgeItem, o PurgeOptions) (*PurgeResult, error)
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPurgeDryEqualsRunAndChangesNothing(t *testing.T) {
      f := newInFix(t, fixOpt{target: RefFault})
      for i := 1; i <= 5; i++ {
          f.row(strconv.Itoa(i), map[string]any{"Titel": "M" + strconv.Itoa(i)})
      }
      f.run()
      f.personComment(f.idOf("2")) // bearbeitet
      items, _ := SelectImports(f.ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
      before := f.snapshot() // Zahlen aller betroffenen Tabellen
      dry, err := f.sf.s.PurgeImports(f.ctx, f.p.ID, items, PurgeOptions{Dry: true, Refetch: true, Allowed: allowAll})
      must(t, err)
      if f.snapshot() != before {
          t.Fatal("Vorschau hat etwas geändert")
      }
      run, err := f.sf.s.PurgeImports(f.ctx, f.p.ID, items, PurgeOptions{Refetch: true, Allowed: allowAll})
      must(t, err)
      if !reflect.DeepEqual(dry.Deleted, run.Deleted) || !reflect.DeepEqual(dry.Kept, run.Kept) {
          t.Fatalf("Vorschau %v/%v ≠ Ausführung %v/%v", dry.Deleted, dry.Kept, run.Deleted, run.Kept)
      }
      if run.Deleted["fault"] != 4 || run.Kept["fault"] != 1 {
          t.Fatalf("Zahlen: %v %v", run.Deleted, run.Kept)
      }
  }

  func TestPurgeTickedKeepsBookings(t *testing.T) {
      // Vorgang A: Kommentar einer Person + angekreuzt → gelöscht
      // Vorgang B: Zeitbuchung + angekreuzt → bleibt KeepBooked
      // Vorgang C: Materialverbrauch + angekreuzt → bleibt KeepBooked; stock_movements unverändert
  }

  func TestPurgeSilentAndNoForeignWrites(t *testing.T) {
      // Profil mit Rückmeldung: ausstehender Wartelisteneintrag → erledigt mit Spur; danach keine neuen Zeilen in
      // sync_outbox, record_change_queue, push_alerts; fakeForeign.Exec nie aufgerufen
  }

  func TestPurgeReservationDuringStocktake(t *testing.T) {
      // Reservierung an Lagerort mit offener Inventur, angekreuzt → bleibt, Grund = Text des Auslösers, Bestand gleich
  }

  func TestPurgeDerivedDowntimeGoesWithFault(t *testing.T) {
      // Störung mit abgeleitetem Stillstand (origin sync) → beide gelöscht, Stillstand zählt als downtime;
      // Störung mit Terminal-Stillstand → bleibt KeepEdited
  }

  func TestPurgeLinkedPairInJob(t *testing.T) {
      // Ticket ↔ Störung, beide im Auftrag → beide gelöscht; nur eines im Auftrag → bleibt KeepEdited
  }

  func TestPurgeRowErrorDoesNotAbort(t *testing.T) {
      // ein Vorgang wird zwischen Auswahl und Löschen von Hand bearbeitet → bleibt; die übrigen werden gelöscht
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/modules/extsync -run TestPurge -count=1` scheitert.

- [ ] **Schritt 3: Umsetzung** – je Vorgang `withRowTx`: `SET LOCAL pdh.sync_origin = '1'`, `SET LOCAL
  pdh.sync_silent = '1'`, Zeile `FOR UPDATE` (fehlt sie → „schon gelöscht“, zählt nicht), `purgeGuard` →
  Hard-Grund oder (Edited und nicht angekreuzt) → bleibt; `o.Allowed` → sonst `KeepNoPerm`; abgeleitete Stillstände
  zuerst über `recmove.DeleteRecord(ctx, tx, KindDowntime, …)`; Warteliste der Verknüpfung erledigt mit Spur
  „Vorgang im PDH gelöscht – nicht gesendet“ (`OutboxDoneNote`) bzw. bei `Refetch` Verknüpfung löschen (Kaskade auf
  `sync_outbox`, `sync_comment_imports`); sonst Verknüpfung `last_error = LinkErrPurged`, `ref_id` bleibt;
  `recmove.DeleteRecord`. Ablehnung aus dem Auslöser (`database.IsRefusal`) → `KeepInvent` mit deren Text.
  `Dry` → Rollback statt Commit. Nach jedem Commit `o.Stop()`; Fehler → `Stopped`, Schleife endet.

- [ ] **Schritt 4: GRÜN** – alle Tests dieser Aufgabe grün; `go test ./internal/modules/extsync -count=1`.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Löschkern je Vorgang mit Vorschau"`

### Aufgabe 7: Verknüpfung gesperrt oder neu einlesen; Profil anhalten

**Files:**
- Modify: `internal/modules/extsync/model.go` (`LinkErrPurged`)
- Modify: `internal/modules/extsync/store.go` (`terminalLinkErrors`, `HaltForPurge`)
- Modify: `internal/modules/extsync/inbound.go` (`handleRow`), `retro.go` (`retroRow`), `comments_run.go`
- Test: `internal/modules/extsync/purge_link_integration_test.go`

**Interfaces:**
- Consumes: `Store.Arm` (verlangt `test_dry_at`), `Store.RetryLinks`, `inboundRun.handleRow`, `inboundRun.retroRow`.
- Produces:
  ```go
  const LinkErrPurged = "Vorgang im PDH gelöscht – wird nicht neu eingelesen"
  // HaltForPurge: angehalten mit Hinweis, Testzeiten leer, bei refetch Cursor ''.
  func (s *Store) HaltForPurge(ctx context.Context, id, note string, refetch bool) error
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPurgeKeepLinkBlocksReimport(t *testing.T) {
      f := newInFix(t, fixOpt{target: RefTicket})
      f.row("1", map[string]any{"Titel": "A"})
      f.run()
      f.purgeAll(false) // gelöscht lassen
      f.row("1", map[string]any{"Titel": "A geändert"})
      f.run()
      if n := f.count(`SELECT count(*) FROM tickets WHERE origin = 'sync' AND title LIKE 'A%'`); n != 0 {
          t.Fatalf("neu angelegt trotz Sperre: %d", n)
      }
      // auch Retro und „Erneut versuchen“ lassen die Verknüpfung aus
  }

  func TestPurgeRefetchReimports(t *testing.T) {
      f := newInFix(t, fixOpt{target: RefTicket})
      f.row("1", map[string]any{"Titel": "A"})
      f.run()
      f.purgeAll(true) // neu einlesen
      p, _ := f.sf.s.GetProfile(f.ctx, f.p.ID)
      if p.State != StateHalted || p.TestDryAt != nil || p.Cursor != "" {
          t.Fatalf("Profil: %s %v %q", p.State, p.TestDryAt, p.Cursor)
      }
      if err := f.sf.s.Arm(f.ctx, f.p.ID, time.Now()); err == nil {
          t.Fatal("Scharf schalten ohne neuen Trockenlauf")
      }
      f.markDryRun()
      must(t, f.sf.s.Arm(f.ctx, f.p.ID, time.Now()))
      f.run()
      if n := f.count(`SELECT count(*) FROM tickets WHERE origin = 'sync' AND title = 'A'`); n != 1 {
          t.Fatalf("nicht neu eingelesen: %d", n)
      }
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/modules/extsync -run 'TestPurgeKeepLink|TestPurgeRefetch' -count=1`.

- [ ] **Schritt 3: Umsetzung** – `LinkErrPurged` in `terminalLinkErrors`; in `handleRow`, `retroRow` und der
  Kommentar-Übernahme vor jeder anderen Prüfung: `link.LastError == LinkErrPurged` → zählt als „unverändert“,
  nichts anlegen. `HaltForPurge` als ein `UPDATE sync_profiles SET state = 'angehalten', state_note = $2,
  test_dry_at = NULL, test_write_at = NULL, cursor = CASE WHEN $3 THEN '' ELSE cursor END, updated_at = now()`.

- [ ] **Schritt 4: GRÜN** – beide Tests und `go test ./internal/modules/extsync -count=1` grün.

- [ ] **Schritt 5: Commit** – `git commit -m "Abgleich: gesperrte Verknüpfung nach dem Löschen, Profil anhalten"`

### Aufgabe 8: Auftrag im Web – Sicherung, Exclusive, Fingerabdruck, Spiegel und Wartung

**Files:**
- Create: `internal/web/sync_purge.go`
- Modify: `internal/web/handler.go` (Feld `purgeBackupHook`, `purgeJobs`)
- Modify: `internal/web/backup.go` (Art `imports` → „Vor Importe löschen“ in der Bezeichnungsliste bei Zeile 989)
- Test: `internal/web/sync_purge_test.go`

**Interfaces:**
- Consumes: `syncRetroFingerprint`, `syncOpenForeign`, `h.syncRunner.Exclusive`, `h.MaintLocked()`,
  `createBackup(ctx, comps, kind, scheduleID, userID)`, `backupMu`, `componentLog("abgleich")`,
  `extsync.SelectImports`, `SourceKeys`, `PurgeImports`, `HaltForPurge`, `StartPurge`/`FinishPurge`/`AddPurgeItems`,
  `Store.StartRun`/`FinishRun`.
- Produces:
  ```go
  type purgeActor struct{ UserID, Role, Name string }
  type purgeRequest struct {
      ProfileID string; Filter extsync.PurgeFilter; Ticked map[string]bool
      Refetch, Dry bool; Reason, Fingerprint string; Actor purgeActor; OnlyMissing bool
  }
  type purgeJob struct {
      Dry bool; Done, Total int; Result *extsync.PurgeResult; PurgeID, Fingerprint, Err string
      Started, Finished time.Time
  }
  func (h *Handler) purgeStart(req purgeRequest) error            // lehnt Spiegel, Wartung, laufenden Auftrag ab
  func (h *Handler) purgeRun(req purgeRequest)                    // im Hintergrund
  func (h *Handler) purgeFingerprint(ctx context.Context, p *extsync.Profile, f extsync.PurgeFilter, items []extsync.PurgeItem, ticked map[string]bool) (string, error)
  // Feld am Handler, Standard nil = createBackup mit Art "imports"
  purgeBackupHook func(ctx context.Context, userID string, withUploads bool) (runID, name string, err error)
  ```

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPurgeJobBackupFails(t *testing.T) {
      h, connID := syncTestHandler(t, false)
      id := syncNewProfile(t, h, connID)
      seedImports(t, h, id, 3) // drei importierte Tickets über die Fake-Quelle
      h.purgeBackupHook = func(context.Context, string, bool) (string, string, error) {
          return "", "", errors.New("Platte voll")
      }
      st := runPurge(t, h, id, false) // Vorschau, dann Ausführung mit Fingerabdruck, wartet auf das Ende
      if st.Err == "" || countImports(t, h, id) != 3 {
          t.Fatalf("trotz gescheiterter Sicherung gelöscht: %+v", st)
      }
      if p := getProfile(t, h, id); p.State == extsync.StateHalted {
          t.Fatal("Profil angehalten, obwohl nichts gelöscht wurde")
      }
      if last := lastPurge(t, h, id); last.State != "fehlgeschlagen" || !strings.Contains(last.Message, "Sicherung") {
          t.Fatalf("Protokoll: %+v", last)
      }
  }

  func TestPurgeJobMirrorAndMaintenance(t *testing.T) {
      // 1. h.syncRunner = nil (Spiegel) → purgeStart lehnt ab, POST → 409 mit Text
      // 2. Wartungssperre beim Start → abgelehnt
      // 3. Wartung beginnt nach dem 2. von 5 Vorgängen (Hook in Stop) → 2 gelöscht, 3 bleiben,
      //    Protokoll „abgebrochen nach 2 von 5“, Profil angehalten
  }

  func TestPurgeJobFingerprintChanged(t *testing.T) {
      // Vorschau, dann Einrichtung ändern (Filter) → Ausführung lehnt ab, Sicherung wird gar nicht erst angelegt
  }

  func TestPurgeJobOrderBackupBeforeHalt(t *testing.T) {
      // Hook prüft beim Aufruf: Profil noch nicht angehalten; danach angehalten, Testzeiten leer;
      // Backup-Name steht im Protokoll; sync_runs hat einen Eintrag mit Richtung loeschen
  }

  func TestPurgeJobOnlyOneAtATime(t *testing.T) {
      // zweiter Start während der erste läuft → abgelehnt (auch für ein anderes Profil)
  }

  func TestPurgeRealBackup(t *testing.T) {
      // ohne Hook, pg_dump nötig (sonst t.Skip): backup_runs hat eine Zeile kind = 'imports', status ok
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/web -run TestPurgeJob -count=1` kompiliert nicht.

- [ ] **Schritt 3: Umsetzung** – nach dem Muster `syncRetroStartWeb`/`syncRetroRun`:
  1. `purgeStart`: Spiegel (`h.syncRunner == nil`), `h.MaintLocked()`, laufender Auftrag (Speicher und
     `uq_sync_purges_running`) → Fehler mit Anwendertext.
  2. `purgeRun`: `context.WithTimeout(context.Background(), 2*time.Hour)`, `defer` Recover. Bei bestehendem Profil
     alles in `h.syncRunner.Exclusive(ctx, p.ConnectionID, …)`.
  3. Menge neu bestimmen (bei `OnlyMissing` über `SourceKeys`/`MissingKeys`), Fingerabdruck vergleichen → sonst Ende
     ohne Änderung („Einrichtung oder Auswahl seit der Vorschau geändert“).
  4. Nur Ausführung: `StartPurge` (Zustand `laufend`), Sicherung über `purgeBackupHook` bzw. `backupMu.Lock()` +
     `createBackup(ctx, comps, "imports", "", userID)` mit `comps = [backupCompDatabase]` plus `backupCompUploads`,
     wenn ein angekreuzter Vorgang Anhänge hat (Festlegung 9). Fehler → `FinishPurge(…, "fehlgeschlagen", …)`, Ende.
  5. `HaltForPurge(ctx, id, "angehalten: Importe werden gelöscht", refetch)`, `StartRun(ctx, id, DirPurge)`.
  6. `PurgeImports` mit `Stop` = `MaintLocked()` → `ErrMaintenance`, `Allowed` aus Aufgabe 9, Fortschritt in den
     Auftrag. Danach Dateien der Anhänge löschen (Fehler nur ins Protokoll), `AddPurgeItems`, `FinishPurge`
     (`fertig` bzw. `abgebrochen`), `FinishRun`, `componentLog("abgleich")` mit Person, Profil, Zahlen, Grund.
  Bei gelöschtem Profil Schritte ohne `Exclusive`, `HaltForPurge`, `sync_runs`.

- [ ] **Schritt 4: GRÜN** – `go test ./internal/web -run 'TestPurgeJob|TestPurgeRealBackup' -count=1`.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Auftrag mit Pflichtsicherung, Spiegel- und Wartungsschutz"`

### Aufgabe 9: Rechte im Hintergrund und Gate-Regeln

**Files:**
- Modify: `internal/web/perm_gate.go` (`areaAdminPerm` um `"downtime": permDowntimeAdmin`, `"clean": permSetupAdmin`;
  `gateRules` für die neuen Routen)
- Create: `internal/web/sync_purge_perm.go`
- Test: `internal/web/sync_purge_perm_test.go`

**Interfaces:**
- Consumes: `h.rbac.Scope`, `h.rbac.HasPermissionInDepartment(userID, roleKey, perm, depts)`,
  `h.recordDepartments(ctx, refType, id)`, `users.RoleAdmin`, `syncRef`, `permSyncAdmin`, `gateEverywhere`.
- Produces:
  ```go
  // permRecFor: wie hasPermRec, aber für eine Person ohne Request (Festlegung 12).
  func (h *Handler) permRecFor(ctx context.Context, a purgeActor, perm, refType, id string) bool
  // purgeAllowed: sync.admin am Profil (bzw. überall bei gelöschtem Profil) UND Bereichsadministrator der Art
  // in der Abteilung des Vorgangs – geprüft vor jedem Vorgang.
  func (h *Handler) purgeAllowed(a purgeActor, profileID string, profileGone bool) func(context.Context, extsync.PurgeItem) bool
  ```
  Neue Gate-Regeln (POST):
  `^/sync/imports/` + uuid + `/(preview|run)` → `sync.admin`, `syncRef`;
  `^/sync/imports/orphan/` + uuid + `/(preview|run)` → `sync.admin`, `gateEverywhere`.

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPermRecForMatchesHasPermRec(t *testing.T) {
      // für Admin, Rolle mit Recht überall, Rolle mit Recht nur in Abteilung A, Rolle ohne Recht und je einen
      // Datensatz in A, in B und ohne Abteilung: permRecFor == hasPermRec
  }

  func TestPurgePermPerRecord(t *testing.T) {
      // Rolle: sync.admin überall, faults.admin nur in A. Zwei importierte Störungen (Anlage in A, Anlage in B).
      // Ausführung: A gelöscht, B bleibt „kein Recht“. Danach faults.admin in A entziehen und zweiten Auftrag:
      // erster Vorgang schon „kein Recht“.
  }

  func TestPurgeOrphanNeedsEverywhere(t *testing.T) {
      // gelöschtes Profil: Rolle mit sync.admin nur in Abteilung A → POST /sync/imports/orphan/{id}/preview → 403;
      // mit sync.admin überall → 200
  }

  func TestPurgeGateRules(t *testing.T) {
      want := map[string]string{
          "/sync/imports/01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b/preview":        permSyncAdmin,
          "/sync/imports/01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b/run":            permSyncAdmin,
          "/sync/imports/orphan/01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b/preview": permSyncAdmin,
          "/sync/imports/orphan/01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b/run":     permSyncAdmin,
      }
      for path, perm := range want {
          found := false
          for _, g := range gateRules {
              if strings.Contains(g.methods, "POST") && g.re.MatchString(path) && g.perm == perm {
                  found = true
              }
          }
          if !found {
              t.Errorf("keine Schranke %s für %s", perm, path)
          }
      }
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/web -run 'TestPermRecFor|TestPurgePerm|TestPurgeOrphan|TestPurgeGate' -count=1`.

- [ ] **Schritt 3: Umsetzung** – `permRecFor`: Rolle `admin` → true; sonst `Scope` (alles) bzw.
  `HasPermissionInDepartment(a.UserID, a.Role, perm, h.recordDepartments(ctx, refType, id))`.
  `purgeAllowed` prüft beides je Vorgang (Ref-Typ der Art: `ticket`, `fault`, `setup` für Rüstzeit und Ordnung &
  Sauberkeit, `downtime`). Gate-Regeln eintragen; die bisherige Regel für `/sync/{id}/…` darf die neuen Pfade nicht
  vorher fangen (Reihenfolge in `gateRules` prüfen).

- [ ] **Schritt 4: GRÜN** – Tests grün; `go test ./internal/web -run 'Gate' -count=1`.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Rechte je Vorgang und Schranken der neuen Wege"`

### Aufgabe 10: Seite „Importe verwalten“ mit Vorschau, Nachfrage, Protokoll und CSV

**Files:**
- Create: `internal/web/sync_imports.go`
- Create: `web/templates/sync_imports.gohtml`, `web/templates/widgets/sync_purge.gohtml`
- Create: `web/static/ui/pdh-purge.js` (Zahl eintippen, Haken, Fortschritt abfragen)
- Modify: `internal/web/handler.go` (Routen bei Zeile 1320 ff.), `internal/web/page_templates.go`
  (`pageExtraUses`: Schlüssel `sync-imports`, Vorlage `tplTabelle`, Parent `sync`), `internal/web/nav.go` /
  `internal/web/nav_areas.go` (Unterseite im Bereich Daten), `internal/web/page_actions.go` (Band der Seite)
- Test: `internal/web/sync_imports_test.go`

**Interfaces:**
- Consumes: `extsync.ImportCounts`, `Store.Purges`, `Store.PurgeItems`, `writeListCSV(w, filename, head, rows)`,
  `h.baseData(r, "sync-imports", …)`, `syncFragment`, `purgeStart`, Auftrag aus Aufgabe 8.
- Produces: Routen
  `GET /sync/imports` (Übersicht, `sync.view`), `GET /sync/imports/{id}` (Auswahl, `sync.admin` am Profil),
  `POST /sync/imports/{id}/preview`, `POST /sync/imports/{id}/run`, `GET /sync/imports/{id}/status` (Fragment),
  `GET /sync/imports/protocol/{purgeID}.csv`, dazu dieselben unter `/sync/imports/orphan/{id}/…`.

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestSyncImportsPageListsDeletedProfiles(t *testing.T) {
      // zwei Profile mit Importen, eines gelöscht → Übersicht zeigt beide, das gelöschte mit „Profil gelöscht“
      // und Verweis auf /sync/imports/orphan/{id}
  }

  func TestSyncImportsRunNeedsTypedCountAndReason(t *testing.T) {
      // POST run ohne Grund → 400 „Grund fehlt“; mit falscher Zahl → 400 „Zahl stimmt nicht“; richtig → Auftrag läuft
  }

  func TestSyncImportsPreviewShowsTickableEdited(t *testing.T) {
      // bearbeiteter Vorgang mit Checkbox name="tick" value=<id>; Vorgang mit Zeitbuchung ohne Checkbox, Grund sichtbar
  }

  func TestSyncImportsCSV(t *testing.T) {
      // Protokoll-CSV mit Kopf Art;Kennung;Fremdschlüssel;Titel;Anlage;Ergebnis;Grund
  }

  func TestSyncImportsMissingNeedsReachableSource(t *testing.T) {
      // syncReaderHook liefert Fehler → Vorschau mit Haken „nicht mehr geliefert“ meldet „unvollständig“,
      // Knopf „Löschen“ fehlt
  }
  ```
  Dazu laufen `TestEveryPageExactlyOneTemplate`, `TestDetailPrintRoutesRegistered`, `TestHelpCoversAllPages` mit.

- [ ] **Schritt 2: ROT** – `go test ./internal/web -run 'TestSyncImports|TestEveryPage|TestDetailPrint|TestHelpCovers' -count=1`.

- [ ] **Schritt 3: Umsetzung** – Seite nach Vorlage Tabelle: Übersicht je Profil und Art (offen/erledigt/archiviert),
  Protokolle darunter. Auswahlseite: Arten, Zeitraum, Zustand, Haken „nur, was die Quelle nach der berichtigten
  Einrichtung nicht mehr liefert“ (fehlt bei gelöschtem Profil), Knopf „Vorschau“. Vorschau-Fragment
  `sync-purge`: Tabelle je Art mit „wird gelöscht“ und den Gründen aus Aufgabe 4, Liste der bearbeiteten mit Haken,
  Hinweis zu Auswertungen; Nachfrage: Wahl „Danach neu einlesen“ (vorbelegt) / „gelöscht lassen“, Hinweis
  „Vorher legt das PDH eine Datensicherung an. Das Profil bleibt danach angehalten.“, Grund, Zahl eintippen.
  Fortschritt alle 2 s über `status`. Statusleiste über die vorhandenen Meldungen. Kein Inline-Skript in
  `base.gohtml`; Texte in `pdh-boot` `"t"`.

- [ ] **Schritt 4: GRÜN** – Tests grün; im neuen und klassischen Rahmen lokal ansehen (Fiori/Fluent, hell/dunkel,
  390/1366 px).

- [ ] **Schritt 5: Commit** – `git commit -m "Seite Importe verwalten mit Vorschau, Nachfrage und Protokoll"`

### Aufgabe 11: Verweis im Profil und Hinweis bei „Profil löschen“

**Files:**
- Modify: `web/templates/sync_profile.gohtml` (Karte „Importe löschen“ im Cockpit, Hinweis an „Profil löschen“)
- Modify: `internal/web/sync_pages.go` (`SyncPageData`/`syncProfileData`: Zahl der Importe)
- Modify: `internal/web/sync_actions.go` (`SyncDeleteWeb` – Nachfrage-Text)
- Test: `internal/web/sync_pages_test.go`

**Interfaces:**
- Consumes: `extsync.SelectImports` (nur Zahl), `syncCan(r, permSyncAdmin, id)`.
- Produces: Feld `ImportCount int` in den Profildaten; Verweis `/sync/imports/{id}`.

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestSyncProfileShowsImportCard(t *testing.T) {
      // Profil mit 3 Importen → Karte „Importe löschen“ mit „3 Vorgänge“ und Verweis /sync/imports/{id}
      // ohne sync.admin: Karte ohne Verweis
  }

  func TestSyncDeleteWarnsAboutImports(t *testing.T) {
      // Nachfrage beim Profil-Löschen nennt „Es gibt noch 3 Vorgänge aus diesem Profil“ und den Verweis;
      // das Löschen selbst löscht weiterhin keine Vorgänge
  }
  ```

- [ ] **Schritt 2: ROT** – `go test ./internal/web -run 'TestSyncProfileShowsImportCard|TestSyncDeleteWarns' -count=1`.

- [ ] **Schritt 3: Umsetzung** – Zahl über eine leichte Zählabfrage (gleiche Bedingung wie `SelectImports`, ohne
  Liste); Karte und Text; `hx-confirm` bzw. Nachfrage-Fenster mit Zahl.

- [ ] **Schritt 4: GRÜN** – Tests grün.

- [ ] **Schritt 5: Commit** – `git commit -m "Abgleich-Profil: Verweis auf Importe verwalten, Hinweis beim Löschen"`

### Aufgabe 12: Menge und Tempo

**Files:**
- Create: `internal/modules/extsync/purge_load_integration_test.go`
- Modify (nur bei Bedarf): Indizes per eigener Migration; `purge_select.go`, `purge_guard.go`

**Interfaces:**
- Consumes: `SelectImports`, `PurgeImports`.
- Produces: keine neuen Schnittstellen; ggf. Index auf `record_history (ref_type, action, left(message, 37))`.

- [ ] **Schritt 1: Test zuerst**

  ```go
  func TestPurgeThreeThousandUnderMinute(t *testing.T) {
      if testing.Short() {
          t.Skip("Mengentest")
      }
      f := newInFix(t, fixOpt{target: RefFault})
      f.bulkImport(3000) // 3000 Störungen mit Verlauf und Kategorie, wie auf dem Produktivtest-Server
      start := time.Now()
      items, err := SelectImports(f.ctx, f.sf.pool, PurgeFilter{ProfileID: f.p.ID})
      must(t, err)
      if _, err := f.sf.s.PurgeImports(f.ctx, f.p.ID, items, PurgeOptions{Dry: true, Allowed: allowAll}); err != nil {
          t.Fatal(err)
      }
      if d := time.Since(start); d > 60*time.Second {
          t.Fatalf("Vorschau %s", d)
      }
      start = time.Now()
      if _, err := f.sf.s.PurgeImports(f.ctx, f.p.ID, items, PurgeOptions{Refetch: true, Allowed: allowAll}); err != nil {
          t.Fatal(err)
      }
      if d := time.Since(start); d > 60*time.Second {
          t.Fatalf("Ausführung %s", d)
      }
  }
  ```

- [ ] **Schritt 2: ROT oder GRÜN messen** – `go test ./internal/modules/extsync -run TestPurgeThreeThousand -count=1 -v`;
  liegt es darüber, mit `EXPLAIN ANALYZE` die langsamste Abfrage der Schutzprüfung suchen.

- [ ] **Schritt 3: Umsetzung** – nur falls nötig: Schutzprüfung in Blöcken zu 200 Kennungen vorab (Ergebnis je
  Kennung), in der Transaktion nur noch die Zeile neu prüfen; fehlender Index als eigene Migration (nächste freie
  Nummer, Prüfsumme eintragen).

- [ ] **Schritt 4: GRÜN** – unter 60 s für Vorschau und Ausführung.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: 3000 Vorgänge unter einer Minute"`

### Aufgabe 13: Abschluss

**Files:**
- Modify: `web/templates/help.gohtml` (Kapitel `id="abgleich"`: `data-pages` um `sync-imports`, So-geht's-Kasten
  „Fehlimport zurücknehmen“; Kapitel „Administration“: wer löschen darf)
- Modify: `web/templates/widgets/help_figures.gohtml` (nur falls eine Skizze des Abgleich-Cockpits die neue Karte
  zeigen soll)
- Modify: `web/i18n/en.json`, `ro.json`, `tr.json`, `mk.json`
- Modify: `CHANGELOG.md`, `VERSION`, `AGENTS.md` (Punkt 51)

**Interfaces:**
- Consumes: alles Vorige.
- Produces: Handbuch, Änderungsprotokoll, Version.

- [ ] **Schritt 1: Test zuerst** – `TestHelpCoversAllPages`, `TestHelpChaptersMatch`, `TestChangelogMatchesVersion`
  laufen schon; zusätzlich prüft `TestHelpMentionsPurge` (in `internal/web/help_test.go`), dass das Kapitel
  `abgleich` „Fehlimport zurücknehmen“ und „Datensicherung“ nennt.

- [ ] **Schritt 2: ROT** – `go test ./internal/web -run 'TestHelp|TestChangelog' -count=1` scheitert an der neuen Prüfung.

- [ ] **Schritt 3: Umsetzung**
  - Handbuch: Schritte nach Entwurf Abschnitt 10 (Einrichtung berichtigen → Importe verwalten → Auswahl → Vorschau,
    bearbeitete Vorgänge bei Bedarf ankreuzen → „neu einlesen“ oder „gelöscht lassen“ → Zahl eintippen → löschen, das
    PDH sichert vorher selbst → Trockenlauf → scharf schalten). Satz: Zeit- und Materialbuchungen bleiben immer.
  - CHANGELOG: neue Korrekturversion über `main`, Einträge nach Entwurf Abschnitt 10 (`### Neu`, `### Geändert`,
    `### Sicherheit`); `VERSION` gleichzeitig.
  - AGENTS.md Punkt 51: Stand, Migration, Prüfergebnis, bekannte Grenzen (Deck-Karten in Nextcloud und
    Outlook-Termine bleiben; Sicherungen „Vor Importe löschen“ räumt niemand automatisch weg).
  - Übersetzungen der neuen Texte in allen vier Sprachdateien.

- [ ] **Schritt 4: GRÜN – Gesamtprüfung**
  - `go vet ./...`
  - `go vet -tags integration ./internal/web ./pkg/database`
  - `go test ./...` (Git Bash, mit `PDH_TEST_DSN`; bekannte rote Tests aus AGENTS.md vermerken)
  - Browserprüfung lokal und am Testverbund: `/sync/imports`, Auswahl, Vorschau, Nachfrage, Fortschritt, Protokoll,
    Karte im Profil – Fiori und Fluent, hell und dunkel, 320, 390, 768, 1024 und 1366 px, neuer und klassischer
    Rahmen, keine Überläufe, keine Konsolenfehler; Testdaten danach entfernen, Prüfkonto wieder sperren.

- [ ] **Schritt 5: Commit** – `git commit -m "Importe löschen: Handbuch, Änderungsprotokoll, Version"`

---

## Selbstprüfung

- **Abdeckung des Entwurfs:** Ziele 1–7 → Aufgaben 3, 6, 5, 3/10, 1/8, 8, 7. Anti-Ziele → Review Focus 1–4 und
  `TestPurgeSilentAndNoForeignWrites`. Schutz Abschnitt 5 → Aufgabe 4. Ablauf 6.1–6.5 → Aufgaben 8, 10, 11. Rechte
  Abschnitt 7 → Aufgabe 9. Migration Abschnitt 8 → Aufgabe 1. Tests Abschnitt 9 → in den Aufgaben 2–12 (Menge in 12,
  Browser in 13). Handbuch/CHANGELOG Abschnitt 10 → Aufgabe 13. Entscheidungen 1–6 → Aufgaben 3/5, 4/6, 7, 9, 8, 10/11.
- **Schritte:** jede Aufgabe hat Test zuerst, ROT, Umsetzung, GRÜN, Commit; Aufgabe 12 misst zuerst und baut nur
  bei Bedarf.
- **Typen:** `PurgeItem`, `PurgeFilter`, `PurgeOptions`, `PurgeResult`, `purgeActor` werden in den Aufgaben 3, 6, 8
  und 9 gleich benutzt; Arten durchgehend `ticket`, `fault`, `setup`, `clean`, `downtime` (`recmove.Kind*`).
- **Review Focus:** fünf Fälle, jeder mit benanntem Test in der besitzenden Aufgabe.
- **Länge:** 13 Aufgaben für Kern, Web, Seite und Abschluss; Code nur dort ausgeschrieben, wo Schnittstelle oder
  Test die Absicht tragen.
