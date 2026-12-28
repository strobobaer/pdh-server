package web

// Assistent am Anlagenterminal (Paket „Terminal-Assistent“): ein Bildschirm statt langer Formulare – Kopf (Titel,
// Anlage, Schrittpunkte, Person, Uhr), Mitte (eine Frage mit großen Tasten, kein Scrollen), Fuß (Abbrechen,
// Zurück, Weiter). Diese Datei ist das gemeinsame Gerüst: die Seite GET /terminal/assistent/<fn>, die Leseroute
// GET /terminal/assistent/<fn>/anlage?infra=<id> (Daten je Anlage, nur mit dem Recht der Funktion) und die
// Auslieferung des Skripts. Die Funktionen (Störung, Ticket, Stillstand, Rüsten, Nachtragen) hängen je einen
// Eintrag in terminalWizardDefs an; die Schreibwege laufen über terminalWizOnce (terminal_once.go).
// Rechte wie an den heutigen Seiten: das Recht des Terminal-Benutzers in der Abteilung der Anlage, Schalter fn_*
// über terminalFnRoute, Gerätesitzung oder Karte.

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh"
)

// terminalWizardDef beschreibt eine Funktion des Assistenten.
type terminalWizardDef struct {
	Fn     string // Adressteil (/terminal/assistent/<Fn>) und Schlüssel im Skript
	Switch string // Schalter für terminalFnRoute
	Title  string
	// Actor liefert die Person und das Recht dieser Funktion (Can) für die Anlage.
	Actor func(h *Handler, r *http.Request, uid, infra string) setupActor
	// Plant liefert die Daten der Leseroute für die Anlage (nur aufgerufen, wenn Actor.Can).
	Plant func(h *Handler, r *http.Request, uid, infra string) map[string]any
	// Extra ergänzt die Anfangsdaten der Seite (nur Rüsten).
	Extra func(d *terminalWizData)
	// Vorg: Arten des Vorgangs-Assistenten (terminal_wizard_vorg.go); gesetzt = Seite ohne Anlagenschritt mit Liste der Vorgänge.
	Vorg []string
	// Ext liefert die Daten einer Funktion ohne Anlagenschritt (Zeiterfassung, HMI, Schichtplan): für die Seite (data.ext) und
	// für GET /terminal/assistent/<Fn>/liste (gleiche Daten, Abfrageparameter der Funktion gelten). redirect gesetzt: die Seite
	// leitet dorthin (z. B. genau ein HMI ohne Wahl). err: die Daten sind nicht ladbar.
	Ext func(h *Handler, r *http.Request, p terminalPage, uid string) (payload any, redirect string, err error)
	// ExtRead: weitere Leseroutes GET /terminal/assistent/<Fn>/<Name> (z. B. IT-Assets suchen), nur hinter dem Schalter.
	ExtRead map[string]func(h *Handler, r *http.Request, p terminalPage, uid string) (any, error)
	// View: reine Anzeige (Schichtplan) – der Fuß hat nur „Zum Start“.
	View bool
	// Pick: die Funktion lässt trotz Ext eine Anlage wählen (Zeiterfassung, Formular) – sonst nur mit Plant.
	Pick bool
}

// terminalWizardDefs: die Funktionen des Assistenten; die Aufgaben je Funktion hängen ihren Eintrag an.
var terminalWizardDefs = []terminalWizardDef{terminalReportWizard("fault"), terminalReportWizard("ticket"), terminalDowntimeWizard(), terminalSetupWizard(),
	terminalVorgWizard("vorgaenge", "vorgaenge", "Vorgänge", []string{"fault", "ticket", "task"}),
	terminalVorgWizard("wartung", "wartungen", "Wartungen", []string{"maintenance"}),
	terminalZeitWizard(), terminalHMIWizard(), terminalPlanWizard(), terminalFormularWizard()}

// terminalWizText: Meldetext der Leseroute von Störung und Ticket (kind leer = Art erfragen).
type terminalWizText struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

// terminalReportWizard: Eintrag für Störung (typ fault) bzw. Ticket (typ ticket). Person aus der Kartensitzung; das
// Recht ist das des Terminal-Benutzers an der gewählten (Unter-)Anlage, nur mit Karte oder in der Gerätesitzung.
// Die Leseroute liefert die Meldetexte der Anlage, die zu typ passen. Geschrieben wird über POST /terminal/stoerung
// bzw. /terminal/ticket mit Accept: application/json (terminalReportSubmitJSON).
func terminalReportWizard(typ string) terminalWizardDef {
	fn := strings.TrimPrefix(terminalReportSelf(typ), "/terminal/")
	return terminalWizardDef{
		Fn: fn, Switch: fn, Title: terminalReportTitle(typ),
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			a := h.terminalSetupActor(r, uid, infra)
			a.Can = (a.Card || h.terminalScreen(r)) && h.terminalReportPerm(r, uid, typ, infra)
			return a
		},
		Plant: func(h *Handler, r *http.Request, uid, infra string) map[string]any {
			texts := []terminalWizText{}
			for _, t := range h.easyTextOptions(r.Context(), "de", h.easyTextsFor(r.Context(), infra)) {
				if t.Type == "both" || t.Type == typ {
					texts = append(texts, terminalWizText{ID: t.ID, Label: t.Label, Kind: t.Kind})
				}
			}
			return map[string]any{"texts": texts}
		},
	}
}

// terminalDowntimeWizard: Eintrag für den Stillstand. Person und Recht wie am Formularweg (terminalDowntimeActor: Karte, sonst
// Terminal-Benutzer in der Gerätesitzung; downtime.edit des Terminal-Benutzers in der Abteilung der Anlage). Die Leseroute
// liefert die Gründe der Anlage (samt geerbten) und den laufenden Stillstand (null, wenn keiner läuft). Geschrieben wird über
// POST /terminal/stillstand/start bzw. /finish mit Accept: application/json (terminalDowntimeActJSON).
func terminalDowntimeWizard() terminalWizardDef {
	return terminalWizardDef{
		Fn: "stillstand", Switch: "stillstand", Title: "Stillstand",
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			return h.terminalDowntimeActor(r, uid, infra)
		},
		Plant: func(h *Handler, r *http.Request, uid, infra string) map[string]any {
			var d terminalDown
			h.terminalDowntimeInfo(r, &d, infra)
			reasons := []map[string]string{}
			for _, x := range d.Reasons {
				reasons = append(reasons, map[string]string{"id": x.ID, "name": x.Name})
			}
			var running any // null, wenn keiner läuft
			if d.Running {
				running = map[string]string{"reason": d.Reason, "since": d.Since}
			}
			return map[string]any{"reasons": reasons, "running": running}
		},
	}
}

// terminalSetupWizard: Eintrag für das Rüsten. Person und Recht wie am Formularweg (terminalSetupActor: Karte, sonst
// Terminal-Benutzer in der Gerätesitzung; setup.edit des Terminal-Benutzers in der Abteilung der Anlage). Die Leseroute liefert
// die Rüsttasten der Anlage (samt geerbten; current = läuft gerade), die laufende Rüstzeit (null, wenn keine läuft), den Text
// „Störung durch Rüsten“ (fault) und nachtragen (mit Rüsttasten und Recht). Geschrieben wird über POST
// /terminal/rusten/start, /finish bzw. /add (Nachtragen) mit Accept: application/json (terminalSetupActJSON).
func terminalSetupWizard() terminalWizardDef {
	return terminalWizardDef{
		Fn: "rusten", Switch: "ruesten", Title: "Rüsten",
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor {
			return h.terminalSetupActor(r, uid, infra)
		},
		Plant: func(h *Handler, r *http.Request, uid, infra string) map[string]any {
			bar := h.setupBarFor(r.Context(), "de", infra, "/terminal/rusten", "", false, "")
			buttons := []map[string]any{}
			for _, b := range bar.Buttons {
				buttons = append(buttons, map[string]any{"id": b.ID, "name": b.Name, "current": b.Current})
			}
			var running any // null, wenn keine läuft
			if bar.Running {
				running = map[string]any{"text": bar.Text, "overrun": bar.Overrun}
			}
			fault := ""
			if bar.Fault {
				fault = bar.Text
			}
			// Nachtragen nur, wenn die Person es darf (Plant läuft nur mit Recht) und es Rüsttasten gibt – wie die Seite (nachtragen=1)
			return map[string]any{"buttons": buttons, "running": running, "fault": fault, "nachtragen": len(buttons) > 0}
		},
		// die festen Auswahlwerte des Nachtragens (Beginn und Dauer in Minuten) – der Server nimmt nur sie an
		Extra: func(d *terminalWizData) { d.Ago, d.Dur = terminalSetupAgo, terminalSetupDur },
	}
}

// terminalWizNode ist ein Knoten des Anlagenbaums im Anfangsdatenblock.
type terminalWizNode struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Parent string `json:"parent"`
}

// terminalWizData sind die Anfangsdaten der Seite (<script type="application/json" id="tw-data">).
type terminalWizData struct {
	Fn       string            `json:"fn"`
	Title    string            `json:"title"`
	Root     string            `json:"root"`
	RootName string            `json:"rootName"`
	Nodes    []terminalWizNode `json:"nodes"`
	Pick     string            `json:"pick"` // Terminal-Anlage, wenn sie keine Unteranlagen hat
	Card     bool              `json:"card"`
	Person   string            `json:"person"`
	Device   bool              `json:"device"`
	Home     string            `json:"home"`
	Back     string            `json:"back"`
	Ago      []terminalChoice  `json:"ago,omitempty"`
	Dur      []terminalChoice  `json:"dur,omitempty"`
	// Vorgangs-Assistent (terminal_wizard_vorg.go): Reiter, Vorgänge, Personen; Err = Liste nicht ladbar
	Vorg *terminalVorgWizData `json:"vorg,omitempty"`
	Err  string               `json:"err,omitempty"`
	// Ext: Daten der Funktionen ohne Anlagenschritt (terminalWizardDef.Ext); View: reine Anzeige
	Ext  any  `json:"ext,omitempty"`
	View bool `json:"view,omitempty"`
	// Site: Lageplan zur Wahl der Anlage (terminal_siteplan.go); fehlt ohne Plan
	Site *terminalSitePlans `json:"site,omitempty"`
}

// terminalWizPage ist das Feld Wiz der Terminalseite im Modus „assistent“.
type terminalWizPage struct {
	Fn, Title string
	Can       bool
	Vorg      bool // Vorgangs-Assistent: bindet den Abschluss-Assistenten des PDH ein
	Data      terminalWizData
}

// terminalWizNodes: alle Knoten des Baums, Wurzel zuerst, danach Tiefensuche in der Reihenfolge der Namen.
func terminalWizNodes(t terminalPlantTree) []terminalWizNode {
	nodes := []terminalWizNode{}
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		n := t.Nodes[id]
		parent := n.Parent
		if id == t.Root {
			parent = ""
		}
		nodes = append(nodes, terminalWizNode{ID: id, Name: n.Name, Parent: parent})
		if depth > 50 {
			return
		}
		for _, k := range t.Kids[id] {
			walk(k, depth+1)
		}
	}
	walk(t.Root, 0)
	return nodes
}

// TerminalWizardPage: GET /terminal/assistent/<fn>
func (h *Handler) TerminalWizardPage(d terminalWizardDef) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, uid, ok := h.terminalSetupGate(w, r, "assistent")
		if !ok {
			return
		}
		tree := h.terminalPlantTree(r, p.InfraID, p.Name)
		a := d.Actor(h, r, uid, p.InfraID)
		data := terminalWizData{
			Fn: d.Fn, Title: d.Title, Root: p.InfraID, RootName: p.Name, Nodes: terminalWizNodes(tree),
			Card: a.Card, Person: a.Name, Device: h.terminalScreen(r), Home: "/terminal/info", Back: "/terminal/neu",
		}
		if len(tree.Kids[p.InfraID]) == 0 {
			data.Pick = p.InfraID
		}
		if a.Can && d.Extra != nil {
			d.Extra(&data)
		}
		if a.Can && d.Vorg != nil {
			h.terminalVorgFill(r, p, uid, d, &data)
		}
		data.View = d.View
		if a.Can && (d.Plant != nil || d.Pick) {
			site, err := h.terminalSitePlansFor(r, uid, tree)
			if err != nil { // die Liste bleibt
				componentLog("terminal").Error().Err(err).Str("fn", d.Fn).Msg("lageplan lesen")
			}
			data.Site = site
		}
		if a.Can && d.Ext != nil {
			payload, redirect, err := d.Ext(h, r, p, uid)
			if redirect != "" {
				http.Redirect(w, r, redirect, http.StatusSeeOther)
				return
			}
			if err != nil {
				componentLog("terminal").Error().Err(err).Str("fn", d.Fn).Msg("assistent: daten lesen")
				data.Err = "Die Daten konnten nicht geladen werden."
			} else {
				data.Ext = payload
			}
		}
		p.SetupCard = a.Card
		p.Wiz = terminalWizPage{Fn: d.Fn, Title: d.Title, Can: a.Can, Vorg: d.Vorg != nil, Data: data}
		h.renderTerminal(w, p)
	}
}

// TerminalWizardPlant: GET /terminal/assistent/<fn>/anlage?infra=<id> – Daten der gewählten Anlage.
// Ohne Recht nur {"can":false}.
func (h *Handler) TerminalWizardPlant(d terminalWizardDef) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, uid, ok := h.terminalSetupGate(w, r, "assistent")
		if !ok {
			return
		}
		infra := r.URL.Query().Get("infra")
		if infra == "" || !h.terminalPlantTree(r, p.InfraID, p.Name).ok(infra) {
			terminalWizSend(w, http.StatusNotFound, terminalWizReply{Step: "wo", Error: "Diese Anlage gibt es an diesem Terminal nicht."})
			return
		}
		out := map[string]any{"can": false}
		if a := d.Actor(h, r, uid, infra); a.Can {
			out = map[string]any{}
			if d.Plant != nil {
				out = d.Plant(h, r, uid, infra)
				if out == nil {
					out = map[string]any{}
				}
			}
			out["can"] = true
		}
		w.Header().Set("Cache-Control", "no-store")
		terminalJSON(w, http.StatusOK, out)
	}
}

// terminalWizardRoutes trägt je Funktion die beiden Leseroutes ein (hinter dem Schalter der Funktion).
func (h *Handler) terminalWizardRoutes(r chi.Router) {
	for _, d := range terminalWizardDefs {
		r.Get("/terminal/assistent/"+d.Fn, h.terminalFnRoute(d.Switch, h.TerminalWizardPage(d)))
		r.Get("/terminal/assistent/"+d.Fn+"/anlage", h.terminalFnRoute(d.Switch, h.TerminalWizardPlant(d)))
		if d.Vorg != nil {
			r.Get("/terminal/assistent/"+d.Fn+"/liste", h.terminalFnRoute(d.Switch, h.TerminalWizardVorgList(d)))
			r.Get("/terminal/assistent/"+d.Fn+"/detail", h.terminalFnRoute(d.Switch, h.TerminalWizardVorgDetail(d)))
		}
		if d.Ext != nil {
			ext := d.Ext
			r.Get("/terminal/assistent/"+d.Fn+"/liste", h.terminalFnRoute(d.Switch, h.TerminalWizardExt(d, func(h *Handler, r *http.Request, p terminalPage, uid string) (any, error) {
				payload, _, err := ext(h, r, p, uid)
				return payload, err
			})))
		}
		for name, f := range d.ExtRead {
			r.Get("/terminal/assistent/"+d.Fn+"/"+name, h.terminalFnRoute(d.Switch, h.TerminalWizardExt(d, f)))
		}
	}
}

// TerminalWizardExt: Leseroute einer Funktion mit Ext (JSON, nie zwischengespeichert; gleiches Tor wie die Seite).
func (h *Handler) TerminalWizardExt(d terminalWizardDef, read func(h *Handler, r *http.Request, p terminalPage, uid string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, uid, ok := h.terminalSetupGate(w, r, "assistent")
		if !ok {
			return
		}
		payload, err := read(h, r, p, uid)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("fn", d.Fn).Msg("assistent: daten lesen")
			terminalWizSend(w, http.StatusInternalServerError, terminalWizReply{Error: "Die Daten konnten nicht geladen werden."})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		terminalJSON(w, http.StatusOK, payload)
	}
}

// terminalExtActor: Person der Karte für Funktionen ohne Anlagenrecht (Zeiterfassung, HMI, Schichtplan).
// Can=true ist hier Absicht und kein Freibrief: setupActor.Can meint das Recht an der Anlage des Terminals, das diese
// Funktionen nicht kennen. Sicht und Bearbeiten prüfen jeweils Ext (Abteilung, Personenauswahl, shifts.view, HMI-Rechte)
// und die Schreibwege selbst; ohne Karte begrenzt sich die Auswahl auf die Personen des Terminals.
func (h *Handler) terminalExtActor(r *http.Request, uid, infra string) setupActor {
	a := h.terminalSetupActor(r, uid, infra)
	a.Can = true
	return a
}

// terminalWizPersonGone: Text der Ablehnung bei abgelaufener Kartensitzung (das Terminal ist durchgehend deutsch).
const (
	terminalWizPersonGone  = "Anmeldung abgelaufen – Karte vorhalten oder Kürzel eintragen"
	terminalWizPersonOther = "Am Terminal ist noch jemand angemeldet – bitte prüfen und noch einmal senden"
)

// terminalWizPersonOK prüft in den Schreibwegen des Assistenten, ob die am Bildschirm angezeigte Person (Formularfeld
// tw_person, vom Skript mitgeschickt) die handelnde ist. Falsch, wenn eine Person angezeigt wurde, der Server aber den
// Systembenutzer oder eine andere Person sieht (Kartensitzung inzwischen abgelaufen): sonst würde still als
// Terminal-Benutzer ohne Kürzel gebucht; ebenso, wenn keine Person angezeigt wurde, der Server aber eine Kartensitzung
// sieht (sonst würde auf die vorige Person gebucht und das Kürzel verworfen). Wahr nur, wenn nichts angezeigt wird und
// keine Karte angemeldet ist, oder die angezeigte die handelnde ist. Muss innerhalb von terminalWizOnce aufgerufen
// werden (dort ist das Formular schon gelesen); ohne gelesenes Formular: falsch.
// Der Name ist der der Kartenleiste (Vor- + Nachname, wie die Antwort von /terminal/card/ping).
func (h *Handler) terminalWizPersonOK(r *http.Request, actor setupActor) bool {
	if r.PostForm == nil {
		return false
	}
	shown := strings.TrimSpace(r.PostForm.Get("tw_person"))
	if shown == "" {
		return !actor.Card
	}
	return actor.Card && strings.TrimSpace(actor.Name) == shown
}

// terminalWizPersonRefusal ist die fertige Ablehnung dazu (mit dem actor, den terminalWizPersonOK abgelehnt hat): nichts
// wird angelegt. Ohne Kartensitzung: „Prüfen“ zeigt den Text und das Kürzelfeld wieder (relogin). Mit Kartensitzung:
// das Skript zeigt die tatsächlich angemeldete Person im Kopf (person), die Eingaben bleiben.
func terminalWizPersonRefusal(actor setupActor) (int, terminalWizReply) {
	if actor.Card {
		return http.StatusConflict, terminalWizReply{Step: "pruefen", Person: strings.TrimSpace(actor.Name), Error: terminalWizPersonOther}
	}
	return http.StatusConflict, terminalWizReply{Step: "pruefen", Relogin: true, Error: terminalWizPersonGone}
}

// TerminalWizardScript: GET /terminal/terminal-wizard.js (eingebettet aus web/static)
func (h *Handler) TerminalWizardScript(w http.ResponseWriter, r *http.Request) {
	h.terminalStaticScript(w, r, "terminal-wizard.js")
}

// terminalStaticScript liefert ein Skript aus web/static (ohne Zwischenspeicher, damit ein Update gleich wirkt).
func (h *Handler) terminalStaticScript(w http.ResponseWriter, r *http.Request, name string) {
	b, err := fs.ReadFile(pdh.Static, "web/static/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}
