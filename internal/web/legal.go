package web

// Wissen › Rechtsquellen (Migration 283, Entscheidung F4): kleine Liste der Rechtsgrundlagen mit
// Fundstelle, Link, Abrufdatum, Kennzeichen (G/V/S/U) und Art.
//
//	GET  /rechtsquellen                Liste (legal.view), ?neu=1 bzw. ?edit=<id> mit Formular
//	POST /rechtsquellen[/{id}]         anlegen bzw. ändern (legal.edit)
//	POST /rechtsquellen/{id}/delete    endgültig löschen (legal.admin)
//
// Die Liste gilt für das ganze Unternehmen: Ändern und Löschen verlangen das Recht überall
// (gateRules mit gateEverywhere und hier noch einmal).

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	permLegalView  = "legal.view"
	permLegalEdit  = "legal.edit"
	permLegalAdmin = "legal.admin"
)

type legalChoice struct{ Key, Label string }

// legalMarks: Kennzeichen der Quelle (Entwurf Abschnitt 5).
var legalMarks = []legalChoice{
	{"G", "G – Gesetzestext gelesen"},
	{"V", "V – Verwaltungsanweisung"},
	{"S", "S – Fachquelle"},
	{"U", "U – unsicher, Original nicht gelesen"},
}

var legalKinds = []legalChoice{
	{"gesetz", "Gesetz"}, {"verwaltung", "Verwaltung"}, {"praxis", "Praxisempfehlung"},
}

func legalLabel(list []legalChoice, key string) string {
	for _, c := range list {
		if c.Key == key {
			return c.Label
		}
	}
	return ""
}

type legalSource struct {
	ID, Key, Title, Citation, URL string
	Retrieved, RetrievedText      string // JJJJ-MM-TT und TT.MM.JJJJ
	Mark, Kind, KindLabel         string
}

// LegalData: Seite „Rechtsquellen“.
type LegalData struct {
	BaseData
	Sources            []legalSource
	Kinds, Marks       []legalChoice
	CanEdit, CanDelete bool
	ShowForm           bool
	Form               legalSource
	Message, Error     string
}

func (h *Handler) canLegalView(r *http.Request) bool {
	return h.hasPerm(r, permLegalView) || h.hasPerm(r, permLegalEdit)
}

// parseLegalForm prüft die Eingaben; today (JJJJ-MM-TT) begrenzt das Abrufdatum. Die Eingaben
// stehen auch bei einem Fehler im Ergebnis, damit das Formular sie wieder zeigt.
func parseLegalForm(v url.Values, today string) (legalSource, error) {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	s := legalSource{Title: get("title"), Citation: get("citation"), URL: get("url"),
		Retrieved: get("retrieved_on"), Mark: get("mark"), Kind: get("kind")}
	switch {
	case s.Title == "" || len([]rune(s.Title)) > 200:
		return s, uiError("Bitte einen Titel angeben (höchstens 200 Zeichen).")
	case len([]rune(s.Citation)) > 2000:
		return s, uiError("Die Fundstelle ist zu lang (höchstens 2000 Zeichen).")
	case legalLabel(legalMarks, s.Mark) == "":
		return s, uiError("Bitte ein Kennzeichen wählen.")
	case legalLabel(legalKinds, s.Kind) == "":
		return s, uiError("Bitte eine Art wählen.")
	}
	if s.URL != "" {
		u, err := url.Parse(s.URL)
		if err != nil || len(s.URL) > 2000 || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return s, uiError("Der Link muss mit https:// oder http:// beginnen.")
		}
	}
	if s.Retrieved != "" {
		d, err := time.Parse("2006-01-02", s.Retrieved)
		if err != nil || d.Format("2006-01-02") > today {
			return s, uiError("Bitte beim Abrufdatum einen Tag angeben, der nicht in der Zukunft liegt.")
		}
	}
	return s, nil
}

func (h *Handler) legalSources(ctx context.Context, lang string) ([]legalSource, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(key, ''), title, citation, url,
		COALESCE(to_char(retrieved_on, 'YYYY-MM-DD'), ''), COALESCE(to_char(retrieved_on, 'DD.MM.YYYY'), ''), mark, kind
		FROM legal_sources ORDER BY title, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []legalSource
	for rows.Next() {
		var s legalSource
		if err := rows.Scan(&s.ID, &s.Key, &s.Title, &s.Citation, &s.URL, &s.Retrieved, &s.RetrievedText, &s.Mark, &s.Kind); err != nil {
			return nil, err
		}
		s.KindLabel = tr(lang, legalLabel(legalKinds, s.Kind))
		out = append(out, s)
	}
	return out, rows.Err()
}

// renderLegal zeigt die Liste; form != nil zeigt dazu das Formular (auch nach einem Fehler).
func (h *Handler) renderLegal(w http.ResponseWriter, r *http.Request, form *legalSource, editID string, status int, errText string) {
	lang := h.requestLang(r)
	d := LegalData{BaseData: h.baseData(r, "legal", "Rechtsquellen", "Wissen"), Kinds: legalKinds, Marks: legalMarks,
		CanEdit: h.hasPermEverywhere(r, permLegalEdit), CanDelete: h.hasPermEverywhere(r, permLegalAdmin), Error: errText}
	d.BaseData.LegalEditAll = d.CanEdit // Menüband (page_actions.go)
	switch r.URL.Query().Get("ok") {
	case "saved":
		d.Message = tr(lang, "Gespeichert.")
	case "deleted":
		d.Message = tr(lang, "Gelöscht.")
	}
	var err error
	if d.Sources, err = h.legalSources(r.Context(), lang); err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("liste lesen")
		d.Error = tr(lang, "Die Rechtsquellen konnten nicht gelesen werden. Bitte später erneut versuchen.")
	}
	if form == nil && d.CanEdit {
		if id := r.URL.Query().Get("edit"); id != "" {
			for i := range d.Sources {
				if d.Sources[i].ID == id {
					form, editID = &d.Sources[i], id
				}
			}
		} else if r.URL.Query().Get("neu") == "1" {
			form = &legalSource{Retrieved: time.Now().In(workLocation).Format("2006-01-02"), Mark: "S", Kind: "praxis"}
		}
	}
	if form != nil && d.CanEdit {
		d.ShowForm, d.Form = true, *form
		d.Form.ID = editID
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "legal", d)
}

// LegalPage: GET /rechtsquellen
func (h *Handler) LegalPage(w http.ResponseWriter, r *http.Request) {
	if !h.canLegalView(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung: Dafür brauchst du das Recht „Rechtsquellen: ansehen“."), http.StatusForbidden)
		return
	}
	h.renderLegal(w, r, nil, "", http.StatusOK, "")
}

// LegalSaveWeb: POST /rechtsquellen und /rechtsquellen/{id}
func (h *Handler) LegalSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalEdit) {
		http.Error(w, tr(lang, "Keine Berechtigung: Rechtsquellen ändern darf, wer das Recht dafür in allen Abteilungen hat."), http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if id != "" && !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	s, err := parseLegalForm(r.PostForm, time.Now().In(workLocation).Format("2006-01-02"))
	if err != nil {
		h.renderLegal(w, r, &s, id, http.StatusBadRequest, tr(lang, err.Error()))
		return
	}
	var by any
	if u := getUser(r); u.ID != "" {
		by = u.ID
	}
	args := []any{s.Title, s.Citation, s.URL, s.Retrieved, s.Mark, s.Kind, by}
	if id == "" {
		_, err = h.db.Exec(r.Context(), `INSERT INTO legal_sources (title, citation, url, retrieved_on, mark, kind, updated_by)
			VALUES ($1, $2, $3, NULLIF($4, '')::date, $5, $6, $7::uuid)`, args...)
	} else {
		var tag interface{ RowsAffected() int64 }
		tag, err = h.db.Exec(r.Context(), `UPDATE legal_sources SET title = $1, citation = $2, url = $3, retrieved_on = NULLIF($4, '')::date,
			mark = $5, kind = $6, updated_by = $7::uuid, updated_at = now() WHERE id = $8::uuid`, append(args, id)...)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New(tr(lang, "Diesen Eintrag gibt es nicht mehr."))
		}
	}
	if err != nil {
		h.renderLegal(w, r, &s, id, http.StatusConflict, tr(lang, plainErr(err)))
		return
	}
	http.Redirect(w, r, "/rechtsquellen?ok=saved", http.StatusSeeOther)
}

// LegalDeleteWeb: POST /rechtsquellen/{id}/delete
func (h *Handler) LegalDeleteWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.hasPermEverywhere(r, permLegalAdmin) {
		http.Error(w, tr(lang, "Keine Berechtigung: Löschen darf nur der Bereichsadministrator der Rechtsquellen."), http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM legal_sources WHERE id = $1::uuid`, id); err != nil {
		h.renderLegal(w, r, nil, "", http.StatusConflict, tr(lang, plainErr(err)))
		return
	}
	http.Redirect(w, r, "/rechtsquellen?ok=deleted", http.StatusSeeOther)
}
