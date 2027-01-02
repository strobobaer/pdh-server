package web

// Passkeys (Face ID, Fingerabdruck, Windows Hello) als zweiter Faktor – Entwurf 2026-12-28-passkeys-design.md.
//
// Diese Datei: erlaubte Adressen, Herausforderungen und der Speicher. Anmelden: passkey_login.go, einrichten und
// entfernen: passkey_page.go.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

const (
	passkeyTTL     = 5 * time.Minute // so lange gilt eine Herausforderung
	passkeyMax     = 10              // je Person
	passkeyNameMax = 60
	passkeyBodyMax = 64 << 10
)

var (
	errPasskeyStale = errors.New("herausforderung abgelaufen, fremd oder schon benutzt")
	errPasskeyFull  = errors.New("zu viele passkeys")
	errPasskeyDup   = errors.New("passkey schon eingerichtet")
)

// passkeyRP: eine Adresse, unter der Passkeys gelten.
type passkeyRP struct{ ID, Origin string }

// passkeyRPFrom: Passkeys brauchen https und einen Namen; http geht nur mit localhost (Labor).
func passkeyRPFrom(base string) (passkeyRP, bool) {
	u, err := url.Parse(base)
	if err != nil {
		return passkeyRP{}, false
	}
	id := strings.ToLower(u.Hostname())
	if id == "" || net.ParseIP(id) != nil || (u.Scheme != "https" && id != "localhost") || protocol.ValidateRPID(id) != nil {
		return passkeyRP{}, false
	}
	origin := u.Scheme + "://" + strings.ToLower(u.Host)
	if u.Scheme == "https" {
		origin = strings.TrimSuffix(origin, ":443") // so meldet es der Browser
	}
	return passkeyRP{ID: id, Origin: origin}, true
}

// passkeyRPFor: die Adresse dieser Anfrage, wenn sie eingetragen ist (öffentliche und weitere Adressen, ssoBases). Der
// Host-Kopf wählt nur aus der Liste.
func (h *Handler) passkeyRPFor(r *http.Request) (passkeyRP, bool) {
	if v, ok := warpVisitOf(r); ok && v.Device != "" { // Name nur für Terminals: keine Passkeys
		return passkeyRP{}, false
	} else if ok { // geprüftes Cloudflare-Gerät: der interne Name aus den Einstellungen (warp_gate.go)
		return passkeyRPFrom("https://" + v.Host)
	}
	base, local := h.ssoBaseFor(r)
	if !local {
		return passkeyRP{}, false
	}
	rp, ok := passkeyRPFrom(base)
	if ok {
		rp = h.appPasskeyRP(rp)
	}
	return rp, ok
}

// passkeyAddrs: Adressen, unter denen Passkeys gehen (Hinweis auf der Zwei-Faktor-Seite).
func (h *Handler) passkeyAddrs(ctx context.Context) []string {
	var out []string
	for _, b := range h.ssoBases(ctx) {
		if rp, ok := passkeyRPFrom(b); ok {
			out = append(out, rp.Origin)
		}
	}
	if v := h.warpGateNow(ctx); v.Open {
		out = append(out, "https://"+v.Host)
	}
	return out
}

func (rp passkeyRP) webauthn() (*webauthn.WebAuthn, error) {
	return webauthn.New(&webauthn.Config{
		RPID: rp.ID, RPDisplayName: "PDH", RPOrigins: []string{rp.Origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired, // Anmelden ohne Namen
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired, // Gesicht, Finger oder PIN – nie nur Berühren
		},
	})
}

// passkeyUser: Konto samt Passkeys für die Bibliothek. Die Kennung im Passkey ist die Benutzer-ID, nie ein Name.
type passkeyUser struct {
	id            []byte
	name, display string
	creds         []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte                         { return u.id }
func (u *passkeyUser) WebAuthnName() string                       { return u.name }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.display }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func newPasskeyUser(u *users.User) (*passkeyUser, error) {
	id, err := uuid.Parse(u.ID)
	if err != nil {
		return nil, err
	}
	return &passkeyUser{id: id[:], name: totpAccountName(u),
		display: firstNonEmpty(strings.TrimSpace(u.FirstName+" "+u.LastName), totpAccountName(u))}, nil
}

// ── Herausforderung ──────────────────────────────────────────

// passkeyState: unterschriebener Stand zwischen Frage und Antwort. Bind bindet ihn an den Browser (Anmelden: Cookie)
// bzw. an die Sitzung (Einrichten); Sub und Epoch sind beim Einrichten die
// Person und ihre Grenze der Anmeldungen (passkeyEpoch).
type passkeyState struct{ Use, Challenge, RP, Bind, Sub, Epoch string }

// passkeyEpoch: Grenze der Anmeldungen als Kennung. Ersatzcode, Zurücksetzen und Abschalten rücken sie weiter
// (endSessionsSQL) – eine vorher begonnene Einrichtung passt dann nicht mehr.
func passkeyEpoch(u *users.User) string {
	if u.TokensValidAfter == nil {
		return "-"
	}
	return strconv.FormatInt(u.TokensValidAfter.Unix(), 10)
}

const (
	passkeyUseLogin = "anmelden"
	passkeyUseNew   = "einrichten"
)

func (h *Handler) passkeyKey() []byte { return append(h.twoFAKey(), "/passkey"...) }

func (h *Handler) passkeySeal(s passkeyState) (string, error) {
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"use": s.Use, "ch": s.Challenge, "rp": s.RP, "bind": s.Bind,
		"sub": s.Sub, "ep": s.Epoch, "exp": time.Now().Add(passkeyTTL).Unix()}).SignedString(h.passkeyKey())
}

// passkeyOpen: nur ein Stand für denselben Zweck, dieselbe Adresse, dieselbe Bindung und Person.
func (h *Handler) passkeyOpen(raw string, want passkeyState) (string, error) {
	t, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrSignatureInvalid
		}
		return h.passkeyKey(), nil
	}, jwt.WithExpirationRequired())
	if err != nil || !t.Valid {
		return "", errPasskeyStale
	}
	c, _ := t.Claims.(jwt.MapClaims)
	str := func(k string) string { v, _ := c[k].(string); return v }
	if want.Bind == "" || str("use") != want.Use || str("rp") != want.RP || str("bind") != want.Bind || str("sub") != want.Sub ||
		str("ep") != want.Epoch || str("ch") == "" {
		return "", errPasskeyStale
	}
	return str("ch"), nil
}

func passkeyHash(s string) []byte { sum := sha256.Sum256([]byte(s)); return sum[:] }

// passkeyMirrorUsed: Der Spiegel darf nicht schreiben und merkt sich Eingelöstes im Speicher. Bekannte Grenze wie bei
// totpMirrorUsed: Am aktiven Server gilt es innerhalb von passkeyTTL noch einmal.
var passkeyMirrorUsed = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

// passkeyConsume löst eine Herausforderung ein – vor der Prüfung, damit auch ein Fehlversuch sie verbraucht.
func (h *Handler) passkeyConsume(ctx context.Context, challenge string) error {
	sum, now := passkeyHash(challenge), time.Now()
	if h.Mirror().On {
		passkeyMirrorUsed.Lock()
		defer passkeyMirrorUsed.Unlock()
		for k, exp := range passkeyMirrorUsed.m {
			if exp.Before(now) {
				delete(passkeyMirrorUsed.m, k)
			}
		}
		k := hex.EncodeToString(sum)
		if _, used := passkeyMirrorUsed.m[k]; used {
			return errPasskeyStale
		}
		passkeyMirrorUsed.m[k] = now.Add(2 * passkeyTTL)
		return nil
	}
	if _, err := h.db.Exec(ctx, `DELETE FROM passkey_used WHERE expires_at < now()`); err != nil {
		return err
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO passkey_used (challenge_hash, expires_at) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		sum, now.Add(2*passkeyTTL))
	if err == nil && tag.RowsAffected() == 0 {
		return errPasskeyStale
	}
	return err
}

// ── Speicher ─────────────────────────────────────────────────

// passkeyRow: ein Passkey in der Liste der Person.
type passkeyRow struct {
	ID, Name, RP string
	Created      time.Time
	LastUsed     *time.Time
	Here         bool // gilt unter der Adresse dieser Anfrage
}

func (h *Handler) passkeyRows(ctx context.Context, uid, rpID string) ([]passkeyRow, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, name, rp_id, created_at, last_used_at, rp_id = $2 FROM user_passkeys
		WHERE user_id = $1::uuid ORDER BY created_at, id`, uid, rpID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[passkeyRow])
}

// passkeyExists: hat jemand (uid "" = irgendwer) unter diesem Namen (rpID "" = überhaupt) einen Passkey?
func (h *Handler) passkeyExists(ctx context.Context, uid, rpID string) bool {
	if h.db == nil {
		return false
	}
	var ok bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_passkeys WHERE ($1 = '' OR user_id::text = $1) AND ($2 = '' OR rp_id = $2))`,
		uid, rpID).Scan(&ok); err != nil {
		componentLog("auth").Warn().Err(err).Msg("passkey: nicht lesbar")
	}
	return ok
}

// passkeyDescriptors: vorhandene Passkeys der Person unter diesem Namen – dasselbe Gerät legt keinen zweiten an.
func (h *Handler) passkeyDescriptors(ctx context.Context, uid, rpID string) ([]protocol.CredentialDescriptor, error) {
	rows, err := h.db.Query(ctx, `SELECT credential_id, transports FROM user_passkeys WHERE user_id = $1::uuid AND rp_id = $2`, uid, rpID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (protocol.CredentialDescriptor, error) {
		var id []byte
		var tr []string
		err := row.Scan(&id, &tr)
		d := protocol.CredentialDescriptor{Type: protocol.PublicKeyCredentialType, CredentialID: id}
		for _, t := range tr {
			d.Transport = append(d.Transport, protocol.AuthenticatorTransport(t))
		}
		return d, err
	})
}

// passkeyStore legt den Passkey an – nur mit eingerichtetem Code (user_totp bleibt bis zum Ende gesperrt) und nur, wenn
// seit dem Laden von u niemand zurückgesetzt oder einen Ersatzcode benutzt hat (beide sperren user_totp ebenso).
func (h *Handler) passkeyStore(ctx context.Context, u *users.User, rpID, name string, c *webauthn.Credential) error {
	uid := u.ID
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL FOR UPDATE`, uid).Scan(&n); err != nil {
			return err
		}
		cur := users.User{}
		if err := tx.QueryRow(ctx, `SELECT tokens_valid_after FROM users WHERE id = $1::uuid`, uid).Scan(&cur.TokensValidAfter); err != nil {
			return err
		}
		if passkeyEpoch(&cur) != passkeyEpoch(u) {
			return errPasskeyStale
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_passkeys WHERE user_id = $1::uuid`, uid).Scan(&n); err != nil {
			return err
		}
		if n >= passkeyMax {
			return errPasskeyFull
		}
		transports := []string{}
		for _, t := range c.Transport {
			if len(transports) < 8 && len(t) <= 20 {
				transports = append(transports, string(t))
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO user_passkeys (user_id, rp_id, credential_id, public_key, sign_count, backup_eligible, transports, name)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (credential_id) DO NOTHING`,
			uid, rpID, c.ID, c.PublicKey, int64(c.Authenticator.SignCount), c.Flags.BackupEligible, transports, name)
		if err == nil && tag.RowsAffected() == 0 {
			return errPasskeyDup
		}
		return err
	})
}
