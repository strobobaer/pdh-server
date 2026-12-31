package web

import (
	"errors"
	"net/http"
	"net/url"
)

// Seite „Tailnet“ (0.82.127): bündelt, was sonst an drei Orten stand – Zustand dieses Servers,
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

type tailnetPageData struct {
	BaseData
	Notice, Err string
	Local       tailnetLocal
	Lang        string
	Origin      string // „Du kommst gerade aus“ (widgets/origin_hint.gohtml)
	CanNet      bool   // Zustand, Kartenschalter-Text: nur mit system.network
	CanNames    bool   // Namen ändern (wie Core-Einstellungen › Anlagenterminal)
	Servers     []tailnetServerView
	NamesHint   tailnetHint
	CardMode    cardModeView
	CanTerms    bool // Terminal-Liste sehen (hmi.manage)
	Terminals   []pdhTerminalView
	TermErr     bool
	Setup       *tailnetSetupView // Karte „Tailnet-Zugang“ (tailnet_setup.go); nur mit system.network, nur neuer Rahmen
}

// tailnetNotice: Meldung zu einem festen Schlüssel der Adresse (nie Text aus der Adresse).
func tailnetNotice(lang, key string) string {
	switch key {
	case "names":
		return tr(lang, "Tailnet-Namen gespeichert.")
	case "card-on":
		return tr(lang, "Karten gehen jetzt nur noch über das Tailnet.")
	case "card-cf":
		return tr(lang, "Karten gehen jetzt über das Tailnet und an gekoppelten Terminals über Cloudflare.")
	case "card-off":
		return tr(lang, "Karten gehen wieder wie in den Netzen eingestellt.")
	case "setup":
		return tr(lang, "Tailnet-Zugang eingerichtet, der Tailnet-Name ist eingetragen.")
	case "setup-already":
		return tr(lang, "Der Tailnet-Zugang war schon eingerichtet – nichts geändert.")
	case "setup-kept":
		return tr(lang, "Tailnet-Zugang eingerichtet. Der eingetragene Tailnet-Name weicht ab und bleibt stehen.")
	case "setup-noname":
		return tr(lang, "Tailnet-Zugang eingerichtet. Der Tailnet-Name wurde nicht eingetragen – bitte unten prüfen und speichern.")
	}
	return ""
}

// mayViewTailnet: wer Netzwerk sieht oder die Tailnet-Namen bisher in den Core-Einstellungen ändern durfte.
func (h *Handler) mayViewTailnet(r *http.Request) bool {
	net, names, _ := h.tailnetRights(r)
	return net || names
}

// tailnetRights: was die Person auf der Seite sieht. net = Zustand, Kartenschalter, Karten-Text
// (system.network); names = Tailnet-Namen ändern (Benutzer verwalten überall – ohne das Recht
// nur lesen); terms = Terminal-Liste (hmi.manage, nur zusammen mit system.network).
func (h *Handler) tailnetRights(r *http.Request) (net, names, terms bool) {
	net = h.hasPerm(r, permNetwork)
	names = h.coreMay(r, permManageUsers)
	terms = net && h.canManageKiosk(r)
	return
}

// TailnetPage: GET /admin/network/tailnet. Wer nur „Benutzer verwalten“ hat, sieht nur die Namen;
// Zustand des Servers, Kartentext und Terminals kommen mit system.network bzw. hmi.manage dazu.
func (h *Handler) TailnetPage(w http.ResponseWriter, r *http.Request) {
	if !h.mayViewTailnet(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	h.tailnetPageRender(w, r, nil)
}

// tailnetPageRender baut die Seite; setup = Ergebnis eines Laufs von „Tailnet-Zugang einrichten“.
func (h *Handler) tailnetPageRender(w http.ResponseWriter, r *http.Request, setup *tailnetSetupView) {
	q := r.URL.Query()
	lang := h.requestLang(r)
	canNet, canNames, canTerms := h.tailnetRights(r)
	d := tailnetPageData{
		BaseData: h.baseData(r, "tailnet", "Tailnet", "Server"),
		Notice:   tailnetNotice(lang, q.Get("n")),
		Err:      networkErrText(lang, q.Get("e")),
		Lang:     lang,
		Origin:   h.requestOrigin(r).Label(lang),
		CanNet:   canNet,
		CanNames: canNames,
		CanTerms: canTerms,
	}
	if d.CanNet {
		d.Local = tailnetLocalCached(r.Context())
		d.CardMode = h.cardModeFor(r)
	}
	if m := q.Get("m"); m != "" && d.Err == "" && d.Notice == "" {
		d.Err = tailnetMessage(lang, m) // feste Liste, nie Freitext aus der Adresse
	}
	d.Servers, d.NamesHint = h.tailnetCard(r.Context())
	if d.CanNet {
		d.Setup = h.tailnetSetupViewFor(r, &d)
		why := d.Setup.Why
		d.TailnetSetup = &why
		if d.NewFrame {
			d.Ribbon = ribbonFor(&d.BaseData) // baseData hat das Band ohne die Taste gebaut
		}
		if setup != nil {
			d.Setup.Current, d.Setup.Token, d.Setup.EnableURL, d.Setup.Err = setup.Current, setup.Token, setup.EnableURL, setup.Err
		}
	}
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
func tailnetMessage(lang, key string) string {
	if t, ok := tailnetErrKeys[key]; ok {
		return tr(lang, t)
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

// tailnetBackURL: Ziel nach dem Speichern der Namen auf der Seite Tailnet. In der Adresse stehen nur
// feste Schlüssel (n, m), nie Eingaben: nach einem Fehler zeigt die Seite die gespeicherten Werte.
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
