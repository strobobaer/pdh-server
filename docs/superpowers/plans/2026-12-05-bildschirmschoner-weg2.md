# Bauplan: Bildschirmschoner Weg 2 – Windows-Bildschirmschoner (Paket 2, vorläufig 0.82.114)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or
> superpowers:executing-plans to implement this plan task-by-task.

**Voraussetzung: Weg 1 ist auf `main`** (Plan `docs/superpowers/plans/2026-12-05-bildschirmschoner-weg1.md`,
vorläufig 0.82.113, Migration 256) und damit 0.82.112 („Anmeldung absichern“: `requestOrigin`, Bremse). Vorher nicht
beginnen. Der Bau-Zeitpunkt ist noch nicht entschieden. Vor Aufgabe 1 die Liste „Erwartete Schnittstellen aus Weg 1“
(unten) gegen den gebauten Stand abgleichen und Abweichungen hier nachtragen. Versions- und Migrationsnummern sind
**vorläufig** (0.82.114, Migration 257); beim Bau gegen `origin/main` neu vergeben. Die fünf Fragen der Planung hat der
Anwender am 05.12.2026 entschieden (Abschnitt „Vom Anwender entschieden“); der Plan ist danach ausgerichtet.

**Goal:** Ein Windows-PC zeigt als Bildschirmschoner (`pdh-bildschirmschoner.scr`) die freigegebenen Folien seines
Schoner-Profils – nur lesend, nur die Abteilung des Profils samt Unterabteilungen, auch ohne offenes PDH. Die Firma
verteilt ihn mit einem Verteilcode, sieht alle PCs in einer Liste und kann jeden einzeln sperren.

**Architecture:** Ein kleines Go-Programm `cmd/pdh-schoner` mit WebView2 (`github.com/wailsapp/go-webview2`, reines
Go, ohne cgo) wird beim Serverbau für Windows mitgebaut. Der PC koppelt sich mit einem Verteilcode
(`POST /schoner/pc/koppeln`) und bekommt ein eigenes Gerätegeheimnis (Zeile in `terminal_devices` mit
`client_kind = 'schoner-pc'`, Benutzer = Systembenutzer des Profils). Bei jedem Start tauscht das Programm das
Geheimnis gegen einen **Schoner-Ausweis aus Weg 1** (`POST /schoner/pc/anmelden`, `saverPass` mit
`Device = "pc:<Gerät>"`), setzt ihn als Sitzungs-Cookie `pdh_saver` in WebView2 und öffnet `/schoner?pc=1` – dieselbe
Seite, dieselben `slides.json`- und Bildwege wie Weg 1. Eine Sperrliste im Programm lässt nur `/schoner…`, `/vendor…`
und die vom Server genannten Folienquellen zu. Das Geheimnis bleibt im Programm (DPAPI), nie in der Seite.

**Tech Stack:** Go 1.27, chi, PostgreSQL (pgx), JWT HS256 (Ausweis aus Weg 1), WebView2 über
`github.com/wailsapp/go-webview2` (MIT), `golang.org/x/sys/windows` (DPAPI, Registry, WinVerifyTrust, Win32),
`github.com/tc-hib/winres` (nur zum Erzeugen der Ressourcen-Datei).

**Spec:** `docs/superpowers/specs/2026-12-05-bildschirmschoner-design.md` (Abschnitte 4, 6, 8; Inhalte 5.7)

**Prototyp (05.12.2026, wegwerfbar, Ergebnis im Scratchpad der Planungssitzung):** Go + `go-webview2` v1.0.23 ergibt
eine `.scr` von 6,1 MB (amd64) ohne Zusatzinstallation; belegt: `/s` mit einem Fenster je Bildschirm (2 Bildschirme,
100 % und 150 %), `/c` mit eingebetteter Seite, `/p <HWND>` als Kindfenster in fremdem Prozess, Ende bei Eingabe über
`GetLastInputInfo` (auch wenn WebView2 den Fokus hat) plus Skript in der Seite, Sperrliste (`/tickets` erreicht den
Server nie), Ausweis als HttpOnly-Cookie per Cookie-Verwaltung (im Skript unsichtbar), Start auf einem unsichtbaren
zweiten Desktop. Nicht geprüft: echter Start durch Windows, Signatur, Ressourcen (Name in der Auswahlliste).

## Vom Anwender entschieden (05.12.2026)

1. **Signierte Datei: A.** Das Programm hat eine eigene Versionsnummer (`internal/schoner.ProgramVersion`), die nur
   steigt, wenn sich der Bildschirmschoner selbst ändert. Die Firma lädt die Datei einmal herunter, signiert sie mit
   dem Firmenzertifikat und lädt sie im PDH hoch; die PCs holen sich die signierte Fassung selbst (Aufgaben 6, 7, 10, 14).
2. **Windows-Einstellungen: C.** Das Programm setzt **nichts** in Windows – weder Wartezeit noch „Bei Reaktivierung
   Anmeldeseite anzeigen“ noch die Auswahl des Bildschirmschoners (`SCRNSAVE.EXE`); kein `SystemParametersInfo`, kein
   Schreiben unter `Control Panel\Desktop`. Das regelt die IT per Gruppenrichtlinie; das Handbuch nennt die sinnvollen
   Richtlinien (Aufgaben 7, 13, 15). Wächter `TestNoWindowsSettingsWritten` (Aufgabe 13). Abnahme: „PC ist nach dem
   Schoner gesperrt – per Richtlinie“ (Aufgabe 15).
3. **Verbindung: A.** Nur https. http nur im **Laborbetrieb**: ein Schalter, den es nur im Laborbau gibt
   (`-tags schonerlabor`, Konstante `laborBuild`); im Auslieferungsstand ist er aus und nicht einschaltbar
   (Aufgaben 10–13, Wächter `TestShippedBuildHTTPSOnly`).
4. **Verteilcodes und PCs verwalten: A.** Mit dem Recht „Bildschirmschoner für Windows“ (`screensaver.windows`) für
   Profile der eigenen Abteilung samt Unterabteilungen; Profil „Allgemein“ (ohne Abteilung) nur mit dem Recht überall
   (Aufgaben 3, 7).
5. **PCs ohne Kontakt: A.** Nach 180 Tagen ohne Kontakt sperrt der nächtliche Lauf den PC automatisch; er bleibt in der
   Liste sichtbar („gesperrt – 180 Tage ohne Kontakt“) und lässt sich mit einem neuen Verteilcode wieder koppeln
   (Aufgaben 1, 8).

Folge aus 2 (vom Entwurf 6.7 abweichend, Festlegung 17): „Für mich ablegen“ in `/c` kopiert nur die Datei nach
`%LOCALAPPDATA%\Programs\PDH\` und zeigt sie im Explorer mit dem Hinweis „Rechtsklick → Installieren“ – Windows selbst
trägt den Schoner dann für die Person ein. Ohne diesen Schritt der Person oder eine Richtlinie der IT („Bestimmten
Bildschirmschoner erzwingen“ mit dem Pfad der Datei) startet Windows den Schoner nicht.

## Erwartete Schnittstellen aus Weg 1

Stand: Plan Weg 1 (`docs/superpowers/plans/2026-12-05-bildschirmschoner-weg1.md`). Nach dem Bau von Weg 1 abgleichen;
ändert sich ein Name oder eine Signatur, die betroffenen Aufgaben hier anpassen.

| Was | Name / Signatur | Datei (Weg 1) | genutzt in |
|---|---|---|---|
| Migration | `256_screensaver` (Tabelle `screensaver_profiles` mit `system_user_id`, `department_id`, `is_default`; Rolle `bildschirmschoner`) | `migrations/256_screensaver.up.sql` | A1, A3 |
| Profil | `type saverProfile struct{ ID, Name, DepartmentID, DepartmentName, SystemUserID string; IsDefault bool; … }` | `internal/web/screensaver_profiles.go` | A3–A8 |
| Profile lesen | `listSaverProfiles(ctx) ([]saverProfile, error)`, `saverProfileByID(ctx, id)`, `defaultSaverProfile(ctx)` | `internal/web/screensaver_profiles.go` | A3, A5, A7 |
| Profile ändern | `createSaverProfile(ctx, name, deptID, by)`, `deleteSaverProfile(ctx, id, by) error` (wird um das Umhängen der PCs erweitert) | `internal/web/screensaver_profiles.go` | A5, Tests |
| Schutz Schoner-Benutzer | `saverUserGuard(next)`, `isSaverUser(ctx, uid)` | `internal/web/screensaver_profiles.go` | A2 (unverändert) |
| Betrachter | `saverViewer(ctx, p saverProfile, inside bool) (slideViewer, error)`, `buildSlidesDoc(ctx, v) (terminalSlidesDoc, error)` | `internal/web/slide_viewer.go`, `terminal_global.go` | A5 (`saverAllowPrefixes`) |
| Einstellungen | `currentSaverSettings(ctx) saverSettings` (Schalter `screensaver.on`) | `internal/web/screensaver_settings.go` | A5 |
| Ausweis | `saverPassCookie = "pdh_saver"`, `saverPassScope = "schoner"`, `type saverPass struct{ Device, LockUser, LockFP string; LockUntil, Exp time.Time }`, `issueSaverPass(p) (string, error)`, `parseSaverPass(raw) (saverPass, bool)`, `saverPassFrom(r) (saverPass, bool)` | `internal/web/screensaver_pass.go` | A5, A6 |
| Wege `/schoner` | `saverPublicPath(p string) bool`, `saverProfileFor(r) (saverProfile, string)`, `SaverPage`, `SaverSlidesJSON`, `SaverSlideImage`, `saverDocCache` (Schlüssel Profil\|Zone) | `internal/web/screensaver.go` | A4, A5, A6 |
| Geräte-Cookie Browser | `saverDeviceCookie = "pdh_saver_device"` | `internal/web/screensaver_device.go` | A5 (Browser-Zweig von `saverPassProfile`) |
| Zuordnungs-Recht | `permSaverAssign`, `recordDeptQuery["screensaver_profile"]` | `internal/web/screensaver_device.go`, `perm_gate.go` | A3, A7 |
| Seite | `saverPageData{…}` (bekommt `PC bool`), Vorlage `screensaver.gohtml`, Skript `pdh-schoner.js` mit `swallowWake`, `wakeAllowed` | `web/templates/screensaver.gohtml`, `web/static/ui/pdh-schoner.js` | A5 |
| Spiegel | `mirrorAllowedWrite` kennt `/schoner/start` | `internal/web/mirror.go` | A4, A5 |
| Test-Hilfen | `e.saverH()`, `e.saverSlide(kind, released, infra)`, `e.setting(k, v)`, `saverReq(method, path, body, cookies…)`, `cookieOf(w, name)`, `TestSaverRoutesWired`, `TestSaverPageRender`, `TestSaverWakeSwallow` | `internal/web/*_test.go` aus Weg 1 | A2–A7 |
| Aus dem Bestand (nicht Weg 1) | `newDeviceSecret`, `hashDeviceSecret`, `deviceActiveSQL`, `deviceByID`, `newDeviceCache`, `terminalFailLimit`, `newFailLimiter`, `pairingAlphabet`, `normalizePairingCode`, `validDeviceName`, `dataNetClientDir`, `h.requestOrigin(r).Zone()` (0.82.112), `h.hasPermRec`, `h.stockPermAll`, `StartArchiveScheduler`/`archiveTick` | `internal/web/terminal_*.go`, `datanet_pages.go`, `archive_job.go` u. a. | A2–A9 |

## Global Constraints

- „Ein Windows-Bildschirmschoner (`.scr`) zeigt die Folienschau seines Profils, auch ohne offenes PDH.“
- „Beide Wege zeigen **nur freigegebene Folien** der Abteilung des Profils samt Unterabteilungen und lesen nur.“
- „Der Schoner zeigt nicht freigegebene Inhalte oder Daten außerhalb der Abteilung seines Profils.“ (darf nicht passieren)
- „Ein Gerät außerhalb des Firmennetzes bekommt Abteilungsdaten oder eine Sitzung ohne Ablauf (Regel aus 0.82.112).“ (darf nicht passieren)
- „**A (empfohlen): kleines Go-Programm mit WebView2** (z. B. `go-webview2`, ohne cgo), beim Serverbau mit `GOOS=windows` mitgebaut“
- „**A (empfohlen): gekoppeltes Gerät** wie ein Infobildschirm-Terminal – vorhanden (Kopplungscode, Gerätegeheimnis, Sperren je Gerät), nur lesen, nie Karte oder Namensauswahl; das Gerät gehört zu einem Schoner-Profil.“
- „Die Kopplungen hängen am Systembenutzer des Profils (Abschnitt 4) – ein PC gehört damit zu genau einem Profil; Profil wechseln heißt neu koppeln (oder Umhängen des Geräteeintrags in der Liste). Jeder PC hat ein **eigenes Gerätegeheimnis** und ist einzeln sperrbar.“
- „**Verteilcode:** gilt für höchstens 50 PCs und 24 Stunden, nur aus dem Firmennetz, ist jederzeit zurückziehbar, das Profil wird beim Erzeugen gewählt; er legt beim ersten Start jedes PCs einen eigenen Geräteeintrag mit eigenem Geheimnis an, jeder PC bleibt einzeln sperrbar.“
- „Seite Verwaltung → „Bildschirmschoner für Windows“ (Recht `screensaver.windows`): Download, Anleitung, Liste der PCs mit Profil, Version, zuletzt gesehen.“
- „nur freigegebene Folien, nur lesen, keine Karte, keine Anmeldung, kein Öffnen von Vorgängen. Jede Maus-/Tastatureingabe beendet das Programm; danach greift die Windows-Sperre“
- „Koppeln und Geräteanmeldung nur aus Netzen „innerhalb“; außerhalb zeigt der Schoner die Ersatzseite. Gesperrte oder entfernte Geräte → 401 → „Gerät nicht mehr gekoppelt“. Fehlversuche über `terminalFailLimit`.“
- „Eingebaute Ersatzseite (Uhr, Logo, „PDH nicht erreichbar – neuer Versuch in 60 s“); keine Daten auf der Platte außer dem Bild-Zwischenspeicher von WebView2.“
- „Vorgabe: auf jedem Bildschirm die Folienschau; in `/c` umschaltbar auf „nur Hauptbildschirm“.“
- „Installation je Benutzer ohne Adminrechte (`%LOCALAPPDATA%\Programs\PDH\`, Eintrag `HKCU\Control Panel\Desktop\SCRNSAVE.EXE`), für die IT Anleitung per Gruppenrichtlinie.“ – **eingeschränkt durch Entscheidung 2:** Das Programm kopiert nur die Datei; den Eintrag macht Windows („Rechtsklick → Installieren“) oder die IT per Richtlinie, nie das Programm.
- Entscheidung 1 (Anwender 05.12.2026): „eigene Versionsnummer des Programms, die nur steigt, wenn sich der Bildschirmschoner selbst ändert; einmal herunterladen, mit dem Firmenzertifikat signieren, im PDH hochladen; die PCs holen sich die signierte Fassung selbst.“
- Entscheidung 2 (Anwender 05.12.2026): „das Programm setzt NICHTS (weder Wartezeit noch „Anmeldeseite bei Reaktivierung“); das regelt die IT per Gruppenrichtlinie.“
- Entscheidung 3 (Anwender 05.12.2026): „nur https; http nur im Testbetrieb im Labor (klar als Schalter für das Labor benennen, im Auslieferungsstand aus).“
- Entscheidung 4 (Anwender 05.12.2026): „wer das Recht „Bildschirmschoner für Windows“ hat, für Profile seiner Abteilung; Profil „Allgemein“ nur mit dem Recht überall.“
- Entscheidung 5 (Anwender 05.12.2026): „nach 180 Tagen automatisch sperren (in der Liste sichtbar, mit neuem Code wieder koppelbar).“
- „neuere Fassung über die Gerätesitzung laden, Prüfsumme und Signatur prüfen, beim nächsten Start tauschen. Bei Installation durch die IT (Programmordner) nur Hinweis in der PC-Liste. Ohne WebView2 Hinweis in `/c`.“
- „Das Programm wird mit dem Code-Signing-Zertifikat der Firma signiert; unsigniert nur zum Testen.“ – „Ohne Signatur gibt es kein Selbst-Update; dann zeigt das PDH in der PC-Liste und auf der Download-Seite den Hinweis „Neue Version verfügbar““
- „`screensaver.windows` (neu) | Windows-Schoner einrichten, PCs koppeln, Profil zuordnen, entfernen | System & Sicherheit | Rollen mit `system.manage_users` überall“
- „Paket 2 – `screensaver.windows`, Spalte `terminal_devices.client_kind` (das Profil eines PCs ergibt sich aus dem Systembenutzer seiner Kopplung).“
- „Kein neuer Bereich, daher kein `.admin`-Recht; Entfernen eines Geräts ist eine Rücknahme der Zuordnung, kein endgültiges Löschen von Daten.“
- „Abnahme an einem echten Windows-PC mit zwei Bildschirmen und Sperre bei Reaktivierung.“
- Weg 1 (Plan, Festlegung 18): „`slideViewer` und `saverProfile.SystemUserID` sind so gebaut, dass ein gekoppelter PC später mit dem Systembenutzer seines Profils rechnet; `saverPassFrom` und `saverProfileFor` hängen nicht am Browser-Rahmen.“ – Weg 2 baut **keine** eigenen Folienwege und keinen eigenen Ausweis.
- Projektregeln (AGENTS.md): neues Recht per Migration mit Abteilungsebene und an die Rollen, die es bisher still durften; `hasPermRec` an Datensätzen; Farben, Abstände, Ecken nur aus `tokens.css`; Texte über `pdhT` und `web/i18n/{en,ro,tr,mk}.json`; Fehlertexte über `database.UserError`/`response.Fail`; Handbuch und `CHANGELOG.md` im selben Schritt; Go und Bibliotheken auf neuestem Stand; Commits deutsch, ohne Attribution; keine internen Adressen und keine Zugangsdaten in Dateien des Repositorys.

## Review Focus

1. **PC-Geheimnis als volle Sitzung:** `POST /terminal/geraet` stellt für ein Terminal ein 10-Jahres-Token aus. Ein
   PC-Geheimnis (liegt beim Benutzer, mit DPAPI lesbar) darf dort und an jedem anderen Terminal-Weg nie gelten.
   Einzige Stelle: `deviceActiveSQL` bekommt `AND d.client_kind = 'terminal'`. Test `TestPCSecretNeverTerminal`
   (Aufgabe 2).
2. **Verteilcode über 50:** Gleichzeitige Kopplungen dürfen das Limit nicht überschreiten – ein bedingtes
   `UPDATE … SET uses = uses + 1 WHERE uses < max_uses` in derselben Transaktion wie das Anlegen. Test mit 60
   gleichzeitigen Kopplungen in `TestSaverPCPair` (Aufgabe 4).
3. **Gesperrter PC mit noch gültigem Ausweis:** Der Ausweis eines PCs gilt bis zu 1 h. Jede Anfrage unter `/schoner`
   prüft deshalb das Gerät (Zwischenspeicher 30 s, beim Sperren sofort vergessen). Test `TestSaverPCRevokedPass`
   (Aufgabe 5).
4. **Signierte Datei austauschen:** Hochgeladen wird nur eine Datei, deren Authenticode-Hash dem eigenen Serverbau
   derselben Programmversion entspricht (gleicher Code, nur Signatur angehängt). Test
   `TestSaverPCProgramUpload` (Aufgabe 6). Am PC zusätzlich: Selbst-Update nur, wenn neue und laufende Datei vom
   selben Zertifikat signiert sind (Aufgabe 14).
5. **Sperrliste im Programm:** Alles außer `/schoner`, `/schoner/…`, `/vendor/…` des eigenen Servers und den vom Server
   genannten Folienquellen bekommt im Programm 403, auch Unterrahmen, `fetch` und Navigation; `..`, `%2e`, `%2f`,
   `user@`, http bei https-Server abgelehnt. Test `TestAllowList` (Aufgabe 10).
6. **http nur im Laborbau:** Im ausgelieferten Programm darf keine Einstellung, Richtlinie oder Seitennachricht http
   einschalten; nur der Bau mit `-tags schonerlabor` kennt `laborBuild = true`. Test `TestShippedBuildHTTPSOnly`
   (Aufgabe 10) und der Bauweg in `install_update.sh` ohne dieses Tag (Aufgabe 9).
7. **Keine Windows-Einstellungen schreiben:** Kein `SystemParametersInfo`, kein Schreiben unter
   `HKCU\Control Panel\Desktop` oder in andere Windows-Einstellungen; Registry nur lesen (Richtlinien) und eigene
   Dateien unter `%LOCALAPPDATA%`. Wächter `TestNoWindowsSettingsWritten` (Aufgabe 13).
8. **Automatisch sperren nach 180 Tagen:** nur PCs (`client_kind = 'schoner-pc'`), nie Terminals; Maßstab
   `COALESCE(last_seen_at, created_at)`; nicht am Spiegel und nicht in der Wartungssperre; der Grund ist in der Liste
   sichtbar. Test `TestSaverPCStaleLock` (Aufgabe 8).

## Dateistruktur

| Datei | Neu/geändert | Verantwortung |
|---|---|---|
| `migrations/257_screensaver_windows.up.sql` | neu | Recht, `client_kind`/`client_os`, Verteilcodes, signierte Programme |
| `internal/schoner/schoner.go` | neu | gemeinsame Teile Server ↔ Programm: `ProgramVersion`, JSON-Verträge, Pfade |
| `internal/core/pesign/pesign.go` | neu | Authenticode-Hash und „hat Signatur“ einer PE-Datei (ohne Windows) |
| `internal/web/terminal_devices.go`, `terminal_free.go` | geändert | Terminal-Wege nur für `client_kind = 'terminal'` |
| `internal/web/screensaver_pc_codes.go` | neu | Verteilcodes erzeugen, auflisten, zurückziehen |
| `internal/web/screensaver_pc_api.go` | neu | `/schoner/pc/koppeln`, `/anmelden`, `/abmelden`, `/programm`; PC-Prüfung |
| `internal/web/screensaver_pc_program.go` | neu | Serverbau finden, signierte Datei hochladen/ausliefern |
| `internal/web/screensaver_pc_admin.go`, `web/templates/saver_windows.gohtml` | neu | Seite „Bildschirmschoner für Windows“ |
| `internal/web/screensaver_pc_stale.go`, `archive_job.go` | neu / geändert | PCs nach 180 Tagen ohne Kontakt sperren (im nächtlichen Lauf) |
| `internal/web/screensaver.go`, `screensaver_profiles.go` | geändert | Profil aus PC-Ausweis (`saverPassProfile`), PCs beim Löschen eines Profils auf die Vorgabe |
| `web/templates/screensaver.gohtml`, `web/static/ui/pdh-schoner.js` | geändert | `?pc=1`: kein Aufwecken, kein Wach halten |
| `internal/web/handler.go`, `mirror.go`, `perm_gate.go`, `nav.go`, `ribbon.go`, `page_templates.go`, `help.go` | geändert | Routen, Spiegel, Gate, Menü, Vorlage, Kapitel |
| `web/templates/help.gohtml`, `widgets/help_figures.gohtml`, `web/i18n/*.json` | geändert | Handbuch, Skizze, Übersetzungen |
| `install_update.sh`, `Dockerfile`, `Makefile`, `cmd/update-agent/update_test.go` | geändert | `.scr` beim Serverbau mitbauen |
| `cmd/pdh-schoner/main.go`, `main_other.go`, `args.go`, `allow.go` | neu | Aufrufarten, Sperrliste, Einstieg (Windows), Hinweis auf anderen Systemen |
| `cmd/pdh-schoner/labor_on.go`, `labor_off.go` | neu | Laborschalter `laborBuild` (nur mit `-tags schonerlabor`: http, kleines Fenster, höchstens 5 s) |
| `cmd/pdh-schoner/config.go`, `config_windows.go` | neu | Einstellungen, Geheimnis mit DPAPI, Gruppenrichtlinie |
| `cmd/pdh-schoner/client.go` | neu | Gespräch mit dem PDH (koppeln, anmelden, abmelden, Programm) |
| `cmd/pdh-schoner/show.go`, `show_windows.go`, `webview_windows.go`, `win_windows.go`, `pages/*.html` | neu | `/s`, `/p`, Fenster je Bildschirm, WebView2-Hülle, Ersatzseiten |
| `cmd/pdh-schoner/dialog_windows.go`, `install.go`, `install_windows.go`, `pages/einstellungen.html` | neu | `/c`, Datei für die Person ablegen/entfernen (ohne Windows-Einstellungen) |
| `cmd/pdh-schoner/update.go`, `trust_windows.go` | neu | Selbst-Update mit Signaturprüfung |
| `cmd/pdh-schoner/winres/`, `cmd/pdh-schoner/rsrc_windows_amd64.syso`, `cmd/pdh-schoner/QUELLSTAND` | neu | Name/Symbol/Versionsangaben; Wächter „Programm geändert → Version anheben“ |

---

## Teil A – Server

### Aufgabe 1: Migration – Recht, PC-Geräte, Verteilcodes, signierte Programme

**Files:**
- Create: `migrations/257_screensaver_windows.up.sql`
- Modify: `migrations/checksums.txt`
- Test: `internal/web/screensaver_windows_migration_integration_test.go`

**Interfaces:**
- Consumes: `pdh_uuid_v7()`, `permissions`, `role_permissions(role_id, permission_id, department_id)`, `terminal_devices`, `screensaver_profiles` (Weg 1).
- Produces: Recht `screensaver.windows` (Kategorie „System & Sicherheit“) bei jeder Rolle mit `system.manage_users` in derselben Abteilungsebene; Spalten `terminal_devices.client_kind TEXT NOT NULL DEFAULT 'terminal' CHECK (client_kind IN ('terminal','schoner-pc'))`, `terminal_devices.client_os TEXT` und `terminal_devices.revoked_reason TEXT` (`hand` | `selbst` | `ohne-kontakt`); Tabellen `screensaver_pc_codes(id, code_sha256, profile_id, max_uses, uses, expires_at, revoked_at, created_by, created_at)` und `screensaver_pc_programs(version, sha256, size, data, uploaded_by, uploaded_at)`.

- [ ] **Schritt 1: Fehlschlagender Test**

```go
//go:build integration

package web

import "testing"

func TestScreensaverWindowsMigration(t *testing.T) {
	e := newATEnv(t)
	if n := mustInt(e, `SELECT count(*) FROM permissions WHERE key = 'screensaver.windows' AND category = 'System & Sicherheit'`); n != 1 {
		t.Fatalf("Recht: %d, want 1", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_users'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'screensaver.windows'
		WHERE x.role_id = rp.role_id AND (x.department_id IS NULL OR x.department_id = rp.department_id))`); n != 0 {
		t.Fatalf("%d Rollen mit system.manage_users ohne screensaver.windows", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE client_kind <> 'terminal'`); n != 0 {
		t.Fatalf("%d bestehende Geräte nicht als Terminal markiert", n)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind)
		SELECT system_user_id, 'x', 'mig-'||gen_random_uuid(), 'anderes' FROM screensaver_profiles WHERE is_default`); err == nil {
		t.Fatal("unbekannte Geräteart angenommen")
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO terminal_devices (user_id, name, secret_sha256, revoked_reason)
		SELECT system_user_id, 'x', 'mig-'||gen_random_uuid(), 'irgendwas' FROM screensaver_profiles WHERE is_default`); err == nil {
		t.Fatal("unbekannter Sperrgrund angenommen")
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO screensaver_pc_codes (code_sha256, profile_id, max_uses, expires_at)
		SELECT 'x', id, 51, NOW() + interval '1 hour' FROM screensaver_profiles WHERE is_default`); err == nil {
		t.Fatal("Verteilcode für 51 PCs angenommen")
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO screensaver_pc_codes (code_sha256, profile_id, max_uses, expires_at)
		SELECT 'y', id, 10, NOW() + interval '25 hours' FROM screensaver_profiles WHERE is_default`); err == nil {
		t.Fatal("Verteilcode über 24 Stunden angenommen")
	}
}
```

- [ ] **Schritt 2: Test läuft rot** – in Git Bash im Arbeitsordner des Baus, `PDH_TEST_DSN` zeigt auf die
  Labor-Datenbank `pdh_test` (Wert wie in den übrigen Plänen, hier nicht wiederholt):
  `go test -tags integration ./internal/web -run 'TestScreensaverWindowsMigration' -count=1`.
  Erwartet: FAIL (Recht fehlt).

- [ ] **Schritt 3: Migration schreiben**

```sql
-- 257_screensaver_windows.up.sql (vorläufige Nummer)
-- Bildschirmschoner Weg 2 (0.82.114): Recht, PCs als eigene Geräteart, Verteilcodes, signierte Programmdateien.

INSERT INTO permissions (key, label, category) VALUES
    ('screensaver.windows', 'Bildschirmschoner für Windows einrichten und PCs verwalten', 'System & Sicherheit')
ON CONFLICT (key) DO NOTHING;

-- Wer bisher Geräte koppeln durfte (system.manage_users), darf es auch für PCs – gleiche Abteilungsebene
INSERT INTO role_permissions (role_id, permission_id, department_id)
SELECT rp.role_id, p.id, rp.department_id FROM role_permissions rp
  JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.manage_users'
  CROSS JOIN permissions p WHERE p.key = 'screensaver.windows'
ON CONFLICT (role_id, permission_id) DO UPDATE SET department_id = NULL WHERE EXCLUDED.department_id IS NULL;

ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS client_kind TEXT NOT NULL DEFAULT 'terminal';
ALTER TABLE terminal_devices DROP CONSTRAINT IF EXISTS terminal_devices_client_kind_check;
ALTER TABLE terminal_devices ADD CONSTRAINT terminal_devices_client_kind_check CHECK (client_kind IN ('terminal', 'schoner-pc'));
ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS client_os TEXT;
-- Grund einer Sperre, sichtbar in der PC-Liste (Entscheidung 5): von Hand, vom PC selbst, 180 Tage ohne Kontakt
ALTER TABLE terminal_devices ADD COLUMN IF NOT EXISTS revoked_reason TEXT;
ALTER TABLE terminal_devices DROP CONSTRAINT IF EXISTS terminal_devices_revoked_reason_check;
ALTER TABLE terminal_devices ADD CONSTRAINT terminal_devices_revoked_reason_check
    CHECK (revoked_reason IS NULL OR revoked_reason IN ('hand', 'selbst', 'ohne-kontakt'));
CREATE INDEX IF NOT EXISTS terminal_devices_kind ON terminal_devices (client_kind);

CREATE TABLE IF NOT EXISTS screensaver_pc_codes (
    id          UUID PRIMARY KEY DEFAULT pdh_uuid_v7(),
    code_sha256 TEXT NOT NULL UNIQUE,
    profile_id  UUID NOT NULL REFERENCES screensaver_profiles(id) ON DELETE CASCADE,
    max_uses    INT NOT NULL CHECK (max_uses BETWEEN 1 AND 50),
    uses        INT NOT NULL DEFAULT 0 CHECK (uses >= 0 AND uses <= max_uses),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (expires_at <= created_at + interval '24 hours')
);
CREATE INDEX IF NOT EXISTS idx_screensaver_pc_codes_profile ON screensaver_pc_codes (profile_id);

-- Signierte Fassungen des Programms (je Programmversion); die Datei liegt in der Datenbank, damit beide Server sie haben
CREATE TABLE IF NOT EXISTS screensaver_pc_programs (
    version     TEXT PRIMARY KEY CHECK (version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    sha256      TEXT NOT NULL,
    size        BIGINT NOT NULL CHECK (size > 0 AND size <= 33554432),
    data        BYTEA NOT NULL,
    uploaded_by UUID REFERENCES users(id) ON DELETE SET NULL,
    uploaded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

Danach `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen -count=1`.

- [ ] **Schritt 4: Grün** – Befehl aus Schritt 2 mit `-run 'TestScreensaverWindowsMigration|TestMigrationsFrozen|TestUUIDv7Policy'` über `./internal/web ./pkg/database`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Migration mit Recht, PC-Geräten und Verteilcodes (0.82.114)"`

---

### Aufgabe 2: Terminal-Wege schließen PCs aus

**Files:**
- Modify: `internal/web/terminal_devices.go` (`deviceActiveSQL`, `loadTerminalDevices`), `internal/web/terminal_free.go` (Zeile mit `EXISTS (SELECT 1 FROM terminal_devices …)`)
- Test: `internal/web/screensaver_pc_terminal_integration_test.go`

**Interfaces:**
- Produces:
```go
const pcClientKind = "schoner-pc"
// deviceActiveSQL = `d.revoked_at IS NULL AND d.client_kind = 'terminal' AND u.active AND u.is_system_user`
// loadTerminalDevices: nur client_kind = 'terminal'
```

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestPCSecretNeverTerminal(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcTermAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Terminal "+e.sfx, e.dept("PCTerm"), admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	secret, _ := newDeviceSecret()
	dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind)
		VALUES ($1::uuid, 'PC Halle', $2, 'schoner-pc') RETURNING id::text`, p.SystemUserID, hashDeviceSecret(secret))
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_devices WHERE id = $1::uuid`, dev) })

	// Geräteanmeldung des Terminals: kein Token, keine Cookies
	r := httptest.NewRequest("POST", "/terminal/geraet", strings.NewReader("secret="+url.QueryEscape(secret)))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "10.20.30.5:5000"
	w := httptest.NewRecorder()
	h.TerminalDeviceLogin(w, r)
	if w.Code != http.StatusForbidden || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("/terminal/geraet mit PC-Geheimnis: %d", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute) // Fehlversuch nicht in andere Tests tragen
	// Bearer an der Terminal-Schnittstelle
	r = httptest.NewRequest("GET", "/api/terminal/v1/device", nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	r.RemoteAddr = "10.20.30.5:5000"
	w = httptest.NewRecorder()
	h.TerminalDeviceAPI(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("Terminal-API mit PC-Geheimnis: %d, want 401", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute)
	if _, active, err := h.deviceByID(e.ctx, dev); err != nil || active {
		t.Fatalf("deviceByID: aktiv=%v err=%v", active, err)
	}
	rows, err := h.loadTerminalDevices(e.ctx, p.SystemUserID)
	if err != nil || len(rows) != 0 {
		t.Fatalf("PC in der Terminal-Liste: %d %v", len(rows), err)
	}
}
```

- [ ] **Schritt 2: Rot** – `go test -tags integration ./internal/web -run 'TestPCSecretNeverTerminal' -count=1`. Erwartet: FAIL (`/terminal/geraet` 303).
- [ ] **Schritt 3: Umsetzung** – `deviceActiveSQL` wie oben (die Konstante ist laut Kommentar die einzige
  Definition, wann eine Kopplung gilt; damit sind `TerminalDeviceLogin`, `terminalBearer`, `deviceByID` und die
  Gerätesitzungen abgedeckt). `loadTerminalDevices` und die Abfrage in `terminal_free.go` mit
  `client_kind = 'terminal'`. `movePreviousDevice` bleibt (verlangt Kennung **und** Geheimnis; ein PC kann so nur
  durch sich selbst ersetzt werden).
- [ ] **Schritt 4: Grün** – derselbe Befehl plus `-run 'TestTerminal'` (Integration und ohne Tag). Erwartet: PASS (bekannt rote Terminal-Tests aus AGENTS.md vorher und nachher gleich).
- [ ] **Schritt 5: Commit** – `git commit -m "Terminal: Kopplungen gelten nur für Terminals, nie für Bildschirmschoner-PCs"`

---

### Aufgabe 3: Verteilcodes

**Files:**
- Create: `internal/web/screensaver_pc_codes.go`
- Modify: `internal/web/perm_gate.go` (`recordDeptQuery` für `screensaver_pc_code`, `screensaver_pc`)
- Test: `internal/web/screensaver_pc_codes_integration_test.go`

**Interfaces:**
- Consumes: `pairingAlphabet`, `normalizePairingCode`, `saverProfileByID`, `h.requestOrigin(r).Zone()`, `h.addHistory`.
- Produces:
```go
const permSaverWindows = "screensaver.windows"
const pcCodeLen = 12        // angezeigt XXXX-XXXX-XXXX (60 Bit)
const pcCodeMaxUses = 50
const pcCodeMaxHours = 24
type pcCode struct {
	ID, ProfileID, ProfileName string
	MaxUses, Uses              int
	ExpiresAt                  time.Time
	Revoked, Expired           bool
}
func newPCCode() (string, error)
func formatPCCode(c string) string
func hashPCCode(c string) string // hex(sha256("pdh-schoner-code:"+normalisiert))
func (h *Handler) createPCCode(ctx context.Context, profileID string, maxUses, hours int, by string) (code, id string, err error)
func (h *Handler) revokePCCode(ctx context.Context, id, by string) error
func (h *Handler) listPCCodes(ctx context.Context, profileIDs []string) ([]pcCode, error) // offene und die letzten 7 Tage
// recordDeptQuery["screensaver_pc_code"] = SELECT sp.department_id FROM screensaver_pc_codes c JOIN screensaver_profiles sp ON sp.id = c.profile_id WHERE c.id = $1
// recordDeptQuery["screensaver_pc"] = SELECT sp.department_id FROM terminal_devices d JOIN screensaver_profiles sp ON sp.system_user_id = d.user_id WHERE d.id = $1 AND d.client_kind = 'schoner-pc'
```

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestSaverPCCodeLifecycle(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcCodeAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Code "+e.sfx, e.dept("PCCode"), admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	code, id, err := h.createPCCode(e.ctx, p.ID, 50, 24, admin)
	e.must(err)
	if len(normalizePairingCode(code)) != pcCodeLen {
		t.Fatalf("Code %q", code)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_pc_codes WHERE id = $1::uuid AND code_sha256 = $2 AND max_uses = 50`, id, hashPCCode(code)); n != 1 {
		t.Fatal("Code nicht als Hash gespeichert")
	}
	for _, bad := range [][2]int{{0, 24}, {51, 24}, {10, 0}, {10, 25}} {
		if _, _, err := h.createPCCode(e.ctx, p.ID, bad[0], bad[1], admin); err == nil {
			t.Fatalf("Grenzen %v angenommen", bad)
		}
	}
	e.must(h.revokePCCode(e.ctx, id, admin))
	codes, err := h.listPCCodes(e.ctx, []string{p.ID})
	e.must(err)
	if len(codes) != 1 || !codes[0].Revoked {
		t.Fatalf("Liste: %+v", codes)
	}
}
```

- [ ] **Schritt 2: Rot** – `-run 'TestSaverPCCodeLifecycle'` (Integration). Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung** – Code aus `pairingAlphabet` (12 Zeichen, `crypto/rand`, `b % 32` ohne Verzerrung),
  Normalisieren wie Kopplungscodes; Grenzen 1–50 PCs, 1–24 h (Fehler als `database.UserError`-taugliche Texte);
  Verlauf `ref_type` `screensaver_pc_code` (`created`, `revoked`). Die Herkunftsprüfung „nur aus dem Firmennetz“ macht
  der Handler der Seite (Aufgabe 7), nicht diese Funktion.
- [ ] **Schritt 4: Grün** – derselbe Befehl. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Verteilcodes für bis zu 50 PCs und 24 Stunden"`

---

### Aufgabe 4: PC koppeln

**Files:**
- Create: `internal/schoner/schoner.go`, `internal/web/screensaver_pc_api.go`
- Modify: `internal/web/handler.go` (Routen), `internal/web/screensaver.go` (`saverPublicPath` um die PC-Wege), `internal/web/mirror.go`
- Test: `internal/schoner/schoner_test.go`, `internal/web/screensaver_pc_pair_integration_test.go`

**Interfaces:**
- Produces (gemeinsamer Vertrag, vom Programm mitbenutzt):
```go
package schoner

const ProgramVersion = "1.0.0"          // eigene Version des Windows-Programms (Festlegung 2)
const FileName = "pdh-bildschirmschoner.scr"
const (
	PathPair    = "/schoner/pc/koppeln"
	PathLogin   = "/schoner/pc/anmelden"
	PathLogout  = "/schoner/pc/abmelden"
	PathProgram = "/schoner/pc/programm"
	PathShow    = "/schoner?pc=1"
)
type PairRequest struct {                                       // json: code, name, version, os, prev_device_id, prev_secret
	Code, Name, Version, OS  string
	PrevDeviceID, PrevSecret string // freiwillig: frühere (z. B. gesperrte) Kopplung dieses PCs, wird ersetzt
}
type PairResponse struct{ DeviceID, Secret, Profile string }   // json: device_id, secret, profile
type LoginRequest struct{ Secret, Version, OS string }          // json: secret, version, os
type LoginResponse struct {
	Pass       string       `json:"pass"`
	Exp        int64        `json:"exp"`
	RenewAfter int          `json:"renew_after"` // Sekunden
	Profile    string       `json:"profile"`
	Server     string       `json:"server_version"`
	Allow      []string     `json:"allow"`       // zusätzliche Adress-Anfänge (Website-/Grafana-Folien)
	Program    *ProgramInfo `json:"program,omitempty"`
}
type ProgramInfo struct {
	Version, SHA256 string
	Size            int64
	Signed          bool
}
type ErrorResponse struct{ Error, Kind string } // kind: "code" | "aussen" | "spiegel" | "gesperrt" | "voll"
```
- Produces (Server):
```go
func (h *Handler) SaverPCPair(w http.ResponseWriter, r *http.Request) // POST /schoner/pc/koppeln
// saverPublicPath zusätzlich: PathPair, PathLogin, PathLogout, PathProgram
```

- [ ] **Schritt 1: Fehlschlagende Tests**

`TestContractJSON` (ohne Tag, `internal/schoner`): JSON-Namen der Strukturen wie oben (Rundreise
`json.Marshal`/`Unmarshal` mit festen Erwartungsstrings), `ProgramVersion` passt auf `^\d+\.\d+\.\d+$`.

```go
func pcPairReq(code, addr string) *http.Request {
	b, _ := json.Marshal(schoner.PairRequest{Code: code, Name: "PC Meisterbüro", Version: "1.0.0", OS: "Windows 11 26100"})
	r := httptest.NewRequest("POST", schoner.PathPair, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = addr
	return r
}

func TestSaverPCPair(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcPairAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Pair "+e.sfx, e.dept("PCPair"), admin)
	e.must(err)
	t.Cleanup(func() {
		e.exec(`DELETE FROM terminal_devices WHERE user_id = $1::uuid`, p.SystemUserID)
		_ = h.deleteSaverProfile(context.Background(), p.ID, admin)
	})
	code, _, err := h.createPCCode(e.ctx, p.ID, 50, 24, admin)
	e.must(err)
	// Von außen: abgelehnt, Code nicht verbraucht
	w := httptest.NewRecorder()
	h.SaverPCPair(w, pcPairReq(code, "192.0.2.1:5000"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("von außen: %d, want 403", w.Code)
	}
	// 60 gleichzeitig (verschiedene Quellen, damit die Bremse nicht greift): genau 50 Kopplungen
	var ok, full atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			h.SaverPCPair(w, pcPairReq(code, fmt.Sprintf("10.20.%d.%d:5000", 40+i/200, 1+i%200)))
			switch w.Code {
			case http.StatusOK:
				ok.Add(1)
			case http.StatusConflict:
				full.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 50 || full.Load() != 10 {
		t.Fatalf("gekoppelt %d, voll %d; want 50/10", ok.Load(), full.Load())
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE user_id = $1::uuid AND client_kind = 'schoner-pc' AND revoked_at IS NULL`, p.SystemUserID); n != 50 {
		t.Fatalf("PC-Einträge: %d", n)
	}
	if n := mustInt(e, `SELECT count(DISTINCT secret_sha256) FROM terminal_devices WHERE user_id = $1::uuid`, p.SystemUserID); n != 50 {
		t.Fatal("Geheimnisse nicht je PC verschieden")
	}
	// Antwort: Geheimnis nur im Körper, nie als Cookie
	code2, id2, _ := h.createPCCode(e.ctx, p.ID, 1, 1, admin)
	w = httptest.NewRecorder()
	h.SaverPCPair(w, pcPairReq(code2, "10.20.30.5:5000"))
	var out schoner.PairResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusOK || !strings.HasPrefix(out.Secret, "pdht_") || len(w.Result().Cookies()) != 0 {
		t.Fatalf("Kopplung: %d %+v", w.Code, out)
	}
	// Zurückgezogen oder abgelaufen: wie falscher Code (422), zählt als Fehlversuch
	e.exec(`UPDATE screensaver_pc_codes SET uses = 0, revoked_at = NOW() WHERE id = $1::uuid`, id2)
	w = httptest.NewRecorder()
	h.SaverPCPair(w, pcPairReq(code2, "10.20.31.5:5000"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("zurückgezogener Code: %d, want 422", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute)
	// Formular statt JSON → 415
	r := pcPairReq(code, "10.20.30.6:5000")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	h.SaverPCPair(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("Formular: %d, want 415", w.Code)
	}
	// Wieder koppeln nach automatischer Sperre (Entscheidung 5): neuer Code, alte Zeile wird ersetzt
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt' WHERE id = $1::uuid`, out.DeviceID)
	code3, _, _ := h.createPCCode(e.ctx, p.ID, 1, 1, admin)
	b, _ := json.Marshal(schoner.PairRequest{Code: code3, Name: "PC Meisterbüro", Version: "1.0.0", OS: "Windows 11",
		PrevDeviceID: out.DeviceID, PrevSecret: out.Secret})
	r = httptest.NewRequest("POST", schoner.PathPair, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = "10.20.32.5:5000"
	w = httptest.NewRecorder()
	h.SaverPCPair(w, r)
	if w.Code != http.StatusOK || mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid`, out.DeviceID) != 0 {
		t.Fatalf("erneute Kopplung: %d, alte Zeile noch da", w.Code)
	}
}
```

- [ ] **Schritt 2: Rot** – `go test ./internal/schoner -count=1` und Integration `-run 'TestSaverPCPair'`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - Reihenfolge in `SaverPCPair`: `terminalFailLimit.blocked` → 429; `Content-Type` nicht JSON → 415; Körper höchstens
    `terminalAPIMaxBody`, `DisallowUnknownFields`; `validDeviceName`; Zone ≠ `innen`/`server` → 403 `Kind: "aussen"`;
    Spiegel → 503 `Kind: "spiegel"` (Weg steht **nicht** in `mirrorAllowedWrite`, die Antwort kommt aus
    `MirrorMiddleware`; das Programm versteht beide).
  - Eine Transaktion: `UPDATE screensaver_pc_codes SET uses = uses + 1 WHERE code_sha256 = $1 AND revoked_at IS NULL
    AND expires_at > NOW() AND uses < max_uses RETURNING profile_id`; keine Zeile → zweite Abfrage unterscheidet
    „voll“ (409, `Kind: "voll"`, kein Fehlversuch) von „ungültig/abgelaufen/zurückgezogen“ (422, Fehlversuch,
    `authLog(r, false, "schoner-pc-kopplung", …)`). Profil laden (`system_user_id`, Benutzer aktiv), Geheimnis mit
    `newDeviceSecret`, `INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind, client_version,
    client_os)`. Nennt die Anfrage `PrevDeviceID` und `PrevSecret` und passen beide (Hash) zu einer Zeile mit
    `client_kind = 'schoner-pc'` – gesperrt oder nicht –, wird diese in derselben Transaktion gelöscht (wie
    `movePreviousDevice`, nur für PCs); passt es nicht, bleibt alles andere unberührt und die Kopplung gilt trotzdem.
    Nach Commit Verlauf am Profil (`screensaver_profile`, `pc_paired`, Name) und `authLog(…, true, …)`.
  - Antwort `schoner.PairResponse`, `Cache-Control: no-store`, nie `Set-Cookie`.
- [ ] **Schritt 4: Grün** – beide Befehle, dazu ohne Tag `-run 'TestSaverRoutesWired'` (aus Weg 1, um die vier
  PC-Pfade erweitert: `saverPublicPath` wahr, `mirrorAllowedWrite(PathPair)` falsch). Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: PC mit Verteilcode koppeln"`

---

### Aufgabe 5: PC anmelden – Schoner-Ausweis aus Weg 1, Abmelden

**Files:**
- Modify: `internal/web/screensaver_pc_api.go`, `internal/web/screensaver.go` (`SaverPage`, `SaverSlidesJSON`, `SaverSlideImage` über `saverPassProfile`), `internal/web/mirror.go` (`mirrorAllowedWrite`: `PathLogin`), `internal/web/screensaver_profiles.go` (`deleteSaverProfile`), `web/templates/screensaver.gohtml`, `web/static/ui/pdh-schoner.js`
- Test: `internal/web/screensaver_pc_login_integration_test.go`, `internal/web/screensaver_page_test.go` (erweitern)

**Interfaces:**
- Consumes: `saverPass`, `issueSaverPass`, `saverPassFrom`, `saverProfileFor`, `buildSlidesDoc`, `saverViewer`, `newDeviceCache`.
- Produces:
```go
const saverPCDevicePrefix = "pc:"
const saverPCPassTTL = time.Hour
const saverPCRenewAfter = 30 * time.Minute
const pcDeviceActiveSQL = `d.revoked_at IS NULL AND d.client_kind = 'schoner-pc' AND u.active AND u.is_system_user`
var saverPCDevices = newDeviceCache(30 * time.Second)
func (h *Handler) SaverPCLogin(w http.ResponseWriter, r *http.Request)  // POST /schoner/pc/anmelden
func (h *Handler) SaverPCLogout(w http.ResponseWriter, r *http.Request) // POST /schoner/pc/abmelden → 204
func (h *Handler) pcDeviceByID(ctx context.Context, id string) (userID string, active bool, err error)
func (h *Handler) saverPCProfile(ctx context.Context, devID string) (saverProfile, bool)
func (h *Handler) saverPassProfile(r *http.Request, p saverPass) (saverProfile, bool) // Browser: saverProfileFor; PC: saverPCProfile
func (h *Handler) saverAllowPrefixes(doc terminalSlidesDoc, base string) []string
// saverPageData bekommt: PC bool
```

- [ ] **Schritt 1: Fehlschlagende Tests**

```go
func pcLoginReq(secret, addr string) *http.Request {
	b, _ := json.Marshal(schoner.LoginRequest{Secret: secret, Version: "1.0.0", OS: "Windows 11"})
	r := httptest.NewRequest("POST", schoner.PathLogin, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = addr
	return r
}

// pcDevice legt einen gekoppelten PC am Profil an und liefert Kennung und Geheimnis.
func (e *atEnv) pcDevice(p saverProfile) (string, string) {
	secret, _ := newDeviceSecret()
	id := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind)
		VALUES ($1::uuid, 'PC '||$2, $3, 'schoner-pc') RETURNING id::text`, p.SystemUserID, e.sfx, hashDeviceSecret(secret))
	e.t.Cleanup(func() { e.exec(`DELETE FROM terminal_devices WHERE id = $1::uuid`, id) })
	return id, secret
}

func TestSaverPCLoginPass(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	admin := e.user("pcLogAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Login "+e.sfx, e.dept("PCLogin"), admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	dev, secret := e.pcDevice(p)
	txt := e.saverSlide(slideKindText, true, "")
	w := httptest.NewRecorder()
	h.SaverPCLogin(w, pcLoginReq(secret, "10.20.30.5:5000"))
	var out schoner.LoginResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusOK || out.Pass == "" || out.RenewAfter != 1800 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("Anmeldung: %d %+v Cookies=%d", w.Code, out, len(w.Result().Cookies()))
	}
	pass, ok := h.parseSaverPass(out.Pass)
	if !ok || pass.Device != "pc:"+dev || pass.LockUser != "" || time.Until(pass.Exp) > time.Hour+time.Minute {
		t.Fatalf("Ausweis: %+v", pass)
	}
	if s := h.parseSessionToken(out.Pass); s.problem == "" {
		t.Fatal("PC-Ausweis als Sitzung angenommen")
	}
	// Mit dem Ausweis: Folien des Profils über den Weg aus Weg 1
	w = httptest.NewRecorder()
	h.SaverSlidesJSON(w, saverReq("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: out.Pass}))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), txt) {
		t.Fatalf("slides.json mit PC-Ausweis: %d", w.Code)
	}
	// Von außen: keine Anmeldung
	w = httptest.NewRecorder()
	h.SaverPCLogin(w, pcLoginReq(secret, "192.0.2.1:5000"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("von außen: %d, want 403", w.Code)
	}
	// Falsches Geheimnis → 401, zählt als Fehlversuch
	w = httptest.NewRecorder()
	h.SaverPCLogin(w, pcLoginReq("pdht_falsch", "10.20.30.7:5000"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("falsches Geheimnis: %d", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute)
	// Terminal-Geheimnis an der PC-Anmeldung → 401
	tsec, _ := newDeviceSecret()
	tdev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'T', $2) RETURNING id::text`,
		e.user("pcLogTerm", "terminal", true), hashDeviceSecret(tsec))
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_devices WHERE id = $1::uuid`, tdev) })
	w = httptest.NewRecorder()
	h.SaverPCLogin(w, pcLoginReq(tsec, "10.20.30.8:5000"))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("Terminal-Geheimnis am PC-Weg: %d, want 401", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute)
}

func TestSaverPCRevokedPass(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	admin := e.user("pcRevAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Rev "+e.sfx, e.dept("PCRev"), admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "PC-Rev2 "+e.sfx, e.dept("PCRev2"), admin)
	e.must(err)
	t.Cleanup(func() {
		_ = h.deleteSaverProfile(context.Background(), p.ID, admin)
		_ = h.deleteSaverProfile(context.Background(), other.ID, admin)
	})
	dev, secret := e.pcDevice(p)
	w := httptest.NewRecorder()
	h.SaverPCLogin(w, pcLoginReq(secret, "10.20.30.5:5000"))
	var out schoner.LoginResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	slides := func() int {
		w := httptest.NewRecorder()
		h.SaverSlidesJSON(w, saverReq("GET", "/schoner/slides.json", "", &http.Cookie{Name: "pdh_saver", Value: out.Pass}))
		return w.Code
	}
	if slides() != http.StatusOK {
		t.Fatal("vor dem Sperren nicht 200")
	}
	// Umhängen auf ein anderes Profil wirkt mit derselben Kennung sofort (Profil je Anfrage)
	e.exec(`UPDATE terminal_devices SET user_id = $1::uuid WHERE id = $2::uuid`, other.SystemUserID, dev)
	saverPCDevices.forget(dev)
	if got, ok := h.saverPCProfile(e.ctx, dev); !ok || got.ID != other.ID {
		t.Fatalf("Profil nach Umhängen: %+v %v", got, ok)
	}
	// Sperren → mit dem noch gültigen Ausweis 401
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW() WHERE id = $1::uuid`, dev)
	saverPCDevices.forget(dev)
	if c := slides(); c != http.StatusUnauthorized {
		t.Fatalf("nach dem Sperren: %d, want 401", c)
	}
	// Profil gelöscht → PCs hängen an der Vorgabe, nicht deaktiviert
	e.exec(`UPDATE terminal_devices SET revoked_at = NULL, user_id = $1::uuid WHERE id = $2::uuid`, p.SystemUserID, dev)
	e.must(h.deleteSaverProfile(e.ctx, p.ID, admin))
	def, _ := h.defaultSaverProfile(e.ctx)
	if got := e.id(`SELECT user_id::text FROM terminal_devices WHERE id = $1::uuid`, dev); got != def.SystemUserID {
		t.Fatalf("PC nach Löschen des Profils bei %s, want Vorgabe", got)
	}
}
```

Zusätzlich ohne Tag in `TestSaverPageRender` (Weg 1): mit `PC: true` enthält die Seite `data-pc="1"`; der Node-Test
`TestSaverWakeSwallow` bekommt den Fall „`pc` → `swallowWake` meldet nie `wach`, `wakeAllowed` immer falsch“.

- [ ] **Schritt 2: Rot** – Integration `-run 'TestSaverPCLoginPass|TestSaverPCRevokedPass'`, ohne Tag `-run 'TestSaverPageRender|TestSaverWakeSwallow'`. Erwartet: Build-Fehler bzw. FAIL.
- [ ] **Schritt 3: Umsetzung**
  - `SaverPCLogin`: Bremse, JSON (415), Zone innen/server (sonst 403 `Kind: "aussen"`), Schoner aus → 409 (Ersatzseite
    am PC), Gerät per `hashDeviceSecret` mit `pcDeviceActiveSQL` (unbekannt/gesperrt → 401 `Kind: "gesperrt"`,
    Fehlversuch); Profil über `system_user_id`. Ausweis `saverPass{Device: "pc:"+id, Exp: now + saverPCPassTTL}`.
    Antwort: `Profile`, `Server` = `VERSION`, `RenewAfter` 1800, `Allow` aus `saverAllowPrefixes` (Website- und
    Grafana-Folien des Schoner-Dokuments dieses Profils; eigene Grafana-Folie als `<Server>/grafana/`, fremde als
    Ursprung `https://host`), `Program` aus `currentPCProgram` (Aufgabe 6, bis dahin `nil`). `client_version`,
    `client_os`, `last_seen_at` schreiben – höchstens alle 10 min und nie am Spiegel. `authLog` nur bei Fehlern.
  - `SaverPCLogout`: gleiches Geheimnis → `revoked_at = NOW()`, `revoked_reason = 'selbst'`, `saverPCDevices.forget`, Verlauf `pc_removed_self`;
    nicht am Spiegel (503).
  - `saverPassProfile`: `Device` mit Präfix `pc:` → `saverPCProfile` (Zwischenspeicher `saverPCDevices` mit
    `pcDeviceByID`); inaktiv → `false`. Sonst `saverProfileFor(r)` wie Weg 1. `SaverPage`, `SaverSlidesJSON`,
    `SaverSlideImage` antworten bei `false` mit 401 (Seite: Uhr und Logo).
  - `deleteSaverProfile` (Weg 1): in derselben Transaktion vor dem Deaktivieren
    `UPDATE terminal_devices SET user_id = <Systembenutzer der Vorgabe> WHERE user_id = <alt> AND client_kind = 'schoner-pc'`
    (wie Browser-Geräte auf die Vorgabe); Verteilcodes fallen mit dem Profil (`ON DELETE CASCADE`).
  - `/schoner?pc=1`: `saverPageData.PC`, `data-pc="1"`; `pdh-schoner.js` weckt nicht auf, zeigt keinen Sperrdialog
    und nimmt kein `wakeLock` (Windows-Energieeinstellungen gelten; das Programm beendet sich bei Eingabe).
- [ ] **Schritt 4: Grün** – alle Befehle aus Schritt 2 plus Integration `-run 'TestSaver'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: PC meldet sich mit Gerätegeheimnis an und bekommt den Schoner-Ausweis"`

---

### Aufgabe 6: Programmdatei – Serverbau, signierte Fassung, Auslieferung

**Files:**
- Create: `internal/core/pesign/pesign.go`, `internal/core/pesign/pesign_test.go`, `internal/web/screensaver_pc_program.go`
- Modify: `internal/web/screensaver_pc_api.go` (`Program` in der Anmeldung, `SaverPCProgram`)
- Test: `internal/web/screensaver_pc_program_integration_test.go`

**Interfaces:**
- Produces:
```go
package pesign
// Digest: Authenticode-Hash (SHA-256) – ganze Datei ohne Prüfsummenfeld, ohne Eintrag 4 (Certificate Table) der
// Datenverzeichnisse und ohne die Zertifikatstabelle selbst.
func Digest(r io.ReaderAt, size int64) ([]byte, error)
func HasSignature(r io.ReaderAt, size int64) (bool, error) // Eintrag 4 gesetzt und innerhalb der Datei
var ErrNotPE = errors.New("keine Windows-Programmdatei")
```
```go
// internal/web
type pcProgram struct {
	Version, SHA256 string
	Size            int64
	Signed          bool
	open            func(ctx context.Context) (io.ReadSeekCloser, time.Time, error)
}
func saverPCBuildPath() string                                    // filepath.Join(dataNetClientDir(), schoner.FileName)
func (h *Handler) currentPCProgram(ctx context.Context) (pcProgram, bool) // signiert (Tabelle, Version = schoner.ProgramVersion) vor Serverbau
func (h *Handler) storeSignedPCProgram(ctx context.Context, data []byte, by string) error
var errPCNotSigned = errors.New("Die Datei ist nicht signiert.")
var errPCOtherBuild = errors.New("Die Datei passt nicht zum Bildschirmschoner dieses PDH (anderer Stand). Bitte die Datei von dieser Seite herunterladen, signieren und wieder hochladen.")
var errPCNoBuild = errors.New("Auf diesem Server liegt kein Bildschirmschoner zum Vergleichen (Bau beim letzten Update fehlgeschlagen).")
func (h *Handler) SaverPCProgram(w http.ResponseWriter, r *http.Request) // GET /schoner/pc/programm (PC-Ausweis), nur signiert, sonst 404
```

- [ ] **Schritt 1: Fehlschlagende Tests**

`pesign_test.go` (ohne Tag) baut eine kleine PE-Datei im Speicher (Hilfsfunktion `fakePE(t) []byte`: DOS-Kopf mit
`e_lfanew`, `PE\0\0`, COFF-Kopf für amd64, Optional Header PE32+ mit 16 Datenverzeichnissen, ein Abschnitt mit 512
Byte; Länge Vielfaches von 8) und `fakeSign(t, pe []byte, cert []byte) []byte` (hängt `WIN_CERTIFICATE` an, setzt
Eintrag 4 und ein anderes `CheckSum`):

```go
func TestPEDigestIgnoresSignature(t *testing.T) {
	pe := fakePE(t)
	signed := fakeSign(t, pe, bytes.Repeat([]byte{0xAB}, 1000))
	d1, err := Digest(bytes.NewReader(pe), int64(len(pe)))
	if err != nil {
		t.Fatal(err)
	}
	d2, err := Digest(bytes.NewReader(signed), int64(len(signed)))
	if err != nil || !bytes.Equal(d1, d2) {
		t.Fatalf("Hash mit Signatur anders: %x %x %v", d1, d2, err)
	}
	if s, _ := HasSignature(bytes.NewReader(pe), int64(len(pe))); s {
		t.Fatal("unsigniert als signiert erkannt")
	}
	if s, _ := HasSignature(bytes.NewReader(signed), int64(len(signed))); !s {
		t.Fatal("Signatur nicht erkannt")
	}
	changed := append([]byte(nil), signed...)
	changed[0x400+10] ^= 1 // ein Byte im Code
	if d3, _ := Digest(bytes.NewReader(changed), int64(len(changed))); bytes.Equal(d1, d3) {
		t.Fatal("geänderter Code mit gleichem Hash")
	}
	if _, err := Digest(bytes.NewReader([]byte("MZ kurz")), 7); !errors.Is(err, ErrNotPE) {
		t.Fatalf("kaputte Datei: %v", err)
	}
	// Eintrag 4 zeigt hinter das Dateiende → Fehler, kein Lesen außerhalb
	bad := append([]byte(nil), signed...)
	binary.LittleEndian.PutUint32(bad[certDirOffset(t, bad):], uint32(len(bad)+100))
	if _, err := Digest(bytes.NewReader(bad), int64(len(bad))); err == nil {
		t.Fatal("Zertifikatstabelle außerhalb der Datei angenommen")
	}
}
```

```go
func TestSaverPCProgramUpload(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcProgAdm", "admin", false)
	dir := t.TempDir()
	t.Setenv("PDH_DATA_CLIENT_DIR", dir)
	build := pesignFakePE(t) // dieselbe Hilfe wie im pesign-Test, als Testhilfe im Paket web
	e.must(os.WriteFile(filepath.Join(dir, schoner.FileName), build, 0o644))
	t.Cleanup(func() { e.exec(`DELETE FROM screensaver_pc_programs WHERE version = $1`, schoner.ProgramVersion) })
	if p, ok := h.currentPCProgram(e.ctx); !ok || p.Signed || p.Version != schoner.ProgramVersion {
		t.Fatalf("Serverbau: %+v %v", p, ok)
	}
	if err := h.storeSignedPCProgram(e.ctx, build, admin); !errors.Is(err, errPCNotSigned) {
		t.Fatalf("unsigniert hochgeladen: %v", err)
	}
	other := append([]byte(nil), build...)
	other[0x400+3] ^= 1
	if err := h.storeSignedPCProgram(e.ctx, pesignFakeSign(t, other), admin); !errors.Is(err, errPCOtherBuild) {
		t.Fatalf("fremder Stand hochgeladen: %v", err)
	}
	signed := pesignFakeSign(t, build)
	e.must(h.storeSignedPCProgram(e.ctx, signed, admin))
	p, ok := h.currentPCProgram(e.ctx)
	sum := sha256.Sum256(signed)
	if !ok || !p.Signed || p.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("signierte Fassung nicht bevorzugt: %+v", p)
	}
}
```

Dazu `TestSaverPCProgramServe` (Integration): `GET /schoner/pc/programm` ohne Ausweis 401, mit Browser-Ausweis 403,
mit PC-Ausweis und nur Serverbau 404, mit signierter Fassung 200 samt `Content-Length` und `ETag` = SHA-256.

- [ ] **Schritt 2: Rot** – `go test ./internal/core/pesign -count=1`, Integration `-run 'TestSaverPCProgram'`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - `pesign` mit `encoding/binary` (kein `debug/pe` nötig): Offsets aus `e_lfanew`; PE32 und PE32+; Zertifikatstabelle
    nur am Dateiende zulässig (sonst Fehler); Hash über die Datei in Stücken (`io.NewSectionReader`).
  - `storeSignedPCProgram`: höchstens 32 MB; `HasSignature`; Serverbau unter `saverPCBuildPath()` vorhanden, sonst
    `errPCNoBuild`; `Digest(hochgeladen) == Digest(Serverbau)`, sonst `errPCOtherBuild`; speichern unter
    `schoner.ProgramVersion` (`ON CONFLICT (version) DO UPDATE`), ältere Versionen als die vorige löschen; Verlauf
    `screensaver`, `pc_program_signed`. Die Signatur selbst prüft erst der PC (Windows); der Server prüft „gleicher
    Code, Signatur angehängt“.
  - `currentPCProgram`: Tabelle für `schoner.ProgramVersion` (Größe, SHA-256 aus der Zeile) vor dem Serverbau (SHA-256
    über `dataNetSHA256`); keine Datei → `false`.
  - `SaverPCProgram`: PC-Ausweis wie in Aufgabe 5 (`saverPassProfile`), nur signierte Fassung, `http.ServeContent`.
- [ ] **Schritt 4: Grün** – beide Befehle. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Programmdatei aus dem Serverbau, signierte Fassung hochladen"`

---

### Aufgabe 7: Seite „Bildschirmschoner für Windows“

**Files:**
- Create: `internal/web/screensaver_pc_admin.go`, `web/templates/saver_windows.gohtml`
- Modify: `internal/web/handler.go` (Routen), `internal/web/perm_gate.go` (Gate-Regeln), `internal/web/nav.go` (Eintrag `saver-windows`, Gruppe admin), `internal/web/ribbon.go` (Menüband „Verwaltung“), `internal/web/page_templates.go` (`"saver-windows": tplEinst`), `web/templates/help.gohtml` (`data-pages` von `infobildschirm` um `saver-windows`), `web/i18n/*.json`
- Test: `internal/web/screensaver_pc_admin_integration_test.go`, `internal/web/screensaver_pc_admin_test.go`

**Interfaces:**
- Consumes: `listSaverProfiles`, `createPCCode`, `revokePCCode`, `listPCCodes`, `currentPCProgram`, `storeSignedPCProgram`, `h.hasPermRec`, `h.stockPermAll` (Recht überall, wie Weg 1 Aufgabe 9), `saverPCDevices.forget`.
- Produces:
```go
type pcRow struct {
	ID, Name, ProfileID, ProfileName, Version, OS, LastSeen string
	RevokedReason                                           string // "" | hand | selbst | ohne-kontakt
	Revoked, Outdated                                       bool
}
type saverWindowsData struct {
	BaseData
	Program    pcProgram
	HasProgram bool
	Profiles   []saverProfile // nur Profile, in deren Abteilung das Recht gilt
	Codes      []pcCode
	PCs        []pcRow
	NewCode    string // nur direkt nach dem Erzeugen, formatiert
	Server     string // Adresse für die Anleitung (aus der Anfrage, https)
}
func (h *Handler) SaverWindowsPage(w http.ResponseWriter, r *http.Request)   // GET  /admin/schoner-windows
func (h *Handler) SaverPCCodeCreate(w http.ResponseWriter, r *http.Request)  // POST /admin/schoner-windows/code (profile_id, pcs, stunden)
func (h *Handler) SaverPCCodeRevoke(w http.ResponseWriter, r *http.Request)  // POST /admin/schoner-windows/code/{id}/zurueckziehen
func (h *Handler) SaverPCSave(w http.ResponseWriter, r *http.Request)        // POST /admin/schoner-windows/pc/{id} (name, profile_id)
func (h *Handler) SaverPCRevoke(w http.ResponseWriter, r *http.Request)      // POST /admin/schoner-windows/pc/{id}/sperren
func (h *Handler) SaverPCDelete(w http.ResponseWriter, r *http.Request)      // POST /admin/schoner-windows/pc/{id}/entfernen
func (h *Handler) SaverPCDownload(w http.ResponseWriter, r *http.Request)    // GET  /admin/schoner-windows/download
func (h *Handler) SaverPCUpload(w http.ResponseWriter, r *http.Request)      // POST /admin/schoner-windows/signiert (multipart „datei“)
```

- [ ] **Schritt 1: Fehlschlagende Tests**

`TestSaverWindowsRights` (Integration): Person mit `screensaver.windows` nur in Abteilung D:
- Seite zeigt nur Profile, Codes und PCs von D (samt Unterabteilungen); Profil „Allgemein“ (ohne Abteilung) fehlt.
- Code für ein Profil aus D → 200; für ein fremdes Profil oder „Allgemein“ → 403; von außen (`192.0.2.1`) → 403
  „Verteilcodes nur aus dem Firmennetz“.
- PC aus D auf ein Profil einer fremden Abteilung umhängen → 403; innerhalb von D → 200, `saverPCDevices` vergisst
  den PC; Sperren und Entfernen eines fremden PCs → 403, eines eigenen → 200 (Sperren setzt `revoked_reason = 'hand'`,
  Entfernen löscht die Zeile).
- Ohne das Recht: Seite, Download und Upload 403 (Gate), Recht überall: alles.
- `matchGate` für alle neuen Wege liefert `screensaver.windows`; `mirrorAllowedWrite` für keinen.

`TestSaverWindowsPageRender` (ohne Tag): Vorlage `saver_windows` mit Beispieldaten enthält Download-Knopf, Größe und
SHA-256, „Neue Version verfügbar“ bei `Outdated`, „gesperrt – 180 Tage ohne Kontakt“ bei `RevokedReason = "ohne-kontakt"`, den Code als `XXXX-XXXX-XXXX` nur in `NewCode`, maskierte
PC-Namen (`<b>` → `&lt;b&gt;`), keine Farbwerte außer Tokens; `TestHelpCoversAllPages`, `TestHelpChaptersMatch`,
`TestEveryPageExactlyOneTemplate`, `TestFrameHasWizards`.

- [ ] **Schritt 2: Rot** – Integration `-run 'TestSaverWindowsRights'`, ohne Tag `-run 'TestSaverWindowsPageRender|TestHelp|TestEveryPageExactlyOneTemplate'`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - Gate: alle Wege `screensaver.windows` irgendwo; der Handler prüft je Datensatz `hasPermRec(r, permSaverWindows,
    "screensaver_profile" | "screensaver_pc" | "screensaver_pc_code", id)`; Profil ohne Abteilung nur mit Recht
    überall (Entscheidung 4). Umhängen braucht das Recht an altem und neuem Profil.
  - Verteilcode erzeugen nur mit Herkunft innen/server; der Code steht nur in der Antwort (danach nie wieder
    lesbar), dazu „Gilt für höchstens N PCs bis <Datum, Uhrzeit>“ und die Anleitung für die IT (Gruppenrichtlinie mit
    Server und Code, Aufgabe 11).
  - PC-Liste: Name, Profil, Version (`Outdated`, wenn ≠ `schoner.ProgramVersion`), Windows, zuletzt gesehen,
    gesperrt mit Grund („von Hand“, „am PC entfernt“, „180 Tage ohne Kontakt – mit neuem Verteilcode wieder
    koppeln“); Knöpfe Umhängen, Sperren, Entfernen (mit Nachfrage). Kein `.admin`-Recht (Entwurf 8).
  - Download: `currentPCProgram`, Dateiname `pdh-bildschirmschoner.scr`; unsigniert mit Hinweis „Nur zum Testen –
    für den Betrieb signieren“ und Schritt-für-Schritt-Kasten: herunterladen, mit dem Firmenzertifikat signieren
    (`signtool sign /fd SHA256 /tr <Zeitstempeldienst> /td SHA256 pdh-bildschirmschoner.scr`), hier hochladen.
  - Upload: `MaxBytesReader` 32 MB; Fehler aus `storeSignedPCProgram` als Meldung; nicht am Spiegel.
  - Handbuch (Kapitel `infobildschirm`, Abschnitt „Bildschirmschoner für Windows“): „So geht's“ Herunterladen,
    Signieren und Hochladen, Verteilcode erzeugen, an einem PC einrichten, über Gruppenrichtlinie verteilen, PC
    sperren/umhängen/entfernen, automatische Sperre nach 180 Tagen. Kasten **„Für die IT: Richtlinien“**
    (Entscheidung 2 – das Programm setzt nichts in Windows): „Bildschirmschoner aktivieren“, „Bestimmten
    Bildschirmschoner erzwingen“ (Pfad der Datei), „Zeitlimit für Bildschirmschoner“ und „Bildschirmschoner
    kennwortgeschützt“ (= Anmeldeseite bei Reaktivierung) unter Benutzerkonfiguration › Administrative Vorlagen ›
    Systemsteuerung › Anpassung; dazu die Werte des Programms unter `Software\Policies\PDH\Bildschirmschoner` (Server,
    Verteilcode, nur Hauptbildschirm). Ohne Richtlinie: die Person legt die Datei mit `/c` ab und wählt im Explorer
    „Rechtsklick → Installieren“. Skizze der Seite in `help_figures.gohtml`. Kapitel `admin`: Recht
    `screensaver.windows`.
  - Seite in beiden Rahmen, Fiori/Fluent, hell/dunkel; nur Werte aus `tokens.css`.
- [ ] **Schritt 4: Grün** – beide Befehle plus `-run 'TestUIFilesNoTemplateSyntax|TestColorLiteralsRatchet|TestClassicTopbarUnchanged'`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Seite in der Verwaltung mit Download, Verteilcodes und PC-Liste"`

---

### Aufgabe 8: PCs ohne Kontakt nach 180 Tagen sperren

**Files:**
- Create: `internal/web/screensaver_pc_stale.go`
- Modify: `internal/web/archive_job.go` (`archiveTick` ruft den Lauf mit auf), `web/templates/help.gohtml` (Satz im Abschnitt „Bildschirmschoner für Windows“)
- Test: `internal/web/screensaver_pc_stale_integration_test.go`

**Interfaces:**
- Consumes: `archiveTick` (nächtlicher Lauf 02:30, nicht in der Wartungssperre), `h.addHistory`, `saverPCDevices.forget`.
- Produces:
```go
const saverPCStaleAfter = 180 * 24 * time.Hour
// lockStalePCs sperrt PCs (client_kind = 'schoner-pc'), die seit saverPCStaleAfter keinen Kontakt hatten
// (Maßstab COALESCE(last_seen_at, created_at)); setzt revoked_reason = 'ohne-kontakt', schreibt je PC einen
// Verlauf am Profil und vergisst ihn im Zwischenspeicher. Liefert die Zahl der gesperrten PCs.
func (h *Handler) lockStalePCs(ctx context.Context, now time.Time) (int, error)
```

- [ ] **Schritt 1: Fehlschlagender Test**

```go
func TestSaverPCStaleLock(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcStaleAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Stale "+e.sfx, e.dept("PCStale"), admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	now := time.Now()
	old, _ := e.pcDevice(p)
	fresh, _ := e.pcDevice(p)
	never, _ := e.pcDevice(p)
	e.exec(`UPDATE terminal_devices SET last_seen_at = $2 WHERE id = $1::uuid`, old, now.Add(-181*24*time.Hour))
	e.exec(`UPDATE terminal_devices SET last_seen_at = $2 WHERE id = $1::uuid`, fresh, now.Add(-179*24*time.Hour))
	e.exec(`UPDATE terminal_devices SET created_at = $2, last_seen_at = NULL WHERE id = $1::uuid`, never, now.Add(-200*24*time.Hour))
	// Ein Terminal ohne Kontakt bleibt unberührt
	tsec, _ := newDeviceSecret()
	term := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256, last_seen_at) VALUES ($1::uuid, 'T', $2, $3) RETURNING id::text`,
		e.user("pcStaleTerm", "terminal", true), hashDeviceSecret(tsec), now.Add(-400*24*time.Hour))
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_devices WHERE id = $1::uuid`, term) })
	n, err := h.lockStalePCs(e.ctx, now)
	e.must(err)
	if n < 2 {
		t.Fatalf("gesperrt: %d, want mindestens 2", n)
	}
	for id, want := range map[string]string{old: "ohne-kontakt", never: "ohne-kontakt", fresh: "", term: ""} {
		got := e.id(`SELECT COALESCE(revoked_reason, '') FROM terminal_devices WHERE id = $1::uuid`, id)
		if got != want {
			t.Errorf("%s: Grund %q, want %q", id, got, want)
		}
	}
	// Zweiter Lauf ändert nichts mehr; Zeitpunkt der Sperre bleibt
	before := e.id(`SELECT revoked_at::text FROM terminal_devices WHERE id = $1::uuid`, old)
	_, _ = h.lockStalePCs(e.ctx, now.Add(time.Hour))
	if after := e.id(`SELECT revoked_at::text FROM terminal_devices WHERE id = $1::uuid`, old); after != before {
		t.Fatal("zweiter Lauf hat die Sperre verschoben")
	}
	// Von Hand gesperrte PCs behalten ihren Grund
	hand, _ := e.pcDevice(p)
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'hand', last_seen_at = $2 WHERE id = $1::uuid`, hand, now.Add(-300*24*time.Hour))
	_, _ = h.lockStalePCs(e.ctx, now)
	if got := e.id(`SELECT revoked_reason FROM terminal_devices WHERE id = $1::uuid`, hand); got != "hand" {
		t.Fatalf("Grund überschrieben: %s", got)
	}
}
```

- [ ] **Schritt 2: Rot** – Integration `-run 'TestSaverPCStaleLock'`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung** – ein `UPDATE terminal_devices SET revoked_at = $1, revoked_reason = 'ohne-kontakt' WHERE
  client_kind = 'schoner-pc' AND revoked_at IS NULL AND COALESCE(last_seen_at, created_at) < $1 - interval '180 days'
  RETURNING id, user_id, name`; danach Verlauf am Profil (`screensaver_profile`, `pc_locked_stale`, Name) und
  `saverPCDevices.forget`. In `archiveTick` nach `archiveRun` aufrufen (eigener Zeitrahmen, Fehler nur ins Protokoll
  `componentLog("schoner")`, Anzahl als Info); damit läuft er nur, wo auch archiviert wird (nicht in der Wartungssperre,
  nicht am Spiegel). Handbuch: „Meldet sich ein PC 180 Tage nicht, sperrt das PDH ihn nachts. Er bleibt in der Liste;
  mit einem neuen Verteilcode wird er wieder gekoppelt.“
- [ ] **Schritt 4: Grün** – derselbe Befehl plus `-run 'TestArchive'` (Integration und ohne Tag). Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: PCs nach 180 Tagen ohne Kontakt automatisch sperren"`

---

### Aufgabe 9: Serverbau baut die `.scr` mit

**Files:**
- Modify: `install_update.sh`, `Dockerfile`, `Makefile` (Ziel `build-schoner`), `cmd/update-agent/update_test.go`

**Interfaces:**
- Produces: `bin/pdh-bildschirmschoner.scr` (bzw. `/out/clients/` im Docker-Testsystem) aus
  `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false -trimpath -ldflags="-s -w -H windowsgui" -o …/pdh-bildschirmschoner.scr.neu ./cmd/pdh-schoner`.

- [ ] **Schritt 1: Fehlschlagender Test** – `TestInstallScriptBuildsScreensaver` neben
  `TestInstallScriptBuildsDataClient`: `install_update.sh` enthält `./cmd/pdh-schoner`, `GOOS=windows`,
  `-H windowsgui`, `pdh-bildschirmschoner.scr.neu`; der Bau steht vor `mv -f "$bin_dir/pdh.neu"`; ein Fehler setzt
  `clients_ok=0` mit Warnung „WARNUNG: Der Bildschirmschoner …“ und stoppt das Update nicht; das `rm -f` am Anfang
  nennt die `.neu`-Datei; der Bau nennt **kein** `schonerlabor` (Entscheidung 3: ausgeliefert wird nur der Bau ohne
  Laborschalter). Dasselbe für `Dockerfile` (`/out/clients/pdh-bildschirmschoner.scr`) und `Makefile`.
- [ ] **Schritt 2: Rot** – `go test ./cmd/update-agent -run 'TestInstallScriptBuilds' -count=1`. Erwartet: FAIL.
- [ ] **Schritt 3: Umsetzung** – in den vorhandenen Block des Daten-Clients einreihen (eigene Variable
  `schoner_ok`, damit ein Fehler am Schoner den Daten-Client nicht verwirft), `mv -f` nur bei Erfolg. Kein
  Signieren auf dem Server.
- [ ] **Schritt 4: Grün** – derselbe Befehl; zusätzlich lokal `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -H windowsgui" -o /tmp/s.scr ./cmd/pdh-schoner` in Git Bash. Erwartet: PASS, Datei 5–8 MB.
- [ ] **Schritt 5: Commit** – `git commit -m "Serverbau: Bildschirmschoner für Windows mitbauen"`

---

## Teil B – Windows-Programm (`cmd/pdh-schoner`)

Gemeinsame Regeln für Teil B: reine Logik in Dateien **ohne** Build-Tag (läuft in `go test ./...` auch unter Linux),
Win32/WebView2 nur in `*_windows.go`. `main_other.go` (`//go:build !windows`) gibt „Nur für Windows“ aus und endet mit
Code 1, damit `go build ./...` und `go vet ./...` überall gehen. Eingaben vom Server sind Daten, nie Befehle. Texte im
Programm deutsch, Englisch wenn die Windows-Anzeigesprache nicht Deutsch ist (`GetUserDefaultUILanguage`).

### Aufgabe 10: Grundgerüst – Aufrufarten, Sperrliste, Ressourcen, Versionswächter

**Files:**
- Create: `cmd/pdh-schoner/main.go` (`//go:build windows`), `main_other.go`, `args.go`, `allow.go`, `args_test.go`, `allow_test.go`, `labor_on.go` (`//go:build schonerlabor`), `labor_off.go` (`//go:build !schonerlabor`), `labor_test.go`, `cmd/pdh-schoner/winres/gen.go` (`//go:build ignore`, erzeugt die `.syso`), `cmd/pdh-schoner/winres/icon.png`, `cmd/pdh-schoner/rsrc_windows_amd64.syso`, `cmd/pdh-schoner/QUELLSTAND`, `cmd/pdh-schoner/version_test.go`
- Modify: `go.mod`, `go.sum` (`github.com/wailsapp/go-webview2` neueste Version, `github.com/tc-hib/winres`)

**Interfaces:**
```go
type mode int
const (modeConfig mode = iota; modeShow; modePreview)
func parseArgs(args []string) (mode, uintptr) // "/s" "-S" "/c" "/c:123" "/p 123" "/p:123"; "/p" ohne Zahl → modeConfig
type allowList struct{ base *url.URL; extra []string }
func newAllowList(server string, extra []string, allowHTTP bool) (*allowList, error) // https Pflicht; Aufrufer geben laborBuild mit
func (a *allowList) allowed(raw string) bool
// Laborschalter (Entscheidung 3): nur im Laborbau true; schaltet http, `--fenster` (640×360) und `--dauer` (≤ 5 s) frei.
const laborBuild = false // labor_off.go; in labor_on.go: true
func laborFlags(args []string) (rest []string, small bool, limit time.Duration) // ohne laborBuild: Schalter werden ignoriert
```
Ressourcen: Zeichenfolge 1 = „PDH-Bildschirmschoner“ (Windows zeigt sie in der Auswahl), Symbol, Versionsangaben
(Firma leer, Produkt „PDH“, Datei-Version = `schoner.ProgramVersion`), Manifest mit `PerMonitorV2`-DPI und
`asInvoker`.

- [ ] **Schritt 1: Fehlschlagende Tests** – `TestParseArgs` und `TestAllowList` wie im Prototyp belegt, erweitert:

```go
func TestAllowList(t *testing.T) {
	a, err := newAllowList("https://pdh.example", []string{"https://pdh.example/grafana/", "https://wetter.example"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ok := []string{"https://pdh.example/schoner?pc=1", "https://pdh.example/schoner/slides.json",
		"https://pdh.example/schoner/slides/abc/image", "https://pdh.example/vendor/0.82.114/ui/pdh-slides.js",
		"https://pdh.example/grafana/d/x?kiosk", "https://wetter.example/heute"}
	bad := []string{"https://pdh.example/tickets", "https://pdh.example/schonerx", "https://pdh.example/api/v1/tickets",
		"https://pdh.example/schoner/pc/koppeln", "https://pdh.example/schoner/../tickets", "https://pdh.example/schoner/%2e%2e/tickets",
		"https://pdh.example/schoner%2f..%2ftickets", "http://pdh.example/schoner", "https://user@pdh.example/schoner",
		"https://pdh.example.boese.example/schoner", "https://pdh.example/grafanax/", "file:///C:/Windows/win.ini",
		"https://wetter.example.boese.example/", "javascript:alert(1)", "data:text/html,x"}
	for _, s := range ok {
		if !a.allowed(s) {
			t.Errorf("abgelehnt: %s", s)
		}
	}
	for _, s := range bad {
		if a.allowed(s) {
			t.Errorf("erlaubt: %s", s)
		}
	}
	if _, err := newAllowList("http://pdh.example", nil, false); err == nil {
		t.Error("http ohne Laborschalter angenommen")
	}
	if _, err := newAllowList("https://pdh.example", []string{"https://pdh.example/"}, false); err == nil {
		t.Error("ganzer eigener Server als Zusatz angenommen")
	}
}
```

`TestShippedBuildHTTPSOnly` (`labor_test.go`, `//go:build !schonerlabor`): `laborBuild` ist false;
`newClient("http://pdh.example", laborBuild)` und `newAllowList("http://pdh.example", nil, laborBuild)` liefern Fehler;
`laborFlags([]string{"--fenster", "--dauer=5s", "/s"})` liefert `["/s"]`, `small = false`, `limit = 0`; keine Datei
ohne Build-Tag liest `http://`-Adressen aus Einstellungen, Richtlinie oder Dialog ein (Quelltextsuche: das Wort
`laborBuild` ist der einzige Weg zu `allowHTTP = true`).

`TestSchonerSourceVersion` (`version_test.go`): SHA-256 über alle `*.go`, `pages/*` und die `.syso` in
`cmd/pdh-schoner` sowie `internal/schoner/*.go` (sortiert, ohne `_test.go`) muss in `QUELLSTAND` stehen, zusammen mit
`schoner.ProgramVersion`. Weicht der Quellstand ab, aber die Version ist gleich → FAIL „Programm geändert: Version in
internal/schoner/schoner.go anheben, dann `PDH_SCHONER_STAND_UPDATE=1 go test ./cmd/pdh-schoner -run
TestSchonerSourceVersion`“. `TestSysoUpToDate`: `go run ./cmd/pdh-schoner/winres` würde dieselbe Datei erzeugen
(Erzeugung deterministisch, Vergleich der Bytes).

- [ ] **Schritt 2: Rot** – `go test ./cmd/pdh-schoner -count=1`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung** – `parseArgs`/`allowList` wie im Prototyp, erweitert um die Zusätze vom Server (nur
  `https://host[:port]` oder `https://host/pfad/` mit Pfad ≠ `/`, nie der eigene Server ohne Pfad); Vergleich über
  `url.Parse`, `EscapedPath`, Ablehnung von `..`, `%2e`, `%2f`, `%5c`. `main.go` verteilt auf die Aufrufarten (Aufgaben
  11–13), sperrt den Thread (`runtime.LockOSThread`), setzt DPI-Bewusstsein. Ressourcen über `winres` erzeugt und
  eingecheckt. `go-webview2` auf die neueste Version (Prototyp: v1.0.23).
- [ ] **Schritt 4: Grün** – derselbe Befehl, dazu `go vet ./cmd/pdh-schoner` unter `GOOS=windows` und `GOOS=linux`. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Grundgerüst mit Aufrufarten, Sperrliste und Ressourcen"`

---

### Aufgabe 11: Einstellungen, Geheimnis und Gespräch mit dem PDH

**Files:**
- Create: `cmd/pdh-schoner/config.go`, `config_windows.go`, `config_test.go`, `config_windows_test.go`, `client.go`, `client_test.go`

**Interfaces:**
```go
type config struct {
	Server   string `json:"server"`
	DeviceID string `json:"device_id"`
	Secret   []byte `json:"secret"` // mit DPAPI (Benutzer) geschützt
	Name     string `json:"name"`
	MainOnly bool   `json:"nur_hauptbildschirm"`
	// kein Feld für http: das entscheidet allein laborBuild (Entscheidung 3)
}
type protector interface {
	Protect([]byte) ([]byte, error)
	Unprotect([]byte) ([]byte, error)
}
func configDir() string                                   // %LOCALAPPDATA%\PDH\Bildschirmschoner
func loadConfig(dir string, p protector) (config, string, error) // Einstellungen und Geheimnis im Klartext
func saveConfig(dir string, c config, secret string, p protector) error // Datei 0600, atomar über .tmp
type policy struct{ Server, Code string; MainOnly bool }
func readPolicy() policy // HKLM, dann HKCU: Software\Policies\PDH\Bildschirmschoner (Server, Verteilcode, NurHauptbildschirm)

type client struct{ base *url.URL; hc *http.Client }
var (
	errOffline  = errors.New("PDH nicht erreichbar")
	errOutside  = errors.New("nur im Firmennetz")
	errRevoked  = errors.New("Gerät nicht mehr gekoppelt")
	errCode     = errors.New("Verteilcode ungültig oder abgelaufen")
	errFull     = errors.New("Verteilcode ist aufgebraucht")
	errMirror   = errors.New("PDH gerade nur lesend – später erneut")
	errDisabled = errors.New("Bildschirmschoner im PDH ausgeschaltet")
)
func newClient(server string, allowHTTP bool) (*client, error) // Aufrufer geben laborBuild mit; Zeitlimit 10 s, keine Weiterleitung auf andere Hosts
func (c *client) pair(ctx context.Context, code, name, osInfo, prevID, prevSecret string) (schoner.PairResponse, error)
func (c *client) login(ctx context.Context, secret, osInfo string) (schoner.LoginResponse, error)
func (c *client) logout(ctx context.Context, secret string) error
func (c *client) program(ctx context.Context, pass string, dst io.Writer, max int64) error
```

- [ ] **Schritt 1: Fehlschlagende Tests**
  - `TestConfigRoundTrip` mit einem Prüf-`protector` (XOR) und `t.TempDir()`: Geheimnis steht nie im Klartext in der
    Datei, `loadConfig` liefert es zurück; kaputte Datei → leere Einstellung ohne Absturz.
  - `TestDPAPIRoundTrip` (`config_windows_test.go`): echter `dpapiProtector` schützt und entschlüsselt; ein anderes
    Ergebnis bei zweimal Schützen.
  - `TestClientErrors` mit `httptest.NewTLSServer`: 200 → Antwort; 401 `gesperrt` → `errRevoked`; 403 `aussen` →
    `errOutside`; 409 `voll` → `errFull`; 422 → `errCode`; 503 → `errMirror`; 409 bei Anmeldung → `errDisabled`;
    Zeitlimit → `errOffline`; Antwort über 64 KB → Fehler; Weiterleitung auf einen anderen Host wird nicht verfolgt;
    der Körper der Anmeldung enthält das Geheimnis, die URL nicht.
- [ ] **Schritt 2: Rot** – `go test ./cmd/pdh-schoner -run 'TestConfig|TestDPAPI|TestClient' -count=1`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung** – DPAPI über `windows.CryptProtectData`/`CryptUnprotectData` (Benutzerbereich, ohne
  Oberfläche); Datei `schoner.json` in `%LOCALAPPDATA%` (nicht `%APPDATA%`, Festlegung 4). Gruppenrichtlinie über
  `golang.org/x/sys/windows/registry`, nur lesen. Client mit Systemzertifikaten von Windows (Go nutzt sie unter
  Windows von selbst), `CheckRedirect` nur gleicher Host.
- [ ] **Schritt 4: Grün** – derselbe Befehl. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Einstellungen mit DPAPI und Gespräch mit dem PDH"`

---

### Aufgabe 12: Anzeige `/s` und Vorschau `/p`

**Files:**
- Create: `cmd/pdh-schoner/show.go`, `show_test.go`, `show_windows.go`, `webview_windows.go`, `win_windows.go`, `preview_windows.go`, `cmd/pdh-schoner/pages/ersatz.html`

**Interfaces:**
```go
type screenState int
const (stateShow screenState = iota; stateNotPaired; stateOffline; stateOutside; stateRevoked; stateDisabled; stateNoWebView)
func startState(hasSecret bool, err error) screenState
func fallbackHTML(s screenState, lang string) string // Uhr, Logo, Text; ohne Netz, ohne Skripte von außen
type point struct{ X, Y int32 }
type inputWatch struct{ lastTick uint32; start, last point }
func newInputWatch(tick uint32, p point) *inputWatch
func (w *inputWatch) step(tick uint32, p point) (end bool, why string) // Taste/Klick/Rad (Uhr neu, Zeiger gleich) oder Bewegung > 10 px
const wakeScript = `…`  // Einfangphase: keydown, pointerdown, wheel, touchstart, contextmenu, mousemove > 10 px → postMessage("ende"); window.open → null
// webview_windows.go: dünne Hülle um go-webview2
type view struct{ /* Chromium, hwnd */ }
func newView(hwnd uintptr, dataDir string, allow *allowList, onEnd func(string)) (*view, error) // DevTools, Kontextmenü, Zoom, Browser-Tasten, Statusleiste aus; Filter "*" mit 403 außerhalb der Sperrliste
func (v *view) setPass(host, pass string) error // Sitzungs-Cookie pdh_saver, Pfad /schoner, HttpOnly, Secure, SameSite=Strict, ohne Ablauf
func (v *view) navigate(u string)
func (v *view) showHTML(html string)
```

- [ ] **Schritt 1: Fehlschlagende Tests** (`show_test.go`, ohne Build-Tag):

```go
func TestInputWatch(t *testing.T) {
	w := newInputWatch(100, point{500, 500})
	if end, _ := w.step(100, point{500, 500}); end {
		t.Fatal("ohne Eingabe beendet")
	}
	if end, _ := w.step(110, point{503, 502}); end {
		t.Fatal("Zittern der Maus beendet")
	}
	if end, why := w.step(120, point{503, 502}); !end || why == "" {
		t.Fatal("Taste ohne Bewegung nicht erkannt")
	}
	w = newInputWatch(100, point{500, 500})
	if end, _ := w.step(110, point{507, 505}); !end {
		t.Fatal("Bewegung über 10 px nicht erkannt")
	}
}

func TestStartState(t *testing.T) {
	cases := []struct {
		secret bool
		err    error
		want   screenState
	}{
		{false, nil, stateNotPaired}, {true, nil, stateShow}, {true, errOffline, stateOffline},
		{true, errOutside, stateOutside}, {true, errRevoked, stateRevoked}, {true, errDisabled, stateDisabled},
		{true, errMirror, stateOffline},
	}
	for _, c := range cases {
		if got := startState(c.secret, c.err); got != c.want {
			t.Errorf("%v/%v: %v, want %v", c.secret, c.err, got, c.want)
		}
	}
	for s := stateShow; s <= stateNoWebView; s++ {
		h := fallbackHTML(s, "de")
		if strings.Contains(h, "http://") || strings.Contains(h, "https://") || strings.Contains(h, "<script src") {
			t.Errorf("Ersatzseite %d lädt von außen", s)
		}
	}
}
```

- [ ] **Schritt 2: Rot** – `go test ./cmd/pdh-schoner -run 'TestInputWatch|TestStartState' -count=1`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - `/s`: Update aus Aufgabe 14 anwenden (`applyStaged`), Einstellungen laden; fehlt das Geheimnis, aber die
    Gruppenrichtlinie nennt Server und Verteilcode → koppeln (Name = Computername); dann anmelden. Meldet die
    Anmeldung „gesperrt“ (z. B. 180 Tage ohne Kontakt) und nennt die Richtlinie einen Verteilcode → einmal neu koppeln
    mit `prevID`/`prevSecret` (die alte Zeile verschwindet aus der Liste); sonst Ersatzseite „Gerät nicht mehr
    gekoppelt – mit neuem Verteilcode in den Einstellungen wieder koppeln“. Ein Fenster je
    Bildschirm (`EnumDisplayMonitors`, `WS_POPUP`, `WS_EX_TOPMOST|WS_EX_TOOLWINDOW`, Zeiger aus), bei „nur
    Hauptbildschirm“ die übrigen schwarz ohne WebView2. Je Fenster `newView`, `setPass`, `navigate(base+PathShow)`.
    Zeitgeber 100 ms: `inputWatch.step(GetLastInputInfo, GetCursorPos)`; `onEnd` → `PostQuitMessage`.
    Erneuern nach `RenewAfter` (neuer Ausweis per `setPass`, Sperrliste mit neuen `Allow`); 401 → Ersatzseite
    „Gerät nicht mehr gekoppelt“; offline → Ersatzseite mit neuem Versuch alle 60 s. Ohne WebView2 (Lader meldet
    Fehler) → Fenster mit GDI-Text „WebView2 fehlt“ statt Absturz. Profilordner WebView2:
    `%LOCALAPPDATA%\PDH\Bildschirmschoner\WebView2`; beim Ende Cookies löschen (`DeleteAllCookies`).
  - Fehlerwege der Bibliothek abfangen: `WebResourceRequestedCallback` ohne `log.Fatal`-Weg (eigene Prüfung von
    `GetRequest`), keine Antwort mit Inhalt nötig (403 leer).
  - `/p <HWND>`: Kindfenster, GDI-Logo, kein WebView2, kein Netz; endet mit dem Elternfenster.
  - Probe am Entwicklungs-PC (wie im Prototyp, nie Vollbild auf dem Arbeitsbildschirm): Schalter nur im Laborbau
    (`-tags schonerlabor`: `--fenster`, `--dauer` ≤ 5 s, http); im ausgelieferten Programm gibt es sie nicht.
- [ ] **Schritt 4: Grün** – derselbe Befehl, `go vet` für windows/linux (mit und ohne `schonerlabor`),
  `go build -tags schonerlabor` und eine Probe `--fenster --dauer=5s /s` gegen den lokalen Laborserver (http).
  Erwartet: PASS; Protokoll zeigt Folien, `/tickets` 403 im Programm.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Anzeige auf allen Bildschirmen und Vorschau"`

---

### Aufgabe 13: Einstellungsdialog `/c`, Datei ablegen und entfernen (ohne Windows-Einstellungen)

Entscheidung 2: Das Programm schreibt **keine** Windows-Einstellungen – weder `SCRNSAVE.EXE` noch Wartezeit noch
„Anmeldeseite bei Reaktivierung“. Es legt nur seine eigene Datei und seine eigenen Einstellungen ab und liest
Richtlinien.

**Files:**
- Create: `cmd/pdh-schoner/dialog_windows.go`, `cmd/pdh-schoner/pages/einstellungen.html`, `install.go`, `install_test.go`, `install_windows.go`, `nowinsettings_test.go`

**Interfaces:**
```go
type installPlan struct {
	Target    string // %LOCALAPPDATA%\Programs\PDH\pdh-bildschirmschoner.scr
	CopySelf  bool   // läuft nicht schon von dort
	ITInstall bool   // läuft aus %ProgramFiles% oder %SystemRoot% → nichts kopieren, kein Selbst-Update
}
func planInstall(exe, localAppData, programFiles, systemRoot string) installPlan
func placeFile(p installPlan) error                // Kopie nur des Datenstroms (ohne Zone.Identifier); sonst nichts
func showInExplorer(path string) error             // öffnet den Ordner mit markierter Datei (Hinweis „Rechtsklick → Installieren“)
func uninstall(c *client, secret string) (stillSelected bool, err error) // abmelden am PDH, eigene Datei, Einstellungen und WebView2-Ordner löschen; Windows-Auswahl nur lesen
type saverSetup struct {                           // nur gelesen, für Hinweise im Dialog
	Selected   string // SCRNSAVE.EXE (Benutzer bzw. Richtlinie)
	IsUs       bool
	ByPolicy   bool   // Richtlinie legt den Schoner fest
	SecureOn   bool   // „kennwortgeschützt“ (Anmeldeseite bei Reaktivierung) an
	TimeoutSec int
}
func readSaverSetup() saverSetup
// Nachrichten der Seite an Go (JSON): {"tat":"koppeln","server","code","name","nurHaupt"} | {"tat":"ablegen"} | {"tat":"entfernen"} | {"tat":"speichern","nurHaupt"}
```

- [ ] **Schritt 1: Fehlschlagende Tests**
  - `TestPlanInstall`: aus `Downloads` → `CopySelf`, Ziel unter `localAppData\Programs\PDH`; aus dem Ziel selbst →
    nichts kopieren; aus `C:\Program Files\PDH` → `ITInstall`; Groß-/Kleinschreibung und `\\?\`-Präfix gleich
    behandelt.
  - `TestDialogMessages`: Parser der Seitennachrichten lehnt unbekannte `tat`, zu lange Felder (> 200 Zeichen) und
    Server ohne https ab (http nur mit `laborBuild`).
  - `TestNoWindowsSettingsWritten` (`nowinsettings_test.go`, ohne Build-Tag, Quelltextsuche über `cmd/pdh-schoner/*.go`
    ohne `_test.go`): kein `SystemParametersInfo`, kein `SPI_SET`, kein `SetStringValue`/`SetDWordValue`/`CreateKey`/
    `DeleteValue`/`DeleteKey` aus `golang.org/x/sys/windows/registry`, kein `RegSetValue`/`RegCreateKey`, keine
    Zeichenfolge `Control Panel\\Desktop` außerhalb von `readSaverSetup`, kein Aufruf von `desk.cpl`/`InstallScreenSaver`.
    Registry-Schlüssel werden nur mit `registry.QUERY_VALUE` geöffnet.
- [ ] **Schritt 2: Rot** – `go test ./cmd/pdh-schoner -run 'TestPlanInstall|TestDialogMessages|TestNoWindowsSettingsWritten' -count=1`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung**
  - `/c` (auch ohne Argument, Rechtsklick „Konfigurieren“): Fenster 520×420 mit eingebetteter Seite (`NavigateToString`,
    keine Netzquellen); vorbelegt aus Einstellungen bzw. Gruppenrichtlinie. Knöpfe „Koppeln“ (Server, Code,
    Name = Computername), „Für mich ablegen“ (nur wenn `CopySelf`), „Nur Hauptbildschirm“, „Entfernen“ (mit
    Nachfrage). Zustand „gekoppelt mit Profil … seit …“. Fehlt WebView2: schlichtes Win32-Meldungsfenster mit Link
    zur Microsoft-Seite der WebView2-Laufzeit.
  - Hinweise aus `readSaverSetup` (nur lesen): „Von der IT festgelegt“, wenn eine Richtlinie den Schoner bestimmt;
    „Windows startet den PDH-Bildschirmschoner noch nicht – im Explorer Rechtsklick → Installieren, oder die IT legt
    ihn per Richtlinie fest“, wenn `!IsUs`; „Nach dem Schoner ist der PC nicht gesperrt – bitte die IT fragen“, wenn
    `!SecureOn`.
  - „Für mich ablegen“: `placeFile`, danach `showInExplorer` mit dem Hinweis „Rechtsklick → Installieren“ (die
    Auswahl trägt dann Windows selbst ein, nicht das Programm).
  - `uninstall`: `logout` am PDH (Fehler nur melden); eigene Datei (läuft sie gerade: beim nächsten Start über
    `.alt`), `configDir` und WebView2-Ordner löschen; Windows-Einstellungen bleiben unberührt. Ist der PDH-Schoner noch
    ausgewählt (`stillSelected`): Hinweis „In den Windows-Einstellungen einen anderen Bildschirmschoner wählen“.
  - Ohne Adminrechte; nie nach `C:\Windows` schreiben.
- [ ] **Schritt 4: Grün** – derselbe Befehl; Probe `/c` mit `-tags schonerlabor --dauer=5s` (nur Dialog, „Für mich
  ablegen“ nicht drücken). Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Einstellungsdialog, Datei ablegen und entfernen ohne Windows-Einstellungen"`

---

### Aufgabe 14: Selbst-Update mit Signaturprüfung

**Files:**
- Create: `cmd/pdh-schoner/update.go`, `update_test.go`, `trust_windows.go`, `trust_windows_test.go`

**Interfaces:**
```go
func compareVersions(a, b string) int // x.y.z numerisch
func decideUpdate(own string, offer *schoner.ProgramInfo, ownSigned, itInstall bool) (fetch bool)
// fetch nur: Angebot neuer, signiert, eigene Datei signiert, keine IT-Installation
func stageUpdate(exe string, data io.Reader, wantSHA string, size int64, verify func(path string) error) error // schreibt <exe>.neu, prüft Größe, SHA-256 und verify
func applyStaged(exe string) (applied bool, err error) // beim Start: <exe>.alt löschen; liegt <exe>.neu bereit: exe → .alt, .neu → exe
// trust_windows.go
func signedBy(path string) (thumbprint string, err error) // WinVerifyTrust (WINTRUST_ACTION_GENERIC_VERIFY_V2, Widerruf online wenn möglich) + Fingerabdruck des Unterzeichners
func verifySameSigner(own, candidate string) error
```

- [ ] **Schritt 1: Fehlschlagende Tests**
  - `TestDecideUpdate`: neuer + signiert + eigene signiert → holen; gleiche Version, älter, unsigniertes Angebot,
    eigene unsigniert oder IT-Installation → nicht holen; `nil`-Angebot → nicht holen.
  - `TestStageAndApply` (`t.TempDir()`): falsche Prüfsumme, falsche Größe oder `verify`-Fehler → keine `.neu`
    übrig; Erfolg → `.neu` vorhanden; `applyStaged` tauscht, beim nächsten Aufruf ist `.alt` weg; ohne `.neu` nichts.
  - `TestSignedBy` (Windows): eigene Testdatei (unsigniert, frisch gebaut im Test-Tempordner) → Fehler „nicht
    signiert“; `msedgewebview2.exe` der installierten WebView2-Laufzeit (Pfad aus der Registry, sonst `t.Skip`) →
    Fingerabdruck, zweimal gleich.
- [ ] **Schritt 2: Rot** – `go test ./cmd/pdh-schoner -run 'TestDecideUpdate|TestStageAndApply|TestSignedBy' -count=1`. Erwartet: Build-Fehler.
- [ ] **Schritt 3: Umsetzung** – nach erfolgreicher Anmeldung in `/s` im Hintergrund: `decideUpdate`, Laden über
  `client.program` (höchstens 32 MB), `stageUpdate` mit `verifySameSigner(exe, neu)`; getauscht wird erst beim
  nächsten Start. WinVerifyTrust über `wintrust.dll` (`golang.org/x/sys/windows` hat die Strukturen), Fingerabdruck
  über `WTHelperProvDataFromStateData`/`WTHelperGetProvSignerFromChain` oder `CryptQueryObject`. Unsigniert oder
  IT-Installation: kein Laden; die PC-Liste zeigt „Neue Version verfügbar“ (Aufgabe 7).
- [ ] **Schritt 4: Grün** – derselbe Befehl. Erwartet: PASS.
- [ ] **Schritt 5: Commit** – `git commit -m "Bildschirmschoner Windows: Selbst-Update nur mit Signatur desselben Zertifikats"`

---

### Aufgabe 15: Abschluss

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `web/templates/help.gohtml` (Restkapitel), `AGENTS.md` (offener Punkt)

- [ ] **Schritt 1: Version und Änderungsprotokoll** – `git show origin/main:VERSION` prüfen; liegt Weg 1 (0.82.113)
  dort, wird `VERSION` 0.82.114 (sonst nächste freie Korrekturversion), oben in `CHANGELOG.md`:

```markdown
## [0.82.114] – JJJJ-MM-TT

### Neu
- Bildschirmschoner für Windows: Ein PC zeigt in Pausen die freigegebenen Folien des Infobildschirms, auch ohne geöffnetes PDH.
- Unter Verwaltung → „Bildschirmschoner für Windows“ gibt es den Download, Verteilcodes für bis zu 50 PCs und die Liste aller PCs mit Profil, Version und „zuletzt gesehen“.
- Die IT kann den Bildschirmschoner per Gruppenrichtlinie mit Server und Verteilcode verteilen; jeder PC koppelt sich beim ersten Start selbst.
- Das Handbuch nennt die Windows-Richtlinien für Wartezeit und Sperre nach dem Schoner; das Programm selbst ändert keine Windows-Einstellungen.

### Sicherheit
- Jeder PC hat ein eigenes Gerätegeheimnis, ist einzeln sperrbar und zeigt nur die freigegebenen Folien seines Profils – außerhalb des Firmennetzes keine Daten.
- Ein PC-Geheimnis gilt nie als Anmeldung am PDH oder an einem Terminal; der Bildschirmschoner öffnet nur seine eigenen Seiten und spricht nur verschlüsselt (https) mit dem PDH.
- PCs, die sich 180 Tage nicht melden, sperrt das PDH nachts automatisch; mit einem neuen Verteilcode lassen sie sich wieder koppeln.
- Selbst-Updates nur für Dateien mit der Signatur der Firma; neues Recht „Bildschirmschoner für Windows einrichten und PCs verwalten“ für die Rollen, die bisher Geräte koppeln durften.
```

- [ ] **Schritt 2: Handbuch-Rest** – Abschnitt „Bildschirmschoner für Windows“ vollständig (Download, Signieren und
  Hochladen, Koppeln mit Profil, Datei ablegen und im Explorer installieren, Verteilen per Gruppenrichtlinie, Entfernen,
  ohne Netz, außerhalb des Firmennetzes, mehrere Bildschirme, automatische Sperre nach 180 Tagen) samt Kasten
  „Für die IT: Richtlinien“ (Wartezeit, „Bildschirmschoner kennwortgeschützt“ = Anmeldeseite bei Reaktivierung,
  bestimmten Bildschirmschoner erzwingen; das Programm setzt selbst nichts); Kapitel `admin` mit `screensaver.windows`.
  `TestChangelogMatchesVersion`, `TestHelpCoversAllPages`, `TestHelpChaptersMatch` grün.
- [ ] **Schritt 3: AGENTS.md** – offenen Punkt „0.82.114 Bildschirmschoner Weg 2“ (Branch, Migration, Recht,
  Programmversion, Prüfstand; offen: Signieren und Hochladen durch den Anwender, Richtlinien durch die IT, Abnahme am
  Test-PC) eintragen.
- [ ] **Schritt 4: Voller Lauf** – in Git Bash mit `PDH_TEST_DSN` der Labor-Datenbank:
  `go vet ./... && go vet -tags integration ./... && GOOS=linux go vet ./cmd/pdh-schoner && GOOS=windows go vet -tags schonerlabor ./cmd/pdh-schoner && go test ./... -count=1 -timeout 30m && go test -tags integration ./... -count=1 -timeout 30m`.
  Erwartet: grün bis auf die in AGENTS.md als bekannt rot geführten Tests (Liste vorher und nachher vergleichen).
- [ ] **Schritt 5: Browserprüfung lokal** (Edge über `playwright-core`, Labor-Datenbank): Seite „Bildschirmschoner für
  Windows“ in beiden Rahmen, Fiori/Fluent, hell/dunkel, 320/390/768/1024/1366 px, 120 und 160 %: Download, Code
  erzeugen (nur einmal sichtbar), PC umhängen/sperren/entfernen, PC mit Grund „180 Tage ohne Kontakt“ (per SQL
  vorbereitet), Upload mit falscher Datei (Meldung), Rolle mit dem Recht nur in einer Abteilung. Keine
  Konsolenfehler, kein Überlauf; Testdaten entfernen.
- [ ] **Schritt 6: Probe am Entwicklungs-PC** (nur Laborbau `-tags schonerlabor`, `--fenster --dauer=5s`, gegen den
  lokalen Laborserver über http): koppeln über `/c`, Anzeige auf beiden Bildschirmen klein, Sperren in der PC-Liste →
  nach höchstens 30 s Ersatzseite „Gerät nicht mehr gekoppelt“. Der ausgelieferte Bau (ohne Tag) lehnt dieselbe
  http-Adresse ab. **Nichts in Windows eintragen, „Für mich ablegen“ nicht drücken.**
- [ ] **Schritt 7: Commit** – `git commit -m "Bildschirmschoner Weg 2: Version, Änderungsprotokoll, Handbuch (0.82.114)"`
- [ ] **Schritt 8: Abnahme durch den Anwender** (nach Merge und Testverbund, nicht durch den Bauenden): Datei
  herunterladen, mit dem Firmenzertifikat signieren, hochladen; Richtlinien an einem Test-PC mit zwei Bildschirmen
  durch die IT (Schoner festlegen, Wartezeit, kennwortgeschützt, Server und Verteilcode); Schoner springt an → PC
  koppelt sich selbst, Folien auf beiden Bildschirmen; Maus/Taste → **PC ist nach dem Schoner gesperrt – per
  Richtlinie** (Windows-Anmeldung, nicht durch das Programm); PC in der Liste sperren → Ersatzseite; Laptop außerhalb
  des Firmennetzes → Ersatzseite ohne Daten; Programmversion anheben → PC lädt die signierte Fassung und tauscht beim
  nächsten Start. Zusätzlich ein PC ohne Richtlinie: Datei mit `/c` ablegen, im Explorer „Rechtsklick → Installieren“.

---

## Festlegungen beim Planen

1. **Prototyp bestätigt die Wahl** Go + `wailsapp/go-webview2` (reines Go, Lader ohne Microsoft-DLL). .NET verworfen:
   eine Datei nur mit 70–150 MB oder Laufzeit auf jedem PC; zweite Werkzeugkette im Serverbau.
2. **Eigene Programmversion** (`internal/schoner.ProgramVersion`, Start 1.0.0) statt der PDH-Version – vom Anwender
   bestätigt (Entscheidung 1). Die Version steigt nur, wenn sich das Programm ändert – erzwungen durch
   `TestSchonerSourceVersion` (Quellstand-Hash in `QUELLSTAND`). Weicht vom Entwurf („passt immer zur Serverversion“)
   ab; die Schnittstelle `/schoner/pc/*` bleibt dafür abwärtskompatibel.
3. **Eigene Kopplungswege unter `/schoner/pc/`** statt `/api/terminal/v1/pair` (Entwurf 6.2): Terminal-Codes sind
   einmalig und an einen Benutzer gebunden, der Verteilcode gilt für bis zu 50 PCs und ein Profil; eigene Wege halten
   die Terminal-Schnittstelle unverändert. Wiederverwendet werden `newDeviceSecret`, `hashDeviceSecret`,
   `pairingAlphabet`, `validDeviceName`, `terminalFailLimit`, `limiterKey`, `deviceCache`.
4. **Geheimnis in `%LOCALAPPDATA%`**, nicht `%APPDATA%` (Entwurf 6.2): `%APPDATA%` wandert bei servergespeicherten
   Profilen auf andere PCs; zwei PCs teilten sich dann ein Geheimnis.
5. **Ein Code für alles:** Es gibt nur den Verteilcode (1–50 PCs, 1–24 h). Ein einzelner PC = Code für einen PC. 12
   Zeichen (60 Bit), weil er länger gilt und mehrfach nutzbar ist als ein Terminal-Code.
6. **Ausweis für PCs 1 h, Erneuern nach 30 min**, Prüfung des Geräts bei jeder Anfrage (30 s Zwischenspeicher).
   Ausweis nur als Sitzungs-Cookie in WebView2 (nichts auf der Platte), beim Ende alle Cookies gelöscht.
7. **Profil je Anfrage:** Der Ausweis nennt nur das Gerät (`pc:<Kennung>`); das Profil kommt bei jeder Anfrage aus dem
   Systembenutzer der Kopplung. Umhängen wirkt damit ohne neue Kopplung.
8. **Profil gelöscht → PCs auf die Vorgabe** (wie Browser-Geräte in Weg 1), Verteilcodes fallen mit dem Profil.
9. **`screensaver.windows` mit Abteilungsebene** (Entscheidung 4): wer es nur in einer Abteilung hat, sieht und
   verwaltet nur Profile, Codes und PCs dieser Abteilung samt Unterabteilungen; „Allgemein“ (ohne Abteilung) nur mit
   Recht überall.
10. **Signatur am Server: „gleicher Code“, nicht „gültige Signatur“.** Der Server vergleicht den Authenticode-Hash der
    hochgeladenen Datei mit seinem eigenen Bau; ob die Signatur gültig und vom Firmenzertifikat ist, prüft der PC
    (WinVerifyTrust, gleicher Unterzeichner wie die laufende Datei). Damit braucht der Linux-Server keine
    Kryptobibliothek für Authenticode.
11. **Signierte Datei in der Datenbank** (`screensaver_pc_programs`), damit beide Server des Verbunds sie haben;
    behalten werden die aktuelle und die vorige Programmversion.
12. **Folien mit fremden Quellen:** Die Sperrliste erlaubt zusätzlich nur, was der Server in `Allow` nennt (Ursprünge
    der freigegebenen Website- und Grafana-Folien des Profils); neue Quellen gelten ab der nächsten Erneuerung
    (höchstens 30 min) bzw. dem nächsten Start.
13. **Kein Wach halten am PC:** Bildschirm-Aus regeln die Windows-Energieeinstellungen; `/schoner?pc=1` nimmt kein
    `wakeLock` und weckt nicht auf (das Programm endet bei jeder Eingabe selbst).
14. **Nur amd64.** Windows 11 auf ARM führt amd64-Programme aus; ein eigener arm64-Bau (5,6 MB, im Prototyp gebaut)
    kann später ergänzt werden.
15. **Kein Schoner auf dem Windows-Anmeldebildschirm** (ohne angemeldete Person): nicht unterstützt.
16. **Laborschalter nur im Laborbau** (Entscheidung 3): `-tags schonerlabor` schaltet http, kleines Fenster und
    höchstens 5 s frei; der Serverbau verwendet das Tag nie, das ausgelieferte Programm kennt nur `/s`, `/c`, `/p` und
    nur https. Es gibt keine Einstellung, Richtlinie oder Seitennachricht, die http einschaltet.
17. **Keine Windows-Einstellungen** (Entscheidung 2): Das Programm liest Richtlinien und die Auswahl nur, um Hinweise zu
    zeigen. Die Auswahl des Schoners trägt Windows selbst ein („Rechtsklick → Installieren“ im Explorer) oder die IT per
    Richtlinie. Folge: Ohne einen dieser Schritte startet der Schoner nicht – im Handbuch und im Dialog `/c` deutlich
    gesagt. Weicht vom Entwurf 6.7 ab („Eintrag `HKCU\Control Panel\Desktop\SCRNSAVE.EXE`“).
18. **PC-Name** = Computername (änderbar); kein Windows-Benutzername wird übertragen oder gespeichert.
19. **Automatische Sperre nach 180 Tagen** (Entscheidung 5) im nächtlichen Lauf des Archivs (02:30, nicht in der
    Wartungssperre); Grund in `terminal_devices.revoked_reason`. Ein gesperrter PC koppelt sich mit einem neuen
    Verteilcode wieder; dabei ersetzt er seine alte Zeile (`PrevDeviceID`/`PrevSecret`), damit die Liste keine
    doppelten Einträge sammelt. Terminals sind ausgenommen.

## Offene Fragen an den Anwender

Keine. Die fünf Fragen der Planung sind am 05.12.2026 beantwortet (Abschnitt „Vom Anwender entschieden (05.12.2026)“
oben): 1 A, 2 **C** (abweichend von der Empfehlung A), 3 A, 4 A, 5 A. Offen ist nur der Bau-Zeitpunkt (nach Weg 1 auf
`main`).

## Selbstprüfung

- **Abdeckung des Entwurfs (Paket 2):** Prototyp vorab (erledigt, Ergebnis oben); Programm Go + WebView2 (A10–A14),
  `/s`, `/c`, `/p`, mehrere Bildschirme und „nur Hauptbildschirm“ (A12, A13); Kopplung mit Profil und Verteilcode
  50 PCs/24 h/nur innen/zurückziehbar/je PC eigenes Geheimnis (A3, A4); Anzeige nur freigegebener Folien über die
  Wege aus Weg 1 (A5); außerhalb Ersatzseite, gesperrt → 401 (A5, A12); Ersatzseite ohne Netz (A12); Installation je
  Benutzer ohne Adminrechte und Anleitung für die Gruppenrichtlinie (A7, A11, A13 – ohne Windows-Einstellungen,
  Entscheidung 2); Updates mit Prüfsumme und Signatur, ohne Signatur nur Hinweis (A6, A7, A14); Seite in der
  Verwaltung mit Download, Anleitung, PC-Liste (A7); Recht `screensaver.windows` und `client_kind` (A1, A2); Serverbau
  (A9); Handbuch und Änderungsprotokoll (A7, A8, A15); Abnahme mit zwei Bildschirmen und Sperre bei Reaktivierung per
  Richtlinie (A15 Schritt 8). Weg 3 nicht enthalten.
- **Entscheidungen des Anwenders:** 1 → A6, A7, A10 (`TestSchonerSourceVersion`), A14; 2 → A13
  (`TestNoWindowsSettingsWritten`), Handbuch-Kasten in A7/A15, Abnahmepunkt in A15; 3 → A9 (Serverbau ohne Tag), A10
  (`laborBuild`, `TestShippedBuildHTTPSOnly`), A11, A12, A13; 4 → A3, A7 (`TestSaverWindowsRights`); 5 → A1
  (`revoked_reason`), A4 (wieder koppeln), A7 (Grund in der Liste), A8 (`TestSaverPCStaleLock`), A12.
- **Darf nicht passieren:** 1 (nur freigegeben, Abteilung) über `saverViewer` aus Weg 1 und Profil je Anfrage (A5);
  6 (außerhalb, Sitzung ohne Ablauf) über Zone-Prüfung bei Koppeln/Anmelden (A4, A5), Ausweis 1 h, PC-Geheimnis nie
  als Sitzung (A2, A5).
- **Namen und Typen:** `permSaverWindows`, `pcClientKind`, `pcDeviceActiveSQL`, `saverPCDevices`, `saverPCDevicePrefix`,
  `saverPassProfile`, `pcCode`, `pcProgram`, `lockStalePCs`, `laborBuild`, `schoner.PairRequest`/`LoginResponse`/
  `ProgramInfo` in allen Aufgaben gleich; Pfade nur aus `internal/schoner`; Sperrgründe nur `hand`, `selbst`,
  `ohne-kontakt`.
- **Proportion:** 15 Aufgaben (9 Server, 5 Programm, Abschluss); Testcode ausgeschrieben nur für Regeln mit
  Sicherheitsfolgen (Terminal-Ausschluss, Limit 50, Ausweis, Sperren, automatische Sperre, Signatur, Sperrliste,
  Eingabe-Ende).
