package web

import (
	"html/template"
	"net/http"
	"sync/atomic"
)

// Farbton für Erledigtes (.is-done in pdh.css): firmenweit unter Verwaltung › Gestaltung (system.ui_defaults).
// In die Seite kommt nur ein Wert aus dieser Liste, nie eingegebener Text. „Standard“ schreibt nichts, dann gilt
// --ok-soft. Die Töne sind durchscheinend oder mischen mit --green und bleiben so hell wie dunkel lesbar.

const keyDoneTint = "defaults.done_tint"

type doneTintChoice struct{ Key, Label, CSS string }

var doneTints = []doneTintChoice{
	{"", "Standard", ""},
	{"zart", "Zart", "color-mix(in srgb,var(--green) 8%,transparent)"},
	{"kraeftig", "Kräftig", "color-mix(in srgb,var(--green) 28%,transparent)"},
	{"mint", "Mint", "rgba(45,212,191,.2)"},
	{"oliv", "Oliv", "rgba(132,169,40,.22)"},
	{"tanne", "Tannengrün", "rgba(22,128,90,.26)"},
}

// doneTintKey: aktueller Ton der Firma (gesetzt von loadDefaults und beim Speichern).
var doneTintKey atomic.Value

func setDoneTint(key string) { doneTintKey.Store(key) }

func doneTintByKey(key string) (doneTintChoice, bool) {
	for _, c := range doneTints {
		if c.Key == key {
			return c, true
		}
	}
	return doneTintChoice{}, false
}

// doneTintCSS: <style> mit --done-tint; leer bei „Standard“ und bei unbekannten Werten.
func doneTintCSS(key string) template.HTML {
	c, ok := doneTintByKey(key)
	if !ok || c.CSS == "" {
		return ""
	}
	return template.HTML(`<style id="pdh-done-tint">:root{--done-tint:` + c.CSS + `}</style>`)
}

// doneTintStyle: Vorlagenfunktion {{doneTint}} in jedem Seitenkopf.
func doneTintStyle() template.HTML {
	key, _ := doneTintKey.Load().(string)
	return doneTintCSS(key)
}

// doneTintView: eine Auswahl auf der Seite „Gestaltung“ mit Farbmuster.
type doneTintView struct {
	Key, Label string
	Style      template.CSS
	Checked    bool
}

func doneTintViews() []doneTintView {
	cur, _ := doneTintKey.Load().(string)
	out := make([]doneTintView, len(doneTints))
	for i, c := range doneTints {
		css := c.CSS
		if css == "" {
			css = "var(--ok-soft)"
		}
		out[i] = doneTintView{Key: c.Key, Label: c.Label, Style: template.CSS("background:" + css), Checked: c.Key == cur}
	}
	return out
}

// DoneTintSaveWeb: POST /admin/gestaltung/erledigt (tone=…) – gilt für die ganze Firma.
func (h *Handler) DoneTintSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPermEverywhere(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	v := r.FormValue("tone")
	if _, ok := doneTintByKey(v); !ok {
		http.Error(w, "unbekannter Farbton", http.StatusBadRequest)
		return
	}
	if err := h.setUpdateSetting(r.Context(), keyDoneTint, v); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	setDoneTint(v)
	resetDefaultsCache()
	http.Redirect(w, r, "/admin/gestaltung?saved=erledigt#erledigt", http.StatusSeeOther)
}
