package web

// Anzeigezeiten einer Folie (D6): Hat eine Folie aktive Regeln, erscheint sie nur, solange eine davon gilt.
// POST /terminal-slides/{id}/rules, POST /terminal-slides/{id}/rules/{rid}/delete – Recht wie die Folien (forms.slides überall).

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

var slideClockRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// slideRuleErrText: Text zum Fehlerkennzeichen (unbekannte Kennzeichen zeigen nichts, nie freier Text aus der Adresse).
func slideRuleErrText(code string) string {
	switch code {
	case "name":
		return "Der Name darf höchstens 100 Zeichen haben."
	case "wochentag":
		return "Ungültiger Wochentag."
	case "uhrzeit":
		return "Uhrzeit von und bis bitte beide als HH:MM angeben."
	case "gleich":
		return "Von und bis dürfen nicht gleich sein."
	case "zeitraum":
		return "Gültig von/bis ist kein gültiger Zeitraum."
	case "leer":
		return "Eine Anzeigezeit braucht mindestens einen Wochentag, eine Uhrzeit oder einen Zeitraum."
	case "zuviele":
		return "Höchstens 20 Anzeigezeiten je Folie."
	}
	return ""
}

// slideRuleView: eine Anzeigezeit im Formular.
type slideRuleView struct {
	ID, Name, Text string
}

var slideWeekdayShort = []string{"", "Mo", "Di", "Mi", "Do", "Fr", "Sa", "So"}

// slideRulesFor liest die Anzeigezeiten einer Folie als Klartext.
func (h *Handler) slideRulesFor(r *http.Request, docID string) []slideRuleView {
	if docID == "" || h.db == nil {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, name, COALESCE(to_char(valid_from, 'DD.MM.YYYY'), ''), COALESCE(to_char(valid_to, 'DD.MM.YYYY'), ''),
			weekdays::int[], from_time, to_time
		FROM doc_show_rules WHERE document_id = $1::uuid AND active ORDER BY created_at, id`, docID)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("anzeigezeiten lesen")
		return nil
	}
	defer rows.Close()
	var out []slideRuleView
	for rows.Next() {
		var v slideRuleView
		var vf, vt, from, to string
		var wd []int
		if err := rows.Scan(&v.ID, &v.Name, &vf, &vt, &wd, &from, &to); err != nil {
			return out
		}
		var parts []string
		if len(wd) > 0 {
			var ds []string
			for _, d := range wd {
				if d >= 1 && d <= 7 {
					ds = append(ds, slideWeekdayShort[d])
				}
			}
			parts = append(parts, strings.Join(ds, ", "))
		} else {
			parts = append(parts, "jeden Tag")
		}
		if from != "" && to != "" {
			parts = append(parts, from+" bis "+to+" Uhr")
		}
		if vf != "" || vt != "" {
			parts = append(parts, "gültig "+strings.TrimSpace(strings.Join([]string{"ab " + vf, "bis " + vt}, " ")))
		}
		v.Text = strings.Join(parts, " · ")
		out = append(out, v)
	}
	return out
}

func (h *Handler) slideDocID(r *http.Request) (string, bool) {
	s, err := h.getTerminalSlide(r.Context(), chi.URLParam(r, "id"))
	if err != nil || s.DocumentID == "" {
		return "", false
	}
	return s.DocumentID, true
}

func slideFormDate(r *http.Request, key string) (*time.Time, bool) {
	v := strings.TrimSpace(r.FormValue(key))
	if v == "" {
		return nil, true
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return nil, false
	}
	return &t, true
}

// TerminalSlideRuleAddWeb: POST /terminal-slides/{id}/rules.
func (h *Handler) TerminalSlideRuleAddWeb(w http.ResponseWriter, r *http.Request) {
	if !h.slidesAllowed(w, r) {
		return
	}
	docID, ok := h.slideDocID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	back := "/terminal-slides/" + chi.URLParam(r, "id")
	// Fehler gehen als festes Kennzeichen in die Adresse; den Text liefert slideRuleErrText.
	fail := func(msg string) {
		http.Redirect(w, r, back+"?"+url.Values{"rule_err": {msg}}.Encode(), http.StatusSeeOther)
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if utf8.RuneCountInString(name) > 100 {
		fail("name")
		return
	}
	var wd []int
	for _, v := range r.Form["wd"] {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 7 {
			fail("wochentag")
			return
		}
		wd = append(wd, n)
	}
	if wd == nil {
		wd = []int{}
	}
	from, to := strings.TrimSpace(r.FormValue("from")), strings.TrimSpace(r.FormValue("to"))
	if (from == "") != (to == "") || (from != "" && (!slideClockRe.MatchString(from) || !slideClockRe.MatchString(to))) {
		fail("uhrzeit")
		return
	}
	if from != "" && from == to {
		fail("gleich")
		return
	}
	vf, ok1 := slideFormDate(r, "valid_from")
	vt, ok2 := slideFormDate(r, "valid_to")
	if !ok1 || !ok2 || (vf != nil && vt != nil && vt.Before(*vf)) {
		fail("zeitraum")
		return
	}
	if len(wd) == 0 && from == "" && vf == nil && vt == nil {
		fail("leer")
		return
	}
	var n int
	if err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM doc_show_rules WHERE document_id = $1::uuid`, docID).Scan(&n); err != nil || n >= 20 {
		fail("zuviele")
		return
	}
	if _, err := h.db.Exec(r.Context(), `INSERT INTO doc_show_rules (document_id, name, weekdays, from_time, to_time, valid_from, valid_to, created_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8::uuid)`, docID, name, wd, from, to, vf, vt, getUser(r).ID); err != nil {
		componentLog("terminal").Error().Err(err).Msg("anzeigezeit speichern")
		http.Error(w, "Die Anzeigezeit konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	h.notifySlideTerminals()
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// TerminalSlideRuleDeleteWeb: POST /terminal-slides/{id}/rules/{rid}/delete.
func (h *Handler) TerminalSlideRuleDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.slidesAllowed(w, r) {
		return
	}
	docID, ok := h.slideDocID(r)
	rid := chi.URLParam(r, "rid")
	if !ok || !slideUUIDRe.MatchString(rid) {
		http.NotFound(w, r)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM doc_show_rules WHERE id = $1::uuid AND document_id = $2::uuid`, rid, docID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("terminal").Error().Err(err).Msg("anzeigezeit löschen")
		http.Error(w, "Die Anzeigezeit konnte nicht gelöscht werden", http.StatusInternalServerError)
		return
	}
	h.notifySlideTerminals()
	http.Redirect(w, r, "/terminal-slides/"+chi.URLParam(r, "id"), http.StatusSeeOther)
}
