# Terminal-Testzugriff – Bauplan

**Goal:** Ein Terminal lässt sich per Direktlink in der eigenen Anmeldung bedienen (Testansicht), ohne Wandgerät;
Buchungen sind echt und tragen den Namen der angemeldeten Person.

**Architecture:** Alle Terminal-Seiten bestimmen das Terminal über `terminalUserID`. Ein signiertes Cookie
(Person + Terminal, 8 h) macht daraus die Testansicht; sie wird bei jeder Anfrage neu geprüft (Sitzung, Recht,
Schalter). Drei Nähte in `internal/web/terminal_test_view.go`: welches Terminal, „ist das der Terminalbildschirm“,
wer ist die Person (statt Kartensitzung).

**Spec:** `docs/superpowers/specs/2026-12-14-terminal-testzugriff-design.md`

## Global Constraints

- Migration 285, Recht `terminal.test` („Terminal zum Testen öffnen“, Kategorie „Infrastruktur & Anlagen“), allen
  Rollen ohne Abteilung; gilt nur „überall“ (`hasPermEverywhere`). Spalte `terminal_settings.test_link`
  (BOOLEAN NOT NULL DEFAULT false). Prüfsumme mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen`.
- Cookie `pdh_term_test`: HS256 mit eigenem, aus `jwtSecret` abgeleitetem Schlüssel (nie als Sitzung nutzbar),
  `sub` = Person, `term` = Terminal, 8 h, HttpOnly, SameSite=Lax, Path `/`, Secure bei https.
- Testansicht nie aus Kopfzeile, Adresse oder Formularfeld ableiten.
- Ohne Cookie bleibt jedes Verhalten unverändert.
- Version 0.82.173, Handbuch `id="terminal"`, Übersetzungen en/ro/tr/mk, CRLF, Farben aus Variablen,
  kein neues Inline-Skript in `base.gohtml`. Texte für Anwender deutsch, ohne Wortlaut der Datenbank.

## Review Focus

1. Testansicht schreibt, beendet, übernimmt, verlängert nie `terminal_card_sessions` und keine PDH-Übergabe.
2. Recht und Schalter werden je Anfrage geprüft; fremdes, verändertes, abgelaufenes Cookie gibt nichts;
   Abmelden entfernt es; eine Systembenutzer-, Geräte- oder Override-Sitzung beachtet es nicht.
3. Handelnde Person = angemeldete Person mit ihren Rechten, wo eine Kartenperson handelt; die Rechte des
   Terminals geben nie mehr als am Wandterminal mit Karte.
4. Jede Terminal-Seite öffnet in der Testansicht; HMI nur im Anlagenbaum des Terminals; kein Kartenleser, kein
   Zahnrad; „PDH öffnen“ geht direkt ins PDH.

## Nähte (Signaturen)

```go
// terminal_test_view.go
type testView struct { TermID, TermName string; Person *users.User }
func testViewPath(p string) bool            // /terminal, /terminal/*, /inventory/book*, /bm*, /complete/*
func (h *Handler) testViewSigned(person, term string, ttl time.Duration) (string, error)
func (h *Handler) testViewClaims(r *http.Request) (person, term string, ok bool)
func (h *Handler) testViewAllowed(r *http.Request, termID string) (*testView, bool)  // Sitzung, Recht, Schalter
func (h *Handler) testView(r *http.Request) *testView                               // Pfad + Cookie + Allowed
func (h *Handler) terminalScreen(r *http.Request) bool                              // Gerätesitzung oder Testansicht
func (h *Handler) screenPerson(r *http.Request, termID string) (*users.User, error) // Testperson, sonst Kartensitzung
```

`terminalDeviceSession` bleibt für: Zahnrad, `SettingsEvents`, `CardEvents`, Kartenwege, `/terminal/events`,
PDH-Übergabe. Alle übrigen Stellen nehmen `terminalScreen`; alle Stellen mit `cardSessionPerson` für die handelnde
Person nehmen `screenPerson`.

Prüfaufrufe (Git Bash): `export PDH_TEST_DSN='postgres://pdh:lab-pdh-test@127.0.0.1:54330/pdh_test_termtest?sslmode=disable'`,
dann `go test -tags integration ./internal/web -run TestTerminalTestView 2>&1 | cut -c1-200 | tail -40`.

## Aufgaben

### 1. Migration, Recht, Kern

Dateien: `migrations/285_terminal_testzugriff.up.sql`, `migrations/checksums.txt`,
`internal/web/terminal_test_view.go`, `internal/web/terminal_test_view_integration_test.go`,
`internal/web/terminal_location.go`, `internal/web/session_cookie.go` (Abmelden löscht das Cookie).

- `TestTerminalTestViewCookie`: ohne Recht, Schalter aus, fremde Person, verändertes, abgelaufenes Cookie,
  Systembenutzer, Gerätesitzung, Rückkehr-Token, unbekanntes Terminal → `testView` nil; sonst Terminal und Person.
  Sitzungstoken als Testcookie und Testcookie als Sitzung werden abgelehnt.
- `TestTerminalTestViewSeam`: `terminalUserID` liefert das Testterminal nur auf den Pfaden oben.

### 2. Link, Anmeldung mit Rücksprung, Beenden

Dateien: `terminal_test_view.go`, `terminal_page.go` (`terminalRoutes`), `handler.go` (`authMiddleware`).
Wege: `GET /terminal/test/{id}` (setzt Cookie, 303 auf `/terminal`; sonst 403 mit einem gleichen Text),
`POST /terminal/test/beenden` (löscht, 303 auf `/`).

- `TestTerminalTestViewOpen`: 303 und Cookie; 403 bei Schalter aus/ohne Recht/geänderter Kennung; Gast → 302 auf
  `/login?next=%2Fterminal%2Ftest%2F<id>`; Beenden setzt `MaxAge<0`; Abmelden ebenso.

### 3. Seiten, Person, Schreibwege

Dateien: `terminal_page.go`, `terminal_setup.go`, `terminal_downtime.go`, `terminal_report.go`, `terminal_wizard.go`,
`terminal_vorgaenge.go` (auch `terminalTokenValid`), `terminal_zeit.go`, `terminal_wartung.go`, `terminal_hmi.go`,
`terminal_leiste.go`, `terminal_free.go`, `terminal_sensors.go`, `terminal_global.go`, `terminal_pdh.go`.

- Schoner beendet in der Testansicht keine Kartensitzung; `POST /terminal/pdh` leitet direkt auf
  `pdhHandoffNext(next)`.
- `TestTerminalTestViewPages`: jede GET-Seite 200 ohne Zahnrad, `data-card-events`, `data-settings-events`;
  `neu`, `info`, `rusten`, `stillstand`, `assistent/*`, `vorgaenge`, `zeit`, `wartung`, `schichtplan`, `hmi`,
  `sensors.json`; global: `/terminal` mit `data-mode="global"`, `slides.json` 200; Bildschirmschoner-Folien.
- `TestTerminalTestViewKeepsCardSession`: Kartensitzung am Gerät bleibt (Person, `last_seen_at`) nach allen
  Seiten und Buchungen.
- `TestTerminalTestViewBooking`: Störung melden, Rüsten, Stillstand, Zeit, Vorgang starten/beenden (Token) tragen die
  Testperson; Vorgang ohne eigenes Recht 403.
- `TestTerminalTestViewHMI`: fremde Anlage 404.

### 4. Material buchen und Betriebsmittel

Dateien: `material_book.go` (`bookTerminalFor`), `bm.go`, `bm_kiosk.go`, `bm_terminal.go`.
`func (h *Handler) bmTerminalUID(r) string` (Systembenutzer oder Testterminal) ersetzt die `IsSystemUser`-Stellen.

- `TestTerminalTestViewMaterialBM`: Schalter aus → 403; an → Terminal-Darstellung, Buchung auf die Person; BM sieht
  nur das Terminal-Lager; ohne eigenes `inventory.book` keine Buchung.

### 5. Hinweisleiste und Skript

Dateien: `web/templates/widgets/terminal_testbar.gohtml`, `terminal.gohtml`, `terminal_vorgang.gohtml`,
`inventory_book.gohtml`, `bm.gohtml`, `handler.go` (`BaseData.TestTerminal`), `web/static/terminal.js`.
`body[data-test="1"]`: kein `/terminal/events`, kein Zwischenspeicher, kein Sprung zur Startseite des Geräts.

- `TestTerminalTestViewBanner`: Text „Testansicht – Buchungen sind echt“ und „Testansicht beenden“ auf allen Seiten;
  am Wandgerät nie.

### 6. Karte „Testzugriff“

Dateien: `user_detail.go`, `user_detail.gohtml`, `handler.go` (`POST /users/{id}/terminal-test`),
`terminal_test_view.go` (`TerminalTestSwitchWeb`). Recht wie Koppeln (`canManageUsers` und `outranksRole`,
Ziel Systembenutzer), Eintrag im Verlauf.

- `TestTerminalTestViewSwitch`: speichern an/aus, ohne Recht 403, Nicht-Systembenutzer 400; Karte zeigt Link und
  QR nur bei eingeschaltetem Schalter.

### 7. Handbuch, Änderungsprotokoll, Version, Übersetzungen, Gesamtlauf, Browserprüfung
