package web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Öffentliche Kopplungs-API des Anlagenterminals (TP0b):
//   POST /api/terminal/v1/pair    Einmalcode gegen Geräte-Geheimnis tauschen
//   GET  /api/terminal/v1/device  Gerätezustand (gekoppelt / gesperrt)

const (
	terminalAPIMaxBody = 4096
	msgPairInvalid     = "Kopplungscode ungültig oder abgelaufen"
	msgPairBlocked     = "Zu viele Fehlversuche, bitte später erneut versuchen"
	msgDeviceInvalid   = "Gerät nicht gekoppelt oder gesperrt"
)

// failLimiter sperrt eine Quelle nach max Fehlversuchen innerhalb von per.
// Nur Fehlversuche werden gezählt; der Speicher liegt im Prozess.
type failLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
	max  int
	per  time.Duration

	lastClean time.Time
}

func newFailLimiter(max int, per time.Duration) *failLimiter {
	return &failLimiter{hits: map[string][]time.Time{}, max: max, per: per}
}

// terminalFailLimit gilt gemeinsam für /api/terminal/v1/pair, /device und /terminal/geraet.
var terminalFailLimit = newFailLimiter(5, 5*time.Minute)

func (l *failLimiter) recent(key string, now time.Time) []time.Time {
	hs := l.hits[key]
	i := 0
	for i < len(hs) && !hs[i].After(now.Add(-l.per)) {
		i++
	}
	hs = hs[i:]
	if len(hs) == 0 {
		delete(l.hits, key)
	} else {
		l.hits[key] = hs
	}
	return hs
}

func (l *failLimiter) blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(key, now)) >= l.max
}

func (l *failLimiter) fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	hs := append(l.recent(key, now), now)
	l.hits[key] = hs
	if len(l.hits) > 10000 && now.Sub(l.lastClean) > 10*time.Second { // Speicher begrenzen: abgelaufene Quellen entfernen, höchstens alle 10 s
		l.lastClean = now
		for k := range l.hits {
			l.recent(k, now)
		}
	}
}

// limiterKey kürzt IPv6-Adressen auf das /64-Präfix; IPv4 bleibt unverändert.
func limiterKey(ip string) string {
	p := net.ParseIP(ip)
	if p == nil || p.To4() != nil {
		return ip
	}
	return p.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// terminalFailKey: Absender für die Bremse von Koppeln, Statusabfrage und Geräteanmeldung. Über den Tunnel kommt jede Anfrage von
// 127.0.0.1: Geprüfte Cloudflare-Geräte zählen je Gerät oder Person, alle anderen je wirklicher Adresse.
func terminalFailKey(r *http.Request) string {
	if v, ok := warpVisitOf(r); ok {
		if v.Device != "" {
			return "terminal:" + strings.ToLower(v.Device)
		}
		return "person:" + strings.ToLower(v.Email)
	}
	if a, _ := originAddr(r); a.IsValid() {
		return limiterKey(a.String())
	}
	return "unbekannt"
}

// terminalPairKeys: Beim Koppeln zählt zusätzlich alles gemeinsam, was über Cloudflare oder einen Proxy kommt. Kopplungscodes sind
// kurz; wer viele Adressen hat, bekommt dadurch nicht mehr Versuche. Gekoppelte Terminals und das direkte Netz trifft das nicht.
func terminalPairKeys(r *http.Request) []string {
	keys := []string{terminalFailKey(r)}
	switch _, via := originAddr(r); via {
	case viaDirect:
	case viaCloudflare, viaWarp:
		keys = append(keys, "koppeln:cloudflare")
	default:
		keys = append(keys, "koppeln:proxy")
	}
	return keys
}

// validDeviceName: 1–120 Zeichen, keine Steuer-, Format- oder Trennzeichen
// (Unicode Cc, Cf, Zl, Zp).
func validDeviceName(s string) error {
	n := utf8.RuneCountInString(s)
	if strings.TrimSpace(s) == "" || n > 120 {
		return errors.New("Der Gerätename muss 1 bis 120 Zeichen lang sein")
	}
	for _, r := range s {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return errors.New("Der Gerätename enthält unzulässige Zeichen")
		}
	}
	return nil
}

func terminalJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func terminalJSONErr(w http.ResponseWriter, status int, msg string) {
	terminalJSON(w, status, map[string]string{"error": msg})
}

func displayUserName(first, last, username string) string {
	if n := strings.TrimSpace(first + " " + last); n != "" {
		return n
	}
	return username
}

// TerminalPairAPI: POST /api/terminal/v1/pair {"code":"…","name":"…"}.
func (h *Handler) TerminalPairAPI(w http.ResponseWriter, r *http.Request) {
	keys := terminalPairKeys(r)
	if slices.ContainsFunc(keys, func(k string) bool { return terminalFailLimit.blocked(k, time.Now()) }) {
		terminalJSONErr(w, http.StatusTooManyRequests, msgPairBlocked)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, terminalAPIMaxBody+1))
	if err != nil || len(body) > terminalAPIMaxBody {
		terminalJSONErr(w, http.StatusUnprocessableEntity, "Eingabe zu groß oder nicht lesbar")
		return
	}
	var in struct {
		Code string `json:"code"`
		Name string `json:"name"`
		// Previous: freiwillig, Umzug eines schon gekoppelten Geräts (siehe movePreviousDevice).
		// Als Rohwert gelesen, damit eine falsch geformte Angabe die Kopplung nie verhindert.
		Previous json.RawMessage `json:"previous"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		terminalJSONErr(w, http.StatusUnprocessableEntity, "Ungültige Eingabe")
		return
	}
	name := strings.TrimSpace(in.Name)
	if err := validDeviceName(name); err != nil {
		terminalJSONErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	code := normalizePairingCode(in.Code)
	if code == "" {
		terminalJSONErr(w, http.StatusUnprocessableEntity, "Kopplungscode fehlt")
		return
	}
	failed := func() {
		for _, k := range keys {
			terminalFailLimit.fail(k, time.Now())
		}
		authLog(r, false, "terminal-kopplung", "", "", "", "Code ungültig, abgelaufen oder benutzt")
		terminalJSONErr(w, http.StatusUnprocessableEntity, msgPairInvalid)
	}
	serverErr := func(err error) {
		componentLog("terminal").Error().Err(err).Msg("kopplung fehlgeschlagen")
		terminalJSONErr(w, http.StatusInternalServerError, "Kopplung derzeit nicht möglich")
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		serverErr(err)
		return
	}
	defer tx.Rollback(ctx)

	var userID string
	var paired2FA bool // Code kam aus einer Sitzung mit zweitem Faktor
	err = tx.QueryRow(ctx, `UPDATE terminal_pairing_codes SET used_at = NOW()
		WHERE code_sha256 = $1 AND used_at IS NULL AND expires_at > NOW()
		RETURNING user_id::text, mfa`, hashPairingCode(code)).Scan(&userID, &paired2FA)
	if errors.Is(err, pgx.ErrNoRows) {
		failed()
		return
	}
	if err != nil {
		serverErr(err)
		return
	}
	var first, last, username string
	var active, system bool
	err = tx.QueryRow(ctx, `SELECT first_name, last_name, username, active, is_system_user
		FROM users WHERE id = $1::uuid`, userID).Scan(&first, &last, &username, &active, &system)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		serverErr(err)
		return
	}
	if err != nil || !active || !system {
		failed() // Rollback gibt den Code wieder frei
		return
	}
	secret, err := newDeviceSecret()
	if err != nil {
		serverErr(err)
		return
	}
	moved, err := movePreviousDevice(ctx, tx, in.Previous)
	if err != nil {
		serverErr(err)
		return
	}
	var devID string
	if err = tx.QueryRow(ctx, `INSERT INTO terminal_devices (user_id, name, secret_sha256, mfa)
		VALUES ($1::uuid, $2, $3, $4) RETURNING id::text`, userID, name, hashDeviceSecret(secret), paired2FA).Scan(&devID); err != nil {
		serverErr(err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		serverErr(err)
		return
	}
	display := displayUserName(first, last, username)
	authLog(r, true, "terminal-kopplung", username, userID, display, "")
	h.addHistory(ctx, "user", userID, "terminal_paired", "", "", name, "", "")
	componentLog("terminal").Info().Str("device", devID).Str("user", userID).Msg("gerät gekoppelt")
	out := map[string]any{"device_id": devID, "secret": secret, "user": display}
	if moved != nil {
		out["moved"] = true
		h.finishTerminalMove(ctx, moved, userID, display)
	}
	terminalJSON(w, http.StatusOK, out)
}

// previousDevice ist der alte Eintrag eines umgezogenen Terminals.
type previousDevice struct {
	ID, UserID, Name, UserName string
}

var prevDeviceUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// movePreviousDevice löscht in der Transaktion der Kopplung den alten Gerätesatz, wenn
// die freiwillige Angabe previous {"device_id","secret"} passt (Kennung und Geheimnis,
// gesperrt oder aktiv, beliebiger Benutzer; nur Terminals, nie ein Bildschirmschoner-PC). Fehlt die Angabe, ist sie falsch geformt
// oder passt sie nicht, geschieht nichts, ohne Fehler und ohne Unterschied in der
// Antwort: Es läuft immer dieselbe Abfolge von Anweisungen und der Hash wird in
// konstanter Zeit verglichen, damit die Angabe kein Orakel für vorhandene Kennungen ist.
func movePreviousDevice(ctx context.Context, tx pgx.Tx, raw json.RawMessage) (*previousDevice, error) {
	var p struct {
		DeviceID string `json:"device_id"`
		Secret   string `json:"secret"`
	}
	valid := len(raw) > 0 && json.Unmarshal(raw, &p) == nil && prevDeviceUUIDRe.MatchString(p.DeviceID) &&
		p.Secret != "" && len(p.Secret) <= 256
	id := "00000000-0000-0000-0000-000000000000"
	want := hashDeviceSecret("")
	if valid {
		id, want = strings.ToLower(p.DeviceID), hashDeviceSecret(p.Secret)
	}
	var old previousDevice
	var stored, first, last, username string
	found := true
	err := tx.QueryRow(ctx, `SELECT d.id::text, d.user_id::text, d.name, d.secret_sha256,
		COALESCE(u.first_name, ''), COALESCE(u.last_name, ''), COALESCE(u.username, '')
		FROM terminal_devices d LEFT JOIN users u ON u.id = d.user_id
		WHERE d.id = $1::uuid AND d.client_kind = 'terminal' FOR UPDATE OF d`, id).Scan(&old.ID, &old.UserID, &old.Name, &stored, &first, &last, &username)
	if errors.Is(err, pgx.ErrNoRows) {
		found, stored = false, hashDeviceSecret("unbekannt")
	} else if err != nil {
		return nil, err
	}
	match := valid && found && subtle.ConstantTimeCompare([]byte(stored), []byte(want)) == 1
	if !match {
		// gleiche Anweisungen wie beim Löschen, ohne Wirkung
		if _, err := tx.Exec(ctx, `DELETE FROM terminal_pdh_sessions WHERE false`); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM terminal_devices WHERE false`); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err := deleteTerminalDeviceTx(ctx, tx, old.ID); err != nil {
		return nil, err
	}
	old.UserName = displayUserName(first, last, username)
	return &old, nil
}

// finishTerminalMove schreibt nach dem Commit den Verlauf an beiden Benutzern und
// beendet die offenen Kanäle des alten (das alte Gerät erhält danach 403).
func (h *Handler) finishTerminalMove(ctx context.Context, old *previousDevice, newUserID, newUserName string) {
	if old.UserID == newUserID {
		h.addHistory(ctx, "user", newUserID, "terminal_taken_over", "", old.Name, "", "Terminal "+old.Name+" neu gekoppelt (ersetzt das bisherige Gerät)", "")
	} else {
		h.addHistory(ctx, "user", old.UserID, "terminal_moved", "", old.Name, newUserName, "Terminal "+old.Name+" umgezogen zu "+newUserName, "")
		h.addHistory(ctx, "user", newUserID, "terminal_taken_over", "", "", old.Name, "Terminal "+old.Name+" übernommen von "+old.UserName, "")
	}
	h.forgetTerminalDevice(old.ID, old.UserID)
	componentLog("terminal").Info().Str("device", old.ID).Str("von", old.UserID).Str("nach", newUserID).Msg("gerät umgezogen")
}

// deviceByID liefert den Benutzer eines Geräts und ob die Kopplung noch gilt
// (nicht gesperrt, Benutzer aktiv und Terminal-Benutzer). Unbekannte Geräte
// sind nicht aktiv, ohne Fehler.
func (h *Handler) deviceByID(ctx context.Context, id string) (userID string, active bool, err error) {
	err = h.db.QueryRow(ctx, `SELECT d.user_id::text, (`+deviceActiveSQL+`)
		FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE d.id = $1::uuid`, id).Scan(&userID, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return userID, active, nil
}

// TerminalDeviceAPI: GET /api/terminal/v1/device mit Bearer-Geheimnis. Die freiwilligen Felder functions
// und theme (terminal_functions.go) sind hinzugefügt; ältere Terminals ignorieren sie.
func (h *Handler) TerminalDeviceAPI(w http.ResponseWriter, r *http.Request) {
	dev, ok := h.terminalBearer(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	// Lokaler Port (ab Terminal 0.4.6): fehlende Kopfzeile = Grundwert 8080 (NULL), ungültige lässt den Wert stehen.
	lpPort, lpSet := terminalLocalPortUpdate(r)
	// Verbindungsweg (X-Terminal-Route): fehlende Kopfzeile = LAN (NULL), ungültige lässt den Wert stehen.
	rtVal, rtSet := terminalRouteUpdate(r)
	// Herkunft der Meldung (nur die Adresse zählt, nie X-Terminal-Route): Grundlage für „Karten nur über das Tailnet“.
	origin := terminalOriginValue(h.requestOrigin(r))
	_, _ = h.db.Exec(ctx, `UPDATE terminal_devices SET last_seen_at = NOW(),
		client_version = CASE WHEN $2 <> '' THEN $2 ELSE client_version END,
		admin_url = CASE WHEN $3 <> '' THEN $3 ELSE admin_url END,
		local_port = CASE WHEN $4 THEN $5::int ELSE local_port END,
		route = CASE WHEN $6 THEN $7::text ELSE route END,
		last_origin = $8, last_origin_at = NOW() WHERE id = $1::uuid`,
		dev.ID, terminalClientVersion(r), terminalAdminURL(r), lpSet, lpPort, rtSet, rtVal, origin)
	h.warpTermSeen(r, dev.ID)
	out := map[string]any{"device_id": dev.ID, "user": displayUserName(dev.First, dev.Last, dev.Username), "name": dev.Name}
	fn, theme, err := h.terminalFnPayload(ctx, dev.UserID)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("funktionen für die statusabfrage")
	} else {
		out["functions"], out["theme"] = fn, theme
	}
	if rtSet && rtVal == "tailnet" {
		h.noteTerminalTailnetSeen(ctx, dev.ID)
	}
	// Eigener Zugang über Cloudflare (warp_term_api.go): Zustand, nie ein Geheimnis; fehlt, wenn keiner freigegeben ist.
	if cf, err := h.warpTermInfo(ctx, dev.ID); err != nil {
		componentLog("terminal").Error().Err(err).Msg("zugang über cloudflare für die statusabfrage")
	} else if cf != nil {
		out["cloudflare"] = cf
	}
	// Tailnet-Name des antwortenden Servers (Term 3): nur hier, für gekoppelte aktive Geräte; fehlt, wenn keiner eingetragen ist.
	if tn := h.terminalTailnetURLFrom(ctx, h.tailnetTopologyOf(ctx)); tn != "" {
		out["tailnet_url"] = tn
	}
	terminalJSON(w, http.StatusOK, out)
}
