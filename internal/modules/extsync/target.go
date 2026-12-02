package extsync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Target ist das Ziel im PDH (Ticket oder Störmeldung). Alle Werte stehen in
// PDH-Textform (siehe Fields): Zeiten RFC 3339 in UTC auf Sekunden, Aufzählungen
// wie gespeichert. Akteur ist immer der übergebene Systembenutzer.
type Target interface {
	// Create legt den Datensatz über den Dienst an und schreibt als NÄCHSTEN
	// Schritt den Herkunftseintrag (action "sync_origin", Text origin). Danach
	// werden Status, Fälligkeit, Lösung und Ursache gesetzt, soweit vom Standard
	// abweichend. id ist gefüllt, sobald der Datensatz existiert – auch wenn ein
	// späterer Schritt scheitert (dann mit Fehler). opt steuert stilles Anlegen,
	// Anlagezeitpunkt und Archivieren (siehe CreateOptions).
	Create(ctx context.Context, values map[string]string, systemUser, origin string, opt CreateOptions) (id string, err error)
	// Read liefert die Katalogfelder; fehlt der Datensatz, kommt ErrNotFound.
	// Status "closed" wird als "resolved" gemeldet (siehe normalizeStatus).
	Read(ctx context.Context, id string) (map[string]string, error)
	// Apply übernimmt Werte (je geändertem Feld ein Verlaufseintrag "sync"; notes
	// ersetzt den Standardtext je Feld). Alles außer dem Abschließen läuft in einer
	// Transaktion mit pdh.sync_origin = '1' (kein Wartelisteneintrag).
	Apply(ctx context.Context, id string, values, notes map[string]string, systemUser string) error
	// Note schreibt einen Verlaufseintrag.
	Note(ctx context.Context, id, action, field, oldV, newV, message, systemUser string) error
	// AddImportedComment trägt einen Kommentar aus dem Fremdsystem ein (Entwurf
	// 3.7) und liefert dessen Kennung (leer, wenn der Eintrag keine liefert). Der
	// Verfasser steht im Text, weil ein fremder Verfasser kein PDH-Benutzer ist.
	// Der Eintrag läuft mit pdh.sync_origin = '1': der Auslöser stellt ihn NICHT
	// in die Warteliste, sonst ginge er als eigener Kommentar zurück.
	AddImportedComment(ctx context.Context, id, text, author string, at time.Time, systemUser string) (commentID string, err error)
	// FindOrigin sucht den Datensatz mit dem Herkunftseintrag "<profileID>|<foreignKey>|…".
	FindOrigin(ctx context.Context, profileID, foreignKey string) (id string, found bool, err error)
}

// Texte im Verlauf.
const (
	noteApplied   = "Aus dem Fremdsystem übernommen"
	noteFirstSync = "Wert aus dem Fremdsystem übernommen (erster Abgleich)"
	// resolvedText ist die Lösung, wenn das Fremdsystem erledigt meldet, aber keine Lösung liefert.
	resolvedText = "Im Fremdsystem erledigt"
	// noteResolvedText steht im Verlauf, wenn der Abgleich den Lösungstext beim Abschließen setzt.
	noteResolvedText = "Lösungstext beim Abschließen gesetzt (Fremdsystem meldet erledigt ohne Lösung)"
	// noteBackfillResolved steht im Verlauf, wenn eine rückwirkende Meldung gleich erledigt und archiviert wird.
	noteBackfillResolved = "Im Fremdsystem erledigt, rückwirkend übernommen"
	// noteClosedResolved: „Beendet am“ aus dem Fremdsystem hat den Vorgang erledigt.
	noteClosedResolved = "Im Fremdsystem beendet – erledigt mit dem Datum aus dem Fremdsystem, ohne Material- und Zeitbuchung"
	// noteReopened: „Beendet am“ ist im Fremdsystem wieder leer (Festlegung 9).
	noteReopened = "Im Fremdsystem wieder geöffnet"
	// noteClosedRejected leitet den Vermerk ein, wenn „Beendet am“ an Rüstzeit
	// oder Stillstand nicht übernommen wird (zählt nicht für syncedClosedAt).
	noteClosedRejected = "Beendet am nicht übernommen: "
	// noteClosedBeforeStart: das Ende aus dem Fremdsystem liegt nicht nach dem Beginn.
	noteClosedBeforeStart = noteClosedRejected + "liegt nicht nach dem Beginn"
)

// Aktionen im Verlauf.
const (
	actionSync   = "sync"
	actionOrigin = "sync_origin"
)

// normalizeStatus: Die PDH-Dienste schließen nur über "gelöst" ab (QuickResolve);
// "closed" setzt keine Oberfläche. Für den Abgleich gelten beide als "resolved".
func normalizeStatus(v string) string {
	if v == "closed" {
		return "resolved"
	}
	return v
}

func isFinalStatus(v string) bool { return v == "resolved" || v == "closed" }

// recordTarget ist die gemeinsame Umsetzung für tickets und faults. Tabellen-
// und Typnamen sind Festtexte aus den Konstruktoren.
type recordTarget struct {
	db            *pgxpool.Pool
	refType       string
	table         string // tickets | faults
	levelField    string // priority | severity
	levelType     string // ticket_priority | fault_severity
	statusType    string // ticket_status | fault_status
	defaultStatus string // open | detected
	dueOnCreate   bool   // Fälligkeit geht schon beim Anlegen mit
	// create legt den Datensatz in tx an; after erledigt nach dem Commit, was der
	// Dienst nach dem Anlegen tut (Ereignis, Deck-Abgleich).
	create       func(ctx context.Context, tx pgx.Tx, values map[string]string, user string) (id string, after func(), err error)
	quickResolve func(ctx context.Context, id, resolution, rootCause, user string) error
	// afterInsert ist nur für Tests: Fehler nach dem Einfügen, vor dem Commit.
	afterInsert func(id string) error
	// onAfter ist nur für Tests: meldet, dass die Folgeschritte des Anlegens liefen.
	onAfter func(id string)
}

// CreateOptions steuert das Anlegen (Spec 4.10). Ohne Optionen verhält sich
// Create wie bisher (Benachrichtigung, Folgeschritte, Abschließen über QuickResolve).
type CreateOptions struct {
	// Silent: Die Anlegetransaktion setzt pdh.sync_silent = '1' (SET LOCAL):
	// Einfügen, Anlagezeit, Status, Lösung, Archiv und Herkunft erzeugen keinen
	// Eintrag in record_change_queue. Gilt nur für diese Transaktion.
	Silent bool
	// CreatedAt setzt created_at (Störmeldungen auch detected_at) in der
	// Anlegetransaktion; nil = jetzt.
	CreatedAt *time.Time
	// Archive (nur mit abgeschlossenem Status): erledigt und archiviert in
	// DERSELBEN Transaktion (wie Resolve des Dienstes, ohne dessen eigene
	// Verbindung und ohne Ereignis); die Folgeschritte des Anlegens (Ereignis,
	// Aufgabenbrett) entfallen.
	Archive bool
}

// NewTicketTarget liefert das Ziel Ticket.
func NewTicketTarget(db *pgxpool.Pool, svc *tickets.Service) Target {
	return &recordTarget{
		db: db, refType: RefTicket, table: "tickets", levelField: "priority", levelType: "ticket_priority",
		statusType: "ticket_status", defaultStatus: "open", dueOnCreate: true,
		create: func(ctx context.Context, tx pgx.Tx, v map[string]string, user string) (string, func(), error) {
			if v["priority"] == "" {
				return "", nil, errors.New("Priorität fehlt")
			}
			in := &tickets.CreateInput{
				Title:        v["title"],
				Description:  v["description"],
				Priority:     tickets.Priority(v["priority"]),
				Tags:         []string{},
				Origin:       recorigin.Sync,
				ReporterName: v["reporter_name"],
			}
			if infra := strings.TrimSpace(v["infrastructure_id"]); infra != "" {
				in.InfrastructureID = &infra
			}
			if due, ok := parseTime(v["due_date"]); ok {
				in.DueDate = &due
			}
			in.AssignedGroupID, in.AssignedTo, in.ResponsibleTo = assignPtrs(v)
			// Erkannter Meldender: er wird der Ersteller (und bekommt die
			// Benachrichtigung), der Systembenutzer bleibt sonst Akteur.
			if ru := strings.TrimSpace(v["reporter_user"]); ru != "" {
				user = ru
			}
			t, err := svc.CreateInTx(ctx, tx, in, user)
			if err != nil {
				return "", nil, err
			}
			return t.ID, func() { svc.AfterCreate(t) }, nil
		},
		quickResolve: svc.QuickResolve,
	}
}

// NewFaultTarget liefert das Ziel Störmeldung.
func NewFaultTarget(db *pgxpool.Pool, svc *faults.Service) Target {
	return &recordTarget{
		db: db, refType: RefFault, table: "faults", levelField: "severity", levelType: "fault_severity",
		statusType: "fault_status", defaultStatus: "detected",
		create: func(ctx context.Context, tx pgx.Tx, v map[string]string, user string) (string, func(), error) {
			if v["severity"] == "" {
				return "", nil, errors.New("Schweregrad fehlt")
			}
			if ru := strings.TrimSpace(v["reporter_user"]); ru != "" {
				user = ru // erkannter Meldender wird der Ersteller
			}
			in := &faults.CreateFaultInput{
				Title:        v["title"],
				Description:  v["description"],
				Symptoms:     []string{},
				Severity:     faults.Severity(v["severity"]),
				Origin:       recorigin.Sync,
				ReporterName: v["reporter_name"],
			}
			if infra := strings.TrimSpace(v["infrastructure_id"]); infra != "" {
				in.InfrastructureID = &infra
			}
			in.AssignedGroupID, in.AssignedTo, in.ResponsibleTo = assignPtrs(v)
			f, err := svc.CreateInTx(ctx, tx, in, user)
			if err != nil {
				return "", nil, err
			}
			return f.ID, func() { svc.AfterCreate(f) }, nil
		},
		quickResolve: svc.QuickResolve,
	}
}

func (t *recordTarget) Create(ctx context.Context, values map[string]string, systemUser, origin string, opt CreateOptions) (string, error) {
	if opt.Archive && !isFinalStatus(normalizeStatus(strings.TrimSpace(values["status"]))) && strings.TrimSpace(values["closed_at"]) == "" {
		return "", errors.New("anlegen: archivieren nur mit abgeschlossenem Status")
	}
	// Datensatz, Herkunftseintrag und Nacharbeit in EINER Transaktion: entweder
	// gibt es danach beides (FindOrigin findet ihn) oder nichts.
	tx, err := t.db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`); err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	if opt.Silent || IsSilent(ctx) {
		// Nur diese Transaktion: SET LOCAL endet mit Commit oder Rollback.
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`); err != nil {
			return "", fmt.Errorf("anlegen: %w", err)
		}
	}
	// Zuständigkeit vor dem Einfügen (Festlegung 10): Zuordnungsliste, dann
	// Kategorie. So gewinnt sie gegen den Anlagenverantwortlichen, und der
	// Auslöser an record_categories findet die Felder gefüllt.
	var asg assignment
	if strings.TrimSpace(values["category_id"]) != "" || values[valAssignGroup] != "" || values[valAssignUser] != "" ||
		values[valAssignResponsible] != "" {
		if asg, err = resolveAssign(ctx, tx, values["category_id"], values[valAssignGroup], values[valAssignUser], values[valAssignResponsible]); err != nil {
			return "", fmt.Errorf("anlegen: %w", err)
		}
	}
	values = withAssign(values, asg)
	id, after, err := t.create(ctx, tx, values, systemUser)
	if err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	if t.afterInsert != nil {
		if err := t.afterInsert(id); err != nil {
			return "", fmt.Errorf("anlegen: %w", err)
		}
	}
	if opt.CreatedAt != nil {
		set := "created_at = $2"
		if t.refType == RefFault {
			set += ", detected_at = $2" // Störmeldung: erkannt = angelegt (wie insertFault)
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET `+set+` WHERE id = $1`, id, *opt.CreatedAt); err != nil {
			return "", fmt.Errorf("anlegen (Anlagezeit): %w", err)
		}
	}
	if err := t.note(ctx, tx, id, actionOrigin, "", "", "", origin, systemUser); err != nil {
		return "", err
	}
	if !asg.empty() {
		if err := t.note(ctx, tx, id, actionAssign, "category", "", "", asg.message(), systemUser); err != nil {
			return "", err
		}
	}
	// Externer Meldender: im Verlauf sichtbar machen (der Datensatz trägt ihn).
	if name := strings.TrimSpace(values["reporter_name"]); name != "" {
		if err := t.note(ctx, tx, id, actionSync, "reporter_name", "", name, "Gemeldet von "+name, systemUser); err != nil {
			return "", err
		}
	}
	// Was der Dienst beim Anlegen nicht setzt, ohne eigene Verlaufseinträge.
	rest := map[string]string{}
	for _, k := range []string{"resolution", "root_cause", "category_id", "downtime_reason_id", "downtime_start", "downtime_end", "closed_at"} {
		if v := values[k]; v != "" {
			rest[k] = v
		}
	}
	if v := values["due_date"]; v != "" && !t.dueOnCreate {
		rest["due_date"] = v
	}
	if v := normalizeStatus(values["status"]); v != "" && v != t.defaultStatus {
		rest["status"] = v
	}
	res, err := t.applyTx(ctx, tx, id, rest, nil, systemUser, false)
	if err != nil {
		return "", err
	}
	// „Beendet am“ hat schon mit dem Datum aus dem Fremdsystem abgeschlossen.
	if opt.Archive && !res.closed {
		if err := t.archiveTx(ctx, tx, id, res.cur, opt.CreatedAt, systemUser, noteBackfillResolved); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	if opt.Archive {
		return id, nil // erledigt und archiviert: keine Folgeschritte des Anlegens
	}
	after() // Ereignis und Deck-Abgleich wie bei Service.Create
	if t.onAfter != nil {
		t.onAfter(id)
	}
	// Abschließen braucht den Dienst (eigene Verbindung): erst nach dem Commit.
	if err := t.finishResolve(ctx, id, res, nil, systemUser, false); err != nil {
		return id, err
	}
	return id, nil
}

func (t *recordTarget) selectSQL(lock bool) string {
	// Stillstandsgrund gibt es nur an der Störung (Migration 229).
	reason := `''::text, NULL::timestamptz, NULL::timestamptz`
	join := ""
	if t.refType == RefFault {
		// Stillstand Beginn/Ende aus der Stillstandserfassung (0.82.81, Migration 235).
		// Gibt es einen Stillstand zur Störmeldung (auch archiviert), gelten seine
		// Zeiten – auch ein am Terminal gesetztes Ende; Archivieren ändert also
		// nichts an dem, was der Abgleich liest. Ohne Stillstand die gewünschten
		// Zeiten aus dem Fremdsystem, die noch nicht erfasst werden konnten.
		reason = `COALESCE(downtime_reason_id::text, ''),
			CASE WHEN dt.found THEN dt.s ELSE sync_downtime_start END,
			CASE WHEN dt.found THEN dt.e ELSE sync_downtime_end END`
		join = ` LEFT JOIN LATERAL (SELECT true AS found, d.started_at AS s, d.ended_at AS e FROM downtimes d
				WHERE d.fault_id = faults.id ORDER BY d.archived_at NULLS FIRST LIMIT 1) dt ON true`
	}
	// „Beendet am“ ist die Lösungszeit, solange der Vorgang erledigt ist.
	reason += `, CASE WHEN ` + t.table + `.status::text IN ('resolved', 'closed') THEN ` + t.table + `.resolved_at END`
	// Die Kategorie hängt in record_categories (Modul = refType), nicht als Spalte.
	q := `SELECT title, COALESCE(description, ''), ` + t.levelField + `::text, status::text, due_date,
		COALESCE(resolution, ''), COALESCE(root_cause, ''), COALESCE(reporter_name, ''),
		COALESCE(infrastructure_id::text, ''),
		COALESCE((SELECT rc.category_id::text FROM record_categories rc
			WHERE rc.module = '` + t.refType + `' AND rc.record_id = ` + t.table + `.id
			ORDER BY rc.category_id LIMIT 1), ''),
		` + reason + ` FROM ` + t.table + join + ` WHERE ` + t.table + `.id = $1`
	if lock {
		// Nur die Zeile des Vorgangs sperren (nicht die verbundene Stillstandszeile).
		q += ` FOR UPDATE OF ` + t.table
	}
	return q
}

func (t *recordTarget) scan(row pgx.Row) (map[string]string, error) {
	var title, desc, level, status, resolution, rootCause, reporter string
	var infra, category, reason string
	var due, dtStart, dtEnd, closed *time.Time
	if err := row.Scan(&title, &desc, &level, &status, &due, &resolution, &rootCause, &reporter,
		&infra, &category, &reason, &dtStart, &dtEnd, &closed); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	v := map[string]string{
		"title": title, "description": desc, t.levelField: level, "status": normalizeStatus(status),
		"due_date": "", "resolution": resolution, "root_cause": rootCause, "reporter_name": reporter,
		"infrastructure_id": infra, "category_id": category, "downtime_reason_id": reason, "closed_at": "",
	}
	if closed != nil {
		v["closed_at"] = canonTime(*closed)
	}
	if due != nil {
		v["due_date"] = canonTime(*due)
	}
	if t.refType == RefFault {
		v["downtime_start"], v["downtime_end"] = "", ""
		if dtStart != nil {
			v["downtime_start"] = canonTime(*dtStart)
		}
		if dtEnd != nil {
			v["downtime_end"] = canonTime(*dtEnd)
		}
	}
	return v, nil
}

func (t *recordTarget) Read(ctx context.Context, id string) (map[string]string, error) {
	v, err := t.scan(t.db.QueryRow(ctx, t.selectSQL(false), id))
	if err != nil {
		return nil, fmt.Errorf("abgleich: %s lesen: %w", t.refType, err)
	}
	return v, nil
}

func (t *recordTarget) Apply(ctx context.Context, id string, values, notes map[string]string, systemUser string) error {
	return t.apply(ctx, id, values, notes, systemUser, true)
}

// apply setzt die Felder. Abschließen (resolved) läuft nach der Transaktion über
// QuickResolve, weil nur der Dienst Lösung, Archiv und Ereignis richtig setzt.
func (t *recordTarget) apply(ctx context.Context, id string, values, notes map[string]string, user string, history bool) error {
	tx, err := t.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", t.refType, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`); err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", t.refType, err)
	}
	if IsSilent(ctx) {
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`); err != nil {
			return fmt.Errorf("abgleich: %s ändern: %w", t.refType, err)
		}
	}
	res, err := t.applyTx(ctx, tx, id, values, notes, user, history)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", t.refType, err)
	}
	return t.finishResolve(ctx, id, res, notes, user, history)
}

// applyResult: Stand nach applyTx und ob noch abgeschlossen werden muss.
// closed: „Beendet am“ hat in applyTx abgeschlossen (finishResolve entfällt).
type applyResult struct {
	cur     map[string]string
	resolve bool
	closed  bool
}

func noteFor(notes map[string]string, k string) string {
	if m := notes[k]; m != "" {
		return m
	}
	return noteApplied
}

// applyTx setzt die Felder in tx (pdh.sync_origin muss gesetzt sein). Abschließen
// steht danach in applyResult.resolve und läuft über finishResolve.
func (t *recordTarget) applyTx(ctx context.Context, tx pgx.Tx, id string, values, notes map[string]string, user string, history bool) (applyResult, error) {
	cur, err := t.scan(tx.QueryRow(ctx, t.selectSQL(true), id))
	if err != nil {
		return applyResult{}, fmt.Errorf("abgleich: %s ändern: %w", t.refType, err)
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	resolve := false
	// „Beendet am“ läuft nach den übrigen Feldern (Lösung, Ursache, Status).
	closeVal, hasClose := values["closed_at"]
	closeVal = strings.TrimSpace(closeVal)
	// downtime: Stillstand Beginn/Ende, Anlage oder Grund geändert – die
	// Stillstandszeile der Störmeldung wird danach nachgeführt (Entwurf 3.5).
	downtime := false
	for _, k := range keys {
		if k == "closed_at" {
			continue
		}
		nv := strings.TrimSpace(values[k])
		if k == "status" {
			nv = normalizeStatus(nv)
		}
		ov := cur[k]
		if nv == ov {
			continue
		}
		var set string
		var arg any = nv
		switch k {
		case "title":
			if nv == "" {
				continue // Pflichtfeld: wird nie geleert
			}
			set = "title = $2"
		case "description":
			set = "description = $2"
		case t.levelField:
			if nv == "" {
				continue // Pflichtfeld in der Tabelle
			}
			set = t.levelField + " = $2::" + t.levelType
		case "due_date":
			set = "due_date = $2"
			if nv == "" {
				arg = nil
			} else {
				tm, ok := parseTime(nv)
				if !ok {
					return applyResult{}, fmt.Errorf("Wert ‚%s‘ für Feld ‚Fällig am‘ ist kein gültiges Datum", nv)
				}
				arg = tm
			}
		case "resolution", "root_cause":
			set = k + " = NULLIF($2, '')"
		case "reporter_name":
			set = "reporter_name = NULLIF($2, '')"
		case "infrastructure_id", "downtime_reason_id":
			set = k + " = NULLIF($2, '')::uuid"
			if nv == "" {
				arg = nil
			}
			downtime = true
		case "downtime_start", "downtime_end":
			if t.refType != RefFault {
				continue
			}
			if nv != "" {
				if _, ok := parseTime(nv); !ok {
					return applyResult{}, fmt.Errorf("Wert ‚%s‘ für Feld ‚%s‘ ist kein gültiger Zeitpunkt", nv, downtimeFieldLabel(k))
				}
			}
			// Der gewünschte Zeitpunkt steht an der Störmeldung (Migration 235);
			// der Eintrag in downtimes folgt in syncDowntimeTx. So bleibt er
			// erhalten, auch wenn der Stillstand gerade nicht erfasst werden kann,
			// und wird beim nächsten Abgleich der Zeile nachgeholt.
			set = "sync_" + k + " = $2"
			if nv == "" {
				arg = nil
			} else {
				tm, _ := parseTime(nv)
				arg = tm
			}
			downtime = true
		case "category_id":
			// Kategorie hängt in record_categories: ersetzen statt Spalte setzen.
			if err := t.setCategoryTx(ctx, tx, id, nv, user); err != nil {
				return applyResult{}, err
			}
			if history {
				if err := t.note(ctx, tx, id, actionSync, k, ov, nv, noteFor(notes, k), user); err != nil {
					return applyResult{}, err
				}
			}
			cur[k] = nv
			continue
		case "status":
			if nv == "" {
				continue
			}
			if isFinalStatus(nv) {
				if !isFinalStatus(ov) {
					resolve = true
				}
				continue
			}
			if closeVal != "" && isFinalStatus(ov) {
				continue // „Beendet am“ ist gesetzt: der erledigte Vorgang bleibt erledigt
			}
			// Wiedereröffnen: pdh_reopen_unarchive leert Archiv- und Lösungszeit.
			set = "status = $2::" + t.statusType
		default:
			return applyResult{}, fmt.Errorf("Feld ‚%s‘ ist unbekannt", k)
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET `+set+`, updated_at = now() WHERE id = $1`, id, arg); err != nil {
			return applyResult{}, fmt.Errorf("abgleich: %s ändern (%s): %w", t.refType, k, err)
		}
		if history {
			if err := t.note(ctx, tx, id, actionSync, k, ov, nv, noteFor(notes, k), user); err != nil {
				return applyResult{}, err
			}
		}
		cur[k] = nv
	}
	// Bei jedem Abgleich einer Störmeldung mit Stillstand: nachführen bzw. einen
	// bisher nicht erfassten Stillstand nachholen.
	if t.refType == RefFault && (downtime || cur["downtime_start"] != "") {
		if err := t.syncDowntimeTx(ctx, tx, id, cur, user); err != nil {
			return applyResult{}, err
		}
	}
	closed := false
	if hasClose {
		var err error
		if closed, err = t.closedAtTx(ctx, tx, id, cur, closeVal, values, notes, user, history); err != nil {
			return applyResult{}, err
		}
	}
	if closed {
		resolve = false // schon erledigt, mit dem Datum aus dem Fremdsystem
	}
	if resolve && IsSilent(ctx) {
		// Still (rückwirkend anwenden): in derselben Transaktion erledigen wie
		// archiveTx – ohne QuickResolve (eigene Verbindung, Ereignis, Hinweise).
		if strings.TrimSpace(cur["resolution"]) == "" {
			cur["resolution"] = resolvedText
		}
		if err := t.archiveTx(ctx, tx, id, cur, nil, user, noteFor(notes, "status")); err != nil {
			return applyResult{}, err
		}
		cur["status"] = "resolved"
		resolve, closed = false, true
	}
	return applyResult{cur: cur, resolve: resolve, closed: closed}, nil
}

// closedAtTx übernimmt „Beendet am“ (nv, leer = geleert) in tx und liefert, ob
// der Vorgang dabei erledigt wurde.
//
//   - Gesetzt, Vorgang offen: erledigt und archiviert über archiveTx mit dem
//     Datum als Lösungszeit – keine Pflichtprüfung (auch nicht die Ursachen-
//     Pflicht der Alarm-Tickets), keine Materialbuchung (no_parts_needed),
//     keine Zeitbuchung; reservierte Teile gibt Auslöser 091 frei. Fehlt die
//     Lösung, gilt resolvedText.
//   - Gesetzt, Vorgang erledigt: nur die Lösungszeit.
//   - Geleert (Festlegung 9): wieder geöffnet auf den Status vor dem Abschluss
//     (prevOpenStatus) – nur, wenn kein zugeordneter Status in values
//     „erledigt“ sagt und die Lösungszeit aus dem Abgleich kam (letzter
//     Verlaufseintrag closed_at); ein im PDH abgeschlossener Vorgang bleibt
//     erledigt. Auslöser 108 leert Archiv- und Lösungszeit.
//
// Jede Übernahme steht im Verlauf (Feld closed_at, auch beim Anlegen): daran
// erkennt ein späteres Leeren, dass das Datum aus dem Abgleich kam.
func (t *recordTarget) closedAtTx(ctx context.Context, tx pgx.Tx, id string, cur map[string]string, nv string, values, notes map[string]string, user string, history bool) (bool, error) {
	ov := cur["closed_at"]
	if nv == "" {
		if ov == "" || !isFinalStatus(cur["status"]) || isFinalStatus(normalizeStatus(strings.TrimSpace(values["status"]))) {
			return false, nil
		}
		last, err := syncedClosedAt(ctx, tx, t.refType, id)
		if err != nil {
			return false, fmt.Errorf("abgleich: %s ändern (closed_at): %w", t.refType, err)
		}
		if last != ov {
			return false, nil // nicht aus dem Abgleich abgeschlossen: bleibt erledigt
		}
		prev, err := t.prevOpenStatus(ctx, tx, id)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET status = $2::`+t.statusType+`, updated_at = now() WHERE id = $1`, id, prev); err != nil {
			return false, fmt.Errorf("abgleich: %s wieder öffnen: %w", t.refType, err)
		}
		if err := t.note(ctx, tx, id, actionSync, "status", cur["status"], prev, noteReopened, user); err != nil {
			return false, err
		}
		if err := t.note(ctx, tx, id, actionSync, "closed_at", ov, "", noteFor(notes, "closed_at"), user); err != nil {
			return false, err
		}
		cur["status"], cur["closed_at"] = prev, ""
		return false, nil
	}
	tm, ok := parseTime(nv)
	if !ok {
		return false, fmt.Errorf("Wert ‚%s‘ für Feld ‚Beendet am‘ ist kein gültiger Zeitpunkt", nv)
	}
	tm = tm.Truncate(time.Microsecond)
	nv = canonTime(tm)
	if isFinalStatus(cur["status"]) {
		if nv == ov {
			return false, nil
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET resolved_at = $2, updated_at = now() WHERE id = $1`, id, tm); err != nil {
			return false, fmt.Errorf("abgleich: %s ändern (closed_at): %w", t.refType, err)
		}
		if err := t.note(ctx, tx, id, actionSync, "closed_at", ov, nv, noteFor(notes, "closed_at"), user); err != nil {
			return false, err
		}
		cur["closed_at"] = nv
		return false, nil
	}
	if strings.TrimSpace(cur["resolution"]) == "" {
		// Den Text legt sonst planApply/planCreate fest; hier nur der Rückfall.
		cur["resolution"] = resolvedText
		if history {
			if err := t.note(ctx, tx, id, actionSync, "resolution", "", resolvedText, noteResolvedText, user); err != nil {
				return false, err
			}
		}
	}
	if err := t.archiveTx(ctx, tx, id, cur, &tm, user, noteClosedResolved); err != nil {
		return false, err
	}
	if err := t.note(ctx, tx, id, actionSync, "closed_at", ov, nv, noteFor(notes, "closed_at"), user); err != nil {
		return false, err
	}
	cur["status"], cur["closed_at"] = "resolved", nv
	return true, nil
}

// prevOpenStatus: Status vor dem letzten Abschluss (Festlegung 9) – der alte
// Wert des Verlaufseintrags, der auf erledigt wechselte, sonst der letzte
// offene Status davor, sonst der Grundstatus. Nur gültige offene Werte zählen.
func (t *recordTarget) prevOpenStatus(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	var fromClose, before string
	err := tx.QueryRow(ctx, `WITH c AS (
			SELECT old_value, created_at, id FROM record_history
			 WHERE ref_type = $1 AND ref_id = $2::uuid AND field_name = 'status' AND new_value IN ('resolved', 'closed')
			 ORDER BY created_at DESC, id DESC LIMIT 1)
		SELECT COALESCE((SELECT old_value FROM c), ''),
			COALESCE((SELECT h.new_value FROM record_history h, c
				WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND h.field_name = 'status'
				  AND h.new_value NOT IN ('resolved', 'closed') AND (h.created_at, h.id) < (c.created_at, c.id)
				ORDER BY h.created_at DESC, h.id DESC LIMIT 1), '')`, t.refType, id).Scan(&fromClose, &before)
	if err != nil {
		return "", fmt.Errorf("abgleich: %s wieder öffnen: %w", t.refType, err)
	}
	valid := ticketStatusValues
	if t.refType == RefFault {
		valid = faultStatusValues
	}
	for _, v := range []string{strings.TrimSpace(fromClose), strings.TrimSpace(before)} {
		if v != "" && !isFinalStatus(v) && containsStr(valid, v) {
			return v, nil
		}
	}
	return t.defaultStatus, nil
}

func downtimeFieldLabel(k string) string {
	if k == "downtime_end" {
		return "Stillstand Ende"
	}
	return "Stillstand Beginn"
}

// Texte am Verlauf der Störmeldung, wenn der Stillstand nicht erfasst werden kann.
const (
	noteDowntimeNoAsset = "Stillstand nicht erfasst: der Störmeldung ist keine Anlage zugeordnet"
	noteDowntimeRunning = "Stillstand nicht erfasst: an der Anlage läuft bereits ein Stillstand"
	noteDowntimeEnd     = "Stillstand-Ende liegt nicht nach dem Beginn und wurde nicht übernommen"
	noteDowntimeFailed  = "Stillstand nicht erfasst: "
)

// syncDowntimeTx führt den Stillstand der Störmeldung in der Stillstandserfassung
// (downtimes, je Störmeldung eine Zeile über fault_id) nach dem Stand cur:
// Anlage, Grund (mit Namen aus dem Katalog), Beginn und Ende.
//
//   - Ohne Beginn geschieht nichts; eine vorhandene Zeile bleibt (das PDH
//     löscht keine erfassten Stillstände). Ohne Anlage ebenso, mit Vermerk.
//   - Ein archivierter Stillstand der Störmeldung wird weder geändert noch neu
//     angelegt (archiviert hat ihn jemand bewusst).
//   - Ein gesetztes Ende (z. B. am Terminal beendet) wird nie geleert, und ein
//     Beginn hinter einem vorhandenen Ende ohne neues Ende verschiebt den Beginn
//     nicht – sonst öffnete der Lauf den Stillstand wieder.
//   - Scheitert das Schreiben (laufender Stillstand an der Anlage, Prüfregel,
//     Verweis), nimmt ein Sicherungspunkt nur diesen Schritt zurück; der Verlauf
//     nennt den Grund, die Störmeldung selbst wird abgeglichen. Beim nächsten
//     Abgleich der Zeile wird der Stillstand nachgeholt.
func (t *recordTarget) syncDowntimeTx(ctx context.Context, tx pgx.Tx, id string, cur map[string]string, user string) error {
	// Soll sind immer die zuletzt aus dem Fremdsystem übernommenen Zeiten an der
	// Störmeldung – nicht die gelesenen der Stillstandszeile. Sonst schriebe ein
	// späterer Lauf nach einem gescheiterten Schritt die alten Zeiten zurück.
	var want, wantEnd *time.Time
	if err := tx.QueryRow(ctx, `SELECT sync_downtime_start, sync_downtime_end FROM faults WHERE id = $1::uuid`,
		id).Scan(&want, &wantEnd); err != nil {
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	if want == nil {
		return nil
	}
	// PostgreSQL speichert Mikrosekunden: vorher kürzen, damit „Ende nach
	// Beginn“ hier und in der Prüfregel dasselbe heißt.
	start := want.Truncate(time.Microsecond)
	startText, endText := canonTime(*want), ""
	if wantEnd != nil {
		endText = canonTime(*wantEnd)
	}
	var archived bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM downtimes WHERE fault_id = $1::uuid AND archived_at IS NOT NULL)`,
		id).Scan(&archived); err != nil {
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	if archived {
		return nil
	}
	infra := strings.TrimSpace(cur["infrastructure_id"])
	if infra == "" {
		return t.note(ctx, tx, id, actionSync, "downtime_start", "", startText, noteDowntimeNoAsset, user)
	}
	var end any
	if wantEnd != nil {
		if e := wantEnd.Truncate(time.Microsecond); e.After(start) {
			end = e
		} else if err := t.note(ctx, tx, id, actionSync, "downtime_end", "", endText, noteDowntimeEnd, user); err != nil {
			return err
		}
	}
	reason := strings.TrimSpace(cur["downtime_reason_id"])
	if _, err := tx.Exec(ctx, `SAVEPOINT pdh_downtime`); err != nil {
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	// Grund mit Namen aus dem Katalog (reason_name bleibt lesbar, auch wenn der
	// Grund später gelöscht wird).
	const upd = `UPDATE downtimes SET infrastructure_id = $2::uuid, reason_id = NULLIF($3, '')::uuid,
			reason_name = COALESCE((SELECT left(name, 80) FROM downtime_reasons WHERE id = NULLIF($3, '')::uuid), ''),
			started_at = CASE WHEN $5::timestamptz IS NULL AND ended_at IS NOT NULL AND ended_at <= $4 THEN started_at ELSE $4 END,
			ended_at = COALESCE($5::timestamptz, ended_at)
		WHERE fault_id = $1::uuid AND archived_at IS NULL`
	tag, err := tx.Exec(ctx, upd, id, infra, reason, start, end)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = tx.Exec(ctx, `INSERT INTO downtimes (infrastructure_id, reason_id, reason_name, started_at, ended_at,
				origin, created_by, fault_id)
			VALUES ($2::uuid, NULLIF($3, '')::uuid,
				COALESCE((SELECT left(name, 80) FROM downtime_reasons WHERE id = NULLIF($3, '')::uuid), ''),
				$4, $5, 'sync', NULLIF($6, '')::uuid, $1::uuid)`, id, infra, reason, start, end, user)
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		// Nur dieser Schritt wird zurückgenommen; der Sicherungspunkt wird danach freigegeben.
		if _, rerr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT pdh_downtime`); rerr != nil {
			return fmt.Errorf("abgleich: stillstand: %w", rerr)
		}
		if _, rerr := tx.Exec(ctx, `RELEASE SAVEPOINT pdh_downtime`); rerr != nil {
			return fmt.Errorf("abgleich: stillstand: %w", rerr)
		}
		msg := noteDowntimeFailed + pe.Message
		if pe.Code == "23505" && pe.ConstraintName == "uq_downtimes_running" {
			msg = noteDowntimeRunning
		}
		return t.note(ctx, tx, id, actionSync, "downtime_start", "", startText, msg, user)
	}
	if err != nil {
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT pdh_downtime`); err != nil {
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	return nil
}

// setCategoryTx setzt die Kategorie des Datensatzes: record_categories trägt je
// Modul (ticket/fault) genau die Kategorien, die Oberfläche und Auswertung lesen.
// Eine vorhandene Zuordnung wird ersetzt (das Fremdsystem liefert eine), leere
// Kennung entfernt sie.
func (t *recordTarget) setCategoryTx(ctx context.Context, tx pgx.Tx, id, categoryID, user string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM record_categories WHERE module = $1 AND record_id = $2::uuid`,
		t.refType, id); err != nil {
		return fmt.Errorf("abgleich: %s ändern (category_id): %w", t.refType, err)
	}
	if categoryID == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id, created_by)
		VALUES ($1, $2::uuid, $3::uuid, $4) ON CONFLICT DO NOTHING`,
		t.refType, id, categoryID, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: %s ändern (category_id): %w", t.refType, err)
	}
	return nil
}

// finishResolve schließt nach dem Commit über QuickResolve ab (eigene
// Verbindung des Dienstes: hier feuert der Wartelisten-Auslöser, sobald die
// Verknüpfung angebunden ist).
func (t *recordTarget) finishResolve(ctx context.Context, id string, res applyResult, notes map[string]string, user string, history bool) error {
	if !res.resolve {
		return nil
	}
	// QuickResolve überschreibt Lösung und Ursache: die aktuellen Werte mitgeben.
	// Das Ziel erfindet keine Werte: die Lösung legt der Aufrufer fest (R22).
	resolution := res.cur["resolution"]
	if strings.TrimSpace(resolution) == "" {
		return fmt.Errorf("abgleich: %s abschließen: Lösung fehlt", t.refType)
	}
	if err := t.quickResolve(ctx, id, resolution, res.cur["root_cause"], user); err != nil {
		return fmt.Errorf("abgleich: %s abschließen: %w", t.refType, err)
	}
	if history {
		if err := t.Note(ctx, id, actionSync, "status", res.cur["status"], "resolved", noteFor(notes, "status"), user); err != nil {
			return err
		}
	}
	return nil
}

// archiveTx erledigt und archiviert den Datensatz in tx. Der Zeilenstand
// entspricht Repository.Resolve der Dienste (tickets/resolve.go,
// faults/repository.go) mit no_parts_needed = true wie QuickResolve: Status
// resolved, Lösung und Ursache wie übergeben, resolved_at, archived_at
// (COALESCE wie dort), archived_by, updated_at. Abweichend: resolved_at ist der
// Anlagezeitpunkt aus dem Fremdsystem (sonst jetzt), damit Auswertungen keine
// Bearbeitungszeit vom Anlegen bis heute zählen; der Verlaufseintrag ist "sync"
// statt "resolved" (Text message, z. B. noteBackfillResolved).
func (t *recordTarget) archiveTx(ctx context.Context, tx pgx.Tx, id string, cur map[string]string, resolvedAt *time.Time, user, message string) error {
	resolution := cur["resolution"]
	if strings.TrimSpace(resolution) == "" {
		return fmt.Errorf("abgleich: %s archivieren: Lösung fehlt", t.refType)
	}
	var at any
	if resolvedAt != nil {
		at = *resolvedAt
	}
	if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET status = 'resolved', resolution = $2, root_cause = $3,
		no_parts_needed = true, resolved_at = COALESCE($4::timestamptz, NOW()), archived_at = COALESCE(archived_at, NOW()),
		archived_by = $5, updated_at = NOW() WHERE id = $1`, id, resolution, cur["root_cause"], at, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: %s archivieren: %w", t.refType, err)
	}
	return t.note(ctx, tx, id, actionSync, "status", cur["status"], "resolved", message, user)
}

func (t *recordTarget) note(ctx context.Context, tx pgx.Tx, id, action, field, oldV, newV, message, user string) error {
	if _, err := tx.Exec(ctx, noteSQL, t.refType, id, action, nilIfEmpty(field), oldV, newV, message, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return nil
}

const noteSQL = `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`

func (t *recordTarget) Note(ctx context.Context, id, action, field, oldV, newV, message, systemUser string) error {
	if _, err := t.db.Exec(ctx, noteSQL, t.refType, id, action, nilIfEmpty(field), oldV, newV, message, nilIfEmpty(systemUser)); err != nil {
		return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return nil
}

// AddImportedComment trägt einen Kommentar aus dem Fremdsystem ein. Ticket und
// Störmeldung haben je eine eigene Tabelle (Migration 231 ergänzt die der
// Störmeldung); beide führen user_id als Pflichtfeld, deshalb ist der
// Systembenutzer der Verfasser und der fremde Name steht im Text.
func (t *recordTarget) AddImportedComment(ctx context.Context, id, text, author string, at time.Time, systemUser string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	if systemUser == "" {
		return "", errors.New("abgleich: Kommentar ohne Benutzer")
	}
	table, fk, ref := "ticket_comments", "ticket_id", RefTicket
	if t.refType == RefFault {
		table, fk, ref = "fault_comments", "fault_id", RefFault
	}
	body := text
	if a := strings.TrimSpace(author); a != "" {
		body = a + ": " + text
	}
	tx, err := t.db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	if IsSilent(ctx) {
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`); err != nil {
			return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
		}
	}
	var cid string
	if err := tx.QueryRow(ctx, `INSERT INTO `+table+` (`+fk+`, user_id, text, created_at)
		VALUES ($1::uuid, $2::uuid, $3, COALESCE($4::timestamptz, now())) RETURNING id::text`,
		id, systemUser, body, atOrNil(at)).Scan(&cid); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	// Der Kommentar steht im Verlauf des Datensatzes – sichtbar, woher er kommt.
	if _, err := tx.Exec(ctx, noteSQL, ref, id, actionSync, "comment", "", text,
		"Kommentar aus dem Fremdsystem übernommen", systemUser); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	return cid, nil
}

// atOrNil: nil statt des Nullzeitpunkts, damit COALESCE den aktuellen Zeitpunkt setzt.
func atOrNil(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return at
}

// FindOrigin sucht über den Herkunftseintrag; der Datensatz muss noch existieren.
func (t *recordTarget) FindOrigin(ctx context.Context, profileID, foreignKey string) (string, bool, error) {
	prefix := profileID + "|" + foreignKey + "|"
	var id string
	err := t.db.QueryRow(ctx, `SELECT h.ref_id::text FROM record_history h
		JOIN `+t.table+` r ON r.id = h.ref_id
		WHERE h.ref_type = $1 AND h.action = $2 AND left(h.message, length($3)) = $3
		ORDER BY h.created_at, h.id LIMIT 1`, t.refType, actionOrigin, prefix).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("abgleich: herkunft suchen: %w", err)
	}
	return id, true, nil
}
