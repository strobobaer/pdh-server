package maintenance

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TaskLockPrefix: Vorsatz der Sperre je Wartungsauftrag (neben timecheck.LockPrefix "zeit:").
const TaskLockPrefix = "wartung:"

// ErrTaskNotFound: Die Kennung des Auftrags ist keine gültige Kennung (→ 404 an der Schnittstelle).
var ErrTaskNotFound = inputErr("Auftrag nicht gefunden")

// LockTask sperrt den Auftrag bis zum Ende der Transaktion – auf beiden Servern (Datenbank, nicht Prozess).
// Reihenfolge überall: erst diese Sperre, dann (falls nötig) die Person, dann Zeilen.
// Wer mehrere Aufträge sperrt, nimmt sie nach Kennung sortiert (lockTasksTx).
func LockTask(ctx context.Context, tx pgx.Tx, taskID string) error {
	// kaputte Kennung (auch mit Leerzeichen am Rand): unbekannter Auftrag, kein Datenbankfehler. Geprüft wird
	// genau die Zeichenfolge, mit der der Aufrufer danach weiter abfragt – bereinigen könnte nur er selbst.
	if !uuidRe.MatchString(taskID) {
		return ErrTaskNotFound
	}
	// ::uuid::text: dieselbe Kennung in anderer Schreibweise ergibt dieselbe Sperre
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text || $2::uuid::text, 0))`, TaskLockPrefix, taskID)
	return err
}

// rowsQuerier: Pool oder Transaktion (mehrzeilige Abfragen).
type rowsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// touchedOf: SQL-Ausdruck „am Punkt <a> wurde etwas erfasst“ (Haken, Wert oder Foto).
func touchedOf(a string) string {
	return `(` + a + `.done OR ` + a + `.value <> '' OR EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type = '` +
		RefChecklistResultImage + `' AND a.ref_id = ` + a + `.id))`
}

// untouchedOf: Bedingung „Punkt <a> ist unberührt“ für WHERE-Klauseln (beginnt mit AND).
// PostgreSQL prüft sie bei einer gleichzeitig geänderten Zeile an deren neuer Fassung erneut.
func untouchedOf(a string) string {
	return `AND NOT ` + a + `.done AND ` + a + `.value = ''
		  AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type = '` + RefChecklistResultImage + `' AND a.ref_id = ` + a + `.id)`
}

// untouchedStep: untouchedOf für den Punkt s.
var untouchedStep = untouchedOf("s")

// stepsTouchedTx: am Auftrag wurde schon etwas erfasst (Wert, Haken oder Foto) – gelesen in der Transaktion.
func stepsTouchedTx(ctx context.Context, tx pgx.Tx, taskID string) (bool, error) {
	var touched bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id=$1::uuid AND `+touchedOf("s")+`)`,
		taskID).Scan(&touched)
	return touched, err
}

// openStatuses: nicht abgeschlossene Aufträge (wie Task.IsOpen).
const openStatuses = `('open','in_progress','pending')`

// lockTasksTx sperrt mehrere Aufträge in fester Reihenfolge (nach Kennung) und hält ihre Zeile
// (FOR KEY SHARE: ein gleichzeitiges Löschen wartet). live: noch vorhandene Aufträge,
// untouched: davon die, an denen noch nichts erfasst ist.
func lockTasksTx(ctx context.Context, tx pgx.Tx, ids []string) (live, untouched []string, err error) {
	ids = append([]string(nil), ids...)
	sort.Strings(ids)
	for _, id := range ids {
		if err := LockTask(ctx, tx, id); err != nil {
			return nil, nil, err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT true FROM maintenance_tasks WHERE id=$1::uuid FOR KEY SHARE`, id).Scan(&exists); ignoreNoRows(err) != nil {
			return nil, nil, err
		}
		if !exists {
			continue
		}
		live = append(live, id)
		touched, err := stepsTouchedTx(ctx, tx, id)
		if err != nil {
			return nil, nil, err
		}
		if !touched {
			untouched = append(untouched, id)
		}
	}
	return live, untouched, nil
}

// queryIDs: Kennungen aus einer einspaltigen Abfrage.
func queryIDs(ctx context.Context, q rowsQuerier, sql string, args ...any) ([]string, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// doubleChecklistErr: Ein Auftrag trägt dieselbe Checkliste aus dem Plan und als Zusatz, beide schon
// ausgefüllt (Bestand vor dem Abgleich) – sie lassen sich nicht zu einem Block machen. Statt der
// Datenbankmeldung ein verständlicher Satz.
func doubleChecklistErr(err error, what string) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" && (pe.ConstraintName == "idx_mts_extra_item" || pe.ConstraintName == "idx_mts_plan_item") {
		// Der Rat muss auch bei einem schon erledigten Auftrag ausführbar sein: Abschließen hilft dort nicht (der
		// Altbestand bleibt am Auftrag), auflösen lässt es sich nur in der Datenbank.
		return inputErr(what + ": Ein Auftrag enthält diese Checkliste doppelt – aus dem Plan und zusätzlich angehängt, beide schon ausgefüllt " +
			"(Bestand aus einer älteren Version). Die Checkliste bleibt deshalb vorerst; bitte den Administrator verständigen.")
	}
	return err
}

// stepsSQL: gemeinsamer Anfang aller Abgleich-Anweisungen.
// $1 Auftrag; $2–$6 die fälligen Plan-Checklisten (Kennung, Vorlage, Tausenderblock, Station, Stationsname).
// want: jeder Soll-Punkt mit Reihenfolge und Inhalt aus der Vorlage.
const stepsSQL = `WITH l AS (
		SELECT * FROM unnest($2::uuid[], $3::uuid[], $4::int[], $5::uuid[], $6::text[]) AS l(pcl, tpl, base, infra, iname)),
	want AS (
		SELECT l.pcl, l.tpl, l.infra, l.iname, i.id AS item, t.name AS cname,
			(l.base + ROW_NUMBER() OVER (PARTITION BY l.pcl ORDER BY i.sort_order, i.label))::int AS so,
			i.label, i.description,
			CASE WHEN i.item_type IN ('checkbox','number','text') THEN i.item_type ELSE 'checkbox' END AS itype,
			i.required, i.unit, i.target_value, i.min_value, i.max_value
		FROM l JOIN maintenance_checklist_template_items i ON i.template_id = l.tpl AND i.active
		JOIN maintenance_checklist_templates t ON t.id = l.tpl)
	`

// zusatzOf: Bedingung „Punkt <z> gehört zu einer Zusatz-Checkliste ohne Station, deren Vorlage als
// Plan-Checkliste l ebenfalls ohne Station am Auftrag steht“.
func zusatzOf(z string) string {
	return z + `.task_id = $1::uuid AND ` + z + `.plan_checklist_id IS NULL AND ` + z + `.template_id = l.tpl AND l.infra IS NULL
		AND ` + z + `.station_infra_id IS NULL AND ` + z + `.station_name = '' AND ` + z + `.template_item_id IS NOT NULL`
}

// samePlanItem: Es gibt am Auftrag schon den Plan-Punkt <p> zu l und zum Vorlagenpunkt von <z> (extra: weitere Bedingung).
func samePlanItem(z, p, extra string) string {
	return `EXISTS (SELECT 1 FROM maintenance_task_steps ` + p + ` WHERE ` + p + `.task_id = $1::uuid AND ` + p + `.plan_checklist_id = l.pcl
		AND ` + p + `.template_item_id = ` + z + `.template_item_id ` + extra + `)`
}

// syncState: was der Abgleich an einem Auftrag zu tun hätte.
type syncState struct {
	open    bool  // Plan-Auftrag, nicht abgeschlossen
	touched bool  // am Auftrag ist schon etwas erfasst
	lists   int   // Zahl der fälligen Plan-Checklisten
	args    []any // $1–$6 für stepsSQL
	adopt   bool  // Zusatz-Checkliste geht im Plan auf (oder ein doppelter leerer Punkt fällt weg)
	sync    bool  // Punkte fehlen, sind entfallen, weichen ab, oder Zusatz-Checklisten stehen vor dem Plan
}

func (s syncState) work() bool {
	return s.open && (s.adopt || (!s.touched && s.sync))
}

// wantedSteps liest den Stand des Auftrags. lock: die Auftragszeile mit FOR KEY SHARE halten,
// sonst nur Leseabfragen (geht auch am Spiegel, der nur lesen darf).
func wantedSteps(ctx context.Context, tx pgx.Tx, taskID string, lock bool) (syncState, error) {
	var st syncState
	var planID *string
	var due time.Time
	var status string
	q := `SELECT plan_id::text, due_date, status::text FROM maintenance_tasks WHERE id=$1::uuid`
	if lock {
		// FOR KEY SHARE: ein gleichzeitiges Löschen des Auftrags wartet, bis der Abgleich fertig ist
		// (sonst könnte es die gleich geänderten Punkte sperren, während der Abgleich auf den Auftrag wartet)
		q += ` FOR KEY SHARE`
	}
	if err := tx.QueryRow(ctx, q, taskID).Scan(&planID, &due, &status); err != nil {
		return st, ignoreNoRows(err)
	}
	if planID == nil || status == string(TaskDone) || status == string(TaskSkipped) {
		return st, nil
	}
	st.open = true
	lists, err := dueChecklists(ctx, tx, *planID, due)
	if err != nil {
		return st, err
	}
	st.lists = len(lists)
	pcl := make([]string, 0, len(lists))
	tpl := make([]string, 0, len(lists))
	base := make([]int, 0, len(lists))
	infra := make([]*string, 0, len(lists))
	iname := make([]string, 0, len(lists))
	for k, c := range lists {
		// jede Checkliste in ihrem eigenen Tausenderblock (Reihenfolge wie am Plan);
		// Rundgang: jede Station merkt sich ihre Anlage (Name als Momentaufnahme)
		pcl = append(pcl, c.ID)
		tpl = append(tpl, c.TemplateID)
		base = append(base, (k+1)*1000)
		var in *string
		if c.InfrastructureID != "" {
			v := c.InfrastructureID
			in = &v
		}
		infra = append(infra, in)
		iname = append(iname, c.InfraName)
	}
	st.args = []any{taskID, pcl, tpl, base, infra, iname}
	// $7: Zusatz-Checklisten beginnen hinter dem letzten Plan-Block
	err = tx.QueryRow(ctx, stepsSQL+`SELECT
		EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = $1::uuid AND `+touchedOf("s")+`),
		EXISTS (SELECT 1 FROM maintenance_task_steps z, l WHERE `+zusatzOf("z")+`
			AND NOT (`+touchedOf("z")+` AND `+samePlanItem("z", "p", "AND "+touchedOf("p"))+`)),
		EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = $1::uuid AND s.plan_checklist_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM want w WHERE w.pcl = s.plan_checklist_id AND w.item = s.template_item_id))
		OR EXISTS (SELECT 1 FROM want w WHERE NOT EXISTS (SELECT 1 FROM maintenance_task_steps s
			WHERE s.task_id = $1::uuid AND s.plan_checklist_id = w.pcl AND s.template_item_id = w.item
			  AND (s.sort_order, s.label, s.description, s.item_type, s.required, s.unit, s.target_value, s.min_value, s.max_value,
				   s.checklist_name, s.station_infra_id, s.station_name)
				IS NOT DISTINCT FROM (w.so, w.label, w.description, w.itype, w.required, w.unit, w.target_value, w.min_value, w.max_value,
				   w.cname, w.infra, w.iname)))
		OR EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.task_id = $1::uuid AND s.plan_checklist_id IS NULL AND s.sort_order < $7)`,
		append(st.args, (len(lists)+1)*1000)...).Scan(&st.touched, &st.adopt, &st.sync)
	return st, err
}

// EnsureStepsTx gleicht die Punkte eines offenen Plan-Auftrags mit dem Plan ab (unter LockTask):
// fehlende dazu, entfallene unberührte weg, vorhandene behalten Kennung und Werte. Ist schon etwas
// erfasst (Wert, Haken, Foto), bleibt die Liste wie sie ist. Zusatz-Checklisten (plan_checklist_id NULL)
// bleiben – außer dieselbe Vorlage steht ohne Station auch im Plan: dann gehen ihre Punkte im
// Plan-Block auf (Kennung, Werte, Fotos und version bleiben, auch an einem schon berührten Auftrag).
// Ohne Plan oder abgeschlossen: nichts.
//
// Erst wird nur gelesen; gibt es nichts zu tun, schreibt und sperrt der Abgleich nichts (Spiegel).
// Der Aufrufer hält LockTask in tx. Der Abgleich ändert weder version noch updated_by – er ist kein
// Speichern eines Werts.
func (r *Repository) EnsureStepsTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	if err := r.ensurePlanStepsTx(ctx, tx, taskID); err != nil {
		return err
	}
	return syncMeasureStepsTx(ctx, tx, taskID)
}

// ensurePlanStepsTx: der Abgleich der Plan-Checklisten (siehe EnsureStepsTx).
func (r *Repository) ensurePlanStepsTx(ctx context.Context, tx pgx.Tx, taskID string) error {
	st, err := wantedSteps(ctx, tx, taskID, false)
	if err != nil || !st.work() {
		return err
	}
	// es gibt etwas zu tun: Auftrag halten und unter dieser Sperre neu lesen
	if st, err = wantedSteps(ctx, tx, taskID, true); err != nil || !st.work() {
		return err
	}
	if st.adopt {
		if err := adoptExtraTx(ctx, tx, st.args); err != nil {
			return err
		}
	}
	if st.touched {
		return nil
	}
	// entfallen: Checkliste nicht mehr fällig/nicht mehr am Plan, oder Punkt aus der Vorlage entfernt.
	// Nur unberührte: Speichert jemand gerade (ohne diese Sperre) Wert oder Haken, prüft PostgreSQL
	// die Bedingung an der neuen Fassung der Zeile erneut – der Wert bleibt.
	if _, err := tx.Exec(ctx, stepsSQL+`DELETE FROM maintenance_task_steps s
		WHERE s.task_id = $1::uuid AND s.plan_checklist_id IS NOT NULL `+untouchedStep+`
		  AND NOT EXISTS (SELECT 1 FROM want w WHERE w.pcl = s.plan_checklist_id AND w.item = s.template_item_id)`,
		st.args...); err != nil {
		return err
	}
	// Vorhandene Punkte behalten Kennung und Werte, nur Beschriftung und Reihenfolge folgen dem Plan.
	if _, err := tx.Exec(ctx, stepsSQL+`INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id,
			checklist_name, station_infra_id, station_name, sort_order, label, description, item_type, required, unit,
			target_value, min_value, max_value)
		SELECT $1::uuid, w.pcl, w.tpl, w.item, w.cname, w.infra, w.iname, w.so, w.label, w.description, w.itype,
			w.required, w.unit, w.target_value, w.min_value, w.max_value
		FROM want w
		ON CONFLICT (task_id, plan_checklist_id, template_item_id)
			WHERE plan_checklist_id IS NOT NULL AND template_item_id IS NOT NULL
		DO UPDATE SET sort_order = EXCLUDED.sort_order, label = EXCLUDED.label, description = EXCLUDED.description,
			item_type = EXCLUDED.item_type, required = EXCLUDED.required, unit = EXCLUDED.unit,
			target_value = EXCLUDED.target_value, min_value = EXCLUDED.min_value, max_value = EXCLUDED.max_value,
			checklist_name = EXCLUDED.checklist_name, station_infra_id = EXCLUDED.station_infra_id,
			station_name = EXCLUDED.station_name
		WHERE NOT maintenance_task_steps.done AND maintenance_task_steps.value = ''
		  AND (maintenance_task_steps.sort_order, maintenance_task_steps.label, maintenance_task_steps.description,
			   maintenance_task_steps.item_type, maintenance_task_steps.required, maintenance_task_steps.unit,
			   maintenance_task_steps.target_value, maintenance_task_steps.min_value, maintenance_task_steps.max_value,
			   maintenance_task_steps.checklist_name, maintenance_task_steps.station_infra_id, maintenance_task_steps.station_name)
			IS DISTINCT FROM
			  (EXCLUDED.sort_order, EXCLUDED.label, EXCLUDED.description, EXCLUDED.item_type, EXCLUDED.required, EXCLUDED.unit,
			   EXCLUDED.target_value, EXCLUDED.min_value, EXCLUDED.max_value,
			   EXCLUDED.checklist_name, EXCLUDED.station_infra_id, EXCLUDED.station_name)`,
		st.args...); err != nil {
		return err
	}
	// Zusatz-Checklisten stehen hinter den Plan-Checklisten: Kommt am Plan eine Checkliste dazu,
	// rücken sie blockweise nach hinten (Reihenfolge untereinander bleibt).
	_, err = tx.Exec(ctx, `WITH z AS (SELECT (MIN(sort_order) / 1000) * 1000 AS b FROM maintenance_task_steps
			WHERE task_id = $1::uuid AND plan_checklist_id IS NULL)
		UPDATE maintenance_task_steps s SET sort_order = s.sort_order + ($2 - z.b)
		FROM z WHERE s.task_id = $1::uuid AND s.plan_checklist_id IS NULL AND z.b < $2`,
		taskID, (st.lists+1)*1000)
	return err
}

// Bausteine der Übernahme (adoptExtraTx schreibt sie, StepsView rechnet sie nur nach – beide mit
// denselben Bedingungen, damit Vorschau und Abgleich nie auseinanderlaufen). Alle beziehen sich auf den
// Stand vor der Übernahme:
//
// adoptDropPlan (Punkt s): unberührter Plan-Punkt, zu dem es den Zusatz-Punkt gibt – er fällt weg,
// der Zusatz-Punkt (adoptDropPlanWinner) bleibt.
var adoptDropPlan = `s.task_id = $1::uuid AND s.plan_checklist_id = l.pcl AND l.infra IS NULL ` + untouchedStep + `
	  AND EXISTS (SELECT 1 FROM maintenance_task_steps z WHERE ` + zusatzOf("z") + ` AND z.template_item_id = s.template_item_id)`

var adoptDropPlanWinner = `(SELECT z.id FROM maintenance_task_steps z WHERE ` + zusatzOf("z") +
	` AND z.template_item_id = s.template_item_id ORDER BY z.id LIMIT 1)`

// adoptDropExtra (Punkt z): unberührter Zusatz-Punkt neben einem ausgefüllten Plan-Punkt – er fällt weg,
// der Plan-Punkt (adoptDropExtraWinner) bleibt. (Ein unberührter Plan-Punkt fiele schon mit adoptDropPlan.)
var adoptDropExtra = zusatzOf("z") + ` ` + untouchedOf("z") + ` AND ` + samePlanItem("z", "p", "AND "+touchedOf("p"))

var adoptDropExtraWinner = `(SELECT p.id FROM maintenance_task_steps p WHERE p.task_id = $1::uuid AND p.plan_checklist_id = l.pcl
	  AND p.template_item_id = z.template_item_id AND ` + touchedOf("p") + ` ORDER BY p.id LIMIT 1)`

// adoptMove (Punkt z): Zusatz-Punkt ohne ausgefüllten Plan-Punkt – er wird zum Plan-Punkt von l
// (adoptMoveSO: Reihenfolge aus dem Plan; ein Punkt, der in der Vorlage nicht mehr aktiv ist, behält seine).
var adoptMove = zusatzOf("z") + ` AND NOT ` + samePlanItem("z", "p", "AND "+touchedOf("p"))

const adoptMoveSO = `COALESCE((SELECT w.so FROM want w WHERE w.pcl = l.pcl AND w.item = z.template_item_id), z.sort_order)`

// adoptAliasSQL: Die weggefallene Kennung (d.id) bleibt über app_id_aliases auflösbar und zeigt auf den
// verbleibenden Punkt (d.winner) – wie in Migration 256; ältere Aliase auf sie zeigen danach ebenfalls dorthin.
const adoptAliasSQL = `, ins AS (INSERT INTO app_id_aliases (id, target_type, target_id)
		SELECT d.id, 'maintenance_step', d.winner FROM d WHERE d.winner IS NOT NULL ON CONFLICT (id) DO NOTHING)
	UPDATE app_id_aliases al SET target_id = d.winner FROM d
	WHERE al.target_type = 'maintenance_step' AND al.target_id = d.id AND d.winner IS NOT NULL`

// adoptExtraTx: Eine Zusatz-Checkliste ohne Station, deren Vorlage jetzt auch ohne Station im Plan steht,
// geht im Plan-Block auf – sonst stünde sie doppelt am Auftrag, und das Entfernen aus dem Plan
// (plan_checklist_id ON DELETE SET NULL) stieße an idx_mts_extra_item. Steht ein Punkt in beiden
// Blöcken, fällt der unberührte weg (bei zwei unberührten der Plan-Punkt, die Zusatz-Kennung bleibt);
// tragen beide Werte, bleiben beide stehen. Rundgang-Stationen bleiben getrennt. Die Kennung eines
// weggefallenen Punkts zeigt danach über einen Alias auf den verbleibenden (ResolveStepTx).
func adoptExtraTx(ctx context.Context, tx pgx.Tx, args []any) error {
	if _, err := tx.Exec(ctx, stepsSQL+`, d AS (DELETE FROM maintenance_task_steps s USING l WHERE `+adoptDropPlan+`
			RETURNING s.id, `+adoptDropPlanWinner+` AS winner)`+adoptAliasSQL,
		args...); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, stepsSQL+`, d AS (DELETE FROM maintenance_task_steps z USING l WHERE `+adoptDropExtra+`
			RETURNING z.id, `+adoptDropExtraWinner+` AS winner)`+adoptAliasSQL,
		args...); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, stepsSQL+`UPDATE maintenance_task_steps z SET plan_checklist_id = l.pcl, sort_order = `+adoptMoveSO+`
		FROM l WHERE `+adoptMove,
		args...)
	return err
}

// adoptPlan: was adoptExtraTx am jetzigen Stand täte – ohne zu schreiben (für StepsView).
// drop: Kennungen, die wegfallen; move: Kennung → neue Plan-Checkliste und Reihenfolge.
type adoptMoveTo struct {
	pcl string
	so  int
}

func adoptPlan(ctx context.Context, q rowsQuerier, args []any) (drop map[string]bool, move map[string]adoptMoveTo, err error) {
	drop, move = map[string]bool{}, map[string]adoptMoveTo{}
	ids, err := queryIDs(ctx, q, stepsSQL+`SELECT s.id::text FROM maintenance_task_steps s, l WHERE `+adoptDropPlan+`
		UNION SELECT z.id::text FROM maintenance_task_steps z, l WHERE `+adoptDropExtra, args...)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		drop[id] = true
	}
	rows, err := q.Query(ctx, stepsSQL+`SELECT z.id::text, l.pcl::text, `+adoptMoveSO+` FROM maintenance_task_steps z, l WHERE `+adoptMove, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var m adoptMoveTo
		if err := rows.Scan(&id, &m.pcl, &m.so); err != nil {
			return nil, nil, err
		}
		move[id] = m
	}
	return drop, move, rows.Err()
}

// wantRow: ein Soll-Punkt aus stepsSQL (want).
type wantRow struct {
	pcl, tpl, item, cname, infra, iname string
	so                                  int
	label, description, itype, unit     string
	required                            bool
	target, min, max                    *float64
}

// wantList: die Sollliste (want) des Auftrags, in der Reihenfolge des Plans.
func wantList(ctx context.Context, q rowsQuerier, args []any) ([]wantRow, error) {
	rows, err := q.Query(ctx, stepsSQL+`SELECT w.pcl::text, w.tpl::text, w.item::text, w.cname, COALESCE(w.infra::text,''), w.iname, w.so,
			w.label, w.description, w.itype, w.unit, w.required, w.target_value::float8, w.min_value::float8, w.max_value::float8
		FROM want w WHERE $1::uuid IS NOT NULL ORDER BY w.so, w.label`, args...) // $1 nur, damit alle Parameter einen Typ haben
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []wantRow{}
	for rows.Next() {
		var w wantRow
		if err := rows.Scan(&w.pcl, &w.tpl, &w.item, &w.cname, &w.infra, &w.iname, &w.so,
			&w.label, &w.description, &w.itype, &w.unit, &w.required, &w.target, &w.min, &w.max); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// EnsureSteps: eigene Transaktion. Erst nur lesen (ohne Sperre); nur wenn es etwas abzugleichen gibt,
// LockTask + EnsureStepsTx.
func (r *Repository) EnsureSteps(ctx context.Context, taskID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	st, err := wantedSteps(ctx, tx, taskID, false)
	if err != nil {
		return err
	}
	md, err := measureWork(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if !st.work() && !md.work() {
		return tx.Commit(ctx)
	}
	if err := LockTask(ctx, tx, taskID); err != nil {
		return err
	}
	if err := r.EnsureStepsTx(ctx, tx, taskID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
