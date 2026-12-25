package web

import (
	"context"
	"net/http"
	"time"
)

// Karten nur über das Tailnet (0.82.112): Die Terminals melden bei jeder Statusabfrage, von welcher
// Adresse sie kommen (terminal_devices.last_origin). Daraus zeigt die Seite „Netzwerk“, welche
// Terminals über das Tailnet kommen – nur wenn mindestens eines kommt, lässt sich der Schalter
// einschalten. Ausschalten geht immer.

// cardOriginFresh: so jung muss die letzte Meldung sein, damit ein Terminal „kommt über das Tailnet“ zählt.
const cardOriginFresh = 10 * time.Minute

// terminalOriginValue: der Wert für last_origin – nur die Adresse zählt, nie X-Terminal-Route.
// Im Zweifel außerhalb.
func terminalOriginValue(o requestOrigin) string {
	switch {
	case o.Tailnet:
		return "tailnet"
	case o.Inside:
		return "innen"
	}
	return "aussen"
}

// tailnetTerminal: ein aktiv gekoppeltes Terminal mit der Herkunft seiner letzten Meldung.
type tailnetTerminal struct {
	Name, Origin string
	SeenAt       time.Time
}

// OriginText: „kommt über …“ für die Anzeige.
func (t tailnetTerminal) OriginText(lang string) string {
	switch t.Origin {
	case "tailnet":
		return tr(lang, "kommt über das Tailnet")
	case "innen":
		return tr(lang, "kommt über das Firmennetz")
	case "aussen":
		return tr(lang, "kommt von außerhalb")
	}
	return tr(lang, "noch keine Meldung")
}

// SeenText: Zeitpunkt der letzten Meldung.
func (t tailnetTerminal) SeenText() string {
	if t.SeenAt.IsZero() {
		return ""
	}
	return t.SeenAt.In(time.Local).Format("02.01.2006 15:04")
}

// tailnetTerminals: die aktiv gekoppelten Terminals, getrennt in solche, die über das Tailnet
// kommen (letzte Meldung höchstens 10 min alt), und alle übrigen (auch ohne Meldung).
func (h *Handler) tailnetTerminals(ctx context.Context) (via []tailnetTerminal, other []tailnetTerminal, err error) {
	if h.db == nil { // nur Tests ohne Datenbank
		return
	}
	rows, err := h.db.Query(ctx, `SELECT d.name, COALESCE(d.last_origin, ''), d.last_origin_at,
			COALESCE(d.last_origin_at > NOW() - make_interval(secs => $1), false)
		FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE `+deviceActiveSQL+`
		ORDER BY d.name`, cardOriginFresh.Seconds())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t tailnetTerminal
		var at *time.Time
		var fresh bool
		if err := rows.Scan(&t.Name, &t.Origin, &at, &fresh); err != nil {
			return nil, nil, err
		}
		if at != nil {
			t.SeenAt = *at
		}
		if t.Origin == "tailnet" && fresh {
			via = append(via, t)
		} else {
			other = append(other, t)
		}
	}
	return via, other, rows.Err()
}

// cardModeView: die Karte „Anmeldung mit Karte“ auf der Seite Netzwerk.
type cardModeView struct {
	State       string // eine der drei Zeilen der Entwurfstabelle
	TailnetOnly bool
	CanSet      bool   // Schalter bedienbar (system.server_config, Administrator)
	CanOn       bool   // Einschalten möglich (mindestens ein Terminal kommt über das Tailnet)
	Reason      string // warum nicht eingeschaltet werden kann
	Via, Other  []tailnetTerminal
	Lang        string
}

// cardModeFor stellt die Karte zusammen. Ein Lesefehler heißt: nicht einschaltbar.
func (h *Handler) cardModeFor(r *http.Request) cardModeView {
	lang := h.requestLang(r)
	cfg := h.authNets(r.Context())
	v := cardModeView{TailnetOnly: cfg.TailnetOnly, CanSet: h.canServerConfig(r), Lang: lang}
	switch {
	case cfg.Broken:
		v.State = tr(lang, "Der Stand ist gerade nicht lesbar.")
	case cfg.TailnetOnly:
		v.State = tr(lang, "Karten gehen nur über das Tailnet.")
	case cfg.NoCardNets():
		v.State = tr(lang, "Kein Netz hat mehr den Haken „Karten erlaubt“: Karte und Namensauswahl gehen nur an gekoppelten Terminals.")
	case cfg.AnyCards():
		v.State = tr(lang, "Karten gehen nur aus den Netzen mit dem Haken „Karten erlaubt“ (und von gekoppelten Terminals).")
	default:
		v.State = tr(lang, "Karten gehen aus jedem privaten Netz (und von gekoppelten Terminals).")
	}
	// Die Liste der Terminals mit ihrer Herkunft sieht nur, wer den Schalter bedienen darf.
	if !v.CanSet {
		return v
	}
	via, other, err := h.tailnetTerminals(r.Context())
	if err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("terminals für karten lesen")
		v.Reason = tr(lang, "Die Terminals sind gerade nicht lesbar – bitte später erneut versuchen.")
		return v
	}
	v.Via, v.Other = via, other
	v.CanOn = len(via) > 0
	if !v.CanOn {
		v.Reason = tr(lang, "Noch kein Terminal kommt über das Tailnet. Dafür muss Tailscale auf jedem PDH-Server angemeldet sein.")
	}
	return v
}

// NetworkCardModeWeb: POST /admin/network/card-mode (on = 1/0). Gate: system.server_config
// (perm_gate.go); zusätzlich Administrator wie bei den übrigen Netz-Schaltern. Einschalten nur,
// wenn mindestens ein Terminal über das Tailnet kommt; ausschalten geht immer.
func (h *Handler) NetworkCardModeWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil { // nichts schreiben, wenn das Formular nicht lesbar ist
		http.Error(w, "Eingabe unlesbar", http.StatusBadRequest)
		return
	}
	val := r.PostForm.Get("on")
	if val != "0" && val != "1" { // nur 0 oder 1 ist ein Auftrag; sonst nie stillschweigend „aus“
		http.Error(w, "Eingabe ungültig", http.StatusBadRequest)
		return
	}
	on := val == "1"
	back := networkBack
	if wantsTailnetBack(r) { // Formular der Seite Tailnet: Rückleitung dorthin
		back = tailnetBack
	}
	if on {
		via, _, err := h.tailnetTerminals(r.Context())
		if err != nil {
			componentLog("netzwerk").Error().Err(err).Msg("terminals für karten lesen")
			back(w, r, "", "card-read")
			return
		}
		if len(via) == 0 {
			back(w, r, "", "card-none")
			return
		}
	}
	if err := h.setUpdateSetting(r.Context(), keyAuthCardsTailnetOnly, val); err != nil {
		componentLog("netzwerk").Error().Err(err).Msg("karten nur im tailnet speichern")
		back(w, r, "", "save")
		return
	}
	h.forgetAuthNets()
	componentLog("netzwerk").Info().Str("benutzer", getUser(r).ID).Bool("tailnet_nur", on).Msg("karten nur über das tailnet geändert")
	if on {
		back(w, r, "card-on", "")
		return
	}
	back(w, r, "card-off", "")
}

// tailnetBack: wie networkBack, Ziel ist die Seite Tailnet.
func tailnetBack(w http.ResponseWriter, r *http.Request, notice, errKey string) {
	http.Redirect(w, r, tailnetCardBackURL(notice, errKey), http.StatusSeeOther)
}
