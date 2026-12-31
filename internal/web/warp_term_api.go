package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Eigener Zugang eines Terminals über Cloudflare: Prüfung der Terminal-Sitzung am Eingang und Abholen des Dienst-Tokens
// (POST /api/terminal/v1/cloudflare, Vertrag: docs/terminal-cloudflare-api.md).

const (
	warpNoTerm    = "Der Zugang dieses Terminals ist gesperrt, abgelaufen oder unbekannt."
	warpNoTermWay = "Diese Adresse gilt nur für Terminals mit eigenem Zugang."
	warpNoPair    = "Diese Adresse gilt nur für gekoppelte Terminals. Bitte das Terminal neu starten oder neu koppeln."
	warpNoMatch   = "Der Zugang gehört zu einem anderen Terminal. Ein Administrator wurde benachrichtigt."

	msgCFTermPlain = "Den Zugang gibt es nur verschlüsselt: über https im Haus oder über das Tailnet"
	msgCFTermNone  = "Für dieses Terminal ist kein Zugang über Cloudflare freigegeben"
	msgCFTermOld   = "Dieses Geheimnis ist nicht mehr das neueste"
	msgCFTermEnded = "Der Zugang dieses Terminals über Cloudflare ist im PDH gesperrt"

	// codeCFTermEnded unterscheidet diese Absage von der 401 wegen eines unbekannten Geräte-Geheimnisses (terminalBearer). Vertrag, nie ändern.
	codeCFTermEnded = "cloudflare_gesperrt"
)

// warpTermDirect: Wege, auf denen sich das Terminal erst ausweist. Dort vergleicht warpTermSame, nachdem das Geheimnis geprüft ist.
func warpTermDirect(r *http.Request) bool {
	switch r.URL.Path {
	case "/terminal/geraet":
		return r.Method == http.MethodPost
	case "/terminal/events", "/api/terminal/v1/device", "/api/terminal/v1/functions", "/api/terminal/v1/cloudflare":
		return hasBearer(r)
	}
	return strings.HasPrefix(r.URL.Path, "/vendor/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) // Stil und Skripte, ohne Inhalt
}

// warpTermSession: Die Anfrage muss die Sitzung genau des Terminals tragen, dem der Dienst-Token gehört, auch hinter der kurzen Sitzung
// einer Person am Terminal (dann im Rückkehr-Cookie). Ob das Terminal noch gekoppelt ist, hat der Eingang schon mit dem Token geprüft.
func (h *warpLane) warpTermSession(r *http.Request, device string) string {
	if device == "" {
		return warpNoTerm
	}
	if warpTermDirect(r) {
		return ""
	}
	found := false
	for _, ck := range append(r.CookiesNamed(sessionCookieName), r.CookiesNamed("pdh_return_token")...) {
		if ck.Value == "" {
			continue
		}
		s := h.parseSessionToken(ck.Value)
		if s.problem != "" {
			continue
		}
		for _, d := range []string{s.device, s.tdev} {
			switch {
			case d == "":
			case strings.EqualFold(d, device):
				found = true
			default:
				h.warpTermMixed(r.Context(), device, d)
				return warpNoMatch
			}
		}
	}
	if !found {
		return warpNoPair
	}
	return ""
}

// warpTermEnds: Sperrgründe, die das Terminal erfahren darf. Abgelaufen und abgebrochen gehören nicht dazu, ein neuer Grund erst nach Prüfung.
var warpTermEnds = []string{warpTermByHand, warpTermGone, warpTermLost, warpTermLeaked, warpTermSwapped}

// warpTermEnded: Darf eine abgewiesene Statusabfrage 401 mit codeCFTermEnded statt 403 bekommen? Danach löscht das Terminal das Geheimnis,
// mit dem es gefragt hat. Deshalb nur, wenn der Nachweis schon geprüft ist (client stammt daraus) und das PDH genau diesen Zugang aus einem
// Grund aus warpTermEnds gesperrt hat. Eine solche Sperre nimmt es im Betrieb nie zurück; ein neuer Zugang hat ein neues Geheimnis. Nur nach
// Datenverlust oder dem Zurückspielen einer Sicherung kann die Zeile wieder ungesperrt sein; dann braucht das Terminal ein neues Geheimnis.
// Abgelaufen, bei Cloudflare abgeschaltet, unbekannt oder nicht lesbar heißt nein. Gilt für das Terminal schon ein neuer Zugang, ebenfalls.
// Herein kommt dadurch nichts.
func (h *warpLane) warpTermEnded(r *http.Request, v warpGateView, client string) bool {
	if !h.term() || client == "" || !v.Open || r.Method != http.MethodGet || r.URL.Path != "/api/terminal/v1/device" || !hasBearer(r) ||
		h.Mirror().On || h.sshGiving() || h.warpClosingNow() {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), warpGateWait)
	defer cancel()
	c, err := h.warpLoadE(ctx)
	if err != nil || !c.Open() || c.Resting(time.Now()) || c.AUD != v.AUD || !strings.EqualFold(c.Host, v.Host) {
		return false
	}
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		return false
	}
	var row *warpTermRow
	for i := range rows {
		if rows[i].Client == client {
			if row != nil {
				return false
			}
			row = &rows[i]
		}
	}
	if row == nil || row.Blocked.IsZero() || !slices.Contains(warpTermEnds, row.Why) || row.TokenID == "" || row.Account != c.Account {
		return false
	}
	for _, o := range rows {
		if row.Device != "" && o.Blocked.IsZero() && strings.EqualFold(o.Device, row.Device) {
			return false
		}
	}
	if h.db == nil { // nur Tests
		return true
	}
	// Nur am schreibenden Server, und nie für das Geheimnis eines anderen Terminals, das noch gekoppelt ist (vertauschte Zugänge)
	var sure bool
	err = h.db.QueryRow(ctx, `SELECT NOT pg_is_in_recovery() AND NOT EXISTS (SELECT 1 FROM terminal_devices d JOIN users u ON u.id = d.user_id
		WHERE d.secret_sha256 = $1 AND d.id::text <> LOWER($2) AND `+deviceActiveSQL+`)`,
		hashDeviceSecret(strings.TrimSpace(r.Header.Get("Authorization")[7:])), row.Device).Scan(&sure)
	return err == nil && sure
}

// warpTermSame: Kam die Anfrage über den Zugang eines Terminals, muss sie auch von diesem stammen.
func (h *Handler) warpTermSame(r *http.Request, device string) bool {
	v, ok := warpVisitOf(r)
	if !ok || v.Device == "" || strings.EqualFold(v.Device, device) {
		return true
	}
	h.warpTerm().warpTermMixed(r.Context(), v.Device, device)
	return false
}

// warpTermMixed meldet vertauschte Zugänge, je Paar höchstens einmal in der Stunde. Eine alte Sitzung eines längst entkoppelten
// Terminals wird nur abgewiesen.
func (h *warpLane) warpTermMixed(ctx context.Context, token, session string) {
	key := strings.ToLower(token + " " + session)
	if at, ok := h.warpTerms.mixed.Load(key); ok && time.Since(at.(time.Time)) < time.Hour {
		return
	}
	names := map[string]string{token: token, session: session}
	if h.db != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warpGateWait)
		defer cancel()
		_, active, err := h.deviceByID(ctx, session)
		if err == nil && !active {
			return
		}
		for id := range names {
			var n string
			if h.db.QueryRow(ctx, `SELECT name FROM terminal_devices WHERE id::text = LOWER($1)`, id).Scan(&n) == nil {
				names[id] = n
			}
		}
	}
	h.warpTerms.mixed.Store(key, time.Now())
	componentLog("warp").Warn().Str("token_von", token).Str("sitzung_von", session).Msg("dienst-token und sitzung gehören zu verschiedenen terminals")
	h.warpSay(ctx, warpState{Kind: h.kind}, "🚨 **Cloudflare-Geräte:** Der Zugang des Terminals „"+names[token]+"“ wurde mit der Kopplung des Terminals „"+names[session]+"“ benutzt. Das PDH hat das abgewiesen. Bitte beide Terminals prüfen; im Zweifel unter Netzwerk › Cloudflare-Geräte sperren und neu freigeben.")
}

// warpTermSeen: Das Terminal war mit allen Nachweisen da (Dienst-Token, eigenes Geräte-Geheimnis, geprüfte Regel).
func (h *Handler) warpTermSeen(r *http.Request, device string) {
	if v, ok := warpVisitOf(r); ok && v.Device != "" && strings.EqualFold(v.Device, device) {
		_, _ = h.db.Exec(r.Context(), `UPDATE warp_terminals SET seen_at = NOW() WHERE device_id = $1::uuid AND blocked_at IS NULL`, device)
	}
}

// warpTermsHere: Terminals, die in den letzten zehn Minuten so gekommen sind. Nur bei offenem, geprüftem Zugang.
func (h *Handler) warpTermsHere(ctx context.Context) ([]warpTermRow, error) {
	if v := h.warpTerm().warpGateNow(ctx); !v.Open {
		return nil, nil
	}
	rows, err := h.warpTermRows(ctx)
	var out []warpTermRow
	for _, r := range rows {
		if r.Fresh(time.Now()) {
			out = append(out, r)
		}
	}
	return out, err
}

// warpTermGrant: der gültige Zugang eines Terminals, wie ihn die Schnittstelle nennt.
type warpTermGrant struct {
	Version         int
	Client          string
	Sealed          string // wartendes Geheimnis, verschlüsselt
	Expires         time.Time
	Fetched, Paused bool
}

const warpTermGrantSQL = `SELECT version, client_id, secret_enc, expires_at, fetched_at IS NOT NULL, cf_off FROM warp_terminals
	WHERE device_id = $1::uuid AND blocked_at IS NULL AND token_id <> '' AND expires_at > clock_timestamp()`

func (g *warpTermGrant) scan(row pgx.Row) error {
	return row.Scan(&g.Version, &g.Client, &g.Sealed, &g.Expires, &g.Fetched, &g.Paused)
}

// info: was das Terminal erfährt. Nie ein Geheimnis. open gilt nur, wenn der Eingang genau dieses Terminal hereinlässt.
func (g warpTermGrant) info(v warpGateView, device string) map[string]any {
	state := "fertig"
	switch {
	case g.Paused:
		state = "pausiert"
	case g.Sealed != "":
		state = "abholen"
	}
	open := v.Open && strings.EqualFold(v.Terms[g.Client], device)
	return map[string]any{"state": state, "version": g.Version, "expires_at": g.Expires.UTC().Format(time.RFC3339), "host": v.Host, "open": open}
}

// warpTermInfo: Feld „cloudflare“ der Statusabfrage; nil = kein Zugang freigegeben.
func (h *Handler) warpTermInfo(ctx context.Context, device string) (map[string]any, error) {
	var g warpTermGrant
	err := g.scan(h.db.QueryRow(ctx, warpTermGrantSQL, device))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return g.info(h.warpTerm().warpGateNow(ctx), device), nil
}

var (
	errCFTermPair = errors.New("nicht mehr gekoppelt")
	errCFTermNone = errors.New("kein zugang")
	errCFTermOld  = errors.New("nicht die neueste version")
)

// warpTermHand bestätigt (confirmed > 0) und holt ab. Kopplung, Zugang, Version, Sperre und Ablauf werden in einer Transaktion geprüft, die
// Gerät und Zugang sperrt: Entkoppeln und Sperren warten darauf oder sind schon geschehen, dann gibt es nichts mehr. secret ist nur
// gesetzt, wenn eines wartet.
func (h *Handler) warpTermHand(ctx context.Context, device string, confirmed int) (g warpTermGrant, secret string, err error) {
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM terminal_devices d JOIN users u ON u.id = d.user_id WHERE d.id = $1::uuid AND `+deviceActiveSQL+` FOR SHARE OF d, u`, device).Scan(&one); isNoRows(err) {
			return errCFTermPair
		} else if err != nil {
			return err
		}
		if err := g.scan(tx.QueryRow(ctx, warpTermGrantSQL+` FOR UPDATE`, device)); isNoRows(err) {
			return errCFTermNone
		} else if err != nil {
			return err
		}
		if confirmed > 0 {
			if confirmed != g.Version || !g.Fetched {
				return errCFTermOld
			}
			if _, err := tx.Exec(ctx, `UPDATE warp_terminals SET secret_enc = '', confirmed_at = COALESCE(confirmed_at, NOW()) WHERE device_id = $1::uuid AND blocked_at IS NULL AND version = $2`, device, confirmed); err != nil {
				return err
			}
			g.Sealed = ""
		}
		if g.Sealed == "" || g.Paused {
			return nil
		}
		var err error
		if secret, err = decryptSecret(h.kioskKey(), g.Sealed); err == nil && secret == "" {
			err = errors.New("geheimnis leer")
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE warp_terminals SET fetched_at = NOW() WHERE device_id = $1::uuid AND blocked_at IS NULL AND version = $2`, device, g.Version)
		}
		return err
	})
	if err != nil {
		return g, "", err
	}
	return g, secret, nil
}

// warpTermSafe: Das Geheimnis geht nur verschlüsselt und nie über den gewöhnlichen Cloudflare-Namen hinaus.
func (h *Handler) warpTermSafe(r *http.Request) bool {
	if v, ok := warpVisitOf(r); ok {
		return v.Device != ""
	}
	o := h.requestOrigin(r)
	return o.Tailnet || o.Inside && requestHTTPS(r)
}

// TerminalCloudflareAPI: POST /api/terminal/v1/cloudflare mit Bearer-Geheimnis. Ohne Inhalt liefert es das wartende Geheimnis; mit
// {"confirmed": n} bestätigt das Terminal, dass es Version n abgelegt hat. Danach löscht das PDH sie.
func (h *Handler) TerminalCloudflareAPI(w http.ResponseWriter, r *http.Request) {
	dev, ok := h.terminalBearer(w, r)
	if !ok {
		return
	}
	if h.Mirror().On || h.MaintLocked() {
		terminalJSONErr(w, http.StatusServiceUnavailable, "Zugang derzeit nicht abrufbar")
		return
	}
	if !h.warpTermSafe(r) {
		terminalJSONErr(w, http.StatusForbidden, msgCFTermPlain)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, terminalAPIMaxBody+1))
	var in struct {
		Confirmed int `json:"confirmed"`
	}
	if err != nil || len(body) > terminalAPIMaxBody || len(strings.TrimSpace(string(body))) > 0 && json.Unmarshal(body, &in) != nil || in.Confirmed < 0 {
		terminalJSONErr(w, http.StatusBadRequest, "Ungültige Eingabe")
		return
	}
	ctx := r.Context()
	v := h.warpTerm().warpGateNow(ctx) // vor der Transaktion: braucht selbst eine Verbindung
	g, secret, err := h.warpTermHand(ctx, dev.ID, in.Confirmed)
	switch {
	case errors.Is(err, errCFTermPair):
		terminalJSONErr(w, http.StatusUnauthorized, msgDeviceInvalid)
		return
	case errors.Is(err, errCFTermNone):
		terminalJSONErr(w, http.StatusNotFound, msgCFTermNone)
		return
	case errors.Is(err, errCFTermOld):
		terminalJSONErr(w, http.StatusConflict, msgCFTermOld)
		return
	case err != nil:
		componentLog("warp").Error().Err(err).Str("terminal", dev.ID).Msg("zugang an das terminal übergeben")
		terminalJSONErr(w, http.StatusInternalServerError, "Zugang derzeit nicht abrufbar")
		return
	}
	if in.Confirmed > 0 {
		componentLog("warp").Info().Str("terminal", dev.ID).Int("version", g.Version).Msg("terminal hat seinen zugang bestätigt")
	}
	info := g.info(v, dev.ID)
	if secret != "" {
		info["client_id"], info["client_secret"] = g.Client, secret
	}
	terminalJSON(w, http.StatusOK, info)
}
