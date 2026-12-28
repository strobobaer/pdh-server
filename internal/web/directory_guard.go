package web

// Schnittstelle domainctl ↔ PDH (0.82.463): Wer darf überhaupt fragen? Nur das eigene Netz und Tailscale,
// nur mit HTTPS und nur mit dem Schlüssel. Im Zweifel nein.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	keyDirectoryOn     = "directory.enabled"     // "1" = Schnittstelle eingeschaltet (Vorgabe aus)
	keyDirectoryKey    = "directory.key_sha256"  // nur die Prüfsumme des Schlüssels
	keyDirectoryKeyAt  = "directory.key_created" // wann erzeugt (Anzeige)
	keyDirectoryServer = "directory.server_id"   // feste Kennung der Datenbank (Migration 533)

	directoryKeyPrefix = "pdhd_"
	// directoryUserID: Urheber „domainctl“ im Änderungsverlauf (Migration 533).
	directoryUserID = "00000000-0000-4000-8000-00000000d0d3"
)

// directoryForeignHeaders: Merkmale eines Weges, über den die Anfrage aus dem Internet kommen kann
// (Cloudflare-Tunnel, Tailscale Funnel) oder eines weiteren Vermittlers, dem das PDH nicht traut.
var directoryForeignHeaders = []string{
	"CF-Connecting-IP", "Cf-Ray", "Cdn-Loop", "Cf-Visitor", "Cf-Ipcountry", "True-Client-IP",
	"Forwarded", "Via", "Tailscale-Funnel-Request",
}

// directoryOriginOK: Kommt die Anfrage mit HTTPS aus dem eigenen Netz oder über Tailscale?
//
// Zwei Wege zählen: direkt (ohne jede Weiterleitungs-Kopfzeile, mit TLS am PDH selbst) oder über den eigenen
// Proxy auf diesem Rechner (nginx, tailscale serve) mit genau einer Absenderadresse in X-Forwarded-For.
// Anders als originAddr wird nie weiter nach links gesucht. Eine Loopback-Anfrage ohne Kopfzeilen zählt nicht:
// So kommt auch ein Tunnel im TCP-Betrieb an, dessen Absender aus dem Internet stammen kann.
func directoryOriginOK(r *http.Request, cfg authNetConfig) bool {
	h := r.Header
	for _, name := range directoryForeignHeaders {
		if len(h.Values(name)) > 0 {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote, ok := parseOriginAddr(host)
	if !ok {
		return false
	}
	xff, xri := h.Values("X-Forwarded-For"), h.Values("X-Real-IP")
	addr, via := remote, viaDirect
	if remote.IsLoopback() {
		if len(xff) != 1 || len(xri) > 1 {
			return false
		}
		a, ok := parseOriginAddr(xff[0]) // eine Liste („a, b“) ist keine lesbare Adresse
		if !ok || a.IsLoopback() || a.IsUnspecified() {
			return false
		}
		if len(xri) == 1 {
			if real, ok := parseOriginAddr(xri[0]); !ok || real != a {
				return false
			}
		}
		if r.TLS == nil && !strings.EqualFold(strings.TrimSpace(h.Get("X-Forwarded-Proto")), "https") {
			return false
		}
		addr, via = a, viaProxy
	} else if len(xff) > 0 || len(xri) > 0 || r.TLS == nil {
		return false
	}
	o := classifyOrigin(addr, via, cfg)
	return !cfg.Broken && (o.Inside || o.Tailnet)
}

// newDirectoryKey: 32 zufällige Byte.
func newDirectoryKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return directoryKeyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func directoryKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// directoryKeyMatches vergleicht in gleichbleibender Zeit mit der gespeicherten Prüfsumme.
func directoryKeyMatches(stored, presented string) bool {
	if stored == "" || presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(directoryKeyHash(presented))) == 1
}

// directoryNewKey erzeugt einen Schlüssel und macht den alten damit ungültig. Der Klartext wird nur hier
// zurückgegeben und nirgends gespeichert.
func (h *Handler) directoryNewKey(ctx context.Context) (string, error) {
	key, err := newDirectoryKey()
	if err != nil {
		return "", err
	}
	return key, pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		st, err := lockDirectoryCoupling(ctx, tx)
		if err != nil {
			return err
		}
		if st.Coupled() { // gekoppelt gibt es keinen Schlüssel von Hand
			return errDirectoryCoupled
		}
		return directoryPutKey(ctx, tx, key)
	})
}

func (h *Handler) directoryOn(ctx context.Context) bool {
	return h.db != nil && h.getUpdateSetting(ctx, keyDirectoryOn, "") == "1"
}
