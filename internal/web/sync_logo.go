package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/imaging"
	"pdh/pkg/database"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"
)

// Logo je Abgleich-Profil (0.82.367, Migration 450): Das Logo des Fremdsystems steht als kleines
// Zeichen bei importierten Vorgängen (Listen, Stamm, Widgets) und bei Kommentaren und Maßnahmen, die
// der Abgleich übernommen hat. Es liegt verkleinert (PNG, höchstens 256 Pixel) am Profil in der
// Datenbank – kein zweiter Bildspeicher, kein Dateipfad, kein SVG (Skripte im Bild).
//
//   - Hochladen/Entfernen: POST /sync/{id}/logo-web und /logo-delete-web, Recht sync.edit am Profil
//     (gateRules wie die übrigen Einrichtungsschritte).
//   - Ausliefern: GET /sync/logo/{id}?v=<Prüfsumme> für jede angemeldete Person. Die Adresse steht nur in
//     Seiten, die einen importierten Vorgang zeigen; das Bild selbst ist unkritisch, es gibt keine Liste
//     der Profile. Über die Prüfsumme in der Adresse darf es lange zwischengespeichert werden.

const (
	syncLogoEdge      = 256         // längste Seite des gespeicherten Logos
	syncLogoMaxUpload = 2 << 20     // größte erlaubte Datei beim Hochladen
	syncLogoMaxSide   = 6000        // größte erlaubte Kante des hochgeladenen Bildes
	syncLogoMinSide   = 16          // kleinste erlaubte Kante
	syncLogoCacheTTL  = time.Minute // wie lange „hat ein Logo“ je Profil gemerkt wird
)

// OriginLogo: das Zeichen eines Abgleich-Profils für die Anzeige (Baustein „origin-logo“).
// Name ist der Alt-Text: der Profilname, wo die Person ihn sehen darf, sonst „Fremdsystem“.
type OriginLogo struct {
	ID, Sum, Name string
}

// URL: Adresse des Bildes; die Prüfsumme erneuert den Zwischenspeicher des Browsers bei Änderung.
func (l *OriginLogo) URL() string {
	return "/sync/logo/" + l.ID + "?v=" + url.QueryEscape(l.Sum)
}

type syncLogoMemo struct {
	sum string // "" = kein Logo
	at  time.Time
}

var (
	syncLogoMu    sync.Mutex
	syncLogoMemos = map[string]syncLogoMemo{}
)

// syncLogoForget vergisst den gemerkten Stand eines Profils (nach Hochladen/Entfernen).
func syncLogoForget(id string) {
	syncLogoMu.Lock()
	delete(syncLogoMemos, id)
	syncLogoMu.Unlock()
}

// syncLogoSum: Prüfsumme des Logos eines Profils ("" = keins). Je Profil höchstens einmal je Minute
// aus der Datenbank gelesen.
func (h *Handler) syncLogoSum(ctx context.Context, id string) string {
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		return ""
	}
	syncLogoMu.Lock()
	m, ok := syncLogoMemos[id]
	syncLogoMu.Unlock()
	if ok && time.Since(m.at) < syncLogoCacheTTL {
		return m.sum
	}
	var sum string
	if err := h.db.QueryRow(ctx, `SELECT CASE WHEN logo IS NULL THEN '' ELSE logo_sum END FROM sync_profiles WHERE id = $1::uuid`, id).Scan(&sum); err != nil {
		return ""
	}
	syncLogoMu.Lock()
	syncLogoMemos[id] = syncLogoMemo{sum: sum, at: time.Now()}
	syncLogoMu.Unlock()
	return sum
}

// originLogoFor: das Zeichen des Profils pid für die Anzeige, nil = kein Logo (Anzeige bleibt wie bisher).
func (h *Handler) originLogoFor(ctx context.Context, pid, name string) *OriginLogo {
	if pid == "" {
		return nil
	}
	sum := h.syncLogoSum(ctx, pid)
	if sum == "" {
		return nil
	}
	if name == "" {
		name = "Fremdsystem"
	}
	return &OriginLogo{ID: pid, Sum: sum, Name: name}
}

// syncLogoPrepare prüft ein hochgeladenes Bild und macht daraus das gespeicherte Logo: nur PNG, JPEG,
// WebP oder GIF (der Inhalt wird dekodiert, dem Dateinamen wird nicht geglaubt), nie SVG; Größe und
// Kantenlänge sind begrenzt. Ergebnis: PNG bis 256 Pixel und seine Prüfsumme. Die Texte sind für
// Anwender gedacht.
func syncLogoPrepare(data []byte) (png []byte, sum string, err error) {
	if len(data) == 0 {
		return nil, "", errors.New("Keine Datei ausgewählt.")
	}
	if len(data) > syncLogoMaxUpload {
		return nil, "", errors.New("Das Logo darf höchstens 2 MB groß sein.")
	}
	cfg, format, derr := image.DecodeConfig(bytes.NewReader(data))
	if derr != nil {
		return nil, "", errors.New("Bitte ein PNG-, JPG-, WebP- oder GIF-Bild hochladen (SVG wird aus Sicherheitsgründen nicht unterstützt).")
	}
	switch format {
	case "png", "jpeg", "webp", "gif":
	default:
		return nil, "", errors.New("Bitte ein PNG-, JPG-, WebP- oder GIF-Bild hochladen.")
	}
	if cfg.Width < syncLogoMinSide || cfg.Height < syncLogoMinSide || cfg.Width > syncLogoMaxSide || cfg.Height > syncLogoMaxSide {
		return nil, "", errors.New("Das Logo muss mindestens 16 Pixel und höchstens 6000 Pixel je Seite haben.")
	}
	out, _, _, terr := imaging.Thumb(data, syncLogoEdge)
	if terr != nil {
		return nil, "", errors.New("Das Bild konnte nicht gelesen werden.")
	}
	sh := sha256.Sum256(out)
	return out, hex.EncodeToString(sh[:6]), nil
}

// SyncLogoGet: GET /sync/logo/{id} – das Logo eines Profils. Ohne Anmeldung und ohne Logo: 404.
func (h *Handler) SyncLogoGet(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if getUser(r).ID == "" || h.db == nil || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var sum string
	if err := h.db.QueryRow(r.Context(), `SELECT logo, logo_sum FROM sync_profiles WHERE id = $1::uuid AND logo IS NOT NULL`, id).Scan(&data, &sum); err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "image/png")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hd.Set("ETag", `"`+sum+`"`)
	if r.URL.Query().Get("v") == sum {
		hd.Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		hd.Set("Cache-Control", "private, no-cache")
	}
	if r.Header.Get("If-None-Match") == `"`+sum+`"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(data)
}

// SyncLogoWeb: POST /sync/{id}/logo-web – Logo hochladen oder ersetzen.
func (h *Handler) SyncLogoWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	back := func(notice, errMsg string) {
		http.Redirect(w, r, syncBack(p.ID, "source", notice, errMsg), http.StatusSeeOther)
	}
	r.Body = http.MaxBytesReader(w, r.Body, syncLogoMaxUpload+(1<<20))
	file, _, err := r.FormFile("logo")
	if err != nil {
		back("", "Keine Datei empfangen (höchstens 2 MB).")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, syncLogoMaxUpload+1))
	if err != nil {
		back("", "Die Datei konnte nicht gelesen werden.")
		return
	}
	png, sum, err := syncLogoPrepare(data)
	if err != nil {
		back("", err.Error())
		return
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE sync_profiles SET logo = $2, logo_type = 'image/png', logo_sum = $3 WHERE id = $1::uuid`, p.ID, png, sum); err != nil {
		componentLog("abgleich").Error().Err(err).Str("profil", p.ID).Msg("logo speichern")
		back("", database.UserError(err).Error())
		return
	}
	syncLogoForget(p.ID)
	componentLog("abgleich").Info().Str("profil", p.ID).Str("user", getUser(r).ID).Msg("logo hinterlegt")
	back("Logo gespeichert.", "")
}

// SyncLogoDeleteWeb: POST /sync/{id}/logo-delete-web – Logo entfernen.
func (h *Handler) SyncLogoDeleteWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE sync_profiles SET logo = NULL, logo_type = '', logo_sum = '' WHERE id = $1::uuid`, p.ID); err != nil {
		componentLog("abgleich").Error().Err(err).Str("profil", p.ID).Msg("logo entfernen")
		http.Redirect(w, r, syncBack(p.ID, "source", "", database.UserError(err).Error()), http.StatusSeeOther)
		return
	}
	syncLogoForget(p.ID)
	http.Redirect(w, r, syncBack(p.ID, "source", "Logo entfernt.", ""), http.StatusSeeOther)
}
