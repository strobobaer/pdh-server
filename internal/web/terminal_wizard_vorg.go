package web

// Vorgänge und Wartungen als Assistent am Anlagenterminal (Paket „Terminal-Assistent 2“): ein Bildschirm statt Liste,
// Fenster und Seitenwechsel. Die Seiten GET /terminal/assistent/vorgaenge (Störung, Ticket, Aufgabe) und
// /terminal/assistent/wartung (Wartungsaufträge) tragen die Vorgänge der Anlage im Anfangsdatenblock; die Leseroutes
// …/liste (neu laden, z. B. nach einem Kartenwechsel) und …/detail?sel=<art>:<id> (Beschreibung, Fälligkeit, Grund der
// Sperre) liefern JSON. Geschrieben wird über die Wege der Vorgänge (terminal_vorgaenge.go) mit
// Accept: application/json. Sicht und Rechte sind die der Vorgangsleiste und der Vorgangsseite: dieselben Funktionen
// (vorgActorFor, vorgCan, vorgLoad, leisteRights), derselbe Schalter (fn_vorgaenge bzw. fn_wartungen).

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Anzeige in Anfangsdaten und Leseroute.
type terminalVorgKindJSON struct {
	Type   string `json:"type"`
	Label  string `json:"label"`
	Plural string `json:"plural"`
}

type terminalVorgPersonJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type terminalVorgItemJSON struct {
	Sel      string                   `json:"sel"`
	Type     string                   `json:"type"`
	ID       string                   `json:"id"`
	Title    string                   `json:"title"`
	Path     string                   `json:"path"`
	Group    string                   `json:"group"` // open | work | wait
	Status   string                   `json:"status"`
	Due      string                   `json:"due,omitempty"`
	Overdue  bool                     `json:"overdue,omitempty"`
	Wait     string                   `json:"wait,omitempty"` // „Wiedervorlage …“
	WaitDue  bool                     `json:"waitDue,omitempty"`
	People   []terminalVorgPersonJSON `json:"people"`
	Mine     bool                     `json:"mine"`
	CanAct   bool                     `json:"canAct"`
	CanDone  bool                     `json:"canDone"`
	Here     string                   `json:"here,omitempty"` // Rundgang: „Station 3 von 5 hier“
	Stations []string                 `json:"stations,omitempty"`
	Check    bool                     `json:"check,omitempty"` // laufende Wartung mit Checkliste: Unterbrechen statt Warten
}

type terminalVorgWizData struct {
	Kinds    []terminalVorgKindJSON   `json:"kinds"`
	Items    []terminalVorgItemJSON   `json:"items"`
	People   []terminalVorgPersonJSON `json:"people"` // Auswahl „Wer arbeitet daran?“ (Personenauswahl des Terminals)
	Dept     map[string]string        `json:"dept,omitempty"`
	ReadOnly bool                     `json:"readOnly"`
	Why      string                   `json:"why,omitempty"` // Grund, wenn nur gelesen wird
	Card     bool                     `json:"card"`
	Person   string                   `json:"person"`
	More     int                      `json:"more,omitempty"` // nicht gezeigte offene Vorgänge
	Sel      string                   `json:"sel,omitempty"`  // vorgewählter Vorgang (?sel=art:id)
	Miss     bool                     `json:"miss,omitempty"` // ?sel= nannte einen Vorgang, der nicht (mehr) in der Liste steht
	Act      string                   `json:"act,omitempty"`  // vorgewählte Aktion aus der Vorgangsleiste (?act=start|ergaenzen|fertig)
	PDH      bool                     `json:"pdh,omitempty"`  // „In PDH öffnen“ (nur Wartungen, nur mit Karte)
}

// terminalVorgWizard: Eintrag für den Vorgangs-Assistenten. kinds = Arten (fault, ticket, task bzw. maintenance).
func terminalVorgWizard(fn, sw, title string, kinds []string) terminalWizardDef {
	return terminalWizardDef{
		Fn: fn, Switch: sw, Title: title, Vorg: kinds,
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			a := setupActor{ID: uid, Can: true} // die Liste entscheidet je Art und Zeile (CanAct); ohne alles steht „Nichts zu sehen“
			if act, err := h.vorgActorFor(r, uid); err == nil && act.Card != nil {
				a.ID, a.Name, a.Card = act.Card.ID, strings.TrimSpace(act.Card.FirstName+" "+act.Card.LastName), true
			}
			return a
		},
	}
}

// vorgKindVisible: sieht dieses Terminal Vorgänge der Art k? Eine Regel für Liste und Detail. Wartungen wie früher
// (terminal_wartung.go) nur mit Karte und dem Ansichtsrecht dieser Person; die anderen Arten nach der Sicht des Terminals.
func (h *Handler) vorgKindVisible(r *http.Request, p terminalPage, uid string, act vorgActor, k vorgKind) bool {
	switch k.Type {
	case "fault":
		return p.CanFaults
	case "ticket":
		return p.CanTickets
	case vorgMaintKind.Type:
		return act.Card != nil && h.cardPersonCan(r.Context(), act.Card, k.ViewPerm, "infrastructure", p.InfraID)
	}
	return h.terminalUserCan(r, uid, k.ViewPerm, p.InfraID)
}

// terminalVorgData sammelt Reiter, Vorgänge und Personen des Assistenten (wie die Vorgangsleiste: Sicht je Art, Recht je Zeile).
func (h *Handler) terminalVorgData(r *http.Request, p terminalPage, uid string, kinds []string) (terminalVorgWizData, error) {
	d := terminalVorgWizData{Kinds: []terminalVorgKindJSON{}, Items: []terminalVorgItemJSON{}, People: []terminalVorgPersonJSON{}}
	if h.db == nil {
		return d, nil
	}
	ctx := r.Context()
	act, err := h.vorgActorFor(r, uid)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("kartensitzung lesen")
	}
	device := h.terminalScreen(r)
	if act.Card != nil {
		d.Card, d.Person = true, strings.TrimSpace(act.Card.FirstName+" "+act.Card.LastName)
	}
	d.ReadOnly = !act.canWrite(device)
	switch {
	case !device:
		d.Why = "Vorgänge bearbeitet nur das Terminal selbst."
	case d.ReadOnly:
		d.Why = "Nur Ansicht – zum Bearbeiten bitte die Karte vorhalten."
	}
	if act.Card == nil && len(kinds) == 1 && kinds[0] == vorgMaintKind.Type {
		d.ReadOnly, d.Why = true, "Wartungen zeigt das Terminal nur mit Karte – bitte mit der Karte anmelden."
	}
	tree := h.terminalPlantTree(r, p.InfraID, p.Name)
	tree.Round = h.roundSight(r, act)
	for _, typ := range kinds {
		k, ok := vorgKindOf(typ)
		if !ok {
			continue
		}
		if !h.vorgKindVisible(r, p, uid, act, k) {
			continue
		}
		g, err := h.vorgLoad(ctx, tree, k)
		if err != nil {
			return d, err
		}
		d.Kinds = append(d.Kinds, terminalVorgKindJSON{Type: k.Type, Label: k.Label, Plural: k.Plural})
		d.More += g.More()
		for i := range g.Items {
			it := &g.Items[i]
			h.leisteRights(r, &p, act, d.ReadOnly, k, it)
			j := terminalVorgItemJSON{Sel: it.Sel(), Type: it.Type, ID: it.ID, Title: it.Title, Path: it.Path, Group: it.Group,
				Status: it.StatusLabel(), Due: it.Due, Overdue: it.Overdue, Wait: it.Wait, WaitDue: it.WaitDue, People: []terminalVorgPersonJSON{}, CanAct: it.CanAct, CanDone: it.CanDone, Here: it.Here, Stations: it.Stations, Check: it.Check}
			for _, pe := range it.People {
				j.People = append(j.People, terminalVorgPersonJSON{ID: pe.ID, Name: pe.Name})
				if act.Card != nil && pe.ID == act.Card.ID && it.Group != "open" {
					j.Mine = true
				}
			}
			d.Items = append(d.Items, j)
		}
	}
	// „In PDH öffnen“ (nur Wartungen): geht nur mit Karte und nur, wenn die Funktion am Terminal erlaubt ist (terminal_pdh.go)
	d.PDH = act.Card != nil && len(kinds) == 1 && kinds[0] == vorgMaintKind.Type
	if d.Card || !d.ReadOnly {
		people, err := h.terminalPickPeople(ctx, uid)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("mitarbeitende lesen")
		}
		for _, pe := range people {
			d.People = append(d.People, terminalVorgPersonJSON{ID: pe.ID, Name: pe.Name})
		}
	}
	return d, nil
}

// terminalVorgFill trägt die Daten in die Anfangsdaten der Seite ein; ?sel=art:id wählt einen Vorgang vor, wenn es ihn gibt.
func (h *Handler) terminalVorgFill(r *http.Request, p terminalPage, uid string, d terminalWizardDef, data *terminalWizData) {
	v, err := h.terminalVorgData(r, p, uid, d.Vorg)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("vorgänge für den assistenten lesen")
		data.Err = "Die Vorgänge konnten nicht geladen werden."
		return
	}
	if sel := r.URL.Query().Get("sel"); sel != "" {
		v.Miss = true
		for _, it := range v.Items {
			if it.Sel == sel {
				v.Sel, v.Miss = sel, false
				if act := r.URL.Query().Get("act"); act == "start" || act == "ergaenzen" || act == "fertig" || act == "unterbrechen" {
					v.Act = act
				}
			}
		}
	}
	data.Vorg = &v
	data.Person, data.Card = v.Person, v.Card
}

// TerminalWizardVorgList: GET /terminal/assistent/<fn>/liste – die Daten frisch (nach Kartenwechsel, Rückkehr zur Liste).
func (h *Handler) TerminalWizardVorgList(d terminalWizardDef) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, uid, ok := h.terminalSetupGate(w, r, "assistent")
		if !ok {
			return
		}
		v, err := h.terminalVorgData(r, p, uid, d.Vorg)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("vorgänge für den assistenten lesen")
			terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: "Die Vorgänge konnten nicht geladen werden."})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		terminalJSON(w, http.StatusOK, v)
	}
}

// TerminalWizardVorgDetail: GET /terminal/assistent/<fn>/detail?sel=<art>:<id> – Beschreibung, Fälligkeit und – wenn der Vorgang
// nicht bearbeitet werden kann – der Grund. Nur Vorgänge der Anlage des Terminals und der Arten dieses Assistenten.
func (h *Handler) TerminalWizardVorgDetail(d terminalWizardDef) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, uid, ok := h.terminalSetupGate(w, r, "assistent")
		if !ok {
			return
		}
		typ, id, found := strings.Cut(r.URL.Query().Get("sel"), ":")
		allowed := false
		for _, k := range d.Vorg {
			allowed = allowed || k == typ
		}
		if !found || !allowed {
			terminalWizSend(w, http.StatusNotFound, terminalWizReply{Step: "vorgang", Reload: true, Error: vorgNotices["gone"]})
			return
		}
		tree := h.terminalPlantTree(r, p.InfraID, p.Name)
		act, _ := h.vorgActorFor(r, uid)
		tree.Round = h.roundSight(r, act)
		it, okOne, err := h.vorgLoadOne(r.Context(), tree, typ, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("vorgang lesen")
			terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: "Die Daten konnten nicht geladen werden."})
			return
		}
		if !okOne {
			terminalWizSend(w, http.StatusNotFound, terminalWizReply{Step: "vorgang", Reload: true, Error: vorgNotices["gone"]})
			return
		}
		k := vorgMustKind(typ)
		if !h.vorgKindVisible(r, p, uid, act, k) { // dieselbe Sicht wie die Liste
			terminalWizSend(w, http.StatusNotFound, terminalWizReply{Step: "vorgang", Reload: true, Error: vorgNotices["gone"]})
			return
		}
		// derselbe Weg wie die Vorgangsleiste: Sicht der Art prüft die Liste; hier das Recht je Zeile für den Grund
		device := h.terminalScreen(r)
		readOnly := !act.canWrite(device)
		h.leisteRights(r, &p, act, readOnly, k, &it)
		out := map[string]any{"desc": "", "due": "", "overdue": false, "lock": "", "canAct": it.CanAct, "canDone": it.CanDone}
		if !it.CanAct {
			out["lock"] = h.vorgReason(r, readOnly, device, k.EditPerm, it)
		}
		dueSQL := `NULL::timestamptz`
		if k.Type == vorgMaintKind.Type {
			dueSQL = `due_date`
		}
		var desc string
		var due *time.Time
		var status string
		if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(description, ''), `+dueSQL+`, status::text FROM `+k.Table+` WHERE id = $1::uuid`, it.ID).Scan(&desc, &due, &status); err == nil {
			if utf8.RuneCountInString(desc) > 400 {
				desc = string([]rune(desc)[:400]) + " …"
			}
			out["desc"] = desc
			if due != nil {
				out["due"], out["overdue"] = deDate(*due), (status != waitStatus || h.maintLate(r.Context(), []string{it.ID})[it.ID]) && due.Before(localDayStart(time.Now()))
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		terminalJSON(w, http.StatusOK, out)
	}
}
