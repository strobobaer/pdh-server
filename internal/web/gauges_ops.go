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

	"pdh/internal/modules/attachments"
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
	if err := r.ParseMultipartForm(attachments.MaxRequestBytes); err != nil && !errors.Is(err, http.ErrNotMultipart) {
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
	partner := strings.TrimSpace(r.FormValue("partner_id"))
	if partner != "" && !isUUIDString(partner) {
		gaugeBack(w, r, id, "calib", "", "Ungültige Auswahl")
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
	if err = tx.QueryRow(ctx, `SELECT status, interval_months, calib_task_id::text FROM gauges WHERE id = $1::uuid AND hidden_at IS NULL FOR UPDATE`, id).Scan(&status, &months, &taskID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		gaugeBack(w, r, id, "calib", "", plainErr(err))
		return
	}
	if status == "retired" {
		gaugeBack(w, r, id, "calib", "", "Ein ausgemustertes Messmittel wird nicht mehr kalibriert")
		return
	}
	var calID string
	if err = tx.QueryRow(ctx, `INSERT INTO gauge_calibrations (gauge_id, done_on, result, performed_by, partner_id, "values", note, task_id, created_by)
		VALUES ($1::uuid, $2, $3, $4, NULLIF($5,'')::uuid, $6::jsonb, $7, $8::uuid, NULLIF($9,'')::uuid) RETURNING id::text`,
		id, *done, result, by, partner, string(rawVals), note, taskID, uid).Scan(&calID); err != nil {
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
	next := gaugeAddMonths(*done, months)
	switch result {
	case "not_calibratable": // ausmustern, Frist bleibt
		_, err = tx.Exec(ctx, `UPDATE gauges SET status = 'retired', last_calibrated = $2, issued_to = NULL, issued_at = NULL, external_since = NULL,
			updated_at = NOW(), updated_by = NULLIF($3,'')::uuid WHERE id = $1::uuid`, id, *done, uid)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, note, created_by) VALUES ($1::uuid, 'retire', $2, NULLIF($3,'')::uuid)`,
				id, "Nicht kalibrierbar am "+done.Format("02.01.2006"), uid)
		}
	default:
		_, err = tx.Exec(ctx, `UPDATE gauges SET last_calibrated = $2, next_due = $3,
			status = CASE WHEN status = 'external' THEN 'available' ELSE status END,
			external_since = CASE WHEN status = 'external' THEN NULL ELSE external_since END,
			updated_at = NOW(), updated_by = NULLIF($4,'')::uuid WHERE id = $1::uuid`, id, *done, next, uid)
		if err == nil && status == "external" {
			_, err = tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, partner_id, note, created_by)
				VALUES ($1::uuid, 'receive', NULLIF($2,'')::uuid, 'Zurück von der Kalibrierung', NULLIF($3,'')::uuid)`, id, partner, uid)
		}
	}
	if err == nil && taskID != nil { // die offene Aufgabe ist damit erledigt; calib_task_id wird frei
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
	if result == "not_calibratable" {
		text = "Kalibrierung erfasst – das Messmittel ist ausgemustert"
	}
	gaugeBack(w, r, id, "calib", text, "")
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
