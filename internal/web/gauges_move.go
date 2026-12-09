package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// Messmittel, Teil 3: Ausgeben, Zurücknehmen, Versenden an die Kalibrierstelle, Zurück ohne
// Kalibrierung, Ausmustern. Jeder Weg sperrt die Zeile des Messmittels (FOR UPDATE), prüft den
// Zustand unter der Sperre und schreibt einen Eintrag in gauge_moves („wer, wann, an wen“).

// gaugePerson: die Person, an die ausgegeben wird – aus der Auswahl (person_id) oder von der RFID-Karte
// (card). Gibt die Benutzer-ID oder einen Fehlertext zurück.
func (h *Handler) gaugePerson(r *http.Request) (string, string) {
	card := strings.TrimSpace(r.FormValue("card"))
	if card != "" {
		out := h.checkCard(r, card, "rfid-messmittel")
		switch {
		case out.Place(), out.Blocked(), out.Down():
			return "", out.Text(h.requestLang(r))
		case !out.OK || out.User == nil:
			return "", "Diese Karte gehört keinem aktiven Mitarbeiter"
		}
		return out.User.ID, ""
	}
	pid := strings.TrimSpace(r.FormValue("person_id"))
	if !isUUIDString(pid) {
		return "", "Bitte die Person wählen"
	}
	var ok bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND active AND NOT is_system_user)`, pid).Scan(&ok); err != nil || !ok {
		return "", "Diese Person ist nicht verfügbar"
	}
	return pid, ""
}

// gaugeMoveWeb: gemeinsamer Ablauf: Recht prüfen, Formular lesen, in einer Transaktion unter der
// Zeilensperre ändern. do bekommt den Zustand und liefert Meldung oder Fehler.
func (h *Handler) gaugeMoveWeb(w http.ResponseWriter, r *http.Request, perm string,
	do func(ctx context.Context, tx pgx.Tx, id, status string, next *string, uid string) (msg, errMsg string, err error)) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || !h.gaugeCan(r, perm, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		gaugeBack(w, r, id, "moves", "", "Die Eingabe konnte nicht gelesen werden.")
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		gaugeBack(w, r, id, "moves", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var status string
	var overdue bool
	if err = tx.QueryRow(ctx, `SELECT status, COALESCE(next_due < $2::date, false) FROM gauges WHERE id = $1::uuid AND hidden_at IS NULL FOR UPDATE`,
		id, gaugeToday()).Scan(&status, &overdue); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		gaugeBack(w, r, id, "moves", "", plainErr(err))
		return
	}
	if !h.gaugeCan(r, perm, id) { // unter der Sperre noch einmal: die Abteilung kann sich geändert haben
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	blocked := ""
	if overdue {
		blocked = "x"
	}
	msg, errMsg, err := do(ctx, tx, id, status, &blocked, getUser(r).ID)
	if err == nil && errMsg == "" {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("messmittel buchen")
		gaugeBack(w, r, id, "moves", "", database.UserError(err).Error())
		return
	}
	gaugeBack(w, r, id, "moves", msg, errMsg)
}

// GaugeIssueWeb: POST /gauges/{id}/issue – ausgeben. Gesperrte (Frist abgelaufen), externe,
// ausgemusterte und schon ausgegebene Messmittel lassen sich nicht ausgeben; das prüft der Server unter
// der Zeilensperre.
func (h *Handler) GaugeIssueWeb(w http.ResponseWriter, r *http.Request) {
	person, perr := "", ""
	if bareUUIDRe.MatchString(chi.URLParam(r, "id")) && h.gaugeCan(r, permGaugesIssue, chi.URLParam(r, "id")) {
		_ = r.ParseForm()
		person, perr = h.gaugePerson(r)
	}
	h.gaugeMoveWeb(w, r, permGaugesIssue, func(ctx context.Context, tx pgx.Tx, id, status string, blocked *string, uid string) (string, string, error) {
		switch {
		case perr != "":
			return "", perr, nil
		case status == "retired":
			return "", "Ein ausgemustertes Messmittel lässt sich nicht ausgeben", nil
		case status == "external":
			return "", "Das Messmittel ist bei der Kalibrierstelle", nil
		case status == "issued":
			return "", "Das Messmittel ist schon ausgegeben – erst zurücknehmen", nil
		case *blocked != "":
			return "", "Gesperrt: die Kalibrierfrist ist abgelaufen. Das Messmittel muss erst kalibriert werden", nil
		}
		note := strings.TrimSpace(r.FormValue("note"))
		if len([]rune(note)) > 1000 {
			return "", "Die Notiz ist zu lang", nil
		}
		if _, err := tx.Exec(ctx, `UPDATE gauges SET status = 'issued', issued_to = $2::uuid, issued_at = NOW(), updated_at = NOW(), updated_by = NULLIF($3,'')::uuid
			WHERE id = $1::uuid`, id, person, uid); err != nil {
			return "", "", err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, person_id, note, created_by) VALUES ($1::uuid, 'issue', $2::uuid, $3, NULLIF($4,'')::uuid)`, id, person, note, uid)
		return "Messmittel ausgegeben", "", err
	})
}

// GaugeReturnWeb: POST /gauges/{id}/return – zurücknehmen.
func (h *Handler) GaugeReturnWeb(w http.ResponseWriter, r *http.Request) {
	h.gaugeMoveWeb(w, r, permGaugesIssue, func(ctx context.Context, tx pgx.Tx, id, status string, _ *string, uid string) (string, string, error) {
		if status != "issued" {
			return "", "Das Messmittel ist nicht ausgegeben", nil
		}
		note := strings.TrimSpace(r.FormValue("note"))
		if len([]rune(note)) > 1000 {
			return "", "Die Notiz ist zu lang", nil
		}
		var holder string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(issued_to::text, '') FROM gauges WHERE id = $1::uuid`, id).Scan(&holder); err != nil {
			return "", "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE gauges SET status = 'available', issued_to = NULL, issued_at = NULL, updated_at = NOW(), updated_by = NULLIF($2,'')::uuid
			WHERE id = $1::uuid`, id, uid); err != nil {
			return "", "", err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, person_id, note, created_by) VALUES ($1::uuid, 'return', NULLIF($2,'')::uuid, $3, NULLIF($4,'')::uuid)`, id, holder, note, uid)
		return "Messmittel zurückgenommen", "", err
	})
}

// GaugeSendWeb: POST /gauges/{id}/send – an eine Kalibrierstelle versenden (nur ein verfügbares).
func (h *Handler) GaugeSendWeb(w http.ResponseWriter, r *http.Request) {
	h.gaugeMoveWeb(w, r, permGaugesIssue, func(ctx context.Context, tx pgx.Tx, id, status string, _ *string, uid string) (string, string, error) {
		partner := strings.TrimSpace(r.FormValue("partner_id"))
		switch {
		case status == "issued":
			return "", "Das Messmittel ist ausgegeben – erst zurücknehmen", nil
		case status != "available":
			return "", "Nur ein verfügbares Messmittel lässt sich versenden", nil
		case !isUUIDString(partner):
			return "", "Bitte die Kalibrierstelle wählen", nil
		}
		note := strings.TrimSpace(r.FormValue("note"))
		if len([]rune(note)) > 1000 {
			return "", "Die Notiz ist zu lang", nil
		}
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM business_partners WHERE id = $1::uuid)`, partner).Scan(&ok); err != nil || !ok {
			return "", "Diese Kalibrierstelle gibt es nicht", err
		}
		if _, err := tx.Exec(ctx, `UPDATE gauges SET status = 'external', external_since = $4::date, calib_partner_id = $2::uuid, updated_at = NOW(), updated_by = NULLIF($3,'')::uuid
			WHERE id = $1::uuid`, id, partner, uid, gaugeToday()); err != nil {
			return "", "", err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, partner_id, note, created_by) VALUES ($1::uuid, 'send', $2::uuid, $3, NULLIF($4,'')::uuid)`, id, partner, note, uid)
		return "Messmittel versendet", "", err
	})
}

// GaugeReceiveWeb: POST /gauges/{id}/receive – von der Kalibrierstelle zurück, ohne Kalibrierung.
// Die Frist bleibt; war sie abgelaufen, bleibt das Messmittel gesperrt.
func (h *Handler) GaugeReceiveWeb(w http.ResponseWriter, r *http.Request) {
	h.gaugeMoveWeb(w, r, permGaugesIssue, func(ctx context.Context, tx pgx.Tx, id, status string, _ *string, uid string) (string, string, error) {
		if status != "external" {
			return "", "Das Messmittel ist nicht bei der Kalibrierstelle", nil
		}
		var partner string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(calib_partner_id::text, '') FROM gauges WHERE id = $1::uuid`, id).Scan(&partner); err != nil {
			return "", "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE gauges SET status = 'available', external_since = NULL, updated_at = NOW(), updated_by = NULLIF($2,'')::uuid
			WHERE id = $1::uuid`, id, uid); err != nil {
			return "", "", err
		}
		_, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, partner_id, note, created_by)
			VALUES ($1::uuid, 'receive', NULLIF($2,'')::uuid, 'Zurück ohne Kalibrierung', NULLIF($3,'')::uuid)`, id, partner, uid)
		return "Messmittel zurück – ohne Kalibrierung", "", err
	})
}

// GaugeRetireWeb: POST /gauges/{id}/retire – ausmustern (gauges.edit); die offene Aufgabe wird geschlossen.
func (h *Handler) GaugeRetireWeb(w http.ResponseWriter, r *http.Request) {
	h.gaugeMoveWeb(w, r, permGaugesEdit, func(ctx context.Context, tx pgx.Tx, id, status string, _ *string, uid string) (string, string, error) {
		if status == "retired" {
			return "", "Das Messmittel ist schon ausgemustert", nil
		}
		note := strings.TrimSpace(r.FormValue("note"))
		if len([]rune(note)) > 1000 {
			return "", "Die Notiz ist zu lang", nil
		}
		var task *string
		if err := tx.QueryRow(ctx, `SELECT calib_task_id::text FROM gauges WHERE id = $1::uuid`, id).Scan(&task); err != nil {
			return "", "", err
		}
		if err := gaugeRetireTx(ctx, tx, id, status, uid, note, nil); err != nil {
			return "", "", err
		}
		if task != nil {
			if _, err := tx.Exec(ctx, `UPDATE tasks SET status = 'closed', resolution = 'Das Messmittel wurde ausgemustert.', resolved_at = NOW(), updated_at = NOW()
				WHERE id = $1::uuid AND status NOT IN ('resolved', 'closed')`, *task); err != nil {
				return "", "", err
			}
		}
		return "Messmittel ausgemustert", "", nil
	})
}

// gaugeRetireTx: ausmustern. War das Messmittel ausgegeben, steht erst die Rücknahme im Verlauf (mit dem
// bisherigen Inhaber), war es bei der Kalibrierstelle, der Eingang von dort; dann der Eintrag „Ausgemustert“.
// last = Datum einer Kalibrierung, die zum Ausmustern führt (nil = letzte Kalibrierung unverändert).
// Die Aufgabe schließt der Aufrufer.
func gaugeRetireTx(ctx context.Context, tx pgx.Tx, id, status, uid, note string, last *time.Time) error {
	var holder, partner string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(issued_to::text, ''), COALESCE(calib_partner_id::text, '') FROM gauges WHERE id = $1::uuid`, id).Scan(&holder, &partner); err != nil {
		return err
	}
	if status == "issued" && holder != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, person_id, note, created_by, created_at)
			VALUES ($1::uuid, 'return', $2::uuid, 'Beim Ausmustern zurückgenommen', NULLIF($3,'')::uuid, clock_timestamp())`, id, holder, uid); err != nil {
			return err
		}
	}
	if status == "external" {
		if _, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, partner_id, note, created_by, created_at)
			VALUES ($1::uuid, 'receive', NULLIF($2,'')::uuid, 'Beim Ausmustern zurück', NULLIF($3,'')::uuid, clock_timestamp())`, id, partner, uid); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE gauges SET status = 'retired', last_calibrated = COALESCE($3::date, last_calibrated), issued_to = NULL, issued_at = NULL,
		external_since = NULL, calib_task_id = NULL, updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, uid, last); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO gauge_moves (gauge_id, action, note, created_by, created_at) VALUES ($1::uuid, 'retire', $2, NULLIF($3,'')::uuid, clock_timestamp())`, id, note, uid)
	return err
}
