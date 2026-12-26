package extsync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"pdh/internal/core/nokctx"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
	"pdh/pkg/database"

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
	// AddImported trägt einen Kommentar aus dem Fremdsystem ein (Entwurf 3.7 und
	// Abschnitt 7): target ist comment, action oder cause (siehe
	// EffectiveCommentTarget – Arten ohne Maßnahmen und Ursache nehmen alles als
	// Verlaufseintrag). Geliefert wird die Kennung des Eintrags (leer bei einer
	// Ursache). Die Ursache wird aus den Zeilen von sync_comment_imports
	// zusammengesetzt; die Zeile des Kommentars muss also schon vorgemerkt sein.
	// Alles läuft mit pdh.sync_origin = '1': der Auslöser stellt nichts in die
	// Warteliste, sonst ginge es als eigener Kommentar zurück.
	AddImported(ctx context.Context, id string, c ImportedComment, target, systemUser string) (entryID string, err error)
	// UpdateImported übernimmt geänderten Text in den Eintrag entryID (bzw. setzt
	// die Ursache neu zusammen) und vermerkt es im Verlauf. Gibt es den Eintrag
	// nicht mehr (im PDH gelöscht), geschieht nichts.
	UpdateImported(ctx context.Context, id, entryID string, c ImportedComment, target, systemUser string) error
	// MoveImported verschiebt einen übernommenen Kommentar von fromTarget nach
	// toTarget (rückwirkendes Anwenden) und liefert die Kennung des neuen Eintrags.
	// Die Zeile in sync_comment_imports trägt toTarget schon.
	MoveImported(ctx context.Context, id, entryID, fromTarget, toTarget string, c ImportedComment, systemUser string) (newEntryID string, err error)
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
	// noteBackfillResolved steht im Verlauf, wenn eine rückwirkende Meldung gleich erledigt angelegt wird.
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
	// Archive (nur mit abgeschlossenem Status): gleich erledigt anlegen in
	// DERSELBEN Transaktion (wie Resolve des Dienstes, ohne dessen eigene
	// Verbindung und ohne Ereignis); die Folgeschritte des Anlegens (Ereignis,
	// Aufgabenbrett) entfallen. Archiviert wird seit 0.82.102 nicht mehr sofort,
	// sondern im Tageslauf, sobald der Abschluss älter als die Frist ist (der Name
	// bleibt, er steht auch in den gespeicherten Zählern n_archived).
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
				KeepDue:      true, // Termine aus dem Fremdsystem werden nie verlegt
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
		quickResolve: func(ctx context.Context, id, resolution, rootCause, user string) error {
			return svc.QuickResolve(ctx, id, resolution, rootCause, user, false) // archiviert erst der Tageslauf
		},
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
		quickResolve: func(ctx context.Context, id, resolution, rootCause, user string) error {
			return svc.QuickResolve(ctx, id, resolution, rootCause, user, false) // archiviert erst der Tageslauf
		},
	}
}

func (t *recordTarget) Create(ctx context.Context, values map[string]string, systemUser, origin string, opt CreateOptions) (string, error) {
	if opt.Archive && !isFinalStatus(normalizeStatus(strings.TrimSpace(values["status"]))) && strings.TrimSpace(values["closed_at"]) == "" {
		return "", errors.New("anlegen: erledigt anlegen nur mit abgeschlossenem Status")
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
		if err := t.resolveTx(ctx, tx, id, res.cur, opt.CreatedAt, systemUser, noteBackfillResolved); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	if opt.Archive {
		return id, nil // gleich erledigt: keine Folgeschritte des Anlegens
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
	v, err := t.scan(connOf(ctx, t.db).QueryRow(ctx, t.selectSQL(false), id))
	if err != nil {
		return nil, fmt.Errorf("abgleich: %s lesen: %w", t.refType, err)
	}
	// „Ursache“ zählt für den Abgleich der Felder nur mit dem Teil von Hand: die
	// aus Kommentaren übernommenen Ursachen (nach der Trennzeile) setzt der
	// Kommentar-Abgleich selbst, sie gehen nie zurück ins Fremdsystem.
	v["root_cause"], _ = SplitCause(v["root_cause"])
	return v, nil
}

func (t *recordTarget) Apply(ctx context.Context, id string, values, notes map[string]string, systemUser string) error {
	return t.apply(ctx, id, values, notes, systemUser, true)
}

// apply setzt die Felder. Abschließen (resolved) läuft nach der Transaktion über
// QuickResolve, weil nur der Dienst Lösung und Ereignis richtig setzt.
func (t *recordTarget) apply(ctx context.Context, id string, values, notes map[string]string, user string, history bool) error {
	tx, err := connOf(ctx, t.db).Begin(ctx)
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
	// Archiviert (0.82.102): schreibgeschützt bis zum Zurückholen – nichts übernehmen, nur
	// ein Vermerk, wenn das Fremdsystem abweicht (die Zeile ist oben schon gesperrt).
	var archived bool
	if err := tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM `+t.table+` WHERE id = $1`, id).Scan(&archived); err != nil {
		return applyResult{}, fmt.Errorf("abgleich: %s ändern: %w", t.refType, err)
	}
	if archived {
		if history && valuesDiffer(cur, values) {
			if err := archivedSkipNote(ctx, tx, t.refType, id, user); err != nil {
				return applyResult{}, err
			}
		}
		return applyResult{cur: cur}, nil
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
		if k == "root_cause" {
			// Übernommene Ursachen aus Kommentaren (nach der Trennzeile) bleiben
			// stehen: eine zugeordnete Spalte „Ursache“ ist der Teil von Hand.
			hand, foreign := SplitCause(ov)
			if nv == hand {
				continue
			}
			nv = JoinCause(nv, foreign)
		}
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
		if k == "status" {
			if err := nokctx.Set(ctx, tx, user); err != nil {
				return applyResult{}, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET `+set+`, updated_at = now() WHERE id = $1`, id, arg); err != nil {
			return applyResult{}, fmt.Errorf("abgleich: %s ändern (%s): %w", t.refType, k, fieldDBError(Fields(t.refType), k, err))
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
		// Still (rückwirkend anwenden): in derselben Transaktion erledigen über
		// resolveTx – ohne QuickResolve (eigene Verbindung, Ereignis, Hinweise).
		if strings.TrimSpace(cur["resolution"]) == "" {
			cur["resolution"] = resolvedText
		}
		if err := t.resolveTx(ctx, tx, id, cur, nil, user, noteFor(notes, "status")); err != nil {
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
//   - Gesetzt, Vorgang offen: erledigt über resolveTx mit dem
//     Datum als Lösungszeit – keine Pflichtprüfung (auch nicht die Ursachen-
//     Pflicht der Alarm-Tickets), keine Materialbuchung (no_parts_needed),
//     keine Zeitbuchung; reservierte Teile gibt Auslöser 091 frei. Fehlt die
//     Lösung, gilt resolvedText.
//   - Gesetzt, Vorgang erledigt: nur die Lösungszeit.
//   - Geleert (Festlegung 9): wieder geöffnet auf den Status vor dem Abschluss
//     (prevOpenStatus) – nur, wenn kein zugeordneter Status in values
//     „erledigt“ sagt und die Lösungszeit aus dem Abgleich kam (letzter
//     Verlaufseintrag closed_at) oder zurückgemeldet war (withOwnEnd); sonst
//     bleibt ein im PDH abgeschlossener Vorgang erledigt. Auslöser 108 leert
//     Archiv- und Lösungszeit.
//
// Archiviert wird nie sofort (0.82.102): das macht der Tageslauf nach der Frist.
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
		if last != ov && !isOwnEnd(ctx) {
			return false, nil // nicht aus dem Abgleich abgeschlossen: bleibt erledigt
		}
		prev, err := t.prevOpenStatus(ctx, tx, id)
		if err != nil {
			return false, err
		}
		if err := nokctx.Set(ctx, tx, user); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET status = $2::`+t.statusType+`, updated_at = now() WHERE id = $1`, id, prev); err != nil {
			return false, fmt.Errorf("abgleich: %s wieder öffnen: %w", t.refType, err)
		}
		msg := noteReopened
		if m := notes["status"]; m != "" {
			msg = m // rückwirkend angewendet (noteRetroReopened)
		}
		if err := t.note(ctx, tx, id, actionSync, "status", cur["status"], prev, msg, user); err != nil {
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
	if err := t.resolveTx(ctx, tx, id, cur, &tm, user, noteClosedResolved); err != nil {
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

// archivedDowntimeDiffers: Würde der Abgleich am archivierten Stillstand (Beginn aStart,
// Ende aEnd, Anlage, Grund) etwas ändern, wäre er nicht archiviert? Es gelten dieselben
// Regeln wie beim Schreiben: ein vorhandenes Ende wird nie geleert, ein Beginn hinter dem
// vorhandenen Ende ohne neues Ende verschiebt nichts, ein Ende nicht nach dem Beginn ändert
// nichts. Ohne Anlage schreibt der Abgleich den Stillstand gar nicht (er bricht vor dem
// Update ab) – dann gibt es auch keine Abweichung, die einen Archiv-Vermerk verdient.
func archivedDowntimeDiffers(aStart time.Time, aEnd *time.Time, aInfra, aReason string,
	start time.Time, wantEnd *time.Time, infra, reason string) bool {
	if infra == "" {
		return false
	}
	newStart := start
	if wantEnd == nil && aEnd != nil && !aEnd.After(start) {
		newStart = aStart
	}
	newEnd := aEnd
	if wantEnd != nil {
		if e := wantEnd.Truncate(time.Microsecond); e.After(start) {
			newEnd = &e
		}
	}
	switch {
	case !newStart.Equal(aStart):
		return true
	case (newEnd == nil) != (aEnd == nil), newEnd != nil && !newEnd.Equal(*aEnd):
		return true
	case infra != aInfra:
		return true
	}
	return reason != aReason
}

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
	infra := strings.TrimSpace(cur["infrastructure_id"])
	reason := strings.TrimSpace(cur["downtime_reason_id"])
	// Archivierter Stillstand: nichts ändern, nichts neu anlegen – weicht das Fremdsystem
	// ab, ein Vermerk an der Störmeldung (einmal, nicht je Lauf), statt still zu schweigen.
	var aStart time.Time
	var aEnd *time.Time
	var aInfra, aReason string
	switch err := tx.QueryRow(ctx, `SELECT started_at, ended_at, COALESCE(infrastructure_id::text, ''), COALESCE(reason_id::text, '')
		FROM downtimes WHERE fault_id = $1::uuid AND archived_at IS NOT NULL ORDER BY started_at DESC LIMIT 1`,
		id).Scan(&aStart, &aEnd, &aInfra, &aReason); {
	case err == nil:
		if archivedDowntimeDiffers(aStart, aEnd, aInfra, aReason, start, wantEnd, infra, reason) {
			return archivedSkipNote(ctx, tx, t.refType, id, user)
		}
		return nil
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	// Ein neuer Stillstand entsteht nur, wenn Beschreibung oder ein Kommentar der
	// Störmeldung ein Stillstandswort nennt (Anwender 22.12.2026). Ein schon
	// erfasster Stillstand wird weiter nachgeführt. Kommentare kommen erst nach dem
	// Abgleich der Felder; der nächste Lauf holt den Stillstand dann nach.
	var haveRow bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM downtimes WHERE fault_id = $1::uuid AND archived_at IS NULL)`,
		id).Scan(&haveRow); err != nil {
		return fmt.Errorf("abgleich: stillstand: %w", err)
	}
	if !haveRow {
		var texts []string
		rows, err := tx.Query(ctx, `SELECT COALESCE(description, '') FROM faults WHERE id = $1::uuid
			UNION ALL SELECT text FROM fault_comments WHERE fault_id = $1::uuid`, id)
		if err != nil {
			return fmt.Errorf("abgleich: stillstand: %w", err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				rows.Close()
				return fmt.Errorf("abgleich: stillstand: %w", err)
			}
			texts = append(texts, s)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("abgleich: stillstand: %w", err)
		}
		if !mentionsDowntime(texts...) {
			return nil
		}
	}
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

// resolveTx erledigt den Datensatz in tx. Der Zeilenstand entspricht dem
// QuickResolve der Dienste (tickets/resolve.go, faults/repository.go) mit
// no_parts_needed = true: Status resolved, Lösung und Ursache wie übergeben,
// resolved_at, updated_at. Abweichend: resolved_at ist der Zeitpunkt aus dem
// Fremdsystem (Anlage- bzw. Beendet-Datum, sonst jetzt), damit Auswertungen keine
// Bearbeitungszeit vom Anlegen bis heute zählen; der Verlaufseintrag ist "sync"
// statt "resolved" (Text message, z. B. noteBackfillResolved). Archiviert wird
// nicht (0.82.102): das macht der Tageslauf nach der Frist – seit 0.82.104 ab der
// Erledigung im PDH (closed_seen_at), nicht ab einem alten Datum des Fremdsystems.
func (t *recordTarget) resolveTx(ctx context.Context, tx pgx.Tx, id string, cur map[string]string, resolvedAt *time.Time, user, message string) error {
	resolution := cur["resolution"]
	if strings.TrimSpace(resolution) == "" {
		return fmt.Errorf("abgleich: %s erledigen: Lösung fehlt", t.refType)
	}
	var at any
	if resolvedAt != nil {
		at = *resolvedAt
	}
	if err := nokctx.Set(ctx, tx, user); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET status = 'resolved', resolution = $2, root_cause = $3,
		no_parts_needed = true, resolved_at = COALESCE($4::timestamptz, NOW()), updated_at = NOW() WHERE id = $1`,
		id, resolution, cur["root_cause"], at); err != nil {
		return fmt.Errorf("abgleich: %s erledigen: %w", t.refType, database.Refused(err))
	}
	return t.note(ctx, tx, id, actionSync, "status", cur["status"], "resolved", message, user)
}

func (t *recordTarget) note(ctx context.Context, tx pgx.Tx, id, action, field, oldV, newV, message, user string) error {
	if _, err := tx.Exec(ctx, noteSQL, t.refType, id, action, nilIfEmpty(field), oldV, newV, message, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return nil
}

// noteSQL: mit clock_timestamp() statt now() – beim rückwirkenden Anwenden schreibt eine
// Transaktion mehrere Einträge desselben Felds, der letzte muss der neueste sein.
const noteSQL = `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, created_at)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, clock_timestamp())`

func (t *recordTarget) Note(ctx context.Context, id, action, field, oldV, newV, message, systemUser string) error {
	if _, err := t.db.Exec(ctx, noteSQL, t.refType, id, action, nilIfEmpty(field), oldV, newV, message, nilIfEmpty(systemUser)); err != nil {
		return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return nil
}

// Kommentare aus dem Fremdsystem (Entwurf 3.7, Abschnitt 7). Ticket und
// Störmeldung haben je eine eigene Tabelle für Kommentare (Migration 231 ergänzt
// die der Störmeldung) und Maßnahmen; Kommentare führen user_id als Pflichtfeld,
// deshalb ist der Systembenutzer der Verfasser und der fremde Name steht im Text.
// Maßnahmen bekommen den erkannten Benutzer (FindReporter) als Verfasser. Maßnahmen
// werden direkt eingetragen (nicht über den Dienst): der spiegelt sie in
// verknüpfte Vorgänge und setzt die Zeit auf jetzt.

// originSync: Herkunft übernommener Einträge (Spalte origin, Migration 272).
const originSync = "sync"

// Verlaufstexte der übernommenen Kommentare.
const (
	noteCommentImported = "Kommentar aus dem Fremdsystem übernommen"
	noteActionImported  = "Maßnahme aus dem Fremdsystem übernommen"
	noteCauseImported   = "Ursache aus dem Fremdsystem übernommen"
	noteCommentChanged  = "Kommentar im Fremdsystem geändert"
	noteCommentMoved    = "Aus dem Fremdsystem neu eingeordnet: "
)

// childTables: Kommentar- und Maßnahmentabelle samt Spalte des Vorgangs.
func (t *recordTarget) childTables() (comments, actions, fk string) {
	if t.refType == RefFault {
		return "fault_comments", "fault_actions", "fault_id"
	}
	return "ticket_comments", "ticket_actions", "ticket_id"
}

// beginImport öffnet die Transaktion eines Kommentar-Eintrags (sync_origin,
// bei WithSilent auch sync_silent).
func (t *recordTarget) beginImport(ctx context.Context) (pgx.Tx, error) {
	tx, err := t.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	if IsSilent(ctx) {
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`); err != nil {
			_ = tx.Rollback(ctx)
			return nil, err
		}
	}
	return tx, nil
}

// commentBody: Text mit Vorsatz „<Verfasser>: “ (fremder Verfasser ohne Benutzer).
func commentBody(c ImportedComment) string {
	text := strings.TrimSpace(c.Text)
	if a := strings.TrimSpace(c.Author); a != "" {
		return a + ": " + text
	}
	return text
}

// actionAuthor: Verfasser und Text einer Maßnahme (Festlegung 11): der Benutzer,
// den FindReporter zum Namen findet (Text ohne Vorsatz), sonst der Systembenutzer
// mit Vorsatz „<Name>: “.
func (t *recordTarget) actionAuthor(ctx context.Context, c ImportedComment, systemUser string) (by, text string, err error) {
	if a := strings.TrimSpace(c.Author); a != "" {
		uid, ok, err := FindReporter(ctx, t.db, a)
		if err != nil {
			return "", "", err
		}
		if ok {
			return uid, strings.TrimSpace(c.Text), nil
		}
	}
	return systemUser, commentBody(c), nil
}

func (t *recordTarget) AddImported(ctx context.Context, id string, c ImportedComment, target, systemUser string) (string, error) {
	if strings.TrimSpace(c.Text) == "" {
		return "", nil
	}
	if systemUser == "" {
		return "", errors.New("abgleich: Kommentar ohne Benutzer")
	}
	tx, err := t.beginImport(ctx)
	if err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	eid, err := t.addImportedTx(ctx, tx, id, c, target, systemUser, "")
	if err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	return eid, nil
}

// addImportedTx trägt den Kommentar je nach Ziel ein; message ersetzt den
// Standardtext im Verlauf (leer = Standard).
func (t *recordTarget) addImportedTx(ctx context.Context, tx pgx.Tx, id string, c ImportedComment, target, user, message string) (string, error) {
	comments, actions, fk := t.childTables()
	text := strings.TrimSpace(c.Text)
	pick := func(def string) string {
		if message != "" {
			return message
		}
		return def
	}
	at := time.Time{}
	if c.AtOK {
		at = c.At
	}
	switch EffectiveCommentTarget(t.refType, target) {
	case CommentToAction:
		by, desc, err := t.actionAuthor(ctx, c, user)
		if err != nil {
			return "", err
		}
		var aid string
		if err := tx.QueryRow(ctx, `INSERT INTO `+actions+` (`+fk+`, description, created_by, created_at, origin)
			VALUES ($1::uuid, $2, $3::uuid, COALESCE($4::timestamptz, now()), $5) RETURNING id::text`,
			id, desc, by, atOrNil(at), originSync).Scan(&aid); err != nil {
			return "", err
		}
		if err := t.note(ctx, tx, id, actionSync, "action", "", desc, pick(noteActionImported), user); err != nil {
			return "", err
		}
		return aid, nil
	case CommentToCause:
		return "", t.rebuildCauseTx(ctx, tx, id, user, pick(noteCauseImported))
	}
	// Wie ein interner Kommentar: erkannter Benutzer als Verfasser, sonst
	// Systembenutzer mit Namen im Text.
	by, body, err := t.actionAuthor(ctx, c, user)
	if err != nil {
		return "", err
	}
	var cid string
	if err := tx.QueryRow(ctx, `INSERT INTO `+comments+` (`+fk+`, user_id, text, created_at, origin)
		VALUES ($1::uuid, $2::uuid, $3, COALESCE($4::timestamptz, now()), $5) RETURNING id::text`,
		id, by, body, atOrNil(at), originSync).Scan(&cid); err != nil {
		return "", err
	}
	// Der Kommentar steht im Verlauf des Datensatzes – sichtbar, woher er kommt.
	if err := t.note(ctx, tx, id, actionSync, "comment", "", text, pick(noteCommentImported), user); err != nil {
		return "", err
	}
	return cid, nil
}

// rebuildCauseTx setzt das Feld „Ursache“ aus dem Teil von Hand und allen
// übernommenen Ursachen des Vorgangs neu zusammen (Festlegung 11) und vermerkt
// eine Änderung im Verlauf.
func (t *recordTarget) rebuildCauseTx(ctx context.Context, tx pgx.Tx, id, user, message string) error {
	var cur string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(root_cause, '') FROM `+t.table+` WHERE id = $1 FOR UPDATE`, id).Scan(&cur); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	entries, err := causeEntries(ctx, tx, t.refType, id)
	if err != nil {
		return err
	}
	hand, _ := SplitCause(cur)
	nv := ComposeCause(hand, entries, time.Local)
	if nv == cur {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE `+t.table+` SET root_cause = NULLIF($2, ''), updated_at = now() WHERE id = $1`, id, nv); err != nil {
		return err
	}
	return t.note(ctx, tx, id, actionSync, "root_cause", cur, nv, message, user)
}

// causeEntries: die übernommenen Ursachen eines Vorgangs, zeitlich (ohne Zeit zuletzt).
func causeEntries(ctx context.Context, tx pgx.Tx, refType, id string) ([]CauseEntry, error) {
	rows, err := tx.Query(ctx, `SELECT ci.body, ci.author, ci.commented_at FROM sync_comment_imports ci
		JOIN sync_links l ON l.id = ci.link_id
		WHERE l.ref_type = $1 AND l.ref_id = $2::uuid AND ci.target = 'cause' AND ci.body <> ''
		ORDER BY ci.commented_at NULLS LAST, ci.imported_at, ci.id`, refType, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CauseEntry
	for rows.Next() {
		var e CauseEntry
		if err := rows.Scan(&e.Text, &e.Author, &e.At); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (t *recordTarget) UpdateImported(ctx context.Context, id, entryID string, c ImportedComment, target, systemUser string) error {
	if strings.TrimSpace(c.Text) == "" {
		return nil
	}
	tx, err := t.beginImport(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: Kommentar ändern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	comments, actions, fk := t.childTables()
	text := strings.TrimSpace(c.Text)
	switch EffectiveCommentTarget(t.refType, target) {
	case CommentToCause:
		err = t.rebuildCauseTx(ctx, tx, id, systemUser, noteCommentChanged)
	case CommentToAction:
		var stored string
		if stored, err = entryText(ctx, tx, actions, "created_by", fk, id, entryID, c, systemUser); err == nil {
			err = t.updateEntryTx(ctx, tx, id, entryID, actions, fk, "description", "action", stored, text, systemUser)
		}
	default:
		var stored string
		if stored, err = entryText(ctx, tx, comments, "user_id", fk, id, entryID, c, systemUser); err == nil {
			err = t.updateEntryTx(ctx, tx, id, entryID, comments, fk, "text", "comment", stored, text, systemUser)
		}
	}
	if err != nil {
		return fmt.Errorf("abgleich: Kommentar ändern: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: Kommentar ändern: %w", err)
	}
	return nil
}

// entryText: neuer Text eines Eintrags, passend zu seinem Verfasser – ohne
// Vorsatz, wenn er einem Benutzer gehört, sonst mit „<Name>: “.
func entryText(ctx context.Context, tx pgx.Tx, table, authorCol, fk, id, entryID string, c ImportedComment, systemUser string) (string, error) {
	if entryID == "" {
		return commentBody(c), nil
	}
	var by string
	err := tx.QueryRow(ctx, `SELECT COALESCE(`+authorCol+`::text, '') FROM `+table+` WHERE id = $1::uuid AND `+fk+` = $2::uuid`, entryID, id).Scan(&by)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return commentBody(c), nil
	case err != nil:
		return "", err
	case by != "" && by != systemUser:
		return strings.TrimSpace(c.Text), nil
	}
	return commentBody(c), nil
}

// updateEntryTx ändert den Text eines Kommentars bzw. einer Maßnahme. Nach einem
// Umwandeln aus Rüstzeit oder Stillstand ist der Eintrag ein Verlaufseintrag mit
// derselben Kennung – dann wird dieser geändert. Fehlt beides, bleibt es so.
func (t *recordTarget) updateEntryTx(ctx context.Context, tx pgx.Tx, id, entryID, table, fk, col, field, stored, shown, user string) error {
	if entryID == "" {
		return nil
	}
	var old string
	err := tx.QueryRow(ctx, `SELECT `+col+` FROM `+table+` WHERE id = $1::uuid AND `+fk+` = $2::uuid FOR UPDATE`, entryID, id).Scan(&old)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		changed, herr := updateHistoryEntry(ctx, tx, t.refType, id, entryID, shown, "Kommentar aus dem Fremdsystem: "+stored)
		if herr != nil || !changed {
			return herr
		}
		return t.note(ctx, tx, id, actionSync, field, "", shown, noteCommentChanged, user)
	case err != nil:
		return err
	}
	if old == stored {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE `+table+` SET `+col+` = $2 WHERE id = $1::uuid`, entryID, stored); err != nil {
		return err
	}
	return t.note(ctx, tx, id, actionSync, field, old, stored, noteCommentChanged, user)
}

// updateHistoryEntry ändert einen Kommentar, der als Verlaufseintrag steht
// (Rüstzeit, Stillstand bzw. nach dem Umwandeln). changed = er war da und anders.
func updateHistoryEntry(ctx context.Context, q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, histRef, id, entryID, text, message string) (bool, error) {
	if entryID == "" {
		return false, nil
	}
	tag, err := q.Exec(ctx, `UPDATE record_history SET new_value = $4, message = $5
		WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid AND field_name IN ('comment', 'action')
		  AND (new_value IS DISTINCT FROM $4 OR message IS DISTINCT FROM $5)`, entryID, histRef, id, text, message)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (t *recordTarget) MoveImported(ctx context.Context, id, entryID, fromTarget, toTarget string, c ImportedComment, systemUser string) (string, error) {
	from, to := EffectiveCommentTarget(t.refType, fromTarget), EffectiveCommentTarget(t.refType, toTarget)
	if from == to {
		return entryID, nil
	}
	if systemUser == "" {
		return "", errors.New("abgleich: Kommentar ohne Benutzer")
	}
	tx, err := t.beginImport(ctx)
	if err != nil {
		return "", fmt.Errorf("abgleich: Kommentar verschieben: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	comments, actions, fk := t.childTables()
	if entryID != "" && from != CommentToCause {
		table := comments
		if from == CommentToAction {
			table = actions
		}
		tag, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE id = $1::uuid AND `+fk+` = $2::uuid`, entryID, id)
		if err != nil {
			return "", fmt.Errorf("abgleich: Kommentar verschieben: %w", err)
		}
		if tag.RowsAffected() == 0 {
			// Nach dem Umwandeln aus Rüstzeit oder Stillstand ein Verlaufseintrag.
			if _, err := tx.Exec(ctx, `DELETE FROM record_history WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid
				AND field_name IN ('comment', 'action')`, entryID, t.refType, id); err != nil {
				return "", fmt.Errorf("abgleich: Kommentar verschieben: %w", err)
			}
		}
	}
	msg := noteCommentMoved + CommentTargetLabel(from) + " → " + CommentTargetLabel(to)
	nid, err := t.addImportedTx(ctx, tx, id, c, to, systemUser, msg)
	if err != nil {
		return "", fmt.Errorf("abgleich: Kommentar verschieben: %w", err)
	}
	if from == CommentToCause {
		// Die Zeile trägt schon das neue Ziel: die Ursache ohne sie zusammensetzen.
		if err := t.rebuildCauseTx(ctx, tx, id, systemUser, msg); err != nil {
			return "", fmt.Errorf("abgleich: Kommentar verschieben: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar verschieben: %w", err)
	}
	return nid, nil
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
