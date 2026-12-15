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
}

// fkRefs: Tabellen mit eigener Spalte für den Vorgang.
var fkRefs = []fkRef{
	{"ticket_comments", "ticket_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag"},
	{"fault_comments", "fault_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag"},
	{"ticket_actions", "ticket_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag"},
	{"fault_actions", "fault_id", "kopiert (gleiche Kennung) bzw. Verlaufseintrag"},
	{"ticket_pending_parts", "ticket_id", "umgehängt (gleiche Kennung, ohne Rückbuchung); sonst gesperrt"},
	{"fault_pending_parts", "fault_id", "umgehängt (gleiche Kennung, ohne Rückbuchung); sonst gesperrt"},
	{"stock_movements", "ticket_id", "umgehängt; sonst gesperrt"},
	{"stock_movements", "fault_id", "umgehängt; sonst gesperrt"},
	{"fault_analyses", "fault_id", "Kommentar bzw. Verlaufseintrag „Analyse aus der Störmeldung“"},
	{"faults", "linked_ticket_id", "gesperrt (Ticket mit Störmeldung verknüpft)"},
	{"tickets", "linked_fault_id", "gesperrt (Ticket mit Störmeldung verknüpft)"},
	{"tasks", "linked_ticket_id", "auf die neue Art umgehängt; sonst gesperrt"},
	{"tasks", "linked_fault_id", "auf die neue Art umgehängt; sonst gesperrt"},
	{"setup_times", "fault_id", "gesperrt (Störmeldung aus einer Rüstzeit)"},
	{"downtimes", "fault_id", "Verknüpfung gelöst, Verlaufseintrag am Stillstand"},
	{"energy_threshold_state", "ticket_id", "gesperrt (Alarmzustand)"},
	{"it_net_alarm_state", "ticket_id", "gesperrt (Alarmzustand)"},
	{"app_requests", "ticket_id", "gesperrt (App-Anfrage)"},
	{"gauge_calibrations", "ticket_id", "gesperrt (Ticket aus einer Kalibrierung)"},
	{"lab_orders", "ticket_id", "gesperrt (Ticket zu einem Prüfauftrag)"},
	{"infra_nok_tickets", "ticket_id", "gesperrt (nOK-Meldung der Schnellübersicht)"},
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
	{"record_history", "ref_type", "ref_id", otherMove, false, "zieht mit"},
	{"attachments", "ref_type", "ref_id", otherMove, false, "zieht mit"},
	{"record_categories", "module", "record_id", otherMove, false, "zieht mit"},
	{"record_field_sets", "module", "record_id", otherFields, false, "gleicher Feldsatz (Name) der Zielart, sonst entfällt die Auswahl"},
	{"record_field_values", "module", "record_id", otherFields, false, "gleicher Feldsatz und Feldname, sonst Kommentar „Feldwerte aus …“"},
	{"time_entries", "ref_type", "ref_id", otherBlock, false, "zieht mit; andere Zielart gesperrt"},
	{"work_sessions", "ref_type", "ref_id", otherBlock, false, "zieht mit; andere Zielart gesperrt"},
	{"terminal_vorgang_people", "ref_type", "ref_id", otherDelete, false, "zieht mit; andere Zielart: entfällt (nur Terminal-Auswahl)"},
	{"push_alerts", "ref_type", "ref_id", otherDelete, false, "zieht mit; andere Zielart: Alarm entfällt"},
	{"global_dashboard_actions", "ref_type", "ref_id", otherHistory, false, "zieht mit; andere Zielart: Verlaufseintrag"},
	{"record_external_parties", "ref_type", "ref_id", otherMove, false, "zieht mit"},
	{"infrastructure_comments", "ref_type", "ref_id", otherMove, false, "zieht mit"},
	{"chat_message_links", "ref_type", "ref_id", otherMove, false, "zieht mit"},
	{"deck_sync_markers", "ref_type", "ref_id", otherMove, false, "zieht mit"},
	{"microsoft_calendar_links", "source_type", "source_id", otherDelete, false, "zieht mit; andere Zielart: Kalenderverweis entfällt"},
	{"app_id_aliases", "target_type", "target_id", otherMove, false, "zieht mit"},
	{"app_steps", "result_type", "result_id", otherMove, false, "zieht mit"},
	{"deletion_requests", "module", "record_id", otherMove, false, "zieht mit"},
	{"sync_links", "ref_type", "ref_id", otherMove, true, "zieht mit, Typ = Zielart"},
	{"record_change_queue", "module", "record_id", otherQueue, false, "ausstehende Hinweise der alten Kennung werden gelöscht"},
	// Zeilen eines Zeitprotokolls: daran hängt, wer es sehen darf. Inhalt und PDF bleiben unverändert.
	{"protocol_entries", "ref_type", "ref_id", otherAnchor, false, "zieht mit; andere Zielart: hängt an der Anlage des alten Vorgangs (Sicht)"},
}

// personLocked: Tabellen aus polyRefs mit Zeilen je Person, die nur unter der Sperre der Person
// (timecheck.Lock) geschrieben werden (Zeit 1). Convert sperrt die Personen dieser Zeilen, bevor es
// etwas umhängt (lockPeople) – dieselbe Reihenfolge wie jede Schreibstelle der Zeiterfassung.
var personLocked = map[string]bool{"time_entries": true, "work_sessions": true}

// Excluded: Spalten, die keinen Vorgang bezeichnen oder anders mitziehen.
var Excluded = map[string]string{
	"legal_proposals.source_id":            "Rechtsquelle eines Vorschlags, kein Vorgang",
	"sync_comment_imports.comment_id":      "Kommentare behalten ihre Kennung (Kommentar bzw. Verlaufseintrag); target wird bei Rüstzeit, Ordnung & Sauberkeit und Stillstand „comment“",
	"field_sets.module":                    "Feldsatz-Definition, kein Datensatz",
	"sync_profiles.target_type":            "Grundziel des Profils, kein Datensatz",
	"sync_map_entries.target_id":           "Zuordnung auf Stammdaten (Anlage, Grund …)",
	"infrastructure_responsible.source_id": "Herkunft einer Zuständigkeit (Anlage), kein Vorgang",
	"terminal_pick_sources.ref_id":         "Gruppe, Abteilung oder Person der Terminal-Auswahl",
	"record_seen.ref_id":                   "Gelesen-Markierung je Benutzer, kein Verweis der beim Verschieben mitziehen muss",
	"record_seen.ref_type":                 "Gelesen-Markierung je Benutzer, siehe record_seen.ref_id",
	"attendance_history.ref_id":            "Anwesenheit bzw. Arbeitszeit, kein Vorgang",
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
