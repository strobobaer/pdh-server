package recmove

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Bezüge auf einen Vorgang. Jede Spalte, die auf Tickets, Störmeldungen,
// Rüstzeiten oder Stillstände zeigt, steht hier – behandelt (fkRefs,
// polyRefs) oder ausdrücklich ausgenommen (Excluded, mit Grund).
// TestReferenceListComplete prüft das gegen information_schema; eine neue
// Tabelle mit fault_id/ticket_id oder einer Typ- und ID-Spalte fällt dort auf.

// GuardColumns: Spaltennamen, nach denen der Wächter-Test sucht.
var GuardColumns = []string{"fault_id", "ticket_id", "linked_fault_id", "linked_ticket_id",
	"ref_type", "ref_id", "module", "record_id", "source_type", "source_id", "target_type", "target_id", "result_type", "result_id"}

// fkRef: Fremdschlüssel-Spalte auf tickets bzw. faults und wie Convert sie behandelt.
type fkRef struct {
	Table, Column, How string
	OnDelete           string // Verhalten beim endgültigen Löschen des Vorgangs (DelCascade …)
}

// fkRefs: Tabellen mit eigener Spalte für den Vorgang.
var fkRefs = []fkRef{
	{"ticket_comments", "ticket_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag", DelCascade},
	{"fault_comments", "fault_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag", DelCascade},
	{"ticket_actions", "ticket_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag", DelCascade},
	{"fault_actions", "fault_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag", DelCascade},
	{"ticket_pending_parts", "ticket_id", "umgehängt (gleiche Kennung, ohne Rückbuchung); sonst gesperrt", DelCascade},
	{"fault_pending_parts", "fault_id", "umgehängt (gleiche Kennung, ohne Rückbuchung); sonst gesperrt", DelCascade},
	{"stock_movements", "ticket_id", "umgehängt; sonst gesperrt", DelNever},
	{"stock_movements", "fault_id", "umgehängt; sonst gesperrt", DelNever},
	{"fault_analyses", "fault_id", "Kommentar bzw. Verlaufseintrag „Analyse aus der Störmeldung“", DelCascade},
	{"faults", "linked_ticket_id", "gesperrt (Ticket mit Störmeldung verknüpft)", DelSetNull},
	{"tickets", "linked_fault_id", "gesperrt (Ticket mit Störmeldung verknüpft)", DelSetNull},
	{"tasks", "linked_ticket_id", "auf die neue Art umgehängt; sonst gesperrt", DelSetNull},
	{"tasks", "linked_fault_id", "auf die neue Art umgehängt; sonst gesperrt", DelSetNull},
	{"setup_times", "fault_id", "gesperrt (Störmeldung aus einer Rüstzeit)", DelSetNull},
	{"downtimes", "fault_id", "Verknüpfung gelöst, Verlaufseintrag am Stillstand", DelSetNull},
	{"energy_threshold_state", "ticket_id", "gesperrt (Alarmzustand)", DelBlock},
	{"it_net_alarm_state", "ticket_id", "gesperrt (Alarmzustand)", DelBlock},
	{"directory_coupling", "ticket_id", "gesperrt (Ausfall von domainctl)", DelSetNull},
	{"app_requests", "ticket_id", "gesperrt (App-Anfrage)", DelBlock},
	{"gauge_calibrations", "ticket_id", "gesperrt (Ticket aus einer Kalibrierung)", DelBlock},
	{"lab_orders", "ticket_id", "gesperrt (Ticket zu einem Prüfauftrag)", DelBlock},
	{"tooling_uses", "fault_id", "gesperrt (Störmeldung zu einem Werkzeugwechsel)", DelSetNull},
	{"infra_nok_tickets", "ticket_id", "gesperrt (nOK-Meldung der Schnellübersicht)", DelBlock},
	{"asset_reading_tickets", "ticket_id", "gesperrt (Ticket zu einem Anlagenwert)", DelCascade},
}

// polyRef: Tabelle mit Typ- und ID-Spalte (ohne Fremdschlüssel).
// Records: nur zwischen Ticket und Störmeldung erlaubte Typen (CHECK); bei
// anderen Zielarten gilt Other. SyncKind: Typwert ist die Zielart selbst
// (clean bleibt clean), sonst die Verlaufsart (clean → setup).
type polyRef struct {
	Table, TypeCol, IDCol string
	Other                 string // Verhalten bei Zielart außerhalb Ticket/Störung: move | delete | block | history | fields | queue | anchor
	SyncKind              bool
	How                   string
	OnDelete              string // Verhalten beim endgültigen Löschen des Vorgangs (DelRows …)
}

const (
	otherMove    = "move"
	otherDelete  = "delete"
	otherBlock   = "block"
	otherHistory = "history"
	otherFields  = "fields" // eigene Behandlung (Feldsätze)
	otherQueue   = "queue"  // ausstehende Hinweise: löschen
	// an diesen Arten bucht niemand Zeit: die Zeile hängt danach an der Anlage des alten
	// Vorgangs (Art „plant“), damit die Bau-Sperre dort weiter greift
	otherAnchor = "anchor"
)

var polyRefs = []polyRef{
	{"record_history", "ref_type", "ref_id", otherMove, false, "zieht mit", DelRows},
	{"attachments", "ref_type", "ref_id", otherMove, false, "zieht mit", DelRows},
	{"record_categories", "module", "record_id", otherMove, false, "zieht mit", DelRows},
	{"record_field_sets", "module", "record_id", otherFields, false, "gleicher Feldsatz (Name) der Zielart, sonst entfällt die Auswahl", DelRows},
	{"record_field_values", "module", "record_id", otherFields, false, "gleicher Feldsatz und Feldname, sonst Kommentar „Feldwerte aus …“", DelRows},
	{"time_entries", "ref_type", "ref_id", otherBlock, false, "zieht mit; andere Zielart gesperrt", DelNever},
	{"work_sessions", "ref_type", "ref_id", otherBlock, false, "zieht mit; andere Zielart gesperrt", DelNever},
	{"terminal_vorgang_people", "ref_type", "ref_id", otherDelete, false, "zieht mit; andere Zielart: entfällt (nur Terminal-Auswahl)", DelRows},
	{"push_alerts", "ref_type", "ref_id", otherDelete, false, "zieht mit; andere Zielart: Alarm entfällt", DelRows},
	// Stücklisten im Vorgang (Migration 433): Bedarf und Verlauf – gebucht ist daran nichts
	{"record_part_needs", "kind", "ref_id", otherDelete, false, "zieht mit; andere Zielart: Bedarf entfällt (Reservierungen ziehen mit)", DelRows},
	{"part_bom_uses", "kind", "ref_id", otherDelete, false, "zieht mit; andere Zielart: Verlauf entfällt", DelRows},
	{"global_dashboard_actions", "ref_type", "ref_id", otherHistory, false, "zieht mit; andere Zielart: Verlaufseintrag", DelRows},
	{"record_external_parties", "ref_type", "ref_id", otherMove, false, "zieht mit", DelRows},
	{"infrastructure_comments", "ref_type", "ref_id", otherMove, false, "zieht mit", DelRows},
	{"chat_message_links", "ref_type", "ref_id", otherMove, false, "zieht mit", DelRows},
	{"deck_sync_markers", "ref_type", "ref_id", otherMove, false, "zieht mit", DelRows},
	{"microsoft_calendar_links", "source_type", "source_id", otherDelete, false, "zieht mit; andere Zielart: Kalenderverweis entfällt", DelRows},
	{"app_id_aliases", "target_type", "target_id", otherMove, false, "zieht mit", DelRows},
	{"app_steps", "result_type", "result_id", otherMove, false, "zieht mit", DelRows},
	{"deletion_requests", "module", "record_id", otherMove, false, "zieht mit", DelRows},
	{"sync_links", "ref_type", "ref_id", otherMove, true, "zieht mit, Typ = Zielart", DelCaller},
	{"record_change_queue", "module", "record_id", otherQueue, false, "ausstehende Hinweise der alten Kennung werden gelöscht", DelRows},
	// Zeilen eines Zeitprotokolls: daran hängt, wer es sehen darf. Inhalt und PDF bleiben unverändert.
	{"protocol_entries", "ref_type", "ref_id", otherAnchor, false, "zieht mit; andere Zielart: hängt an der Anlage des alten Vorgangs (Sicht)", DelBlock},
	// Vorgänge eines Wochenberichts bzw. einer Planung: die Sicht folgt dem Vorgang
	{"protocol_records", "ref_type", "ref_id", otherMove, false, "zieht mit (Sicht auf den Bericht)", DelKeep},
}

// Verhalten eines Bezugs, wenn ein Vorgang endgültig gelöscht wird (DeleteRecord, Importe löschen).
const (
	DelCascade = "cascade" // Fremdschlüssel mit ON DELETE CASCADE erledigt es
	DelSetNull = "setnull" // Fremdschlüssel SET NULL; ob das zulässig ist, entscheidet die Schutzprüfung vorher
	DelRows    = "rows"    // DeleteRecord löscht die Zeilen (polymorphe Bezüge)
	DelNever   = "never"   // gibt es Zeilen, wird der Vorgang nie gelöscht (Zeit, Material – festgeschrieben)
	DelBlock   = "block"   // Zeilen anderer Module (Alarm, Prüfauftrag, App …): der Vorgang bleibt
	DelCaller  = "caller"  // der Aufrufer entscheidet (Abgleich-Verknüpfung)
	DelKeep    = "keep"    // Zeilen bleiben: die Sicht richtet sich dann nach der festgehaltenen Anlage
)

// personLocked: Tabellen aus polyRefs mit Zeilen je Person, die nur unter der Sperre der Person
// (timecheck.Lock) geschrieben werden (Zeit 1). Convert sperrt die Personen dieser Zeilen, bevor es
// etwas umhängt (lockPeople) – dieselbe Reihenfolge wie jede Schreibstelle der Zeiterfassung.
var personLocked = map[string]bool{"time_entries": true, "work_sessions": true}

// Excluded: Spalten, die keinen Vorgang bezeichnen oder anders mitziehen.
var Excluded = map[string]string{
	"lab_trigger_runs.source_id":           "Vermerk, dass ein Anlass (Rüsten, Wartung, Störung, Stillstand) schon einen Prüfauftrag ausgelöst hat; wird nirgends angezeigt",
	"legal_proposals.source_id":            "Rechtsquelle eines Vorschlags, kein Vorgang",
	"it_deletion_items.ref_id":             "Protokoll „IT-Assets löschen“: Kennung eines dort behandelten Vorgangs, kein Verweis",
	"legal_duties.source_id":               "Vorschrift einer Pflicht im Rechtskataster, kein Vorgang",
	"planned_stop_answers.record_id":       "Gemerktes „Nein“ zum geplanten Stillstand (Wartung, Aufgabe), kein Verweis",
	"sync_comment_imports.comment_id":      "Kommentare behalten ihre Kennung (Kommentar bzw. Verlaufseintrag); target wird bei Rüstzeit, Ordnung & Sauberkeit und Stillstand „comment“",
	"mcp_setup_changes.record_id":          "Rücknahme-Verlauf von „Einrichten“ (KI-Zugang): Kennung eines Stammdatensatzes (Checkliste, Plan, Kategorie, Grund, Taste, Meldetext), nie eines Vorgangs",
	"mcp_delete_requests.record_id":        "Löschantrag des KI-Zugangs (nur Aufgaben, gilt 24 Stunden), kein Verweis",
	"mcp_delete_requests.record_type":      "Löschantrag des KI-Zugangs, siehe mcp_delete_requests.record_id",
	"attachment_cleanup_files.ref_id":      "Datei eines endgültig gelöschten Vorgangs (Anhänge aufräumen): Den Vorgang gibt es unter keiner Kennung mehr",
	"attachment_cleanup_files.ref_type":    "Datei eines endgültig gelöschten Vorgangs, siehe attachment_cleanup_files.ref_id",
	"field_sets.module":                    "Feldsatz-Definition, kein Datensatz",
	"sync_profiles.target_type":            "Grundziel des Profils, kein Datensatz",
	"sync_map_entries.target_id":           "Zuordnung auf Stammdaten (Anlage, Grund …)",
	"infra_plan_areas.target_id":           "Lageplan-Fläche zeigt auf eine Anlage, kein Vorgang",
	"infrastructure_responsible.source_id": "Herkunft einer Zuständigkeit (Anlage), kein Vorgang",
	"terminal_pick_sources.ref_id":         "Gruppe, Abteilung oder Person der Terminal-Auswahl",
	"due_shifts.ref_id":                    "Verlegte Fälligkeit (Migration 495): Ticket → Störung löscht den Eintrag (Störungen sind ausgenommen), sonst rechnet der Nachlauf neu",
	"due_shifts.ref_type":                  "Verlegte Fälligkeit, siehe due_shifts.ref_id",
	"due_dirty.ref_id":                     "Vormerkung für den Nachlauf der Fälligkeiten, wird abgearbeitet und gelöscht",
	"due_dirty.ref_type":                   "Vormerkung, siehe due_dirty.ref_id",
	"record_assignees.ref_id":              "Zuständige: Convert kopiert sie (assignees.Copy), beim Löschen räumt ein Auslöser auf (Migrationen 349, 544, 547)",
	"record_assignees.ref_type":            "Zuständige, siehe record_assignees.ref_id",
	"record_seen.ref_id":                   "Gelesen-Markierung je Benutzer, kein Verweis der beim Verschieben mitziehen muss",
	"record_seen.ref_type":                 "Gelesen-Markierung je Benutzer, siehe record_seen.ref_id",
	"sync_purge_items.ref_id":              "Protokoll „Importe löschen“: Kennung eines gelöschten Vorgangs, kein Verweis",
	"attendance_history.ref_id":            "Anwesenheit bzw. Arbeitszeit, kein Vorgang",
	"master_data_merges.source_id":         "Protokoll „Stammdaten zusammenführen“: Kennung eines Partners oder einer Kostenstelle, kein Vorgang",
	"document_uses.ref_id":                 "Verwendungsnachweis eines Dokuments (nur anhängen), kein Verweis der beim Verschieben mitziehen muss",
	"document_uses.ref_type":               "Verwendungsnachweis eines Dokuments, siehe document_uses.ref_id",
	"master_data_merges.target_id":         "Protokoll „Stammdaten zusammenführen“, siehe master_data_merges.source_id",
	"device_identities.ref_id":             "Zeile der Geräteart (z. B. Terminal-Gerät), kein Vorgang",
	"form_instances.ref_id":                "Ausfüllformular an Anlage oder Lagerort (ref_kind), kein Vorgang",
	"security_uploads_hits.ref_type":       "Zähler je Tag und Art der Dateiabrufe, kein Verweis auf einen Datensatz",
	"mailin_messages.ref_type":             "Protokoll des Mail-Eingangs: Verweis nur zur Anzeige in der Prüfliste; folgt dem Umwandeln noch nicht (Folgepunkt)",
	"mailin_messages.ref_id":               "Protokoll des Mail-Eingangs, siehe mailin_messages.ref_type",
	"messenger_outbox.ref_type":            "Warteschlange der Messenger-Nachrichten: Verweis nur zur Anzeige; folgt dem Umwandeln noch nicht (Folgepunkt)",
	"messenger_outbox.ref_id":              "Warteschlange der Messenger-Nachrichten, siehe messenger_outbox.ref_type",
}

// Covered: steht die Spalte in der Liste (behandelt oder ausgenommen)?
func Covered(table, column string) bool {
	if _, ok := Excluded[table+"."+column]; ok {
		return true
	}
	for _, f := range fkRefs {
		if f.Table == table && f.Column == column {
			return true
		}
	}
	for _, p := range polyRefs {
		if p.Table == table && (p.TypeCol == column || p.IDCol == column) {
			return true
		}
	}
	return false
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Leftovers zählt Zeilen, die nach dem Umwandeln noch auf die alte Kennung
// zeigen (Tabelle.Spalte → Anzahl, nur > 0). record_moved und ausgenommene
// Spalten zählen nicht.
func Leftovers(ctx context.Context, q rowQuerier, oldID string) (map[string]int, error) {
	out := map[string]int{}
	check := func(table, col string) error {
		var n int
		if err := q.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s = $1::uuid`, table, col), oldID).Scan(&n); err != nil {
			return fmt.Errorf("%s.%s: %w", table, col, err)
		}
		if n > 0 {
			out[table+"."+col] = n
		}
		return nil
	}
	for _, t := range []string{"tickets", "faults", "setup_times", "downtimes"} {
		if err := check(t, "id"); err != nil {
			return nil, err
		}
	}
	for _, f := range fkRefs {
		if err := check(f.Table, f.Column); err != nil {
			return nil, err
		}
	}
	for _, p := range polyRefs {
		if err := check(p.Table, p.IDCol); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// NeverRefs: "Tabelle.Spalte" aller DelNever-Bezüge (Zeit- und Materialbuchungen). Gibt es dort Zeilen
// zu einem Vorgang, wird er nie gelöscht – die Schutzprüfung beim Löschen von Importen nutzt dieselbe Liste.
func NeverRefs() []string { return refsWith(DelNever) }

// BlockRefs: "Tabelle.Spalte" der DelBlock-Bezüge (Zeilen anderer Module wie Alarmzustand, Prüfauftrag).
func BlockRefs() []string { return refsWith(DelBlock) }

func refsWith(behaviour string) []string {
	var out []string
	for _, f := range fkRefs {
		if f.OnDelete == behaviour {
			out = append(out, f.Table+"."+f.Column)
		}
	}
	for _, p := range polyRefs {
		if p.OnDelete == behaviour {
			out = append(out, p.Table+"."+p.IDCol)
		}
	}
	return out
}
