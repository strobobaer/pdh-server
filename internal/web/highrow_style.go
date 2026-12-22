package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// CSS: Variable und Regel für Zeilen mit der Klasse sev-high-row (nur wenn eingeschaltet; die Farbe ist geprüft #rrggbb).
// Die Farbe wird mit dem Grund der Zeile gemischt, damit Text in hell und dunkel lesbar bleibt.
func (s HighRowStyle) CSS() string {
	if !s.On || !hexColorRe.MatchString(s.Color) {
		return ""
	}
	return ":root{--sev-hi:" + s.Color + "}.sev-high-row,.sev-high-row>td{background:color-mix(in srgb,var(--sev-hi) 22%,var(--bg2))}"
}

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
	Color string `json:"color"`
}

var defaultHighRowStyle = HighRowStyle{On: false, Color: "#ef4444"} // aus: nichts ändert sich ungefragt

func (s *HighRowStyle) sanitize() {
	s.Color = strings.ToLower(strings.TrimSpace(s.Color))
	if !hexColorRe.MatchString(s.Color) {
		s.Color = defaultHighRowStyle.Color
	}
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
