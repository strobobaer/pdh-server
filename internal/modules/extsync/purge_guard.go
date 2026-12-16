package extsync

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/recmove"
)

// Gründe, aus denen ein importierter Vorgang beim Löschen stehen bleibt.
const (
	KeepBooked = "Zeit oder Material gebucht"              // nie ankreuzbar
	KeepLinked = "mit einem anderen Modul verknüpft"       // nie ankreuzbar (Alarm, Prüfauftrag, App …)
	KeepOther  = "auch mit einem anderen Profil verknüpft" // nie ankreuzbar
	KeepEdited = "von Hand bearbeitet"                     // ankreuzbar
	KeepNoPerm = "kein Recht"
	KeepInvent = "Inventur" // Text aus dem Auslöser
)

// GuardResult: Hard = Grund, der nie ankreuzbar ist (KeepBooked, KeepLinked, KeepOther);
// Edited = Gründe „von Hand bearbeitet“ (ankreuzbar).
type GuardResult struct {
	Hard   string
	Edited []string
}

// Bearbeitet ist wahr, wenn mindestens ein ankreuzbarer Grund vorliegt.
func (g GuardResult) Bearbeitet() bool { return len(g.Edited) > 0 }

func guardExists(ctx context.Context, tx pgx.Tx, sql string, args ...any) (bool, error) {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (`+sql+`)`, args...).Scan(&ok); err != nil {
		return false, err
	}
	return ok, nil
}

// kindHist: Verlaufsart (Rüstzeit und Ordnung & Sauberkeit liegen unter „setup“).
func kindHist(kind string) string {
	if kind == RefClean {
		return RefSetup
	}
	return kind
}

// purgeGuard prüft einen Vorgang des Profils profileID in tx (Zeile vorher FOR UPDATE gesperrt). inJob: Kennungen aller Vorgänge
// des Auftrags (verknüpfte Ticket/Störungen im selben Auftrag zählen nicht als Bearbeitung).
func purgeGuard(ctx context.Context, tx pgx.Tx, profileID string, it PurgeItem, inJob map[string]bool) (GuardResult, error) {
	return purgeGuardDepth(ctx, tx, profileID, it, inJob, true)
}

func purgeGuardDepth(ctx context.Context, tx pgx.Tx, profileID string, it PurgeItem, inJob map[string]bool, derived bool) (GuardResult, error) {
	var res GuardResult
	// Hard 1: Zeit, Material, Zeilen anderer Module (dieselbe Liste wie das Löschen selbst).
	if err := recmove.Blockers(ctx, tx, it.Kind, it.ID); err != nil {
		switch {
		case errors.Is(err, recmove.ErrNeverDelete):
			res.Hard = KeepBooked
			return res, nil
		case errors.Is(err, recmove.ErrLinkedDelete):
			res.Hard = KeepLinked
			return res, nil
		}
		return res, err
	}
	// Hard 2: mit einem anderen Profil verknüpft (dort würde es als „im PDH nicht mehr vorhanden“ gemeldet).
	other, err := guardExists(ctx, tx, `SELECT 1 FROM sync_links WHERE ref_id = $1::uuid AND profile_id <> $2::uuid`, it.ID, profileID)
	if err != nil {
		return res, err
	}
	if other {
		res.Hard = KeepOther
		return res, nil
	}

	hist := kindHist(it.Kind)
	add := func(reason string) {
		for _, r := range res.Edited {
			if r == reason {
				return
			}
		}
		res.Edited = append(res.Edited, reason)
	}
	// Alle Prüfungen „von Hand bearbeitet“ gehen in einer Fahrt zur Datenbank (Stapel); die Reihenfolge
	// der Gründe bleibt die der Aufrufe.
	var qBatch pgx.Batch
	var qReasons []string
	check := func(reason, sql string, args ...any) error {
		qBatch.Queue(`SELECT EXISTS (`+sql+`)`, args...)
		qReasons = append(qReasons, reason)
		return nil
	}

	// 1. Verlaufseintrag einer Person (Status, Zuweisung, Feld, Abschluss, Archivieren, Zurückholen …).
	if err := check("Verlauf einer Person",
		`SELECT 1 FROM record_history h WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND h.action <> 'sync_origin'
			AND `+personSQL("h.created_by"), hist, it.ID); err != nil {
		return res, err
	}
	// 2. Kommentar oder Maßnahme, die nicht übernommen ist.
	switch it.Kind {
	case RefTicket, RefFault:
		comments, actions, col := it.Kind+"_comments", it.Kind+"_actions", it.Kind+"_id"
		if err := check("Kommentar einer Person",
			`SELECT 1 FROM `+comments+` c WHERE c.`+col+` = $1::uuid AND COALESCE(c.origin, '') <> 'sync'
				AND NOT EXISTS (SELECT 1 FROM sync_comment_imports s WHERE s.comment_id = c.id) AND `+personSQL("c.user_id"), it.ID); err != nil {
			return res, err
		}
		if err := check("Maßnahme einer Person",
			`SELECT 1 FROM `+actions+` a WHERE a.`+col+` = $1::uuid AND COALESCE(a.origin, '') <> 'sync'
				AND NOT EXISTS (SELECT 1 FROM sync_comment_imports s WHERE s.comment_id = a.id) AND `+personSQL("a.created_by"), it.ID); err != nil {
			return res, err
		}
		// 3. Reservierung ohne Lagerbewegung (mit Bewegung ist der Vorgang ohnehin gesperrt).
		if err := check("Material vorgemerkt", `SELECT 1 FROM `+it.Kind+`_pending_parts WHERE `+col+` = $1::uuid`, it.ID); err != nil {
			return res, err
		}
		// 5. Verknüpfte Aufgabe.
		if err := check("verknüpfte Aufgabe", `SELECT 1 FROM tasks WHERE linked_`+col+` = $1::uuid`, it.ID); err != nil {
			return res, err
		}
	}
	// 3. Anhang, externer Beteiligter, Chat-Verweis, Kalendereintrag, Leitstand-Aktion, Terminal-Auswahl, Kommentar an der Anlage.
	for _, x := range []struct{ reason, sql string }{
		{"Anhang", `SELECT 1 FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`},
		{"externer Beteiligter", `SELECT 1 FROM record_external_parties WHERE ref_type = $1 AND ref_id = $2::uuid`},
		{"Chat-Verweis", `SELECT 1 FROM chat_message_links WHERE ref_type = $1 AND ref_id = $2::uuid`},
		{"Kalendereintrag", `SELECT 1 FROM microsoft_calendar_links WHERE source_type = $1 AND source_id = $2::uuid`},
		{"Aktion am Leitstand", `SELECT 1 FROM global_dashboard_actions WHERE ref_type = $1 AND ref_id = $2::uuid`},
		{"Terminal-Auswahl", `SELECT 1 FROM terminal_vorgang_people WHERE ref_type = $1 AND ref_id = $2::uuid`},
		{"Kommentar an der Anlage", `SELECT 1 FROM infrastructure_comments WHERE ref_type = $1 AND ref_id = $2::uuid`},
		{"Schritt der App", `SELECT 1 FROM app_steps WHERE result_type = $1 AND result_id = $2::uuid`},
	} {
		if err := check(x.reason, x.sql, hist, it.ID); err != nil {
			return res, err
		}
	}
	br := tx.SendBatch(ctx, &qBatch)
	for _, reason := range qReasons {
		var ok bool
		if err := br.QueryRow().Scan(&ok); err != nil {
			_ = br.Close()
			return res, fmt.Errorf("schutzprüfung %s: %w", reason, err)
		}
		if ok {
			add(reason)
		}
	}
	if err := br.Close(); err != nil {
		return res, fmt.Errorf("schutzprüfung: %w", err)
	}
	// 5. Verknüpftes Ticket bzw. Störung, Rüstzeit oder Stillstand, die nicht selbst im Auftrag stehen.
	linked, err := linkedRecords(ctx, tx, it)
	if err != nil {
		return res, err
	}
	for _, l := range linked {
		if !inJob[l.id] {
			add("verknüpft mit " + l.label)
		}
	}
	// Abgeleitete Stillstände gehen mit der Störung – sind sie selbst bearbeitet, bleibt die Störung stehen.
	if it.Kind == RefFault && derived {
		ids, err := DerivedDowntimes(ctx, tx, it.ID)
		if err != nil {
			return res, err
		}
		for _, d := range ids {
			g, err := purgeGuardDepth(ctx, tx, profileID, PurgeItem{Kind: RefDowntime, ID: d}, inJob, false)
			if err != nil {
				return res, err
			}
			if g.Hard != "" || g.Bearbeitet() {
				add("Stillstand der Störung bearbeitet")
			}
		}
	}
	return res, nil
}

type linkedRecord struct{ id, label string }

// linkedRecords: Ticket und Störung, die miteinander verknüpft sind, Rüstzeiten und Stillstände an einer Störung,
// die nicht abgeleitet sind.
func linkedRecords(ctx context.Context, tx pgx.Tx, it PurgeItem) ([]linkedRecord, error) {
	type q struct{ sql, label string }
	var qs []q
	switch it.Kind {
	case RefTicket:
		qs = []q{
			{`SELECT linked_fault_id::text FROM tickets WHERE id = $1::uuid AND linked_fault_id IS NOT NULL`, "einer Störung"},
			{`SELECT id::text FROM faults WHERE linked_ticket_id = $1::uuid`, "einer Störung"},
		}
	case RefFault:
		qs = []q{
			{`SELECT linked_ticket_id::text FROM faults WHERE id = $1::uuid AND linked_ticket_id IS NOT NULL`, "einem Ticket"},
			{`SELECT id::text FROM tickets WHERE linked_fault_id = $1::uuid`, "einem Ticket"},
			{`SELECT id::text FROM setup_times WHERE fault_id = $1::uuid`, "einer Rüstzeit"},
			// Stillstände der Störung, die nicht aus dem Abgleich stammen (Terminal, von Hand).
			{`SELECT id::text FROM downtimes WHERE fault_id = $1::uuid AND COALESCE(origin, '') <> 'sync'`, "einem Stillstand"},
		}
	default:
		return nil, nil
	}
	var batch pgx.Batch
	for _, x := range qs {
		batch.Queue(x.sql, it.ID)
	}
	br := tx.SendBatch(ctx, &batch)
	defer br.Close()
	var out []linkedRecord
	for _, x := range qs {
		rows, err := br.Query()
		if err != nil {
			return nil, fmt.Errorf("schutzprüfung verknüpfte vorgänge: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, linkedRecord{id: id, label: x.label})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DerivedDowntimes: Stillstände, die der Abgleich an einer Störung abgeleitet hat (origin sync, fault_id).
func DerivedDowntimes(ctx context.Context, tx pgx.Tx, faultID string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT id::text FROM downtimes WHERE fault_id = $1::uuid AND origin = 'sync' ORDER BY id`, faultID)
	if err != nil {
		return nil, fmt.Errorf("schutzprüfung stillstände: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GuardReason fasst Hard und Edited zu einem Text zusammen.
func (g GuardResult) GuardReason() string {
	if g.Hard != "" {
		return g.Hard
	}
	if len(g.Edited) == 0 {
		return ""
	}
	return KeepEdited + ": " + strings.Join(g.Edited, ", ")
}
