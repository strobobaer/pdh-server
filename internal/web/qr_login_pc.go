package web

// Anmeldung per QR-Code, Seite am PC: QR-Code anzeigen, Stand abfragen, abschließen. Alles nur mit dem Ausweis der halben
// Anmeldung (Cookie pdh_2fa) desselben Browsers; ohne ihn ist die Antwort für jeden gleich.

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

const (
	msgQRRejected = "Die Anmeldung wurde am Handy abgelehnt."
	msgQRWrong    = "Am Handy wurde die falsche Zahl eingegeben."
	msgQRExpired  = "Der QR-Code ist abgelaufen."
	// was statt dessen geht
	msgQRNextPasskey = "Nimm einen neuen QR-Code, deinen Passkey oder den Code aus der App."
	msgQRNext        = "Nimm einen neuen QR-Code oder den Code aus der App."
	msgPasskeyBadQR  = "Der Passkey wurde nicht angenommen. Nimm den QR-Code oder den Code aus der App."
)

// qrForeign: Anfrage einer fremden Seite? Die allgemeine Herkunftsprüfung (csrf.go) greift nur mit Sitzungs-Cookie; am PC
// gibt es bis zum Abschluss nur das Cookie der halben Anmeldung.
func (h *Handler) qrForeign(r *http.Request) bool {
	return foreignOriginWith(r, h.mailConfig().PublicURL, h.secCfg().Hosts, privateRemote(r))
}

// qrAtTerminal: Anfrage von einem Terminal (Gerätesitzung, PDH-Sitzung am Terminal, eigener Zugang bei Cloudflare)?
func (h *Handler) qrAtTerminal(r *http.Request) bool {
	if v, ok := warpVisitOf(r); ok && v.Device != "" {
		return true
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	s := h.parseSessionToken(c.Value)
	return s.device != "" || s.tsess != "" || s.tdev != ""
}

// qrOffered: QR-Code auf der Code-Seite dieser halben Anmeldung? Nie beim Pflicht-Einrichten (dort gibt es noch keinen
// zweiten Faktor), am Spiegel, am Terminal oder auf einem Handy.
func (h *Handler) qrOffered(r *http.Request, p *pendingLogin) bool {
	return p != nil && p.Enrol == "" && p.Bind != "" && !qrOnPhone(r.UserAgent()) && !h.qrAtTerminal(r) &&
		h.qrLoginOn(r.Context()) && h.qrHasPhone(r.Context(), p.User.ID)
}

// LoginQRStart: POST /login/qr/start – neuer QR-Code samt Zahl.
func (h *Handler) LoginQRStart(w http.ResponseWriter, r *http.Request) {
	if h.qrForeign(r) {
		terminalJSON(w, http.StatusForbidden, map[string]string{"state": "error"})
		return
	}
	p := h.secondStepUser(r)
	if p == nil {
		terminalJSON(w, http.StatusUnauthorized, map[string]string{"state": "login"})
		return
	}
	if !h.qrOffered(r, p) {
		terminalJSON(w, http.StatusNotFound, map[string]string{"state": "off"})
		return
	}
	a, err := h.qrStart(r, p)
	if errors.Is(err, errQRTooMany) {
		terminalJSON(w, http.StatusTooManyRequests, map[string]string{"state": "many"})
		return
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: anfrage anlegen")
		terminalJSON(w, http.StatusServiceUnavailable, map[string]string{"state": "error"})
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{"state": qrOpen, "id": a.ID, "qr": qrDataURI(a.Code), "number": a.Number,
		"seconds": int(qrLoginTTL.Seconds())})
}

// LoginQRStatus: GET /login/qr/status?id= – nur der Stand der eigenen Anfrage.
func (h *Handler) LoginQRStatus(w http.ResponseWriter, r *http.Request) {
	p := h.secondStepUser(r)
	if p == nil {
		terminalJSON(w, http.StatusUnauthorized, map[string]string{"state": "login"})
		return
	}
	id, state := r.URL.Query().Get("id"), qrExpired
	if p.Bind != "" && bareUUIDRe.MatchString(id) && h.qrLoginOn(r.Context()) {
		var err error
		if state, err = h.qrStatus(r.Context(), p, id); err != nil {
			componentLog("auth").Error().Err(err).Msg("qr-anmeldung: stand")
			terminalJSON(w, http.StatusServiceUnavailable, map[string]string{"state": "error"})
			return
		}
	}
	terminalJSON(w, http.StatusOK, map[string]string{"state": state})
}

// LoginQRPost: POST /login/qr – die bestätigte Anfrage einlösen; erst danach entsteht die Sitzung.
func (h *Handler) LoginQRPost(w http.ResponseWriter, r *http.Request) {
	tfaNoStore(w)
	if h.qrForeign(r) {
		http.Error(w, tr(h.requestLang(r), "Anfrage von fremder Seite abgewiesen"), http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	p := h.secondStepUser(r)
	if p == nil || p.Enrol != "" {
		h.render(w, "login", h.loginDataFor(r, msgLoginExpired))
		return
	}
	u, id, phone := p.User, r.PostFormValue("id"), ""
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	// hinter der Bremse: Wer als Absender gesperrt ist, kommt auch so nicht weiter. Verglichen wird hier nichts.
	res, err := h.factorBrake(r, func(ctx context.Context) (totpResult, error) {
		if !bareUUIDRe.MatchString(id) || !h.qrOffered(r, p) {
			return totpResult{Unchecked: true}, nil
		}
		got, ok, err := h.qrFinish(ctx, p, id)
		phone = got
		return totpResult{OK: ok, Unchecked: true}, err
	})
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("qr-anmeldung: abschließen")
		h.render(w, "login", h.loginDataFor(r, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
		return
	}
	if !res.OK {
		state := qrExpired
		if bareUUIDRe.MatchString(id) {
			if s, err := h.qrStatus(r.Context(), p, id); err == nil {
				state = s
			}
		}
		authLog(r, false, "qr-code", u.Username, u.ID, name, "nicht eingelöst: "+state)
		lang := h.requestLang(r)
		msg := authWaitText(lang, res.Wait)
		d, _ := h.twoFAData(r, p, "") // ohne Pflicht-Einrichten kein Fehler
		if res.Wait <= 0 {
			msg = tr(lang, qrReason(state)) + " " + tr(lang, qrNext(d))
		}
		d.Error = msg
		h.render(w, "login", d)
		return
	}
	tfaFull(r.Context(), u.ID)
	h.loginWithFactor(w, r, p, "qr-code", "bestätigt am Handy: "+phone, nil)
}

func qrReason(state string) string {
	switch state {
	case qrRejected:
		return msgQRRejected
	case qrWrong:
		return msgQRWrong
	}
	return msgQRExpired
}

func qrNext(d LoginData) string {
	switch {
	case d.Passkey && d.QRLogin:
		return msgQRNextPasskey
	case d.QRLogin:
		return msgQRNext
	}
	return msgTOTPNeed
}
