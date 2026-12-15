# Protokollierung Stufe 1 – Bauplan

> **Für ausführende Agenten:** Umsetzung mit superpowers:executing-plans, Aufgabe für Aufgabe, Test zuerst,
> je Aufgabe ein lokaler Commit.

**Ziel:** Protokolle als eigene Einträge (Entwurf, Freigegeben, Versendet) für Wartung und Zeit, mit Reiter,
Freigeben, Senden, Automatik, Zeitplan, Trigger und Vorlagen als Daten.

**Aufbau:** Das Paket `internal/modules/protocol` enthält Vorlagen, PDF-Ausgabe, Zeitschlitz-Rechnung und
Speicher (ohne Web). `internal/web/protocol_*.go` enthält Rechte, Datensammeln, Seiten, Versand und Hintergrundlauf.

**Technik:** Go, pgx, fpdf mit eingebetteten Go-Schriften, gohtml, keine neue Bibliothek.

**Entwurf:** `docs/superpowers/specs/2026-12-15-protokollierung-design.md` (Stufe 1).

## Feste Vorgaben

- Migrationen ab 330 (`330_protocols`, `331_protocol_permissions`), Kennungen `pdh_uuid_v7()`.
- Version 0.82.186 mit eigenem CHANGELOG-Eintrag.
- Rechte `protocols.view|create|release|send|admin` mit Abteilungsebene, Kategorie „Protokollierung“.
  Vergabe: view+create an Rollen mit `maintenance.edit`; release+send an admin, manager; admin an admin.
  `asset_manager` und eine Rolle `meister` bekommen release, falls sie `maintenance.edit` haben oder so heißen
  (Entwurf „Über die Rolle: Admin, Manager, Anlagenverantwortliche/r und Meister“): release an admin, manager,
  asset_manager, meister.
- Nummern `WP-JJJJ-0001`, `ZP-JJJJ-0001`; Jahr = Erzeugungsjahr in Firmenzeit.
- Freigegebenes PDF liegt in der Datenbank und ist per Trigger unveränderlich; nichts davon unter `/uploads`
  außer den zwei Wartungs-Anhängen, die heute schon dort liegen.
- Fehlertexte nur über `database.UserError`/`errText`/`plainErr`.
- Kein Freigeben/Senden unter Systembenutzer, Leitstand-Besuch, übernommener Sitzung.
- Zeitplan und Trigger nicht am Spiegel, nicht in der Wartung; nichts doppelt.
- Alle Texte deutsch und über `t`; Übersetzungen en, mk, ro, tr.
- Gestaltungswerte nur aus `tokens.css`, keine Vorlagen-Syntax in `web/static/ui/`.
- `kind` bleibt Text ohne CHECK, Vorlagen sind Daten – Stufe 2 bis 4 brauchen keinen Umbau.

## Festlegungen beim Planen

1. Gelöscht werden nur Entwürfe, mit `protocols.admin` in allen Abteilungen des Protokolls.
2. Je Nummer höchstens ein Entwurf. Der Vermerk „ersetzt durch Fassung n“ steht an Eintrag und Liste,
   nicht im alten PDF.
3. Verantwortliche Person ohne Recht darf ansehen, drucken und freigeben (nicht senden), immer nur im
   Rahmen der Sichtregeln. Beim Zeitprotokoll: Vorgesetzte oder Abteilungsleitung **jeder** enthaltenen Person.
4. Ein Zeitprotokoll speichert seine Buchungen (`protocol_entries`); die Sicht wird je Betrachter mit den
   Regeln der Zeiterfassung darüber geprüft.
5. Automatik aus: beim Abschluss entsteht weder PDF noch Eintrag, die Meldung geht ohne Verweis raus.
6. Zeitplan-Regeln erzeugen Entwürfe; verschickt wird nur über den Trigger „Protokoll freigegeben“.
   Ohne Buchungen entsteht kein Protokoll (Regel vermerkt das). Neue und geänderte Regeln holen nichts nach;
   nach Ausfall wird nur der jüngste Termin nachgeholt.
7. Versand, bei dem unklar ist, ob er rausging (Abbruch im Zustand `sending`), wird nie von selbst
   wiederholt und steht als „Versand unklar“ da.

## Prüfschwerpunkte

1. Doppelklick oder zwei Personen geben gleichzeitig frei: genau eine Freigabe, ein PDF, ein Versand (Aufgabe 7).
2. Buchung läuft noch oder wurde nach dem Erzeugen gestartet: Freigabe gesperrt mit Grund (Aufgabe 7).
3. Person mit Recht nur in einer Abteilung öffnet ein Protokoll mit Zeiten zweier Abteilungen: 403 (Aufgabe 5).
4. Wartung wird zurückgeholt und erneut abgeschlossen: neue Fassung, altes freigegebenes PDF bleibt am
   Auftrag (Aufgabe 4).
5. Sehr langer Text, viele Fotos, fremde Schriftzeichen oder leerer Abschnitt: PDF entsteht ohne Fehler und
   bricht um (Aufgabe 2).

---

### Aufgabe 1: Migrationen

**Dateien:** neu `migrations/330_protocols.up.sql`, `migrations/331_protocol_permissions.up.sql`;
ändern `migrations/checksums.txt`, `internal/web/rbac_guard.go` (Kategorie), ggf. `pkg/database`-Listen.

**Erzeugt:** Tabellen `protocol_templates`, `protocol_numbers`, `protocols`, `protocol_entries`,
`protocol_persons`, `protocol_sends`, `protocol_schedules`, `protocol_schedule_runs`, `protocol_triggers`,
`protocol_events`; Spalte `maintenance_tasks.completed_by`; Trigger `protocols_frozen` (nach Freigabe sind
`pdf, pdf_name, snapshot, number, version, kind, released_at, released_by` nicht änderbar, Löschen verboten).

- [ ] SQL schreiben, mit `PDH_MIGRATIONS_APPEND=1 go test ./pkg/database -run TestMigrationsFrozen` eintragen,
  Datenbank `pdh_protokoll` anlegen und migrieren.
- [ ] Test `protocol/store_integration_test.go`: `TestReleasedProtocolFrozen` (UPDATE auf pdf und DELETE
  schlagen fehl; `replaced_by`, `state=sent`, `task_attachment_id` gehen).
- [ ] Commit.

### Aufgabe 2: Vorlagen als Daten und PDF

**Dateien:** `internal/modules/protocol/{model,template,builtin,render}.go`, `render_test.go`.

**Erzeugt:**

```go
type Kind string // KindMaintenance="maintenance", KindTime="time"
type Template struct{ Key string; Kind Kind; Name, Orientation string; Margin float64; Header, Body, Footer []Element }
type Element struct{ Type, Text, Field, Source string; X, Y, W, H float64; Columns []Column; Style Style; HideEmpty bool }
// Type: text, field, table, kpi, image, photos, line, box, signature
type Column struct{ Key, Title string; W float64; Align string }
type Style struct{ Size float64; Bold, Italic bool; Color, Align, Fill string; Border bool }
type Data struct{ Fields map[string]string; Images map[string]string; Tables map[string]Table; Photos map[string][]Photo }
type Table struct{ Rows []Row }
type Row struct{ Cells map[string]string; Group, Sum, Muted bool }
type Stamp struct{ Draft bool; ReleasedBy string; ReleasedAt time.Time; SelfReleased, Partial bool; Number string; Version int }
func Builtin(kind Kind) Template
func Render(t Template, d Data, s Stamp) ([]byte, error)
```

Platzhalter `{feld}` in Text; Elemente, deren Y-Bereiche sich überlappen, bilden ein Band; wächst ein Band,
rücken die folgenden nach unten; Tabellen brechen mit wiederholter Kopfzeile um; `HideEmpty` entfernt Höhe.

- [ ] Tests: `TestRenderDraftAndRelease` (beide PDFs beginnen mit `%PDF`, Entwurf größer 0, kein Fehler),
  `TestRenderPaginatesLongTable` (200 Zeilen → mehr als 3 Seiten), `TestRenderHostileInput` (Emoji,
  10 000 Zeichen ohne Leerzeichen, fehlendes Foto, leere Tabellen), `TestBuiltinTemplatesValid`
  (JSON-Rundlauf unverändert, alle Elemente im Blatt).
- [ ] Implementieren, grün, Commit.

### Aufgabe 3: Speicher und Zeitschlitze

**Dateien:** `protocol/{store,schedule}.go`, `schedule_test.go`, `store_integration_test.go`.

**Erzeugt:** `Store{db}` mit `Create(ctx, tx, *Protocol) error` (vergibt Nummer und Fassung),
`Get`, `List(ctx, Filter)`, `UpdateDraft`, `Release(ctx, tx, id, ReleaseInfo, pdf) (bool, error)` (bedingt auf
`state='draft'`), `Delete`, `Sends`, Vorlagen-Abgleich `Template(ctx, kind)`;
`func DueSlot(f Frequency, weekday, monthday int, at string, now time.Time) (slot time.Time)` und
`func Period(p string, slot time.Time) (from, to time.Time)` (`prev_day|prev_week|prev_month`).

- [ ] Tests: `TestDueSlot` (täglich/wöchentlich/monatlich, Monatstag 31 im Februar = letzter Tag,
  Zeitumstellung), `TestPeriod`, `TestNumbersAndVersions` (parallel 20 Anlagen: keine Doppelung; neue
  Fassung gleiche Nummer; zweiter Entwurf je Nummer abgelehnt).
- [ ] Implementieren, grün, Commit.

### Aufgabe 4: Wartungsprotokoll und Automatik beim Abschluss

**Dateien:** `internal/web/protocol_maint.go`, `protocol_hook.go`, ändern `maintenance_protocol.go`,
`protocol_maint_integration_test.go`.

**Erzeugt:** `h.maintData(ctx, taskID) (protocol.Data, maintMeta, error)`;
`h.generateMaintProtocol(ctx, taskID, userID string, origin string) (string, error)` (neuer Entwurf, vorhandenen
Entwurf auffrischen oder neue Fassung); Hook ersetzt `saveMaintenanceProtocol` (setzt `completed_by`,
legt bei Automatik die zwei Anhänge wie bisher an, merkt Anhang-Kennungen, stellt das Ereignis
`maintenance_completed` in `protocol_events`). `h.publishReleased(ctx, p)` ersetzt die zwei Anhänge.
Einstellung `protocols.auto.maintenance` (Vorgabe „1“).

- [ ] Tests: Abschluss erzeugt Entwurf + 2 Anhänge + `completed_by`; Automatik aus → nichts davon;
  erneuter Abschluss mit Entwurf → derselbe Eintrag; mit freigegebener Fassung → Fassung 2, Anhänge
  unverändert; alter Auftrag ohne feststellbare Person → „Ausführende Person nicht erfasst“.
- [ ] Implementieren, `maintenance_protocol_test.go` anpassen, grün, Commit.

### Aufgabe 5: Zeitprotokoll, Rechte und Sicht

**Dateien:** `internal/web/protocol_access.go`, `protocol_time.go`, `protocol_access_integration_test.go`;
ändern `perm_gate.go`.

**Erzeugt:** `h.timeData(r *http.Request, sel timeSel) (protocol.Data, timeMeta, error)` mit
`timeSel{Subject string /*person|group|department*/; ID string; From, To time.Time}` (nutzt `timeFilter`,
`h.timeScope`; `timeMeta{Entries, Persons, DeptGroups, Partial, Running}`);
`h.protoCan(r, p, action) (bool, string /*Grund*/)` mit `action` view|release|send|delete|regenerate;
`h.userRequest(ctx, uid) (*http.Request, bool)` (false bei deaktiviert);
gateRules für `POST /protocols` (create), Einstellungsseiten und Löschen (admin).

- [ ] Tests: eigene Zeiten mit view sichtbar; fremde Abteilung 403; Protokoll über zwei Abteilungen braucht
  beide; Vorgesetzte darf freigeben ohne Recht; Systembenutzer nie freigeben/senden; „Auszug“ gesetzt, wenn
  die erstellende Person nicht alles sieht; unbestätigte Buchung gekennzeichnet und nicht summiert;
  Wartung nur mit Sicht auf den Auftrag.
- [ ] Implementieren, grün, Commit.

### Aufgabe 6: Liste, Erstellen, Ansehen, Drucken, Rahmen

**Dateien:** `internal/web/protocol_pages.go`, `web/templates/protocols.gohtml`, `protocol_new.gohtml`,
`protocol_detail.gohtml`; ändern `handler.go` (Routen), `nav.go`, `nav_areas.go`, `ribbon.go`,
`page_templates.go`; `protocol_pages_integration_test.go`, `protocol_ribbon_test.go`.

**Erzeugt:** `GET /protocols` (Filter `kind,state,from,to,infra,person`, Auswahlhaken),
`GET /protocols/new`, `POST /protocols`, `GET /protocols/{id}`, `GET /protocols/{id}/pdf`,
`POST /protocols/{id}/regenerate`, `POST /protocols/{id}/delete`, `POST /protocols/bulk`
(`action=print` → ZIP). Seite `protocols`; fester Reiter „Protokollierung“ vor „Ansicht“ mit Erstellen,
Auswählen, Drucken, Freigeben, Senden, Automatik, Zeitplan, Trigger; ohne Auswahl grau mit Grund;
klassisch Menüpunkt „Protokolle“ (Gruppe Arbeit) und dieselben Knöpfe auf der Seite.

- [ ] Tests: Reiter in jedem Bereich nur mit `protocols.view`, direkt vor `ansicht`; Liste zeigt nur
  Sichtbares; Drucken eines fremden Protokolls 403; Klassik-Menüpunkt; vorhandene Rahmentests grün.
- [ ] Implementieren, grün, Commit.

### Aufgabe 7: Freigeben, neue Fassung, Senden

**Dateien:** `internal/web/protocol_actions.go`, `protocol_mail.go`, Tests.

**Erzeugt:** `POST /protocols/{id}/release`, `.../new-version`, `.../send`; bulk `release|send`;
`h.releaseProtocol(r, id) error`; `h.sendProtocol(ctx, p, recipients []string, by sendBy) error`
(multipart/mixed, `sendRawGraph`/`sendRawSMTP`, Zeile in `protocol_sends` vor dem Versand `sending`);
`protocolMIME(from, to []string, subject, html, filename string, pdf []byte) []byte`.

- [ ] Tests: gleichzeitige Freigabe (nur eine gewinnt); laufende Buchung sperrt mit Grund; „selbst
  freigegeben“; Entwurf senden abgelehnt; Mail hat PDF-Anhang und Empfänger; Fehler beim Versand steht am
  Protokoll, Stand bleibt „Freigegeben“; neue Fassung → alte trägt „ersetzt durch“; Anhänge getauscht.
- [ ] Implementieren, grün, Commit.

### Aufgabe 8: Automatik, Zeitplan, Trigger und Hintergrundlauf

**Dateien:** `internal/web/protocol_rules.go`, `protocol_jobs.go`, `web/templates/protocol_rules.gohtml`;
ändern `cmd/server/main.go`; Tests.

**Erzeugt:** `GET/POST /protocols/automatik`, `/protocols/zeitplan`, `/protocols/trigger`;
`h.runProtocolSchedules(ctx, now)`, `h.runProtocolEvents(ctx)`, `h.StartProtocolJobs(ctx)` (jede Minute;
überspringt Spiegel und Wartung). Regel ruht mit Grund, wenn die anlegende Person deaktiviert ist oder
`protocols.create` verloren hat; Fehler steht an der Regel, nächster Lauf versucht es erneut.

- [ ] Tests: zweimaliger Lauf erzeugt ein Protokoll; Fehler dann Erfolg ohne Doppelung; neue Regel holt
  nichts nach; deaktivierte Person → ruht; Trigger „freigegeben“ sendet genau einmal, „Wartung
  abgeschlossen“ benachrichtigt Freigabeberechtigte; Einschränkung nach Abteilung greift; Spiegel: nichts.
- [ ] Implementieren, grün, Commit.

### Aufgabe 9: Handbuch, Änderungsprotokoll, Übersetzungen, Version

**Dateien:** `web/templates/help.gohtml`, `internal/web/help.go` (Kapitel `protokolle`),
`widgets/help_figures.gohtml`, `CHANGELOG.md`, `VERSION`, `web/i18n/{en,mk,ro,tr}.json`, `AGENTS.md` (Punkt).

- [ ] Kapitel mit So-geht’s für Erstellen, Freigeben, Senden, Automatik, Zeitplan, Trigger und
  Betriebsrats-Hinweis; `go test ./internal/web -run "TestHelp|TestChangelog|TestI18n|TestColor|TestUI"` grün;
  Commit.

### Aufgabe 10: Prüfung

- [ ] `go vet ./...`, `go vet -tags integration ./...`, `go test -timeout 45m ./...`,
  `go test -tags integration -p 1 -timeout 45m ./...` (Git Bash, `PDH_TEST_DSN`).
- [ ] Browserprüfung mit `pdh_protokoll_ui` (Fiori/Fluent, hell/dunkel, 390/1366 px, beide Rahmen).
- [ ] Codex-Prüfung des Diffs, Befunde beheben, nachprüfen.
