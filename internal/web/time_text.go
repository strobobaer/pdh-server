package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
)

// Zeiten ohne Text: Am Team-Gerät (app_crew.go) bucht ein Telefon die Zeit für alle Gewählten. Ist dort „jede Person
// trägt ihren Text nach“ gewählt, bleibt der Text offen (time_entries.text_open), und die Person ergänzt ihn unter /time.
// Die Zeit zählt schon vorher; nachtragen geht auch nach dem Monatswechsel, weil sich keine Zeit ändert.

const (
	timeTextMax   = 500
	textOpenOther = "Arbeit im Team" // Beschreibung bei „Sonstiges“, bis der Text da ist
)

// timeTextOpen füllt die Karte „Text nachtragen“ und kennzeichnet die Zeilen der Liste.
func (h *Handler) timeTextOpen(r *http.Request, d *TimePageData) {
	ctx := r.Context()
	open, err := h.time.ListTextOpen(ctx, getUser(r).ID)
	if err != nil {
		componentLog("zeit").Warn().Err(err).Msg("zeiten ohne text lesen")
	}
	h.maskTimeEntries(r, open)
	for _, e := range open {
		d.TextOpen = append(d.TextOpen, timeEntryView(e))
	}
	ids := make([]string, len(d.Entries))
	for i, e := range d.Entries {
		ids[i] = e.ID
	}
	var missing []string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(array_agg(id::text), '{}') FROM time_entries WHERE text_open AND id = ANY($1::uuid[])`, ids).Scan(&missing); err != nil {
		componentLog("zeit").Warn().Err(err).Msg("zeiten ohne text kennzeichnen")
	}
	mark := func(list []TimeEntryView) {
		for i := range list {
			list[i].TextOpen = slices.Contains(missing, list[i].ID)
		}
	}
	mark(d.Entries)
	for i := range d.Groups {
		mark(d.Groups[i].Items)
	}
}

// TimeTextWeb: POST /time/{id}/text {text} – den fehlenden Text der eigenen Buchung nachtragen.
func (h *Handler) TimeTextWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	text := strings.Join(strings.Fields(r.FormValue("text")), " ")
	switch {
	case text == "":
		http.Error(w, tr(lang, uiError("Bitte einen Text eingeben.").Error()), http.StatusBadRequest)
		return
	case utf8.RuneCountInString(text) > timeTextMax:
		http.Error(w, tr(lang, uiError("Der Text ist zu lang (höchstens 500 Zeichen).").Error()), http.StatusBadRequest)
		return
	}
	id, uid := chi.URLParam(r, "id"), getUser(r).ID
	err := timecheck.ErrNotFound
	if isUUIDString(id) {
		err = h.timeWriter().InTx(r.Context(), func(tx pgx.Tx) error {
			if err := timecheck.Lock(r.Context(), tx, uid); err != nil { // wie jede Schreibstelle
				return err
			}
			return timecheck.FillText(r.Context(), tx, id, uid, text)
		})
	}
	if errors.Is(err, timecheck.ErrNotFound) {
		http.Error(w, tr(lang, uiError("Der Text ist schon eingetragen, oder es gibt den Eintrag nicht mehr. Bitte die Seite neu laden.").Error()), http.StatusNotFound)
		return
	}
	if err != nil {
		code, msg := h.timeFail(r, err)
		http.Error(w, msg, code)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// crewTextOpen merkt die im Abschluss-Assistenten gebuchten Zeiten der Gewählten vor. Gespeichert ist da schon alles:
// Scheitert es, bleibt nur der Hinweis zum Nachtragen aus.
func (h *Handler) crewTextOpen(ctx context.Context, crew *appCrew, b *completionBooking, actor string) {
	if crew == nil || !crew.OwnText {
		return
	}
	var ids []string
	for _, e := range b.entries {
		if e.user == actor || crew.has(e.user) {
			ids = append(ids, e.id)
		}
	}
	if b.stoppedRun != "" {
		ids = append(ids, b.stoppedRun)
	}
	for _, id := range ids {
		if err := timecheck.OpenText(ctx, h.db, id); err != nil {
			componentLog("app").Error().Err(err).Str("zeit", id).Msg("app: text nicht vorgemerkt")
		}
	}
}
