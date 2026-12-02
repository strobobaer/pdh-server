# Bestand Abgleich: Zielart je Zeile, rückwirkend umstellen, Beendigung (02.12.2026)

Erhoben für den Wunsch des Anwenders vom 02.12.2026 (Checkliste Abschnitt G). Nur gelesen.
Beobachtung des Anwenders: „momentan kann ich rückwirkend keine Anpassung mehr vornehmen;
einmal importierte Daten bleiben, und neue werden genau wie die importierten nur einem
Ticket zugewiesen“ – passt zum Befund: „Ziel je Zeile“ ist gesperrt, sobald ein Profil
Verknüpfungen hat (sync_actions.go:241-263), verknüpfte Zeilen behalten ihre Art.

## Zielart je Zeile heute
- Nur zwei Zielarten: Ticket und Störung (internal/modules/extsync/model.go:33-36); die
  Datenbank lässt nur diese zu (`sync_links.ref_type CHECK IN ('ticket','fault')`,
  migrations/158_extsync.up.sql:66, Auslöser 158:146-166).
- Regel `RowRule{Any:[RuleGroup{All:[RuleCond]}]}` (rowrule.go:13-75): UND in der Gruppe,
  ODER zwischen Gruppen, höchstens 5×5 Bedingungen, Prüfungen wahr/falsch/eins von/keins
  von/leer/nicht leer; Spalten auch aus Nachschlagetabellen. Trifft sie → Störung, sonst
  Ticket (inbound.go:462-470). Alte Ja/Nein-Profile über `EffectiveRowRule`/`legacyRowRule`.
- Oberfläche: Reiter „Ziel“ (widgets/sync_target.gohtml, widgets/sync_rule.gohtml),
  `SyncTargetWeb` (sync_actions.go:221-269), Werte zum Ankreuzen `/sync/{id}/rule-values`.
- Umschalten auf „Ziel je Zeile“ gesperrt, sobald Verknüpfungen bestehen
  (sync_actions.go:241-263).

## Bereits importierte Datensätze
- Werden **nicht** umgestellt: verknüpfte Zeilen behalten ihre Art, der Lauf meldet nur
  „nach der Störungsregel jetzt X, bleibt aber Y“ (inbound.go:1078-1086).
- Regeländerung: Profil geht auf Entwurf, Teststufen und Cursor geleert (store.go:224-255);
  Zeilen mit unveränderter Änderungsmarke werden übersprungen (inbound.go:1109-1118).
- Keine Funktion Ticket↔Störung umwandeln; nur `CreateTicketFromFault` als Kopie.
- Umstellen müsste anfassen: neuer Datensatz in der Zieltabelle (neue Nummer), `sync_links`
  (ref_type/ref_id), Kommentare, `record_history`, `attachments`, Feldsätze/Kategorien
  (`record_field_*`, `record_categories`), Herkunft, Zeiten, Maßnahmen, Teile,
  Reservierungen, abgeleitete Datensätze (`downtimes.fault_id`, `setup_times.fault_id`,
  `faults.linked_ticket_id`); Status nicht 1:1 (Ticket `open` ↔ Störung `detected`).

## Beendigung
- Zielfeld nur `status`; `closed` → `resolved`; Abschluss über `QuickResolve` ohne Pflicht,
  ohne Material, ohne Zeit, aber `resolved_at = NOW()` (tickets/resolve.go:225,
  faults/service_handler.go:397-410); Lösungstext „Im Fremdsystem erledigt“.
- Vorlage für Fremddatum: `archiveTx` setzt `resolved_at` = Fremdzeitpunkt,
  `no_parts_needed`, archiviert – nur für rückwirkende Neuanlagen (target.go:667-690).

## Vorbilder und Rückwirkung
- Stillstand Beginn/Ende (0.82.81): Wunschzeiten in `faults.sync_downtime_*`,
  `syncDowntimeTx` führt nach; rückwirkend nur für erneut verarbeitete Zeilen.
- Kein „alles neu abgleichen“; Muster: Zeitzonenwechsel leert `seen_mark` aller Links
  (store.go:274-278); `RetryLinks`/`BackfillLinks`; rückwirkende Meldungen still
  (`Silent`) und archiviert.

## Rechte
`sync.view`, `sync.edit`, `sync.run` (scharf schalten), `sync.admin`, je Abteilung über
`hasPermRec(…,"sync_profile",id)`; Zuordnungslisten zusätzlich `infrastructure.edit`.

## Risiken
- Rüstzeit als Ziel: Anlage, Grund (setup_reasons), Beginn Pflicht, nur eine laufende je
  Anlage, `origin` nur easy/manual → neue Werte und Zuordnungsliste nötig.
- Nummern ändern sich beim Umstellen; Benachrichtigungen (nur `Silent` unterdrückt);
  Leitstand-Kennzahlen verschieben sich; abgeleitete Datensätze mitziehen.
- Offen im Entwurf 2026-11-26-abgleich-nachschlagen: Frage A (Wechsel Ticket↔Störung),
  Frage B (Rüstzeit als Ziel).

## Kategorie → Zuständigkeit
- Kategorie im Abgleich: Zielfeld `category_id` über Zuordnungsliste je Profil
  (`sync_map_entries`, extsync/mapentries.go:10-30); unbekannte Nummer = ohne Kategorie.
  `categories` hat nur name/color/icon/sort_order/active – keine Gruppe/Abteilung/Person.
- Keine Regel „Kategorie → Zuweisung“ im Code. Einzige automatische Zuweisung:
  Anlagenverantwortlicher per Auslöser `pdh_infra_responsible_default` (Migration 129),
  gilt auch für den Abgleich. Broker je Vorgangsart (`users.broker_tickets/_faults`),
  greifen nur ohne Zuweisung (broker.go:57-65).
- Der Abgleich kann `assigned_to`, `assigned_group_id`, `responsible_to` nicht setzen
  (model.go:271-297, target.go:126-133).
- Benachrichtigung bei Neuanlage über `record_change_queue` → `notifyRecordCreated`
  (Chat + Mail); still bei rückwirkenden Meldungen (`pdh.sync_silent`); Schutz: über 200
  ohne Bearbeiter in einem Durchgang → keine Chat-Hinweise. Nachträgliches Setzen von
  Gruppe/Person löst Änderungshinweise aus → beim rückwirkenden Anwenden still.
