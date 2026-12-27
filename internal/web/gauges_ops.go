package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/tickets"
	"pdh/pkg/database"
)

// Messmittel: Kalibrierung erfassen und Kalibrierscheine herausgeben (Teil 2); Ausgeben, Zurücknehmen,
// Versenden folgen in gauges_move.go.

const (
	gaugeMaxValueRows = 20
	gaugeMaxValueLen  = 40
)

// gaugeBack: zurück zur Detailseite (Reiter, Meldung oder Fehler).
func gaugeBack(w http.ResponseWriter, r *http.Request, id, tab, msg, errMsg string) {
	u := "/gauges/" + id + "?tab=" + url.QueryEscape(tab)
	if errMsg != "" {
		u += "&fehler=" + url.QueryEscape(errMsg)
	} else if msg != "" {
		u += "&msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, u, http.StatusSeeOther)
}

// gaugeValuesFrom: Messreihen aus den Feldern soll/ist/abweichung/einheit (gleich lange Listen); leere
// Zeilen entfallen.
func gaugeValuesFrom(r *http.Request) ([]map[string]string, string) {
	soll, ist, abw, ein := r.Form["soll"], r.Form["ist"], r.Form["abweichung"], r.Form["einheit"]
	var out []map[string]string
	for i := range soll {
		row := map[string]string{"soll": strings.TrimSpace(soll[i])}
		for k, list := range map[string][]string{"ist": ist, "abweichung": abw, "einheit": ein} {
			if i < len(list) {
				row[k] = strings.TrimSpace(list[i])
			} else {
				row[k] = ""
			}
		}
		if row["soll"] == "" && row["ist"] == "" && row["abweichung"] == "" {
			continue
		}
		for _, v := range row {
			if len([]rune(v)) > gaugeMaxValueLen {
				return nil, "Ein Messwert ist zu lang"
			}
		}
		out = append(out, row)
		if len(out) > gaugeMaxValueRows {
			return nil, "Höchstens 20 Messwert-Zeilen"
		}
	}
	return out, ""
}

// GaugeCalibrateWeb: POST /gauges/{id}/calibrate – Kalibrierung erfassen (gauges.calibrate): Ergebnis,
// Messwerte, Schein, Notiz → neue Frist, offene Aufgabe erledigt, „extern“ zurück auf „verfügbar“.
func (h *Handler) GaugeCalibrateWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || !h.gaugeCan(r, permGaugesCalibrate, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxTotalBytes+(1<<20)) // wie die übrigen Upload-Wege, vor dem Parsen
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		gaugeBack(w, r, id, "calib", "", "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	if err := r.ParseForm(); err != nil {
		gaugeBack(w, r, id, "calib", "", "Die Eingabe konnte nicht gelesen werden.")
		return
	}
	today := gaugeToday()
	done, derr := parseISODate(r.FormValue("done_on"))
	if derr != nil || done == nil {
		gaugeBack(w, r, id, "calib", "", "Bitte das Datum der Kalibrierung angeben")
		return
	}
	if done.After(today) || done.Year() < 1990 {
		gaugeBack(w, r, id, "calib", "", "Das Datum der Kalibrierung darf nicht in der Zukunft liegen")
		return
	}
	result := r.FormValue("result")
	if _, ok := gaugeResultLabels[result]; !ok {
		gaugeBack(w, r, id, "calib", "", "Bitte das Ergebnis wählen")
		return
	}
	by, note := strings.TrimSpace(r.FormValue("performed_by")), strings.TrimSpace(r.FormValue("note"))
	station, smsg := gaugeStationFrom(r, "partner_id")
	if smsg != "" {
		gaugeBack(w, r, id, "calib", "", smsg)
		return
	}
	if len([]rune(by)) > 200 || len([]rune(note)) > 4000 {
		gaugeBack(w, r, id, "calib", "", "Ein Text ist zu lang")
		return
	}
	vals, msg := gaugeValuesFrom(r)
	if msg != "" {
		gaugeBack(w, r, id, "calib", "", msg)
		return
	}
	rawVals, _ := json.Marshal(vals)
	if vals == nil {
		rawVals = []byte("[]")
	}
	ctx := r.Context()
	uid := getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var status string
	var months int
	var taskID *string
	var last *time.Time
	var keep gaugeStationRef
	if err = tx.QueryRow(ctx, `SELECT status, interval_months, calib_task_id::text, last_calibrated,
			COALESCE(calib_partner_id::text, ''), COALESCE(calib_department_id::text, '')
		FROM gauges WHERE id = $1::uuid AND hidden_at IS NULL FOR UPDATE`, id).Scan(&status, &months, &taskID, &last, &keep.Partner, &keep.Dept); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	if !h.gaugeCan(r, permGaugesCalibrate, id) { // unter der Sperre noch einmal: die Abteilung kann sich geändert haben
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if msg := gaugeStationIgnored(r, "partner_id", keep); msg != "" {
		gaugeBack(w, r, id, "calib", "", msg)
		return
	}
	if msg, cerr := gaugeStationCheck(ctx, tx, station, keep); cerr != nil || msg != "" {
		if cerr != nil {
			msg = plainErr(cerr)
		}
		gaugeBack(w, r, id, "calib", "", msg)
		return
	}
	// Eine ältere Kalibrierung (Nachtrag, z. B. ein fehlender Schein) steht nur im Verlauf: Stamm, Frist,
	// Zustand und Aufgabe bleiben, wie sie sind.
	older := last != nil && done.Before(*last)
	// Liegt das Messmittel bei einer internen Prüfstelle und nennt die Eingabe keine Stelle, ist es deren
	// Kalibrierung: sonst ließe sich die Beschränkung durch Weglassen umgehen. Wurde extern kalibriert,
	// muss die Firma genannt werden.
	atLab := !older && status == "external" && keep.Dept != "" && station.Partner == "" && station.Dept == ""
	if atLab {
		station.Dept = keep.Dept
	}
	if station.Dept != "" { // intern: nur Prüfverantwortliche dieser Prüfstelle und Messmittel-Administratoren
		ok, perr := h.gaugeMayCalibrateInternal(r, tx, id, station.Dept)
		if perr != nil {
			gaugeBack(w, r, id, "calib", "", plainErr(perr))
			return
		}
		if !ok {
			msg := "Eine interne Kalibrierung tragen nur die Prüfverantwortlichen dieser Prüfstelle oder Messmittel-Administratoren ein"
			if atLab {
				msg = "Das Messmittel liegt bei einer internen Prüfstelle: Die Kalibrierung tragen nur deren Prüfverantwortliche oder Messmittel-Administratoren ein. Wurde extern kalibriert, wähle die externe Firma."
			}
			gaugeBack(w, r, id, "calib", "", msg)
			return
		}
	}
	if status == "retired" {
		gaugeBack(w, r, id, "calib", "", "Ein ausgemustertes Messmittel wird nicht mehr kalibriert")
		return
	}
	var calTask any = taskID
	if older {
		calTask = nil
	}
	var calID string
	if err = tx.QueryRow(ctx, `INSERT INTO gauge_calibrations (gauge_id, done_on, result, performed_by, partner_id, "values", note, task_id, created_by,
			calib_department_id, calib_department_name)
		VALUES ($1::uuid, $2, $3, $4, NULLIF($5,'')::uuid, $6::jsonb, $7, $8::uuid, NULLIF($9,'')::uuid,
			NULLIF($10,'')::uuid, COALESCE((SELECT name FROM departments WHERE id = NULLIF($10,'')::uuid), '')) RETURNING id::text`,
		id, *done, result, by, station.Partner, string(rawVals), note, calTask, uid, station.Dept).Scan(&calID); err != nil {
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	var saved []*attachments.Attachment
	if r.MultipartForm != nil && (len(r.MultipartForm.File["file"]) > 0 || len(r.MultipartForm.File["files"]) > 0) {
		saved, err = attachments.NewService(attachments.NewRepositoryTx(tx)).Upload(ctx, refGaugeCalibration, calID, uid, r)
		if err != nil || len(saved) == 0 {
			removeGaugeFiles(saved)
			gaugeBack(w, r, id, "calib", "", "Der Kalibrierschein konnte nicht gespeichert werden. Es wurde nichts erfasst.")
			return
		}
	}
	// zwischen dem vorverlegten Termin und der Frist kalibriert: der Rhythmus zählt ab der Frist
	base, err := duedate.RhythmBase(ctx, tx, duedate.Gauge, id, *done)
	if err != nil {
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	next := gaugeAddMonths(base, months)
	switch {
	case older: // nur Verlauf (und Schein): nichts am Messmittel ändern
	case result == "not_calibratable": // ausmustern, Frist bleibt
		err = gaugeRetireTx(ctx, tx, id, status, uid, "Nicht kalibrierbar", done)
	default:
		_, err = tx.Exec(ctx, `UPDATE gauges SET last_calibrated = $2, next_due = $3,
			status = CASE WHEN status = 'external' THEN 'available' ELSE status END,
			external_since = CASE WHEN status = 'external' THEN NULL ELSE external_since END,
			updated_at = NOW(), updated_by = NULLIF($4,'')::uuid WHERE id = $1::uuid`, id, *done, next, uid)
		if err == nil && status == "external" {
			err = gaugeStationMoveTx(ctx, tx, id, "receive", station, "Zurück von der Kalibrierung", uid)
		}
	}
	if err == nil && taskID != nil && !older { // die offene Aufgabe ist damit erledigt; calib_task_id wird frei
		_, err = tx.Exec(ctx, `UPDATE tasks SET status = 'resolved', resolution = $2, resolved_at = NOW(), updated_at = NOW()
			WHERE id = $1::uuid AND status NOT IN ('resolved', 'closed')`, *taskID,
			fmt.Sprintf("Kalibriert am %s: %s.", done.Format("02.01.2006"), gaugeResultLabels[result]))
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE gauges SET calib_task_id = NULL WHERE id = $1::uuid`, id)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		removeGaugeFiles(saved)
		componentLog("messmittel").Error().Err(err).Msg("kalibrierung speichern")
		gaugeBack(w, r, id, "calib", "", database.UserError(err).Error())
		return
	}
	text := "Kalibrierung erfasst"
	switch {
	case older:
		text = "Ältere Kalibrierung nachgetragen – Frist und Zustand bleiben unverändert"
	case result == "not_calibratable":
		text = "Kalibrierung erfasst – das Messmittel ist ausgemustert"
	}
	gaugeBack(w, r, id, "calib", text, "")
}

// GaugeTicketWeb: POST /gauges/{id}/ticket – zur jüngsten Kalibrierung „außerhalb der Toleranz“ ein Ticket
// anlegen (gauges.calibrate und tickets.edit am Einsatzort). Je Kalibrierung höchstens eines: die
// Kennung steht an der Kalibrierung, danach zeigt die Seite einen Verweis statt des Knopfs.
func (h *Handler) GaugeTicketWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || !h.gaugeCan(r, permGaugesCalibrate, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var number, name, infra string
	if err = tx.QueryRow(ctx, `SELECT number, name, COALESCE(infrastructure_id::text, '') FROM gauges WHERE id = $1::uuid AND hidden_at IS NULL FOR UPDATE`, id).Scan(&number, &name, &infra); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	if !h.gaugeCan(r, permGaugesCalibrate, id) || !h.gaugeMayTicket(r, gaugeRec{ID: id, InfraID: infra}) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	calID := r.FormValue("calibration_id")
	if !bareUUIDRe.MatchString(calID) {
		http.Error(w, "Kalibrierung fehlt", http.StatusBadRequest)
		return
	}
	var result string
	var done time.Time
	var ticket *string
	if err = tx.QueryRow(ctx, `SELECT result, done_on, ticket_id::text FROM gauge_calibrations WHERE id = $1::uuid AND gauge_id = $2::uuid FOR UPDATE`,
		calID, id).Scan(&result, &done, &ticket); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	if result != "out_of_tolerance" {
		gaugeBack(w, r, id, "calib", "", "Es gibt keine Kalibrierung außerhalb der Toleranz, zu der ein Ticket nötig wäre")
		return
	}
	if ticket != nil {
		gaugeBack(w, r, id, "calib", "Zu dieser Kalibrierung gibt es schon ein Ticket", "")
		return
	}
	lang := h.requestLang(r)
	in := &tickets.CreateInput{
		Title: tr(lang, "Messmittel außerhalb der Toleranz") + ": " + number + " " + name,
		Description: tr(lang, "Bei der Kalibrierung am") + " " + done.Format("02.01.2006") + " " +
			tr(lang, "war das Messmittel außerhalb der Toleranz. Bitte prüfen, welche Messungen seit der letzten Kalibrierung betroffen sind.") + " /gauges/" + id,
		Priority: tickets.PriorityHigh, Origin: recorigin.Web,
	}
	if infra != "" {
		in.InfrastructureID = &infra
	}
	t, err := h.tickets.CreateInTx(ctx, tx, in, getUser(r).ID)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE gauge_calibrations SET ticket_id = $2::uuid WHERE id = $1::uuid`, calID, t.ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("ticket zur kalibrierung")
		gaugeBack(w, r, id, "calib", "", database.UserError(err).Error())
		return
	}
	h.tickets.AfterCreate(t)
	gaugeBack(w, r, id, "calib", "Ticket angelegt", "")
}

// removeGaugeFiles: Dateien eines zurückgerollten Uploads entfernen (erst nach dem Zurückrollen).
func removeGaugeFiles(list []*attachments.Attachment) {
	for _, a := range list {
		if full, ok := gaugeFilePath(a.Filepath); ok {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				componentLog("messmittel").Error().Err(err).Msg("schein entfernen")
			}
		}
	}
}

// GaugeFileWeb: GET /gauges/{id}/files/{aid} – ein Kalibrierschein, nur mit gauges.view für dieses
// Messmittel; die Datei muss zu einer Kalibrierung genau dieses Messmittels gehören.
func (h *Handler) GaugeFileWeb(w http.ResponseWriter, r *http.Request) {
	id, aid := chi.URLParam(r, "id"), chi.URLParam(r, "aid")
	if !bareUUIDRe.MatchString(id) || !bareUUIDRe.MatchString(aid) || !h.gaugeCan(r, permGaugesView, id) {
		http.NotFound(w, r)
		return
	}
	var name, fp string
	err := h.db.QueryRow(r.Context(), `SELECT a.filename, a.filepath FROM attachments a
		JOIN gauge_calibrations c ON c.id = a.ref_id AND c.gauge_id = $2::uuid
		WHERE a.id = $1::uuid AND a.ref_type = $3`, aid, id, refGaugeCalibration).Scan(&name, &fp)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("messmittel").Error().Err(err).Msg("schein lesen")
		}
		http.NotFound(w, r)
		return
	}
	full, ok := gaugeFilePath(fp)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", obligationDisposition(name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, name, time.Time{}, f)
}
