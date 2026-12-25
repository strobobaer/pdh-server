package extsync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"pdh/internal/core/archive"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Rückwirkendes Anwenden und Archiv (0.82.104, Punkt 3 des Entwurfs
// 2026-12-04-archiv-importe): je Zeile eine Transaktion. Darin wird der Vorgang
// gesperrt, ein automatisch archivierter aus dem Archiv gehoben, wie ein offener
// bearbeitet (umwandeln, Zuständigkeit, Felder, Verknüpfung) und am Ende wieder
// archiviert, wenn er erledigt blieb. Nach einem Fehler und in der Vorschau wird
// die ganze Zeile zurückgerollt – der Vorgang steht dann wie vorher im Archiv,
// und die Vorschau zählt mit genau dem Code der Ausführung. Der Nachtlauf wartet
// an der Zeilensperre.
//
// Nicht angefasst wird nur, was eine Person ins Archiv gelegt hat. Was eine Person
// abgeschlossen oder zurückgeholt hat, wird berichtigt, aber nie wieder geöffnet.
// Maßnahmen und Kommentare von Personen bleiben; bei Widerspruch gilt der PDH-Wert (Decide).

// Gründe in der Liste der nicht umgestellten Zeilen.
const (
	retroWhyHandArchived = "Von Hand archiviert – zuerst aus dem Archiv zurückholen"
	retroWhyStaysClosed  = "Im PDH abgeschlossen oder zurückgeholt – bleibt erledigt"
)

// Verlaufstexte.
const (
	noteRetroReopened   = "Wieder geöffnet: Regeln und Zuordnungen neu auf die bisherigen Importe angewendet"
	noteRetroUnarchived = "Aus dem Archiv geholt, weil der Vorgang durch „Auf alle bisherigen Importe anwenden“ wieder offen ist"
)

// dbConn: gemeinsamer Teil von Pool und Transaktion (Begin einer Transaktion =
// Sicherungspunkt).
type dbConn interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type rowTxKey struct{}

// withRowTx: alle Lese- und Schreibwege der Zeile (Ziele, Verknüpfung) laufen mit
// diesem Kontext in tx statt auf eigenen Verbindungen.
func withRowTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, rowTxKey{}, tx)
}

// connOf liefert die Transaktion der Zeile (withRowTx), sonst den Pool.
func connOf(ctx context.Context, db *pgxpool.Pool) dbConn {
	if tx, ok := ctx.Value(rowTxKey{}).(pgx.Tx); ok && tx != nil {
		return tx
	}
	return db
}

func inRowTx(ctx context.Context) bool {
	tx, ok := ctx.Value(rowTxKey{}).(pgx.Tx)
	return ok && tx != nil
}

// retroRowError: die Zeile ist gescheitert – ihre Transaktion wird zurückgerollt,
// der Lauf geht weiter (siehe retroRow).
type retroRowError struct{ errs []RunError }

func (e *retroRowError) Error() string { return joinErrs(e.errs) }

// retroGuard: Archiv- und Abschlusszustand eines Vorgangs beim rückwirkenden
// Anwenden, gelesen unter der Zeilensperre.
type retroGuard struct {
	kind                          string // Art im Archiv (archive.Kinds)
	found, done, archived         bool
	archivedAt                    *time.Time
	archivedBy                    *string
	updatedAt                     *time.Time
	byHand, closedByHand, fetched bool // Person: archiviert, abgeschlossen, zurückgeholt
	downtime                      *heldDowntime
}

// heldDowntime: aus dem Archiv gehobener Stillstand einer Störmeldung.
type heldDowntime struct {
	id string
	at time.Time
	by *string
}

// why: Grund, warum der archivierte Vorgang unberührt bleibt ("" = darf bearbeitet werden).
func (g *retroGuard) why() string {
	if g.archived && g.byHand {
		return retroWhyHandArchived
	}
	return ""
}

// keepClosed: eine Person hat den Vorgang abgeschlossen oder zurückgeholt – er wird
// nicht wieder geöffnet.
func (g *retroGuard) keepClosed() bool { return g.done && (g.closedByHand || g.fetched) }

// personSQL: Hat eine Person (kein technischer Benutzer) gehandelt?
func personSQL(col string) string {
	return `COALESCE((SELECT NOT u.is_bot FROM users u WHERE u.id = ` + col + `), false)`
}

// loadRetroGuard sperrt den Vorgang (bis zum Ende von tx) und liest, ob er erledigt und
// archiviert ist und was davon eine Person entschied. Quellen: archived_by, ended_by
// (Stillstand) und der Verlauf („Datensatz archiviert“, letzter Abschluss, Zurückholen).
func loadRetroGuard(ctx context.Context, tx pgx.Tx, refType, id string) (*retroGuard, error) {
	kind, ok := archive.KindOf(refType)
	g := &retroGuard{kind: kind}
	if !ok {
		return g, nil
	}
	k := archive.Kinds[kind]
	updated, discarded, endedByHand := "updated_at", "false", "false"
	switch kind {
	case RefTicket, RefFault:
		discarded = `COALESCE(resolution, '') LIKE 'Verworfen: %'`
	case RefDowntime:
		updated, endedByHand = "NULL::timestamptz", personSQL(k.Table+".ended_by")
	}
	var handArchived, dropped, ended bool
	err := tx.QueryRow(ctx, `SELECT `+k.DoneCond+`, archived_at, archived_by::text, `+updated+`, `+
		personSQL(k.Table+".archived_by")+`, `+discarded+`, `+endedByHand+` FROM `+k.Table+` WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&g.done, &g.archivedAt, &g.archivedBy, &g.updatedAt, &handArchived, &dropped, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, nil
	}
	if err != nil {
		return nil, fmt.Errorf("abgleich: archiv lesen: %w", err)
	}
	g.found, g.archived = true, g.archivedAt != nil
	if !g.done && !g.archived {
		return g, nil
	}
	closing := `h.field_name = 'status' AND h.new_value IN ('resolved', 'closed', 'done', 'fault')`
	if kind == RefSetup {
		closing = `(` + closing + ` OR h.field_name = 'ended_at' AND COALESCE(h.new_value, '') <> '')`
	}
	var closedAt, archiveNote, fetchedAt *time.Time
	var closedBy bool
	if err := tx.QueryRow(ctx, `SELECT c.at, COALESCE(c.person, false), a.at, f.at FROM (SELECT 1) one
		LEFT JOIN LATERAL (SELECT h.created_at AS at, `+personSQL("h.created_by")+` AS person FROM record_history h
			WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND `+closing+` ORDER BY h.created_at DESC, h.id DESC LIMIT 1) c ON true
		LEFT JOIN LATERAL (SELECT max(h.created_at) AS at FROM record_history h
			WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND h.action = 'archive' AND `+personSQL("h.created_by")+`) a ON true
		LEFT JOIN LATERAL (SELECT max(h.created_at) AS at FROM record_history h
			WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND h.action = 'unarchive' AND `+personSQL("h.created_by")+`) f ON true`,
		k.HistoryRef, id).Scan(&closedAt, &closedBy, &archiveNote, &fetchedAt); err != nil {
		return nil, fmt.Errorf("abgleich: archiv lesen: %w", err)
	}
	g.closedByHand = closedBy || ended
	g.fetched = fetchedAt != nil && (closedAt == nil || !fetchedAt.Before(*closedAt))
	if g.archived {
		// Der Eintrag „Datensatz archiviert“ folgt dem Archivieren unmittelbar.
		g.byHand = handArchived || dropped || archiveNote != nil && !archiveNote.Before(g.archivedAt.Add(-time.Minute))
	}
	return g, nil
}

// liftError: Ein Datenbankfehler beim Herausheben trifft nur diese Zeile; der Auftrag läuft
// weiter. Ein Abbruch des Auftrags bleibt ein Abbruch.
func liftError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	msg := "Vorgang ließ sich nicht aus dem Archiv heben"
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		msg += " (Fehler " + pe.Code + ")"
	}
	return &retroRowError{errs: []RunError{{Message: msg}}}
}

// lift hebt den automatisch archivierten Vorgang für den Rest der Transaktion aus dem
// Archiv (Schreibschutz); bei einer Störmeldung auch ihren automatisch archivierten
// Stillstand. restore stellt es wieder her.
func (g *retroGuard) lift(ctx context.Context, tx pgx.Tx, id string) error {
	if !g.found {
		return nil
	}
	if g.archived {
		if _, err := tx.Exec(ctx, `UPDATE `+archive.Kinds[g.kind].Table+` SET archived_at = NULL, archived_by = NULL WHERE id = $1::uuid`, id); err != nil {
			return liftError(ctx, err)
		}
	}
	if g.kind != RefFault {
		return nil
	}
	var d heldDowntime
	err := tx.QueryRow(ctx, `SELECT d.id::text, d.archived_at, d.archived_by::text FROM downtimes d
		WHERE d.fault_id = $1::uuid AND d.archived_at IS NOT NULL AND d.origin = 'sync' AND NOT `+personSQL("d.archived_by")+`
		FOR UPDATE OF d`, id).Scan(&d.id, &d.at, &d.by)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return liftError(ctx, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE downtimes SET archived_at = NULL, archived_by = NULL WHERE id = $1::uuid`, d.id); err != nil {
		return liftError(ctx, err)
	}
	g.downtime = &d
	return nil
}

// restore archiviert den (evtl. umgewandelten) Vorgang wieder mit denselben Angaben,
// wenn er erledigt blieb; ist er dadurch offen, bleibt er draußen, mit Verlaufseintrag.
// Liefert, ob er jetzt erledigt ist und ob er das Archiv verlassen hat.
func (g *retroGuard) restore(ctx context.Context, tx pgx.Tx, refType, id, user string) (done, left bool, err error) {
	if d := g.downtime; d != nil {
		if _, err := tx.Exec(ctx, `UPDATE downtimes SET archived_at = $2, archived_by = $3::uuid WHERE id = $1::uuid AND ended_at IS NOT NULL`,
			d.id, d.at, d.by); err != nil {
			return false, false, fmt.Errorf("abgleich: stillstand wieder archivieren: %w", err)
		}
	}
	kind, ok := archive.KindOf(refType)
	if !ok || !g.found {
		return false, false, nil
	}
	k := archive.Kinds[kind]
	if err := tx.QueryRow(ctx, `SELECT `+k.DoneCond+` FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&done); err != nil {
		return false, false, fmt.Errorf("abgleich: archiv lesen: %w", err)
	}
	if !g.archived {
		return done, false, nil
	}
	if !done && g.done { // wieder offen; ein schon vorher laufend archivierter bleibt archiviert
		return false, true, historyNote(ctx, tx, k.HistoryRef, id, archive.HistoryReopenAction, "", "", "", noteRetroUnarchived, user)
	}
	if _, err := tx.Exec(ctx, `UPDATE `+k.Table+` SET archived_at = $2, archived_by = $3::uuid WHERE id = $1::uuid`,
		id, g.archivedAt, g.archivedBy); err != nil {
		return false, false, fmt.Errorf("abgleich: wieder archivieren: %w", err)
	}
	return done, false, nil
}

// ── Entscheidung je Zeile ────────────────────────────────────────────────

// decide wie Decide, mit den Besonderheiten des Archivs: nachgeholt wird, was an einem
// archivierten Vorgang nicht übernommen werden konnte (healedSeen). Beim rückwirkenden
// Anwenden zusätzlich: ist „Beendet am“ nicht mehr zugeordnet, gilt es als leer
// (closedUnmapped), und was eine Person abgeschlossen hat, bleibt erledigt – dann meldet
// stays = true. Im normalen Lauf öffnet das Fremdsystem, was wir dort beendet haben
// (foreignReopens). Zuletzt bleibt liegen, was auf die Rückmeldung einer Person wartet
// (holdClose). mapped ist der Fremdstand nach foldTruncated.
func (r *inboundRun) decide(ctx context.Context, c candidate, link *Link, pdhNow map[string]string) (dec Decision, mapped map[string]string, stays bool, err error) {
	seen, err := r.healedSeen(ctx, c, link, pdhNow)
	if err != nil {
		return dec, nil, false, err
	}
	mapped = r.foldTruncated(c.mapped, pdhNow, seen, link.WrittenValues)
	dec = Decide(r.maps, seen, link.WrittenValues, mapped, pdhNow)
	// Eine Nummer oder ein Name ohne Zuordnung (resolveRefs nimmt das Feld heraus) ist keine
	// Angabe: Was im PDH gesetzt wurde, bleibt. Nur wenn das Fremdsystem von einem
	// zugeordneten Wert (zuletzt gesehen) auf einen unbekannten wechselt, entfällt sie.
	for _, f := range r.fields {
		if f.Kind != fieldKindRef {
			continue
		}
		_, known := c.mapped[f.Key]
		_, had := seen[f.Key]
		if _, ok := dec.Apply[f.Key]; ok && !known && !had {
			delete(dec.Apply, f.Key)
		}
		if _, ok := dec.KeepPDH[f.Key]; ok && !known {
			delete(dec.KeepPDH, f.Key)
			delete(dec.ForeignLost, f.Key)
		}
	}
	if err := r.keepManual(ctx, dec, seen, link, pdhNow); err != nil {
		return dec, nil, false, err
	}
	if r.retro == nil {
		if r.closeFeedback() {
			foreignReopens(dec, seen, link)
		}
		err := r.holdClose(ctx, &dec, link, pdhNow)
		return dec, mapped, false, err
	}
	unmapped, err := r.closedUnmapped(ctx, mapped, link, pdhNow)
	if err != nil {
		return dec, nil, false, err
	}
	if unmapped {
		dec.Apply["closed_at"] = ""
	}
	if g := r.retro.guard; g != nil && g.keepClosed() {
		if v, ok := dec.Apply["status"]; ok && strings.TrimSpace(v) != "" && !isFinalStatus(normalizeStatus(strings.TrimSpace(v))) && isFinalStatus(pdhNow["status"]) {
			delete(dec.Apply, "status")
			stays = true
		}
		if v, ok := dec.Apply["closed_at"]; ok && strings.TrimSpace(v) == "" && pdhNow["closed_at"] != "" {
			delete(dec.Apply, "closed_at")
			stays = true
		}
	}
	err = r.holdClose(ctx, &dec, link, pdhNow)
	return dec, mapped, stays, err
}

// manualFields: unter welchem Feldnamen eine Änderung durch eine Person im Verlauf steht.
// manualClosed: der Abschluss durch eine Person setzt auch Lösung, Ursache und Ende (sein
// Eintrag nennt nur den Status bzw. das Ende). Titel, Beschreibung, Priorität und der
// Meldende am Ticket haben keinen Verlauf – für sie gilt weiter das Fremdsystem.
var (
	manualFields = map[string]string{"status": "status", "infrastructure_id": "infrastructure_id", "category_id": "category",
		"due_date": "due_date", "started_at": "started_at", "setup_reason_id": "reason_id", "closed_at": "ended_at"}
	manualNotes  = map[string]string{"title": "note", "description": "note"} // Rüstzeit: beides ist der Vermerk
	manualClosed = map[string]bool{"closed_at": true, "resolution": true, "root_cause": true}
)

// keepManual nimmt erst jetzt zugeordnete Felder (weder ein gesehener noch ein vom Abgleich
// geschriebener Wert) aus der Übernahme, wenn der PDH-Wert laut Verlauf von einer Person
// stammt. Sonst gälte beim ersten Abgleich eines Felds immer das Fremdsystem.
func (r *inboundRun) keepManual(ctx context.Context, dec Decision, seen map[string]string, link *Link, pdhNow map[string]string) error {
	var first []string
	for k := range dec.Apply {
		_, had := seen[k]
		_, written := link.WrittenValues[k]
		if !had && !written && strings.TrimSpace(pdhNow[k]) != "" {
			first = append(first, k)
		}
	}
	if len(first) == 0 || link.RefID == nil {
		return nil
	}
	var fields []string
	var closed bool
	if err := connOf(ctx, r.in.Store.db).QueryRow(ctx, `SELECT COALESCE(array_agg(DISTINCT h.field_name) FILTER (WHERE h.field_name IS NOT NULL), '{}'),
			COALESCE(bool_or(h.field_name = 'status' AND h.new_value IN ('resolved', 'closed', 'done', 'fault')), false)
			OR EXISTS (SELECT 1 FROM downtimes d JOIN users e ON e.id = d.ended_by WHERE $1 = 'downtime' AND d.id = $2::uuid AND NOT e.is_bot)
		FROM record_history h JOIN users u ON u.id = h.created_by
		WHERE h.ref_type = $1 AND h.ref_id = $2::uuid AND NOT u.is_bot`,
		historyRef(r.curTarget), *link.RefID).Scan(&fields, &closed); err != nil {
		return fmt.Errorf("abgleich: verlauf lesen: %w", err)
	}
	for _, k := range first {
		name := manualFields[k]
		if name == "" && historyRef(r.curTarget) == setupRef {
			name = manualNotes[k]
		}
		if name != "" && containsStr(fields, name) || closed && manualClosed[k] {
			delete(dec.Apply, k)
		}
	}
	return nil
}

// retroReopen: Wird ein erledigtes Ticket bzw. eine Störmeldung durch das Anwenden wieder
// offen, ist der Vorgang danach, was er ohne den falschen Abschluss wäre: mit dem Status
// des Fremdsystems, wenn der zugeordnet ist (sonst gilt der Status vor dem Abschluss,
// closedAtTx), und ohne den Lösungstext, den der Abgleich selbst gesetzt hatte. Ein
// geleertes „Beendet am“ öffnet nur, wenn das Ende aus dem Abgleich kam.
func (r *inboundRun) retroReopen(ctx context.Context, c candidate, link *Link, pdhNow, vals, intended, notes map[string]string) error {
	if isTimeKind(r.curTarget) || !isFinalStatus(pdhNow["status"]) || strings.TrimSpace(vals["closed_at"]) != "" {
		return nil // war offen, oder „Beendet am“ hält ihn erledigt
	}
	status := normalizeStatus(strings.TrimSpace(vals["status"]))
	if isFinalStatus(status) {
		return nil
	}
	if status == "" {
		if v, has := vals["closed_at"]; !has || strings.TrimSpace(v) != "" {
			return nil
		}
		ours, err := r.closedBySync(ctx, link, pdhNow)
		if err != nil || !ours {
			return err
		}
		if fs := normalizeStatus(strings.TrimSpace(c.mapped["status"])); fs != "" && !isFinalStatus(fs) {
			vals["status"], intended["status"] = fs, fs
		}
	}
	notes["status"] = noteRetroReopened
	if _, has := vals["resolution"]; !has && strings.TrimSpace(pdhNow["resolution"]) == resolvedText {
		vals["resolution"], intended["resolution"] = "", ""
	}
	return nil
}

// closedUnmapped: „Beendet am“ war zugeordnet und ist es nicht mehr, das Ende am Vorgang
// kam aus dem Abgleich (letzter Verlaufseintrag closed_at) und der Status des
// Fremdsystems (oder die Vorgabe des Profils) schließt ihn nicht – dann verliert er es.
func (r *inboundRun) closedUnmapped(ctx context.Context, foreign map[string]string, link *Link, pdhNow map[string]string) (bool, error) {
	if pdhNow["closed_at"] == "" || !r.hasField("closed_at") {
		return false, nil
	}
	for _, m := range r.maps {
		if m.PDHField == "closed_at" {
			return false, nil
		}
	}
	if !isTimeKind(r.curTarget) {
		values, _ := r.complete(foreign)
		if isFinalStatus(normalizeStatus(strings.TrimSpace(values["status"]))) {
			return false, nil
		}
	}
	return r.closedBySync(ctx, link, pdhNow)
}

// closedBySync: das Ende am Vorgang hat der Abgleich aus „Beendet am“ gesetzt.
func (r *inboundRun) closedBySync(ctx context.Context, link *Link, pdhNow map[string]string) (bool, error) {
	if link.RefID == nil || pdhNow["closed_at"] == "" {
		return false, nil
	}
	last, err := syncedClosedAt(ctx, connOf(ctx, r.in.Store.db), historyRef(r.curTarget), *link.RefID)
	if err != nil {
		return false, fmt.Errorf("abgleich: ende lesen: %w", err)
	}
	return last == pdhNow["closed_at"], nil
}

// healFields: Felder, deren Änderung durch eine Person im Verlauf steht (unter welchem Namen).
var healFields = map[string]string{"status": "status", "closed_at": "status", "infrastructure_id": "infrastructure_id", "category_id": "category"}

// healedSeen liefert die gesehenen Fremdwerte für Decide. Bis 0.82.103 galt ein Wert auch
// dann als gesehen, wenn er an einem archivierten Vorgang nicht übernommen wurde
// (Vermerk NoteArchivedSkipped) – danach sähe jeder Lauf „unverändert“, und eine spätere
// Änderung im Fremdsystem hielte den alten PDH-Wert für eine Änderung durch einen
// Benutzer. Für solche Felder gilt der PDH-Wert als zuletzt gesehen – aber nur, wenn ihn
// keine Person gesetzt hat. Das lässt sich nur an Feldern erkennen, deren Änderung von Hand
// im Verlauf steht (healFields); Titel, Beschreibung, Priorität und Termin bleiben, wie sie
// sind. Voraussetzung außerdem: seit dem Vermerk hat niemand den Vorgang geändert
// (archivierte sind schreibgeschützt, sonst updated_at), und das Feld wurde nicht mit
// „PDH-Wert bleibt“ entschieden. Läufe ab 0.82.104 brauchen das nicht (seenAfterSkip).
func (r *inboundRun) healedSeen(ctx context.Context, c candidate, link *Link, pdhNow map[string]string) (map[string]string, error) {
	if link.RefID == nil {
		return link.SeenValues, nil
	}
	var fields []string
	for _, k := range r.inboundFields() {
		if healFields[k] == "" {
			continue
		}
		s, ok := link.SeenValues[k]
		p, f := strings.TrimSpace(pdhNow[k]), strings.TrimSpace(c.mapped[k])
		if !ok || strings.TrimSpace(s) == p || f == p {
			continue
		}
		// Vom Abgleich festgelegter Wert zu einem leeren Fremdwert (Lösungstext,
		// Fälligkeit …): das ist keine ausgelassene Übernahme.
		if w, ok := link.WrittenValues[k]; ok && strings.TrimSpace(w) == p && f == "" {
			continue
		}
		fields = append(fields, k)
	}
	if len(fields) == 0 {
		return link.SeenValues, nil
	}
	kind, ok := archive.KindOf(r.curTarget)
	if !ok {
		return link.SeenValues, nil
	}
	q := connOf(ctx, r.in.Store.db)
	k := archive.Kinds[kind]
	var skipped *time.Time
	var kept, byPerson []string
	if err := q.QueryRow(ctx, `SELECT max(h.created_at) FILTER (WHERE h.action = 'sync' AND h.message = $3),
			COALESCE(array_agg(DISTINCT h.field_name) FILTER (WHERE h.field_name IS NOT NULL AND h.action = 'sync' AND h.message LIKE '%PDH-Wert bleibt'), '{}'),
			COALESCE(array_agg(DISTINCT h.field_name) FILTER (WHERE h.field_name IS NOT NULL AND NOT u.is_bot), '{}')
		FROM record_history h LEFT JOIN users u ON u.id = h.created_by WHERE h.ref_type = $1 AND h.ref_id = $2::uuid`,
		k.HistoryRef, *link.RefID, NoteArchivedSkipped).Scan(&skipped, &kept, &byPerson); err != nil {
		return nil, fmt.Errorf("abgleich: verlauf lesen: %w", err)
	}
	if skipped == nil {
		return link.SeenValues, nil
	}
	// Beim rückwirkenden Anwenden gilt der Stand vor der Zeile (die Zuständigkeit wurde
	// in derselben Transaktion schon nachgefüllt).
	var updated *time.Time
	if r.retro != nil && r.retro.guard != nil {
		if g := r.retro.guard; !g.archived {
			updated = g.updatedAt
		}
	} else if kind != RefDowntime { // Stillstände haben kein updated_at
		if err := q.QueryRow(ctx, `SELECT updated_at FROM `+k.Table+` WHERE id = $1::uuid`, *link.RefID).Scan(&updated); err != nil {
			return nil, fmt.Errorf("abgleich: verlauf lesen: %w", err)
		}
	}
	if updated != nil && updated.After(*skipped) {
		return link.SeenValues, nil
	}
	seen := maps.Clone(link.SeenValues)
	for _, f := range fields {
		if !containsStr(kept, f) && !containsStr(byPerson, healFields[f]) {
			seen[f] = pdhNow[f]
		}
	}
	return seen, nil
}

// seenAfterSkip (normaler Lauf): An einem archivierten Vorgang übernimmt Apply nichts.
// Für diese Felder gilt weiter der PDH-Wert als gesehen, nicht der Fremdwert – so holt
// das rückwirkende Anwenden oder die nächste Änderung nach dem Zurückholen sie nach.
func (r *inboundRun) seenAfterSkip(ctx context.Context, id string, dec Decision, foreign, pdhNow, actual map[string]string) (map[string]string, error) {
	kind, ok := archive.KindOf(r.curTarget)
	if !ok || len(dec.Apply) == 0 {
		return foreign, nil
	}
	var open []string
	for k := range dec.Apply {
		if _, has := foreign[k]; has && actual[k] == pdhNow[k] && strings.TrimSpace(actual[k]) != strings.TrimSpace(foreign[k]) {
			open = append(open, k)
		}
	}
	if len(open) == 0 {
		return foreign, nil
	}
	archived, err := archive.Archived(ctx, connOf(ctx, r.in.Store.db), kind, id)
	if err != nil || !archived {
		return foreign, err
	}
	seen := maps.Clone(foreign)
	for _, k := range open {
		seen[k] = pdhNow[k]
	}
	return seen, nil
}
