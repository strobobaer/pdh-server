package web

// Kopplung mit domainctl (0.82.472): Code, Beweis, Zeitfenster und die Adressen /kopplung, /kopplung/zertifikat,
// /kopplung/loesen und /geraete. Der Code geht nie über die Leitung: Beide Seiten zeigen mit einem HMAC über den
// Inhalt, dass sie ihn kennen. Code, Fenster und Bestätigungen stehen nur im Arbeitsspeicher.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	directoryAPIPath     = "/api/directory/v1"
	directoryProofHeader = "Domainctl-Beweis"
	directoryCodeChars   = "ACDEFHJKMNPQRTUVWXY3479"
	directoryPairFor     = 120 * time.Second
	directoryPairFails   = 5
	directoryOldKeyFor   = 10 * time.Minute
	directoryPeerPrefix  = "dclb_"
	directoryPeerPath    = "/pdh/lebt"
	directoryMaxDevices  = 16
)

var directoryPrintRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ---- Code und Beweis ----

func newDirectoryCode() (string, error) {
	b := make([]byte, 16)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(directoryCodeChars))))
		if err != nil {
			return "", err
		}
		b[i] = directoryCodeChars[n.Int64()]
	}
	return string(b), nil
}

// directoryCodeShow: in Vierergruppen zum Abtippen.
func directoryCodeShow(code string) string {
	var parts []string
	for len(code) > 4 {
		parts, code = append(parts, code[:4]), code[4:]
	}
	return strings.Join(append(parts, code), "-")
}

// directoryCodeSecret: das Geheimnis beim Koppeln – der Code ohne Bindestriche in Großbuchstaben.
func directoryCodeSecret(code string) string {
	return strings.ToUpper(strings.ReplaceAll(code, "-", ""))
}

func directoryProof(secret, text string) string {
	m := hmac.New(sha256.New, []byte("domainctl-pdh\x00"+secret))
	m.Write([]byte(text))
	return hex.EncodeToString(m.Sum(nil))
}

func directoryProofRequest(secret, path string, req []byte) string {
	return directoryProof(secret, path+" anfrage\x00"+sha256Hex(req))
}

func directoryProofResponse(secret, path string, req, resp []byte) string {
	return directoryProof(secret, path+" antwort\x00"+sha256Hex(req)+"\x00"+sha256Hex(resp))
}

// ---- Zeitfenster ----

// directoryRun: was nur im Arbeitsspeicher steht. Neustart und Rollentausch beenden Fenster und Bestätigungen.
type directoryRun struct {
	mu      sync.Mutex
	code    string
	gen     int
	until   time.Time
	fails   int
	renewed bool
	seen    string // erster Fingerabdruck dieses Fensters nach „unklar“; nur er lässt sich bestätigen

	releaseUntil time.Time // „Kopplung lösen“ im PDH bestätigt
	wantUntil    time.Time // domainctl möchte lösen

	alive    atomic.Bool // gültige Anfrage seit dem letzten Prüflauf
	watchMu  sync.Mutex
	lastTick time.Time

	certFn  func(ctx context.Context, port int, name string) (string, error) // Tests
	probeFn func(ctx context.Context, d dirDevice, key string) dirProbeResult
	noteFn  func(text string)
}

func (d *directoryRun) open(code string, now time.Time) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.gen++
	d.code, d.until, d.fails, d.renewed, d.seen = code, now.Add(directoryPairFor), 0, false, ""
	return d.gen
}

func (d *directoryRun) window(now time.Time) (code string, gen int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.windowLocked(now)
}

func (d *directoryRun) windowLocked(now time.Time) (string, int) {
	if d.code != "" && !now.Before(d.until) {
		d.closeLocked()
	}
	return d.code, d.gen
}

func (d *directoryRun) closeLocked() { d.code, d.seen = "", "" }

func (d *directoryRun) close() {
	d.mu.Lock()
	d.closeLocked()
	d.mu.Unlock()
}

// fail zählt einen falschen Beweis; nach fünf ist das Fenster zu.
func (d *directoryRun) fail(gen int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if gen != d.gen {
		return
	}
	if d.fails++; d.fails >= directoryPairFails {
		d.closeLocked()
	}
}

// Ergebnis von renew.
const (
	dirSeenClosed = iota // Fenster zu oder abgelaufen
	dirSeenFirst         // wird jetzt zum ersten Mal angezeigt
	dirSeenSame          // wurde in diesem Fenster schon angezeigt
	dirSeenOther         // anderer als der angezeigte; das Fenster ist jetzt zu
)

// renew: „unklar“ – ein Mensch muss vergleichen; das Fenster beginnt dafür einmal neu. Der erste Fingerabdruck bleibt:
// Ein späterer darf nicht den ersetzen, den der Mensch gerade vergleicht. Ein abgelaufenes Fenster bleibt zu.
func (d *directoryRun) renew(gen int, seen string, now time.Time) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c, g := d.windowLocked(now); c == "" || g != gen {
		return dirSeenClosed
	}
	switch d.seen {
	case "":
		d.seen = seen
	case seen:
		return dirSeenSame
	default:
		d.closeLocked()
		return dirSeenOther
	}
	if !d.renewed {
		d.renewed, d.until = true, now.Add(directoryPairFor)
	}
	return dirSeenFirst
}

func secondsLeft(until, now time.Time) int {
	if !until.After(now) {
		return 0
	}
	return int((until.Sub(now) + time.Second - 1) / time.Second)
}

// ---- Prüfungen der Eingaben ----

// dirDevice: ein Gerät aus PUT /geraete.
type dirDevice struct {
	Name    string `json:"name"`
	Adresse string `json:"adresse"`
	Abdruck string `json:"abdruck"`
}

func directoryPrint(s string) (string, bool) {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	return s, directoryPrintRe.MatchString(s)
}

// directoryDeviceURL: nur https, nur eine private Adresse (keine Namen, nicht Tailscale), nur der feste Pfad.
func directoryDeviceURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.EscapedPath() != directoryPeerPath || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(raw, "#") {
		return "", false
	}
	a, err := netip.ParseAddr(u.Hostname())
	if err != nil || a.Zone() != "" || !defaultPrivate(a.Unmap()) {
		return "", false
	}
	port := 443
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil || port < 1 || port > 65535 {
			return "", false
		}
	}
	return "https://" + net.JoinHostPort(a.Unmap().String(), strconv.Itoa(port)) + directoryPeerPath, true
}

func directoryDevices(key string, in []dirDevice) ([]dirDevice, error) {
	bad := func(field, msg string) error { return &dirError{http.StatusUnprocessableEntity, msg, field} }
	if len(in) == 0 {
		return nil, nil
	}
	if !strings.HasPrefix(key, directoryPeerPrefix) || len(key) == len(directoryPeerPrefix) || len(key) > 200 || strings.ContainsAny(key, " \t\r\n") {
		return nil, bad("schluessel", "Der Schlüssel für die Geräte ist ungültig.")
	}
	if len(in) > directoryMaxDevices {
		return nil, bad("geraete", "Das sind zu viele Geräte.")
	}
	seen := map[string]bool{}
	out := make([]dirDevice, 0, len(in))
	for _, d := range in {
		d.Name = strings.TrimSpace(d.Name)
		if d.Name == "" || len(d.Name) > 64 || seen[strings.ToLower(d.Name)] {
			return nil, bad("name", "Der Gerätename fehlt, ist zu lang oder doppelt.")
		}
		seen[strings.ToLower(d.Name)] = true
		var ok bool
		if d.Adresse, ok = directoryDeviceURL(d.Adresse); !ok {
			return nil, bad("adresse", "Die Adresse eines Geräts ist nicht erlaubt (nur https, private Adresse, fester Pfad).")
		}
		if d.Abdruck, ok = directoryPrint(d.Abdruck); !ok {
			return nil, bad("abdruck", "Der Fingerabdruck eines Geräts ist ungültig.")
		}
		out = append(out, d)
	}
	return out, nil
}

// ---- Eigenes Zertifikat ----

// directoryOwnCert: Fingerabdruck des Zertifikats, das dieser Rechner auf dem Port zeigt. Das Ziel ist fest
// 127.0.0.1; geprüft wird die Kette nicht, denn verglichen wird nur der Fingerabdruck.
func directoryOwnCert(ctx context.Context, port int, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12} //nolint:gosec // nur Fingerabdruck, nur Loopback
	if net.ParseIP(strings.Trim(name, "[]")) == nil {
		cfg.ServerName = name
	}
	c, err := (&tls.Dialer{Config: cfg}).DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	defer c.Close()
	certs := c.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", errors.New("kein Zertifikat")
	}
	return sha256Hex(certs[0].Raw), nil
}

func (h *Handler) directoryCertPrint(ctx context.Context, port int, name string) (string, error) {
	if h.dir.certFn != nil {
		return h.dir.certFn(ctx, port, name)
	}
	return directoryOwnCert(ctx, port, name)
}

// ---- POST /kopplung und /kopplung/zertifikat ----

type directoryPairIn struct {
	Schnittstelle int    `json:"schnittstelle"`
	Geraet        string `json:"geraet"`
	Abdruck       string `json:"abdruck"`
	Name          string `json:"name"`
	Port          int    `json:"port"`
	Zufall        string `json:"zufall"`
	Bestaetigt    bool   `json:"bestaetigt"`
}

func (in *directoryPairIn) check() error {
	bad := func(field, msg string) error { return &dirError{http.StatusUnprocessableEntity, msg, field} }
	var ok bool
	in.Geraet, in.Name = strings.TrimSpace(in.Geraet), strings.TrimSpace(in.Name)
	switch {
	case in.Schnittstelle != 1:
		return bad("schnittstelle", "Diese Fassung der Schnittstelle kennt das PDH nicht.")
	case in.Geraet == "" || len(in.Geraet) > 64:
		return bad("geraet", "Der Gerätename fehlt oder ist zu lang.")
	case in.Name == "" || len(in.Name) > 253:
		return bad("name", "Die Adresse des PDH fehlt oder ist zu lang.")
	case in.Port < 1 || in.Port > 65535:
		return bad("port", "Der Port ist ungültig.")
	}
	if in.Abdruck, ok = directoryPrint(in.Abdruck); !ok {
		return bad("abdruck", "Der Fingerabdruck ist ungültig.")
	}
	return nil
}

// directoryPairEnter: Herkunft, Bremse, Spiegel/Wartung – wie directoryGate, aber ohne Schlüssel und auch bei
// ausgeschalteter Schnittstelle.
func (h *Handler) directoryPairEnter(w http.ResponseWriter, r *http.Request) (sender string, ok bool) {
	w.Header().Set("Cache-Control", "no-store")
	if h.db == nil || !directoryOriginOK(r, h.authNets(r.Context())) {
		directoryNotFound(w)
		return "", false
	}
	sender = "verzeichnis:" + senderKey(h.requestOrigin(r))
	if h.directoryBlocked(w, r, sender) {
		return "", false
	}
	if !h.directoryWritable() {
		directoryReadOnly(w)
		return "", false
	}
	return sender, true
}

// directoryPairBody liest den Inhalt und prüft den Beweis über genau diese Bytes, bevor er ausgewertet wird.
func (h *Handler) directoryPairBody(w http.ResponseWriter, r *http.Request, sender, secret, path string, wrong func()) (body []byte, in directoryPairIn, ok bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, directoryBodyMax))
	if err != nil {
		directoryFail(w, http.StatusBadRequest, "Die Anfrage ließ sich nicht lesen.", "")
		return nil, in, false
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(directoryProofHeader)), []byte(directoryProofRequest(secret, path, body))) != 1 {
		wrong()
		h.directoryCountFail(r, sender, "falscher beweis")
		directoryFail(w, http.StatusForbidden, "Der Beweis stimmt nicht.", "")
		return nil, in, false
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	if !directoryBody(w, r, &in) {
		return nil, in, false
	}
	if err := in.check(); err != nil {
		directoryError(w, err)
		return nil, in, false
	}
	return body, in, true
}

// directoryProved antwortet mit 200 und dem Beweis über Anfrage und Antwort.
func directoryProved(w http.ResponseWriter, secret, path string, req []byte, v any) {
	out, err := json.Marshal(v)
	if err != nil {
		directoryError(w, err)
		return
	}
	w.Header().Set(directoryProofHeader, directoryProofResponse(secret, path, req, out))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(out)
}

// directoryCertVerdict vergleicht den Fingerabdruck mit dem eigenen Zertifikat. unclear: nicht feststellbar.
func (h *Handler) directoryCertVerdict(w http.ResponseWriter, r *http.Request, in directoryPairIn) (unclear, ok bool) {
	own, err := h.directoryCertPrint(r.Context(), in.Port, in.Name)
	if err != nil {
		componentLog("domainctl").Warn().Err(err).Int("port", in.Port).Msg("eigenes zertifikat nicht feststellbar")
		return true, true
	}
	if own != in.Abdruck {
		componentLog("domainctl").Warn().Str("gemeldet", in.Abdruck).Str("eigen", own).Msg("kopplung: anderes zertifikat – sitzt jemand dazwischen?")
		directoryFail(w, http.StatusConflict, "domainctl sieht ein anderes Zertifikat als das des PDH. Jemand sitzt dazwischen.", "abdruck")
		return false, false
	}
	return false, true
}

func (h *Handler) directoryPairAPI(w http.ResponseWriter, r *http.Request) {
	const path = "/kopplung"
	sender, ok := h.directoryPairEnter(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if st, err := h.directoryCoupling(ctx, h.db); err != nil {
		directoryError(w, err)
		return
	} else if st.Coupled() {
		directoryError(w, errDirectoryCoupled)
		return
	}
	code, gen := h.dir.window(time.Now())
	if code == "" {
		directoryNotFound(w)
		return
	}
	body, in, ok := h.directoryPairBody(w, r, sender, code, path, func() { h.dir.fail(gen) })
	if !ok {
		return
	}
	unclear, ok := h.directoryCertVerdict(w, r, in)
	if !ok {
		return
	}
	if unclear {
		switch seen := h.dir.renew(gen, in.Abdruck, time.Now()); {
		case seen == dirSeenClosed:
			directoryNotFound(w)
			return
		case seen == dirSeenOther:
			componentLog("domainctl").Warn().Str("gemeldet", in.Abdruck).Msg("kopplung: anderes zertifikat als das angezeigte – fenster geschlossen")
			directoryFail(w, http.StatusConflict, "domainctl sieht ein anderes Zertifikat als das im PDH angezeigte. Das Koppeln wurde abgebrochen.", "abdruck")
			return
		case seen == dirSeenFirst || !in.Bestaetigt: // bestätigen lässt sich nur, was schon angezeigt wurde
			directoryProved(w, code, path, body, map[string]bool{"unklar": true})
			return
		}
	}
	key, err := newDirectoryKey()
	if err != nil {
		directoryError(w, err)
		return
	}
	// Fenster bis nach dem Schreiben festhalten: Abbrechen und eine zweite Anfrage kommen nicht dazwischen.
	h.dir.mu.Lock()
	defer h.dir.mu.Unlock()
	if c, g := h.dir.windowLocked(time.Now()); c == "" || g != gen {
		directoryNotFound(w)
		return
	}
	if err := h.directoryCouple(ctx, in.Geraet, key); err != nil {
		directoryError(w, err)
		return
	}
	h.dir.closeLocked()
	h.dir.alive.Store(false) // Anfragen von vor dem Koppeln zählen nicht
	h.dir.releaseUntil, h.dir.wantUntil = time.Time{}, time.Time{}
	componentLog("domainctl").Info().Str("geraet", in.Geraet).Bool("bestaetigt", unclear).Msg("gekoppelt")
	directoryProved(w, code, path, body, map[string]string{"schluessel": key})
}

// directoryCertAPI: POST /kopplung/zertifikat – ist es noch dasselbe PDH? Der Schlüssel geht dabei nicht hinaus.
func (h *Handler) directoryCertAPI(w http.ResponseWriter, r *http.Request) {
	const path = "/kopplung/zertifikat"
	sender, ok := h.directoryPairEnter(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	st, err := h.directoryCoupling(ctx, h.db)
	if err != nil {
		directoryError(w, err)
		return
	}
	secret := h.getUpdateSetting(ctx, keyDirectoryKey, "")
	if !st.Coupled() || secret == "" || !h.directoryOn(ctx) {
		directoryNotFound(w)
		return
	}
	body, in, ok := h.directoryPairBody(w, r, sender, secret, path, func() {})
	if !ok {
		return
	}
	h.dir.alive.Store(true)
	unclear, ok := h.directoryCertVerdict(w, r, in)
	if !ok {
		return
	}
	if unclear && !in.Bestaetigt {
		directoryProved(w, secret, path, body, map[string]bool{"unklar": true})
		return
	}
	directoryProved(w, secret, path, body, struct{}{})
}

// ---- PUT /geraete und POST /kopplung/loesen (mit dem normalen Schlüssel) ----

func (h *Handler) directoryDevicesAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Schluessel string      `json:"schluessel"`
		Geraete    []dirDevice `json:"geraete"`
	}
	if !directoryBody(w, r, &in) {
		return
	}
	list, err := directoryDevices(in.Schluessel, in.Geraete)
	if err == nil {
		err = h.directorySaveDevices(r.Context(), directoryBearer(r), in.Schluessel, list)
	}
	if err != nil {
		directoryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) directoryReleaseAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rest int `json:"rest"`
	}
	if !directoryBody(w, r, &in) {
		return
	}
	ctx := r.Context()
	st, err := h.directoryCoupling(ctx, h.db)
	if err == nil && !st.Coupled() {
		err = errDirectoryNotCoupled
	}
	if err != nil {
		directoryError(w, err)
		return
	}
	now := time.Now()
	h.dir.mu.Lock()
	defer h.dir.mu.Unlock()
	if !h.dir.releaseUntil.After(now) {
		h.dir.wantUntil = now.Add(time.Duration(min(max(in.Rest, 0), int(directoryPairFor/time.Second))) * time.Second)
		directoryJSON(w, http.StatusAccepted, map[string]bool{"geloest": false})
		return
	}
	if err := h.directoryUncouple(ctx, true, "Die Kopplung wurde von beiden Seiten gelöst."); err != nil {
		directoryError(w, err)
		return
	}
	h.dir.releaseUntil, h.dir.wantUntil = time.Time{}, time.Time{}
	componentLog("domainctl").Info().Msg("kopplung gemeinsam gelöst")
	directoryJSON(w, http.StatusOK, map[string]bool{"geloest": true})
}
