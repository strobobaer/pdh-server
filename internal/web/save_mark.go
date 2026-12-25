package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
)

// Hervorhebung der Taste „Speichern“ im Menüband, solange es etwas zu speichern gibt (pdh-save.js, pdh.css).
// Firmenvorgabe: app_settings „defaults.save_mark“ (Verwaltung → Gestaltung, system.ui_defaults überall).
// Eigene Wahl: user_widget_layouts, page „save-mark“ (Benutzermenü → Darstellung); ohne Zeile gilt die Firma.

const (
	keySaveMark  = "defaults.save_mark"
	saveMarkPage = "save-mark"
)

// SaveMark: Farben sind "" (Warnfarbe), ein Gestaltungswert (saveMarkColors) oder "#rrggbb".
type SaveMark struct {
	On        bool   `json:"on"`
	Line      bool   `json:"line"`
	Blink     bool   `json:"blink"`
	LineColor string `json:"line_color"`
	BgColor   string `json:"bg_color"`
	Trans     int    `json:"trans"` // Transparenz des Hintergrunds in %
}

// saveMarkBase: Vorgabe des PDH. 84 % Transparenz entspricht --warn-soft.
var saveMarkBase = SaveMark{On: true, Line: true, Trans: 84}

type saveMarkColor struct{ Key, Label string }

var saveMarkColors = []saveMarkColor{{"", "Warnfarbe (Standard)"}, {"accent", "Akzentfarbe"}, {"ok", "Grün"}, {"err", "Rot"}}

var saveMarkHexRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func validSaveMarkColor(c string) bool {
	for _, k := range saveMarkColors {
		if k.Key == c {
			return true
		}
	}
	return saveMarkHexRe.MatchString(c)
}

func (m SaveMark) valid() bool {
	return validSaveMarkColor(m.LineColor) && validSaveMarkColor(m.BgColor) && m.Trans >= 0 && m.Trans <= 95
}

// parseSaveMark: gespeicherter oder gesendeter Wert; fehlende Felder wie die Vorgabe des PDH.
func parseSaveMark(raw string) (SaveMark, error) {
	m := saveMarkBase
	d := json.NewDecoder(bytes.NewReader([]byte(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil || !m.valid() {
		return saveMarkBase, errors.New("ungültige Darstellung der Speichern-Taste")
	}
	return m, nil
}

// saveMarkFirm: Vorgabe der Firma (gesetzt von loadDefaults und beim Speichern).
var saveMarkFirm atomic.Value

func setFirmSaveMark(raw string) {
	m, err := parseSaveMark(raw)
	if err != nil {
		m = saveMarkBase
	}
	saveMarkFirm.Store(m)
}

func firmSaveMark() SaveMark {
	if m, ok := saveMarkFirm.Load().(SaveMark); ok {
		return m
	}
	return saveMarkBase
}

// userSaveMark: eigene Wahl oder nil (= wie Firmenvorgabe).
func (h *Handler) userSaveMark(ctx context.Context, userID string) *SaveMark {
	var raw string
	if h.db == nil || h.db.QueryRow(ctx, `SELECT widgets::text FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`,
		userID, saveMarkPage).Scan(&raw) != nil {
		return nil
	}
	m, err := parseSaveMark(raw)
	if err != nil {
		return nil
	}
	return &m
}

// storeSaveMark: value "" = unverändert, "firm" = eigene Wahl entfernen, sonst der Wert als JSON (geprüft).
func (h *Handler) storeSaveMark(ctx context.Context, userID, value string) error {
	switch value {
	case "":
		return nil
	case "firm":
		_, err := h.db.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, userID, saveMarkPage)
		return err
	}
	m, err := parseSaveMark(value)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(m)
	_, err = h.db.Exec(ctx, `INSERT INTO user_widget_layouts (user_id, page, widgets) VALUES ($1::uuid, $2, $3::jsonb)
		ON CONFLICT (user_id, page) DO UPDATE SET widgets = EXCLUDED.widgets, updated_at = now()`, userID, saveMarkPage, string(b))
	return err
}

// MarkFirm, MarkColors: für Datenblock und Benutzermenü (frame_shared.gohtml).
func (a Appearance) MarkFirm() SaveMark          { return firmSaveMark() }
func (a Appearance) MarkColors() []saveMarkColor { return saveMarkColors }

// saveMarkView: Formular „Speichern-Taste“ auf der Seite „Gestaltung“.
type saveMarkView struct {
	SaveMark
	Colors         []saveMarkColor
	LineOwn, BgOwn bool
}

func saveMarkFirmView() saveMarkView {
	m := firmSaveMark()
	return saveMarkView{SaveMark: m, Colors: saveMarkColors,
		LineOwn: strings.HasPrefix(m.LineColor, "#"), BgOwn: strings.HasPrefix(m.BgColor, "#")}
}

// SaveMarkFirmWeb: POST /admin/gestaltung/speichertaste – gilt für die ganze Firma.
func (h *Handler) SaveMarkFirmWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPermEverywhere(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	value := ""
	if r.FormValue("reset") == "" {
		color := func(name, own string) string {
			if c := r.FormValue(name); c != "own" {
				return c
			}
			return strings.ToLower(r.FormValue(own))
		}
		trans, err := strconv.Atoi(r.FormValue("trans"))
		m := SaveMark{On: r.FormValue("on") != "", Line: r.FormValue("line") != "", Blink: r.FormValue("blink") != "",
			LineColor: color("line_color", "line_own"), BgColor: color("bg_color", "bg_own"), Trans: trans}
		if err != nil || !m.valid() {
			http.Error(w, "ungültige Angaben", http.StatusBadRequest)
			return
		}
		b, _ := json.Marshal(m)
		value = string(b)
	}
	if err := h.setUpdateSetting(r.Context(), keySaveMark, value); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	setFirmSaveMark(value)
	resetDefaultsCache()
	http.Redirect(w, r, "/admin/gestaltung?saved=speichertaste#speichertaste", http.StatusSeeOther)
}
