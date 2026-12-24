package web

// Pipinet: Geräteidentität (0.82.248, Entwurf docs/superpowers/specs/2026-12-18-pdh-netz-geraeteidentitaet-design.md).
//
// Jedes Gerät (Schoner-PC, später Terminal, App, Datenlieferant) hat eine unveränderliche Kennung (UUIDv7), einen
// Namen „<art>-<name>.pipinet“ (nie wiederverwendet), einen Ed25519-Schlüssel und ein Zertifikat der PDH-CA mit
// 90 Tagen Laufzeit. Der Fingerabdruck (SHA-256 über den öffentlichen Schlüssel) rollt: ab 30 Tage vor Ablauf
// erneuert das Gerät mit dem noch gültigen Schlüssel (POST /id/v1/renew, neuer Schlüssel, gleicher Name); der
// vorherige Fingerabdruck gilt noch 7 Tage. Jede Geräteanfrage ist signiert (internal/devicesig) und läuft so über
// jeden Weg – intern, Tailnet, Cloudflare. Die Identität ersetzt nie die Anmeldung einer Person.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/devicesig"
)

const (
	permDevicesAdmin = "devices.admin"

	pipinetSuffix    = ".pipinet"
	identityLifetime = 90 * 24 * time.Hour
	identityRenewAt  = 30 * 24 * time.Hour // so lange vor Ablauf darf (und soll) das Gerät erneuern
	identityOverlap  = 7 * 24 * time.Hour  // der vorherige Fingerabdruck gilt noch so lange
	identityWarnAt   = 14 * 24 * time.Hour // Meldung an die IT, wenn das Gerät dann noch nicht erneuert hat

	// PathRenew: Erneuern, für jede Geräteart gleich (signiert mit dem noch gültigen Schlüssel)
	pathIdentityRenew = "/id/v1/renew"
)

// identityArts: Geräteart → Namensvorsatz.
var identityArts = map[string]string{"schoner-pc": "schoner", "terminal": "terminal", "app": "app", "lieferant": "lieferant", "server": "server"}

var (
	errIdentityLocked = errors.New("Die Geräteidentität ist von Hand gesperrt")
	errIdentityName   = errors.New("Kein freier Gerätename")
)

// deviceVerifier: Prüfer für signierte Geräteanfragen (Nonce-Speicher je Server).
func (h *Handler) deviceVerifier() *devicesig.Verifier {
	h.devSigOnce.Do(func() {
		h.devDir = &deviceDir{h: h}
		h.devSig = devicesig.NewVerifier(h.deviceLookup)
		h.devSig.Known = h.devDir.known
	})
	return h.devSig
}

// deviceLookup liefert die Identität zur Kennung (nil = unbekannt). Immer frisch aus der Datenbank: eine Sperre
// wirkt mit der nächsten Anfrage.
func (h *Handler) deviceLookup(ctx context.Context, id string) (*devicesig.Identity, error) {
	deviceLookupCalls.Add(1)
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	var i devicesig.Identity
	var prevUntil *time.Time
	var prevPub []byte
	var prevFP, ref, dept *string
	var revoked bool
	err := h.db.QueryRow(ctx, `SELECT id::text, art, name, ref_id::text, department_id::text, pub_cur, fp_cur, pub_prev, fp_prev,
			prev_valid_until, expires_at, revoked_at IS NOT NULL, cur_used_at IS NOT NULL
		FROM device_identities WHERE id = $1::uuid`, id).Scan(&i.ID, &i.Art, &i.Name, &ref, &dept, &i.PubCur, &i.FPCur, &prevPub, &prevFP,
		&prevUntil, &i.ExpiresAt, &revoked, &i.CurUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	i.Revoked = revoked
	if ref != nil {
		i.RefID = *ref
	}
	if dept != nil {
		i.DepartmentID = *dept
	}
	if prevPub != nil && prevFP != nil && prevUntil != nil {
		i.PubPrev, i.FPPrev, i.PrevValidUntil = prevPub, *prevFP, *prevUntil
	}
	return &i, nil
}

// failKey: Schlüssel der Fehlversuchszähler je Absender – die ermittelte Client-Adresse (nur ein vertrauenswürdiger
// Proxy auf diesem Rechner darf sie per X-Forwarded-For nennen, wie bei requestOrigin), nie RemoteAddr: hinter dem
// Proxy wäre das für alle 127.0.0.1.
func (h *Handler) failKey(r *http.Request) string {
	return senderKey(h.requestOrigin(r))
}

// Zähler für signierte Geräteanfragen: je (behauptete Gerätekennung, Absender) eng, je Absender insgesamt weit. So
// sperrt ein Angreifer mit erfundenen Kennungen kein echtes Gerät aus (dessen Schlüssel ist ein anderer), und ein
// Absender, der viele Kennungen durchprobiert, wird trotzdem gebremst.
var (
	deviceFailPerID     = newFailLimiter(10, 5*time.Minute)
	deviceFailPerSender = newFailLimiter(60, 5*time.Minute)
	deviceFailPerNet    = newFailLimiter(300, 5*time.Minute) // öffentliche IPv6: das ganze /64 des Absenders
)

func (h *Handler) deviceFailIDKey(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get(devicesig.HdrDevice))
	if len(id) > 64 {
		id = id[:64]
	}
	return "dev:" + id + "|" + h.failKey(r)
}

// deviceDir: Verzeichnis aller Geräteidentitäten (Kennung → Fingerabdrücke) im Speicher. Damit weist der Prüfer eine
// erfundene Kennung oder einen falschen Fingerabdruck ohne Datenbankabfrage und ohne den Körper zu lesen ab. Es wird
// höchstens alle 60 s neu geladen, bei einem Fehlgriff (unbekannt) höchstens alle 5 s (eine Flut mit erfundenen
// Kennungen kostet also höchstens eine kleine Abfrage je 5 s) und nach dem Ausstellen oder Erneuern 10 s lang
// häufiger (damit ein gerade gekoppeltes Gerät sofort erkannt wird).
type deviceDir struct {
	h         *Handler
	mu        sync.RWMutex
	m         map[string]deviceDirEntry
	loaded    time.Time
	tried     time.Time
	fastUntil time.Time
}

// Zähler (für Tests): Abfragen einzelner Identitäten und Neuladen des Verzeichnisses.
var deviceLookupCalls, deviceDirReloads atomic.Int64

type deviceDirEntry struct {
	cur, prev string
	prevUntil time.Time
}

const (
	deviceDirTTL      = 60 * time.Second
	deviceDirMissWait = 5 * time.Second
	deviceDirFastWait = 500 * time.Millisecond
	deviceDirFast     = 10 * time.Second
)

// touch: eine Identität wurde ausgestellt oder erneuert – kurze Zeit häufiger neu laden.
// Aufrufen nach dem Commit; ohne Verzeichnis (noch nie geprüft) tut es nichts – das erste Prüfen lädt ohnehin frisch.
func (d *deviceDir) touch() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.fastUntil = time.Now().Add(deviceDirFast)
	d.tried = time.Time{} // der nächste Fehlgriff lädt sofort neu
	d.mu.Unlock()
}

func (e deviceDirEntry) knows(fp string, now time.Time) bool {
	return fp == e.cur || (e.prev != "" && fp == e.prev && now.Before(e.prevUntil))
}

// known: true, wenn Kennung und Fingerabdruck bekannt sind – oder die Datenbank nicht lesbar ist (dann entscheidet
// die Abfrage des Prüfers und meldet den Fehler).
func (d *deviceDir) known(id, fp string, now time.Time) bool {
	d.mu.RLock()
	e, ok := d.m[id]
	fresh := d.m != nil && time.Since(d.loaded) < deviceDirTTL
	d.mu.RUnlock()
	if ok && fresh && e.knows(fp, now) {
		return true
	}
	if fresh && !(ok && e.knows(fp, now)) {
		// Fehlgriff: höchstens selten neu laden und noch einmal prüfen
		d.mu.RLock()
		wait := deviceDirMissWait
		if time.Now().Before(d.fastUntil) {
			wait = deviceDirFastWait
		}
		again := time.Since(d.tried) >= wait
		d.mu.RUnlock()
		if !again {
			return false
		}
	}
	if !d.reload() {
		return true
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok = d.m[id]
	return ok && e.knows(fp, now)
}

// reload lädt das Verzeichnis neu; false = Datenbank nicht lesbar (altes Verzeichnis bleibt).
func (d *deviceDir) reload() bool {
	d.mu.Lock()
	d.tried = time.Now()
	d.mu.Unlock()
	deviceDirReloads.Add(1)
	if d.h.db == nil {
		return false
	}
	rows, err := d.h.db.Query(context.Background(), `SELECT id::text, fp_cur, COALESCE(fp_prev, ''), COALESCE(prev_valid_until, 'epoch'::timestamptz) FROM device_identities`)
	if err != nil {
		return false
	}
	defer rows.Close()
	m := map[string]deviceDirEntry{}
	for rows.Next() {
		var id string
		var e deviceDirEntry
		if rows.Scan(&id, &e.cur, &e.prev, &e.prevUntil) != nil {
			return false
		}
		m[id] = e
	}
	if rows.Err() != nil {
		return false
	}
	d.mu.Lock()
	d.m, d.loaded = m, time.Now()
	d.mu.Unlock()
	return true
}

// deviceSlots begrenzt gleichzeitige Prüfungen für gebremste Absender (insgesamt 16, je Absender 4), damit auch eine
// Flut mit einer echten Kennung nicht beliebig viele Datenbankabfragen und Körper-Lesevorgänge gleichzeitig auslöst.
type deviceSlotSet struct {
	mu    sync.Mutex
	total int
	per   map[string]int
}

const (
	deviceSlotsTotal  = 16
	deviceSlotsSender = 4
)

var deviceSlots = &deviceSlotSet{per: map[string]int{}}

func (s *deviceSlotSet) acquire(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= deviceSlotsTotal || s.per[key] >= deviceSlotsSender {
		return false
	}
	s.total++
	s.per[key]++
	return true
}

func (s *deviceSlotSet) release(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total--
	if s.per[key]--; s.per[key] <= 0 {
		delete(s.per, key)
	}
}

// deviceThrottled: ist dieser Absender (oder sein Netz) gerade gebremst?
func deviceThrottled(keys []string, now time.Time) bool {
	for i, k := range keys {
		if i == 0 && deviceFailPerSender.blocked(k, now) || i > 0 && deviceFailPerNet.blocked(k, now) {
			return true
		}
	}
	return false
}

// deviceFail schreibt eine abgewiesene Geräteanfrage im JSON-Format der Schoner-Wege (error, kind) und zählt
// Fehlversuche je Gerätekennung und Absender.
func (h *Handler) deviceFail(w http.ResponseWriter, r *http.Request, f *devicesig.Failure) {
	now := time.Now()
	keys := senderKeys(h.requestOrigin(r))
	// Schon gebremste Absender bekommen für Anfragen, die nicht als echt erkannt wurden („unbekannt“), nur noch 429 (billig,
	// ohne weitere Auskunft). Alle anderen Ablehnungen kommen erst nach gültiger Signatur (gesperrt, abgelaufen, Art,
	// Uhr, Neustart, Wiederholung) oder sind keine Fehlversuche – die bekommen auch ein gebremster Absender in der
	// echten Art zu lesen. Gültig signierte Anfragen werden nie gebremst.
	if f.Kind == "unbekannt" && (deviceFailPerID.blocked(h.deviceFailIDKey(r), now) || deviceThrottled(keys, now)) {
		saverPCFail(w, http.StatusTooManyRequests, "", msgPairBlocked)
		return
	}
	// „zeit“ (falsche Uhr eines echten Geräts) und die Ablehnungen nach gültiger Signatur zählen nicht als Fehlversuch
	switch f.Kind {
	case "unbekannt", "wiederholt":
		deviceFailPerID.fail(h.deviceFailIDKey(r), now)
		for i, k := range keys {
			if i == 0 {
				deviceFailPerSender.fail(k, now)
			} else {
				deviceFailPerNet.fail(k, now)
			}
		}
		authLog(r, false, "geraet-signatur", "", "", "", f.Kind)
	}
	saverPCFail(w, f.Status, f.Kind, f.Msg)
}

// deviceGuard: Middleware für signierte Geräteanfragen der genannten Arten; vorher die Bremse.
func (h *Handler) deviceGuard(arts ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// erst die Signatur: eine gültig signierte Anfrage wird nie gebremst (auch wenn derselbe Absender oder
			// dasselbe Netz viele ungültige geschickt hat) – die Bremse trifft nur ungültige Anfragen
			// Gebremste Absender prüfen nur wenige Anfragen gleichzeitig (gültig signierte kommen im Rahmen davon durch)
			if keys := senderKeys(h.requestOrigin(r)); deviceThrottled(keys, time.Now()) {
				if !deviceSlots.acquire(keys[0]) {
					saverPCFail(w, http.StatusTooManyRequests, "", msgPairBlocked)
					return
				}
				defer deviceSlots.release(keys[0])
			}
			ident, f := h.deviceVerifier().Verify(r, arts...)
			if f != nil {
				h.deviceFail(w, r, f)
				return
			}
			// erste Anfrage mit dem aktuellen Schlüssel festhalten (dann gilt der vorherige nicht mehr zum Erneuern)
			if ident.UsedFP == ident.FPCur && !ident.CurUsed && h.db != nil && !h.Mirror().On {
				if _, err := h.db.Exec(r.Context(), `UPDATE device_identities SET cur_used_at = NOW() WHERE id = $1::uuid AND fp_cur = $2 AND cur_used_at IS NULL`,
					ident.ID, ident.FPCur); err != nil {
					componentLog("pipinet").Warn().Err(err).Msg("schlüsselgebrauch vermerken")
				}
			}
			next.ServeHTTP(w, r.WithContext(devicesig.WithIdentity(r.Context(), ident)))
		})
	}
}

// ── Namen ──────────────────────────────────────────────────────

var umlautSlug = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "ae", "Ö", "oe", "Ü", "ue")

// identitySlug: Teil des Gerätenamens aus der Anzeigebezeichnung (a–z, 0–9, Bindestrich; höchstens 40 Zeichen).
func identitySlug(label string) string {
	s := strings.ToLower(umlautSlug.Replace(strings.TrimSpace(label)))
	var b strings.Builder
	dash := true
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	if out == "" {
		out = "geraet"
	}
	return out
}

var identityNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}\.pipinet$`)

// ── Zertifikat ────────────────────────────────────────────────

// pkiSignDevice stellt das Gerätezertifikat aus: Schlüssel vom Gerät (nie ein Schlüssel vom Server), Name im
// Betreff und als DNS-Name, Kennung und Art als URI. Nur Client-Authentifizierung.
func pkiSignDevice(ca *pkiCA, pub ed25519.PublicKey, id, name, art string, now time.Time) (certPEM []byte, serial string, notAfter time.Time, err error) {
	sn, err := pkiSerial()
	if err != nil {
		return nil, "", time.Time{}, err
	}
	notAfter = now.Add(identityLifetime)
	if notAfter.After(ca.Cert.NotAfter) {
		notAfter = ca.Cert.NotAfter
	}
	u := &url.URL{Scheme: "pipinet", Host: "device", Path: "/" + art + "/" + id}
	tpl := &x509.Certificate{
		SerialNumber:          sn,
		Subject:               pkix.Name{CommonName: name, OrganizationalUnit: []string{art}, Organization: ca.Cert.Subject.Organization},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{name},
		URIs:                  []*url.URL{u},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.Cert, pub, ca.Key)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), hex.EncodeToString(sn.Bytes()), notAfter, nil
}

// ── Ausstellen ────────────────────────────────────────────────

type identityIn struct {
	Art, Label, RefID, DeptID, By string
	Pub                           ed25519.PublicKey
	ReuseID                       string // gesperrte oder ersetzte Identität derselben Art unter demselben Namen weiterführen
}

type identityOut struct {
	ID, Name, FP string
	CertPEM      []byte
	ExpiresAt    time.Time
	Reused       bool
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// issueIdentityTx legt die Identität an (oder führt eine vorhandene mit neuem Schlüssel weiter). Die CA lädt der
// Aufrufer vorher (nie in der Transaktion). Der Name entsteht aus Art und Bezeichnung und bekommt bei Doppelung
// -2, -3 … – ein Name wird nie wiederverwendet.
func (h *Handler) issueIdentityTx(ctx context.Context, tx pgx.Tx, ca *pkiCA, in identityIn, now time.Time) (identityOut, error) {
	prefix, ok := identityArts[in.Art]
	if !ok || len(in.Pub) != ed25519.PublicKeySize {
		return identityOut{}, errors.New("ungültige Angaben für die Geräteidentität")
	}
	fp := devicesig.Fingerprint(in.Pub)
	if in.ReuseID != "" {
		var name, art string
		var reason *string
		err := tx.QueryRow(ctx, `SELECT name, art, revoked_reason FROM device_identities WHERE id = $1::uuid FOR UPDATE`, in.ReuseID).Scan(&name, &art, &reason)
		if err == nil && art == in.Art {
			if reason != nil && *reason == "hand" {
				return identityOut{}, errIdentityLocked
			}
			certPEM, serial, notAfter, err := pkiSignDevice(ca, in.Pub, in.ReuseID, name, art, now)
			if err != nil {
				return identityOut{}, err
			}
			if _, err := tx.Exec(ctx, `SELECT set_config('pdh.allow_identity_reuse', 'on', true)`); err != nil {
				return identityOut{}, err
			}
			if _, err := tx.Exec(ctx, `UPDATE device_identities SET pub_cur = $2, fp_cur = $3, pub_prev = NULL, fp_prev = NULL, prev_valid_until = NULL, cur_used_at = NULL,
					cert_pem = $4, serial = $5, issued_at = $6, expires_at = $7, renewed_at = NULL, expiry_warned_at = NULL, revoked_at = NULL,
					revoked_reason = NULL, revoked_by = NULL, ref_id = $8::uuid, label = $9,
					department_id = COALESCE($10::uuid, department_id) WHERE id = $1::uuid`,
				in.ReuseID, []byte(in.Pub), fp, string(certPEM), serial, now, notAfter, nullStr(in.RefID), in.Label, nullStr(in.DeptID)); err != nil {
				return identityOut{}, err
			}
			if err := identityEvent(ctx, tx, in.ReuseID, "wiederverwendet", in.By, "neu gekoppelt, gleicher Name"); err != nil {
				return identityOut{}, err
			}
			return identityOut{ID: in.ReuseID, Name: name, FP: fp, CertPEM: certPEM, ExpiresAt: notAfter, Reused: true}, nil
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return identityOut{}, err
		}
	}
	slug := identitySlug(in.Label)
	var id, name string
	for n := 1; n <= 60; n++ {
		cand := prefix + "-" + slug
		switch {
		case n > 20: // viele gleiche Bezeichnungen: zufälliger Zusatz statt endloser Zahlen (nie „erschöpft“ durch Zählen)
			var rb [3]byte
			if _, err := rand.Read(rb[:]); err != nil {
				return identityOut{}, err
			}
			cand += "-" + hex.EncodeToString(rb[:])
		case n > 1:
			cand += "-" + strconv.Itoa(n)
		}
		name = cand + pipinetSuffix
		if len(name) > 63+len(pipinetSuffix) || !identityNameRe.MatchString(name) {
			return identityOut{}, errIdentityName
		}
		err := tx.QueryRow(ctx, `INSERT INTO device_identities (art, name, label, department_id, ref_id, pub_cur, fp_cur, cert_pem, serial, expires_at, created_by)
			VALUES ($1, $2, $3, $4::uuid, $5::uuid, $6, $7, '', '', $8, $9::uuid) ON CONFLICT (name) DO NOTHING RETURNING id::text`,
			in.Art, name, in.Label, nullStr(in.DeptID), nullStr(in.RefID), []byte(in.Pub), fp, now.Add(identityLifetime), nullStr(in.By)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return identityOut{}, err
		}
		break
	}
	if id == "" {
		return identityOut{}, errIdentityName
	}
	certPEM, serial, notAfter, err := pkiSignDevice(ca, in.Pub, id, name, in.Art, now)
	if err != nil {
		return identityOut{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE device_identities SET cert_pem = $2, serial = $3, issued_at = $4, expires_at = $5 WHERE id = $1::uuid`,
		id, string(certPEM), serial, now, notAfter); err != nil {
		return identityOut{}, err
	}
	if err := identityEvent(ctx, tx, id, "ausgestellt", in.By, in.Art); err != nil {
		return identityOut{}, err
	}
	return identityOut{ID: id, Name: name, FP: fp, CertPEM: certPEM, ExpiresAt: notAfter}, nil
}

func identityEvent(ctx context.Context, q identityExecer, id, event, by, note string) error {
	_, err := q.Exec(ctx, `INSERT INTO device_identity_events (identity_id, event, by_user, note) VALUES ($1::uuid, $2, $3::uuid, $4)`, id, event, nullStr(by), note)
	return err
}

// revokeIdentity sperrt eine Identität (sofort wirksam, Grund festgehalten). Ist die Art ein Schoner-PC, wird auch
// dessen Zeile in terminal_devices gesperrt – von Hand heißt dort „hand“ (kommt nie von selbst zurück).
// ok = false: gab es nicht oder war schon gesperrt.
func (h *Handler) revokeIdentity(ctx context.Context, id, reason, by string) (ok bool, err error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var ref *string
	var art string
	// Von Hand sperren geht auch bei einer schon (automatisch) gesperrten Identität: der Grund wird „hand“ – danach
	// kann sie nie wieder per Neu-Koppeln weitergeführt werden. Jede andere Sperre trifft nur Offene.
	err = tx.QueryRow(ctx, `UPDATE device_identities SET revoked_at = COALESCE(revoked_at, NOW()), revoked_reason = $2, revoked_by = $3::uuid
		WHERE id = $1::uuid AND (revoked_at IS NULL OR ($2 = 'hand' AND revoked_reason IS DISTINCT FROM 'hand'))
		RETURNING art, ref_id::text`, id, reason, nullStr(by)).Scan(&art, &ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := identityEvent(ctx, tx, id, "gesperrt", by, reason); err != nil {
		return false, err
	}
	if art == "schoner-pc" && ref != nil && reason == "hand" {
		if _, err := tx.Exec(ctx, `UPDATE terminal_devices SET revoked_at = COALESCE(revoked_at, NOW()), revoked_reason = 'hand'
			WHERE id = $1::uuid AND client_kind = 'schoner-pc'`, *ref); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	pipinetCRLDrop()
	if art == "schoner-pc" && ref != nil {
		saverPCDevices.forget(*ref)
	}
	return true, nil
}

// revokeIdentitiesByRef sperrt die Identität(en) zu einer Zeile der Geräteart (z. B. PC entfernt oder
// gesperrt). Fehler werden protokolliert, nie nach oben gereicht: die Zeile der Art entscheidet allein über den Zugang.
func revokeIdentitiesByRef(ctx context.Context, q identityExecer, ref, reason string) {
	// Von Hand („hand“) gilt auch über eine schon automatisch gesperrte Identität (wie revokeIdentity).
	if _, err := q.Exec(ctx, `WITH r AS (UPDATE device_identities SET revoked_at = COALESCE(revoked_at, NOW()), revoked_reason = $2
			WHERE ref_id = $1::uuid AND (revoked_at IS NULL OR ($2 = 'hand' AND revoked_reason IS DISTINCT FROM 'hand')) RETURNING id)
		INSERT INTO device_identity_events (identity_id, event, note) SELECT id, 'gesperrt', $2 FROM r`, ref, reason); err != nil {
		componentLog("pipinet").Warn().Err(err).Msg("identität zur gerätezeile nicht gesperrt")
	}
	// Die Sperrliste verwirft der Aufrufer nach dem Commit seiner Transaktion (pipinetCRLDrop); sonst gilt der
	// Zwischenspeicher höchstens eine Minute.
}

// ── Erneuern ───────────────────────────────────────────────────

type identityRenewRequest struct {
	PublicKey string `json:"public_key"`
	Proof     string `json:"proof"` // Besitzbeweis des neuen Schlüssels
}

// IdentityRenewResponse: neues Zertifikat und die CA zum Festhalten.
type IdentityRenewResponse struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	CertPEM     string `json:"cert_pem"`
	CAPEM       string `json:"ca_pem"`
	ExpiresAt   int64  `json:"expires_at"`
}

// IdentityRenew: POST /id/v1/renew – signiert mit dem noch gültigen Schlüssel (aktuell oder vorheriger, falls die
// letzte Antwort verloren ging). Erst ab 30 Tage vor Ablauf; der Name bleibt, der Schlüssel wechselt, der bisher
// benutzte Fingerabdruck gilt noch 7 Tage.
func (h *Handler) IdentityRenew(w http.ResponseWriter, r *http.Request) {
	ident := devicesig.FromContext(r.Context())
	if ident == nil {
		saverPCFail(w, http.StatusUnauthorized, "unbekannt", "Gerät nicht erkannt.")
		return
	}
	if h.Mirror().On {
		saverPCFail(w, http.StatusServiceUnavailable, "spiegel", msgPCMirror)
		return
	}
	var in identityRenewRequest
	if !saverPCDecode(w, r, &in) {
		return
	}
	pub, err := devicesig.ParsePublicKey(in.PublicKey)
	if err != nil || !devicesig.CheckProof(pub, "renew", ident.ID, in.Proof) {
		saverPCFail(w, http.StatusBadRequest, "", "Neuer Schlüssel oder Besitzbeweis ungültig.")
		return
	}
	newFP := devicesig.Fingerprint(pub)
	if newFP == ident.FPCur || newFP == ident.FPPrev {
		saverPCFail(w, http.StatusBadRequest, "", "Der neue Schlüssel muss ein anderer sein.")
		return
	}
	now := time.Now()
	// Mit dem vorherigen Schlüssel darf nur erneuern, wer die Antwort der letzten Erneuerung nie bekam: solange der
	// aktuelle Schlüssel noch nie benutzt wurde. Das ist dann eine Wiederholung und nie „zu früh“ (die Frist wurde mit
	// der verlorenen Antwort schon verlängert). Wurde der aktuelle Schlüssel schon benutzt, ist der alte erledigt.
	viaPrev := ident.FPPrev != "" && ident.UsedFP == ident.FPPrev
	if viaPrev && ident.CurUsed {
		saverPCFail(w, http.StatusConflict, "stand", "Der aktuelle Schlüssel ist schon in Gebrauch – der vorherige gilt nicht mehr zum Erneuern.")
		return
	}
	if !viaPrev && ident.ExpiresAt.Sub(now) > identityRenewAt {
		saverPCFail(w, http.StatusConflict, "zu-frueh", "Zu früh zum Erneuern – erst 30 Tage vor Ablauf.")
		return
	}
	ctx := r.Context()
	ca, err := h.pipinetLoadCA(ctx)
	if err != nil {
		componentLog("pipinet").Error().Err(err).Msg("erneuern: ca")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Erneuern derzeit nicht möglich.")
		return
	}
	certPEM, serial, notAfter, err := pkiSignDevice(ca, pub, ident.ID, ident.Name, ident.Art, now)
	if err != nil {
		componentLog("pipinet").Error().Err(err).Msg("erneuern: zertifikat")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Erneuern derzeit nicht möglich.")
		return
	}
	// bedingt auf den Stand, den die Anfrage kannte: zwei gleichzeitige Erneuerungen setzen nur eine durch
	usedPub, overlapUntil := ident.PubCur, now.Add(identityOverlap)
	if viaPrev {
		usedPub, overlapUntil = ident.PubPrev, ident.PrevValidUntil // Wiederholung: die Frist des vorherigen Schlüssels wächst nicht
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		saverPCFail(w, http.StatusServiceUnavailable, "", "Erneuern derzeit nicht möglich.")
		return
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `UPDATE device_identities SET pub_prev = $4, fp_prev = $3, prev_valid_until = $5, pub_cur = $6, fp_cur = $7,
			cert_pem = $8, serial = $9, expires_at = $10, renewed_at = $11, expiry_warned_at = NULL, cur_used_at = NULL
		WHERE id = $1::uuid AND fp_cur = $2 AND revoked_at IS NULL AND (NOT $12::bool OR cur_used_at IS NULL)`,
		ident.ID, ident.FPCur, ident.UsedFP, []byte(usedPub), overlapUntil, []byte(pub), newFP, string(certPEM), serial, notAfter, now, viaPrev)
	if err == nil && tag.RowsAffected() == 0 {
		// die Anfrage kam mit dem vorherigen Schlüssel, der aktuelle wurde inzwischen ersetzt: Abbruch, nicht überschreiben
		saverPCFail(w, http.StatusConflict, "stand", "Die Identität hat sich inzwischen geändert. Bitte erneut versuchen.")
		return
	}
	if err == nil {
		err = identityEvent(ctx, tx, ident.ID, "erneuert", "", "neuer Schlüssel, Fingerabdruck "+newFP[:12])
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("pipinet").Error().Err(err).Msg("erneuern")
		saverPCFail(w, http.StatusServiceUnavailable, "", "Erneuern derzeit nicht möglich.")
		return
	}
	h.devDir.touch() // nach dem Commit: der neue Schlüssel soll sofort bekannt sein
	terminalJSON(w, http.StatusOK, IdentityRenewResponse{Name: ident.Name, Fingerprint: newFP, CertPEM: string(certPEM),
		CAPEM: string(ca.CertPEM), ExpiresAt: notAfter.Unix()})
}

// ── Nachtlauf: Meldung vor Ablauf ───────────────────────────────

// deviceIdentityNightly meldet Identitäten, die 14 Tage vor Ablauf noch nicht erneuert haben (das Gerät erneuert ab
// 30 Tage vor Ablauf selbst – wer jetzt noch nicht erneuert hat, ist aus oder gestört). Je Identität einmal;
// nie am Spiegel.
func (h *Handler) deviceIdentityNightly(ctx context.Context) {
	if h.db == nil || h.Mirror().On {
		return
	}
	rows, err := h.db.Query(ctx, `UPDATE device_identities SET expiry_warned_at = NOW()
		WHERE revoked_at IS NULL AND expiry_warned_at IS NULL AND expires_at < NOW() + $1::interval AND expires_at > NOW()
		RETURNING id::text, name, expires_at`, strconv.Itoa(int(identityWarnAt/time.Second))+" seconds")
	if err != nil {
		componentLog("pipinet").Error().Err(err).Msg("ablauf prüfen")
		return
	}
	type warn struct {
		id, name string
		at       time.Time
	}
	var ws []warn
	for rows.Next() {
		var x warn
		if rows.Scan(&x.id, &x.name, &x.at) == nil {
			ws = append(ws, x)
		}
	}
	rows.Close()
	if len(ws) == 0 {
		return
	}
	ids := append(h.usersWithPerm(ctx, permDevicesAdmin, ""), h.adminIDs(ctx)...)
	for _, x := range ws {
		_ = identityEvent(ctx, h.db, x.id, "ablauf-gemeldet", "", "läuft am "+x.at.Local().Format("02.01.2006")+" ab")
		h.systemNotify(ctx, ids, "Pipinet: Das Gerät „"+x.name+"“ hat seine Identität noch nicht erneuert. Sie läuft am "+
			x.at.Local().Format("02.01.2006")+" ab – danach kommt das Gerät nicht mehr ans PDH. Bitte das Gerät prüfen (eingeschaltet, im Netz).")
	}
}

// saverPassZone: Zone für die Folienauswahl eines Ausweises. Der Ausweis eines PCs mit gültiger Geräteidentität gilt
// unabhängig vom Netzort als „innen“ (die Identität ist der Beweis); sonst entscheidet die Herkunft der Anfrage.
func (h *Handler) saverPassZone(r *http.Request, pass saverPass) string {
	origin := h.requestOrigin(r)
	zone := origin.Zone()
	if origin.Tailnet {
		return "innen"
	}
	if saverInside(origin) || !strings.HasPrefix(pass.Device, saverPCDevicePrefix) || h.db == nil {
		return zone
	}
	var ok bool
	err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM device_identities
		WHERE ref_id = $1::uuid AND art = 'schoner-pc' AND revoked_at IS NULL AND expires_at > NOW())`,
		strings.TrimPrefix(pass.Device, saverPCDevicePrefix)).Scan(&ok)
	if err == nil && ok {
		return "innen"
	}
	return zone
}

// identityExecer: Transaktion oder Verbindung.
type identityExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}
