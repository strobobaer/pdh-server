package web

// Gespeicherte Geheimnisse: Schlüssel je Verwendungszweck, zwei Formate.
//
//   - v1 (bisher): AES-256-GCM mit einem Schlüssel, der aus dem Anmelde-Schlüssel
//     (PDH_CREDENTIALS_KEY bzw. PDH_AUTH_JWTSECRET) abgeleitet ist – Text „v1:…“ oder ohne Präfix.
//   - v2 (neu, pkg/datakey): Unterschlüssel je Zweck per HKDF aus PDH_SETTINGS_KEY, Text „v2:…“.
//
// Gelesen werden immer beide. Geschrieben wird v2 erst nach der Freigabe unter
// Server-Einstellungen (datakey.SetWriteV2); bis dahin bleibt alles wie vorher, damit ein
// Zurückrollen oder ein noch alter Server im Verbund nichts unlesbar macht.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"pdh/pkg/datakey"
)

// Zwecke der Unterschlüssel (Teil der Ableitung – nie umbenennen).
const (
	purposePartner   = "partner-credentials"
	purposeConn      = "connections"
	purposeDataNet   = "datanet"
	purposeESPPDH    = "esppdh"
	purposeCache     = "cache"
	purposeHMI       = "hmi-vnc"
	purposeKiosk     = "kiosk-terminal"
	purposeMailBr    = "mailbridge"
	purposeNetwork   = "network"
	purposePKI       = "pki"
	purposeVPN       = "vpn"
	purposeMessenger = "messenger"       // Bot-Token und Chat-Adressen der Messenger-Anbindung (messenger.go)
	purposeMSToken   = "microsoft-token" // eigenes Textformat (Base64 ohne Präfix), siehe microsoft_account.go
	purposeTOTP      = "totp-secret"     // Geheimnisse der Authenticator-App (twofa_store.go)
	purposeVault     = "vault"           // Admin-Schlüssel und Postfach-Kennwort des Kennwort-Tresors (vault.go)
	purposeDirectory = "directory-peer"  // Schlüssel für die Geräte von domainctl (directory_couple_store.go)
)

// secretKey bündelt den Zweck und den bisherigen (v1-)Schlüssel.
type secretKey struct {
	purpose string
	legacy  []byte
}

// legacyKeyOnly: roher v1-Schlüssel ohne Zweck (Tests, Altwege) – schreibt nie v2.
func legacyKeyOnly(b []byte) secretKey { return secretKey{legacy: b} }

// credentialsSecret: Ableitungsquelle der v1-Schlüssel.
func (h *Handler) credentialsSecret() string {
	if s := h.mailConfig().CredentialsKey; s != "" {
		return s
	}
	return h.jwtSecret
}

// purposeKey liefert den Schlüssel für einen Zweck samt dem bisherigen v1-Schlüssel
// (SHA-256 über „<label>:<geheimnis>“ wie früher).
func (h *Handler) purposeKey(purpose, legacyLabel string) secretKey {
	sum := sha256.Sum256([]byte(legacyLabel + ":" + h.credentialsSecret()))
	return secretKey{purpose: purpose, legacy: sum[:]}
}

func gcmFor(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealV1 verschlüsselt im alten Format.
func sealV1(key []byte, plain string) (string, error) {
	gcm, err := gcmFor(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return "v1:" + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func openV1(key []byte, enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc, "v1:"))
	if err != nil {
		return "", err
	}
	gcm, err := gcmFor(key)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ungültiger Schlüsseltext")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", errors.New("Passwort kann nicht entschlüsselt werden (Schlüssel geändert?)")
	}
	return string(plain), nil
}

// encryptSecret: neues Format, wenn freigegeben und möglich, sonst das bisherige.
func encryptSecret(k secretKey, plain string) (string, error) {
	if k.purpose != "" && datakey.WriteV2() {
		return datakey.SealV2(k.purpose, plain)
	}
	return sealV1(k.legacy, plain)
}

// v2UnreadableErr: ein Geheimnis im neuen Format lässt sich nicht öffnen. Aufrufer, die sonst ein
// neues Geheimnis erzeugen und das gespeicherte überschreiben würden, geben stattdessen diesen
// Fehler zurück: Mit dem richtigen PDH_SETTINGS_KEY wäre der Wert noch zu retten.
func v2UnreadableErr(what string) error {
	return fmt.Errorf("%s ist im neuen Format gespeichert und mit dem jetzigen Datenschlüssel PDH_SETTINGS_KEY nicht lesbar – es wird nichts überschrieben. Den richtigen Schlüssel in die Einstellungsdatei eintragen", what)
}

// decryptSecret liest beide Formate.
func decryptSecret(k secretKey, enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	if datakey.IsV2(enc) {
		if k.purpose == "" {
			return "", errors.New("Geheimnis im neuen Format, aber ohne Zweck geöffnet")
		}
		return datakey.OpenV2(k.purpose, enc)
	}
	return openV1(k.legacy, enc)
}
