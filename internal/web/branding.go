package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"image"
	_ "image/gif" // Formate fuer image.DecodeConfig
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	_ "golang.org/x/image/webp" // WebP fuer den Anmelde-Hintergrund
)

// Erscheinungsbild: Firmenname, Farbschema (theme.go) und Logos fuer
//   - die App (Seitenleiste, Anmeldung, Browser-Symbol),
//   - Exporte (PDF, Excel),
//   - Druck (jede gedruckte Seite, Bestellvorschlag, optional Etiketten).
// Export- und Drucklogo koennen "wie App-Logo" sein. Dateien liegen unter
// uploads/branding/ (oeffentlich - die Anmeldeseite braucht das Logo).

const brandingDir = "uploads/branding"

var brandingSlots = map[string]string{"app": "App-Logo", "export": "Logo für Exporte", "print": "Logo für Druck"}

const (
	keyBrandName       = "branding.app_name"
	keyBrandExportSame = "branding.export_same"
	keyBrandPrintSame  = "branding.print_same"
	keyBrandLabelLogo  = "branding.label_logo"
	keyLoginBG         = "branding.login_bg"
	keyLoginBGDim      = "branding.login_bg_dim"
	keyLoginBGFit      = "branding.login_bg_fit"
	keyWorkBG          = "branding.work_bg"
	keyWorkBGTransp    = "branding.work_bg_transparency"
	keyWorkBGFit       = "branding.work_bg_fit"
)

const (
	loginBGDimDefault = 35 // Abdunklung in Prozent
	loginBGDimMax     = 80
	loginBGMaxBytes   = 2 << 20
	workBGTranspDef   = 85 // Transparenz des Bilds neben dem Baum in Prozent
)

// loginBGURL gibt die URL nur zurueck, wenn sie ein einfacher Dateiname unter
// /uploads/branding/ mit Bildendung ist; sonst "" (wird ignoriert).
func loginBGURL(u string) string {
	const pre = "/" + brandingDir + "/"
	if !strings.HasPrefix(u, pre) {
		return ""
	}
	name := u[len(pre):]
	if name == "" || len(name) > 80 || strings.HasPrefix(name, ".") {
		return ""
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return ""
		}
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".webp":
		return u
	}
	return ""
}

// parseLoginBGDim: Abdunklung als ganze Zahl 0-80; leer/ungueltig -> ok=false.
func parseLoginBGDim(s string) (int, bool) { return parsePercent(s, loginBGDimMax) }

// parseWorkBGTransp: Transparenz als ganze Zahl 0-100; leer/ungueltig -> ok=false.
func parseWorkBGTransp(s string) (int, bool) { return parsePercent(s, 100) }

func parsePercent(s string, max int) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 3 {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > max {
		return 0, false
	}
	return n, true
}

// Branding ist das aufgeloeste Erscheinungsbild.
type Branding struct {
	AppName                        string
	AppLogo, ExportLogo, PrintLogo string // URL (/uploads/branding/...) oder leer
	ExportSame, PrintSame          bool
	LabelLogo                      bool
	LoginBG                        string // Anmelde-Hintergrund (/uploads/branding/...) oder leer
	LoginBGDim                     int    // Abdunklung 0-80 %
	LoginBGFit                     bool   // ganz sichtbar (einpassen) statt Fläche ausfüllen
	WorkBG                         string // eigenes Bild neben dem Baum (/uploads/branding/...) oder leer
	WorkBGTransp                   int    // Transparenz 0-100 %
	WorkBGFit                      bool   // wie LoginBGFit, für das eigene Bild
	SoundWelcome, SoundFault       string // eigene Klangdateien (/uploads/branding/...) oder leer = Standardklang (sounds.go)
	Theme                         string         // Firmenstandard-Farbschema (theme.go)
	ThemeColor                     string         // eigene Firmenfarbe #rrggbb oder leer
	Start                          StartImage     // Bild zwischen Anmeldung und Startbildschirm der App (start_image.go)
	ThemeUserChoice                bool           // Benutzer duerfen ein eigenes Schema waehlen
	HAThemes                       []ThemePalette // aus Home Assistant importiert
	Font                           string         // Firmenstandard-Schrift (appearance.go)
	Scale                          int            // Firmenstandard-Groesse in %
	Style                          string         // Firmenstandard-Design-Stil (ui_style.go)
	Timeline                       TimelineStyle  // Zeitstrahl-Darstellung (timeline_style.go)
	HighRow                        HighRowStyle   // Farbe der Zeile bei Schweregrad hoch (highrow_style.go)
	appFile, exportFile, printFile string         // Dateipfade (fuer PDF/Excel)
}

// WorkImage: Bild im Bearbeitungsbereich neben dem Baum – das eigene, sonst das Anmeldebild, sonst keines.
func (b Branding) WorkImage() string {
	if b.WorkBG != "" {
		return b.WorkBG
	}
	return b.LoginBG
}

// WorkFit: Darstellung des Bilds, das WorkImage liefert – das Anmeldebild als Ersatz behält seine eigene.
func (b Branding) WorkFit() bool {
	if b.WorkBG != "" {
		return b.WorkBGFit
	}
	return b.LoginBGFit
}

var (
	brandMu    sync.RWMutex
	brandCache *Branding
)

func brandFile(url string) string {
	if url == "" {
		return ""
	}
	return filepath.FromSlash(strings.TrimPrefix(url, "/"))
}

// branding liefert das Erscheinungsbild (zwischengespeichert).
func (h *Handler) branding() Branding {
	brandMu.RLock()
	c := brandCache
	brandMu.RUnlock()
	if c != nil {
		return *c
	}
	b := Branding{AppName: "PDH", ExportSame: true, PrintSame: true, Theme: defaultTheme, ThemeUserChoice: true, Timeline: defaultTimelineStyle, HighRow: defaultHighRowStyle, LoginBGDim: loginBGDimDefault, WorkBGTransp: workBGTranspDef, Start: defaultStartImage()}
	if h.db != nil {
		ctx := context.Background()
		b.LoginBG = loginBGURL(h.appSetting(ctx, keyLoginBG, ""))
		if n, ok := parseLoginBGDim(h.appSetting(ctx, keyLoginBGDim, "")); ok {
			b.LoginBGDim = n
		}
		b.LoginBGFit = h.appSetting(ctx, keyLoginBGFit, "") == bgFitContain
		b.WorkBGFit = h.appSetting(ctx, keyWorkBGFit, "") == bgFitContain
		b.WorkBG = loginBGURL(h.appSetting(ctx, keyWorkBG, ""))
		if n, ok := parseWorkBGTransp(h.appSetting(ctx, keyWorkBGTransp, "")); ok {
			b.WorkBGTransp = n
		}
		b.Start = h.loadStartImage(ctx)
		b.SoundWelcome = soundFileURL(h.appSetting(ctx, keySoundWelcomeFile, ""))
		b.SoundFault = soundFileURL(h.appSetting(ctx, keySoundFaultFile, ""))
		b.AppName = h.appSetting(ctx, keyBrandName, "PDH")
		b.AppLogo = h.appSetting(ctx, "branding.logo.app", "")
		b.ExportLogo = h.appSetting(ctx, "branding.logo.export", "")
		b.PrintLogo = h.appSetting(ctx, "branding.logo.print", "")
		b.ExportSame = h.appSetting(ctx, keyBrandExportSame, "1") == "1"
		b.PrintSame = h.appSetting(ctx, keyBrandPrintSame, "1") == "1"
		b.LabelLogo = h.appSetting(ctx, keyBrandLabelLogo, "0") == "1"
		b.Theme = h.appSetting(ctx, keyBrandTheme, defaultTheme)
		b.ThemeColor = h.appSetting(ctx, keyBrandThemeColor, "")
		b.ThemeUserChoice = h.appSetting(ctx, keyBrandThemeUser, "1") == "1"
		b.HAThemes = h.loadHAThemes(ctx)
		b.Font = h.appSetting(ctx, keyBrandFont, defaultFont)
		b.Scale, _ = strconv.Atoi(h.appSetting(ctx, keyBrandScale, "100"))
		b.Style = h.appSetting(ctx, keyBrandStyle, defaultStyle)
		b.Timeline = h.loadTimelineStyle(ctx)
		b.HighRow = h.loadHighRowStyle(ctx)
	}
	if strings.TrimSpace(b.AppName) == "" {
		b.AppName = "PDH"
	}
	b.appFile = brandFile(b.AppLogo)
	b.exportFile, b.printFile = brandFile(b.ExportLogo), brandFile(b.PrintLogo)
	if b.ExportSame {
		b.ExportLogo, b.exportFile = b.AppLogo, b.appFile
	}
	if b.PrintSame {
		b.PrintLogo, b.printFile = b.AppLogo, b.appFile
	}
	brandMu.Lock()
	brandCache = &b
	brandMu.Unlock()
	return b
}

func resetBrandingCache() {
	brandMu.Lock()
	brandCache = nil
	brandMu.Unlock()
}

// exportLogoFile: Pfad des Exportlogos (leer = keins / Datei fehlt).
func (h *Handler) exportLogoFile() string {
	f := h.branding().exportFile
	if f == "" {
		return ""
	}
	if _, err := os.Stat(f); err != nil {
		return ""
	}
	return f
}

// ── Verwaltung ───────────────────────────────────────────────

func (h *Handler) canBranding(r *http.Request) bool { return h.canServerConfig(r) }

func brandingRedirect(w http.ResponseWriter, r *http.Request, msg string, err error) {
	serverConfigRedirect(w, r, "branding", msg, err)
}

// validateLogo prueft Groesse und Format (PNG/JPEG/GIF - kein SVG, weil
// SVG Skripte enthalten kann und PDF/Excel es nicht einbetten).
func validateLogo(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("Keine Datei ausgewählt.")
	}
	if len(data) > 2<<20 {
		return "", errors.New("Das Logo darf höchstens 2 MB groß sein.")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("Bitte ein PNG-, JPG- oder GIF-Bild hochladen (SVG wird aus Sicherheitsgründen nicht unterstützt).")
	}
	if cfg.Width < 16 || cfg.Height < 16 || cfg.Width > 4000 || cfg.Height > 4000 {
		return "", fmt.Errorf("Bildgröße %d×%d Pixel – erlaubt sind 16 bis 4000 Pixel je Seite.", cfg.Width, cfg.Height)
	}
	switch format {
	case "png":
		return ".png", nil
	case "jpeg":
		return ".jpg", nil
	case "gif":
		return ".gif", nil
	}
	return "", errors.New("Nicht unterstütztes Bildformat.")
}

// BrandingUploadWeb: POST /admin/branding/{slot}/upload (app|export|print)
func (h *Handler) BrandingUploadWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	slot := chi.URLParam(r, "slot")
	label, ok := brandingSlots[slot]
	if !ok {
		http.Error(w, "unbekannt", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	err := func() error {
		file, _, err := r.FormFile("logo")
		if err != nil {
			return errors.New("Keine Datei empfangen (max. 2 MB).")
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			return err
		}
		ext, err := validateLogo(data)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(brandingDir, 0o755); err != nil {
			return err
		}
		name := slot + "-" + randomHex(8) + ext
		if err := os.WriteFile(filepath.Join(brandingDir, name), data, 0o644); err != nil {
			return err
		}
		key := "branding.logo." + slot
		old := h.appSetting(r.Context(), key, "")
		if err := h.setAppSetting(r.Context(), key, "/"+brandingDir+"/"+name); err != nil {
			return err
		}
		if old != "" && strings.HasPrefix(old, "/"+brandingDir+"/") {
			_ = os.Remove(brandFile(old))
		}
		// eigenes Export-/Drucklogo hochgeladen -> "wie App-Logo" aus
		switch slot {
		case "export":
			_ = h.setAppSetting(r.Context(), keyBrandExportSame, "0")
		case "print":
			_ = h.setAppSetting(r.Context(), keyBrandPrintSame, "0")
		}
		resetBrandingCache()
		componentLog("konfiguration").Info().Str("logo", slot).Str("user", getUser(r).ID).Msg("logo hochgeladen")
		return nil
	}()
	brandingRedirect(w, r, label+" gespeichert.", err)
}

// BrandingDeleteWeb: POST /admin/branding/{slot}/delete
func (h *Handler) BrandingDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	slot := chi.URLParam(r, "slot")
	label, ok := brandingSlots[slot]
	if !ok {
		http.Error(w, "unbekannt", http.StatusNotFound)
		return
	}
	key := "branding.logo." + slot
	if old := h.appSetting(r.Context(), key, ""); strings.HasPrefix(old, "/"+brandingDir+"/") {
		_ = os.Remove(brandFile(old))
	}
	err := h.setAppSetting(r.Context(), key, "")
	resetBrandingCache()
	brandingRedirect(w, r, label+" entfernt.", err)
}

// validateLoginBG prueft den Anmelde-Hintergrund: nur PNG/JPEG/WebP (kein SVG,
// kein GIF), hoechstens 2 MB, Inhalt wird dekodiert, nicht der Dateiname geglaubt.
func validateLoginBG(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("Keine Datei ausgewählt.")
	}
	if len(data) > loginBGMaxBytes {
		return "", errors.New("Das Hintergrundbild darf höchstens 2 MB groß sein.")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("Bitte ein PNG-, JPG- oder WebP-Bild hochladen (SVG wird aus Sicherheitsgründen nicht unterstützt).")
	}
	if cfg.Width < 320 || cfg.Height < 240 || cfg.Width > 6000 || cfg.Height > 6000 {
		return "", fmt.Errorf("Bildgröße %d×%d Pixel – erlaubt sind mindestens 320×240 und höchstens 6000 Pixel je Seite.", cfg.Width, cfg.Height)
	}
	switch format {
	case "png":
		return ".png", nil
	case "jpeg":
		return ".jpg", nil
	case "webp":
		return ".webp", nil
	}
	return "", errors.New("Bitte ein PNG-, JPG- oder WebP-Bild hochladen.")
}

// BrandingLoginBGUploadWeb: POST /admin/branding/login-bg/upload
func (h *Handler) BrandingLoginBGUploadWeb(w http.ResponseWriter, r *http.Request) {
	h.backgroundUpload(w, r, "login-bg", keyLoginBG, "Anmelde-Hintergrund gespeichert.")
}

// BrandingWorkBGUploadWeb: POST /admin/branding/work-bg/upload – Bild neben dem Baum.
func (h *Handler) BrandingWorkBGUploadWeb(w http.ResponseWriter, r *http.Request) {
	h.backgroundUpload(w, r, "work-bg", keyWorkBG, "Arbeitsflächen-Hintergrund gespeichert.")
}

// backgroundUpload: gemeinsame Regeln beider Hintergrundbilder (Recht, Format, Ablage unter uploads/branding).
func (h *Handler) backgroundUpload(w http.ResponseWriter, r *http.Request, slot, key, msg string) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, loginBGMaxBytes+(1<<20))
	err := func() error {
		file, _, err := r.FormFile("logo")
		if err != nil {
			return errors.New("Keine Datei empfangen (max. 2 MB).")
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, loginBGMaxBytes+1))
		if err != nil {
			return err
		}
		ext, err := validateLoginBG(data)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(brandingDir, 0o755); err != nil {
			return err
		}
		name := slot + "-" + randomHex(8) + ext
		if err := os.WriteFile(filepath.Join(brandingDir, name), data, 0o644); err != nil {
			return err
		}
		old := h.appSetting(r.Context(), key, "")
		if err := h.setAppSetting(r.Context(), key, "/"+brandingDir+"/"+name); err != nil {
			_ = os.Remove(filepath.Join(brandingDir, name))
			return err
		}
		if old = loginBGURL(old); old != "" {
			_ = os.Remove(brandFile(old))
		}
		resetBrandingCache()
		componentLog("konfiguration").Info().Str("bild", slot).Str("user", getUser(r).ID).Msg("hintergrund hochgeladen")
		return nil
	}()
	brandingRedirect(w, r, msg, err)
}

// BrandingLoginBGDeleteWeb: POST /admin/branding/login-bg/delete
func (h *Handler) BrandingLoginBGDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.backgroundDelete(w, r, keyLoginBG, "Anmelde-Hintergrund entfernt.")
}

// BrandingWorkBGDeleteWeb: POST /admin/branding/work-bg/delete
func (h *Handler) BrandingWorkBGDeleteWeb(w http.ResponseWriter, r *http.Request) {
	h.backgroundDelete(w, r, keyWorkBG, "Arbeitsflächen-Hintergrund entfernt.")
}

func (h *Handler) backgroundDelete(w http.ResponseWriter, r *http.Request, key, msg string) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if old := loginBGURL(h.appSetting(r.Context(), key, "")); old != "" {
		_ = os.Remove(brandFile(old))
	}
	err := h.setAppSetting(r.Context(), key, "")
	resetBrandingCache()
	brandingRedirect(w, r, msg, err)
}

// bgFitContain: Bild ganz sichtbar, nie beschnitten; bgFitCover (Vorgabe) füllt die Fläche.
const bgFitCover, bgFitContain = "cover", "contain"

// saveBackground speichert Stärke und Darstellung eines Hintergrundbilds; ohne Angabe bleibt die Darstellung.
func (h *Handler) saveBackground(r *http.Request, key string, n int, fitKey string) error {
	fit := r.FormValue("fit")
	if fit != "" && fit != bgFitCover && fit != bgFitContain {
		return errors.New("Bitte eine Darstellung aus der Liste wählen.")
	}
	if err := h.setAppSetting(r.Context(), key, strconv.Itoa(n)); err != nil || fit == "" {
		return err
	}
	return h.setAppSetting(r.Context(), fitKey, fit)
}

// BrandingLoginBGDimWeb: POST /admin/branding/login-bg/dim (Zahl 0-80, Darstellung)
func (h *Handler) BrandingLoginBGDimWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	n, ok := parseLoginBGDim(r.FormValue("dim"))
	if !ok {
		brandingRedirect(w, r, "", fmt.Errorf("Die Abdunklung muss eine ganze Zahl von 0 bis %d sein.", loginBGDimMax))
		return
	}
	err := h.saveBackground(r, keyLoginBGDim, n, keyLoginBGFit)
	resetBrandingCache()
	brandingRedirect(w, r, "Anmelde-Hintergrund gespeichert.", err)
}

// BrandingWorkBGTranspWeb: POST /admin/branding/work-bg/transparency (Zahl 0-100, Darstellung)
func (h *Handler) BrandingWorkBGTranspWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	n, ok := parseWorkBGTransp(r.FormValue("transp"))
	if !ok {
		brandingRedirect(w, r, "", errors.New("Die Transparenz muss eine ganze Zahl von 0 bis 100 sein."))
		return
	}
	err := h.saveBackground(r, keyWorkBGTransp, n, keyWorkBGFit)
	resetBrandingCache()
	brandingRedirect(w, r, "Arbeitsflächen-Hintergrund gespeichert.", err)
}

// BrandingSettingsWeb: POST /admin/branding/settings (Name, "wie App-Logo", Etiketten)
func (h *Handler) BrandingSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	name, nameErr := checkBrandName(r.FormValue("app_name"))
	if nameErr != nil {
		brandingRedirect(w, r, "", nameErr)
		return
	}
	flag := func(k string) string {
		if r.FormValue(k) == "1" {
			return "1"
		}
		return "0"
	}
	ctx := r.Context()
	var err error
	for k, v := range map[string]string{keyBrandName: name, keyBrandExportSame: flag("export_same"), keyBrandPrintSame: flag("print_same"), keyBrandLabelLogo: flag("label_logo")} {
		if e := h.setAppSetting(ctx, k, v); e != nil {
			err = e
		}
	}
	resetBrandingCache()
	brandingRedirect(w, r, "Erscheinungsbild gespeichert.", err)
}

// checkBrandName: Name des PDH (Seite und KI-Zugang); leer = PDH.
func checkBrandName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if len([]rune(name)) > 40 {
		return "", errors.New("Der Name darf höchstens 40 Zeichen lang sein.")
	}
	if name == "" {
		name = "PDH"
	}
	return name, nil
}

// LoginData: Anmeldeseite mit Erscheinungsbild.
type LoginData struct {
	Error string
	Brand Branding
	Lang  string
	// Passwort vergessen (password.go): "" = Anmelden, "forgot", "reset"
	Mode   string
	Notice string
	Token  string
	Next   string   // Ziel nach der Anmeldung (z. B. gescannte QR-Infoseite)
	Rules  []string // Passwort-Richtlinie ("reset", "change")
	// Self: "change" aus dem Benutzermenü (angemeldet): fragt das aktuelle Passwort, Abbrechen führt zu Next.
	Self bool
	// Later: Beschriftung von „Später“ auf der Wechselseite ("change"); "" = nicht (mehr) verschiebbar.
	Later string
	// Spiegel: Anmeldung abgewiesen (?spiegel=1, mirror.go)
	Mirror    bool
	MirrorURL string // aktiver Server; "" = unbekannt
	// CardWhy: Anmelden mit Karte ist von hier nicht erlaubt (auth_card.go) – statt des
	// Kartenfeldes steht dieser Satz (in der Sprache der Anfrage); "" = Kartenfeld zeigen.
	CardWhy string
	// SSO (sso_login_page.go): angebotene Anbieter, Nur-SSO gilt, Kennwort wegen Ausfall des Anbieters offen
	SSO       []ssoButton
	SSOOnly   bool
	SSOOutage bool
	// Zwei-Faktor (twofa_login.go): QR-Code und Text zum Abtippen beim Einrichten, neue Ersatzcodes
	QR     template.URL
	Secret string
	Codes  []string
	// Passkeys (passkey_login.go): Knopf zeigen; Elsewhere: es gibt welche, aber nicht unter dieser Adresse
	Passkey          bool
	PasskeyElsewhere bool
	// QRLogin: im zweiten Schritt statt des Codes auch mit dem Handy bestätigen (qr_login_pc.go)
	QRLogin bool
	// Impressum ohne Anmeldung ("impressum", imprint.go): Anbieter und Quellcode, sonst nichts
	Imprint      *imprintProvider // nil = nicht öffentlich (imprint_settings.go)
	ImprintError string
	SourceURL    string
	// Known: dieses Gerät merkt sich seine letzten Benutzer (pdh-users.js, app_view.go)
	Known bool
	// StartURL: Nach der Anmeldung öffnet sich die Web-App. Ihr Startbild lädt schon hier, damit die Karte in das Bild
	// übergeht (start_image.go). Blend: Übergang an, auch ohne Bild.
	StartURL string
	Blend    bool
}

func (d LoginData) Language() string { return d.Lang }

func (h *Handler) loginData(errMsg string) LoginData {
	return LoginData{Error: errMsg, Brand: h.branding(), Lang: defaultLang}
}

// loginDataFor: Anmeldeseite in der Sprache der Anfrage.
func (h *Handler) loginDataFor(r *http.Request, errMsg string) LoginData {
	lang := h.requestLang(r)
	d := LoginData{Error: tr(lang, errMsg), Brand: h.branding(), Lang: lang}
	if ok, why := h.cardPlaceOK(r); !ok {
		d.CardWhy = tr(lang, why)
	}
	d = h.ssoLoginExtras(r, h.passkeyLoginExtras(r, d))
	d.Known = !d.SSOOnly && h.knownUsersOn(r)
	if h.onAppAddress(r) && h.appHome(r.Context()) == appWebBase {
		d.Blend, d.StartURL = true, d.Brand.StartURL()
	}
	return d
}

// imageSize liefert Breite/Hoehe einer Bilddatei (0, 0 bei Fehler).
func imageSize(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// labelLogo: Drucklogo fuer Etiketten, falls eingeschaltet.
func (h *Handler) labelLogo() string {
	if b := h.branding(); b.LabelLogo {
		return b.PrintLogo
	}
	return ""
}
