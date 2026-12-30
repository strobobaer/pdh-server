package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/pkg/database"
)

// Terminal › Werkzeugwechsel (/terminal/werkzeug, Schalter „Werkzeugwechsel“, Vorgabe aus; Werkzeugarchiv Paket 4).
//   - Nur mit Karte: Jeder Wechsel gehört zu einer Person, es zählen ihre Rechte. Ohne Karte kommt die Bitte um Anmeldung.
//   - Angeboten werden die Einsatzstellen im Anlagenbaum des Terminals, an denen die Person wechseln darf.
//   - Laden, prüfen und buchen wie der Assistent am PC (tooling_change.go); nur die Darstellung ist eine andere.
//   - Wechselt die Anmeldung, wird nichts gebucht (Feld „person“).

const terminalToolURL = "/terminal/werkzeug"

// terminalToolPage: Daten der Terminalseite.
type terminalToolPage struct {
	Person, PersonID string
	Known            bool // Anmeldung gelesen (terminal.js, wie terminalErfPage)
	NeedCard         bool
	NoRight          bool
	Error            string // Seite konnte nicht geladen werden
	D                *toolingChangeData
}

const (
	terminalToolFailed   = "Die Werkzeuge konnten gerade nicht geladen werden."
	terminalToolNotSaved = " Es ist nichts gebucht."
	terminalToolChanged  = "Die Anmeldung am Terminal hat gewechselt." + terminalToolNotSaved + " Bitte neu eintragen."
)

// terminalToolStart: Seite und Person. pr = Anfrage mit der Person, nil = hier geht es nicht weiter (die Seite sagt warum).
func (h *Handler) terminalToolStart(r *http.Request, p *terminalPage, uid string) (pr *http.Request, tree terminalPlantTree, person string) {
	// nur am Bildschirm des Terminals (Gerätesitzung oder Testansicht), wie die anderen Buchungen mit Karte
	if !h.terminalScreen(r) {
		p.Tool.NeedCard, p.Tool.Known = true, true
		return nil, tree, ""
	}
	q, u, err := h.formTermPerson(r, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("werkzeugwechsel: anmeldung lesen")
		p.Tool.Error = terminalToolFailed
		return nil, tree, ""
	}
	p.Tool.Known = true
	if u == nil {
		p.Tool.NeedCard = true
		return nil, tree, ""
	}
	q = q.WithContext(context.WithValue(q.Context(), langCtxKey{}, "de")) // Terminalseiten sind deutsch
	p.Tool.Person, p.Tool.PersonID = strings.TrimSpace(u.FirstName+" "+u.LastName), u.ID
	if !h.toolingMay(q, permToolingChange) {
		p.Tool.NoRight = true
		return nil, tree, u.ID
	}
	return q, h.terminalPlantTree(r, p.InfraID, p.Name), u.ID
}

// terminalToolShow zeigt Auswahl, Formular oder Ergebnis; form und bad nach einem Fehler.
func (h *Handler) terminalToolShow(w http.ResponseWriter, pr *http.Request, p terminalPage, tree terminalPlantTree, place string, form url.Values, bad error, status int) {
	d := &toolingChangeData{BaseData: BaseData{Lang: "de"}, In: pr.URL.Query().Get("rein"), F: form, Step: tooling.StepOf(bad), Now: toolingNow(), Once: newBookOnce(), in: tree.ok}
	if bad != nil {
		d.Err, d.ErrField = toolingErr("de", bad), errField(bad)
	}
	status, err := h.toolingChangeLoad(pr, d, place, status)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("werkzeugwechsel laden")
		p.Tool.Error, status = terminalToolFailed, http.StatusInternalServerError
	} else {
		p.Tool.D = d
	}
	h.terminalToolRender(w, p, status)
}

func (h *Handler) terminalToolRender(w http.ResponseWriter, p terminalPage, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	h.renderTerminal(w, p)
}

// TerminalToolPage: GET /terminal/werkzeug[?stelle=|?code=|?rein=|?fertig=1&stelle=&raus=].
func (h *Handler) TerminalToolPage(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.terminalSetupGate(w, r, "werkzeug")
	if !ok {
		return
	}
	pr, tree, _ := h.terminalToolStart(r, &p, uid)
	if pr == nil {
		h.terminalToolRender(w, p, http.StatusOK)
		return
	}
	h.terminalToolShow(w, pr, p, tree, r.URL.Query().Get("stelle"), nil, nil, http.StatusOK)
}

// TerminalToolSave: POST /terminal/werkzeug.
func (h *Handler) TerminalToolSave(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	p, uid, ok := h.terminalSetupGate(w, r, "werkzeug")
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Die Eingabe konnte nicht gelesen werden.", http.StatusBadRequest)
		return
	}
	pr, tree, person := h.terminalToolStart(r, &p, uid)
	if pr == nil {
		if p.Tool.NeedCard {
			p.Tool.Error = "Die Anmeldung ist abgelaufen." + terminalToolNotSaved
		}
		h.terminalToolRender(w, p, http.StatusForbidden)
		return
	}
	f := r.PostForm
	if f.Get("person") != person { // die Eingaben stammen von jemand anderem
		h.terminalToolShow(w, pr, p, tree, "", nil, errors.New(terminalToolChanged), http.StatusConflict)
		return
	}
	place := strings.TrimSpace(f.Get("stelle"))
	infra := ""
	var err error
	if bareUUIDRe.MatchString(place) {
		infra, err = h.toolingPlaceInfra(pr.Context(), place)
	}
	if err == nil && !tree.ok(infra) {
		err = errTerminalToolPlace
	}
	if err != nil {
		h.terminalToolShow(w, pr, p, tree, "", nil, err, http.StatusForbidden)
		return
	}
	in, res, err := h.toolingChangeBook(pr, f, person, terminalToolURL, terminalToolWithin(uid, place))
	switch {
	case errors.Is(err, errBookDone): // doppelt getippt: der Wechsel steht schon
		http.Redirect(w, r, terminalToolURL+"?fertig=1&stelle="+in.PlaceID+"&raus="+in.ExpectUse, http.StatusSeeOther)
	case errors.Is(err, tooling.ErrStale):
		h.terminalToolShow(w, pr, p, tree, place, nil, err, http.StatusConflict)
	case errors.Is(err, errTerminalToolPlace): // eben umgehängt: neuer Baum, zurück zur Auswahl
		h.terminalToolShow(w, pr, p, h.terminalPlantTree(pr, p.InfraID, p.Name), "", nil, err, http.StatusForbidden)
	case err != nil:
		h.terminalToolShow(w, pr, p, tree, place, f, err, http.StatusUnprocessableEntity)
	default:
		http.Redirect(w, r, terminalToolURL+"?fertig=1&stelle="+in.PlaceID+"&raus="+res.OutUse, http.StatusSeeOther)
	}
}

var errTerminalToolPlace = &database.Refusal{Msg: "Diese Einsatzstelle gehört nicht zu diesem Terminal."}

// terminalToolWithin prüft unter den Sperren der Buchung, ob die Einsatzstelle noch zum Terminal gehört: Ihre Anlage und alle
// darüber sind dann gesperrt (toolingBasis.lock), die Anlage des Terminals sperrt die Abfrage selbst.
func terminalToolWithin(term, place string) func(context.Context, pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		var root string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(terminal_infrastructure_id::text, '') FROM users WHERE id = $1::uuid FOR SHARE`, term).Scan(&root); err != nil {
			return err
		}
		if root == "" {
			return errTerminalToolPlace
		}
		var ok bool // Weg von der Anlage der Einsatzstelle bis zur Anlage des Terminals; darunter ist nichts stillgelegt
		err := tx.QueryRow(ctx, `WITH RECURSIVE up AS (
				SELECT i.id, i.parent_id, i.active AND i.hidden_at IS NULL AS shown FROM infrastructure i JOIN tooling_places p ON p.infrastructure_id = i.id WHERE p.id = $1::uuid
				UNION SELECT i.id, i.parent_id, i.active AND i.hidden_at IS NULL FROM infrastructure i JOIN up ON i.id = up.parent_id WHERE up.id <> $2::uuid)
			SELECT COALESCE(bool_or(id = $2::uuid) AND bool_and(shown OR id = $2::uuid), false) FROM up`, place, root).Scan(&ok)
		if err == nil && !ok {
			err = errTerminalToolPlace
		}
		return err
	}
}

// TerminalToolSuggest: GET /terminal/werkzeug/vorschlag?stelle=&at= – Vorschläge für die Laufleistung.
func (h *Handler) TerminalToolSuggest(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.terminalSetupGate(w, r, "werkzeug")
	if !ok {
		return
	}
	pr, tree, _ := h.terminalToolStart(r, &p, uid)
	place := r.URL.Query().Get("stelle")
	if pr != nil && bareUUIDRe.MatchString(place) {
		if infra, err := h.toolingPlaceInfra(r.Context(), place); err == nil && tree.ok(infra) {
			h.ToolingSuggestWeb(w, pr)
			return
		}
	}
	http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
}
