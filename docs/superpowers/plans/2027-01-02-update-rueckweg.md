# Update-Rückweg am Einzelserver – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Schritte mit `- [ ]`.

**Goal:** Das PDH startet nach einem Zurücksetzen nie mit Programm und Datenbank, die nicht zusammengehören.

**Architecture:** Erst alles vorbereiten (PDH aus, Sicherung in eine zweite Datenbank), dann kurz tauschen. Nur während
des Tauschs liegt eine Startsperre, die die zwei gültigen Paare (Programm-Prüfsumme, Datenbank-OID) nennt. Eine
einzige Funktion misst und entfernt sie.

**Tech Stack:** Go (`cmd/update-agent`, nur Standardbibliothek), Bash, systemd, PostgreSQL.

**Spec:** `docs/superpowers/specs/2027-01-02-update-rueckweg-design.md` (zuerst lesen; sie gilt).

## Global Constraints

- Nur Einzelserver. `pdh-ha` und der Verbund bleiben unverändert.
- Sperrdatei: `<drStateDir()>/pdh-startsperre.json`; Dienstbedingung `AssertPathExists=!/var/lib/pdh-dr/pdh-startsperre.json`,
  Zusatzdatei `/etc/systemd/system/pdh.service.d/50-pdh-startsperre.conf` (fester Inhalt aus dem Agenten, nie aus dem Checkout).
- Die Sperre wird vor dem Tausch einmal geschrieben (Datei und Ordner auf den Datenträger) und nie geändert.
- Entfernt wird sie nur über `startLockRelease` (Ausnahme: `pdh-restore.sh`, `pdh-ha-join.sh --voll`, am Ende).
- Meldungen deutsch, nennen: was läuft, was unverändert ist, nächster Befehl.
- `TMP`, `TEMP`, `GOTMPDIR` = `D:\pdh-tmp`, `GOCACHE` = `D:\pdh-gocache`. Skripttests nur in Git Bash.
- Kein Push, kein Merge, kein Zugriff auf Server. Keine Zugangsdaten lesen.
- Der Zweig `feat/kleinrest` ist nur Nachschlagewerk (Dienstprüfung in `cmd/update-agent/start_lock.go`,
  Skripttests); sein Auftrags-Abbild in der Sperre wird **nicht** übernommen.

## Review Focus

1. Altes Programm ist nicht aufgehoben → vor jeder Änderung abbrechen, neue Version bleibt (kein Neubau unter Sperre).
2. Stromausfall nach dem Datenbanktausch, Sperre schon entfernt, Auftrag sagt noch „tauschen“ → nicht noch einmal
   einspielen oder tauschen (Vergleich der OID mit dem im Auftrag gemerkten Wert).
3. Datenbankdienst beim Neustart noch nicht da → Sperre bleibt, Auftrag bleibt offen, Agent versucht weiter.
4. Rest einer früheren `…_rueckweg`-Datenbank → vorher entfernt; nie die produktive.
5. Notfallskripte von Hand bei stehender Sperre → klare Ablehnung, nichts verändert.

Jeder Punkt bekommt in der zuständigen Aufgabe einen Test.

---

### Task 1: Sperre und Freigabeprüfung

**Files:** Create `cmd/update-agent/start_lock.go`, `cmd/update-agent/start_lock_test.go`

**Interfaces (Produces):**
```go
type startPair struct { Program string `json:"program"`; DB string `json:"db"` } // sha256 hex, OID dezimal
type startLock struct { Old startPair `json:"old"`; New startPair `json:"new"`; Hinweis string `json:"hinweis"` }
func startLockFile() string
func startLockSet(l startLock) error                 // fsync Datei und Ordner; lehnt leere Felder und gleiche Paare ab
func startLockGet() (l startLock, present bool, err error) // unlesbar: present=true, err
func (a *updateAgent) dbOID(ctx context.Context, name string) (string, error) // "" = gibt es nicht; Fehler = nicht erreichbar
func (a *updateAgent) startLockRelease(ctx context.Context) (released bool, state string, err error) // state: "old", "new", ""
```
`state` ist das passende Paar. Ohne Sperrdatei: `released=true, state=""`.

- [ ] Test `TestStartLockRelease`: Tabelle Programm {alt, neu, anderes} × Datenbank {alt, neu, andere, nicht erreichbar}.
      Nur (alt,alt) und (neu,neu) entfernen die Datei; alles andere lässt sie Byte für Byte stehen. Dazu: unlesbare Datei bleibt.
- [ ] Rot laufen lassen, bauen, grün, committen.

### Task 2: Dienstbedingung prüfen und nachziehen

**Files:** Modify `cmd/update-agent/start_lock.go`, Test dort

**Interfaces (Produces):** `func (a *updateAgent) startLockArmed(ctx context.Context) error` – nil nur, wenn systemd
die Bedingung für `pdh.service` **wirksam** führt (Abfrage bei systemd, nicht Text der Dienstdateien suchen); fehlt
sie, Zusatzdatei schreiben, `daemon-reload`, noch einmal fragen.

- [ ] Tests mit nachgestelltem `haRun`: vorhanden → nil ohne Schreiben; fehlt → geschrieben, nil; nach dem Schreiben
      immer noch nicht wirksam (spätere Datei setzt `AssertPathExists=` zurück) → Fehler.
- [ ] Skript in Git Bash mit nachgestelltem `systemctl`/`busctl` prüfen (Muster: Skripttests im Paket).
- [ ] Committen.

### Task 3: Programm hin und zurück (`install_update.sh`)

**Files:** Modify `install_update.sh`, `cmd/update-agent/stage.go`; Test in den vorhandenen Skripttests

`--program-back <sha>` hebt das verdrängte Programm vorher auf (`programm.vorwaerts`, `.vorwaerts` mit
`"<commit> <sha256>"`) und kann auch dieses wieder einsetzen; es entscheidet die Prüfsumme. Dafür bekommt es den Commit
des verdrängten Programms aus `.eingesetzt`/`.bereit`. Jeder andere Aufruf von `install_update.sh` lehnt bei
vorhandener Sperrdatei mit einer Zeile ab, die `ha.InstallUnchanged` erkennt.

**Interfaces (Produces):** `programKept(commit)` gilt auch für `.vorwaerts`.

- [ ] Tests: zurück und wieder vor ergibt die ursprünglichen Bytes; Ablehnung bei Sperre ändert nichts;
      unbekannter Commit ändert nichts.
- [ ] Rot, bauen, grün, committen.

### Task 4: Neuer Ablauf in `job.go` / `job_host.go`

**Files:** Modify `cmd/update-agent/job.go`, `job_host.go`, Tests `job_test.go`, `job_resume_test.go`

Schritte: `rbStop` → `rbRestore` (nur zweite Datenbank) → `rbSwap` (Bedingung prüfen, OIDs merken, Sperre, Programm,
Datenbanken, Freigabe) → `rbScript` → `rbVerify`. `rbProgram` entfällt; ein alter Auftrag mit diesem Wert beginnt bei
`rbStop`. `singleJob` bekommt `RbOldDB`, `RbNewDB string` (`json:"rb_old_db"`, `"rb_new_db"`).

**Interfaces:** `jobRestoreDB` wird zu `jobRestorePrepare(ctx, s) error` und `jobSwapDB(ctx, s) error`
(beide Umbenennungen in einer Transaktion, bis `rbMaxTries` mit 10 s Abstand).

Abbrüche (Auftrag endet „fehlgeschlagen“, neue Version bleibt und wird gestartet): PDH nicht stoppbar; altes Programm
nicht aufgehoben; Sicherung nicht eingespielt; Bedingung nicht wirksam; Sperre nicht geschrieben; Programm nicht
eingesetzt; Datenbanktausch scheitert (neues Programm zurück). Gelingt auch das Zurücksetzen des neuen Programms
nicht, bleibt die Sperre und der Auftrag offen.

- [ ] Tests je Abbruch: Aufrufreihenfolge, `bin/pdh`, Datenbanknamen, Sperrdatei, Endmeldung.
- [ ] Test je Unterbrechung nach jedem der acht Schritte des Entwurfs (Agent neu laden, Schleife zu Ende führen):
      am Ende immer ein gültiges Paar und keine Sperre; Review Focus 2 und 3 ausdrücklich.
- [ ] Rot, bauen, grün, committen.

### Task 5: Agent-Start ohne lesbaren Auftrag

**Files:** Modify `cmd/update-agent/job.go` (`loadSingleJob`) bzw. `start_lock.go`

**Interfaces:** `func (a *updateAgent) startLockRecover(ctx context.Context) bool` – true, wenn keine Sperre (mehr)
liegt. Erst `startLockRelease`; passt nichts und ist kein Auftrag offen: das aufgehobene Programm einsetzen, dessen
Prüfsumme zum Paar der vorhandenen Datenbank gehört, erneut prüfen, PDH starten. Datenbanken nie anfassen.
Läuft beim Start und danach jede Minute, solange die Sperre liegt.

- [ ] Tests: ohne Auftragsdatei und Mischzustand → passendes Programm, frei, gestartet; Datenbank unbekannt → nichts
      geändert; Datenbank erst beim zweiten Versuch erreichbar → frei.
- [ ] Rot, bauen, grün, committen.

### Task 6: Notfallskripte

**Files:** Modify `install-update-agent.sh`, `scripts/pdh-restore.sh`, `scripts/pdh-ha-join.sh`; Skripttests

`install-update-agent.sh` lehnt bei Sperre ab, außer der Aufrufer übernimmt sie (`PDH_STARTSPERRE_UEBERNEHMEN=1`):
dann entfernt es sie unmittelbar vor seinem Neustart des PDH, nach Bau und Einrichtung. `pdh-restore.sh` und
`pdh-ha-join.sh --voll` stoppen zuerst den Agenten (`systemctl stop pdh-update-agent`, danach nachsehen; läuft er
noch: Abbruch, nichts geändert) und entfernen Sperre und `update-job.json` erst, wenn Datenbank und Programm stehen.
`pdh-restore.sh` setzt dafür die Umgebungsvariable beim Aufruf von `install-update-agent.sh`.

- [ ] Tests: Ablehnung; Abbruch mitten in der Wiederherstellung lässt die Sperre stehen; Review Focus 5.
- [ ] Rot, bauen, grün, committen.

### Task 7: Doku und Version

**Files:** `web/templates/help.gohtml` (Kapitel „Versionen & Updates“: was eine Startsperre ist, Weg heraus mit
Befehlen), `CHANGELOG.md` (`## [0.82.545] – 2027-01-02`, `### Behoben`, ein bis zwei Sätze in Anwendersprache),
`VERSION` = `0.82.545`, `AGENTS.md` Punkt 30 (kurz: gebaut, Dauerregeln, offen Probe in der Wegwerf-VM),
`deploy/lab/rueckweg/README.md` (Probeschritte der sieben Fälle aus dem Entwurf, je Befehl und erwartetes Ergebnis).

- [ ] `go test ./internal/web -run "TestHelp|TestChangelog" -count=1`, `go vet ./...`, `go test ./cmd/update-agent -count=1 -timeout 100m`.
- [ ] Committen. Bericht: Commits, Testergebnisse mit Ausgabe, Abweichungen vom Plan, was nur an echtem systemd/PostgreSQL prüfbar ist.
