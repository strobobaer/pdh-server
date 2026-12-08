package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// „+“ neben Auswahlfeldern (Anwender 08.12.2026): ein neuer Auswahlwert direkt am Feld.
//
//	POST /fieldsets/fields/{fieldID}/options   value = neuer Wert
//
// Recht fieldsets.options (ohne Abteilungsebene – Auswahlwerte gelten für alle). Antwort
// 200 als JSON {"id", "field_id", "value"}; Fehler als Text mit 400/403/404/409.
// Das Skript pdh-select-add.js trägt den Wert in alle Felder derselben Definition ein.

const permFieldsetsOptions = "fieldsets.options"

var optionFieldIDRe = regexp.MustCompile(`^` + uuidRe + `$`)

func (h *Handler) FieldOptionQuickAddWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, permFieldsetsOptions) {
		http.Error(w, tr(lang, "Keine Berechtigung, Auswahlwerte zu ergänzen"), http.StatusForbidden)
		return
	}
	fieldID := chi.URLParam(r, "fieldID")
	if !optionFieldIDRe.MatchString(fieldID) || h.db == nil {
		http.Error(w, tr(lang, "Auswahlfeld nicht gefunden"), http.StatusNotFound)
		return
	}
	_ = r.ParseForm()
	value := strings.Join(strings.Fields(r.FormValue("value")), " ")
	if value == "" {
		http.Error(w, tr(lang, "Bitte einen Namen eingeben"), http.StatusBadRequest)
		return
	}
	if utf8.RuneCountInString(value) > 100 {
		http.Error(w, tr(lang, "Der Name ist zu lang (höchstens 100 Zeichen)"), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		componentLog("feldsatz").Error().Err(err).Msg("Auswahlwert ergänzen")
		http.Error(w, tr(lang, "Nicht angelegt – bitte erneut versuchen"), http.StatusInternalServerError)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var typ, setID string
	var active bool
	err = tx.QueryRow(ctx, `
		SELECT f.field_type, f.field_set_id::text, f.active AND s.active
		FROM field_defs f JOIN field_sets s ON s.id = f.field_set_id
		WHERE f.id = $1::uuid FOR UPDATE OF f`, fieldID).Scan(&typ, &setID, &active) // Feld sperren: sort_order wird in dieser Transaktion vergeben
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!active || typ != "select")) {
		http.Error(w, tr(lang, "Auswahlfeld nicht gefunden"), http.StatusNotFound)
		return
	}
	if err != nil {
		componentLog("feldsatz").Error().Err(err).Msg("Auswahlwert ergänzen")
		http.Error(w, tr(lang, "Nicht angelegt – bitte erneut versuchen"), http.StatusInternalServerError)
		return
	}
	var optID string
	err = tx.QueryRow(ctx, `
		INSERT INTO field_options (field_id, value, sort_order)
		SELECT $1::uuid, $2, COALESCE(MAX(sort_order), 90) + 10 FROM field_options WHERE field_id = $1::uuid AND active
		ON CONFLICT DO NOTHING
		RETURNING id::text`, fieldID, value).Scan(&optID)
	if errors.Is(err, pgx.ErrNoRows) { // gleicher Name (ohne Groß-/Kleinschreibung) gilt schon
		http.Error(w, tr(lang, "Diesen Eintrag gibt es schon"), http.StatusConflict)
		return
	}
	if err != nil {
		componentLog("feldsatz").Error().Err(err).Msg("Auswahlwert ergänzen")
		http.Error(w, tr(lang, "Nicht angelegt – bitte erneut versuchen"), http.StatusInternalServerError)
		return
	}
	var fieldName string
	_ = tx.QueryRow(ctx, `SELECT name FROM field_defs WHERE id = $1::uuid`, fieldID).Scan(&fieldName)
	u := getUser(r)
	if _, err := tx.Exec(ctx, `
		INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
		VALUES ('field_set', $1::uuid, 'option_added', $2, $3, $4, 'Auswahlwert ergänzt')`,
		setID, fieldName, value, nullID(u.ID)); err != nil {
		componentLog("feldsatz").Error().Err(err).Msg("Auswahlwert ergänzen (Verlauf)")
		http.Error(w, tr(lang, "Nicht angelegt – bitte erneut versuchen"), http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		componentLog("feldsatz").Error().Err(err).Msg("Auswahlwert ergänzen")
		http.Error(w, tr(lang, "Nicht angelegt – bitte erneut versuchen"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": optID, "field_id": fieldID, "value": value})
}
