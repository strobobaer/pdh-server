package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"pdh/internal/core/users"
)

// Eine Prüfung für Passwörter. Jeder Weg, auf dem ein Passwort geprüft wird (Anmeldeseite, Wartung,
// Override, Mein Konto, Terminal, Schnittstelle), geht durch checkPassword bzw. checkCurrentPassword:
// erst die Bremse gegen Raten (auth_throttle.go), dann der Vergleich, dann Zählen und Melden. Wer
// gesperrt ist, kommt nie zum Vergleich und zählt keinen weiteren Fehlversuch – sonst würde ein
// neues Zählfenster die Sperre vorzeitig lösen. TestCredentialChecksCentral sorgt dafür, dass kein
// anderer Weg Passwörter selbst vergleicht.

const (
	msgAuthBad  = "Ungültige Anmeldedaten"
	msgAuthWait = "Zu viele Fehlversuche. Bitte in %d Minuten erneut versuchen."
	msgAuthDown = "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."
)

const (
	authBad  = "falsch" // Zugangsdaten stimmen nicht
	authWait = "gebremst"
	authDown = "gestört" // Bremse nicht lesbar oder nicht schreibbar
	// authPlace: Karte oder Namensauswahl sind von dieser Stelle aus nicht erlaubt (auth_card.go).
	authPlace = "ort"
)

// authReasonQueue: zu viele Wartende an Absender oder Konto, oder die Anfrage wurde abgebrochen.
const authReasonQueue = "gebremst_warteschlange"

// authOutcome ist das Ergebnis einer Passwortprüfung.
type authOutcome struct {
	User   *users.User
	Origin requestOrigin
	OK     bool
	Wait   time.Duration // bei Sperre: so lange noch
	Msg    string        // für die Person (deutsch; Text(lang) übersetzt)
	Reason string        // fürs Protokoll
	Kind   string        // "", authBad, authWait, authDown oder authPlace
}

// Blocked: abgelehnt wegen Sperre.
func (a authOutcome) Blocked() bool { return a.Kind == authWait }

// Down: abgelehnt, weil die Bremse nicht arbeiten konnte.
func (a authOutcome) Down() bool { return a.Kind == authDown }

// Place: abgelehnt, weil Karte oder Auswahl von dieser Stelle aus nicht erlaubt sind.
func (a authOutcome) Place() bool { return a.Kind == authPlace }

// waitMinutes: Wartezeit in ganzen Minuten, aufgerundet, mindestens 1.
func waitMinutes(d time.Duration) int {
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 1 {
		m = 1
	}
	return m
}

// Text: der Hinweis für die Person in ihrer Sprache.
func (a authOutcome) Text(lang string) string {
	switch a.Kind {
	case authWait:
		return tr(lang, "Zu viele Fehlversuche. Bitte in %d Minuten erneut versuchen.", waitMinutes(a.Wait))
	case authDown:
		return tr(lang, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen.")
	case authPlace:
		return tr(lang, msgCardPlace)
	}
	return tr(lang, "Ungültige Anmeldedaten")
}

func (h *Handler) authNow() time.Time {
	if h.authNowFn != nil {
		return h.authNowFn()
	}
	return time.Now()
}

func (h *Handler) authThrottle() throttleStore {
	if h.throttleFn != nil {
		return h.throttleFn()
	}
	return h.throttle()
}

func (h *Handler) authLookup(ctx context.Context, identifier string) (*users.User, error) {
	if h.userLookupFn != nil {
		return h.userLookupFn(ctx, identifier)
	}
	return h.users.GetByIdentifier(ctx, identifier)
}

// checkPassword prüft Anmeldename (E-Mail oder Benutzername) und Passwort. method steht im
// Protokoll (z. B. "passwort", "wartung", "override", "terminal-password", "api"). Jeder
// abgelehnte Ausgang schreibt genau einen Protokolleintrag; den erfolgreichen schreibt der Weg
// selbst, weil er danach noch Regeln hat (Spiegel, Passwortwechsel). Passwörter stehen nie im Protokoll.
func (h *Handler) checkPassword(r *http.Request, identifier, password, method string) authOutcome {
	return h.verifyPassword(r, identifier, password, method, func(ctx context.Context) *users.User {
		u, err := h.authLookup(ctx, identifier)
		if err != nil {
			if !isNoRows(err) {
				componentLog("auth").Error().Err(err).Str("verfahren", method).Msg("anmeldung: konto nachschlagen")
			}
			return nil // unbekannt und Fehler gelten gleich: die Antwort verrät nichts
		}
		return u
	})
}

// checkCurrentPassword prüft das aktuelle Passwort der angemeldeten Person (Mein Konto). Ein Konto
// ohne Passwort hat nichts zu prüfen und setzt ein erstes.
func (h *Handler) checkCurrentPassword(r *http.Request, u *users.User, current string) authOutcome {
	if u == nil || u.PasswordHash == "" {
		return authOutcome{User: u, Origin: h.requestOrigin(r), OK: true}
	}
	return h.verifyPassword(r, "", current, "passwort-aendern", func(context.Context) *users.User { return u })
}

// authReject füllt ein abgelehntes Ergebnis und schreibt genau einen Protokolleintrag (ohne Passwort
// und ohne Kartennummer – identifier ist bei Karten schon maskiert).
func authReject(r *http.Request, out authOutcome, method, identifier, kind, reason string, wait time.Duration, u *users.User) authOutcome {
	out.OK, out.Kind, out.Reason, out.Wait, out.User = false, kind, reason, wait, nil
	switch kind {
	case authWait:
		out.Msg = fmt.Sprintf(msgAuthWait, waitMinutes(wait))
	case authDown:
		out.Msg = msgAuthDown
	case authPlace:
		out.Msg = msgCardPlace
	default:
		out.Msg = msgAuthBad
	}
	uid, name := "", ""
	if u != nil {
		uid, name = u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName)
	}
	authLog(r, false, method, identifier, uid, name, reason)
	return out
}

func (h *Handler) verifyPassword(r *http.Request, identifier, password, method string, resolve func(context.Context) *users.User) authOutcome {
	ctx := r.Context()
	o := h.requestOrigin(r)
	out := authOutcome{Origin: o}
	store := h.authThrottle()
	skey := senderKey(o.Addr)

	reject := func(kind, reason string, wait time.Duration, u *users.User) authOutcome {
		return authReject(r, out, method, identifier, kind, reason, wait, u)
	}

	// 0. Je Absender und je Konto nacheinander (immer erst Absender, dann Konto): Sonst kämen viele
	// gleichzeitige Anfragen alle an der Bremse vorbei, bevor der erste Fehlversuch gezählt ist.
	// Zu viele Wartende oder eine abgebrochene Anfrage: ohne Vergleich und ohne Zählen abweisen.
	relS, ok := h.authLock.acquire(ctx, skey)
	if !ok {
		return reject(authWait, authReasonQueue, time.Minute, nil)
	}
	defer relS()
	now := h.authNow() // für die Absender-Prüfung; nach dem Warten auf die Konto-Sperre neu gelesen

	// 1. Absender gesperrt? Dann weder nachschlagen noch vergleichen noch zählen.
	until, err := store.Blocked(ctx, skey, now)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht lesbar")
		return reject(authDown, "bremse nicht lesbar", 0, nil)
	}
	if until.After(now) {
		return reject(authWait, "absender gesperrt", until.Sub(now), nil)
	}

	// 2. Konto, 3. Konto gesperrt? (innen und außen getrennt; bekannte und unbekannte gleich)
	u := resolve(ctx)
	uid := ""
	if u != nil {
		uid = u.ID
	}
	akey := accountKey(o.Zone(), uid, identifier)
	relA, ok := h.authLock.acquire(ctx, akey)
	if !ok {
		return reject(authWait, authReasonQueue, time.Minute, u)
	}
	defer relA()
	now = h.authNow() // Das Warten auf die Konto-Sperre kann dauern: die Zeit dahinter gilt für Prüfung und Zählen.
	until, err = store.Blocked(ctx, akey, now)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht lesbar")
		return reject(authDown, "bremse nicht lesbar", 0, u)
	}
	if until.After(now) {
		return reject(authWait, "konto gesperrt", until.Sub(now), u)
	}

	// 4. Vergleich – auch für unbekannte Konten (gleiche Dauer, VerifyPassword nimmt dann den Platzhalter)
	hash := ""
	if u != nil {
		hash = u.PasswordHash
	}
	verify := h.verifyFn // nur Tests: Vergleiche zählen; nil → users.VerifyPassword
	if verify == nil {
		verify = users.VerifyPassword
	}
	if verify(hash, password) {
		if err := store.Reset(ctx, akey); err != nil {
			// Das Passwort stimmt; ein nicht gelöschter Zähler ist kein Grund, die Anmeldung zu verweigern.
			componentLog("auth").Warn().Err(err).Msg("bremse: zähler nicht zurückgesetzt")
		}
		out.OK, out.User = true, u
		return out
	}

	// 5. falsch: Konto und Absender zählen
	reason := "falsches passwort"
	if u == nil {
		reason = "benutzer nicht gefunden"
	}
	acc, err := store.FailAccount(ctx, akey, now)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht schreibbar")
		return reject(authDown, "bremse nicht schreibbar", 0, u)
	}
	snd, err := store.FailSender(ctx, skey, now)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht schreibbar")
		return reject(authDown, "bremse nicht schreibbar", 0, u)
	}
	if acc.Notify {
		h.authBrakeNotice(ctx, o, skey, u, identifier, method)
	}
	var wait time.Duration
	for _, t := range []time.Time{acc.BlockedUntil, snd.BlockedUntil} {
		if t.After(now) && t.Sub(now) > wait {
			wait = t.Sub(now)
		}
	}
	res := reject(authBad, reason, 0, u)
	res.Wait = wait // für Retry-After; die Antwort bleibt „ungültig“, erst der nächste Versuch wird gebremst
	return res
}

func (h *Handler) cardLookup(ctx context.Context, uid string) (*users.User, error) {
	if h.cardLookupFn != nil {
		return h.cardLookupFn(ctx, uid)
	}
	return h.users.GetByRFID(ctx, uid)
}

// checkCard prüft eine Karte für Anmeldung, Override, Terminal und Leitstand: erst der Ort
// (cardPlaceRule), dann – je Absender nacheinander – die Sperre des Absenders, dann das
// Nachschlagen. Eine unbekannte, inaktive oder einem Systembenutzer gehörende Karte zählt als
// Fehlversuch des Absenders und gibt immer dieselbe Antwort (msgCardUnknown); sonst ließen sich
// Kartennummern in einem Stoß raten. Ein Konto gibt es dabei nicht, also keine Konto-Sperre.
// Jeder abgelehnte Ausgang schreibt genau einen Protokolleintrag (Kartennummer nur maskiert); den
// erfolgreichen schreibt der Weg selbst. method z. B. "rfid", "override-rfid", "rfid-terminal".
func (h *Handler) checkCard(r *http.Request, uid, method string) authOutcome {
	ctx := r.Context()
	o := h.requestOrigin(r)
	out := authOutcome{Origin: o}
	login := "Karte " + maskUID(uid)
	reject := func(kind, reason string, wait time.Duration) authOutcome {
		res := authReject(r, out, method, login, kind, reason, wait, nil)
		if kind == authBad {
			res.Msg = msgCardUnknown
		}
		return res
	}

	// 1. Ort: Von hier ist eine Karte nicht erlaubt – ohne Nachschlagen, ohne Zählen.
	if ok, _ := cardPlaceRule(h.authNets(ctx), o, h.pairedTerminal(r)); !ok {
		return reject(authPlace, "karte: ort nicht erlaubt", 0)
	}

	// 2. Absender gesperrt? (nacheinander je Absender, derselbe Schlüssel wie bei Passwörtern)
	store := h.authThrottle()
	skey := senderKey(o.Addr)
	rel, ok := h.authLock.acquire(ctx, skey)
	if !ok {
		return reject(authWait, authReasonQueue, time.Minute)
	}
	defer rel()
	now := h.authNow()
	until, err := store.Blocked(ctx, skey, now)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht lesbar")
		return reject(authDown, "bremse nicht lesbar", 0)
	}
	if until.After(now) {
		return reject(authWait, "absender gesperrt", until.Sub(now))
	}

	// 3. Nachschlagen
	u, err := h.cardLookup(ctx, uid)
	if err != nil && !isNoRows(err) {
		componentLog("auth").Error().Err(err).Str("verfahren", method).Msg("karte nachschlagen")
		return reject(authDown, "karte nachschlagen", 0)
	}
	if err != nil || u == nil || !u.Active || u.IsSystemUser {
		snd, ferr := store.FailSender(ctx, skey, now)
		if ferr != nil {
			componentLog("auth").Error().Err(ferr).Msg("bremse nicht schreibbar")
			return reject(authDown, "bremse nicht schreibbar", 0)
		}
		var wait time.Duration
		if snd.BlockedUntil.After(now) {
			wait = snd.BlockedUntil.Sub(now)
		}
		res := reject(authBad, "karte unbekannt oder nicht zulässig", 0)
		res.Wait = wait // für Retry-After; erst der nächste Versuch wird gebremst
		return res
	}
	out.OK, out.User = true, u
	return out
}

// authBrakeNotice meldet eine neue Sperre: Warnung im Protokoll und eine Nachricht an die
// Administratoren (höchstens einmal je Stunde und Konto, dafür sorgt die Bremse). Am Spiegel
// (nur lesende Datenbank) nur das Protokoll. Ein Fehler hier lässt die Prüfung nie scheitern.
func (h *Handler) authBrakeNotice(ctx context.Context, o requestOrigin, skey string, u *users.User, identifier, method string) {
	name := authDisplayName(u, identifier)
	zone := "innerhalb"
	if o.Zone() == "aussen" {
		zone = "außerhalb"
	}
	konto := identifier
	if u != nil {
		konto = u.ID
	}
	componentLog("auth").Warn().Str("verfahren", method).Str("konto", konto).Str("zone", o.Zone()).
		Str("absender", skey).Msg("anmeldung gebremst")
	if h.db == nil || h.Mirror().On {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			componentLog("auth").Error().Interface("panic", rec).Msg("anmeldung gebremst: hinweis nicht zugestellt")
		}
	}()
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	h.notifyAdmins(nctx, "Viele falsche Passwörter für "+name+" von "+zone+" – Anmeldung vorübergehend gebremst.")
}

// authDisplayName: Name des Kontos, sonst der eingegebene Anmeldename (gekürzt, ohne Steuerzeichen).
func authDisplayName(u *users.User, identifier string) string {
	if u != nil {
		if n := strings.TrimSpace(u.FirstName + " " + u.LastName); n != "" {
			return n
		}
		if u.Username != "" {
			return u.Username
		}
	}
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(identifier) {
		if unicode.IsControl(r) || r == '<' || r == '>' {
			continue
		}
		b.WriteRune(r)
		if n++; n >= 60 {
			break
		}
	}
	return b.String()
}

// ── Sitzung ──────────────────────────────────────────────────

const systemSessionTTL = 10 * 365 * 24 * time.Hour // „läuft nicht ab“

// sessionTTL: Laufzeit des Tokens. Systembenutzer (Terminals, Wandbildschirme) laufen im Haus
// nicht ab; von außerhalb bekommen sie die normale Laufzeit.
func (h *Handler) sessionTTL(u *users.User, o requestOrigin) time.Duration {
	if u != nil && u.IsSystemUser && o.Zone() != "aussen" {
		return systemSessionTTL
	}
	return h.users.TokenTTL()
}

// issueSession stellt das Anmelde-Token aus: amr = Art der Anmeldung ("pwd"), loc = Zone der Anfrage.
func (h *Handler) issueSession(u *users.User, amr string, o requestOrigin) (string, error) {
	return h.issueSessionWith(u, h.sessionTTL(u, o), amr, o, nil)
}

// issueSessionWith: wie issueSession mit eigener Laufzeit und zusätzlichen Claims (Override).
func (h *Handler) issueSessionWith(u *users.User, ttl time.Duration, amr string, o requestOrigin, extra map[string]interface{}) (string, error) {
	claims := map[string]interface{}{"amr": amr, "loc": o.Zone()}
	for k, v := range extra {
		claims[k] = v
	}
	return h.users.IssueToken(u, ttl, claims)
}

// ── Schnittstelle ────────────────────────────────────────────

// apiLoginCheck ist der Prüfer für POST /api/v1/users/login (users.Handler.LoginCheck).
func (h *Handler) apiLoginCheck(r *http.Request, identifier, password string) (string, *users.User, int, string) {
	out := h.checkPassword(r, identifier, password, "api")
	switch {
	case out.Blocked():
		users.SetRetryAfter(r, out.Wait)
		return "", nil, http.StatusTooManyRequests, out.Msg
	case out.Down():
		return "", nil, http.StatusServiceUnavailable, out.Msg
	case !out.OK:
		// Eine Antwort für alle Gründe: Wer kein Konto hat, erfährt nicht, welche Namen es gibt.
		return "", nil, http.StatusUnauthorized, "benutzername oder passwort falsch"
	}
	token, err := h.issueSession(out.User, "pwd", out.Origin)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("anmeldung: token ausstellen")
		return "", nil, http.StatusServiceUnavailable, msgAuthDown
	}
	return token, out.User, 0, ""
}
