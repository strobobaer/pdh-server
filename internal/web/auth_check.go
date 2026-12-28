package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"pdh/internal/core/users"
)

// Eine Prüfung für Passwörter. Jeder Weg, auf dem ein Passwort geprüft wird (Anmeldeseite, Wartung,
// Override, Mein Konto, Terminal, Schnittstelle), geht durch checkPassword bzw. checkCurrentPassword:
// erst die Bremse gegen Raten (auth_throttle.go), dann der Vergleich, dann Zählen und Melden. Wer
// gesperrt ist, kommt nie zum Vergleich und zählt keinen weiteren Fehlversuch – sonst würde ein
// neues Zählfenster die Sperre vorzeitig lösen. TestCredentialChecksCentral sorgt dafür, dass kein
// anderer Weg Passwörter selbst vergleicht.

const (
	msgAuthBad   = "Ungültige Anmeldedaten"
	msgAuthWait  = "Zu viele Fehlversuche. Bitte in %d Minuten erneut versuchen."
	msgAuthWait1 = "Zu viele Fehlversuche. Bitte in einer Minute erneut versuchen."
	// msgAuthBusy: Warteschlange voll – das sagt nichts über das Passwort, deshalb nicht „Fehlversuche“.
	msgAuthBusy = "Gerade melden sich viele gleichzeitig an – bitte in einer Minute noch einmal."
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

// Längste Eingaben in Zeichen (ohne Leerzeichen am Rand), wie die Spalten: Anmeldename höchstens so
// lang wie users.email (VARCHAR(255); users.username ist VARCHAR(50)), Kartennummer wie
// user_cards/Karten-ID (höchstens 100 Zeichen). Was länger ist, kann zu keinem Konto passen: immer ungültig, ein
// Fehlversuch des Absenders – ohne Nachschlagen.
const (
	authIdentMax = 255
	authCardMax  = 100
)

// authTooLong: mehr als max Zeichen (ohne Leerzeichen am Rand)?
func authTooLong(s string, max int) bool {
	s = strings.TrimSpace(s)
	return len(s) > max && utf8.RuneCountInString(s) > max
}

// authCountTimeout: so lange darf das Zählen eines ausgeführten Vergleichs dauern – unabhängig
// davon, ob die Anfrage inzwischen abgebrochen ist.
const authCountTimeout = 3 * time.Second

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

// authWaitText: „… in einer Minute …“ bzw. „… in N Minuten …“ in der Sprache lang.
func authWaitText(lang string, d time.Duration) string {
	if m := waitMinutes(d); m > 1 {
		return tr(lang, msgAuthWait, m)
	}
	return tr(lang, msgAuthWait1)
}

// Text: der Hinweis für die Person in ihrer Sprache.
func (a authOutcome) Text(lang string) string {
	switch a.Kind {
	case authWait:
		if a.Reason == authReasonQueue {
			return tr(lang, msgAuthBusy)
		}
		return authWaitText(lang, a.Wait)
	case authDown:
		return tr(lang, msgAuthDown)
	case authPlace:
		if a.Msg != "" {
			return tr(lang, a.Msg)
		}
		return tr(lang, msgCardPlace)
	}
	return tr(lang, msgAuthBad)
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

// authAccept entscheidet nach einem richtigen Passwort bzw. einer gültigen Karte, ob die Person an
// dieser Stelle angemeldet werden darf (Spiegel, mirror.go). false: Der Versuch gilt wie ein falscher
// – gleiche Antwort, gleiches Zählen –, reason steht im Protokoll.
type authAccept func(u *users.User) (ok bool, reason string)

// authCountCtx: Kontext für das Zählen nach einem ausgeführten Vergleich. Bricht die Anfrage danach
// ab, zählt der Versuch trotzdem (höchstens authCountTimeout lang).
func authCountCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), authCountTimeout)
}

// checkPassword prüft Anmeldename (E-Mail oder Benutzername) und Passwort. method steht im
// Protokoll (z. B. "passwort", "wartung", "override", "terminal-password", "api"). Jeder
// abgelehnte Ausgang schreibt genau einen Protokolleintrag; den erfolgreichen schreibt der Weg
// selbst, weil er danach noch Regeln hat (Spiegel, Passwortwechsel). Passwörter stehen nie im Protokoll.
func (h *Handler) checkPassword(r *http.Request, identifier, password, method string) authOutcome {
	return h.checkPasswordAt(r, identifier, password, method, nil)
}

// checkPasswordAt wie checkPassword; accept (nil = alle) prüft nach einem richtigen Passwort, ob die
// Person hier angemeldet werden darf.
func (h *Handler) checkPasswordAt(r *http.Request, identifier, password, method string, accept authAccept) authOutcome {
	out := h.verifyPassword(r, identifier, password, method, func(ctx context.Context) *users.User {
		u, err := h.authLookup(ctx, identifier)
		if err != nil {
			if !isNoRows(err) {
				componentLog("auth").Error().Err(err).Str("verfahren", method).Msg("anmeldung: konto nachschlagen")
			}
			return nil // unbekannt und Fehler gelten gleich: die Antwort verrät nichts
		}
		return u
	}, accept)
	return h.limitOutcome(r, out)
}

// limitOutcome: eine neue Anmeldung mit Kennwort oder Karte hat noch keinen zweiten Faktor.
func (h *Handler) limitOutcome(r *http.Request, out authOutcome) authOutcome {
	if out.OK && out.User != nil {
		tfaLimit(r.Context(), out.User.ID)
		out.User = h.limitUser(r.Context(), out.User)
	}
	return out
}

// checkCurrentPassword prüft das aktuelle Passwort der angemeldeten Person (Mein Konto). Ein Konto
// ohne Passwort hat nichts zu prüfen und setzt ein erstes – aber nur aus einer frischen Sitzung mit Kennwort
// oder SSO (sso_reauth.go), nie aus Karte, Kurzsitzung, Terminal oder gemerktem Gerät.
func (h *Handler) checkCurrentPassword(r *http.Request, u *users.User, current string) authOutcome {
	if u != nil && u.PasswordHash == "" {
		if !h.freshLogin(r, u) {
			authLog(r, false, "passwort-aendern", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "erstes kennwort nur aus frischer sitzung")
			return authOutcome{Origin: h.requestOrigin(r), Kind: authPlace, Msg: msgFreshLogin, Reason: "keine frische sitzung"}
		}
		return authOutcome{User: u, Origin: h.requestOrigin(r), OK: true}
	}
	if u == nil {
		return authOutcome{Origin: h.requestOrigin(r), Kind: authBad, Msg: msgAuthBad}
	}
	return h.verifyPassword(r, "", current, "passwort-aendern", func(context.Context) *users.User { return u }, nil)
}

// checkPersonPassword prüft das Passwort einer schon bekannten Person (Entsperren des Bildschirmschoners) mit
// derselben Bremse wie die Anmeldung: Konto-Schlüssel der Person (accountKey mit ihrer Kennung, je Zone) und die
// Absender. Fehlversuche hier und auf der Anmeldeseite zählen also zusammen. Anders als checkCurrentPassword gilt
// ein Konto ohne Passwort als falsch: VerifyPassword vergleicht dann mit dem Platzhalter – gleiche Dauer, ein
// Fehlversuch zählt, dieselbe Antwort. accept wie bei checkPasswordAt (Spiegel).
func (h *Handler) checkPersonPassword(r *http.Request, u *users.User, password, method string, accept authAccept) authOutcome {
	if u == nil {
		return authReject(r, authOutcome{Origin: h.requestOrigin(r)}, method, "", authBad, "benutzer nicht gefunden", 0, nil)
	}
	return h.verifyPassword(r, "", password, method, func(context.Context) *users.User { return u }, accept)
}

// authLogLogin: der Anmeldename fürs Protokoll – höchstens authIdentMax Zeichen; „…“ nur, wenn
// wirklich gekürzt wurde.
func authLogLogin(s string) string {
	if len(s) <= authIdentMax || utf8.RuneCountInString(s) <= authIdentMax {
		return s
	}
	return string([]rune(s)[:authIdentMax]) + "…"
}

// authReject füllt ein abgelehntes Ergebnis und schreibt genau einen Protokolleintrag (ohne Passwort
// und ohne Kartennummer – identifier ist bei Karten schon maskiert).
func authReject(r *http.Request, out authOutcome, method, identifier, kind, reason string, wait time.Duration, u *users.User) authOutcome {
	out.OK, out.Kind, out.Reason, out.Wait, out.User = false, kind, reason, wait, nil
	switch kind {
	case authWait:
		out.Msg = authWaitText(defaultLang, wait)
		if reason == authReasonQueue {
			out.Msg = msgAuthBusy
		}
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
	authLog(r, false, method, authLogLogin(identifier), uid, name, reason)
	return out
}

func (h *Handler) verifyPassword(r *http.Request, identifier, password, method string, resolve func(context.Context) *users.User, accept authAccept) authOutcome {
	ctx := r.Context()
	o := h.requestOrigin(r)
	out := authOutcome{Origin: o}
	store := h.authThrottle()
	skeys := senderKeys(o)
	skey := skeys[0]

	reject := func(kind, reason string, wait time.Duration, u *users.User) authOutcome {
		return authReject(r, out, method, identifier, kind, reason, wait, u)
	}

	// 0. Je Absender und je Konto nacheinander (immer erst /64, dann Adresse, dann Konto): Sonst kämen
	// viele gleichzeitige Anfragen alle an der Bremse vorbei, bevor der erste Fehlversuch gezählt ist.
	// Zu viele Wartende oder eine abgebrochene Anfrage: ohne Vergleich und ohne Zählen abweisen.
	relS, ok := h.authSenderLock(ctx, o, skey)
	if !ok {
		return reject(authWait, authReasonQueue, time.Minute, nil)
	}
	defer relS()
	now := h.authNow() // für die Absender-Prüfung; nach dem Warten auf die Konto-Sperre neu gelesen

	// 1. Absender gesperrt (Adresse oder ihr /64)? Dann weder nachschlagen noch vergleichen noch zählen.
	if res, stop := h.authSenderBlocked(ctx, store, skeys, now, reject); stop {
		return res
	}

	// 1b. Zu langer Anmeldename: immer ungültig, ohne Nachschlagen und Vergleich – ein Fehlversuch des
	// Absenders (ein Konto gibt es dazu nicht).
	if authTooLong(identifier, authIdentMax) {
		return h.authFailSender(r, store, skeys, now, func(wait time.Duration) authOutcome {
			res := reject(authBad, "anmeldename zu lang", 0, nil)
			res.Wait = wait
			return res
		}, reject)
	}

	// 2. Konto nachschlagen
	u := resolve(ctx)
	uid := ""
	if u != nil {
		uid = u.ID
	}
	akey := accountKey(o.Zone(), uid, identifier)

	// 2b. Platz in der Bremse vorhalten (Spiegelspeicher), damit das Zählen danach nie an fehlendem
	// Platz scheitert – sonst verriete die Antwort bei vollem Speicher, ob das Passwort stimmt. Ein
	// echtes Konto hat immer Platz: Es wird verglichen, ein Fehlversuch zählt immer am Konto. Ein
	// unbekannter Name braucht Platz für seinen Schlüssel; ohne Platz abweisen, ohne Vergleich. Absender
	// zählen nur, soweit Platz ist – eine laufende Absendersperre gilt trotzdem (Schritt 1).
	var must []string
	if u == nil {
		must = []string{akey}
	}
	held, release, err := throttleHold(ctx, store, now, must, skeys)
	if errors.Is(err, errThrottleFull) {
		return reject(authWait, authReasonQueue, time.Minute, nil)
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht schreibbar")
		return reject(authDown, "bremse nicht schreibbar", 0, nil)
	}
	defer func() { release(h.authNow()) }()

	// 3. Konto gesperrt? (innen und außen getrennt; bekannte und unbekannte gleich)
	relA, ok := h.authLock.acquire(ctx, akey)
	if !ok {
		return reject(authWait, authReasonQueue, time.Minute, u)
	}
	defer relA()
	now = h.authNow() // Das Warten auf die Konto-Sperre kann dauern: die Zeit dahinter gilt für Prüfung und Zählen.
	until, err := store.Blocked(ctx, akey, now)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht lesbar")
		return reject(authDown, "bremse nicht lesbar", 0, u)
	}
	if until.After(now) {
		return reject(authWait, "konto gesperrt", until.Sub(now), u)
	}
	// Während des Wartens am Konto kann der Absender oder sein /64 gesperrt worden sein: unmittelbar
	// vor dem Vergleich noch einmal prüfen.
	if res, stop := h.authSenderBlocked(ctx, store, skeys, now, reject); stop {
		return res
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
	// Darf die Person hier angemeldet werden (Spiegel)? Für jedes gefundene Konto vor dem Vergleich
	// und unabhängig von dessen Ergebnis – sonst verriete die Laufzeit, ob das Passwort stimmt.
	allowed, denied := true, ""
	if accept != nil && u != nil {
		allowed, denied = accept(u)
	}
	// Zeitarbeitskraft: Kennwort nur bei Anmeldeart Kennwort/beides, nie nach dem Einsatzende. Gilt für jeden
	// Weg, der ein Kennwort prüft; der Vergleich läuft trotzdem, damit die Laufzeit nichts verrät.
	if allowed && u != nil {
		if ok, why := externalAllows(u, false); !ok {
			allowed, denied = false, why
		}
	}
	// „Nur SSO“ (sso_only.go): Wie der Spiegel gilt das Kennwort einer Person ohne Ausnahme als falsch – vor dem
	// Vergleich und unabhängig von dessen Ergebnis, damit die Laufzeit nichts verrät.
	if allowed && u != nil && h.ssoPasswordDenied(ctx, u, method) {
		allowed, denied = false, "nur sso"
	}
	match := verify(hash, password)
	// Ab hier ist verglichen: Zählen und Zurücksetzen hängen nicht mehr an der Anfrage; ihre Frist
	// beginnt erst jetzt.
	cctx, cancel := authCountCtx(ctx)
	defer cancel()
	reason := "falsches passwort"
	if u == nil {
		reason = "benutzer nicht gefunden"
	}
	if match && allowed {
		if err := store.Reset(cctx, akey); err != nil {
			// Das Passwort stimmt; ein nicht gelöschter Zähler ist kein Grund, die Anmeldung zu verweigern.
			componentLog("auth").Warn().Err(err).Msg("bremse: zähler nicht zurückgesetzt")
		}
		h.rehashPassword(cctx, u, password)
		out.OK, out.User = true, u
		return out
	}
	if match {
		reason = denied
	}

	// 5. falsch (oder hier nicht zugelassen): Konto und die vorgehaltenen Absender zählen – alle zusammen
	acc, snd, err := store.FailBoth(cctx, akey, held, now)
	if errors.Is(err, errThrottleFull) {
		return reject(authWait, authReasonQueue, time.Minute, u)
	}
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

// authNetSlotKey: Schlüssel der Prüfplätze je /64 (nur öffentliche IPv6 von außen), sonst "".
func authNetSlotKey(o requestOrigin) string { return senderNetKey(o) }

// authSenderLock nimmt die Plätze des Absenders in fester Reihenfolge: erst einen der authNetSlots
// Plätze seines /64 (falls es eines gibt), dann die Sperre der Adresse. Danach folgt die Konto-Sperre.
// So prüfen viele Adressen eines /64 nie mehr als authNetSlots Passwörter zugleich.
func (h *Handler) authSenderLock(ctx context.Context, o requestOrigin, skey string) (func(), bool) {
	relN := func() {}
	if nk := authNetSlotKey(o); nk != "" {
		rel, ok := h.authLock.acquireN(ctx, nk, authNetSlots, authNetQueueMax)
		if !ok {
			return nil, false
		}
		relN = rel
	}
	relS, ok := h.authLock.acquire(ctx, skey)
	if !ok {
		relN()
		return nil, false
	}
	return func() { relS(); relN() }, true
}

// authSenderBlocked: Ist einer der Absender-Schlüssel gesperrt (Adresse oder ihr /64)? stop: Die
// Anfrage ist mit res beantwortet.
func (h *Handler) authSenderBlocked(ctx context.Context, store throttleStore, skeys []string, now time.Time,
	reject func(kind, reason string, wait time.Duration, u *users.User) authOutcome) (res authOutcome, stop bool) {
	var until time.Time
	reason := ""
	for _, k := range skeys {
		t, err := store.Blocked(ctx, k, now)
		if err != nil {
			componentLog("auth").Error().Err(err).Msg("bremse nicht lesbar")
			return reject(authDown, "bremse nicht lesbar", 0, nil), true
		}
		if t.After(until) {
			until, reason = t, "absender gesperrt"
			if strings.HasPrefix(k, senderNetPrefix) {
				reason = "absender-netz gesperrt"
			}
		}
	}
	if until.After(now) {
		return reject(authWait, reason, until.Sub(now), nil), true
	}
	return authOutcome{}, false
}

// authFailSender zählt einen Fehlversuch nur am Absender (Karte, zu lange Eingabe) und liefert das
// Ergebnis von bad mit der Wartezeit für Retry-After; kann nicht gezählt werden, „gestört“.
func (h *Handler) authFailSender(r *http.Request, store throttleStore, skeys []string, now time.Time,
	bad func(wait time.Duration) authOutcome, reject func(kind, reason string, wait time.Duration, u *users.User) authOutcome) authOutcome {
	cctx, cancel := authCountCtx(r.Context())
	defer cancel()
	_, snd, err := store.FailBoth(cctx, "", skeys, now)
	if errors.Is(err, errThrottleFull) {
		return reject(authWait, authReasonQueue, time.Minute, nil)
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht schreibbar")
		return reject(authDown, "bremse nicht schreibbar", 0, nil)
	}
	var wait time.Duration
	if snd.BlockedUntil.After(now) {
		wait = snd.BlockedUntil.Sub(now)
	}
	return bad(wait)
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
	return h.checkCardAt(r, uid, method, nil)
}

// checkCardAt wie checkCard; accept (nil = alle) prüft nach einer gültigen Karte, ob die Person hier
// angemeldet werden darf – sonst gilt die Karte wie eine unbekannte.
func (h *Handler) checkCardAt(r *http.Request, uid, method string, accept authAccept) authOutcome {
	ctx := r.Context()
	o := h.requestOrigin(r)
	out := authOutcome{Origin: o}
	login := "Karte " + maskUID(uid)
	reject := func(kind, reason string, wait time.Duration, _ *users.User) authOutcome {
		res := authReject(r, out, method, login, kind, reason, wait, nil)
		if kind == authBad {
			res.Msg = msgCardUnknown
		}
		return res
	}
	unknown := func(reason string) func(time.Duration) authOutcome {
		return func(wait time.Duration) authOutcome {
			res := reject(authBad, reason, 0, nil)
			res.Wait = wait // für Retry-After; erst der nächste Versuch wird gebremst
			return res
		}
	}

	// 1. Ort: Von hier ist eine Karte nicht erlaubt – ohne Nachschlagen, ohne Zählen.
	if ok, why := cardPlaceRule(h.authNets(ctx), o, h.pairedTerminal(r)); !ok {
		res := reject(authPlace, "karte: ort nicht erlaubt", 0, nil)
		res.Msg = why
		return res
	}

	// 2. Absender gesperrt? (nacheinander je Absender, derselbe Schlüssel wie bei Passwörtern)
	store := h.authThrottle()
	skeys := senderKeys(o)
	rel, ok := h.authSenderLock(ctx, o, skeys[0])
	if !ok {
		return reject(authWait, authReasonQueue, time.Minute, nil)
	}
	defer rel()
	now := h.authNow()
	if res, stop := h.authSenderBlocked(ctx, store, skeys, now, reject); stop {
		return res
	}

	// 2b. Zu lange Kartennummer: ungültig, ohne Nachschlagen – ein Fehlversuch des Absenders.
	if authTooLong(uid, authCardMax) {
		return h.authFailSender(r, store, skeys, now, unknown("kartennummer zu lang"), reject)
	}

	// 2c. Platz für den Absender vorhalten (Spiegelspeicher), bevor nachgeschlagen wird: Bei Karten ist
	// die Absenderbremse die einzige (es gibt kein Konto). Hat die Adresse noch keinen Eintrag und ist
	// kein Platz für ihn, wird die Karte ohne Nachschlagen abgewiesen (Text der Warteschlange) – sonst
	// ließen sich Kartennummern von neuen Adressen ungezählt raten, und eine gültige unterschiede sich
	// von einer unbekannten. Bekannte Adressen haben ihren Eintrag und werden weiter gezählt.
	_, release, err := throttleHold(ctx, store, now, skeys, nil)
	if errors.Is(err, errThrottleFull) {
		return reject(authWait, authReasonQueue, time.Minute, nil)
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("bremse nicht schreibbar")
		return reject(authDown, "bremse nicht schreibbar", 0, nil)
	}
	defer func() { release(h.authNow()) }()

	// 3. Nachschlagen. Eine unbekannte Karte zählt am vorgehaltenen Absender (authFailSender).
	u, err := h.cardLookup(ctx, uid)
	if err != nil && !isNoRows(err) {
		componentLog("auth").Error().Err(err).Str("verfahren", method).Msg("karte nachschlagen")
		return reject(authDown, "karte nachschlagen", 0, nil)
	}
	if err != nil {
		u = nil
	}
	// Spiegel: Für jede gefundene Karte die Rechte abfragen, auch wenn sie danach nicht gilt (inaktiv,
	// Systembenutzer) – die Laufzeit hängt dann nicht davon ab, ob die Karte gilt.
	allowed, denied := true, ""
	if accept != nil && u != nil {
		allowed, denied = accept(u)
	}
	if u == nil || !u.Active || u.IsSystemUser {
		return h.authFailSender(r, store, skeys, now, unknown("karte unbekannt oder nicht zulässig"), reject)
	}
	// Zeitarbeitskraft: Karte nur bei Anmeldeart Karte/beides und nur bis zum Einsatzende – wie eine unbekannte Karte.
	if ok, why := externalAllows(u, true); !ok {
		return h.authFailSender(r, store, skeys, now, unknown(why), reject)
	}
	if !allowed {
		return h.authFailSender(r, store, skeys, now, unknown(denied), reject)
	}
	// Letzte Anmeldung mit der Karte festhalten (Seite „Karten“; nur Hash, nie die Nummer). Nicht am Spiegel
	// (nur lesende Datenbank) und nie mit einer Testprüfung der Karte.
	if h.cardLookupFn == nil && h.db != nil && h.users != nil && !h.Mirror().On {
		h.users.TouchCard(context.WithoutCancel(ctx), uid)
	}
	out.OK, out.User = true, u
	return h.limitOutcome(r, out)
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
	componentLog("auth").Warn().Str("verfahren", method).Str("konto", authLogLogin(konto)).Str("zone", o.Zone()).
		Str("absender", skey).Msg("anmeldung gebremst")
	notify := h.authNoticeFn // nur Tests
	if notify == nil {
		if h.db == nil || h.Mirror().On {
			return
		}
		notify = func(c context.Context, body string) { h.notifyAdmins(c, body) }
	}
	body := "Viele falsche Passwörter für " + name + " von " + zone + " – Anmeldung vorübergehend gebremst."
	if u == nil {
		// Unbekannte Namen lassen sich beliebig erfinden: höchstens ein Sammelhinweis je Stunde
		// (je Server), alle weiteren stehen nur im Protokoll.
		if !h.unknownNoticeDue(h.authNow()) {
			return
		}
		body = "Viele falsche Passwörter für unbekannte Anmeldenamen (zuletzt „" + name + "“) von " + zone +
			" – Anmeldung vorübergehend gebremst. Weitere Hinweise zu unbekannten Namen frühestens in einer Stunde; alle stehen im Server-Protokoll."
	}
	defer func() {
		if rec := recover(); rec != nil {
			componentLog("auth").Error().Interface("panic", rec).Msg("anmeldung gebremst: hinweis nicht zugestellt")
		}
	}()
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	notify(nctx, body)
}

// unknownNoticeDue: darf jetzt ein Sammelhinweis zu unbekannten Anmeldenamen gehen? Höchstens einer
// je throttleNotifyEvery.
func (h *Handler) unknownNoticeDue(now time.Time) bool {
	h.authUnknownNotice.mu.Lock()
	defer h.authUnknownNotice.mu.Unlock()
	if !h.authUnknownNotice.at.IsZero() && now.Sub(h.authUnknownNotice.at) < throttleNotifyEvery {
		return false
	}
	h.authUnknownNotice.at = now
	return true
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

// Laufzeit der Anmeldung eines Systembenutzers im Haus (Sicherheitspaket 5b): bisher zehn Jahre, jetzt
// standardmäßig ein Jahr, einstellbar mit app_settings „auth.system_session_days“ (1 bis 3650 Tage).
// Bestehende Anmeldungen laufen mit ihrem alten Ablauf weiter, bis sie beendet werden
// (Konto → „Alle Anmeldungen beenden“, users.tokens_valid_after).
const (
	systemSessionDaysKey     = "auth.system_session_days"
	systemSessionDaysDefault = 365
	systemSessionDaysMax     = 3650
)

// systemSessionTTL liest die Laufzeit der Anmeldung von Systembenutzern aus den Einstellungen.
func (h *Handler) systemSessionTTL() time.Duration {
	days := systemSessionDaysDefault
	if h.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var raw string
		if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, systemSessionDaysKey).Scan(&raw); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 1 {
				days = n
			}
		}
	}
	if days > systemSessionDaysMax {
		days = systemSessionDaysMax
	}
	return time.Duration(days) * 24 * time.Hour
}

// sessionTTL: Laufzeit des Tokens. Systembenutzer (Terminals, Wandbildschirme) bleiben im Haus lange
// angemeldet (systemSessionTTL); von außerhalb bekommen sie die normale Laufzeit.
func (h *Handler) sessionTTL(u *users.User, o requestOrigin) time.Duration {
	if u != nil && u.IsSystemUser && o.Zone() != "aussen" {
		return h.systemSessionTTL()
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
	// Am Spiegel, der nur Administratoren zulässt: richtiges Passwort eines anderen wie ein falsches
	// (gleiche Antwort 401, gleiches Zählen) – wie auf der Anmeldeseite (mirror.go).
	out := h.checkPasswordAt(r, identifier, password, "api", h.mirrorLoginAccept(r))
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
	// Ein Kennwort allein reicht bei Konten mit zweitem Faktor nie.
	switch has, err := h.totpActive(r.Context(), out.User.ID); {
	case err != nil:
		componentLog("auth").Error().Err(err).Msg("anmeldung: zweiten faktor prüfen")
		return "", nil, http.StatusServiceUnavailable, msgAuthDown
	case has:
		return "", nil, http.StatusUnauthorized, "dieses konto nutzt zwei-faktor: anmeldung nur in der oberfläche"
	}
	token, err := h.issueSession(out.User, "pwd", out.Origin)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("anmeldung: token ausstellen")
		return "", nil, http.StatusServiceUnavailable, msgAuthDown
	}
	return token, out.User, 0, ""
}

// apiLoginLog schreibt den Ausgang einer Anmeldung über die Schnittstelle ins Anmeldeprotokoll, nachdem
// users.Handler.Login den Passwortstatus geprüft hat (users.Handler.LoginLog).
func (h *Handler) apiLoginLog(r *http.Request, ok bool, login string, u *users.User, reason string) {
	uid, name := "", ""
	if u != nil {
		uid, name = u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName)
	}
	authLog(r, ok, "api", authLogLogin(login), uid, name, reason)
}
