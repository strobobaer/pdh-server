package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/pkg/database"
)

// Labor: Werte erfassen (von Hand und per CSV/Excel), Rechnen und Grenzen prüfen (lab.go beschreibt das Ganze).

// labQuerier: Pool und Transaktion können beide fragen.
type labQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// loadLabFeatures: die Merkmale eines Plans (table lab_plan_features, col plan_id) oder Auftrags
// (lab_order_features, order_id) in der Reihenfolge des Plans.
func loadLabFeatures(ctx context.Context, q labQuerier, table, col, id string) ([]lab.Feature, error) {
	rows, err := q.Query(ctx, `SELECT id::text, key, name, kind, unit, nominal, lower_limit, upper_limit, decimals, formula, gauge_required, eval_mode, COALESCE(source_mapping_id::text, '')
		FROM `+table+` WHERE `+col+` = $1::uuid ORDER BY position, name`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lab.Feature
	for rows.Next() {
		var f lab.Feature
		if err := rows.Scan(&f.ID, &f.Key, &f.Name, &f.Kind, &f.Unit, &f.Nominal, &f.Lower, &f.Upper, &f.Decimals, &f.Formula, &f.GaugeRequired, &f.Mode, &f.Source); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// labValueSet: gespeicherte Werte eines Auftrags, je Kürzel nach Stück (Index = Stück − 1).
type labValueSet struct {
	Cells map[string][]lab.Cell
	Gauge map[string][]string
	Count int
}

func loadLabValues(ctx context.Context, q labQuerier, orderID string, feats []lab.Feature, pieces int) (labValueSet, error) {
	vs := labValueSet{Cells: map[string][]lab.Cell{}, Gauge: map[string][]string{}}
	for _, f := range feats {
		vs.Cells[f.Key] = make([]lab.Cell, pieces)
		vs.Gauge[f.Key] = make([]string, pieces)
	}
	rows, err := q.Query(ctx, `SELECT f.key, v.piece, v.raw, v.num, v.ok, v.error, v.gauge_number
		FROM lab_values v JOIN lab_order_features f ON f.id = v.feature_id WHERE v.order_id = $1::uuid`, orderID)
	if err != nil {
		return vs, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw, errText, gauge string
		var piece int
		var num *float64
		var ok *bool
		if err := rows.Scan(&key, &piece, &raw, &num, &ok, &errText, &gauge); err != nil {
			return vs, err
		}
		if piece < 1 || piece > pieces || vs.Cells[key] == nil {
			continue
		}
		vs.Cells[key][piece-1] = lab.Cell{Num: num, OK: ok, Raw: raw, Err: errText}
		vs.Gauge[key][piece-1] = gauge
		vs.Count++
	}
	return vs, rows.Err()
}

// labItem: ein einzugebender Wert (Stück, Kürzel, Text, Messmittel-Nummer). Leerer Text löscht den Wert.
type labItem struct {
	Piece           int
	Key, Raw, Gauge string
	// Keep: das Messmittel dieser Zelle bleibt, wie es gespeichert ist (reine Wertkorrektur) – es wird
	// dann nicht neu geprüft, auch wenn es inzwischen gesperrt oder nicht mehr sichtbar ist.
	Keep bool
	// Source, SourceAt: Herkunft dieses Werts, wenn sie von der des Speicherns abweicht („conn“: aus einer Verbindung).
	Source   string
	SourceAt *time.Time
}

// labGaugeOK: darf mit diesem Messmittel gemessen werden? Gesperrt (Frist abgelaufen), extern oder
// ausgemustert nicht. Ausgegebene Messmittel schon: gemessen wird ja mit ihnen.
func labGaugeOK(status string, next *time.Time, today time.Time) string {
	switch {
	case status == "retired":
		return "ist ausgemustert"
	case status == "external":
		return "ist bei der Kalibrierstelle"
	case next != nil && next.Before(today):
		return "ist gesperrt (Kalibrierfrist am " + next.Format("02.01.2006") + " abgelaufen)"
	}
	return ""
}

type labGaugeRef struct{ ID, Number string }

// labKeepGauge: ist gn das schon bei diesem Stück gespeicherte Messmittel? Dann kommt es unverändert
// in out (true), sonst muss es wie ein neu gewähltes geprüft werden.
func labKeepGauge(ctx context.Context, q pgx.Tx, orderID, featureID string, piece int, gn string, out *labGaugeRef) bool {
	var gid, gnum string
	if err := q.QueryRow(ctx, `SELECT COALESCE(gauge_id::text,''), gauge_number FROM lab_values
		WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = $3`, orderID, featureID, piece).Scan(&gid, &gnum); err != nil {
		return false
	}
	if !strings.EqualFold(gnum, gn) {
		return false
	}
	*out = labGaugeRef{ID: gid, Number: gnum}
	return true
}

// labGaugeSight: darf die Person dieses Messmittel sehen (Recht und Abteilung wie die Messmittel-Seite)?
type labGaugeSight func(gaugeID string) bool

// labFindGauge: Messmittel nach Nummer (MM-00001) oder Nummer ohne Vorsatz; die Meldung ist leer, wenn es
// benutzt werden darf. Ein Messmittel, das die Person nicht sehen darf, gilt als nicht vorhanden.
func labFindGauge(ctx context.Context, q labQuerier, number string, today time.Time, may labGaugeSight) (labGaugeRef, string) {
	number = strings.TrimSpace(number)
	var g labGaugeRef
	rows, err := q.Query(ctx, `SELECT id::text, number, status, next_due FROM gauges
		WHERE upper(number) = upper($1) AND hidden_at IS NULL AND active`, number)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("messmittel suchen")
		return g, "Das Messmittel konnte gerade nicht geprüft werden"
	}
	defer rows.Close()
	if !rows.Next() {
		return g, "Messmittel „" + number + "“ gibt es nicht"
	}
	var status string
	var next *time.Time
	if err := rows.Scan(&g.ID, &g.Number, &status, &next); err != nil {
		return g, "Das Messmittel konnte gerade nicht geprüft werden"
	}
	if may != nil && !may(g.ID) {
		return labGaugeRef{}, "Messmittel „" + number + "“ gibt es nicht"
	}
	if why := labGaugeOK(status, next, today); why != "" {
		return labGaugeRef{}, "Messmittel " + g.Number + " " + why
	}
	return g, ""
}

// labWriteValues speichert Werte in der Transaktion tx und rechnet danach die berechneten Merkmale der
// betroffenen Stücke neu. Erst werden alle Eingaben geprüft (Zahl lesen, Messmittel-Pflicht, gesperrtes
// Messmittel); gibt es einen Fehler, wird nichts geschrieben und die Meldungen kommen zurück.
func labWriteValues(ctx context.Context, tx pgx.Tx, orderID string, feats []lab.Feature, pieces int, items []labItem, source, uid string, may labGaugeSight) (int, []string) {
	byKey := map[string]lab.Feature{}
	for _, f := range feats {
		byKey[f.Key] = f
	}
	type pending struct {
		item  labItem
		f     lab.Feature
		num   *float64
		ok    *bool
		raw   string
		gauge labGaugeRef
	}
	var errs []string
	addErr := func(format string, a ...any) {
		if len(errs) < 20 {
			errs = append(errs, fmt.Sprintf(format, a...))
		}
	}
	gauges := map[string]labGaugeRef{}
	gaugeErr := map[string]string{}
	today := gaugeToday()
	var write []pending
	var del []pending
	for _, it := range items {
		f, ok := byKey[it.Key]
		switch {
		case !ok:
			addErr("Merkmal „%s“ gibt es in diesem Auftrag nicht", it.Key)
			continue
		case f.Kind == lab.KindCalc:
			addErr("„%s“ wird berechnet und kann nicht eingegeben werden", f.Name)
			continue
		case it.Piece < 1 || it.Piece > pieces:
			addErr("Stück %d liegt außerhalb der %d Stücke dieses Auftrags", it.Piece, pieces)
			continue
		}
		raw := strings.TrimSpace(it.Raw)
		p := pending{item: it, f: f, raw: raw}
		if raw == "" {
			del = append(del, p)
			continue
		}
		switch f.Kind {
		case lab.KindMeasure:
			v, err := lab.ParseNumber(raw)
			if err != nil {
				addErr("Stück %d, %s: „%s“ ist keine Zahl", it.Piece, f.Name, raw)
				continue
			}
			p.num = &v
		case lab.KindPassFail:
			v, err := lab.ParsePassFail(raw)
			if err != nil {
				addErr("Stück %d, %s: „%s“ ist weder i.O. noch n.i.O.", it.Piece, f.Name, raw)
				continue
			}
			p.ok = &v
		default:
			if len([]rune(raw)) > 500 {
				addErr("Stück %d, %s: Der Text ist zu lang (höchstens 500 Zeichen)", it.Piece, f.Name)
				continue
			}
		}
		if f.Kind == lab.KindMeasure {
			gn := strings.TrimSpace(it.Gauge)
			switch {
			case gn == "" && f.GaugeRequired:
				addErr("Stück %d, %s: Das Messmittel fehlt", it.Piece, f.Name)
				continue
			case gn != "" && it.Keep && labKeepGauge(ctx, tx, orderID, f.ID, it.Piece, gn, &p.gauge):
				// reine Wertkorrektur: das gespeicherte Messmittel dieses Stücks bleibt ohne neue Prüfung
			case gn != "":
				k := strings.ToUpper(gn)
				if _, seen := gauges[k]; !seen && gaugeErr[k] == "" {
					g, msg := labFindGauge(ctx, tx, gn, today, may)
					gauges[k], gaugeErr[k] = g, msg
				}
				if msg := gaugeErr[k]; msg != "" {
					addErr("Stück %d, %s: %s", it.Piece, f.Name, msg)
					continue
				}
				p.gauge = gauges[k]
			}
		}
		write = append(write, p)
	}
	if len(errs) > 0 {
		return 0, errs
	}
	affected := map[int]bool{}
	for _, p := range write {
		var within *bool
		if p.num != nil {
			w := lab.Within(*p.num, p.f.Lower, p.f.Upper)
			within = &w
		}
		raw := p.raw
		if p.num != nil {
			raw = strconv.FormatFloat(*p.num, 'f', -1, 64)
		}
		src := source
		if p.item.Source != "" {
			src = p.item.Source
		}
		if _, err := tx.Exec(ctx, `INSERT INTO lab_values (order_id, feature_id, piece, raw, num, ok, within, error, gauge_id, gauge_number, source, updated_by, source_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, '', NULLIF($8,'')::uuid, $9, $10, NULLIF($11,'')::uuid, $12)
			ON CONFLICT (order_id, feature_id, piece) DO UPDATE SET raw = EXCLUDED.raw, num = EXCLUDED.num, ok = EXCLUDED.ok,
				within = EXCLUDED.within, error = '', gauge_id = EXCLUDED.gauge_id, gauge_number = EXCLUDED.gauge_number,
				source = EXCLUDED.source, source_at = EXCLUDED.source_at, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
			orderID, p.f.ID, p.item.Piece, raw, p.num, p.ok, within, p.gauge.ID, p.gauge.Number, src, uid, p.item.SourceAt); err != nil {
			componentLog("labor").Error().Err(err).Msg("wert speichern")
			return 0, []string{database.UserError(err).Error()}
		}
		affected[p.item.Piece] = true
	}
	for _, p := range del {
		tag, err := tx.Exec(ctx, `DELETE FROM lab_values WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = $3`, orderID, p.f.ID, p.item.Piece)
		if err != nil {
			componentLog("labor").Error().Err(err).Msg("wert löschen")
			return 0, []string{database.UserError(err).Error()}
		}
		if tag.RowsAffected() > 0 {
			affected[p.item.Piece] = true
		}
	}
	if err := labRecalc(ctx, tx, orderID, feats, pieces, affected); err != nil {
		componentLog("labor").Error().Err(err).Msg("berechnen")
		return 0, []string{database.UserError(err).Error()}
	}
	return len(write) + len(del), nil
}

// labRecalc rechnet die berechneten Merkmale der Stücke in only neu (nil = alle) und speichert die
// Ergebnisse samt Fehlertext (Division durch 0 usw.); fehlende Eingaben ergeben keine Zeile.
func labRecalc(ctx context.Context, tx pgx.Tx, orderID string, feats []lab.Feature, pieces int, only map[int]bool) error {
	calcID := map[string]lab.Feature{}
	hasCalc := false
	for _, f := range feats {
		if f.Kind == lab.KindCalc {
			calcID[f.Key] = f
			hasCalc = true
		}
	}
	if !hasCalc {
		return nil
	}
	vs, err := loadLabValues(ctx, tx, orderID, feats, pieces)
	if err != nil {
		return err
	}
	for piece := 1; piece <= pieces; piece++ {
		if only != nil && !only[piece] {
			continue
		}
		in := map[string]lab.Cell{}
		for _, f := range feats {
			if f.Kind != lab.KindCalc {
				in[f.Key] = vs.Cells[f.Key][piece-1]
			}
		}
		res := lab.Calculate(feats, in)
		if _, err := tx.Exec(ctx, `DELETE FROM lab_values v USING lab_order_features f
			WHERE v.feature_id = f.id AND v.order_id = $1::uuid AND v.piece = $2 AND f.kind = 'calc'`, orderID, piece); err != nil {
			return err
		}
		for key, c := range res {
			if c.Num == nil && (c.Missing || c.Err == "") {
				continue
			}
			f := calcID[key]
			var within *bool
			if c.Num != nil {
				w := lab.Within(*c.Num, f.Lower, f.Upper)
				within = &w
			}
			if _, err := tx.Exec(ctx, `INSERT INTO lab_values (order_id, feature_id, piece, raw, num, within, error, source)
				VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, 'calc')`, orderID, f.ID, piece, c.Raw, c.Num, within, c.Err); err != nil {
				return err
			}
		}
	}
	return nil
}

// labBack: zurück zur Detailseite (Reiter, Meldung oder Fehler).
func labBack(w http.ResponseWriter, r *http.Request, id, tab, msg, errMsg string) {
	u := "/lab/" + id
	sep := "?"
	if tab != "" {
		u += "?tab=" + url.QueryEscape(tab)
		sep = "&"
	}
	switch {
	case errMsg != "":
		u += sep + "fehler=" + url.QueryEscape(errMsg)
	case msg != "":
		u += sep + "msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// labLockOrder: Auftrag sperren und Zustand prüfen. Meldung leer = Werte dürfen geändert werden.
func labLockOrder(ctx context.Context, tx pgx.Tx, id string) (pieces int, status, msg string, err error) {
	err = tx.QueryRow(ctx, `SELECT pieces, status FROM lab_orders WHERE id = $1::uuid FOR UPDATE`, id).Scan(&pieces, &status)
	if err != nil {
		return
	}
	switch {
	case status == "review":
		msg = "Der Auftrag wartet auf die Freigabe. Erst wieder öffnen, um Werte zu ändern."
	case status == "done":
		msg = "Der Auftrag ist bewertet. Erst wieder öffnen, um Werte zu ändern."
	case !labEditable(status):
		msg = "In diesem Zustand können keine Werte erfasst werden (" + tr("de", labStatusLabels[status]) + ")."
	}
	return
}

// LabValuesWeb: POST /lab/{id}/values – Werte von Hand speichern (alle Felder der Tabelle).
func (h *Handler) LabValuesWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabTest, id) || !h.labCan(r, permLabView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		labBack(w, r, id, "values", "", "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		labBack(w, r, id, "values", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	pieces, _, msg, err := labLockOrder(ctx, tx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		labBack(w, r, id, "values", "", plainErr(err))
		return
	}
	if !h.labCan(r, permLabTest, id) || !h.labCan(r, permLabView, id) { // unter der Sperre noch einmal
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if msg != "" {
		labBack(w, r, id, "values", "", msg)
		return
	}
	feats, err := loadLabFeatures(ctx, tx, "lab_order_features", "order_id", id)
	if err != nil {
		labBack(w, r, id, "values", "", plainErr(err))
		return
	}
	old, err := loadLabValues(ctx, tx, id, feats, pieces)
	if err != nil {
		labBack(w, r, id, "values", "", plainErr(err))
		return
	}
	// Nur geänderte Felder schreiben: das Formular schickt den angezeigten Wert (o_…) und das angezeigte
	// Messmittel (og_…) mit. Gleicher Wert = unverändert (Quelle, Person und Messmittel bleiben). Weicht
	// der gespeicherte Stand vom angezeigten ab, hat jemand anderes inzwischen geändert: nicht überschreiben.
	// „Übernehmen“ an einem Stück: diese Felder füllt die Verbindung (oder sie bleiben bei einem Konflikt, wie sie sind)
	var take labTaken
	if piece, again, ok := labTakePiece(r.PostFormValue("take"), pieces); ok {
		if take, err = h.labTake(r, tx, id, piece, again, feats, old, r.PostForm); err != nil {
			componentLog("labor").Error().Err(err).Msg("werte übernehmen")
			labBack(w, r, id, "values", "", plainErr(err))
			return
		}
	}
	var items []labItem
	var conflicts []string
	gaugeOnly := map[string][]int{} // Merkmal-ID → Stücke, deren Messmittel mit der Spalte wechselt
	gaugeNew := map[string]string{}
	for _, f := range feats {
		if f.Kind == lab.KindCalc {
			continue
		}
		sub := strings.TrimSpace(r.PostFormValue("g_" + f.ID))
		og := strings.TrimSpace(r.PostFormValue("og_" + f.ID))
		gaugeChanged := f.Kind == lab.KindMeasure && sub != "" && !strings.EqualFold(sub, og)
		for p := 1; p <= pieces; p++ {
			name := "v_" + strconv.Itoa(p) + "_" + f.ID
			if _, sent := r.PostForm[name]; !sent || take.Handled[labCellKey(f.Key, p)] {
				continue
			}
			raw := strings.TrimSpace(r.PostFormValue(name))
			shown := strings.TrimSpace(r.PostFormValue("o_" + strconv.Itoa(p) + "_" + f.ID))
			cell := old.Cells[f.Key][p-1]
			cur := strings.TrimSpace(labCellDisplay(f, cell))
			if raw == shown {
				if gaugeChanged && shown != cur {
					// die Zelle hat inzwischen jemand anderes geändert: auch das Messmittel nicht überschreiben
					conflicts = append(conflicts, fmt.Sprintf("Stück %d, %s (jetzt „%s“)", p, f.Name, cur))
					continue
				}
				if gaugeChanged && cur != "" && (old.Gauge[f.Key][p-1] == "" || strings.EqualFold(old.Gauge[f.Key][p-1], og)) {
					gaugeOnly[f.ID] = append(gaugeOnly[f.ID], p)
					gaugeNew[f.ID] = sub
				}
				continue
			}
			if shown != cur {
				conflicts = append(conflicts, fmt.Sprintf("Stück %d, %s (jetzt „%s“)", p, f.Name, cur))
				continue
			}
			// Das Messmittel wechselt nur, wenn die Spalte wirklich geändert wurde. Sonst bleibt
			// das Messmittel dieses Stücks, wie es gespeichert ist (auch wenn es inzwischen gesperrt ist).
			it := labItem{Piece: p, Key: f.Key, Raw: raw}
			prev := old.Gauge[f.Key][p-1]
			switch {
			case gaugeChanged && prev != "" && !strings.EqualFold(prev, og):
				// das Stück hat ein anderes Messmittel als die Spalte zeigte: es behält seines
				it.Gauge, it.Keep = prev, true
			case gaugeChanged:
				it.Gauge = sub
			case prev != "":
				it.Gauge, it.Keep = prev, true
			default:
				it.Gauge = sub
			}
			items = append(items, it)
		}
	}
	items = append(items, take.Items...)
	got, why := take.Got, take.Why
	uid := getUser(r).ID
	n, errs := labWriteValues(ctx, tx, id, feats, pieces, items, "manual", uid, h.labGaugeSightFor(r))
	if len(errs) > 0 {
		labBack(w, r, id, "values", "", strings.Join(errs, " · "))
		return
	}
	if err = labTakesRemember(ctx, tx, id, take.Takes); err != nil {
		labBack(w, r, id, "values", "", plainErr(err))
		return
	}
	// neues Messmittel einer Spalte für Stücke, deren Wert unverändert blieb
	written := map[string]bool{}
	for _, it := range items {
		for _, f := range feats {
			if f.Key == it.Key {
				written[f.ID+"/"+strconv.Itoa(it.Piece)] = true
			}
		}
	}
	today := gaugeToday()
	for fid, ps := range gaugeOnly {
		var rest []int
		for _, p := range ps {
			if !written[fid+"/"+strconv.Itoa(p)] {
				rest = append(rest, p)
			}
		}
		if len(rest) == 0 {
			continue
		}
		g, msg := labFindGauge(ctx, tx, gaugeNew[fid], today, h.labGaugeSightFor(r))
		if msg != "" {
			labBack(w, r, id, "values", "", msg)
			return
		}
		tag, gerr := tx.Exec(ctx, `UPDATE lab_values SET gauge_id = $3::uuid, gauge_number = $4, updated_by = NULLIF($5,'')::uuid, updated_at = NOW()
			WHERE order_id = $1::uuid AND feature_id = $2::uuid AND piece = ANY($6::int[])`, id, fid, g.ID, g.Number, uid, rest)
		if gerr != nil {
			labBack(w, r, id, "values", "", plainErr(gerr))
			return
		}
		n += int(tag.RowsAffected())
	}
	if n > 0 {
		if _, err = tx.Exec(ctx, `UPDATE lab_orders SET status = CASE WHEN status = 'delivered' THEN 'in_test' ELSE status END, updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, uid); err != nil {
			labBack(w, r, id, "values", "", plainErr(err))
			return
		}
	}
	if err = tx.Commit(ctx); err != nil {
		labBack(w, r, id, "values", "", plainErr(err))
		return
	}
	switch {
	case len(why) > 0:
		text := "Nicht übernommen: " + strings.Join(why, "; ") + "."
		if len(got) > 0 {
			text = "Übernommen: " + strings.Join(got, ", ") + ". " + text
		}
		if len(conflicts) > 0 {
			text += " Nicht gespeichert, weil inzwischen geändert: " + strings.Join(conflicts, "; ") + "."
		}
		if take.Again != "" {
			http.Redirect(w, r, "/lab/"+id+"?tab=values&nochmal="+url.QueryEscape(take.Again)+"&fehler="+url.QueryEscape(text), http.StatusSeeOther)
			return
		}
		labBack(w, r, id, "values", "", text)
	case len(got) > 0 && len(conflicts) == 0:
		labBack(w, r, id, "values", "Übernommen: "+strings.Join(got, ", "), "")
	case len(conflicts) > 0:
		labBack(w, r, id, "values", "", fmt.Sprintf("%d Felder gespeichert. Nicht gespeichert, weil sie inzwischen von jemand anderem geändert wurden: %s. Die Tabelle zeigt den neuen Stand.", n, strings.Join(conflicts, "; ")))
	case n == 0:
		labBack(w, r, id, "values", "Nichts geändert.", "")
	default:
		labBack(w, r, id, "values", fmt.Sprintf("Werte gespeichert (%d Felder)", n), "")
	}
}

// labCellDisplay: der Wert so, wie ihn die Wertetabelle in ein Feld schreibt (Vergleichsbasis für
// „geändert?“ beim Speichern und Anzeige).
func labCellDisplay(f lab.Feature, c lab.Cell) string {
	switch {
	case c.Num != nil && f.Numeric():
		return labFmtNum(*c.Num, f.Decimals, f.Kind == lab.KindCalc)
	case c.OK != nil:
		if *c.OK {
			return "1"
		}
		return "0"
	}
	return c.Raw
}

// ── Import aus CSV und Excel ──

// labSavedMap: die je Plan gespeicherte Spaltenzuordnung (nach Namen der Spalten, nicht nach Nummern).
type labSavedMap struct {
	Piece    string            `json:"piece"`
	Gauge    string            `json:"gauge"`
	Features map[string]string `json:"features"`
}

// labImportMap: die Zuordnung für eine Datei (Spaltennummern ab 0, −1 = keine).
type labImportMap struct {
	Piece, Gauge int
	Features     map[string]int
}

func findHeader(header []string, name string) int {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return -1
	}
	for i, h := range header {
		if strings.ToLower(strings.TrimSpace(h)) == name {
			return i
		}
	}
	return -1
}

// labAutoMap schlägt die Zuordnung vor: erst die gespeicherte (nach Spaltenname), sonst Spalten, die wie
// das Merkmal heißen. missing nennt gespeicherte Spalten, die in der Datei fehlen.
func labAutoMap(header []string, feats []lab.Feature, saved labSavedMap) (labImportMap, []string) {
	m := labImportMap{Piece: -1, Gauge: -1, Features: map[string]int{}}
	var missing []string
	try := func(savedName string, alts ...string) int {
		if i := findHeader(header, savedName); i >= 0 {
			return i
		}
		if savedName != "" {
			missing = append(missing, savedName)
		}
		for _, a := range alts {
			if i := findHeader(header, a); i >= 0 {
				return i
			}
		}
		return -1
	}
	m.Piece = try(saved.Piece, "Stück", "Stueck", "Stk", "Probe", "Nr", "Nr.", "Piece")
	m.Gauge = try(saved.Gauge, "Messmittel", "Messmittel-Nr", "Gauge")
	for _, f := range feats {
		if f.Kind == lab.KindCalc {
			continue
		}
		m.Features[f.Key] = try(saved.Features[f.Key], f.Name, f.Key)
	}
	return m, missing
}

// labImportItems macht aus einer Tabelle (erste Zeile = Kopf) die Werte. Fehler stehen mit der Zeile der
// Datei da; wer das Stück nicht angibt, bekommt die Reihenfolge der Zeilen als Stück.
func labImportItems(table [][]string, feats []lab.Feature, m labImportMap, pieces int, gaugeAll string) ([]labItem, []string, []string) {
	var items []labItem
	var errs, warns []string
	addErr := func(format string, a ...any) {
		if len(errs) < 20 {
			errs = append(errs, fmt.Sprintf(format, a...))
		}
	}
	if len(table) < 2 || len(table) > lab.MaxImportRows+1 {
		return nil, nil, []string{"Die Datei hat keine Zeilen mit Werten oder zu viele Zeilen"}
	}
	cols := len(table[0])
	if cols > lab.MaxImportCols {
		return nil, nil, []string{fmt.Sprintf("Mehr als %d Spalten", lab.MaxImportCols)}
	}
	for _, row := range table {
		if len(row) > lab.MaxImportCols {
			return nil, nil, []string{fmt.Sprintf("Mehr als %d Spalten", lab.MaxImportCols)}
		}
	}
	for _, idx := range m.Features {
		if idx >= cols {
			return nil, nil, []string{"Eine zugeordnete Spalte gibt es in der Datei nicht"}
		}
	}
	if m.Piece >= cols || m.Gauge >= cols {
		return nil, nil, []string{"Eine zugeordnete Spalte gibt es in der Datei nicht"}
	}
	// zwei Merkmale auf dieselbe Spalte oder Stück-/Messmittelspalte doppelt belegt: fast sicher ein Versehen
	used := map[int]string{}
	if m.Piece >= 0 {
		used[m.Piece] = "Stück"
	}
	if m.Gauge >= 0 {
		if other, dup := used[m.Gauge]; dup {
			return nil, nil, []string{"Die Spalte " + strconv.Itoa(m.Gauge+1) + " ist zwei Aufgaben zugeordnet („" + other + "“ und „Messmittel“)"}
		}
		used[m.Gauge] = "Messmittel"
	}
	for _, f := range feats {
		if idx, ok := m.Features[f.Key]; ok && idx >= 0 {
			if other, dup := used[idx]; dup {
				return nil, nil, []string{"Die Spalte " + strconv.Itoa(idx+1) + " ist zwei Merkmalen zugeordnet („" + other + "“ und „" + f.Name + "“)"}
			}
			used[idx] = f.Name
		}
	}
	cell := func(row []string, i int) string {
		if i < 0 || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	mapped := 0
	for _, idx := range m.Features {
		if idx >= 0 {
			mapped++
		}
	}
	if mapped == 0 {
		return nil, nil, []string{"Es ist noch keine Spalte einem Merkmal zugeordnet"}
	}
	seenPiece := map[int]int{} // Stück → Zeile der Datei
	shortRows := 0
	for i, row := range table[1:] {
		fileRow := i + 2
		piece := i + 1
		if len(row) < cols {
			shortRows++
		}
		if s := cell(row, m.Piece); m.Piece >= 0 && s == "" {
			// Spalte „Stück“ gewählt: jede Zeile muss ihre Nummer angeben (sonst landet der Wert beim falschen Stück)
			addErr("Zeile %d: Die Stücknummer fehlt", fileRow)
			continue
		} else if s != "" {
			v, err := lab.ParseNumber(s)
			if err != nil || v != float64(int(v)) {
				addErr("Zeile %d: Stück „%s“ ist keine ganze Zahl", fileRow, s)
				continue
			}
			piece = int(v)
		}
		if piece < 1 || piece > pieces {
			addErr("Zeile %d: Stück %d liegt außerhalb der %d Stücke dieses Auftrags", fileRow, piece, pieces)
			continue
		}
		if first, dup := seenPiece[piece]; dup {
			addErr("Zeile %d: Stück %d steht schon in Zeile %d", fileRow, piece, first)
			continue
		}
		seenPiece[piece] = fileRow
		gauge := cell(row, m.Gauge)
		if gauge == "" {
			gauge = gaugeAll
		}
		for _, f := range feats {
			idx, ok := m.Features[f.Key]
			if !ok || idx < 0 {
				continue
			}
			if s := cell(row, idx); s != "" {
				items = append(items, labItem{Piece: piece, Key: f.Key, Raw: s, Gauge: gauge})
			}
		}
	}
	if len(errs) == 0 && len(items) == 0 {
		errs = append(errs, "In der Datei steht kein Wert in den zugeordneten Spalten")
	}
	if shortRows > 0 {
		warns = append(warns, fmt.Sprintf("%d Zeilen haben weniger Spalten als die Kopfzeile – fehlende Felder bleiben leer", shortRows))
	}
	return items, warns, errs
}

// labImportView: die Vorschau zwischen Hochladen und Übernehmen.
type labImportView struct {
	Header     []string
	Preview    [][]string
	Rows       int
	TableID    string // Kennung der kurz auf dem Server gehaltenen Tabelle
	Source     string
	PieceCol   int
	GaugeCol   int
	FeatureCol map[string]int // Feature-ID → Spalte
	Warnings   []string
	Features   []lab.Feature
}

const labImportMaxBytes = 8 << 20

// LabImportWeb: POST /lab/{id}/import – Datei lesen und die Vorschau mit der Spaltenzuordnung zeigen.
func (h *Handler) LabImportWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabTest, id) || !h.labCan(r, permLabView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, labImportMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(labImportMaxBytes); err != nil {
		labBack(w, r, id, "import", "", "Die Datei konnte nicht gelesen werden (höchstens 8 MB).")
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		labBack(w, r, id, "import", "", "Bitte eine Datei auswählen.")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, labImportMaxBytes+1))
	if err != nil || len(data) > labImportMaxBytes {
		labBack(w, r, id, "import", "", "Die Datei ist zu groß (höchstens 8 MB).")
		return
	}
	table, err := lab.ParseTable(hdr.Filename, data)
	if err != nil {
		labBack(w, r, id, "import", "", err.Error())
		return
	}
	ctx := r.Context()
	o, err := h.loadLabOrder(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !labEditable(o.Status) {
		labBack(w, r, id, "import", "", "Der Auftrag ist nicht mehr in Prüfung – erst wieder öffnen.")
		return
	}
	feats, err := loadLabFeatures(ctx, h.db, "lab_order_features", "order_id", id)
	if err != nil {
		labBack(w, r, id, "import", "", plainErr(err))
		return
	}
	var saved labSavedMap
	if o.PlanID != "" && h.hasPermRec(r, permLabView, labPlanRef, o.PlanID) { // die gemerkte Zuordnung nur mit Sicht auf den Plan
		var raw []byte
		if h.db.QueryRow(ctx, `SELECT import_map FROM lab_plans WHERE id = $1::uuid`, o.PlanID).Scan(&raw) == nil {
			_ = json.Unmarshal(raw, &saved)
		}
	}
	m, missing := labAutoMap(table[0], feats, saved)
	// Die Tabelle bleibt kurz auf dem Server (Person und Auftrag gebunden); „Übernehmen“ schickt nur die Kennung.
	v := &labImportView{Header: table[0], Rows: len(table) - 1, TableID: labImports.put(time.Now(), getUser(r).ID, id, table),
		PieceCol: m.Piece, GaugeCol: m.Gauge, FeatureCol: map[string]int{}, Features: feats}
	// Probelauf mit der vorgeschlagenen Zuordnung: doppelte Stücknummern, zu kurze Zeilen u. Ä. schon hier melden
	_, pw, pe := labImportItems(table, feats, m, o.Pieces, "")
	for _, e := range pe {
		v.Warnings = append(v.Warnings, "Mit dieser Zuordnung: "+e)
	}
	v.Warnings = append(v.Warnings, pw...)
	src := "csv"
	if ext := strings.ToLower(hdr.Filename); strings.HasSuffix(ext, ".xlsx") || strings.HasSuffix(ext, ".xlsm") {
		src = "excel"
	}
	v.Source = src
	for _, f := range feats {
		if idx, ok := m.Features[f.Key]; ok {
			v.FeatureCol[f.ID] = idx
		}
	}
	for i, row := range table[1:] {
		if i >= 8 {
			break
		}
		v.Preview = append(v.Preview, row)
	}
	for _, name := range missing {
		v.Warnings = append(v.Warnings, "Die gespeicherte Spalte „"+name+"“ gibt es in dieser Datei nicht. Vorhandene Spalten: "+strings.Join(table[0], ", "))
	}
	d, ok := h.labDetailData(r, id, "import")
	if !ok {
		http.NotFound(w, r)
		return
	}
	d.Import = v
	if d.NewFrame {
		h.attachLabOrderDetail(r, &d.BaseData, "detail", &d.O)
	}
	h.render(w, "lab_detail", d)
}

// labImportRestoreOnCommitErr: nur wenn sicher nichts gespeichert wurde (Rollback beim Festschreiben),
// kommt die Tabelle zurück; bei jedem anderen Fehler ist der Ausgang unklar.
func labImportRestoreOnCommitErr(err error) bool {
	return errors.Is(err, pgx.ErrTxCommitRollback)
}

// LabImportApplyWeb: POST /lab/{id}/import/apply – die Werte der Vorschau übernehmen und die
// Spaltenzuordnung am Plan merken.
func (h *Handler) LabImportApplyWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabTest, id) || !h.labCan(r, permLabView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // das Formular trägt nur Spaltenwahl und Kennung
	if err := r.ParseForm(); err != nil {
		labBack(w, r, id, "import", "", "Die Eingabe konnte nicht gelesen werden.")
		return
	}
	tableID := strings.TrimSpace(r.PostFormValue("table_id"))
	table, entry, took := labImports.take(time.Now(), tableID, getUser(r).ID, id)
	if took == labTakeUsed {
		labBack(w, r, id, "import", "", "Diese Datei wurde bereits übernommen.")
		return
	}
	if took != labTakeOK || len(table) < 2 || len(table) > lab.MaxImportRows+1 {
		labBack(w, r, id, "import", "", "Die Datei ist nicht mehr da (sie wird nur 30 Minuten gehalten). Bitte noch einmal hochladen.")
		return
	}
	// Die Kennung ist verbraucht, bevor etwas geschrieben wird; scheitert die Übernahme vor dem Schreiben
	// oder wird zurückgerollt, kommt die Tabelle zurück.
	keep := true
	defer func() {
		if keep {
			labImports.restore(tableID, entry)
		}
	}()
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		labBack(w, r, id, "import", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	// Sperrreihenfolge überall: erst der Plan, dann der Auftrag. Wer die Zuordnung am Plan merken will,
	// sperrt den Plan zuerst und prüft lab.edit erst danach (unter der Sperre).
	planID := ""
	if r.PostFormValue("save_map") != "" {
		_ = tx.QueryRow(ctx, `SELECT COALESCE(plan_id::text, '') FROM lab_orders WHERE id = $1::uuid`, id).Scan(&planID)
		if planID != "" {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM lab_plans WHERE id = $1::uuid FOR UPDATE`, planID).Scan(&locked); err != nil {
				planID = "" // Plan inzwischen gelöscht: nichts zu merken
			}
		}
	}
	mayMap := planID != "" && h.hasPermRec(r, permLabEdit, labPlanRef, planID)
	pieces, _, msg, err := labLockOrder(ctx, tx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		labBack(w, r, id, "import", "", plainErr(err))
		return
	}
	if mayMap { // der Auftrag gehört noch zu diesem Plan?
		var cur string
		if tx.QueryRow(ctx, `SELECT COALESCE(plan_id::text, '') FROM lab_orders WHERE id = $1::uuid`, id).Scan(&cur) != nil || cur != planID {
			mayMap = false
		}
	}
	if !h.labCan(r, permLabTest, id) || !h.labCan(r, permLabView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if msg != "" {
		labBack(w, r, id, "import", "", msg)
		return
	}
	feats, err := loadLabFeatures(ctx, tx, "lab_order_features", "order_id", id)
	if err != nil {
		labBack(w, r, id, "import", "", plainErr(err))
		return
	}
	colOf := func(name string) int {
		s := strings.TrimSpace(r.PostFormValue(name))
		if s == "" {
			return -1
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return -2
		}
		return n
	}
	m := labImportMap{Features: map[string]int{}}
	m.Piece, m.Gauge = colOf("col_piece"), colOf("col_gauge")
	bad := m.Piece == -2 || m.Gauge == -2
	for _, f := range feats {
		if f.Kind == lab.KindCalc {
			continue
		}
		c := colOf("col_" + f.ID)
		bad = bad || c == -2
		m.Features[f.Key] = c
	}
	if bad {
		labBack(w, r, id, "import", "", "Ungültige Spaltenauswahl")
		return
	}
	items, warns, errs := labImportItems(table, feats, m, pieces, strings.TrimSpace(r.PostFormValue("gauge_all")))
	if len(errs) > 0 {
		labBack(w, r, id, "import", "", strings.Join(errs, " · "))
		return
	}
	src := r.PostFormValue("source")
	if src != "excel" {
		src = "csv"
	}
	n, errs := labWriteValues(ctx, tx, id, feats, pieces, items, src, getUser(r).ID, h.labGaugeSightFor(r))
	if len(errs) > 0 {
		labBack(w, r, id, "import", "", strings.Join(errs, " · "))
		return
	}
	// Zuordnung nach Spaltennamen am Plan merken – nur mit lab.edit am Plan (sonst gilt sie nur für diesen Import)
	if mayMap {
		head := table[0]
		name := func(i int) string {
			if i >= 0 && i < len(head) {
				return head[i]
			}
			return ""
		}
		sm := labSavedMap{Piece: name(m.Piece), Gauge: name(m.Gauge), Features: map[string]string{}}
		for k, c := range m.Features {
			if s := name(c); s != "" {
				sm.Features[k] = s
			}
		}
		raw, _ := json.Marshal(sm)
		if _, err = tx.Exec(ctx, `UPDATE lab_plans SET import_map = $2::jsonb WHERE id = $1::uuid`, planID, string(raw)); err != nil {
			labBack(w, r, id, "import", "", plainErr(err))
			return
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE lab_orders SET status = CASE WHEN status = 'delivered' THEN 'in_test' ELSE status END, updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, getUser(r).ID); err == nil {
		err = tx.Commit(ctx)
		if err == nil || !labImportRestoreOnCommitErr(err) {
			keep = false // gespeichert oder unklar: die Kennung bleibt verbraucht
		}
		if err != nil && !keep {
			labBack(w, r, id, "import", "", "Übernahme unklar – bitte in den Werten prüfen, ob die Datei übernommen wurde")
			return
		}
	}
	if err != nil {
		labBack(w, r, id, "import", "", plainErr(err))
		return
	}
	text := fmt.Sprintf("Import übernommen (%d Werte)", n)
	if len(warns) > 0 {
		text += " – Hinweis: " + strings.Join(warns, " · ")
	}
	labBack(w, r, id, "values", text, "")
}

// labMayEditPlanOf: darf die Person den Plan dieses Auftrags bearbeiten (lab.edit am Plan)?
func (h *Handler) labMayEditPlanOf(r *http.Request, orderID string) bool {
	var planID string
	if h.db.QueryRow(r.Context(), `SELECT COALESCE(plan_id::text, '') FROM lab_orders WHERE id = $1::uuid`, orderID).Scan(&planID) != nil || planID == "" {
		return false
	}
	return h.hasPermRec(r, permLabEdit, labPlanRef, planID)
}

// labGaugeSightFor: Sicht der Person auf Messmittel (gauges.view am Messmittel, Abteilung beachtet).
func (h *Handler) labGaugeSightFor(r *http.Request) labGaugeSight {
	return func(id string) bool { return h.hasPermRec(r, permGaugesView, gaugeRef, id) }
}
