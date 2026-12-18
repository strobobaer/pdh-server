package web

// Pipinet-CA (0.82.248): Gerätezertifikate stammen ausschließlich aus einer eigenen Zertifizierungsstelle mit
// eigenem Schlüssel. Sie ist NICHT die PDH-CA: nginx und Nextcloud vertrauen nur der PDH-CA für persönliche
// Client-Zertifikate – ein Gerätezertifikat darf dort nie als Persönliches gelten (und umgekehrt). Maßgeblich für
// den Zugang bleibt die Datenbankzeile; die Sperrliste (/pipinet/crl.pem) listet gesperrte Seriennummern für alle,
// die die Kette prüfen wollen.
//
// Der Schlüssel liegt verschlüsselt in der Tabelle pipinet_ca_keys (Migration 401, für die Grafana-Rolle gesperrt wie
// code_sign_keys), nie in app_settings. Die öffentlichen Adressen legen die CA nie an: ohne ausgestellte
// Geräteidentität antworten sie 404.

import (
	"context"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const pipinetCAName = "Pipinet Geräte-Zertifizierungsstelle"

// pipinetReadCA liest Zertifikat und verschlüsselten Schlüssel; leer = noch keine CA.
func (h *Handler) pipinetReadCA(ctx context.Context) (certPEM, keyEnc string, err error) {
	err = h.db.QueryRow(ctx, `SELECT cert_pem, private_key_enc FROM pipinet_ca_keys WHERE id = 1`).Scan(&certPEM, &keyEnc)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return certPEM, keyEnc, err
}

func (h *Handler) pipinetParseCA(certPEM, keyEnc string) (*pkiCA, error) {
	keyPEM, err := decryptSecret(h.pkiKey(), keyEnc)
	if err != nil {
		return nil, errPipinetKey
	}
	return parseCA([]byte(certPEM), []byte(keyPEM))
}

// pipinetLoadCA lädt die Pipinet-CA und legt sie beim ersten Ausstellen an. Am Spiegel wird keine angelegt.
func (h *Handler) pipinetLoadCA(ctx context.Context) (*pkiCA, error) {
	pkiMu.Lock()
	defer pkiMu.Unlock()
	certPEM, keyEnc, err := h.pipinetReadCA(ctx)
	if err != nil {
		return nil, err
	}
	if certPEM != "" && keyEnc != "" {
		return h.pipinetParseCA(certPEM, keyEnc)
	}
	if h.Mirror().On {
		return nil, errMirrorNotCreated
	}
	ca, keyPEM, err := newCANamed(pipinetCAName, h.branding().AppName, time.Now())
	if err != nil {
		return nil, err
	}
	enc, err := encryptSecret(h.pkiKey(), string(keyPEM))
	if err != nil {
		return nil, err
	}
	// gleichzeitig angelegt (anderer Server)? Dann gewinnt die erste, wir laden sie neu.
	if _, err := h.db.Exec(ctx, `INSERT INTO pipinet_ca_keys (id, cert_pem, private_key_enc) VALUES (1, $1, $2)
		ON CONFLICT (id) DO NOTHING`, string(ca.CertPEM), enc); err != nil {
		return nil, err
	}
	certPEM, keyEnc, err = h.pipinetReadCA(ctx)
	if err != nil {
		return nil, err
	}
	componentLog("pipinet").Info().Str("ca", ca.Cert.Subject.CommonName).Msg("pipinet-zertifizierungsstelle angelegt")
	return h.pipinetParseCA(certPEM, keyEnc)
}

// pipinetExistingCA lädt die CA nur, wenn es sie schon gibt (nil, nil sonst) – legt nie eine an.
func (h *Handler) pipinetExistingCA(ctx context.Context) (*pkiCA, error) {
	pkiMu.Lock()
	defer pkiMu.Unlock()
	certPEM, keyEnc, err := h.pipinetReadCA(ctx)
	if err != nil || certPEM == "" || keyEnc == "" {
		return nil, err
	}
	return h.pipinetParseCA(certPEM, keyEnc)
}

type pipinetErr string

func (e pipinetErr) Error() string { return string(e) }

const errPipinetKey = pipinetErr("Pipinet-CA-Schlüssel nicht lesbar – wurde PDH_AUTH_JWTSECRET bzw. PDH_CREDENTIALS_KEY geändert?")

// Sperrliste: höchstens alle pipinetCRLTTL neu signiert (RSA-Signatur unter pkiMu ist teuer, die Adresse ist öffentlich).
const pipinetCRLTTL = 60 * time.Second

var pipinetCRLCache struct {
	mu    sync.Mutex
	owner *Handler
	at    time.Time
	pem   []byte
}

// pipinetCRLDrop verwirft die zwischengespeicherte Sperrliste (nach dem Sperren einer Identität auf diesem Server).
func pipinetCRLDrop() {
	pipinetCRLCache.mu.Lock()
	pipinetCRLCache.pem = nil
	pipinetCRLCache.mu.Unlock()
}

// pipinetCRL: Sperrliste der Pipinet-CA – alle gesperrten, noch nicht (lange) abgelaufenen Seriennummern aller
// Identitäten, auch früherer Zertifikate. (nil, nil) = noch keine CA.
func (h *Handler) pipinetCRL(ctx context.Context) ([]byte, error) {
	pipinetCRLCache.mu.Lock()
	defer pipinetCRLCache.mu.Unlock()
	if c := &pipinetCRLCache; c.pem != nil && c.owner == h && time.Since(c.at) < pipinetCRLTTL {
		return c.pem, nil
	}
	ca, err := h.pipinetExistingCA(ctx)
	if err != nil || ca == nil {
		return nil, err
	}
	var revoked []x509.RevocationListEntry
	rows, err := h.db.Query(ctx, `SELECT serial, revoked_at FROM device_identity_serials
		WHERE revoked_at IS NOT NULL AND not_after > NOW() - interval '8 days'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var serial string
		var at time.Time
		if rows.Scan(&serial, &at) != nil {
			continue
		}
		if b, err := hex.DecodeString(serial); err == nil {
			revoked = append(revoked, x509.RevocationListEntry{SerialNumber: new(big.Int).SetBytes(b), RevocationTime: at})
		}
	}
	rows.Close()
	out, err := pkiBuildCRL(ca, revoked, time.Now())
	if err != nil {
		return nil, err
	}
	pipinetCRLCache.owner, pipinetCRLCache.at, pipinetCRLCache.pem = h, time.Now(), out
	return out, nil
}

// PipinetCACertWeb: GET /pipinet/ca.crt[?format=der] – öffentlich (Geräte brauchen sie zum Festhalten).
// Legt die CA nie an: solange nichts ausgestellt wurde, 404.
func (h *Handler) PipinetCACertWeb(w http.ResponseWriter, r *http.Request) {
	ca, err := h.pipinetExistingCA(r.Context())
	if err != nil {
		http.Error(w, "Zertifizierungsstelle nicht verfügbar", pkiUnavailableStatus(err))
		return
	}
	if ca == nil {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("format") == "der" {
		b, _ := pem.Decode(ca.CertPEM)
		pkiDownload(w, "pipinet-ca.cer", "application/pkix-cert", b.Bytes)
		return
	}
	pkiDownload(w, "pipinet-ca.crt", "application/x-x509-ca-cert", ca.CertPEM)
}

// PipinetCRLWeb: GET /pipinet/crl.pem – öffentlich, bis zu 60 Sekunden zwischengespeichert.
func (h *Handler) PipinetCRLWeb(w http.ResponseWriter, r *http.Request) {
	crl, err := h.pipinetCRL(r.Context())
	if err != nil {
		http.Error(w, "Sperrliste nicht verfügbar", pkiUnavailableStatus(err))
		return
	}
	if crl == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	pkiDownload(w, "pipinet-crl.pem", "application/x-pem-file", crl)
}

// pipinetCAPublic liefert das Zertifikat der Pipinet-CA (nur lesend, legt nichts an); nil = noch keine.
func (h *Handler) pipinetCAPublic(ctx context.Context) *x509.Certificate {
	var s string
	if err := h.db.QueryRow(ctx, `SELECT cert_pem FROM pipinet_ca_keys WHERE id = 1`).Scan(&s); err != nil {
		return nil
	}
	b, _ := pem.Decode([]byte(s))
	if b == nil {
		return nil
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil
	}
	return c
}
