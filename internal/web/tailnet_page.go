package web

import (
	"errors"
	"net/http"
	"net/url"
)

// Seite „Tailnet“ (0.82.128): bündelt, was sonst an drei Orten stand – Zustand dieses Servers,
// Tailnet-Namen der Server, Schalter „Karten nur über das Tailnet“, Terminals mit ihrem Weg.
// Ansehen: system.network. Jede Änderung behält das Recht ihres alten Ortes (die Formulare senden
// an die bisherigen Routen und tragen „back=tailnet“, damit die Rückleitung hierher führt).

const tailnetPath = "/admin/network/tailnet"

// tailnetBackValue: das einzige Rückleitungsziel, das die alten Routen aus dem Formular annehmen.
const tailnetBackValue = "tailnet"

// wantsTailnetBack: kam das Formular von der Seite Tailnet?
func wantsTailnetBack(r *http.Request) bool {
	return r.PostFormValue("back") == tailnetBackValue
}

var tailnetNotices = map[string]string{
	"names":    "Tailnet-Namen gespeichert.",
	"card-on":  networkNotices["card-on"],
	"card-off": networkNotices["card-off"],
}

type tailnetPageData struct {
	BaseData
	Notice, Err string
	Local       tailnetLocal
	Lang        string
	Origin      string // „Du kommst gerade aus“ (widgets/origin_hint.gohtml)
	CanNames    bool // Namen ändern (wie Core-Einstellungen › Anlagenterminal)
	Servers     []tailnetServerView
	NamesHint   tailnetHint
	CardMode    cardModeView
	CanTerms    bool // Terminal-Liste sehen (hmi.manage)
	Terminals   []pdhTerminalView
	TermErr     bool
}

// mayViewTailnet: wer Netzwerk sieht oder die Tailnet-Namen bisher in den Core-Einstellungen ändern durfte.
func (h *Handler) mayViewTailnet(r *http.Request) bool {
	return h.hasPerm(r, permNetwork) || h.coreMay(r, permManageUsers)
}

// TailnetPage: GET /admin/network/tailnet.
func (h *Handler) TailnetPage(w http.ResponseWriter, r *http.Request) {
	if !h.mayViewTailnet(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	lang := h.requestLang(r)
	d := tailnetPageData{
		BaseData: h.baseData(r, "tailnet", "Tailnet", "Server"),
		Notice:   tailnetNotices[q.Get("n")],
		Err:      networkErrText(lang, q.Get("e")),
		Local:    readTailnetLocal(r.Context()),
		Lang:     lang,
		Origin:   h.requestOrigin(r).Label(lang),
		CanNames: h.coreMay(r, permManageUsers),
		CardMode: h.cardModeFor(r),
		CanTerms: h.canManageKiosk(r),
	}
	if m := q.Get("m"); m != "" && d.Err == "" && d.Notice == "" {
		d.Err = tailnetMessage(m) // Fehlertext der Namen (feste Liste, nie Freitext aus der Adresse)
	}
	d.Servers, d.NamesHint = h.tailnetCard(r.Context())
	if d.CanTerms {
		var err error
		if d.Terminals, err = h.loadPDHTerminals(r.Context()); err != nil {
			componentLog("netzwerk").Error().Err(err).Msg("terminals für tailnet lesen")
			d.TermErr = true
		}
	}
	h.render(w, "tailnet", d)
}

// tailnetMessage: Meldung der Namen-Route. Es gilt nur, was die Route selbst meldet; die Adresse
// trägt einen Schlüssel „m“, den wir hier nicht als Text übernehmen, sondern nur wiedererkennen.
func tailnetMessage(key string) string {
	if t, ok := tailnetErrKeys[key]; ok {
		return t
	}
	return ""
}

var tailnetErrKeys = map[string]string{
	"save":    errTailnetSave.Error(),
	"unknown": errTailnetUnknownState.Error(),
	"contra":  errTailnetContradiction.Error(),
	"input":   "Eingabe unlesbar",
	"invalid": errTailnetURL.Error(),
	"server":  "Ein Server ist nicht (mehr) bekannt – bitte die Seite neu laden.",
}

// tailnetErrKey: Schlüssel zu einem Fehler von saveTailnetValues (nie der Text selbst in der Adresse).
func tailnetErrKey(err error) string {
	switch {
	case errors.Is(err, errTailnetURL):
		return "invalid"
	case errors.Is(err, errTailnetUnknownState):
		return "unknown"
	case errors.Is(err, errTailnetContradiction):
		return "contra"
	case errors.Is(err, errTailnetSave):
		return "save"
	}
	return "server"
}

// tailnetBackURL: Ziel nach dem Speichern der Namen auf der Seite Tailnet.
func tailnetBackURL(notice, errKey string) string {
	v := url.Values{}
	if notice != "" {
		v.Set("n", notice)
	}
	if errKey != "" {
		v.Set("m", errKey)
	}
	if len(v) == 0 {
		return tailnetPath
	}
	return tailnetPath + "?" + v.Encode()
}

// tailnetCardBackURL: Rückleitung des Kartenschalters (Meldungen aus networkNotices/networkErrors).
func tailnetCardBackURL(notice, errKey string) string {
	v := url.Values{}
	if notice != "" {
		v.Set("n", notice)
	}
	if errKey != "" {
		v.Set("e", errKey)
	}
	if len(v) == 0 {
		return tailnetPath
	}
	return tailnetPath + "?" + v.Encode()
}
