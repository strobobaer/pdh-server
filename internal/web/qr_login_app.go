package web

// Anmeldung per QR-Code, Schnittstelle der PDH-App (docs/app-qr-anmeldung-api.md). Nur persönliche Geräte, die aus einer
// Anmeldung mit zweitem Faktor freigegeben wurden. Den Fingerabdruck verlangt die App; der Server prüft den Geräteschlüssel.
//
//	GET  /api/app/v1/login-qr                 eingeschaltet, möglich, verknüpft?
//	POST /api/app/v1/login-qr/link            {"on": true, "totp": "123456"}
//	GET  /api/app/v1/login-qr/request?code=   Angaben zum PC
//	POST /api/app/v1/login-qr/approve         {"code", "number"}
//	POST /api/app/v1/login-qr/reject          {"code"}

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/totp"
)

// qrAppFits: persönliches Gerät mit zweitem Faktor?
func qrAppFits(r *http.Request) bool {
	d := appDevice(r)
	return d != nil && !d.Web && d.Team == "" && tfaIsFull(r.Context(), d.UserID)
}

// qrAppGate: eingeschaltet und ein geeignetes Gerät; sonst ist die Antwort geschrieben.
func (h *Handler) qrAppGate(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case !h.qrLoginOn(r.Context()):
		appJSONErr(w, http.StatusConflict, "app_qr_off", "Die Anmeldung per QR-Code ist ausgeschaltet.")
	case !qrAppFits(r):
		appJSONErr(w, http.StatusForbidden, "app_qr_device", "Mit diesem Gerät geht das nicht: Es ist ein Team-Gerät oder wurde ohne Zwei-Faktor freigegeben.")
	default:
		return true
	}
	return false
}

// qrAppLinked wie qrAppGate, und die QR-Anmeldung ist an diesem Gerät eingeschaltet. Ohne das erfährt ein Gerät nichts über
// Anmeldungen und verändert keine.
func (h *Handler) qrAppLinked(w http.ResponseWriter, r *http.Request) bool {
	if !h.qrAppGate(w, r) {
		return false
	}
	var ok bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM app_devices WHERE id = $1::uuid AND user_id = $2::uuid AND `+qrAppReady+`)`,
		appDevice(r).ID, appDevice(r).UserID).Scan(&ok); err != nil {
		appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung lesen")
		return false
	}
	if !ok {
		appQRRefuse(w, qrNoPhone)
	}
	return ok
}

// AppQRStateAPI: GET /api/app/v1/login-qr.
func (h *Handler) AppQRStateAPI(w http.ResponseWriter, r *http.Request) {
	on, fits, linked := h.qrLoginOn(r.Context()), qrAppFits(r), false
	if on && fits {
		if err := h.db.QueryRow(r.Context(), `SELECT qr_login_at IS NOT NULL FROM app_devices WHERE id = $1::uuid`, appDevice(r).ID).Scan(&linked); err != nil {
			appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung lesen")
			return
		}
	}
	terminalJSON(w, http.StatusOK, map[string]bool{"enabled": on, "possible": fits, "linked": linked})
}

// AppQRLinkAPI: POST /api/app/v1/login-qr/link. Einschalten macht das Gerät zum zweiten Faktor der Person und verlangt
// deshalb einen Code aus ihrer Authenticator-App: Die Freigabe des Geräts kann auch ein Verwalter erteilt haben.
// Ersatzcodes gelten hier nicht. Ausschalten geht ohne Code, auch bei ausgeschalteter QR-Anmeldung.
func (h *Handler) AppQRLinkAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On   *bool  `json:"on"`
		TOTP string `json:"totp"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBodyMax)).Decode(&in) != nil || in.On == nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	d, u := appDevice(r), getUser(r)
	if d == nil || d.Team != "" {
		appJSONErr(w, http.StatusForbidden, "app_qr_device", "Mit einem Team-Gerät geht das nicht.")
		return
	}
	if *in.On && !h.qrAppGate(w, r) {
		return
	}
	var is bool
	err := h.db.QueryRow(r.Context(), `SELECT qr_login_at IS NOT NULL FROM app_devices WHERE id = $1::uuid`, d.ID).Scan(&is)
	if err == nil && is != *in.On && !appIsReplay(r) {
		if *in.On && !h.appQRProof(w, r, in.TOTP) {
			return
		}
		var name string
		name, err = h.qrAppLink(r.Context(), d.UserID, d.ID, *in.On)
		if err == nil {
			is = *in.On
			what := "handy verknüpft: "
			if !is {
				what = "handy entfernt: "
			}
			authLog(r, true, "qr-code", u.Username, u.ID, qrName(u), what+name)
			h.ssoNotifyPerson(r.Context(), u.ID, qrNotice(name, is))
		} else if errors.Is(err, pgx.ErrNoRows) { // eben gesperrt oder Zwei-Faktor zurückgesetzt
			appJSONErr(w, http.StatusForbidden, "app_qr_device", "Mit diesem Gerät geht das nicht mehr.")
			return
		}
	}
	if err != nil {
		appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung schalten")
		return
	}
	terminalJSON(w, http.StatusOK, map[string]bool{"linked": is})
}

// appQRProof: Code aus der Authenticator-App der Person; sonst ist die Antwort geschrieben.
func (h *Handler) appQRProof(w http.ResponseWriter, r *http.Request, code string) bool {
	u := getUser(r)
	if totp.Normalize(code) == "" { // auch Ersatzcodes: gar nicht erst prüfen, sonst wären sie verbraucht
		appJSONErr(w, http.StatusUnprocessableEntity, "app_qr_totp", "Bitte den 6-stelligen Code aus deiner Authenticator-App eingeben.")
		return false
	}
	res, err := h.totpCheckAt(r, u.ID, code, "")
	switch {
	case err != nil:
		appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung einschalten")
	case res.OK:
		return true
	case res.Wait > 0:
		authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), "handy nicht verknüpft: gebremst")
		appJSONErr(w, http.StatusTooManyRequests, "app_rate_limited", authWaitText(defaultLang, res.Wait))
	default:
		authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), "handy nicht verknüpft: code falsch")
		appJSONErr(w, http.StatusUnprocessableEntity, "app_qr_totp", "Der Code ist falsch oder schon benutzt. Nimm den nächsten aus deiner Authenticator-App.")
	}
	return false
}

// AppQRRequestAPI: GET /api/app/v1/login-qr/request?code= – Angaben zum PC, ohne die Zahl.
func (h *Handler) AppQRRequestAPI(w http.ResponseWriter, r *http.Request) {
	if !h.qrAppLinked(w, r) {
		return
	}
	u := getUser(r)
	v, err := h.qrLookup(r.Context(), u.ID, r.URL.Query().Get("code"), h.requestOrigin(r), appDevice(r).ID)
	if err != nil {
		appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung lesen")
		return
	}
	if v.State != qrOpen {
		appQRRefuse(w, v.State)
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{"user": totpAccountName(u), "browser": v.Browser, "os": v.OS, "ip": v.IP,
		"same_network": v.SameNet, "at": v.At.UTC().Format(time.RFC3339), "expires_at": v.Until.UTC().Format(time.RFC3339)})
}

// appQRRefuse: die Anfrage gilt nicht (mehr).
func appQRRefuse(w http.ResponseWriter, state string) {
	switch state {
	case qrWrong:
		appJSONErr(w, http.StatusUnprocessableEntity, "app_qr_number", qrPhoneTexts[qrWrong])
	case qrUnknown:
		appJSONErr(w, http.StatusNotFound, "app_qr_unknown", qrPhoneTexts[qrUnknown])
	case qrNoPhone:
		appJSONErr(w, http.StatusForbidden, "app_qr_not_linked", "An diesem Gerät ist die QR-Anmeldung nicht eingeschaltet.")
	case qrRejected:
		appJSONErr(w, http.StatusConflict, "app_qr_rejected", qrPhoneTexts["abgelehnt"])
	case qrUsed:
		appJSONErr(w, http.StatusConflict, "app_qr_used", qrPhoneTexts[qrUsed])
	default: // abgelaufen, ersetzt, schon bestätigt
		appJSONErr(w, http.StatusGone, "app_qr_expired", qrPhoneTexts[qrExpired])
	}
}

type appQRInput struct {
	Code   string `json:"code"`
	Number string `json:"number"`
}

func (h *Handler) appQRInput(w http.ResponseWriter, r *http.Request) (in appQRInput, ok bool) {
	if !h.qrAppLinked(w, r) {
		return in, false
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBodyMax)).Decode(&in) != nil || in.Code == "" {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return in, false
	}
	return in, true
}

// AppQRApproveAPI: POST /api/app/v1/login-qr/approve. Eine Wiederholung nach einem Funkloch antwortet wieder „approved“
// (qrApprove ist für dasselbe Gerät wiederholbar).
func (h *Handler) AppQRApproveAPI(w http.ResponseWriter, r *http.Request) {
	in, ok := h.appQRInput(w, r)
	if !ok {
		return
	}
	u, state, phone := getUser(r), "", ""
	res, err := h.factorBrake(r, func(ctx context.Context) (totpResult, error) {
		var err error
		state, phone, err = h.qrApprove(ctx, u.ID, in.Code, in.Number, qrPhone{App: appDevice(r).ID})
		return totpResult{OK: state == qrOK, Unchecked: state != qrWrong}, err
	})
	if err != nil {
		appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung bestätigen")
		return
	}
	if res.OK {
		authLog(r, true, "qr-code", u.Username, u.ID, qrName(u), "am handy bestätigt: "+phone)
		terminalJSON(w, http.StatusOK, map[string]string{"state": qrOK})
		return
	}
	authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), "am handy nicht bestätigt: "+firstNonEmpty(state, "gebremst"))
	if state == "" {
		appJSONErr(w, http.StatusTooManyRequests, "app_rate_limited", authWaitText(defaultLang, res.Wait))
		return
	}
	appQRRefuse(w, state)
}

// AppQRRejectAPI: POST /api/app/v1/login-qr/reject.
func (h *Handler) AppQRRejectAPI(w http.ResponseWriter, r *http.Request) {
	in, ok := h.appQRInput(w, r)
	if !ok {
		return
	}
	u := getUser(r)
	v, err := h.qrReject(r.Context(), u.ID, in.Code, appDevice(r).ID)
	if err != nil {
		appUnavailable(w, err, "login-qr", "", "app: qr-anmeldung ablehnen")
		return
	}
	authLog(r, false, "qr-code", u.Username, u.ID, qrName(u), v.rejectNote())
	if v.State != qrRejected {
		appQRRefuse(w, v.State)
		return
	}
	terminalJSON(w, http.StatusOK, map[string]string{"state": qrRejected})
}
