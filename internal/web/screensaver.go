package web

// Bildschirmschoner Weg 1: die Wege unter /schoner (Aufgabe 7).
//
//	GET  /schoner                     Seite des Schoners (Rahmen; Inhalt kommt aus slides.json)
//	POST /schoner/start               {"gesperrt": bool} – meldet die Person ab und stellt den Ausweis aus
//	GET  /schoner/slides.json         freigegebene Folien des Profils (nur mit Ausweis)
//	GET  /schoner/slides/{id}/image   Bild einer freigegebenen Bildfolie (nur mit Ausweis)
//	POST /schoner/entsperren          {"art": "passwort"|"karte", …} – neue Anmeldung nur für die gesperrte Person (screensaver_unlock.go)
//
// Diese Wege laufen ohne Sitzungsprüfung (saverPublicPath in authMiddleware) und prüfen selbst: Daten gibt es
// nur mit einem gültigen Ausweis im Cookie pdh_saver (screensaver_pass.go), nie aus pdh_token, einem Kopf oder
// der Adresse. Der Ausweis enthält keine Rechte: gezeigt wird, was der Schoner-Benutzer des Profils sehen darf
// (saverViewer, slide_viewer.go), nur freigegebene Folien, Daten nur von innen. Kein Weg setzt ein Cookie außer
// start (löscht die Sitzung, setzt den Ausweis) und entsperren (neue Sitzung, Ausweis ohne Sperre).
// /schoner/geraet (Aufgabe 9) bleibt hinter der Sitzungsprüfung.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	permSaverAssign = "screensaver.assign" // Browser einem Schoner-Profil zuordnen (Aufgabe 9)

	// saverDeviceCookie: Geräte-Cookie "<Kennung>.<Geheimnis>" (gesetzt beim Zuordnen, Aufgabe 9). Es wählt nur das
	// Profil; in screensaver_devices steht saverDeviceHash(Geheimnis).
	saverDeviceCookie = "pdh_saver_device"

	saverDocTTL      = 60 * time.Second // Zwischenspeicher der Folien je Profil und Zone
	saverSeenEvery   = 10 * time.Minute // „zuletzt gesehen“ eines Geräts höchstens so oft schreiben
	saverStartMaxLen = 1 << 10          // Inhalt von POST /schoner/start
)

// saverPassMaxLife / saverLockMaxLife: höchste Laufzeit des Ausweises bzw. der Sperre – die Obergrenzen der
// Firmeneinstellung (screensaver_settings.go). Aussteller und Parser halten sie ein (screensaver_pass.go).
var (
	saverPassMaxLife = time.Duration(saverPassLimit.max) * time.Hour
	saverLockMaxLife = time.Duration(saverLockLimit.max) * time.Minute
)

// saverImagePathRe: Bildweg mit einer Kennung ohne Sonderzeichen (geprüft wird sie im Handler).
var saverImagePathRe = regexp.MustCompile(`^/schoner/slides/[0-9A-Za-z-]{1,64}/image$`)

// saverDeviceSecretRe: Geheimnis im Geräte-Cookie.
var saverDeviceSecretRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// saverPublicPath: Wege, die authMiddleware ohne Sitzung durchlässt (wie /login). Sie prüfen selbst.
func saverPublicPath(p string) bool {
	switch p {
	case "/schoner", "/schoner/slides.json", "/schoner/start", "/schoner/entsperren":
		return true
	}
	return saverImagePathRe.MatchString(p)
}

// saverDeviceHash: so steht das Geheimnis eines Geräts in screensaver_devices.secret_hash (SHA-256, hex klein).
func saverDeviceHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// saverProfileForDevice: Profil eines Geräts (Kennung aus dem Ausweis); unbekanntes oder kein Gerät → Vorgabe.
func (h *Handler) saverProfileForDevice(ctx context.Context, dev string) (saverProfile, string, error) {
	if h.db == nil {
		return saverProfile{}, "", errors.New("keine Datenbank")
	}
	if dev != "" && slideUUIDRe.MatchString(dev) {
		p, err := scanSaverProfile(h.db.QueryRow(ctx, saverProfileSelect+`
			WHERE p.id = (SELECT profile_id FROM screensaver_devices WHERE id = $1::uuid)`, dev))
		if err == nil {
			return p, dev, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return saverProfile{}, "", err
		}
	}
	p, err := h.defaultSaverProfile(ctx)
	return p, "", err
}

// saverProfileFor: Profil und Geräte-Kennung des Browsers aus dem Geräte-Cookie ("" = Vorgabe). Nur mit dem
// richtigen Geheimnis; sonst die Vorgabe. Ist auch die nicht lesbar, ein leeres Profil (keine Datenfolien).
// „Zuletzt gesehen“ wird höchstens alle 10 min geschrieben, nie am Spiegel.
func (h *Handler) saverProfileFor(r *http.Request) (saverProfile, string) {
	ctx := r.Context()
	dev := ""
	if c, err := r.Cookie(saverDeviceCookie); err == nil && h.db != nil {
		if id, secret, ok := strings.Cut(c.Value, "."); ok && slideUUIDRe.MatchString(id) && saverDeviceSecretRe.MatchString(secret) {
			err := h.db.QueryRow(ctx, `SELECT id::text FROM screensaver_devices WHERE id = $1::uuid AND secret_hash = $2`,
				id, saverDeviceHash(secret)).Scan(&dev)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				componentLog("schoner").Error().Err(err).Msg("gerät lesen")
			}
		}
	}
	p, dev, err := h.saverProfileForDevice(ctx, dev)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("profil lesen – keine datenfolien")
		return saverProfile{}, ""
	}
	if dev != "" && !h.Mirror().On {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, err := h.db.Exec(sctx, `UPDATE screensaver_devices SET last_seen_at = now()
			WHERE id = $1::uuid AND (last_seen_at IS NULL OR last_seen_at < now() - $2::interval)`,
			dev, strconv.Itoa(int(saverSeenEvery/time.Second))+" seconds"); err != nil {
			componentLog("schoner").Warn().Err(err).Msg("gerät: zuletzt gesehen nicht geschrieben")
		}
	}
	return p, dev
}

// ── Zwischenspeicher der Folien ──

// saverDocEntry: fertige Antwort von slides.json für ein Profil und eine Zone.
type saverDocEntry struct {
	body     []byte
	etag     string
	frameCSP string
	exp      time.Time
}

// saverDocStore: Zwischenspeicher je Server, Schlüssel Profil|Zone, 60 s. gen zählt jedes Leeren: ein Leser,
// der vor dem Leeren angefangen hat, legt sein (altes) Ergebnis nicht mehr ab.
type saverDocStore struct {
	mu  sync.Mutex
	m   map[string]saverDocEntry
	gen uint64
}

func (c *saverDocStore) get(key string) (saverDocEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Now().After(e.exp) {
		return saverDocEntry{}, false
	}
	return e, true
}

func (c *saverDocStore) begin() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

func (c *saverDocStore) putIf(gen uint64, key string, e saverDocEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	if c.m == nil {
		c.m = map[string]saverDocEntry{}
	}
	now := time.Now()
	for k, old := range c.m { // abgelaufene Einträge mit aufräumen (es gibt nur Profile × Zonen)
		if now.After(old.exp) {
			delete(c.m, k)
		}
	}
	c.m[key] = e
}

func (c *saverDocStore) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m = nil
	c.gen++
}

// saverSlidesChanged: Freigabe oder Inhalt einer Folie, eine Einstellung, ein Profil oder ein Gerät hat sich
// geändert (aus notifySlideTerminals bei jedem Anlegen, Ändern, Löschen, Verschieben und Freigeben und aus
// saverChanged) – der Zwischenspeicher der Folien wird geleert. Nur an diesem Server; der andere Server des
// Verbunds zeigt die Änderung nach höchstens 60 s.
func (h *Handler) saverSlidesChanged() { h.saverDocCache.clear() }

// saverDoc: slides.json für ein Profil und eine Zone, aus dem Zwischenspeicher oder neu gerechnet. Daten nur von
// innen (Zone „innen“ oder „server“); jede andere Zone gilt als außen.
func (h *Handler) saverDoc(ctx context.Context, p saverProfile, zone string) (saverDocEntry, error) {
	key := p.ID + "|" + zone
	if e, ok := h.saverDocCache.get(key); ok {
		return e, nil
	}
	gen := h.saverDocCache.begin()
	v, err := h.saverViewer(ctx, p, zone == "innen" || zone == "server")
	if err != nil {
		return saverDocEntry{}, err
	}
	doc, err := h.buildSlidesDoc(ctx, v)
	if err != nil {
		return saverDocEntry{}, err
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return saverDocEntry{}, err
	}
	sum := sha256.Sum256(body)
	e := saverDocEntry{body: body, etag: `"` + doc.Version + "-" + hex.EncodeToString(sum[:8]) + `"`,
		frameCSP: doc.FrameCSP, exp: time.Now().Add(saverDocTTL)}
	h.saverDocCache.putIf(gen, key, e)
	return e, nil
}

// ── Wege ──

// SaverPage: GET /schoner – der Rahmen des Schoners (eigener Kopf wie die Anmeldeseite, Aufgabe 11). Ohne gültigen
// Ausweis nur der Rahmen (Uhr und Logo); die Folien holt die Seite aus slides.json. Setzt nie ein Cookie.
func (h *Handler) SaverPage(w http.ResponseWriter, r *http.Request) {
	csp := "frame-src 'self'"
	if pass, ok := h.saverPassFrom(r); ok && h.currentSaverSettings(r.Context()).On {
		if p, _, err := h.saverProfileForDevice(r.Context(), pass.Device); err == nil {
			if e, err := h.saverDoc(r.Context(), p, h.requestOrigin(r).Zone()); err == nil && e.frameCSP != "" {
				csp = e.frameCSP
			}
		}
	}
	hd := w.Header()
	hd.Set("Content-Security-Policy", "frame-ancestors 'self'; "+csp)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, `<!doctype html><html lang="de"><head><meta charset="utf-8"><title>Bildschirmschoner</title></head><body><p>Bildschirmschoner</p></body></html>`)
}

// saverStartBody: Inhalt von POST /schoner/start.
type saverStartBody struct {
	Gesperrt bool `json:"gesperrt"`
}

// saverJSONRequest: Content-Type genau application/json (Parameter wie charset erlaubt). Ein Formular einer
// fremden Seite kann diesen Typ nicht ohne CORS-Vorabfrage schicken.
func saverJSONRequest(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

// SaverStart: POST /schoner/start {"gesperrt": bool} – wirkt wie „Abmelden“ auf sich selbst (kein Recht nötig):
// das Token der Anfrage wird zurückgezogen, die Sitzungs-Cookies gelöscht und ein Schoner-Ausweis ausgestellt.
// Bei „gesperrt“ nennt er die Person, den Fingerabdruck ihres Tokens und die Sperrfrist.
// Ablehnungen ändern keine Cookies: 415 ohne JSON, 409 ausgeschaltet, 401 ohne gültige Sitzung (ein zweites
// Fenster nach dem ersten – der vorhandene Sperr-Ausweis bleibt), 403 Systembenutzer, Kurz- und Gerätesitzung.
func (h *Handler) SaverStart(w http.ResponseWriter, r *http.Request) {
	if !saverJSONRequest(r) {
		saverFail(w, http.StatusUnsupportedMediaType, "Erwartet wird JSON.")
		return
	}
	ctx := r.Context()
	s := h.currentSaverSettings(ctx)
	if !s.On {
		saverFail(w, http.StatusConflict, "Der Bildschirmschoner ist ausgeschaltet.")
		return
	}
	u := h.sessionUser(r)
	if u == nil {
		saverFail(w, http.StatusUnauthorized, "Nicht angemeldet.")
		return
	}
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		saverFail(w, http.StatusUnauthorized, "Nicht angemeldet.")
		return
	}
	tok := h.parseSessionToken(c.Value)
	// Kurzsitzung: am Rückkehr-Cookie (Terminal) und am Claim override des Tokens – das Cookie allein kann der
	// Browser weglassen.
	_, overrideErr := r.Cookie("pdh_return_token")
	if u.IsSystemUser || overrideErr == nil || tok.override || isBoardVisit(r) || tok.device != "" || tok.tsess != "" {
		saverFail(w, http.StatusForbidden, "Für diese Anmeldung gibt es keinen Bildschirmschoner.")
		return
	}
	var body saverStartBody
	dec := json.NewDecoder(io.LimitReader(r.Body, saverStartMaxLen))
	if err := dec.Decode(&body); err != nil {
		saverFail(w, http.StatusBadRequest, "Die Anfrage konnte nicht gelesen werden.")
		return
	}
	_, dev := h.saverProfileFor(r)
	now := time.Now()
	pass := saverPass{Device: dev, Exp: now.Add(min(time.Duration(min(max(s.PassHours, saverPassLimit.min), saverPassLimit.max))*time.Hour, saverPassMaxLife))}
	if body.Gesperrt {
		lock := time.Duration(min(max(s.LockMin, saverLockLimit.min), saverLockLimit.max)) * time.Minute
		pass.LockUser, pass.LockFP, pass.LockUntil = u.ID, tokenFingerprint(c.Value), now.Add(min(lock, saverLockMaxLife))
	}
	raw, err := h.issueSaverPass(pass)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("ausweis ausstellen")
		saverFail(w, http.StatusInternalServerError, "Der Bildschirmschoner konnte nicht gestartet werden.")
		return
	}
	// erst jetzt abmelden: scheitert das Ausstellen, bleibt die Sitzung
	h.revokeRequestSession(r)
	clearSessionCookies(w)
	setSaverPassCookie(w, r, raw, pass.Exp)
	reason := "abgemeldet"
	if body.Gesperrt {
		reason = "gesperrt"
	}
	authLog(r, true, "schoner-start", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), reason)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "gesperrt": body.Gesperrt})
}

// SaverSlidesJSON: GET /schoner/slides.json – freigegebene Folien des Profils aus dem Ausweis; ohne gültigen
// Ausweis 401, ausgeschaltet 409. Version im ETag (304 bei gleichem Inhalt), nie zwischengespeichert, nie ein Cookie.
func (h *Handler) SaverSlidesJSON(w http.ResponseWriter, r *http.Request) {
	pass, ok := h.saverPassFrom(r)
	if !ok {
		saverFail(w, http.StatusUnauthorized, "Kein gültiger Ausweis des Bildschirmschoners.")
		return
	}
	ctx := r.Context()
	if !h.currentSaverSettings(ctx).On {
		saverFail(w, http.StatusConflict, "Der Bildschirmschoner ist ausgeschaltet.")
		return
	}
	p, _, err := h.saverProfileForDevice(ctx, pass.Device)
	var e saverDocEntry
	if err == nil {
		e, err = h.saverDoc(ctx, p, h.requestOrigin(r).Zone())
	}
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("slides.json")
		saverFail(w, http.StatusInternalServerError, "Die Folien konnten nicht geladen werden.")
		return
	}
	hd := w.Header()
	hd.Set("ETag", e.etag)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("If-None-Match") == e.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Type", "application/json; charset=utf-8")
	hd.Set("Content-Length", strconv.Itoa(len(e.body)))
	_, _ = w.Write(e.body)
}

// SaverSlideImage: GET /schoner/slides/{id}/image – nur Bilder aktiver, freigegebener Bildfolien, nur mit Ausweis
// (sonst 401), sonst 404. Die Freigabe wird bei jedem Abruf in derselben Abfrage geprüft (kein Zwischenspeicher am
// Server, im Browser nur mit erneuter Nachfrage). Nie ein Cookie, kein Durchgriff auf /uploads.
func (h *Handler) SaverSlideImage(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.saverPassFrom(r); !ok {
		saverFail(w, http.StatusUnauthorized, "Kein gültiger Ausweis des Bildschirmschoners.")
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !h.currentSaverSettings(ctx).On || h.db == nil || !slideUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var typ string
	err := h.db.QueryRow(ctx, `SELECT image, image_type FROM terminal_slides
		WHERE id = $1::uuid AND kind = $2 AND active AND screensaver_release AND image IS NOT NULL AND image_type <> ''`,
		id, slideKindImage).Scan(&data, &typ)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("folienbild lesen")
		saverFail(w, http.StatusInternalServerError, "Das Bild konnte nicht gelesen werden.")
		return
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	hd := w.Header()
	hd.Set("ETag", etag)
	hd.Set("Cache-Control", "private, no-cache")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Type", typ)
	hd.Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// saverNotYet: Platzhalter für Wege, die eine spätere Aufgabe baut (Gerät: Aufgabe 9).
func (h *Handler) saverNotYet(w http.ResponseWriter, r *http.Request) {
	saverFail(w, http.StatusNotImplemented, "Noch nicht verfügbar.")
}
