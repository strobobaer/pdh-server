package web

// Zeiterfassung als Assistent (GET /terminal/assistent/zeit): Person, Buchung (Kommen, Gehen, Pause, Arbeit beginnen oder
// beenden), Mitarbeitende, Vorgang oder Ziel, Tätigkeit, Notiz und Prüfen. Gelesen wird mit denselben Funktionen wie die
// Altseite /terminal/zeit (zeitFill); geschrieben nur über deren vier Schreibwege (buchen, arbeit/start, arbeit/stop,
// weiter) mit Accept: application/json und X-PDH-Wizard: 1 – dahinter bucht allein timecheck.Writer. Rechte, Schalter
// (zeiterfassung), Gerätesitzung und Kartenperson prüfen die Schreibwege wie bisher (zeitGate); die gezeigte Person muss
// die handelnde sein (vorgPersonOK).

import (
	"net/http"
	"strings"
)

// terminalZeitWizard ist der Eintrag des Assistenten.
func terminalZeitWizard() terminalWizardDef {
	return terminalWizardDef{
		Fn: "zeit", Switch: "zeiterfassung", Title: "Zeiterfassung", Pick: true,
		Actor: func(h *Handler, r *http.Request, uid, infra string) setupActor { return h.terminalExtActor(r, uid, infra) },
		Ext:   func(h *Handler, r *http.Request, p terminalPage, uid string) (any, string, error) { v, err := h.zeitExt(r, p, uid); return v, "", err },
		ExtRead: map[string]func(h *Handler, r *http.Request, p terminalPage, uid string) (any, error){
			"assets": func(h *Handler, r *http.Request, p terminalPage, uid string) (any, error) { return h.zeitAssetsExt(r, p, uid) },
		},
	}
}

// zeitWizRoute: der JSON-Weg des Assistenten läuft unter der Einmal-Kennung (genau einmal je Kennung, Route und Auswahl,
// slot); ohne Assistent-Kennzeichen unverändert (Altseite).
func (h *Handler) zeitWizRoute(next http.HandlerFunc, slot func(r *http.Request) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !vorgWizardReq(r) {
			next(w, r)
			return
		}
		if _, err := terminalOnceKeyRead(w, r); err != nil && r.PostForm == nil { // Körper zu groß oder unlesbar
			h.terminalWizOnce(w, r, h.terminalUserID(r), "", "", nil)
			return
		}
		h.terminalWizOnce(w, r, h.terminalUserID(r), slot(r), "Schon gespeichert.", func(run *terminalOnceRun) (int, terminalWizReply) {
			b := &vorgBuf{}
			next(b, r)
			return b.reply()
		})
	}
}

// zeitSlotBuchen/ArbeitStart/…: was zu einer Kennung gehört (eine andere Wahl braucht eine neue Kennung).
func zeitSlotBuchen(r *http.Request) string { return "kind=" + r.PostForm.Get("kind") }
func zeitSlotStart(r *http.Request) string {
	sel := r.PostForm.Get("sel")
	if sel == "" {
		sel = r.PostForm.Get("type") + ":" + r.PostForm.Get("id")
	}
	return "sel=" + sel
}
func zeitSlotStop(r *http.Request) string  { return "stop" }
func zeitSlotWeiter(r *http.Request) string { return r.PostForm.Get("jti") + ":" + r.PostForm.Get("antwort") + ":" + r.PostForm.Get("sel") }

// zeitExtCtx baut den Kontext und die Anfrage für zeitFill (arbeit=1: Vorgänge der Anlage gehören dazu).
func (h *Handler) zeitExtCtx(r *http.Request, p terminalPage, uid string) (*zeitCtx, *http.Request, error) {
	c, err := h.zeitCtxFor(r, p, uid)
	if err != nil {
		return nil, nil, err
	}
	q := r.URL.Query()
	q.Set("arbeit", "1")
	r2 := r.Clone(r.Context())
	u := *r.URL
	u.RawQuery = q.Encode()
	r2.URL = &u
	return c, r2, nil
}

// zeitExt: die Daten des Assistenten für die gewählte Person (Karte, sonst ?wer=).
func (h *Handler) zeitExt(r *http.Request, p terminalPage, uid string) (map[string]any, error) {
	c, r2, err := h.zeitExtCtx(r, p, uid)
	if err != nil {
		return nil, err
	}
	var v terminalZeitPage
	if err := h.zeitFill(r2, c, &v); err != nil {
		return nil, err
	}
	people := []map[string]string{}
	for _, pe := range v.Pick {
		people = append(people, map[string]string{"id": pe.ID, "name": pe.Name})
	}
	working := []map[string]string{}
	for _, wr := range v.Working {
		working = append(working, map[string]string{"name": wr.Name, "what": wr.What})
	}
	items := []map[string]string{}
	for _, it := range v.Items {
		items = append(items, map[string]string{"sel": it.Sel, "label": it.Label, "title": it.Title, "path": it.Path})
	}
	mine := []map[string]string{}
	for _, m := range v.Mine {
		mine = append(mine, map[string]string{"label": m.Label, "time": m.Time})
	}
	// Tätigkeiten: Katalog ohne Eintrag = Schritt entfällt
	acts := []map[string]any{}
	for _, g := range h.activityGroups(r.Context()) {
		its := []map[string]string{}
		for _, a := range g.Items {
			its = append(its, map[string]string{"id": a.ID, "name": a.Label})
		}
		acts = append(acts, map[string]any{"label": g.Label, "items": its})
	}
	out := map[string]any{
		"canAct": v.CanAct, "needCard": v.NeedCard, "card": v.Card, "modus": v.Modus,
		"people": people, "personId": v.PersonID, "person": v.Person, "picked": v.Picked,
		"state": string(v.State), "stateLabel": v.StateLabel, "can": v.Can, "running": v.Running,
		"present": zeitNonNil(v.Present), "pause": zeitNonNil(v.Pause), "working": working, "items": items,
		"mine": mine, "mineWork": v.MineWork, "activities": acts, "notice": v.Notice,
	}
	if a := v.Ask; a != nil {
		ai := []map[string]string{}
		for _, it := range a.Items {
			ai = append(ai, map[string]string{"sel": it.Sel(), "label": it.Label(), "title": it.Title, "path": it.Path})
		}
		pick := []map[string]string{}
		for _, pe := range a.Pick {
			pick = append(pick, map[string]string{"id": pe.ID, "name": pe.Name})
		}
		ask := map[string]any{"jti": a.Jti, "kind": a.Kind, "fromName": a.FromName, "items": ai, "hidden": a.Hidden,
			"until": a.Until, "selfCard": a.SelfCard, "cardName": a.CardName, "pick": pick, "waits": a.Waits()}
		out["ask"] = ask
	}
	return out, nil
}

func zeitNonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// zeitAssetsExt: IT-Assets im Anlagenbaum des Terminals (?q=, ?infra=) – wie der Schritt der Altseite.
func (h *Handler) zeitAssetsExt(r *http.Request, p terminalPage, uid string) (map[string]any, error) {
	c, err := h.zeitCtxFor(r, p, uid)
	if err != nil {
		return nil, err
	}
	var z zeitZielView
	if err := h.zeitAssetsFill(r, c, &z); err != nil {
		return nil, err
	}
	rows := []map[string]string{}
	for _, a := range z.Assets {
		rows = append(rows, map[string]string{"id": a.ID, "name": a.Name, "path": a.Path})
	}
	return map[string]any{"assets": rows, "more": z.More, "q": strings.TrimSpace(z.Q)}, nil
}
