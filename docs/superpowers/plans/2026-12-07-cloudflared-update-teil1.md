# cloudflared aktuell halten – Teil 1 (Einzelserver) – Bauplan

> **Für ausführende Agenten:** Ausführung Subagent-gesteuert (superpowers:subagent-driven-development): je Aufgabe ein Bauender und ein Prüfer, am Ende eine Prüfung des ganzen Branches. Schritte mit Kästchen (`- [ ]`) abhaken.

**Goal:** Der Update-Agent zeigt, prüft und aktualisiert `cloudflared` auf einem Einzelserver – Datei von GitHub, zwei Prüfsummen, Einspielen in einer `systemd-run`-Einheit, `try-restart`, Prüfung des Tunnels, Rückfall, „Zurück“, „Tunnel neu starten“, Wiederaufnahme nach einem Neustart des Agenten. Bedient wird das über eine Karte im Reiter „Cloudflare-Tunnel“. Bei „Tunnel gestört“ erscheint eine dauerhafte Warnung in der Statusleiste.

**Architecture:**
- **Update-Agent (`cmd/update-agent`):** neue Dateien `cfd_*.go` für Erkennung, GitHub, Tunnel-Stand und den Auftrag als Schrittmaschine. Der Auftrag hat eine eigene Zustandsdatei und eine eigene Schleife, nicht `jobKick`.
- **Sperre und Einheiten:** die gemeinsame Sperre bekommt den neuen kurzen Besitzer `lockCloudflared`. Einheiten laufen über einen Kern, den Betriebssystem-Update und cloudflared gemeinsam nutzen (aus `osExecUnit` herausgezogen).
- **Nähte:** alles, was am System etwas tut, läuft über austauschbare Nähte am `updateAgent`.
- **PDH (`internal/web`):** reicht den Stand nur durch – Karte als nachgeladenes Fragment, sechs Routen mit Recht `system.cloudflare` überall.
- **Wächter im Hintergrund:** schreibt Ergebnisse ins Server-Protokoll, benachrichtigt bei Fehlschlag und hält die Warnung „Tunnel gestört“ für `/wartung/status`.
- Keine Migration, kein neues Recht, kein neues Datenbankfeld.

**Tech Stack:**
- Go: net/http im Agenten, chi im PDH.
- html/template + htmx; `web/static/ui/*.js` ohne Vorlagen-Syntax.
- Tests mit `httptest` und Attrappen für Befehle und Einheiten. Sie laufen unter Windows/Git Bash ohne systemd, dpkg und cloudflared.

**Spec:** `docs/superpowers/specs/2026-12-07-cloudflared-update-design.md`, Abschnitte „Bauweise“, „Ablauf Einzelserver“, „Oberfläche“, „Rechte“, „Schnittstellen“ und „Antworten des Anwenders“ Nr. 4–9 (Nr. 5–9 = Nachtrag vom 07.12.2026). Gebaut wird nur **Teil 1** aus „Schnitt in Teilpakete“.

**Planprüfung:** `.superpowers/sdd/2026-12-07-cloudflared-update-teil1/plan-review.md`. P1–P13 sind eingearbeitet, P14–P28 eingearbeitet oder unten zurückgestellt.

## Global Constraints

Wörtlich aus Entwurf und AGENTS.md; jede Aufgabe muss sie einhalten.

**Dienst steuern**
- Der Agent steuert den Dienst mit `systemctl try-restart cloudflared`: **er startet nur neu, wenn der Dienst läuft; ein gestoppter Dienst wird nie gestartet.** Nie `restart`, nie `start`, nie `enable`. Auch `cloudflared-update.timer` wird nie geändert.

**Datei holen und prüfen**
- Prüfsummen: „stimmt mit `digest` **und** mit der Zeile im Text überein. Fehlt eine der beiden Angaben, genügt die andere; fehlen beide, wird nichts eingespielt.“
- Vor dem Einspielen eines Pakets prüft `dpkg-deb -f <datei> Package Version Architecture`: `cloudflared`, gewählte Version, eigene Architektur.
- Versionsnamen nur nach `^20[0-9]{2}\.(1[0-2]|[1-9])\.[0-9]{1,3}$`.
- Geladen wird nur von `https://github.com/cloudflare/cloudflared/releases/download/<Version>/<Datei>`. Weiterleitungen zu GitHubs Ablage sind erlaubt, höchstens 5, jede über https und an einen erlaubten Host. Höchstens 100 MB.
- Liste über `GET https://api.github.com/repos/cloudflare/cloudflared/releases?per_page=10`: nur `draft=false`, `prerelease=false`, gültiger `tag_name`, Datei für die eigene Architektur.
- Tests fragen nie das echte GitHub. Nähte werden nie aus Umgebung oder Anfrage gesetzt.

**Art der Installation und Befehle**
- „Einen Wechsel der Art … nimmt der Agent **nie** von selbst vor.“
- „**Kein neues Hilfsskript.** Der Agent ruft feste Programme mit festen Argumenten.“
- Pfade nur aus `/var/cache/pdh-updater/cloudflared/`, Name nach Muster geprüft, ohne `..`.
- Einzige Shell ist der feste Text `cfdDebScript` (Aufgabe 5). Die Datei geht als Positionsparameter hinein.

**Einheiten und Paketverwaltung**
- `dpkg -i`, `install` (Notfall) sowie `apt-mark hold/unhold` laufen **immer** über `systemd-run --wait --collect --quiet --unit=pdh-cfd-…`. Die Ausgabe geht in eine Datei unter `/run/pdh-cfd/`, nie über eine Pipe. Der Name der Einheit steht vor dem Start im Zustand.
- Alles, dessen Ausgabe der Agent auswertet, läuft mit `LC_ALL=C` – auch in Einheiten, die die Umgebung des Agenten **nicht** erben. Deshalb `--setenv=LC_ALL=C --setenv=DEBIAN_FRONTEND=noninteractive` am Aufruf.
- dpkg-Sperre belegt: beim Einspielen alle 10 s neu, höchstens 5 Minuten, dann „Paketverwaltung belegt – später erneut“. Im Rückfall alle 10 s, höchstens 2 Minuten, danach „Tunnel gestört“.

**Gemeinsame Sperre**
- Besitzer `lockCloudflared = "cloudflared-Update"`, eingetragen in `lockShort` (`cmd/update-agent/os_update.go:207`).
- Gehalten nur für Einspielen, Neustart, Prüfung und Rückfall. Herunterladen und Prüfen der Datei laufen vorher ohne Sperre.
- cloudflared weicht anderen Besitzern, nie umgekehrt.

**Festhalten des Pakets (Entwurf Antwort 4 und 5)**
- Ein Festhalten, das das PDH selbst nach einem Rückfall gesetzt hat (`state.Held`), hebt das nächste eigene Einspielen ohne Nachfrage auf.
- Ein **von Hand** gesetztes `apt-mark hold` hebt das PDH **nie ungefragt** auf: Die Karte zeigt „festgehalten“, der Knopf fragt vorher nach.

**Prüfung nach dem Neustart**
- Frist 2 Minuten, Abfrage alle 5 s.
- Verlangt: Dienst `active`, `NRestarts` unverändert, `/ready` HTTP 200 mit mindestens einer Verbindung und – wenn lesbar – laufende Version (`build_info`) gleich Ziel.
- Ohne verlässlichen Vorzustand, also bei bestätigter Rückfrage (ohne Verbindung, nicht lesbar, nicht eindeutig, startet gerade): nur „Dienst läuft 60 s ohne Neustart“.
- Lief der Dienst nicht: nur das Programm wird getauscht und mit `--version` geprüft, kein Start.

**Zustand**
- `<drStateDir>/cloudflared-job.json` und `<drStateDir>/cloudflared-state.json`, 0600 über `writeStateJSON`.
- Dateien in `/var/cache/pdh-updater/cloudflared/` (0700).

**Geheimnisse und Fehlertexte**
- Tunnel-Token und Dienstdatei werden **nie** gelesen, ausgegeben oder protokolliert. Kein `systemctl cat`, kein `systemctl show -p ExecStart`.
- `/proc/<pid>/cmdline` nur in einen lokalen Puffer (höchstens 64 KB), nur auf ein Argument `== "--no-autoupdate"` vergleichen, sofort verwerfen.
- Journal-Zeilen laufen durch `cfdRedact`.
- Fehlertexte für Anwender sind Sätze. Der Wortlaut von dpkg, apt und GitHub geht nur ins Protokoll des Agenten (`log.Printf`, durch `cfdRedact`), nie an die Oberfläche.

**Rechte und Betriebsart**
- Anzeige: `canServerConfig`.
- Jede Aktion: `canServerConfig` **und** `system.cloudflare` **überall** (`osEverywhere`).
- Abbrechen: Recht „Automatische Wartung abbrechen“ (`osMayAbort`).
- Gate-Regel je neuer Schreib-Route mit `gateEverywhere`; der Handler prüft zusätzlich. Kein neues Recht, keine Migration.
- Im Verbund (`haCluster` → cluster) nur Anzeige, „Jetzt prüfen“ und der Hinweis „Im Verbund kommt das cloudflared-Update mit einer späteren Version“.
- Docker: „im Docker-Betrieb nicht verfügbar“ (`dockerNotAvailMsg`), auch für „Jetzt prüfen“.

**Oberfläche, Handbuch, Version**
- Fiori und Fluent, hell und dunkel, 320–1366 px. Farben nur über Variablen aus `tokens.css` (`--ok`, `--warn`, `--err` samt `-soft`, `--muted`, `--border`, `--accent`), Abstände nur `--sp-*`/`--fs-*`/`--r-*`. Feste Werte verbietet `TestColorLiteralsRatchet`.
- Texte in `web/static/ui` nur über `pdhT`, keine Vorlagen-Syntax dort (`TestUIFilesNoTemplateSyntax`).
- Kartentexte nur deutsch, wie der ganze Reiter (Entwurf Antwort 9).
- Handbuch im selben Schritt, Schreibstil für Anwender mit „So geht's“-Kasten.
- **Version:** `VERSION` und `CHANGELOG.md` bleiben auf dem Branch unverändert. Der Eintrag liegt als fertiger Text in einer Notiz; der Steuernde setzt beim Merge die nächste freie Korrekturversion (0.82.118 und 0.82.119 sind an andere Pakete vergeben). Keine Migration.

**Betrieb und Ablauf**
- 10.10.0.202 wird nie angefasst. Die Abnahme am Testverbund macht der Steuernde erst nach dem Merge.
- Commit-Nachrichten deutsch, ohne Attributionszeilen.
- Tests in Git Bash: `go vet ./...`, `go test ./cmd/update-agent ./internal/web -count=1`; Skript- und Nebenläufigkeitstests zusätzlich mit `-race`.

**Erweiterbarkeit für Teil 2 und 3**
- Nichts bauen, was Teil 2 oder 3 verbaut: `cfdState` und `cfdStartReq` bleiben um `Auto`, `Released` und `Source = srcWindow` erweiterbar.
- Die Verbund-Entscheidung steckt allein in `cfdAvailable`.

## Review Focus

Fünf Fälle, die der Entwurf nahelegt und die leicht ungetestet bleiben – je mit Test in der Aufgabe, die den Code besitzt:

1. **Agent startet in irgendeinem Schritt neu, auch nach einem Neustart des ganzen Rechners.** Nie läuft ein zweites dpkg daneben, die Frist läuft weiter, die Sperre wird gehalten.
   - Aufgabe 4: `TestCfdLoadRetakesLock`, `TestCfdLoadEndedJobUnitStillRunningHoldsLock`.
   - Aufgabe 5: `TestCfdResumeEachStep` (Tabelle über alle Schritte und den Rückfall), `TestCfdResumeAfterReboot`, `TestCfdResumeInstallMaxTries`.
2. **Rückfall scheitert oder Paketverwaltung ist im Rückfall belegt.** Ergebnis „Tunnel gestört“ mit dem richtigen Konsolenbefehl, nie „fehlgeschlagen“ – Aufgabe 5: `TestCfdRollbackDpkgLockedIsBroken`, `TestCfdRollbackInstallErrorBroken`, `TestCfdRollbackNeverFailedOutcome`, `TestCfdConsoleCmd`.
3. **Tunnel-Stand vorher unklar** (keine Verbindung, kein Port antwortet, zwei cloudflared, Dienst startet gerade). Der Knopf fragt nach, geprüft wird nur „Dienst läuft 60 s“, nie „gestört“ bei gesundem Tunnel.
   - Aufgabe 3: `TestCfdPreState`, `TestCfdProbeAmbiguousPorts`.
   - Aufgabe 4: `TestCfdStartNeedsConfirm`.
   - Aufgabe 5: `TestCfdCheckServiceOnly`.
4. **dpkg-Sperre belegt (deutsches System), Paket festgehalten (vom PDH oder von Hand).**
   - Aufgabe 1: `TestCfdUnitArgv`.
   - Aufgabe 4: `TestCfdStartNeedsConfirm` (von Hand festgehalten).
   - Aufgabe 5: `TestCfdDpkgLockRetry`, `TestCfdLockAfterUnholdRestoresHold`, `TestCfdRepoHoldAfterRollback`, `TestCfdUpdateAfterHeldRollback`, `TestCfdRollbackHoldFails`.
5. **Abbruch gegen Einspielen, Doppelklick, Platte voll, fremdes Programm im Dienst.**
   - Aufgabe 2: `TestCfdDownloadDiskFull`.
   - Aufgabe 4: `TestCfdAbortRacesBeginInstall` (mit `-race`), `TestCfdStartTwiceOnlyOne`, `TestCfdStartForeignBinary`.
   - Aufgabe 8: `TestCloudflaredButtonsDisableWhileSending`.

---

## Bestand, auf dem Teil 1 aufsetzt (gelesen am 07.12.2026, Stand nach Merge von main 0.82.117)

**Update-Agent**
- `cmd/update-agent/main.go`:
  - Routen in `main()`, Zeilen 139–192.
  - Wiederaufnahme beim Start in `if mode == "systemd"`, Zeilen 126–134 (`agent.loadOSJob()` in Zeile 131).
  - Nähte am `updateAgent` (Zeilen 32–84): `clock`, `sleep`, `freeSpace`, `osUnitActive`, `osCmd`, `stateWrite`, `bootID`, `jobManual`.
- `cmd/update-agent/os_update.go`:
  - Besitzer der Sperre (Zeilen 33–39), `osClusterMsg` (51).
  - Sperre: `lockAcquire`/`lockTake`/`lockTryExclusive` (120–152), `lockHolder` (169), `lockBusyMsg` (179), `lockBusyError`/`newLockBusy` (197–203), `lockShort` (207).
  - `osBootID` (260), `osCommand` (273), `osOutDirPath`/`osOutFile` (283–293), `osNewUnit` (301).
  - `osExecUnit` (308–360: `systemd-run --wait --collect --quiet --unit=… -p StandardOutput=append:<datei> -p StandardError=inherit`, `WaitDelay`, bei Zeitende `osUnitRunning`).
  - Ausgabe und Warten: `osReadTail`, `osTakeOutput`, `osCleanOutDir` (391, nur `pdh-os-*.out`), `osUnitIsActive` (414), `osWaitUnit` (422, räumt `osOutFile` auf).
- `cmd/update-agent/os_job.go`:
  - `osNetPendingMsg` (34), `osNetBusy()` (65).
  - `osJobBeginInstall` (409–429: unteilbarer Übergang unter `saveMu`+`mu`).
  - `osReleaseAfterUnit` (487), `abortOSJob` (501).
  - `loadOSJob` hält die Sperre nach einem Neustart wieder.
- `cmd/update-agent/os_steps.go`:
  - `osNotSavedMsg` (22).
  - Schrittmaschine `osAdvance` – höchstens ein Schritt, vor jeder Änderung `persist()`.
  - Boot-Kennung im Zustand (221–241).
- `cmd/update-agent/window.go`: `now()` (61), `writeStateJSON` (95), `windowWaitLock` (258, 30 × 30 s), `waitShortLock` (269), `haCluster` (475), `refuseDocker` (496), `dockerNotAvailMsg` (35).
- `cmd/update-agent/job.go`: `srcButton`, `jobEnded`, `singleJobActive()` (90), `startSingleJob` (188–195; fremde Besitzer landen im `default` → `newLockBusy`).
- Sonstiges: `job_host.go` mit `sleepFn()` (315) und `freeSpaceFn()` (356); `dr.go` mit `drStateDir()` (128); `update.go` mit `writeUpdateJSON` (157).
- Einheit des Agenten (`install-update-agent.sh:65-90`):
  - root, `ProtectSystem=full`, `PrivateTmp=true`.
  - `ReadWritePaths=$repo_dir /var/cache/pdh-updater /usr/local/bin /run`.
  - **Keine Änderung nötig.** `/usr/bin` ist nur lesbar, deshalb laufen alle Schreibvorgänge dort über Einheiten.
- Tests:
  - `jobTestAgent(t)` (`job_test.go:174`): setzt `PDH_DR_STATE_DIR`, `PDH_HA_ETC` ohne `node.json` = Einzelserver.
  - `osTestAgent`, `TestOSExecUnitBuildsNoPipeCall` (`os_final_test.go:62`), `TestLoadOSJobHoldsLockForRunningUnit` (`os_job_test.go:530`).

**PDH**
- Cloudflare: `cloudflare_tunnel.go` (`CloudflareView` 102, `cloudflaredDiagnose` 340, Skript `cfScriptLinux` 172); `cloudflare_api.go` (`permCloudflare`).
- Betriebssystem-Update als Muster:
  - `os_updates.go`: `osEverywhere` (162, Naht `osAllHook`), `osMayAbort` (176 → `maintMayAct` → `maintIsAdmin`, Naht `h.mlock.admin`), `osLogLastRun` (182, Muster mit `getUpdateSetting`/`setUpdateSetting`, `core_settings.go:411/427`, ohne Datenbank über `h.memSettings`).
  - Karte `widgets/os_update_card.gohtml`.
- Rückfrage: `updateAskPut(user, reason string, hints []string)`, `updateAskGet`, `updateAskConsume` (`maint_window.go:347-375`).
- Agent und Server-Einstellungen: `agentRaw`/`agentJSON` (`nextcloud_updates.go:75,100`), `canServerConfig` (`server_config.go:141`).
- Gate und Spiegel: `perm_gate.go` (`gateRules` 246, `gateEverywhere` 236, `matchGate` 575); `mirror.go:42` `mirrorAllowedWrite`.
- Wartung: `maint_lock.go` (`maintStatus` 505, `maintStatusExtra` 524, `permMaintAbort`).
- Benachrichtigungen: `pdh_system.go` (`systemNotify` 59, `adminIDs` 79); `ms.go:886` `usersWithPerm` (nur Kennungen, höchstens 200, ohne Abteilungsebene); `record_links.go:70` `renderFragment`; `request_log.go:221` `componentLog`.
- `cmd/server/main.go:372` `webHandler.StartBackupSystem(…)`.

**Vorlagen und Skripte**
- `server_config.gohtml`: Block `sc-cloudflare` (497). Der Reiter ist deutsch ohne `{{t}}`.
- `widgets/frame_shared.gohtml:438-446`: `ui-scripts`, gilt für beide Rahmen.
- `web/static/ui/pdh-sync-rules.js:59-94`: Statusleiste aus der Karte.
- `web/static/ui/pdh-frame.js:668-682`: Hörer `pdh:maint` füllt `#frame-warn`, nur im neuen Rahmen.
- `web/static/ui/pdh-maint-band.js:57-60`: ruft alle 15 s `/wartung/status` ab und sendet `pdh:maint` – läuft in beiden Rahmen (`frame_shared.gohtml:466`). Im klassischen Rahmen hört niemand zu; dort gibt `setGlobalStatus` (`pdh-app.js:719`) die Fußleiste `global-status-footer` aus.

**Handbuch**
- `help.gohtml` mit `#server` (Kasten Tunnel 2753), `#versions` (2849) und `#admin` (`system.cloudflare` 3011).
- Keine Skizze des Reiters; es kommt keine neue dazu.

## Dateien

| Datei | Aufgabe | Verantwortung |
|---|---|---|
| `cmd/update-agent/unit_exec.go` (+`_test`) | 1 | gemeinsamer Kern für Einheiten (Betriebssystem und cloudflared) |
| `cmd/update-agent/cfd_detect.go` (+`_test`) | 1 | Versionsnamen, Vergleich, Art der Installation, Festhalten, `cfdRedact`, Befehls-Naht |
| `cmd/update-agent/cfd_fake_test.go` | 1 | Attrappe `cfdFake` (Befehle, Einheiten, Paketstatus) |
| `cmd/update-agent/cfd_github.go` (+`_test`) | 2 | Veröffentlichungen, Prüfsummen, Herunterladen, Prüfen, Ablage |
| `cmd/update-agent/cfd_probe.go` (+`_test`) | 3 | Dienst, Zeitgeber, Programm des Dienstes, Port, `/ready`, `/metrics`, Journal, Vorzustand |
| `cmd/update-agent/cfd_job.go` (+`_test`) | 4, 5, 6, 7 | Zustand, Auftrag anlegen, Schleife, Wiederaufnahme, Abbruch, Schritt „laden“ |
| `cmd/update-agent/cfd_steps.go` (+`_test`) | 5, 6 | Einspielen, Neustart, Prüfen, Rückfall, Konsolenbefehl |
| `cmd/update-agent/cfd_kinds_test.go` | 6 | Programmdatei, „Zurück“, „Tunnel neu starten“ |
| `cmd/update-agent/cfd_api.go` (+`_test`) | 7 | `GET/POST /v1/cloudflared/…` |
| `cmd/update-agent/os_update.go`, `main.go` | 1, 4, 7 | Kern-Umbau, Besitzer der Sperre, Nähte, Routen, Laden beim Start |
| `internal/web/cloudflared_update.go` (+`_test`) | 8 | Karte, Routen, Rechte, Rückfrage |
| `web/templates/widgets/cloudflared_card.gohtml` | 8 | Karte |
| `web/static/ui/pdh-cfd.js` | 8 | Fortschritt und Ergebnis in der Statusleiste |
| `internal/web/cloudflared_watch.go` (+`_test`) | 9 | Server-Protokoll, Benachrichtigung, Warnung „Tunnel gestört“ |
| `internal/web/maint_lock.go`, `web/static/ui/pdh-frame.js`, `web/static/ui/pdh-maint-band.js` | 9 | `cfd_warn` in `/wartung/status` (beide Zweige), Anzeige in `#frame-warn` (neuer Rahmen) und in der Fußleiste über `setGlobalStatus` (klassischer Rahmen) |
| `help.gohtml`, Notizen in `docs/superpowers/notes/` | 10 | Handbuch, Änderungsprotokoll-Text, AGENTS-Punkt |

---

### Aufgabe 1: Grundlagen – Befehls-Naht, gemeinsamer Einheiten-Kern, Versionen, Art der Installation

**Files:**
- Create: `cmd/update-agent/unit_exec.go`, `cmd/update-agent/unit_exec_test.go`
- Create: `cmd/update-agent/cfd_detect.go`, `cmd/update-agent/cfd_detect_test.go`, `cmd/update-agent/cfd_fake_test.go`
- Modify: `cmd/update-agent/os_update.go:308-436` (`osExecUnit`, `osCleanOutDir`, `osWaitUnit` laufen über den Kern), `cmd/update-agent/main.go:32-84` (Felder der Nähte)

**Interfaces:**
- Consumes: `osCommand`, `osUnitIsActive`, `osReadTail`, `osTakeOutput`, `sleepFn`, `osUnitRunning`.
- Produces:
  - **Gemeinsamer Einheiten-Kern:**
    - `type unitCall struct { Unit, OutFile, Label string; Env []string; Argv []string; Timeout time.Duration }`
    - `func unitArgv(c unitCall) []string` (rein) → `["--wait","--collect","--quiet","--unit="+Unit, "--setenv="+e …, "-p","StandardOutput=append:"+OutFile, "-p","StandardError=inherit", Argv…]`
    - `func (a *updateAgent) execUnit(ctx context.Context, c unitCall) ([]byte, error)`: Rumpf aus `osExecUnit` – Ordner 0700, keine Pipe, `WaitDelay`, Zeitende bei laufender Einheit → `*osUnitRunning{Unit, Action: Label}`.
    - `func (a *updateAgent) cleanOutDir(dir, prefix string)` und `func (a *updateAgent) waitUnit(unit, outFile string, release func())`.
    - `osExecUnit`, `osCleanOutDir`, `osWaitUnit` werden dünne Hüllen: Nur der Rumpf wandert in den Kern; die Aktionsprüfung `osActions`, die Zeitgrenzen je Aktion und die Naht `osRun` bleiben in `osExecUnit` und werden dort in `unitCall{Timeout, Argv}` übersetzt. `Env` ist beim Betriebssystem leer, dessen Aufruf bleibt Wort für Wort gleich (`TestOSExecUnitBuildsNoPipeCall` unverändert grün).
  - **Nähte** (neue Felder am `updateAgent`):
    - `cfdCmd func(ctx context.Context, name string, args ...string) ([]byte, error)`: nil = `exec.CommandContext`, Umgebung `LC_ALL=C`, `CombinedOutput`, Frist 30 s.
    - `func (a *updateAgent) cfdExec(ctx context.Context, name string, args ...string) ([]byte, error)`: der einzige Aufrufer der Naht `cfdCmd` (nil → Standard); alle kurzen Befehle (`systemctl show`, `dpkg-query`, `apt-mark`, `journalctl`, `--version`) laufen darüber.
    - `cfdUnit func(ctx context.Context, c unitCall) ([]byte, error)`: nil = `execUnit`.
    - Pfade und Architektur: `cfdUsrBin` ("" = `/usr/bin/cloudflared`), `cfdBinDir` ("" = `/usr/local/bin`), `cfdGoArch` ("" = `runtime.GOARCH`), `cfdOutDir` ("" = `/run/pdh-cfd`).
  - `func (a *updateAgent) cfdUnitCall(unit string, argv []string) unitCall`: Env fest `LC_ALL=C`, `DEBIAN_FRONTEND=noninteractive`; OutFile `<cfdOutDir>/<unit>.out`; Label `"cloudflared"`; Timeout `cfdInstallTimeout = 10 * time.Minute`.
  - `func (a *updateAgent) cfdExecUnit(ctx context.Context, unit string, argv []string) ([]byte, error)`, `func (a *updateAgent) cfdNewUnit(what string) string` → `pdh-cfd-<what>-<unix>-<n>` (eigener Zähler `a.cfdUnitSeq atomic.Int64`, getrennt von `osNewUnit`).
  - **Arten:** `cfdArtPackage = "paket"`, `cfdArtRepo = "paketquelle"`, `cfdArtBinary = "programm"`, `cfdArtRPM = "rpm"`, `cfdArtMissing = "fehlt"`, `cfdArtNoApt = "ohne-apt"`.
  - **Versionen:**
    - `func cfdValidVersion(v string) bool`, `func cfdVersionIn(out string) string` (erste Fundstelle, "" = keine).
    - `func cfdLessNumeric(x, y string) bool`.
    - `func (a *updateAgent) cfdLess(ctx context.Context, x, y string) bool`: immer mit der Version aus `--version`, nie mit `PkgVersion`. `dpkg --compare-versions x lt y`, ohne dpkg `cfdLessNumeric`.
  - **Paketstatus und Erkennung:**
    - `type cfdPkgStatus struct { Installed, Held bool }`, `func cfdParseStatus(s string) cfdPkgStatus`: Wort 1 `hold` → Held; Wort 2 `ok` und Wort 3 `installed` → Installed.
    - `type cfdInstall struct { Art, ArtText, Version, PkgVersion, Binary, Arch, Asset, Err string; Held bool }`
    - `func (a *updateAgent) cfdDetect(ctx context.Context) cfdInstall`
    - `func cfdPolicyRepo(out string) bool`, `func cfdDebAssetArch(debArch string) (string, bool)`, `func cfdGoAssetArch(goarch string) (string, bool)`.
  - **Schwärzen:** `func cfdRedact(s string) string` ersetzt `eyJ[A-Za-z0-9_-]{16,}` sowie jeden Wert nach `--token`, `token:`, `token=` und `TUNNEL_TOKEN=` durch `***`.
  - **Testattrappe `cfdFake`:**
    - Felder `out map[string]string`, `err map[string]error`, `calls []string`, `on map[string]func()`, `status string` (Paketstatus, Vorgabe `install ok installed`), `version string`.
    - Methoden `run` und `unit`. Schlüssel `name + " " + args…` bzw. `"unit " + argv…`.
    - `unit` mit `apt-mark hold`/`unhold` bzw. dem Skript mit Parameter 2 oder 3 = 1 setzt `status` um.

- [ ] **Schritt 1: Tests schreiben**

```go
func TestUnitArgvShapes(t *testing.T) {
	c := unitCall{Unit: "pdh-cfd-einspielen-1-1", OutFile: "/run/pdh-cfd/pdh-cfd-einspielen-1-1.out",
		Env: []string{"LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}, Argv: []string{"/bin/sh", "-c", "x", "pdh-cfd", "/f", "1", "0"}}
	got := strings.Join(unitArgv(c), " ")
	for _, want := range []string{"--wait", "--collect", "--unit=pdh-cfd-", "--setenv=LC_ALL=C", "--setenv=DEBIAN_FRONTEND=noninteractive",
		"-p StandardOutput=append:/run/pdh-cfd/", "-p StandardError=inherit"} {
		if !strings.Contains(got, want) { t.Errorf("fehlt %q in %s", want, got) }
	}
	if strings.Contains(got, "--pipe") || strings.Contains(got, " -P ") { t.Error("keine Pipe") }
	if !strings.HasSuffix(got, "/bin/sh -c x pdh-cfd /f 1 0") { t.Error("argv nicht unverändert am Ende") }
}

func TestCfdUnitArgv(t *testing.T) {
	// a.cfdUnitCall("pdh-cfd-x-1-1", argv) über execUnit mit osCmd-Attrappe (wie TestOSExecUnitBuildsNoPipeCall):
	// beide --setenv da, Ausgabedatei im cfdOutDir, Ordner 0700 (wo prüfbar), keine Pipe am Agenten
}

func TestOSExecUnitStillWithoutEnv(t *testing.T) {
	// osExec("check") nach dem Umbau: kein "--setenv" in den Argumenten; Ende = osScriptPath, "check"
}

func TestCleanOutDirPrefix(t *testing.T) {
	// alte Dateien pdh-os-a.out und pdh-cfd-b.out: cleanOutDir(dir, "pdh-cfd-") entfernt nur pdh-cfd-b.out
}

func TestCfdVersionNames(t *testing.T) {
	for v, ok := range map[string]bool{"2026.12.0": true, "2026.1.10": true, "2026.13.0": false, "2026.0.1": false,
		"1999.1.1": false, "2026.12.0-1": false, " 2026.12.0": false, "2026.12.1000": false} {
		if cfdValidVersion(v) != ok { t.Errorf("%q: %v", v, !ok) }
	}
	if got := cfdVersionIn("cloudflared version 2026.12.0 (built 2026-12-03-14:52 UTC)"); got != "2026.12.0" { t.Errorf("%q", got) }
	if !cfdLessNumeric("2026.9.2", "2026.10.0") || cfdLessNumeric("2026.10.0", "2026.9.2") || cfdLessNumeric("2026.10.0", "2026.10.0") {
		t.Error("Vergleich nicht als Zahlen")
	}
}

func TestCfdParseStatus(t *testing.T) {
	// "install ok installed" → Installed, !Held;  "hold ok installed" → Installed, Held
	// "deinstall ok config-files" → !Installed;  "install ok half-installed" → !Installed
}

func TestCfdPolicyRepo(t *testing.T) {
	repo := "cloudflared:\n  Installed: 2026.12.0\n  Candidate: 2026.12.0\n  Version table:\n *** 2026.12.0 500\n        500 https://pkg.cloudflare.com/cloudflared any/main amd64 Packages\n        100 /var/lib/dpkg/status\n"
	local := "cloudflared:\n  Installed: 2026.10.6\n  Candidate: 2026.10.6\n  Version table:\n *** 2026.10.6 100\n        100 /var/lib/dpkg/status\n"
	if !cfdPolicyRepo(repo) || cfdPolicyRepo(local) { t.Error("Paketquelle falsch erkannt") }
}

func TestCfdDetectArts(t *testing.T) {
	// paket:        "install ok installed\t2026.10.6", policy ohne Quelle, --version 2026.10.6, dpkg --print-architecture amd64
	//               → Art paket, Asset cloudflared-linux-amd64.deb, Arch amd64, Held false
	// paket hold:   "hold ok installed\t2026.10.6" ohne Quelle → Art paket, Held true
	// paketquelle:  policy mit pkg.cloudflare.com, "2026.12.0-1" → Art paketquelle, PkgVersion 2026.12.0-1, Version 2026.12.0
	// pq hold:      "hold ok installed\t2026.12.0-1" + Quelle → Art paketquelle, Held true
	// config-files: "deinstall ok config-files" → kein Paket, weiter mit rpm/Datei
	// ohne apt:     dpkg-query ok, apt-cache Fehler → Art ohne-apt
	// rpm:          dpkg-query Fehler, rpm -q ok → Art rpm
	// programm:     echte Datei in t.TempDir() als cfdBinDir, --version 2026.9.1, cfdGoArch "arm" → Asset cloudflared-linux-arm
	// fehlt:        nichts → Art fehlt;  --version scheitert (paket) → Version "", Err „Das Programm cloudflared startet nicht – Version nicht lesbar“
}

func TestCfdDebAndGoArch(t *testing.T) {
	// cfdDebAssetArch: amd64, arm64, armhf, i386→386; s390x→false.  cfdGoAssetArch: amd64, arm64, arm, 386; riscv64→false
}

func TestCfdRedact(t *testing.T) {
	in := "Settings: map[token:eyJhIjoiYWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoifQ no-autoupdate:true] --token abc.def TUNNEL_TOKEN=xyz"
	out := cfdRedact(in)
	for _, bad := range []string{"eyJ", "abc.def", "xyz"} {
		if strings.Contains(out, bad) { t.Errorf("nicht geschwärzt %q: %q", bad, out) }
	}
	if !strings.Contains(out, "no-autoupdate:true") { t.Error("zu viel geschwärzt") }
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestUnitArgv|TestCfdUnitArgv|TestOSExecUnit|TestCleanOutDirPrefix|TestCfd(VersionNames|ParseStatus|PolicyRepo|DetectArts|DebAndGoArch|Redact)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen.**
  - `unit_exec.go` aus `osExecUnit` herausziehen; die Hüllen rufen ihn auf.
  - `cfdDetect` geht in dieser Reihenfolge vor:
    1. `dpkg-query -W -f=${Status}\t${Version} cloudflared`, über `cfdParseStatus` installiert → Paket. Dann `apt-cache policy cloudflared`: Fehler → `ohne-apt`, sonst `cfdPolicyRepo`.
    2. Sonst `rpm -q cloudflared`.
    3. Sonst `os.Lstat(<cfdBinDir>/cloudflared)` als echte Datei → `programm`.
    4. Sonst `fehlt`.
  - Architektur: bei Paket aus `dpkg --print-architecture`, bei `programm` aus `cfdGoArch`.
- [ ] **Schritt 4: Grün** – gleicher Befehl und `go test ./cmd/update-agent -count=1` → PASS (alle Tests des Betriebssystem-Updates unverändert grün); `go vet ./cmd/update-agent`.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/unit_exec.go cmd/update-agent/unit_exec_test.go cmd/update-agent/cfd_detect.go cmd/update-agent/cfd_detect_test.go cmd/update-agent/cfd_fake_test.go cmd/update-agent/os_update.go cmd/update-agent/main.go
git commit -m "cloudflared: gemeinsamer Einheiten-Kern, Version und Art der Installation erkennen (Agent)"
```

---

### Aufgabe 2: GitHub abfragen, Datei laden und prüfen

**Files:**
- Create: `cmd/update-agent/cfd_github.go`, `cmd/update-agent/cfd_github_test.go`
- Modify: `cmd/update-agent/main.go` (Felder der Nähte)

**Interfaces:**
- Consumes: `cfdValidVersion`, `cfdExec`, `cfdInstall.Asset/Arch` (Aufgabe 1), `freeSpaceFn()`.
- Produces:
  - **Nähte** (nur im Code gesetzt, nie aus Umgebung oder Anfrage):
    - `cfdAPIBase string` ("" = `https://api.github.com/repos/cloudflare/cloudflared`).
    - `cfdDLBase string` ("" = `https://github.com/cloudflare/cloudflared/releases/download`).
    - `cfdHTTP *http.Client` (nil = eigener Client: Abfrage 20 s, Herunterladen 10 min).
    - `cfdAllowHost func(host string) bool` (nil = `github.com`, `objects.githubusercontent.com`, `release-assets.githubusercontent.com`). Gilt **nur fürs Herunterladen**; die API-Abfrage lehnt jede Weiterleitung ab.
    - `cfdCacheDir string` ("" = `/var/cache/pdh-updater/cloudflared`), `cfdMaxBytes int64` (0 = 100 MB).
  - **Veröffentlichungen:**
    - `type cfdAsset struct { Name string; Size int64; Digest, BodySum string }`
    - `type cfdRelease struct { Version string; Published time.Time; Assets []cfdAsset }`, `func (r cfdRelease) asset(name string) (cfdAsset, bool)`
    - `func cfdParseReleases(body []byte) []cfdRelease` (Liste oder Einzelobjekt, gefiltert, neueste zuerst), `func cfdWithAsset(rels []cfdRelease, name string) []cfdRelease`, `func cfdParseChecksums(text string) map[string]string`
    - `func (a *updateAgent) cfdFetchReleases(ctx context.Context) ([]cfdRelease, error)`, `func (a *updateAgent) cfdFetchRelease(ctx context.Context, version string) (cfdRelease, error)` (`/releases/tags/<version>`); API-Antwort über `io.LimitReader` 5 MB.
  - **Dateien im Zwischenspeicher:**
    - `type cfdFile struct { Version, Path, SHA256, Kind string; Emergency bool }`; `Kind` ist `deb|bin|notfall`. `func (f cfdFile) ok() bool` (Datei da, Hash gleich).
    - `func cfdCacheName(version, arch, kind string) string` = `cloudflared-<version>-<arch>.<kind>`; `var cfdCacheNameRe`.
    - `func (a *updateAgent) cfdCache() (string, error)`: anlegen 0700, `Lstat` (kein Verweis), Rechte auf 0700.
    - `func (a *updateAgent) cfdCachePath(name string) (string, bool)`: `filepath.Clean`, nur Name nach Muster, kein `..`. Nutzen alle Aufgaben, die einen Pfad an eine Einheit geben.
  - **Laden und Prüfen:**
    - `func (a *updateAgent) cfdDownload(ctx context.Context, rel cfdRelease, asset, arch, kind string) (cfdFile, error)`: `.part` mit `O_EXCL` 0600, Hash beim Schreiben, Regeln unten, `os.Rename`. `deb` 0600, `bin`/`notfall` 0700.
    - `func (a *updateAgent) cfdVerifyDeb(ctx context.Context, f cfdFile, debArch string) error`
    - `func (a *updateAgent) cfdVerifyBinary(ctx context.Context, f cfdFile) error` (`<Pfad> --version` mit Frist 10 s = `f.Version`).
    - `func (a *updateAgent) cfdCacheKeep(keep ...cfdFile)`: löscht übrige Dateien nach Muster und `*.part`.
  - **Fehler (Sätze):**
    - `errCfdGitHub` „GitHub ist nicht erreichbar – bitte später erneut prüfen“
    - `errCfdNoChecksum` „Für diese Version fehlen die Prüfsummen – nichts eingespielt“
    - `errCfdChecksum` „Die Prüfsumme der Datei stimmt nicht – nichts eingespielt“
    - `errCfdPackage` „Die Datei ist nicht das erwartete cloudflared-Paket – nichts eingespielt“
    - `errCfdSpace` „Zu wenig freier Platz in /var/cache/pdh-updater – nichts eingespielt“
    - `errCfdNoAsset` „Für diese Version gibt es keine Datei für diesen Server“
    - `errCfdDownload` „Herunterladen fehlgeschlagen – bitte später erneut“

- [ ] **Schritt 1: Tests schreiben** (GitHub als `httptest.Server` mit TLS; `cfdAllowHost` lässt `127.0.0.1` zu)

```go
func TestCfdParseReleasesFilters(t *testing.T) {
	// 2026.12.0 gültig (Datei, digest "sha256:<hex>", Block „SHA256 Checksums“), 2026.12.1 draft, 2026.12.2 prerelease,
	// "v2026.11.0" ungültiger Name, 2026.11.2 ohne amd64-Datei → cfdWithAsset(...) == ["2026.12.0"] mit Digest und BodySum
}

func TestCfdChecksumRules(t *testing.T) {
	// digest=sha + Block=sha → ok;  nur digest → ok;  nur Block → ok
	// digest=sha, Block=anders → errCfdChecksum;  beide fehlen → errCfdNoChecksum;  digest=anders → errCfdChecksum
	// in den Fehlerfällen weder Datei noch *.part im Zwischenspeicher
}

func TestCfdDownloadOnlyFromGitHubPath(t *testing.T) {
	// holt genau <cfdDLBase>/2026.12.0/cloudflared-linux-amd64.deb
	// Weiterleitung auf nicht erlaubten Host, auf http oder mehr als 5 Weiterleitungen → errCfdDownload, keine Datei
	// cfdMaxBytes = 1024 und größere Antwort (mit und ohne Content-Length) → Fehler, keine Datei
}

func TestCfdAPINoRedirect(t *testing.T) {
	// API-Server leitet weiter → errCfdGitHub; Antwort > 5 MB → errCfdGitHub
}

func TestCfdDownloadDiskFull(t *testing.T) {
	// freeSpace 10 MB, Datei 30 MB → errCfdSpace, Server nie gefragt
}

func TestCfdFetchReleasesGitHubDown(t *testing.T) {
	// 503 bzw. geschlossen → errors.Is(err, errCfdGitHub); kein Wortlaut der Antwort im Fehlertext
}

func TestCfdVerifyDeb(t *testing.T) {
	// "Package: cloudflared\nVersion: 2026.12.0\nArchitecture: amd64\n" → nil
	// cloudflared-fips / 2026.11.2 / arm64 → errCfdPackage
}

func TestCfdCachePathRejects(t *testing.T) {
	// cfdCachePath("cloudflared-2026.12.0-amd64.deb") ok; "../x.deb", "x.deb", "cloudflared-2026.12.0-amd64.deb; rm -rf /" → false
}

func TestCfdCacheKeep(t *testing.T) {
	// drei Dateien nach Muster + "fremd.txt" + "x.part": cfdCacheKeep(a, b) lässt a, b und fremd.txt
}

func TestCfdNoEnvOverride(t *testing.T) {
	// t.Setenv mit beliebigen PDH_CFD_*-Namen ändert weder API- noch Download-Adresse (Nähte nur im Code)
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(ParseReleases|Checksum|Download|APINoRedirect|FetchReleases|VerifyDeb|CachePath|CacheKeep|NoEnvOverride)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** in `cfd_github.go`.
  - `cfdParseChecksums` liest Zeilen `^\s*([A-Za-z0-9._-]+):\s*([0-9a-f]{64})\s*$` aus dem `body`.
  - Platz vorher prüfen: mindestens 2 × Größe + 50 MB frei.
  - Schreibfehler → `errCfdSpace` bzw. `errCfdDownload`, `.part` wird gelöscht. Einzelheiten nur in `log.Printf`.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_github.go cmd/update-agent/cfd_github_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Veröffentlichungen von GitHub, Prüfsummen und Herunterladen (Agent)"
```

---

### Aufgabe 3: Dienst, Programm des Dienstes, Tunnel-Stand und Vorzustand

**Files:**
- Create: `cmd/update-agent/cfd_probe.go`, `cmd/update-agent/cfd_probe_test.go`
- Modify: `cmd/update-agent/main.go` (Felder der Nähte)

**Interfaces:**
- Consumes: `cfdExec`, `cfdVersionIn`, `cfdRedact`, `cfdInstall`, `cfdCache` (Aufgaben 1–2).
- Produces:
  - Nähte: `cfdPorts []int` (nil = 20241–20245), `cfdHost string` ("" = `127.0.0.1`), `cfdPortsOf func(pid int) ([]int, error)` (nil = über `/proc`), `cfdProcRoot string` ("" = `/proc`).
  - **Dienst:**
    - `type cfdService struct { Loaded, Active, Activating, Failed, Enabled bool; MainPID, NRestarts int; UpdateTimer bool }` – `UpdateTimer` heißt `cloudflared-update.timer` geladen und aktiv oder aktiviert.
    - `func cfdParseShow(out string) cfdService`; `func cfdParseTimer(out string) bool`.
    - `func (a *updateAgent) cfdServiceState(ctx context.Context) (cfdService, error)`: `systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared` und `systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer` – nur diese Felder.
  - **Tunnel:**
    - `type cfdTunnel struct { Known, Ambiguous, Ready bool; Port, Connections int; Running string; NoAutoupdate *bool }`. Antwortet kein Port: `Known=false, Ambiguous=false`. `NoAutoupdate` füllt `cfdProbeTunnel` aus `cfdHasNoAutoupdate`.
    - Parser: `func cfdParseProcNetTCP(r io.Reader) map[uint64]int`, `func cfdSocketInodes(links []string) []uint64`, `func cfdParseBuildInfo(metrics string) string`.
    - `func (a *updateAgent) cfdProbeTunnel(ctx context.Context, svc cfdService) cfdTunnel`
    - `func (a *updateAgent) cfdHasNoAutoupdate(pid int) (known, set bool)`: `cmdline` in einen Puffer von höchstens 64 KB, Argumente an `\x00` getrennt, nur `== "--no-autoupdate"` vergleichen, Puffer verwerfen.
  - **Programm des Dienstes:**
    - Naht `cfdExeOf func(pid int) string` (neues Feld am `updateAgent`; nil = `os.Readlink(<procRoot>/<pid>/exe)`, damit der Test unter Windows nicht `/proc` auflösen muss).
    - `func (a *updateAgent) cfdExePath(pid int) string`: Ergebnis von `cfdExeOf` ohne „ (deleted)“, nur für Anzeige und Abgleich.
    - `func (a *updateAgent) cfdServiceUsesKnownBinary(svc cfdService, inst cfdInstall) (known, ok bool)`: `ok` = Pfad lesbar; `known` = gleich `EvalSymlinks(cfdUsrBin)` (Paket) bzw. `<cfdBinDir>/cloudflared` (Programm).
    - `func (a *updateAgent) cfdCopyRunning(pid int, version, arch string) (cfdFile, error)`: öffnet `<procRoot>/<pid>/exe` **selbst**, sodass auch eine schon ersetzte Datei gelesen wird, und kopiert nach `cloudflared-<version>-<arch>.notfall` (0700). Danach `cfdVerifyBinary`.
  - `func (a *updateAgent) cfdJournalTail(ctx context.Context, n int) string`: `journalctl -u cloudflared -n <n> --no-pager -o cat`, durch `cfdRedact`, höchstens 2 KB.
  - **Vorzustand (rein):** `func cfdPreState(svc cfdService, t cfdTunnel) (wasRunning, serviceOnly bool, conns int, ask string)`.
    - `wasRunning = Active || Activating`.
    - `ask` = "" nur bei „Dienst aus“ oder bei „aktiv, Port eindeutig, `Ready`, Connections ≥ 1“. In allen anderen Fällen `serviceOnly = true` und eine Rückfrage:
      - nicht verbunden: „Der Tunnel hat jetzt keine Verbindung. Trotzdem aktualisieren? Geprüft wird dann nur, ob der Dienst läuft.“
      - nicht lesbar: „Der Tunnel-Stand ist nicht lesbar. Trotzdem aktualisieren? Geprüft wird dann nur, ob der Dienst läuft.“
      - nicht eindeutig: „Tunnel-Stand nicht eindeutig (mehrere cloudflared auf diesem Server). Trotzdem aktualisieren? …“
      - startet gerade (`Activating` oder `NRestarts > 0` bei nicht verbundenem Tunnel): „Der Dienst cloudflared startet gerade bzw. immer wieder neu. Trotzdem aktualisieren? …“
    - `conns` = Connections bzw. -1.

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdParseShow(t *testing.T) {
	s := cfdParseShow("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=812\nNRestarts=2\n")
	if !s.Loaded || !s.Active || !s.Enabled || s.MainPID != 812 || s.NRestarts != 2 { t.Errorf("%+v", s) }
	if cfdParseShow("LoadState=not-found\nActiveState=inactive\nMainPID=0\n").Loaded { t.Error("nicht vorhandener Dienst gilt als geladen") }
	if !cfdParseShow("LoadState=loaded\nActiveState=activating\n").Activating { t.Error("activating") }
	// cfdParseTimer: loaded+active → true; loaded+inactive+enabled → true; not-found → false
}

func TestCfdParseProcNet(t *testing.T) {
	// 0100007F:4F11 LISTEN inode 5555, 0100007F:4F12 ESTABLISHED inode 6666 → map{5555: 20241}
	// cfdSocketInodes([]string{"socket:[5555]", "pipe:[1]", "/dev/null"}) → [5555]
}

func TestCfdBuildInfo(t *testing.T) {
	m := "build_info{goversion=\"go1.24\",revision=\"abc\",type=\"\",version=\"2026.11.2\"} 1\n"
	if cfdParseBuildInfo(m) != "2026.11.2" { t.Error("laufende Version nicht gelesen") }
}

func TestCfdProbeUsesPortOfService(t *testing.T)   { /* zwei Tunnel, cfdPortsOf(812) → [p2] → Port p2, Ambiguous false */ }
func TestCfdProbeAmbiguousPorts(t *testing.T)      { /* zwei antworten, cfdPortsOf Fehler → Ambiguous; genau einer → dieser */ }
func TestCfdProbeReadyStates(t *testing.T) {
	// 200 {"readyConnections":4} → Ready, 4;  503 → Known, !Ready;  keiner antwortet → Known false, Ambiguous false
	// /metrics build_info 2026.11.2 → Running "2026.11.2"
}

func TestCfdNoAutoupdateFromCmdline(t *testing.T) {
	// cfdProcRoot = t.TempDir(), <root>/812/cmdline = "/usr/bin/cloudflared\x00--no-autoupdate\x00tunnel\x00run\x00--token\x00eyJabc..."
	// → known, set; ohne Argument → known, !set; Datei fehlt → !known; Protokoll-Puffer (log.SetOutput) enthält kein "eyJ"
}

func TestCfdServiceBinary(t *testing.T) {
	// <root>/812/exe als Datei nicht prüfbar unter Windows → Naht cfdExeOf (Produces Aufgabe 3):
	// Pfad == cfdUsrBin → known; "/opt/x/cloudflared" → ok, !known; leer → !ok
}

func TestCfdCopyRunning(t *testing.T) {
	// <root>/812/exe ist eine Datei mit Inhalt X → Kopie im Zwischenspeicher, Name *.notfall, Hash gesetzt
}

func TestCfdPreState(t *testing.T) {
	// Tabelle: aus → wasRunning false, ask "";  aktiv+eindeutig+Ready+4 → ask "", serviceOnly false, conns 4
	// aktiv+Known+!Ready → „keine Verbindung“;  aktiv+!Known+!Ambiguous → „nicht lesbar“;  Ambiguous → „nicht eindeutig“
	// Activating → wasRunning true, „startet gerade“;  NRestarts>0 und !Ready → „startet … immer wieder neu“; alle mit serviceOnly true
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(ParseShow|ParseProcNet|BuildInfo|Probe|NoAutoupdate|ServiceBinary|CopyRunning|PreState)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** in `cfd_probe.go`.
  - Port des Dienstes: Liefert `cfdPortsOf(MainPID)` genau einen Port aus `cfdPorts`, gilt dieser. Sonst alle Ports abfragen (800 ms je Port): genau einer antwortet → dieser, mehrere → `Ambiguous`, keiner → nicht bekannt.
  - Der Standard für `cfdPortsOf` (Verweise unter `fd`, `net/tcp`, `tcp6`) ist unter Windows nicht testbar; geprüft werden die reinen Parser.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_probe.go cmd/update-agent/cfd_probe_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Dienst, Programm des Dienstes, Tunnel-Stand und Vorzustand lesen (Agent)"
```

---

### Aufgabe 4: Zustand, Sperre, Auftrag anlegen, Laden, Abbruch, Wiederaufnahme-Gerüst

**Files:**
- Create: `cmd/update-agent/cfd_job.go`, `cmd/update-agent/cfd_job_test.go`
- Modify: `cmd/update-agent/os_update.go:33-39`, `:179-193`, `:207-209` (Besitzer, `lockBusyMsg`, `lockShort`), `cmd/update-agent/main.go` (Feld `cfd cfdRuntime`)

**Interfaces:**
- Consumes: Aufgaben 1–3 sowie folgende Funktionen aus dem Betriebssystem-Update:
  - Sperre: `lockTryExclusive`, `lockHolder`, `newLockBusy`, `waitShortLock`.
  - Lage: `singleJobActive`, `osNetBusy`, `haCluster`.
  - Zustand und Einheiten: `writeState`, `now`, `jobManual`, `osUnitIsActive`, `osReleaseAfterUnit`, `osBootID`.
- Produces:
  - **Sperre:** `const lockCloudflared = "cloudflared-Update"`; `lockBusyMsg(lockCloudflared)` = „Ein cloudflared-Update läuft – bitte danach erneut versuchen“; `lockShort(lockCloudflared) == true`.
  - **Arten** `cfdKindUpdate = "update"`, `cfdKindRollback = "zurueck"`, `cfdKindRestart = "neustart"`.
  - **Schritte:**
    - `cfdStepFetch = "laden"`, `cfdStepInstall = "einspielen"`, `cfdStepRestart = "neustart"`, `cfdStepCheck = "pruefen"`.
    - Rückfall: `cfdStepRbInstall = "rueck-einspielen"`, `cfdStepRbRestart = "rueck-neustart"`, `cfdStepRbCheck = "rueck-pruefen"`.
    - `func cfdLockedStep(step string) bool`: alle außer `laden`.
  - **Ergebnisse:**
    - `cfdOutOK = "ok"`, `cfdOutBack = "zurueck"`, `cfdOutBroken = "gestoert"`, `cfdOutUnclear = "unklar"`, `cfdOutFailed = "fehlgeschlagen"`, `cfdOutAborted = "abgebrochen"`.
    - `cfdOutUnclear`: Einspielen dauert zu lange, Stand unbekannt.
    - Regel: `fehlgeschlagen` und `abgebrochen` gibt es nur aus `laden` und aus `einspielen`, solange keine Einheit das Paket verändert hat. Ab `rueck-*` nur `zurueck` oder `gestoert`.
  - **`cfdJob`:**

    ```go
    type cfdJob struct {
        ID, Kind, Source, By, Art, Arch, From, To string
        File, Fallback                              cfdFile
        WasRunning, ServiceOnly, ManualHold         bool
        ConnsBefore, NRestarts                      int
        BootID, Step                                string
        StepAt, PollAt, LockSince                   time.Time
        Unit                                        string
        Tries, RbTries                              int
        Reason, AbortedBy, Outcome, Result, Journal, ConsoleCmd string
        StartedAt, EndedAt                          time.Time
        Seq                                         int64
    }
    ```

    - JSON in snake_case: `was_running`, `service_only`, `manual_hold`, `conns_before`, `n_restarts`, `boot_id`, `step_at`, `poll_at`, `lock_since`, `rb_tries`, `aborted_by`, `console_cmd`, `started_at`, `ended_at`.
    - `ManualHold`: von Hand festgehalten und die Rückfrage bestätigt.
    - `func (j cfdJob) open() bool`.
  - **Zustand und Laufzeit:**
    - `type cfdFailed struct { Version, Reason string; At time.Time }`
    - `type cfdLastRun struct { ID, Kind, From, To, Outcome, Message, Journal, ConsoleCmd string; At time.Time; OK bool }`
    - `type cfdState struct { Releases []cfdRelease; CheckedAt time.Time; CheckErr string; Current, Previous cfdFile; Failed []cfdFailed; Held bool; LastRun *cfdLastRun }`. `Held` heißt „vom PDH festgehalten“. JSON snake_case; Teil 2 ergänzt Felder, nie umbenennen.
    - `type cfdRuntime struct { startMu, mu, saveMu sync.Mutex; job cfdJob; state cfdState; looping bool; release func(); jobSeq atomic.Int64 }` (Aufgabe 7 ergänzt das Feld `probe cfdProbeCache` für den Zwischenspeicher des Stands). `startMu` serialisiert `startCfdJob`, `mu` wird nur kurz gehalten, `cfdPut` läuft außerhalb von `mu`.
  - **Speichern und Laden:**
    - `func cfdJobFile() string`, `func cfdStateFile() string`.
    - `func (a *updateAgent) cfdLoad()`:
      - Ein Auftrag in einem gesperrten Schritt nimmt `lockTryExclusive(lockCloudflared)` wieder.
      - Ein beendeter Auftrag mit laufender Einheit hält die Sperre über `a.osReleaseAfterUnit`.
      - Danach `cfdKick()`.
    - `func (a *updateAgent) cfdPut(j cfdJob) error`: übernimmt ein inzwischen gesetztes `AbortedBy` und zählt `Seq`. Darf nie von `laden` auf einen gesperrten Schritt setzen; das geht nur über `cfdBeginInstall`, sonst ein Fehler.
    - `func (a *updateAgent) cfdSetStep(j *cfdJob, step string, persist func() error) error`: setzt `Step`, `StepAt = now`, leert `Unit`, `LockSince` und `PollAt`, dann `persist()`. **Jeder Schrittwechsel läuft darüber.**
    - `func (a *updateAgent) cfdStateUpdate(fn func(*cfdState))`, `func (a *updateAgent) cfdSnapshot() (cfdJob, cfdState)`.
  - **Verfügbarkeit:** `func (a *updateAgent) cfdAvailable(ctx context.Context) (ok bool, reason string, cluster bool)`.
    - Docker → `dockerNotAvailMsg`.
    - `haCluster` meldet einen Fehler → „pdh-ha antwortet nicht – bitte später erneut“.
    - Verbund → `cfdClusterMsg = "Im Verbund kommt das cloudflared-Update mit einer späteren Version"`.
  - **Auftrag anlegen:**
    - `type cfdStartReq struct { Kind, Version, By, Source string; Force bool }`
    - `type cfdNeedConfirm struct { Reason string }`: `Error()` gibt `Reason` zurück; daraus wird die Antwort 409.
    - `func (a *updateAgent) startCfdJob(ctx context.Context, req cfdStartReq) (cfdJob, error)`
  - **Übergang und Abbruch:**
    - `func (a *updateAgent) cfdBeginInstall(j *cfdJob) (abortedBy string, err error)`: unter `saveMu` und `mu` nach dem Muster `osJobBeginInstall`. Setzt den ersten gesperrten Schritt und speichert. Hat inzwischen jemand abgebrochen, wird nichts gesetzt und der Name zurückgegeben.
    - `func (a *updateAgent) abortCfdJob(by string) error`: dieselben Sperren in derselben Reihenfolge wie `abortOSJob`; nur im Schritt `laden`.
    - Test-Naht `cfdBeforeInstall func()`: wird in `laden` direkt vor `cfdBeginInstall` aufgerufen.
  - **Schleife und Abschluss:**
    - `func (a *updateAgent) cfdKick()`: eigene Schleife, Takt `cfdPoll = 3 * time.Second`; mit `jobManual` aus.
    - `func (a *updateAgent) cfdStep(ctx context.Context) bool`
    - `func (a *updateAgent) cfdFinish(j *cfdJob, outcome, msg string)`: setzt `Outcome/Result/EndedAt`, schreibt `LastRun` (mit `ConsoleCmd`) und gibt die Sperre über `a.osReleaseAfterUnit(release, j.Unit)` frei.
    - `func (a *updateAgent) cfdMarkFailed(version, reason string)`
  - **Rückfrage bei von Hand festgehaltenem Paket** (Entwurf Antwort 5): `inst.Held && !state.Held` → `cfdNeedConfirm` mit „cloudflared ist von Hand festgehalten (apt-mark hold). Für das Update hebt das PDH das Festhalten auf. Trotzdem aktualisieren?“. Mit `force` → `ManualHold = true`. Gilt für `update` und `zurueck`; `neustart` spielt nichts ein.

- [ ] **Schritt 1: Tests schreiben** (`jobTestAgent(t)`, `jobManual = true`, Attrappe `cfdFake`, GitHub als `httptest.Server`)

```go
func TestCfdLockOwnerShort(t *testing.T) {
	// lockShort(lockCloudflared); lockBusyMsg nennt cloudflared
	// startOSJob, startSingleJob, ESPHome-Einrichtung und Netz-Änderung bei gehaltener Sperre lockCloudflared → lockBusyError{Owner: lockCloudflared}
	// umgekehrt: Sperre lockESPHome bzw. lockNet gehalten → laden wartet über waitShortLock (cloudflared weicht)
}

func TestCfdStartRefusals(t *testing.T) {
	// Docker; Verbund (cfdClusterMsg); Art rpm / fehlt / ohne-apt; offener Betriebssystem-Auftrag; osNetBusy;
	// Version ungültig / gleich / älter; Version unbekannt (nicht in state.Releases und nicht über tags/<v> abrufbar)
	// bis Aufgabe 6: Kind "zurueck" und "neustart" → „Diese Aktion kommt mit einer späteren Version“
	// keine Datei angelegt, kein Auftrag offen
}

func TestCfdStartNeedsConfirm(t *testing.T) {
	// je cfdPreState-Fall (keine Verbindung, nicht lesbar, nicht eindeutig, activating) → cfdNeedConfirm mit dem Satz;
	// mit Force → Auftrag offen, ServiceOnly true. Version in Failed → cfdNeedConfirm „… ist schon einmal gescheitert …“,
	// mit Force und verbundenem Tunnel → ServiceOnly false. Dienst aus → kein Confirm, WasRunning false
	// von Hand festgehalten (Status „hold ok installed“, state.Held false) → cfdNeedConfirm „von Hand festgehalten …“; mit Force → ManualHold true
	// vom PDH festgehalten (state.Held true) → keine Rückfrage
}

func TestCfdStartForeignBinary(t *testing.T) {
	// Dienst läuft, cfdServiceUsesKnownBinary → ok, !known → Fehler „Der Dienst cloudflared nutzt ein anderes Programm als das installierte – bitte von Hand aktualisieren“
	// !ok → cfdNeedConfirm „nicht eindeutig“, mit Force ServiceOnly
}

func TestCfdStartTwiceOnlyOne(t *testing.T) {
	// 20 parallele startCfdJob (mit -race) → genau einer ohne Fehler, Rest „Ein cloudflared-Auftrag läuft bereits“; IDs verschieden
}

func TestCfdFetchStepDownloadsTargetAndFallback(t *testing.T) {
	// installiert 2026.11.2, Ziel 2026.12.0: beide .deb geladen und geprüft, Step → einspielen, Sperre danach lockCloudflared, während „laden“ frei
	// danach tut cfdStep in „einspielen“ in dieser Aufgabe nichts (Aufgabe 5)
}

func TestCfdFetchStepEmergencyFallback(t *testing.T) {
	// tags/2026.11.2 → 404 → cfdCopyRunning über MainPID (bzw. Kopie von cfdUsrBin, wenn der Dienst aus ist) → Fallback.Emergency
	// beides scheitert → Outcome fehlgeschlagen „Kein Rückweg – nichts eingespielt“
}

func TestCfdFetchStepNoChecksumNothingInstalled(t *testing.T) { /* fehlgeschlagen errCfdNoChecksum, keine Einheit, Failed leer */ }
func TestCfdFetchStepNoSpace(t *testing.T)                    { /* fehlgeschlagen errCfdSpace, keine Einheit, Sperre frei */ }

func TestCfdFetchStepLockTakenMeanwhile(t *testing.T) {
	// nach dem Laden hält lockOS die Sperre → fehlgeschlagen mit lockBusyMsg(lockOS), Failed leer
	// kurzer Besitzer gibt nach zwei Versuchen frei → einspielen
}

func TestCfdAbortDuringFetch(t *testing.T) {
	// Abbruch während Herunterladen (Server blockiert, dann Abbruch) → abgebrochen, Sperre nie genommen
	// abortCfdJob im Schritt einspielen → „Das Einspielen läuft bereits – Abbruch nicht mehr möglich“
}

func TestCfdAbortRacesBeginInstall(t *testing.T) {
	// 50 Durchläufe: cfdBeforeInstall startet abortCfdJob gleichzeitig; nie „Abbruch ok“ zusammen mit Step einspielen (mit -race)
}

func TestCfdSetStepClearsFields(t *testing.T) { /* Unit, LockSince, PollAt leer, StepAt neu, persist aufgerufen */ }

func TestCfdLoadRetakesLock(t *testing.T) {
	// cloudflared-job.json mit Step „pruefen“ → neuer Agent: lockHolder() == lockCloudflared
	// Step „laden“ mit liegengebliebener .part → Sperre frei, Auftrag läuft bis einspielen weiter
}

func TestCfdLoadEndedJobUnitStillRunningHoldsLock(t *testing.T) {
	// beendeter Auftrag mit Unit, osUnitActive true → Sperre lockCloudflared bis osUnitActive false (Muster TestLoadOSJobHoldsLockForRunningUnit)
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(LockOwner|Start|Fetch|Abort|SetStep|Load)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen.**
  - `startCfdJob` hält `startMu` (gegen Doppelklick) und prüft in dieser Reihenfolge:
    1. `cfdAvailable`.
    2. Kein offener cfd-Auftrag, `singleJobActive()` aus, `a.status.Running` aus, `osNetBusy()` aus.
    3. `lockHolder()` leer, sonst `newLockBusy`.
    4. `cfdDetect`: Art `paket|paketquelle|programm` mit lesbarer Version.
    5. `cfdServiceState` und `cfdProbeTunnel`, `cfdPreState`, `cfdServiceUsesKnownBinary`.
    6. Festhalten.
    7. Version: gültig, `cfdLess(installiert, Version)`, bekannt aus `state.Releases` oder `cfdFetchRelease`.

    Mehrere Rückfragen werden in einem Satz zusammengefasst; ein `force` bestätigt alle.
  - ID: `"cfd-" + now.UTC().Format("20060102T150405Z") + "-" + jobSeq`. Dazu `BootID = osBootID()`, Start mit Step `laden`.
  - Schritt `laden` läuft ohne Sperre:
    1. `AbortedBy` prüfen.
    2. Ziel laden und prüfen, `AbortedBy` prüfen.
    3. Rückweg festlegen: `state.Current`, wenn dessen Version = installiert und `ok()`; sonst Datei von GitHub laden; sonst Notfall-Kopie (`cfdCopyRunning` bzw. Kopie von `cfdUsrBin`/Programmdatei, geprüft mit `cfdVerifyBinary`). Danach `AbortedBy` prüfen.
    4. `waitShortLock(ctx, 6, 10*time.Second, …)` mit `lockTryExclusive(lockCloudflared)`, `AbortedBy` prüfen.
    5. `cfdBeforeInstall`.
    6. `cfdBeginInstall`. Scheitert das Speichern, wird nichts eingespielt (`fehlgeschlagen` mit `osNotSavedMsg`).
  - In gesperrten Schritten tut `cfdStep` in dieser Aufgabe nichts.
- [ ] **Schritt 4: Grün** – gleicher Befehl, dazu `-race` für `TestCfdAbortRacesBeginInstall|TestCfdStartTwiceOnlyOne`, und `go test ./cmd/update-agent -count=1` → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_job.go cmd/update-agent/cfd_job_test.go cmd/update-agent/os_update.go cmd/update-agent/main.go
git commit -m "cloudflared: Auftrag, Zustand, gemeinsame Sperre, Laden und Abbruch (Agent)"
```

---

### Aufgabe 5: Einspielen, Neustart, Prüfung und Rückfall mit Wiederaufnahme

**Files:**
- Create: `cmd/update-agent/cfd_steps.go`, `cmd/update-agent/cfd_steps_test.go`
- Modify: `cmd/update-agent/cfd_job.go` (`cfdStep` ruft `cfdAdvance` für gesperrte Schritte)

**Interfaces:**
- Consumes: Aufgaben 1–4.
- Produces:
  - **Fester Text `cfdDebScript`** (ohne `set -e`; `$2` = Festhalten aufheben, `$3` = danach festhalten):

    ```sh
    export LC_ALL=C
    was=0
    if [ "$2" = 1 ] && apt-mark showhold cloudflared 2>/dev/null | grep -qx cloudflared; then
      was=1
      apt-mark unhold cloudflared >/dev/null || { echo "PDH-CFD: unhold-fehlgeschlagen"; exit 3; }
    fi
    dpkg -i "$1"; rc=$?
    if [ "$rc" -ne 0 ]; then
      if [ "$was" = 1 ]; then apt-mark hold cloudflared >/dev/null || echo "PDH-CFD: hold-fehlgeschlagen"; fi
      exit "$rc"
    fi
    if [ "$3" = 1 ]; then apt-mark hold cloudflared >/dev/null || echo "PDH-CFD: hold-fehlgeschlagen"; fi
    exit 0
    ```

  - **Argumentlisten** (nur Pfade aus `cfdCachePath`, sonst `nil`):
    - `func cfdDebArgv(path string, unhold, hold bool) []string` → `["/bin/sh","-c",cfdDebScript,"pdh-cfd",path,"1"|"0","1"|"0"]`; nur Namen auf `.deb`.
    - `unhold` ist **nur** wahr, wenn das PDH festgehalten hat (`state.Held`) oder die Rückfrage zum Festhalten von Hand bestätigt ist (`ManualHold`); sonst `0`.
    - `func cfdEmergencyArgv(src, usrBin string) []string` → `["install","-m","0755",src,usrBin]`; nur Namen auf `.notfall`.
  - **Auswertung der Ausgabe:**
    - `func cfdDpkgLocked(out string) bool` erkennt „Could not get lock“, „dpkg frontend lock“, „dpkg database lock“, „lock-frontend“, „locked by another process“, „Unable to acquire“.
    - `func cfdHoldFailed(out string) bool` erkennt „PDH-CFD: hold-fehlgeschlagen“.
  - **Programm tauschen:** `func (a *updateAgent) cfdSwapBinary(f cfdFile) error`: kopiert nach `<cfdBinDir>/.cloudflared.pdh-neu`, setzt 0755 und benennt um (`os.Rename`). Nur Quellen aus dem Zwischenspeicher.
  - **Einspielen:** `func (a *updateAgent) cfdInstallFile(ctx context.Context, j *cfdJob, f cfdFile, rollback bool) (pending bool, out []byte, err error)` (`pending` = die Einheit läuft noch bzw. wurde gerade gestartet, das Ergebnis kommt erst beim nächsten Schritt; bei `programm` immer `false`) ist der **einzige Verteiler** für `einspielen` und `rueck-einspielen`:
    - Art `programm`: `cfdSwapBinary` direkt; das Ziel liegt in `/usr/local/bin`, schreibbar.
    - Paket ohne `Emergency`: `cfdDebArgv(f.Path, unhold, rollback && j.Art == cfdArtRepo)`.
    - Paket mit `Emergency`: `cfdEmergencyArgv`.
  - **Konsolenbefehl** (rein): `func cfdConsoleCmd(art string, f cfdFile, usrBin, binDir string) string`. Drei Fassungen:
    - `.deb`: `sudo dpkg -i <pfad> && sudo systemctl restart cloudflared`
    - Notfall bei Paket: `sudo install -m 0755 <pfad> <usrBin> && sudo systemctl restart cloudflared`
    - Art Programm: `sudo install -m 0755 <pfad> <binDir>/cloudflared && sudo systemctl restart cloudflared`
  - `func (a *updateAgent) cfdAdvance(ctx context.Context, j *cfdJob, persist func() error) (done bool)`: höchstens ein Schritt.
  - **Konstanten:**
    - Prüfung: `cfdCheckWait = 2 * time.Minute`, `cfdCheckEvery = 5 * time.Second`, `cfdServiceOnlyWait = 60 * time.Second`.
    - Paketverwaltung: `cfdLockRetry = 10 * time.Second`, `cfdLockMax = 5 * time.Minute`, `cfdLockMaxBack = 2 * time.Minute`.
    - Versuche: `cfdMaxTries = 3`, `cfdMaxRbTries = 2`.

Ablauf (`cfdAdvance`). Jeder Schrittwechsel läuft über `cfdSetStep`.

- **`einspielen`**
  - Neustart des Rechners: weicht die Boot-Kennung ab, wird `BootID` neu gesetzt.
  - Läuft `j.Unit` noch, wird gewartet: höchstens `cfdInstallTimeout + 5 min` ab `StepAt`, danach `cfdFinish(unklar, „Einspielen dauert zu lange – Stand unklar, bitte an der Konsole prüfen“)` samt `ConsoleCmd`; die Sperre bleibt bis zum Ende der Einheit.
  - Ist `j.Unit` gesetzt und beendet: `cfdDetect`. Version = Ziel → `neustart`, sonst ein neuer Versuch.
  - Neuer Versuch:
    1. `Tries` ≥ `cfdMaxTries` → wie „anderer Fehler“. `Tries` zählt nur Versuche, die eine Einheit ohne Sperrmeldung beendet hat, und Wiederaufnahmen nach Neustart des Agenten ohne Ergebnis; Wiederholungen wegen belegter Paketverwaltung zählen **nicht** (siehe „Paketverwaltung belegt“).
    2. `AbortedBy` gesetzt und `Unit` leer → `abgebrochen`, keine Einheit.
    3. `Unit = cfdNewUnit("einspielen")`, `persist()`; `Tries++` nur, wenn der vorige Lauf nicht an der Sperre endete (`LockSince` leer oder Neustart ohne Ergebnis). Eine Wiederholung nach Sperrmeldung lässt `Tries` unverändert. Schlägt das Speichern fehl → `fehlgeschlagen` mit `osNotSavedMsg`.
    4. `cfdInstallFile(…, rollback=false)`.
  - Auswertung:
    - **Paketverwaltung belegt** (`cfdDpkgLocked`): `LockSince` beim ersten Treffer setzen (die Sperr-Wartezeit hat **eigene Frist**, unabhängig von `Tries`); ab `cfdLockMax` (5 min) → `fehlgeschlagen` „Paketverwaltung belegt – später erneut“. Sonst `PollAt = now + cfdLockRetry`, `Unit` leeren; `Tries` bleibt, `LockSince` bleibt. Ein späterer Lauf ohne Sperrmeldung leert `LockSince`.
    - **Anderer Fehler:** Ausgabe ins Protokoll. Steht die Version noch auf `From` und meldet der Paketstatus `Installed` (nichts verändert) → `fehlgeschlagen` „Einspielen fehlgeschlagen – nichts geändert“, ohne Rückfall und ohne Eintrag in `Failed`. Sonst `Reason = „Einspielen fehlgeschlagen“` und `rueck-einspielen`.
    - **Erfolg:** `--version` muss das Ziel melden, sonst Rückfall mit „Das Programm meldet nach dem Einspielen eine andere Version“. `state.Held` aus `cfdDetect().Held` und dem Wissen, ob das PDH festgehalten hat.
- **`neustart`**
  - `!WasRunning`: Ende `ok` mit „cloudflared A → B, der Dienst war aus und bleibt aus“.
  - Sonst `persist()`, `systemctl try-restart cloudflared` (Frist 60 s), `NRestarts` lesen, `pruefen`.
- **`pruefen`** (alle `cfdCheckEvery`)
  - Bei abweichender Boot-Kennung: Frist und `NRestarts` neu.
  - Dienst `Failed` oder `NRestarts` gestiegen → sofort Rückfall „Der Dienst ist nach dem Neustart abgestürzt“.
  - `ServiceOnly`: aktiv seit `StepAt` ≥ 60 s → `ok` „…, Dienst läuft (Verbindung nicht geprüft)“.
  - Sonst Erfolg bei `Ready`, Connections ≥ 1, eindeutigem Port und (`Running == j.To` oder `Running` leer):
    - mit gelesener Version: „cloudflared A → B, Tunnel verbunden (N Verbindungen)“
    - ohne gelesene Version: „cloudflared A → B, Tunnel verbunden (N Verbindungen; laufende Version nicht lesbar)“
  - Frist `cfdCheckWait` abgelaufen:
    - `Running` lesbar und ≠ Ziel → Grund „Der Dienst läuft noch mit <Running> statt <Ziel>“.
    - sonst Grund „Tunnel ohne Verbindung nach 2 min“.
    - Danach `Journal = cfdJournalTail(ctx, 15)` und Rückfall.
- **Erfolg je Auftragsart**
  - `update`: `Previous = Fallback`, `Current = File`, ältere `Failed`-Einträge (Version ≤ Ziel) entfernen, `cfdCacheKeep(Current, Previous)`.
  - `neustart`: `Current` und `Previous` unverändert.
  - `zurueck`: siehe Aufgabe 6.
- **`rueck-einspielen`**
  - Die Einheit `pdh-cfd-rueck-…` wird **immer** gestartet, auch wenn `--version` schon die Rückweg-Version meldet. Mit `hold = (Art == paketquelle)`.
  - Läuft `j.Unit`, wird gewartet. Ist sie beendet, wird mit `j.Fallback.Version` verglichen.
  - Scheitert `persist()` vor der Einheit, wird trotzdem eingespielt.
  - Paketverwaltung belegt: alle 10 s neu, Frist ab dem ersten Treffer **in diesem Schritt** (`LockSince` im Rückfall, eigene Frist, getrennt vom Zähler); ab `cfdLockMaxBack` (2 min) → `gestoert`. Diese Wiederholungen zählen **nicht** in `RbTries`.
  - Jeder andere Fehler, Frist der Einheit überschritten oder falsche Version → `gestoert`.
  - Wiederaufnahme: höchstens `cfdMaxRbTries` Einheiten; `RbTries` zählt nur Einheiten, die ohne Sperrmeldung endeten oder nach einem Neustart des Agenten ohne Ergebnis wieder aufgenommen wurden.
  - Danach `--version` = Rückweg. `state.Held` aus dem System; `cfdHoldFailed` → Zusatzsatz „(festhalten nicht möglich)“, Lauf geht normal weiter.
- **`rueck-neustart` / `rueck-pruefen`**
  - Wie oben, verglichen wird mit `Fallback.Version`.
  - Erfolg: `cfdFinish(zurueck, „<Ziel> gescheitert: <Grund> – zurück auf <vorige>“)` und `cfdMarkFailed(Ziel, Grund)`.
  - Misserfolg: `cfdFinish(gestoert, „Tunnel gestört: Rückfall auf <vorige> gescheitert – bitte an der Konsole prüfen“)`, dazu `ConsoleCmd = cfdConsoleCmd(Art, Fallback, …)`, `cfdMarkFailed(Ziel, Grund)` und `log.Printf("cloudflared: ALARM: …")`.

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdDebScript(t *testing.T) {
	// fester Text enthält showhold, den Wiederherstellungszweig nach fehlgeschlagenem dpkg, „PDH-CFD: hold-fehlgeschlagen“, kein „set -e“
	// mit /bin/sh (nur wenn vorhanden, sonst t.Skip): Attrappen apt-mark/dpkg im PATH eines Temp-Ordners prüfen die Zweige
}

func TestCfdDpkgLocked(t *testing.T) {
	// echte Meldungen: "dpkg: error: dpkg frontend lock was locked by another process with pid 1234",
	// "E: Could not get lock /var/lib/dpkg/lock-frontend", "Unable to acquire the dpkg frontend lock" → true
	// "dpkg: error processing archive … (--install): trying to overwrite" → false
}

func TestCfdUpdateSuccess(t *testing.T) {
	// Paket 2026.11.2 → 2026.12.0, nicht festgehalten: unit "/bin/sh -c <cfdDebScript> pdh-cfd <cache>/cloudflared-2026.12.0-amd64.deb 0 0",
	// „systemctl try-restart cloudflared“; nie restart/start/enable; Running 2026.12.0 → ok "… Tunnel verbunden (4 Verbindungen)"
	// Current 2026.12.0, Previous 2026.11.2, Sperre frei
}

func TestCfdManualHoldOnlyAfterConfirm(t *testing.T) {
	// Status „hold ok installed“, state.Held false: ohne Force kein Auftrag; mit Force (ManualHold) → Einheit „… 1 0“
	// vom PDH festgehalten (state.Held true) → Einheit „… 1 0“ ohne Rückfrage
}

func TestCfdServiceStoppedNotStarted(t *testing.T) { /* kein try-restart, Result „bleibt aus“ */ }
func TestCfdNoConnectionRollsBack(t *testing.T)    { /* /ready 503 bis zur Frist → Rückfall-Einheit mit 2026.11.2 → zurueck, Failed 2026.12.0, Journal ohne Token */ }
func TestCfdCheckRunningMismatch(t *testing.T)     { /* verbunden, Running bleibt 2026.11.2 → nach Frist Rückfall „läuft noch mit 2026.11.2 statt 2026.12.0“ */ }
func TestCfdCheckRunningUnknown(t *testing.T)      { /* /metrics fehlt, verbunden → ok, Text „laufende Version nicht lesbar“ */ }
func TestCfdCrashLoopRollsBackEarly(t *testing.T)  { /* NRestarts steigt nach 10 s → Rückfall sofort */ }

func TestCfdCheckServiceOnly(t *testing.T) {
	// ServiceOnly: /ready nie gefragt; 59 s offen, 60 s ok
	// Rückfall-Zweig mit ServiceOnly: /ready nicht lesbar → kein gestoert, sondern zurueck
	// Dienst war vorher in der Neustart-Schleife (NRestarts 5 beim Start) → Vergleich gegen den Wert nach try-restart
}

func TestCfdDpkgLockRetry(t *testing.T) {
	// Einheit liefert "dpkg: error: dpkg frontend lock was locked by another process with pid 1234": Step bleibt, nächster Versuch nach 10 s,
	// nach 5 min fehlgeschlagen „Paketverwaltung belegt – später erneut“, kein Rückfall, Failed leer, Sperre frei
	// belegt für die ganze Zeit: über 30 Wiederholungen (mehr als cfdMaxTries) laufen, Tries bleibt ≤ 1, Ende erst bei 5 min mit „Paketverwaltung belegt – später erneut“ (nicht „anderer Fehler“)
	// nach 4 min Sperre, dann Erfolg → neustart, Tries unverändert
	// nicht erkannter Fehlertext, Version unverändert und Status installed → fehlgeschlagen ohne Rückfall, Failed leer
}

func TestCfdRollbackDpkgLockRetry(t *testing.T) {
	// rueck-einspielen: Sperre 10 s, Wiederholung alle 10 s, mehr als cfdMaxRbTries (2) Wiederholungen laufen, RbTries bleibt ≤ 1;
	// nach 2 min (cfdLockMaxBack) Ergebnis gestoert mit ConsoleCmd; Sperre 90 s, dann Erfolg → rueck-neustart
}

func TestCfdInstallErrorRollsBackWithDpkg(t *testing.T) {
	// Fehler nach Veränderung (Version weg bzw. Status half-installed): Paketquelle → Rückfall-Unit „… 1 1“, Held true; Paket → „… 0 0“
}

func TestCfdLockAfterUnholdRestoresHold(t *testing.T) {
	// Status „hold ok installed“ (vom PDH), Einheit: unhold, dpkg Sperre → Attrappe stellt hold wieder her → Held bleibt true
}

func TestCfdRepoHoldAfterRollback(t *testing.T)   { /* Art bleibt paketquelle, Outcome zurueck, Status „hold ok installed“, state.Held true */ }
func TestCfdUpdateAfterHeldRollback(t *testing.T) { /* nach dem Rückfall erkennt cfdDetect das Paket, neuer Auftrag ohne Rückfrage mit „… 1 0“ hebt das Festhalten auf */ }
func TestCfdRollbackHoldFails(t *testing.T)       { /* Ausgabe mit „PDH-CFD: hold-fehlgeschlagen“ → zurueck, Zusatzsatz, state.Held false */ }
func TestCfdRollbackDpkgLockedIsBroken(t *testing.T)   { /* Rückfall-Einheit meldet Sperre bis 2 min → gestoert, Failed Ziel, ConsoleCmd gesetzt */ }
func TestCfdRollbackLockClockStartsFresh(t *testing.T) { /* LockSince aus „einspielen“ wird beim Wechsel geleert; Frist 2 min ab erstem Treffer im Rückfall */ }
func TestCfdRollbackPersistFail(t *testing.T)          { /* stateWrite scheitert vor der Rückfall-Einheit → Einheit läuft trotzdem */ }
func TestCfdRollbackInstallErrorBroken(t *testing.T)   { /* Rückfall-Einheit Fehler → gestoert, genau ein „unit“-Aufruf im Rückfall, keine Schleife */ }
func TestCfdRollbackNeverFailedOutcome(t *testing.T)   { /* über alle Fehlerwege im Rückfall: Outcome nur zurueck oder gestoert */ }
func TestCfdRollbackRunsUnitEvenIfVersionMatches(t *testing.T) { /* --version meldet schon Rückweg → Einheit trotzdem gestartet */ }

func TestCfdConsoleCmd(t *testing.T) {
	// .deb, Notfall bei Paket (Ziel /usr/bin/cloudflared), Art programm (Ziel /usr/local/bin/cloudflared); alle Pfade im Zwischenspeicher
}

func TestCfdEmergencyArgvRejectsForeignPath(t *testing.T) { /* /tmp/x.notfall, *.deb, „..“, Muster falsch → nil */ }
func TestCfdDebArgvRejectsForeignPath(t *testing.T)       { /* /tmp/x.deb, *.notfall, „..“, „; rm -rf /“ → nil */ }
func TestCfdPersistFailNoInstall(t *testing.T)            { /* Speichern vor der Einspiel-Einheit scheitert → keine Einheit, fehlgeschlagen */ }
func TestCfdInstallTooLongUnclear(t *testing.T)           { /* Einheit läuft > 15 min → unklar, ConsoleCmd, Sperre bis Einheit endet */ }

func TestCfdResumeEachStep(t *testing.T) {
	// Tabelle: je Zustandsdatei neuer Agent (cfdLoad) und lockHolder() == lockCloudflared; osUnitActive liefert nach einigen Aufrufen false
	// einspielen, Einheit läuft → kein zweiter „unit“-Aufruf;  einspielen, beendet, Version Ziel → neustart;  beendet, Version alt → genau ein neuer Versuch
	// neustart mit was_running → try-restart einmal;  neustart ohne was_running → ok ohne try-restart
	// pruefen mit StepAt = jetzt − 100 s → Rückfall nach weiteren 21 s ohne Verbindung (Frist nicht neu)
	// rueck-einspielen: Einheit läuft / beendet mit Rückweg-Version / beendet mit Zielversion (→ ein weiterer Versuch, dann gestoert)
	// rueck-neustart → try-restart;  rueck-pruefen mit gespeichertem StepAt → Frist nicht neu
}

func TestCfdResumeAfterReboot(t *testing.T)     { /* pruefen, andere BootID, Frist längst vorbei, NRestarts 0 → neue Frist, kein sofortiger Rückfall */ }
func TestCfdResumeInstallMaxTries(t *testing.T) { /* dreimal Neustart des Agenten mit beendeter Einheit ohne Ergebnis (ohne Sperrmeldung) → kein viertes dpkg, Rückfall; Sperrwiederholungen dazwischen zählen nicht mit */ }
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(DebScript|DpkgLock|UpdateSuccess|ManualHold|ServiceStopped|NoConnection|CheckRunning|CrashLoop|CheckServiceOnly|InstallError|LockAfterUnhold|RepoHold|UpdateAfterHeld|Rollback|ConsoleCmd|EmergencyArgv|DebArgv|PersistFail|InstallTooLong|Resume)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** `cfd_steps.go` nach dem Ablauf oben. `cfdStep` (`cfd_job.go`) ruft für gesperrte Schritte `cfdAdvance` mit `persist = func() error { return a.cfdPut(*j) }`. Ausgaben von dpkg und apt nur über `log.Printf("cloudflared: %s", cfdRedact(osLastLines(out, 5)))`.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS; `go vet ./cmd/update-agent`.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_steps.go cmd/update-agent/cfd_steps_test.go cmd/update-agent/cfd_job.go
git commit -m "cloudflared: Einspielen, Neustart, Prüfung und Rückfall mit Wiederaufnahme (Agent)"
```

---

### Aufgabe 6: Programmdatei, „Zurück zur vorigen Version“, „Tunnel neu starten“

**Files:**
- Modify: `cmd/update-agent/cfd_job.go` (Arten `zurueck`, `neustart` in `startCfdJob` und im Schritt `laden`; Ablehnung bei aktivem Zeitgeber)
- Modify: `cmd/update-agent/cfd_steps.go` (Erfolgsregeln je Art)
- Create: `cmd/update-agent/cfd_kinds_test.go`

**Interfaces:**
- Consumes: Aufgaben 1–5.
- Produces: Regeln in `startCfdJob` (Startschritt ist immer `laden`, die Sperre kommt immer über `cfdBeginInstall`):
  - **Selbstaktualisierung bei Art `programm`** (Entwurf Antwort 6): `svc.UpdateTimer` → `update` und `zurueck` werden abgelehnt mit `cfdTimerMsg` = „cloudflared aktualisiert sich hier selbst (cloudflared-update.timer). Solange der Zeitgeber aktiv ist, aktualisiert das PDH nicht. Abschalten an der Konsole: sudo systemctl disable --now cloudflared-update.timer“. `neustart` und „Jetzt prüfen“ bleiben möglich.
  - **`zurueck`:**
    - Verlangt `state.Previous.ok()` und eine installierte Version = `state.Current.Version`, sonst „Es gibt keine passende vorige Version“.
    - `To = Previous.Version`, `File = Previous` (über `cfdInstallFile`, auch bei `.notfall`), `Fallback = state.Current`, wenn `ok()`, sonst Notfall-Kopie wie in `laden`.
    - Von Hand festgehalten → Rückfrage wie beim Update.
    - Erfolg: `cfdMarkFailed(From, „Von Hand zurückgenommen“)`, `state.Current = Previous`, `state.Previous = cfdFile{}`.
    - Art `paketquelle`: die Einheit hält das Paket danach fest (`cfdDebArgv(…, unhold, true)`, `state.Held` aus dem System).
  - **`neustart`** (Entwurf Antwort 7: Misserfolg wie beim Update):
    - Verlangt einen laufenden Dienst, `Tunnel.Running != ""` und `Running != installiert`, sonst „cloudflared läuft schon mit der installierten Version“.
    - `From = Running`, `To = installiert`, `File` leer: `cfdBeginInstall` setzt für die Art `neustart` den Schritt **direkt** auf `neustart` (aus `laden` ist dieser Wechsel nur über `cfdBeginInstall` erlaubt, Aufgabe 4); `einspielen` wird nie betreten.
    - Rückweg: Datei der laufenden Version von GitHub, sonst `cfdCopyRunning(MainPID)`.
    - Klappt die Prüfung nicht, folgt derselbe Rückfall wie beim Update: Die bisher laufende Version wird eingespielt, bei der Art „Paketquelle“ festgehalten, die installierte Version gilt als gescheitert.
    - Gibt es keinen Rückweg, kommt eine Rückfrage „Ohne Rückweg: Klappt es nicht, bleibt der Tunnel gestört“; mit `force` ohne Rückfall-Zweig (Misserfolg → `gestoert` mit Konsolenbefehl für die installierte Datei).
    - Die Rückfrage nennt immer: „Klappt es nicht, spielt das PDH <Running> wieder ein“ – bei Art `paketquelle` mit dem Zusatz „und hält das Paket fest“.
  - **Erfolgstexte:**
    - `zurueck`: „cloudflared zurück auf 2026.11.1, Tunnel verbunden (4 Verbindungen)“
    - `neustart`: „Tunnel neu gestartet: läuft jetzt mit 2026.12.0 (4 Verbindungen)“

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdBinarySwap(t *testing.T) {
	// Art programm in t.TempDir(): 2026.9.1 → 2026.10.0 tauscht die Datei, keine Einheit; Rückfall tauscht zurück; Quelle außerhalb → Fehler
}
func TestCfdBinaryTimerRefused(t *testing.T) {
	// Art programm + UpdateTimer → update und zurueck abgelehnt mit cfdTimerMsg (enthält „systemctl disable --now cloudflared-update.timer“);
	// neustart erlaubt; Art paket + Timer → nicht abgelehnt
}
func TestCfdRollbackKind(t *testing.T) {
	// nach Update (Current 2026.12.0, Previous 2026.11.2): zurueck → .deb 2026.11.2, try-restart, ok; Failed 2026.12.0 „Von Hand zurückgenommen“;
	// Previous leer; zweites zurueck → „Es gibt keine passende vorige Version“; Paketquelle → „… x 1“, Held true
}
func TestCfdRollbackKindEmergencyFile(t *testing.T) {
	// Previous ist .notfall (Paket) → Einheit „install -m 0755 <cache>/…notfall /usr/bin/cloudflared“, nie dpkg mit .notfall
}
func TestCfdRestartKind(t *testing.T) {
	// installiert 2026.12.0, laufend 2026.11.2: keine Einspiel-Einheit, try-restart, Running 2026.12.0 → ok „läuft jetzt mit 2026.12.0“
	// ohne Verbindung → Rückfall auf 2026.11.2, Failed 2026.12.0; Paketquelle → Rückfall-Einheit „… x 1“, Held true
	// Running bleibt 2026.11.2 → Rückfall „läuft noch mit …“
	// GitHub kennt 2026.11.2 nicht → cfdCopyRunning; auch das scheitert → cfdNeedConfirm „Ohne Rückweg …“, mit force kein Rückfall-Zweig
	// laufend = installiert → Fehler; Dienst gestoppt → Fehler
}
func TestCfdRestartKindKeepsState(t *testing.T) { /* nach Erfolg Current/Previous unverändert */ }
func TestCfdNeverChangesArt(t *testing.T)        { /* Art programm: nie dpkg/apt-mark; Art paket: nie Schreiben in cfdBinDir */ }
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(BinarySwap|BinaryTimer|RollbackKind|RestartKind|NeverChangesArt)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** wie oben. Die Ablehnung „Diese Aktion kommt mit einer späteren Version“ aus Aufgabe 4 fällt weg, und die Zeile in `TestCfdStartRefusals` wird entfernt.
- [ ] **Schritt 4: Grün** – gleicher Befehl und `go test ./cmd/update-agent -count=1` → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_job.go cmd/update-agent/cfd_steps.go cmd/update-agent/cfd_kinds_test.go cmd/update-agent/cfd_job_test.go
git commit -m "cloudflared: Programmdatei, Zurück zur vorigen Version und Tunnel neu starten (Agent)"
```

---

### Aufgabe 7: Schnittstellen des Agenten

**Files:**
- Create: `cmd/update-agent/cfd_api.go`, `cmd/update-agent/cfd_api_test.go`
- Modify: `cmd/update-agent/cfd_job.go` (Zwischenspeicher des Stands, Mindestabstand der Prüfung), `cmd/update-agent/main.go:126-134` (`agent.cfdLoad()` hinter `agent.loadOSJob()`), `:186-192` (Routen)

**Interfaces:**
- Consumes: Aufgaben 1–6; `authorized`, `writeUpdateJSON`, `refuseDocker`.
- Produces (JSON snake_case):
  - **Auftrag:** `type cfdJobView struct { ID, Kind, Step, StepText, From, To string; Abortable bool; StartedAt, StepAt time.Time }`. `StepText` je Schritt: „Lade und prüfe die Datei“, „Einspielen“, „Tunnel startet neu“, „Prüfe Verbindungen“, „Stelle die vorige Version wieder her“.
  - **Status:**

    ```go
    type cfdStatusResp struct {
        OK, Available, Cluster, Docker                   bool
        Reason, Art, ArtText, Installed, Running         string
        Held, HeldByPDH, SelfUpdate                      bool
        NoAutoupdate                                     *bool
        ForeignBinary                                    bool
        Service                                          cfdService
        Tunnel                                           cfdTunnel
        Releases                                         []cfdReleaseView
        Latest                                           string
        LatestAt                                         time.Time
        Newer                                            bool
        CheckedAt                                        time.Time
        CheckErr                                         string
        Previous                                         string
        PreviousEmergency                                bool
        Failed                                           []cfdFailed
        Job                                              *cfdJobView
        LastRun                                          *cfdLastRun
        Broken                                           bool
        ConsoleCmd                                       string
    }
    ```

    - **JSON-Namen** (snake_case, per Tag; die `cfdAgentStatus` im PDH verwendet dieselben): `cfdStatusResp`: `ok, available, cluster, docker, reason, art, art_text, installed, running, held, held_by_pdh, self_update, no_autoupdate, foreign_binary, service, tunnel, releases, latest, latest_at, newer, checked_at, check_err, previous, previous_emergency, failed, job, last_run, broken, console_cmd`. `cfdService`: `loaded, active, activating, failed, enabled, main_pid, n_restarts, update_timer`. `cfdTunnel`: `known, ambiguous, ready, port, connections, running, no_autoupdate`. `cfdReleaseView`: `version, published`. `cfdJobView`: `id, kind, step, step_text, from, to, abortable, started_at, step_at`. Ein Test (`TestCfdStatusJSONNames`) kodiert eine gefüllte `cfdStatusResp` und prüft alle Schlüssel gegen diese Liste.
    - `type cfdReleaseView struct { Version string; Published time.Time }`, höchstens 5.
    - `Broken` heißt: `LastRun.Outcome` ist `gestoert` oder `unklar` **und** nicht (Dienst aktiv, Tunnel `Ready`, Connections ≥ 1).
    - `ConsoleCmd` kommt aus `LastRun`.
  - **Erzeugen:**
    - `func (a *updateAgent) cfdBuildStatus(ctx context.Context, short bool) cfdStatusResp`
      - Voll: Erkennung und Tunnel-Stand höchstens alle 5 s neu, während eines Auftrags immer frisch.
      - `short` (Wächter): nur Auftrag, `LastRun`, `Broken`, `ConsoleCmd`, keine Befehle. Ausnahme: `LastRun.Outcome` ist `gestoert`/`unklar`; dann kommt dazu nur `cfdServiceState` + `cfdProbeTunnel`, um `Broken` zu bestimmen.
    - `func cfdBrokenNow(lr *cfdLastRun, svc cfdService, t cfdTunnel) bool` (rein).
  - **Routen** (alle hinter `a.authorized`):
    - `GET /v1/cloudflared/status` (`?kurz=1` für den Wächter): 200 immer; Docker → `docker: true`, Reason.
    - `POST /v1/cloudflared/check`:
      - GitHub fragen, frühestens 60 s nach der letzten Abfrage (`cfdCheckMin`); sonst den gespeicherten Stand mit Hinweis „Gerade erst geprüft“.
      - Antwort 200 + Status bzw. 502 `{"ok":false,"error":<Satz>}`; die alte Liste bleibt.
      - Docker: 409 mit `dockerNotAvailMsg`. Im Verbund erlaubt.
    - Start-Routen:
      - `POST /v1/cloudflared/job/start` `{version, force, by}` startet `update`.
      - `POST /v1/cloudflared/rollback` `{force, by}` startet `zurueck`.
      - `POST /v1/cloudflared/restart` `{force, by}` startet `neustart`.
    - `POST /v1/cloudflared/job/abort` `{by}`.
    - Antworten der Start-Routen:
      - 200 `{"ok":true,"job":…}`, sofort und vor dem Neustart des Tunnels.
      - 409 `{"ok":false,"confirm":true,"error":<Rückfrage>}` bei `cfdNeedConfirm`.
      - 423 `{"ok":false,"error":<lockBusyMsg>}`.
      - 400 `{"ok":false,"error":<Satz>}`.
  - Handler: `cfdStatusHandler`, `cfdCheckHandler`, `cfdStartHandler`, `cfdRollbackHandler`, `cfdRestartHandler`, `cfdAbortHandler`.

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdAPIStatus(t *testing.T) {
	// Paket 2026.11.2, Releases [2026.12.0]: art paket, installed 2026.11.2, latest 2026.12.0, newer true, available true
	// Docker → docker true, reason;  Verbund → cluster true, cfdClusterMsg, installed gesetzt;  ohne Bearer → 401
	// Status festgehalten (Paket, von Hand) → held true, held_by_pdh false;  Art programm + Timer → self_update true
}
func TestCfdAPIStatusShortRunsNoCommands(t *testing.T) {
	// ?kurz=1 mit LastRun ok → cfdFake.calls leer; mit LastRun gestoert → nur systemctl show + Tunnel-Abfrage
	// broken true, solange keine Verbindung; nach Reparatur (Ready, 4) broken false
}
func TestCfdAPIStartCodes(t *testing.T) {
	// 200; keine Verbindung → 409 confirm; mit force → 200; lockOS gehalten → 423; ungültige Version → 400; zweiter Start → 400
}
func TestCfdAPICheck(t *testing.T) {
	// GitHub 503 → 502 errCfdGitHub, Status danach alte Releases + check_err; zweites check nach 10 s → GitHub nicht gefragt, Hinweis
	// Docker → 409
}
func TestCfdNoSecretsAnywhere(t *testing.T) {
	// cmdline mit "--token eyJ…", Journal mit „token=…“, vollständiger Lauf mit Rückfall und gestoert:
	// Status-JSON, cloudflared-job.json, cloudflared-state.json, Protokoll-Puffer (log.SetOutput) und LastRun.Journal ohne Tokenwert
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfdAPI|TestCfdNoSecretsAnywhere' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** `cfd_api.go`. In `main.go` die sechs `mux.Handle(…, agent.authorized(http.HandlerFunc(agent.cfd…Handler)))` nach Zeile 192 (Kommentar „cloudflared aktuell halten (cfd_*.go)“) und `agent.cfdLoad()` hinter `agent.loadOSJob()`.
- [ ] **Schritt 4: Grün** – `go test ./cmd/update-agent -count=1`, `go vet ./cmd/update-agent` → PASS; `GOOS=linux go build ./cmd/update-agent` baut.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_api.go cmd/update-agent/cfd_api_test.go cmd/update-agent/cfd_job.go cmd/update-agent/main.go
git commit -m "cloudflared: Schnittstellen des Update-Agenten"
```

---

### Aufgabe 8: Karte „cloudflared auf diesem Server“, Knöpfe, Rückfrage, Rechte

**Files:**
- Create: `internal/web/cloudflared_update.go`, `internal/web/cloudflared_update_test.go`
- Create: `web/templates/widgets/cloudflared_card.gohtml`, `web/static/ui/pdh-cfd.js`
- Modify:
  - `internal/web/handler.go:918` (Routen hinter `cloudflared/script`)
  - `internal/web/perm_gate.go:258-259` (Gate-Regeln)
  - `internal/web/mirror.go:44-46` (`/admin/server-config/cloudflared/check`)
  - `web/templates/server_config.gohtml:497-498` (Platzhalter vor `cf-api`)
  - `web/templates/widgets/frame_shared.gohtml:445` (`pdh-cfd.js` nach `pdh-sync-rules.js`)

**Interfaces:**
- Consumes: Agent-JSON aus Aufgabe 7; `canServerConfig`, `osEverywhere` (Naht `osAllHook`), `osMayAbort` (Naht `h.mlock.admin`), `permCloudflare`, `permMaintAbort`, `agentRaw`, `driveAgentConfigured`, `updateAskPut/Get/Consume`, `renderFragment`, `osShowTime`, `gr`, `gateEverywhere`.
- Produces:
  - **Ansichtsdaten:**
    - `type cfdAgentStatus struct`: Spiegel von `cfdStatusResp`, nur gelesene Felder, mit `cfdAgentLastRun` und `cfdAgentFailed`.
    - `type cfdFailedView struct { Version, Reason, At string }`
    - `type cfdJobViewWeb struct { Kind, StepText, From, To, Since string; Abortable bool }`
    - `type cfdLastRunView struct { Outcome, Message, Journal, At string; OK bool }`
    - `type cfdView struct`, Felder nach Zweck:
      - Rechte und Betriebsart: `CanAct`, `CanAbort`, `Available`, `Docker`, `Cluster`.
      - Stand: `Newer`, `RunningDiffers`, `ServiceActive`, `TunnelKnown`, `TunnelAmbiguous`, `TunnelReady`, `Held`, `HeldByPDH`, `SelfUpdate`, `ForeignBinary`, `NoAutoupdateMissing` (bool); `Connections`, `LatestDays` (int).
      - Texte: `Err`, `Reason`, `Art`, `ArtText`, `Installed`, `Running`, `Latest`, `LatestAt`, `CheckedAt`, `CheckErr`, `Previous`, `State`, `StateText`, `Notice`, `NoticeKind`, `ConsoleCmd`.
      - Auftrag und Verlauf: `Failed *cfdFailedView`, `Job *cfdJobViewWeb`, `LastRun *cfdLastRunView`.
      - Rückfrage: `Ask`, `AskToken`, `AskAction`, `AskVersion`.
  - `func (h *Handler) cloudflaredViewFor(ctx context.Context, r *http.Request) *cfdView`
  - `func cfdCardState(v *cfdView) (state, text string)`. Zustände:
    - `kein-agent` (Agent nicht eingerichtet), `agent-weg` (antwortet nicht), `agent-alt` (404).
    - `docker`, `fehlt`, `hinweis` (rpm, ohne apt, Verbund, Selbstaktualisierung, fremdes Programm).
    - `laeuft`, `gestoert` (auch `unklar`), `gescheitert`, `neu`, `aktuell`.
    - `ungeprueft`: noch nie geprüft – kein grünes „aktuell“.
    - Art `fehlt` mit antwortendem Tunnel-Port → `hinweis` „läuft, wird vom PDH nicht verwaltet“.
  - **Rechte:** `func (h *Handler) cfdMayAct(r *http.Request) bool` = `canServerConfig(r) && osEverywhere(r, permCloudflare)`; `func (h *Handler) cfdMayAbort(r *http.Request) bool` = `canServerConfig(r) && osMayAbort(r)`.
  - **Rückfrage:** `func cfdAskPut(userID, reason, action, version string)` über `updateAskPut("cfd:"+userID, reason, []string{action, version})`; `func cfdAskConsume(userID, action, version, token string) bool` prüft erst Aktion und Version über `updateAskGet`, verbraucht dann.
  - `var cfdVersionRe` (gleiches Muster wie im Agenten).
  - **Routen**, alle mit Antwort Fragment `cloudflared-card` (200, Meldung in `Notice`), ohne Recht 403:
    - `GET /admin/server-config/cloudflared/card` → `CloudflaredCardWeb`
    - `POST …/cloudflared/check` → `CloudflaredCheckWeb`
    - `POST …/cloudflared/install` → `CloudflaredInstallWeb`
    - `POST …/cloudflared/rollback` → `CloudflaredRollbackWeb`
    - `POST …/cloudflared/restart` → `CloudflaredRestartWeb`
    - `POST …/cloudflared/abort` → `CloudflaredAbortWeb`
  - **Version aus dem Formular:** `install` nimmt `version` **nur** aus dem versteckten Feld, prüft sie mit `cfdVersionRe` und reicht sie unverändert durch. Fehlt sie oder ist sie ungültig → Notice, Agent nicht gerufen. `force=1&token=…` gilt nur mit `cfdAskConsume(uid, aktion, version, token)`.
  - **Gate:** `gr(wPost, permCloudflare, gateEverywhere, false, `^/admin/server-config/cloudflared/(?:check|install|rollback|restart)$`)` und `gr(wPost, permMaintAbort, gateEverywhere, false, `^/admin/server-config/cloudflared/abort$`)`. Die eigentliche Prüfung macht der Handler.
  - **Vorlage `{{define "cloudflared-card"}}`:**
    - Wurzel `<div class="card cfd-card" id="cfd-card" data-cfd-card data-cfd-state="…" data-cfd-label="…" data-cfd-done="…" data-cfd-kind="ok|warn|error">`.
    - Während eines Auftrags zusätzlich `hx-get="/admin/server-config/cloudflared/card" hx-trigger="every 5s" hx-swap="outerHTML"`.
    - Stilblock mit `#cfd-card …` begrenzt, nur `--sp-*`/`--fs-*`/`--r-*`; Zustandsfarbe über Klassen mit `--ok|--warn|--err` und `-soft`.
    - Platzhalter in `sc-cloudflare`: `<div class="card" id="cfd-card" hx-get="/admin/server-config/cloudflared/card" hx-trigger="intersect once" hx-swap="outerHTML">` mit „cloudflared-Stand wird geladen …“.
  - **Rückfragen in der Karte**, nicht über `hx-confirm`:
    - „Jetzt aktualisieren“ öffnet ein `<details class="cfd-ask">` mit dem Rückfrage-Text des Entwurfs (bei Karenz unter 3 Tagen ergänzt um „Die Version ist erst seit N Tagen veröffentlicht.“) und den Knöpfen „Aktualisieren“ (Formular mit verstecktem `version`) und „Abbrechen“ (schließt).
    - „Zurück zu <Previous>“ und „Tunnel neu starten“ haben je eine eigene Rückfrage.
    - Antwortet der Agent mit 409 `confirm` (unklarer Tunnel, von Hand festgehalten, schon gescheitert, ohne Rückweg), zeigt die Karte die zweite Rückfrage mit Token, Aktion und Version.
    - „Abbrechen“ des Auftrags nur bei `Job.Abortable && CanAbort`.
    - Alle Formulare: `hx-post`, `hx-target="#cfd-card"`, `hx-swap="outerHTML"`, `hx-disabled-elt="find button"`.
  - **Zusätzliche Anzeigen:**
    - `Held && !HeldByPDH`: „festgehalten (apt-mark hold, von Hand) – vor dem Einspielen fragt das PDH nach“.
    - `HeldByPDH`: „Nach dem Rückfall festgehalten, damit die Paketquelle die gescheiterte Version nicht wieder einspielt“.
    - `SelfUpdate`: `cfdTimerMsg` samt Befehl, ohne Aktionsknöpfe außer „Jetzt prüfen“ und „Tunnel neu starten“.
    - `NoAutoupdateMissing`: „cloudflared startet ohne --no-autoupdate und kann sich selbst aktualisieren“.
    - `ServiceActive && !TunnelKnown && !TunnelAmbiguous`: „Tunnel: Stand nicht lesbar“.
    - Zustand `gestoert`: Befehl aus `ConsoleCmd`, wörtlich in `<code>`.
  - Kartentexte nur deutsch ohne `{{t}}`, wie der übrige Reiter (Entwurf Antwort 9).
  - **`pdh-cfd.js`** (ohne eigene Texte), wie `pdh-sync-rules.js:59-94`, Ereignis `htmx:afterSettle`:
    - `[data-cfd-card]` mit `data-cfd-state="laeuft"` → `setGlobalStatus('busy', label)`.
    - Wechsel aus „laeuft“ bzw. gesetztes `data-cfd-done` → `setGlobalStatus(kind, done)`.

- [ ] **Schritt 1: Tests schreiben** (`mwHandler`, `mwAgent`, `startMWAgent`, `osAllHook`, `h.mlock.admin`)

```go
func TestCloudflaredCardStates(t *testing.T) {
	// je Zustand eine Agent-Antwort, Fragment rendern:
	// aktuell, ungeprueft (kein grünes „aktuell“), neu (Rückfrage-Block mit „Der Tunnel ist dabei einige Sekunden unterbrochen“, verstecktes version=2026.12.0),
	// Karenz („erst seit 1 Tag“), läuft (StepText, every 5s, keine Start-Knöpfe), gescheitert (<details> mit Journal),
	// gestört (ConsoleCmd wörtlich, auch Notfall-Variante mit install -m 0755), unklar wie gestört,
	// laufend ≠ installiert („läuft noch mit 2026.11.2“ + Knopf), Stand nicht lesbar, festgehalten von Hand („festgehalten“) / vom PDH,
	// Selbstaktualisierung (Befehl, kein „Jetzt aktualisieren“), fremdes Programm, fehlt, fehlt mit antwortendem Port, rpm, Docker, Verbund,
	// kein Agent, Agent antwortet nicht, Agent 404 („Der Update-Agent ist zu alt – zuerst das PDH aktualisieren.“)
	// Ausgabe ohne „#…“-Farbwert, ohne rgb(, ohne var(--red|--amber|--green); kein hx-confirm
}

func TestCloudflaredActionsNeedPermissionEverywhere(t *testing.T) {
	// ohne system.cloudflare → 403, Agent nie gerufen; Recht nur in einer Abteilung (osAllHook false) → 403
	// ohne system.server_config → 403, auch GET …/card; Karte ohne Recht: Hinweis „Das darf, wer das Recht ‚Cloudflare verwalten (DNS, Proxy, Tunnel)‘ hat.“
	// Gate: matchGate("POST", "/admin/server-config/cloudflared/install") → permCloudflare, gateEverywhere; abort → permMaintAbort
}

func TestCloudflaredAbortPermission(t *testing.T) {
	// h.mlock.admin false → 403, Agent nie gerufen; Knopf nur mit Job.Abortable && CanAbort
}

func TestCloudflaredConfirmToken(t *testing.T) {
	// install mit version=2026.12.0 trotz latest 2026.12.1 → Agent bekommt 2026.12.0
	// install ohne bzw. mit ungültiger version → Notice, Agent nicht gerufen
	// Agent 409 confirm → Karte mit Rückfrage, Token, AskAction install, AskVersion 2026.12.0; nach neuem GET …/card noch da
	// force mit fremdem Token → force false; Token von restart gilt nicht für install; Token für 2026.12.0 nicht für 2026.12.1;
	// richtiger Token → force true, danach verbraucht; Betriebssystem-Rückfrage (Schlüssel ohne "cfd:") gilt nicht
}

func TestCloudflaredMirrorOnlyCheck(t *testing.T)           { /* mirrorAllowedWrite: check true; install, rollback, restart, abort false */ }
func TestCloudflaredInstallRefusedInCluster(t *testing.T)    { /* Agent meldet cluster → Karte ohne Aktions-Knöpfe; POST install → Notice mit cfdClusterMsg aus dem Agenten */ }
func TestCloudflaredRefusedInMaintenance(t *testing.T)       { /* Wartungssperre aktiv → POST install wird von der vorhandenen Sperre abgelehnt, Agent nie gerufen */ }
func TestCloudflaredButtonsDisableWhileSending(t *testing.T) { /* jedes Formular hx-disabled-elt; Platzhalter intersect once */ }
func TestCloudflaredScriptNoTemplateSyntax(t *testing.T)     { /* pdh-cfd.js ohne "{{", in frame_shared.gohtml eingebunden */ }
```

- [ ] **Schritt 2: Rot sehen** – `go test ./internal/web -run 'TestCloudflared' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** wie oben.
  - Fehler des Agenten: Text aus dem Feld `error` (Sätze des Agenten). Ein Fehler des HTTP-Clients wird zu „Der Update-Agent antwortet nicht.“, Einzelheiten nur in `componentLog("cloudflared").Warn()`.
  - Knopfdruck ins Protokoll mit `componentLog("cloudflared").Info()`, Felder `user`, `aktion`, `version`, `force`.
- [ ] **Schritt 4: Grün** – `go test ./internal/web -run 'TestCloudflared|TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet|TestBaseInlineBudget|TestClassicTopbarUnchanged|TestI18nCatalogsComplete' -count=1` → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add internal/web/cloudflared_update.go internal/web/cloudflared_update_test.go web/templates/widgets/cloudflared_card.gohtml web/static/ui/pdh-cfd.js internal/web/handler.go internal/web/perm_gate.go internal/web/mirror.go web/templates/server_config.gohtml web/templates/widgets/frame_shared.gohtml
git commit -m "cloudflared: Karte im Reiter Cloudflare-Tunnel mit Prüfen, Aktualisieren, Zurück und Neustart"
```

---

### Aufgabe 9: Server-Protokoll, Benachrichtigung und dauerhafte Warnung „Tunnel gestört“

**Files:**
- Create: `internal/web/cloudflared_watch.go`, `internal/web/cloudflared_watch_test.go`
- Modify: `internal/web/handler.go` (Felder der Nähte, Feld `cfdWarn atomic.Value`), `internal/web/maint_lock.go:505-520` (`cfd_warn` in `maintStatus`), `web/static/ui/pdh-frame.js:668-682` (`cfd_warn` in `#frame-warn`), `web/static/ui/pdh-maint-band.js` (`cfd_warn` in der Fußleiste des klassischen Rahmens), `cmd/server/main.go:372` (`webHandler.StartCloudflaredWatch(context.Background())` hinter `StartBackupSystem`)

**Interfaces:**
- Consumes: `cfdAgentStatus` (Aufgabe 8), `agentRaw`, `getUpdateSetting`/`setUpdateSetting` (ohne Datenbank über `h.memSettings`), `systemNotify`, `adminIDs`, `usersWithPerm`, `h.rbac`, `h.Mirror()`, `componentLog`, `canServerConfig`.
- Produces:
  - `const keyCfdLastLogged = "cloudflared.last_logged"`: Kennung des zuletzt gemeldeten Laufs (Wert über `setUpdateSetting`, kein neues Feld).
  - `func (h *Handler) StartCloudflaredWatch(ctx context.Context)`:
    - Erster Lauf nach 1 min, dann alle 60 s über `GET /v1/cloudflared/status?kurz=1`.
    - Nichts am Spiegel (`h.Mirror().On`), ohne Agent und bei 404; dann wird die Warnung geleert.
  - `func (h *Handler) cfdWatchOnce(ctx context.Context)`: setzt bei **jedem** Lauf `h.cfdWarn` aus `Broken` (unabhängig von `last_logged`) und meldet danach `LastRun` einmal.
  - `func cfdWarnText(st *cfdAgentStatus) string`: bei `Broken` „Tunnel gestört: cloudflared läuft nicht richtig – Server-Einstellungen › Cloudflare-Tunnel“, sonst "". Die Regel ist dieselbe wie Kartenzustand `gestoert` (`cfdBrokenNow` im Agenten).
  - **Ende der Warnung:** Der nächste Lauf mit `ok`/`zurueck` oder ein Dienst, der läuft und wieder verbunden ist, löscht sie (das berechnet der Agent in `Broken`). Damit endet sie auch nach einer Reparatur an der Konsole.
  - `func (h *Handler) cfdWarnFor(r *http.Request) string`: liefert den Text nur mit `canServerConfig(r)`, sonst "".
  - `maintStatus`: `cfd_warn` steht in **beiden** Zweigen, im gesperrten (`json.Encode(v)`) wie im nicht gesperrten: `out["cfd_warn"] = h.cfdWarnFor(r)`, wenn nicht leer (nur mit `canServerConfig`). Gerade während eines Updates mit Sperre soll die Warnung nicht verschwinden.
  - **Neuer Rahmen** (`pdh-frame.js`): Der `pdh:maint`-Hörer hängt `v.cfd_warn` an `parts` an. Der Text kommt fertig vom Server, ohne `pdhT`.
  - **Klassischer Rahmen** (Entscheidung des Steuernden 07.12.2026: die Warnung erscheint in beiden Rahmen in der vorhandenen Statusleiste): In `pdh-maint-band.js` hängt hinter dem `dispatchEvent` eine kleine Funktion `cfdWarnFooter(v)`, die nur arbeitet, wenn es **kein** `#frame-warn` gibt (also im klassischen Rahmen) und `global-status-footer` da ist. Hat `v.cfd_warn` Text und zeigt die Fußleiste weder `busy` noch `error`, ruft sie `setGlobalStatus('warn', text, 0, text)` auf (alle 15 s erneut, damit die Warnung nach einer anderen Meldung wieder erscheint; der Text steht als `textContent`, nie als HTML). Ist `v.cfd_warn` leer und steht in der Fußleiste noch genau dieser Text (`footer-status-text`), setzt sie `setGlobalStatus('ok', 'Bereit', 100, 'Keine Fehler')`. Die Kopfleiste bleibt unberührt: `TestClassicTopbarUnchanged` bleibt grün und läuft in Schritt 4 mit.
  - `func (h *Handler) cfdLogLastRun(ctx context.Context, lr *cfdAgentLastRun) bool`:
    - Einmal je Lauf. Das Setting wird **vor** der Meldung geschrieben; scheitert das, gibt es keine Zeile und keine Nachricht.
    - Stufen: `ok` → Info, `zurueck`/`fehlgeschlagen` → Warn, `gestoert`/`unklar` → Error.
    - Benachrichtigung bei `zurueck`, `gestoert`, `unklar`. Den Grund nimmt sie aus `Failed[]` mit `Version == To`.
  - **Empfänger:**
    - `func (h *Handler) cfdRecipients(ctx context.Context) []string` = `adminIDs` ∪ `cfdFilterEverywhere(ctx, cfdCandidates(ctx))`.
    - `func (h *Handler) cfdFilterEverywhere(ctx context.Context, ids []string) []string`: behält nur Kennungen, für die `cfdScopeAll(ctx, id)` wahr ist (Recht `system.cloudflare` gilt überall, nicht nur in einer Abteilung).
    - Nähte: `cfdCandidates func(ctx) []string` (nil = `usersWithPerm(ctx, permCloudflare, "")`; bei `h.db == nil` leer statt Panik; Hinweis: höchstens 200) und `cfdScopeAll func(ctx, userID string) bool` (nil = Rolle laden + `h.rbac.Scope`; im Zweifel nicht aufnehmen).
    - Naht `cfdNotify func(ctx, ids []string, body string)` (nil = `systemNotify`).
  - **Texte der Benachrichtigung:**
    - `zurueck`: „cloudflared <To> ist gescheitert (<Grund>). Das PDH hat <From> wieder eingespielt. Details: Server-Einstellungen → Cloudflare-Tunnel.“
    - `gestoert`/`unklar`: „Tunnel gestört: cloudflared <To> ist gescheitert, und der Rückfall auf <From> hat nicht geklappt. Das PDH ist von außen vermutlich nicht erreichbar. Befehl für die Konsole im Haus: <ConsoleCmd>“

- [ ] **Schritt 1: Tests schreiben** (alle ohne Datenbank: `mwHandler`, `h.memSettings`)

```go
func TestCloudflaredWatchLogsOnce(t *testing.T) {
	// LastRun "cfd-1" ok → eine Info-Zeile; gleicher Lauf → keine; Setting "cfd-1"
	// Schreiben des Settings scheitert (Naht) → keine Zeile, keine Nachricht
}
func TestCloudflaredWatchNotifiesOnFailure(t *testing.T) {
	// gestoert → Error-Zeile, cfdNotify mit Text inkl. ConsoleCmd wörtlich; ok und fehlgeschlagen → niemand benachrichtigt
}
func TestCloudflaredWatchRecipientsEverywhere(t *testing.T) {
	// A Administrator, B system.cloudflare überall, C nur Abteilung → {A, B}; h.db == nil → nur adminIDs, keine Panik
}
func TestCloudflaredWatchSkipsMirror(t *testing.T) { /* Spiegel → Agent nie gefragt, Warnung leer */ }
func TestCloudflaredWarnState(t *testing.T) {
	// Broken true → cfdWarn gesetzt, auch wenn last_logged schon den Lauf kennt; Broken false im nächsten Lauf → leer; ohne Agent/404 → leer
}
func TestMaintStatusCfdWarn(t *testing.T) {
	// /wartung/status mit canServerConfig → "cfd_warn" im JSON; ohne Zugang bzw. ohne Anmeldung → Feld fehlt
}
func TestMaintStatusCfdWarnLocked(t *testing.T) {
	// gesperrter Zweig (Sperre gesetzt) + canServerConfig → "cfd_warn" im JSON; ohne Zugang fehlt es
}
func TestFrameScriptShowsCfdWarn(t *testing.T) {
	// neuer Rahmen: pdh-frame.js (baseWithUI/withUIScripts) enthält die Auswertung von cfd_warn im pdh:maint-Hörer (Text, kein innerHTML)
}
func TestClassicFooterShowsCfdWarn(t *testing.T) {
	// klassischer Rahmen: pdh-maint-band.js enthält cfdWarnFooter mit setGlobalStatus('warn', …) und die Bedingung „kein #frame-warn“;
	// textContent statt innerHTML; Node-Lauf (wie TestStocktakeScriptBehaviour): mit v.cfd_warn → Fußleiste 'warn' mit dem Text, bei busy/error unverändert,
	// leeres cfd_warn löscht nur den eigenen Text; mit vorhandenem #frame-warn tut die Funktion nichts
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./internal/web -run 'TestCloudflaredWatch|TestCloudflaredWarnState|TestMaintStatusCfdWarn|TestFrameScriptShowsCfdWarn|TestClassicFooterShowsCfdWarn' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** wie oben.
- [ ] **Schritt 4: Grün** – gleicher Befehl und `go test ./internal/web -run 'TestClassicTopbarUnchanged|TestUIFilesNoTemplateSyntax|TestMaint' -count=1` → PASS; `go build ./cmd/server`.
- [ ] **Schritt 5: Commit**

```bash
git add internal/web/cloudflared_watch.go internal/web/cloudflared_watch_test.go internal/web/handler.go internal/web/maint_lock.go web/static/ui/pdh-frame.js web/static/ui/pdh-maint-band.js cmd/server/main.go
git commit -m "cloudflared: Server-Protokoll, Nachricht und dauerhafte Warnung bei gestörtem Tunnel"
```

---

### Aufgabe 10: Handbuch, Text fürs Änderungsprotokoll, Vorschau und lokale Browserprüfung

**Files:**
- Modify: `web/templates/help.gohtml`, Kapitel `#server` (nach dem Kasten Tunnel, Zeile 2753 ff.), `#versions` (2849 ff.) und `#admin` (Zeile 3011)
- Create: `internal/web/cloudflared_preview_test.go` (schreibt die Vorschau nur mit `PDH_CFD_PREVIEW`)
- Create: `docs/superpowers/notes/2026-12-07-cloudflared-changelog.md` (fertiger Eintrag unter Platzhalter-Kopf `## [x.y.z] – JJJJ-MM-TT`)
- Create: `docs/superpowers/notes/2026-12-07-cloudflared-agents-punkt.md` (Text des neuen Punkts für „Offene Punkte“ in AGENTS.md)
- **Nicht ändern:** `VERSION` und `CHANGELOG.md`

**Interfaces:**
- Consumes: alles Vorige.
- Produces:
  - **Kasten in `#server`:** `<div class="hb-howto"><b><i class="ti ti-cloud-download"></i> So hältst du cloudflared aktuell</b>` mit `<ol class="hb-steps">`:
    1. Reiter öffnen.
    2. „Jetzt prüfen“.
    3. „Jetzt aktualisieren“ und die Rückfrage bestätigen.
    4. Die Karte zeigt den Fortschritt.
    5. „Zurück zu …“.
    6. „Tunnel neu starten“.
  - **Danach `hb-note`**, ohne Versionsnummer:
    - Was die Zustände bedeuten.
    - Was bei „gescheitert“ und „Tunnel gestört“ zu tun ist: Die Karte zeigt den passenden Befehl für die Konsole, und eine Warnung steht in der Statusleiste, bis der Tunnel wieder läuft.
    - Paketquelle von Cloudflare: Das PDH hält das Paket nach einem Rückfall fest. Ein von Hand gesetztes Festhalten zeigt die Karte als „festgehalten“; vor dem Einspielen fragt das PDH nach.
    - Programmdatei: Ist `cloudflared-update.timer` aktiv, lehnt das PDH das Update ab, bis er mit `sudo systemctl disable --now cloudflared-update.timer` abgeschaltet ist.
    - „Tunnel neu starten“: Klappt es nicht, spielt das PDH die bisher laufende Version wieder ein.
    - Fremdes Programm im Dienst.
    - Die gemeinsame Sperre kann im schlimmsten Fall rund 15 Minuten belegt sein; ein Wartungsfenster wartet so lange.
    - Verbund („kommt mit einer späteren Version“), Docker, Windows nicht.
  - **`#versions`:** ein Satz mit Verweis `<a href="#server">`.
  - **`#admin`:** Zeile `system.cloudflare` um „und cloudflared auf dem Server aktualisieren (überall vergeben, mit Zugang zu den Server-Einstellungen)“ ergänzen.
  - **Text fürs Änderungsprotokoll:**
    - `### Neu`: Karte, Knopf mit Rückfrage, Rückfall, „Zurück“, „Tunnel neu starten“, Warnung in der Statusleiste.
    - `### Sicherheit`: zwei Prüfsummen, Recht überall, Token nie im Protokoll.

- [ ] **Schritt 1: Tests schreiben**

```go
func TestHelpCloudflaredUpdate(t *testing.T) {
	// Kapitel id="server" enthält „So hältst du cloudflared aktuell“, „cloudflared-update.timer“, „Statusleiste“, „festgehalten“;
	// kein „try-restart“, keine Versionsnummer 0.82.x im Kasten; #admin nennt „cloudflared“ bei system.cloudflare
}

func TestCloudflaredCardPreview(t *testing.T) {
	// nur mit PDH_CFD_PREVIEW: rendert das Fragment cloudflared-card je Zustand (aktuell, ungeprueft, neu, karenz, laeuft, gescheitert,
	// gestoert, gestoert-notfall, neustart, festgehalten, selbstaktualisierung, fehlt, docker, verbund, kein-agent, ohne-recht)
	// in einer kleinen Hülle mit den echten Stildateien (tokens.css, pdh.css) × Stil (fiori, fluent) × Modus (hell, dunkel) als HTML
	// – nach dem Muster PDH_TW_PREVIEW; die echte Seite prüft der Steuernde am Testverbund
	// dazu eine Hülle „neuer Rahmen mit #frame-warn“ mit dem Warnungstext bei 320 und 390 px
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./internal/web -run 'TestHelpCloudflaredUpdate' -count=1` → FAIL.
- [ ] **Schritt 3: Handbuch und die zwei Notizen schreiben**, in Anwendersprache und kurzen Sätzen. Im Kasten kein „try-restart“; die Konsolenbefehle nennt die Karte.
- [ ] **Schritt 4: Grün** – `go test ./internal/web -run 'TestHelp|TestChangelogMatchesVersion|TestCloudflared' -count=1` → PASS. Danach der volle Lauf: `go vet ./...` und `go test ./cmd/update-agent ./internal/web -count=1` (bekannte rote Integrationstests laut AGENTS.md ausgenommen).
- [ ] **Schritt 5: Lokale Browserprüfung.**
  1. Vorschau erzeugen: `PDH_CFD_PREVIEW=<Scratchpad>/cfd go test ./internal/web -run TestCloudflaredCardPreview -count=1`.
  2. Die Seiten mit Edge über `playwright-core` öffnen (`channel: 'msedge'`, Skript nur im Scratchpad), bei 320, 390, 768, 1024 und 1366 px.
  3. Prüfen:
     - kein waagrechter Überlauf (`scrollWidth ≤ clientWidth` an `html` und `#cfd-card`),
     - keine Konsolenfehler,
     - Knöpfe und `<code>` umbrechen statt abzuschneiden,
     - Farben in hell und dunkel lesbar,
     - Rückfrage-Block bedienbar per Tastatur.
  4. Befunde beheben und erneut prüfen. Ergebnis (Zahl der Ansichten, Befunde) in die AGENTS-Notiz schreiben.
- [ ] **Schritt 6: AGENTS-Notiz** `docs/superpowers/notes/2026-12-07-cloudflared-agents-punkt.md` mit:
  - Stand, Version „beim Merge vergeben“, keine Migration und kein Recht.
  - Was automatisch getestet und was nur lokal gesehen ist.
  - Offen für den Steuernden: Merge mit Versionsvergabe aus der Changelog-Notiz; Testverbund nur lesend (`dpkg-query -W cloudflared`, `cloudflared --version`, `/ready` auf 10.10.0.14/.17); 202 nur durch den Anwender mit Sicherung.
  - Geparkte Befunde (Liste „zurückgestellt“ unten).
- [ ] **Schritt 7: Commit**

```bash
git add web/templates/help.gohtml internal/web/cloudflared_preview_test.go docs/superpowers/notes/2026-12-07-cloudflared-changelog.md docs/superpowers/notes/2026-12-07-cloudflared-agents-punkt.md
git commit -m "cloudflared: Handbuch, Text fürs Änderungsprotokoll und Vorschau der Karte"
```

---

## Abweichungen und offene Punkte zum Entwurf

### Entscheidungen des Anwenders zur Planprüfung (07.12.2026, „Passt alles“; im Entwurf als Nachtrag Nr. 5–9)

1. **Von Hand festgehaltenes Paket:** Das PDH hebt das Festhalten nicht ungefragt auf. Die Karte zeigt „festgehalten“, der Knopf fragt vorher nach (Aufgabe 4: `cfdNeedConfirm`, `ManualHold`; Aufgabe 5: `unhold` nur mit `state.Held` oder `ManualHold`). Ein vom PDH selbst gesetztes Festhalten gibt das nächste Update ohne Nachfrage frei (Entwurf Antwort 4).
2. **Aktiver `cloudflared-update.timer` bei der Art „Programmdatei“:** Aktualisieren und „Zurück“ werden abgelehnt, solange er aktiv ist. Die Meldung nennt den Befehl zum Abschalten. Der Agent schaltet ihn nie selbst ab (Aufgabe 6: `cfdTimerMsg`).
3. **„Tunnel neu starten“ scheitert:** Das PDH spielt die bisher laufende Version wieder ein und hält sie fest, wie beim Update – bei der Art „Paketquelle“ mit `apt-mark hold` (Aufgabe 6).
4. **Dauerhafte Warnung „Tunnel gestört“ in der Statusleiste** gehört zu Teil 1 (Aufgabe 9), in beiden Rahmen (neuer: `#frame-warn`, klassischer: Fußleiste).
5. **Kartentexte nur deutsch**, wie der ganze Reiter (Aufgabe 8).

### Abweichungen (bewusst so geplant)

1. **Die Sperre kann länger belegt sein als „rund 3 Minuten“.** Mit den eigenen Konstanten ergibt sich im schlimmsten Fall ohne hängende Einheit:
   - Paketverwaltung beim Einspielen: 5 min.
   - Prüfung: 2 min.
   - Rückfall mit belegter Paketverwaltung: 2 min.
   - Prüfung im Rückfall: 2 min.

   Das sind rund **11 Minuten**, mit Wartezeiten der Einheiten bis zu 15. Die Sperre bleibt trotzdem ein kurzer Besitzer (`lockShort`), weil das Wartungsfenster 15 Minuten wartet (`windowWaitLock`, 30 × 30 s). Gibt das Fenster vorher auf, steht der Besitzer in dessen Ergebnis. Der Knopf „PDH-Update“ lehnt in dieser Zeit sofort ab. Das 20-s-Warten des Verbund-Updates betrifft Teil 1 nicht; vor Teil 3 neu bewerten. Kein `RuntimeMaxSec` an der dpkg-Einheit.
2. **Eine feste Shell-Zeile** (`cfdDebScript`). `unhold`, `dpkg -i` und `hold` in derselben Einheit gehen nur mit `/bin/sh -c <fester Text>`. Die Datei kommt als Positionsparameter; nur Pfade nach Muster aus dem Zwischenspeicher. Kein Skript auf der Platte.
   - `unhold` läuft nur, wenn das Paket festgehalten ist **und** das PDH es freigeben darf (siehe Entscheidung 1).
   - Scheitert `dpkg`, stellt die Zeile das vorherige Festhalten wieder her.
   - Scheitert nur das abschließende `hold`, gilt der Rückfall trotzdem als gelungen (Zusatzsatz in der Meldung).
3. **Programmpfad, Port und `--no-autoupdate` aus `/proc`, nie aus der Dienstdatei** – Dienstdatei und `ExecStart` enthalten den Token.
   - Der Pfad aus `/proc/<MainPID>/exe` dient der Anzeige und dem Abgleich „Dienst nutzt das installierte Programm“. Weicht er ab, gibt es vor dem Laden eine Ablehnung (P7).
   - Die Notfall-Kopie entsteht durch Öffnen von `/proc/<pid>/exe` selbst.
   - `--no-autoupdate` wird nur als vorhanden/fehlend gelesen.
   - Der eigentliche Schutz vor Selbstaktualisierung ist bei der Art „Programmdatei“ die Prüfung von `cloudflared-update.timer`. Die Aussagen über `cloudflared service install` sind beim Bau an `cmd/cloudflared/linux_service.go` gegenzulesen.
4. **Zusätzliche Routen:** im Agenten `POST /v1/cloudflared/restart` und `GET …/status?kurz=1`, im PDH `…/restart` und `…/abort`. `POST /v1/cloudflared/config` und PDH `…/auto` kommen mit Teil 2.
5. **Verbund in Teil 1:** nur Anzeige und „Jetzt prüfen“, auch kein „Tunnel neu starten“. „Jetzt prüfen“ ist am Spiegel erlaubt (`mirrorAllowedWrite`); es schreibt nur den Zustand des Agenten.
6. **Doppelte Meldungen werden über die Update-Einstellungen vermieden** (`setUpdateSetting`, Schlüssel `cloudflared.last_logged`) – wie `os_update_last_logged`. Keine Migration, kein neues Feld.
7. **Wo die Warnung „Tunnel gestört“ erscheint:** in **beiden Rahmen** in der vorhandenen Statusleiste (Entscheidung des Steuernden 07.12.2026), über `/wartung/status` (`cfd_warn`, auch im gesperrten Zweig): im neuen Rahmen in `#frame-warn`, im klassischen Rahmen in der Fußleiste über `setGlobalStatus('warn', …)` (`pdh-maint-band.js`). Sichtbar nur für Personen mit Zugang zu den Server-Einstellungen (`canServerConfig`) – Unberechtigte erfahren davon nichts. Die klassische Kopfleiste bleibt unverändert (`TestClassicTopbarUnchanged` bleibt grün, läuft in Aufgabe 9 mit); dazu warnen Karte, Nachricht und Protokoll.
8. **Rückfall:**
   - Ein Fehler beim Einspielen führt zum Rückfall, sobald die Einheit etwas verändert hat. Belegte Paketverwaltung und „nichts verändert“ (Version noch die alte, Paket ganz installiert) enden ohne Rückfall als „fehlgeschlagen“.
   - Der Rückfall führt `dpkg -i` bzw. `install` immer aus, auch wenn die Version schon passt.
   - Belegte Paketverwaltung im Rückfall führt nach 2 Minuten zu „Tunnel gestört“.
9. **„Tunnel neu starten“ ohne Rückweg** (weder Datei von GitHub noch Kopie des laufenden Programms): nur nach eigener Rückfrage, dann ohne Rückfall-Zweig.
10. **Die Programmdatei wird vor dem Einspielen einmal mit `--version` gestartet**, als root und erst nach beiden Prüfsummen. Anders lässt sich die Version der Datei nicht prüfen.
11. **„Ohne apt“** ist die eigene Art `ohne-apt` (Anzeige „bitte von Hand aktualisieren“).
12. **Keine neue Skizze im Handbuch.**
13. **Kandidat, Karenz der Automatik, Altershinweis und Schalter** gehören zu Teil 2. Teil 1 zeigt das Erscheinungsdatum und in der Rückfrage „erst seit N Tagen veröffentlicht“.
14. **Unklarer Tunnel-Stand** (nicht lesbar, startet gerade, startet immer wieder neu) wird behandelt wie „ohne Verbindung“: Rückfrage, danach nur „Dienst läuft 60 s“ (P5).
15. **Rückfragen stehen in der Karte statt im Browser-Dialog** (`hx-confirm`), mit den Knöpfen „Aktualisieren“/„Abbrechen“ wie im Entwurf und mit Bindung an Aktion und Version (P11, P19).
16. **Neues Ergebnis „unklar“**: Das Einspielen dauert zu lange, der Stand ist unbekannt. Es wird wie „gestört“ gemeldet (rot, Befehl, Nachricht, Warnung), aber mit eigenem Text.
17. **Gemeinsamer Einheiten-Kern:** `osExecUnit` wird in `execUnit` zerlegt, damit Betriebssystem und cloudflared denselben Aufruf nutzen. Der Aufruf des Betriebssystem-Updates bleibt Wort für Wort gleich.
18. **Version:** `VERSION` und `CHANGELOG.md` bleiben auf dem Branch unverändert; der Eintrag liegt als Notiz bereit, die Nummer vergibt der Steuernde beim Merge.
19. **Festhalten nach einem bestätigten Update eines von Hand festgehaltenen Pakets:** Das Festhalten bleibt danach aufgehoben, so wie die Rückfrage es ankündigt. Ein erneutes `hold` setzt das PDH nur nach einem Rückfall (Art „Paketquelle“).
    - **Bekannte Grenze:** Ein von Hand gesetztes `hold` ist bei der Art „paket“ nach einem bestätigten Update und anschließendem Rückfall weg; das PDH setzt danach sein eigenes Festhalten (nur bei Art „Paketquelle“). Im Handbuch erwähnen.

### Zurückgestellt (kleine Befunde der Planprüfung, nicht in Teil 1)

- P17 (Teil): Die Karte fragt beim Öffnen den vollen Status (Befehle). Ein Zwischenspeicher von 5 s reicht für Teil 1; ein eigener „leichter“ Weg ist nicht geplant.
- P23 (Teil): Neustart des Rechners mitten in `rueck-einspielen` mit halb eingespieltem Paket – geregelt sind nur Frist und Versuche (höchstens 2). Mehr kann der Agent ohne dpkg-Reparatur (`dpkg --configure -a`) nicht tun; das bleibt an der Konsole und steht im Befehl der Karte.
- P11 Nr. 4: `startCfdJob` nimmt auch Versionen an, die nicht in der letzten Liste stehen, wenn GitHub sie unter `tags/<v>` kennt. Gewollt für „Zurück“ und den Rückweg.
- P14 (Teil): Die Tests `TestWindowWaitsForCloudflared` und `TestWindowGivesUpCloudflared` entfallen. Das Verhalten des Wartungsfensters folgt allein aus `lockShort(lockCloudflared)`, das `TestCfdLockOwnerShort` prüft.
- Die Notfall-Kopie bei gestopptem Dienst nimmt die installierte Datei. Ist sie defekt, scheitert `cfdVerifyBinary`, und es gibt kein Update.
- `usersWithPerm` liefert höchstens 200 Kennungen. Mehr Inhaber von `system.cloudflare` sind nicht zu erwarten; vermerkt.
