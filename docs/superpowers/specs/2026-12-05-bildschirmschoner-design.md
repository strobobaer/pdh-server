# Entwurf: Infobildschirm als Bildschirmschoner (Weg 1 im PDH, Weg 2 Windows)

Stand 05.12.2026 · Arbeitsordner `D:/pdh-schoner`, Branch `docs/bildschirmschoner`, Grundlage `origin/main` 0.82.111.
Status: **Entwurf, vom Anwender zu bestätigen.** Kein Code geändert.

## 1. Wunsch und Zweck

Anwender (05.12.2026): „Ist es möglich, dass, wenn PDH als App installiert wird, der Infobildschirm als
Bildschirmschoner verwendet wird?“ Gewählt: **„1 & 2 – 3 später ganz zum Schluss“**. Festlegungen desselben Tages:

- **„überall“** – Weg 1 läuft in der installierten PDH-App **und** im normalen Browser. Terminals behalten ihren Schoner.
- **„Einstellung im PDH firmenweit“** – Ein/Aus, Wartezeit und Folien stellt die Firma ein.
- **„Ohne ausschalten, schoner ein ist abmelden bei nicht gespeicherter Arbeit Sperre windowsschoner nur lesen was frei
  ist …“**: keine persönliche Abschaltung; springt der Schoner an, ist die Person **abgemeldet**, bei nicht
  gespeicherter Arbeit wird **gesperrt**; gezeigt wird nur, was für den Schoner **freigegeben** ist, nur lesend.
- **„Es wird in den Schoner-Einstellungen hinterlegt, welcher Abteilung er angehört“** – die Abteilung kommt aus der
  Einstellung des Schoners (Profil), nicht aus der zuletzt angemeldeten Person.
- **„Ja, Unterabteilungen werden mit angezeigt.“**

Zweck: Bildschirme in Büro, Werkstatt und Meisterbüro zeigen in Pausen freigegebene Folien des Infobildschirms; zugleich
bleibt kein PDH-Fenster unbeaufsichtigt angemeldet.

## 2. Ziele, Nicht-Ziele, Darf-nicht-passieren

### Ziele

- Weg 1: Nach der Wartezeit ohne Bedienung meldet das PDH die Person ab (oder sperrt) und zeigt die Folienschau des
  Schoner-Profils über dem Fenster.
- Weg 2: Ein Windows-Bildschirmschoner (`.scr`) zeigt die Folienschau seines Profils, auch ohne offenes PDH.
- Beide Wege zeigen **nur freigegebene Folien** der Abteilung des Profils samt Unterabteilungen und lesen nur.

### Nicht-Ziele

- Kein Ersatz für Sperre und Energieeinstellungen des Betriebssystems – die gehen vor.
- Kein Bedienen im Schoner (keine Vorgänge öffnen, keine Karte außer zum Entsperren, nichts schreiben).
- Keine Änderung am Terminal-Schoner (`saver_slides`) und am Infobildschirm-Terminal (`global_screen`).
- Weg 3 (Android) wird nicht gebaut, nur in Abschnitt 7 beschrieben.

### Darf nicht passieren

1. Der Schoner zeigt nicht freigegebene Inhalte oder Daten außerhalb der Abteilung seines Profils.
2. Er zeigt persönliche Daten der zuletzt angemeldeten Person (eigene Aufgaben, Zeiten, Nachrichten).
3. Nach dem Anspringen kann jemand am PC im Namen der Person weiterarbeiten.
4. Gesperrte, nicht gespeicherte Eingaben gehen an eine **andere** Person über; oder die aufweckende Eingabe löst
   etwas aus (Enter schickt ab, Tippen trifft einen Knopf).
5. Der Schoner verlängert eine Anmeldung oder hält sie am Leben.
6. Ein Gerät außerhalb des Firmennetzes bekommt Abteilungsdaten oder eine Sitzung ohne Ablauf (Regel aus 0.82.112).

## 3. Bestand (am Code geprüft, `origin/main` 0.82.111)

| Was | Wo | Befund |
|---|---|---|
| Folien pflegen | `/terminal-slides`, `terminal_slides.go`, `terminal_slides_store.go` | Recht `terminal.slides.edit` (Migration 188, Admin und Manager); 15 Arten (`slideKindLabels`). |
| Folien ausliefern | `terminal_global.go`: `/terminal/slides.json`, `/terminal/slides/{id}/image`, `/terminal/vorgang/…` | Nur Terminal-Gerätesitzung (`globalTerminal` → `cardTerminal`) mit `global_screen` oder `saver_slides`. |
| Rechte in den Folien | `buildSlidesDoc(ctx, uid)` | Rechnet mit dem Terminal-Benutzer: Rolle über `terminalInfraLookup` (nur `is_system_user`), je Anlage `HasPermissionInDepartment`; Planung/Aufgaben/Projekte über `planSlideScope` mit Grenze `terminalDepartments`. |
| Terminal-Schoner | `terminal_page.go` Modus `schoner`, `terminal_functions.go`, `terminal_settings.go` (`KeyTerminalIdle`) | Player (`id="g-stage"`) steckt in `web/static/terminal.js` (ab ca. Zeile 1037), lädt `slides.json` alle 60 s. |
| PWA | `web/static/site.webmanifest` (`standalone`, `manifest_test.go`), `sw.js` | „Installiert“ erkennt nur `pdh-frame.js` für den Installationshinweis. App und Browser teilen auf einem PC die Cookies desselben Browserprofils. |
| Rahmen | `base.gohtml`, `frame.gohtml`, `widgets/frame_shared.gohtml` (`pdh-boot`) | Skripte in `web/static/ui/`, Werte über `window.PDH_BOOT`, Texte über `pdhT`. |
| Ungespeichert | `web/static/ui/pdh-edit.js` (`pdhEdit.dirty()`, nur neuer Rahmen), `pdh-stocktake.js`, `ms_doc.gohtml` | Kein gemeinsamer Merker für geänderte Formulare in beiden Rahmen. |
| Anmeldung | `users/service.go` (`tokenTTL`), `handler.go` (Cookie 24 h), `session_revoke.go`, `api_guard.go` | Feste Laufzeit, **kein Verlängern**; Abmelden zieht das Token in `session_revocations` zurück; Konto je 30 s geprüft. Grenze aus 0.82.66: offene Live-Verbindungen laufen nach dem Abmelden weiter, bis sie getrennt werden. |
| Gerätekopplung | `terminal_devices.go`, `terminal_pair_api.go`, `POST /terminal/geraet` | Code erzeugt, wer `system.manage_users` hat; mehrere Geräte je Systembenutzer möglich; Gerätesitzung 400 Tage; `terminalFailLimit`. |
| Anmeldung absichern (0.82.112) | **noch nicht auf `main`**: Branch `feature/mcp-schreiben`, Arbeitsordner `D:/pdh-mcp` (dort gelesen) | Herkunft: `auth_nets.go` – Typ `requestOrigin` (`Inside`, `CardNet`, `Tailnet`, `Zone()`), `classifyOrigin`, `h.requestOrigin(r)`. Zentrale Prüfung: `auth_check.go` – `checkPassword`, `checkCurrentPassword(r, u, kennwort)`, `checkCard`, Ergebnis `authOutcome` (`OK`, `Blocked()`, `Down()`, `Place()`, `Text(lang)`). Karte nur an erlaubter Stelle: `auth_card.go` – `cardPlaceRule`, `h.cardPlaceOK(r)`, `h.pairedTerminal(r)`. Bremse: `auth_throttle.go` (je Konto innen/außen getrennt, gemeinsam für beide Server). |

**Festlegung (Steuernder):** Paket 1 wird erst gebaut, wenn 0.82.112 auf `main` ist, und nutzt genau diese Funktionen
(Herkunft innen/außen, zentrale Prüfung, Bremse) – keine eigene Prüfung von Kennwort, Karte oder Herkunft.

## 4. Wege und Abwägung

**Weg 1 – Bau.** **A (empfohlen): Ebene mit Rahmen `<iframe src="/schoner">` über der Seite** – die Seite bleibt
unberührt (für die Sperre nötig), Player und Stil sind abgeschottet. B: Player in jede Seite einbauen – Stilkonflikte,
schwer testbar. C: auf `/schoner` wechseln – gesperrte Eingaben gingen verloren. B und C verworfen.

**Weg 1 – woher die Inhalte kommen.** Während des Schoners ist niemand angemeldet. Der Schoner rechnet deshalb nie mit
den Rechten einer Person, sondern mit seinem **Schoner-Profil**: Name, Abteilung (samt Unterabteilungen) und ein
**Schoner-Benutzer**, dessen Rechte die Datenfolien zusätzlich begrenzen.

**Festlegung (Steuernder):** Je Profil gibt es einen **eigenen Systembenutzer** (`is_system_user`), der beim Anlegen des
Profils automatisch entsteht („Bildschirmschoner <Profilname>“, ohne Kennwort, ohne Karte, nicht anmeldbar). Er bekommt
nur Ansichtsrechte (`faults.view`, `tickets.view`, `setup.view`, `downtime.view`, `shifts.view`, `maintenance.view`,
`tasks.view`, `projects.view`, `statistics.view`) **in der Abteilung des Profils** (Abteilungsebene, gilt samt
Unterabteilungen). Die Firma kann ihm Rechte nehmen, nie mehr als reine Ansichtsrechte geben. Ändert sich die Abteilung
des Profils, werden die Rechte in derselben Transaktion umgehängt; wird das Profil gelöscht, wird der Benutzer
deaktiviert.

**Weg 2 – Bau.** **A (empfohlen): kleines Go-Programm mit WebView2** (z. B. `go-webview2`, ohne cgo), beim Serverbau mit
`GOOS=windows` mitgebaut, passt immer zur Serverversion. Verworfen: C#/.NET (zweite Werkzeugkette), Edge im Kioskmodus
(schließt nicht sicher bei Mausbewegung, nutzt die Browser-Anmeldung der Person), Electron (über 100 MB je PC).

**Weg 2 – Anmeldung.** **A (empfohlen): gekoppeltes Gerät** wie ein Infobildschirm-Terminal – vorhanden
(Kopplungscode, Gerätegeheimnis, Sperren je Gerät), nur lesen, nie Karte oder Namensauswahl; das Gerät gehört zu einem
Schoner-Profil. B: persönliche Anmeldung – Kennwort gespeichert oder Ablauf nach 24 h, zeigte persönliche Daten.
C: Link mit Lesetoken – an kein Gerät gebunden, widerspricht 0.82.112. B und C verworfen.

## 5. Weg 1 im Einzelnen (PDH-App und Browser)

**5.1 Wo.** In jedem angemeldeten Fenster mit `base.gohtml` oder `frame.gohtml`, App und Browser gleich. Nicht:
Terminalseiten, Systembenutzer, Gerätesitzungen, Kurzsitzungen am Terminal (eigene Leerlauf-Rückkehr), Leitstand
(`/global`, `/leitstand`), Anmeldeseite, Druckansichten, Seiten ohne Rahmen (`easy.gohtml`, `labels.gohtml`).

**5.2 Schoner-Profile und Zuordnung eines Browsers.**

- Die Firma legt unter Verwaltung → Gestaltung → „Bildschirmschoner“ **Profile** an (Tabelle `screensaver_profiles`):
  Name (z. B. „Instandhaltung Halle 2“), Abteilung; der Schoner-Benutzer entsteht dabei von selbst (Abschnitt 4).
  Genau ein Profil ist **Vorgabe** für nicht
  zugeordnete Geräte; nach dem Update heißt es „Allgemein“, hat keine Abteilung und zeigt nur Folien ohne Daten.
- **Zuordnen:** Am PC angemeldet wählt eine berechtigte Person unter *Ansicht › Oberfläche › Bildschirmschoner dieses
  Geräts* ein Profil und einen Gerätenamen. Der Server legt einen Eintrag in `screensaver_devices` an (Profil, Name,
  Hash eines Geheimnisses, angelegt von, zuletzt gesehen) und setzt im Browser das Cookie `pdh_saver_device`
  (HttpOnly, `Path=/schoner`, 400 Tage). Die installierte App teilt es mit dem Browserprofil desselben PCs; ein anderer
  Browser oder ein anderes Browserprofil ist ein eigenes Gerät.
- Die Gestaltungskarte listet alle zugeordneten Geräte (Profil ändern, entfernen, zuletzt gesehen). Ein gelöschtes
  Profil setzt seine Geräte auf die Vorgabe. Ohne gültiges Geräte-Cookie gilt das Vorgabe-Profil.
- Zuordnen nur aus dem Firmennetz (Herkunft „innen“ nach 0.82.112). Kommt ein zugeordnetes Gerät von außen, zeigt es
  nur Folien ohne Daten. Das Cookie gibt keine Rechte und ist keine Anmeldung; es wählt nur das Profil.

**5.3 Leerlauf.** Skript `web/static/ui/pdh-saver.js`, Werte aus `pdh-boot` (`saver: {on, idle, wake, lock}`).
Bedienung: Zeigerbewegung über 10 px, Tippen, Taste, Mausrad, Bildlauf, Eingabe – Hintergrundabfragen zählen nicht.
Alle PDH-Fenster desselben Browsers teilen die Uhr (`BroadcastChannel("pdh-saver")`). **Festlegung des Anwenders:**
Nur die Bedienung im PDH zählt (kein `IdleDetector`). Wer nur in anderen Programmen arbeitet, wird nach der Wartezeit
auch in einem PDH-Fenster im Hintergrund abgemeldet bzw. gesperrt; das Handbuch sagt das deutlich. Die Folienschau
erscheint, sobald das Fenster wieder sichtbar ist. Nicht angesprungen wird, solange ein Video oder
Vollbild läuft, ein Ziehen läuft oder das Druckfenster offen ist. Fokus in einem eingebetteten Dienst zählt als
Bedienung (das PDH sieht dort keine Eingaben).

**5.4 Was beim Anspringen passiert.**

1. Alle PDH-Fenster melden über den Kanal, ob sie **nicht gespeicherte Arbeit** haben (5.5).
2. Das Fenster ruft `POST /schoner/start` mit `{gesperrt: ja|nein}`. Der Server zieht das Token der Person zurück
   (`session_revocations`, wie „Abmelden“), löscht `pdh_token`/`pdh_user_id` und stellt einen **Schoner-Ausweis** aus
   (Cookie `pdh_saver`, HttpOnly, `SameSite=Strict`, `Path=/schoner`, feste Laufzeit Vorgabe 12 h). Der Ausweis nennt
   das Gerät (bzw. „Vorgabe“), bei Sperre zusätzlich Kennung der Person und Sperrfrist – **keine Rechte der Person**.
3. Alle Fenster schließen ihre Live-Verbindungen (Chat-Strom, Abfragen von htmx, Probe in `pdh-app.js` ruhen), legen
   die Ebene darüber und setzen den Seiteninhalt `inert`; Meldungen „Anmeldung abgelaufen“ unterbleiben.
4. Ohne nicht gespeicherte Arbeit wird die Seite darunter sofort verworfen (`/schoner` als ganze Seite).

**Festlegung (Steuernder) – Ausweis:** Der Schoner-Ausweis ist ein signiertes Token mit eigenem Typmerkmal (z. B.
`typ: "schoner"`), signiert mit demselben Geheimnis wie die Sitzungstoken, aber **nie als Sitzung angenommen** (Test:
Ausweis an `authMiddleware`, `/api/v1` und `middleware.Auth` → 401). Er hat keinen Datenbankeintrag, gilt auf beiden
Servern und braucht am Spiegel nichts zu schreiben. Die Wege unter `/schoner` liegen in einer eigenen Gruppe mit
eigener Prüfung außerhalb von `authMiddleware` und stehen in `gateRules`/`mirrorGate` als nur-lesend (außer `start`,
`entsperren` und `geraet`, die wie Abmelden, Anmelden bzw. ein schreibender Weg mit Recht behandelt werden). Bei
Wartung wird der Ausweis nicht zurückgezogen – er zeigt nur freigegebene Inhalte.

**Festlegung (Steuernder) – mehrere Fenster:** Die Entscheidung „abmelden oder sperren“ trifft das Fenster, dessen
Leerlauf abläuft. Es fragt alle PDH-Fenster desselben Browsers über `BroadcastChannel`; antwortet ein Fenster nicht
binnen 2 s, gilt es als „nicht gespeichert“ (im Zweifel sperren). Die Sperre ist an das Token zum Zeitpunkt der Sperre
gebunden (Fingerabdruck im Ausweis). Meldet sich in einem anderen Fenster jemand an (Kontowechsel), endet die Sperre in
allen Fenstern und die gesperrten Eingaben werden verworfen.

**5.5 Nicht gespeicherte Arbeit erkennen.** Eine Prüfung `pdhSaverDirty()` in beiden Rahmen meldet „ja“, wenn

- `pdhEdit.dirty()` (neuer Rahmen) Schritte hat,
- ein Formularfeld vom geladenen Stand abweicht (`defaultValue`, `defaultChecked`, `defaultSelected`, `data-initial`
  der Auswahlfelder) – ausgenommen Suchfelder, Filter und Felder mit `data-saver-ignore`,
- ein Assistent (Neu anlegen, Fertigstellen, KVP) oder ein Bearbeiten-Fenster mit Eingaben offen ist,
- ein Hochladen oder eine Buchung noch läuft oder „unklar“ ist (Material buchen, Umbuchen, Inventur),
- eine Seite über `window.pdhDirtyChecks` selbst „ja“ meldet (z. B. `ms_doc`, Inventur).

Im Zweifel „ja“: eine Sperre schadet weniger als verlorene Eingaben. Ein Wächter-Test verlangt, dass jedes Skript mit
eigenem „nicht gespeichert“-Merker sich in `pdhDirtyChecks` einträgt.

**5.6 Sperre und Rückkehr.**

- **Abgemeldet:** Eine Eingabe beendet die Folienschau und führt zur Anmeldeseite; die aufweckende Eingabe wird verschluckt.
- **Gesperrt:** Eine Eingabe zeigt über der Folienschau „Gesperrt – <Name>“ mit Anmeldung **derselben Person**
  (`POST /schoner/entsperren`: Kennwort; Karte nur, wo sie nach 0.82.112 erlaubt ist; Passkey, sobald es ihn gibt).
  Geprüft über `checkCurrentPassword` bzw. `checkCard` mit `cardPlaceOK` und der Bremse von 0.82.112; die Person muss
  der im Ausweis entsprechen (bei der Karte: dasselbe Konto, sonst abgelehnt wie eine falsche Karte). Erfolg
  ist eine **neue Anmeldung** (neues Token, volle Laufzeit ab jetzt – nichts wird verlängert); Ebene und `inert` weg,
  Live-Verbindungen neu, Fokus zurück, alle Eingaben stehen noch da.
- **Andere Person:** „Als andere Person anmelden“ fragt „Nicht gespeicherte Eingaben von <Name> werden verworfen“ und
  lädt die Anmeldeseite.
- **Sperrfrist:** Firmeneinstellung „Sperre hält höchstens“ (Vorgabe 60 min, 5–480); danach verwirft das Fenster die
  Seite und der Server lehnt das Entsperren ab. Eingaben liegen nur im Fenster, nie auf dem Server oder im Browserspeicher.
- Fehlversuche und jedes Entsperren stehen im Server-Protokoll.

**5.7 Inhalte und Rechte (Weg 1 und Weg 2).** Gezeigt werden nur aktive Folien mit Haken **„Für den Bildschirmschoner
freigegeben“**. `buildSlidesDoc` rechnet mit einem Betrachter (`slideViewer{UserID, Role, DeptLimit}`): Terminal wie
heute; Schoner = Schoner-Benutzer des Profils, Grenze = Abteilung des Profils samt Unterabteilungen (wie die
Abteilungsebene der Rechte, `internal/core/rbac/scope.go`). Profil ohne Abteilung: nur Folien ohne Daten.

**Festlegung (Steuernder):** `DeptLimit` ersetzt beim Schoner die Terminal-Abteilungen (`terminalDepartments`) und wird
zusätzlich mit den Rechten des Schoner-Benutzers auf Abteilungsebene geschnitten – gezeigt wird nur, was beide
Bedingungen erfüllt; im Zweifel weniger. **Freigabe nach dem Update: aus.** Keine bestehende Folie erscheint ohne
ausdrückliche Freigabe; Handbuch und die Seite „Infobildschirm“ sagen das deutlich (Hinweis über der Folienliste,
solange keine Folie freigegeben ist). Je Art:

| Folienart | Prüfung |
|---|---|
| Bild, Text, Website | immer (keine PDH-Daten; Website im abgeschotteten Rahmen, `frame-src` aus `frameCSP`) |
| Vorgänge | Anlagen der Abteilung, je Anlage `faults.view`/`tickets.view` des Schoner-Benutzers; nur Titel, Status, Pfad, Alter; kein Öffnen |
| Statistik Störungen/Tickets/Rüstzeiten/Stillstände | Anlagen wie oben mit `faults.view`, `tickets.view`, `setup.view`, `downtime.view`; Zwischenspeicher 60 s je Profil |
| Schichtplan, Abwesenheiten, Dienste | `shifts.view` in der Abteilung (`planSlideScope` mit Grenze); nie „Personen ohne Abteilung“ |
| Wartungsplanung, Aufgaben, Projekte im Jahresband | `maintenance.view`, `tasks.view`, `projects.view` in der Abteilung |
| Grafana-Dashboard | nur mit `statistics.view` des Schoner-Benutzers, sonst ausgelassen |

Persönliche Inhalte (Mein Tag, eigene Zeiten, Nachrichten) sind keine Folienart und kommen nie vor. Leere Folien werden
ausgelassen; bleibt keine, zeigt der Schoner Uhr und Logo (abgemeldet bzw. gesperrt wird trotzdem). Nach Ablauf des
Ausweises: nur Uhr und Logo.

**5.8 Wege.** `POST /schoner/start` (angemeldete Person, kein Recht nötig – wirkt wie „Abmelden“ auf sich selbst),
`POST /schoner/entsperren` (wie eine Anmeldung, nur mit gültigem Sperr-Ausweis), `POST /schoner/geraet` (Zuordnen,
Recht `screensaver.assign`), `GET /schoner`, `GET /schoner/slides.json`, `GET /schoner/slides/{id}/image` (nur mit
Ausweis, nur freigegebene Folien, setzen nie ein Cookie). Der Player zieht aus `terminal.js` in
`web/static/ui/pdh-slides.js` (Terminal und Schoner); das Terminal verhält sich gleich (Skripttest mit Node). Last:
`slides.json` je Fenster einmal je Minute, Version/ETag, Anlagenliste 60 s zwischengespeichert.

**5.9 Bildschirm wach halten.** Nur solange die Folienschau sichtbar ist: `navigator.wakeLock` (nur https). Nicht auf
Akku ohne Ladung (`navigator.getBattery`). Endet mit dem Ausweis. **Festlegung des Anwenders:** ja, als Firmenschalter,
Vorgabe an, endet mit dem Schoner-Ausweis, auf Akku ohne Ladung nie. Das Handbuch nennt, dass das Abschalten des
Bildschirms und eine zeitgesteuerte Windows-Sperre dadurch aufgeschoben werden können.

**5.10 Firmeneinstellung.** Karte „Bildschirmschoner“ unter Verwaltung → Gestaltung, Recht `system.ui_defaults`
(überall): Ein/Aus (Vorgabe **aus**), Wartezeit (1–120 min, Vorgabe 10), Sperre hält höchstens (60 min), Ausweis gilt
höchstens (12 h), Bildschirm wach halten (an), Profile, zugeordnete Geräte. Werte in `app_settings` (`screensaver.*`),
Verlaufseintrag je Änderung. Keine persönliche Einstellung.

**5.11 Aussehen und Handbuch.** Nur Werte aus `tokens.css`; Fiori/Fluent und hell/dunkel nach Firmenvorgabe;
`screensaver.gohtml` setzt `data-style` und hat eine Fiori-Variante; geprüft bei 320–1366 px und 120–160 %, in beiden
Rahmen. **Festlegung (Steuernder):** „Klassischer Rahmen unverändert“ heißt gleiches Aussehen; das Einbinden von
`pdh-saver.js` ist erlaubt, die Goldens werden nur um diese Skriptzeile angepasst. Handbuch: Kapitel „Infobildschirm“ Abschnitt „Bildschirmschoner“ (So geht's:
einschalten, Profil anlegen, Gerät zuordnen, Folien freigeben), Kasten für alle „Nach … Minuten ohne Bedienung werden
Sie abgemeldet – mit nicht gespeicherten Eingaben gesperrt; zurück nur mit Ihrer Anmeldung. Das gilt auch, wenn das
PDH-Fenster im Hintergrund liegt und Sie in anderen Programmen arbeiten.“, Kapitel „Administration“
(Rechte), Skizze in `help_figures.gohtml`. `CHANGELOG.md`: `### Neu` und `### Sicherheit`.

## 6. Weg 2 im Einzelnen (Windows-Bildschirmschoner)

**6.1 Programm.** `cmd/pdh-schoner` (Go, WebView2) → `pdh-bildschirmschoner.scr`, beim Serverbau mitgebaut. Aufrufe von
Windows: `/s` zeigen, `/c` Einstellungen, `/p` Vorschau (nur Logo, kein Netz).
**Festlegung (Steuernder):** Der Bauplan beginnt mit einem Prototyp – WebView2 in einer `.scr` mit `/s`, `/p`, `/c` und
mehreren Bildschirmen –, bevor Kopplung, Download und Updates gebaut werden.

**6.2 Einrichten.** Seite Verwaltung → „Bildschirmschoner für Windows“ (Recht `screensaver.windows`): Download, Anleitung,
Liste der PCs mit Profil, Version, zuletzt gesehen. **Festlegung (Steuernder):** Die Kopplungen hängen am
Systembenutzer des Profils (Abschnitt 4) – ein PC gehört damit zu genau einem Profil; Profil wechseln heißt neu koppeln
(oder Umhängen des Geräteeintrags in der Liste). Jeder PC hat ein **eigenes Gerätegeheimnis** und ist einzeln
sperrbar. **Festlegung des Anwenders – Verteilcode:** gilt für höchstens 50 PCs und 24 Stunden, nur aus dem
Firmennetz, ist jederzeit zurückziehbar, das Profil wird beim Erzeugen gewählt; er legt beim ersten Start jedes PCs
einen eigenen Geräteeintrag mit eigenem Geheimnis an, jeder PC bleibt einzeln sperrbar. Im Dialog `/c`:
Server-Adresse und Kopplungscode; das Programm tauscht ihn über `/api/terminal/v1/pair` gegen sein Gerätegeheimnis,
gespeichert mit DPAPI in `%APPDATA%\PDH\schoner.json`.

**6.3 Anzeige.** Anmeldung mit dem Geheimnis (`POST /terminal/geraet`), dann die Folienschau des Profils wie 5.7 – nur
freigegebene Folien, nur lesen, keine Karte, keine Anmeldung, kein Öffnen von Vorgängen. Jede Maus-/Tastatureingabe
beendet das Programm; danach greift die Windows-Sperre („Bei Reaktivierung Anmeldeseite anzeigen“).

**6.4 Absicherung (0.82.112).** Koppeln und Geräteanmeldung nur aus Netzen „innerhalb“; außerhalb zeigt der Schoner die
Ersatzseite. Gesperrte oder entfernte Geräte → 401 → „Gerät nicht mehr gekoppelt“. Fehlversuche über `terminalFailLimit`.

**6.5 Ohne Netz.** Eingebaute Ersatzseite (Uhr, Logo, „PDH nicht erreichbar – neuer Versuch in 60 s“); keine Daten auf
der Platte außer dem Bild-Zwischenspeicher von WebView2.

**6.6 Mehrere Bildschirme.** Vorgabe: auf jedem Bildschirm die Folienschau; in `/c` umschaltbar auf „nur Hauptbildschirm“.

**6.7 Verteilung und Updates.** Installation je Benutzer ohne Adminrechte (`%LOCALAPPDATA%\Programs\PDH\`, Eintrag
`HKCU\Control Panel\Desktop\SCRNSAVE.EXE`), für die IT Anleitung per Gruppenrichtlinie. Beim Start Vergleich mit der
Serverversion; neuere Fassung über die Gerätesitzung laden, Prüfsumme und Signatur prüfen, beim nächsten Start tauschen.
Bei Installation durch die IT (Programmordner) nur Hinweis in der PC-Liste. Ohne WebView2 Hinweis in `/c`.
**Festlegung des Anwenders – Signatur:** Das Programm wird mit dem Code-Signing-Zertifikat der Firma signiert;
unsigniert nur zum Testen. **Festlegung (Steuernder):** Ohne Signatur gibt es kein Selbst-Update; dann zeigt das PDH in der PC-Liste und
auf der Download-Seite den Hinweis „Neue Version verfügbar“, die IT bzw. die Person installiert sie selbst.

**6.8 Handbuch.** Kapitel „Infobildschirm“: Abschnitt „Bildschirmschoner für Windows“ (Download, Koppeln mit Profil,
Installieren, Entfernen, ohne Netz). Kapitel „Administration“: Recht `screensaver.windows`.

## 7. Weg 3 – Ausblick (ganz zum Schluss)

Android-Bildschirmschoner (DreamService) in der Flutter-App (`pdh-app`, Kotlin über Plattformkanal); läuft nur, wenn
Android ihn startet (Laden, Halterung). Inhalte wie Weg 2: freigegebene Folien, Profil des App-Geräts. Eigener Entwurf.

## 8. Rechte und Migration

| Recht | Bedeutung | Kategorie | Bei Einführung an |
|---|---|---|---|
| `screensaver.release` (neu) | Folien für den Bildschirmschoner freigeben | Leitstand & Dashboards | Rollen mit `terminal.slides.edit` (bisher Admin, Manager) |
| `screensaver.assign` (neu, mit Abteilungsebene) | Browser/App einem Schoner-Profil zuordnen – nur Profile von Abteilungen, in denen das Recht gilt (`hasPermRec`) | Leitstand & Dashboards | Rollen mit `system.ui_defaults` |
| `screensaver.windows` (neu) | Windows-Schoner einrichten, PCs koppeln, Profil zuordnen, entfernen | System & Sicherheit | Rollen mit `system.manage_users` überall (die konnten Geräte bisher koppeln) |
| `system.ui_defaults` (bestehend) | Firmeneinstellung, Profile anlegen | System & Sicherheit | – |

Anspringen und Entsperren brauchen kein Recht (wie Abmelden und Anmelden). Kein neuer Bereich, daher kein `.admin`-Recht;
Entfernen eines Geräts ist eine Rücknahme der Zuordnung, kein endgültiges Löschen von Daten. Weitergeben nur, was man
selbst hat (`mayGrant`). Migrationen (Nummern beim Bau vergeben, `migrations/checksums.txt`, Kennungen mit
`pdh_uuid_v7()`): Paket 1 – Rechte `screensaver.release`, `screensaver.assign`, Tabellen `screensaver_profiles`
(mit `system_user_id`; Vorgabe „Allgemein“ samt eigenem Systembenutzer ohne Rechte) und `screensaver_devices`, Spalte
`terminal_slides.screensaver_release` (Vorgabe `false` für alle bestehenden Folien); Paket 2 – `screensaver.windows`,
Spalte `terminal_devices.client_kind` (das Profil eines PCs ergibt sich aus dem Systembenutzer seiner Kopplung).
Die Schoner-Benutzer haben nur Rechte mit Abteilung (`role_permissions`/`user_permissions` mit `department_id`), nie
ein Recht überall.

## 9. Version

Vorläufig **0.82.113** (Weg 1) und **0.82.114** (Weg 2); 0.82.112 „Anmeldung absichern“ liegt noch auf
`feature/mcp-schreiben` und ist Voraussetzung (Herkunft innen/außen, zentrale Prüffunktion, Bremse). Beim Bau wird gegen
`origin/main` neu vergeben.

## 10. Fragen an den Anwender – beantwortet (05.12.2026)

1. **Bildschirm wach halten:** Ja, als Firmenschalter, Vorgabe an, endet mit dem Schoner-Ausweis, auf Akku ohne Ladung
   nie (5.9).
2. **Leerlauf:** Nur die Bedienung im PDH zählt, kein `IdleDetector`; ein PDH-Fenster im Hintergrund meldet nach der
   Wartezeit ab bzw. sperrt – das Handbuch sagt es deutlich (5.3, 5.11).
3. **Signatur:** Code-Signing-Zertifikat der Firma; unsigniert nur zum Testen (6.7).
4. **Verteilen:** Verteilcode für höchstens 50 PCs, 24 Stunden, nur aus dem Firmennetz, zurückziehbar, Profil beim
   Erzeugen gewählt, jeder PC einzeln sperrbar (6.2).

Offene Fragen: keine. Der Entwurf ist zur Bestätigung durch den Anwender bereit.

## 11. Eigene Festlegungen in diesem Entwurf

- Weg 1 als Ebene mit Rahmen `/schoner`; die aufweckende Eingabe wird immer verschluckt.
- Schoner-Profile (Name, Abteilung) mit Vorgabe-Profil „Allgemein“ ohne Abteilung; ein Browser wird per Geräte-Cookie
  einem Profil zugeordnet, ein Windows-PC beim Koppeln.
- Inhalte rechnet der Schoner-Benutzer des Profils, nie die Person.

Festlegungen des Steuernden (05.12.2026, oben im Text markiert): 0.82.112 vorher auf `main` und dessen Funktionen
nutzen; je Profil ein automatisch angelegter Systembenutzer mit Ansichtsrechten nur in der Profil-Abteilung; `DeptLimit`
mit dessen Rechten geschnitten; Ausweis als signiertes Token eigenen Typs ohne Datenbankeintrag, eigene Routengruppe;
Sperrentscheidung mit 2-s-Rückfrage an alle Fenster, Sperre an das Token gebunden; klassischer Rahmen gleich aussehend,
Goldens nur um die Skriptzeile; Weg 2 beginnt mit Prototyp, ohne Signatur kein Selbst-Update; ein Geheimnis je PC;
Freigabe bestehender Folien nach dem Update aus.

Weitere eigene Festlegungen:

- Schoner-Ausweis statt Sitzung: HttpOnly, nur `/schoner`, feste Laufzeit 12 h, keine Rechte der Person.
- „Nicht gespeichert“ im Zweifel „ja“; Sperrfrist 60 min; Eingaben nur im Fenster, nie gespeichert.
- Entsperren ist eine neue Anmeldung derselben Person, kein Verlängern.
- Außerhalb des Firmennetzes und nach Ablauf des Ausweises keine Abteilungsdaten.
- Freigabe je Folie mit eigenem Recht; Weg 1 und Weg 2 nutzen dieselbe Freigabe.
- Kein Schoner für Systembenutzer, Terminals, Leitstand, Druckansichten, Seiten ohne Rahmen.
- Weg 2: Go + WebView2, Geheimnis mit DPAPI, alle Bildschirme.

## 12. Pakete und Reihenfolge

1. **Paket 1 = Weg 1** (vorläufig 0.82.113, erst nach dem Merge von 0.82.112 auf `main`): Betrachter in `buildSlidesDoc`, Player auslagern,
   `pdh-saver.js` mit `pdhSaverDirty`, Profile und Zuordnung, Ausweis, Start/Entsperren, Freigabe je Folie,
   Gestaltungskarte, Rechte, Handbuch. Tests: Token nach Start zurückgezogen (alte Anfragen 401), Ausweis ohne Zugriff
   außerhalb `/schoner`, kein Cookie auf `slides.json`, nur freigegebene Folien, Abteilungsgrenze samt Unterabteilungen
   je Folienart, Vorgabe-Profil ohne Daten, Zuordnen nur innen und nur mit Recht in der Abteilung, Entsperren nur
   dieselbe Person, Sperrfrist, Terminal-Player unverändert. Browser: Formular halb ausfüllen → Sperre → Enter
   verschluckt → entsperren → Eingaben da; andere Person → Eingaben weg; beide Rahmen, Fiori/Fluent, hell/dunkel.
2. **Paket 2 = Weg 2** (vorläufig 0.82.114): zuerst Prototyp (WebView2-`.scr`, `/s`, `/p`, `/c`, mehrere Bildschirme),
   dann Programm, Bau, Download-Seite, Kopplung mit Profil, Updates bzw. Versionshinweis, Handbuch.
   Abnahme an einem echten Windows-PC mit zwei Bildschirmen und Sperre bei Reaktivierung.
3. **Weg 3** nach allem anderen, eigener Entwurf.
