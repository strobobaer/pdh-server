package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Prüfung jeder angemeldeten App-Anfrage. Die App sendet
//
//	Authorization: PDHApp <token>
//	X-PDH-Ts, X-PDH-Nonce, X-PDH-Sig   (Signatur mit dem Geräteschlüssel, app_keys.go)
//	X-PDH-App-Version                  (Mindestversion, siehe appMinVersion)
//
// Reihenfolge: Fehlversuchs-Sperre, Gerät über den Token-Hash, Signatur mit dem
// Schlüssel dieses Geräts, Sperre (Zwischenspeicher 30 s), Mindestversion,
// Recht app.use. Der Token allein genügt nie.

const (
	appAuthMaxBody     = 1 << 20 // Größe des Anfragekörpers, den die Signatur abdeckt
	appAuthTokenMax    = 128
	appAuthSeenEvery   = time.Minute
	appAuthTokenScheme = "PDHApp "
)

// appJSONErr antwortet mit {"error": Text, "code": Code}. Der Code ist stabil und
// für die App bestimmt (app_unauthorized, app_revoked, app_unavailable, app_outdated,
// app_no_permission, app_rate_limited, app_invalid_input, app_conflict, app_too_large);
// der Text darf sich ändern.
func appJSONErr(w http.ResponseWriter, status int, code, msg string) {
	terminalJSON(w, status, map[string]string{"error": msg, "code": code})
}

// appDeviceLoadHook ersetzt in Tests die Datenbankabfrage der Sperrprüfung (sonst nil).
var appDeviceLoadHook func(ctx context.Context, id string) (string, bool, error)

// appDeviceCache: Sperr-Zwischenspeicher der App-Geräte (höchstens 30 s alt).
var appDeviceCache = newDeviceCache(30 * time.Second)

type appDeviceKey struct{}

// appDeviceCtx: das geprüfte Gerät einer App-Anfrage.
type appDeviceCtx struct {
	Web          bool // Browser mit Sitzung statt Gerät (app_web.go); ID ist dann leer
	ID           string
	UserID       string
	Platform     string
	AllowedTypes []string
	MayCreate    bool
	GroupID      string // Team-Gerät (app_crew.go): Gruppe und ihr Name; Team leer = persönliches Gerät
	Team         string
	LeadActive   bool
	LeadRole     string // Rolle der verantwortlichen Person: Obergrenze für die Wählbaren
}

// appDevice: das Gerät der aktuellen App-Anfrage (nil außerhalb von appAuth).
func appDevice(r *http.Request) *appDeviceCtx {
	d, _ := r.Context().Value(appDeviceKey{}).(*appDeviceCtx)
	return d
}

// AppAuth ist appAuth für die Routen in cmd/server.
func (h *Handler) AppAuth(next http.Handler) http.Handler { return h.appAuth(next) }

// appVersionParts zerlegt "1.10.0" in Zahlen; ok=false bei allem anderen.
func appVersionParts(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, false
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		if p == "" {
			return nil, false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return nil, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}

// appVersionLess: a < b, Stelle für Stelle numerisch, fehlende Stellen gelten
// als 0. ok=false, wenn eine der Versionen nicht lesbar ist.
func appVersionLess(a, b string) (less, ok bool) {
	pa, oka := appVersionParts(a)
	pb, okb := appVersionParts(b)
	if !oka || !okb {
		return false, false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x < y, true
		}
	}
	return false, true
}

// appAuth prüft Token, Signatur, Sperre, Mindestversion und app.use und legt
// den Benutzer (mit Rolle) unter "user" und das Gerät unter appDeviceKey{} in
// den Kontext. Der Anfragekörper wird einmal gelesen (höchstens 1 MiB) und für
// den nächsten Handler wieder eingesetzt. (Foto-Weg: appAuthLimit.)
func (h *Handler) appAuth(next http.Handler) http.Handler {
	return h.appAuthLimit(next, nil)
}

// appUpload: ein Datei-Weg. Gerät, Konto und Rechte werden VOR der längeren Lesefrist und vor dem Puffern geprüft.
type appUpload struct {
	readTime time.Duration
	limit    func(*http.Request) int
	perms    []string // zusätzlich zu app.use
}

// appBody: der schon gelesene, signaturgeprüfte Körper – der Handler nimmt data und braucht keine zweite Kopie.
type appBody struct {
	*bytes.Reader
	data []byte
}

func (*appBody) Close() error { return nil }

// appAuthLimit ist appAuth; mit up gelten die Regeln eines Datei-Wegs (Fotos der Formulare).
func (h *Handler) appAuthLimit(next http.Handler, up *appUpload) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if appFromWeb(r) {
			h.appAuthWeb(w, r, next, up)
			return
		}
		key := limiterKey(easyClient(r))
		now := time.Now()
		// Die Quellen-Sperre gilt nur für Unbekanntes (fehlender oder unbekannter Token):
		// Fehler eines bekannten Geräts (Signatur, Nonce, Zeit) zählen nicht und werden
		// nicht gesperrt – sonst sperrt ein Telefon mit falscher Uhr das ganze Haus aus.
		// count=false: ein falsch gehender Telefon-Zeitstempel zählt nicht als Angriff.
		deny := func(reason string, count bool) {
			if count {
				appFailLimit.fail(key, time.Now())
			}
			authLog(r, false, "app-anfrage", "", "", "", reason)
			appJSONErr(w, http.StatusUnauthorized, "app_unauthorized", "app_unauthorized")
		}
		// unknown: Anfrage ohne bekanntes Gerät – gesperrte Quelle bekommt 429, sonst zählt der Fehlversuch.
		unknown := func(reason string) {
			if appFailLimit.blocked(key, time.Now()) {
				appJSONErr(w, http.StatusTooManyRequests, "app_rate_limited", msgAppBlocked)
				return
			}
			deny(reason, true)
		}
		// Vorübergehende Fehler nie als app_revoked melden: die App löscht dann Token und Entwürfe.
		serverErr := func(err error) {
			componentLog("app").Error().Err(err).Msg("app: anfrage prüfen")
			appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", "app_unavailable")
		}
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), appAuthTokenScheme)
		tok = strings.TrimSpace(tok)
		if !ok || !strings.HasPrefix(tok, "pdha_") || len(tok) > appAuthTokenMax {
			unknown("Token fehlt oder ungültig")
			return
		}
		ctx := r.Context()
		d := &appDeviceCtx{}
		var pubB64 string
		var firstUsed, lastSeen *time.Time
		var deviceMFA bool // aus einer Sitzung mit zweitem Faktor freigegeben
		var team bool
		err := h.db.QueryRow(ctx, `SELECT d.id::text, d.user_id::text, d.public_key, d.platform, d.allowed_types, d.may_create, d.first_used_at,
				d.last_seen_at, d.mfa, d.team, COALESCE(g.id::text, ''), COALESCE(g.name, ''), u.role::text, u.active
			FROM app_devices d JOIN users u ON u.id = d.user_id LEFT JOIN user_groups g ON d.team AND g.id = d.group_id WHERE d.token_sha256 = $1`, hashAppToken(tok)).
			Scan(&d.ID, &d.UserID, &pubB64, &d.Platform, &d.AllowedTypes, &d.MayCreate, &firstUsed, &lastSeen, &deviceMFA, &team, &d.GroupID, &d.Team, &d.LeadRole, &d.LeadActive)
		if errors.Is(err, pgx.ErrNoRows) {
			unknown("Token unbekannt")
			return
		}
		if err != nil {
			serverErr(err)
			return
		}
		if team && d.Team == "" { // Gruppe gelöscht: nie als persönliches Gerät weiterführen
			d.Team = "–"
		}
		if d.AllowedTypes == nil {
			d.AllowedTypes = []string{}
		}
		pub, err := parseAppPublicKey(pubB64)
		if err != nil {
			serverErr(err)
			return
		}

		ctx, _ = withTFA(ctx)
		if deviceMFA {
			tfaFull(ctx, d.UserID)
		} else {
			tfaLimit(ctx, d.UserID)
		}

		// active: Gerät nicht gesperrt, Konto aktiv.
		active := func() bool {
			load := h.appDeviceActive
			if appDeviceLoadHook != nil {
				load = appDeviceLoadHook
			}
			ok, err := appDeviceCache.activeErr(ctx, d.ID, d.UserID, load)
			if err != nil {
				serverErr(err)
				return false
			}
			if !ok {
				authLog(r, false, "app-anfrage", "", d.UserID, "", "Gerät gesperrt oder Benutzer inaktiv")
				appJSONErr(w, http.StatusUnauthorized, "app_revoked", "app_revoked")
			}
			return ok
		}
		// signIn: Person laden, in den Kontext legen, app.use (und die Rechte des Datei-Wegs) prüfen.
		signIn := func() bool {
			if d.Team != "" {
				c, err := h.appCrewIn(ctx, r, d, deviceMFA)
				var ce crewError
				if errors.As(err, &ce) {
					appJSONErr(w, ce.status, ce.code, ce.msg)
					return false
				}
				if err != nil {
					serverErr(err)
					return false
				}
				r = r.WithContext(c)
				if crewOf(c) == nil { // Auswahl fehlt: nur /me und /crew
					return true
				}
				return h.appNeeds(w, r, up)
			}
			user, err := h.userByID(ctx, d.UserID)
			if errors.Is(err, pgx.ErrNoRows) { // Benutzer inaktiv oder gelöscht (ungepuffert: wirkt sofort)
				appDeviceCache.forget(d.ID)
				authLog(r, false, "app-anfrage", "", d.UserID, "", "Benutzer inaktiv oder gelöscht")
				appJSONErr(w, http.StatusUnauthorized, "app_revoked", "app_revoked")
				return false
			}
			if err != nil || user == nil {
				serverErr(errors.Join(errors.New("benutzer laden"), err))
				return false
			}
			c := context.WithValue(ctx, "user", user)
			c = context.WithValue(c, appDeviceKey{}, d)
			// Die App handelt im Namen der Person, aber nie mit einer Freigabe: ein Administrator mit Stammabteilung
			// sieht in der App nur diese Abteilung (Modus „on“ von rights.admin_home).
			r = r.WithContext(withAdminActorWay(c, user.ID, "", adminWayApp, r.URL.Path))
			return h.appNeeds(w, r, up)
		}

		maxBody := appAuthMaxBody
		if up != nil {
			if !active() || !signIn() {
				return
			}
			maxBody = up.limit(r)
			if r.ContentLength > int64(maxBody) {
				appTooLarge(w)
				return
			}
			release, status := appUploads.take(d.ID)
			if status != 0 {
				appUploadBusy(w, status)
				return
			}
			defer release()
			rc := http.NewResponseController(w) // ein Foto über Mobilfunk braucht länger als die Vorgabe des Servers
			_ = rc.SetReadDeadline(time.Now().Add(up.readTime))
			_ = rc.SetWriteDeadline(time.Now().Add(up.readTime + time.Minute)) // die Antwort kommt erst danach
		}

		// Körper einmal lesen: die Signatur deckt ihn ab.
		body, ok := appReadBody(w, r, maxBody, up != nil)
		if !ok {
			return
		}
		if err := verifyAppSignature(pub, r, body, now); err != nil {
			deny("Signatur: "+err.Error(), false) // bekanntes Gerät: zählt nicht gegen die Quelle
			return
		}
		r.Body = &appBody{Reader: bytes.NewReader(body), data: body}

		if up == nil && !active() {
			return
		}

		// Erste Nutzung und „zuletzt gesehen“ (höchstens einmal je Minute).
		if firstUsed == nil || lastSeen == nil || now.Sub(*lastSeen) >= appAuthSeenEvery {
			if _, err := h.db.Exec(ctx, `UPDATE app_devices SET first_used_at = COALESCE(first_used_at, NOW()), last_seen_at = NOW()
				WHERE id = $1::uuid AND (first_used_at IS NULL OR last_seen_at IS NULL OR last_seen_at < NOW() - interval '1 minute')`, d.ID); err != nil {
				componentLog("app").Error().Err(err).Str("device", d.ID).Msg("app: last_seen_at setzen fehlgeschlagen")
			}
		}

		// Mindestversion der Plattform dieses Geräts.
		if min := h.appMinVersion(ctx, d.Platform); min != "" {
			if _, minOK := appVersionParts(min); minOK { // unlesbare Einstellung sperrt nicht aus
				if less, ok := appVersionLess(r.Header.Get("X-PDH-App-Version"), min); !ok || less {
					componentLog("app").Warn().Str("device", d.ID).Str("version", r.Header.Get("X-PDH-App-Version")).Str("min", min).Msg("app: version zu alt")
					terminalJSON(w, http.StatusUpgradeRequired, map[string]string{"error": "app_outdated", "code": "app_outdated", "min": min})
					return
				}
			} else {
				componentLog("app").Warn().Str("platform", d.Platform).Str("min", min).Msg("app: einstellung der mindestversion nicht lesbar, keine prüfung")
			}
		}

		if up == nil && !signIn() {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func appTooLarge(w http.ResponseWriter) {
	appJSONErr(w, http.StatusRequestEntityTooLarge, "app_too_large", "Anfrage zu groß")
}

func appUploadBusy(w http.ResponseWriter, status int) {
	w.Header().Set("Retry-After", appUploadRetry)
	appJSONErr(w, status, "app_busy", "Gerade laufen zu viele Uploads – bitte gleich erneut versuchen.")
}

// appReadBody liest den Körper ganz, höchstens maxBody Bytes. false = Antwort ist geschrieben.
func appReadBody(w http.ResponseWriter, r *http.Request, maxBody int, grow bool) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	buf := &bytes.Buffer{}
	if grow && r.ContentLength > 0 {
		buf.Grow(int(r.ContentLength) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(io.LimitReader(r.Body, int64(maxBody)+1)); err != nil {
		appJSONErr(w, http.StatusBadRequest, "app_invalid_input", "Anfrage nicht lesbar")
		return nil, false
	}
	if buf.Len() > maxBody {
		appTooLarge(w)
		return nil, false
	}
	return buf.Bytes(), true
}

// appNeeds: app.use und die Rechte eines Datei-Wegs. false = Antwort ist geschrieben.
func (h *Handler) appNeeds(w http.ResponseWriter, r *http.Request, up *appUpload) bool {
	need := []string{permAppUse}
	if up != nil {
		need = append(need, up.perms...)
	}
	for _, p := range need {
		if !h.appRight(r, p) {
			appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
			return false
		}
	}
	return true
}

// appDeviceActive: Gerät gilt, wenn es nicht gesperrt und der Benutzer aktiv ist
// (Ladefunktion für den Zwischenspeicher; liefert Benutzer und Zustand).
func (h *Handler) appDeviceActive(ctx context.Context, id string) (string, bool, error) {
	var uid string
	var act bool
	err := h.db.QueryRow(ctx, `SELECT d.user_id::text, (d.revoked_at IS NULL AND u.active)
		FROM app_devices d JOIN users u ON u.id = d.user_id WHERE d.id = $1::uuid`, id).Scan(&uid, &act)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return uid, act, err
}

// AppMeAPI: GET /api/app/v1/me – Benutzer, Gerät und wirksame Rechte der App.
func (h *Handler) AppMeAPI(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	dev := appDevice(r)
	team, err := h.appTeamMe(r)
	if err != nil {
		appUnavailable(w, err, "team", "", "app: team lesen")
		return
	}
	if team != nil && crewOf(r.Context()) == nil { // Team-Gerät, noch niemand gewählt
		terminalJSON(w, http.StatusOK, map[string]any{"user": map[string]string{"id": "", "name": dev.Team, "department": ""}, "device_id": dev.ID,
			"allowed_types": dev.AllowedTypes, "may_create": false, "perms": map[string]bool{permAppUse: true}, "team": team})
		return
	}
	if dev == nil || !h.appRight(r, permAppUse) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	perms := map[string]bool{}
	for _, p := range []string{permAppUse, permAppCreate, permAppCockpit, permAppSensors, permAppForms, permAppAdmin} {
		perms[p] = h.appRight(r, p)
	}
	out := map[string]any{
		"user": map[string]string{
			"id":         u.ID,
			"name":       displayUserName(u.FirstName, u.LastName, u.Username),
			"department": u.Department,
		},
		"device_id":     dev.ID,
		"allowed_types": dev.AllowedTypes,
		"may_create":    dev.MayCreate && perms[permAppCreate],
		"perms":         perms,
		"areas":         h.appLibraryAreas(r), // Bereich „Nachschlagen“ (app_library.go)
		"stock":         h.appStockMe(r),      // Bereich „Ersatzteile“ (app_stock.go)
		"features":      h.appFeatures(r),     // Assistent, Zeiten, Schichtplan, Chat (app_relay.go)
		"create":        h.appCreateMe(r),     // neu anlegen: Werkzeug, Betriebsmittel, Material (app_create.go)
	}
	if team != nil {
		out["team"] = team
	}
	if dev.Web {
		_, desktop := h.appViewFor(r)
		desktop = desktop || !h.onAppAddress(r) // unter der normalen Adresse ist das volle PDH für alle offen
		out["web"] = map[string]any{"desktop": desktop, "db_key": h.appWebDBKey(u.ID)}
	}
	terminalJSON(w, http.StatusOK, out)
}
