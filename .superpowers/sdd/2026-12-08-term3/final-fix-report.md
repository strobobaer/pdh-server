# Korrekturrunde 1 – Term 3, PDH-Teil (BASE e20a88fe)

Commits (Reihenfolge): 20e1e855 (T1+T4+Code zu T3), 99ee729c (T3-Tests), c9ecd7f4 (T2), K1-Test-Commit, K2, K6, K3, K4, K7 (siehe `git log e20a88fe..HEAD`).

- T1: tailnetTopology (terminal_tailnet.go): aktiver Server = dieser, wenn nicht Spiegel und pdh-ha-Rolle nicht "passiv"; sonst aktiver Partner laut pdh-ha. Unbekannt/ohne Namen: kein tailnet_url. Zwischenspeicher 30 s (Handler.tailnetTopoC). Tests TestTailnetURLIsOfActiveServer (5 Fälle, pdh-ha weg).
- T2: Fertigstellen-Assistent: Kamera-Taste (capture, data-needs-camera) und eigene Bildauswahl "Bild wählen" (ohne capture, ohne Markierung). TestCompletionWizardPhotoPickerStays.
- T3: Speichern in einer Transaktion, nur geänderte Werte (INSERT … WHERE value IS DISTINCT; leer = DELETE), Sec-Fetch-Site-Prüfung (kioskSameOrigin; die Schwesterroute hat sie nicht). TestTerminalTailnetRoute (Integration): Recht nur in Abteilung 403, fremde Seite 403, unbekannter Server, updated_at unverändert/geändert, Spiegel 409 (beide Routen), Wartung gesperrt.
- T4: Eigener Server und Partner heißen wie die pdh-ha-Kennung (Self.ID/Peers[].ID), ohne pdh-ha der Rechnername. Feld ohne bekannten Server: Fehlermeldung "Unbekannter Server: <Name>", nichts gespeichert. TestTailnetServerNamesFromHA.
- K1: originAddr nahm schon alle X-Forwarded-For-Zeilen (Header.Values) – Code unverändert; Tests für zwei Kopfzeilen und Karten-Regel (cardPlaceRule mit eingeschleuster Tailnet-Adresse vorn/früher Zeile) ergänzt.
- K2: noteTerminalTailnetSeen schreibt am Spiegel nicht; deleteTerminalDeviceTx löscht die Zeile; Fehler beim Schreiben nur Protokoll (war schon so). TestTailnetSeenMirrorAndDelete.
- K3: Handbuch: Verbindungsweg-Absatz berichtigt (Tailnet zuerst), serve einrichten/prüfen/ausschalten, nie funnel, Ziel nicht nginx, --socket-Hinweis, ":443 wird entfernt".
- K4: Karte mit var(--fs-xs)/var(--sp-3). i18n: Ruling – die Nachbarkarten in core_settings.gohtml sind einfaches Deutsch ohne {{t}} (Übersetzung läuft über die Live-Übersetzung), die neue Karte ebenso; im Assistenten ist "Bild wählen" über {{t}} (Schlüssel gibt es schon).
- K5: Ruling, keine Änderung: Leitstand (global_dashboard.gohtml) bindet pdh-camera.js nicht ein und hat keine Terminal-Markierung; dort läuft ein normaler Browser, ohne Kamera fällt das capture-Feld ohnehin auf die Dateiauswahl zurück. Das Terminal selbst (terminal.gohtml) hat Skript und Markierung.
- K6: neue URL-Fälle; "https://x.ts.net:" (Doppelpunkt ohne Port) wird jetzt abgewiesen.
- K7: AGENTS.md Punkt 52 → 66.

Abweichung: T1/T3/T4 stecken im selben Code-Commit (gemeinsame Funktionen), die Tests dazu wurden nach dem Code geschrieben (kein separates Rot); T2 und K2 liefen rot→grün.
## Runde 2 (BASE 428443cf)

Commits: 12a7207e (R1+R2), f82a40fa (R3), 6a88eb9f (R4+R8), 53e564ef (R6), 5ed18835 (R5), 98052163 (R7).

- R1/R2: Topologie nur bei Erfolg gespeichert, 5 s, Wechsel von `Mirror().On` verwirft; unbekannter Verbundzustand: kein `tailnet_url`, Speichern meldet "Verbundstatus nicht lesbar – bitte später erneut". Rückfall auf Self nur bei eindeutigem Einzelserver.
- R3: `tailnet_seen` wird nur mit `FOR KEY SHARE` am Gerät geschrieben; Löschen entfernt zuerst das Gerät, dann die Zeile. Integrationstest mit offener Lösch-Transaktion.
- R4/R8: `TestTerminalTailnetRealRouter` über den echten Router (Recht nur in Abteilung 403, cross-site und same-site 403, Spiegel 409, Wartungssperre, Erfolg). Rücknahmetest über einen vorübergehenden DB-Auslöser auf `app_settings` (kein Haken im Produktivcode). Eintrag in `coreWriteRoutes`.
- R5: Test am echten Karten-Handler (`TestCardPaths/terminal`): Tailnet-Absender angenommen, serve (Loopback, XFF Tailnet) angenommen, eingeschleuste Tailnet-Adresse vorn plus Firmennetz rechts abgewiesen. Verhalten war schon richtig, nun belegt.
- R6: `originAddr`: unlesbarer rechtester XFF-Eintrag gibt unbekannt, kein Weitergehen nach links. Der Testfall " [2001:db8::7]:443 ,kaputt" erwartete bisher die Adresse links; bewusst auf unbekannt geändert.
- R7: Handbuch ergänzt (Namenswechsel nach Rollentausch mit nächster Statusmeldung; Port 8090 ist Standard).
- Tests: go vet (auch integration) sauber; Integration `Tailnet|Terminal|Kiosk|Anlagenterminal|Card|Core` grün; voller `go test ./...` (PowerShell, Git Bash war nicht nutzbar): nur Skript-Tests rot, die ein Linux-bash brauchen (cmd/pdh-ha: TestAdresse*, TestRepairTokenScript; cmd/update-agent: TestDR*, TestRestoreScript, TestEsppdh*, TestNC*, TestOS*, TestHAInstallRuns, TestNetApplyWrapperArgs, TestNextcloudInstallerRestore) – bekannt, am WSL-bash.

## Runde 3 (BASE 98052163)

Commits: ee479142 (Q1), 03d48e3f (Q2), 444b92ea (Q6), Q3+Q8-Handbuch, Q8-Test, 74701a12 (Q4+Q7), d4033bae (Q5); siehe git log 98052163..HEAD.

- Q1: Generationszähler (Wechsel Spiegelschalter und jeder Fehler zählen hoch; Eintrag nur in seiner Generation; langsame Abfrage schreibt nur bei gleicher Generation).
- Q2: Verbund ohne aktiven Server und Einzelserver mit Spiegel = unbekannt. Folge: Während eines Rollentauschs ohne aktiven Partner verschwindet die Karte kurz.
- Q6: Fehler 1 s gemerkt, eigene Einzelabfrage je Generation (kein x/sync, da nur indirekte Abhängigkeit).
- Q3/Q8: Hinweis statt Felder, Handbuch 'Was tun?', 'höchstens etwa eine halbe Minute'; Test fuer '1.2.3.4,' = unbekannt.
- Q4/Q7: Wartung 503 mit Retry-After und no-store geprüft; Rücknahmetest räumt vorher und nachher auf. Q5: Warten über pg_stat_activity.
- Tests: vet (auch integration) sauber; Integration Tailnet|Terminal|Kiosk|Anlagenterminal|Card|Core grün. Voller go test ./... (PowerShell, Datei), alle FAIL-Zeilen:

--- FAIL: TestAdresseGenauerAdressVergleich (0.41s)
--- FAIL: TestAdresseAddrOn (0.99s)
--- FAIL: TestRepairTokenScript (4.93s)
FAIL
FAIL	pdh/cmd/pdh-ha	174.118s
--- FAIL: TestDRScriptsSyntax (7.78s)
--- FAIL: TestDRBaseScript (0.79s)
--- FAIL: TestDRAppScripts (1.32s)
--- FAIL: TestNextcloudInstallerRestore (0.85s)
--- FAIL: TestRestoreScript (0.71s)
--- FAIL: TestEsppdhScriptPathGuard (13.21s)
--- FAIL: TestEsppdhScriptRemoveGuard (3.83s)
--- FAIL: TestEsppdhScriptWorkdirGuard (0.23s)
--- FAIL: TestEsppdhScriptStopsOnBadPath (0.71s)
--- FAIL: TestEsppdhVersionGuard (7.22s)
--- FAIL: TestEsppdhCandidateIgnoresDir (1.09s)
--- FAIL: TestHAInstallRuns (0.97s)
--- FAIL: TestNetApplyWrapperArgs (0.22s)
--- FAIL: TestNCOIDCScript (0.37s)
--- FAIL: TestNCScript (1.61s)
--- FAIL: TestNCServiceScript (0.33s)
--- FAIL: TestNCDrivePlan (1.02s)
--- FAIL: TestNCAppsScript (0.45s)
--- FAIL: TestNCMailScript (0.35s)
--- FAIL: TestOSScriptSyntax (0.20s)
--- FAIL: TestOSScriptUnknownAction (1.08s)
--- FAIL: TestOSScriptStatusJSON (0.24s)
--- FAIL: TestOSScriptInstallArgs (0.23s)
--- FAIL: TestOSScriptInstallRepairsDpkg (0.24s)
--- FAIL: TestOSScriptCheckWritesStamp (0.21s)
--- FAIL: TestOSScriptStatusAptFails (0.20s)
--- FAIL: TestOSScriptStatusPkgsWithoutNewline (0.24s)
--- FAIL: TestOSScriptRebootNewKernel (0.23s)
--- FAIL: TestOSScriptRebootKernelCurrent (0.20s)
--- FAIL: TestOSScriptRebootRunningNewerOrOlderInstalled (0.22s)
--- FAIL: TestOSScriptRebootIgnoresOddKernelName (0.22s)
--- FAIL: TestOSScriptRebootKernelFlavour (0.19s)
--- FAIL: TestOSScriptRebootNoKernelFiles (0.26s)
--- FAIL: TestOSScriptRebootVersionSort (0.22s)
--- FAIL: TestOSScriptHeldPackages (0.21s)
--- FAIL: TestInstallScriptCommitGuard (0.43s)
--- FAIL: TestInstallScriptNoRestartAndFinish (0.81s)
--- FAIL: TestInstallScriptSetsGoEnv (0.32s)
--- FAIL: TestRunUpdateCapturesStderr (0.28s)
--- FAIL: TestStaticIPScriptSyntax (0.84s)
--- FAIL: TestStaticIPGenerateFailsRestores (2.73s)
--- FAIL: TestStaticIPConfirmChecks (2.86s)
--- FAIL: TestStaticIPConfirm (2.88s)
--- FAIL: TestStaticIPConfirmAfterDeadline (2.92s)
--- FAIL: TestStaticIPDryRunUnchanged (0.45s)
--- FAIL: TestStaticIPArmFails (2.37s)
--- FAIL: TestStaticIPRestoreFails (3.51s)
--- FAIL: TestStaticIPAutoOrder (4.31s)
--- FAIL: TestStaticIPAutoNeedsEthernetsKey (4.59s)
--- FAIL: TestStaticIPAutoChecksBeforeNetplan (0.00s)
--- FAIL: TestStaticIPResume (0.00s)
--- FAIL: TestStaticIPRestore (0.00s)
--- FAIL: TestStaticIPHAMaint (0.00s)
--- FAIL: TestStaticIPMaintOffCAS (0.00s)
--- FAIL: TestStaticIPRestoreWaitsForLock (19.87s)
--- FAIL: TestStaticIPNetplanHangs (0.00s)
--- FAIL: TestStaticIPAutoRefusesAddressChange (0.00s)
FAIL
FAIL	pdh/cmd/update-agent	152.148s
--- FAIL: TestSetupAndCleanupLab (8.16s)
FAIL
FAIL	pdh/deploy/lab/last	10.346s
--- FAIL: TestManagerStartNeverBlocks (0.27s)
FAIL
FAIL	pdh/internal/datanet	4.466s
--- FAIL: TestITCategoriesMigration (1.31s)
FAIL
FAIL	pdh/internal/modules/it/netsync	23.825s

Einordnung: cmd/pdh-ha und cmd/update-agent sind bash-Skript-Tests (WSL-bash, bekannt); deploy/lab/last TestSetupAndCleanupLab bekannt (Lasttest-Reste); datanet TestManagerStartNeverBlocks und netsync TestITCategoriesMigration einzeln grün (nur im vollen Parallellauf rot).


## Runde 4 (BASE d4033bae)

Commits: 9eab16ab (P1), 0d61a7bf (P2), 2ce7a5b9 (P3), dazu ein Folgecommit für zwei Wächtertests.

- P1: Zwischenspeicher, Generation, Fehlerspeicher und gemeinsamer Abruf entfernt. Jeder Aufruf fragt pdh-ha selbst mit dem Kontext der Anfrage und 2 s Frist (tailnetTopoTimeout). Rot vorher: TestTailnetNoCacheRoleSwapImmediate (zweite Anfrage nach Rollenwechsel lieferte den alten Namen a statt b, nur 1 Abfrage statt 2) und TestTailnetHangingFetchTimesOut (hängende Abfrage endete erst nach 3.0 s statt unter 2.5 s). Danach grün. Alte Zwischenspeichertests entfernt. Dauer einer Abfrage: am Testlabor (Windows, kein pdh-ha-Socket) nur mit Fake messbar: 29 µs je Aufruf; die echte lokale Socket-Abfrage ist hier nicht messbar (Abnahme am Testverbund).
- P2: Karte und Hinweis aus einer Abfrage (tailnetCard); Hinweis unterscheidet nicht lesbar und Spiegel ohne Verbund (Topologie.Contradiction); Handbuch ergänzt.
- P3: R3-Test prüft über pg_blocking_pids(pid) die Löschtransaktion als Blockierer; rot vorher mit falscher Pid (nach 5 s Frist), danach grün (3 Läufe).
- Folgecommit: Der volle Lauf zeigte zwei rote Wächter in internal/web (TestNoFixedKindSymbolsInSources: Warnsymbol im Terminal-Hinweis, nun mit Begründung in kind_symbol_exceptions.txt; TestSettingsFormMarked: 14. Einstellformular Tailnet statt 13). Beide kamen von der Task-1-Arbeit und waren wegen des Zusammenführens mit main in früheren Läufen nicht aufgefallen.
- Tests: vet (auch integration) sauber; Integration Tailnet|Terminal|Kiosk|Anlagenterminal|Card|Core grün. Voller go test ./... (Datei), alle FAIL-Zeilen des Laufs (vor dem Folgecommit):

--- FAIL: TestAdresseGenauerAdressVergleich (0.53s)
--- FAIL: TestAdresseAddrOn (1.32s)
--- FAIL: TestRepairTokenScript (4.95s)
FAIL
FAIL	pdh/cmd/pdh-ha	215.240s
--- FAIL: TestDRScriptsSyntax (3.89s)
--- FAIL: TestDRBaseScript (0.71s)
--- FAIL: TestDRAppScripts (2.89s)
--- FAIL: TestNextcloudInstallerRestore (1.35s)
--- FAIL: TestRestoreScript (2.42s)
--- FAIL: TestEsppdhScriptPathGuard (19.72s)
--- FAIL: TestEsppdhScriptRemoveGuard (7.00s)
--- FAIL: TestEsppdhScriptWorkdirGuard (0.75s)
--- FAIL: TestEsppdhScriptStopsOnBadPath (2.64s)
--- FAIL: TestEsppdhVersionGuard (17.41s)
--- FAIL: TestEsppdhCandidateIgnoresDir (1.39s)
--- FAIL: TestHAInstallRuns (4.94s)
--- FAIL: TestNetApplyWrapperArgs (2.72s)
--- FAIL: TestNCOIDCScript (0.63s)
--- FAIL: TestNCScript (2.61s)
--- FAIL: TestNCServiceScript (0.57s)
--- FAIL: TestNCDrivePlan (2.07s)
--- FAIL: TestNCAppsScript (0.74s)
--- FAIL: TestNCMailScript (0.72s)
--- FAIL: TestOSScriptSyntax (0.27s)
--- FAIL: TestOSScriptUnknownAction (1.30s)
--- FAIL: TestOSScriptStatusJSON (0.26s)
--- FAIL: TestOSScriptInstallArgs (0.27s)
--- FAIL: TestOSScriptInstallRepairsDpkg (0.27s)
--- FAIL: TestOSScriptCheckWritesStamp (0.33s)
--- FAIL: TestOSScriptStatusAptFails (0.34s)
--- FAIL: TestOSScriptStatusPkgsWithoutNewline (0.34s)
--- FAIL: TestOSScriptRebootNewKernel (0.28s)
--- FAIL: TestOSScriptRebootKernelCurrent (0.30s)
--- FAIL: TestOSScriptRebootRunningNewerOrOlderInstalled (0.28s)
--- FAIL: TestOSScriptRebootIgnoresOddKernelName (0.28s)
--- FAIL: TestOSScriptRebootKernelFlavour (0.32s)
--- FAIL: TestOSScriptRebootNoKernelFiles (0.30s)
--- FAIL: TestOSScriptRebootVersionSort (0.36s)
--- FAIL: TestOSScriptHeldPackages (0.32s)
--- FAIL: TestInstallScriptCommitGuard (0.68s)
--- FAIL: TestInstallScriptNoRestartAndFinish (0.53s)
--- FAIL: TestInstallScriptSetsGoEnv (1.76s)
--- FAIL: TestRunUpdateCapturesStderr (0.51s)
--- FAIL: TestStaticIPScriptSyntax (0.42s)
--- FAIL: TestStaticIPDryRunUnchanged (0.69s)
--- FAIL: TestStaticIPArmFails (1.91s)
--- FAIL: TestStaticIPConfirm (2.22s)
--- FAIL: TestStaticIPGenerateFailsRestores (2.40s)
--- FAIL: TestStaticIPConfirmAfterDeadline (2.41s)
--- FAIL: TestStaticIPAutoOrder (2.46s)
--- FAIL: TestStaticIPAutoNeedsEthernetsKey (2.58s)
--- FAIL: TestStaticIPRestoreFails (2.70s)
--- FAIL: TestStaticIPConfirmChecks (2.74s)
--- FAIL: TestStaticIPAutoChecksBeforeNetplan (0.00s)
--- FAIL: TestStaticIPHAMaint (0.00s)
--- FAIL: TestStaticIPNetplanHangs (0.00s)
--- FAIL: TestStaticIPResume (0.00s)
--- FAIL: TestStaticIPRestoreWaitsForLock (9.26s)
--- FAIL: TestStaticIPMaintOffCAS (0.00s)
--- FAIL: TestStaticIPAutoRefusesAddressChange (0.00s)
--- FAIL: TestStaticIPRestore (0.00s)
FAIL
FAIL	pdh/cmd/update-agent	223.260s
--- FAIL: TestSetupAndCleanupLab (3.68s)
FAIL
FAIL	pdh/deploy/lab/last	5.153s
--- FAIL: TestIntervalManagerStopStopsFiring (0.11s)
FAIL
FAIL	pdh/internal/core/scheduler	0.771s
--- FAIL: TestMonitorFaultTimeout (2.15s)
FAIL
FAIL	pdh/internal/modules/ruesten	60.345s
--- FAIL: TestNoFixedKindSymbolsInSources (0.13s)
--- FAIL: TestSettingsFormMarked (0.00s)
FAIL
FAIL	pdh/internal/web	779.495s
FAIL

Einordnung: cmd/pdh-ha und cmd/update-agent bash-Skript-Tests (bekannt); deploy/lab/last bekannt; scheduler TestIntervalManagerStopStopsFiring und ruesten TestMonitorFaultTimeout einzeln grün (Zeitverhalten unter Last); die zwei internal/web-Wächter sind behoben.


## Runde 5 (BASE 336a4fb1)

Commits: 81176d9a (Q1), bdf7af89 (Q2), 8d325022 (Q3 und Kleinpunkte).

- Q1: Alle Datenbankaufrufe des R3-Tests laufen unter einem 10-s-Kontext, Rücknahme der Transaktion im Cleanup mit Background-Kontext. Kein roter Lauf möglich (reine Test-Absicherung).
- Q2: TestDeviceStatusTailnetTopology über GET /api/terminal/v1/device (Gerät gekoppelt): aktiv liefert a, nach Rollenwechsel sofort b, hängende Abfrage antwortet nach unter 2,5 s ohne tailnet_url; eigene Frist mit Goroutine und select (5 s). Direkt grün, weil P1 das Verhalten schon herstellte; der Test belegt es nur an der echten Route.
- Q3: Topologie wird je Anfrage einmal geholt (terminalTailnetURLFrom, terminalTailnetNameSetAt mit Topologie); der Test zählt die Abfragen: eine je Statusmeldung, eine je Liste der Kiosk-Terminals. Der Schlüssel des Namenszeitpunkts folgt dem aktiven Server (topo.Active) statt dem Rechnernamen, wie die ausgelieferte URL. Auch hier war die Zahl vorher schon eins.
- Kleinpunkte: tailnetServerViews entfernt; Speichern bei Contradiction mit demselben Hinweis wie die Karte (rot vorher: Test erhielt 'Verbundstatus nicht lesbar'); Leerzeile nach tailnetTopologyOf; gofmt auf LF-Kopien sauber.
- Tests: vet (auch integration) sauber; Integration Tailnet|Terminal|Kiosk|Anlagenterminal|Card|Core grün. Voller go test ./... in Git Bash (Datei, 55 Pakete ok): einzige FAIL-Zeilen: '--- FAIL: TestSetupAndCleanupLab (2.73s)', 'FAIL pdh/deploy/lab/last 4.315s' (bekannt, Lasttest-Reste in der Labor-Datenbank). Alle Bash-Skripttests sind unter Git Bash grün.


## Runde 6 (BASE 8d325022, nur Tests)

Commits: ee369cfe (S1), dazu ein Commit für S2, S3, S4 (siehe git log 8d325022..HEAD).

- S1: R3-Test räumt auf und rollt zurück jeweils unter eigener 10-s-Frist (context.WithTimeout(context.Background(), 10 s)).
- S2: Statusanfrage im Test trägt einen Kontext mit 5 s und bricht bei Ablauf ab; t.Cleanup gibt eine hängende Abfrage frei (release-Kanal), damit nach t.Fatal keine Goroutine weiterläuft.
- S3: pdh-a und pdh-b haben verschiedene updated_at (10 und 5 Tage); nach dem Rollenwechsel muss terminalTailnetNameSetAt den Zeitstempel von pdh-b liefern. Rot gezeigt mit dem alten Schlüssel (lokaler Rechnername): 'Namenszeitpunkt: <nil>, erwartet der von pdh-b 2026-12-03 ...'; Produktionscode danach unverändert zurückgesetzt. Kein Produktionsfehler mehr.
- S4: Zähler calls nur noch über callCount() unter mu gelesen; zusätzlich je Schritt die Differenz geprüft.
- Tests: gofmt auf LF-Kopien sauber; go vet -tags integration ./internal/web sauber; TestDeviceStatusTailnetTopology, TestDeviceStatusTailnetURL und TestTailnetSeen* je -count=3 grün.


## Runde 7 (nur Tests)

Commit: siehe git log nach 9092be32 (T1, T2, T3).
- T1: Kontext mit 10 s ganz vorn im R3-Test, vor newATEnv; danach e.ctx = ctx, damit e.user, der Geräte-INSERT und alle Helfer unter der Frist laufen (newATEnv selbst nimmt keinen Kontext an und baut den Pool mit Background).
- T2: Jedes Aufräum-DELETE mit eigener 10-s-Frist, Fehler per t.Logf gemeldet.
- T3: Die Request-Goroutine schließt reqDone; der Cleanup bricht die Anfrage ab (gibt den Stub frei) und wartet darauf.
- Tests: gofmt auf LF-Kopien sauber, go vet -tags integration sauber, TestDeviceStatusTailnetTopology, TestDeviceStatusTailnetURL, TestTailnetSeen* je -count=3 grün.
