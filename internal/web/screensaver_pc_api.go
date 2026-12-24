package web

// Bildschirmschoner Weg 2: Wege des Windows-Programms (cmd/pdh-schoner), Vertrag in internal/schoner.
//
//	POST /schoner/pc/koppeln    {code, name, version, os, prev_device_id, prev_secret} – PC mit Verteilcode koppeln
//	POST /schoner/pc/anmelden   {secret, version, os} – Gerätegeheimnis gegen den Schoner-Ausweis aus Weg 1 tauschen
//	POST /schoner/pc/abmelden   {secret} – der PC entfernt sich selbst (gesperrt mit Grund „selbst“)
//	GET  /schoner/pc/programm   signierte Programmdatei (nur mit PC-Ausweis, screensaver_pc_program.go)
//
// Alle Wege laufen ohne Sitzung (saverPublicPath) und setzen nie ein Cookie; der Ausweis steht nur im Körper der
// Anmeldung. Koppeln und Anmelden nur aus Netzen „innerhalb“ (Zone innen/server). Ein PC ist eine Zeile in
// terminal_devices mit client_kind = 'schoner-pc' am Systembenutzer seines Profils – Terminal-Wege nehmen sie nie an
// (deviceActiveSQL). Der Ausweis eines PCs nennt das Gerät als "pc-<Kennung>"; jede Anfrage unter /schoner prüft das
// Gerät (Zwischenspeicher 30 s, beim Sperren sofort vergessen).

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"pdh"
	"pdh/internal/devicesig"
	"pdh/internal/schoner"
)

const (
	saverPCDevicePrefix = "pc-"
	saverPCPassTTL      = time.Hour
	saverPCRenewAfter   = 30 * time.Minute
	// pcDeviceActiveSQL: wann ein PC gilt – nicht gesperrt, ein PC (nie ein Terminal), Benutzer aktiv und
	// Systembenutzer. Aliase d (terminal_devices) und u (users).
	pcDeviceActiveSQL = `d.revoked_at IS NULL AND d.client_kind = 'schoner-pc' AND u.active AND u.is_system_user`

	msgPCOutside = "Der Bildschirmschoner meldet sich nur im Firmennetz oder im Tailnet an."
	msgPCMirror  = "Dieser Server ist der Spiegel – bitte später erneut versuchen."
	msgPCLocked  = "Dieser PC wurde im PDH gesperrt. Bitte die IT fragen."
	msgPCRevoked = "Dieser PC ist nicht (mehr) gekoppelt."
)

// saverPCDevices: Sperr-Zwischenspeicher der PCs (höchstens 30 s alt).
var saverPCDevices = newDeviceCache(30 * time.Second)

// saverPCFail: Fehlerantwort im Vertrag des Programms (schoner.ErrorResponse), nie zwischengespeichert.
func saverPCFail(w http.ResponseWriter, status int, kind, msg string) {
	terminalJSON(w, status, schoner.ErrorResponse{Error: msg, Kind: kind})
}

// saverPCDecode liest genau ein JSON-Objekt (höchstens terminalAPIMaxBody, keine fremden Felder). false: Antwort
// ist geschrieben (415 ohne JSON, 400 sonst).
func saverPCDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	if !saverJSONRequest(r) {
		saverPCFail(w, http.StatusUnsupportedMediaType, "", "Erwartet wird JSON.")
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, terminalAPIMaxBody+1))
	if err != nil || len(body) > terminalAPIMaxBody {
		saverPCFail(w, http.StatusBadRequest, "", "Eingabe zu groß oder nicht lesbar.")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		saverPCFail(w, http.StatusBadRequest, "", "Ungültige Eingabe.")
		return false
	}
	return true
}

// saverPCText: freie Angabe des PCs (Version, Windows) gekürzt und ohne Steuerzeichen.
func saverPCText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	for utf8.RuneCountInString(s) > max {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}

// SaverPCPair: POST /schoner/pc/koppeln – PC mit einem Verteilcode koppeln (Aufgabe 4).
func (h *Handler) SaverPCPair(w http.ResponseWriter, r *http.Request) { h.saverPCPair(w, r, false) }

// SaverIDPair: POST /screensaver/v1/pair – Koppeln mit Geräteidentität (Pipinet): das Programm schickt seinen
// öffentlichen Schlüssel samt Besitzbeweis, bekommt Kennung, Namen und Zertifikat statt eines Geheimnisses.
func (h *Handler) SaverIDPair(w http.ResponseWriter, r *http.Request) { h.saverPCPair(w, r, true) }

func (h *Handler) saverPCPair(w http.ResponseWriter, r *http.Request, withID bool) {
	key := h.failKey(r)
	if terminalFailLimit.blocked(key, time.Now()) {
		saverPCFail(w, http.StatusTooManyRequests, "", msgPairBlocked)
		return
	}
	var in schoner.PairRequest
	if !saverPCDecode(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if err := validDeviceName(name); err != nil {
		saverPCFail(w, http.StatusBadRequest, "", err.Error())
		return
	}
	var pub ed25519.PublicKey
	if withID {
		var perr error
		if pub, perr = devicesig.ParsePublicKey(in.PublicKey); perr != nil || !devicesig.CheckProof(pub, "pair", "", in.PoP) {
			saverPCFail(w, http.StatusBadRequest, "", "Schlüssel oder Besitzbeweis ungültig.")
			return
		}
	}
	if !saverInside(h.requestOrigin(r)) {
		saverPCFail(w, http.StatusForbidden, "aussen", msgPCOutside)
		return
	}
	if h.Mirror().On {
		saverPCFail(w, http.StatusServiceUnavailable, "spiegel", msgPCMirror)
		return
	}
	code := normalizePairingCode(in.Code)
	failed := func() {
		terminalFailLimit.fail(key, time.Now())
		authLog(r, false, "schoner-pc-kopplung", "", "", "", "Verteilcode ungültig, abgelaufen oder zurückgezogen")
		saverPCFail(w, http.StatusUnprocessableEntity, "code", "Verteilcode ungültig oder abgelaufen.")
	}
	serverErr := func(err error) {
		componentLog("schoner").Error().Err(err).Msg("pc koppeln")
		saverPCFail(w, http.StatusInternalServerError, "", "Kopplung derzeit nicht möglich.")
	}
	if len(code) != pcCodeLen {
		failed()
		return
	}
	ctx := r.Context()
	var ca *pkiCA
	if withID {
		var cerr error
		if ca, cerr = h.pipinetLoadCA(ctx); cerr != nil {
			serverErr(cerr)
			return
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		serverErr(err)
		return
	}
	defer tx.Rollback(ctx)
	// Review Focus 2: höchstens max_uses Kopplungen, auch gleichzeitig – bedingtes Hochzählen in der Transaktion
	var profileID string
	err = tx.QueryRow(ctx, `UPDATE screensaver_pc_codes SET uses = uses + 1
		WHERE code_sha256 = $1 AND revoked_at IS NULL AND expires_at > NOW() AND uses < max_uses
		RETURNING profile_id::text`, hashPCCode(code)).Scan(&profileID)
	if errors.Is(err, pgx.ErrNoRows) {
		var full bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM screensaver_pc_codes
			WHERE code_sha256 = $1 AND revoked_at IS NULL AND expires_at > NOW() AND uses >= max_uses)`, hashPCCode(code)).Scan(&full); err != nil {
			serverErr(err)
			return
		}
		if full { // kein Fehlversuch: der Code war gültig
			saverPCFail(w, http.StatusConflict, "voll", "Der Verteilcode ist aufgebraucht. Bitte einen neuen erzeugen.")
			return
		}
		failed()
		return
	}
	if err != nil {
		serverErr(err)
		return
	}
	var profileName, sysUser, profileDept string
	var active bool
	err = tx.QueryRow(ctx, `SELECT p.name, p.system_user_id::text, u.active AND u.is_system_user, COALESCE(p.department_id::text, '')
		FROM screensaver_profiles p JOIN users u ON u.id = p.system_user_id WHERE p.id = $1::uuid FOR SHARE OF p`,
		profileID).Scan(&profileName, &sysUser, &active, &profileDept)
	if err != nil || !active {
		if err == nil {
			err = errors.New("schoner-benutzer des profils inaktiv")
		}
		serverErr(err)
		return
	}
	// Frühere Kopplung dieses PCs (z. B. nach der automatischen Sperre): nur PC-Zeilen, nur mit Kennung UND
	// Geheimnis. Eine von Hand gesperrte kommt nie von selbst zurück (403 locked, kein Fehlversuch).
	replaced, reuseIdentity := "", ""
	if prevDeviceUUIDRe.MatchString(in.PrevDeviceID) && ((in.PrevSecret != "" && len(in.PrevSecret) <= 256) || (withID && in.PrevProof != "")) {
		var stored, reason string
		err := tx.QueryRow(ctx, `SELECT secret_sha256, COALESCE(revoked_reason, '') FROM terminal_devices
			WHERE id = $1::uuid AND client_kind = 'schoner-pc' FOR UPDATE`, strings.ToLower(in.PrevDeviceID)).Scan(&stored, &reason)
		// Beweis der früheren Kopplung: altes Geheimnis oder (Pipinet) Signatur mit dem Schlüssel der früheren Identität
		proven := err == nil && in.PrevSecret != "" && subtle.ConstantTimeCompare([]byte(stored), []byte(hashDeviceSecret(in.PrevSecret))) == 1
		if err == nil && !proven && withID && in.PrevProof != "" {
			var iid string
			var cur, prev []byte
			var prevUntil *time.Time
			qerr := tx.QueryRow(ctx, `SELECT id::text, pub_cur, pub_prev, prev_valid_until FROM device_identities
				WHERE ref_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, strings.ToLower(in.PrevDeviceID)).Scan(&iid, &cur, &prev, &prevUntil)
			if qerr == nil {
				pd := devicesig.PrevBinding(in.PrevDeviceID, devicesig.Fingerprint(pub), in.Code)
				if devicesig.CheckProof(ed25519.PublicKey(cur), "prev", pd, in.PrevProof) ||
					(prev != nil && prevUntil != nil && time.Now().Before(*prevUntil) && devicesig.CheckProof(ed25519.PublicKey(prev), "prev", pd, in.PrevProof)) {
					proven, reuseIdentity = true, iid
				}
			} else if !errors.Is(qerr, pgx.ErrNoRows) {
				serverErr(qerr)
				return
			}
		}
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			serverErr(err)
			return
		case proven:
			if reason == "hand" {
				authLog(r, false, "schoner-pc-kopplung", "", "", name, "PC von Hand gesperrt")
				saverPCFail(w, http.StatusForbidden, schoner.ErrCodeLocked, msgPCLocked)
				return
			}
			replaced = strings.ToLower(in.PrevDeviceID)
		}
	}
	// Sichere Vorgabe (Frage an den Anwender offen): Ein von Hand gesperrter PC kommt auch über denselben
	// Rechnernamen nicht zurück – gleich in welchem Profil. Die Sperre hebt nur das Entfernen in der PC-Liste auf.
	var nameLocked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM terminal_devices WHERE client_kind = 'schoner-pc'
		AND revoked_reason = 'hand' AND lower(btrim(name)) = lower($1) AND id::text <> $2)`, name, replaced).Scan(&nameLocked); err != nil {
		serverErr(err)
		return
	}
	if nameLocked {
		authLog(r, false, "schoner-pc-kopplung", "", "", name, "Rechnername von Hand gesperrt")
		saverPCFail(w, http.StatusForbidden, schoner.ErrCodeLocked, msgPCLocked)
		return
	}
	if replaced != "" {
		// Identitäten des ersetzten PCs, die nicht weitergeführt werden, enden mit ihm (nie verwaist gültig)
			if _, err := tx.Exec(ctx, `WITH r AS (UPDATE device_identities SET revoked_at = NOW(), revoked_reason = 'ersetzt'
					WHERE ref_id = $1::uuid AND revoked_at IS NULL AND ($2 = '' OR id::text <> $2) RETURNING id)
				INSERT INTO device_identity_events (identity_id, event, note) SELECT id, 'gesperrt', 'ersetzt' FROM r`, replaced, reuseIdentity); err != nil {
				serverErr(err)
				return
			}
			if err := deleteTerminalDeviceTx(ctx, tx, replaced); err != nil {
			serverErr(err)
			return
		}
	}
	secret, err := newDeviceSecret()
	if err != nil {
		serverErr(err)
		return
	}
	var devID string
	if err := tx.QueryRow(ctx, `INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind, client_version, client_os, last_seen_at)
		VALUES ($1::uuid, $2, $3, 'schoner-pc', $4, NULLIF($5, ''), NOW()) RETURNING id::text`,
		sysUser, name, hashDeviceSecret(secret), saverPCText(in.Version, 40), saverPCText(in.OS, 120)).Scan(&devID); err != nil {
		serverErr(err)
		return
	}
	resp := schoner.PairResponse{DeviceID: devID, Secret: secret, Profile: profileName}
	if withID {
		// Das Gerät hat keinen Geheimtext: der zufällige Wert in der Zeile bleibt unbekannt (alter Anmeldeweg unmöglich)
		out, err := h.issueIdentityTx(ctx, tx, ca, identityIn{Art: "schoner-pc", Label: name, RefID: devID, DeptID: profileDept, Pub: pub, ReuseID: reuseIdentity}, time.Now())
		if errors.Is(err, errIdentityName) {
				saverPCFail(w, http.StatusConflict, "name", "Für diesen Rechnernamen ist kein Gerätename mehr frei. Bitte den PC umbenennen.")
				return
			}
			if errors.Is(err, errIdentityLocked) {
			saverPCFail(w, http.StatusForbidden, schoner.ErrCodeLocked, msgPCLocked)
			return
		}
		if err != nil {
			serverErr(err)
			return
		}
		resp = schoner.PairResponse{DeviceID: devID, Profile: profileName, IdentityID: out.ID, Name: out.Name,
			CertPEM: string(out.CertPEM), CAPEM: string(ca.CertPEM), ExpiresAt: out.ExpiresAt.Unix()}
	}
	if err := tx.Commit(ctx); err != nil {
		serverErr(err)
		return
	}
	h.devDir.touch() // nach dem Commit: das neue Gerät sofort im Verzeichnis
	if replaced != "" {
		saverPCDevices.forget(replaced)
	}
	msg := "PC mit Verteilcode gekoppelt"
	if replaced != "" {
		msg = "PC neu gekoppelt (ersetzt die frühere Kopplung)"
	}
	if withID {
		msg += " (Geräteidentität)"
	}
	h.addHistory(ctx, "screensaver_profile", profileID, "pc_paired", "", "", name, msg, "")
	authLog(r, true, "schoner-pc-kopplung", "", sysUser, name, "")
	terminalJSON(w, http.StatusOK, resp)
}

// pcDeviceRow: ein PC, gefunden über sein Geheimnis.
type pcDeviceRow struct {
	ID, UserID, Name, Reason, Version, OS string
	Revoked, UserOK                       bool
	LastSeen                              *time.Time
}

func (h *Handler) pcDeviceBySecret(ctx context.Context, secret string) (pcDeviceRow, bool, error) {
	var d pcDeviceRow
	if secret == "" || len(secret) > 256 {
		return d, false, nil
	}
	err := h.db.QueryRow(ctx, `SELECT d.id::text, d.user_id::text, d.name, COALESCE(d.revoked_reason, ''), d.client_version,
			COALESCE(d.client_os, ''), d.revoked_at IS NOT NULL, u.active AND u.is_system_user, d.last_seen_at
		FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE d.secret_sha256 = $1 AND d.client_kind = 'schoner-pc'`, hashDeviceSecret(secret)).Scan(
		&d.ID, &d.UserID, &d.Name, &d.Reason, &d.Version, &d.OS, &d.Revoked, &d.UserOK, &d.LastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

// pcDeviceByID: Benutzer eines PCs und ob er gilt (für saverPCDevices). Unbekannt = nicht aktiv, ohne Fehler.
func (h *Handler) pcDeviceByID(ctx context.Context, id string) (userID string, active bool, err error) {
	if h.db == nil {
		return "", false, errors.New("keine Datenbank")
	}
	err = h.db.QueryRow(ctx, `SELECT d.user_id::text, (`+pcDeviceActiveSQL+`)
		FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE d.id = $1::uuid AND d.client_kind = 'schoner-pc'`, id).Scan(&userID, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return userID, active, nil
}

// saverPCProfile: Profil eines PCs (über den Systembenutzer seiner Kopplung), ok = false, wenn der PC nicht
// (mehr) gilt. Umhängen auf ein anderes Profil wirkt mit derselben Kennung (nach höchstens 30 s, sofort mit forget).
func (h *Handler) saverPCProfile(ctx context.Context, devID string) (saverProfile, bool, error) {
	if !slideUUIDRe.MatchString(devID) {
		return saverProfile{}, false, nil
	}
	uid, active, err := saverPCDevices.lookup(ctx, devID, h.pcDeviceByID)
	if err != nil || !active {
		return saverProfile{}, false, err
	}
	p, err := scanSaverProfile(h.db.QueryRow(ctx, saverProfileSelect+` WHERE p.system_user_id = $1::uuid`, uid))
	if errors.Is(err, pgx.ErrNoRows) {
		return saverProfile{}, false, nil
	}
	if err != nil {
		return saverProfile{}, false, err
	}
	return p, true, nil
}

// saverPassProfile: Profil zum Ausweis – PC ("pc-<Kennung>") über saverPCProfile, sonst wie Weg 1 (Browser-Gerät
// oder Vorgabe). ok = false: der PC gilt nicht mehr (Aufrufer antworten 401 bzw. zeigen Uhr und Logo).
func (h *Handler) saverPassProfile(ctx context.Context, p saverPass) (saverProfile, bool, error) {
	if dev, isPC := strings.CutPrefix(p.Device, saverPCDevicePrefix); isPC {
		return h.saverPCProfile(ctx, dev)
	}
	prof, _, err := h.saverProfileForDevice(ctx, p.Device)
	return prof, err == nil, err
}

// saverAllowPrefixes: zusätzliche Adress-Anfänge für das Programm – die https-Ursprünge der Website-Folien des
// Schoner-Dokuments (frame-src ohne 'self'), nie der eigene Server.
func saverAllowPrefixes(frameCSP, ownHost string) []string {
	own := strings.ToLower(ownHost)
	if h, _, err := net.SplitHostPort(own); err == nil {
		own = h
	}
	out := []string{}
	for _, tok := range strings.Fields(strings.TrimPrefix(frameCSP, "frame-src")) {
		u, err := url.Parse(tok)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
			u.RawQuery != "" || u.Fragment != "" || strings.EqualFold(u.Hostname(), own) {
			continue
		}
		out = append(out, "https://"+strings.ToLower(u.Host))
	}
	return out
}

// SaverPCLogin: POST /schoner/pc/anmelden – Gerätegeheimnis gegen den Schoner-Ausweis (Aufgabe 5).
func (h *Handler) SaverPCLogin(w http.ResponseWriter, r *http.Request) {
	key := h.failKey(r)
	if terminalFailLimit.blocked(key, time.Now()) {
		saverPCFail(w, http.StatusTooManyRequests, "", msgPairBlocked)
		return
	}
	var in schoner.LoginRequest
	if !saverPCDecode(w, r, &in) {
		return
	}
	origin := h.requestOrigin(r)
	zone := origin.Zone()
	if !saverInside(origin) {
		saverPCFail(w, http.StatusForbidden, "aussen", msgPCOutside)
		return
	}
	ctx := r.Context()
	if !h.currentSaverSettings(ctx).On {
		saverPCFail(w, http.StatusConflict, "", "Der Bildschirmschoner ist im PDH ausgeschaltet.")
		return
	}
	serverErr := func(err error) {
		componentLog("schoner").Error().Err(err).Msg("pc anmelden")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Anmeldung derzeit nicht möglich.")
	}
	d, found, err := h.pcDeviceBySecret(ctx, strings.TrimSpace(in.Secret))
	if err != nil {
		serverErr(err)
		return
	}
	if found && d.Revoked && d.Reason == "hand" { // von Hand gesperrt: kein Fehlversuch, nie neu koppeln
		saverPCFail(w, http.StatusForbidden, schoner.ErrCodeLocked, msgPCLocked)
		return
	}
	if !found || d.Revoked || !d.UserOK {
		terminalFailLimit.fail(key, time.Now())
		authLog(r, false, "schoner-pc", "", "", "", "Geheimnis unbekannt, PC gesperrt oder Profil ungültig")
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	h.saverPCIssuePass(w, r, d, in, zone)
}

// SaverIDLogin: POST /screensaver/v1/login – signierte Anmeldung eines PCs mit Geräteidentität (Pipinet). Gilt
// unabhängig vom Netzort (die Identität ist der Beweis, nicht die Adresse); es entsteht nur der Schoner-Ausweis des
// Geräts, nie eine Anmeldung einer Person. Am Spiegel erlaubt (nur lesend).
func (h *Handler) SaverIDLogin(w http.ResponseWriter, r *http.Request) {
	ident := devicesig.FromContext(r.Context())
	if ident == nil || ident.Art != "schoner-pc" || ident.RefID == "" {
		saverPCFail(w, http.StatusUnauthorized, "unbekannt", "Gerät nicht erkannt.")
		return
	}
	var in schoner.LoginRequest
	if !saverPCDecode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if !h.currentSaverSettings(ctx).On {
		saverPCFail(w, http.StatusConflict, "", "Der Bildschirmschoner ist im PDH ausgeschaltet.")
		return
	}
	var d pcDeviceRow
	err := h.db.QueryRow(ctx, `SELECT d.id::text, d.user_id::text, d.name, COALESCE(d.revoked_reason, ''), d.client_version,
			COALESCE(d.client_os, ''), d.revoked_at IS NOT NULL, u.active AND u.is_system_user, d.last_seen_at
		FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE d.id = $1::uuid AND d.client_kind = 'schoner-pc'`, ident.RefID).Scan(
		&d.ID, &d.UserID, &d.Name, &d.Reason, &d.Version, &d.OS, &d.Revoked, &d.UserOK, &d.LastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("pc anmelden (identität)")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Anmeldung derzeit nicht möglich.")
		return
	}
	if d.Revoked && d.Reason == "hand" {
		saverPCFail(w, http.StatusForbidden, schoner.ErrCodeLocked, msgPCLocked)
		return
	}
	if d.Revoked || !d.UserOK {
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	if !h.Mirror().On {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		if _, err := h.db.Exec(sctx, `UPDATE device_identities SET last_seen_at = NOW() WHERE id = $1::uuid`, ident.ID); err != nil {
			componentLog("pipinet").Warn().Err(err).Msg("identität: zuletzt gesehen nicht geschrieben")
		}
		cancel()
	}
	// Die Identität ist der Beweis, nicht die Adresse: das Gerät gilt als „innen“ (Entwurf Abschnitt ID-2)
	h.saverPCIssuePass(w, r, d, in, "innen")
}

// SaverIDLogout: POST /screensaver/v1/logout – der PC entfernt sich selbst (signiert); Identität und Zeile werden
// gesperrt (Grund „selbst“). Ein von Hand gesperrter PC bleibt gesperrt.
func (h *Handler) SaverIDLogout(w http.ResponseWriter, r *http.Request) {
	ident := devicesig.FromContext(r.Context())
	if ident == nil || ident.Art != "schoner-pc" || ident.RefID == "" {
		saverPCFail(w, http.StatusUnauthorized, "unbekannt", "Gerät nicht erkannt.")
		return
	}
	if h.Mirror().On {
		saverPCFail(w, http.StatusServiceUnavailable, "spiegel", msgPCMirror)
		return
	}
	ctx := r.Context()
	var uid, name string
	err := h.db.QueryRow(ctx, `UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'selbst'
		WHERE id = $1::uuid AND client_kind = 'schoner-pc' AND revoked_at IS NULL RETURNING user_id::text, name`, ident.RefID).Scan(&uid, &name)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("schoner").Error().Err(err).Msg("pc abmelden (identität)")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Abmelden derzeit nicht möglich.")
		return
	}
	saverPCDevices.forget(ident.RefID)
	if _, err := h.revokeIdentity(ctx, ident.ID, "selbst", ""); err != nil {
		componentLog("pipinet").Error().Err(err).Msg("abmelden: identität sperren")
	}
	if uid != "" {
		if pid := h.saverProfileIDOfUser(ctx, uid); pid != "" {
			h.addHistory(ctx, "screensaver_profile", pid, "pc_removed_self", "", name, "", "PC hat sich selbst entkoppelt", "")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// SaverIDUpgrade: POST /screensaver/v1/upgrade – ein PC mit altem Geheimnis holt sich eine Identität. Das alte
// Geheimnis wird dabei unbrauchbar gemacht (neue zufällige Prüfsumme); nur aus dem Firmennetz (das alte Geheimnis
// allein ist ein schwächerer Beweis).
func (h *Handler) SaverIDUpgrade(w http.ResponseWriter, r *http.Request) {
	key := h.failKey(r)
	if terminalFailLimit.blocked(key, time.Now()) {
		saverPCFail(w, http.StatusTooManyRequests, "", msgPairBlocked)
		return
	}
	var in schoner.UpgradeRequest
	if !saverPCDecode(w, r, &in) {
		return
	}
	if !saverInside(h.requestOrigin(r)) {
		saverPCFail(w, http.StatusForbidden, "aussen", msgPCOutside)
		return
	}
	if h.Mirror().On {
		saverPCFail(w, http.StatusServiceUnavailable, "spiegel", msgPCMirror)
		return
	}
	pub, perr := devicesig.ParsePublicKey(in.PublicKey)
	if perr != nil || !devicesig.CheckProof(pub, "upgrade", "", in.PoP) {
		saverPCFail(w, http.StatusBadRequest, "", "Schlüssel oder Besitzbeweis ungültig.")
		return
	}
	ctx := r.Context()
	d, found, err := h.pcDeviceBySecret(ctx, strings.TrimSpace(in.Secret))
	if err != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	if !found || d.Revoked || !d.UserOK {
		terminalFailLimit.fail(key, time.Now())
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	ca, err := h.pipinetLoadCA(ctx)
	if err != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	var dept string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(p.department_id::text, '') FROM screensaver_profiles p WHERE p.system_user_id = $1::uuid`, d.UserID).Scan(&dept)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Zeile des PCs sperren und unter der Sperre erneut prüfen (nicht inzwischen gesperrt, entfernt oder anders
	// umgestellt): zwei gleichzeitige Nachrüstungen oder ein gleichzeitiges Sperren können sich nicht überholen.
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM terminal_devices WHERE id = $1::uuid AND client_kind = 'schoner-pc'
		AND revoked_at IS NULL AND secret_sha256 = $2 FOR UPDATE`, d.ID, hashDeviceSecret(strings.TrimSpace(in.Secret))).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
			return
		}
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	var have bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_identities WHERE ref_id = $1::uuid AND revoked_at IS NULL)`, d.ID).Scan(&have); err != nil || have {
		saverPCFail(w, http.StatusConflict, "", "Dieser PC hat schon eine Identität.")
		return
	}
	dead, err := newDeviceSecret() // das alte Geheimnis gilt nicht mehr; der Wert wird nirgends ausgegeben
	if err != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	out, err := h.issueIdentityTx(ctx, tx, ca, identityIn{Art: "schoner-pc", Label: d.Name, RefID: d.ID, DeptID: dept, Pub: pub}, time.Now())
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE terminal_devices SET secret_sha256 = $2 WHERE id = $1::uuid AND client_kind = 'schoner-pc'`, d.ID, hashDeviceSecret(dead))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("pipinet").Error().Err(err).Msg("pc: identität nachrüsten")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Derzeit nicht möglich.")
		return
	}
	h.devDir.touch() // nach dem Commit: das neue Gerät sofort im Verzeichnis
	terminalJSON(w, http.StatusOK, schoner.PairResponse{DeviceID: d.ID, IdentityID: out.ID, Name: out.Name,
		CertPEM: string(out.CertPEM), CAPEM: string(ca.CertPEM), ExpiresAt: out.ExpiresAt.Unix()})
}

// saverPCIssuePass: gemeinsamer Schluss beider Anmeldewege – Profil des PCs, Ausweis, Antwort, „zuletzt gesehen“.
func (h *Handler) saverPCIssuePass(w http.ResponseWriter, r *http.Request, d pcDeviceRow, in schoner.LoginRequest, zone string) {
	ctx := r.Context()
	serverErr := func(err error) {
		componentLog("schoner").Error().Err(err).Msg("pc anmelden")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Anmeldung derzeit nicht möglich.")
	}
	saverPCDevices.forget(d.ID) // frisch gelesen: der Zwischenspeicher soll nicht älter sein als diese Anmeldung
	p, ok, err := h.saverPCProfile(ctx, d.ID)
	if err != nil {
		serverErr(err)
		return
	}
	if !ok {
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	exp := time.Now().Add(saverPCPassTTL)
	pass, err := h.issueSaverPass(saverPass{Device: saverPCDevicePrefix + d.ID, Exp: exp})
	if err != nil {
		serverErr(err)
		return
	}
	out := schoner.LoginResponse{Pass: pass, Exp: exp.Unix(), RenewAfter: int(saverPCRenewAfter / time.Second),
		Profile: p.Name, Server: pdh.Version(), Allow: []string{}}
	if e, err := h.saverDoc(ctx, p, zone); err == nil {
		out.Allow = saverAllowPrefixes(e.frameCSP, r.Host)
	} else {
		componentLog("schoner").Warn().Err(err).Msg("pc anmelden: folienquellen")
	}
	out.Program = h.saverPCProgramInfo(ctx)
	version, osInfo := saverPCText(in.Version, 40), saverPCText(in.OS, 120)
	if !h.Mirror().On && (d.LastSeen == nil || time.Since(*d.LastSeen) >= saverSeenEvery || d.Version != version || d.OS != osInfo) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		if _, err := h.db.Exec(sctx, `UPDATE terminal_devices SET last_seen_at = NOW(), client_version = $2, client_os = NULLIF($3, '')
			WHERE id = $1::uuid AND revoked_at IS NULL`, d.ID, version, osInfo); err != nil {
			componentLog("schoner").Warn().Err(err).Msg("pc: zuletzt gesehen nicht geschrieben")
		}
		cancel()
	}
	terminalJSON(w, http.StatusOK, out)
}

// SaverPCLogout: POST /schoner/pc/abmelden – der PC entfernt sich selbst („Entkoppeln“ im Programm). Ein von Hand
// gesperrter PC bleibt gesperrt (403 locked, Zeile bleibt mit ihrem Grund).
func (h *Handler) SaverPCLogout(w http.ResponseWriter, r *http.Request) {
	key := h.failKey(r)
	if terminalFailLimit.blocked(key, time.Now()) {
		saverPCFail(w, http.StatusTooManyRequests, "", msgPairBlocked)
		return
	}
	var in schoner.LoginRequest
	if !saverPCDecode(w, r, &in) {
		return
	}
	if h.Mirror().On {
		saverPCFail(w, http.StatusServiceUnavailable, "spiegel", msgPCMirror)
		return
	}
	ctx := r.Context()
	d, found, err := h.pcDeviceBySecret(ctx, strings.TrimSpace(in.Secret))
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("pc abmelden")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Abmelden derzeit nicht möglich.")
		return
	}
	if !found {
		terminalFailLimit.fail(key, time.Now())
		saverPCFail(w, http.StatusUnauthorized, "gesperrt", msgPCRevoked)
		return
	}
	if d.Revoked && d.Reason == "hand" {
		saverPCFail(w, http.StatusForbidden, schoner.ErrCodeLocked, msgPCLocked)
		return
	}
	if !d.Revoked {
		tag, err := h.db.Exec(ctx, `UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'selbst'
			WHERE id = $1::uuid AND revoked_at IS NULL`, d.ID)
		if err != nil {
			componentLog("schoner").Error().Err(err).Msg("pc abmelden")
			saverPCFail(w, http.StatusServiceUnavailable, "", "Abmelden derzeit nicht möglich.")
			return
		}
		saverPCDevices.forget(d.ID)
		if tag.RowsAffected() > 0 {
			if pid := h.saverProfileIDOfUser(ctx, d.UserID); pid != "" {
				h.addHistory(ctx, "screensaver_profile", pid, "pc_removed_self", "", d.Name, "", "PC hat sich selbst entkoppelt", "")
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// saverPCStaleDays: ein PC ohne Kontakt so lange wird automatisch gesperrt (Grund „ohne-kontakt“). Er koppelt sich
// beim nächsten Start mit einem gültigen Verteilcode selbst neu (prev_device_id), anders als nach einer Sperre von Hand.
const saverPCStaleDays = 180

// lockStalePCs sperrt PCs ohne Kontakt seit saverPCStaleDays (Nachtlauf, nie am Spiegel). Liefert die Anzahl.
func (h *Handler) lockStalePCs(ctx context.Context) (int, error) {
	if h.db == nil || h.Mirror().On {
		return 0, nil
	}
	rows, err := h.db.Query(ctx, `WITH t AS (UPDATE terminal_devices SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt'
		WHERE client_kind = 'schoner-pc' AND revoked_at IS NULL
		  AND COALESCE(last_seen_at, created_at) < NOW() - make_interval(days => $1)
		RETURNING id),
			i AS (UPDATE device_identities SET revoked_at = NOW(), revoked_reason = 'ohne-kontakt'
				WHERE ref_id IN (SELECT id FROM t) AND revoked_at IS NULL RETURNING id),
			e AS (INSERT INTO device_identity_events (identity_id, event, note) SELECT id, 'gesperrt', 'ohne-kontakt' FROM i)
			SELECT id::text FROM t`, saverPCStaleDays)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		saverPCDevices.forget(id)
	}
	return len(ids), nil
}

// saverPCNightly: Nachtlauf des Bildschirmschoners für Windows – alte PCs sperren, Programmdatei (neu) signieren.
// Fehlt etwas zum Signieren (Zertifikat, Werkzeug, Serverbau), bleibt es still; die Seite nennt es.
func (h *Handler) saverPCNightly(ctx context.Context) {
	if n, err := h.lockStalePCs(ctx); err != nil {
		componentLog("schoner").Error().Err(err).Msg("pcs ohne kontakt sperren")
	} else if n > 0 {
		componentLog("schoner").Info().Int("anzahl", n).Msg("pcs ohne kontakt gesperrt")
	}
	if _, err := h.ensureSignedPCProgram(ctx, ""); err != nil &&
		!errors.Is(err, errPCNoBuild) && !errors.Is(err, errPCNoRecord) && !errors.Is(err, errPCNoCodeSign) && !errors.Is(err, errPCNoTool) {
		componentLog("schoner").Error().Err(err).Msg("programmdatei signieren")
	}
}

// saverProfileIDOfUser: Profil eines Schoner-Systembenutzers ("" = keins).
func (h *Handler) saverProfileIDOfUser(ctx context.Context, uid string) string {
	var id string
	_ = h.db.QueryRow(ctx, `SELECT id::text FROM screensaver_profiles WHERE system_user_id = $1::uuid`, uid).Scan(&id)
	return id
}

// saverPCSeenLabel: „zuletzt gesehen“ für die Liste.
func saverPCSeenLabel(t *time.Time) string {
	if t == nil {
		return "nie"
	}
	return t.Local().Format("02.01.2006 15:04")
}
