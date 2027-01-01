package web

// Anmeldung per QR-Code statt 2FA-Code (Entwurf 2027-01-01-qr-anmeldung-design.md): Regeln und Speicher.
//
// Der PC zeigt nach dem Kennwort einen QR-Code und eine Zahl (qr_login_pc.go). Die Person scannt ihn mit ihrem
// verknüpften Handy, tippt die Zahl ein und bestätigt dort (qr_login_phone.go: installierte Webseite mit Passkey,
// qr_login_app.go: PDH-App mit Geräteschlüssel). Erst dann meldet sich der PC fertig an.
//
// Sperrreihenfolge: users → user_totp → Handy (login_qr_phones, app_devices) → login_qr_requests.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

const (
	qrLoginSetting = "security.qr_login" // "off" (Werk) oder "on"
	qrLoginPrefix  = "pdh-login:"
	qrLoginTTL     = 2 * time.Minute
	qrLoginFinish  = 30 * time.Second // so lange bleibt nach dem Bestätigen mindestens Zeit zum Abschließen
	qrLoginMax     = 20               // QR-Codes je Person, bis abgelaufene gelöscht sind (gut zehn Minuten)
)

// Ergebnis einer Entscheidung am Handy und Stand einer Anfrage.
const (
	qrOK       = "approved"
	qrOpen     = "open"
	qrScanned  = "scanned" // nur Anzeige: offen und am Handy geöffnet
	qrRejected = "rejected"
	qrWrong    = "wrong"
	qrExpired  = "expired"
	qrUsed     = "used"
	qrUnknown  = "unknown" // auch: gehört einer anderen Person
	qrNoPhone  = "phone"   // das Handy ist nicht (mehr) verknüpft
)

var errQRTooMany = errors.New("zu viele qr-codes")

// qrLoginOn: eingeschaltet und am aktiven Server? Ein Lesefehler heißt nein.
func (h *Handler) qrLoginOn(ctx context.Context) bool {
	if h.db == nil || h.Mirror().On {
		return false
	}
	var on bool
	if err := h.db.QueryRow(ctx, `SELECT COALESCE((SELECT value = 'on' FROM app_settings WHERE key = $1), false)`, qrLoginSetting).Scan(&on); err != nil {
		componentLog("auth").Warn().Err(err).Msg("qr-anmeldung: schalter nicht lesbar")
		return false
	}
	return on
}

// qrAppReady: Bedingung an app_devices – ein persönliches Gerät mit zweitem Faktor, an dem die Person die QR-Anmeldung
// eingeschaltet hat.
const qrAppReady = `revoked_at IS NULL AND mfa AND NOT team AND qr_login_at IS NOT NULL`

// qrHasPhone: hat die Person ein Handy, das bestätigen kann?
func (h *Handler) qrHasPhone(ctx context.Context, uid string) bool {
	var ok bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM login_qr_phones WHERE user_id = $1::uuid)
		OR EXISTS (SELECT 1 FROM app_devices WHERE user_id = $1::uuid AND `+qrAppReady+`)`, uid).Scan(&ok); err != nil {
		componentLog("auth").Warn().Err(err).Msg("qr-anmeldung: handys nicht lesbar")
		return false
	}
	return ok
}

func qrHash(use, v string) string {
	sum := sha256.Sum256([]byte("pdh/qr-login/" + use + "/" + v))
	return hex.EncodeToString(sum[:])
}

// qrCodeHash: Prüfsumme eines gescannten Codes; "" = kein Anmelde-Code.
func qrCodeHash(scanned string) string {
	code, ok := strings.CutPrefix(strings.TrimSpace(scanned), qrLoginPrefix)
	if !ok || len(code) != 43 {
		return ""
	}
	return qrHash("code", code)
}

// qrBrowser: Browser und Betriebssystem aus der Kennung des Browsers (nur zur Anzeige, die Angabe ist fälschbar).
func qrBrowser(ua string) (browser, system string) {
	pick := func(list [][2]string) string {
		for _, x := range list {
			if strings.Contains(ua, x[0]) {
				return x[1]
			}
		}
		return ""
	}
	return pick([][2]string{{"Edg", "Edge"}, {"OPR/", "Opera"}, {"SamsungBrowser", "Samsung Internet"}, {"Firefox", "Firefox"}, {"FxiOS", "Firefox"},
			{"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}}),
		pick([][2]string{{"Windows", "Windows"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"CrOS", "ChromeOS"},
			{"Macintosh", "macOS"}, {"Linux", "Linux"}})
}

// qrOnPhone: Die Anmeldung läuft selbst auf einem Handy – es kann seinen eigenen Bildschirm nicht scannen.
func qrOnPhone(ua string) bool {
	return strings.Contains(ua, "iPhone") || (strings.Contains(ua, "Android") && strings.Contains(ua, "Mobile"))
}

// qrSameNet: kommen PC und Handy aus demselben Netz? Im Zweifel nein – dann warnt das Handy.
func qrSameNet(ip, via string, inside bool, phone requestOrigin) bool {
	if inside && phone.Inside {
		return true
	}
	known := func(v originVia) bool {
		return v == viaDirect || v == viaProxy || v == viaCloudflare || v == viaWarp
	}
	a, err := netip.ParseAddr(ip)
	b := normAddr(phone.Addr)
	if err != nil || !b.IsValid() || !known(originVia(via)) || !known(phone.Via) {
		return false
	}
	a = normAddr(a)
	if a == b {
		return true
	}
	// ein Anschluss hat bei IPv6 ein ganzes /64
	return a.Is6() && b.Is6() && a.IsGlobalUnicast() && !isTailnetAddr(a) &&
		netip.PrefixFrom(a, 64).Masked() == netip.PrefixFrom(b, 64).Masked()
}

// qrAsk: eine neue Anfrage, wie sie der PC zeigt.
type qrAsk struct {
	ID, Code string
	Number   int
}

// qrStart legt eine Anfrage an. Sie ersetzt die vorige derselben halben Anmeldung.
func (h *Handler) qrStart(r *http.Request, p *pendingLogin) (a qrAsk, err error) {
	n, err := rand.Int(rand.Reader, big.NewInt(90))
	if err != nil {
		return a, err
	}
	secret := ssoRandom(32)
	a.Code, a.Number = qrLoginPrefix+secret, 10+int(n.Int64())
	o := h.requestOrigin(r)
	ip := ""
	if o.Addr.IsValid() {
		ip = normAddr(o.Addr).String()
	}
	browser, system := qrBrowser(r.UserAgent())
	ctx := r.Context()
	if _, err = h.db.Exec(ctx, `DELETE FROM login_qr_requests WHERE expires_at < now() - interval '10 minutes'`); err != nil {
		return a, err
	}
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		// die Sperre hält gleichzeitige Anfragen derselben Person auseinander (Zahl und „nur eine gültige“)
		var n int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL FOR UPDATE`, p.User.ID).Scan(&n); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM login_qr_requests WHERE user_id = $1::uuid`, p.User.ID).Scan(&n); err != nil {
			return err
		}
		if n >= qrLoginMax {
			return errQRTooMany
		}
		if _, err := tx.Exec(ctx, `UPDATE login_qr_requests SET status = 'replaced' WHERE pending_hash = $1 AND status IN ('open', 'approved')`, p.Bind); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO login_qr_requests (user_id, code_hash, pending_hash, number, browser, os, ip, via, inside, expires_at)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, now() + make_interval(secs => $10)) RETURNING id::text`,
			p.User.ID, qrHash("code", secret), p.Bind, a.Number, browser, system, ip, string(o.Via), o.Inside, qrLoginTTL.Seconds()).Scan(&a.ID)
	})
	return a, err
}

// qrStatus: Stand der eigenen Anfrage. Prüft nichts und zählt nichts – angemeldet wird nur in qrFinish.
func (h *Handler) qrStatus(ctx context.Context, p *pendingLogin, id string) (string, error) {
	var status string
	var late, scanned bool
	err := h.db.QueryRow(ctx, `SELECT status, expires_at <= now(), scanned_at IS NOT NULL FROM login_qr_requests
		WHERE id = $1::uuid AND pending_hash = $2 AND user_id = $3::uuid`, id, p.Bind, p.User.ID).Scan(&status, &late, &scanned)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return qrExpired, nil
	case err != nil:
		return "", err
	case status == qrUsed, late && status == qrOK:
		return qrExpired, nil
	}
	if status = qrStateOf(status, late); status == qrOpen && scanned {
		return qrScanned, nil
	}
	return status, nil
}

// qrStateOf: Stand samt Frist. Eine eingelöste Anfrage war bestätigt.
func qrStateOf(status string, late bool) string {
	switch {
	case status == qrUsed:
		return qrOK
	case status == qrRejected || status == qrWrong:
		return status
	case late || status == "replaced":
		return qrExpired
	}
	return status
}

// qrView: Angaben zum PC, wie sie das Handy vor dem Bestätigen zeigt. Die Zahl steht nie darin.
type qrView struct {
	Browser, OS, IP string
	At, Until       time.Time
	SameNet         bool
	State           string // open, approved, rejected, wrong, expired, unknown
}

// PC: der Rechner in einer Zeile, fürs Protokoll.
func (v qrView) PC() string {
	s := firstNonEmpty(v.Browser, "?") + " · " + firstNonEmpty(v.OS, "?")
	if v.IP != "" {
		s += " · " + v.IP
	}
	return s
}

// qrLookup: die Anfrage zu einem gescannten Code – nur die der Person uid. Fremd, unbekannt und gelöscht sehen gleich aus.
func (h *Handler) qrLookup(ctx context.Context, uid, scanned string, o requestOrigin) (v qrView, err error) {
	v.State = qrUnknown
	hash := qrCodeHash(scanned)
	if hash == "" {
		return v, nil
	}
	var status, via string
	var inside, late bool
	err = h.db.QueryRow(ctx, `UPDATE login_qr_requests SET scanned_at = COALESCE(scanned_at, now()) WHERE code_hash = $1 AND user_id = $2::uuid
		RETURNING status, browser, os, ip, via, inside, created_at, expires_at, expires_at <= now()`, hash, uid).
		Scan(&status, &v.Browser, &v.OS, &v.IP, &via, &inside, &v.At, &v.Until, &late)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	v.SameNet, v.State = qrSameNet(v.IP, via, inside, o), qrStateOf(status, late)
	return v, nil
}

// qrPhone: das bestätigende Handy – eine verknüpfte Webseite oder ein App-Gerät.
type qrPhone struct{ Phone, App string }

// lock sperrt das Handy und prüft, dass es der Person gehört und noch gilt (sonst pgx.ErrNoRows).
func (p qrPhone) lock(ctx context.Context, tx pgx.Tx, uid string) (name string, err error) {
	if p.App != "" {
		err = tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(trim(label), ''), 'PDH-App') FROM app_devices
			WHERE id = $1::uuid AND user_id = $2::uuid AND `+qrAppReady+` FOR NO KEY UPDATE`, p.App, uid).Scan(&name)
		return name, err
	}
	err = tx.QueryRow(ctx, `SELECT k.name FROM login_qr_phones l JOIN user_passkeys k ON k.id = l.passkey_id
		WHERE l.id = $1::uuid AND l.user_id = $2::uuid FOR NO KEY UPDATE OF l`, p.Phone, uid).Scan(&name)
	return name, err
}

// qrApprove bestätigt eine Anfrage mit der eingetippten Zahl. Der Aufrufer hat das Handy geprüft (Passkey bzw.
// Geräteschlüssel). Eine falsche Zahl verbraucht die Anfrage. Dieselbe Bestätigung noch einmal (Funkloch) bleibt „bestätigt“.
func (h *Handler) qrApprove(ctx context.Context, uid, scanned, number string, by qrPhone) (state, phone string, err error) {
	hash := qrCodeHash(scanned)
	if hash == "" {
		return qrUnknown, "", nil
	}
	typed, nerr := strconv.Atoi(strings.TrimSpace(number))
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL FOR UPDATE`, uid).Scan(&one)
		if err == nil {
			phone, err = by.lock(ctx, tx, uid)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			state = qrNoPhone
			return nil
		}
		if err != nil {
			return err
		}
		var id, status, gotPhone, gotApp string
		var want int
		var late bool
		err = tx.QueryRow(ctx, `SELECT id::text, status, number, expires_at <= now(), COALESCE(phone_id::text, ''), COALESCE(device_id::text, '')
			FROM login_qr_requests WHERE code_hash = $1 AND user_id = $2::uuid FOR UPDATE`, hash, uid).Scan(&id, &status, &want, &late, &gotPhone, &gotApp)
		if errors.Is(err, pgx.ErrNoRows) {
			state = qrUnknown
			return nil
		}
		if err != nil {
			return err
		}
		if state = qrStateOf(status, late); state != qrOpen {
			if state == qrOK && (gotPhone != by.Phone || gotApp != by.App) {
				state = qrExpired // ein anderes Handy war schneller
			}
			return nil
		}
		if nerr != nil || typed != want {
			state = qrWrong
			_, err = tx.Exec(ctx, `UPDATE login_qr_requests SET status = 'wrong' WHERE id = $1::uuid`, id)
			return err
		}
		state = qrOK
		_, err = tx.Exec(ctx, `UPDATE login_qr_requests SET status = 'approved', phone_id = NULLIF($2, '')::uuid, device_id = NULLIF($3, '')::uuid,
			expires_at = GREATEST(expires_at, now() + make_interval(secs => $4)) WHERE id = $1::uuid`, id, by.Phone, by.App, qrLoginFinish.Seconds())
		return err
	})
	if err != nil {
		state = ""
	}
	return state, phone, err
}

// qrReject lehnt ab – auch eine eben bestätigte Anfrage, solange der PC sie noch nicht eingelöst hat.
func (h *Handler) qrReject(ctx context.Context, uid, scanned string) (v qrView, err error) {
	v.State = qrUnknown
	err = h.db.QueryRow(ctx, `UPDATE login_qr_requests SET status = 'rejected' WHERE code_hash = $1 AND user_id = $2::uuid
		AND status IN ('open', 'approved', 'rejected') RETURNING browser, os, ip`, qrCodeHash(scanned), uid).Scan(&v.Browser, &v.OS, &v.IP)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, nil
	}
	if err == nil {
		v.State = qrRejected
	}
	return v, err
}

// qrFinish löst eine bestätigte Anfrage ein: genau einmal, nur für den Browser der halben Anmeldung und nur, wenn Konto,
// Sitzungsgrenze und Handy in diesem Augenblick noch gelten. ok=false: nichts eingelöst.
func (h *Handler) qrFinish(ctx context.Context, p *pendingLogin, id string) (phone string, ok bool, err error) {
	uid := p.User.ID
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var cur users.User
		if err := tx.QueryRow(ctx, `SELECT active, tokens_valid_after FROM users WHERE id = $1::uuid FOR SHARE`, uid).Scan(&cur.Active, &cur.TokensValidAfter); err != nil {
			return err
		}
		if !cur.Active || cur.TokenStale(p.IAT) {
			return nil
		}
		var by qrPhone
		err := tx.QueryRow(ctx, `SELECT COALESCE(phone_id::text, ''), COALESCE(device_id::text, '') FROM login_qr_requests
			WHERE id = $1::uuid AND pending_hash = $2 AND user_id = $3::uuid AND status = 'approved'`, id, p.Bind, uid).Scan(&by.Phone, &by.App)
		if err == nil {
			phone, err = by.lock(ctx, tx, uid)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE login_qr_requests SET status = 'used' WHERE id = $1::uuid AND pending_hash = $2 AND user_id = $3::uuid
			AND status = 'approved' AND expires_at > now()`, id, p.Bind, uid)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		ok = true
		if by.Phone != "" {
			_, err = tx.Exec(ctx, `UPDATE login_qr_phones SET last_used_at = now() WHERE id = $1::uuid`, by.Phone)
		}
		return err
	})
	return phone, ok && err == nil, err
}
