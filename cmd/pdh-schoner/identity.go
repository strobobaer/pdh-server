package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"pdh/internal/devicesig"
	"pdh/internal/schoner"
)

// Pipinet: Das Programm besitzt einen Ed25519-Schlüssel. Das „Geheimnis“ in der Einstellungsdatei (DPAPI-geschützt)
// ist dann kein Kennwort, sondern „id1.<Identitäts-Kennung>.<Startwert des Schlüssels>“ – der Startwert (32 Byte)
// erzeugt den Schlüssel; er verlässt den PC nie. Alte Geheimnisse (ohne diesen Vorsatz) laufen über die alten Wege
// und werden beim ersten Anmelden im Firmennetz auf eine Identität umgestellt.

const idSecretPrefix = "id1."

var idSecretRe = regexp.MustCompile(`^id1\.([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.([A-Za-z0-9_-]{43})$`)

var (
	errClock    = errors.New("Uhr dieses PCs weicht von der des PDH ab")
	errNotFound = errors.New("Weg beim PDH nicht vorhanden")
	errNoIDWay  = errors.New("Das PDH kennt die Geräteidentität nicht (älterer Stand). Bitte das PDH aktualisieren oder den PC in der Liste entfernen und neu koppeln.")
)

// idSecret: Identität dieses PCs.
type idSecret struct {
	ID   string
	Priv ed25519.PrivateKey
}

// newIDKey erzeugt Schlüssel und Startwert.
func newIDKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// formatIDSecret baut das gespeicherte „Geheimnis“ aus Kennung und Schlüssel.
func formatIDSecret(id string, priv ed25519.PrivateKey) string {
	return idSecretPrefix + strings.ToLower(id) + "." + base64.RawURLEncoding.EncodeToString(priv.Seed())
}

// parseIDSecret liest ein gespeichertes Geheimnis der neuen Art; false bei einem alten oder kaputten.
func parseIDSecret(s string) (idSecret, bool) {
	m := idSecretRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return idSecret{}, false
	}
	seed, err := base64.RawURLEncoding.DecodeString(m[2])
	if err != nil || len(seed) != ed25519.SeedSize {
		return idSecret{}, false
	}
	return idSecret{ID: m[1], Priv: ed25519.NewKeyFromSeed(seed)}, true
}

// signer liefert die Signierfunktion für eine Anfrage.
func (s idSecret) signer() func(*http.Request, []byte) {
	return func(req *http.Request, body []byte) { devicesig.Sign(req, s.Priv, s.ID, body, time.Now()) }
}

// pairID koppelt mit Identität: neuer Schlüssel, Besitzbeweis, bei erneutem Koppeln der Beweis der früheren
// Identität (so bleibt der Gerätename). Liefert PairResponse mit dem neuen „Geheimnis“. Kennt der Server den Weg
// nicht (älteres PDH), kommt errNotFound.
func (c *client) pairID(ctx context.Context, code, name, osInfo, prevID, prevSecret string) (schoner.PairResponse, error) {
	pub, priv, err := newIDKey()
	if err != nil {
		return schoner.PairResponse{}, err
	}
	req := schoner.PairRequest{Code: code, Name: name, Version: schoner.ProgramVersion, OS: osInfo,
		PublicKey: devicesig.EncodePublicKey(pub), PoP: devicesig.ProofOfPossession(priv, "pair", "")}
	if prevID != "" {
		req.PrevDeviceID = prevID
		if old, ok := parseIDSecret(prevSecret); ok {
			req.PrevProof = devicesig.ProofOfPossession(old.Priv, "prev", devicesig.PrevBinding(prevID, devicesig.Fingerprint(pub), code))
		} else {
			req.PrevSecret = prevSecret
		}
	}
	var out schoner.PairResponse
	if err := c.do(ctx, c.hc, "pair", http.MethodPost, schoner.PathIDPair, req, nil, &out, nil, 0); err != nil {
		return schoner.PairResponse{}, err
	}
	if out.DeviceID == "" || out.IdentityID == "" {
		return schoner.PairResponse{}, errReply
	}
	out.Secret = formatIDSecret(out.IdentityID, priv)
	return out, nil
}

// upgradeID rüstet einen PC mit altem Geheimnis auf eine Identität nach (nur im Firmennetz). Bei Erfolg gilt das
// alte Geheimnis nicht mehr – der Aufrufer muss das neue sofort speichern. Zurück: neues „Geheimnis“, Ablauf (Unix).
func (c *client) upgradeID(ctx context.Context, secret, osInfo string) (string, int64, error) {
	pub, priv, err := newIDKey()
	if err != nil {
		return "", 0, err
	}
	var out schoner.PairResponse
	err = c.do(ctx, c.hc, "pair", http.MethodPost, schoner.PathIDUpgrade, schoner.UpgradeRequest{
		Secret: secret, PublicKey: devicesig.EncodePublicKey(pub), PoP: devicesig.ProofOfPossession(priv, "upgrade", ""),
		Version: schoner.ProgramVersion, OS: osInfo}, nil, &out, nil, 0)
	if err != nil {
		return "", 0, err
	}
	if out.IdentityID == "" {
		return "", 0, errReply
	}
	return formatIDSecret(out.IdentityID, priv), out.ExpiresAt, nil
}

// renewID erneuert die Identität (ab 30 Tage vor Ablauf): neuer Schlüssel, signiert mit dem alten. Liefert das neue
// „Geheimnis“ und den Ablauf (Unix). errNotFound bzw. ein 409 „zu früh“ sind kein Grund, etwas zu ändern.
func (c *client) renewID(ctx context.Context, cur idSecret) (string, int64, error) {
	pub, priv, err := newIDKey()
	if err != nil {
		return "", 0, err
	}
	var out struct {
		ExpiresAt int64 `json:"expires_at"`
	}
	err = c.doSigned(ctx, c.hc, "renew", http.MethodPost, schoner.PathIDRenew, map[string]string{
		"public_key": devicesig.EncodePublicKey(pub), "proof": devicesig.ProofOfPossession(priv, "renew", cur.ID)}, cur.signer(), &out)
	if err != nil {
		return "", 0, err
	}
	return formatIDSecret(cur.ID, priv), out.ExpiresAt, nil
}

// renewWindow: so lange vor Ablauf versucht das Programm zu erneuern (der Server erlaubt es ab 30 Tage).
const renewWindow = 31 * 24 * time.Hour

// identityConnector: die Teile des Clients, die connect für Nachrüsten und Erneuern braucht (Tests tauschen sie aus).
type identityConnector interface {
	upgradeID(ctx context.Context, secret, osInfo string) (string, int64, error)
	renewID(ctx context.Context, cur idSecret) (string, int64, error)
}

// maintainIdentity rüstet nach (altes Geheimnis, im Firmennetz) bzw. erneuert (nahe am Ablauf) und speichert das
// Ergebnis sofort. true = Einstellungen und Geheimnis haben sich geändert. Fehler sind hier nie fatal: der Schoner
// läuft mit dem bisherigen Zustand weiter und versucht es beim nächsten Start wieder. Geprüft wird vorher, ob sich
// speichern lässt – ein neuer Schlüssel, der nicht gespeichert wird, wäre verloren.
func maintainIdentity(ctx context.Context, c connector, e connectEnv, cfg config, secret string, savable func() bool) (config, string, bool) {
	ic, ok := c.(identityConnector)
	if !ok {
		return cfg, secret, false
	}
	if cur, isID := parseIDSecret(secret); isID {
		if cfg.IdentityUntil != 0 && time.Until(time.Unix(cfg.IdentityUntil, 0)) > renewWindow {
			return cfg, secret, false
		}
		if !savable() {
			return cfg, secret, false
		}
		ns, exp, err := ic.renewID(ctx, cur)
		if err != nil {
			logf("Identität erneuern: %v", err)
			return cfg, secret, false
		}
		cfg.IdentityUntil = exp
		if err := e.save(cfg, ns); err != nil {
			logf("erneuerte Identität nicht gespeichert: %v (der bisherige Schlüssel gilt noch 7 Tage)", err)
			return cfg, secret, false
		}
		logf("Identität erneuert")
		return cfg, ns, true
	}
	if !savable() {
		return cfg, secret, false
	}
	ns, exp, err := ic.upgradeID(ctx, secret, e.osInfo)
	if err != nil {
		// außerhalb des Firmennetzes, älteres PDH, gesperrt …: beim alten Weg bleiben
		logf("Geräteidentität nachrüsten: %v", err)
		return cfg, secret, false
	}
	cfg.IdentityUntil = exp
	if err := e.save(cfg, ns); err != nil {
		logf("Geräteidentität nicht gespeichert: %v (das alte Geheimnis gilt nicht mehr – neu koppeln)", err)
		return cfg, secret, false
	}
	logf("auf Geräteidentität umgestellt")
	return cfg, ns, true
}
