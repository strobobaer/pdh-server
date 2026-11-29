package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Menü zuordnen (Entwurf 12.3/13.2): Regeln der Zuordnung und ihre Wirkung auf
// die Bereichsleiste.

// zaehleZuordnung: wie oft ein Menüschlüssel in der Zuordnung steht.
func zaehleZuordnung(a navAssignment) map[string]int {
	n := map[string]int{}
	for _, area := range a.Areas {
		for _, k := range area.Items {
			n[k]++
		}
	}
	for _, k := range a.Outside {
		n[k]++
	}
	return n
}

func bereichMit(a navAssignment, key string) (navAssignedArea, bool) {
	for _, area := range a.Areas {
		if area.Key == key {
			return area, true
		}
	}
	return navAssignedArea{}, false
}

func enthaelt(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// Die Vorgabe deckt jeden Menüeintrag genau einmal ab – geteilte Einträge
// (Zeiterfassung in Start und Planung) einmal je Bereich.
func TestNavAssignmentDefaults(t *testing.T) {
	a := defaultNavAssignment()
	n := zaehleZuordnung(a)
	for _, d := range navDefs {
		want := 1
		if navSharedItems[d.Key] {
			want = 2 // in zwei Bereichen der Vorgabe
		}
		if n[d.Key] != want {
			t.Errorf("%s steht %d-mal in der Vorgabe, erwartet %d", d.Key, n[d.Key], want)
		}
	}
	// Jeder Bereich der Vorgabe kommt vor.
	for _, k := range navAreaOrder() {
		if _, ok := bereichMit(a, k); !ok {
			t.Errorf("Bereich %s fehlt in der Vorgabe", k)
		}
	}
	// Aufräumen prüft dasselbe noch einmal.
	if got := zaehleZuordnung(sanitizeNavAssignment(a)); len(got) != len(n) {
		t.Errorf("bereinigt %d Schlüssel, vorher %d", len(got), len(n))
	}
}

func TestSanitizeNavAssignment(t *testing.T) {
	lang := strings.Repeat("x", 60)
	a := sanitizeNavAssignment(navAssignment{
		Areas: []navAssignedArea{
			{Key: "gibt-es-nicht", Items: []string{"faults"}},                       // unbekannter Bereich
			{Key: "material", Label: lang, Items: []string{"faults", "gibtsnicht"}}, // bekannter Bereich, unbekannter Eintrag
			{Key: "vorgaenge", Items: []string{"faults"}},                           // Doppel: faults steht schon
			{Key: "planung", Label: "  Werkstatt  ", Items: []string{"time"}},
			{Key: "start", Items: []string{"time"}}, // geteilt: darf ein zweites Mal
		},
		Outside: []string{"chat", "unbekannt", "chat"},
	})
	if _, ok := bereichMit(a, "gibt-es-nicht"); ok {
		t.Error("unbekannter Bereich übernommen")
	}
	material, ok := bereichMit(a, "material")
	if !ok {
		t.Fatal("Bereich Material fehlt")
	}
	if len([]rune(material.Label)) != maxNavAreaLabelLen {
		t.Errorf("Name nicht auf %d Zeichen gekürzt: %q", maxNavAreaLabelLen, material.Label)
	}
	if enthaelt(material.Items, "gibtsnicht") {
		t.Error("unbekannter Menüschlüssel übernommen")
	}
	if !enthaelt(material.Items, "faults") {
		t.Error("Störungen nicht im Bereich Material")
	}
	vorg, ok := bereichMit(a, "vorgaenge")
	if !ok {
		t.Fatal("Bereich Vorgänge fehlt")
	}
	for _, k := range vorg.Items {
		if k == "faults" {
			t.Error("Störungen stehen doppelt (Material und Vorgänge)")
		}
	}
	planung, ok := bereichMit(a, "planung")
	if !ok || planung.Label != "Werkstatt" {
		t.Errorf("Name des Bereichs nicht übernommen: %+v", planung)
	}
	// Fehlende Schlüssel kommen in ihren Standardbereich.
	if !enthaelt(vorg.Items, "tickets") {
		t.Error("Ticket fehlt: fehlende Einträge nicht ergänzt")
	}
	// „outside“: nur bekannte, ohne Doppel.
	if len(a.Outside) == 0 || !enthaelt(a.Outside, "chat") {
		t.Errorf("Chat fehlt außerhalb der Bereiche: %v", a.Outside)
	}
	if enthaelt(a.Outside, "unbekannt") {
		t.Error("unbekannter Eintrag außerhalb übernommen")
	}
	doppelt := 0
	for _, k := range a.Outside {
		if k == "chat" {
			doppelt++
		}
	}
	if doppelt != 1 {
		t.Errorf("Chat %d-mal außerhalb", doppelt)
	}
	// Jeder Menüeintrag steht danach genau einmal (oder bei geteilten öfter).
	n := zaehleZuordnung(a)
	for _, d := range navDefs {
		if n[d.Key] == 0 {
			t.Errorf("%s fehlt nach dem Aufräumen", d.Key)
		}
	}
}

// Ein verschobener Eintrag erscheint im neuen Bereich und nicht mehr im alten –
// sichtbar bleibt er nur mit Recht.
func TestNavAssignmentMovesEntry(t *testing.T) {
	asg := sanitizeNavAssignment(navAssignment{Areas: []navAssignedArea{
		{Key: "vorgaenge", Items: []string{"tickets"}},
		{Key: "material", Items: []string{"faults"}},
	}})
	b := &BaseData{Page: "faults", navCan: func(string) bool { return true }}
	v := buildAreasAssigned(b, uiAreaPrefs{}, "", asg)
	var material, vorgaenge navArea
	for _, a := range v.Areas {
		switch a.Key {
		case "material":
			material = a
		case "vorgaenge":
			vorgaenge = a
		}
	}
	if material.Key == "" || vorgaenge.Key == "" {
		t.Fatal("Bereiche Material/Vorgänge fehlen")
	}
	if !hatEintrag(material, "faults") {
		t.Error("Störungen fehlen im Bereich Material")
	}
	if hatEintrag(vorgaenge, "faults") {
		t.Error("Störungen stehen weiter im Bereich Vorgänge")
	}
	if v.Current != "material" {
		t.Errorf("Bereich der Seite ist %q, erwartet material", v.Current)
	}

	// Ohne Recht: nirgends sichtbar.
	b.navCan = func(string) bool { return false }
	for _, a := range buildAreasAssigned(b, uiAreaPrefs{}, "", asg).Areas {
		if hatEintrag(a, "faults") {
			t.Errorf("Störungen ohne Recht im Bereich %s sichtbar", a.Key)
		}
	}
}

func hatEintrag(a navArea, page string) bool {
	for _, it := range a.Items {
		if it.Page == page {
			return true
		}
	}
	return false
}

func TestNavAssignmentRenamesArea(t *testing.T) {
	asg := sanitizeNavAssignment(navAssignment{Areas: []navAssignedArea{
		{Key: "start", Label: "Werkstatt", Items: []string{"dashboard"}},
	}})
	b := &BaseData{Page: "dashboard", navCan: func(string) bool { return true }}
	v := buildAreasAssigned(b, uiAreaPrefs{}, "", asg)
	for _, a := range v.Areas {
		if a.Key == "start" {
			if a.Label != "Werkstatt" {
				t.Errorf("Name %q, erwartet Werkstatt", a.Label)
			}
			if a.Icon == "" {
				t.Error("Symbol fehlt")
			}
			return
		}
	}
	t.Fatal("Bereich Start fehlt")
}

// zuordnungsFormular: Formular der Gestaltungsseite für einen Test bauen.
func zuordnungsFormular(werte map[string]string) *http.Request {
	f := url.Values{}
	for k, v := range werte {
		f.Set(k, v)
	}
	r := httptest.NewRequest(http.MethodPost, "/admin/gestaltung/zuordnen", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestNavAssignmentSaveWeb(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	// Ohne Recht: abgelehnt.
	r := zuordnungsFormular(nil)
	w := httptest.NewRecorder()
	h.NavAssignmentSaveWeb(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht %d, erwartet 403", w.Code)
	}

	h.hasPermHook = func(*http.Request, string) bool { return true }
	r = zuordnungsFormular(map[string]string{
		"area.material":       "Lager & Teile",
		"item.faults.area":    "material",
		"item.faults.pos":     "1",
		"item.tickets.area":   "vorgaenge",
		"item.tickets.pos":    "2",
		"item.chat.area":      areaOutside,
		"item.unbekannt.area": "material",
	})
	w = httptest.NewRecorder()
	h.NavAssignmentSaveWeb(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Speichern %d, erwartet 303 (%s)", w.Code, w.Body.String())
	}
	asg := gespeicherteZuordnung(h)
	if area, ok := bereichMit(asg, "material"); !ok || area.Label != "Lager & Teile" {
		t.Errorf("Name nicht gespeichert: %+v", area)
	}
	if area, ok := bereichMit(asg, "material"); ok && !enthaelt(area.Items, "faults") {
		t.Error("Störungen nicht im Bereich Material gespeichert")
	}
	if area, ok := bereichMit(asg, "vorgaenge"); ok {
		if enthaelt(area.Items, "faults") {
			t.Error("Störungen zusätzlich in Vorgänge")
		}
		if n := indexOf(area.Items, "tickets"); n < 0 {
			t.Error("Ticket fehlt in Vorgänge")
		}
	}
	// Fehlende Einträge werden ergänzt, nicht verworfen.
	if n := zaehleZuordnung(asg); n["dashboard"] == 0 || n["users"] == 0 {
		t.Error("nicht gesendete Menüeinträge fehlen nach dem Speichern")
	}

	// Zurücksetzen: wieder die Vorgabe.
	w = httptest.NewRecorder()
	h.NavAssignmentResetWeb(w, httptest.NewRequest(http.MethodPost, "/admin/gestaltung/zuordnen/reset", nil))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Zurücksetzen %d, erwartet 303", w.Code)
	}
	got := gespeicherteZuordnung(h)
	if len(got.Areas) != len(navAreaDefs) {
		t.Errorf("nach dem Zurücksetzen %d Bereiche, erwartet %d", len(got.Areas), len(navAreaDefs))
	}
	if area, _ := bereichMit(got, "material"); area.Label != "" {
		t.Errorf("Name nach dem Zurücksetzen noch gesetzt: %q", area.Label)
	}
}

// gespeicherteZuordnung: der gespeicherte Stand ohne Datenbank; ist nichts
// gespeichert, gilt die Vorgabe.
func gespeicherteZuordnung(h *Handler) navAssignment {
	asg, ok := decodeNavAssignment(h.getUpdateSetting(context.Background(), keyNavAssignment, ""))
	if !ok {
		return defaultNavAssignment()
	}
	return sanitizeNavAssignment(asg)
}

func indexOf(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}
