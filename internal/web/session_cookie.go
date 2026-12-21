package web

import (
	"net"
	"net/http"
	"strings"
)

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
	setSessionCookieKeepSaver(w, r, c)
	clearSaverPassCookie(w, r)
	dropForeignRemember(w, r, c.Value) // gemerktes Gerät eines anderen Benutzers (remember_device.go)
}

// setSessionCookieKeepSaver: wie setSessionCookie, der Ausweis bleibt – nur für SaverUnlock, das danach den Ausweis
// ohne Sperre setzt (zwei Set-Cookie für pdh_saver in einer Antwort hingen sonst an deren Reihenfolge).
// Das Cookie ist immer HttpOnly (kein Zugriff per Skript, auch nicht nach einer eingeschleusten Seite) und Secure,
// wenn die Anfrage verschlüsselt ankam (requestIsHTTPS).
func setSessionCookieKeepSaver(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
	c.Name = sessionCookieName
	c.HttpOnly = true
	c.Secure = requestIsHTTPS(r)
	http.SetCookie(w, c)
}

// setReturnCookie setzt das Rückkehr-Token (pdh_return_token: Sitzung des Systembenutzers, zu der „Zurück“ führt) –
// immer HttpOnly, Secure wie beim Sitzungs-Cookie. Löschen (leerer Wert, MaxAge -1) geht weiter über
// clearSessionCookies bzw. einen einfachen Set-Cookie.
func setReturnCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: "pdh_return_token", Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
}

// requestIsHTTPS: kam die Anfrage verschlüsselt an? Entweder direkt per TLS, oder über einen Proxy auf diesem
// Rechner (nginx, Cloudflare-Tunnel; Absender ist Loopback), der X-Forwarded-Proto: https meldet. Von jeder anderen
// Adresse zählt die Kopfzeile nie – sonst könnte jeder ein Secure-Cookie über Klartext erzwingen oder nie bekommen.
// Ohne Verschlüsselung (Aufruf im Firmennetz über http) bleibt Secure aus, sonst nähme der Browser das Cookie nicht an.
func requestIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
	scanJumpClear(w) // Merker der Sitzung über den QR-Sprung (scan_jump.go)
}
