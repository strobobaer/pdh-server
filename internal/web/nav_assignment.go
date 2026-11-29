package web

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Menü zuordnen (0.90.0 Paket A, Entwurf 12.3 und 13.2): Die Firma legt fest,
// in welchem Bereich eine Seite steht, wie der Bereich heißt und in welcher
// Reihenfolge die Einträge stehen. Gespeichert wird die ganze Zuordnung in
// app_settings (Schlüssel defaults.nav_assignment); ohne Eintrag gilt die
// Vorgabe im Code (navAreaDefs, navOutsideAreas). Rechte gehen vor: sichtbar
// wird ein Eintrag weiterhin nur über navDef.show.

const (
	keyNavAssignment   = "defaults.nav_assignment"
	maxNavAreaLabelLen = 40
	areaOutside        = "outside"
	maxNavAreas        = 12
)

// navAssignedArea: ein Bereich der Leiste mit seinen Menüschlüsseln in Reihenfolge.
type navAssignedArea struct {
	Key   string   `json:"key"`
	Label string   `json:"label,omitempty"` // leer = Name aus der Vorgabe
	Items []string `json:"items"`
}

// navAssignment: Bereiche und Einträge ohne Bereich (Chat, Handbuch, Zuweisung).
type navAssignment struct {
	Areas   []navAssignedArea `json:"areas"`
	Outside []string          `json:"outside,omitempty"`
}

// navAreaIcon: Symbol eines Bereichs – bleibt aus der Vorgabe, damit ein
// umbenannter Bereich sein Symbol behält.
func navAreaIcon(key string) string {
	for _, d := range navAreaDefs {
		if d.Key == key {
			return d.Icon
		}
	}
	return "ti-folder"
}

// navAreaDefaultLabel: Name eines Bereichs aus der Vorgabe ("" = unbekannt).
func navAreaDefaultLabel(key string) string {
	for _, d := range navAreaDefs {
		if d.Key == key {
			return d.Label
		}
	}
	return ""
}

// navAreaOrder: Bereichsschlüssel in der Reihenfolge der Vorgabe.
func navAreaOrder() []string {
	out := make([]string, 0, len(navAreaDefs))
	for _, d := range navAreaDefs {
		out = append(out, d.Key)
	}
	return out
}

// defaultNavAssignment: die Vorgabe des PDH.
func defaultNavAssignment() navAssignment {
	var a navAssignment
	for _, d := range navAreaDefs {
		a.Areas = append(a.Areas, navAssignedArea{Key: d.Key, Items: append([]string(nil), d.Items...)})
	}
	for k := range navOutsideAreas {
		a.Outside = append(a.Outside, k)
	}
	sort.Strings(a.Outside)
	return a
}

// decodeNavAssignment: gespeicherter Stand; unlesbar = nicht vorhanden.
func decodeNavAssignment(raw string) (navAssignment, bool) {
	var a navAssignment
	if strings.TrimSpace(raw) == "" {
		return a, false
	}
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return navAssignment{}, false
	}
	return a, true
}

// navAssignmentItemArea: Standardbereich eines Menüschlüssels ("" = außerhalb).
func navAssignmentItemArea(key string) string {
	if navOutsideAreas[key] {
		return areaOutside
	}
	for _, d := range navAreaDefs {
		for _, k := range d.Items {
			if k == key {
				return d.Key
			}
		}
	}
	return areaOutside
}

// truncAreaLabel: Name eines Bereichs für die Anzeige (getrimmt, gekürzt).
func truncAreaLabel(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxNavAreaLabelLen {
		s = strings.TrimSpace(string(r[:maxNavAreaLabelLen]))
	}
	return s
}

// sanitizeNavAssignment: nur bekannte Bereiche und Menüschlüssel, jeden
// Menüschlüssel genau einmal (Ausnahme navSharedItems), fehlende Schlüssel in
// ihrem Standardbereich, Bereiche ohne Eintrag entfallen, Namen gekürzt.
// Reihenfolge der Bereiche und Einträge bleibt.
func sanitizeNavAssignment(in navAssignment) navAssignment {
	known := make(map[string]bool, len(navDefs))
	for _, d := range navDefs {
		known[d.Key] = true
	}
	isArea := map[string]bool{}
	for _, k := range navAreaOrder() {
		isArea[k] = true
	}
	labels := map[string]string{}
	items := map[string][]string{}
	var areaOrder []string
	used := map[string]bool{}

	addTo := func(area, item string) {
		if _, ok := items[area]; !ok {
			areaOrder = append(areaOrder, area)
		}
		items[area] = append(items[area], item)
		used[item] = true
	}
	// accept: bekannter Schlüssel und noch nicht gesetzt (außer geteilte Einträge).
	accept := func(item string) bool {
		if !known[item] {
			return false
		}
		return !used[item] || navSharedItems[item]
	}

	var out navAssignment
	for _, a := range in.Areas {
		if !isArea[a.Key] || len(items[a.Key]) > 0 && !navAreaWanted(areaOrder, a.Key) {
			continue
		}
		if l := truncAreaLabel(a.Label); l != "" {
			labels[a.Key] = l
		}
		for _, it := range a.Items {
			if accept(it) {
				addTo(a.Key, it)
			}
		}
	}
	for _, it := range in.Outside {
		if accept(it) {
			used[it] = true
			out.Outside = append(out.Outside, it)
		}
	}
	// Fehlende Schlüssel: in ihren Standardbereich; ohne Bereich nach „outside“.
	for _, d := range navDefs {
		if used[d.Key] {
			continue
		}
		if area := navAssignmentItemArea(d.Key); area != areaOutside && isArea[area] {
			addTo(area, d.Key)
			continue
		}
		used[d.Key] = true
		out.Outside = append(out.Outside, d.Key)
	}
	// Bereiche in der Reihenfolge des Eingangs, höchstens maxNavAreas.
	for _, k := range areaOrder {
		if len(out.Areas) >= maxNavAreas {
			continue // der Rest kommt in den Bereich seiner Vorgabe (schon gesetzt)
		}
		out.Areas = append(out.Areas, navAssignedArea{Key: k, Label: labels[k], Items: items[k]})
	}
	// Ein durch die Obergrenze weggefallener Bereich verliert seine Einträge nicht:
	// sie stehen dann in ihrem Standardbereich, der oben schon ergänzt wurde.
	sort.Strings(out.Outside)
	return out
}

// navAreaWanted: schon ein Eintrag für diesen Bereich gesammelt?
func navAreaWanted(order []string, key string) bool {
	for _, k := range order {
		if k == key {
			return true
		}
	}
	return false
}

// firmNavAssignment: Zuordnung der Firma, sonst die Vorgabe.
func (h *Handler) firmNavAssignment(ctx context.Context) navAssignment {
	if a, ok := decodeNavAssignment(h.appSetting(ctx, keyNavAssignment, "")); ok {
		return sanitizeNavAssignment(a)
	}
	return defaultNavAssignment()
}

// navAssignment: die wirksame Zuordnung (ein Benutzer ändert sie nicht).
func (h *Handler) navAssignment(ctx context.Context) navAssignment {
	return h.firmNavAssignment(ctx)
}

// saveNavAssignment: Zuordnung speichern (bereinigt, nie roh).
func (h *Handler) saveNavAssignment(ctx context.Context, a navAssignment) error {
	a = sanitizeNavAssignment(a)
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := h.setUpdateSetting(ctx, keyNavAssignment, string(b)); err != nil {
		return err
	}
	resetDefaultsCache()
	return nil
}

// resetNavAssignment: zurück auf die Vorgabe des PDH.
func (h *Handler) resetNavAssignment(ctx context.Context) error {
	if err := h.setUpdateSetting(ctx, keyNavAssignment, ""); err != nil {
		return err
	}
	resetDefaultsCache()
	return nil
}

// navAssignmentFromForm: Zuordnung aus dem Formular der Gestaltungsseite.
// Felder: area.<bereich> = Name, item.<schlüssel>.area = Bereich oder „outside“,
// item.<schlüssel>.pos = Position (1 = vorn). Unbekannte Angaben fallen bei
// sanitizeNavAssignment weg.
func navAssignmentFromForm(r *http.Request) navAssignment {
	type entry struct {
		item string
		pos  int
	}
	byArea := map[string][]entry{}
	var out navAssignment
	for _, d := range navDefs {
		area := strings.TrimSpace(r.FormValue("item." + d.Key + ".area"))
		if area == "" {
			continue
		}
		if area == areaOutside {
			out.Outside = append(out.Outside, d.Key)
			continue
		}
		pos := len(byArea[area]) + 1
		if n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("item." + d.Key + ".pos"))); err == nil && n > 0 {
			pos = n
		}
		byArea[area] = append(byArea[area], entry{item: d.Key, pos: pos})
	}
	// Bereiche in der Reihenfolge der Vorgabe (unbekannte Bereiche fallen weg).
	for _, key := range navAreaOrder() {
		list := byArea[key]
		if len(list) == 0 {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].pos < list[j].pos })
		a := navAssignedArea{Key: key, Label: truncAreaLabel(r.FormValue("area." + key))}
		for _, e := range list {
			a.Items = append(a.Items, e.item)
		}
		out.Areas = append(out.Areas, a)
	}
	return out
}

// NavAssignmentSaveWeb: POST /admin/gestaltung/zuordnen – Zuordnung der Firma speichern.
func (h *Handler) NavAssignmentSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	if err := h.saveNavAssignment(r.Context(), navAssignmentFromForm(r)); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/gestaltung?saved=map", http.StatusSeeOther)
}

// NavAssignmentResetWeb: POST /admin/gestaltung/zuordnen/reset – zurück auf die Vorgabe.
func (h *Handler) NavAssignmentResetWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := h.resetNavAssignment(r.Context()); err != nil {
		http.Error(w, "nicht gespeichert", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/gestaltung?saved=map", http.StatusSeeOther)
}
