package web

// Rüsttasten am Anlagenterminal (0.82.22): eigene Terminalseite /terminal/rusten (Start, Fertig,
// Nachtragen) im Design des Terminals – ohne Umweg über die Meldeseite des Easy-Modus. Zugang über
// die Seite „Neu“ unterhalb von Störung und Ticket. Dieselbe Fachlogik wie Easy-Modus und
// Anlagenseite (setup_easy.go): Rüsttasten der Anlage samt geerbten, Bremse je Anlage, Prüfung der
// Zeiten. Wer rüstet: die per Karte oder manuell angemeldete Person, ohne Anmeldung der Terminal-Benutzer
// (optional mit Kürzel/Name wie im Easy-Modus). Das Recht setup.edit für die Abteilung der Anlage hat
// immer der Terminal-Benutzer.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/ruesten"
)

// setupActor: wer am Terminal rüstet (angemeldete Person, sonst der Terminal-Benutzer).
type setupActor struct {
	ID, Name string
	Card     bool // angemeldet (Karte oder manuell)
	Can      bool // setup.edit des Terminal-Benutzers (Rolle Terminal) für die Anlage
}

type terminalChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// terminalSetupActor bestimmt, wer rüstet (angemeldete Person) und ob das Terminal es darf.
func (h *Handler) terminalSetupActor(r *http.Request, uid, infraID string) setupActor {
	can := h.terminalUserCan(r, uid, permSetupEdit, infraID)
	if h.db != nil {
		if p, err := h.screenPerson(r, uid); err != nil {
			componentLog("terminal").Error().Err(err).Msg("kartensitzung lesen")
		} else if p != nil {
			return setupActor{ID: p.ID, Name: strings.TrimSpace(p.FirstName + " " + p.LastName), Card: true, Can: can}
		}
	}
	// Ohne Anmeldung rüstet der Terminal-Benutzer; wer es war, steht im freiwilligen Kürzel.
	// Ohne Anmeldung nur in der Gerätesitzung des Terminals (wie die Kartenwege), nicht mit einer anderen Sitzung des Systembenutzers.
	return setupActor{ID: uid, Can: can && h.terminalScreen(r)}
}

// terminalSetupFill füllt die Rüsten-Angaben der Seite (Neu: Kachel für die Terminal-Anlage).
func (h *Handler) terminalSetupFill(r *http.Request, p *terminalPage, uid string) {
	a := h.terminalSetupActor(r, uid, p.InfraID)
	p.SetupCan, p.SetupPerson, p.SetupCard = a.Can, a.Name, a.Card
	p.Setup = h.setupBarFor(r.Context(), "de", p.InfraID, "/terminal/rusten", "", false, r.URL.Query().Get("setup"))
	if !p.Setup.Show && h.db != nil { // Rüsttasten nur an Unteranlagen: Kachel trotzdem anbieten
		p.Setup.Show = len(h.terminalPlantTree(r, p.InfraID, p.Name).Kids[p.InfraID]) > 0
	}
}

// terminalSetupGate: Systembenutzer, Anlage, kein globales Terminal. ok=false: Antwort ist gegeben.
func (h *Handler) terminalSetupGate(w http.ResponseWriter, r *http.Request, mode string) (terminalPage, string, bool) {
	p, ok := h.terminalGate(w, r, mode)
	if !ok {
		return p, "", false
	}
	if p.Mode == "global" || p.NoInfra {
		http.NotFound(w, r)
		return p, "", false
	}
	if p.Construction { // Anlage im Bau: Seiten zeigen nur „Im Bau“, alles andere ist gesperrt
		if r.Method == http.MethodGet && r.Header.Get("Upgrade") == "" {
			h.renderTerminal(w, p)
		} else {
			http.Error(w, msgConstructionLocked, http.StatusForbidden)
		}
		return p, "", false
	}
	return p, h.terminalUserID(r), true
}

// TerminalRustenPage: GET /terminal/rusten[?nav=<Knoten>|?infra=<Anlage>][&nachtragen=1]
// Zuerst die Anlage wählen (Ebene für Ebene); Rüsttasten und Zustand sind die der gewählten Anlage.
func (h *Handler) TerminalRustenPage(w http.ResponseWriter, r *http.Request) {
	p, uid, ok := h.terminalSetupGate(w, r, "rusten")
	if !ok {
		return
	}
	pk := terminalPickFor(r, h.terminalPlantTree(r, p.InfraID, p.Name), "/terminal/rusten")
	p.Pick = pk
	infra := pk.Sel
	if infra == "" {
		infra = p.InfraID
	}
	a := h.terminalSetupActor(r, uid, infra)
	p.SetupCan, p.SetupPerson, p.SetupCard = a.Can, a.Name, a.Card
	if pk.Sel != "" {
		p.Setup = h.setupBarFor(r.Context(), "de", pk.Sel, "/terminal/rusten", "", false, r.URL.Query().Get("setup"))
	} else {
		p.Setup = setupBarView{Action: "/terminal/rusten", Notice: setupNotice("de", r.URL.Query().Get("setup"))}
	}
	p.SetupAdd = pk.Sel != "" && r.URL.Query().Get("nachtragen") == "1" && p.SetupCan && len(p.Setup.Buttons) > 0
	if p.SetupAdd {
		p.SetupAgo, p.SetupDur = terminalSetupAgo, terminalSetupDur
	}
	h.renderTerminal(w, p)
}

// Auswahlwerte des Nachtragens (Minuten): wie lange der Beginn zurückliegt (ago) und wie lange die Rüstzeit dauerte (dur).
// Die Rüsten-Seite, der Assistent und der Server benutzen dieselben Listen – der Server nimmt nur diese Werte an.
var (
	terminalSetupAgo = []terminalChoice{{"15", "vor 15 min"}, {"30", "vor 30 min"}, {"60", "vor 1 h"}, {"120", "vor 2 h"}, {"240", "vor 4 h"}, {"480", "vor 8 h"}}
	terminalSetupDur = []terminalChoice{{"5", "5 min"}, {"10", "10 min"}, {"15", "15 min"}, {"30", "30 min"}, {"45", "45 min"}, {"60", "1 h"}, {"90", "1,5 h"}, {"120", "2 h"}}
)

// terminalSetupAddCheck prüft Beginn (ago) und Dauer (dur) des Nachtragens: nur die Werte der Auswahl (terminalSetupAgo/Dur),
// die Dauer reicht nie über den Beginn hinaus (die Zeit endet nie später als jetzt). bad: "" (in Ordnung), "badago" (Beginn
// ungültig), "baddur" (Dauer ungültig) oder "durlong" (Dauer länger als die Zeit seit dem Beginn).
func terminalSetupAddCheck(agoS, durS string) (ago, dur int, bad string) {
	ago, err := strconv.Atoi(agoS)
	if err != nil || !terminalChoiceHas(terminalSetupAgo, ago) {
		return 0, 0, "badago"
	}
	dur, err = strconv.Atoi(durS)
	if err != nil || !terminalChoiceHas(terminalSetupDur, dur) {
		return 0, 0, "baddur"
	}
	if dur > ago {
		return 0, 0, "durlong"
	}
	return ago, dur, ""
}

// Texte des Assistenten bei ungültigem Beginn oder ungültiger Dauer (wie die Hinweise des Skripts an diesen Schritten).
const (
	terminalSetupBadAgo = "Bitte antippen, wann es angefangen hat."
	terminalSetupBadDur = "Bitte antippen, wie lange es gedauert hat."
)

// terminalChoiceHas: ist der Wert (Minuten) in der Auswahlliste?
func terminalChoiceHas(list []terminalChoice, v int) bool {
	for _, c := range list {
		if n, err := strconv.Atoi(c.Value); err == nil && n == v {
			return true
		}
	}
	return false
}

// terminalSetupDone: Texte des Erfolgs je Aktion (start, finish, add) im Assistenten.
var terminalSetupDone = map[string]string{"start": "Rüsten gestartet.", "finish": "Rüsten beendet.", "add": "Rüstzeit nachgetragen."}

// terminalSetupReply ordnet die Hinweiskennung des Formularwegs (setupNotice) Status und Antwort des Assistenten zu:
// "" bzw. added → 200; same/none → 409 und gone → 422 am Schritt taste (die Seite lädt die Anlage neu); rate → 429;
// badtime → 422; sonst 500. Beim Nachtragen (act add) gehört gone zum Schritt nachtaste und badtime zum Schritt beginn,
// die Prüfung der Auswahl (terminalSetupAddCheck) nennt badago (Schritt beginn), baddur und durlong (Schritt dauer);
// same/none, rate und der allgemeine Fehler nennen dort den Schritt pruefen statt taste (terminalSetupStay), damit der Bediener im
// Weg Nachtragen bleibt. Die Texte kommen aus setupNotice, nur badtime hat im Assistenten einen eigenen Satz (terminalSetupBadTimeAdd).
func terminalSetupReply(act, code string) (int, terminalWizReply) {
	switch code {
	case "", "added":
		return http.StatusOK, terminalWizReply{OK: true, Message: terminalSetupDone[act]}
	case "same", "none":
		return http.StatusConflict, terminalWizReply{Step: terminalSetupStay(act), Reload: true, Error: setupNotice("de", code)}
	case "gone":
		step := "taste"
		if act == "add" {
			step = "nachtaste"
		}
		return http.StatusUnprocessableEntity, terminalWizReply{Step: step, Reload: true, Error: setupNotice("de", code)}
	case "rate":
		return http.StatusTooManyRequests, terminalWizReply{Step: terminalSetupStay(act), Error: setupNotice("de", code)}
	case "badtime":
		text := setupNotice("de", code)
		if act == "add" {
			text = terminalSetupBadTimeAdd // der Assistent kennt nur die feste Auswahl: kurzer Satz ohne Ende und Fristen
		}
		return http.StatusUnprocessableEntity, terminalWizReply{Step: "beginn", Error: text}
	case "badago":
		return http.StatusUnprocessableEntity, terminalWizReply{Step: "beginn", Error: terminalSetupBadAgo}
	case "baddur":
		return http.StatusUnprocessableEntity, terminalWizReply{Step: "dauer", Error: terminalSetupBadDur}
	case "durlong":
		return http.StatusUnprocessableEntity, terminalWizReply{Step: "dauer", Error: terminalSetupBadTimeAdd}
	}
	return http.StatusInternalServerError, terminalWizReply{Step: terminalSetupStay(act), Error: setupNotice("de", "err")}
}

// terminalSetupBadTimeAdd: Hinweis im Assistenten, wenn Beginn und Dauer nicht zusammenpassen (die Altseite behält setupNotice).
const terminalSetupBadTimeAdd = "Die Dauer darf nicht länger sein als die Zeit seit dem Beginn."

// terminalSetupStay: der Schritt, an dem ein Fehler ohne Bezug zu einer Eingabe (zu viele Vorgänge, Fehler, kein Recht) angezeigt wird:
// beim Nachtragen „pruefen“ (der Bediener bleibt im Weg Nachtragen, die Eingaben bleiben), sonst „taste“.
func terminalSetupStay(act string) string {
	if act == "add" {
		return "pruefen"
	}
	return "taste"
}

// terminalSetupNoPerm: Text der Ablehnung ohne Recht zum Rüsten (Assistent).
const terminalSetupNoPerm = "Keine Berechtigung zum Rüsten an dieser Anlage."

// terminalSetupAct: gemeinsamer Rahmen der drei POST-Routen. act ist start, finish oder add; do liefert Hinweiskennung und
// Rücksprung ("" = Rüsten-Seite). Mit Accept: application/json (Assistent, terminal_wizard.go) antwortet die Route als JSON und
// führt genau einmal aus (terminalSetupActJSON); sonst wie bisher mit Weiterleitung.
// Die Anlage kommt aus dem Feld infra (Terminal-Anlage oder Unteranlage); p.InfraID ist dann diese Anlage.
func (h *Handler) terminalSetupAct(w http.ResponseWriter, r *http.Request, act string, do func(p terminalPage, a setupActor) (notice, back string)) {
	if terminalForeignPost(w, r) {
		return
	}
	p, uid, ok := h.terminalSetupGate(w, r, "rusten")
	if !ok {
		return
	}
	if terminalWantsJSON(r) {
		h.terminalSetupActJSON(w, r, act, p, uid, do)
		return
	}
	_ = r.ParseForm()
	infra := r.FormValue("infra")
	if infra == "" {
		infra = p.InfraID
	} else if !h.terminalPlantTree(r, p.InfraID, p.Name).ok(infra) {
		http.Redirect(w, r, "/terminal/rusten", http.StatusSeeOther)
		return
	}
	p.InfraID = infra
	self := "/terminal/rusten?infra=" + url.QueryEscape(infra)
	if !h.terminalScreen(r) && !h.terminalSetupActor(r, uid, infra).Card {
		http.Error(w, "Diese Seite ist nur für das Terminal selbst bestimmt.", http.StatusForbidden)
		return
	}
	a := h.terminalSetupActor(r, uid, infra)
	if !a.Can {
		http.Redirect(w, r, self, http.StatusSeeOther)
		return
	}
	if !a.Card {
		a.Name = strings.TrimSpace(r.FormValue("name")) // Kürzel/Name, freiwillig
		if rn := []rune(a.Name); len(rn) > 40 {
			a.Name = string(rn[:40])
		}
	}
	notice, back := do(p, a)
	if back == "" {
		back = self
		if notice != "" {
			back += "&setup=" + url.QueryEscape(notice)
		}
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// terminalSetupActJSON: Schreibweg des Assistenten (POST /terminal/rusten/start, /finish bzw. /add mit Accept: application/json;
// Felder infra, button_id, name, tw_person, once). Reihenfolge wie beim Stillstand (terminalDowntimeActJSON): Formular →
// Gerät oder Karte → Anlage im Baum (bei einem Baum mit Unteranlagen ausdrücklich gewählt) → Recht → genau einmal
// (terminalWizOnce): Person wie angezeigt, Recht noch einmal, dann derselbe Ablauf wie der Formularweg (do).
func (h *Handler) terminalSetupActJSON(w http.ResponseWriter, r *http.Request, act string, p terminalPage, uid string, do func(p terminalPage, a setupActor) (notice, back string)) {
	stay := terminalSetupStay(act)
	fail := func(status int, step, text string) {
		terminalWizSend(w, status, terminalWizReply{Step: step, Error: text})
	}
	key, err := terminalOnceKeyRead(w, r)
	if err != nil { // Körper zu groß oder unlesbar: nie ungeschützt ausführen
		fail(http.StatusBadRequest, stay, setupNotice("de", "err"))
		return
	}
	if terminalWizNoKey(w, key) { // vor allen Fachprüfungen
		return
	}
	if !h.terminalScreen(r) && !h.terminalSetupActor(r, uid, p.InfraID).Card {
		fail(http.StatusForbidden, stay, terminalReportWizTexts["device"])
		return
	}
	tree := h.terminalPlantTree(r, p.InfraID, p.Name)
	infra := r.PostForm.Get("infra")
	if infra == "" && len(tree.Kids[p.InfraID]) == 0 {
		infra = p.InfraID
	}
	switch {
	case infra == "":
		fail(http.StatusUnprocessableEntity, "wo", terminalReportNotices["plant"])
		return
	case !tree.ok(infra):
		fail(http.StatusUnprocessableEntity, "wo", terminalReportWizTexts["tree"])
		return
	case !h.terminalSetupActor(r, uid, infra).Can:
		fail(http.StatusForbidden, stay, terminalSetupNoPerm)
		return
	}
	p.InfraID = infra
	kurz := strings.TrimSpace(r.PostForm.Get("name")) // Kürzel/Name ohne Karte, freiwillig
	if rn := []rune(kurz); len(rn) > 40 {
		kurz = string(rn[:40])
	}
	h.terminalWizOnce(w, r, uid, infra, terminalSetupDone[act], func(run *terminalOnceRun) (int, terminalWizReply) {
		// Person erst hier: sie kann zwischen Anzeige und Absenden gewechselt haben (Karte)
		a := h.terminalSetupActor(r, uid, infra)
		if !h.terminalWizPersonOK(r, a) {
			return terminalWizPersonRefusal(a)
		}
		if !a.Can {
			return http.StatusForbidden, terminalWizReply{Step: stay, Error: terminalSetupNoPerm}
		}
		if !a.Card {
			a.Name = kurz
		}
		// die Schreibgrenze setzen setupStartFor/-FinishFor/-AddFor selbst (terminalOnceWriting unmittelbar vor dem Speichern):
		// eine Panik in den Prüfungen davor (Taste, Bremse, Zeiten) gibt die Kennung frei
		notice, _ := do(p, a)
		return terminalSetupReply(act, notice)
	})
}

// TerminalRustenStart: POST /terminal/rusten/start (button_id)
func (h *Handler) TerminalRustenStart(w http.ResponseWriter, r *http.Request) {
	h.terminalSetupAct(w, r, "start", func(p terminalPage, a setupActor) (string, string) {
		return h.setupStartFor(r.Context(), p.InfraID, r.FormValue("button_id"), a.ID, ruesten.OriginManual, a.Name), ""
	})
}

// TerminalRustenFinish: POST /terminal/rusten/finish
func (h *Handler) TerminalRustenFinish(w http.ResponseWriter, r *http.Request) {
	h.terminalSetupAct(w, r, "finish", func(p terminalPage, a setupActor) (string, string) {
		return h.setupFinishFor(r.Context(), p.InfraID, "", a.ID), ""
	})
}

// TerminalRustenAdd: POST /terminal/rusten/add (button_id, ago = Minuten zurück, dur = Dauer in Minuten).
// Die Auswahlfelder ersetzen die Zeitfelder der Weboberfläche; geprüft wird wie beim Easy-Modus.
func (h *Handler) TerminalRustenAdd(w http.ResponseWriter, r *http.Request) {
	h.terminalSetupAct(w, r, "add", func(p terminalPage, a setupActor) (string, string) {
		back := "/terminal/rusten?infra=" + url.QueryEscape(p.InfraID) + "&nachtragen=1&setup="
		ago, dur, bad := terminalSetupAddCheck(r.FormValue("ago"), r.FormValue("dur"))
		if bad != "" { // der Assistent zeigt den passenden Schritt (terminalSetupReply), die Rüsten-Seite wie bisher „badtime“
			return bad, back + "badtime"
		}
		r.Form.Set("started_at", time.Now().Add(-time.Duration(ago)*time.Minute).Format(setupFormLayout))
		r.Form.Set("duration_min", strconv.Itoa(dur))
		r.Form.Del("ended_at")
		n := h.setupAddFor(r, p.InfraID, a.ID, ruesten.OriginManual, a.Name)
		if n != "added" {
			return n, back + url.QueryEscape(n)
		}
		return n, ""
	})
}

// terminalUserCan: Recht des Terminal-Benutzers (Rolle Terminal, auf die Abteilung der Anlage begrenzt) –
// nicht der angemeldeten Person; sie ist nur Akteur (Ersteller, gestartet von).
func (h *Handler) terminalUserCan(r *http.Request, uid, perm, infraID string) bool {
	return h.terminalRoleCan(r, uid, perm, infraID) ||
		h.terminalFreeCan(r, uid, perm, infraID) // Flag „Freier Terminal-Benutzer“ (terminal_free.go)
}

// terminalRoleCan: nur das Rollenrecht des Terminal-Benutzers (ohne Flag „Freier Terminal-Benutzer“).
func (h *Handler) terminalRoleCan(r *http.Request, uid, perm, infraID string) bool {
	if h.rbac == nil || h.terminalSight(r).Locked(infraID) {
		return false
	}
	_, role, _ := h.terminalInfraLookup(r.Context(), uid)
	return h.rbac.HasPermissionInDepartment(uid, role, perm, h.recordDepartments(r.Context(), "infrastructure", infraID))
}

// terminalForeignPost: Formular-POSTs des Terminals wie die übrigen Terminal-Routen nur von der eigenen Seite
// (SameSite-Cookie plus Sec-Fetch-Site, wie die Wartungsaktionen). true = abgewiesen (403 ist geschrieben).
func terminalForeignPost(w http.ResponseWriter, r *http.Request) bool {
	if foreignSite(r) {
		http.Error(w, "Anfrage von einer fremden Seite", http.StatusForbidden)
		return true
	}
	return false
}
