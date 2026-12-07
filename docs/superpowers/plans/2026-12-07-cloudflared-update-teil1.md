# cloudflared aktuell halten – Teil 1 (Einzelserver) – Bauplan

> **Für ausführende Agenten:** Ausführung Subagent-gesteuert (superpowers:subagent-driven-development): je Aufgabe ein Bauender und ein Prüfer, am Ende eine Prüfung des ganzen Branches. Schritte mit Kästchen (`- [ ]`) abhaken.

**Goal:** Der Update-Agent zeigt, prüft und aktualisiert `cloudflared` auf einem Einzelserver (Datei von GitHub, zwei Prüfsummen, Einspielen in einer `systemd-run`-Einheit, `try-restart`, Prüfung des Tunnels, Rückfall, „Zurück“, „Tunnel neu starten“, Wiederaufnahme) – bedient über eine Karte im Reiter „Cloudflare-Tunnel“.

**Architecture:** Neue Dateien `cfd_*.go` im Update-Agenten (`cmd/update-agent`): Erkennung, GitHub, Tunnel-Stand, Auftrag als Schrittmaschine mit eigener Zustandsdatei und eigener Schleife (nicht `jobKick`), gemeinsame Sperre mit dem neuen kurzen Besitzer `lockCloudflared`. Alles, was am System etwas tut, läuft über austauschbare Nähte am `updateAgent`. Das PDH (`internal/web`) reicht den Stand nur durch: Karte als nachgeladenes Fragment, sechs Routen mit Recht `system.cloudflare` überall, ein Wächter im Hintergrund schreibt Ergebnisse ins Server-Protokoll und benachrichtigt bei Fehlschlag. Keine Migration, kein neues Recht, kein Datenbankfeld.

**Tech Stack:** Go (net/http im Agenten, chi im PDH), html/template + htmx, `web/static/ui/*.js` ohne Vorlagen-Syntax; Tests mit `httptest`, Attrappen für Befehle – laufen unter Windows/Git Bash ohne systemd, dpkg und cloudflared.

**Spec:** `docs/superpowers/specs/2026-12-07-cloudflared-update-design.md` (Abschnitte „Bauweise“, „Ablauf Einzelserver“, „Oberfläche“, „Rechte“, „Schnittstellen“, „Antworten des Anwenders“ Nr. 4). Nur **Teil 1** aus „Schnitt in Teilpakete“.

## Global Constraints

Wörtlich aus Entwurf und AGENTS.md; jede Aufgabe muss sie einhalten.

- Den Dienst steuert der Agent mit `systemctl try-restart cloudflared`: **startet nur neu, wenn er läuft; startet nie einen gestoppten Dienst.** Nie `restart`, nie `start`, nie `enable`.
- Prüfsummen: „stimmt mit `digest` **und** mit der Zeile im Text überein. Fehlt eine der beiden Angaben, genügt die andere; fehlen beide, wird nichts eingespielt.“ Dazu vor dem Einspielen `dpkg-deb -f <datei> Package Version Architecture` → `cloudflared`, gewählte Version, eigene Architektur.
- Versionen: nur Namen nach `^20[0-9]{2}\.(1[0-2]|[1-9])\.[0-9]{1,3}$`; geladen nur von `https://github.com/cloudflare/cloudflared/releases/download/<Version>/<Datei>` (Weiterleitung zu GitHubs Ablage erlaubt), höchstens 100 MB; Liste über `GET https://api.github.com/repos/cloudflare/cloudflared/releases?per_page=10`, nur `draft=false`, `prerelease=false`, gültiger `tag_name`, Datei für die eigene Architektur. Tests fragen nie das echte GitHub.
- „Einen Wechsel der Art … nimmt der Agent **nie** von selbst vor.“
- „**Kein neues Hilfsskript.** Der Agent ruft feste Programme mit festen Argumenten.“ Pfade nur aus `/var/cache/pdh-updater/cloudflared/` (Name nach Muster geprüft). Einzige Shell: der feste Text `cfdDebScript` (Aufgabe 5), die Datei geht als Positionsparameter hinein.
- `dpkg -i` läuft **immer** über `systemd-run --wait --collect --quiet --unit=pdh-cfd-…`, Ausgabe in eine Datei unter `/run/pdh-cfd/`, nie über eine Pipe; der Name der Einheit steht vor dem Start im Zustand. `apt-mark hold/unhold` in **derselben** Einheit.
- dpkg-Sperre belegt: alle 10 s neu, höchstens 5 Minuten, dann „Paketverwaltung belegt – später erneut“.
- Sperre `lockCloudflared = "cloudflared-Update"`, eingetragen in `lockShort` (`cmd/update-agent/os_update.go:207`); gehalten nur für Einspielen, Neustart, Prüfung und Rückfall – Herunterladen und Prüfen der Datei laufen vorher ohne Sperre.
- Prüfung nach dem Neustart: Frist 2 Minuten, alle 5 s: Dienst `active`, `NRestarts` unverändert, `/ready` HTTP 200 mit mindestens einer Verbindung. War der Tunnel vorher nicht verbunden bzw. ist der Port nicht eindeutig (Rückfrage bestätigt): nur „Dienst läuft 60 s ohne Neustart“. Lief der Dienst nicht: nur Programm getauscht und mit `--version` geprüft, kein Start.
- Zustand in `<drStateDir>/cloudflared-job.json` und `<drStateDir>/cloudflared-state.json` (0600 über `writeStateJSON`), Dateien in `/var/cache/pdh-updater/cloudflared/` (0700).
- Tunnel-Token und Dienstdatei werden **nie** gelesen, ausgegeben oder protokolliert. Kein `systemctl cat`, kein `systemctl show -p ExecStart`; `/proc/<pid>/cmdline` nur auf das Vorhandensein von `--no-autoupdate` prüfen und sofort verwerfen; Journal-Zeilen laufen durch `cfdRedact`.
- Fehlertexte für Anwender sind Sätze; der Wortlaut von dpkg/apt geht nur ins Protokoll des Agenten (`log.Printf`, durch `cfdRedact`), nie an die Oberfläche.
- Rechte: Anzeige = `canServerConfig`; jede Aktion = `canServerConfig` **und** `system.cloudflare` **überall** (`osEverywhere`); Abbrechen = Recht „Automatische Wartung abbrechen“ überall (`osMayAbort`). Gate-Regel je neuer Schreib-Route mit `gateEverywhere`, der Handler prüft zusätzlich. Kein neues Recht, keine Migration.
- Im Verbund (`haCluster` → cluster) nur Anzeige und der Hinweis „Im Verbund kommt das cloudflared-Update mit einer späteren Version“ (wie `osClusterMsg`); Docker: „im Docker-Betrieb nicht verfügbar“ (`dockerNotAvailMsg`).
- Oberfläche in Fiori und Fluent, hell und dunkel, 320–1366 px; Farben nur über Variablen aus `tokens.css` (`--ok`, `--warn`, `--err`, `--muted`, `--border`, `--accent`), keine festen Werte (`TestColorLiteralsRatchet`). Texte in `web/static/ui` nur über `pdhT`, keine Vorlagen-Syntax dort (`TestUIFilesNoTemplateSyntax`).
- Handbuch und Änderungsprotokoll im selben Schritt; Schreibstil für Anwender, „So geht's“-Kasten.
- **VERSION vorläufig 0.82.118** (main steht bei 0.82.117); der Steuernde vergibt die endgültige Nummer beim Merge. Keine Migration.
- 10.10.0.202 wird nie angefasst. Abnahme am Testverbund erst nach dem Merge durch den Steuernden.
- Commit-Nachrichten deutsch, ohne Attributionszeilen. Tests in Git Bash: `go vet ./...`, `go test ./cmd/update-agent ./internal/web`.
- Nichts bauen, was Teil 2/3 verbaut: `cfdState` und `cfdStartReq` bleiben um `Auto`, `Released`, `Source = srcWindow` erweiterbar; die Verbund-Entscheidung steckt allein in `cfdAvailable`.

## Review Focus

Die fünf Fälle, die der Entwurf nahelegt und die leicht ungetestet bleiben – je mit Test in der Aufgabe, die den Code besitzt:

1. **Agent startet mitten im Einspielen neu** (Einheit läuft noch bzw. ist ohne Ergebnis beendet; Neustart während „Prüfen“) → nie ein zweites dpkg daneben, Frist läuft weiter: `TestCfdResumeInstallUnitRunning`, `TestCfdResumeInstallUnitEnded`, `TestCfdResumeCheckKeepsDeadline` (Aufgabe 5), `TestCfdLoadRetakesLock` (Aufgabe 4).
2. **GitHub nicht erreichbar oder Antwort ohne `digest` bzw. ohne Block „SHA256 Checksums“** → nichts eingespielt, Satz statt Fehlerwortlaut, alte Liste bleibt sichtbar: `TestCfdChecksumRules`, `TestCfdFetchReleasesGitHubDown` (Aufgabe 2), `TestCfdFetchStepNoChecksumNothingInstalled` (Aufgabe 4).
3. **Tunnel hatte schon vorher keine Verbindung / zwei cloudflared auf dem Server (Port nicht eindeutig)** → Knopf fragt nach, geprüft wird nur „Dienst läuft 60 s“: `TestCfdProbeAmbiguousPorts` (Aufgabe 3), `TestCfdStartNeedsConfirm` (Aufgabe 4), `TestCfdCheckServiceOnly` (Aufgabe 5).
4. **dpkg-Sperre belegt oder Paket festgehalten (Weg B)** → Wiederholung bis 5 min, vor dem Einspielen `unhold`, nach Rückfall `hold`: `TestCfdDpkgLockRetry`, `TestCfdRepoHoldAfterRollback` (Aufgabe 5).
5. **Platte voll beim Herunterladen / Doppelklick auf den Knopf** → klarer Satz, kein halber Zustand; genau ein Auftrag: `TestCfdDownloadDiskFull` (Aufgabe 2), `TestCfdFetchStepNoSpace`, `TestCfdStartTwiceOnlyOne` (Aufgabe 4), `TestCloudflaredButtonsDisableWhileSending` (Aufgabe 8).

---

## Bestand, auf dem Teil 1 aufsetzt (gelesen am 07.12.2026, Stand nach Merge von main 0.82.117)

- `cmd/update-agent/main.go`: Routen in `main()` (Zeilen 139–192), Wiederaufnahme beim Start in `if mode == "systemd"` (Zeilen 126–134, `agent.loadOSJob()` Zeile 131). Nähte am `updateAgent` (Zeilen 32–84): `clock`, `sleep`, `freeSpace`, `osUnitActive`, `stateWrite`, `jobManual`.
- `cmd/update-agent/os_update.go`: Besitzer der Sperre (Zeilen 33–39), `lockAcquire`/`lockTake`/`lockTryExclusive` (120–152), `lockHolder` (169), `lockBusyMsg` (179), `lockBusyError`/`newLockBusy` (197–203), `lockShort` (207), `osExecUnit` (308: `systemd-run --wait --collect --quiet --unit=… -p StandardOutput=append:<datei> -p StandardError=inherit`, `cmd.WaitDelay`, Abbruch → `osUnitRunning`), `osReadTail`, `osUnitIsActive`, `osWaitUnit`, `osLastLines`, `osAvailable`.
- `cmd/update-agent/os_job.go`: Muster Auftrag mit Zustandsdatei (`osJobPut`, `loadOSJob` hält die Sperre nach Neustart wieder, `osReleaseAfterUnit(r, unit)` Zeile 487 gibt die Sperre erst nach Ende der Einheit frei), `osNetBusy()` (wartende Netz-Änderung), `startOSJob` (Prüfungen, `lockTryExclusive`, Abbildung der Besitzer).
- `cmd/update-agent/os_steps.go`: Schrittmaschine `osAdvance(ctx, st, persist)` – höchstens ein Schritt, vor jeder Änderung `persist()`, bei Speicherfehler keine Änderung.
- `cmd/update-agent/window.go`: `now()` (61), `writeStateJSON` (95), `windowWaitLock` (258, wartet bis 15 min auf kurze Besitzer), `waitShortLock` (269), `haCluster` (475), `refuseDocker` (496), `dockerNotAvailMsg` (35).
- `cmd/update-agent/job.go`: `srcButton` (34), `jobEnded`, `singleJobActive()` (90), `startSingleJob` bildet fremde Besitzer über `newLockBusy` ab (188–195) – ein Besitzer `lockCloudflared` landet dort im `default`.
- `cmd/update-agent/job_host.go`: `sleepFn()` (315), `freeSpaceFn()` (356); `dr.go`: `drStateDir()` (128, Umgebung `PDH_DR_STATE_DIR`), `drJSON`, `drRefuse`; `update.go`: `writeUpdateJSON` (157); `mounts.go`: `writeMountJSON`.
- Einheit des Agenten (`install-update-agent.sh:65-90`): root, `ProtectSystem=full`, `PrivateTmp=true`, `ReadWritePaths=$repo_dir /var/cache/pdh-updater /usr/local/bin /run` – `/usr/bin` nur lesbar, `/usr/local/bin`, `/var/cache/pdh-updater`, `/run` schreibbar. **Keine Änderung an der Einheit nötig.**
- Tests des Agenten: `jobTestAgent(t)` (`job_test.go:174`, setzt `PDH_DR_STATE_DIR`, `PDH_HA_ETC` ohne `node.json` = Einzelserver), `jobClock`, `jobManual`.
- `internal/web/cloudflare_tunnel.go`: `CloudflareView` (102), „Tunnel prüfen“ `cloudflaredDiagnose` (340, Ports 20241–20245), Linux-Skript `cfScriptLinux` (172: `.deb` / `.rpm` / Programmdatei, `cloudflared service install "$TOKEN"`).
- `internal/web/os_updates.go`: Muster Karte (`osUpdateViewFor`, `osEverywhere` 162, `osMayAbort` 176, `osLogLastRun` 182, `osShowTime`), Rückfrage `updateAskPut/Get/Consume` (`maint_window.go:348-375`), `agentRaw`/`agentJSON` (`nextcloud_updates.go:75,100`), `driveAgentConfigured`.
- `internal/web/server_config.go`: `canServerConfig` (141), `ServerConfigPage` (207); Routen in `handler.go` (Server-Einstellungen ab Zeile 914, Skript 918); `perm_gate.go`: `gateRules` (246), `gateEverywhere` (236), `matchGate` (575); `mirror.go`: `mirrorAllowedWrite` (42); `cloudflare_api.go`: `permCloudflare`, `canCloudflare`; `maint_lock.go`: `permMaintAbort`; `pdh_system.go`: `systemNotify`, `adminIDs`; `ms.go:886` `usersWithPerm`; `purchase_report.go:105` `appSetting`/`setAppSetting`; `record_links.go:70` `renderFragment`.
- Vorlagen: `web/templates/server_config.gohtml` Block `sc-cloudflare` (497; Karte „DNS, Proxy und Tunnel-Ziele“ 498), Reiter-Texte dort durchgehend deutsch ohne `{{t}}`; Muster Karte `widgets/os_update_card.gohtml`; Skripte am Seitenende `widgets/frame_shared.gohtml:438-446` (`ui-scripts`, gilt für beide Rahmen); Muster Statusleiste aus Karte: `web/static/ui/pdh-sync-rules.js:59-94` (`data-retro-*`, `setGlobalStatus`, `pdhStatusProgress`).
- Handbuch: `web/templates/help.gohtml` Kapitel `#server` (Kasten Tunnel Zeile 2753), `#versions` (2849), `#admin` (`system.cloudflare` Zeile 3011). Keine Skizze des Reiters vorhanden (`help_figures.gohtml` hat kein `hb-fig-*` dafür) – es kommt keine neue dazu.
- Test-Helfer Web: `mwHandler(deny...)`, `mwAgent`, `startMWAgent`, `mwReq` (`maint_window_test.go:38-80`), `fakeReply` (`ha_test.go:33`), `Handler.osAllHook` (Recht „überall“ austauschbar), `loadTestTemplates`, `renderPage`.
- `cmd/server/main.go:372` `webHandler.StartBackupSystem(…)` – dahinter wird der Wächter gestartet.

## Dateien

| Datei | Aufgabe | Verantwortung |
|---|---|---|
| `cmd/update-agent/cfd_detect.go` (+`_test`) | 1 | Versionsnamen, Vergleich, Art der Installation, Architektur, `cfdRedact`, Befehls-Naht |
| `cmd/update-agent/cfd_fake_test.go` | 1 | Attrappe `cfdFake` für Befehle und Einheiten (von allen Agent-Tests genutzt) |
| `cmd/update-agent/cfd_github.go` (+`_test`) | 2 | Veröffentlichungen, Prüfsummen, Herunterladen, Prüfen der Datei, Ablage |
| `cmd/update-agent/cfd_probe.go` (+`_test`) | 3 | Dienst, Port des Dienstes, `/ready`, `/metrics`, Journal |
| `cmd/update-agent/cfd_job.go` (+`_test`) | 4, 6 | Zustand, Auftrag anlegen, Schleife, Wiederaufnahme, Abbruch, Schritt „laden“ |
| `cmd/update-agent/cfd_steps.go` (+`_test`) | 5, 6 | Einspielen, Neustart, Prüfen, Rückfall |
| `cmd/update-agent/cfd_api.go` (+`_test`) | 7 | `GET/POST /v1/cloudflared/…` |
| `cmd/update-agent/os_update.go`, `main.go` | 4, 7 | Besitzer der Sperre; Routen, Laden beim Start |
| `internal/web/cloudflared_update.go` (+`_test`) | 8 | Karte, Routen, Rechte, Rückfrage |
| `web/templates/widgets/cloudflared_card.gohtml` | 8 | Karte |
| `web/static/ui/pdh-cfd.js` | 8 | Fortschritt und Ergebnis in der Statusleiste |
| `internal/web/cloudflared_watch.go` (+`_test`) | 9 | Server-Protokoll und Benachrichtigung |
| `help.gohtml`, `CHANGELOG.md`, `VERSION` | 10 | Handbuch, Version |

---

### Aufgabe 1: Versionen lesen und vergleichen, Art der Installation erkennen

**Files:**
- Create: `cmd/update-agent/cfd_detect.go`
- Create: `cmd/update-agent/cfd_fake_test.go`
- Test: `cmd/update-agent/cfd_detect_test.go`
- Modify: `cmd/update-agent/main.go:32-84` (Felder der Nähte im `updateAgent`)

**Interfaces:**
- Consumes: `updateAgent` (main.go), `context`.
- Produces:
  - Nähte (neue Felder am `updateAgent`): `cfdCmd func(ctx context.Context, name string, args ...string) ([]byte, error)` (nil = `exec.CommandContext`, Umgebung `LC_ALL=C`, `CombinedOutput`); `cfdUsrBin string` ("" = `/usr/bin/cloudflared`); `cfdBinDir string` ("" = `/usr/local/bin`); `cfdGoArch string` ("" = `runtime.GOARCH`).
  - Konstanten `cfdArtPackage = "paket"`, `cfdArtRepo = "paketquelle"`, `cfdArtBinary = "programm"`, `cfdArtRPM = "rpm"`, `cfdArtMissing = "fehlt"`, `cfdArtNoApt = "ohne-apt"`.
  - `func cfdValidVersion(v string) bool`
  - `func cfdVersionIn(out string) string` – erste Fundstelle im Versionsmuster, "" = keine
  - `func cfdLessNumeric(x, y string) bool` – Vergleich als Zahlen (nur gültige Namen)
  - `func (a *updateAgent) cfdExec(ctx context.Context, name string, args ...string) ([]byte, error)`
  - `func (a *updateAgent) cfdLess(ctx context.Context, x, y string) bool` – `dpkg --compare-versions x lt y`; ist dpkg nicht da (Art `programm`), `cfdLessNumeric`
  - `type cfdInstall struct { Art, ArtText, Version, PkgVersion, Binary, Arch, Asset, Err string }` – `Asset` = Dateiname bei GitHub (`cloudflared-linux-amd64.deb` bzw. `cloudflared-linux-amd64`), `Arch` = Architektur für Namen im Zwischenspeicher, `Err` = Satz, wenn die Version nicht lesbar ist
  - `func (a *updateAgent) cfdDetect(ctx context.Context) cfdInstall`
  - `func cfdPolicyRepo(out string) (repo bool)` – Ausgabe von `apt-cache policy cloudflared`
  - `func cfdDebAssetArch(debArch string) (string, bool)`; `func cfdGoAssetArch(goarch string) (string, bool)`
  - `func cfdRedact(s string) string`
  - Testattrappe `type cfdFake struct` mit `out map[string]string`, `err map[string]error`, `calls []string`, `on map[string]func()`, Methoden `run(ctx, name string, args ...string) ([]byte, error)` und `unit(ctx, unit string, argv []string) ([]byte, error)` (Schlüssel = `name + " " + strings.Join(args, " ")`; für Einheiten `"unit " + strings.Join(argv, " ")`).

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdVersionNames(t *testing.T) {
	for v, ok := range map[string]bool{"2026.12.0": true, "2026.1.10": true, "2026.13.0": false, "2026.0.1": false,
		"1999.1.1": false, "2026.12.0-1": false, " 2026.12.0": false, "2026.12.1000": false} {
		if cfdValidVersion(v) != ok {
			t.Errorf("%q: %v", v, !ok)
		}
	}
	if got := cfdVersionIn("cloudflared version 2026.12.0 (built 2026-12-03-14:52 UTC)"); got != "2026.12.0" {
		t.Errorf("Version aus --version: %q", got)
	}
	if !cfdLessNumeric("2026.9.2", "2026.10.0") || cfdLessNumeric("2026.10.0", "2026.9.2") || cfdLessNumeric("2026.10.0", "2026.10.0") {
		t.Error("Vergleich nicht als Zahlen")
	}
}

func TestCfdPolicyRepo(t *testing.T) {
	repo := "cloudflared:\n  Installed: 2026.12.0\n  Candidate: 2026.12.0\n  Version table:\n *** 2026.12.0 500\n        500 https://pkg.cloudflare.com/cloudflared any/main amd64 Packages\n        100 /var/lib/dpkg/status\n"
	local := "cloudflared:\n  Installed: 2026.10.6\n  Candidate: 2026.10.6\n  Version table:\n *** 2026.10.6 100\n        100 /var/lib/dpkg/status\n"
	if !cfdPolicyRepo(repo) || cfdPolicyRepo(local) {
		t.Error("Paketquelle falsch erkannt")
	}
}

func TestCfdDetectArts(t *testing.T) {
	// je Fall: Attrappe der Befehle, erwartete Art, Version, Asset
	// paket:        dpkg-query → "install ok installed\t2026.10.6", apt-cache policy ohne Quelle, /usr/bin/cloudflared --version → 2026.10.6, dpkg --print-architecture → amd64
	//               → Art "paket", Version "2026.10.6", Asset "cloudflared-linux-amd64.deb", Arch "amd64"
	// paketquelle:  wie oben, policy mit pkg.cloudflare.com, dpkg-query "2026.12.0-1" → Art "paketquelle", PkgVersion "2026.12.0-1", Version "2026.12.0"
	// ohne apt:     dpkg-query ok, apt-cache meldet Fehler → Art "ohne-apt"
	// rpm:          dpkg-query Fehler, rpm -q cloudflared ok → Art "rpm"
	// programm:     dpkg-query/rpm Fehler, Datei <cfdBinDir>/cloudflared (echte Datei in t.TempDir()), --version 2026.9.1, cfdGoArch "arm" → Art "programm", Asset "cloudflared-linux-arm"
	// fehlt:        nichts → Art "fehlt", ArtText "cloudflared ist nicht installiert – Einrichtung siehe Anleitung unten"
	// --version scheitert (Art paket): Version "", Err "Das Programm cloudflared startet nicht – Version nicht lesbar"
}

func TestCfdDebAndGoArch(t *testing.T) {
	// cfdDebAssetArch: amd64→amd64, arm64→arm64, armhf→armhf, i386→386, s390x→false
	// cfdGoAssetArch:  amd64, arm64, arm, 386; riscv64→false
}

func TestCfdRedact(t *testing.T) {
	in := "Settings: map[token:eyJhIjoiYWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoifQ no-autoupdate:true] --token eyJhIjoiMTIzNDU2Nzg5MDEyMzQ1Njc4OTAifQ"
	out := cfdRedact(in)
	if strings.Contains(out, "eyJ") || !strings.Contains(out, "no-autoupdate:true") {
		t.Errorf("Token nicht geschwärzt: %q", out)
	}
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(VersionNames|PolicyRepo|DetectArts|DebAndGoArch|Redact)' -count=1` → FAIL (undefiniert).
- [ ] **Schritt 3: Bauen** in `cfd_detect.go`. Erkennung in dieser Reihenfolge: `dpkg-query -W -f=${Status}\t${Version} cloudflared` („install ok installed“ → Paket; dann `apt-cache policy cloudflared`: Fehler → `ohne-apt`, sonst `cfdPolicyRepo`), sonst `rpm -q cloudflared`, sonst `os.Lstat(<cfdBinDir>/cloudflared)` echte Datei (kein Verweis) → `programm`, sonst `fehlt`. Programm für `--version`: bei Paket `cfdUsrBin`, bei `programm` die Datei. `cfdPolicyRepo`: unter „Version table:“ jede Quellzeile (`^\s+\d+ (\S+)`) zählt, die nicht `/var/lib/dpkg/status` ist. `cfdRedact`: `eyJ[A-Za-z0-9_-]{16,}` und `(?i)(token[=: ]+)\S+` → `***`. Architektur bei Paket aus `dpkg --print-architecture`, bei `programm` aus `cfdGoArch`.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS; dazu `go vet ./cmd/update-agent`.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_detect.go cmd/update-agent/cfd_detect_test.go cmd/update-agent/cfd_fake_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Version und Art der Installation erkennen (Agent)"
```

---

### Aufgabe 2: GitHub abfragen, Datei laden und prüfen

**Files:**
- Create: `cmd/update-agent/cfd_github.go`
- Test: `cmd/update-agent/cfd_github_test.go`
- Modify: `cmd/update-agent/main.go` (Felder der Nähte)

**Interfaces:**
- Consumes: `cfdValidVersion`, `cfdExec`, `cfdInstall.Asset/Arch` (Aufgabe 1), `freeSpaceFn()`.
- Produces:
  - Nähte: `cfdAPIBase string` ("" = `https://api.github.com/repos/cloudflare/cloudflared`), `cfdDLBase string` ("" = `https://github.com/cloudflare/cloudflared/releases/download`), `cfdHTTP *http.Client` (nil = eigener Client, Abfrage 20 s, Herunterladen 10 min), `cfdAllowHost func(host string) bool` (nil = nur `github.com`, `objects.githubusercontent.com`, `release-assets.githubusercontent.com`, nur https), `cfdCacheDir string` ("" = `/var/cache/pdh-updater/cloudflared`).
  - `type cfdAsset struct { Name string; Size int64; Digest string; BodySum string }` (`Digest`/`BodySum` = SHA-256 hex, "" = fehlt)
  - `type cfdRelease struct { Version string; Published time.Time; Assets []cfdAsset }`; `func (r cfdRelease) asset(name string) (cfdAsset, bool)`
  - `func cfdParseReleases(body []byte) []cfdRelease` – Liste oder Einzelobjekt, gefiltert, neueste zuerst
  - `func cfdWithAsset(rels []cfdRelease, name string) []cfdRelease`
  - `func cfdParseChecksums(text string) map[string]string`
  - `func (a *updateAgent) cfdFetchReleases(ctx context.Context) ([]cfdRelease, error)`
  - `func (a *updateAgent) cfdFetchRelease(ctx context.Context, version string) (cfdRelease, error)` – `/releases/tags/<version>`
  - `type cfdFile struct { Version, Path, SHA256 string; Emergency bool }`; `func (f cfdFile) ok() bool` (Datei da und Hash gleich)
  - `func cfdCacheName(version, arch, kind string) string` – `cloudflared-<version>-<arch>.<kind>`, kind `deb|bin|notfall`; `var cfdCacheNameRe`
  - `func (a *updateAgent) cfdCache() string` (legt 0700 an)
  - `func (a *updateAgent) cfdDownload(ctx context.Context, rel cfdRelease, asset, arch, kind string) (cfdFile, error)`
  - `func (a *updateAgent) cfdVerifyDeb(ctx context.Context, f cfdFile, debArch string) error` – `dpkg-deb -f <Pfad> Package Version Architecture`
  - `func (a *updateAgent) cfdVerifyBinary(ctx context.Context, f cfdFile) error` – `<Pfad> --version` = `f.Version`
  - `func (a *updateAgent) cfdCacheKeep(keep ...cfdFile)` – löscht alle übrigen Dateien nach `cfdCacheNameRe` und `*.part`
  - Fehler (Sätze): `errCfdGitHub` „GitHub ist nicht erreichbar – bitte später erneut prüfen“, `errCfdNoChecksum` „Für diese Version fehlen die Prüfsummen – nichts eingespielt“, `errCfdChecksum` „Die Prüfsumme der Datei stimmt nicht – nichts eingespielt“, `errCfdPackage` „Die Datei ist nicht das erwartete cloudflared-Paket – nichts eingespielt“, `errCfdSpace` „Zu wenig freier Platz in /var/cache/pdh-updater – nichts eingespielt“, `errCfdNoAsset` „Für diese Version gibt es keine Datei für diesen Server“.

- [ ] **Schritt 1: Tests schreiben** (GitHub als `httptest.Server`, `cfdAllowHost` lässt `127.0.0.1` zu)

```go
func TestCfdParseReleasesFilters(t *testing.T) {
	// Eingabe: 2026.12.0 (gültig, mit cloudflared-linux-amd64.deb, digest "sha256:<hex>", Text mit „SHA256 Checksums“),
	// 2026.12.1 draft, 2026.12.2 prerelease, "v2026.11.0" ungültiger Name, 2026.11.2 ohne amd64-Datei
	rels := cfdWithAsset(cfdParseReleases(body), "cloudflared-linux-amd64.deb")
	// erwartet: genau ["2026.12.0"], Published 2026-12-03, Digest und BodySum der Datei gesetzt
}

func TestCfdChecksumRules(t *testing.T) {
	// je Fall Datei mit Inhalt "deb-inhalt", sha = SHA-256 davon:
	// digest=sha, Block=sha → ok;  digest=sha, Block fehlt → ok;  digest fehlt, Block=sha → ok
	// digest=sha, Block=anders → errCfdChecksum;  beide fehlen → errCfdNoChecksum;  digest=anders → errCfdChecksum
	// in den Fehlerfällen liegt keine Datei und kein *.part im Zwischenspeicher
}

func TestCfdDownloadOnlyFromGitHubPath(t *testing.T) {
	// cfdDownload holt genau <cfdDLBase>/2026.12.0/cloudflared-linux-amd64.deb;
	// Weiterleitung auf einen nicht erlaubten Host → Fehler, keine Datei
	// Antwort größer als 100 MB (Content-Length bzw. gestreamt) → Fehler, keine Datei
}

func TestCfdDownloadDiskFull(t *testing.T) {
	// freeSpace meldet 10 MB, Datei 30 MB → errCfdSpace, Server nie gefragt
}

func TestCfdFetchReleasesGitHubDown(t *testing.T) {
	// Server antwortet 503 bzw. ist zu → errors.Is(err, errCfdGitHub); Fehlertext enthält keinen Wortlaut der Antwort
}

func TestCfdVerifyDeb(t *testing.T) {
	// dpkg-deb -f liefert "Package: cloudflared\nVersion: 2026.12.0\nArchitecture: amd64\n" → nil
	// Package "cloudflared-fips" / Version 2026.11.2 / Architecture arm64 → errCfdPackage
}

func TestCfdCacheKeep(t *testing.T) {
	// drei Dateien nach Muster + "fremd.txt" + "x.part": cfdCacheKeep(a, b) lässt a, b und fremd.txt
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(ParseReleases|Checksum|Download|FetchReleases|VerifyDeb|CacheKeep)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** in `cfd_github.go`. `cfdParseChecksums`: Zeilen `^\s*([A-Za-z0-9._-]+):\s*([0-9a-f]{64})\s*$` im Text (`body`) der Veröffentlichung. Herunterladen: Platz vorher (`freeSpaceFn()(cfdCache())` ≥ 2 × Größe + 50 MB), in `<name>.part` schreiben, Hash beim Schreiben rechnen, Regeln oben, erst dann `os.Rename` auf `cfdCacheName`; Schreibfehler (auch volle Platte) → `errCfdSpace` bzw. „Herunterladen fehlgeschlagen – bitte später erneut“, `.part` weg. `CheckRedirect` lehnt Hosts außerhalb `cfdAllowHost` ab. Kein Wortlaut von GitHub in Fehlern; Einzelheiten nur `log.Printf`.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_github.go cmd/update-agent/cfd_github_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Veröffentlichungen von GitHub, Prüfsummen und Herunterladen (Agent)"
```

---

### Aufgabe 3: Dienst, Port des Dienstes, Tunnel-Stand und laufende Version

**Files:**
- Create: `cmd/update-agent/cfd_probe.go`
- Test: `cmd/update-agent/cfd_probe_test.go`
- Modify: `cmd/update-agent/main.go` (Felder der Nähte)

**Interfaces:**
- Consumes: `cfdExec`, `cfdVersionIn`, `cfdRedact` (Aufgabe 1).
- Produces:
  - Nähte: `cfdPorts []int` (nil = 20241–20245), `cfdHost string` ("" = `127.0.0.1`), `cfdPortsOf func(pid int) ([]int, error)` (nil = über `/proc`), `cfdProcRoot string` ("" = `/proc`).
  - `type cfdService struct { Loaded, Active, Activating, Failed, Enabled bool; MainPID, NRestarts int }`
  - `func cfdParseShow(out string) cfdService` – Ausgabe von `systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared`
  - `func (a *updateAgent) cfdServiceState(ctx context.Context) (cfdService, error)`
  - `type cfdTunnel struct { Known, Ambiguous, Ready bool; Port, Connections int; Running string; NoAutoupdate *bool }` – `Running` = laufende Version aus `build_info`; `NoAutoupdate` nil = unbekannt
  - `func cfdParseProcNetTCP(r io.Reader) map[uint64]int` – Inode → Port, nur Zustand `0A` (LISTEN)
  - `func cfdSocketInodes(links []string) []uint64` – aus `socket:[123]`
  - `func cfdParseBuildInfo(metrics string) string`
  - `func (a *updateAgent) cfdProbeTunnel(ctx context.Context, svc cfdService) cfdTunnel`
  - `func (a *updateAgent) cfdExePath(pid int) string` – Ziel von `/proc/<pid>/exe` ohne „ (deleted)“
  - `func (a *updateAgent) cfdHasNoAutoupdate(pid int) (known, set bool)` – liest `/proc/<pid>/cmdline`, prüft nur das Vorhandensein von `--no-autoupdate`, hält nichts davon fest
  - `func (a *updateAgent) cfdJournalTail(ctx context.Context, n int) string` – `journalctl -u cloudflared -n <n> --no-pager -o cat`, durch `cfdRedact`, höchstens 2 KB

- [ ] **Schritt 1: Tests schreiben** (Tunnel als `httptest.Server` je Port; `cfdPorts` = deren Ports; `cfdPortsOf` als Attrappe)

```go
func TestCfdParseShow(t *testing.T) {
	s := cfdParseShow("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=812\nNRestarts=2\n")
	if !s.Loaded || !s.Active || !s.Enabled || s.MainPID != 812 || s.NRestarts != 2 { t.Errorf("%+v", s) }
	if cfdParseShow("LoadState=not-found\nActiveState=inactive\nMainPID=0\n").Loaded { t.Error("nicht vorhandener Dienst gilt als geladen") }
}

func TestCfdParseProcNet(t *testing.T) {
	// /proc/net/tcp mit 0100007F:4F11 (20241) LISTEN inode 5555, 0100007F:4F12 ESTABLISHED inode 6666
	// → map{5555: 20241}; cfdSocketInodes([]string{"socket:[5555]", "pipe:[1]", "/dev/null"}) → [5555]
}

func TestCfdBuildInfo(t *testing.T) {
	m := "# HELP build_info\nbuild_info{goversion=\"go1.24\",revision=\"abc\",type=\"\",version=\"2026.11.2\"} 1\n"
	if cfdParseBuildInfo(m) != "2026.11.2" { t.Error("laufende Version nicht gelesen") }
}

func TestCfdProbeUsesPortOfService(t *testing.T) {
	// zwei Tunnel antworten (Ports p1, p2); cfdPortsOf(812) → [p2] → Port p2, Connections von p2, Ambiguous false
}

func TestCfdProbeAmbiguousPorts(t *testing.T) {
	// zwei Tunnel antworten, cfdPortsOf liefert Fehler (oder Port außerhalb) → Ambiguous true, Ready false, Known false
	// genau einer antwortet → dieser, Ambiguous false
}

func TestCfdProbeReadyStates(t *testing.T) {
	// /ready 200 {"readyConnections":4} → Ready, 4;  /ready 503 {"readyConnections":0} → Known, nicht Ready
	// /metrics mit build_info 2026.11.2 → Running "2026.11.2"
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(ParseShow|ParseProcNet|BuildInfo|Probe)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** in `cfd_probe.go`. Port: läuft der Dienst (`MainPID > 0`) und liefert `cfdPortsOf` genau einen Port aus `cfdPorts`, gilt dieser; sonst alle `cfdPorts` fragen (800 ms je Port) – antwortet genau einer, gilt er, mehrere → `Ambiguous`. Standard für `cfdPortsOf`: Inodes aus den Verweisen in `<procRoot>/<pid>/fd`, Abgleich mit `<procRoot>/<pid>/net/tcp` und `tcp6`. Diese Verbindung über das Dateisystem ist nicht unter Windows testbar – geprüft sind die beiden reinen Parser.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_probe.go cmd/update-agent/cfd_probe_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Dienst, Port des Dienstes, Tunnel-Stand und laufende Version lesen (Agent)"
```

---

### Aufgabe 4: Zustand, Sperre, Auftrag anlegen, Schleife, Wiederaufnahme, Schritt „laden“

**Files:**
- Create: `cmd/update-agent/cfd_job.go`
- Test: `cmd/update-agent/cfd_job_test.go`
- Modify: `cmd/update-agent/os_update.go:33-39` (Besitzer), `:179-193` (`lockBusyMsg`), `:207-209` (`lockShort`)
- Modify: `cmd/update-agent/main.go` (Feld `cfd cfdRuntime`)

**Interfaces:**
- Consumes: Aufgaben 1–3; `lockTryExclusive`, `lockHolder`, `newLockBusy`, `waitShortLock`, `singleJobActive`, `osNetBusy`, `haCluster`, `writeState`, `now`, `jobManual`, `osUnitIsActive`, `osReleaseAfterUnit`.
- Produces:
  - `const lockCloudflared = "cloudflared-Update"`; `lockBusyMsg(lockCloudflared)` = „Ein cloudflared-Update läuft – bitte danach erneut versuchen“; `lockShort(lockCloudflared) == true`.
  - Arten: `cfdKindUpdate = "update"`, `cfdKindRollback = "zurueck"`, `cfdKindRestart = "neustart"`.
  - Schritte: `cfdStepFetch = "laden"`, `cfdStepInstall = "einspielen"`, `cfdStepRestart = "neustart"`, `cfdStepCheck = "pruefen"`, `cfdStepRbInstall = "rueck-einspielen"`, `cfdStepRbRestart = "rueck-neustart"`, `cfdStepRbCheck = "rueck-pruefen"`; `func cfdLockedStep(step string) bool` (alle außer `laden`).
  - Ergebnisse: `cfdOutOK = "ok"`, `cfdOutBack = "zurueck"` (Rückfall gelungen), `cfdOutBroken = "gestoert"` (Rückfall gescheitert), `cfdOutFailed = "fehlgeschlagen"` (vor dem Einspielen, nichts geändert), `cfdOutAborted = "abgebrochen"`.
  - `type cfdJob struct` mit JSON-Feldern `id, kind, source, by, art, arch, from, to, file (cfdFile), fallback (cfdFile), was_running, service_only, conns_before, n_restarts, step, step_at, poll_at, unit, lock_since, reason, aborted_by, outcome, result, journal, started_at, ended_at, seq`; `func (j cfdJob) open() bool` (= `ID != "" && Outcome == ""`).
  - `type cfdFailed struct { Version, Reason string; At time.Time }` (JSON `version, reason, at`)
  - `type cfdLastRun struct { ID, Kind, From, To, Outcome, Message, Journal string; At time.Time; OK bool }`
  - `type cfdState struct { Releases []cfdRelease; CheckedAt time.Time; CheckErr string; Current, Previous cfdFile; Failed []cfdFailed; Held bool; LastRun *cfdLastRun }` (JSON snake_case; Teil 2 ergänzt Felder, nie umbenennen)
  - `type cfdRuntime struct { mu sync.Mutex; job cfdJob; state cfdState; saveMu sync.Mutex; looping bool; release func() }`
  - `func cfdJobFile() string`, `func cfdStateFile() string` (`drStateDir()` + `cloudflared-job.json` / `cloudflared-state.json`)
  - `func (a *updateAgent) cfdLoad()` – Zustand und offenen Auftrag laden; Auftrag in gesperrtem Schritt nimmt `lockTryExclusive(lockCloudflared)` wieder; beendeter Auftrag mit laufender Einheit hält die Sperre bis zu deren Ende; dann `cfdKick()`
  - `func (a *updateAgent) cfdPut(j cfdJob) error` (übernimmt inzwischen gesetztes `AbortedBy`, zählt `Seq`)
  - `func (a *updateAgent) cfdStateUpdate(fn func(*cfdState))`, `func (a *updateAgent) cfdSnapshot() (cfdJob, cfdState)`
  - `func (a *updateAgent) cfdAvailable(ctx context.Context) (ok bool, reason string, cluster bool)` – Docker → `dockerNotAvailMsg`; `haCluster` Fehler → „pdh-ha nicht erreichbar …“; Verbund → `cfdClusterMsg = "Im Verbund kommt das cloudflared-Update mit einer späteren Version"`
  - `type cfdStartReq struct { Kind, Version, By, Source string; Force bool }` (JSON `kind, version, by, source, force`)
  - `type cfdNeedConfirm struct { Reason string }` (`Error()` = Reason) – Antwort 409 „Rückfrage nötig“
  - `func (a *updateAgent) startCfdJob(ctx context.Context, req cfdStartReq) (cfdJob, error)`
  - `func (a *updateAgent) abortCfdJob(by string) error`
  - `func (a *updateAgent) cfdKick()` (eigene Schleife, Takt `cfdPoll = 3 * time.Second`; mit `jobManual` aus)
  - `func (a *updateAgent) cfdStep(ctx context.Context) bool` – ein Schritt; `laden` hier, die übrigen ruft es über `cfdAdvance` (Aufgabe 5) auf
  - `func (a *updateAgent) cfdFinish(j *cfdJob, outcome, msg string)` – setzt `Outcome/Result/EndedAt`, schreibt `LastRun`, gibt die Sperre frei (`a.osReleaseAfterUnit(release, j.Unit)`)
  - `func (a *updateAgent) cfdMarkFailed(version, reason string)`

- [ ] **Schritt 1: Tests schreiben** (Agent aus `jobTestAgent(t)`, `jobManual = true`, Attrappe `cfdFake`, GitHub als `httptest.Server`; Schritte von Hand mit `a.cfdStep(ctx)`)

```go
func TestCfdLockOwnerShort(t *testing.T) {
	if !lockShort(lockCloudflared) { t.Error("cloudflared-Update muss ein kurzer Besitzer sein") }
	if !strings.Contains(lockBusyMsg(lockCloudflared), "cloudflared") { t.Error("Meldung nennt den Besitzer nicht") }
	// startOSJob und startSingleJob bei gehaltener Sperre lockCloudflared → lockBusyError{Owner: lockCloudflared}
}

func TestCfdStartRefusals(t *testing.T) {
	// mode "docker" → dockerNotAvailMsg;  node.json + pdh-ha meldet Verbund → cfdClusterMsg
	// Art rpm / fehlt / ohne-apt → ArtText;  offener Betriebssystem-Auftrag → „Ein Update läuft – bitte danach erneut versuchen“
	// wartende Netz-Änderung (osNetBusy) → osNetPendingMsg;  Version ungültig / gleich installiert / älter → je ein Satz
	// keine Datei angelegt, kein Auftrag offen
}

func TestCfdStartNeedsConfirm(t *testing.T) {
	// Tunnel vorher Known, nicht Ready → cfdNeedConfirm „Der Tunnel hat jetzt keine Verbindung. Trotzdem aktualisieren? Geprüft wird dann nur, ob der Dienst läuft.“
	// Ambiguous → cfdNeedConfirm „Tunnel-Stand nicht eindeutig …“;  Version in Failed → cfdNeedConfirm „… ist schon einmal gescheitert …“
	// dieselben Fälle mit Force → Auftrag offen, ServiceOnly == true (bzw. false beim gescheiterten Fall mit verbundenem Tunnel)
	// Dienst gestoppt → kein Confirm, WasRunning == false
}

func TestCfdStartTwiceOnlyOne(t *testing.T) {
	// 20 parallele startCfdJob → genau einer ohne Fehler, die übrigen „Ein cloudflared-Auftrag läuft bereits“
}

func TestCfdFetchStepDownloadsTargetAndFallback(t *testing.T) {
	// installiert 2026.11.2, Ziel 2026.12.0: Schritt „laden“ holt beide .deb, prüft beide (dpkg-deb -f), Step → einspielen,
	// Sperre gehört danach lockCloudflared; vorher (während „laden“) ist sie frei
}

func TestCfdFetchStepEmergencyFallback(t *testing.T) {
	// GitHub kennt 2026.11.2 nicht mehr (404 auf tags/2026.11.2) → Notfall-Kopie von cfdUsrBin nach <cache>/cloudflared-2026.11.2-amd64.notfall,
	// Fallback.Emergency == true; schlägt auch das fehl (Datei fehlt) → Outcome fehlgeschlagen „Kein Rückweg – nichts eingespielt“
}

func TestCfdFetchStepNoChecksumNothingInstalled(t *testing.T) {
	// Ziel ohne digest und ohne Block → Outcome fehlgeschlagen, Result = errCfdNoChecksum.Error(), keine Einheit gestartet,
	// Version NICHT in Failed (die Datei ist nicht gescheitert, nur nicht prüfbar)
}

func TestCfdFetchStepNoSpace(t *testing.T) {
	// freeSpace zu klein → Outcome fehlgeschlagen errCfdSpace, keine Einheit, Sperre frei
}

func TestCfdAbortOnlyBeforeInstall(t *testing.T) {
	// abortCfdJob im Schritt „laden“ → nächster Schritt endet mit Outcome abgebrochen „Abgebrochen von …“
	// im Schritt „einspielen“ → Fehler „Das Einspielen läuft bereits – Abbruch nicht mehr möglich“
}

func TestCfdLoadRetakesLock(t *testing.T) {
	// cloudflared-job.json mit Step „pruefen“ schreiben, neuen Agenten (gleicher PDH_DR_STATE_DIR) mit cfdLoad starten
	// → lockHolder() == lockCloudflared, Auftrag offen; mit Step „laden“ → Sperre frei
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(LockOwner|Start|Fetch|Abort|Load)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen.** `startCfdJob` prüft unter `a.cfd.mu` (Doppelklick): `cfdAvailable`, kein offener cfd-Auftrag, kein `singleJobActive()`, `a.status.Running` aus, `osNetBusy()` aus, `lockHolder()` leer (sonst `newLockBusy`), `cfdDetect` mit Art `paket|paketquelle|programm` und lesbarer Version, Tunnel-Stand mit `cfdServiceState` + `cfdProbeTunnel` (`ConnsBefore`, -1 = unklar). Für `update` (in dieser Aufgabe) muss `Version` gültig und `cfdLess(installiert, Version)` sein. Der Auftrag beginnt mit Step `laden`, `ID = "cfd-" + now.UTC().Format("20060102T150405Z")`. Schritt `laden` (ohne Sperre): Ziel aus `state.Releases` bzw. `cfdFetchRelease`, `cfdDownload` + `cfdVerifyDeb`/`cfdVerifyBinary`; Rückweg = `state.Current`, wenn dessen Version = installiert und `ok()`, sonst `cfdFetchRelease(installiert)` + Herunterladen, sonst Notfall-Kopie (`cfdUsrBin` bzw. Programmdatei → `notfall`, geprüft mit `cfdVerifyBinary`). Danach Sperre mit `waitShortLock(ctx, 6, 10*time.Second, …)` und `lockTryExclusive(lockCloudflared)`; belegt → `cfdFinish(fehlgeschlagen, lockBusyMsg(owner))`. Vor dem Wechsel auf `einspielen` `cfdPut` – scheitert das Speichern, nichts einspielen.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS; außerdem `go test ./cmd/update-agent -count=1` (bestehende Sperr-Tests unverändert grün).
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_job.go cmd/update-agent/cfd_job_test.go cmd/update-agent/os_update.go cmd/update-agent/main.go
git commit -m "cloudflared: Auftrag, Zustand, gemeinsame Sperre und Laden der Dateien (Agent)"
```

---

### Aufgabe 5: Einspielen, Neustart, Prüfung und Rückfall (Paket, Weg B)

**Files:**
- Create: `cmd/update-agent/cfd_steps.go`
- Test: `cmd/update-agent/cfd_steps_test.go`
- Modify: `cmd/update-agent/main.go` (Felder `cfdUnit`, `cfdOutDir`)

**Interfaces:**
- Consumes: Aufgaben 1–4; `osUnitIsActive`, `osReadTail`, `osLastLines`.
- Produces:
  - Nähte: `cfdUnit func(ctx context.Context, unit string, argv []string) ([]byte, error)` (nil = `systemd-run --wait --collect --quiet --unit=<unit> -p StandardOutput=append:<cfdOutDir>/<unit>.out -p StandardError=inherit <argv…>`, Aufbau wie `osExecUnit`), `cfdOutDir string` ("" = `/run/pdh-cfd`).
  - `func (a *updateAgent) cfdNewUnit(what string) string` – `pdh-cfd-<what>-<unix>-<n>`
  - `func (a *updateAgent) cfdExecUnit(ctx context.Context, unit string, argv []string) ([]byte, error)` – Frist `cfdInstallTimeout = 10 * time.Minute`; Abbruch bei laufender Einheit → `*osUnitRunning`
  - `const cfdDebScript` – fester Text:
    ```sh
    set -e
    if [ "$2" = 1 ] && command -v apt-mark >/dev/null 2>&1; then apt-mark unhold cloudflared >/dev/null; fi
    dpkg -i "$1"
    if [ "$3" = 1 ]; then apt-mark hold cloudflared >/dev/null; fi
    ```
  - `func cfdDebArgv(file string, unhold, hold bool) []string` → `["/bin/sh", "-c", cfdDebScript, "pdh-cfd", file, "1"|"0", "1"|"0"]`; nimmt nur Pfade in `cfdCache()` nach `cfdCacheNameRe`, sonst `nil`
  - `func cfdEmergencyArgv(src, dst string) []string` → `["install", "-m", "0755", src, dst]`
  - `func cfdDpkgLocked(out string) bool` – „Could not get lock“, „dpkg frontend lock“, „locked by another process“, „lock-frontend“
  - `func (a *updateAgent) cfdAdvance(ctx context.Context, j *cfdJob, persist func() error) (done bool)` – höchstens ein Schritt
  - `func (a *updateAgent) cfdInstallFile(ctx context.Context, j *cfdJob, f cfdFile, hold bool) (pending bool, err error)` – Weg je Art; `pending` = Einheit läuft noch bzw. dpkg-Sperre, Schritt bleibt
  - Konstanten `cfdCheckWait = 2 * time.Minute`, `cfdCheckEvery = 5 * time.Second`, `cfdServiceOnlyWait = 60 * time.Second`, `cfdLockRetry = 10 * time.Second`, `cfdLockMax = 5 * time.Minute`

Ablauf (`cfdAdvance`):
- `einspielen`: Hash von `j.File` erneut prüfen; läuft `j.Unit` noch → warten (höchstens `cfdInstallTimeout` + 5 min ab `StepAt`, dann `cfdFinish(gestoert, „Einspielen dauert zu lange – bitte an der Konsole prüfen“)`, Sperre bis zum Ende der Einheit); ist `j.Unit` gesetzt und beendet → `cfdDetect`: Version = Ziel → weiter zu `neustart`, sonst neuer Versuch wie frisch. Frisch: `Unit = cfdNewUnit("einspielen")`, `persist()` (Fehler → nichts tun, `cfdFinish(fehlgeschlagen, osNotSavedMsg …)`), `cfdExecUnit(cfdDebArgv(j.File.Path, true, false))`. Ausgabe nach `cfdDpkgLocked` → `LockSince` setzen bzw. ab `cfdLockMax` `cfdFinish(fehlgeschlagen, „Paketverwaltung belegt – später erneut“)`, sonst `PollAt = now + cfdLockRetry`. Anderer Fehler → Ausgabe ins Protokoll, `Reason = „Einspielen fehlgeschlagen“`, Step `rueck-einspielen`. Erfolg: `cloudflared --version` = Ziel, sonst `Reason = „Das Programm meldet nach dem Einspielen eine andere Version“`, Rückfall. Bei Erfolg `state.Held = false`.
- `neustart`: `!WasRunning` → Prüfung nur `--version`, Ende `ok` mit „cloudflared A → B, der Dienst war aus und bleibt aus“. Sonst `persist()`, `systemctl try-restart cloudflared` (Frist 60 s), danach `NRestarts` lesen, `StepAt = now`, Step `pruefen`.
- `pruefen` (alle `cfdCheckEvery`): Dienst `Failed` oder `NRestarts` gestiegen → sofort Rückfall mit Grund „Der Dienst ist nach dem Neustart abgestürzt“. `ServiceOnly`: aktiv seit `StepAt` ≥ 60 s → `ok` „…, Dienst läuft (Verbindung nicht geprüft)“. Sonst `Ready && Connections ≥ 1 && !Ambiguous` → `ok` „cloudflared 2026.11.2 → 2026.12.0, Tunnel verbunden (4 Verbindungen)“. Frist `cfdCheckWait` → `Reason = „Tunnel ohne Verbindung nach 2 min“`, `Journal = cfdJournalTail(ctx, 15)`, Rückfall.
- Erfolg (`ok`): `state.Previous = Rückweg`, `state.Current = Datei des Ziels`, ältere `Failed`-Einträge mit Version ≤ Ziel entfernen, `cfdCacheKeep(Current, Previous)`.
- `rueck-einspielen`: wie `einspielen` mit `j.Fallback`, `hold = (j.Art == cfdArtRepo)`; Notfall-Datei bei Paket über `cfdEmergencyArgv(<notfall>, cfdUsrBin)` in einer Einheit. Danach `--version` = Rückweg-Version, sonst `gestoert`. `hold` gesetzt → `state.Held = true`.
- `rueck-neustart`/`rueck-pruefen`: wie oben; Erfolg → `cfdFinish(zurueck, „<Ziel> gescheitert: <Grund> – zurück auf <vorige>“)` und `cfdMarkFailed(Ziel, Grund)`; Misserfolg → `cfdFinish(gestoert, „Tunnel gestört: Rückfall auf <vorige> gescheitert – bitte an der Konsole prüfen“)` und `cfdMarkFailed(Ziel, Grund)`, Protokoll `log.Printf("cloudflared: ALARM: …")`.

- [ ] **Schritt 1: Tests schreiben** (Einheiten über `cfdFake.unit`; `cfdFake.on["unit …"]` ändert die gemeldete Version)

```go
func TestCfdUpdateSuccess(t *testing.T) {
	// Paket 2026.11.2 → 2026.12.0, Tunnel nach dem Neustart 4 Verbindungen
	// Aufrufe in Reihenfolge: unit /bin/sh -c <cfdDebScript> pdh-cfd <cache>/cloudflared-2026.12.0-amd64.deb 1 0,
	// systemctl try-restart cloudflared – nie „systemctl restart“, „systemctl start“ oder „enable“
	// Outcome ok, Result "cloudflared 2026.11.2 → 2026.12.0, Tunnel verbunden (4 Verbindungen)",
	// state.Current.Version 2026.12.0, state.Previous.Version 2026.11.2, Sperre frei
}

func TestCfdServiceStoppedNotStarted(t *testing.T) {
	// WasRunning false: kein try-restart-Aufruf, Outcome ok, Result enthält „bleibt aus“
}

func TestCfdNoConnectionRollsBack(t *testing.T) {
	// nach Neustart /ready 503 bis zur Frist (Uhr +2 min) → rueck-einspielen mit .deb 2026.11.2 → Tunnel ok
	// Outcome zurueck, Failed enthält 2026.12.0 mit Grund „Tunnel ohne Verbindung nach 2 min“, Journal ohne „eyJ“
}

func TestCfdRollbackFailsBroken(t *testing.T) {
	// auch nach dem Rückfall keine Verbindung → Outcome gestoert, Result beginnt mit „Tunnel gestört“
}

func TestCfdCrashLoopRollsBackEarly(t *testing.T) {
	// NRestarts steigt nach 10 s → Rückfall ohne die 2 min abzuwarten
}

func TestCfdCheckServiceOnly(t *testing.T) {
	// ServiceOnly: /ready nie gefragt; Dienst aktiv, nach 59 s noch offen, nach 60 s ok „Dienst läuft (Verbindung nicht geprüft)“
}

func TestCfdDpkgLockRetry(t *testing.T) {
	// Einheit liefert „E: Could not get lock /var/lib/dpkg/lock-frontend“: Step bleibt einspielen, nächster Versuch erst nach 10 s,
	// nach 5 min Outcome fehlgeschlagen „Paketverwaltung belegt – später erneut“, kein Rückfall, Failed leer, Sperre frei
}

func TestCfdRepoHoldAfterRollback(t *testing.T) {
	// Art paketquelle: Einspielen mit "… 1 0" (unhold), Rückfall mit "… 1 1" (hold), state.Held true;
	// Art paket: Rückfall mit "… 1 0"
}

func TestCfdResumeInstallUnitRunning(t *testing.T) {
	// Job im Schritt einspielen mit Unit "pdh-cfd-einspielen-1-1", osUnitActive → true: neuer Agent (cfdLoad) startet keine zweite Einheit,
	// cfdFake.calls enthält keinen "unit"-Aufruf; nach osUnitActive → false und Version 2026.12.0 → Step neustart
}

func TestCfdResumeInstallUnitEnded(t *testing.T) {
	// Unit beendet, Version noch 2026.11.2 → genau ein neuer Einspiel-Versuch
}

func TestCfdResumeCheckKeepsDeadline(t *testing.T) {
	// Job in pruefen mit StepAt = jetzt − 100 s; neuer Agent; nach weiteren 21 s ohne Verbindung → Rückfall (Frist nicht neu begonnen)
}

func TestCfdPersistFailNoInstall(t *testing.T) {
	// stateWrite scheitert beim Speichern vor der Einheit → keine Einheit gestartet, Outcome fehlgeschlagen
}

func TestCfdDebArgvRejectsForeignPath(t *testing.T) {
	// cfdDebArgv("/tmp/x.deb", …) == nil; cfdDebArgv(<cache>/cloudflared-2026.12.0-amd64.deb; rm -rf /, …) == nil
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(UpdateSuccess|ServiceStopped|NoConnection|RollbackFails|CrashLoop|CheckServiceOnly|DpkgLock|RepoHold|Resume|PersistFail|DebArgv)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** `cfd_steps.go` nach dem Ablauf oben; `cfdStep` (Aufgabe 4) ruft für gesperrte Schritte `cfdAdvance` mit `persist = func() error { return a.cfdPut(*j) }`. Ausgaben von dpkg/apt nur `log.Printf("cloudflared: %s", cfdRedact(osLastLines(out, 5)))`.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS; `go vet ./cmd/update-agent`.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_steps.go cmd/update-agent/cfd_steps_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Einspielen, Neustart, Prüfung und Rückfall mit Wiederaufnahme (Agent)"
```

---

### Aufgabe 6: Programmdatei unter /usr/local/bin, „Zurück zur vorigen Version“, „Tunnel neu starten“

**Files:**
- Modify: `cmd/update-agent/cfd_job.go` (Arten `zurueck`, `neustart` in `startCfdJob` und Schritt `laden`)
- Modify: `cmd/update-agent/cfd_steps.go` (`cfdInstallFile` für Art `programm`)
- Test: `cmd/update-agent/cfd_kinds_test.go`

**Interfaces:**
- Consumes: Aufgaben 1–5.
- Produces:
  - `func (a *updateAgent) cfdSwapBinary(f cfdFile) error` – kopiert nach `<cfdBinDir>/.cloudflared.pdh-neu`, `chmod 0755`, `os.Rename` auf `<cfdBinDir>/cloudflared` (ein Schritt); nur Quellen aus `cfdCache()`
  - Regeln in `startCfdJob`:
    - `zurueck`: verlangt `state.Previous.ok()` und installierte Version = `state.Current.Version` (sonst „Es gibt keine passende vorige Version“); `To = Previous.Version`, `File = Previous`, `Fallback = Current`; Erfolg → `cfdMarkFailed(From, „Von Hand zurückgenommen“)`, `state.Current = Previous`, `state.Previous = cfdFile{}`; Art `paketquelle` → nach Erfolg `hold` (Einheit mit `cfdDebArgv(…, true, true)`), `state.Held = true`.
    - `neustart`: verlangt laufenden Dienst und `Tunnel.Running != ""` und `Running != installiert` (sonst „cloudflared läuft schon mit der installierten Version“); `From = Running`, `To = installiert`, `File` leer (Schritt `einspielen` wird übersprungen → `neustart`); Rückweg = `.deb`/Programm der laufenden Version von GitHub, sonst Notfall-Kopie aus `cfdExePath(MainPID)` geprüft mit `cfdVerifyBinary` = `Running`.
  - Erfolgstexte: `zurueck` „cloudflared zurück auf 2026.11.1, Tunnel verbunden (4 Verbindungen)“; `neustart` „Tunnel neu gestartet: läuft jetzt mit 2026.12.0 (4 Verbindungen)“.

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdBinarySwap(t *testing.T) {
	// Art programm in t.TempDir() als cfdBinDir: Update 2026.9.1 → 2026.10.0 tauscht die Datei (Inhalt = geladene Datei, Rechte 0755 wo prüfbar),
	// keine Einheit gestartet; Rückfall tauscht die alte Datei zurück; cfdSwapBinary mit Quelle außerhalb des Zwischenspeichers → Fehler
}

func TestCfdRollbackKind(t *testing.T) {
	// nach erfolgreichem Update (Current 2026.12.0, Previous 2026.11.2): startCfdJob{Kind: zurueck} → .deb 2026.11.2, try-restart, ok
	// Failed enthält 2026.12.0 „Von Hand zurückgenommen“, state.Previous leer; zweites „zurueck“ → „Es gibt keine passende vorige Version“
	// Art paketquelle: Einheit mit hold (… 1 1), state.Held true
}

func TestCfdRestartKind(t *testing.T) {
	// installiert 2026.12.0, laufend 2026.11.2 (build_info): neustart → keine Einspiel-Einheit, try-restart, Tunnel ok → Outcome ok
	// ohne Verbindung → Rückfall auf 2026.11.2 (.deb), Failed enthält 2026.12.0
	// laufend = installiert → Fehler „cloudflared läuft schon mit der installierten Version“; Dienst gestoppt → Fehler
}

func TestCfdNeverChangesArt(t *testing.T) {
	// Art programm: kein Aufruf von dpkg/apt-mark; Art paket: nie Schreiben in cfdBinDir
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfd(BinarySwap|RollbackKind|RestartKind|NeverChangesArt)' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** wie oben; Notfall-Rückfall bei Art `programm` = `cfdSwapBinary` mit der `notfall`-Datei.
- [ ] **Schritt 4: Grün** – gleicher Befehl und `go test ./cmd/update-agent -count=1` → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_job.go cmd/update-agent/cfd_steps.go cmd/update-agent/cfd_kinds_test.go
git commit -m "cloudflared: Programmdatei, Zurück zur vorigen Version und Tunnel neu starten (Agent)"
```

---

### Aufgabe 7: Schnittstellen des Agenten

**Files:**
- Create: `cmd/update-agent/cfd_api.go`
- Test: `cmd/update-agent/cfd_api_test.go`
- Modify: `cmd/update-agent/main.go:126-134` (`agent.cfdLoad()` im systemd-Zweig), `:186-192` (Routen)

**Interfaces:**
- Consumes: Aufgaben 1–6; `authorized`, `writeUpdateJSON`, `refuseDocker`.
- Produces (JSON snake_case):
  - `type cfdJobView struct { ID, Kind, Step, StepText, From, To string; Abortable bool; StartedAt, StepAt time.Time }` – `StepText`: „Lade und prüfe die Datei“, „Einspielen“, „Tunnel startet neu“, „Prüfe Verbindungen“, „Stelle die vorige Version wieder her“
  - `type cfdStatusResp struct { OK, Available, Cluster, Docker bool; Reason, Art, ArtText, Installed, Running string; Service cfdService; Tunnel cfdTunnel; Releases []cfdReleaseView; Latest string; LatestAt time.Time; Newer bool; CheckedAt time.Time; CheckErr, Previous string; Failed []cfdFailed; Held bool; Job *cfdJobView; LastRun *cfdLastRun }`, `type cfdReleaseView struct { Version string; Published time.Time }` (höchstens 5)
  - `func (a *updateAgent) cfdBuildStatus(ctx context.Context) cfdStatusResp` – Erkennung und Tunnel-Stand höchstens alle 5 s neu (Zwischenspeicher im `cfdRuntime`), während eines Auftrags immer frisch
  - Routen (alle hinter `a.authorized`):
    - `GET /v1/cloudflared/status` → 200 immer (Docker: `docker: true`, Reason)
    - `POST /v1/cloudflared/check` → GitHub fragen, `state.Releases/CheckedAt/CheckErr` setzen; 200 + Status bzw. 502 `{"ok":false,"error":<Satz>}` (alte Liste bleibt im Zustand); im Verbund erlaubt
    - `POST /v1/cloudflared/job/start` `{version, force, by}` → `cfdKindUpdate`
    - `POST /v1/cloudflared/rollback` `{force, by}` → `cfdKindRollback`
    - `POST /v1/cloudflared/restart` `{force, by}` → `cfdKindRestart`
    - `POST /v1/cloudflared/job/abort` `{by}`
    - Antworten der drei Start-Routen: 200 `{"ok":true,"job":…}` (sofort, vor dem Neustart des Tunnels); 409 `{"ok":false,"confirm":true,"error":<Rückfrage>}` bei `cfdNeedConfirm`; 423 `{"ok":false,"error":<lockBusyMsg>}` bei `lockBusyError`; 400 `{"ok":false,"error":<Satz>}` sonst
  - `func (a *updateAgent) cfdStatusHandler`, `cfdCheckHandler`, `cfdStartHandler`, `cfdRollbackHandler`, `cfdRestartHandler`, `cfdAbortHandler` (`http.HandlerFunc`-Signatur)

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCfdAPIStatus(t *testing.T) {
	// Agent mit Paket 2026.11.2, Releases [2026.12.0] im Zustand: GET /v1/cloudflared/status →
	// art "paket", installed "2026.11.2", latest "2026.12.0", newer true, available true, tunnel.connections 4
	// Docker-Agent → 200, docker true, reason dockerNotAvailMsg;  Verbund → cluster true, reason cfdClusterMsg, installed trotzdem gesetzt
	// ohne Bearer → 401
}

func TestCfdAPIStartCodes(t *testing.T) {
	// ok → 200 ok:true;  Tunnel ohne Verbindung → 409 confirm:true;  gleiche Anfrage mit force → 200
	// Sperre lockOS gehalten → 423;  ungültige Version → 400;  zweiter Start → 400 „Ein cloudflared-Auftrag läuft bereits“
}

func TestCfdAPICheckGitHubDown(t *testing.T) {
	// GitHub 503 → 502 mit errCfdGitHub-Satz; GET status danach: releases der vorigen Abfrage, check_err gesetzt
}

func TestCfdAPIStatusNoSecrets(t *testing.T) {
	// cmdline der Attrappe enthält "--token eyJ…"; Status-JSON und LastRun.Journal enthalten kein "eyJ"
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./cmd/update-agent -run 'TestCfdAPI' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** `cfd_api.go`; in `main.go` die sechs `mux.Handle(…, agent.authorized(http.HandlerFunc(agent.cfd…Handler)))` nach Zeile 192 mit Kommentar „cloudflared aktuell halten (cfd_*.go)“ und `agent.cfdLoad()` hinter `agent.loadOSJob()`.
- [ ] **Schritt 4: Grün** – `go test ./cmd/update-agent -count=1` und `go vet ./cmd/update-agent` → PASS; `GOOS=linux go build ./cmd/update-agent` baut.
- [ ] **Schritt 5: Commit**

```bash
git add cmd/update-agent/cfd_api.go cmd/update-agent/cfd_api_test.go cmd/update-agent/main.go
git commit -m "cloudflared: Schnittstellen des Update-Agenten"
```

---

### Aufgabe 8: Karte „cloudflared auf diesem Server“, Knöpfe, Rückfrage, Rechte

**Files:**
- Create: `internal/web/cloudflared_update.go`
- Create: `web/templates/widgets/cloudflared_card.gohtml`
- Create: `web/static/ui/pdh-cfd.js`
- Test: `internal/web/cloudflared_update_test.go`
- Modify: `internal/web/handler.go:918` (Routen hinter `cloudflared/script`), `internal/web/perm_gate.go:258-259` (Gate-Regeln), `internal/web/mirror.go:44-46` (`/admin/server-config/cloudflared/check`), `web/templates/server_config.gohtml:497-498` (Platzhalter vor `cf-api`), `web/templates/widgets/frame_shared.gohtml:445` (`pdh-cfd.js` nach `pdh-sync-rules.js`), `internal/web/testdata/color_literals.txt` nur falls der Wächter eine neue Datei verlangt (Ziel: 0 feste Farben)

**Interfaces:**
- Consumes: Agent-JSON aus Aufgabe 7; `canServerConfig`, `osEverywhere`, `osMayAbort`, `permCloudflare`, `agentRaw`, `driveAgentConfigured`, `updateAskPut/Get/Consume`, `renderFragment`, `osShowTime`, `gr`, `gateEverywhere`, `permMaintAbort`.
- Produces:
  - `type cfdAgentStatus struct` (Spiegel von `cfdStatusResp`, nur gelesene Felder)
  - `type cfdView struct { CanAct, CanAbort, Available, Docker, Cluster, RunningDiffers, Newer, ServiceActive, TunnelKnown, TunnelAmbiguous, TunnelReady, Held, NoAutoupdateMissing bool; Connections, LatestDays int; Err, Reason, Art, ArtText, Installed, Running, Latest, LatestAt, CheckedAt, CheckErr, Previous, State, StateText, Notice, NoticeKind string; Failed *cfdFailedView; Job *cfdJobViewWeb; LastRun *cfdLastRunView; Ask, AskToken, AskAction string }` – `NoticeKind` `ok|warn|error`
  - `func (h *Handler) cloudflaredViewFor(ctx context.Context, r *http.Request) *cfdView`
  - `func cfdCardState(v *cfdView) (state, text string)` – Zustände der Tabelle im Entwurf: `agent-alt`, `docker`, `fehlt`, `hinweis` (rpm/ohne apt/Verbund), `laeuft`, `gestoert`, `gescheitert`, `neu`, `aktuell`
  - `func (h *Handler) cfdMayAct(r *http.Request) bool` = `canServerConfig(r) && osEverywhere(r, permCloudflare)`
  - `func (h *Handler) cfdMayAbort(r *http.Request) bool` = `canServerConfig(r) && osMayAbort(r)`
  - Routen: `GET /admin/server-config/cloudflared/card` → `CloudflaredCardWeb`; `POST …/cloudflared/check` → `CloudflaredCheckWeb`; `POST …/cloudflared/install` → `CloudflaredInstallWeb`; `POST …/cloudflared/rollback` → `CloudflaredRollbackWeb`; `POST …/cloudflared/restart` → `CloudflaredRestartWeb`; `POST …/cloudflared/abort` → `CloudflaredAbortWeb`. Alle antworten mit dem Fragment `cloudflared-card` (200), Meldung in `Notice`; ohne Recht 403.
  - Gate: `gr(wPost, permCloudflare, gateEverywhere, false, `^/admin/server-config/cloudflared/(?:check|install|rollback|restart)$`)` und `gr(wPost, permMaintAbort, gateEverywhere, false, `^/admin/server-config/cloudflared/abort$`)`
  - Rückfrage: Agent 409 `confirm` → `updateAskPut("cfd:"+userID, Rückfrage, nil)`, Karte zeigt Rückfrage mit `AskToken` und `AskAction` (`install|rollback|restart`); `force=1&token=…` gilt nur mit `updateAskConsume("cfd:"+userID, token)`
  - Vorlage `{{define "cloudflared-card"}}`: Wurzel `<div class="card" id="cfd-card" data-cfd-card data-cfd-state="…" data-cfd-label="…" data-cfd-done="…" data-cfd-kind="ok|warn|error">`, solange ein Auftrag läuft zusätzlich `hx-get="/admin/server-config/cloudflared/card" hx-trigger="every 5s" hx-swap="outerHTML"`. Platzhalter in `sc-cloudflare`: `<div class="card" id="cfd-card" hx-get="/admin/server-config/cloudflared/card" hx-trigger="intersect once" hx-swap="outerHTML">` mit „cloudflared-Stand wird geladen …“.
  - Kartentexte deutsch ohne `{{t}}` wie der übrige Reiter (siehe Abweichungen). Knöpfe: „Jetzt prüfen“, „Jetzt aktualisieren“ (nur bei `Newer`, mit `hx-confirm` = Rückfrage-Text des Entwurfs, bei Karenz < 3 Tage ergänzt um „Die Version ist erst seit N Tagen veröffentlicht.“), „Zurück zu <Previous>“ (nur mit `Previous`, Rückfrage), „Tunnel neu starten“ (nur bei `RunningDiffers`, Rückfrage), „Abbrechen“ (nur `Job.Abortable && CanAbort`). Alle Formulare `hx-post`, `hx-target="#cfd-card"`, `hx-swap="outerHTML"`, `hx-disabled-elt="find button"`.
  - `pdh-cfd.js` (ohne eigene Texte): wie `pdh-sync-rules.js:59-94` – `[data-cfd-card]` mit `data-cfd-state="laeuft"` → `setGlobalStatus('busy', data-cfd-label)`; Wechsel aus „laeuft“ bzw. gesetztes `data-cfd-done` → `setGlobalStatus(kind, done)`; Ereignis `htmx:afterSettle`.

- [ ] **Schritt 1: Tests schreiben** (`mwHandler`, `mwAgent`, `startMWAgent`, `osAllHook`)

```go
func TestCloudflaredCardStates(t *testing.T) {
	// je Zustand eine Agent-Antwort, Fragment rendern; erwartet:
	// aktuell → „aktuell“, Knöpfe „Jetzt prüfen“ und (mit Previous) „Zurück zu 2026.11.1“, kein „Jetzt aktualisieren“
	// neu → „2026.12.0 verfügbar“, „Jetzt aktualisieren“ mit hx-confirm „Der Tunnel ist dabei einige Sekunden unterbrochen“
	// Karenz (published vor 1 Tag) → Rückfrage enthält „erst seit 1 Tag“
	// läuft → StepText, hx-trigger="every 5s", data-cfd-state="laeuft", keine Start-Knöpfe
	// gescheitert → „2026.12.0 gescheitert: …“ und aufklappbares Journal (<details>)
	// gestört → Befehl „sudo dpkg -i /var/cache/pdh-updater/cloudflared/…deb && sudo systemctl restart cloudflared“
	// laufende ≠ installierte Version → „läuft noch mit 2026.11.2 – Tunnel neu starten, damit 2026.12.0 läuft“ + Knopf
	// fehlt / rpm / paketquelle-Hinweis / Docker / Verbund (Hinweis + Versionen, keine Aktions-Knöpfe) / Agent 404 → „Der Update-Agent ist zu alt – zuerst das PDH aktualisieren.“
	// kein Farbwert als #… oder rgb( in der Ausgabe der Karte
}

func TestCloudflaredActionsNeedPermissionEverywhere(t *testing.T) {
	// ohne system.cloudflare → 403, Agent nie gerufen
	// system.cloudflare nur in einer Abteilung (hasPermHook true, osAllHook false) → 403
	// ohne system.server_config (canServerConfig) → 403, auch für GET …/card
	// Gate: matchGate("POST", "/admin/server-config/cloudflared/install") → perm permCloudflare, ref gateEverywhere; abort → permMaintAbort
	// Karte ohne Recht: Hinweis „Das darf, wer das Recht ‚Cloudflare verwalten (DNS, Proxy, Tunnel)‘ hat.“, keine Knöpfe
}

func TestCloudflaredConfirmToken(t *testing.T) {
	// install → Agent 409 confirm → Karte mit Rückfrage und Token; force=1 mit fremdem Token → Agent bekommt force:false;
	// mit dem Token → force:true; Token gilt einmal; ein Token der Betriebssystem-Rückfrage (Schlüssel ohne "cfd:") gilt nicht
}

func TestCloudflaredMirrorOnlyCheck(t *testing.T) {
	// mirrorAllowedWrite("/admin/server-config/cloudflared/check") true; install, rollback, restart, abort false
}

func TestCloudflaredButtonsDisableWhileSending(t *testing.T) {
	// jedes Aktions-Formular der Karte trägt hx-disabled-elt; Platzhalter im Reiter lädt mit hx-trigger="intersect once"
}

func TestCloudflaredScriptNoTemplateSyntax(t *testing.T) {
	// web/static/ui/pdh-cfd.js ohne "{{"; in frame_shared.gohtml eingebunden (deckt TestUIFilesNoTemplateSyntax mit ab)
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./internal/web -run 'TestCloudflared' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** wie oben. Fehler des Agenten: Text aus dem `error`-Feld (Sätze des Agenten); kein Wortlaut aus `err.Error()` des HTTP-Clients an die Oberfläche („Der Update-Agent antwortet nicht.“), Einzelheiten `componentLog("cloudflared").Warn()`. Knopfdruck ins Protokoll: `componentLog("cloudflared").Info().Str("user",…).Str("aktion",…).Bool("force",…)`. Zeiten mit `osShowTime`.
- [ ] **Schritt 4: Grün** – `go test ./internal/web -run 'TestCloudflared|TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet|TestBaseInlineBudget|TestClassicTopbarUnchanged|TestI18nCatalogsComplete' -count=1` → PASS.
- [ ] **Schritt 5: Commit**

```bash
git add internal/web/cloudflared_update.go internal/web/cloudflared_update_test.go web/templates/widgets/cloudflared_card.gohtml web/static/ui/pdh-cfd.js internal/web/handler.go internal/web/perm_gate.go internal/web/mirror.go web/templates/server_config.gohtml web/templates/widgets/frame_shared.gohtml
git commit -m "cloudflared: Karte im Reiter Cloudflare-Tunnel mit Prüfen, Aktualisieren, Zurück und Neustart"
```

---

### Aufgabe 9: Ergebnis ins Server-Protokoll, Benachrichtigung bei Fehlschlag

**Files:**
- Create: `internal/web/cloudflared_watch.go`
- Test: `internal/web/cloudflared_watch_test.go`
- Modify: `cmd/server/main.go:372` (`webHandler.StartCloudflaredWatch(context.Background())` hinter `StartBackupSystem`)

**Interfaces:**
- Consumes: `cfdAgentStatus` (Aufgabe 8), `agentRaw`, `appSetting`/`setAppSetting`, `systemNotify`, `adminIDs`, `usersWithPerm`, `h.rbac.Scope`, `h.Mirror()`, `componentLog`.
- Produces:
  - `const keyCfdLastLogged = "cloudflared.last_logged"` – ID des zuletzt gemeldeten Laufs (Wert in `app_settings`, kein neues Feld)
  - `func (h *Handler) StartCloudflaredWatch(ctx context.Context)` – erster Lauf nach 1 min, dann alle 60 s; nichts am Spiegel (`h.Mirror().On`), ohne Agent, bei 404
  - `func (h *Handler) cfdWatchOnce(ctx context.Context)`
  - `func (h *Handler) cfdLogLastRun(ctx context.Context, lr *cfdLastRunAgent) bool` – einmal je Lauf: `ok` → Info, `zurueck`/`fehlgeschlagen` → Warn, `gestoert` → Error; Benachrichtigung bei `zurueck` und `gestoert`
  - `func (h *Handler) cfdRecipients(ctx context.Context) []string` – Administratoren ∪ Personen mit `system.cloudflare` **überall**
  - Text der Benachrichtigung: `zurueck` „cloudflared <To> ist gescheitert (<Grund>). Das PDH hat <From> wieder eingespielt. Details: Server-Einstellungen → Cloudflare-Tunnel.“; `gestoert` „Tunnel gestört: cloudflared <To> ist gescheitert, und der Rückfall auf <From> hat nicht geklappt. Das PDH ist von außen vermutlich nicht erreichbar. Befehl für die Konsole im Haus: …“

- [ ] **Schritt 1: Tests schreiben**

```go
func TestCloudflaredWatchLogsOnce(t *testing.T) {
	// LastRun ID "cfd-1" ok → genau eine Info-Zeile (zerolog in Puffer); zweiter Lauf mit gleicher ID → keine; Setting = "cfd-1"
}

func TestCloudflaredWatchNotifiesOnFailure(t *testing.T) {
	// Outcome gestoert → Error-Zeile, systemNotify an Admins und Personen mit Recht überall (Attrappe), nicht an Personen mit Recht nur in einer Abteilung
	// Outcome ok → keine Benachrichtigung
}

func TestCloudflaredWatchSkipsMirror(t *testing.T) {
	// h.mirror.On → Agent nie gefragt, nichts geschrieben
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./internal/web -run 'TestCloudflaredWatch' -count=1` → FAIL.
- [ ] **Schritt 3: Bauen** `cloudflared_watch.go`; Nähte für den Test über ein Feld `cfdNotify func(ctx context.Context, ids []string, body string)` (nil = `systemNotify`) und `cfdRecipientsHook func(ctx context.Context) []string` am `Handler`. Das Setting wird vor der Meldung geschrieben (wie `osLogLastRun`): scheitert es, keine Meldung.
- [ ] **Schritt 4: Grün** – gleicher Befehl → PASS; `go build ./cmd/server`.
- [ ] **Schritt 5: Commit**

```bash
git add internal/web/cloudflared_watch.go internal/web/cloudflared_watch_test.go internal/web/handler.go cmd/server/main.go
git commit -m "cloudflared: Ergebnis ins Server-Protokoll, Nachricht bei Rückfall und gestörtem Tunnel"
```

---

### Aufgabe 10: Handbuch, Änderungsprotokoll, Version, Vorschau und lokale Browserprüfung

**Files:**
- Modify: `web/templates/help.gohtml` – Kapitel `#server` nach dem Kasten „So machst du das PDH über einen Cloudflare-Tunnel erreichbar“ (Zeile 2753 ff.), `#versions` (2849 ff.), `#admin` (Zeile 3011)
- Modify: `CHANGELOG.md`, `VERSION` (vorläufig `0.82.118`)
- Create: `internal/web/cloudflared_preview_test.go` (schreibt Vorschauseiten nur mit `PDH_CFD_PREVIEW`)
- Create: `docs/superpowers/notes/2026-12-07-cloudflared-agents-punkt.md` (Text des neuen Punkts für die Liste „Offene Punkte“ in AGENTS.md; der Steuernde trägt ihn beim Merge ein)

**Interfaces:**
- Consumes: alles Vorige.
- Produces: Kasten `<div class="hb-howto"><b><i class="ti ti-cloud-download"></i> So hältst du cloudflared aktuell</b>` mit `<ol class="hb-steps">` (Reiter öffnen, „Jetzt prüfen“, „Jetzt aktualisieren“ und Rückfrage, Karte zeigt Fortschritt, „Zurück zu …“, „Tunnel neu starten“), danach `hb-note`: was die Zustände bedeuten, was bei „gescheitert“ und „Tunnel gestört“ zu tun ist (Befehl `sudo dpkg -i /var/cache/pdh-updater/cloudflared/<vorige>.deb && sudo systemctl restart cloudflared`), Paketquelle von Cloudflare (festgehalten nach Rückfall), Programmdatei, Verbund („kommt mit einer späteren Version“), Docker, Windows nicht. `#versions`: ein Satz mit Verweis `<a href="#server">`. `#admin`: Zeile `system.cloudflare` ergänzt um „und cloudflared auf dem Server aktualisieren (überall vergeben, mit Zugang zu den Server-Einstellungen)“. CHANGELOG `## [0.82.118] – 2026-12-07` mit `### Neu` (Karte, Knopf mit Rückfrage, Rückfall, Zurück, Tunnel neu starten) und `### Sicherheit` (zwei Prüfsummen, Recht überall, Token nie im Protokoll).

- [ ] **Schritt 1: Tests schreiben**

```go
func TestHelpCloudflaredUpdate(t *testing.T) {
	// help.gohtml enthält „So hältst du cloudflared aktuell“ im Kapitel id="server", den Befehl mit /var/cache/pdh-updater/cloudflared/,
	// „try-restart“ kommt im Handbuch nicht vor (Anwendersprache), Kapitel #admin nennt „cloudflared“ bei system.cloudflare
}

func TestCloudflaredCardPreview(t *testing.T) {
	// nur mit PDH_CFD_PREVIEW: schreibt je Zustand (aktuell, neu, karenz, laeuft, gescheitert, gestoert, neustart, fehlt, docker, verbund, ohne-recht)
	// × Stil (fiori, fluent) × Modus (hell, dunkel) die Seite server_config mit offenem Reiter cloudflare als HTML (Karte vorgerendert statt Platzhalter)
}
```

- [ ] **Schritt 2: Rot sehen** – `go test ./internal/web -run 'TestHelpCloudflaredUpdate|TestChangelogMatchesVersion' -count=1` → FAIL (Kasten fehlt; nach VERSION-Änderung ohne Eintrag ebenfalls rot).
- [ ] **Schritt 3: Handbuch, CHANGELOG, VERSION schreiben** (Anwendersprache, kurze Sätze; kein „try-restart“, kein „dpkg -i“ außer im Notfallbefehl).
- [ ] **Schritt 4: Grün** – `go test ./internal/web -run 'TestHelp|TestChangelogMatchesVersion|TestCloudflared' -count=1` → PASS; dann vollständig: `go vet ./...` und `go test ./cmd/update-agent ./internal/web -count=1` (bekannte rote Integrationstests laut AGENTS.md ausgenommen).
- [ ] **Schritt 5: Lokale Browserprüfung.** `PDH_CFD_PREVIEW=<Scratchpad>/cfd go test ./internal/web -run TestCloudflaredCardPreview -count=1`; die Seiten mit Edge über `playwright-core` (`channel: 'msedge'`, Skript nur im Scratchpad) bei 320, 390, 768, 1024, 1366 px öffnen: kein waagrechter Überlauf (`scrollWidth ≤ clientWidth` an `html` und `#cfd-card`), keine Konsolenfehler, Knöpfe umbrechen statt abzuschneiden, Farben in hell/dunkel lesbar. Befunde beheben und erneut prüfen; Ergebnis (Zahl der Ansichten, Befunde) in die Datei des AGENTS-Punkts.
- [ ] **Schritt 6: AGENTS-Punkt als Datei** `docs/superpowers/notes/2026-12-07-cloudflared-agents-punkt.md`: Stand, Version vorläufig, keine Migration/kein Recht, was automatisch getestet und was nur lokal gesehen ist, offen für den Steuernden (Merge, Testverbund lesend: `dpkg-query -W cloudflared`, `cloudflared --version`, `/ready` auf 10.10.0.14/.17; 202 nur durch den Anwender mit Sicherung), geparkte Befunde, Abweichungen aus diesem Plan.
- [ ] **Schritt 7: Commit**

```bash
git add web/templates/help.gohtml CHANGELOG.md VERSION internal/web/cloudflared_preview_test.go docs/superpowers/notes/2026-12-07-cloudflared-agents-punkt.md
git commit -m "cloudflared: Handbuch, Änderungsprotokoll und Version 0.82.118 (vorläufig)"
```

---

## Abweichungen und offene Punkte zum Entwurf

1. **Sperre kann länger als „rund 3 Minuten“ gehalten werden.** Wartet dpkg auf die Paketverwaltung (bis 5 min) und kommt ein Rückfall dazu (2 + 2 min), hält der Auftrag `lockCloudflared` im schlimmsten Fall rund 10 Minuten. Festlegung: trotzdem kurzer Besitzer (`lockShort`), weil das Wartungsfenster bis 15 min wartet (`windowWaitLock`); der Knopf „PDH-Update“ wird in dieser Zeit sofort mit „Ein cloudflared-Update läuft …“ abgelehnt. Das 20-s-Warten des Verbund-Updates (`main.go:287`) betrifft Teil 1 nicht (im Verbund läuft kein Auftrag) – vor Teil 3 neu bewerten.
2. **Eine feste Shell-Zeile.** „apt-mark in derselben Einheit wie dpkg -i“ geht nur mit `/bin/sh -c <fester Text>`; die Datei kommt als Positionsparameter, nur Pfade nach Muster aus dem Zwischenspeicher. Kein Skript auf der Platte, kein neues Root-Hilfsskript. `unhold` läuft vor jedem eigenen Einspielen (auch bei Art „Paket“ – schadet nicht), `hold` nur nach einem Rückfall bei Art „Paketquelle“.
3. **Programmpfad, Port und `--no-autoupdate` aus `/proc`, nie aus der Dienstdatei.** Die Dienstdatei und `ExecStart` enthalten den Tunnel-Token. Der Agent liest stattdessen `/proc/<MainPID>/exe`, die offenen Sockets des Prozesses und in `cmdline` nur das Vorhandensein von `--no-autoupdate` (offener Punkt des Entwurfs „Nicht geklärt“ Nr. 1: fehlt der Schalter, zeigt die Karte einen Hinweis).
4. **Zusätzliche Routen.** Agent `POST /v1/cloudflared/restart`, PDH `…/restart` und `…/abort` – der Entwurf nennt den Knopf „Tunnel neu starten“ und das Abbrechen, aber keine Route. `POST /v1/cloudflared/config` und PDH `…/auto` kommen erst mit Teil 2.
5. **Verbund in Teil 1.** Auch „Tunnel neu starten“ läuft im Verbund nicht (nur Anzeige). „Jetzt prüfen“ ist am Spiegel erlaubt (`mirrorAllowedWrite`), weil es nur den Zustand des Agenten schreibt.
6. **Entdoppeln der Meldungen über `app_settings`.** „Kein Datenbankfeld in Teil 1“ bleibt gewahrt (keine Migration, keine Einstellung des Ablaufs); der Wächter merkt sich nur die ID des zuletzt gemeldeten Laufs in `cloudflared.last_logged` – wie `os_update_last_logged` beim Betriebssystem.
7. **Dauerhafte Warnung in der Statusleiste** bei „Tunnel gestört“ (Ablauf Schritt 9) kommt mit Teil 2 zusammen mit den übrigen Meldungen der Automatik: dafür müsste jede Seite den Agenten fragen. Teil 1: Karte rot mit Befehl, Nachricht an Administratoren und Inhaber von `system.cloudflare` überall, Server-Protokoll mit Fehlerstufe, Ergebnis in der Statusleiste, wenn der Reiter offen ist.
8. **Kartentexte deutsch ohne Übersetzung**, wie der ganze Reiter „Cloudflare-Tunnel“ (`server_config.gohtml` nutzt kein `{{t}}`). Soll die Karte übersetzt werden, sind alle Texte in `web/i18n/{en,mk,ro,tr}.json` nachzutragen (`TestI18nCatalogsComplete`) – Entscheidung des Anwenders, nicht Teil dieses Plans.
9. **Fehler beim Einspielen führen immer zum Rückfall** (dpkg -i der vorigen Datei, die Zielversion gilt als gescheitert), außer bei belegter Paketverwaltung, die nichts geändert hat. Das ist strenger als „sonst Rückfall“ nur bei falscher Version und schließt halb eingespielte Pakete aus.
10. **„Tunnel neu starten“ hat einen Rückweg.** Der Entwurf nennt nur „dieselbe Prüfung“. Festlegung: Klappt die Verbindung danach nicht, spielt der Agent die bisher laufende Version ein (Datei von GitHub, sonst Kopie des laufenden Programms aus `/proc/<pid>/exe`) und vermerkt die installierte als gescheitert.
11. **Programmdatei wird vor dem Einspielen einmal mit `--version` gestartet** (als root, erst nach beiden Prüfungen der Prüfsumme) – anders lässt sich die Version der Datei `cloudflared-linux-<arch>` nicht prüfen.
12. **„Ohne apt gilt nicht unterstützt“** ist als eigene Art `ohne-apt` umgesetzt (Anzeige „bitte von Hand aktualisieren“).
13. **Keine neue Skizze im Handbuch** – es gibt keine Skizze des Reiters, die nachzuziehen wäre.
14. **Kandidat, Karenz der Automatik, Altershinweis, Schalter** stehen in Teil 2; die Karte zeigt in Teil 1 nur das Erscheinungsdatum und beim Knopf „erst seit N Tagen veröffentlicht“.
