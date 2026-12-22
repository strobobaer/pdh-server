package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// CSS: Variable und Regel für Zeilen mit der Klasse sev-high-row (nur wenn eingeschaltet; die Farbe ist geprüft #rrggbb).
// Die Farbe wird mit dem Grund der Zeile gemischt, damit Text in hell und dunkel lesbar bleibt.
// Ohne eigene Farbe (Vorgabe) gilt Rot aus dem Farbschema (--err); Stärke Alpha in Prozent (5–60, Vorgabe 22).
func (s HighRowStyle) CSS() string {
	if !s.On || (s.Color != "" && !hexColorRe.MatchString(s.Color)) {
		return ""
	}
	col := s.Color
	if col == "" {
		col = "var(--err)"
	}
	a := s.Alpha
	if a < highRowAlphaMin || a > highRowAlphaMax {
		a = highRowAlphaDefault
	}
	return ":root{--sev-hi:" + col + "}.sev-high-row,.sev-high-row>td{background:color-mix(in srgb,var(--sev-hi) " + strconv.Itoa(a) + "%,var(--bg2))}"
}

const (
	highRowAlphaMin     = 5
	highRowAlphaMax     = 60
	highRowAlphaDefault = 22 // bisherige Mischung
)

// Farbe der Zeile bei Schweregrad hoch (Anwender 22.12.2026: „bei Schweregrad Hoch soll eine auswählbare
// Farbe die gesamte Zeile eingefärbt werden, Einstellung unter Verwaltung → Darstellung“). Einstellbar unter
// Server-Einstellungen → Erscheinungsbild → „Zeile bei Schweregrad hoch“, für alle gleich. Wirkung zunächst
// im Widget „Aktuelle Störungen“ (Dashboard und Leitstand, widget_vorgaenge.go): Überall (Antwort 22.12.2026: „überall ja, die Farbe
// unternehmensweit“) bekommen Zeilen mit Schweregrad hoch die Klasse sev-high-row; die Farbe kommt als --sev-hi über
// Appearance.CSS in jede Seite und wird mit dem Zeilengrund gemischt (hell, dunkel, Fiori, Fluent). Vorgabe: aus.

const keyBrandHighRow = "branding.high_row"

// HighRowStyle: Schalter und Farbe (#rrggbb).
type HighRowStyle struct {
	On    bool   `json:"on"`
	Color string `json:"color"` // leer = Rot des Farbschemas (--err)
	Alpha int    `json:"alpha"` // Stärke in Prozent (5–60)
}

var defaultHighRowStyle = HighRowStyle{On: false, Color: "", Alpha: highRowAlphaDefault} // aus: nichts ändert sich ungefragt

func (s *HighRowStyle) sanitize() {
	s.Color = strings.ToLower(strings.TrimSpace(s.Color))
	if s.Color != "" && !hexColorRe.MatchString(s.Color) {
		s.Color = defaultHighRowStyle.Color
	}
	if s.Alpha < highRowAlphaMin || s.Alpha > highRowAlphaMax {
		s.Alpha = highRowAlphaDefault
	}
}

// ColorInput: Wert für das Farbfeld (bei „Rot des Farbschemas“ nur Vorbelegung).
func (s HighRowStyle) ColorInput() string {
	if s.Color == "" {
		return "#ef4444"
	}
	return s.Color
}

func (h *Handler) loadHighRowStyle(ctx context.Context) HighRowStyle {
	s := defaultHighRowStyle
	if raw := h.appSetting(ctx, keyBrandHighRow, ""); raw != "" {
		_ = json.Unmarshal([]byte(raw), &s)
	}
	s.sanitize()
	return s
}

// BrandingHighRowWeb: POST /admin/branding/highrow
func (h *Handler) BrandingHighRowWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBranding(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	s := defaultHighRowStyle
	if r.FormValue("reset") == "" {
		s.On = r.FormValue("on") == "1"
		s.Color = r.FormValue("color")
		if r.FormValue("defcolor") == "1" {
			s.Color = ""
		}
		s.Alpha, _ = strconv.Atoi(strings.TrimSpace(r.FormValue("alpha"))) // außerhalb 5–60: Vorgabe (sanitize)
		s.sanitize()
	}
	data, _ := json.Marshal(s)
	err := h.setAppSetting(r.Context(), keyBrandHighRow, string(data))
	resetBrandingCache()
	msg := "Zeilenfarbe gespeichert."
	if r.FormValue("reset") != "" {
		msg = "Zeilenfarbe auf Standard zurückgesetzt."
	}
	brandingRedirect(w, r, msg, err)
}
