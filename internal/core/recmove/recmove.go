// Package recmove wandelt einen Vorgang in eine andere Art um (Ticket,
// Störmeldung, Rüstzeit, Ordnung & Sauberkeit, Stillstand) – mit allem, was an
// ihm hängt – und merkt sich die alte Kennung als Weiterleitung (Tabelle
// record_moved, Migration 244). Aufgerufen vom rückwirkenden Anwenden des
// Abgleichs (Festlegung 7); die Detailseiten fragen Resolve, bevor sie
// „nicht gefunden“ melden.
//
// Regeln (Entwurf 3, Festlegungen 1, 2, 8):
//   - Ticket ↔ Störmeldung: neuer Datensatz mit neuer Kennung, Status
//     sinngemäß, Zuständigkeit, Termin, Ersteller und Zeiten bleiben;
//     Kommentare, Maßnahmen und Teile behalten ihre Kennung (die alte Zeile
//     verschwindet mit dem alten Vorgang), Reservierungen werden umgehängt,
//     nicht zurück- und neu gebucht.
//   - in/aus Rüstzeit, Ordnung & Sauberkeit, Stillstand: Kommentare und
//     Maßnahmen werden Verlaufseinträge; Kategorien, Feldwerte (gleiche
//     Feldsätze), Anhänge und Verlauf ziehen mit. Gesperrt bei gebuchtem
//     Material, Teilen oder Zeitbuchungen am alten Vorgang.
//   - Rüstzeit ↔ Ordnung & Sauberkeit: nur die Art (gleiche Kennung).
package recmove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"pdh/internal/core/assignees"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/duedate"
	"pdh/internal/core/synclink"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/ruesten"
	"pdh/internal/modules/stillstand"
)

// Arten (gleich den ref_type-Werten in sync_links, Festlegung 2).
const (
	KindTicket   = "ticket"
	KindFault    = "fault"
	KindSetup    = "setup"
	KindClean    = "clean"
	KindDowntime = "downtime"
)

// Schlüssel in Request.Need für Zielarten ohne Vorgangsfelder.
const (
	NeedInfra          = "infrastructure_id"
	NeedStart          = "started_at"
	NeedClosed         = "closed_at"
	NeedSetupReason    = "setup_reason_id"
	NeedDowntimeReason = "downtime_reason_id"
)

// maxChain: so viele Weiterleitungen folgt Resolve höchstens.
const maxChain = 10

var (
	ErrNotFound = errors.New("umwandeln: vorgang nicht gefunden")
	ErrKind     = errors.New("umwandeln: unbekannte oder gleiche art")
	ErrActor    = errors.New("umwandeln: benutzer fehlt")
)

// Request: welcher Vorgang in welche Art. Need liefert die Pflichtangaben
// für Zielarten ohne Vorgangsfelder (Anlage, Beginn, Ende, Grund); fehlt eine,
// gilt der Wert des alten Vorgangs (Anlage; Beginn = Anlagedatum; Ende =
// Lösungszeit eines erledigten Vorgangs).
type Request struct {
	FromKind, FromID, ToKind, ActorID string
	Need                              map[string]string
}

// Result: neue Kennung oder der Grund, warum nicht umgewandelt wurde (dann
// ist nichts geändert).
type Result struct {
	NewID   string
	Blocked string
}

// Label: Bezeichnung der Art für Texte.
func Label(kind string) string {
	switch kind {
	case KindTicket:
		return "Ticket"
	case KindFault:
		return "Störmeldung"
	case KindSetup:
		return "Rüstzeit"
	case KindClean:
		return "Ordnung & Sauberkeit"
	case KindDowntime:
		return "Stillstand"
	}
	return kind
}

func validKind(k string) bool {
	switch k {
	case KindTicket, KindFault, KindSetup, KindClean, KindDowntime:
		return true
	}
	return false
}

func isRecord(k string) bool { return k == KindTicket || k == KindFault }
func isSetup(k string) bool  { return k == KindSetup || k == KindClean }

// histRef: Typ im Verlauf, in Kategorien, Anhängen usw. (Ordnung & Sauberkeit
// liegt wie die Rüstzeit unter „setup“).
func histRef(k string) string {
	if k == KindClean {
		return KindSetup
	}
	return k
}

// fieldModule: Modul der Feldsätze ("" = die Art hat keine Feldsätze).
func fieldModule(k string) string {
	if k == KindDowntime {
		return ""
	}
	return histRef(k)
}

// family: Typwerte, unter denen eine alte Kennung in record_moved steht
// (Rüstzeit und Ordnung & Sauberkeit teilen sich die Adresse /setup/{id}).
func family(k string) []string {
	if isSetup(k) {
		return []string{KindSetup, KindClean}
	}
	return []string{k}
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Resolve folgt den Weiterleitungen einer alten Kennung (höchstens 10
// Schritte). ok = false: nicht umgezogen.
func Resolve(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, kind, id string) (newKind, newID string, ok bool, err error) {
	if !validKind(kind) || !uuidRe.MatchString(id) {
		return "", "", false, nil
	}
	newKind, newID = kind, id
	for i := 0; i < maxChain; i++ {
		var nk, nid string
		err := q.QueryRow(ctx, `SELECT new_type, new_id::text FROM record_moved WHERE old_type = ANY($1) AND old_id = $2::uuid`,
			family(newKind), newID).Scan(&nk, &nid)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return "", "", false, fmt.Errorf("weiterleitung lesen: %w", err)
		}
		if nk == newKind && nid == newID {
			break
		}
		newKind, newID, ok = nk, nid, true
	}
	if !ok {
		return "", "", false, nil
	}
	return newKind, newID, true, nil
}

// DetailURL: Adresse der Detailseite (Stillstand: Verlauf der Anlage).
func DetailURL(kind, id, infraID string) string {
	switch kind {
	case KindTicket:
		return "/tickets/" + id
	case KindFault:
		return "/faults/" + id
	case KindSetup, KindClean:
		return "/setup/" + id
	case KindDowntime:
		if infraID == "" {
			return ""
		}
		return "/infrastructure/" + infraID + "/history"
	}
	return ""
}

// source: der alte Vorgang mit den Angaben, die die Umwandlung braucht.
type source struct {
	kind, id         string
	title, desc      string
	infra            string
	status           string
	createdAt        time.Time
	createdBy        string
	resolvedAt       *time.Time
	start, end       *time.Time // Rüstzeit, Stillstand
	reasonID, reason string     // Rüstgrund bzw. Stillstandsgrund
	downtimeReason   string     // Störmeldung: Stillstandsgrund
	operator         string     // reporter_name / operator_name / actor_name
	faultID          string     // Rüstzeit/Stillstand: zugehörige Störmeldung
	number           int        // Rüstzeit
	resolution, root string     // Ticket/Störmeldung
}

// noteTitle: erste Zeile eines Vermerks als Titel, der Rest als Beschreibung.
func noteTitle(note string) (string, string) {
	note = strings.TrimSpace(note)
	if i := strings.IndexByte(note, '\n'); i >= 0 {
		return strings.TrimSpace(note[:i]), strings.TrimSpace(note[i+1:])
	}
	return note, ""
}

// maxNote: so lang darf der Vermerk einer Rüstzeit bzw. eines Stillstands sein.
const maxNote = 1000

// composeNote wie im Abgleich (extsync): Titel und Beschreibung als Vermerk,
// gekürzt auf maxNote Zeichen (den vollen Text liefert fullNote).
func composeNote(title, desc string) string {
	note := fullNote(title, desc)
	if r := []rune(note); len(r) > maxNote {
		note = string(r[:maxNote])
	}
	return strings.TrimSpace(note)
}

// fullNote: Titel und Beschreibung ungekürzt.
func fullNote(title, desc string) string {
	t := strings.Join(strings.Fields(title), " ")
	d := strings.TrimSpace(desc)
	note := t + d
	if t != "" && d != "" {
		note = t + "\n" + d
	}
	return strings.TrimSpace(note)
}

func loadSource(ctx context.Context, q pgx.Tx, kind, id string) (*source, error) {
	s := &source{kind: kind, id: id}
	var err error
	switch kind {
	case KindTicket:
		err = q.QueryRow(ctx, `SELECT title, COALESCE(description, ''), COALESCE(infrastructure_id::text, ''), status::text, created_at,
				created_by::text, resolved_at, COALESCE(reporter_name, ''), COALESCE(resolution, ''), COALESCE(root_cause, '')
			FROM tickets WHERE id = $1::uuid FOR UPDATE`, id).
			Scan(&s.title, &s.desc, &s.infra, &s.status, &s.createdAt, &s.createdBy, &s.resolvedAt, &s.operator, &s.resolution, &s.root)
	case KindFault:
		err = q.QueryRow(ctx, `SELECT title, COALESCE(description, ''), COALESCE(infrastructure_id::text, ''), status::text, detected_at,
				created_by::text, resolved_at, COALESCE(reporter_name, ''), COALESCE(resolution, ''), COALESCE(root_cause, ''),
				COALESCE(downtime_reason_id::text, '')
			FROM faults WHERE id = $1::uuid FOR UPDATE`, id).
			Scan(&s.title, &s.desc, &s.infra, &s.status, &s.createdAt, &s.createdBy, &s.resolvedAt, &s.operator, &s.resolution, &s.root, &s.downtimeReason)
	case KindSetup, KindClean:
		var note, rowKind string
		var start time.Time
		err = q.QueryRow(ctx, `SELECT s.number, s.note, s.infrastructure_id::text, s.status, s.created_at, COALESCE(s.created_by::text, ''),
				s.started_at, s.ended_at, s.reason_id::text, r.name, s.operator_name, COALESCE(s.fault_id::text, ''), s.kind
			FROM setup_times s JOIN setup_reasons r ON r.id = s.reason_id WHERE s.id = $1::uuid FOR UPDATE OF s`, id).
			Scan(&s.number, &note, &s.infra, &s.status, &s.createdAt, &s.createdBy, &start, &s.end, &s.reasonID, &s.reason, &s.operator, &s.faultID, &rowKind)
		if err == nil && rowKind != kind {
			return nil, fmt.Errorf("umwandeln: %s ist %s, nicht %s", id, Label(rowKind), Label(kind))
		}
		s.start = &start
		s.title, s.desc = noteTitle(note)
		if s.title == "" {
			s.title = ruesten.Number(s.number)
		}
	case KindDowntime:
		var note string
		var start time.Time
		err = q.QueryRow(ctx, `SELECT infrastructure_id::text, COALESCE(reason_id::text, ''), reason_name, started_at, ended_at, actor_name,
				note, COALESCE(created_by::text, ''), created_at, COALESCE(fault_id::text, '')
			FROM downtimes WHERE id = $1::uuid FOR UPDATE`, id).
			Scan(&s.infra, &s.reasonID, &s.reason, &start, &s.end, &s.operator, &note, &s.createdBy, &s.createdAt, &s.faultID)
		s.start = &start
		s.title, s.desc = noteTitle(note)
		if s.title == "" {
			s.title = strings.TrimSpace("Stillstand " + s.reason)
		}
		s.status = "running"
		if s.end != nil {
			s.status = "done"
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("umwandeln: %s lesen: %w", Label(kind), err)
	}
	return s, nil
}

// exists führt eine EXISTS-Abfrage aus.
func exists(ctx context.Context, q pgx.Tx, sql string, args ...any) (bool, error) {
	var b bool
	err := q.QueryRow(ctx, `SELECT EXISTS (`+sql+`)`, args...).Scan(&b)
	return b, err
}

// am / der: Präposition bzw. Artikel für Texte („Am Ticket“, „An der Störmeldung“).
func am(kind string) string {
	if kind == KindFault {
		return "An der " + Label(kind)
	}
	return "Am " + Label(kind)
}

func der(kind string) string {
	switch kind {
	case KindFault, KindClean:
		return "Die " + Label(kind)
	case KindSetup, KindDowntime:
		return "Der " + Label(kind)
	}
	return "Das " + Label(kind)
}

// blocked: Grund, warum der Vorgang nicht umgewandelt werden kann ("" = geht).
func blocked(ctx context.Context, q pgx.Tx, s *source, to string) (string, error) {
	type check struct {
		sql, msg string
	}
	var checks []check
	if isRecord(s.kind) {
		col := s.kind + "_id"
		if s.kind == KindTicket {
			checks = append(checks,
				check{`SELECT 1 FROM tickets WHERE id = $1::uuid AND app_request_id IS NOT NULL UNION ALL SELECT 1 FROM app_requests WHERE ticket_id = $1::uuid`,
					"Das Ticket gehört zu einer App-Anfrage"},
				check{`SELECT 1 FROM energy_threshold_state WHERE ticket_id = $1::uuid UNION ALL SELECT 1 FROM it_net_alarm_state WHERE ticket_id = $1::uuid
					UNION ALL SELECT 1 FROM directory_coupling WHERE ticket_id = $1::uuid`,
					"Das Ticket gehört zu einem Alarm"},
				check{`SELECT 1 FROM lab_orders WHERE ticket_id = $1::uuid`,
					"Das Ticket gehört zu einem Prüfauftrag im Labor"},
				check{`SELECT 1 FROM gauge_calibrations WHERE ticket_id = $1::uuid`,
					"Das Ticket gehört zu einer Kalibrierung eines Messmittels"},
				check{`SELECT 1 FROM asset_reading_tickets WHERE ticket_id = $1::uuid`,
					"Das Ticket stammt aus einer Grenzverletzung eines Anlagenwerts"},
				check{`SELECT 1 FROM infra_nok_tickets WHERE ticket_id = $1::uuid`,
					"Das Ticket stammt aus einer nOK-Meldung der Schnellübersicht"},
				check{`SELECT 1 FROM tickets WHERE id = $1::uuid AND linked_fault_id IS NOT NULL UNION ALL SELECT 1 FROM faults WHERE linked_ticket_id = $1::uuid`,
					"Das Ticket ist mit einer Störmeldung verknüpft"})
		} else {
			checks = append(checks,
				check{`SELECT 1 FROM faults WHERE id = $1::uuid AND linked_ticket_id IS NOT NULL UNION ALL SELECT 1 FROM tickets WHERE linked_fault_id = $1::uuid`,
					"Die Störmeldung ist mit einem Ticket verknüpft"},
				check{`SELECT 1 FROM setup_times WHERE fault_id = $1::uuid`, "Die Störmeldung stammt aus einer Rüstzeit"},
				check{`SELECT 1 FROM tooling_uses WHERE fault_id = $1::uuid`, "Die Störmeldung gehört zu einem Werkzeugwechsel"})
		}
		if isRecord(to) {
			other := map[string]string{KindTicket: "einem anderen Ticket", KindFault: "einer anderen Störmeldung"}[to]
			checks = append(checks, check{`SELECT 1 FROM tasks WHERE linked_` + col + ` = $1::uuid AND linked_` + to + `_id IS NOT NULL`,
				"Eine verknüpfte Aufgabe ist schon mit " + other + " verknüpft"})
		} else {
			checks = append(checks,
				check{`SELECT 1 FROM stock_movements WHERE ` + col + ` = $1::uuid`, am(s.kind) + " ist Material gebucht"},
				check{`SELECT 1 FROM ` + s.kind + `_pending_parts WHERE ` + col + ` = $1::uuid`, am(s.kind) + " sind Teile reserviert oder vorgemerkt"},
				check{`SELECT 1 FROM time_entries WHERE ref_type::text = '` + s.kind + `' AND ref_id = $1::uuid UNION ALL
					SELECT 1 FROM work_sessions WHERE ref_type = '` + s.kind + `' AND ref_id = $1::uuid`, am(s.kind) + " ist Zeit gebucht"},
				check{`SELECT 1 FROM ` + s.kind + `s WHERE id = $1::uuid AND linked_task_id IS NOT NULL UNION ALL SELECT 1 FROM tasks WHERE linked_` + col + ` = $1::uuid`,
					der(s.kind) + " ist mit einer Aufgabe verknüpft"})
		}
	} else if s.faultID != "" {
		return der(s.kind) + " gehört zu einer Störmeldung – nicht in " + Label(to) + " umgestellt", nil
	}
	for _, c := range checks {
		yes, err := exists(ctx, q, c.sql, s.id)
		if err != nil {
			return "", fmt.Errorf("umwandeln: prüfen: %w", err)
		}
		if yes {
			return c.msg + " – nicht in " + Label(to) + " umgestellt", nil
		}
	}
	return "", nil
}

// parseTime: Zeit aus Need (RFC 3339, „JJJJ-MM-TT HH:MM:SS“ oder Datum, UTC).
func parseTime(v string) (time.Time, bool) {
	v = strings.TrimSpace(v)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func nilIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// Convert wandelt den Vorgang in der Transaktion des Aufrufers um. Ist das
// nicht möglich, steht der Grund in Result.Blocked und nichts ist geändert.
// Die Umwandlung schreibt still (pdh.sync_silent, pdh.sync_origin – für den
// Rest der Transaktion): keine Hinweise, nichts geht ins Fremdsystem.
func Convert(ctx context.Context, tx pgx.Tx, req Request) (Result, error) {
	if !validKind(req.FromKind) || !validKind(req.ToKind) || req.FromKind == req.ToKind {
		return Result{}, ErrKind
	}
	if !uuidRe.MatchString(req.FromID) {
		return Result{}, ErrNotFound
	}
	if !uuidRe.MatchString(req.ActorID) {
		return Result{}, ErrActor
	}
	// Archiviert (0.82.102): schreibgeschützt bis zum Zurückholen – nicht umwandeln.
	if archived, err := sourceArchived(ctx, tx, req.FromKind, req.FromID); err != nil {
		return Result{}, fmt.Errorf("umwandeln: archiv prüfen: %w", err)
	} else if archived {
		return Result{Blocked: archive.BlockText}, nil
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_silent', '1', true), set_config('pdh.sync_origin', '1', true)`); err != nil {
		return Result{}, err
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer sp.Rollback(ctx) //nolint:errcheck
	var res Result
	if isSetup(req.FromKind) && isSetup(req.ToKind) {
		res, err = convertSetupKind(ctx, sp, req)
	} else {
		res, err = convertMove(ctx, sp, req)
	}
	if err != nil || res.Blocked != "" {
		return Result{Blocked: res.Blocked}, err
	}
	if err := sp.Commit(ctx); err != nil {
		return Result{}, err
	}
	return res, nil
}

// sourceArchived sperrt den Quellvorgang (FOR UPDATE, bis zum Ende der Transaktion des
// Aufrufers) und prüft das Archiv unter dieser Sperre (c2.3): sonst könnte der Tageslauf
// ihn zwischen Prüfung und Umwandeln archivieren. Arten ohne Archiv: false.
func sourceArchived(ctx context.Context, tx pgx.Tx, fromKind, id string) (bool, error) {
	kind, ok := archive.KindOf(fromKind)
	if !ok {
		return false, nil
	}
	return archive.ArchivedForUpdate(ctx, tx, kind, id)
}

// convertSetupKind: Rüstzeit ↔ Ordnung & Sauberkeit – nur die Art und die
// Verknüpfung, die Kennung bleibt.
func convertSetupKind(ctx context.Context, tx pgx.Tx, req Request) (Result, error) {
	if _, err := loadSource(ctx, tx, req.FromKind, req.FromID); err != nil {
		return Result{}, err
	}
	// Zurück zur Rüstzeit braucht einen Rüstgrund (Need); den bisherigen Grund
	// der Ordnung & Sauberkeit gibt es dafür nicht.
	reason := strings.TrimSpace(req.Need[NeedSetupReason])
	if req.ToKind == KindSetup && reason != "" {
		ok, err := setupReasonOK(ctx, tx, reason)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			return Result{Blocked: "Der Rüstgrund ist unbekannt – nicht in Rüstzeit umgestellt"}, nil
		}
	}
	st := &ruesten.Store{}
	if err := st.SetKindTx(ctx, tx, req.FromID, req.ToKind, reason, req.ActorID); err != nil {
		if errors.Is(err, ruesten.ErrAlreadyRunning) {
			return Result{Blocked: "An der Anlage läuft schon eine " + Label(req.ToKind) + " – nicht umgestellt"}, nil
		}
		if errors.Is(err, ruesten.ErrReasonMissing) || errors.Is(err, ruesten.ErrReasonKind) {
			return Result{Blocked: "Rüstgrund fehlt – nicht in Rüstzeit umgestellt"}, nil
		}
		return Result{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_links SET ref_type = $3, updated_at = now() WHERE ref_type = $2 AND ref_id = $1::uuid`,
		req.FromID, req.FromKind, req.ToKind); err != nil {
		return Result{}, err
	}
	return Result{NewID: req.FromID}, nil
}

func setupReasonOK(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	if !uuidRe.MatchString(id) {
		return false, nil
	}
	return exists(ctx, tx, `SELECT 1 FROM setup_reasons WHERE id = $1::uuid AND grp = 'setup'`, id)
}

// convertMove: neuer Datensatz der Zielart, alles umhängen, alten entfernen.
func convertMove(ctx context.Context, tx pgx.Tx, req Request) (Result, error) {
	s, err := loadSource(ctx, tx, req.FromKind, req.FromID)
	if err != nil {
		return Result{}, err
	}
	// Zeit 1: erst die Personen der Zeitbuchungen und Arbeitssitzungen sperren, dann Zeilen lesen und
	// umhängen – sonst kreuzt sich das Umwandeln mit Terminal und Korrektur (40P01) oder verfehlt eine
	// Zeitbuchung, die dort gerade mit der alten Kennung entsteht.
	if err := lockPeople(ctx, tx, s); err != nil {
		return Result{}, err
	}
	if why, err := blocked(ctx, tx, s, req.ToKind); err != nil || why != "" {
		return Result{Blocked: why}, err
	}
	var newID, why string
	if isRecord(req.ToKind) {
		newID, err = createRecord(ctx, tx, s, req)
	} else {
		newID, why, err = createPlain(ctx, tx, s, req)
	}
	if err != nil || why != "" {
		return Result{Blocked: why}, err
	}
	if err := carryClosedSeen(ctx, tx, s, req.ToKind, newID); err != nil {
		return Result{}, err
	}
	m := &mover{tx: tx, s: s, req: req, newID: newID}
	if full := fullNote(s.title, s.desc); !isRecord(req.ToKind) && len([]rune(full)) > maxNote {
		// Der Vermerk ist gekürzt: der volle Text bleibt im Verlauf erhalten.
		m.notes = append(m.notes, "Voller Text aus "+Label(s.kind)+" (im Vermerk gekürzt): "+full)
	}
	if err := m.run(ctx); err != nil {
		return Result{}, err
	}
	return Result{NewID: newID}, nil
}

// carryClosedSeen: Bleibt ein erledigter Vorgang beim Umwandeln erledigt, gilt die Frist
// bis zum Archivieren weiter – wann er im PDH erledigt und zuletzt zurückgeholt wurde,
// zieht mit (0.82.104). Sonst finge sie mit dem neuen Datensatz von vorn an. Wird er
// erst durch das Umwandeln erledigt, setzt der Auslöser den Zeitpunkt (jetzt).
func carryClosedSeen(ctx context.Context, tx pgx.Tx, s *source, to, newID string) error {
	fromKey, ok1 := archive.KindOf(s.kind)
	toKey, ok2 := archive.KindOf(to)
	if !ok1 || !ok2 {
		return nil
	}
	from, dest := archive.Kinds[fromKey], archive.Kinds[toKey]
	if _, err := tx.Exec(ctx, `UPDATE `+dest.Table+` SET closed_seen_at = o.closed_seen_at, unarchived_at = o.unarchived_at
		FROM (SELECT closed_seen_at, unarchived_at FROM `+from.Table+` WHERE id = $1::uuid AND `+from.DoneCond+`) o
		WHERE id = $2::uuid AND `+dest.DoneCond, s.id, newID); err != nil {
		return fmt.Errorf("umwandeln: archivfrist: %w", err)
	}
	return nil
}

// createRecord legt das Ticket bzw. die Störmeldung an.
func createRecord(ctx context.Context, tx pgx.Tx, s *source, req Request) (string, error) {
	var id string
	if err := tx.QueryRow(ctx, `SELECT pdh_uuid_v7()::text`).Scan(&id); err != nil {
		return "", err
	}
	switch {
	case s.kind == KindTicket && req.ToKind == KindFault:
		status := synclink.TicketToFaultStatus(s.status)
		if status == "" {
			return "", fmt.Errorf("umwandeln: status %q unbekannt", s.status)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO faults (id, title, description, severity, status, infrastructure_id, assigned_to, created_by,
				resolution, root_cause, detected_at, resolved_at, created_at, updated_at, cost_center_id, no_parts_needed, linked_task_id,
				responsible_to, record_image_attachment_id, archived_at, archived_by, due_date, assigned_group_id, it_asset_id, plant_stopped,
				origin, origin_label, reporter_name, wait_until, wait_reason, wait_notified, planned_offhours)
			SELECT $2::uuid, t.title, t.description, t.priority::text::fault_severity, $3::fault_status, t.infrastructure_id, t.assigned_to, t.created_by,
				t.resolution, t.root_cause, t.created_at, t.resolved_at, t.created_at, t.updated_at, t.cost_center_id, t.no_parts_needed, t.linked_task_id,
				t.responsible_to, t.record_image_attachment_id, t.archived_at, t.archived_by, t.due_date, t.assigned_group_id, t.it_asset_id, t.plant_stopped,
				t.origin, t.origin_label, t.reporter_name, t.wait_until, t.wait_reason, t.wait_notified, t.planned_offhours
			FROM tickets t WHERE t.id = $1::uuid`, s.id, id, status); err != nil {
			return "", fmt.Errorf("umwandeln: störmeldung anlegen: %w", err)
		}
		if err := assignees.Copy(ctx, tx, "ticket", s.id, "fault", id); err != nil {
			return "", err
		}
		// Störungen sind von der Arbeitstags-Regel ausgenommen: Merker entfällt, das Datum bleibt
		if err := duedate.Forget(ctx, tx, duedate.Ticket, s.id); err != nil {
			return "", err
		}
	case s.kind == KindFault && req.ToKind == KindTicket:
		status := synclink.FaultToTicketStatus(s.status)
		if status == "" {
			return "", fmt.Errorf("umwandeln: status %q unbekannt", s.status)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tickets (id, title, description, priority, status, assigned_to, created_by, infrastructure_id,
				due_date, resolved_at, created_at, updated_at, cost_center_id, resolution, root_cause, no_parts_needed, linked_task_id,
				responsible_to, record_image_attachment_id, archived_at, archived_by, assigned_group_id, it_asset_id, plant_stopped,
				origin, origin_label, reporter_name, wait_until, wait_reason, wait_notified, planned_offhours)
			SELECT $2::uuid, f.title, f.description, f.severity::text::ticket_priority, $3::ticket_status, f.assigned_to, f.created_by, f.infrastructure_id,
				f.due_date, f.resolved_at, f.created_at, f.updated_at, f.cost_center_id, f.resolution, f.root_cause, f.no_parts_needed, f.linked_task_id,
				f.responsible_to, f.record_image_attachment_id, f.archived_at, f.archived_by, f.assigned_group_id, f.it_asset_id, f.plant_stopped,
				f.origin, f.origin_label, f.reporter_name, f.wait_until, f.wait_reason, f.wait_notified, f.planned_offhours
			FROM faults f WHERE f.id = $1::uuid`, s.id, id, status); err != nil {
			return "", fmt.Errorf("umwandeln: ticket anlegen: %w", err)
		}
		if err := assignees.Copy(ctx, tx, "fault", s.id, "ticket", id); err != nil {
			return "", err
		}
	default: // aus Rüstzeit, Ordnung & Sauberkeit oder Stillstand
		// Beendet ist, was ein Ende hat – auch eine Rüstzeit im Status „Störung“.
		final := s.end != nil
		var status string
		switch {
		case req.ToKind == KindTicket && final:
			status = "resolved"
		case req.ToKind == KindTicket:
			status = "open"
		case final:
			status = "resolved"
		default:
			status = "detected"
		}
		var resolved any
		if final {
			resolved = *s.end
		}
		origin := "sync"
		createdBy := s.createdBy
		if createdBy == "" {
			createdBy = req.ActorID
		}
		table, statusType := "tickets", "ticket_status"
		extraCols, extraVals := "", ""
		if req.ToKind == KindFault {
			table, statusType = "faults", "fault_status"
			extraCols = ", detected_at, plant_stopped, downtime_reason_id"
			extraVals = ", $9, " + map[bool]string{true: "true", false: "false"}[s.kind == KindDowntime] + ", $10::uuid"
		}
		var reason any
		if s.kind == KindDowntime && s.reasonID != "" {
			reason = s.reasonID
		}
		args := []any{id, s.title, nilIfEmpty(s.desc), s.infra, createdBy, s.createdAt, resolved, nilIfEmpty(s.operator)}
		if req.ToKind == KindFault {
			args = append(args, *s.start, reason)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (id, title, description, status, infrastructure_id, created_by, created_at, updated_at,
				resolved_at, reporter_name, origin`+extraCols+`)
			VALUES ($1::uuid, left($2, 255), $3, '`+status+`'::`+statusType+`, $4::uuid, $5::uuid, $6, now(), $7, $8, '`+origin+`'`+extraVals+`)`,
			args...); err != nil {
			return "", fmt.Errorf("umwandeln: %s anlegen: %w", Label(req.ToKind), err)
		}
		// Erledigt (mit dem Ende als Abschlusszeit) heißt nicht mehr archiviert: das
		// macht der Tageslauf, sobald der Abschluss älter als die Frist ist (0.82.102) –
		// wie beim Übernehmen erledigter Zeilen aus dem Abgleich.
		return id, nil
	}
	// Zuständigkeit wie am alten Vorgang (der Auslöser füllt leere Felder mit
	// dem Anlagenverantwortlichen).
	if _, err := tx.Exec(ctx, `UPDATE `+req.ToKind+`s n SET responsible_to = o.responsible_to FROM `+s.kind+`s o
		WHERE n.id = $1::uuid AND o.id = $2::uuid AND n.responsible_to IS DISTINCT FROM o.responsible_to`, id, s.id); err != nil {
		return "", fmt.Errorf("umwandeln: zuständigkeit: %w", err)
	}
	return id, nil
}

// createPlain legt Rüstzeit, Ordnung & Sauberkeit oder Stillstand an. why ≠ ""
// heißt: Pflichtangabe fehlt oder an der Anlage läuft schon einer.
func createPlain(ctx context.Context, tx pgx.Tx, s *source, req Request) (id, why string, err error) {
	to := req.ToKind
	not := " – nicht in " + Label(to) + " umgestellt"
	infra := strings.TrimSpace(req.Need[NeedInfra])
	if infra == "" {
		infra = s.infra
	}
	if !uuidRe.MatchString(infra) {
		return "", "Anlage fehlt" + not, nil
	}
	start := s.createdAt
	if s.start != nil {
		start = *s.start
	}
	if v := strings.TrimSpace(req.Need[NeedStart]); v != "" {
		t, ok := parseTime(v)
		if !ok {
			return "", "Beginn ist keine gültige Zeit" + not, nil
		}
		start = t
	}
	var end *time.Time
	switch {
	case s.end != nil:
		end = s.end
	case isRecord(s.kind) && (s.status == "resolved" || s.status == "closed") && s.resolvedAt != nil:
		end = s.resolvedAt
	}
	if v := strings.TrimSpace(req.Need[NeedClosed]); v != "" {
		t, ok := parseTime(v)
		if !ok {
			return "", "Ende ist keine gültige Zeit" + not, nil
		}
		end = &t
	}
	if end != nil && !end.After(start) {
		return "", "Das Ende liegt nicht nach dem Beginn" + not, nil
	}
	note := composeNote(s.title, s.desc)
	createdBy := s.createdBy
	if createdBy == "" {
		createdBy = req.ActorID
	}
	if isSetup(to) {
		reason := strings.TrimSpace(req.Need[NeedSetupReason])
		if reason == "" && s.kind == KindSetup {
			reason = s.reasonID
		}
		if to == KindSetup {
			ok, err := setupReasonOK(ctx, tx, reason)
			if err != nil {
				return "", "", err
			}
			if !ok {
				return "", "Rüstgrund fehlt" + not, nil
			}
		} else {
			reason = "" // Ordnung & Sauberkeit: mitgelieferter Grund
		}
		e, err := (&ruesten.Store{}).CreateTx(ctx, tx, ruesten.ManualInput{InfraID: infra, ReasonID: reason, Note: note,
			Origin: ruesten.OriginSync, Operator: s.operator, StartedAt: start, EndedAt: end, Kind: to}, req.ActorID)
		if errors.Is(err, ruesten.ErrAlreadyRunning) {
			return "", "An der Anlage läuft schon eine " + Label(to) + not, nil
		}
		if err != nil {
			return "", "", fmt.Errorf("umwandeln: %s anlegen: %w", Label(to), err)
		}
		if _, err := tx.Exec(ctx, `UPDATE setup_times SET created_by = $2::uuid, created_at = $3 WHERE id = $1::uuid`, e.ID, createdBy, s.createdAt); err != nil {
			return "", "", err
		}
		return e.ID, "", nil
	}
	// Stillstand
	var reasonID *string
	reasonName := ""
	switch v := strings.TrimSpace(req.Need[NeedDowntimeReason]); {
	case v != "":
		// Angegeben, aber ungültig: nicht still auf einen anderen Grund ausweichen.
		if !uuidRe.MatchString(v) {
			return "", "Stillstandsgrund ist ungültig" + not, nil
		}
		ok, err := exists(ctx, tx, `SELECT 1 FROM downtime_reasons WHERE id = $1::uuid`, v)
		if err != nil {
			return "", "", fmt.Errorf("umwandeln: stillstandsgrund prüfen: %w", err)
		}
		if !ok {
			return "", "Stillstandsgrund ist unbekannt" + not, nil
		}
		reasonID = &v
	case s.downtimeReason != "":
		reasonID = &s.downtimeReason
	case isSetup(s.kind):
		reasonName = s.reason
	}
	did, err := (&stillstand.Store{}).CreateTx(ctx, tx, stillstand.SyncInput{InfraID: infra, ReasonID: reasonID, ReasonName: reasonName,
		Note: note, ActorName: s.operator, ActorID: req.ActorID, Start: start, End: end})
	if errors.Is(err, stillstand.ErrAlreadyRunning) {
		return "", "An der Anlage läuft schon ein Stillstand" + not, nil
	}
	if err != nil {
		return "", "", fmt.Errorf("umwandeln: stillstand anlegen: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE downtimes SET created_by = $2::uuid, created_at = $3 WHERE id = $1::uuid`, did, createdBy, s.createdAt); err != nil {
		return "", "", err
	}
	return did, "", nil
}

// mover hängt alles vom alten an den neuen Datensatz und entfernt den alten.
type mover struct {
	tx    pgx.Tx
	s     *source
	req   Request
	newID string
	notes []string // Hinweise, die als Kommentar bzw. Verlaufseintrag landen
}

func (m *mover) exec(ctx context.Context, sql string, args ...any) error {
	if _, err := m.tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("umwandeln: %w", err)
	}
	return nil
}

func (m *mover) run(ctx context.Context) error {
	from, to := m.s.kind, m.req.ToKind
	steps := []func(context.Context) error{m.children, m.fields, m.poly, m.downtimeLinks, m.carry, m.addNotes, m.movedEntry, m.syncTitle}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return err
		}
	}
	// ausstehende Hinweise der alten und (aus Auslösern) der neuen Kennung
	if err := m.exec(ctx, `DELETE FROM record_change_queue WHERE record_id = ANY($1::uuid[])`, []string{m.s.id, m.newID}); err != nil {
		return err
	}
	table := map[string]string{KindTicket: "tickets", KindFault: "faults", KindSetup: "setup_times", KindClean: "setup_times", KindDowntime: "downtimes"}[from]
	if err := m.exec(ctx, `DELETE FROM `+table+` WHERE id = $1::uuid`, m.s.id); err != nil {
		return err
	}
	// Ketten bleiben erhalten; eine frühere Weiterleitung auf die alte Kennung
	// zeigt ab jetzt direkt auf die neue.
	if err := m.exec(ctx, `UPDATE record_moved SET new_type = $3, new_id = $4::uuid WHERE new_type = ANY($1) AND new_id = $2::uuid`,
		family(from), m.s.id, to, m.newID); err != nil {
		return err
	}
	return m.exec(ctx, `INSERT INTO record_moved (old_type, old_id, new_type, new_id, moved_by) VALUES ($1, $2::uuid, $3, $4::uuid, $5::uuid)
		ON CONFLICT (old_type, old_id) DO UPDATE SET new_type = EXCLUDED.new_type, new_id = EXCLUDED.new_id, moved_at = now(), moved_by = EXCLUDED.moved_by`,
		from, m.s.id, to, m.newID, m.req.ActorID)
}

// children: Kommentare, Maßnahmen, Analyse, Teile, Bewegungen, Aufgaben.
func (m *mover) children(ctx context.Context) error {
	from, to := m.s.kind, m.req.ToKind
	if !isRecord(from) {
		return nil
	}
	fc := from + "_id"
	if isRecord(to) {
		tc := to + "_id"
		for _, sql := range []string{
			`INSERT INTO ` + to + `_comments (id, ` + tc + `, user_id, text, created_at) SELECT id, $2::uuid, user_id, text, created_at FROM ` + from + `_comments WHERE ` + fc + ` = $1::uuid`,
			`INSERT INTO ` + to + `_actions (id, ` + tc + `, description, created_by, created_at) SELECT id, $2::uuid, description, created_by, created_at FROM ` + from + `_actions WHERE ` + fc + ` = $1::uuid`,
			// Teile mit gleicher Kennung: Bewegungen (reservation_id) zeigen weiter darauf.
			`INSERT INTO ` + to + `_pending_parts (id, ` + tc + `, part_id, storage_node_id, qty, created_by, created_at, reserved)
				SELECT id, $2::uuid, part_id, storage_node_id, qty, created_by, created_at, reserved FROM ` + from + `_pending_parts WHERE ` + fc + ` = $1::uuid`,
			`UPDATE tasks SET linked_` + tc + ` = $2::uuid, linked_` + fc + ` = NULL WHERE linked_` + fc + ` = $1::uuid`,
		} {
			if err := m.exec(ctx, sql, m.s.id, m.newID); err != nil {
				return err
			}
		}
		// Lagerbuchungen sind festgeschrieben (Migration 282); das Umhängen ist die einzige
		// Ausnahme: Freigabe samt Person nur für diese eine Anweisung (FE-6), den
		// Protokolleintrag schreibt der Auslöser.
		if err := m.exec(ctx, `SELECT set_config('pdh.movement_relink', 'on', true), set_config('pdh.actor', $1::text, true)`, m.req.ActorID); err != nil {
			return err
		}
		if err := m.exec(ctx, `UPDATE stock_movements SET `+tc+` = $2::uuid, `+fc+` = NULL WHERE `+fc+` = $1::uuid`, m.s.id, m.newID); err != nil {
			return err
		}
		if err := m.exec(ctx, `SELECT set_config('pdh.movement_relink', 'off', true), set_config('pdh.actor', '', true)`); err != nil {
			return err
		}
		// reserved = false vor dem Löschen: der Auslöser bucht dann nichts zurück
		if err := m.exec(ctx, `UPDATE `+from+`_pending_parts SET reserved = false WHERE `+fc+` = $1::uuid AND reserved`, m.s.id); err != nil {
			return err
		}
		if err := m.exec(ctx, `DELETE FROM `+from+`_pending_parts WHERE `+fc+` = $1::uuid`, m.s.id); err != nil {
			return err
		}
	} else {
		ref := histRef(to)
		for _, sql := range []string{
			`INSERT INTO record_history (id, ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, created_at)
				SELECT id, $3, $2::uuid, 'comment', 'comment', '', text, 'Kommentar: ' || text, user_id, created_at FROM ` + from + `_comments WHERE ` + fc + ` = $1::uuid`,
			`INSERT INTO record_history (id, ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, created_at)
				SELECT id, $3, $2::uuid, 'action', 'action', '', description, 'Maßnahme: ' || description, created_by, created_at FROM ` + from + `_actions WHERE ` + fc + ` = $1::uuid`,
		} {
			if err := m.exec(ctx, sql, m.s.id, m.newID, ref); err != nil {
				return err
			}
		}
		// Übernommene Kommentare aus dem Abgleich (Migration 246): Kommentare und
		// Maßnahmen sind jetzt Verlaufseinträge mit derselben Kennung, die Ursache
		// steht im Vermerk – für den Abgleich gilt jede Zeile als Kommentar.
		// Wird der Vorgang später wieder Ticket oder Störmeldung, ordnet
		// „Auf alle bisherigen Importe anwenden“ sie nach den Regeln neu ein.
		if err := m.exec(ctx, `UPDATE sync_comment_imports SET target = 'comment'
			WHERE target <> 'comment' AND link_id IN (SELECT id FROM sync_links WHERE ref_id = ANY($1::uuid[]))`,
			[]string{m.s.id, m.newID}); err != nil {
			return err
		}
		if m.s.resolution != "" {
			m.notes = append(m.notes, "Lösung: "+m.s.resolution)
		}
		if m.s.root != "" {
			m.notes = append(m.notes, "Ursache: "+m.s.root)
		}
	}
	// Schlagwörter (Ticket) und Symptome (Störmeldung) gibt es an keiner anderen
	// Art: als Text sichern, egal wohin umgewandelt wird.
	if from == KindTicket {
		var tags []string
		if err := m.tx.QueryRow(ctx, `SELECT COALESCE(array_agg(x), '{}') FROM tickets t, jsonb_array_elements_text(CASE WHEN jsonb_typeof(t.tags) = 'array' THEN t.tags ELSE '[]' END) x WHERE t.id = $1::uuid`, m.s.id).Scan(&tags); err != nil {
			return fmt.Errorf("umwandeln: schlagwörter: %w", err)
		}
		if len(tags) > 0 {
			m.notes = append(m.notes, "Schlagwörter aus dem Ticket: "+strings.Join(tags, ", "))
		}
	} else {
		var sym []string
		if err := m.tx.QueryRow(ctx, `SELECT COALESCE(array_agg(x), '{}') FROM faults f, jsonb_array_elements_text(CASE WHEN jsonb_typeof(f.symptoms) = 'array' THEN f.symptoms ELSE '[]' END) x WHERE f.id = $1::uuid`, m.s.id).Scan(&sym); err != nil {
			return fmt.Errorf("umwandeln: symptome: %w", err)
		}
		if len(sym) > 0 {
			m.notes = append(m.notes, "Symptome aus der Störmeldung: "+strings.Join(sym, ", "))
		}
	}
	if from == KindFault {
		text, err := analysisText(ctx, m.tx, m.s.id)
		if err != nil {
			return err
		}
		if text != "" {
			m.notes = append(m.notes, text)
		}
	}
	return nil
}

// analysisText: die Analyse einer Störmeldung als Text („Analyse aus der Störmeldung: …“).
func analysisText(ctx context.Context, tx pgx.Tx, faultID string) (string, error) {
	var summary string
	var causes, steps []byte
	// Projektmodus: nennt die Analyse ähnliche Fälle an einer anderen Anlage im Bau, geht sie nicht in den
	// Verlauf des neuen Vorgangs über – den sehen auch Personen ohne Zugang zu dieser Anlage.
	err := tx.QueryRow(ctx, `SELECT a.summary, a.possible_causes, a.steps FROM fault_analyses a WHERE a.fault_id = $1::uuid
		AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(a.similar_faults) = 'array' THEN a.similar_faults ELSE '[]'::jsonb END) s
			JOIN faults f ON f.id::text = s->>'id'
			JOIN infrastructure_construction ic ON ic.infrastructure_id = f.infrastructure_id
			WHERE f.infrastructure_id IS DISTINCT FROM (SELECT o.infrastructure_id FROM faults o WHERE o.id = a.fault_id))`, faultID).Scan(&summary, &causes, &steps)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("umwandeln: analyse lesen: %w", err)
	}
	parts := []string{"Analyse aus der Störmeldung: " + strings.TrimSpace(summary)}
	if c := jsonList(causes); c != "" {
		parts = append(parts, "Mögliche Ursachen: "+c)
	}
	if s := jsonList(steps); s != "" {
		parts = append(parts, "Schritte: "+s)
	}
	return strings.Join(parts, "\n"), nil
}

// jsonList: Liste aus Texten oder Schritten ({title, description}) als Zeile.
func jsonList(raw []byte) string {
	var items []any
	if json.Unmarshal(raw, &items) != nil {
		return ""
	}
	var out []string
	for _, it := range items {
		switch v := it.(type) {
		case string:
			if t := strings.TrimSpace(v); t != "" {
				out = append(out, t)
			}
		case map[string]any:
			var p []string
			for _, k := range []string{"title", "description"} {
				if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
					p = append(p, strings.TrimSpace(s))
				}
			}
			if len(p) > 0 {
				out = append(out, strings.Join(p, " – "))
			}
		}
	}
	return strings.Join(out, "; ")
}

// fields: Feldwerte mit gleichem Feldsatz und Feld (nach Namen) ziehen mit,
// alle anderen landen als Hinweis „Feldwerte aus …“.
func (m *mover) fields(ctx context.Context) error {
	fromMod, toMod := fieldModule(m.s.kind), fieldModule(m.req.ToKind)
	if fromMod == "" {
		return nil
	}
	rows, err := m.tx.Query(ctx, `SELECT fs.name, fd.name, v.value, v.updated_by::text, v.updated_at,
			COALESCE((SELECT tfd.id::text FROM field_defs tfd JOIN field_sets tfs ON tfs.id = tfd.field_set_id
				WHERE $3 <> '' AND tfs.module = $3 AND tfs.active AND lower(tfs.name) = lower(fs.name) AND lower(tfd.name) = lower(fd.name)
				ORDER BY tfd.active DESC, tfd.sort_order LIMIT 1), '')
		FROM record_field_values v JOIN field_defs fd ON fd.id = v.field_id JOIN field_sets fs ON fs.id = fd.field_set_id
		WHERE v.module = $1 AND v.record_id = $2::uuid
		ORDER BY fs.sort_order, lower(fs.name), fd.sort_order, lower(fd.name)`, fromMod, m.s.id, toMod)
	if err != nil {
		return fmt.Errorf("umwandeln: feldwerte lesen: %w", err)
	}
	type val struct {
		set, field, value, target string
		by                        *string
		at                        time.Time
	}
	var vals []val
	for rows.Next() {
		var v val
		if err := rows.Scan(&v.set, &v.field, &v.value, &v.by, &v.at, &v.target); err != nil {
			rows.Close()
			return err
		}
		vals = append(vals, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var lost []string
	for _, v := range vals {
		if v.target == "" {
			if strings.TrimSpace(v.value) != "" {
				lost = append(lost, v.set+" › "+v.field+": "+v.value)
			}
			continue
		}
		tag, err := m.tx.Exec(ctx, `INSERT INTO record_field_values (module, record_id, field_id, value, updated_by, updated_at)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6) ON CONFLICT (module, record_id, field_id) DO NOTHING`,
			toMod, m.newID, v.target, v.value, v.by, v.at)
		if err != nil {
			return fmt.Errorf("umwandeln: %w", err)
		}
		if tag.RowsAffected() == 0 {
			// Das Zielfeld hat schon einen Wert (z. B. zwei Felder gleichen
			// Namens): der verworfene Wert steht im Vermerk.
			if strings.TrimSpace(v.value) != "" {
				lost = append(lost, v.set+" › "+v.field+": "+v.value)
			}
			continue
		}
		if err := m.exec(ctx, `INSERT INTO record_field_sets (module, record_id, field_set_id)
			SELECT $1, $2::uuid, field_set_id FROM field_defs WHERE id = $3::uuid ON CONFLICT DO NOTHING`, toMod, m.newID, v.target); err != nil {
			return err
		}
	}
	if toMod != "" {
		// gewählte Feldsätze ohne Werte
		if err := m.exec(ctx, `INSERT INTO record_field_sets (module, record_id, field_set_id)
			SELECT $3, $4::uuid, tfs.id FROM record_field_sets r JOIN field_sets fs ON fs.id = r.field_set_id
			JOIN field_sets tfs ON tfs.module = $3 AND tfs.active AND lower(tfs.name) = lower(fs.name)
			WHERE r.module = $1 AND r.record_id = $2::uuid ON CONFLICT DO NOTHING`, fromMod, m.s.id, toMod, m.newID); err != nil {
			return err
		}
	}
	if err := m.exec(ctx, `DELETE FROM record_field_values WHERE module = $1 AND record_id = $2::uuid`, fromMod, m.s.id); err != nil {
		return err
	}
	if err := m.exec(ctx, `DELETE FROM record_field_sets WHERE module = $1 AND record_id = $2::uuid`, fromMod, m.s.id); err != nil {
		return err
	}
	if len(lost) > 0 {
		m.notes = append(m.notes, "Feldwerte aus "+Label(m.s.kind)+" „"+m.s.title+"“: "+strings.Join(lost, "; "))
	}
	return nil
}

// lockPeople sperrt die Personen aller Zeilen am Vorgang in den Tabellen personLocked (timecheck.Lock),
// aufsteigend nach Kennung und jede einmal – wie der Auslöser pdh_time_hard_rules und timeLockPeople
// (internal/web). Die Personen werden ohne Sperre gelesen; die Zeilen selbst erst danach (poly).
func lockPeople(ctx context.Context, tx pgx.Tx, s *source) error {
	var parts []string
	for _, p := range polyRefs {
		if personLocked[p.Table] {
			parts = append(parts, `SELECT user_id FROM `+p.Table+` WHERE `+p.TypeCol+`::text = $1 AND `+p.IDCol+` = $2::uuid`)
		}
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT lower(user_id::text) FROM (`+strings.Join(parts, ` UNION ALL `)+`) p
		WHERE user_id IS NOT NULL`, histRef(s.kind), s.id)
	if err != nil {
		return fmt.Errorf("umwandeln: personen lesen: %w", err)
	}
	var people []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("umwandeln: personen lesen: %w", err)
		}
		people = append(people, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("umwandeln: personen lesen: %w", err)
	}
	sort.Strings(people) // Byte-Reihenfolge wie timeLockPeople, unabhängig von der Sortierung der Datenbank
	for _, id := range people {
		if err := timecheck.Lock(ctx, tx, id); err != nil {
			return fmt.Errorf("umwandeln: person sperren: %w", err)
		}
	}
	return nil
}

// poly: alle Tabellen mit Typ- und ID-Spalte (polyRefs). Zeitbuchungen und Arbeitssitzungen
// (personLocked) erst, nachdem convertMove ihre Personen gesperrt hat (lockPeople).
func (m *mover) poly(ctx context.Context) error {
	from, to := m.s.kind, m.req.ToKind
	for _, p := range polyRefs {
		if p.Other == otherFields || p.Other == otherQueue {
			continue
		}
		oldT, newT := histRef(from), histRef(to)
		if p.SyncKind {
			oldT, newT = from, to
		}
		where := ` WHERE ` + p.TypeCol + `::text = $1 AND ` + p.IDCol + ` = $2::uuid`
		action := p.Other
		if isRecord(to) {
			action = otherMove
		}
		var err error
		switch action {
		case otherMove:
			err = m.exec(ctx, `UPDATE `+p.Table+` SET `+p.TypeCol+` = $3, `+p.IDCol+` = $4::uuid`+where, oldT, m.s.id, newT, m.newID)
		case otherDelete:
			err = m.exec(ctx, `DELETE FROM `+p.Table+where, oldT, m.s.id)
		case otherAnchor:
			anchor := "plant"
			if m.s.infra == "" {
				anchor = "other"
			}
			err = m.exec(ctx, `UPDATE `+p.Table+` SET `+p.TypeCol+` = $3, `+p.IDCol+` = $4::uuid`+where,
				oldT, m.s.id, anchor, nilIfEmpty(m.s.infra))
		case otherHistory: // Leitstand-Aktionen
			err = m.exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, message, created_by, created_at)
				SELECT $3, $4::uuid, 'leitstand', 'Leitstand: ' || action || ': ' || comment, action_user_id, created_at FROM `+p.Table+where,
				oldT, m.s.id, newT, m.newID)
			if err == nil {
				err = m.exec(ctx, `DELETE FROM `+p.Table+where, oldT, m.s.id)
			}
		case otherBlock:
			var left bool
			if left, err = exists(ctx, m.tx, `SELECT 1 FROM `+p.Table+where, oldT, m.s.id); err == nil && left {
				err = fmt.Errorf("umwandeln: %s hängt noch am Vorgang", p.Table)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// downtimeLinks: Stillstände einer Störmeldung, die keine Störmeldung mehr
// ist, bleiben an der Anlage; die Verknüpfung wird gelöst und vermerkt.
func (m *mover) downtimeLinks(ctx context.Context) error {
	if m.s.kind != KindFault {
		return nil
	}
	msg := "Störmeldung „" + m.s.title + "“ wurde in " + Label(m.req.ToKind) + " umgestellt – der Stillstand bleibt an der Anlage"
	if err := m.exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		SELECT 'downtime', id, 'updated', 'fault_id', $4, '', $2, $3::uuid FROM downtimes WHERE fault_id = $1::uuid`, m.s.id, msg, m.req.ActorID, m.s.id); err != nil {
		return err
	}
	return m.exec(ctx, `UPDATE downtimes SET fault_id = NULL WHERE fault_id = $1::uuid`, m.s.id)
}

// levelLabels: Priorität bzw. Schwere für Vermerke.
var levelLabels = map[string]string{"low": "niedrig", "medium": "mittel", "high": "hoch", "critical": "kritisch"}

// userName: SQL für den Anzeigenamen eines Benutzers (col = Kennung).
func userName(col string) string {
	return `COALESCE((SELECT COALESCE(NULLIF(trim(first_name || ' ' || last_name), ''), username) FROM users WHERE id = ` + col + `), '')`
}

// carry: Angaben ohne Gegenstück in der Zielart als Vermerk; Zuständig und
// Verantwortlich ziehen mit, wo beide Arten die Spalten haben (Ticket,
// Störmeldung, Rüstzeit, Ordnung & Sauberkeit), sonst (Stillstand) Vermerk.
func (m *mover) carry(ctx context.Context) error {
	from, to := m.s.kind, m.req.ToKind
	add := func(label, v string) {
		if v = strings.TrimSpace(v); v != "" {
			m.notes = append(m.notes, label+": "+v)
		}
	}
	switch {
	case isRecord(from) && !isRecord(to):
		level, levelLabel := "priority", "Priorität"
		if from == KindFault {
			level, levelLabel = "severity", "Schwere"
		}
		var lvl, assigned, responsible, assignedName, responsibleName, group, cc, asset string
		var due *time.Time
		if err := m.tx.QueryRow(ctx, `SELECT o.`+level+`::text, o.due_date, COALESCE(o.assigned_to::text, ''), COALESCE(o.responsible_to::text, ''),
				COALESCE((SELECT string_agg(COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username), ', ' ORDER BY ra.position, ra.created_at, ra.user_id)
					FROM record_assignees ra JOIN users u ON u.id = ra.user_id WHERE ra.ref_type = $2 AND ra.ref_id = o.id), `+userName("o.assigned_to")+`),
				`+userName("o.responsible_to")+`,
				COALESCE((SELECT name FROM user_groups WHERE id = o.assigned_group_id), ''),
				COALESCE((SELECT trim(number || ' ' || name) FROM cost_centers WHERE id = o.cost_center_id), ''),
				COALESCE((SELECT name FROM it_assets WHERE id = o.it_asset_id), '')
			FROM `+from+`s o WHERE o.id = $1::uuid`, m.s.id, from).
			Scan(&lvl, &due, &assigned, &responsible, &assignedName, &responsibleName, &group, &cc, &asset); err != nil {
			return fmt.Errorf("umwandeln: angaben lesen: %w", err)
		}
		if l := levelLabels[lvl]; l != "" {
			add(levelLabel, l)
		}
		if due != nil {
			add("Termin", due.Local().Format("02.01.2006 15:04"))
		}
		if isSetup(to) {
			if err := m.exec(ctx, `UPDATE setup_times SET assigned_to = COALESCE($2::uuid, assigned_to), responsible_to = COALESCE($3::uuid, responsible_to)
				WHERE id = $1::uuid`, m.newID, nilIfEmpty(assigned), nilIfEmpty(responsible)); err != nil {
				return err
			}
			if err := assignees.Copy(ctx, m.tx, from, m.s.id, assignees.Setup, m.newID); err != nil { // auch die weiteren Zuständigen
				return err
			}
		} else {
			add("Zuständig", assignedName)
			add("Verantwortlich", responsibleName)
		}
		add("Gruppe", group)
		add("Kostenstelle", cc)
		add("IT-Gerät", asset)
	case isSetup(from) && isRecord(to):
		var button, assigned, responsible string
		var archived *time.Time
		if err := m.tx.QueryRow(ctx, `SELECT button_name, COALESCE(assigned_to::text, ''), COALESCE(responsible_to::text, ''), archived_at
			FROM setup_times WHERE id = $1::uuid`, m.s.id).Scan(&button, &assigned, &responsible, &archived); err != nil {
			return fmt.Errorf("umwandeln: angaben lesen: %w", err)
		}
		if err := m.exec(ctx, `UPDATE `+to+`s SET assigned_to = COALESCE($2::uuid, assigned_to), responsible_to = COALESCE($3::uuid, responsible_to)
			WHERE id = $1::uuid`, m.newID, nilIfEmpty(assigned), nilIfEmpty(responsible)); err != nil {
			return err
		}
		if err := assignees.Copy(ctx, m.tx, assignees.Setup, m.s.id, to, m.newID); err != nil {
			return err
		}
		add("Taste", button)
		if archived != nil && m.s.end == nil {
			add("Im Archiv seit", archived.Local().Format("02.01.2006 15:04"))
		}
	case isSetup(from) && to == KindDowntime:
		// Der Stillstand hat weder Zuständige noch eine Taste: als Vermerk.
		var button, assignedName, responsibleName string
		var archived *time.Time
		if err := m.tx.QueryRow(ctx, `SELECT s.button_name, COALESCE((SELECT string_agg(COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username), ', ' ORDER BY ra.position, ra.created_at, ra.user_id)
				FROM record_assignees ra JOIN users u ON u.id = ra.user_id WHERE ra.ref_type = 'setup' AND ra.ref_id = s.id), ''), `+userName("s.responsible_to")+`, s.archived_at
			FROM setup_times s WHERE s.id = $1::uuid`, m.s.id).Scan(&button, &assignedName, &responsibleName, &archived); err != nil {
			return fmt.Errorf("umwandeln: angaben lesen: %w", err)
		}
		add("Zuständig", assignedName)
		add("Verantwortlich", responsibleName)
		add("Taste", button)
		if archived != nil && m.s.end == nil {
			add("Im Archiv seit", archived.Local().Format("02.01.2006 15:04"))
		}
	case from == KindDowntime:
		// Ticket, Störmeldung, Rüstzeit und Ordnung & Sauberkeit kennen
		// „beendet von“ nicht: als Vermerk.
		var endedBy string
		var archived *time.Time
		if err := m.tx.QueryRow(ctx, `SELECT `+userName("d.ended_by")+`, d.archived_at FROM downtimes d WHERE d.id = $1::uuid`, m.s.id).
			Scan(&endedBy, &archived); err != nil {
			return fmt.Errorf("umwandeln: angaben lesen: %w", err)
		}
		add("Beendet von", endedBy)
		if archived != nil && m.s.end == nil {
			add("Im Archiv seit", archived.Local().Format("02.01.2006 15:04"))
		}
	}
	return nil
}

// addNotes: Hinweise (verlorene Felder, Analyse) als Kommentar bzw. Verlaufseintrag.
func (m *mover) addNotes(ctx context.Context) error {
	to := m.req.ToKind
	for _, n := range m.notes {
		var err error
		if isRecord(to) {
			err = m.exec(ctx, `INSERT INTO `+to+`_comments (`+to+`_id, user_id, text) VALUES ($1::uuid, $2::uuid, $3)`, m.newID, m.req.ActorID, n)
		} else {
			err = m.exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
				VALUES ($1, $2::uuid, 'comment', 'comment', '', $3, $3, $4::uuid)`, histRef(to), m.newID, n, m.req.ActorID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// movedEntry: Verlaufseintrag „Aus <Art> „<Titel>“ umgestellt“.
func (m *mover) movedEntry(ctx context.Context) error {
	msg := "Aus " + Label(m.s.kind) + " „" + m.s.title + "“ umgestellt"
	if !isRecord(m.s.kind) {
		var d []string
		if m.s.reason != "" {
			d = append(d, "Grund: "+m.s.reason)
		}
		if m.s.start != nil {
			d = append(d, "Beginn: "+m.s.start.Local().Format("02.01.2006 15:04"))
		}
		if m.s.end != nil {
			d = append(d, "Ende: "+m.s.end.Local().Format("02.01.2006 15:04"))
		}
		if len(d) > 0 {
			msg += " (" + strings.Join(d, ", ") + ")"
		}
	}
	return m.exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ($1, $2::uuid, 'moved', 'kind', $3, $4, $5, $6::uuid)`, histRef(m.req.ToKind), m.newID, m.s.kind, m.req.ToKind, msg, m.req.ActorID)
}

// syncTitle: verknüpfte Rüstzeiten und Stillstände lesen Titel und
// Beschreibung im Abgleich aus dem Verlauf (extsync noteParts) – den Stand
// der Umwandlung dort festhalten.
func (m *mover) syncTitle(ctx context.Context) error {
	if isRecord(m.req.ToKind) {
		return nil
	}
	linked, err := exists(ctx, m.tx, `SELECT 1 FROM sync_links WHERE ref_id = $1::uuid`, m.newID)
	if err != nil || !linked {
		return err
	}
	for k, v := range map[string]string{"title": strings.Join(strings.Fields(m.s.title), " "), "description": strings.TrimSpace(m.s.desc)} {
		if err := m.exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ($1, $2::uuid, 'sync', $3, '', $4, '', $5::uuid)`, histRef(m.req.ToKind), m.newID, k, v, m.req.ActorID); err != nil {
			return err
		}
	}
	return nil
}
