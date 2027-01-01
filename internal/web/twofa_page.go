package web

// Seite „Zwei-Faktor-Anmeldung“ (/zwei-faktor): den eigenen zweiten Faktor einrichten, abschalten, neue
// Ersatzcodes; für die Verwaltung der Schalter und das Zurücksetzen; dazu das Widget „Konten ohne 2FA“.

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/totp"
	"pdh/internal/core/users"
)

const (
	permTwoFactorSwitch = "system.security" // Schalter
	permTwoFactorReset  = "system.manage_users"
	totpAdminLock       = 7364610021 // wie der Wächter in Migration 536
	// ssoFresh: so lange nach einer SSO-Anmeldung ersetzt sie die Kennwortfrage beim Einrichten.
	ssoFresh = 10 * time.Minute
)

var errLastTOTPAdmin = errors.New("Du bist der einzige Administrator mit Zwei-Faktor. Solange die Regel eingeschaltet ist, bleibt er an.")

type twoFactorAccount struct {
	ID, Name, Login, Role string
	Active2FA, System     bool
	Lose, CanReset        bool
}

type TwoFactorData struct {
	BaseData
	Active, CanEnrol, NeedPassword, SwitchOn bool
	ShowSwitch, MaySwitch, ShowAccounts      bool
	AdminOnly                                bool
	CodesLeft, Without, Losing               int
	QR                                       template.URL
	Secret, Proof, Msg, Err                  string
	Codes                                    []string
	Accounts                                 []twoFactorAccount
	passkeyPageData
	qrPageData
}

var twoFactorMsgs = map[string]string{
	"aus":      "Zwei-Faktor ist für dein Konto abgeschaltet.",
	"an":       "Die Regel ist eingeschaltet.",
	"ab":       "Die Regel ist ausgeschaltet.",
	"reset":    "Zwei-Faktor wurde zurückgesetzt. Die Person ist überall abgemeldet.",
	"kennwort": "Das Kennwort stimmt nicht.",
	"code":     "Der Code stimmt nicht.",
	"recht":    "Dafür fehlt dir das Recht.",
	"selbst":   "Dafür musst du selbst mit Zwei-Faktor angemeldet sein.",
	"letzter":  "Du bist der einzige Administrator mit Zwei-Faktor. Solange die Regel eingeschaltet ist, bleibt er an.",
	"sitzung":  "In dieser Anmeldung geht das nicht. Bitte melde dich normal mit deinem Konto an.",
	"neu":      "Der gezeigte Schlüssel gilt nicht mehr. Bitte neu beginnen.",
	"nachweis": "Dafür brauchst du dein Kennwort oder einen Code aus der App.",
	"admin":    "Einschalten dürfen nur Administratoren.",
	"fehler":   "Das hat nicht geklappt. Bitte erneut versuchen.",
	// Passkeys (passkey_page.go)
	"pk-an":      "Der Passkey ist eingerichtet.",
	"pk-weg":     "Der Passkey ist entfernt. Alle anderen Anmeldungen deines Kontos sind beendet.",
	"pk-voll":    "Mehr als 10 Passkeys gehen nicht. Bitte zuerst einen entfernen.",
	"pk-doppelt": "Dieses Gerät hat schon einen Passkey.",
	"pk-adresse": "Unter dieser Adresse gehen Passkeys nicht.",
	"pk-erst":    "Richte zuerst den Code aus der Authenticator-App ein.",
	"pk-app":     "Zum Einrichten brauchst du den Code aus der App. Dein Ersatzcode ist nicht verbraucht.",
	"pk-alt":     "Die Anfrage ist abgelaufen. Bitte versuche es noch einmal.",
	"pk-fehler":  "Das Gerät hat den Passkey nicht bestätigt. Bitte erneut versuchen.",
	// Anmeldung per QR-Code (qr_login_phone.go)
	"qr-handy": "Dieses Handy ist verknüpft. Im Benutzermenü steht jetzt „Am PC anmelden“.",
	"qr-weg":   "Das Handy bestätigt keine Anmeldungen am PC mehr.",
	"qr-an":    "Die Anmeldung per QR-Code ist eingeschaltet.",
	"qr-ab":    "Die Anmeldung per QR-Code ist ausgeschaltet.",
	"qr-seite": "Verknüpfen geht nur am Handy im installierten PDH.",
}

// twoFactorActor: die Person mit einer eigenen Anmeldung im Browser (keine Terminal-, Geräte-, Kurz- oder
// Leitstand-Sitzung, kein Systembenutzer).
func (h *Handler) twoFactorActor(r *http.Request) (*users.User, sessionTok, bool) {
	c, err := r.Cookie(sessionCookieName)
	u := getUser(r)
	if err != nil || u == nil || u.IsSystemUser || h.db == nil {
		return u, sessionTok{}, false
	}
	s := h.parseSessionToken(c.Value)
	ok := s.problem == "" && s.sub == u.ID && s.device == "" && s.tsess == "" && !s.override && !s.boardVisit
	return u, s, ok
}

// ssoJustNow: eben erst über einen SSO-Anbieter angemeldet. Der Start aus Nextcloud ist kein frischer Nachweis.
func ssoJustNow(s sessionTok) bool {
	at := s.authAt
	if at <= 0 {
		at = s.iat
	}
	return s.sso != "" && s.sso != "nextcloud" && time.Since(time.Unix(at, 0)) < ssoFresh
}

// Nachweis „Kennwort eben eingegeben“ zwischen Einrichten und Bestätigen: ohne ihn zeigt keine Antwort den
// Schlüssel (eine liegen gelassene Sitzung kommt so nie an ihn).
func (h *Handler) enrolKey() []byte { return append(h.twoFAKey(), "/enrol"...) }

func (h *Handler) enrolProof(uid, print string) string {
	t, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "fp": print, "exp": time.Now().Add(twoFATTL).Unix()}).SignedString(h.enrolKey())
	if err != nil {
		return ""
	}
	return t
}

// enrolProved: Kennung des gezeigten Schlüssels aus dem Nachweis; "" = ungültig.
func (h *Handler) enrolProved(raw, uid string) string {
	t, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return h.enrolKey(), nil
	})
	if err != nil || !t.Valid {
		return ""
	}
	c, _ := t.Claims.(jwt.MapClaims)
	if sub, _ := c["sub"].(string); sub != uid {
		return ""
	}
	fp, _ := c["fp"].(string)
	return fp
}

// twoFactorProve: vor Änderungen am eigenen Faktor das Kennwort – oder eine eben erst geschehene SSO-Anmeldung.
// Eine Karte oder eine liegen gelassene Sitzung allein genügt nie.
func (h *Handler) twoFactorProve(r *http.Request, u *users.User, s sessionTok) bool {
	if ssoJustNow(s) {
		return true
	}
	pw := r.PostFormValue("password")
	return pw != "" && h.checkCurrentPassword(r, u, pw).OK
}

// twoFactorFresh: frischer Nachweis vor Eingriffen für andere (Regel ausschalten, fremden Faktor zurücksetzen): Kennwort
// oder Code aus der App, beides im Feld „proof“.
func (h *Handler) twoFactorFresh(r *http.Request, u *users.User, s sessionTok) bool {
	if ssoJustNow(s) {
		return true
	}
	v := r.PostFormValue("proof")
	if v == "" {
		return false
	}
	if totp.Normalize(v) != "" {
		if active, err := h.totpActive(r.Context(), u.ID); err == nil && active {
			res, err := h.totpCheckAt(r, u.ID, v, "")
			return err == nil && res.OK
		}
	}
	return h.checkCurrentPassword(r, u, v).OK
}

func (h *Handler) twoFactorData(r *http.Request) (TwoFactorData, error) {
	ctx := r.Context()
	u, s, own := h.twoFactorActor(r)
	d := TwoFactorData{BaseData: h.baseData(r, "two_factor", "Zwei-Faktor-Anmeldung", "Zwei-Faktor-Anmeldung")}
	d.Msg = tr(h.requestLang(r), twoFactorMsgs[r.URL.Query().Get("msg")])
	d.Err = tr(h.requestLang(r), twoFactorMsgs[r.URL.Query().Get("err")])
	active, err := h.totpActive(ctx, u.ID)
	if err != nil {
		return d, err
	}
	d.Active, d.CanEnrol = active, own && !h.Mirror().On
	d.NeedPassword = !ssoJustNow(s)
	d.SwitchOn = h.twoFactorOn(ctx)
	if active {
		if err := h.db.QueryRow(ctx, `SELECT count(*) FROM user_totp_backup WHERE user_id = $1::uuid AND used_at IS NULL`, u.ID).Scan(&d.CodesLeft); err != nil {
			return d, err
		}
		if d.passkeyPageData, err = h.passkeyPage(r, u.ID); err != nil {
			return d, err
		}
		if own {
			if d.qrPageData, err = h.qrPage(r, u); err != nil {
				return d, err
			}
		}
	}
	if d.ShowSwitch = h.hasPermEverywhere(r, permTwoFactorSwitch); d.ShowSwitch {
		d.QROn = h.qrLoginOn(ctx)
	}
	d.MaySwitch = d.ShowSwitch && own && active && tfaIsFull(ctx, u.ID)
	d.AdminOnly = !d.SwitchOn && !h.actorIsAdmin(r) // einschalten nur Administratoren
	d.ShowAccounts = h.hasPermEverywhere(r, permTwoFactorReset)
	if !d.ShowSwitch && !d.ShowAccounts {
		return d, nil
	}
	accounts, err := h.twoFactorAccounts(ctx)
	if err != nil {
		return d, err
	}
	for i := range accounts {
		a := &accounts[i]
		if !a.Active2FA {
			d.Without++
			if a.Lose {
				d.Losing++
			}
		} else if d.ShowAccounts {
			a.CanReset = a.ID != u.ID && h.mayManageAccount(r, a.ID, a.Role)
		}
	}
	if d.ShowAccounts {
		d.Accounts = accounts
	}
	return d, nil
}

// twoFactorAccounts: aktive Konten; Lose = hätte bei eingeschalteter Regel ohne zweiten Faktor weniger Rechte.
func (h *Handler) twoFactorAccounts(ctx context.Context) ([]twoFactorAccount, error) {
	perms, err := h.rbac.ListPermissions(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT u.id::text, COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username),
		u.username, u.role::text, u.is_system_user, COALESCE(d.id::text, ''), t.user_id IS NOT NULL
		FROM users u LEFT JOIN departments d ON d.id = u.department_id AND d.active
		LEFT JOIN user_totp t ON t.user_id = u.id AND t.confirmed_at IS NOT NULL
		WHERE u.active ORDER BY 2`)
	if err != nil {
		return nil, err
	}
	var out []twoFactorAccount
	var homes []string
	for rows.Next() {
		var a twoFactorAccount
		var home string
		if err := rows.Scan(&a.ID, &a.Name, &a.Login, &a.Role, &a.System, &home, &a.Active2FA); err != nil {
			rows.Close()
			return nil, err
		}
		out, homes = append(out, a), append(homes, home)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		a := &out[i]
		if a.Active2FA {
			continue
		}
		limited := rbac.Limit(a.Role, homes[i])
		for _, p := range perms {
			all, deps := h.rbac.Scope(a.ID, a.Role, p.Key)
			lAll, lDeps := h.rbac.Scope(a.ID, limited, p.Key)
			if (all && !lAll) || (!all && len(deps) > len(lDeps)) {
				a.Lose = true
				break
			}
		}
	}
	return out, nil
}

// loadStatTwoFactor: Widget „Konten ohne 2FA“ (nur mit dem Recht Benutzer verwalten).
func loadStatTwoFactor(h *Handler, ctx context.Context, _ string, _ WidgetInstance, _ func(string) bool) (any, error) {
	accounts, err := h.twoFactorAccounts(ctx)
	if err != nil {
		return nil, err
	}
	without, lose := 0, 0
	for _, a := range accounts {
		if !a.Active2FA {
			without++
			if a.Lose {
				lose++
			}
		}
	}
	return statData{Value: strconv.Itoa(without), Sub: tr(ctxLang(ctx), "%d verlieren Rechte", lose), Color: "green", URL: "/zwei-faktor", Alert: lose > 0}, nil
}

// TwoFactorPage: GET /zwei-faktor.
func (h *Handler) TwoFactorPage(w http.ResponseWriter, r *http.Request) {
	tfaNoStore(w)
	d, err := h.twoFactorData(r)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: seite")
		d.Err = tr(h.requestLang(r), twoFactorMsgs["fehler"])
	}
	h.render(w, "two_factor", d)
}

func twoFactorBack(w http.ResponseWriter, r *http.Request, key, value string) {
	http.Redirect(w, r, "/zwei-faktor?"+key+"="+value, http.StatusSeeOther)
}

func (h *Handler) twoFactorShow(w http.ResponseWriter, r *http.Request, set func(*TwoFactorData)) {
	d, err := h.twoFactorData(r)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: seite")
	}
	set(&d)
	tfaNoStore(w)
	h.render(w, "two_factor", d)
}

// TwoFactorSetup: POST /zwei-faktor/einrichten – nach dem Kennwort QR-Code und Schlüssel zeigen.
func (h *Handler) TwoFactorSetup(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	if !own || h.Mirror().On {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	if !h.twoFactorProve(r, u, s) {
		twoFactorBack(w, r, "err", "kennwort")
		return
	}
	secret, err := h.totpPending(r.Context(), u.ID, true)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: einrichten")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	h.twoFactorShow(w, r, func(d *TwoFactorData) {
		d.QR, d.Secret = totpEnrolView(u, secret)
		d.Proof = h.enrolProof(u.ID, totpPrint(secret))
	})
}

// TwoFactorConfirm: POST /zwei-faktor/bestaetigen – erst der Code schaltet ein; die Sitzung gilt dann als „mit“.
func (h *Handler) TwoFactorConfirm(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	if !own {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	proof := r.PostFormValue("proof")
	print := h.enrolProved(proof, u.ID)
	if print == "" {
		twoFactorBack(w, r, "err", "kennwort")
		return
	}
	res, err := h.totpCheckAt(r, u.ID, r.PostFormValue("code"), print)
	if errors.Is(err, errTOTPOther) { // inzwischen anderswo neu begonnen
		twoFactorBack(w, r, "err", "neu")
		return
	}
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: bestätigen")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	if !res.OK {
		secret, err := h.totpShown(r.Context(), u.ID, print)
		if err != nil {
			twoFactorBack(w, r, "err", "fehler")
			return
		}
		msg := h.totpWaitText(r, res)
		h.twoFactorShow(w, r, func(d *TwoFactorData) {
			d.QR, d.Secret = totpEnrolView(u, secret)
			d.Proof, d.Err = proof, msg
		})
		return
	}
	authLog(r, true, "zwei-faktor", u.Username, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "eingerichtet")
	h.ssoNotifyPerson(r.Context(), u.ID, twoFactorNoticeOn())
	tfaFull(r.Context(), u.ID)
	full := *u
	full.Role = u.Role.Base()
	h.twoFactorNewSession(w, r, &full, s)
	r = r.WithContext(context.WithValue(r.Context(), "user", &full))
	h.twoFactorShow(w, r, func(d *TwoFactorData) { d.Codes = res.Codes })
}

// twoFactorNewSession: die laufende Anmeldung mit den neuen Angaben neu ausstellen (Ablauf bleibt).
func (h *Handler) twoFactorNewSession(w http.ResponseWriter, r *http.Request, u *users.User, s sessionTok) {
	fresh, err := h.loadAccount(r.Context(), u.ID)
	if err != nil || fresh == nil {
		return
	}
	s.mfa = tfaIsFull(r.Context(), u.ID)
	h.reissueSession(w, r, fresh, s)
}

// TwoFactorDisable: POST /zwei-faktor/abschalten (Kennwort und Code).
func (h *Handler) TwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	if !own || h.Mirror().On {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	if !h.twoFactorProve(r, u, s) {
		twoFactorBack(w, r, "err", "kennwort")
		return
	}
	res, err := h.totpCheckAt(r, u.ID, r.PostFormValue("code"), "")
	if err != nil || !res.OK {
		twoFactorBack(w, r, "err", "code")
		return
	}
	err = h.disableOwnTOTP(r.Context(), u.ID)
	if err != nil && res.Backup {
		h.twoFactorKeepSession(w, r, u.ID, s)
	}
	switch {
	case errors.Is(err, errLastTOTPAdmin):
		twoFactorBack(w, r, "err", "letzter")
		return
	case err != nil:
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: abschalten")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	authLog(r, true, "zwei-faktor", u.Username, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "abgeschaltet")
	h.ssoNotifyPerson(r.Context(), u.ID, twoFactorNoticeOff())
	// Alle anderen Anmeldungen sind beendet (ResetTwoFactor); diese läuft ohne zweiten Faktor weiter.
	h.twoFactorForgetCaches(u.ID)
	tfaLimit(r.Context(), u.ID)
	s.mfa = false
	h.twoFactorKeepSession(w, r, u.ID, s)
	twoFactorBack(w, r, "msg", "aus")
}

// disableOwnTOTP: der letzte Administrator mit Zwei-Faktor behält ihn, solange die Regel an ist.
func (h *Handler) disableOwnTOTP(ctx context.Context, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	// erst die Zeile der Person, dann die gemeinsame Sperre – dieselbe Reihenfolge wie im Auslöser von Migration 536
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR NO KEY UPDATE`, uid); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, totpAdminLock); err != nil {
		return err
	}
	var last bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT value = 'on' FROM app_settings WHERE key = $2), false)
		AND EXISTS (SELECT 1 FROM users u WHERE u.id = $1::uuid AND pdh_totp_admin_counts(u))
		AND NOT EXISTS (SELECT 1 FROM users u JOIN user_totp t ON t.user_id = u.id AND t.confirmed_at IS NOT NULL
			WHERE pdh_totp_admin_counts(u) AND u.id <> $1::uuid)`, uid, twoFactorSetting).Scan(&last); err != nil {
		return err
	}
	if last {
		return errLastTOTPAdmin
	}
	if err := resetTwoFactorTx(ctx, tx, uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// twoFactorForgetCaches: Zwischenspeicher, die Rechte oder Anmeldungen der Person halten.
func (h *Handler) twoFactorForgetCaches(uid string) {
	adminHomeRevoke(uid, "")
	h.apiAcc.forget(uid)
}

// TwoFactorCodes: POST /zwei-faktor/codes – neue Ersatzcodes (die alten gelten nicht mehr).
func (h *Handler) TwoFactorCodes(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	if !own || h.Mirror().On {
		twoFactorBack(w, r, "err", "sitzung")
		return
	}
	if !h.twoFactorProve(r, u, s) {
		twoFactorBack(w, r, "err", "kennwort")
		return
	}
	res, err := h.totpCheckAt(r, u.ID, r.PostFormValue("code"), "")
	if err != nil || !res.OK {
		twoFactorBack(w, r, "err", "code")
		return
	}
	if res.Backup { // der Ersatzcode hat alle Anmeldungen beendet
		h.twoFactorKeepSession(w, r, u.ID, s)
	}
	var codes []string
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) (err error) {
		codes, err = totpReplaceCodes(r.Context(), tx, u.ID)
		return err
	})
	if err != nil {
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	h.twoFactorShow(w, r, func(d *TwoFactorData) { d.Codes = codes })
}

// TwoFactorSwitchSave: POST /zwei-faktor/schalter – nur wer selbst den zweiten Faktor hat und damit angemeldet ist.
func (h *Handler) TwoFactorSwitchSave(w http.ResponseWriter, r *http.Request) {
	u, s, own := h.twoFactorActor(r)
	if !h.hasPermEverywhere(r, permTwoFactorSwitch) {
		twoFactorBack(w, r, "err", "recht")
		return
	}
	active, err := h.totpActive(r.Context(), u.ID)
	if err != nil || !own || !active || !tfaIsFull(r.Context(), u.ID) {
		twoFactorBack(w, r, "err", "selbst")
		return
	}
	v, msg := "off", "ab"
	if r.PostFormValue("on") == "1" {
		if v, msg = "on", "an"; !h.actorIsAdmin(r) {
			twoFactorBack(w, r, "err", "admin")
			return
		}
	} else if !h.twoFactorFresh(r, u, s) {
		twoFactorBack(w, r, "err", "nachweis")
		return
	}
	if _, err := h.db.Exec(r.Context(), `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, twoFactorSetting, v); err != nil {
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	h.twoFactorForget()
	authLog(r, true, "zwei-faktor", u.Username, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "regel: "+v)
	twoFactorBack(w, r, "msg", msg)
}

// TwoFactorResetUser: POST /zwei-faktor/zuruecksetzen/{id} – durch eine andere Person mit Benutzerverwaltung.
func (h *Handler) TwoFactorResetUser(w http.ResponseWriter, r *http.Request) {
	actor := getUser(r)
	id := chi.URLParam(r, "id")
	if !h.hasPermEverywhere(r, permTwoFactorReset) || !bareUUIDRe.MatchString(id) || id == actor.ID {
		twoFactorBack(w, r, "err", "recht")
		return
	}
	target, err := h.loadAccount(r.Context(), id)
	if err != nil || target == nil || !h.mayManageAccount(r, id, string(target.Role)) {
		twoFactorBack(w, r, "err", "recht")
		return
	}
	if _, s, _ := h.twoFactorActor(r); !h.twoFactorFresh(r, actor, s) {
		twoFactorBack(w, r, "err", "nachweis")
		return
	}
	apps, err := resetTwoFactorBy(r.Context(), h.db, id, actor.ID)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: zurücksetzen")
		twoFactorBack(w, r, "err", "fehler")
		return
	}
	h.twoFactorForgetCaches(id)
	for _, a := range apps {
		appDeviceCache.forget(a.ID)
	}
	authLog(r, true, "zwei-faktor", target.Username, target.ID, strings.TrimSpace(target.FirstName+" "+target.LastName),
		"zurückgesetzt von "+actor.Username)
	h.ssoNotifyPerson(r.Context(), id, twoFactorNoticeReset(ssoActorName(actor)))
	twoFactorBack(w, r, "msg", "reset")
}
