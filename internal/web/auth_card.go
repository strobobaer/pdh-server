package web

import (
	"net/http"
)

// Karten und Namensauswahl gelten nur an erlaubten Stellen. Die Regel ist eine Tabelle
// (cardPlaceRule); geprüft wird sie in checkCard (auth_check.go) und am Leitstand für die
// Namensauswahl (global_dashboard_actor.go).

const msgCardPlace = "Anmeldung mit Karte ist von hier nicht möglich – bitte mit Passwort anmelden."

// msgCardBroken: Die Netz-Einstellungen sind gerade nicht lesbar – dann gilt keine Stelle als erlaubt,
// auch kein gekoppeltes Terminal. Das Passwort geht weiter.
const msgCardBroken = "Anmeldung mit Karte ist gerade gestört – bitte mit Passwort anmelden."

// msgCardCFTerminal: gekoppeltes Terminal über Cloudflare, aber Karten sind dafür nicht freigegeben.
const msgCardCFTerminal = "Karten sind an Terminals über Cloudflare nicht freigegeben – bitte mit Passwort anmelden."

// msgBoardPlace: Leitstand, wenn weder Karte noch Auswahl erlaubt sind und niemand angemeldet ist.
const msgBoardPlace = "Bitte anmelden – von hier geht es nicht mit Karte oder Auswahl."

// boardPlaceText: Hinweis am Leitstand, wenn Karte und Auswahl hier nicht gelten – bei gestörter
// Netz-Einstellung deren Text.
func boardPlaceText(why string) string {
	if why == msgCardBroken || why == msgBoardNoCardNets {
		return why
	}
	return msgBoardPlace
}

// terminalBlockedText: Text am Terminal für eine gebremste Anmeldung – bei voller Warteschlange
// msgAuthBusy (sagt nichts über Fehlversuche), sonst der Text des Terminals.
func terminalBlockedText(out authOutcome, tooMany string) string {
	if out.Reason == authReasonQueue {
		return msgAuthBusy
	}
	return tooMany
}

// overrideBlockedCode: Kennung für ?override_error= bei einer gebremsten Override-Anmeldung.
func overrideBlockedCode(out authOutcome) string {
	if out.Reason == authReasonQueue {
		return "warteschlange"
	}
	return "gebremst"
}

// cardPlaceRule sagt, ob an dieser Stelle mit Karte (oder Namensauswahl) gehandelt werden darf.
// paired: Die Anfrage kommt von einem gekoppelten, aktiven Terminal (Geräte-Token).
//   - Einstellungen nicht lesbar (cfg.Broken): nirgends, auch nicht am gekoppelten Terminal.
//   - Über „Cloudflare-Geräte“ (viaWarp): nur ein gekoppeltes Terminal mit eigenem, geprüftem Zugang (o.Terminal, nie eine
//     Kopfzeile), und nur mit der zweiten Stufe (cfg.CFTerminals) – auch dann, wenn „nur Tailnet“ aus ist. Handys und PCs nie.
//   - Nur Tailnet (cfg.TailnetOnly): sonst nur ein gekoppeltes Terminal aus dem Tailnet,
//   - sonst ein gekoppeltes Terminal von überall,
//   - sonst nur aus einem Kartennetz (classifyOrigin: mit Haken nur diese Netze, ohne Haken
//     private Adressen; ausdrücklich gewählt, aber kein Netz mehr mit Haken: keines).
func cardPlaceRule(cfg authNetConfig, o requestOrigin, paired bool) (ok bool, why string) {
	switch {
	case cfg.Broken:
		return false, msgCardBroken
	case o.Via == viaWarp:
		switch {
		case paired && o.Terminal && cfg.CFTerminals:
			return true, ""
		case paired && o.Terminal:
			return false, msgCardCFTerminal
		}
	case cfg.TailnetOnly:
		if paired && o.Tailnet {
			return true, ""
		}
	case paired:
		return true, ""
	case o.CardNet:
		return true, ""
	}
	return false, msgCardPlace
}

// pairedTerminal: Trägt die Anfrage ein Geräte-Token, und gilt die Kopplung des Geräts noch
// (nicht gesperrt, nicht entkoppelt)? Der Nachweis ist das Geräte-Geheimnis im Token – nie eine
// Kopfzeile wie X-Terminal-Route und nie ein Formularfeld.
func (h *Handler) pairedTerminal(r *http.Request) bool {
	if h.db == nil {
		return false
	}
	sub, _, dev := h.sessionToken(r)
	if sub == "" || dev == "" || !h.warpTermSame(r, dev) {
		return false
	}
	return terminalDevices.active(r.Context(), dev, sub, h.deviceByID)
}

// cardPlaceOK: darf an dieser Stelle mit Karte oder Namensauswahl gehandelt werden?
// Bei Nein steht im Text der Grund.
func (h *Handler) cardPlaceOK(r *http.Request) (bool, string) {
	return cardPlaceRule(h.authNets(r.Context()), h.requestOrigin(r), h.pairedTerminal(r))
}
