package web

// PDH-App per QR-Code einrichten: Wer am PC angemeldet ist, zeigt auf „App installieren“ einen QR-Code; das Telefon, das
// ihn scannt, ist danach für diese Person eingerichtet – ohne Adresse, Name und Freigabe durch die App-Administratoren.
//
//	POST /app/install/code        Code ausstellen (app.use) → {"id","qr","minutes"}
//	GET  /app/install/code/{id}   Stand für die Seite: open | used | expired
//	POST /api/app/v1/setup        Code einlösen, signiert mit dem neuen Geräteschlüssel → {"request_id","status":"approved",…}
//
// Den Zugang (Token) holt die App danach wie nach einer Freigabe über GET /api/app/v1/requests/{id} ab. Der Code steht
// hinter „#“ in der Adresse: Öffnet die Kamera die Seite im Browser, kommt er nicht zum Server und in kein Protokoll.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/pkg/database"
)

const (
	keyAppSelfSetup     = "app.self_setup" // „1“ = Einrichten per QR-Code; ab Werk aus, dann nur mit Freigabe
	appSetupCodeMins    = 10
	msgAppSetupOff      = "Das Einrichten per QR-Code ist ausgeschaltet. Bitte den Zugang anfragen."
	msgAppSetupInvalid  = "Der QR-Code ist abgelaufen oder schon benutzt. Bitte am PC einen neuen anzeigen."
	msgAppSetupNoRight  = "Diese Person hat das Recht „App: nutzen“ nicht."
	msgAppSetupRevoked  = "Dieses Gerät ist im PDH schon bekannt. Die App erzeugt einen neuen Schlüssel."
	msgAppSetupNewPhone = "Ein Telefon wurde per QR-Code mit deinem PDH-Konto verbunden: %s. Warst du das nicht, ändere dein Kennwort und lass das Telefon von den App-Administratoren sperren."
)

var appSetupCodeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)

func (h *Handler) appSelfSetupOn(ctx context.Context) bool {
	return h.appSetting(ctx, keyAppSelfSetup, "") == "1"
}

// AppSetupCodeWeb: POST /app/install/code. Ein neuer Code ersetzt den offenen der Person.
func (h *Handler) AppSetupCodeWeb(w http.ResponseWriter, r *http.Request) {
	ctx, lang, u := r.Context(), h.requestLang(r), getUser(r)
	w.Header().Set("Cache-Control", "no-store")
	fail := func(status int, msg string) { terminalJSON(w, status, map[string]string{"error": tr(lang, msg)}) }
	if !h.hasPerm(r, permAppUse) {
		fail(http.StatusForbidden, "Keine Berechtigung")
		return
	}
	if !h.appSelfSetupOn(ctx) {
		fail(http.StatusForbidden, msgAppSetupOff)
		return
	}
	serverErr := func(err error) {
		componentLog("app").Error().Err(err).Msg("app: einrichtungscode")
		fail(http.StatusInternalServerError, "Der QR-Code konnte nicht erzeugt werden.")
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		serverErr(err)
		return
	}
	code := base64.RawURLEncoding.EncodeToString(raw[:])
	target := h.publicBaseURL(r) + "/app/setup"
	if h.appPackage(ctx) != nil { // fehlt die App noch, lässt sie sich auf derselben Seite laden
		k, err := h.appPackageToken()
		if err != nil {
			serverErr(err)
			return
		}
		target += "?k=" + url.QueryEscape(k)
	}
	qr, err := qrSVG(target + "#c=" + code)
	if err != nil {
		serverErr(err)
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		serverErr(err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	// Sperre: gleichzeitige Anzeigen derselben Person laufen nacheinander, es bleibt nur ein offener Code.
	var person bool
	if err := tx.QueryRow(ctx, `SELECT active AND NOT is_system_user AND NOT is_bot FROM users WHERE id = $1::uuid FOR NO KEY UPDATE`, u.ID).Scan(&person); err != nil {
		serverErr(err)
		return
	}
	if !person {
		fail(http.StatusForbidden, "Keine Berechtigung")
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM app_setup_codes WHERE (user_id = $1::uuid AND used_at IS NULL) OR expires_at < now() - interval '1 day'`, u.ID); err != nil {
		serverErr(err)
		return
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO app_setup_codes (code_sha256, user_id, mfa, created_at, expires_at)
		VALUES ($1, $2::uuid, $3, clock_timestamp(), clock_timestamp() + make_interval(mins => $4)) RETURNING id::text`,
		hashAppToken(code), u.ID, tfaIsFull(ctx, u.ID), appSetupCodeMins).Scan(&id)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		serverErr(err)
		return
	}
	componentLog("app").Info().Str("user", u.ID).Msg("app: einrichtungscode ausgestellt")
	terminalJSON(w, http.StatusOK, map[string]any{"id": id, "qr": string(qr), "minutes": appSetupCodeMins})
}

// AppSetupCodeStatusWeb: GET /app/install/code/{id} – nur der eigene Code.
func (h *Handler) AppSetupCodeStatusWeb(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := chi.URLParam(r, "id")
	if !appUUIDRe.MatchString(id) || !h.hasPerm(r, permAppUse) {
		http.NotFound(w, r)
		return
	}
	var status, device string
	err := h.db.QueryRow(r.Context(), `SELECT CASE WHEN c.used_at IS NOT NULL THEN 'used' WHEN c.expires_at <= clock_timestamp() THEN 'expired' ELSE 'open' END,
		COALESCE(q.device_label, '')
		FROM app_setup_codes c LEFT JOIN app_requests q ON q.id = c.request_id WHERE c.id = $1::uuid AND c.user_id = $2::uuid`, id, getUser(r).ID).Scan(&status, &device)
	if errors.Is(err, pgx.ErrNoRows) { // ersetzt oder beendet
		status, err = "expired", nil
	}
	if err != nil {
		componentLog("app").Error().Err(err).Msg("app: stand des einrichtungscodes")
		http.Error(w, "Stand nicht lesbar", http.StatusServiceUnavailable)
		return
	}
	terminalJSON(w, http.StatusOK, map[string]string{"status": status, "device": device})
}

type appSetupInput struct {
	Code        string `json:"code"`
	DeviceLabel string `json:"device_label"`
	Platform    string `json:"platform"`
	AppVersion  string `json:"app_version"`
	PublicKey   string `json:"public_key"`
}

// AppSetupAPI: POST /api/app/v1/setup.
func (h *Handler) AppSetupAPI(w http.ResponseWriter, r *http.Request) {
	key := limiterKey(easyClient(r))
	if h.Mirror().On {
		w.Header().Set("X-PDH-Spiegel", "1")
		appJSONErr(w, http.StatusConflict, "app_read_only", mirrorReadOnlyMsg)
		return
	}
	if h.MaintLocked() {
		appMaintenance(w)
		return
	}
	if appFailLimit.blocked(key, time.Now()) {
		appJSONErr(w, http.StatusTooManyRequests, "app_rate_limited", msgAppBlocked)
		return
	}
	invalid := func(msg string) { appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", msg) }
	body, err := io.ReadAll(io.LimitReader(r.Body, appRequestMaxBody+1))
	if err != nil {
		invalid("Eingabe nicht lesbar")
		return
	}
	if len(body) > appRequestMaxBody {
		appJSONErr(w, http.StatusRequestEntityTooLarge, "app_too_large", "Eingabe zu groß")
		return
	}
	var in appSetupInput
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		invalid("Ungültige Eingabe")
		return
	}
	label := strings.TrimSpace(in.DeviceLabel)
	switch {
	case label != "" && validDeviceName(label) != nil:
		invalid("Die Gerätebezeichnung ist ungültig")
		return
	case in.Platform != "ios" && in.Platform != "android":
		invalid("Plattform muss ios oder android sein")
		return
	case !appVersionRe.MatchString(in.AppVersion):
		invalid("App-Version ungültig")
		return
	}
	pub, err := parseAppPublicKey(in.PublicKey)
	der, derErr := appDecodeB64(in.PublicKey)
	if err != nil || derErr != nil {
		invalid("Geräteschlüssel ungültig")
		return
	}
	pubB64, fp := base64.RawURLEncoding.EncodeToString(der), appDERFingerprint(der)
	if err := verifyAppSignature(pub, r, body, time.Now()); err != nil { // das Telefon besitzt den Schlüssel
		authLog(r, false, "app-einrichtung", "", "", "", "Signatur: "+err.Error())
		appJSONErr(w, http.StatusUnauthorized, "app_unauthorized", msgAppSigInvalid)
		return
	}
	badCode := func() {
		appFailLimit.fail(key, time.Now())
		authLog(r, false, "app-einrichtung", "", "", "", "Code ungültig, abgelaufen oder benutzt")
		appJSONErr(w, http.StatusUnprocessableEntity, "app_setup_invalid", msgAppSetupInvalid)
	}
	if !appSetupCodeRe.MatchString(in.Code) {
		badCode()
		return
	}
	ctx := r.Context()
	serverErr := func(err error) {
		componentLog("app").Error().Err(err).Msg("app: einrichten")
		appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", "Einrichten derzeit nicht möglich")
	}
	if !h.appSelfSetupOn(ctx) {
		appJSONErr(w, http.StatusForbidden, "app_setup_off", msgAppSetupOff)
		return
	}
	done := func(reqID, name string) {
		terminalJSON(w, http.StatusOK, map[string]string{"request_id": reqID, "confirm_code": appConfirmCode(fp), "status": "approved", "user": name})
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		serverErr(err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var codeID, userID string
	err = tx.QueryRow(ctx, `SELECT id::text, user_id::text FROM app_setup_codes WHERE code_sha256 = $1`, hashAppToken(in.Code)).Scan(&codeID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		badCode()
		return
	}
	if err != nil {
		serverErr(err)
		return
	}
	// Erst die Person, dann den Code sperren – dieselbe Reihenfolge wie endAppDevices und AppSetupCodeWeb.
	var first, last, username, role, deptID string
	var person bool
	err = tx.QueryRow(ctx, `SELECT first_name, last_name, username, role, COALESCE(department_id::text, ''), active AND NOT is_system_user AND NOT is_bot
		FROM users WHERE id = $1::uuid FOR SHARE`, userID).Scan(&first, &last, &username, &role, &deptID, &person)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		serverErr(err)
		return
	}
	if err != nil || !person {
		badCode()
		return
	}
	// Gilt nicht mehr, wenn inzwischen alle Anmeldungen der Person beendet sind (Kennwort geändert, Ersatzcode …).
	var mfa, open bool
	var usedKey, usedReq string
	err = tx.QueryRow(ctx, `SELECT c.mfa, c.used_at IS NULL AND c.expires_at > clock_timestamp(), COALESCE(c.key_fingerprint, ''), COALESCE(c.request_id::text, '')
		FROM app_setup_codes c JOIN users u ON u.id = c.user_id
		WHERE c.id = $1::uuid AND (u.tokens_valid_after IS NULL OR c.created_at > u.tokens_valid_after) FOR UPDATE OF c`, codeID).Scan(&mfa, &open, &usedKey, &usedReq)
	if errors.Is(err, pgx.ErrNoRows) {
		badCode()
		return
	}
	if err != nil {
		serverErr(err)
		return
	}
	name := displayUserName(first, last, username)
	if !open {
		// Antwort ging verloren: dasselbe Telefon bekommt sie noch einmal, solange es nicht gesperrt ist.
		var active bool
		if usedKey == fp && usedReq != "" {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_devices WHERE request_id = $1::uuid AND key_fingerprint = $2 AND revoked_at IS NULL)`, usedReq, fp).Scan(&active); err != nil {
				serverErr(err)
				return
			}
		}
		if !active {
			badCode()
			return
		}
		done(usedReq, name)
		return
	}
	if !h.rbac.HasPermissionForUser(userID, role, permAppUse) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", msgAppSetupNoRight)
		return
	}
	// Hat das Telefon den Zugang schon angefragt, ist diese Anfrage damit erledigt (samt Ticket).
	var reqID string
	var ticketID *string
	err = tx.QueryRow(ctx, `UPDATE app_requests SET status = 'approved', decided_at = NOW(), decided_by = $2::uuid, name = $3, department_id = NULLIF($4, '')::uuid
		WHERE key_fingerprint = $1 AND status = 'pending' RETURNING id::text, ticket_id::text`, fp, userID, name, deptID).Scan(&reqID, &ticketID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `INSERT INTO app_requests (name, department_id, device_label, platform, app_version, public_key, key_fingerprint, status, decided_at, decided_by)
			VALUES ($1, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, 'approved', NOW(), $8::uuid) RETURNING id::text`,
			name, deptID, label, in.Platform, in.AppVersion, pubB64, fp, userID).Scan(&reqID)
	}
	if err != nil {
		serverErr(err)
		return
	}
	types := make([]string, 0, len(appAllowedTypes))
	for _, t := range appAllowedTypes {
		types = append(types, t.Key)
	}
	var devID string
	err = tx.QueryRow(ctx, `INSERT INTO app_devices (request_id, user_id, public_key, key_fingerprint, allowed_types, may_create, platform, app_version, label, approved_by, mfa)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::text[], $6, $7, $8, $9, $2::uuid, $10) RETURNING id::text`,
		reqID, userID, pubB64, fp, types, h.rbac.HasPermissionForUser(userID, role, permAppCreate), in.Platform, in.AppVersion, label, mfa).Scan(&devID)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" { // Schlüssel gehört schon zu einem Gerät: die App nimmt einen neuen, der Code gilt weiter
			appJSONErr(w, http.StatusConflict, "app_conflict", msgAppSetupRevoked)
			return
		}
		serverErr(err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE app_setup_codes SET used_at = clock_timestamp(), key_fingerprint = $2, request_id = $3::uuid WHERE id = $1::uuid`, codeID, fp, reqID); err != nil {
		serverErr(err)
		return
	}
	if ticketID != nil {
		// Eigener Abschnitt: Lässt sich das Ticket nicht schließen, scheitert daran nicht das Einrichten.
		err := pgx.BeginFunc(ctx, tx, func(sub pgx.Tx) error { return h.tickets.CloseTx(ctx, sub, *ticketID, appSystemUserID) })
		if database.IsRefusal(err) {
			ticketID = nil
		} else if err != nil {
			serverErr(err)
			return
		}
	}
	device := appPlatformName(in.Platform)
	if label != "" {
		device = label + " (" + device + ")"
	}
	if err := writeHistory(ctx, tx, "user", userID, "app_device_approved", "App-Gerät", "", device, "App-Gerät per QR-Code eingerichtet: "+device, userID); err != nil {
		serverErr(err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		serverErr(err)
		return
	}
	if ticketID != nil {
		h.tickets.AfterClose(ctx, *ticketID, appSystemUserID)
	}
	authLog(r, true, "app-einrichtung", username, userID, name, "")
	componentLog("app").Info().Str("request", reqID).Str("device", devID).Str("user", userID).Msg("app: gerät per qr-code eingerichtet")
	h.ssoNotifyPerson(ctx, userID, strings.Replace(msgAppSetupNewPhone, "%s", device, 1))
	done(reqID, name)
}
