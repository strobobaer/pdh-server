package web

// Pipinet-CA (0.82.248): Gerätezertifikate stammen ausschließlich aus einer eigenen Zertifizierungsstelle mit
// eigenem Schlüssel. Sie ist NICHT die PDH-CA: nginx und Nextcloud vertrauen nur der PDH-CA für persönliche
// Client-Zertifikate – ein Gerätezertifikat darf dort nie als Persönliches gelten (und umgekehrt). Maßgeblich für
// den Zugang bleibt die Datenbankzeile; die Sperrliste (/pipinet/crl.pem) listet gesperrte Seriennummern für alle,
// die die Kette prüfen wollen.

import (
	"context"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net/http"
	"time"
)

const (
	pipinetSettingCert = "pipinet.ca_cert"
	pipinetSettingKey  = "pipinet.ca_key"
	pipinetCAName      = "Pipinet Geräte-Zertifizierungsstelle"
)

// pipinetLoadCA lädt die Pipinet-CA, legt sie beim ersten Ausstellen an (Schlüsselablage wie bei der PDH-CA,
// verschlüsselt in app_settings). Am Spiegel wird keine angelegt.
func (h *Handler) pipinetLoadCA(ctx context.Context) (*pkiCA, error) {
	pkiMu.Lock()
	defer pkiMu.Unlock()
	certPEM := h.getUpdateSetting(ctx, pipinetSettingCert, "")
	keyEnc := h.getUpdateSetting(ctx, pipinetSettingKey, "")
	if certPEM != "" && keyEnc != "" {
		keyPEM, err := decryptSecret(h.pkiKey(), keyEnc)
		if err != nil {
			return nil, errPipinetKey
		}
		return parseCA([]byte(certPEM), []byte(keyPEM))
	}
	if h.Mirror().On {
		return nil, errMirrorNotCreated
	}
	org := h.branding().AppName
	ca, keyPEM, err := newCANamed(pipinetCAName, org, time.Now())
	if err != nil {
		return nil, err
	}
	enc, err := encryptSecret(h.pkiKey(), string(keyPEM))
	if err != nil {
		return nil, err
	}
	if err := h.setUpdateSetting(ctx, pipinetSettingKey, enc); err != nil {
		return nil, err
	}
	if err := h.setUpdateSetting(ctx, pipinetSettingCert, string(ca.CertPEM)); err != nil {
		return nil, err
	}
	componentLog("pipinet").Info().Str("ca", ca.Cert.Subject.CommonName).Msg("pipinet-zertifizierungsstelle angelegt")
	return ca, nil
}

type pipinetErr string

func (e pipinetErr) Error() string { return string(e) }

const errPipinetKey = pipinetErr("Pipinet-CA-Schlüssel nicht lesbar – wurde PDH_AUTH_JWTSECRET bzw. PDH_CREDENTIALS_KEY geändert?")

// pipinetCRL: Sperrliste der Pipinet-CA (gesperrte, noch nicht abgelaufene Seriennummern).
func (h *Handler) pipinetCRL(ctx context.Context) ([]byte, error) {
	ca, err := h.pipinetLoadCA(ctx)
	if err != nil {
		return nil, err
	}
	var revoked []x509.RevocationListEntry
	rows, err := h.db.Query(ctx, `SELECT serial, revoked_at FROM device_identities
		WHERE revoked_at IS NOT NULL AND serial <> '' AND expires_at > NOW() - interval '8 days'`)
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
	return pkiBuildCRL(ca, revoked, time.Now())
}

// PipinetCACertWeb: GET /pipinet/ca.crt[?format=der] – öffentlich (Geräte brauchen sie zum Festhalten).
func (h *Handler) PipinetCACertWeb(w http.ResponseWriter, r *http.Request) {
	ca, err := h.pipinetLoadCA(r.Context())
	if err != nil {
		http.Error(w, "Zertifizierungsstelle nicht verfügbar", pkiUnavailableStatus(err))
		return
	}
	if r.URL.Query().Get("format") == "der" {
		b, _ := pem.Decode(ca.CertPEM)
		pkiDownload(w, "pipinet-ca.cer", "application/pkix-cert", b.Bytes)
		return
	}
	pkiDownload(w, "pipinet-ca.crt", "application/x-x509-ca-cert", ca.CertPEM)
}

// PipinetCRLWeb: GET /pipinet/crl.pem – öffentlich.
func (h *Handler) PipinetCRLWeb(w http.ResponseWriter, r *http.Request) {
	crl, err := h.pipinetCRL(r.Context())
	if err != nil {
		http.Error(w, "Sperrliste nicht verfügbar", pkiUnavailableStatus(err))
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	pkiDownload(w, "pipinet-crl.pem", "application/x-pem-file", crl)
}

// pipinetCAPublic liefert das Zertifikat der Pipinet-CA (nur lesend, legt nichts an); nil = noch keine.
func (h *Handler) pipinetCAPublic(ctx context.Context) *x509.Certificate {
	s := h.getUpdateSetting(ctx, pipinetSettingCert, "")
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
