package web

// Startbild: Nach der Anmeldung blendet die App (Handy, Tablet, Web-App) ein Bild ein, hält es und blendet daraus den
// Startbildschirm auf. Bild, Zeiten und Transparenz stehen unter Server-Einstellungen → Erscheinungsbild. Die App bekommt
// sie mit dem Erscheinungsbild (app_public_api.go), die Web-App schon mit ihrer ersten Seite (app_web_package.go).

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
)

const (
	keyStartImage  = "branding.start_image"
	keyStartFit    = "branding.start_image_fit"
	keyStartTransp = "branding.start_image_transparency"
	keyStartIn     = "branding.start_image_in"
	keyStartHold   = "branding.start_image_hold"
	keyStartOut    = "branding.start_image_out"
)

// startTimes: Zeiten in Millisekunden. Die Obergrenzen halten niemanden lange vom Startbildschirm ab.
var startTimes = []struct {
	key, field, label string
	def, max          int
	of                func(*StartImage) *int
}{
	{keyStartIn, "in", "Eindimmen", 300, 2000, func(s *StartImage) *int { return &s.In }},
	{keyStartHold, "hold", "Halten", 200, 3000, func(s *StartImage) *int { return &s.Hold }},
	{keyStartOut, "out", "Ausdimmen", 400, 2000, func(s *StartImage) *int { return &s.Out }},
}

// StartImage: Bild zwischen Anmeldung und Startbildschirm.
type StartImage struct {
	Own           string // eigenes Bild oder leer
	Fit           bool   // eigenes Bild ganz sichtbar statt flächenfüllend
	Transp        int    // Transparenz 0-100 %
	In, Hold, Out int    // ms
}

// StartTime: eine Zeit für die Einstellungsseite, in Sekunden.
type StartTime struct{ Field, Label, Value, Max string }

func startSeconds(ms int) string { return strconv.FormatFloat(float64(ms)/1000, 'f', -1, 64) }

// Text: Anzeige neben dem Regler.
func (t StartTime) Text() string { return strings.Replace(t.Value, ".", ",", 1) + " s" }

// Times: die drei Regler.
func (s StartImage) Times() []StartTime {
	out := make([]StartTime, 0, len(startTimes))
	for _, t := range startTimes {
		out = append(out, StartTime{t.field, t.label, startSeconds(*t.of(&s)), startSeconds(t.max)})
	}
	return out
}

// StartURL: das eigene Startbild, sonst das Hintergrundbild, sonst keines.
func (b Branding) StartURL() string {
	if b.Start.Own != "" {
		return b.Start.Own
	}
	return b.WorkImage()
}

func (b Branding) startFit() string {
	if b.Start.Own != "" && b.Start.Fit || b.Start.Own == "" && b.WorkFit() {
		return bgFitContain
	}
	return bgFitCover
}

func defaultStartImage() StartImage {
	var s StartImage
	for _, t := range startTimes {
		*t.of(&s) = t.def
	}
	return s
}

func (h *Handler) loadStartImage(ctx context.Context) StartImage {
	s := defaultStartImage()
	s.Own = loginBGURL(h.appSetting(ctx, keyStartImage, ""))
	s.Fit = h.appSetting(ctx, keyStartFit, "") == bgFitContain
	if n, ok := parsePercent(h.appSetting(ctx, keyStartTransp, ""), 100); ok {
		s.Transp = n
	}
	for _, t := range startTimes {
		if n, err := strconv.Atoi(h.appSetting(ctx, t.key, "")); err == nil && n >= 0 && n <= t.max {
			*t.of(&s) = n
		}
	}
	return s
}

// startView: Angaben für die App; Werte als Text wie das übrige Erscheinungsbild.
func (b Branding) startView() map[string]string {
	return map[string]string{"start_image": b.StartURL(), "start_fit": b.startFit(), "start_transparency": strconv.Itoa(b.Start.Transp),
		"start_in": strconv.Itoa(b.Start.In), "start_hold": strconv.Itoa(b.Start.Hold), "start_out": strconv.Itoa(b.Start.Out)}
}

// startHead: dieselben Angaben für die erste Seite der Web-App, bevor ihr Programm geladen ist. Ohne Bild zeigt sie das
// Symbol. StartURL enthält nur geprüfte Dateinamen (loginBGURL).
func (b Branding) startHead() string {
	var s strings.Builder
	u := b.StartURL()
	if u != "" {
		fmt.Fprintf(&s, `<link rel="preload" as="image" href="%s">`, html.EscapeString(u))
	}
	s.WriteString("<style>:root{")
	if u != "" {
		fmt.Fprintf(&s, `--pdh-start:url("%s");--pdh-start-fit:%s;--pdh-start-logo:none;--pdh-start-alpha:%s;`, html.EscapeString(u), b.startFit(),
			strconv.FormatFloat(float64(100-b.Start.Transp)/100, 'f', 2, 64))
	}
	fmt.Fprintf(&s, "--pdh-start-in:%dms;--pdh-start-hold:%dms;--pdh-start-out:%dms}</style>", b.Start.In, b.Start.Hold, b.Start.Out)
	return s.String()
}

// BrandingStartImageUploadWeb: POST /admin/branding/start-image/upload
func (h *Handler) BrandingStartImageUploadWeb(w http.ResponseWriter, r *http.Request) {
	h.backgroundUpload(w, r, "start-image", keyStartImage, "Startbild gespeichert.")
}

// BrandingStartImageDeleteWeb: POST /admin/branding/start-image/delete
func (h *Handler) BrandingStartImageDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.backgroundDelete(w, r, keyStartImage, "Startbild entfernt.")
}

// BrandingStartImageSaveWeb: POST /admin/branding/start-image/settings (Zeiten in Sekunden, Transparenz, Darstellung)
func (h *Handler) BrandingStartImageSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	transp, ok := parsePercent(r.FormValue("transp"), 100)
	if !ok {
		brandingRedirect(w, r, "", errors.New("Die Transparenz muss eine ganze Zahl von 0 bis 100 sein."))
		return
	}
	ms := make([]int, len(startTimes)) // erst alles prüfen, dann speichern
	for i, t := range startTimes {
		v, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(r.FormValue(t.field)), ",", ".", 1), 64)
		if err != nil || !(v >= 0 && v <= float64(t.max)/1000) {
			brandingRedirect(w, r, "", fmt.Errorf("%s: bitte 0 bis %s Sekunden eintragen.", t.label, startSeconds(t.max)))
			return
		}
		ms[i] = int(v*1000 + 0.5)
	}
	err := h.saveBackground(r, keyStartTransp, transp, keyStartFit)
	for i, t := range startTimes {
		if err == nil {
			err = h.setAppSetting(r.Context(), t.key, strconv.Itoa(ms[i]))
		}
	}
	resetBrandingCache()
	brandingRedirect(w, r, "Startbild gespeichert.", err)
}
