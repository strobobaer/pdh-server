package web

import "net/http"

// Das Sitzungs-Cookie (pdh_token) wird NUR über diese Hilfen gesetzt oder gelöscht (Wächter
// TestSessionCookieWritesCentral). Jede neue Sitzung und jedes Abmelden löscht dabei den Ausweis des
// Bildschirmschoners (pdh_saver, screensaver_pass.go): Eine Sperre überdauert keine andere Anmeldung an diesem
// Browser – auch keine Kurzsitzung, keinen Leitstand und kein Terminal.
//
// Ausnahmen, in denen der Ausweis bleibt, stehen mit Begründung in der Liste des Wächters:
//   - setSessionCookieKeepSaver: nur das Entsperren (setzt selbst einen neuen Ausweis ohne Sperre).
//   - clearSessionCookies: nur Aufräumen einer ungültigen Sitzung (kein Abmelden, keine Anmeldung) und der Start
//     des Schoners selbst.

// sessionCookieName: Name des Sitzungs-Cookies (JWT der Anmeldung).
const sessionCookieName = "pdh_token"

// setSessionCookie setzt das Sitzungs-Cookie c (der Name wird hier gesetzt) und löscht den Ausweis des
// Bildschirmschoners.
func setSessionCookie(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
	setSessionCookieKeepSaver(w, c)
	clearSaverPassCookie(w, r)
	dropForeignRemember(w, r, c.Value) // gemerktes Gerät eines anderen Benutzers (remember_device.go)
}

// setSessionCookieKeepSaver: wie setSessionCookie, der Ausweis bleibt – nur für SaverUnlock, das danach den Ausweis
// ohne Sperre setzt (zwei Set-Cookie für pdh_saver in einer Antwort hingen sonst an deren Reihenfolge).
func setSessionCookieKeepSaver(w http.ResponseWriter, c *http.Cookie) {
	c.Name = sessionCookieName
	http.SetCookie(w, c)
}

// endSessionCookies: Abmelden im Browser – Sitzung, Benutzerkennung, Rückkehr-Token des Terminals und Ausweis des
// Bildschirmschoners löschen.
func endSessionCookies(w http.ResponseWriter, r *http.Request) {
	clearSessionCookies(w)
	clearSaverPassCookie(w, r)
	setTestViewCookie(w, r, "", -1) // Testansicht eines Terminals endet mit der Anmeldung
}

// clearSessionCookies: Sitzung im Browser beenden, der Ausweis bleibt. Nur für das Aufräumen einer ungültigen oder
// gesperrten Sitzung: Während der Sperre fragen andere Fenster desselben Browsers weiter im Hintergrund an – das
// darf die Sperre nicht aufheben. Abmelden und neue Anmeldungen nehmen endSessionCookies bzw. setSessionCookie.
func clearSessionCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: "", Path: "/", MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: "", Path: "/", MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "pdh_return_token", Value: "", Path: "/", MaxAge: -1})
}
