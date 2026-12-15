package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Schoner-Ausweis (Bildschirmschoner Weg 1): ein eigenes, signiertes Token im Cookie pdh_saver. Es weist
// den Bildschirmschoner eines Geräts aus (dev, "" = Vorgabe-Profil) und hält fest, welche Person gesperrt
// ist (lk), mit dem Fingerabdruck ihres Sitzungs-Tokens zum Zeitpunkt der Sperre (lfp, tokenFingerprint in
// session_revoke.go) und der Frist der Sperre (lku). Er enthält keine Rechte und keinen Namen.
//
// Der Ausweis ist NIE eine Anmeldung: Er hat einen Zweck (scope "schoner") und keine Person (kein sub).
// parseSessionToken lehnt jedes Token mit Zweck ab, middleware.Auth jedes Token ohne sub (401), und
// ScopedTokenAllows kennt den Zweck nicht. Umgekehrt nimmt parseSaverPass nur einen Ausweis an – nie ein
// Sitzungs-, Geräte-, Terminal-, App- oder sonstiges Token (TestSaverPassParseRejectsEverythingElse,
// TestSaverPassRejectedByEveryChecker).

const saverPassCookie = "pdh_saver"
const saverPassScope = "schoner"

// saverPassPath: Das Cookie geht nur an die Seiten des Bildschirmschoners.
const saverPassPath = "/schoner"

// saverPassSkew: so weit darf die Ausstellung (iat) in der Zukunft liegen – Uhren zweier Server im Verbund.
const saverPassSkew = time.Minute

// saverPassMaxLen: längere Zeichenketten sind nie ein Ausweis (vor dem Prüfen der Signatur verworfen).
const saverPassMaxLen = 2048

// saverPassClaims: genau diese Angaben hat ein Ausweis – jede andere (sub, role, device, tsess, ref, tv,
// override, nbf …) macht ihn ungültig.
var saverPassClaims = map[string]bool{"scope": true, "dev": true, "lk": true, "lfp": true, "lku": true, "sfp": true, "exp": true, "iat": true, "jti": true}

// saverPassIDRe: Kennungen von Gerät und Person (UUIDs und kurze Testkennungen) – keine Zeichen, die in
// Protokoll, Kopfzeilen oder HTML etwas bewirken könnten.
var saverPassIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// saverPassFPRe: Fingerabdruck eines Tokens, wie ihn tokenFingerprint liefert (SHA-256, hex klein).
var saverPassFPRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

type saverPass struct {
	Device    string    // Kennung des Geräts oder "" = Vorgabe-Profil
	SessionFP string    // Fingerabdruck des zurückgezogenen Sitzungs-Tokens: Sperre steht in der Datenbank (leer = Sperre im Ausweis)
	LockUser  string    // gesperrte Person ("" = abgemeldet)
	LockFP    string    // Fingerabdruck des Tokens zum Zeitpunkt der Sperre
	LockUntil time.Time // min(jetzt + Sperrfrist, Exp)
	Exp       time.Time
}

// Locked: Ist zu diesem Zeitpunkt eine Person gesperrt?
func (p saverPass) Locked(now time.Time) bool {
	return p.LockUser != "" && now.Before(p.LockUntil)
}

// LockID: Kurzform des Fingerabdrucks für Fenster und Protokoll ("" ohne Sperre).
func (p saverPass) LockID() string {
	if len(p.LockFP) < 12 {
		return ""
	}
	return p.LockFP[:12]
}

// saverPassValid: Angaben eines Ausweises stimmig? Gerät leer oder Kennung; ohne Person weder Fingerabdruck
// noch Frist; mit Person Fingerabdruck und Frist (höchstens bis zum Ablauf).
func saverPassValid(dev, lk, lfp string, lku, exp int64) bool {
	return saverPassValidSession(dev, "", lk, lfp, lku, exp)
}

// saverPassValidSession: wie saverPassValid; mit sfp (Ausweis einer Sitzung, Sperre in der Datenbank) stehen Person,
// Fingerabdruck und Frist nie im Ausweis.
func saverPassValidSession(dev, sfp, lk, lfp string, lku, exp int64) bool {
	if dev != "" && !saverPassIDRe.MatchString(dev) {
		return false
	}
	if sfp != "" {
		return saverPassFPRe.MatchString(sfp) && lk == "" && lfp == "" && lku == 0
	}
	if lk == "" {
		return lfp == "" && lku == 0
	}
	return saverPassIDRe.MatchString(lk) && saverPassFPRe.MatchString(lfp) && lku > 0 && lku <= exp
}

// issueSaverPass stellt einen Ausweis aus (HS256 mit dem Geheimnis des Servers). Die Frist der Sperre
// wird auf den Ablauf und auf saverLockMaxLife begrenzt. Abgelaufene oder unstimmige Angaben und eine Laufzeit
// über saverPassMaxLife werden nicht ausgestellt.
func (h *Handler) issueSaverPass(p saverPass) (string, error) {
	if h.jwtSecret == "" {
		return "", errors.New("schoner-ausweis: kein geheimnis")
	}
	now := time.Now()
	if p.Exp.IsZero() || p.Exp.Unix() <= now.Unix() {
		return "", errors.New("schoner-ausweis: ablauf fehlt oder ist vorbei")
	}
	if p.Exp.Sub(now) > saverPassMaxLife {
		return "", errors.New("schoner-ausweis: laufzeit über der obergrenze")
	}
	exp := p.Exp.Unix()
	var lku int64
	if p.LockUser != "" {
		if p.LockUntil.IsZero() {
			return "", errors.New("schoner-ausweis: sperre ohne frist")
		}
		lku = min(p.LockUntil.Unix(), exp, now.Add(saverLockMaxLife).Unix())
	} else if !p.LockUntil.IsZero() {
		return "", errors.New("schoner-ausweis: frist ohne gesperrte person")
	}
	if !saverPassValid(p.Device, p.LockUser, p.LockFP, lku, exp) {
		return "", errors.New("schoner-ausweis: angaben ungültig")
	}
	jti := make([]byte, 12)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	claims := jwt.MapClaims{
		"scope": saverPassScope,
		"dev":   p.Device,
		"lk":    p.LockUser,
		"lfp":   p.LockFP,
		"lku":   lku,
		"exp":   exp,
		"iat":   now.Unix(),
		"jti":   hex.EncodeToString(jti),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(h.jwtSecret))
}

// issueSaverSessionPass stellt den Ausweis einer zurückgezogenen Sitzung aus: Angaben und Kennung (jti) hängen nur an der
// Sitzung, Gerät, Ausstellung und Ablauf – derselbe Cookie-Wert bei jedem Start derselben Sitzung. Ob gesperrt ist,
// steht in der Datenbank (saverPassFrom).
func (h *Handler) issueSaverSessionPass(sfp, dev string, iat, exp time.Time) (string, error) {
	if h.jwtSecret == "" {
		return "", errors.New("schoner-ausweis: kein geheimnis")
	}
	now := time.Now()
	if exp.Unix() <= now.Unix() || exp.Sub(now) > saverPassMaxLife || !saverPassValidSession(dev, sfp, "", "", 0, exp.Unix()) {
		return "", errors.New("schoner-ausweis: angaben ungültig")
	}
	mac := hmac.New(sha256.New, []byte(h.jwtSecret))
	mac.Write([]byte("schoner-jti:" + sfp))
	claims := jwt.MapClaims{
		"scope": saverPassScope,
		"dev":   dev,
		"lk":    "",
		"lfp":   "",
		"lku":   0,
		"sfp":   sfp,
		"exp":   exp.Unix(),
		"iat":   iat.Unix(),
		"jti":   hex.EncodeToString(mac.Sum(nil)[:12]),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(h.jwtSecret))
}

// saverPassInt: ganze, nicht negative Zahl aus einer JSON-Angabe.
func saverPassInt(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || f < 0 || f > math.MaxInt32*1000.0 || f != math.Trunc(f) {
		return 0, false
	}
	return int64(f), true
}

// parseSaverPass prüft einen Ausweis: nur HS256 mit dem Geheimnis des Servers, scope "schoner", kein sub
// und keine fremden Angaben, Ablauf Pflicht und nicht vorbei, Ausstellung nicht mehr als saverPassSkew in
// der Zukunft, Laufzeit höchstens saverPassMaxLife und Sperre höchstens saverLockMaxLife ab der Ausstellung
// (je plus saverPassSkew), Angaben stimmig. ok = false bei allem anderen.
func (h *Handler) parseSaverPass(raw string) (saverPass, bool) {
	if h.jwtSecret == "" || raw == "" || len(raw) > saverPassMaxLen {
		return saverPass{}, false
	}
	claims := jwt.MapClaims{}
	tok, err := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithStrictDecoding(),
	).ParseWithClaims(raw, claims, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !tok.Valid {
		return saverPass{}, false
	}
	if _, hasSub := claims["sub"]; hasSub { // eine Person im Token: nie ein Ausweis (doppelt zur Liste unten)
		return saverPass{}, false
	}
	for k := range claims {
		if !saverPassClaims[k] {
			return saverPass{}, false
		}
	}
	scope, _ := claims["scope"].(string)
	dev, okDev := claims["dev"].(string)
	lk, okLk := claims["lk"].(string)
	lfp, okLfp := claims["lfp"].(string)
	sfp := ""
	if v, has := claims["sfp"]; has {
		var okSfp bool
		if sfp, okSfp = v.(string); !okSfp || sfp == "" {
			return saverPass{}, false
		}
	}
	jti, _ := claims["jti"].(string)
	lku, okLku := saverPassInt(claims["lku"])
	exp, okExp := saverPassInt(claims["exp"])
	iat, okIat := saverPassInt(claims["iat"])
	if scope != saverPassScope || !okDev || !okLk || !okLfp || !okLku || !okExp || !okIat || strings.TrimSpace(jti) == "" {
		return saverPass{}, false
	}
	now := time.Now()
	if exp <= now.Unix() || time.Unix(iat, 0).After(now.Add(saverPassSkew)) || !saverPassValidSession(dev, sfp, lk, lfp, lku, exp) {
		return saverPass{}, false
	}
	// harte Obergrenzen ab der Ausstellung (Laufzeit 24 h, Sperre 480 min), auch für einen gültig signierten Ausweis
	maxSkew := int64(saverPassSkew / time.Second)
	if exp-iat > int64(saverPassMaxLife/time.Second)+maxSkew || (lk != "" && lku-iat > int64(saverLockMaxLife/time.Second)+maxSkew) {
		return saverPass{}, false
	}
	p := saverPass{Device: dev, SessionFP: sfp, LockUser: lk, LockFP: lfp, Exp: time.Unix(exp, 0)}
	if lk != "" {
		p.LockUntil = time.Unix(lku, 0)
	}
	return p, true
}

// saverPassFrom: Ausweis aus dem Cookie pdh_saver – nie aus pdh_token, einem Kopf oder der Adresse.
// err ≠ nil: Die Datenbank war nicht lesbar (L3) – ok ist dann false, der Ausweis (ohne Sperre aus der Datenbank) kommt
// trotzdem zurück; die Aufrufer verwerfen ihn nicht, sondern antworten 503 bzw. lassen gesperrt.
func (h *Handler) saverPassFrom(r *http.Request) (saverPass, bool, error) {
	c, err := r.Cookie(saverPassCookie)
	if err != nil {
		return saverPass{}, false, nil
	}
	p, ok := h.parseSaverPass(c.Value)
	if !ok || p.SessionFP == "" {
		return p, ok, nil
	}
	// Ausweis einer Sitzung: die Sperre steht in der Datenbank (beide Server) und wird nur hochgestuft.
	if h.db == nil {
		return saverPass{}, false, nil
	}
	st, found, err := h.saverStartLoad(r.Context(), p.SessionFP)
	if err != nil {
		return p, false, err
	}
	if !found {
		return saverPass{}, false, nil
	}
	p.Exp = minTime(p.Exp, st.exp)
	if !st.lock.IsZero() && st.user != "" {
		p.LockUser, p.LockFP, p.LockUntil = st.user, p.SessionFP, minTime(st.lock, p.Exp)
	}
	return p, true, nil
}

// saverPassSecure: Secure, wenn die Anfrage verschlüsselt ankam – am Server oder am Proxy davor
// (dieselbe Bedingung wie beim Sitzungs-Cookie der Nextcloud-Anmeldung, nextcloud_sso.go).
func saverPassSecure(r *http.Request) bool {
	return r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
}

// setSaverPassCookie setzt den Ausweis bis zu seinem Ablauf (HttpOnly, SameSite=Strict, nur /schoner).
// Ein schon abgelaufener Ausweis wird nicht gesetzt, sondern gelöscht.
func setSaverPassCookie(w http.ResponseWriter, r *http.Request, raw string, exp time.Time) {
	maxAge := int(time.Until(exp) / time.Second)
	if raw == "" || maxAge <= 0 {
		clearSaverPassCookie(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: saverPassCookie, Value: raw, Path: saverPassPath, MaxAge: maxAge, Expires: exp.UTC(),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: saverPassSecure(r)})
}

// clearSaverPassCookie löscht den Ausweis (dieselben Merkmale wie beim Setzen).
func clearSaverPassCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: saverPassCookie, Value: "", Path: saverPassPath, MaxAge: -1, Expires: time.Unix(0, 0),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: saverPassSecure(r)})
}
