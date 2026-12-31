package web

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/integrations/cloudflare"
)

// Terminals mit eigenem Zugang über Cloudflare (Plan 2026-12-31-warp-etappe2.md): Jedes Terminal hat einen eigenen Dienst-Token.
// Diese Datei: Tabelle warp_terminals, Anlegen, Sperren, Erneuern, Aufräumen. Abholen durch das Terminal und Prüfung seiner Sitzung:
// warp_term_api.go. Anwendung, Regel, Tunnel und Eingang sind dieselben Schritte wie bei Personen (warp_lane.go).
//
//   - Gesperrt wird zuerst in der Tabelle; der Eingang lässt das Terminal dann sofort nicht mehr herein. Danach geht der Token aus der
//     Regel, zuletzt wird er bei Cloudflare gelöscht. Gelöscht wird nur ein Token mit gemerkter Kennung und unverändertem Namen.
//   - Das Geheimnis liegt nur so lange (verschlüsselt) hier, bis das Terminal es abgeholt und bestätigt hat.
//   - Von selbst wird erneuert, gesperrt und gewarnt, nie freigegeben.

const (
	warpTokenPrefix = "PDH: WARP-Terminal-Token "
	warpTokenLife   = 2160 * time.Hour    // 90 Tage
	warpRenewFrom   = 45 * 24 * time.Hour // so viel Rest: erneuern
	warpRenewLap    = 30 * 24 * time.Hour // so lange gilt das alte Geheimnis weiter (höchstens 30 Tage bei Cloudflare)
	warpRenewSeen   = 30 * 24 * time.Hour // nur für Terminals, die zuletzt da waren
	warpTokenWarn   = 30 * 24 * time.Hour // so viel Rest: warnen
	warpTokenEvery  = 5 * time.Minute     // so oft nach den Token sehen
	warpTokenRetry  = time.Hour           // so lange nach einem Fehler warten
	warpTokenStuck  = 10 * time.Minute    // so lange darf das Anlegen dauern
	warpTokenUnsure = warpRenewLap + 24*time.Hour
	warpTermFresh   = cardOriginFresh // so jung muss der letzte Besuch sein, damit Karten freigegeben werden können
)

const (
	warpTermNobody   = "Es ist noch kein Terminal freigegeben. Bitte zuerst einem Terminal einen Zugang geben."
	warpTermChanged  = "Die Terminals in der Zugriffsregel wurden bei Cloudflare geändert"
	warpTermNoneLeft = "Es ist kein Terminal mehr freigegeben"
	warpRightTokens  = "Konto › Zugriff: Dienst-Token › Bearbeiten"

	warpTermGone    = "Das Terminal ist nicht mehr gekoppelt"
	warpTermHalf    = "Das Anlegen wurde unterbrochen"
	warpTermLost    = "Der Dienst-Token ist bei Cloudflare nicht mehr da"
	warpTermLeaked  = "Cloudflare meldet, dass das Geheimnis öffentlich geworden ist"
	warpTermByHand  = "von Hand gesperrt"
	warpTermExpired = "abgelaufen und ersetzt"

	warpTermOtherAcc = "Der Dienst-Token gehört zu einem anderen Cloudflare-Konto als dem jetzigen"
	warpTermRenamed  = "Der Dienst-Token heißt bei Cloudflare anders als angelegt. Das PDH löscht ihn nicht; bitte dort von Hand löschen"
	warpTermUnsure   = "Beim Erneuern blieb unklar, ob Cloudflare ein neues Geheimnis vergeben hat. Das Terminal kommt höchstens noch 30 Tage herein. Bitte sperren und neu freigeben"
	warpTermKept     = "Cloudflare löscht den Dienst-Token erst, wenn er in keiner Regel mehr steht. Die Regel bleibt nach dem Ausschalten als Schutz stehen; der Token geht mit „Namen freigeben“ oder nach dem nächsten Einschalten weg. Im PDH ist er schon gesperrt"
	warpTermNotOurs  = "Der Dienst-Token heißt bei Cloudflare anders als angelegt. Das PDH erneuert ihn deshalb nicht. Bitte dort den alten Namen eintragen oder den Zugang ersetzen"
	warpTermFound    = "Das Anlegen wurde unterbrochen. Bei Cloudflare steht ein Dienst-Token mit diesem Namen, dessen Kennung das PDH nicht kennt. Es löscht ihn nicht; bitte dort von Hand löschen"
	warpTermFarAway  = "Der Dienst-Token gehört zu einem anderen Cloudflare-Konto als dem jetzigen. Das PDH kann ihn von hier nicht löschen; bitte dort von Hand löschen"
	warpTermSwitched = "Cloudflare hat den Dienst-Token abgeschaltet. Er gilt hier erst wieder, wenn du ihn wieder freigibst, auch wenn er dort inzwischen wieder an ist"
	warpTermRaced    = "Der Zugang wurde inzwischen gesperrt oder geändert"
	warpTermSwapped  = "durch einen neuen Zugang ersetzt"
	warpTermDueText  = "Terminals über Cloudflare: Der Zugang eines Terminals läuft bald ab."
	warpTermErrText  = "Terminals über Cloudflare: Bei einem Terminal gibt es ein Problem mit dem Zugang."
)

// warpTermSwap: Fehler, bei denen ein neuer Zugang hilft. warpTermLeft: gesperrte Zugänge, deren Token das PDH nicht löschen kann.
var (
	warpTermSwap = []string{warpTermUnsure, warpTermOtherAcc, warpTermNotOurs}
	warpTermLeft = []string{warpTermFarAway, warpTermRenamed, warpTermFound}
)

// warpTermRow: ein Terminal mit eigenem Zugang.
type warpTermRow struct {
	ID, Device, Name string // Device leer = Terminal gelöscht
	Account          string
	TokenName        string
	TokenID, Client  string // leer, bis Cloudflare den Token angelegt hat
	Version          int    // zählt die Geheimnisse
	Waiting          bool   // das Geheimnis wartet auf Abholung oder Bestätigung
	Off              bool   // bei Cloudflare abgeschaltet gesehen; bleibt, bis jemand „Wieder freigeben“ drückt
	Active           bool   // Terminal gekoppelt und nicht gesperrt

	Given, Expires, OldUntil, Fetched, Confirmed, Renewed, Rotating, Seen, Blocked, Tried, Warned time.Time
	Home                                                                                          time.Time // letzte Meldung am PDH, gleich auf welchem Weg
	Why, Err                                                                                      string
}

// Here: zuletzt irgendwie da gewesen, auch im Haus oder über das Tailnet. Nur fürs Erneuern; Karten zählen allein Seen.
func (r warpTermRow) Here() time.Time {
	at := r.Seen
	for _, t := range []time.Time{r.Fetched, r.Home} {
		if t.After(at) {
			at = t
		}
	}
	return at
}

// again: abgeschaltet gesehen, sonst in Ordnung.
func (r warpTermRow) again(now time.Time) bool {
	r.Off = !r.Off
	return r.OK(now)
}

// Stuck: gesperrt, und den Token bei Cloudflare kann das PDH nicht löschen.
func (r warpTermRow) Stuck() bool { return !r.Blocked.IsZero() && slices.Contains(warpTermLeft, r.Err) }

// OK: Dieses Terminal darf herein.
func (r warpTermRow) OK(now time.Time) bool {
	return r.TokenID != "" && r.Client != "" && r.Device != "" && r.Active && !r.Off && r.Blocked.IsZero() && now.Before(r.Expires)
}

// Fresh: Das Terminal war gerade eben mit allen Nachweisen da.
func (r warpTermRow) Fresh(now time.Time) bool { return r.OK(now) && now.Sub(r.Seen) < warpTermFresh }

// settled: Das Terminal benutzt das neueste Geheimnis, und keine Erneuerung ist offen.
func (r warpTermRow) settled() bool {
	return !r.Waiting && !r.Confirmed.IsZero() && r.Rotating.IsZero()
}

// Problem: etwas, um das sich jemand kümmern muss.
func (r warpTermRow) Problem() bool {
	return r.Err != "" && r.Err != warpTermKept || r.Blocked.IsZero() && r.Off
}

// Ends: bis wann das Terminal mit dem Geheimnis hereinkommt, das es sicher hat.
func (r warpTermRow) Ends() time.Time {
	if r.Waiting && !r.OldUntil.IsZero() && r.OldUntil.Before(r.Expires) {
		return r.OldUntil
	}
	return r.Expires
}

// Soon: Der Zugang läuft bald ab – 30 Tage vorher; wartet nach dem Erneuern noch das neue Geheimnis, 15 Tage vor dem Ende des alten.
func (r warpTermRow) Soon(now time.Time) bool {
	left := r.Ends().Sub(now)
	return r.Blocked.IsZero() && r.TokenID != "" && left <= warpTokenWarn && (!r.Waiting || r.Version <= 1 || left <= warpTokenWarn/2)
}

func (h *Handler) warpTermRows(ctx context.Context) ([]warpTermRow, error) {
	if h.warpTerms.rows != nil {
		return h.warpTerms.rows()
	}
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT w.id::text, COALESCE(w.device_id::text, ''), COALESCE(d.name, w.device_name), w.account, w.token_name, w.token_id, w.client_id,
			w.version, w.secret_enc <> '', w.cf_off, COALESCE(`+deviceActiveSQL+`, false),
			w.given_at, w.expires_at, w.old_until, w.fetched_at, w.confirmed_at, w.renewed_at, w.rotating_at, w.seen_at, w.blocked_at, w.tried_at, w.warned_at, d.last_seen_at, w.why, w.err
		FROM warp_terminals w LEFT JOIN terminal_devices d ON d.id = w.device_id LEFT JOIN users u ON u.id = d.user_id
		ORDER BY w.blocked_at IS NOT NULL, 3, w.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []warpTermRow
	for rows.Next() {
		var r warpTermRow
		at := [12]*time.Time{}
		if err := rows.Scan(&r.ID, &r.Device, &r.Name, &r.Account, &r.TokenName, &r.TokenID, &r.Client, &r.Version, &r.Waiting, &r.Off, &r.Active,
			&at[0], &at[1], &at[2], &at[3], &at[4], &at[5], &at[6], &at[7], &at[8], &at[9], &at[10], &at[11], &r.Why, &r.Err); err != nil {
			return nil, err
		}
		for i, to := range []*time.Time{&r.Given, &r.Expires, &r.OldUntil, &r.Fetched, &r.Confirmed, &r.Renewed, &r.Rotating, &r.Seen, &r.Blocked, &r.Tried, &r.Warned, &r.Home} {
			if at[i] != nil {
				*to = *at[i]
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// warpTermPeople: die Terminals in der Form, in der die gemeinsamen Schritte Zugelassene kennen.
func (h *warpLane) warpTermPeople(ctx context.Context, now time.Time) ([]warpPerson, error) {
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		return nil, err
	}
	var out []warpPerson
	for _, r := range rows {
		if r.TokenID != "" {
			out = append(out, warpPerson{ID: r.ID, Name: r.Name, Email: r.TokenID, Now: r.TokenID, Active: r.OK(now), AddedAt: r.Given, Client: r.Client, Device: r.Device, Account: r.Account})
		}
	}
	return out, nil
}

// warpByClient: Für den Eingang zählt die Client-ID, denn nur sie steht im Nachweis. Eine doppelte lässt niemanden herein.
func warpByClient(ps []warpPerson) (out []warpPerson, terms map[string]string) {
	terms = map[string]string{}
	seen := map[string]int{}
	for _, p := range ps {
		if p.OK() {
			seen[p.Client]++
		}
	}
	for _, p := range ps {
		if p.OK() && p.Client != "" && seen[p.Client] == 1 {
			terms[p.Client] = p.Device
			p.Email, p.Now = p.Client, p.Client
			out = append(out, p)
		}
	}
	return out, terms
}

// ── Freigeben und sperren ─────────────────────────────────────────────────

// warpTermGive legt für ein gekoppeltes Terminal einen Dienst-Token an. Abholen muss ihn das Terminal selbst.
func (h *warpLane) warpTermGive(ctx context.Context, by, device string, passwordOK func() error) error {
	if !isUUIDString(device) {
		return warpErr(ctx, "Bitte ein Terminal auswählen.")
	}
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		return h.warpTermNew(ctx, c, by, device, "", passwordOK)
	})
}

// warpTermNew (unter warpMu): old = ein Zugang desselben Terminals, der unmittelbar vorher gesperrt wird.
func (h *warpLane) warpTermNew(ctx context.Context, c *warpState, by, device, old string, passwordOK func() error) error {
	if c.Busy() {
		return warpErr(ctx, errWarpBusy.Error())
	}
	a, err := h.warpAccess(ctx)
	if err != nil {
		return err
	}
	if a.account == "" {
		return warpErr(ctx, "Es ist noch kein Tunnel-Token eingetragen (Server-Einstellungen › Cloudflare-Tunnel).")
	}
	var name string
	if err := h.db.QueryRow(ctx, `SELECT d.name FROM terminal_devices d JOIN users u ON u.id = d.user_id WHERE d.id = $1::uuid AND `+deviceActiveSQL, device).Scan(&name); isNoRows(err) {
		return warpErr(ctx, "Dieses Terminal ist nicht gekoppelt oder gesperrt.")
	} else if err != nil {
		return err
	}
	if err := passwordOK(); err != nil {
		return err
	}
	mark := make([]byte, 6)
	if _, err := rand.Read(mark); err != nil {
		return err
	}
	label := []rune(name)
	tokenName := warpTokenPrefix + string(label[:min(len(label), 60)]) + " · " + hex.EncodeToString(mark)
	// Die Zeile steht vor dem Token: Bricht es danach ab, nennt das Aufräumen, was unter dem Namen dort steht. Der alte Zugang endet im selben
	// Schritt; scheitert er, gilt der alte weiter. Sperrreihenfolge Gerät, dann Zugang (warpTermRevoke).
	var id string
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM terminal_devices d JOIN users u ON u.id = d.user_id WHERE d.id = $1::uuid AND `+deviceActiveSQL+` FOR SHARE OF d, u`, device).Scan(&one); isNoRows(err) {
			return warpErr(ctx, "Dieses Terminal ist nicht gekoppelt oder gesperrt.")
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = '', why = CASE WHEN id::text = $2 THEN $3 ELSE $4 END, err = '', tried_at = NULL
			WHERE device_id = $1::uuid AND blocked_at IS NULL AND (id::text = $2 OR expires_at <= NOW())`, device, old, warpTermSwapped, warpTermExpired); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO warp_terminals (device_id, device_name, account, token_name, given_by, expires_at)
			VALUES ($1::uuid, $2, $3, $4, $5::uuid, NOW() + interval '90 days')
			ON CONFLICT (device_id) WHERE blocked_at IS NULL DO NOTHING RETURNING id::text`, device, name, a.account, tokenName, by).Scan(&id)
		if isNoRows(err) {
			return warpErr(ctx, "Dieses Terminal hat schon einen Zugang. Bitte ihn zuerst sperren.")
		}
		return err
	})
	h.warpGateForget() // der alte endet sofort
	if err != nil {
		return err
	}
	if err = h.warpMine(ctx); err == nil {
		err = h.warpTermCreate(ctx, a, id, tokenName)
	}
	if err != nil { // Mit Kennung räumt der Lauf auf, ohne nennt er nur, was unter dem Namen dort steht
		_ = h.warpTermMark(ctx, id, warpTermHalf)
		return err
	}
	h.warpGateForget()
	componentLog("warp").Info().Str("terminal", device).Str("von", by).Msg("terminal: zugang über cloudflare angelegt")
	if !c.Open() {
		return nil
	}
	if err := h.warpWriteAll(ctx, c); err != nil {
		return errors.New(tr(ctxLang(ctx), "Der Zugang ist angelegt, über Cloudflare kommt das Terminal aber noch nicht herein:") + " " + plainErr(err))
	}
	return nil
}

// warpTermFind (unter warpMu) liest eine Zeile und stellt sicher, dass ihr Konto das jetzige ist.
func (h *warpLane) warpTermFind(ctx context.Context, id string) (warpTermRow, error) {
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		return warpTermRow{}, err
	}
	i := slices.IndexFunc(rows, func(r warpTermRow) bool { return r.ID == id })
	if i < 0 {
		return warpTermRow{}, warpErr(ctx, "Bitte ein Terminal auswählen.")
	}
	return rows[i], nil
}

// warpTermReplace sperrt den Zugang eines Terminals und gibt ihm gleich einen neuen.
func (h *warpLane) warpTermReplace(ctx context.Context, by, id string, passwordOK func() error) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		r, err := h.warpTermFind(ctx, id)
		if err != nil {
			return err
		}
		if !r.Blocked.IsZero() || r.Device == "" {
			return warpErr(ctx, "Dieser Zugang ist schon gesperrt.")
		}
		return h.warpTermNew(ctx, c, by, r.Device, r.ID, passwordOK)
	})
}

// warpTermAgain lässt einen Token wieder gelten, den Cloudflare abgeschaltet hatte und der dort wieder an ist. Ist der Zugang offen, erst
// nachdem die Regel mit ihm nachgelesen und von außen geprobt ist.
func (h *warpLane) warpTermAgain(ctx context.Context, id string, passwordOK func() error) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if c.Busy() {
			return warpErr(ctx, errWarpBusy.Error())
		}
		r, err := h.warpTermFind(ctx, id)
		if err != nil {
			return err
		}
		if !r.again(time.Now()) {
			return warpErr(ctx, "Dieses Terminal lässt sich so nicht wieder freigeben. Bitte den Zugang sperren und neu geben.")
		}
		a, err := h.warpAccess(ctx)
		if err != nil {
			return err
		}
		if why := h.warpTermCheck(ctx, a, r); why != nil {
			return why
		}
		if err := passwordOK(); err != nil {
			return err
		}
		if c.Open() {
			if err := h.warpWriteAll(ctx, c, r.TokenID); err != nil {
				return err
			}
			if err := h.warpTermCheck(ctx, a, r); err != nil { // während der Probe wieder abgeschaltet?
				return err
			}
		}
		tag, err := h.db.Exec(ctx, `UPDATE warp_terminals SET cf_off = false, err = '' WHERE id = $1::uuid AND blocked_at IS NULL AND token_id = $2 AND version = $3`, r.ID, r.TokenID, r.Version)
		h.warpGateForget()
		if err == nil && tag.RowsAffected() != 1 {
			err = errors.New(warpTermRaced)
		}
		return err
	})
}

// warpTermCheck: Gehört der Token bei Cloudflare eindeutig zu dieser Zeile (Konto, Kennung und Name), und ist er dort in Ordnung?
func (h *warpLane) warpTermCheck(ctx context.Context, a *cfAccess, r warpTermRow) error {
	if a.account != r.Account || r.TokenID == "" {
		return errors.New(warpTermOtherAcc)
	}
	tokens, err := a.client.ServiceTokens(ctx, a.account)
	if err != nil {
		return warpRights(err, warpRightTokens)
	}
	i := slices.IndexFunc(tokens, func(t cloudflare.ServiceToken) bool { return t.ID == r.TokenID })
	switch {
	case i < 0:
		return errors.New(warpTermLost)
	case tokens[i].Name != r.TokenName:
		return errors.New(warpTermNotOurs)
	case tokens[i].Leaked():
		return errors.New(warpTermLeaked)
	case tokens[i].Off():
		return errors.New("Der Dienst-Token ist bei Cloudflare noch abgeschaltet")
	}
	return nil
}

// warpTermUnlist nimmt einen gesperrten Zugang aus der Liste, dessen Token das PDH bei Cloudflare nicht löschen kann.
func (h *warpLane) warpTermUnlist(ctx context.Context, id string) error {
	return h.warpLocked(ctx, func(ctx context.Context, _ *warpState) error {
		r, err := h.warpTermFind(ctx, id)
		if err != nil {
			return err
		}
		if !r.Stuck() {
			return warpErr(ctx, "Diesen Zugang räumt das PDH selbst auf.")
		}
		componentLog("warp").Warn().Str("terminal", r.Name).Str("token", r.TokenName).Str("grund", r.Err).Msg("gesperrter zugang aus der liste genommen, token bei cloudflare bleibt")
		h.warpTermDrop(ctx, r.ID)
		return nil
	})
}

func (h *warpLane) warpTermCreate(ctx context.Context, a *cfAccess, id, name string) error {
	start := time.Now()
	t, err := a.client.CreateServiceToken(ctx, a.account, name, warpTokenLife)
	if err != nil {
		return warpRights(err, warpRightTokens)
	}
	sealed, err := encryptSecret(h.kioskKey(), t.ClientSecret)
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	if err == nil {
		var tag pgconn.CommandTag
		tag, err = h.db.Exec(sctx, `UPDATE warp_terminals SET token_id = $2, client_id = $3, secret_enc = $4, expires_at = $5
			WHERE id = $1::uuid AND blocked_at IS NULL AND token_id = ''`, id, t.ID, t.ClientID, sealed, warpTokenEnd(t, start))
		if err == nil && tag.RowsAffected() == 1 {
			return nil
		}
	}
	// Inzwischen gesperrt oder nicht zu verschlüsseln: wenigstens die Kennung merken, sonst dürfte das PDH den Token nicht löschen
	if _, serr := h.db.Exec(sctx, `UPDATE warp_terminals SET token_id = $2, client_id = $3 WHERE id = $1::uuid AND token_id = ''`, id, t.ID, t.ClientID); serr != nil {
		componentLog("warp").Error().Err(serr).Str("token", name).Msg("kennung eines neuen dienst-tokens merken")
	}
	return cmp.Or(err, errors.New(warpTermRaced))
}

// warpTokenEnd: Ablauf laut Cloudflare, nie später als die Laufzeit ab dem Auftrag.
func warpTokenEnd(t *cloudflare.ServiceToken, start time.Time) time.Time {
	end := start.Add(warpTokenLife)
	if !t.ExpiresAt.IsZero() && t.ExpiresAt.Before(end) {
		end = t.ExpiresAt
	}
	return end
}

// warpTermMark sperrt in der Tabelle; der Eingang lässt das Terminal ab sofort nicht mehr herein, offene Verbindungen enden.
func (h *warpLane) warpTermMark(ctx context.Context, id, why string) error {
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	_, err := h.db.Exec(sctx, `UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = '', why = $2, err = '', tried_at = NULL WHERE id = $1::uuid AND blocked_at IS NULL`, id, why)
	h.warpGateForget()
	return err
}

// warpTermRevoke sperrt den Zugang eines Geräts in der Transaktion, die auch das Gerät sperrt oder löscht. Reihenfolge der Sperren immer
// Gerät, dann Zugang.
func warpTermRevoke(ctx context.Context, tx pgx.Tx, device string) error {
	_, err := tx.Exec(ctx, `UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = '', why = $2, err = '', tried_at = NULL WHERE device_id = $1::uuid AND blocked_at IS NULL`, device, warpTermGone)
	return err
}

// warpTermCurrent: Gilt der Zugang in diesem Augenblick noch? Die Sicht des Eingangs (v) darf fünf Sekunden alt sein. Für ein Terminal
// zählt aber sofort, wenn es gesperrt wird, wenn der Zugang geschlossen wird oder ruht und wenn sein Dienst-Token nicht mehr als geprüft
// gilt. Auch ein Server, der die Rolle gerade abgegeben hat, weist ab: Seine Datenbank liest dann nur noch mit. Nicht lesbar = nein.
func (h *warpLane) warpTermCurrent(ctx context.Context, v warpGateView, device, client string) bool {
	if h.Mirror().On || h.sshGiving() || h.warpClosingNow() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, warpGateWait)
	defer cancel()
	var token, account string
	if h.warpTerms.rows != nil || h.db == nil { // nur Tests
		rows, err := h.warpTermRows(ctx)
		i := slices.IndexFunc(rows, func(r warpTermRow) bool { return r.Device == device && r.Client == client && r.OK(time.Now()) })
		if err != nil || i < 0 {
			return false
		}
		token, account = rows[i].TokenID, rows[i].Account
	} else if err := h.db.QueryRow(ctx, `SELECT w.token_id, w.account FROM warp_terminals w JOIN terminal_devices d ON d.id = w.device_id JOIN users u ON u.id = d.user_id
		WHERE NOT pg_is_in_recovery() AND w.device_id::text = LOWER($1) AND w.client_id = $2 AND w.token_id <> '' AND w.blocked_at IS NULL AND NOT w.cf_off
			AND w.expires_at > NOW() AND `+deviceActiveSQL, device, client).Scan(&token, &account); err != nil {
		return false
	}
	c, err := h.warpLoadE(ctx)
	return err == nil && c.Open() && !c.Resting(time.Now()) && c.AUD == v.AUD && strings.EqualFold(c.Host, v.Host) && c.Account == account && slices.Contains(c.Proven, token)
}

// warpTermBlock sperrt ein Terminal von Hand. Im PDH gilt es sofort; Regel und Token folgen gleich oder beim nächsten Lauf.
func (h *warpLane) warpTermBlock(ctx context.Context, id string) error {
	if !isUUIDString(id) {
		return warpErr(ctx, "Bitte ein Terminal auswählen.")
	}
	if err := h.warpTermMark(ctx, id, warpTermByHand); err != nil {
		return err
	}
	_ = h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		if c.Open() {
			h.warpRuleCheck(ctx, c, time.Now())
		}
		h.warpTermKeep(ctx, *c, time.Now(), true)
		return nil
	})
	return nil
}

// warpTermForget: Ein Terminal wurde gesperrt, entkoppelt oder gelöscht. Der Eingang liest sofort neu; den Rest macht der Lauf.
func (h *Handler) warpTermForget() { h.warpTerm().warpGateForget() }

// warpTermRenewNow: „Jetzt erneuern“.
func (h *warpLane) warpTermRenewNow(ctx context.Context, id string) error {
	return h.warpLocked(ctx, func(ctx context.Context, c *warpState) error {
		rows, err := h.warpTermRows(ctx)
		if err != nil {
			return err
		}
		now := time.Now()
		i := slices.IndexFunc(rows, func(r warpTermRow) bool { return r.ID == id })
		if i < 0 || !rows[i].OK(now) {
			return warpErr(ctx, "Dieses Terminal hat keinen gültigen Zugang.")
		}
		if !rows[i].settled() {
			return warpErr(ctx, "Das Terminal hat sein letztes Geheimnis noch nicht abgeholt und bestätigt. Erneuern geht erst danach.")
		}
		a, err := h.warpAccess(ctx)
		if err != nil {
			return err
		}
		if a.account != rows[i].Account {
			return warpErr(ctx, warpTermOtherAcc)
		}
		return h.warpTermRenew(ctx, a, rows[i], now)
	})
}

// ── Lauf ──────────────────────────────────────────────────────────────────

// warpTermOnce: jede Minute. Zuerst fallen Terminals heraus, die nicht mehr dazugehören; danach zieht warpOnce die Regel nach.
func (h *warpLane) warpTermOnce(ctx context.Context, now time.Time) {
	if h.db != nil && !h.Mirror().On && !h.MaintLocked() && h.warpMine(ctx) == nil && h.warpMu.TryLock() {
		func() {
			defer h.warpMu.Unlock()
			kctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if c, err := h.warpLoadE(kctx); err == nil {
				h.warpTermKeep(kctx, c, now, false)
			}
		}()
	}
	h.warpOnce(ctx, now)
}

// warpTermKeep (unter warpMu) gleicht die Tabelle mit den Terminals und mit Cloudflare ab: sperrt, löscht, erneuert, warnt.
func (h *warpLane) warpTermKeep(ctx context.Context, c warpState, now time.Time, force bool) {
	lg := componentLog("warp")
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		lg.Warn().Err(err).Msg("terminals mit zugang über cloudflare lesen")
		return
	}
	block := func(r *warpTermRow, why string) {
		if err := h.warpTermMark(ctx, r.ID, why); err != nil {
			lg.Error().Err(err).Str("terminal", r.Device).Msg("terminal sperren")
			return
		}
		r.Blocked, r.Why, r.Waiting, r.Tried = now, why, false, time.Time{}
		lg.Warn().Str("terminal", r.Name).Str("grund", why).Msg("terminal: zugang über cloudflare gesperrt")
	}
	look := force || now.UnixNano()-h.warpTerms.sweep.Load() >= int64(warpTokenEvery)
	for i := range rows {
		r := &rows[i]
		switch {
		case !r.Blocked.IsZero():
		case r.Device == "" || !r.Active:
			block(r, warpTermGone)
		case r.TokenID == "" && now.Sub(r.Given) > warpTokenStuck:
			block(r, warpTermHalf)
		}
		look = look || !r.Blocked.IsZero() && now.Sub(r.Tried) >= warpTokenRetry
	}
	if len(rows) > 0 && look {
		if a, err := h.warpAccess(ctx); err == nil && a.account != "" {
			h.warpTerms.sweep.Store(now.UnixNano())
			h.warpTermCloud(ctx, a, c, rows, now, block, force)
		}
	}
	h.warpTermDue(ctx, c, now)
}

// warpTermSet ändert eine Zeile; ein Fehler steht nur im Protokoll, der nächste Lauf sieht wieder nach.
func (h *warpLane) warpTermSet(ctx context.Context, id, set string, args ...any) bool {
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	tag, err := h.db.Exec(sctx, `UPDATE warp_terminals SET `+set+` WHERE id = $1::uuid`, append([]any{id}, args...)...)
	if err != nil {
		componentLog("warp").Error().Err(err).Msg("zugang eines terminals speichern")
	}
	return err == nil && tag.RowsAffected() == 1
}

func (h *warpLane) warpTermCloud(ctx context.Context, a *cfAccess, c warpState, rows []warpTermRow, now time.Time, block func(*warpTermRow, string), force bool) {
	fail := func(r warpTermRow, msg string) { h.warpTermSet(ctx, r.ID, `err = $2, tried_at = $3`, msg, now) }
	tokens, err := a.client.ServiceTokens(ctx, a.account)
	if err != nil {
		msg := plainErr(warpRights(err, warpRightTokens))
		for _, r := range rows {
			if !r.Blocked.IsZero() || r.Err == "" {
				fail(r, msg)
			}
		}
		return
	}
	for i := range rows {
		r := &rows[i]
		blocked := !r.Blocked.IsZero()
		if r.Account != a.account {
			if blocked {
				fail(*r, warpTermFarAway)
			} else {
				fail(*r, warpTermOtherAcc)
			}
			continue
		}
		if r.TokenID == "" { // Ohne Kennung ist nichts belegt: nur nachsehen, nie löschen
			switch {
			case !blocked || now.Sub(r.Blocked) < warpTokenStuck: // Vielleicht legt ihn ein langsamer Auftrag gerade noch an
			case slices.ContainsFunc(tokens, func(t cloudflare.ServiceToken) bool { return t.Name == r.TokenName }):
				fail(*r, warpTermFound)
			default:
				h.warpTermDrop(ctx, r.ID)
			}
			continue
		}
		j := slices.IndexFunc(tokens, func(t cloudflare.ServiceToken) bool { return t.ID == r.TokenID })
		if !blocked {
			switch {
			case j < 0:
				block(r, warpTermLost)
				h.warpSay(ctx, c, "⚠️ **Cloudflare-Geräte:** Das Terminal „"+r.Name+"“ ist gesperrt. "+warpTermLost+".")
			case tokens[j].Leaked():
				block(r, warpTermLeaked)
				h.warpSay(ctx, c, "🚨 **Cloudflare-Geräte:** Das Terminal „"+r.Name+"“ ist gesperrt. "+warpTermLeaked+". Bitte das Terminal prüfen und danach neu freigeben.")
			case tokens[j].Off() && !r.Off: // zurück geht es nur von Hand (warpTermAgain)
				if r.Off = true; h.warpTermSet(ctx, r.ID, `cf_off = true`) {
					h.warpGateForget()
					h.warpSay(ctx, c, "⚠️ **Cloudflare-Geräte:** Terminal „"+r.Name+"“: "+warpTermSwitched+".")
				}
			}
			blocked = !r.Blocked.IsZero()
		}
		if blocked {
			switch {
			case j < 0:
				h.warpTermDrop(ctx, r.ID)
			case tokens[j].Name != r.TokenName:
				fail(*r, warpTermRenamed)
			case c.Active() && slices.Contains(c.Emails, tokens[j].ID): // zuerst aus der Regel, das macht gleich warpOnce
			case !force && now.Sub(r.Tried) < warpTokenRetry:
			case h.warpMine(ctx) != nil:
				return
			default:
				switch err := a.client.DeleteServiceToken(ctx, a.account, tokens[j].ID); {
				case err == nil || errors.Is(err, cloudflare.ErrNotFound):
					h.warpTermDrop(ctx, r.ID)
				case !c.Active() && len(c.Kept) > 0 && !errors.Is(err, cloudflare.ErrAuth):
					fail(*r, warpTermKept)
				default:
					fail(*r, plainErr(warpRights(err, warpRightTokens)))
				}
			}
			continue
		}
		if !r.Rotating.IsZero() {
			switch {
			case r.Seen.After(r.Rotating.Add(warpTokenUnsure)): // Das alte Geheimnis gilt noch: Es gab kein neues
				h.warpTermSet(ctx, r.ID, `rotating_at = NULL, err = ''`)
			case r.Err != warpTermUnsure && now.Sub(r.Rotating) > warpTokenStuck: // mittendrin abgebrochen, etwa durch einen Neustart
				h.warpTermUnclear(ctx, *r, now)
			}
			continue
		}
		if tokens[j].Name != r.TokenName {
			fail(*r, warpTermNotOurs)
			continue
		}
		if r.OK(now) && r.settled() && r.Expires.Sub(now) <= warpRenewFrom && now.Sub(r.Here()) < warpRenewSeen {
			if force || now.Sub(r.Tried) >= warpTokenRetry {
				if err := h.warpTermRenew(ctx, a, *r, now); err != nil {
					componentLog("warp").Warn().Str("terminal", r.Name).Str("fehler", plainErr(err)).Msg("dienst-token erneuern")
				}
			}
			continue
		}
		if r.Err != "" { // Die Abfrage gelingt wieder, und nichts ist offen
			h.warpTermSet(ctx, r.ID, `err = ''`)
		}
	}
}

func (h *warpLane) warpTermDrop(ctx context.Context, id string) {
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	if _, err := h.db.Exec(sctx, `DELETE FROM warp_terminals WHERE id = $1::uuid AND blocked_at IS NOT NULL`, id); err != nil {
		componentLog("warp").Error().Err(err).Msg("gelöschten zugang eines terminals austragen")
	}
}

// warpTermRenew (unter warpMu) verlängert den Token und lässt ein neues Geheimnis vergeben; das alte gilt 30 Tage weiter. Vorher wird
// gemerkt, dass erneuert wird: Bricht es zwischendurch ab, wird nicht blind noch einmal erneuert.
func (h *warpLane) warpTermRenew(ctx context.Context, a *cfAccess, r warpTermRow, now time.Time) error {
	if err := h.warpMine(ctx); err != nil {
		return err
	}
	at := now.Truncate(time.Microsecond) // so genau speichert die Datenbank
	if err := h.warpTermCheck(ctx, a, r); err != nil {
		h.warpTermSet(ctx, r.ID, `err = $2, tried_at = $3`, plainErr(err), now)
		return err
	}
	// Vormerken: genau diese Zeile, ungesperrt, mit dieser Version, und niemand sonst erneuert sie gerade
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	tag, err := h.db.Exec(sctx, `UPDATE warp_terminals SET rotating_at = $5, err = '' WHERE id = $1::uuid AND version = $2 AND token_id = $3 AND account = $4
		AND blocked_at IS NULL AND NOT cf_off AND rotating_at IS NULL AND secret_enc = '' AND confirmed_at IS NOT NULL`, r.ID, r.Version, r.TokenID, a.account, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New(warpTermRaced)
	}
	// Ändert nur die eigene Vormerkung. Ist die Zeile inzwischen gesperrt, bleibt sie, wie sie ist: Der Lauf löscht den Token.
	mine := func(set string, args ...any) error {
		sctx, cancel := sshSaveCtx(ctx)
		defer cancel()
		tag, err := h.db.Exec(sctx, `UPDATE warp_terminals SET `+set+` WHERE id = $1::uuid AND version = $2 AND rotating_at = $3 AND blocked_at IS NULL`, append([]any{r.ID, r.Version, at}, args...)...)
		switch {
		case err != nil:
			componentLog("warp").Error().Err(err).Msg("zugang eines terminals speichern")
			return errWarpSave
		case tag.RowsAffected() != 1:
			return errors.New(warpTermRaced)
		}
		return nil
	}
	fail := func(err error) error { // sicher kein neues Geheimnis
		_ = mine(`err = $4, tried_at = $5, rotating_at = NULL`, plainErr(err), now)
		return err
	}
	still := func() error { // unmittelbar vor jedem Schritt bei Cloudflare
		if err := h.warpMine(ctx); err != nil {
			return err
		}
		var ok bool
		err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM warp_terminals w JOIN terminal_devices d ON d.id = w.device_id JOIN users u ON u.id = d.user_id
			WHERE w.id = $1::uuid AND w.version = $2 AND w.rotating_at = $3 AND w.blocked_at IS NULL AND NOT w.cf_off AND `+deviceActiveSQL+`)`, r.ID, r.Version, at).Scan(&ok)
		if err == nil && !ok {
			err = errors.New(warpTermRaced)
		}
		return err
	}
	if err := still(); err != nil {
		return fail(err)
	}
	t, err := a.client.RefreshServiceToken(ctx, a.account, r.TokenID)
	if err == nil && t.ID != r.TokenID {
		err = errors.New("Cloudflare: unerwartete Antwort (anderer Dienst-Token)")
	}
	if err != nil {
		return fail(warpRights(err, warpRightTokens))
	}
	if err := mine(`expires_at = $4, warned_at = NULL`, warpTokenEnd(t, now)); err != nil {
		return fail(err)
	}
	if err := still(); err != nil {
		return fail(err)
	}
	old := now.Add(warpRenewLap)
	if t, err = a.client.RotateServiceToken(ctx, a.account, r.TokenID, old); err != nil {
		if errors.Is(err, cloudflare.ErrAuth) || errors.Is(err, cloudflare.ErrNotFound) { // sicher nicht geschehen
			return fail(warpRights(err, warpRightTokens))
		}
		h.warpTermUnclear(ctx, r, now)
		return errors.New(warpTermUnsure)
	}
	sealed, err := encryptSecret(h.kioskKey(), t.ClientSecret)
	if err == nil && (t.ID != r.TokenID || t.ClientID != r.Client) {
		err = errors.New("Cloudflare: unerwartete Antwort (anderer Dienst-Token)")
	}
	if err == nil {
		err = mine(`secret_enc = $4, version = version + 1, fetched_at = NULL, confirmed_at = NULL, renewed_at = $5, old_until = $6, rotating_at = NULL, err = ''`, sealed, now, old)
	}
	if err != nil {
		h.warpTermUnclear(ctx, r, now)
		return err
	}
	componentLog("warp").Info().Str("terminal", r.Name).Msg("dienst-token erneuert")
	return nil
}

// warpTermUnclear merkt, dass ein Erneuern unklar ausging, und meldet es einmal. Eine gesperrte Zeile räumt der Lauf ohnehin auf.
func (h *warpLane) warpTermUnclear(ctx context.Context, r warpTermRow, now time.Time) {
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	tag, err := h.db.Exec(sctx, `UPDATE warp_terminals SET err = $2, tried_at = $3 WHERE id = $1::uuid AND blocked_at IS NULL AND rotating_at IS NOT NULL AND err <> $2`, r.ID, warpTermUnsure, now)
	if err != nil {
		componentLog("warp").Error().Err(err).Msg("zugang eines terminals speichern")
		return
	}
	if tag.RowsAffected() == 1 {
		h.warpSay(ctx, warpState{Kind: h.kind}, "⚠️ **Cloudflare-Geräte:** Terminal „"+r.Name+"“: "+warpTermUnsure+".")
	}
}

// warpTermDue warnt je Terminal einmal, 30 Tage bevor der Zugang abläuft, und hält die Warnung der Statusleiste aktuell. Hat ein
// Terminal sein neues Geheimnis nicht abgeholt, zählt das Ende des alten; dafür hat es erst zwei Wochen Zeit.
func (h *warpLane) warpTermDue(ctx context.Context, c warpState, now time.Time) {
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		return
	}
	warn, due := "", ""
	for _, r := range rows {
		if r.Problem() {
			warn = warpTermErrText
		}
		if !r.Soon(now) {
			continue
		}
		left := r.Ends().Sub(now)
		due = warpTermDueText
		if r.Warned.IsZero() && h.warpTermSet(ctx, r.ID, `warned_at = $2`, now) {
			msg := fmt.Sprintf("Der Zugang des Terminals „%s“ läuft in %d Tagen ab.", r.Name, int(left.Hours()/24))
			if left <= 0 {
				msg = "Der Zugang des Terminals „" + r.Name + "“ ist abgelaufen."
			}
			h.warpSay(ctx, c, "⏳ **Cloudflare-Geräte:** "+msg+" Das PDH erneuert ihn nur, wenn sich das Terminal meldet und sein letztes Geheimnis bestätigt hat. Bitte das Terminal einschalten oder unter Netzwerk › Cloudflare-Geräte sperren und neu freigeben.")
		}
	}
	h.warpTerms.due.Store(firstNonEmpty(warn, due))
}

// warpTermRests nennt Dienst-Token mit dem Kennzeichen des PDH, die zu keinem Terminal hier gehören.
func (h *warpLane) warpTermRests(ctx context.Context, a *cfAccess) (out []string, err error) {
	rows, err := h.warpTermRows(ctx)
	if err != nil {
		return nil, err
	}
	tokens, err := a.client.ServiceTokens(ctx, a.account)
	if err != nil {
		return nil, err
	}
	for _, t := range tokens {
		if strings.HasPrefix(t.Name, warpTokenPrefix) && !slices.ContainsFunc(rows, func(r warpTermRow) bool { return r.TokenID == t.ID || r.TokenName == t.Name }) {
			out = append(out, "Dienst-Token „"+t.Name+"“")
		}
	}
	return out, nil
}

// warpTermWarns: die Warnungen der Statusleiste mit dem Namen dieses Zugangs.
var warpTermWarns = map[string]string{
	"Cloudflare-Geräte: Der Zugang ist zu, bei Cloudflare aber noch nicht ganz abgebaut.":    "Terminals über Cloudflare: Der Zugang ist zu, bei Cloudflare aber noch nicht ganz abgebaut.",
	"Cloudflare-Geräte: Der Zugang ruht, der Schutz bei Cloudflare lässt sich nicht prüfen.": "Terminals über Cloudflare: Der Zugang ruht, der Schutz bei Cloudflare lässt sich nicht prüfen.",
	"Cloudflare-Geräte: Die Zugriffsregel wurde bei Cloudflare geändert.":                    "Terminals über Cloudflare: Die Zugriffsregel wurde bei Cloudflare geändert.",
	"Cloudflare-Geräte: Die Probe von außen gelingt nicht.":                                  "Terminals über Cloudflare: Die Probe von außen gelingt nicht.",
	"Cloudflare-Geräte: Bei Cloudflare steht noch ein unklarer Rest.":                        "Terminals über Cloudflare: Bei Cloudflare steht noch ein unklarer Rest.",
}

func warpTermWarn(w string) string { return firstNonEmpty(warpTermWarns[w], w) }
