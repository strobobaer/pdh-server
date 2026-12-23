package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// CSS: Variablen und Regeln für Zeilen mit der Klasse sev-row und der Stufe sev-lv-crit/high/med/low/done
// (nur wenn eingeschaltet; die Farben sind geprüft #rrggbb). Die Farbe wird mit dem Grund der Zeile gemischt,
// damit Text in hell und dunkel lesbar bleibt. Ohne eigene Farbe (Vorgabe) gelten die Farben des Farbschemas:
// kritisch und hoch --err, mittel --warn, niedrig --info, erledigt --ok (nie Rot). Stärke Alpha in Prozent (5–60).
func (s HighRowStyle) CSS() string {
	if !s.On {
		return ""
	}
	var b strings.Builder
	for _, l := range s.Levels() {
		if !l.On || (l.Color != "" && !hexColorRe.MatchString(l.Color)) {
			continue
		}
		col := l.Color
		if col == "" {
			col = l.defColor
		}
		a := l.Alpha
		if a < highRowAlphaMin || a > highRowAlphaMax {
			a = l.defAlpha
		}
		b.WriteString(":root{--sev-" + l.Key + ":" + col + "}.sev-lv-" + l.Key + ",.sev-lv-" + l.Key + ">td{background:color-mix(in srgb,var(--sev-" + l.Key + ") " + strconv.Itoa(a) + "%,var(--bg2))}")
	}
	return b.String()
}

const (
	highRowAlphaMin     = 5
	highRowAlphaMax     = 60
	highRowAlphaDefault = 22 // bisherige Mischung
)

// Farben der Zeilen nach Schweregrad/Priorität (Anwender 22.12.2026: „bei Schweregrad Hoch soll eine auswählbare
// Farbe die gesamte Zeile eingefärbt werden“; 23.12.2026: „Wenn ein Vorgang gelöst wird ist die Anzeige grün nicht
// mehr rot, es wäre sinnvoll die anderen Schweregrade und Prioritäten auch mit Farben belegen zu können“).
// Einstellbar unter Server-Einstellungen → Erscheinungsbild → „Zeilenfarben nach Schweregrad“, für alle gleich:
// je Stufe (kritisch, hoch, mittel, niedrig) Farbe und Stärke. Erledigte Vorgänge sind grün (--ok), nie rot.
// Zeilen tragen die Klassen „sev-row sev-lv-<stufe>“ (sevRowClass); die Farben kommen als --sev-<stufe> über
// Appearance.CSS in jede Seite und werden mit dem Zeilengrund gemischt (hell, dunkel, Fiori, Fluent).
// Der Schalter „On“ gilt für alle Stufen; Vorgabe: aus. Gespeichert wird in branding.high_row (JSON); Color/Alpha/High
// sind die Werte für „hoch“ (wie bisher), weitere Stufen stehen in eigenen Feldern.

const keyBrandHighRow = "branding.high_row"

// SevLevel: Einstellung einer Stufe (Farbe #rrggbb, leer = Farbe des Farbschemas).
type SevLevel struct {
	On    bool   `json:"on"`
	Color string `json:"color"`
	Alpha int    `json:"alpha"` // Stärke in Prozent (5–60)
}

// HighRowStyle: Schalter für alle Stufen; Color/Alpha gelten für „hoch“ (Altbestand), HighOff schaltet „hoch“ allein aus.
type HighRowStyle struct {
	On      bool     `json:"on"`
	Color   string   `json:"color"` // hoch; leer = Rot des Farbschemas (--err)
	Alpha   int      `json:"alpha"` // hoch; Stärke in Prozent (5–60)
	HighOff bool     `json:"high_off"`
	Crit    SevLevel `json:"critical"`
	Med     SevLevel `json:"medium"`
	Low     SevLevel `json:"low"`
}

var defaultHighRowStyle = HighRowStyle{On: false, Color: "", Alpha: highRowAlphaDefault, // aus: nichts ändert sich ungefragt
	Crit: SevLevel{On: true, Alpha: 34}, Med: SevLevel{Alpha: highRowAlphaDefault}, Low: SevLevel{Alpha: highRowAlphaDefault}}

// SevRow: eine Stufe für Anzeige und Auswertung.
type SevRow struct {
	Key, Label string
	On         bool
	Color      string
	Alpha      int
	defColor   string
	defAlpha   int
}

// ColorInput: Wert für das Farbfeld (bei „Farbe des Farbschemas“ nur Vorbelegung).
func (r SevRow) ColorInput() string {
	if r.Color != "" {
		return r.Color
	}
	switch r.Key {
	case "med":
		return "#f59e0b"
	case "low":
		return "#3b82f6"
	case "done":
		return "#22c55e"
	}
	return "#ef4444"
}

// Levels: die einstellbaren Stufen in der Reihenfolge kritisch, hoch, mittel, niedrig, dann „erledigt“ (fest grün).
func (s HighRowStyle) Levels() []SevRow {
	return []SevRow{
		{Key: "crit", Label: "Kritisch", On: s.Crit.On, Color: s.Crit.Color, Alpha: s.Crit.Alpha, defColor: "var(--err)", defAlpha: 34},
		{Key: "high", Label: "Hoch", On: !s.HighOff, Color: s.Color, Alpha: s.Alpha, defColor: "var(--err)", defAlpha: highRowAlphaDefault},
		{Key: "med", Label: "Mittel", On: s.Med.On, Color: s.Med.Color, Alpha: s.Med.Alpha, defColor: "var(--warn)", defAlpha: highRowAlphaDefault},
		{Key: "low", Label: "Niedrig", On: s.Low.On, Color: s.Low.Color, Alpha: s.Low.Alpha, defColor: "var(--info)", defAlpha: highRowAlphaDefault},
		{Key: "done", On: true, defColor: "var(--ok)", defAlpha: 18},
	}
}

func (l *SevLevel) sanitize(defAlpha int) {
	l.Color = strings.ToLower(strings.TrimSpace(l.Color))
	if l.Color != "" && !hexColorRe.MatchString(l.Color) {
		l.Color = ""
	}
	if l.Alpha < highRowAlphaMin || l.Alpha > highRowAlphaMax {
		l.Alpha = defAlpha
	}
}

func (s *HighRowStyle) sanitize() {
	s.Color = strings.ToLower(strings.TrimSpace(s.Color))
	if s.Color != "" && !hexColorRe.MatchString(s.Color) {
		s.Color = defaultHighRowStyle.Color
	}
	if s.Alpha < highRowAlphaMin || s.Alpha > highRowAlphaMax {
		s.Alpha = highRowAlphaDefault
	}
	s.Crit.sanitize(34)
	s.Med.sanitize(highRowAlphaDefault)
	s.Low.sanitize(highRowAlphaDefault)
}

// ColorInput: Wert für das Farbfeld von „hoch“ (bei „Rot des Farbschemas“ nur Vorbelegung).
func (s HighRowStyle) ColorInput() string {
	if s.Color == "" {
		return "#ef4444"
	}
	return s.Color
}

// sevRowClass: Zeilenklassen eines Vorgangs. Erledigte sind immer „erledigt“ (grün), nie nach Schweregrad (rot);
// offene nach Stufe. prio: englischer Schlüssel (critical/high/medium/low) oder das deutsche Wort. Unbekannt: leer.
func sevRowClass(prio string, done bool) string {
	if done {
		return "sev-row sev-lv-done"
	}
	switch strings.ToLower(strings.TrimSpace(prio)) {
	case "critical", "kritisch":
		return "sev-row sev-lv-crit"
	case "high", "hoch":
		return "sev-row sev-lv-high"
	case "medium", "mittel":
		return "sev-row sev-lv-med"
	case "low", "niedrig":
		return "sev-row sev-lv-low"
	}
	return ""
}

func (h *Handler) loadHighRowStyle(ctx context.Context) HighRowStyle {
	s := defaultHighRowStyle
	if raw := h.appSetting(ctx, keyBrandHighRow, ""); raw != "" {
		_ = json.Unmarshal([]byte(raw), &s)
	}
	s.sanitize()
	return s
}

func levelFromForm(r *http.Request, p string, def SevLevel) SevLevel {
	l := SevLevel{On: r.FormValue(p+"_on") == "1", Color: r.FormValue(p + "_color")}
	if r.FormValue(p+"_defcolor") == "1" {
		l.Color = ""
	}
	l.Alpha, _ = strconv.Atoi(strings.TrimSpace(r.FormValue(p + "_alpha")))
	l.sanitize(def.Alpha)
	return l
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
		s.HighOff = r.FormValue("high_on") != "1"
		s.Crit = levelFromForm(r, "crit", defaultHighRowStyle.Crit)
		s.Med = levelFromForm(r, "med", defaultHighRowStyle.Med)
		s.Low = levelFromForm(r, "low", defaultHighRowStyle.Low)
		hi := levelFromForm(r, "high", SevLevel{Alpha: highRowAlphaDefault})
		s.Color, s.Alpha = hi.Color, hi.Alpha
		s.sanitize()
	}
	data, _ := json.Marshal(s)
	err := h.setAppSetting(r.Context(), keyBrandHighRow, string(data))
	resetBrandingCache()
	msg := "Zeilenfarben gespeichert."
	if r.FormValue("reset") != "" {
		msg = "Zeilenfarben auf Standard zurückgesetzt."
	}
	brandingRedirect(w, r, msg, err)
}
