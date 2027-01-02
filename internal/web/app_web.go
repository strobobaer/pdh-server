package web

// Web-App im Browser mit der normalen Anmeldung am PDH (Sitzungs-Cookie statt Geräteschlüssel).
//
//	/app/web/          die Oberfläche: der abgelegte Web-Bau der App (app_web_package.go)
//	/app/web/v1/…      dieselbe Schnittstelle wie /api/app/v1/…, für die angemeldete Person
//
// Die Schnittstelle hat hier einen eigenen Weg, weil /api/app/ von der Herkunftsprüfung ausgenommen ist (csrf.go) und
// von jeder Seite gelesen werden darf (security.go): Mit einem Cookie wäre beides gefährlich. AppWebMiddleware hängt
// deshalb hinter diesen Prüfungen und gibt die Anfrage erst dann als /api/app/v1/… weiter.
//
// Es gilt, was die Person am PDH darf; app.use und die Freigabe je Gerät gelten nur für die installierte App.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	appWebBase   = "/app/web/"
	appWebPrefix = appWebBase + "v1/"
	appAPIPrefix = "/api/app/v1/"
)

// appWebClosed: nur für Geräte mit eigenem Schlüssel (Einrichten, Freigabe, Team, Anmeldung am PC bestätigen).
var appWebClosed = []string{"requests", "setup", "crew", "login-qr", "departments"}

type appWebKey struct{}

// appFromWeb: kommt die App-Anfrage aus dem Browser?
func appFromWeb(r *http.Request) bool {
	on, _ := r.Context().Value(appWebKey{}).(bool)
	return on
}

// AppWebMiddleware reicht /app/web/v1/… als /api/app/v1/… weiter. Muss hinter SecurityMiddleware und CORSMiddleware
// und vor allem hängen, was den Pfad auswertet.
func (h *Handler) AppWebMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, appWebPrefix)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		area, _, _ := strings.Cut(rest, "/")
		if slices.Contains(appWebClosed, area) {
			appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
			return
		}
		// Auch bei ausgeschalteter Herkunftsprüfung: schreiben nur von der eigenen Seite.
		if writingMethod(r.Method) && foreignSite(r) {
			appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
			return
		}
		r2 := r.Clone(context.WithValue(r.Context(), appWebKey{}, true))
		r2.URL.Path = appAPIPrefix + rest
		if raw, ok := strings.CutPrefix(r.URL.RawPath, appWebPrefix); ok {
			r2.URL.RawPath = appAPIPrefix + raw
		} else {
			r2.URL.RawPath = ""
		}
		r2.Header.Del("Authorization") // hier zählt nur die Sitzung
		next.ServeHTTP(w, r2)
	})
}

// appAuthWeb: wie appAuthLimit, aber für die angemeldete Person im Browser.
func (h *Handler) appAuthWeb(w http.ResponseWriter, r *http.Request, next http.Handler, up *appUpload) {
	w.Header().Set("Cache-Control", "private, no-store")
	deny := func() { appJSONErr(w, http.StatusUnauthorized, "app_unauthorized", "app_unauthorized") }
	// Kurzsitzung des Leitstands und Sitzung eines Terminals: keine Person an ihrem Gerät.
	if _, _, device := h.sessionToken(r); device != "" || isBoardVisit(r) {
		deny()
		return
	}
	u := h.sessionUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser {
		deny()
		return
	}
	d := &appDeviceCtx{Web: true, UserID: u.ID, AllowedTypes: append([]string{}, appWorkKinds...), MayCreate: true}
	ctx := context.WithValue(context.WithValue(r.Context(), "user", u), appDeviceKey{}, d)
	// Wie in der App: ein Administrator mit Stammabteilung sieht nur diese, eine Freigabe gilt hier nicht.
	r = r.WithContext(withAdminActorWay(ctx, u.ID, "", adminWayApp, r.URL.Path))
	if h.scanJumpDue(r) { // über den QR-Sprung begonnen und fertig: die Sitzung ist zu Ende
		deny()
		return
	}
	if !h.appNeeds(w, r, up) {
		return
	}
	maxBody := appAuthMaxBody
	if up != nil {
		maxBody = up.limit(r)
		if r.ContentLength > int64(maxBody) {
			appTooLarge(w)
			return
		}
		release, status := appUploads.take("web:" + u.ID)
		if status != 0 {
			appUploadBusy(w, status)
			return
		}
		defer release()
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(up.readTime))
		_ = rc.SetWriteDeadline(time.Now().Add(up.readTime + time.Minute))
	}
	body, ok := appReadBody(w, r, maxBody, up != nil)
	if !ok {
		return
	}
	r.Body = &appBody{Reader: bytes.NewReader(body), data: body}
	h.presenceTouch(u.ID)
	next.ServeHTTP(w, r)
}

// appRight: ein Recht der App. Im Browser braucht niemand app.use und app.create: Wer sich am PDH anmelden darf, sieht
// dort ohnehin alles. app.forms (Formulare in der App ausfüllen) gilt überall, es hängt an der Abteilung.
func (h *Handler) appRight(r *http.Request, perm string) bool {
	if d := appDevice(r); d == nil || !d.Web {
		return h.hasPerm(r, perm)
	}
	switch perm {
	case permAppUse:
		return true
	case permAppCreate: // melden wie über den QR-Code im Browser (scan_widget.go)
		ck, ok := copilotKindByKey("fault")
		u := getUser(r)
		return ok && u != nil && u.Role.Base() != "viewer" &&
			(ck.Perm == "" || h.hasPerm(r, ck.Perm) || h.hasPerm(r, strings.Replace(ck.Perm, ".view", ".edit", 1)))
	}
	return h.hasPerm(r, perm)
}

// appWebDBKey: Schlüssel des verschlüsselten Speichers, den die Web-App im Browser für diese Person führt (wartende
// Schritte, angefangene Formulare). Er steht nie im Browser: An einem gemeinsamen Gerät liest den Speicher nur, wer sich
// als diese Person anmeldet.
func (h *Handler) appWebDBKey(userID string) string {
	m := hmac.New(sha256.New, []byte("pdh/app-web-db/"+h.jwtSecret))
	m.Write([]byte(userID))
	return hex.EncodeToString(m.Sum(nil))
}
