package web

// Anmelden mit Passkey: allein (ohne Namen und Kennwort) oder statt des Codes im zweiten Schritt. Das Gerät prüft die
// Person selbst (Gesicht, Finger, PIN) – die Sitzung bekommt dieselben Merkmale wie nach Kennwort und Code.
//
// Jeder Fehlschlag hat denselben Text; den Grund nennt nur das Anmeldeprotokoll.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

const (
	passkeyCookie   = "pdh_passkey" // bindet die Herausforderung an diesen Browser
	passkeyKnown    = "pdh_pk"      // auf diesem Gerät ging schon ein Passkey (nur Bedienung, kein Nachweis)
	msgPasskeyBad   = "Der Passkey wurde nicht angenommen. Bitte melde dich mit Kennwort und Code an."
	msgPasskeyStale = "Die Anfrage ist abgelaufen. Bitte versuche es noch einmal."
)

// passkeyLoginExtras: Knopf nur, wenn unter dieser Adresse jemand einen Passkey hat – sonst bleibt die Seite, wie sie war.
func (h *Handler) passkeyLoginExtras(r *http.Request, d LoginData) LoginData {
	if h.db == nil {
		return d
	}
	if rp, ok := h.passkeyRPFor(r); ok {
		d.Passkey = h.passkeyExists(r.Context(), "", rp.ID)
	} else {
		d.PasskeyElsewhere = h.passkeyExists(r.Context(), "", "")
	}
	return d
}

// passkeyRemember merkt am Gerät, dass hier ein Passkey geht. Der Server setzt das Cookie: Safari löscht von Skripten
// gesetzte nach sieben Tagen.
func passkeyRemember(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: passkeyKnown, Value: "1", Path: "/", MaxAge: 365 * 24 * 3600,
		Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
}

// passkeyDue: Anmeldung fällig in der installierten Website auf einem Gerät mit Passkey – dann öffnet statt des
// Leitstands die Anmeldeseite, und die fragt gleich nach dem Passkey. Gibt es unter der Adresse keinen mehr, bleibt es
// beim Leitstand. Nur ganze Seiten, keine Abfragen im Hintergrund.
func (h *Handler) passkeyDue(r *http.Request) bool {
	for _, name := range []string{pwaCookie, passkeyKnown} {
		if c, err := r.Cookie(name); err != nil || c.Value != "1" {
			return false
		}
	}
	if r.Method != http.MethodGet || r.URL.Path == "/logout" || r.Header.Get("Sec-Fetch-Dest") != "document" {
		return false
	}
	rp, ok := h.passkeyRPFor(r)
	return ok && h.passkeyExists(r.Context(), "", rp.ID)
}

func passkeyBind(v string) string { return hex.EncodeToString(passkeyHash("browser/" + v)) }

// LoginPasskeyStart: POST /login/passkey/start – Frage an das Gerät. Ohne Namen, also für jeden gleich.
func (h *Handler) LoginPasskeyStart(w http.ResponseWriter, r *http.Request) {
	tfaNoStore(w)
	rp, ok := h.passkeyRPFor(r)
	if !ok || h.db == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var state string
	wa, err := rp.webauthn()
	var ask *protocol.CredentialAssertion
	if err == nil {
		var sess *webauthn.SessionData
		if ask, sess, err = wa.BeginDiscoverableLogin(); err == nil {
			nonce := ""
			if c, cerr := r.Cookie(passkeyCookie); cerr == nil && len(c.Value) == 43 { // mehrere offene Reiter teilen ihn
				nonce = c.Value
			} else {
				nonce = ssoRandom(32)
				http.SetCookie(w, &http.Cookie{Name: passkeyCookie, Value: nonce, Path: "/login", HttpOnly: true,
					Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode})
			}
			state, err = h.passkeySeal(passkeyState{Use: passkeyUseLogin, Challenge: sess.Challenge, RP: rp.ID, Bind: passkeyBind(nonce)})
		}
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("passkey: frage")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"publicKey": ask.Response, "stand": state})
}

// LoginPasskeyPost: POST /login/passkey – Antwort des Geräts; erst danach entsteht die Sitzung.
func (h *Handler) LoginPasskeyPost(w http.ResponseWriter, r *http.Request) {
	tfaNoStore(w)
	r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyMax)
	_ = r.ParseForm()
	p := &pendingLogin{Next: loginNext(r.PostFormValue("next"))}
	second := r.PostFormValue("schritt") == "2"
	if second { // statt des Codes: nur die Person, deren Kennwort gerade stimmte
		if p = h.secondStepUser(r); p == nil || p.Enrol != "" {
			h.render(w, "login", h.loginDataFor(r, msgLoginExpired))
			return
		}
	}
	c := h.passkeyCheck(r, p.User)
	if c.err != nil {
		componentLog("auth").Error().Err(c.err).Msg("passkey: prüfen")
		h.render(w, "login", h.loginDataFor(r, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
		return
	}
	if !c.res.OK {
		login, id, name := "", "", ""
		if c.user != nil {
			login, id, name = c.user.Username, c.user.ID, strings.TrimSpace(c.user.FirstName+" "+c.user.LastName)
		}
		authLog(r, false, "passkey", login, id, name, firstNonEmpty(c.why, "gebremst"))
		lang := h.requestLang(r)
		msg := tr(lang, msgPasskeyBad)
		switch {
		case c.res.Wait > 0:
			msg = authWaitText(lang, c.res.Wait)
		case c.stale:
			msg = tr(lang, msgPasskeyStale)
		}
		if second {
			d, _ := h.twoFAData(r, p, msg) // ohne Pflicht-Einrichten kein Fehler
			if d.QRLogin && c.res.Wait <= 0 && !c.stale {
				d.Error = tr(lang, msgPasskeyBadQR)
			}
			h.render(w, "login", d)
			return
		}
		d := h.loginDataFor(r, "")
		d.Error = msg
		if p.Next != "/" {
			d.Next = p.Next
		}
		h.render(w, "login", d)
		return
	}
	p.User = c.user
	tfaFull(r.Context(), c.user.ID)
	passkeyRemember(w, r)
	h.loginWithFactor(w, r, p, "passkey", "", nil)
}

// passkeyVerdict: Ergebnis der Prüfung. why nur fürs Protokoll.
type passkeyVerdict struct {
	user  *users.User
	res   totpResult
	stale bool
	why   string
	err   error
}

// passkeyCheck prüft die Antwort des Geräts hinter der Bremse je Absender. want: nur diese Person (zweiter Schritt).
func (h *Handler) passkeyCheck(r *http.Request, want *users.User) (v passkeyVerdict) {
	v.res, v.err = h.factorBrake(r, func(ctx context.Context) (totpResult, error) {
		skip := totpResult{Unchecked: true} // nichts verglichen: kein Fehlversuch
		rp, ok := h.passkeyRPFor(r)
		if !ok || h.db == nil {
			v.why = "unter dieser adresse nicht möglich"
			return skip, nil
		}
		bind := ""
		if c, err := r.Cookie(passkeyCookie); err == nil && c.Value != "" {
			bind = passkeyBind(c.Value)
		}
		challenge, err := h.passkeyOpen(r.PostFormValue("stand"), passkeyState{Use: passkeyUseLogin, RP: rp.ID, Bind: bind})
		if err != nil {
			v.stale, v.why = true, "herausforderung abgelaufen oder fremd"
			return skip, nil
		}
		if err := h.passkeyConsume(ctx, challenge); errors.Is(err, errPasskeyStale) {
			v.stale, v.why = true, "herausforderung schon benutzt"
			return totpResult{}, nil
		} else if err != nil {
			return skip, err
		}
		ans, err := protocol.ParseCredentialRequestResponseBytes([]byte(r.PostFormValue("antwort")))
		if err != nil {
			v.why = "antwort unlesbar"
			return totpResult{}, nil
		}
		uid, err := uuid.FromBytes(ans.Response.UserHandle)
		if err != nil || (want != nil && uid.String() != want.ID) {
			v.why = "passkey einer anderen person"
			return totpResult{}, nil
		}
		// Konto und Regeln vor der Transaktion lesen, auswerten erst nach der Unterschrift
		u, err := h.loadAccount(ctx, uid.String())
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return skip, err // Störung der Datenbank: kein Fehlversuch
		}
		if err != nil || u == nil {
			v.why = "konto unbekannt"
			return totpResult{}, nil
		}
		v.user = u
		denied := ""
		if ok, why := externalAllows(u, false); !u.Active || u.IsSystemUser {
			denied = "konto inaktiv oder systembenutzer"
		} else if !ok {
			denied = why
		} else if want == nil && h.ssoPasswordDenied(ctx, u, "passwort") {
			denied = "nur sso" // wie das Kennwort: nur für die Ausnahmen
		}
		ok, err = h.passkeyVerify(ctx, rp, challenge, ans, u, denied, &v)
		return totpResult{OK: ok, Unchecked: denied != "" && v.why == denied}, err
	})
	return v
}

// passkeyVerify: Unterschrift, Herkunft und Zähler prüfen; ist das Konto gesperrt (denied), ändert sich nichts.
func (h *Handler) passkeyVerify(ctx context.Context, rp passkeyRP, challenge string, ans *protocol.ParsedCredentialAssertionData,
	u *users.User, denied string, v *passkeyVerdict) (bool, error) {
	wa, err := rp.webauthn()
	if err != nil {
		return false, err
	}
	pu, err := newPasskeyUser(u)
	if err != nil {
		return false, err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	lock := " FOR UPDATE OF k"
	if h.Mirror().On {
		lock = ""
	}
	var id, name string
	var count int64
	cred := webauthn.Credential{ID: ans.RawID}
	err = tx.QueryRow(ctx, `SELECT k.id::text, k.name, k.public_key, k.sign_count, k.backup_eligible
		FROM user_passkeys k JOIN user_totp t ON t.user_id = k.user_id AND t.confirmed_at IS NOT NULL
		WHERE k.credential_id = $1 AND k.rp_id = $2 AND k.user_id = $3::uuid`+lock, ans.RawID, rp.ID, u.ID).
		Scan(&id, &name, &cred.PublicKey, &count, &cred.Flags.BackupEligible)
	if errors.Is(err, pgx.ErrNoRows) {
		v.why = "passkey unbekannt"
		return false, nil
	}
	if err != nil {
		return false, err
	}
	cred.Authenticator.SignCount = uint32(count)
	pu.creds = []webauthn.Credential{cred}
	_, got, err := wa.ValidatePasskeyLogin(func(_, _ []byte) (webauthn.User, error) { return pu, nil },
		webauthn.SessionData{Challenge: challenge, RelyingPartyID: rp.ID, UserVerification: protocol.VerificationRequired}, ans)
	if err != nil {
		v.why = "unterschrift, herkunft oder prüfung am gerät falsch"
		return false, nil
	}
	if denied != "" {
		v.why = denied
		return false, nil
	}
	if got.Authenticator.CloneWarning { // Apple und synchronisierte Passkeys liefern immer 0 und lösen das nie aus
		v.why = "zähler läuft nicht vorwärts, passkey vielleicht kopiert"
		if !h.Mirror().On {
			h.ssoNotifyPerson(ctx, u.ID, passkeyNoticeClone(name))
		}
		return false, nil
	}
	if h.Mirror().On {
		return true, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE user_passkeys SET sign_count = $2, last_used_at = now() WHERE id = $1::uuid`,
		id, int64(got.Authenticator.SignCount)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
