# Anlagenterminal als Assistent, Paket 1 (Störung, Ticket, Stillstand, Rüsten) – Bauplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Störung, Ticket, Stillstand und Rüsten (samt Nachtragen) laufen am Anlagenterminal als Assistent auf **einem** Bildschirm – ohne Seitenwechsel, ohne Scrollen, ohne Datenverlust bei Fehler, Kartenwechsel oder „Keine Verbindung“, ohne Doppelmeldung – bis zur Vorstellung am 12.12.2026.

**Architecture:** Weg A des Entwurfs. Je Funktion eine neue Seite `/terminal/assistent/<fn>` (Modus `assistent` in `terminal.gohtml`) mit Anlagenbaum und Anfangsdaten als JSON; ein eigenes Skript `web/static/terminal-wizard.js` führt Schritt für Schritt (Zwischenstand nur im Arbeitsspeicher), holt je angetippter Anlage eine kleine Leseroute `/terminal/assistent/<fn>/anlage` und sendet am Ende per `fetch` an die **bestehenden** POST-Routen. Diese antworten bei `Accept: application/json` zusätzlich JSON mit Schrittschlüssel und tragen eine Einmal-Kennung (`once`) in `request_once` ein. Die alten Seiten bleiben unverändert als Rückweg; jede Funktion wird erst in ihrer Aufgabe von der Kachel aus verlinkt – nach jeder Aufgabe ist der Stand lauffähig, und die hinteren Aufgaben können wegfallen.

**Tech Stack:** Go (Modul `pdh`, chi, pgx v5, zerolog), PostgreSQL (`request_once`, Migration 122), `html/template` (`web/templates/terminal.gohtml`), Skript ohne Bibliothek im Stil von `terminal.js`, Skripttests mit node (`internal/web/testdata/script_dom.js`), Browserprüfung mit Edge über `playwright-core`.

**Spec:** `docs/superpowers/specs/2026-12-05-terminal-assistent-design.md` (Abschnitte 3, 4, 6, 7, 9, 10; Entscheidungen des Anwenders in Abschnitt 11, bestätigt am 05.12.2026: „Passt, Plan und Bau“). Projektregeln: `AGENTS.md` bis „Arbeitsweise und offene Punkte“.

## Schnitt und Abbruchregel

| Aufgabe | Inhalt | danach vorführbar |
|---|---|---|
| 1 | Einmal-Kennung und JSON-Antwort am Terminal (Server) | nichts Neues sichtbar, alles wie heute |
| 2 | Muster: Seite, Kopf/Mitte/Fuß, Anlagenwahl, Blättern, Leerlauf, Karte, Tastatur, Absenden; Prüfskript | nur per Adresse mit Testfunktion, Kacheln unverändert |
| 3 | Störung | **ab hier vorführbar** (Kachel Störung → Assistent) |
| 4 | Ticket | Störung + Ticket |
| 5 | Stillstand | + Stillstand |
| 6 | Rüsten (Start, Fertig) | + Rüsten |
| 7 | Nachtragen | + Nachtragen |
| 8 | Abschluss | – |

**Abbruchregel (Entwurf Abschnitt 11 Punkt 1):** Wird es knapp, entfallen erst Aufgabe 7, dann 6, dann 5 – vollständig, nicht angefangen. Was entfällt, behält die heutige Seite und Kachel; Aufgabe 8 beschreibt dann nur, was gebaut ist, und trägt den Rest als offenen Punkt ein. Keine Aufgabe ändert etwas, das eine spätere voraussetzt, außer Aufgabe 1 und 2.

## Global Constraints

- **Version vorläufig 0.82.114** (`main` 0.82.112; 0.82.113 mit Migration 256 geht an den Bildschirmschoner, der gerade gebaut wird). Beim Merge die nächste freie Korrekturversion (AGENTS.md „Prüfung vor jedem Merge“). **Keine Migration, kein neues Recht** (Entwurf 6).
- **Rechte wie heute:** Es bleiben die Prüfungen der heutigen Routen – `faults.edit`, `tickets.edit`, `setup.edit`, `downtime.edit` **des Terminal-Benutzers** in der Abteilung der Anlage bzw. „Freier Terminal-Benutzer“ (`terminalUserCan`), Gerätesitzung oder Karte, `terminalForeignPost`, Schalter `fn_*` (`terminalFnRoute`). Die Leseroute hängt am selben Schalter und Tor (`terminalFnRoute`, `terminalSetupGate`) und prüft dasselbe Recht wie die Seite. Niemand darf am Terminal mehr als heute.
- **Anmeldung und Karte nur über die zentrale Prüfung** (seit 0.82.112: `auth_check.go`, `auth_card.go`, `terminal_login.go`, `terminal_card.go`). Der Assistent ruft keine eigene Prüfung auf; er nutzt die Kartenleiste und das Anmeldeteil aus `terminal.js` und liest nur deren Ereignisse.
- **Kartenwechsel:** Beim Absenden zählt die Person, die **jetzt** angemeldet ist (Kartensitzung beim Absenden, `cardSessionPerson`). Kein Neuladen; Kopf und „Prüfen“ zeigen die aktuelle Person; die Eingaben bleiben (Entwurf 3 Regel 8, 10 Punkt 1).
- **Kein Scrollen:** Lange Listen blättern seitenweise („< 1 / 3 >“); wie viele Tasten passen, rechnet das Skript aus der freien Fläche. Im CSS des Assistenten kein `overflow:auto|scroll` (Wächter). Der Anlagenbaum kommt mit der Seite (höchstens 300 Knoten, `terminalPlantTree`).
- **Vorbelegung:** Anlage des Terminals gewählt; ohne Unteranlagen entfällt der Schritt „Wo?“. Kartenperson überall vorgewählt.
- **Tastatur:** Textschritte haben das Feld oben; Enter im einzeiligen Feld = „Weiter“. Ändert sich die sichtbare Höhe (`visualViewport`), rechnet das Skript neu: Feld oben, Fuß sichtbar, notfalls wird die Mitte kleiner.
- **Foto:** freiwilliger Schritt, bis 3 Fotos, im Browser auf 1600 px (lange Seite) verkleinert; ohne Kamera entfällt er.
- **Fehler am Schritt:** Jede POST-Route liefert bei `Accept: application/json` `step` und Text; ohne passenden Schlüssel bleibt der Assistent am aktuellen Schritt (bei Störung/Ticket: „Prüfen“). Die Eingaben bleiben immer stehen. „Keine Verbindung“ lädt nicht neu, sondern bleibt am Schritt mit „Nochmal“.
- **Keine Doppelmeldung:** Jeder Abschluss trägt eine Einmal-Kennung; „Nochmal“ sendet dieselbe Kennung.
- **Leerlauf:** 20 s vor der Rückkehr „Noch da?“ mit „Weitermachen“; die eingestellte Rückkehrzeit bleibt. Ohne Antwort zum Schoner, Zwischenstand verworfen, nichts Halbes gespeichert, Karte abgemeldet (wie heute). Jede Berührung setzt Rückkehr-Zähler und Kartensitzung zurück.
- **Zwischenstand** lebt nur im Arbeitsspeicher der Seite; Neuladen, Update oder Absturz verwerfen ihn (hingenommen).
- **Ende:** Nach dem letzten Schritt 3 s „Danke“, dann die Startseite `/terminal/info`. Die Kacheln kommen weiter nach „Neu“ (Entscheidung 2).
- **Ein Tippen startet:** Rüsttaste und Stillstandsgrund starten sofort, ohne „Prüfen“ (Entscheidung 5).
- **Alte Formulare** (`GET /terminal/stoerung|ticket|rusten|stillstand`, POST ohne `Accept: application/json`) bleiben unverändert bis zur nächsten Nebenversion, werden nicht mehr verlinkt; ihre Tests bleiben grün.
- **Gestaltung:** nur hell/dunkel des Terminals (`html[data-theme]`); Farben nur über die Variablen der Terminalseite (`--bg`, `--bg2`, `--bg3`, `--text`, `--muted`, `--border`, `--accent`, `--on-accent`, `--red-text` …), keine festen Farben; `TestColorLiteralsRatchet` (`terminal.gohtml` 95) darf nicht steigen. Trefferflächen mindestens 64 px. Fiori/Fluent gibt es am Terminal nicht.
- **Skript:** Stil wie `terminal.js` (ES5-Syntax mit `var`/`function`, dazu `fetch`/`Promise`), kein `console.*`, keine Vorlagen-Syntax. Texte nur Deutsch (Entwurf 8).
- **Nicht in Paket 1:** Vorgänge, Vorgangsleiste, Fertigstellen-Assistent, Wartungen, Zeiterfassung, HMI, Schichtplan (Paket 2); Material bleibt der Sprung in „Material buchen“.
- Tests in Git Bash: `go vet ./...`, `go test ./...`, Terminal-Tests mit `-tags integration` und `PDH_TEST_DSN` (Labor-Datenbank, `newATEnv`). Keine Tests gegen andere Rechner.
- Handbuch (`web/templates/help.gohtml`, Kapitel `id="terminal"`, Skizze `hb-fig-terminal`) und `CHANGELOG.md` im selben Schritt (Aufgabe 8); Deutsch, Anwendersprache.

## Review Focus

1. **Kartenwechsel mitten im Assistenten:** Person A beginnt eine Störung, Person B hält ihre Karte vor dem „Melden“ vor. Kein `location.reload`, Schritt und Eingaben bleiben, Kopf und „Prüfen“ zeigen B, das Feld „Kürzel/Name“ verschwindet; angelegt wird von **B** (Tests in Aufgabe 2 – Skript – und Aufgabe 3 – Server).
2. **Doppeltes Absenden und „Keine Verbindung – Nochmal“:** Zweimal „Melden“ tippen sendet einmal; bleibt die Antwort aus, sendet „Nochmal“ dieselbe Kennung; der Server legt genau eine Störung an und antwortet beim zweiten Mal `again:true`; zwei gleichzeitige Anfragen mit derselben Kennung ergeben genau einen Datensatz (Tests in Aufgabe 1 und 3).
3. **Leerlauf-Rückkehr mit Zwischenstand:** 20 s vor der Rückkehr erscheint „Noch da?“; „Weitermachen“ lässt Schritt und Eingaben stehen und setzt den Zähler zurück; ohne Antwort wird nichts gesendet (Test in Aufgabe 2).
4. **Bildschirmtastatur verdeckt den Fuß:** Schrumpft `visualViewport` auf 240 px, bleiben Feld und „Weiter“ sichtbar, der Fokus bleibt im Feld (Test in Aufgabe 2, Browserprüfung in Aufgabe 8).
5. **Terminal ohne Recht für die gewählte Unteranlage:** Die Leseroute meldet `can:false` (Hinweis am Schritt „Wo?“); kommt die Ablehnung erst beim Absenden (Recht inzwischen entzogen), steht sie am Schritt „Prüfen“, die Eingaben bleiben, nichts wird angelegt (Test in Aufgabe 3).

## Festlegungen beim Planen (Entwurf lässt offen)

1. **Neue Adressen statt Umbau:** `/terminal/assistent/stoerung|ticket|stillstand|rusten` (je am Schalter der Funktion). Die alten GET-Seiten bleiben byte-gleich als Rückweg (Klarstellung 9); jede Kachel zeigt erst in ihrer Aufgabe auf den Assistenten. Grund: jede Aufgabe ist allein lieferbar, und ein Wegfall hinterlässt nichts Halbes.
2. **Einmal-Kennung als Formularfeld `once`, eigene Prüfung am Terminal** (`terminal_once.go`), nicht `X-PDH-Once`: Die allgemeine `RequestOnceMiddleware` antwortet auf ein Doppel mit einer Weiterleitung (für `fetch` unbrauchbar) und weiß nicht, ob der erste Versuch noch läuft. Die eigene Prüfung wartet bis 10 s auf einen laufenden ersten Versuch und unterscheidet „erledigt“, „läuft noch“ und „unklar“. Schlüssel `pageOnceToken("terminal", <Terminal-Benutzer>, once)` in `request_once`, Pfad = Route, erledigt = Pfad + `:ok`. Keine Migration.
3. **Leseroute je Funktion** `GET /terminal/assistent/<fn>/anlage?infra=<id>`; der Assistent merkt sich die Antwort je Anlage und holt sie nach einer Antwort mit `reload:true` neu.
4. **Läuft eine Rüstzeit,** steht der Kasten mit „Fertig“ über den Rüsttasten; die Tasten bleiben zum Wechseln (die laufende gesperrt) – wie heute, damit nichts wegfällt („keine neuen Fachfunktionen“ gilt auch rückwärts).
5. **Abbrechen:** ohne Eingaben sofort zu den Kacheln (`/terminal/neu`); mit Eingaben eine Rückfrage im Fuß („Verwerfen“ / „Weitermachen“).
6. **Leerlauf-Hinweis** bei `idle − 20` s; ist die Rückkehrzeit kürzer als 40 s, bei der Hälfte.
7. **Foto-Schritt** nur, wenn `navigator.mediaDevices.enumerateDevices()` eine Kamera (`videoinput`) meldet; ohne diese Schnittstelle entfällt er (am Kiosk darf sich keine Dateiauswahl öffnen).
8. **Blättern:** Taste mindestens 220 × 72 px, Abstand 12 px; der Seitenzeiger steht im Fuß zwischen „Abbrechen“ und „Zurück“.
9. **Anmelden im Kopf:** `terminal.js` meldet nach jedem Zeichnen des Anmeldeteils `pdh-login-panel` (detail = sichtbar ja/nein). „Anmelden“ erscheint im Kopf nur, wenn es etwas anzumelden gibt, sonst „Karte vorhalten“. Das Anmeldeteil steht unverändert in einem Fenster `data-tw-login`.
10. **Kartenleiste im Kopf:** Im Modus `assistent` stehen `data-card-bar`, `data-card-name`, `data-card-logout` und `data-card-msg` im Kopf (ohne „PDH öffnen“); `terminal.js` findet sie über dieselben Attribute. Ohne Gerätesitzung (Browser des Systembenutzers) zeigt der Kopf nur die Person aus der Seite.
11. **CSS** im Stilblock von `terminal.gohtml` zwischen `/* tw: Assistent */` und `/* tw: Ende */` (das Terminal hat seinen eigenen Stil, nicht `base.gohtml`).
12. **Antwort ohne JSON** (Tor 403/404, fremde Seite, Weiterleitung): Text nach Status am aktuellen Schritt – 403 „Keine Berechtigung“, 404 „Diese Funktion ist am Terminal gerade ausgeschaltet.“, sonst „Das hat nicht geklappt – bitte nochmal versuchen.“
13. **Prüfskript ohne Anmeldung und ohne Datenbank:** Ein Go-Test schreibt mit `PDH_TW_PREVIEW=<Ordner>` die gerenderten Seiten und Antworten der Leseroute; `deploy/lab/terminal-assistent/pruefung.js` lädt sie in Edge (playwright-core, `channel: 'msedge'`) und beantwortet alle Anfragen aus dem Repository bzw. den Vorschaudateien.
14. **Fehlerschlüssel** (`step`): `wo`, `was`, `text`, `art`, `zustand`, `foto`, `pruefen` (Störung/Ticket), `grund` (Stillstand), `taste` (Rüsten), `nachtaste`, `beginn`, `dauer` (Nachtragen; „Prüfen“ dort ebenfalls `pruefen`).

---

## Vorbereitung (vor Aufgabe 1)

- [x] `D:/pdh-terminal`, Branch `feature/terminal-assistent`: `git fetch origin main && git merge origin/main` – erledigt beim Planen (Merge `95f18eec`, `VERSION` 0.82.112, höchste Migration 255).
- [ ] `go build ./... && go vet ./...` – grün, bevor gebaut wird. `node --version` vorhanden (Skripttests).

## Dateistruktur

| Datei | Aufgabe | Zweck |
|---|---|---|
| `internal/web/terminal_once.go` (neu) | 1 | Einmal-Kennung, Antwort-Typ, `terminalWizOnce` |
| `internal/web/terminal_wizard.go` (neu) | 2–7 | Funktionsliste, Seite, Leseroute, Routen, Skript ausliefern |
| `web/static/terminal-wizard.js` (neu) | 2–7 | Ablauf, Schritte je Funktion, reine Hilfsfunktionen (`module.exports` unter node) |
| `web/templates/terminal.gohtml` | 2–6 | Modus `assistent`, Teilvorlagen Kartenleiste/Anmeldung, CSS, Kacheln |
| `web/static/terminal.js` | 2 | Rückkehrzeit in `data-idle`, Ereignis `pdh-login-panel` |
| `internal/web/terminal_page.go` | 2 | Feld `Wiz`, Routen eintragen, Skriptauslieferung |
| `internal/web/terminal_report.go` | 3 | JSON und Kennung im Melden |
| `internal/web/terminal_downtime.go` | 5 | JSON und Kennung im Stillstand |
| `internal/web/terminal_setup.go` | 6, 7 | JSON und Kennung beim Rüsten, Auswahlwerte Nachtragen |
| `internal/web/terminal_once_test.go`, `…_integration_test.go` | 1 | |
| `internal/web/terminal_wizard_test.go` | 2–7 | Vorlage, CSS-Wächter, Skripttests, Vorschau |
| `internal/web/terminal_wizard_integration_test.go` | 2–7 | Seite, Leseroute, JSON der Schreibwege |
| `internal/web/testdata/terminal_wizard_pure.js`, `terminal_wizard_dom.js` | 2–7 | node-Prüfungen |
| `deploy/lab/terminal-assistent/pruefung.js`, `README.md` (neu) | 2, 8 | Browserprüfung |

---

### Aufgabe 1: Einmal-Kennung und JSON-Antwort am Terminal

**Files:**
- Create: `internal/web/terminal_once.go`
- Test: `internal/web/terminal_once_test.go`, `internal/web/terminal_once_integration_test.go`

**Interfaces:**
- Consumes: `pageOnceToken(kind, userID, once string) string`, `onceUserArg` (`material_book.go:144-192`), `terminalJSON(w, status, v)` (`terminal_pair_api.go:106`), Tabelle `request_once (token, user_id, path, created_at)`.
- Produces:
  - `func terminalOnceKey(r *http.Request) string` – Formularfeld `once`, gültig nur `^[0-9a-f]{16,64}$` (klein geschrieben), sonst `""`.
  - `type terminalOnceState string` mit `onceNew = "new"`, `onceDone = "done"`, `onceBusy = "busy"`, `onceUnclear = "unclear"`.
  - `var terminalOnceWait = 10 * time.Second` (Variable für Tests), `const terminalOnceStale = 2 * time.Minute`, Abfrageabstand 250 ms.
  - `func (h *Handler) terminalOnceClaim(ctx context.Context, uid, path, key string) (terminalOnceState, error)` – Ablauf: `INSERT … ON CONFLICT DO NOTHING` (Schlüssel `pageOnceToken("terminal", uid, key)`, Pfad `path`); eingetragen → `onceNew`. Sonst wiederholt lesen: Pfad endet auf `:ok` → `onceDone`; Zeile weg (erster Versuch gescheitert) → erneut eintragen; älter als `terminalOnceStale` → `onceUnclear`; nach `terminalOnceWait` noch offen → `onceBusy`. `h.db == nil` → `onceNew`.
  - `func (h *Handler) terminalOnceSettle(ctx context.Context, uid, path, key string, ok bool)` – mit `context.WithoutCancel`: `ok` → `UPDATE … SET path = path || ':ok'`, sonst `DELETE`.
  - `func terminalWantsJSON(r *http.Request) bool` – `Accept` enthält `application/json`.
  - `type terminalWizReply struct { OK bool "ok"; Again bool "again,omitempty"; Unclear bool "unclear,omitempty"; Busy bool "busy,omitempty"; Reload bool "reload,omitempty"; Step string "step,omitempty"; Error string "error,omitempty"; Message string "message,omitempty" }` (JSON-Namen in Anführungszeichen).
  - `func terminalWizSend(w http.ResponseWriter, status int, rep terminalWizReply)` – `Cache-Control: no-store`.
  - `func (h *Handler) terminalWizOnce(w http.ResponseWriter, r *http.Request, uid, doneMsg string, do func() (int, terminalWizReply))` – ohne Kennung: `do()` und senden. Mit Kennung: `terminalOnceClaim(…, r.URL.Path, key)`; Fehler → 503 `{"step":"pruefen","error":"Das hat nicht geklappt – bitte nochmal versuchen."}`; `onceDone` → 200 `{"ok":true,"again":true,"message":doneMsg}`; `onceUnclear` → 200 `{"ok":true,"again":true,"unclear":true,"message":"Ob das angekommen ist, ist unklar – bitte in der Liste nachsehen."}`; `onceBusy` → 409 `{"busy":true,"step":"pruefen","error":"Wird noch gespeichert – bitte gleich nochmal versuchen."}`; `onceNew` → `do()`, dann `terminalOnceSettle(…, rep.OK)`, senden.

- [ ] **Step 1: Failing tests schreiben**
  - `TestTerminalOnceKey` (Unit): `once=` + 32 Hex → Wert; Großbuchstaben, 15 Zeichen, 65 Zeichen, `../x`, leer → `""`; nur im Formular, nicht aus `_once` der Adresse.
  - `TestTerminalWizOnceWithoutKey` (Unit, `h.db == nil`): `do` läuft genau einmal, Status und JSON von `do` kommen an, `Cache-Control: no-store`.
  - `TestTerminalOnceStates` (`integration`, `newATEnv`): neu → `onceNew`; nach `Settle(ok)` → `onceDone`; nach `Settle(false)` → wieder `onceNew`; offen gelassen mit `terminalOnceWait = 300 * time.Millisecond` → `onceBusy`; `created_at` um 3 min zurückgesetzt → `onceUnclear`; gleiche Kennung bei anderem Terminal-Benutzer → `onceNew`.
  - `TestTerminalWizOnceParallel` (`integration`): zwei Goroutinen rufen `terminalWizOnce` mit derselben Kennung und einem `do`, das 200 ms wartet und einen Zähler erhöht → Zähler 1; beide Antworten `ok:true`, genau eine mit `again:true`. Ein `do` mit `OK:false` → danach läuft ein zweiter Aufruf wieder (`onceNew`).
- [ ] **Step 2:** `go test ./internal/web -run 'TestTerminalOnceKey|TestTerminalWizOnceWithoutKey'` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestTerminalOnceStates|TestTerminalWizOnceParallel'` → FAIL (`undefined: terminalOnceKey`).
- [ ] **Step 3:** `terminal_once.go` nach den Signaturen oben.
- [ ] **Step 4:** Befehle aus Step 2 → PASS.
- [ ] **Step 5:** Commit `Terminal: Einmal-Kennung und JSON-Antwort für den Assistenten`.

### Aufgabe 2: Muster – Seite, Ablauf, Anlagenwahl, Leerlauf, Karte, Tastatur

**Files:**
- Create: `internal/web/terminal_wizard.go`, `web/static/terminal-wizard.js`, `internal/web/testdata/terminal_wizard_pure.js`, `internal/web/testdata/terminal_wizard_dom.js`, `deploy/lab/terminal-assistent/pruefung.js`, `deploy/lab/terminal-assistent/README.md`
- Modify: `internal/web/terminal_page.go:58-106` (Feld `Wiz terminalWizPage`), `:119-162` (`h.terminalWizardRoutes(r)` und `r.Get("/terminal/terminal-wizard.js", h.TerminalWizardScript)`), `:560-570` (`TerminalScript` über eine gemeinsame `terminalStaticScript(name)`); `internal/web/terminal_setup.go:28` (`terminalChoice` bekommt JSON-Namen `value`, `label`); `web/templates/terminal.gohtml:94-407` (CSS-Block), `:409` (Body unverändert), neuer Zweig `{{else if eq .Mode "assistent"}}` vor `{{else if eq .Mode "hmi"}}`, `:877-904` (Kartenleiste und Anmeldeteil als `{{define "t-cardbar"}}`/`{{define "t-cardlogin"}}`, im Modus `assistent` im Kopf bzw. im Fenster `data-tw-login`); `web/static/terminal.js:508-518` (Rückkehrzeit bei jeder Rücksetzung aus `body.dataset.idle`), `:868-888` (`render()` sendet `pdh-login-panel`), `:984` (neue Rückkehrzeit auch nach `body.dataset.idle`)
- Test: `internal/web/terminal_wizard_test.go`, `internal/web/terminal_wizard_integration_test.go`

**Interfaces:**
- Consumes: `terminalWizOnce`, `terminalWizSend`, `terminalWizReply` (Aufgabe 1); `terminalSetupGate`, `terminalPlantTree`, `terminalFnRoute`, `terminalSetupActor`, `renderTerminal` (Bestand).
- Produces (Go):
  - `type terminalWizardDef struct { Fn, Switch, Title string; Actor func(h *Handler, r *http.Request, uid, infra string) setupActor; Plant func(h *Handler, r *http.Request, uid, infra string) map[string]any; Extra func(d *terminalWizData) }` – `Fn` = Adressteil und Schlüssel im Skript, `Switch` = Schalter für `terminalFnRoute`, `Actor` liefert Person und das Recht dieser Funktion (`Can`), `Plant` die Daten der Leseroute (nur bei `Can`), `Extra` ergänzt Anfangsdaten (nur Rüsten).
  - `var terminalWizardDefs []terminalWizardDef` – in dieser Aufgabe **leer**; die Aufgaben 3–6 hängen je einen Eintrag an.
  - `type terminalWizNode struct { ID string "id"; Name string "name"; Parent string "parent" }`
  - `type terminalWizData struct { Fn string "fn"; Title string "title"; Root string "root"; RootName string "rootName"; Nodes []terminalWizNode "nodes"; Pick string "pick"; Card bool "card"; Person string "person"; Device bool "device"; Home string "home"; Back string "back"; Ago []terminalChoice "ago,omitempty"; Dur []terminalChoice "dur,omitempty" }` – `Pick` = Terminal-Anlage, wenn sie keine Unteranlagen hat; `Home` = `/terminal/info`, `Back` = `/terminal/neu`.
  - `type terminalWizPage struct { Fn, Title string; Can bool; Data terminalWizData }` (Feld `Wiz` von `terminalPage`; die Vorlage schreibt `Data` wie `pdh-boot` als `<script type="application/json" id="tw-data">`).
  - `func (h *Handler) TerminalWizardPage(d terminalWizardDef) http.HandlerFunc` – `GET /terminal/assistent/<fn>`: Tor `terminalSetupGate(w, r, "assistent")`, Baum, `Can = d.Actor(…, Wurzel).Can`; ohne `Can` Hinweis „Keine Berechtigung“ mit „Zurück“ (wie die heutigen Seiten).
  - `func (h *Handler) TerminalWizardPlant(d terminalWizardDef) http.HandlerFunc` – `GET /terminal/assistent/<fn>/anlage?infra=<id>`: Anlage nicht im Baum → 404 `{"step":"wo","error":"Diese Anlage gibt es an diesem Terminal nicht."}`; sonst 200 `{"can":<bool>, …d.Plant(…)}`, ohne `can` nur `{"can":false}`.
  - `func (h *Handler) terminalWizardRoutes(r chi.Router)` – je Eintrag die beiden GET-Routen unter `h.terminalFnRoute(d.Switch, …)`.
  - `func (h *Handler) TerminalWizardScript(w, r)` – liefert `web/static/terminal-wizard.js` wie `terminal.js`.
- Produces (Skript `web/static/terminal-wizard.js`; unter node `module.exports = TW`, im Browser `window.TW`, Start nur mit `#tw-data` und ohne `window.TW_MANUAL`):
  - `TW.register(fn, def)` – `def = { steps(s, env) → [Schlüssel …], render: {<Schlüssel>: function (ui, s)}, check: {<Schlüssel>: function (s) → '' | Fehlertext}, submit(s) → { url, fields: [[Name, Wert] …], files: [Blob …] }, read: true|false }`. Schlüssel `wo` und `pruefen` bringt das Muster mit.
  - `TW.start(doc, win)`; reine Hilfsfunktionen: `TW.pageSize(w, h, minW, minH, gap) → {cols, rows, size}` (mindestens 1×1), `TW.page(items, size, n) → {items, n, pages}` (n auf 0…pages−1 begrenzt), `TW.level(data, nodeId) → {here: {id, name}, crumbs: [{id, name}], items: [{id, name, kids}]}`, `TW.reply(status, isJSON, body) → {ok, step, text, again, unclear, busy, reload, offline}` (Netzfehler: `status = 0` → `offline`), `TW.warnAt(idle) → Sekunden`, `TW.newOnce(cryptoObj) → 32 Hex-Zeichen`.
  - Zustand `s` (nur im Arbeitsspeicher): `{ step, infra, infraName, plant: {<id>: Antwort der Leseroute}, once, fields …, sending }`; `once` entsteht beim ersten Absenden und bleibt für „Nochmal“.
  - Ereignisse, auf die das Skript hört: `pdh-card-login` (liest dann `[data-card-name]`), `pdh-login-panel`, `pointerdown`/`keydown` (Leerlauf), `visualViewport` `resize`.

Aufbau der Seite (Vorlage): `.tw` füllt den Körper (Höhe `var(--tw-h, 100vh)`); `.tw-head` (Titel, Anlage, Schrittpunkte mit `aria-label="Schritt 3 von 5"`, Person mit „Abmelden“ bzw. „Anmelden“/„Karte vorhalten“, Uhr `data-clock`), `.tw-mid` (Frage `h2`, Hinweis `role="alert"`, Raster), `.tw-foot` (links „Abbrechen“, Mitte Seitenzeiger, rechts „Zurück“ und „Weiter“/Abschlusstaste), `.tw-idle` (Hinweis „Noch da?“ mit „Weitermachen“), `.tw-done` („Danke“). Hochformat (`orientation: portrait`): Kopf zweizeilig, Fuß zweizeilig (Zurück/Weiter oben).

Ablauf „Absenden“: Taste gesperrt, solange gesendet wird (`s.sending`); `fetch(url, {method:'POST', credentials:'same-origin', headers:{Accept:'application/json'}, body: FormData mit fields + files + once})`; Ergebnis über `TW.reply`: `ok` → „Danke“ (Text `message`, bei `unclear` länger sichtbar: 6 s), nach 3 s `location.replace(data.home)`, Antippen sofort; `offline` → am Schritt „Keine Verbindung“ und Taste „Nochmal“ (dieselbe Kennung); `step` in den aktiven Schritten → dorthin springen, Text dort; sonst am aktuellen Schritt; `reload` → Antwort der Leseroute für die Anlage verwerfen und neu holen.

- [ ] **Step 1: Failing tests schreiben**
  - `TestTerminalWizardPureFunctions` (node, `testdata/terminal_wizard_pure.js` lädt das Skript per `require`): `pageSize(768, 270, 220, 72, 12)` → 3 × 3; `pageSize(100, 50, 220, 72, 12)` → 1 × 1; `page` mit 14 Einträgen und Größe 9 → Seite 2 hat 5, `n = 7` wird zu 1; `level` für einen Baum Wurzel › Halle › Linie: Wurzel zeigt Halle mit `kids:true`, Halle hat `crumbs` [Wurzel]; `reply(0, false)` → `offline`; `reply(422, true, {step:'wo', error:'x'})` → `{step:'wo', text:'x'}`; `reply(403, false, '<html>')` → Text „Keine Berechtigung“; `reply(404, false)` → „Diese Funktion ist am Terminal gerade ausgeschaltet.“; `warnAt(120)` = 100, `warnAt(30)` = 15; `newOnce` liefert 32 Hex-Zeichen und zweimal verschieden.
  - `TestTerminalWizardTemplate` (Unit, `renderTerminal` mit `terminalPage{Mode:"assistent", CardEvents:true, Wiz:…}`): `id="tw-data"` mit gültigem JSON (Wurzel, Knoten); `.tw-head` enthält `data-card-bar`, `data-card-name`, `data-card-logout`, `data-card-msg` und **kein** `data-pdh-open`; `data-tw-login` umschließt `id="login-panel"`; Skript `/terminal/terminal-wizard.js?v=`; Fuß mit „Abbrechen“, „Zurück“, „Weiter“. Für die Modi `info`, `neu`, `melden`: `data-card-bar` genau einmal und außerhalb von `.tw-head` (Teilvorlagen ändern dort nichts).
  - `TestTerminalWizardNoScrollCSS` (Unit): Block zwischen `/* tw: Assistent */` und `/* tw: Ende */` vorhanden, ohne `overflow(-y|-x)?:\s*(auto|scroll)` und ohne Farbwert (`#hex`, `rgb(`, `hsl(`).
  - `TestTerminalScriptWizardHooks` (Unit, Text von `terminal.js`): die Liste der Modi mit `location.reload()` bei `pdh-card-login` enthält `assistent` nicht; `render()` sendet `pdh-login-panel`; die Rückkehrzeit wird bei jeder Rücksetzung aus `body.dataset.idle` gelesen.
  - `TestTerminalWizardScriptBehaviour` (node, `testdata/terminal_wizard_dom.js` mit `script_dom.js`, Seite aus der echten Vorlage, Testfunktion `probe` mit Schritten `wo` → `pruefen`, registriert vor `TW.start`; Größen und Zeitgeber im Prüfskript nachgebildet):
    - **Wo?** zeigt Wurzel und 14 Unteranlagen in Seiten „1 / 2“ bei 800 × 480; Antippen einer Anlage mit Unteranlagen öffnet ihre Ebene, ein Blatt wählt und geht weiter; die Leseroute wird je Anlage einmal geholt (zweites Antippen derselben Anlage ohne `fetch`); `{"can":false}` → Hinweis „Keine Berechtigung für diese Anlage“, kein Weiter.
    - **Kartenwechsel:** `[data-card-name]` auf „B. Beispiel“ setzen und `pdh-card-login` (true) senden → Kopf zeigt B, Schritt und Eingaben unverändert, `location.reload` nie aufgerufen; `pdh-card-login` (false) → Kopf ohne Person, „Kürzel/Name“ erscheint am Schritt „Prüfen“.
    - **Leerlauf** (`data-idle="120"`): nach 100 s ist `.tw-idle` sichtbar; „Weitermachen“ blendet ihn aus, Schritt und Eingaben bleiben; nach weiteren 99 s nicht sichtbar, nach 100 s wieder; in der ganzen Zeit kein POST.
    - **Tastatur:** `visualViewport.height` 240 und `resize` → `--tw-h: 240px` am Körper, Klasse `tw-kb`, Fokus bleibt im Feld; zurück auf 480 → Klasse weg.
    - **Absenden:** zweimal „Weiter“ am Schritt „Prüfen“ → ein `fetch`; `fetch` scheitert → „Keine Verbindung“ und „Nochmal“, Eingaben stehen; „Nochmal“ sendet dieselbe `once`; Antwort 422 `{step:'wo'}` → Schritt „Wo?“ mit Text; Antwort 403 als HTML → Text „Keine Berechtigung“ am Schritt „Prüfen“; Antwort 200 `{ok:true}` → „Danke“, nach 3 s `location.replace('/terminal/info')`.
    - **Abbrechen:** ohne Eingabe → `location.replace('/terminal/neu')`; nach einer Anlagenwahl erst Rückfrage, „Weitermachen“ lässt alles stehen.
  - `TestTerminalWizardFrame` (`integration`, mit einer Test-Definition `probe`, die per Hand an `TerminalWizardPage`/`TerminalWizardPlant` übergeben wird): globales Terminal und Terminal ohne Anlage → 404; Knoten nur sichtbare, aktive, von der Wurzel erreichbare Anlagen; Terminal-Anlage ohne Unteranlagen → `pick` = Wurzel; Leseroute mit fremder Anlage → 404 mit `step:"wo"`; ohne Recht → `{"can":false}` ohne weitere Felder; `terminalWizardDefs` ist leer (keine Route erreichbar).
- [ ] **Step 2:** `go test ./internal/web -run 'TestTerminalWizard|TestTerminalScriptWizardHooks'` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run TestTerminalWizardFrame` → FAIL.
- [ ] **Step 3:** Umsetzen: `terminal_wizard.go`, Vorlagenzweig und Teilvorlagen, CSS-Block (nur Variablen; Raster mit `grid-template-columns: repeat(var(--tw-cols), 1fr)`, Höhe aus `--tw-h`), `terminal.js`-Haken, `terminal-wizard.js` (Muster und Schlüssel `wo`, `pruefen`).
- [ ] **Step 4: Vorschau und Prüfskript** – `TestTerminalWizardPreview` (übersprungen ohne `PDH_TW_PREVIEW`) schreibt je registrierter Funktion (in dieser Aufgabe nur die Testfunktion `probe`; das Prüfskript setzt dafür per Startskript `TW_MANUAL`, registriert `probe` wie `terminal_wizard_dom.js` und ruft `TW.start`) `<fn>-karte-dunkel.html`, `<fn>-ohne-hell.html` u. a. und `<fn>-anlage.json` (Baum mit 3 Ebenen, 14 Unteranlagen, Meldetexte/Gründe/Tasten in Testmenge). `deploy/lab/terminal-assistent/pruefung.js <vorschau> <bilder>`: beantwortet `/terminal/terminal-wizard.js`, `/terminal/terminal.js`, `/vendor/…` aus `web/static` (Symbole leer), die Leseroute aus der Vorschau, POST mit `{ok:true}`; geht je Größe (800×480, 480×800, 1024×600, 600×1024, 1280×800, 1920×1080, 820×1180) und Schema alle Schritte durch und prüft je Schritt `scrollHeight ≤ clientHeight + 1` für `html`, `.tw-mid` und das Raster, Fuß ganz im Bild, keine Konsolenfehler; Bild je Schritt. README mit Aufruf (Edge über `playwright-core` aus einem Ordner im Scratchpad).
- [ ] **Step 5:** Befehle aus Step 2 → PASS; dazu `go test ./internal/web -run 'TestTerminal|TestColorLiteralsRatchet'` grün (bestehende Terminal-Tests unverändert).
- [ ] **Step 6:** Commit `Terminal: Muster des Assistenten – ein Bildschirm, Anlagenwahl, Leerlauf, Karte ohne Neuladen`.

### Aufgabe 3: Störung als Assistent

**Files:**
- Modify: `internal/web/terminal_wizard.go` (Eintrag `stoerung`, gemeinsame `terminalReportWizard(typ string) terminalWizardDef`), `internal/web/terminal_report.go:202-291` (JSON und Kennung), `web/static/terminal-wizard.js` (Funktion `stoerung`), `web/templates/terminal.gohtml:856` (Kachel → `/terminal/assistent/stoerung`)
- Test: `internal/web/terminal_wizard_integration_test.go`, `internal/web/testdata/terminal_wizard_dom.js`, `internal/web/testdata/terminal_wizard_pure.js`

**Interfaces:**
- Consumes: Aufgaben 1–2; `easyTextsFor`, `easyTextOptions`, `easyValidate`, `easyComposeFrom`, `reportCreate`, `saveRecordPhotos`, `terminalReportPerm`, `terminalReportNotices` (Bestand).
- Produces:
  - Leseroute `GET /terminal/assistent/stoerung/anlage?infra=<id>` → `{"can":true,"texts":[{"id":"…","label":"Lager klemmt","kind":"mechanical"}]}` (`kind` leer = „fragen“; nur Texte mit `Type` `both` oder `fault`). `Actor`: `terminalSetupActor` für Person/Karte, `Can = (Karte oder Gerätesitzung) && terminalReportPerm(…, "fault", infra)`.
  - `POST /terminal/stoerung` mit `Accept: application/json`, Felder `infra`, `text_id`, `text`, `kind`, `state`, `name`, `once`, `files` (immer multipart). Antworten (`terminalWizReply`):

    | Fall | Status | `step` | Text |
    |---|---|---|---|
    | gemeldet | 200 | – | `message` „Störung gemeldet – danke.“ |
    | Fotos zu groß (Lesen des Formulars scheitert) | 413 | `foto` | „Die Fotos sind zu groß.“ |
    | weder Karte noch Gerätesitzung | 403 | `pruefen` | „Diese Seite ist nur für das Terminal selbst bestimmt.“ |
    | keine Anlage | 422 | `wo` | `terminalReportNotices["plant"]` |
    | Anlage nicht im Baum | 422 | `wo` | „Diese Anlage gibt es an diesem Terminal nicht.“ |
    | Recht fehlt | 403 | `pruefen` | `terminalReportNotices["perm"]` |
    | `easyValidate`: `text` / `kind` / `state` / `name`, `type` | 422 | `text` / `art` / `zustand` / `pruefen` | `terminalReportNotices["input"]` |
    | Meldetext gilt hier nicht | 422 | `was` (+ `reload`) | „Diesen Meldetext gibt es an dieser Anlage nicht (mehr).“ |
    | Bremse | 429 | `pruefen` | `terminalReportNotices["rate"]` |
    | Anlegen scheitert | 500 | `pruefen` | `terminalReportNotices["err"]` |

    Reihenfolge im Handler: Tor → Formular → Person/Gerät → Anlage und Recht → Prüfung → `terminalWizOnce` um Bremse, Anlegen, Fotos, Verlauf. Ohne `Accept: application/json` alles wie heute (Weiterleitungen).
  - `func terminalReportFail(code string, verr error) (status int, step string)` – Zuordnung nach der Tabelle (rein, ohne Datenbank).
  - Skript: Schritte `wo` → `was` (nur mit Texten; Taste „Eigener Text“) → `text` (Pflicht ≥ 3 Zeichen ohne Meldetext, sonst „Ergänzung (freiwillig)“; höchstens 2000) → `art` (entfällt, wenn der Meldetext eine Art hat) → `zustand` → `foto` (nur mit Kamera; bis 3, Vorschau, „Ohne Foto weiter“) → `pruefen` (Zusammenfassung; ohne Karte „Kürzel/Name (freiwillig)“, höchstens 40; Taste „Melden“). `TW.reportSteps(s, env)` als reine Funktion.

- [ ] **Step 1: Failing tests schreiben**
  - `TestTerminalReportFail` (Unit): jede Zeile der Tabelle.
  - `TestTerminalWizardReportSteps` (node, pure): ohne Texte `['wo','text','art','zustand','pruefen']`; mit Text der Art „mechanical“ ohne `art`; einzelne Anlage ohne `wo`; mit Kamera mit `foto`.
  - `TestTerminalWizardFault` (`integration`, Aufbau wie `TestTerminalReportFaultAndTicket`): Seite `/terminal/assistent/stoerung` mit Baum; Leseroute liefert den Meldetext nur an der Unteranlage; Schalter `stoerung` aus → Seite, Leseroute und POST 404. JSON-POST gemeldet → 200, Störung vom Terminal-Benutzer mit Kürzel in der Beschreibung; 2 Zeichen Text ohne Meldetext → 422 `text`, nichts angelegt; fremde Anlage → 422 `wo`; Terminal-Benutzer ohne `faults.edit` in der Abteilung der Unteranlage (an der Wurzel mit) → Leseroute `can:false`, POST 403 `pruefen`, nichts angelegt; **dieselbe `once` zweimal → eine Störung, zweite Antwort `again:true`**; **Kartensitzung A, dann B (Tabelle `terminal_card_sessions` umgeschrieben), dann POST → `created_by` = B**; ohne `Accept` weiter Weiterleitung `done=fault`.
  - `TestTerminalWizardScriptBehaviour` erweitern (Seite `stoerung`): Meldetext mit Art überspringt „Art“ (Punkte 5 → 4); „Eigener Text“ verlangt Text; Antwort 403 `pruefen` → Text am Schritt „Prüfen“, alle Eingaben noch da; Kartenwechsel am Schritt „Prüfen“ blendet „Kürzel/Name“ aus und zeigt die neue Person; gesendete Felder `infra`, `text_id`, `text`, `kind`, `state`, `name`, `once`.
- [ ] **Step 2:** `go test ./internal/web -run 'TestTerminalReportFail|TestTerminalWizard'` und `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestTerminalWizardFault|TestTerminalReport'` → FAIL.
- [ ] **Step 3:** Umsetzen; Foto-Verkleinerung wie `shrink` in `easy.gohtml:221-234` (lange Seite 1600 px, JPEG).
- [ ] **Step 4:** Befehle aus Step 2 → PASS (auch `TestTerminalReportFaultAndTicket` unverändert); Prüfskript für `stoerung` grün.
- [ ] **Step 5:** Commit `Terminal: Störung melden als Assistent`.

### Aufgabe 4: Ticket als Assistent

**Files:**
- Modify: `internal/web/terminal_wizard.go` (Eintrag `ticket` über `terminalReportWizard("ticket")`), `web/static/terminal-wizard.js` (Funktion `ticket`: wie `stoerung`, Frage am Schritt `was` „Was wird gebraucht?“, Danke „Ticket erstellt – danke.“), `web/templates/terminal.gohtml:857` (Kachel → `/terminal/assistent/ticket`)
- Test: wie Aufgabe 3

**Interfaces:**
- Produces: `GET /terminal/assistent/ticket`, `GET /terminal/assistent/ticket/anlage` (Texte mit `Type` `both` oder `ticket`), `POST /terminal/ticket` mit JSON wie Aufgabe 3 (`message` „Ticket erstellt – danke.“). Recht `tickets.edit` des Terminal-Benutzers.

- [ ] **Step 1: Failing tests** – `TestTerminalWizardTicket` (`integration`): Leseroute ohne Texte vom Typ `fault`; JSON-POST legt ein Ticket an; Kennung doppelt → ein Ticket; Schalter `ticket` aus → 404. DOM: Frage „Was wird gebraucht?“.
- [ ] **Step 2:** Tests laufen lassen → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** → PASS; Prüfskript für `ticket`.
- [ ] **Step 5:** Commit `Terminal: Ticket erstellen als Assistent`.

### Aufgabe 5: Stillstand als Assistent

**Files:**
- Modify: `internal/web/terminal_wizard.go` (Eintrag `stillstand`, Schalter `stillstand`), `internal/web/terminal_downtime.go:129-206` (JSON und Kennung in `terminalDowntimeAct`), `web/static/terminal-wizard.js` (Funktion `stillstand`), `web/templates/terminal.gohtml:867-873` (Kasten Stillstand auf „Neu“ → `/terminal/assistent/stillstand`)
- Test: wie Aufgabe 3

**Interfaces:**
- Consumes: `terminalDowntimeActor`, `terminalDowntimeInfo`, `downtimeNotice` (Bestand).
- Produces:
  - Leseroute → `{"can":true,"reasons":[{"id":"…","name":"Material fehlt"}],"running":{"reason":"Material fehlt","since":"seit 14:02 Uhr"}}` (`running` = `null`, wenn keiner läuft).
  - `terminalDowntimeAct(w, r, act string, do func(infra string, a setupActor) string)` – `act` ∈ `start`, `finish`; mit `Accept: application/json` über `terminalWizOnce`: `started` → 200 „Stillstand gemeldet.“, `ended` → 200 „Stillstand beendet.“, `running`/`none` → 409 `grund` + `reload`, `gone` → 422 `grund` + `reload`, `error` → 500 `grund`; Anlage nicht im Baum → 422 `wo`; ohne Recht → 403 `grund`; weder Karte noch Gerät → 403 `grund`. Texte aus `downtimeNotice`.
  - Skript: `wo` → `grund`: läuft ein Stillstand, Kasten mit Grund, „seit …“ und Taste „Ende“ (sendet `finish`); sonst Gründe als Tasten (blättern), darüber ohne Karte das Feld „Kürzel/Name (freiwillig)“; **Antippen eines Grundes beginnt sofort** (`start`, Felder `infra`, `reason_id`, `name`, `once`) → Danke. Ohne Gründe: „Keine Stillstandsgründe an dieser Anlage“.

- [ ] **Step 1: Failing tests** – `TestTerminalWizardDowntime` (`integration`): Leseroute mit Gründen und `running:null`; JSON-Start → 200 und Stillstand mit Grund; zweiter Start mit **neuer** Kennung → 409 `grund`, `reload:true`; derselbe Start mit **derselben** Kennung → 200 `again:true`, weiterhin genau ein Stillstand; Leseroute zeigt `running`; JSON-Ende → 200; Grund einer anderen Anlage → 422 `grund`; Schalter aus → 404. DOM: Antippen eines Grundes sendet sofort (kein Schritt „Prüfen“); 409 mit `reload` holt die Leseroute neu und zeigt „Ende“.
- [ ] **Step 2:** → FAIL.
- [ ] **Step 3:** Umsetzen (alte Weiterleitungen unverändert).
- [ ] **Step 4:** → PASS (auch die bestehenden Tests in `terminal_downtime_integration_test.go`); Prüfskript für `stillstand`.
- [ ] **Step 5:** Commit `Terminal: Stillstand als Assistent`.

### Aufgabe 6: Rüsten als Assistent (Start, Fertig)

**Files:**
- Modify: `internal/web/terminal_wizard.go` (Eintrag `rusten`, Schalter `ruesten`), `internal/web/terminal_setup.go:99-154` (JSON und Kennung in `terminalSetupAct`), `web/static/terminal-wizard.js` (Funktion `rusten`), `web/templates/terminal.gohtml:859` (Kachel → `/terminal/assistent/rusten`)
- Test: wie Aufgabe 3

**Interfaces:**
- Consumes: `terminalSetupActor`, `setupBarFor`, `setupNotice`, `setupStartFor`, `setupFinishFor` (Bestand).
- Produces:
  - Leseroute → `{"can":true,"buttons":[{"id":"…","name":"Werkzeug","current":false}],"running":{"text":"…","overrun":false},"fault":"","nachtragen":false}` (`running` = `null` ohne laufende Rüstzeit; `fault` = Text von `setupBarView.Fault`; `nachtragen` bleibt in dieser Aufgabe `false`).
  - `terminalSetupAct(w, r, act string, do …)` – `act` ∈ `start`, `finish`, `add`; Erfolg = Kennung `""` bzw. `added`; Texte `terminalSetupDone = map[string]string{"start": "Rüsten gestartet.", "finish": "Rüsten beendet.", "add": "Rüstzeit nachgetragen."}`; mit `Accept: application/json` über `terminalWizOnce`: `same`/`none` → 409 `taste` + `reload`, `gone` → 422 `taste` + `reload`, `rate` → 429 `taste`, `err` → 500 `taste`; Anlage nicht im Baum → 422 `wo`; ohne Recht oder ohne Karte/Gerät → 403 `taste`. Texte aus `setupNotice("de", …)`.
  - Skript: `wo` → `taste`: läuft eine Rüstzeit, oben Kasten mit Text, ggf. „Höchstdauer überschritten“ und Taste „Fertig“ (`finish`); darunter die Rüsttasten (blättern; die laufende gesperrt) und ohne Karte das Feld „Kürzel/Name (freiwillig)“; **Antippen einer Rüsttaste startet sofort** (`start`, Felder `infra`, `button_id`, `name`, `once`) → Danke. Ohne Tasten: „Keine Rüsttasten an dieser Anlage“.

- [ ] **Step 1: Failing tests** – `TestTerminalWizardSetup` (`integration`, Aufbau wie `terminal_setup_integration_test.go`): Leseroute mit Tasten und `running:null`; JSON-Start → 200; gleiche Taste mit neuer Kennung → 409 `taste`; gleiche Kennung → `again:true`, genau eine Rüstzeit; Leseroute `running` und `current:true`; JSON-Fertig → 200; Taste einer anderen Anlage → 422 `taste`; Terminal ohne `setup.edit` dort → `can:false` und 403; Schalter `ruesten` aus → 404. DOM: laufende Taste gesperrt, „Fertig“ sendet `finish`.
- [ ] **Step 2:** → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** → PASS (auch `terminal_setup_integration_test.go`); Prüfskript für `rusten`.
- [ ] **Step 5:** Commit `Terminal: Rüsten als Assistent`.

### Aufgabe 7: Rüstzeit nachtragen im Assistenten

**Files:**
- Modify: `internal/web/terminal_setup.go:89-93` (Auswahlwerte als `var terminalSetupAgo`, `terminalSetupDur []terminalChoice`, von `TerminalRustenPage` weiter genutzt), `:156-175` (JSON für `add`), `internal/web/terminal_wizard.go` (Eintrag `rusten`: `Extra` setzt `Ago`/`Dur`, Leseroute `nachtragen = can && len(buttons) > 0`), `web/static/terminal-wizard.js`
- Test: wie Aufgabe 3

**Interfaces:**
- Produces:
  - `POST /terminal/rusten/add` mit JSON: `added` → 200 „Rüstzeit nachgetragen.“; `badtime` → 422 `beginn`; `gone` → 422 `nachtaste` + `reload`; sonst wie Aufgabe 6.
  - Skript: am Schritt `taste` die Taste „Nachtragen“ (nur mit `nachtragen`) → `nachtaste` (Rüsttaste) → `beginn` (vor 15 min, 30 min, 1 h, 2 h, 4 h, 8 h) → `dauer` (5 min … 2 h, **nur Werte bis zum Beginn**) → `pruefen` (Zusammenfassung, ohne Karte „Kürzel/Name“, Taste „Nachtragen“). Jede Wahl ist „Antippen = weiter“. `TW.durFor(dur, ago) → dur` ohne Werte über `ago` (rein).

- [ ] **Step 1: Failing tests** – `TestTerminalWizardSetupAdd` (`integration`): JSON-Nachtragen → 200 und Rüstzeit mit Beginn ≈ jetzt − ago; `dur > ago` → 422 `beginn`; Kennung doppelt → eine Rüstzeit. Pure: `durFor` für ago 15 → 5, 10, 15. DOM: „Nachtragen“ fehlt ohne Tasten; Ablauf bis „Prüfen“, gesendete Felder `infra`, `button_id`, `ago`, `dur`, `name`, `once`.
- [ ] **Step 2:** → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** → PASS; Prüfskript für den Weg Nachtragen.
- [ ] **Step 5:** Commit `Terminal: Rüstzeit nachtragen im Assistenten`.

### Aufgabe 8: Abschluss

**Files:**
- Modify: `VERSION`, `CHANGELOG.md`, `web/templates/help.gohtml:1254-1257` (Rüsten, Stillstand) und `:1307-1308` (Störung und Ticket), `web/templates/widgets/help_figures.gohtml:541` (`hb-fig-terminal`: Kopf, eine Frage, Fuß), `AGENTS.md` (Liste „Offene Punkte“: neuer Punkt 59, Stand und Datum der Überschrift)
- Test: vorhandene `TestHelpChaptersMatch`, `TestHelpPageRenders`, `TestChangelogMatchesVersion`

- [ ] **Step 1: Version und Änderungsprotokoll** – `VERSION` = `0.82.114` (vorläufig; liegt `main` dann darüber, nächste Korrekturversion), Eintrag `## [0.82.114] – 2026-12-xx` mit `### Geändert` (Störung, Ticket, Stillstand und Rüsten am Anlagenterminal laufen als Assistent auf einem Bildschirm – eine Frage je Schritt, große Tasten, kein Scrollen; Kartenwechsel lädt die Seite nicht mehr neu; 20 Sekunden vor der Rückkehr fragt das Terminal „Noch da?“) und `### Behoben` (Eingaben gehen bei einer Fehlermeldung, beim Kartenwechsel und bei kurzer Netzstörung nicht mehr verloren; „Nochmal“ nach einer Netzstörung meldet nichts doppelt). Nur nennen, was gebaut ist (Abbruchregel).
- [ ] **Step 2: Handbuch** – die drei Abschnitte als „So geht's“-Schritte (`.hb-howto`, `.hb-steps`): „So meldest du am Terminal eine Störung oder ein Ticket“, „So meldest du einen Stillstand“, „So rüstest du und trägst eine Rüstzeit nach“; dazu je ein Satz zu Kopf (Person, Abmelden, Anmelden), Blättern, „Noch da?“ und „Keine Verbindung – Nochmal“; Rechte-Sätze unverändert übernehmen; was nicht gebaut ist, bleibt im heutigen Text. Skizze anpassen.
- [ ] **Step 3: AGENTS.md** – Punkt 59 „0.82.114 Terminal-Assistent Paket 1“ mit Entwurf, Plan, Branch, „keine Migration, kein neues Recht“, gebauten Funktionen, Ergebnis der Prüfungen, offenen Punkten (Abnahme am echten Gerät: Tastatur, Kartenleser, Berührung – Anwender; Paket 2: Vorgänge, Vorgangsleiste, Fertigstellen-Assistent im Rahmen, Wartungen starten/fertig melden, Zeiterfassung, HMI-Auswahl, Schichtplan; **Ausblick:** eigener kurzer Assistent „Entnahme für diese Anlage“ für Material; alte Formulare entfernen mit der nächsten Nebenversion).
- [ ] **Step 4: Prüfen** – `go vet ./...`, `go vet -tags integration ./internal/web`, `go test ./...`, `PDH_TEST_DSN=… go test -tags integration ./internal/web -run 'TestTerminal'` – grün bis auf die bekannten roten Tests aus AGENTS.md.
- [ ] **Step 5: Browserprüfung (lokal)** – `PDH_TW_PREVIEW=<scratchpad>/tw go test ./internal/web -run TestTerminalWizardPreview`, dann `node deploy/lab/terminal-assistent/pruefung.js <scratchpad>/tw <scratchpad>/tw-bilder` für alle gebauten Funktionen bei 800×480, 480×800, 1024×600, 600×1024, 1280×800, 1920×1080, 820×1180, hell und dunkel, mit und ohne Karte; dazu am Textschritt die sichtbare Höhe auf 240 px (Tastatur) – Fuß und Feld sichtbar. Ergebnis: kein Scrollen, keine Konsolenfehler; Bildschirmfotos im Scratchpad, Auswahl im Prüfbericht. Klassische Terminalseiten (Info, Neu) unverändert.
- [ ] **Step 6: Commit** `Handbuch und Änderungsprotokoll: Terminal-Assistent (0.82.114)`. Danach Schlussprüfung (Claude und Codex) und „Prüfung vor jedem Merge“ nach AGENTS.md (Version gegen `main`, Dopplungen bei Routen `/terminal/assistent`, `request_once`-Pfaden, Handbuch-Abschnitten).

---

## Selbstprüfung

1. **Abdeckung des Entwurfs:** Muster (3: Kopf, Mitte, Fuß, Regeln 1–10) → Aufgabe 2; Einmal-Kennung (3.6, 10.3) → 1; Fehler am Schritt (3.5, 10.4) → 1 und je Funktion; Leerlauf (3.7, 10.6) → 2; Kartenwechsel (3.8, 10.1) → 2 und 3; Anmelden im Kopf (3.9) → 2; Start/Ende (3.10, Entscheidung 2) → 2; Störung/Ticket (4) → 3, 4; Stillstand → 5; Rüsten → 6; Nachtragen → 7; Leseroute (5, 9.3, 10.2) → 2–6; JSON der POST-Routen, alte Formulare (9.2, 10.9) → 3–7; Tests (6) → alle; Browserprüfung (6) → 2 und 8; Handbuch und Änderungsprotokoll (6) → 8; Zeitplan und Abbruch (7, 10.5, Entscheidung 1) → Schnitt oben; Entscheidung 3 (Material später) und 4 (Wartungen Paket 2) → Ausblick in Aufgabe 8. Bewusst nicht hier: alles aus Paket 2 und Abschnitt 8 des Entwurfs.
2. **Namen:** `terminalOnceKey`, `terminalOnceClaim`, `terminalOnceSettle`, `terminalWizOnce`, `terminalWizReply`, `terminalWizSend`, `terminalWizardDef`, `terminalWizardDefs`, `terminalWizData`, `terminalWizNode`, `terminalWizPage`, `TerminalWizardPage`, `TerminalWizardPlant`, `terminalWizardRoutes`, `TerminalWizardScript`, `terminalReportWizard`, `terminalReportFail`, `terminalSetupDone`, `terminalSetupAgo`, `terminalSetupDur`; im Skript `TW.register`, `TW.start`, `TW.pageSize`, `TW.page`, `TW.level`, `TW.reply`, `TW.warnAt`, `TW.newOnce`, `TW.reportSteps`, `TW.durFor` – in allen Aufgaben gleich. Schrittschlüssel nur aus Festlegung 14.
3. **Review Focus:** fünf Punkte, je mit Test – 1 in Aufgabe 2 (DOM) und 3 (Server), 2 in Aufgabe 1 und 3, 3 und 4 in Aufgabe 2 (4 zusätzlich Browser in 8), 5 in Aufgabe 3.
4. **Lauffähig nach jeder Aufgabe:** 1 ändert ohne `once`/JSON nichts; 2 registriert keine Route (Liste leer); 3–7 schalten je eine Kachel um und lassen die alte Seite stehen; ein Wegfall von 5–7 hinterlässt keine Route, keinen Code im Skript und keinen Handbuchtext dazu.
5. **Umfang:** keine Funktionskörper; Algorithmen nur dort beschrieben, wo Signatur und Test sie nicht festlegen (Kennung, Ablauf „Absenden“).

## Fragen an den Anwender

Keine – der Bau kann ohne weitere Antwort beginnen.
