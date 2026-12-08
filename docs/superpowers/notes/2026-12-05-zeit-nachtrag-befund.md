# Befund zum Nachtrag 7a/7b (Zeit 1 – harte Regeln)

Stand: Branch des Pakets in `D:\pdh-zeit`, HEAD `a9a053a0`. Nur gelesen. Zeilenangaben beziehen sich auf diesen Stand.

## A. Wie es heute läuft

### Gehen und Pause gibt es nur am Terminal

- Gehen und Pause Beginn werden nur am Terminal gebucht: `POST /terminal/zeit/buchen` (`terminal_page.go:155`) → `TerminalZeitBuchen` (`terminal_zeit.go:872`) → `zeitBook` (`terminal_zeit.go:439-477`). `attGehen`/`attPauseBegin` kommen außerhalb von `attendance.go` und `terminal_zeit.go` nicht vor. Im PDH gibt es nur den **Nachtrag** von Anwesenheitsbuchungen (`AttendanceEventAdd`, `attendance.go:641`, INSERT `:686`). Er ändert keine Zeiten und bleibt so.
- `zeitBook` sperrt die Person (`timecheck.Lock`, `:445`) und liest den Zustand (`attStateNow`, `:448`). Danach prüft `attNext` den Übergang (`:452`). Bei Gehen und Pause Beginn beendet `workStopTx` (`:457`) die **Terminal-Arbeit** (`work_sessions`). Sie wird mit `FitGap` gebucht (`:250`): auf die freie Lücke gekürzt oder ohne Buchung. Danach folgen INSERT `attendance_events` (`:462`), Commit, Verlauf (`zeitStoppedHistory`, `:472`) und ein Meldungscode (`gehen_arbeit`, `gehen_kurz`, `gehen_ohne` …, `zeitNotices` `:605-620`).
- **Eine laufende Uhr der Zeiterfassung (`time_entries` ohne Ende) läuft heute beim Gehen und bei der Pause weiter.** `zeitBook` ruft kein `StopRunning` auf. Nur „Arbeit beginnen“ beendet sie (`zeitWorkStart`, `StopRunning` `:506`).
- Es gibt keine Nachfrage. Der Status des Vorgangs bleibt unverändert, auch bei der Terminal-Arbeit.
- Pause Ende startet nichts. Es bucht nur das Ereignis (`zeitBook` ohne `workStopTx`).
- Auch der Entwurf (Abschnitt 5.2, „Gehen“ ohne Nachfrage) und der Entwurf „Rundgang pausieren“ (Zeile 204–205: „Pause … stoppt die Uhr nicht von selbst (wie heute)“) gehen vom heutigen Verhalten aus.

### Wo eine Korrektur heute ablehnt

1. **Zeitbuchung bearbeiten** (`POST /time/{id}/edit-web`, `handler.go:867` → `TimeEditWeb` `:5030-5188`):
   - Ablauf: `Change` mit `timeOptsFromForm` (`handler.go:5151`). `timeOptsFromForm` (`time_write.go:157`) setzt keinen `Mode` → `Strict`. `precheck` (`busy.go:112`) wirft bei der ersten Belegung `*database.Refusal` mit dem Satz aus `overlapText` (`busy.go:144`). Das ergibt 409 bzw. unter htmx 200 mit `X-PDH-Error`.
   - Unverändert in derselben Minute bleibt ohne Prüfung: `keepSameMinute` `:5146` und der frühe Ausstieg in `Change` (`writer.go:181`).
   - Zusätzlich: Der Verlauf an archivierten Vorgängen (`timeArchivedHistory`, `:5178`) nennt die *eingegebenen* Zeiten `in.StartedAt/in.EndedAt`. Nach einem Einpassen wären das die falschen.
2. **Arbeitszeit am Terminal korrigieren** (`attWorkChange`, `attendance.go:807-999`):
   - `Change` bzw. `Create` mit `Opts{Mode: timecheck.Strict}` (`:949`, `:956`, `:964`, `:978`). Bei Ablehnung liefert `attFail` 422 mit dem Satz (`:636`).
   - **Darum lehnt auch eine unveränderte Korrektur ab** (Ledger Task 6 Minor 2/6): `workStopTx` bucht die Zeitbuchung gekürzt (FitGap). Die Sitzung behält aber ihren vollen Beginn (`:235` beendet die Sitzung mit `now`, der Zeiteintrag beginnt später). Die Korrektur schickt die Sitzungszeiten an `Change` (`:956`). Die weichen vom gekürzten Eintrag ab, deshalb greift der frühe Ausstieg nicht, `precheck` findet die frühere Buchung und lehnt ab.
   - Daneben lehnt eine eigene Prüfung Sitzung gegen Sitzung ab (`:935-942`, Code `overlap`). Sie betrifft nicht die Zeiterfassung.
3. Weitere Schreibwege mit `Strict`, **keine Korrekturen** (bleiben so): Zeiten des Abschluss-Assistenten (`completion.go:505`, `:513`, `:700`) und „Manuell erfassen“ (`timeOptsFromForm` über `TimeManualWeb`). Den Testweg `timetracking.Service.Update` (`timetracking.go:745`) schreibt keine Route (`Routes` `:784` ohne Update).

### Wer heute „Wartet“ setzen darf (genau)

- **Am Terminal:** Taste „Wartet“ (`TerminalVorgaengeWarten`, `terminal_vorgaenge.go:659`) über `vorgGate(…, vorgEditPerm)` → `vorgCan(r, a, k.EditPerm, it)` (`:181`).
  - Mit Karte zählen die Rechte der Kartenperson in der Abteilung des Vorgangs (`cardPersonCan`, `terminal_card_store.go:100`).
  - Ohne Karte zählt nur die Betriebsart `ohne_karte` mit dem Recht des Terminal-Benutzers an der Anlage (`terminalRoleCan`, `terminal_setup.go:185`) bzw. die freien Terminalrechte (`a.Free && terminalFreePerms[perm]`).
  - Nur aus `in_progress` (`:669`).
  - Schreibt direkt per UPDATE und `vorgHistory` „Am Terminal auf „wartet“ gesetzt (geht noch weiter)“ (`:679`).
- **Im PDH (Board und Assistent):** `completionMoveAllowed` (`completion.go:865`): (`work.board_move` ∧ `EditPerm` der Art, beide mit `hasPermRec` am Vorgang) ∨ `workMoveMine` (`work_move.go:156`: zugewiesen, verantwortlich, eigene Gruppe, bei Aufgaben auch Mitwirkende). Der Status wechselt bedingt über `workSetStatusFrom` (`work_move.go:334`).
- Beide Regeln hängen am Request (Kartenperson bzw. angemeldete Person). Für die *gehende* Person nach ihrer Abmeldung gibt es keine fertige Funktion. Zusammensetzen lässt sie sich aus `cardPersonCan` (beliebige `*users.User`) und `workMoveMine(ctx, k, id, uid)`. Die Person liefert `userByID` (`handler.go:3041`).

## Konflikte mit dem, was die Aufgaben 1–7 gebaut haben

1. **Meldungscodes:** `zeitNotices` und `noticeCode` kennen nur das Ende der Terminal-Arbeit (`gehen_arbeit`, `gehen_kurz`, `gehen_ohne`). Endet zusätzlich eine Zeit der Zeiterfassung, braucht es eigene Codes und eine Rangfolge wie `zeitNoticeRank` (`:542`). Sonst verdeckt der eine Hinweis den anderen. Vergessene Zeiten (Kappung auf die Regelarbeitszeit) müssen wie bei `start_zeit_vergessen` sichtbar bleiben.
2. **`FitGap` bleibt.** Board, Terminal-Arbeit und `Stop` nehmen bewusst die *späteste* Lücke (Aufgaben 5–7, Entwurf 5.1). 7b braucht einen **eigenen Modus** und darf `FitGap` nicht verändern, sonst ändern sich Board und Terminal mit.
3. **`Change` mit `FitGap`** behält heute ohne Lücke die alten Zeiten (`Skipped`, `writer.go:201-206`). Für die Korrektur soll es nach der Festlegung eine Ablehnung geben. Auch deshalb ein eigener Modus.
4. **Archiv-Verlauf in `TimeEditWeb`** nennt die eingegebenen Zeiten (siehe oben). 7b muss die gebuchten Zeiten aus dem `Result` nehmen.
5. **`attBack`** (`attendance.go:529`) leitet nur mit einem festen Code weiter. Ein Hinweis mit der gebuchten Strecke braucht Zusatzangaben in der Adresse (Zeitstempel, kein deutscher Text – wie `zeitFail` es begründet).
6. **Kartenwechsel lädt die Seite nicht neu:** `terminal.js:625` lädt nur neu, wenn sich der *Anmeldezustand* ändert (an/ab). Hält eine zweite Person ihre Karte vor, während die erste noch angemeldet ist, ersetzt `cardSessionStart` die Sitzung. Die Seite bleibt aber stehen, nur die Leiste wechselt den Namen (`showBar`). Der Übergabe-Dialog muss bei jedem `pdh-card-login` selbst neu laden.
7. **Statusabruf alle 30 s ruht, solange ein `.t-dialog` offen ist** (`terminal.js:631`), und die Inaktivität führt nach `data-idle` Sekunden zurück zum Schoner (`terminal.js:513`). Eine Nachfrage, die das Gehen erst nach der Antwort bucht, würde beim Weggehen das Gehen verlieren. Deshalb wird im Nachtrag **erst gebucht, dann gefragt**.
8. Texte am Terminal sind bekannt unübersetzt (Ledger Task 7). Die neuen Terminal-Texte bleiben ebenso nur deutsch. Die PDH-Texte aus 7b laufen über `tr` mit Katalogeintrag.
9. Keine Migration nötig: Die offene Nachfrage wird in `app_settings` gemerkt (Schlüssel bis 100 Zeichen, `migrations/045…:33`), wie es `vorgTokenStore` für das Abschluss-Token macht (`terminal_vorgaenge.go:788`).

## Berührung mit parallelen Paketen (nur am Code erkennbar)

### „Terminal-Assistent“ (Branch `feature/terminal-assistent`, nicht in diesem Branch)

- `internal/web/terminal_wizard.go` und `web/static/terminal-wizard.js` gibt es hier **nicht**. Erkennbar ist nur der Diff zum gemeinsamen Stand:
  - `terminal.gohtml`: +191 Zeilen, vor allem CSS ab `body[data-mode="zeit"]` und der Anmeldedialog;
  - `terminal.js`: +8 Zeilen, die Rückkehrzeit `data-idle` wird bei jeder Rücksetzung neu gelesen, `:513`;
  - `terminal_page.go`: neue Routen nach `:141`;
  - `terminal_once.go`: Einmal-Kennung.
- Der Zeit-Abschnitt der Vorlage (`terminal.gohtml:712-824`) und `terminal_zeit.go` werden dort **nicht** geändert. 7a ändert beide. Zu erwarten sind Merge-Konflikte nur in `terminal.gohtml` (CSS-Block nahe `data-mode="zeit"`) und in `terminal.js` (Inaktivität). Sie sind textlich, nicht fachlich.
- Fachlich: `terminal_once.go` bietet eine Einmal-Kennung je Absenden. Kommt das Paket vorher auf `main`, sollte `POST /terminal/zeit/weiter` sie nutzen statt einer eigenen `jti`-Prüfung. Bis dahin genügt die `jti` in `app_settings`.

### „Rundgang pausieren“ (Branch `feature/rundgang-pausieren`, Migration 260)

- Berührt `completion.go` (+104), `maintenance/steps*.go`, `app_work*.go`, `widgets/completion_wizard.gohtml` und die i18n-Kataloge. **Keine** Terminal-Zeitdateien.
- **Fachlicher Widerspruch:** Der dortige Entwurf (Zeile 204–205) sagt, „Pause Beginn“ stoppt die Uhr **nicht**. Die Entscheidung des Anwenders vom 05.12. (Punkt 1) ändert das. Der Rundgang-Entwurf muss nachgezogen werden (Hinweis an die Sitzungsleitung).
- **Wartung als Rundgang:** Dort heißt Unterbrechen „wartet“ mit Schild „unterbrochen“ samt Abschnitt (`end_kind = paused`). Antwortet die Person in 7a bei einem Wartungsauftrag „Nein“, setzt 7a nur „wartet“, wie die Taste am Terminal, ohne Abschnitt und ohne Schild. Bis das Rundgang-Paket auf `main` ist, passt das zum Bestand. Danach sollte „Nein“ bei einem Wartungsauftrag mit offenem Abschnitt das Unterbrechen des Rundgangs aufrufen. Das gehört in dessen Paket, nicht in 7a.
- **Sperren:** Rundgang sperrt Plan → Auftrag (`pg_advisory_xact_lock` je Auftrag) → Person. 7a sperrt in der Buch-Transaktion **nur die Person** und setzt den Status erst **nach dem Commit** in einer eigenen Anweisung, ohne Personensperre. Bei der Übernahme sperrt `zeitWorkStart` nur die übernehmende Person, in einer eigenen Transaktion. Keine Stelle in 7a hält eine Personensperre und greift danach nach Auftrag oder Plan. Es gibt also keinen Widerspruch.
- Der Rundgang-Entwurf (Zeile 303) lehnt beim Unterbrechen eine Überschneidung mit einem eigenen Eintrag ab (Strict). 7b ändert nur Korrekturen bestehender Buchungen, nicht diesen Weg.
