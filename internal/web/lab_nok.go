package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/internal/core/origin"
	"pdh/internal/modules/tickets"
)

// Labor: Folgen eines n.i.O.-Ergebnisses (Schalter am Prüfplan, fest kopiert am Auftrag) – Warnhinweis an der Anlage,
// Nachprüfung, Nachricht und das vorgeschlagene Ticket. Das PDH legt nie von selbst ein Ticket an: Eine Person bestätigt es.
// Dazu der Reiter „Laborprüfungen“ der Anlage (nur neuer Rahmen).

const labOriginLabel = "Labor n.i.O."

// labRootSQL: der Ursprungsauftrag einer Reihe von Nachprüfungen.
func labRootSQL(a string) string { return `COALESCE(` + a + `.origin_order_id, ` + a + `.id)` }

// labFamilySQL: Auftrag b gehört zur selben Reihe wie a (ohne a selbst).
func labFamilySQL(a, b string) string {
	return b + `.id <> ` + a + `.id AND (` + b + `.id = ` + labRootSQL(a) + ` OR ` + b + `.origin_order_id = ` + labRootSQL(a) + `)`
}

// labWarnSQL: der Auftrag warnt – n.i.O. bewertet, Warnhinweis gewünscht und in der Reihe nichts später bewertet
// (warn_settled: das spätere i.O. wurde gelöscht, die Warnung bleibt erledigt).
func labWarnSQL(a string) string {
	return `(` + a + `.status = 'done' AND ` + a + `.result = 'nok' AND ` + a + `.on_nok_warn AND NOT ` + a + `.warn_settled AND NOT EXISTS (SELECT 1 FROM lab_orders lw WHERE ` +
		labFamilySQL(a, "lw") + ` AND lw.status = 'done' AND lw.evaluated_at > ` + a + `.evaluated_at))`
}

// labFamilyOpenSQL: in der Reihe ist noch ein anderer Auftrag offen (also schon eine Nachprüfung unterwegs).
func labFamilyOpenSQL(a string) string {
	return `EXISTS (SELECT 1 FROM lab_orders lf WHERE ` + labFamilySQL(a, "lf") + ` AND lf.status NOT IN ('done', 'rejected'))`
}

// labSettledSQL: das letzte Ergebnis der Reihe ist i.O. – dann braucht ein früheres n.i.O. keine Nachprüfung mehr. Das gilt
// auch, wenn dieses i.O. gelöscht wurde (warn_settled).
func labSettledSQL(a string) string {
	return `(` + a + `.warn_settled OR COALESCE((SELECT ls.result = 'ok' FROM lab_orders ls WHERE (ls.id = ` + labRootSQL(a) + ` OR ls.origin_order_id = ` + labRootSQL(a) + `)
		AND ls.status = 'done' ORDER BY ls.evaluated_at DESC NULLS LAST, ls.created_at DESC LIMIT 1), false))`
}

// labRecheckTx legt zu einem n.i.O. bewerteten Auftrag die Nachprüfung an: gleiche Merkmale, Abteilung und Folgen, Probe
// angefordert, samt Verlauf und Nachricht. creator = Anleger ("" = das PDH), actor = handelnde Person. why: warum keine
// entsteht. Der Aufrufer hält den Auftrag gesperrt.
func labRecheckTx(ctx context.Context, tx pgx.Tx, id, creator, actor string) (newID, number, why string, err error) {
	// Sperre am Ursprung: nie zwei Nachprüfungen gleichzeitig
	var root string
	if err = tx.QueryRow(ctx, `SELECT `+labRootSQL("o")+`::text FROM lab_orders o WHERE o.id = $1::uuid`, id).Scan(&root); err != nil {
		return
	}
	if _, err = tx.Exec(ctx, `SELECT 1 FROM lab_orders WHERE id = $1::uuid FOR UPDATE`, root); err != nil {
		return
	}
	var open, settled bool
	if err = tx.QueryRow(ctx, `SELECT `+labFamilyOpenSQL("o")+`, `+labSettledSQL("o")+` FROM lab_orders o WHERE o.id = $1::uuid`, id).Scan(&open, &settled); err != nil {
		return
	}
	switch {
	case open:
		return "", "", "Zu diesem Auftrag läuft schon eine Nachprüfung.", nil
	case settled:
		return "", "", "Eine spätere Prüfung dieser Reihe ist i.O. – eine Nachprüfung ist nicht mehr nötig.", nil
	}
	err = tx.QueryRow(ctx, `INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id, dept_ids, pieces, charge, four_eyes, eval_mode, min_cpk, drive_id, drive_subfolder,
			created_by, updated_by, status, trig, origin_order_id, sample_group_id, sample_department_id, lab_group_id,
			on_nok_ticket, on_nok_warn, on_nok_recheck, on_nok_notify)
		SELECT o.plan_id, o.plan_name, o.title, o.infrastructure_id, o.dept_ids, o.pieces, o.charge, o.four_eyes, o.eval_mode, o.min_cpk, o.drive_id, o.drive_subfolder,
			NULLIF($2,'')::uuid, NULLIF($2,'')::uuid, 'requested', 'recheck', $3::uuid, o.sample_group_id, o.sample_department_id, o.lab_group_id,
			o.on_nok_ticket, o.on_nok_warn, o.on_nok_recheck, o.on_nok_notify
		FROM lab_orders o WHERE o.id = $1::uuid RETURNING id::text, number`, id, creator, root).Scan(&newID, &number)
	if err != nil {
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO lab_order_features (order_id, position, key, name, kind, unit, nominal, lower_limit, upper_limit, decimals, formula, gauge_required, eval_mode, source_mapping_id)
		SELECT $1::uuid, position, key, name, kind, unit, nominal, lower_limit, upper_limit, decimals, formula, gauge_required, eval_mode, source_mapping_id
		FROM lab_order_features WHERE order_id = $2::uuid`, newID, id); err != nil {
		return
	}
	// Im Verlauf ohne die Nummer des anderen Auftrags: Den nennt die Karte „Ablauf“, und nur, wer ihn sehen darf.
	if err = writeHistory(ctx, tx, labOrderRef, id, "recheck", "", "", "", "Nachprüfung angelegt", actor); err != nil {
		return
	}
	if err = writeHistory(ctx, tx, labOrderRef, newID, "created", "", "", "", "Prüfauftrag "+number+" angelegt", actor); err != nil {
		return
	}
	err = labNoticeAdd(ctx, tx, newID, "ask", actor)
	return
}

// labBeforeDelete bereitet das Löschen vor: Die Nachprüfungen eines Ursprungsauftrags bleiben eine Reihe (die älteste wird
// ihr Anfang), und eine Warnung, die dieser Auftrag mit i.O. beendet hat, bleibt erledigt. Der Aufrufer hält erst die
// Nachprüfungen, dann den Auftrag gesperrt – wie beim Anlegen einer Nachprüfung.
func labBeforeDelete(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `UPDATE lab_orders x SET warn_settled = true FROM lab_orders o WHERE o.id = $1::uuid AND `+labFamilySQL("o", "x")+`
		AND x.status = 'done' AND x.result = 'nok' AND NOT x.warn_settled AND o.status = 'done' AND o.result = 'ok' AND o.evaluated_at > x.evaluated_at`, id); err != nil {
		return err
	}
	var first string
	err := tx.QueryRow(ctx, `SELECT id::text FROM lab_orders WHERE origin_order_id = $1::uuid ORDER BY created_at, id LIMIT 1`, id).Scan(&first)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE lab_orders SET origin_order_id = CASE WHEN id = $2::uuid THEN NULL ELSE $2::uuid END WHERE origin_order_id = $1::uuid`, id, first)
	}
	return err
}

// LabRecheckWeb: POST /lab/{id}/recheck – Nachprüfung von Hand anlegen.
func (h *Handler) LabRecheckWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabTest, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	var next, number, refuse string
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		l, err := labLock(ctx, tx, id)
		if err != nil {
			return err
		}
		if !h.labCan(r, permLabTest, id) {
			refuse = "Keine Berechtigung"
			return nil
		}
		if l.Status != "done" || l.Result != "nok" {
			refuse = "Eine Nachprüfung gibt es nur zu einem n.i.O. bewerteten Auftrag."
			return nil
		}
		next, number, refuse, err = labRecheckTx(ctx, tx, id, uid, uid)
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
		return
	case err != nil:
		componentLog("labor").Error().Err(err).Msg("nachprüfung anlegen")
		labBack(w, r, id, "", "", plainErr(err))
		return
	case refuse != "":
		labBack(w, r, id, "", "", refuse)
		return
	}
	labBack(w, r, next, "", "Nachprüfung "+number+" angelegt. Probe angefordert"+h.labSendNotices(next).Ask(), "")
}

// labMayTicket: Ticket aus dem Ergebnis – wer prüft, die Anlage sieht und dort Tickets sieht oder bearbeitet.
func (h *Handler) labMayTicket(r *http.Request, id, infra string) bool {
	return h.tickets != nil && infra != "" && h.labCan(r, permLabTest, id) && h.canViewRec(r, "infrastructure", infra) &&
		(h.hasPermRec(r, "tickets.view", "infrastructure", infra) || h.hasPermRec(r, "tickets.edit", "infrastructure", infra))
}

// labTicketText: Beschreibung des Tickets – die Merkmale, die nicht in Ordnung sind.
func labTicketText(f labFlowRec, charge string, out lab.Outcome) string {
	var b strings.Builder
	b.WriteString("Die Laborprüfung " + f.Number + " ist n.i.O.")
	if charge != "" {
		b.WriteString("\nCharge: " + charge)
	}
	for _, v := range labVerdictViews(out) {
		if v.Class != "b-red" {
			continue
		}
		line := "\n– " + v.Name
		if v.Mean != "" {
			line += ": Mittelwert " + strings.TrimSpace(v.Mean+" "+v.Unit)
		}
		if v.Lower != "" || v.Upper != "" {
			line += " (Grenzen " + v.Lower + " … " + v.Upper + ")"
		}
		b.WriteString(line)
	}
	return b.String()
}

// LabTicketWeb: POST /lab/{id}/ticket – das vorgeschlagene Ticket anlegen (einmal je Auftrag).
func (h *Handler) LabTicketWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabTest, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	var t *tickets.Ticket
	refuse, forbidden := "", false
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		l, err := labLock(ctx, tx, id)
		if err != nil {
			return err
		}
		f, err := loadLabFlow(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case !h.labMayTicket(r, id, f.InfraID):
			forbidden = true
			return nil
		case l.Status != "done" || l.Result != "nok":
			refuse = "Ein Ticket gibt es nur zu einem n.i.O. bewerteten Auftrag."
			return nil
		case !f.OnTicket:
			refuse = "Am Prüfplan ist das Ticket bei n.i.O. abgeschaltet."
			return nil
		case f.Ticket != "":
			refuse = "Zu diesem Auftrag gibt es schon ein Ticket."
			return nil
		}
		feats, err := loadLabFeatures(ctx, tx, "lab_order_features", "order_id", id)
		if err != nil {
			return err
		}
		vs, err := loadLabValues(ctx, tx, id, feats, l.Pieces)
		if err != nil {
			return err
		}
		o, err := loadLabOrderTx(ctx, tx, id)
		if err != nil {
			return err
		}
		title := "Prüfung n.i.O.: " + f.Title
		if rs := []rune(title); len(rs) > 200 {
			title = string(rs[:200])
		}
		in := &tickets.CreateInput{Title: title, Description: labTicketText(f, o.Charge, lab.Evaluate(feats, l.Pieces, vs.Cells, l.EvalMode, l.MinCpk)),
			Priority: tickets.PriorityMedium, InfrastructureID: &f.InfraID, Origin: origin.Web, OriginLabel: labOriginLabel}
		resp, err := nokAssignee(ctx, tx, f.InfraID)
		if err != nil {
			return err
		}
		if resp != "" {
			in.AssignedTo = &resp
		}
		if t, err = h.tickets.CreateInTx(ctx, tx, in, uid); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE lab_orders SET ticket_id = $2::uuid, updated_at = NOW(), updated_by = NULLIF($3,'')::uuid WHERE id = $1::uuid`, id, t.ID, uid); err != nil {
			return err
		}
		return writeHistory(ctx, tx, labOrderRef, id, "ticket", "", "", "", "Ticket angelegt", uid) // die Nummer nennt die Karte „Ablauf“
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case err != nil:
		componentLog("labor").Error().Err(err).Msg("ticket anlegen")
		labBack(w, r, id, "", "", plainErr(err))
	case forbidden:
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
	case refuse != "":
		labBack(w, r, id, "", "", refuse)
	default:
		h.tickets.AfterCreate(t)
		labBack(w, r, id, "", "Ticket "+vorgNr("ticket", t.Number)+" angelegt", "")
	}
}

// ── Leitstand ────────────────────────────────────────────

// BoardLabWarning: ein Warnhinweis auf der Tafel.
type BoardLabWarning struct {
	Number string `json:"number"`
	Title  string `json:"title"`
	Infra  string `json:"infra"`
	URL    string `json:"url"`
}

const labBoardLimit = 12

// boardLabWarnings: Warnhinweise für die angemeldete Person. Ein Leitstand mit Abteilung zeigt nur die seiner Abteilung
// samt Unterabteilungen, einer mit Gruppe die, deren Laborgruppe diese Gruppe ist.
func (h *Handler) boardLabWarnings(r *http.Request, b *leitstand) []BoardLabWarning {
	u := h.sessionUser(r)
	if u == nil || h.db == nil {
		return nil
	}
	ur, ok := h.toolingAsUser(adminActorCtx(r, u), u.ID) // die Stammabteilung eines Administrators gilt auch hier
	if !ok || !h.hasPerm(ur, permLabView) {
		return nil
	}
	rows, err := h.labRowsAt(ur, h.requestLang(r), labBoardCond(b), labBoardLimit, nil)
	if err != nil {
		componentLog("leitstand").Error().Err(err).Msg("warnhinweise aus dem labor")
		return nil
	}
	var out []BoardLabWarning
	for _, o := range rows {
		out = append(out, BoardLabWarning{Number: o.Number, Title: o.Title, Infra: o.InfraPath, URL: "/lab/" + o.ID})
	}
	return out
}

// boardLabHints: dieselben Warnhinweise ohne Anmeldung – nur der Name der Anlage, je Anlage einer (zwei gleichnamige
// ergeben zwei), nie ihr Ort im Anlagenbaum, Auftrag, Nummer, Werte, Personen
// oder eine Kennung (Anwender 01.01.2027). sc ist die Sicht der leeren Person: Anlagen im Bau fehlen. Bei einem Fehler nichts.
func (h *Handler) boardLabHints(ctx context.Context, b *leitstand, sc *deptScope) []string {
	if h.db == nil {
		return nil
	}
	lock, args := sightLockExpr(sc, "tree.id", 0)
	if lock != "" {
		lock = " AND " + lock
	}
	rows, err := h.db.Query(ctx, `WITH RECURSIVE tree AS (
			SELECT id, name::text FROM infrastructure WHERE parent_id IS NULL AND active AND hidden_at IS NULL
			UNION ALL SELECT i.id, i.name::text FROM infrastructure i JOIN tree ON i.parent_id = tree.id WHERE i.active AND i.hidden_at IS NULL)
		SELECT name FROM (SELECT DISTINCT tree.id, tree.name FROM tree JOIN lab_orders o ON o.infrastructure_id = tree.id WHERE TRUE`+labBoardCond(b)+lock+`
		) x ORDER BY name, id LIMIT `+strconv.Itoa(labBoardLimit), args...)
	var out []string
	if err == nil {
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		componentLog("leitstand").Error().Err(err).Msg("hinweise aus dem labor")
		return nil
	}
	return out
}

// labBoardCond: welche Warnhinweise ein Leitstand zeigt (Alias o).
func labBoardCond(b *leitstand) string {
	cond := ` AND ` + labWarnSQL("o")
	if b != nil {
		var parts []string
		if bareUUIDRe.MatchString(b.DepartmentID) {
			parts = append(parts, `o.dept_ids && ARRAY(WITH RECURSIVE sub AS (SELECT id FROM departments WHERE id = '`+b.DepartmentID+`'::uuid
				UNION SELECT d.id FROM departments d JOIN sub s ON d.parent_id = s.id) SELECT id FROM sub)`)
		}
		if bareUUIDRe.MatchString(b.GroupID) {
			parts = append(parts, `o.lab_group_id = '`+b.GroupID+`'::uuid`)
		}
		if len(parts) > 0 {
			cond += ` AND (` + strings.Join(parts, " OR ") + `)`
		}
	}
	return cond
}

// ── Anlagen-Historie ──────────────────────────────────────

const labHistoryDept = "lab@"

// labHistoryKinds: Arten für die Anlagen-Historie – die Art selbst und die Abteilungen, in denen die Person Prüfungen
// sieht (lab@* = überall). Nur neuer Rahmen; bei einem Fehler nichts.
func (h *Handler) labHistoryKinds(r *http.Request) []string {
	if h.db == nil || !h.hasPerm(r, permLabView) || !h.newFrameFor(r) {
		return nil
	}
	sight, err := h.labSight(r)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("abteilungen für labor")
		return nil
	}
	if sight.None() {
		return nil
	}
	ids, _ := sight.Arg().([]string)
	if ids == nil {
		return []string{labOrderRef, labHistoryDept + "*"}
	}
	out := []string{labOrderRef}
	for _, id := range ids {
		out = append(out, labHistoryDept+id)
	}
	return out
}

// labHistoryStatus: Zustand bzw. Ergebnis eines Prüfauftrags in der Historie („lab_…“).
func labHistoryStatus(s string) (label, class string) {
	s = strings.TrimPrefix(s, "lab_")
	switch s {
	case "ok":
		return labResultLabels[s], "b-green"
	case "nok":
		return labResultLabels[s], "b-red"
	}
	return labStatusLabels[s], labStatusClass[s]
}

// labHistoryCond: die Sicht dazu als Bedingung zu lo. Die Kennungen stammen aus der Datenbank und werden trotzdem geprüft.
func labHistoryCond(allowed []string) string {
	var q []string
	for _, k := range allowed {
		id, ok := strings.CutPrefix(k, labHistoryDept)
		switch {
		case ok && id == "*":
			return "TRUE"
		case ok && bareUUIDRe.MatchString(id):
			q = append(q, "'"+id+"'")
		}
	}
	return "lo.dept_ids && ARRAY[" + strings.Join(q, ",") + "]::uuid[]"
}

// ── Anlage ──────────────────────────────────────────────

const labInfraLimit = 50

// labWarnRow: ein Warnhinweis bzw. eine Zeile des Anlagenreiters.
type labWarnRow struct {
	labOrderRec
	Warn bool
}

type labInfraData struct {
	Lang, InfraID string
	Rows, Warns   []labWarnRow
	More          bool
	CanApply      bool
	CanNew        bool
	Err           string
}

func (d labInfraData) Language() string { return d.Lang }

// infraLabTab: Reiter „Laborprüfungen“ – wer hier Prüfungen sieht.
func (h *Handler) infraLabTab(r *http.Request, id string) bool {
	return h.db != nil && h.hasPermRec(r, permLabView, "infrastructure", id)
}

// labRowsAt: sichtbare Aufträge der Anlagen ids, neueste zuerst; cond = weitere Bedingung zu o,
// ids nil = alle Anlagen, order = andere Reihenfolge.
func (h *Handler) labRowsAt(r *http.Request, lang, cond string, limit int, ids []string, order ...string) ([]labWarnRow, error) {
	sight, err := h.labSight(r)
	if err != nil {
		return nil, err
	}
	by := "o.created_at DESC, o.number DESC"
	if len(order) > 0 {
		by = order[0]
	}
	args := []any{sight.Arg(), ids, limit}
	where := labOrderVisibleSQL("o", 1) + ` AND ($2::uuid[] IS NULL OR o.infrastructure_id = ANY($2::uuid[]))` + cond
	if c, a := sightLockCond(h.labLockScope(r), "o", len(args)); c != "" {
		where += " AND " + c
		args = append(args, a...)
	}
	rows, err := h.db.Query(r.Context(), strings.Replace(labSelect, "SELECT ", "SELECT "+labWarnSQL("o")+", ", 1)+` WHERE `+where+` ORDER BY `+by+` LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []labWarnRow
	for rows.Next() {
		var x labWarnRow
		if x.labOrderRec, err = scanLabOrder(labWarnScan{rows, &x.Warn}); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	paths := h.labPlacesFor(r.Context(), sight, h.infraTreeFor(r)).shownPaths(lang)
	for i := range out {
		out[i].InfraPath = paths[out[i].InfraID]
	}
	return out, nil
}

// labWarnScan: eine Spalte vor denen von scanLabOrder.
type labWarnScan struct {
	row  pgxRowScanner
	warn *bool
}

func (s labWarnScan) Scan(dest ...any) error { return s.row.Scan(append([]any{s.warn}, dest...)...) }

// InfraLabWeb: GET /infrastructure/{id}/labor – Prüfungen der Anlage samt Unteranlagen.
func (h *Handler) InfraLabWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	if !bareUUIDRe.MatchString(id) || !h.infraLabTab(r, id) || !h.canViewRec(r, "infrastructure", id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := labInfraData{Lang: lang, InfraID: id, CanApply: h.hasPermRec(r, permLabRequest, "infrastructure", id), CanNew: h.hasPermRec(r, permLabTest, "infrastructure", id)}
	ids := []string{}
	for x := range infraSubtreeIDs(h.infraTreeFor(r), id) {
		ids = append(ids, x)
	}
	var err error
	if d.Warns, err = h.labRowsAt(r, lang, ` AND `+labWarnSQL("o"), labInfraLimit, ids); err == nil {
		d.Rows, err = h.labRowsAt(r, lang, "", labInfraLimit+1, ids)
	}
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("prüfungen der anlage laden")
		d.Err = tr(lang, "Die Prüfaufträge konnten nicht geladen werden.")
	}
	if len(d.Rows) > labInfraLimit {
		d.Rows, d.More = d.Rows[:labInfraLimit], true
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "lab-infra", d)
}
