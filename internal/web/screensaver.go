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
// /schoner/geraet (Gerät zuordnen, screensaver_device.go) bleibt hinter der Sitzungsprüfung.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/schoner"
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
// Dazu das Bild einer frei gestalteten Folie (/asset/<Kennung>, Paket 1 des Designers).
var saverImagePathRe = regexp.MustCompile(`^/schoner/slides/[0-9A-Za-z-]{1,64}/(?:image|asset/[0-9A-Za-z-]{1,64})$`)

// saverPCDownloadPathRe: Download mit Einmal-Code für den PowerShell-Befehl (screensaver_pc_program.go).
var saverPCDownloadPathRe = regexp.MustCompile(`^/schoner/pc/datei/[A-Za-z0-9-]{1,64}$`)

// saverIDDownloadPathRe: derselbe Download unter dem Pipinet-Pfad (ohne Netzort-Bedingung).
var saverIDDownloadPathRe = regexp.MustCompile(`^/screensaver/v1/datei/[A-Za-z0-9-]{1,64}$`)

// saverDeviceSecretRe: Geheimnis im Geräte-Cookie.
var saverDeviceSecretRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// saverPublicPath: Wege, die authMiddleware ohne Sitzung durchlässt (wie /login). Sie prüfen selbst.
func saverPublicPath(p string) bool {
	switch p {
	case "/schoner", "/schoner/slides.json", "/schoner/start", "/schoner/entsperren",
		schoner.PathIDPair, schoner.PathIDUpgrade, schoner.PathIDLogin, schoner.PathIDLogout, schoner.PathIDRenew, // Pipinet
		schoner.PathPair, schoner.PathLogin, schoner.PathLogout, schoner.PathProgram: // Windows-Programm (screensaver_pc_api.go)
		return true
	}
	return saverImagePathRe.MatchString(p) || saverPCDownloadPathRe.MatchString(p) || saverIDDownloadPathRe.MatchString(p)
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

// saverPageData: Inhalt der Schoner-Seite (web/templates/screensaver.gohtml, eigener Kopf wie die Anmeldeseite).
// Nur was die Seite wissen muss – nie der Ausweis selbst, keine Kennung der Person, keine Rechte.
type saverPageData struct {
	Style    string   // Design-Stil der Firma (fiori/fluent)
	Theme    string   // "dark"/"light"; "" = wie im Browser eingestellt bzw. wie das Gerät
	Locked   bool     // eine Person ist gesperrt: Aufwecken zeigt den Sperrdialog
	LockName string   // Name der gesperrten Person (nur Anzeige, in der Vorlage maskiert)
	LockLeft int64    // Restdauer der Sperrfrist in Sekunden, vom Server gerechnet (die Seite zählt monoton weiter)
	Pass     bool     // gültiger Ausweis und Schoner eingeschaltet: Folienschau aus slides.json
	Layer    bool     // Ebene über einem PDH-Fenster (/schoner?ebene=1): Ergebnis per postMessage an die Elternseite
	Wake     bool     // Bildschirm wach halten (Firmeneinstellung, nur mit Folienschau)
	PC       bool     // im Windows-Programm (/schoner?pc=1): Beenden und Wachhalten macht Windows, kein Aufwecken
	Lang     string   // Sprache der Seite
	Card     bool     // Entsperren mit Karte ist an dieser Stelle erlaubt (cardPlaceOK)
	Brand    Branding // Farbschema, Logo, Name
	FrameCSP string   // frame-src-Regel des Kopfs; der Player vergleicht sie mit frame_csp aus slides.json
}

// saverPageTemplate: Vorlage der Schoner-Seite – Kopie der gemeinsamen Vorlagen (nie h.tmpl selbst ausführen).
func (h *Handler) saverPageTemplate(lang string) (*template.Template, error) {
	var t *template.Template
	if h.tmpl != nil {
		c, err := h.tmpl.Clone()
		if err != nil {
			return nil, err
		}
		t = bindLang(c, lang)
	} else {
		t = bindLang(template.New("screensaver.gohtml").Funcs(TemplateFuncs()), lang)
	}
	for _, p := range []string{"web/templates/screensaver.gohtml", "../../web/templates/screensaver.gohtml"} {
		if _, err := os.Stat(p); err == nil {
			return t.ParseFiles(p)
		}
	}
	return nil, errors.New("vorlage screensaver.gohtml nicht gefunden")
}

// saverLockName: Name im Sperrdialog – nur Vor- und Nachname, nie der Benutzername (der ist ein halbes
// Anmeldedatum). Ohne Namen steht dort nur „Gesperrt“.
func saverLockName(first, last string) string {
	return strings.TrimSpace(strings.TrimSpace(first) + " " + strings.TrimSpace(last))
}

// SaverPage: GET /schoner – die Seite des Schoners (Aufgabe 11): Folienschau aus slides.json, Uhr und Logo ohne
// Ausweis bzw. ohne Folien, Sperrdialog für die gesperrte Person. Die Seite liest weder Ausweis noch Cookies; was sie
// wissen muss, steht in pdh-boot. Setzt nie ein Cookie; einbetten nur von der eigenen Herkunft (frame-ancestors).
func (h *Handler) SaverPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	lang := h.requestLang(r)
	br := h.branding()
	d := saverPageData{Style: br.StyleID(), Lang: lang, Brand: br, Layer: r.URL.Query().Get("ebene") == "1", FrameCSP: "frame-src 'self'"}
	pass, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		// Datenbankfehler (L3): Ob und wie lange gesperrt ist, steht dort – im Zweifel gesperrt lassen (ohne Namen).
		componentLog("schoner").Error().Err(perr).Msg("seite: ausweis nicht prüfbar")
		d.Locked = true
		d.LockLeft = max(int64(min(time.Until(pass.Exp), saverLockMaxLife)/time.Second), 1)
		d.Card, _ = h.cardPlaceOK(r)
	}
	d.PC = r.URL.Query().Get("pc") == "1" // Windows-Programm: kein Aufwecken, kein Wachhalten (das macht Windows)
	if ok && strings.HasPrefix(pass.Device, saverPCDevicePrefix) {
		// Ausweis eines PCs: gilt nur, solange der PC gekoppelt ist (Sperre wirkt nach höchstens 30 s)
		if _, active, err := h.saverPassProfile(ctx, pass); err != nil || !active {
			ok = false
		}
	}
	if ok {
		if s := h.currentSaverSettings(ctx); h.saverBrowserOn(ctx, pass) {
			d.Pass, d.Wake = true, s.Wake && !d.PC
			if p, active, err := h.saverPassProfile(ctx, pass); err == nil && active {
				if e, err := h.saverDoc(ctx, p, h.saverPassZone(r, pass)); err == nil && e.frameCSP != "" {
					d.FrameCSP = e.frameCSP
				}
			}
		}
		// Die Sperre gilt auch bei ausgeschaltetem Schoner: Entsperren lehnt der Server dann nicht ab, und die
		// Eingaben der Person sollen nicht verloren gehen. Unbekannte, inaktive Person: wie abgemeldet.
		if now := time.Now(); pass.Locked(now) {
			// Restdauer statt Zeitpunkt: Eine falsch gehende Uhr des Geräts darf die Frist nicht verkürzen (K1).
			left := max(int64(pass.LockUntil.Sub(now)/time.Second), 1)
			u, err := h.userByID(ctx, pass.LockUser)
			switch {
			case err != nil && !isNoRows(err):
				componentLog("schoner").Error().Err(err).Msg("seite: gesperrte person laden")
				d.Locked, d.LockLeft = true, left // im Zweifel gesperrt lassen (ohne Namen)
			case err == nil && u != nil && u.Active && !u.IsSystemUser:
				d.Locked, d.LockLeft = true, left
				d.LockName = saverLockName(u.FirstName, u.LastName)
			}
			if d.Locked {
				d.Card, _ = h.cardPlaceOK(r)
			}
		}
	}
	hd := w.Header()
	hd.Set("Content-Security-Policy", "frame-ancestors 'self'; "+d.FrameCSP)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	t, err := h.saverPageTemplate(lang)
	if err == nil {
		err = t.ExecuteTemplate(&buf, "screensaver", d)
	}
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("seite des schoners")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<!doctype html><html lang="de"><head><meta charset="utf-8"><title>PDH</title></head><body><p>PDH</p></body></html>`)
		return
	}
	_, _ = w.Write(buf.Bytes())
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
// msgSaverStartFail: Rückzug der Sitzung nicht gespeichert (503) – pdh-saver.js versucht es erneut. Die Anfrage läuft
// still (pdhQuiet), der Satz erscheint nie in der Oberfläche.
const msgSaverStartFail = "Der Bildschirmschoner konnte nicht gestartet werden."

// saverStartState: Stand des Ausweises einer Sitzung in session_revocations (Fingerabdruck des Tokens).
type saverStartState struct {
	user   string
	device string
	iat    time.Time
	exp    time.Time
	lock   time.Time // zero = keine Sperre
	first  bool      // nur saverStartStore: diese Anfrage hat den Rückzug angelegt (xmax = 0)
	done   bool      // schon entsperrt (saver_unlocked_at): kein Start stuft die Sperre wieder hoch (L2)
}

// saverStartStore schreibt den Rückzug des Tokens und den Stand des Ausweises in einer Anweisung (gemeinsam für beide
// Server). Der Ausweis einer Sitzung ist immer derselbe: Gerät, Ausstellung und Ablauf stammen vom ersten Start, die
// Sperre wird nur hochgestuft (später, nie früher) – gleich, in welcher Reihenfolge Starts ankommen. first meldet in
// derselben Anweisung, ob diese Anfrage die Zeile angelegt hat: Nur sie löscht die Sitzungs-Cookies (L1) – zwei
// gleichzeitig angenommene Starts können sonst beide eine inzwischen neue Anmeldung im Browser löschen.
// Ist die Sitzung schon entsperrt (saver_unlocked_at), bleibt die Sperre aufgehoben – auch für einen Start, der vor
// dem Entsperren angenommen wurde und erst danach schreibt (L2). prevFP: Fingerabdruck aus dem vorhandenen Ausweis des
// Browsers; eine geltende Sperre derselben Person in dieser Zeile wird übernommen – gelesen aus der Datenbank (nie aus
// dem Cookie), unter Lesesperre, nicht aus einer schon entsperrten Zeile.
func (h *Handler) saverStartStore(ctx context.Context, fp, uid string, tokExp time.Time, dev string, now, passExp, lock time.Time, prevFP string) (saverStartState, error) {
	var lockArg any
	if !lock.IsZero() {
		lockArg = lock
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var st saverStartState
	var user *string
	var lk *time.Time
	err := h.db.QueryRow(ctx, `WITH prev AS (
			SELECT saver_lock_until AS lk FROM session_revocations
			WHERE $8::text <> '' AND token_hash = $8::text AND token_hash <> $1
			  AND user_id = NULLIF($2, '')::uuid AND saver_unlocked_at IS NULL AND saver_lock_until > now()
			FOR SHARE
		)
		INSERT INTO session_revocations
			(token_hash, user_id, expires_at, saver_device, saver_issued_at, saver_exp, saver_lock_until)
		SELECT $1, NULLIF($2, '')::uuid, GREATEST($3::timestamptz, $6::timestamptz), $4, $5, $6,
			CASE WHEN x.v IS NULL THEN NULL ELSE LEAST(x.v, $6::timestamptz) END
		FROM (SELECT GREATEST($7::timestamptz, (SELECT max(lk) FROM prev)) AS v) x
		ON CONFLICT (token_hash) DO UPDATE SET
			user_id = COALESCE(session_revocations.user_id, EXCLUDED.user_id),
			saver_device = CASE WHEN session_revocations.saver_issued_at IS NULL THEN EXCLUDED.saver_device ELSE session_revocations.saver_device END,
			saver_exp = CASE WHEN session_revocations.saver_issued_at IS NULL THEN EXCLUDED.saver_exp ELSE session_revocations.saver_exp END,
			saver_lock_until = CASE WHEN session_revocations.saver_unlocked_at IS NOT NULL THEN session_revocations.saver_lock_until
				ELSE GREATEST(session_revocations.saver_lock_until, EXCLUDED.saver_lock_until) END,
			expires_at = GREATEST(session_revocations.expires_at, EXCLUDED.expires_at),
			saver_issued_at = COALESCE(session_revocations.saver_issued_at, EXCLUDED.saver_issued_at)
		RETURNING user_id::text, saver_device, saver_issued_at, saver_exp, saver_lock_until, (xmax = 0), saver_unlocked_at IS NOT NULL`,
		fp, uid, tokExp, dev, now, passExp, lockArg, prevFP).Scan(&user, &st.device, &st.iat, &st.exp, &lk, &st.first, &st.done)
	if err != nil {
		return saverStartState{}, err
	}
	if user != nil {
		st.user = *user
	}
	if lk != nil {
		st.lock = *lk
	}
	_, _ = h.db.Exec(ctx, `DELETE FROM session_revocations WHERE expires_at < now()`)
	return st, nil
}

// saverStartRepeat: Start mit einem Token, das ein früherer Start dieser Sitzung schon zurückgezogen hat. Prüfen und
// (bei lock) Hochstufen in einer Anweisung unter der Zeilensperre: Eine schon entsperrte Sitzung (saver_unlocked_at)
// findet keine Zeile – auch wenn das Entsperren erst während dieser Anfrage festgeschrieben wird (L2).
// false = kein Start dieser Sitzung oder schon entsperrt.
func (h *Handler) saverStartRepeat(ctx context.Context, fp string, lock time.Time) (saverStartState, bool, error) {
	var lockArg any
	if !lock.IsZero() {
		lockArg = lock
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var st saverStartState
	var user *string
	var lk *time.Time
	err := h.db.QueryRow(ctx, `UPDATE session_revocations SET saver_lock_until = CASE
			WHEN $2::timestamptz IS NULL OR user_id IS NULL THEN saver_lock_until
			ELSE GREATEST(saver_lock_until, LEAST($2::timestamptz, saver_exp)) END
		WHERE token_hash = $1 AND saver_issued_at IS NOT NULL AND saver_exp > now() AND saver_unlocked_at IS NULL
		RETURNING user_id::text, saver_device, saver_issued_at, saver_exp, saver_lock_until`,
		fp, lockArg).Scan(&user, &st.device, &st.iat, &st.exp, &lk)
	if errors.Is(err, pgx.ErrNoRows) {
		return saverStartState{}, false, nil
	}
	if err != nil {
		return saverStartState{}, false, err
	}
	if user != nil {
		st.user = *user
	}
	if lk != nil {
		st.lock = *lk
	}
	return st, true, nil
}

// saverStartLoad liest den Stand eines früheren Starts dieser Sitzung (false = es gab keinen). Ein Datenbankfehler
// ist nicht „keiner“ (L3): Er kommt als Fehler zurück, die Aufrufer lassen im Zweifel gesperrt.
func (h *Handler) saverStartLoad(ctx context.Context, fp string) (saverStartState, bool, error) {
	var st saverStartState
	var user *string
	var iat, exp, lk *time.Time
	err := h.db.QueryRow(ctx, `SELECT user_id::text, saver_device, saver_issued_at, saver_exp, saver_lock_until
		FROM session_revocations WHERE token_hash = $1 AND saver_issued_at IS NOT NULL AND saver_exp > now()`, fp).Scan(&user, &st.device, &iat, &exp, &lk)
	if errors.Is(err, pgx.ErrNoRows) {
		return saverStartState{}, false, nil
	}
	if err != nil {
		return saverStartState{}, false, err
	}
	if iat == nil || exp == nil {
		return saverStartState{}, false, nil
	}
	st.iat, st.exp = *iat, *exp
	if user != nil {
		st.user = *user
	}
	if lk != nil {
		st.lock = *lk
	}
	return st, true, nil
}

// saverStartAnswer setzt den Ausweis der Sitzung (immer derselbe Wert) und antwortet. Nie ein Sitzungs-Cookie.
func (h *Handler) saverStartAnswer(w http.ResponseWriter, r *http.Request, fp string, st saverStartState) bool {
	raw, err := h.issueSaverSessionPass(fp, st.device, st.iat, st.exp)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("ausweis ausstellen")
		saverFail(w, http.StatusInternalServerError, "Der Bildschirmschoner konnte nicht gestartet werden.")
		return false
	}
	setSaverPassCookie(w, r, raw, st.exp)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "gesperrt": !st.lock.IsZero() && time.Now().Before(st.lock)})
	return true
}

func (h *Handler) SaverStart(w http.ResponseWriter, r *http.Request) {
	if !saverJSONRequest(r) {
		saverFail(w, http.StatusUnsupportedMediaType, "Erwartet wird JSON.")
		return
	}
	ctx := r.Context()
	s := h.currentSaverSettings(ctx)
	on := false
	if su := h.sessionUser(r); su != nil {
		on = saverChoiceOn(s.On, h.ownAreaPrefs(ctx, su.ID).Saver)
	} else { // Sitzung schon zurückgezogen (zweites Fenster): der erste Start war erlaubt
		on = h.saverUsable(ctx)
	}
	if !on {
		saverFail(w, http.StatusConflict, "Der Bildschirmschoner ist ausgeschaltet.")
		return
	}
	// Solange der Schoner läuft, darf das gemerkte Gerät niemanden von selbst anmelden – sonst wäre die Sperre
	// umgangen. Vor der Sitzungsprüfung: Die Seite sperrt auch dann, wenn die Sitzung schon abgelaufen ist.
	if err := h.pauseDevice(r, true); err != nil {
		componentLog("schoner").Error().Err(err).Msg("start: gemerktes gerät nicht angehalten")
		saverFail(w, http.StatusServiceUnavailable, msgSaverStartFail)
		return
	}
	dbPath := h.db != nil && !h.Mirror().On
	u := h.sessionUser(r)
	if u == nil {
		// Ein Start, dessen Token ein früherer Start dieser Sitzung schon zurückgezogen hat (zweites Fenster, späte
		// Wiederholung), bekommt denselben Ausweis – bei Bedarf mit Sperre – und nie ein Sitzungs-Cookie: eine
		// inzwischen neu angemeldete Sitzung bleibt unberührt.
		// Eine schon entsperrte Sitzung bekommt 401 ohne jedes Cookie (L2).
		if ck, err := r.Cookie("pdh_token"); dbPath && err == nil && ck.Value != "" {
			if tok := h.parseSessionToken(ck.Value); tok.problem == "" {
				fp := tokenFingerprint(ck.Value)
				var body saverStartBody
				if json.NewDecoder(io.LimitReader(r.Body, saverStartMaxLen)).Decode(&body) != nil {
					if _, ok, _ := h.saverStartLoad(ctx, fp); ok {
						saverFail(w, http.StatusBadRequest, "Die Anfrage konnte nicht gelesen werden.")
						return
					}
					saverFail(w, http.StatusUnauthorized, "Nicht angemeldet.")
					return
				}
				var lockAt time.Time
				if body.Gesperrt {
					lock := time.Duration(min(max(s.LockMin, saverLockLimit.min), saverLockLimit.max)) * time.Minute
					lockAt = time.Now().Add(min(lock, saverLockMaxLife))
				}
				st, ok, err := h.saverStartRepeat(ctx, fp, lockAt)
				if err != nil {
					componentLog("schoner").Error().Err(err).Msg("start: sperre nicht gespeichert")
					saverFail(w, http.StatusServiceUnavailable, msgSaverStartFail)
					return
				}
				if ok {
					h.saverStartAnswer(w, r, fp, st)
					return
				}
			}
		}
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
	passLife := min(time.Duration(min(max(s.PassHours, saverPassLimit.min), saverPassLimit.max))*time.Hour, saverPassMaxLife)
	lock := time.Duration(min(max(s.LockMin, saverLockLimit.min), saverLockLimit.max)) * time.Minute
	if dbPath {
		// Rückzug und Stand des Ausweises in einer Anweisung: scheitert sie, bleibt die Sitzung (503, nichts gesetzt).
		fp := tokenFingerprint(c.Value)
		tokExp := now.Add(24 * time.Hour)
		if tok.exp > 0 {
			tokExp = time.Unix(tok.exp, 0)
		}
		passExp := now.Add(passLife).Truncate(time.Second)
		var lockAt time.Time
		if body.Gesperrt {
			lockAt = minTime(now.Add(min(lock, saverLockMaxLife)), passExp)
		}
		// Ein gültiger Sperr-Ausweis derselben Person (anderes Fenster, andere Sitzung) bleibt gesperrt: nie durch einen
		// ohne Sperre ersetzen – die nicht gespeicherten Eingaben dort gingen sonst verloren. Die Sperre liest
		// saverStartStore aus der Datenbank (Zeile des vorhandenen Ausweises), nie aus dem Cookie.
		var prevFP string
		if c, err := r.Cookie(saverPassCookie); err == nil {
			if old, ok := h.parseSaverPass(c.Value); ok {
				prevFP = old.SessionFP
				if prevFP == "" {
					prevFP = old.LockFP
				}
			}
		}
		st, err := h.saverStartStore(ctx, fp, u.ID, tokExp, dev, now.Truncate(time.Second), passExp, lockAt, prevFP)
		if err != nil {
			componentLog("schoner").Error().Err(err).Msg("start: rückzug der sitzung nicht gespeichert")
			saverFail(w, http.StatusServiceUnavailable, msgSaverStartFail)
			return
		}
		h.sessRev.set(fp, true, tokExp, now)
		if st.done {
			// vor dem Entsperren angenommen, erst danach geschrieben: wie eine Wiederholung nach dem Entsperren (L2)
			saverFail(w, http.StatusUnauthorized, "Nicht angemeldet.")
			return
		}
		if !st.first {
			// Ein zweiter, gleichzeitig angenommener Start derselben Sitzung: wie eine Wiederholung – derselbe Ausweis,
			// kein Sitzungs-Cookie (der erste hat es gelöscht; eine inzwischen neue Anmeldung bleibt).
			h.saverStartAnswer(w, r, fp, st)
			return
		}
		clearSessionCookies(w)
		if !h.saverStartAnswer(w, r, fp, st) {
			return
		}
		reason := "abgemeldet"
		if !st.lock.IsZero() && now.Before(st.lock) {
			reason = "gesperrt"
		}
		authLog(r, true, "schoner-start", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), reason)
		return
	}
	// Spiegel (nur lesen) und ohne Datenbank: Rückzug nur im Speicher, Ausweis mit eigener Kennung.
	old, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		// die Sperre eines vorhandenen Ausweises ist nicht lesbar: nicht still verlieren (L3)
		componentLog("schoner").Error().Err(perr).Msg("start: vorhandener ausweis nicht prüfbar")
		saverFail(w, http.StatusServiceUnavailable, msgSaverStartFail)
		return
	}
	if ok && old.Locked(now) && old.LockUser == u.ID {
		if err := h.revokeRequestSessionStored(r); err != nil {
			componentLog("schoner").Error().Err(err).Msg("start: rückzug der sitzung nicht gespeichert")
			saverFail(w, http.StatusServiceUnavailable, msgSaverStartFail)
			return
		}
		clearSessionCookies(w)
		authLog(r, true, "schoner-start", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "gesperrt")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "gesperrt": true})
		return
	}
	pass := saverPass{Device: dev, Exp: now.Add(passLife)}
	if body.Gesperrt {
		pass.LockUser, pass.LockFP, pass.LockUntil = u.ID, tokenFingerprint(c.Value), now.Add(min(lock, saverLockMaxLife))
	}
	raw, err := h.issueSaverPass(pass)
	if err != nil {
		componentLog("schoner").Error().Err(err).Msg("ausweis ausstellen")
		saverFail(w, http.StatusInternalServerError, "Der Bildschirmschoner konnte nicht gestartet werden.")
		return
	}
	if err := h.revokeRequestSessionStored(r); err != nil {
		componentLog("schoner").Error().Err(err).Msg("start: rückzug der sitzung nicht gespeichert")
		saverFail(w, http.StatusServiceUnavailable, msgSaverStartFail)
		return
	}
	clearSessionCookies(w)
	setSaverPassCookie(w, r, raw, pass.Exp)
	reason := "abgemeldet"
	if body.Gesperrt {
		reason = "gesperrt"
	}
	authLog(r, true, "schoner-start", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), reason)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "gesperrt": body.Gesperrt})
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// SaverSlidesJSON: GET /schoner/slides.json – freigegebene Folien des Profils aus dem Ausweis; ohne gültigen
// Ausweis 401, ausgeschaltet 409. Version im ETag (304 bei gleichem Inhalt), nie zwischengespeichert, nie ein Cookie.
func (h *Handler) SaverSlidesJSON(w http.ResponseWriter, r *http.Request) {
	pass, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		componentLog("schoner").Error().Err(perr).Msg("folien: ausweis nicht prüfbar")
		saverFail(w, http.StatusServiceUnavailable, "Die Folien sind gerade nicht erreichbar.")
		return
	}
	if !ok {
		saverFail(w, http.StatusUnauthorized, "Kein gültiger Ausweis des Bildschirmschoners.")
		return
	}
	ctx := r.Context()
	if !h.saverBrowserOn(ctx, pass) {
		saverFail(w, http.StatusConflict, "Der Bildschirmschoner ist ausgeschaltet.")
		return
	}
	p, active, err := h.saverPassProfile(ctx, pass)
	if err == nil && !active { // PC gesperrt oder entfernt
		saverFail(w, http.StatusUnauthorized, "Kein gültiger Ausweis des Bildschirmschoners.")
		return
	}
	var e saverDocEntry
	if err == nil {
		e, err = h.saverDoc(ctx, p, h.saverPassZone(r, pass))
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
	pass, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		componentLog("schoner").Error().Err(perr).Msg("folienbild: ausweis nicht prüfbar")
		saverFail(w, http.StatusServiceUnavailable, "Die Folien sind gerade nicht erreichbar.")
		return
	}
	ctx := r.Context()
	if ok && strings.HasPrefix(pass.Device, saverPCDevicePrefix) {
		_, active, err := h.saverPassProfile(ctx, pass)
		if err != nil {
			saverFail(w, http.StatusServiceUnavailable, "Die Folien sind gerade nicht erreichbar.")
			return
		}
		ok = active
	}
	if !ok {
		saverFail(w, http.StatusUnauthorized, "Kein gültiger Ausweis des Bildschirmschoners.")
		return
	}
	id := chi.URLParam(r, "id")
	if !h.saverBrowserOn(ctx, pass) || h.db == nil || !slideUUIDRe.MatchString(id) {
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

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
