# Bestand Archiv und Zurückholen (02.12.2026, für 0.82.102)

Erhoben für AGENTS.md Punkt 45. Nur gelesen. Nächste Migration: 248.

## Erledigt heißt heute schon archiviert
- Tickets, Störungen, Aufgaben: jeder Abschluss setzt `resolved_at` **und** `archived_at` in derselben
  Anweisung (faults/repository.go:111,198,238; faults/service_handler.go:251; tickets/tickets.go:229,280,415;
  tickets/resolve.go:225; tasks/resolve.go:196,244,391; extsync/target.go `archiveTx`; recmove.go:577).
- Wartungsaufträge, Rüstzeiten, Stillstände: Spalte `archived_at` vorhanden, wird nie gesetzt.
- Auslöser `pdh_reopen_unarchive` (Migration 108, nur tickets/faults/tasks): Wechsel auf einen offenen Status
  leert `archived_at` und `resolved_at` (archived_by bleibt).
- Kein automatischer Archivlauf vorhanden.

## Sichtbarkeit
- Chip „Archiv“ im Vorgangsbereich (work_board.go:628, Zeilen workArchiveRows :1065-1191, Bedingung
  `archived_at IS NOT NULL OR status in Done`); Baum zeigt dabei die offenen Vorgänge (work_frame.go:150).
- Wartung: eigene Archivansicht `?view=archive`, nur lesen.
- Anlagen-Historie (infra_history.go) zeigt Abgeschlossenes schon heute, mit Abteilungsfilter.
- 121 Stellen `archived_at IS NULL` in Listen, Kennzahlen, Leitstand, Startseite.
- Detailseiten erledigter Vorgänge sind voll bearbeitbar (kein Nur-lesen); Menüband sperrt nur Fertigstellen,
  Zuweisen, Status, Zeit (`onlyOpen`).

## Anlagenseite
- `InfraDetail` (infra_web.go:347), Reiter per `?tab=` (Schlüssel `work` = Arbeitszeiten ist belegt).
- Kein Reiter mit den Vorgängen der Anlage; `events` = Anlagen-Historie.

## Zurückholen heute
- Kein eigener Weg; jede Statusänderung auf offen öffnet wieder (Auslöser). Störung/Aufgabe UpdateStatus prüft
  nicht auf archiviert; Menüband „Status“ nur Tickets und nur offen; Board sperrt Archiviertes.
- Wartung: erledigt/übersprungen nicht zurückholbar.

## Rechte und Einstellungen
- Muster neue Rechte: Migration 238 (`work.board_move`, Kategorie „Vorgänge“, Rollen admin+manager).
- Bereichsadministratoren `faults.admin`, `tickets.admin`, `maintenance.admin`, `tasks.admin`.
- „Regeln & Einstellungen“ je Art: `?tab=rules`, POST /work/{kind}/settings (Recht `system.manage_roles`),
  Wartung eigenes Formular mit `maintenance.admin`; Schlüssel `default_due_days_<art>` in app_settings.
- Tagesjob-Muster: `StartKVPScheduler` (kvp.go:1551), in cmd/server/main.go im Block `if !mirrorOn`,
  mit `h.maintSkip`.
