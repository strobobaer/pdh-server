package web

import (
	"net/http"
	"net/url"
	"strings"

	"pdh/internal/core/readings"
)

// Terminal › Erfassen (/terminal/erfassen, Schalter „Erfassen“, 0.82.469): Tanken und Zählerstände am Terminal.
//   - Geräte: Geräte, Fahrzeuge und Gebäude mit Messgröße im Anlagenbaum des Terminals oder mit Standort darin.
//   - Mit Karte zählt die Person: ihre Rechte an der Anlage, sie steht am Wert.
//   - Ohne Karte gilt die Regel vom Materialbuchen: nur in der Betriebsart „ohne Karte“ und nur mit dem Recht des
//     Terminal-Benutzers in der Abteilung des Geräts (ansehen und eintragen, wie bei einer Person).
// Gespeichert wird über captureSave wie auf der Seite „Erfassen“ (equipment_capture.go, readings_capture.go).

const terminalErfURL = "/terminal/erfassen"

// terminalErfPage: Daten der Terminalseite „Erfassen“.
type terminalErfPage struct {
	Person   string // angemeldete Person ("" = ohne Karte)
	PersonID string // für das verborgene Feld „person“: wechselt die Anmeldung, wird nichts gespeichert
	Known    bool   // Anmeldung gelesen; sonst lädt terminal.js bei einem Kartenwechsel nicht neu (keine Schleife)
	NeedCard bool   // ohne Karte darf hier nichts eingetragen werden
	Query    string
	Total    int
	More     bool
	Devices  []captureDevice
	Form     *captureForm
	Message  string
	Error    string
}

// terminalErfActor: wer am Terminal einträgt. r2 ist die Anfrage mit der Person (mit Karte), sonst r.
type terminalErfActor struct {
	r2       *http.Request
	card     bool
	id, name string
	can      func(infraID string) bool
}

func (h *Handler) terminalErfActorFor(r *http.Request, uid string) (terminalErfActor, bool, error) {
	a, err := h.vorgActorFor(r, uid)
	if err != nil {
		return terminalErfActor{}, false, err
	}
	if !a.canWrite(h.terminalScreen(r)) {
		return terminalErfActor{r2: r}, false, nil
	}
	if a.Card == nil {
		return terminalErfActor{r2: r, id: uid, can: func(infraID string) bool {
			return h.terminalRoleCan(r, uid, "infrastructure.view", infraID) &&
				(h.terminalRoleCan(r, uid, permReadings, infraID) || h.terminalRoleCan(r, uid, "infrastructure.edit", infraID))
		}}, true, nil
	}
	pr, person, err := h.formTermPerson(r, uid)
	if err != nil || person == nil {
		return terminalErfActor{r2: r}, false, err
	}
	return terminalErfActor{r2: pr, card: true, id: person.ID, name: strings.TrimSpace(person.FirstName + " " + person.LastName),
		can: func(infraID string) bool { return h.maySeeReadings(pr, infraID) && h.mayEnterReadings(pr, infraID) }}, true, nil
}

// terminalErfDevices: Geräte dieses Terminals, an denen act eintragen darf.
func (h *Handler) terminalErfDevices(r *http.Request, p terminalPage, act terminalErfActor) ([]captureDevice, error) {
	tree := h.terminalPlantTree(r, p.InfraID, p.Name)
	ids := make([]string, 0, len(tree.Nodes))
	for id := range tree.Nodes {
		ids = append(ids, id)
	}
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text, i.name, i.type::text, COALESCE(l.to_id, i.parent_id)::text
		FROM infrastructure i
		LEFT JOIN asset_links l ON l.from_kind = 'infrastructure' AND l.from_id = i.id AND l.to_kind = 'infrastructure' AND l.role = 'located_at'
		WHERE i.active AND i.hidden_at IS NULL AND (i.id = ANY($1::uuid[]) OR l.to_id = ANY($1::uuid[]))`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sight := h.terminalSight(r)
	var found []captureDevice
	var pick []string
	for rows.Next() {
		var d captureDevice
		var typ string
		var site *string
		if err := rows.Scan(&d.ID, &d.Name, &typ, &site); err != nil {
			return nil, err
		}
		if !equipmentBranch(infraTypeGroup(typ)) || sight.Locked(d.ID) {
			continue
		}
		d.TypeLabel = infraTypeLabel(typ)
		if site != nil {
			d.Site = tree.Nodes[*site].Name // fremde Standorte ohne Namen
		}
		found, pick = append(found, d), append(pick, d.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	has, err := readings.WithMeasures(r.Context(), h.db, pick)
	if err != nil {
		return nil, err
	}
	var out []captureDevice
	for _, d := range found {
		if has[d.ID] && act.can(d.ID) {
			out = append(out, d)
		}
	}
	sortCaptureDevices(out)
	return out, nil
}

const (
	terminalErfFailed   = "Die Daten konnten nicht geladen werden."
	terminalErfNotSaved = " Es ist nichts gespeichert."
	terminalErfChanged  = "Die Anmeldung am Terminal hat gewechselt." + terminalErfNotSaved + " Bitte neu eintragen."
)

// terminalErfShow: die Terminalseite auch bei Fehlern – mit Meldung und „Zurück“, nie eine reine Textseite.
func (h *Handler) terminalErfShow(w http.ResponseWriter, p terminalPage, status int, errText string) {
	p.Erf.Error = errText
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	h.renderTerminal(w, p)
}

// pick: Geräteliste mit Suche.
func (e *terminalErfPage) pick(list []captureDevice, q string) {
	e.Query, e.Total = strings.TrimSpace(q), len(list)
	e.Devices = captureSearch(list, e.Query)
	if len(e.Devices) > captureListLimit {
		e.Devices, e.More = e.Devices[:captureListLimit], true
	}
}

// TerminalErfassenPage: GET /terminal/erfassen[?q=|?geraet=]
func (h *Handler) TerminalErfassenPage(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.terminalSetupGate(w, r, "erfassen")
	if !ok {
		return
	}
	act, can, err := h.terminalErfActorFor(r, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("erfassen: anmeldung lesen")
		p.Erf.Error = terminalErfFailed
		h.renderTerminal(w, p)
		return
	}
	p.Erf.fillActor(act)
	if !can {
		p.Erf.NeedCard = true
		h.renderTerminal(w, p)
		return
	}
	list, err := h.terminalErfDevices(r, p, act)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("erfassen: geräte laden")
		p.Erf.Error = terminalErfFailed
		h.renderTerminal(w, p)
		return
	}
	q := r.URL.Query()
	if id := q.Get("geraet"); id != "" {
		dev, ok := captureFind(list, id)
		if !ok {
			p.Erf.pick(list, "")
			h.terminalErfShow(w, p, http.StatusNotFound, "Gerät nicht gefunden.")
			return
		}
		if p.Erf.Form, err = h.captureFormFor(r.Context(), dev); err != nil {
			componentLog("terminal").Error().Err(err).Msg("erfassen: messgrößen laden")
			p.Erf.Error = terminalErfFailed
		}
		p.Erf.Message = captureNotices[q.Get("ok")]
	} else {
		p.Erf.pick(list, q.Get("q"))
	}
	h.renderTerminal(w, p)
}

func (e *terminalErfPage) fillActor(a terminalErfActor) {
	e.Known = true
	if a.card {
		e.Person, e.PersonID = a.name, a.id
	}
}

// TerminalErfassenSave: POST /terminal/erfassen (geraet, once, person und die Felder von captureSave)
func (h *Handler) TerminalErfassenSave(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	p, uid, ok := h.terminalSetupGate(w, r, "erfassen")
	if !ok {
		return
	}
	act, can, err := h.terminalErfActorFor(r, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("erfassen: anmeldung lesen")
		h.terminalErfShow(w, p, http.StatusInternalServerError, terminalErfFailed+terminalErfNotSaved)
		return
	}
	p.Erf.fillActor(act)
	if !can {
		p.Erf.NeedCard = true
		h.terminalErfShow(w, p, http.StatusForbidden, "Die Anmeldung ist abgelaufen."+terminalErfNotSaved)
		return
	}
	changed := r.FormValue("person") != p.Erf.PersonID // inzwischen meldete sich jemand an oder ab
	list, err := h.terminalErfDevices(r, p, act)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("erfassen: geräte laden")
		h.terminalErfShow(w, p, http.StatusInternalServerError, terminalErfFailed+terminalErfNotSaved)
		return
	}
	dev, ok := captureFind(list, r.FormValue("geraet"))
	if !ok {
		text := "Gerät nicht gefunden." + terminalErfNotSaved
		if changed {
			text = terminalErfChanged
		}
		p.Erf.pick(list, "")
		h.terminalErfShow(w, p, http.StatusNotFound, text)
		return
	}
	f, err := h.captureFormFor(r.Context(), dev)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("erfassen: messgrößen laden")
		h.terminalErfShow(w, p, http.StatusInternalServerError, terminalErfFailed+terminalErfNotSaved)
		return
	}
	p.Erf.Form = f
	if changed {
		f.Error = terminalErfChanged
	} else if done := h.captureSave(r.WithContext(act.r2.Context()), f, act.id, uid, terminalErfURL); done != "" {
		http.Redirect(w, r, terminalErfURL+"?geraet="+url.QueryEscape(dev.ID)+"&ok="+done, http.StatusSeeOther)
		return
	}
	h.terminalErfShow(w, p, http.StatusUnprocessableEntity, "")
}
