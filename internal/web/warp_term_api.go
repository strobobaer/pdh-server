package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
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

// warpTermInfo: Feld „cloudflare“ der Statusabfrage; nil = kein Zugang freigegeben. Nie ein Geheimnis.
func (h *Handler) warpTermInfo(ctx context.Context, device string) (map[string]any, error) {
	var version int
	var waiting bool
	var exp time.Time
	err := h.db.QueryRow(ctx, `SELECT version, secret_enc <> '', expires_at FROM warp_terminals
		WHERE device_id = $1::uuid AND blocked_at IS NULL AND token_id <> '' AND expires_at > NOW()`, device).Scan(&version, &waiting, &exp)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	state := "fertig"
	if waiting {
		state = "abholen"
	}
	v := h.warpTerm().warpGateNow(ctx)
	return map[string]any{"state": state, "version": version, "expires_at": exp.UTC().Format(time.RFC3339), "host": v.Host, "open": v.Open}, nil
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
	down := func(err error) {
		componentLog("warp").Error().Err(err).Str("terminal", dev.ID).Msg("zugang an das terminal übergeben")
		terminalJSONErr(w, http.StatusInternalServerError, "Zugang derzeit nicht abrufbar")
	}
	if in.Confirmed > 0 {
		var n int
		err := h.db.QueryRow(ctx, `UPDATE warp_terminals SET secret_enc = '', confirmed_at = COALESCE(confirmed_at, NOW())
			WHERE device_id = $1::uuid AND blocked_at IS NULL AND token_id <> '' AND version = $2 AND fetched_at IS NOT NULL RETURNING version`, dev.ID, in.Confirmed).Scan(&n)
		if isNoRows(err) {
			terminalJSONErr(w, http.StatusConflict, msgCFTermOld)
			return
		}
		if err != nil {
			down(err)
			return
		}
		componentLog("warp").Info().Str("terminal", dev.ID).Int("version", n).Msg("terminal hat seinen zugang bestätigt")
	}
	info, err := h.warpTermInfo(ctx, dev.ID)
	if err != nil {
		down(err)
		return
	}
	if info == nil {
		terminalJSONErr(w, http.StatusNotFound, msgCFTermNone)
		return
	}
	if info["state"] == "abholen" {
		var client, sealed string
		var version int
		err := h.db.QueryRow(ctx, `UPDATE warp_terminals SET fetched_at = NOW() WHERE device_id = $1::uuid AND blocked_at IS NULL AND secret_enc <> '' RETURNING client_id, secret_enc, version`, dev.ID).Scan(&client, &sealed, &version)
		if isNoRows(err) { // eben gesperrt
			terminalJSONErr(w, http.StatusNotFound, msgCFTermNone)
			return
		}
		secret := ""
		if err == nil {
			secret, err = decryptSecret(h.kioskKey(), sealed)
		}
		if err != nil || secret == "" {
			down(err)
			return
		}
		info["client_id"], info["client_secret"], info["version"] = client, secret, version
	}
	terminalJSON(w, http.StatusOK, info)
}
