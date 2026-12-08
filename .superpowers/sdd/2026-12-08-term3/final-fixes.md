# Korrekturrunde 5 – Term 3, PDH-Teil (BASE 336a4fb1) – Abschlussrunde

Quellen: Codex-Nachprüfung 4 (Freigabe nein; 1 wichtig, nur Test), Claude-Nachprüfung 4 (keine wichtigen). Je Punkt ein Commit, Bericht „Runde 5“. Nur diese Punkte.

**Q1 R3-Test mit wirksamer Gesamtfrist (wichtig).** `terminal_tailnet_seen_integration_test.go:65`: alle Datenbankaufrufe des Tests (PID-Abfrage, Polling, Commit) mit einem Kontext `context.WithTimeout(…, 10 s)`; der Test kann nicht länger hängen.

**Q2 Tests über die echte Statusmeldung (klein).** Rollenwechsel und hängende pdh-ha-Abfrage zusätzlich über `GET /api/terminal/v1/device` prüfen (Antwort mit neuem Namen sofort; bei hängender Abfrage Antwort nach ≤ 2,5 s ohne `tailnet_url`). Der Test selbst hat eine eigene Frist (Goroutine + `select` mit Zeitgrenze), damit er bei einer Regression nicht bis zum globalen Abbruch wartet.

**Q3 Eine Abfrage je Statusmeldung (klein, Claude).** `terminal_functions.go:759`/`terminal_pair_api.go`: die Topologie je Anfrage einmal holen und an `terminalTailnetURL` und `terminalTailnetNameSetAt` weiterreichen (höchstens 2 s statt 2 × 2 s bei hängendem pdh-ha). Test zählt die Abfragen (genau eine).

**Kleinpunkte:** `tailnetServerViews` entfernen, falls nur noch Tests es nutzen; Speichern bei `Contradiction` mit demselben Hinweis wie die Karte statt „nicht lesbar“; fehlende Leerzeile nach `tailnetTopologyOf`; `gofmt -d` auf die geänderten Dateien (nur echte Abweichungen, CRLF ist Arbeitskopie).

Die echte Dauer der pdh-ha-Abfrage misst der Koordinator am Testverbund.

---

# Korrekturrunde 4 – Term 3, PDH-Teil (BASE d4033bae)

Quelle: Codex-Nachprüfung 3 (Freigabe nein; 2 wichtig zum Zwischenspeicher, 4 klein). Rot zuerst, je Punkt ein Commit, Bericht unter „Runde 4“.

**Ruling P1 – Zwischenspeicher der Topologie entfällt.** Der Zwischenspeicher (Generation, 1-s-Fehlerspeicher, gemeinsamer Abruf) erzeugt Wettläufe, die sich nur mit viel Aufwand ganz schließen lassen. Die pdh-ha-Abfrage ist lokal (Socket). Deshalb: Jede Statusmeldung `/api/terminal/v1/device` und jeder Aufruf der Karte fragt die Topologie selbst ab, mit dem Kontext der eigenen Anfrage und einer kurzen Frist (`haTimeout`, höchstens 2 s); Fehler/Frist → `Unknown` (kein `tailnet_url`). Zwischenspeicher, Generationszähler, Fehlerspeicher und gemeinsamen Abruf entfernen, die zugehörigen Tests durch Tests ersetzen, die genau das belegen: Rollenwechsel zwischen zwei Anfragen → zweite Anfrage liefert sofort den neuen Namen; hängende Abfrage → Antwort nach der Frist ohne `tailnet_url`. Dauer einer Abfrage am Testlabor messen und im Bericht nennen. Kosten: eine lokale Abfrage je Statusmeldung (Terminals melden etwa alle 30 s).

**P2 Karte aus einem Abruf (klein).** `core_settings.go:293`: Felder und Hinweis aus derselben Topologie-Abfrage. Hinweistext unterscheiden: Verbund nicht lesbar („… sobald beide Server antworten …“) gegenüber widersprüchlichem Einzelserver („Der Server meldet sich als Spiegel, ist aber nicht im Verbund eingerichtet – bitte pdh-ha prüfen.“); Handbuch `help.gohtml:1275` entsprechend.

**P3 R3-Test genau (klein).** `terminal_tailnet_seen_integration_test.go:69`: über `pg_blocking_pids(pid)` prüfen, dass genau die Löschtransaktion des Tests (deren `pg_backend_pid()`) die Merk-Abfrage blockiert; Gesamtfrist, damit der Test nicht hängt.

---

# Korrekturrunde 3 – Term 3, PDH-Teil (BASE 98052163)

Quelle: Codex-Nachprüfung Runde 2 (Freigabe nein: R1, R2 wichtig). Rot zuerst, je Punkt ein Commit. Tests wie Runde 2; den vollen `go test ./...` in eine Datei schreiben und die Liste der FAIL-Zeilen vollständig im Bericht nennen.

**Q1 Zwischenspeicher ohne Rückfall auf alte Einträge (R1).** `terminal_tailnet.go:127`: Ruling – den Zwischenspeicher als Generationszähler führen: Jeder Wechsel von `Mirror().On` (und jeder Fehler) erhöht die Generation; ein Eintrag gilt nur, wenn seine Generation der aktuellen gleicht und er jünger als 5 s ist; eine Abfrage schreibt ihr Ergebnis nur, wenn die Generation beim Schreiben noch dieselbe ist wie beim Start (sonst verwerfen). Einfacher erlaubt: Zwischenspeicher ganz entfernen, wenn eine pdh-ha-Abfrage lokal günstig ist (messen; dann Ruling im Bericht). Test: aktiv → Spiegel → aktiv mit Fehler in der Spiegelphase liefert keinen alten Eintrag; langsame Abfrage überschreibt keinen neueren Eintrag (Testhaken für die Abfrage).

**Q2 Verbund ohne aktiven Server = unbekannt (R2).** `terminal_tailnet.go:175`: Verbund eingerichtet und kein aktiver Server ermittelt → `Unknown=true` (kein `tailnet_url`, nicht zwischenspeichern, Speichern meldet). Einzelserverzweig bei eingeschaltetem Spiegel → ebenfalls unbekannt. Tests: passiver Server ohne aktiven Partner; Einzelserver mit Spiegel an.

**Q3 Formular und Handbuch (R2/R7 klein).** Beim Laden der Karte im Fehlerfall den Hinweis „Verbundstatus gerade nicht lesbar – die Felder erscheinen, sobald beide Server antworten. Seite in einer Minute neu laden.“ anzeigen; derselbe Satz als „Was tun?“ im Handbuch.

**Q4 Wartungstest genau (R4 klein).** `terminal_tailnet_router_integration_test.go:71`: den konkreten Status und Text der Wartungsantwort prüfen.

**Q6 Fehler kurz merken, ein gemeinsamer Abruf (Claude klein).** Fehler 1 s merken (innerhalb derselben Generation), gleichzeitige Abrufe teilen sich eine Abfrage (singleflight). Test.

**Q7 Rücknahmetest robust (Claude klein).** `t.Cleanup` vor dem Anlegen registrieren, vorher `DROP TRIGGER IF EXISTS`/`DROP FUNCTION IF EXISTS`.

**Q8 Handbuch genau (Claude klein).** „wenige Sekunden“ → „mit der nächsten Statusmeldung des Terminals (höchstens etwa eine halbe Minute)“; Hinweis zu „Verbundstatus nicht lesbar“ (siehe Q3); Testfall für „1.2.3.4,“ in `auth_origin_test.go` (Ergebnis unbekannt, so gewollt).

**Q5 R3-Test belegt das Warten (klein).** Statt fester 400 ms über `pg_stat_activity`/`pg_locks` warten, bis die Statusmeldung auf die Sperre wartet, dann committen.

---

# Korrekturrunde 2 – Term 3, PDH-Teil (BASE 428443cf)

Quellen: Codex-Nachprüfung (Freigabe nein, 5 wichtig), Claude-Nachprüfung (keine wichtigen, nur kleine). Je Punkt: roter Test, Korrektur, eigener Commit. Danach `go vet ./...`, `go vet -tags integration ./internal/web`, gezielte Tests, Integration `-run 'Tailnet|Terminal|Kiosk|Anlagenterminal'`, und diesmal der volle `go test ./...` (in Git Bash; bekannte rote siehe AGENTS.md).

**R1 Zwischenspeicher der Topologie (Codex T1, Claude klein).** `terminal_tailnet.go:120`: nur erfolgreiche pdh-ha-Abfragen zwischenspeichern, Fehler nie; Haltezeit 5 s statt 30 s; ein Wechsel von `Mirror().On` verwirft den Eintrag. Test: gefüllter Speicher, Rollenwechsel → nach Ablauf bzw. bei Spiegelwechsel sofort der neue aktive Name; Fehler wird nicht gespeichert.

**R2 Unbekannter Verbundzustand (Codex T1/T4).** `terminal_tailnet.go:125`: Auf `Self` zurückfallen nur, wenn eindeutig Einzelserver (pdh-ha nicht eingerichtet). Ist pdh-ha eingerichtet und die Abfrage scheitert oder die eigene Rolle ist leer → kein `tailnet_url`, und das Speichern im Formular meldet „Verbundstatus nicht lesbar – bitte später erneut“ statt auf den Rechnernamen umzuschlüsseln. Den bestehenden Test, der den Rückfall erwartet, entsprechend ändern.

**R3 Wettlauf Statusmeldung gegen Gerätelöschung (Codex K2).** `terminal_tailnet_hint.go:38`, `terminal_devices.go:399`: das Schreiben von `terminal.tailnet_seen.<Gerät>` an die Existenz des Geräts binden, z. B. `INSERT … SELECT … FROM terminal_devices WHERE id=$1 FOR KEY SHARE ON CONFLICT …` (Löschung wartet bzw. das Einfügen findet nach der Löschung nichts). Integrationstest: Löschung in offener Transaktion, paralleles Merken, nach Commit keine Zeile.

**R4 Speichern-Route im echten Router (Codex T3).** Test über den produktiven Router (wie die Nachbartests, die den vollständigen Handler bauen): Spiegel- und Wartungssperre, Recht nur in einer Abteilung, fremde Seite. Dazu ein Rücknahmetest: zweiter Schreibvorgang scheitert (z. B. über eine einspritzbare Fehlerquelle oder einen verletzenden Wert) → erster Wert nicht gespeichert. Wenn ein Rücknahmetest ohne künstlichen Haken nicht machbar ist: Ruling im Bericht.

**R5 Karten-Endpunkt wirklich prüfen (Codex K1).** Test am echten Handler der Kartenanmeldung (Schalter „Karten nur über das Tailnet“ an): Loopback mit XFF aus dem Firmennetz und eingeschleuster Tailnet-Adresse weiter links → Anmeldung abgewiesen; echter Tailnet-Absender → angenommen.

**Klein, mit erledigen:**
- **R6** `originAddr`: Ist der rechteste XFF-Eintrag nicht lesbar → unbekannt (nicht nach links weitergehen). Test.
- **R7** Handbuch: Hinweis, dass der Name nach einem Rollentausch mit der nächsten Statusmeldung (wenige Sekunden) wechselt; der Port 8090 im Befehl ist der Standard – Hinweis „anderen Port des PDH hier einsetzen“.
- **R8** Routentest: zusätzlich `Sec-Fetch-Site: same-site` → abgewiesen (falls die Regel das vorsieht) bzw. Fall dokumentieren.

**Geparkt (Rulings):** Übersetzung der Tailnet-Karte – Nachbarkarten in `core_settings.gohtml` sind ebenfalls nur deutsch; einheitlich mit der Übersetzung der Core-Einstellungen später. Kosten: Karte in fremder Sprache deutsch. Gesperrte (nicht gelöschte) Geräte behalten die tailnet_seen-Zeile – harmlos, wird beim Löschen entfernt. Schlüsselwechsel Rechnername → pdh-ha-Kennung: Funktion war noch nicht ausgeliefert, kein Übergang nötig.

---

# Korrekturrunde 1 – Term 3, PDH-Teil (BASE e20a88fe)

Quellen: Codex (`scratchpad/term3/codex-out.txt`, Freigabe nein), Claude-Workflow mit Gegenprüfung (3 Blickwinkel; 1 wichtig bestätigt, sonst klein). Je Punkt: erst roter Test, dann Korrektur, eigener Commit. Danach `go vet ./...`, gezielte Tests, Integration `-run 'Tailnet|Camera|Terminal'` gegen pdh_test_term3.

## Wichtig

**T1 Name des aktiven Servers (Codex).** `TerminalDeviceAPI` liefert den Namen des antwortenden Servers (`dataNetServerName`). Nach einem Rollentausch antwortet der bisher aktive Server (jetzt Spiegel, nur lesen) unter seinem Tailnet-Namen weiter mit seinem eigenen Namen → das Terminal bleibt am Spiegel. Vorgabe des Anwenders: „Das Terminal bekommt den Namen des Servers, der gerade aktiv ist.“ Abhilfe: Ist dieser Server laut pdh-ha nicht aktiv, den Namen des aktiven Partners liefern (falls hinterlegt); ist der aktive Server unbekannt oder ohne Namen, kein `tailnet_url` (Feld weglassen – Terminal bleibt bei seinem Stand bzw. Rückfall). Test: Spiegel-Zustand (Fake/Haken für den pdh-ha-Status) → Name des Partners; Rolle unbekannt → kein Feld.

**T2 Kamera-Schalter nimmt im Fertigstellen-Assistenten die Bildauswahl weg (Codex + Claude, bestätigt).** `completion_wizard.gohtml:547`: das einzige Label `cw-ck-photo` (input mit `capture`) trägt `data-needs-camera`. Abhilfe wie in easy/create_wizard: Kamera-Taste und „Bild wählen“ (ohne `capture`) getrennt; nur die Kamera-Taste trägt `data-needs-camera`. Test (DOM/Node wie `TestCameraScriptBehaviour` oder Vorlagentest): ohne Kamera bleibt im Checklisten-Schritt eine Dateiauswahl sichtbar.

**T3 Speichern-Route absichern und belegen (Codex).** `POST /core/settings/terminal/tailnet`: alle Felder in **einer** Transaktion schreiben (nicht einzeln); nur geänderte Werte schreiben bzw. `updated_at` nur bei Änderung setzen (Claude klein: sonst setzt jedes Speichern die Drei-Tage-Frist des Hinweises zurück). Tests über den Router (Handler mit Middleware wie die Nachbartests): Recht nur in einer Abteilung → abgewiesen; ohne CSRF → abgewiesen; Spiegel/Wartung → abgewiesen wie die Schwesterroute `/core/settings/terminal`.

**T4 Servernamen der Felder (Claude).** Eigener Server über den Hostnamen, Partner über die pdh-ha-Kennung – stimmt nur ohne `pdh-ha --id`. Eine Quelle für beide (dieselbe Kennung, die pdh-ha für „aktiv“ meldet – passt zu T1). Ein Feld, das zu keinem bekannten Server gehört, wird nicht still verworfen: Fehlermeldung.

## Klein, mit erledigen

- **K1 Herkunft hinter Proxys robuster (Codex):** `originAddr` bei Loopback-Absender: alle `X-Forwarded-For`-Zeilen (`r.Header.Values`) zusammennehmen und den rechtesten Eintrag nehmen. Tests: zwei Headerzeilen; Kette „gefälscht, echt“ → echt. Zusätzlich ein Test am Karten-Endpunkt (Schalter „Karten nur über das Tailnet“ an): Loopback mit XFF aus dem Firmennetz und vorgegebener Tailnet-Adresse in einer früheren Position → abgewiesen.
- **K2 Spiegel:** das Schreiben von `terminal.tailnet_seen.<Gerät>` am Spiegel überspringen (wie andere Schreibwege am Spiegel); Fehler dabei nur protokollieren, die Antwort bleibt 200. Löschen der Zeile, wenn das Gerät gelöscht/entkoppelt wird.
- **K3 Handbuch:** den Befehl `sudo tailscale serve --bg --https=443 http://localhost:8090` mit Prüfung (`sudo tailscale serve status`) und Ausschalten (`sudo tailscale serve --https=443 off`) in „So geht's“-Form; Hinweis: nie `funnel`, Ziel nicht der nginx auf 443; die veraltete Beschreibung „LAN zuerst“ davor berichtigen; „ohne Port“ stimmt mit der Prüfung überein (`:443` wird angenommen und entfernt – so schreiben).
- **K4 Gestaltung/Texte:** feste `12px` in der Einstellungskarte durch Token (`--fs-*`, `--sp-*`) ersetzen; neue Oberflächentexte über i18n wie die Nachbarn (en/mk/ro/tr).
- **K5 Leitstand:** `global_dashboard.gohtml` bindet `pdh-camera.js` nicht ein – einbinden, falls dort Foto-Tasten mit `data-needs-camera` vorkommen; sonst Ruling im Bericht.
- **K6 URL-Tests:** Punkt am Ende, IDN/Unicode, Leerzeichen in der Mitte, `:443`.
- **K7 AGENTS.md:** Punkt „Term 3“ hat die Nummer 52 (doppelt) → nächste freie Nummer am Ende der Liste (vorläufig; beim Merge neu).

## Geparkt (Rulings)

- Kamera-Erkennung bis zum Neuladen zwischengespeichert, Tasten bis zur ersten Prüfung sichtbar – Ruling: so lassen; eine Kamera wird an einem Terminal selten zur Laufzeit angesteckt, die Seite lädt bei jeder Anmeldung neu. Kosten: eine später angesteckte Kamera erscheint erst nach dem Neuladen.
- Jeder `*.ts.net`-Name (auch fremdes Tailnet) wird angenommen – Ruling: nur Administratoren mit `system.manage_users` tragen ihn ein. Kosten: Tippfehler in ein fremdes Tailnet → Terminal fällt aufs Firmennetz zurück.
