package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Schnellstart je Bereich (0.82.83, Ziel des Anwenders vom 30.11.2026: „Symbolleisten
// mit Schnellstart-Funktionen, die für jeden Bereich eigens ausgewählt werden können“).
//
// Im Band „Start“ jedes Bereichs steht die Gruppe „Schnellstart“. Ihre Funktionen sind
// Neu-Arten („new:<Art>“, öffnen den Neu-anlegen-Assistenten) und Seiten
// („page:<Menüeintrag>“). Es gilt die eigene Auswahl des Benutzers für diesen Bereich
// (users.ui_areas, Feld quick), sonst die Vorgabe der Firma (app_settings
// defaults.quickstart, Recht system.ui_defaults), sonst die Vorgabe im Code. Rechte
// gehen immer vor: angezeigt wird nur, was die Person darf.

const (
	keyDefaultQuickstart = "defaults.quickstart"
	maxQuickItems        = 8 // so viele zeigt die Gruppe und wählt man aus
	// maxQuickStored: so viele werden je Bereich gespeichert – Platz für bis zu acht
	// Funktionen, für die gerade das Recht fehlt (sie bleiben neben acht sichtbaren
	// erhalten; wer noch mehr Rechte verliert, verliert die ältesten davon).
	maxQuickStored  = 16
	quickNewPrefix  = "new:"
	quickPagePrefix = "page:"
)

// quickDefaults: Vorgabe im Code je Bereich.
var quickDefaults = map[string][]string{
	"start":      {"new:fault", "new:ticket", "page:faults", "page:tickets"},
	"vorgaenge":  {"new:fault", "new:ticket", "new:task", "new:maintenance"},
	"anlagen":    {"new:fault", "page:infrastructure", "page:plantwatch"},
	"betriebsmittel": {"page:equipment-capture", "page:equipment", "page:equipment-readings", "page:equipment-deadlines"},
	"werkzeuge":  {"page:tooling-change", "page:tooling", "page:tooling-places", "page:tooling-parts", "page:tooling-sharpen", "page:tooling-stats"},
	"material":   {"page:inventory-book", "page:inventory", "page:storage", "page:purchases"},
	"labor":      {"page:lab-apply", "page:lab", "page:lab-plans"},
	"planung":    {"page:calendar", "page:shifts", "new:maintenance"},
	"wissen":     {"page:ms", "page:trainings"},
	"daten":      {"page:statistics", "page:import", "page:export"},
	"verwaltung": {"page:users", "page:roles", "page:core"},
}

// quickKnown: ist key eine bekannte Funktion (Neu-Art oder Menüeintrag)?
func quickKnown(key string) bool {
	switch {
	case strings.HasPrefix(key, quickNewPrefix):
		t := strings.TrimPrefix(key, quickNewPrefix)
		for _, a := range paletteActions {
			if a.Type == t {
				return true
			}
		}
	case strings.HasPrefix(key, quickPagePrefix):
		_, ok := navDefByKey(strings.TrimPrefix(key, quickPagePrefix))
		return ok
	}
	return false
}

func quickAreaKnown(area string) bool {
	for _, a := range navAreaDefs {
		if a.Key == area {
			return true
		}
	}
	return false
}

// sanitizeQuick: nur bekannte Bereiche und Funktionen, ohne Doppel, höchstens
// maxQuickStored je Bereich. Ein Bereich mit leerer Liste bleibt (= bewusst leer);
// fällt dagegen alles Gespeicherte weg (unbekannt geworden), gilt der Bereich als
// nicht gesetzt – sonst unterdrückte ein alter Wert die Vorgabe.
func sanitizeQuick(m map[string][]string) map[string][]string {
	if len(m) == 0 {
		return nil
	}
	out := map[string][]string{}
	for area, keys := range m {
		if !quickAreaKnown(area) {
			continue
		}
		seen := map[string]bool{}
		list := []string{}
		for _, k := range keys {
			k = strings.TrimSpace(k)
			if quickKnown(k) && !seen[k] && len(list) < maxQuickStored {
				seen[k] = true
				list = append(list, k)
			}
		}
		if len(keys) > 0 && len(list) == 0 {
			continue
		}
		out[area] = list
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// firmQuick: Vorgabe der Firma (leer = keine).
func (h *Handler) firmQuick(ctx context.Context) map[string][]string {
	var m map[string][]string
	if raw := h.getUpdateSetting(ctx, keyDefaultQuickstart, ""); raw != "" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	return sanitizeQuick(m)
}

// quickFor: geltende Auswahl eines Bereichs – eigene, sonst Firma, sonst Code.
// source nennt die Herkunft ("own", "firm", "code").
func quickFor(area string, own, firm map[string][]string) (keys []string, source string) {
	if k, ok := own[area]; ok {
		return k, "own"
	}
	if k, ok := firm[area]; ok {
		return k, "firm"
	}
	return quickDefaults[area], "code"
}

// quickNewIcon: Symbol je Neu-Art – das der Vorgangsart aus dem Register (recordIcon). Ist das Band
// eng, fallen die Beschriftungen weg; die Knöpfe müssen dann am Symbol erkennbar bleiben.
func quickNewIcon(t string) string {
	switch t {
	case "fault", "ticket", "task", "maintenance":
		return recordIcon(t)
	}
	return ""
}

// quickItem: Funktion als Knopf des Menübands, nur mit Recht (sonst ok=false).
func quickItem(b *BaseData, key string) (ribbonItem, bool) {
	can := func(p string) bool { return p == "" || (b.navCan != nil && b.navCan(p)) }
	switch {
	case strings.HasPrefix(key, quickNewPrefix):
		t := strings.TrimPrefix(key, quickNewPrefix)
		for _, a := range paletteActions {
			if a.Type == t && can(a.Perm) {
				icon := quickNewIcon(t)
				if icon == "" {
					icon = "ti-plus"
				}
				return ribbonItem{Key: "q-" + key, Label: tr(b.Lang, a.Label), Icon: icon, Action: "create", Arg: t}, true
			}
		}
	case strings.HasPrefix(key, quickPagePrefix):
		if d, ok := navDefByKey(strings.TrimPrefix(key, quickPagePrefix)); ok && b.navShown(d) {
			it := navItemFor(b, d)
			return ribbonItem{Key: "q-" + key, Label: it.Label, Icon: it.Icon, Href: it.Href, Blank: it.External}, true
		}
	}
	return ribbonItem{}, false
}

// quickGroup: Gruppe „Schnellstart“ im Band Start des aktuellen Bereichs. Am Terminal
// des Systembenutzers gilt nur die Vorgabe (kein Anpassen).
func quickGroup(b *BaseData) (ribbonGroup, bool) {
	area := b.Rail.Current
	if area == "" {
		return ribbonGroup{}, false
	}
	keys, _ := quickFor(area, b.quickOwn, b.quickFirm)
	g := ribbonGroup{Label: tr(b.Lang, "Schnellstart")}
	for _, k := range keys {
		if len(g.Items) >= maxQuickItems {
			break
		}
		if it, ok := quickItem(b, k); ok {
			g.Items = append(g.Items, it)
		}
	}
	if !b.IsSystemUser {
		g.Items = append(g.Items, ribbonItem{Key: "q-adjust", Label: tr(b.Lang, "Anpassen"), Icon: "ti-adjustments",
			Href: "/quickstart?bereich=" + url.QueryEscape(area), Tip: tr(b.Lang, "Schnellstart dieses Bereichs auswählen")})
	}
	return g, len(g.Items) > 0
}

// ── Seite „Schnellstart anpassen“ ───────────────────────────────────────────

type quickOption struct {
	Key, Label, Icon, Kind string
	On                     bool
	Pos                    int
}

type quickAreaTab struct {
	Key, Label string
	Selected   bool
}

// QuickstartData: GET /quickstart?bereich=&fuer=firma.
type QuickstartData struct {
	BaseData
	Area, AreaLabel string
	Firm            bool // Firmenvorgabe bearbeiten
	CanFirm         bool
	Source          string // own, firm, code
	Areas           []quickAreaTab
	Options         []quickOption
	Saved           bool
	Error           string
	Max             int
}

// optionBase: Grundlage der Auswahlliste. Die Firmenvorgabe gilt für alle, dort
// zählt nicht, welche Bereiche die bearbeitende Person ausgeblendet hat.
func (d *QuickstartData) optionBase() *BaseData {
	b := d.BaseData
	if d.Firm {
		b.areaOff, b.navOff = nil, nil
	}
	return &b
}

func quickAreaLabel(b *BaseData, area string) string {
	for _, a := range b.Rail.Areas {
		if a.Key == area {
			return a.Label
		}
	}
	for _, a := range navAreaDefs {
		if a.Key == area {
			return tr(b.Lang, a.Label)
		}
	}
	return area
}

// quickOptions: alle Funktionen, die die Person sehen darf – gewählte zuerst in ihrer
// Reihenfolge, dann die Neu-Arten, die Seiten dieses Bereichs und alle übrigen.
func quickOptions(b *BaseData, area string, chosen []string) []quickOption {
	pos := map[string]int{}
	for i, k := range chosen {
		pos[k] = i + 1
	}
	var opts []quickOption
	seen := map[string]bool{}
	add := func(key, kind string) {
		if seen[key] {
			return
		}
		if it, ok := quickItem(b, key); ok {
			seen[key] = true
			opts = append(opts, quickOption{Key: key, Label: it.Label, Icon: it.Icon, Kind: kind, On: pos[key] > 0, Pos: pos[key]})
		}
	}
	for _, a := range paletteActions {
		add(quickNewPrefix+a.Type, tr(b.Lang, "Neu anlegen"))
	}
	inArea := map[string]bool{}
	for _, a := range navAreaDefs {
		if a.Key == area {
			for _, k := range a.Items {
				inArea[k] = true
			}
		}
	}
	for _, d := range navDefs {
		if inArea[d.Key] {
			add(quickPagePrefix+d.Key, tr(b.Lang, "Seite dieses Bereichs"))
		}
	}
	for _, d := range navDefs {
		if !inArea[d.Key] {
			add(quickPagePrefix+d.Key, tr(b.Lang, "Weitere Seite"))
		}
	}
	sort.SliceStable(opts, func(i, j int) bool {
		a, c := opts[i], opts[j]
		if a.On != c.On {
			return a.On
		}
		return a.On && a.Pos < c.Pos
	})
	return opts
}

// QuickstartPage: GET /quickstart – Schnellstart eines Bereichs auswählen.
func (h *Handler) QuickstartPage(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	q := r.URL.Query()
	area := q.Get("bereich")
	if !quickAreaKnown(area) {
		area = "start"
	}
	d := QuickstartData{BaseData: h.baseData(r, "quickstart", "Schnellstart anpassen", "Schnellstart anpassen"),
		CanFirm: h.hasPerm(r, permUIDefaults), Saved: q.Get("gespeichert") == "1", Error: q.Get("fehler"), Max: maxQuickItems}
	d.Firm = q.Get("fuer") == "firma" && d.CanFirm
	if d.areaOff[area] && !d.Firm { // ausgeblendeter Bereich: die eigene Auswahl gibt es dort nicht
		area = areaAlways
	}
	d.Area = area
	if u.IsSystemUser && !d.Firm {
		http.Error(w, "am Terminal gilt die Vorgabe der Firma", http.StatusForbidden)
		return
	}
	d.AreaLabel = quickAreaLabel(&d.BaseData, area)
	own := h.ownQuick(r.Context(), u.ID)
	firm := h.firmQuick(r.Context())
	var keys []string
	if d.Firm {
		keys, d.Source = quickFor(area, nil, firm)
	} else {
		keys, d.Source = quickFor(area, own, firm)
	}
	for _, a := range navAreaDefs {
		if d.areaOff[a.Key] && !d.Firm { // die Firmenvorgabe gilt für alle, dort jeder Bereich
			continue
		}
		d.Areas = append(d.Areas, quickAreaTab{Key: a.Key, Label: quickAreaLabel(&d.BaseData, a.Key), Selected: a.Key == area})
	}
	d.Options = quickOptions(d.optionBase(), area, keys)
	h.render(w, "quickstart", d)
}

// ownQuick: eigene Auswahl (alle Bereiche) aus users.ui_areas.
func (h *Handler) ownQuick(ctx context.Context, uid string) map[string][]string {
	if uid == "" {
		return nil
	}
	return h.ownAreaPrefs(ctx, uid).Quick
}

// quickFromForm: angekreuzte Funktionen (q) in der Reihenfolge ihrer Platznummer
// (pos_<Schlüssel>; ohne Nummer hinten, in der Reihenfolge des Formulars).
func quickFromForm(r *http.Request) []string {
	type sel struct {
		key      string
		pos, idx int
	}
	var list []sel
	for i, k := range r.Form["q"] {
		p, err := strconv.Atoi(strings.TrimSpace(r.FormValue("pos_" + k)))
		if err != nil || p <= 0 {
			p = 1 << 20
		}
		list = append(list, sel{k, p, i})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].pos != list[j].pos {
			return list[i].pos < list[j].pos
		}
		return list[i].idx < list[j].idx
	})
	out := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, s := range list {
		if !seen[s.key] {
			seen[s.key] = true
			out = append(out, s.key)
		}
	}
	return out
}

// QuickstartSaveWeb: POST /quickstart – eigene Auswahl oder (fuer=firma, Recht
// system.ui_defaults) die Vorgabe der Firma speichern; zuruecksetzen=1 löscht die
// Auswahl dieses Bereichs (eigene → Firma, Firma → Vorgabe des PDH).
func (h *Handler) QuickstartSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	area := r.FormValue("bereich")
	if !quickAreaKnown(area) {
		http.Error(w, "unbekannter Bereich", http.StatusBadRequest)
		return
	}
	firm := r.FormValue("fuer") == "firma"
	back := "/quickstart?bereich=" + url.QueryEscape(area)
	if firm {
		back += "&fuer=firma"
	}
	if firm && !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !firm && u.IsSystemUser {
		http.Error(w, "am Terminal gilt die Vorgabe der Firma", http.StatusForbidden)
		return
	}
	reset := r.FormValue("zuruecksetzen") == "1"
	chosen := quickFromForm(r)
	for _, k := range chosen {
		if !quickKnown(k) {
			http.Redirect(w, r, back+"&fehler="+url.QueryEscape("Unbekannte Funktion"), http.StatusSeeOther)
			return
		}
	}
	if len(chosen) > maxQuickItems && !reset {
		http.Redirect(w, r, back+"&fehler="+url.QueryEscape("Höchstens "+strconv.Itoa(maxQuickItems)+" Funktionen je Bereich"), http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	// Angezeigt waren nur Funktionen mit Recht (Feld shown); nur sie konnte die
	// Person abwählen. Alles andere Gespeicherte bleibt erhalten.
	shown := map[string]bool{}
	for _, k := range r.Form["shown"] {
		shown[k] = true
	}
	visible := func(k string) bool { return shown[k] }
	var err error
	if firm {
		m := h.firmQuick(ctx)
		if m == nil {
			m = map[string][]string{}
		}
		if reset {
			delete(m, area)
		} else {
			m[area] = keepHiddenQuick(m[area], chosen, visible)
		}
		val := ""
		if m = sanitizeQuick(m); len(m) > 0 {
			b, _ := json.Marshal(m)
			val = string(b)
		}
		err = h.setUpdateSetting(ctx, keyDefaultQuickstart, val)
	} else {
		err = h.updateOwnQuick(ctx, u.ID, func(m map[string][]string) {
			if reset {
				delete(m, area)
			} else {
				m[area] = keepHiddenQuick(m[area], chosen, visible)
			}
		})
	}
	if err != nil {
		http.Redirect(w, r, back+"&fehler="+url.QueryEscape("Nicht gespeichert"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&gespeichert=1", http.StatusSeeOther)
}

// updateOwnQuick ändert nur die eigene Schnellstart-Auswahl (Feld quick in
// users.ui_areas) – Favoriten und Reihenfolge der Bereiche bleiben unberührt, auch
// wenn sie gleichzeitig in einem anderen Fenster geändert werden: gelesen wird unter
// Zeilensperre, geschrieben nur der Schlüssel quick.
func (h *Handler) updateOwnQuick(ctx context.Context, uid string, mutate func(map[string][]string)) error {
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		if p.Quick == nil {
			p.Quick = map[string][]string{}
		}
		mutate(p.Quick)
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT COALESCE(ui_areas->'quick', 'null'::jsonb)::text FROM users WHERE id = $1::uuid FOR UPDATE`,
		uid).Scan(&raw); err != nil {
		return err
	}
	var m map[string][]string
	_ = json.Unmarshal(raw, &m)
	if m = sanitizeQuick(m); m == nil {
		m = map[string][]string{}
	}
	mutate(m)
	m = sanitizeQuick(m)
	if len(m) == 0 {
		_, err = tx.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'quick', '{}'::jsonb) WHERE id = $1::uuid`, uid)
	} else {
		b, _ := json.Marshal(m)
		_, err = tx.Exec(ctx, `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{quick}', $2::jsonb) WHERE id = $1::uuid`, uid, string(b))
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// keepHiddenQuick: die neue Auswahl, dahinter gespeicherte Funktionen, die die Person
// gerade nicht sieht (Recht fehlt) – sie kommen zurück, wenn das Recht wiederkommt.
func keepHiddenQuick(stored, chosen []string, visible func(string) bool) []string {
	out := append([]string{}, chosen...)
	in := map[string]bool{}
	for _, k := range chosen {
		in[k] = true
	}
	for _, k := range stored {
		if !in[k] && !visible(k) {
			out = append(out, k)
		}
	}
	return out
}

// ── Widget „Schnellstart“ (0.82.86) ─────────────────────────────────────────

// quickAreaChoice: Bereich zur Auswahl im Widget (Name auf Deutsch; die Vorlage übersetzt).
type quickAreaChoice struct{ Key, Label string }

func quickAreaChoices() []quickAreaChoice {
	out := make([]quickAreaChoice, 0, len(navAreaDefs))
	for _, a := range navAreaDefs {
		out = append(out, quickAreaChoice{a.Key, a.Label})
	}
	return out
}

// quickNewURL: Ziel einer Neu-Art ohne JavaScript (der Neu-anlegen-Assistent fängt
// data-create ab und öffnet sich stattdessen).
var quickNewURL = map[string]string{"fault": "/faults?create=fault", "ticket": "/tickets?create=ticket",
	"task": "/tasks?create=task", "maintenance": "/maintenance?create=maintenance"}

// loadQuickstartTiles: die geltende Schnellstart-Auswahl des gewählten Bereichs (eigene,
// sonst Firma, sonst Code) als Kacheln – mit den Rechten der betrachtenden Person.
// Seiten, deren Sichtbarkeit an Merkmalen des Rahmens hängt, fehlen hier eher, als
// dass sie zu viel zeigen (geprüft wird nur über die Rechte).
func loadQuickstartTiles(h *Handler, ctx context.Context, uid string, w WidgetInstance, can func(string) bool) (any, error) {
	area := "start"
	if a := w.Config["area"]; quickAreaKnown(a) {
		area = a
	}
	keys, _ := quickFor(area, h.ownQuick(ctx, uid), h.firmQuick(ctx))
	b, _ := ctx.Value(quickBaseKey{}).(*BaseData)
	if b == nil {
		// Ohne Rahmen-Daten (Aufruf ohne Widget-Endpunkt): keine Seite, nur die
		// Prüfung über die Rechte – Merkmale des Rahmens sind dann falsch, Einträge
		// fehlen eher, als dass sie zu viel zeigen (alle navDef.show fragen positiv).
		var only BaseData
		only.Lang, only.navCan = ctxLang(ctx), can
		h.setAreaVisibility(ctx, &only, can)
		b = &only
	}
	var out []quickAction
	for _, k := range keys {
		if len(out) >= maxQuickItems {
			break
		}
		it, ok := quickItem(b, k)
		if !ok {
			continue
		}
		qa := quickAction{Name: it.Label, Icon: it.Icon, URL: it.Href, Color: "accent"}
		if it.Action == "create" {
			qa.Create, qa.URL = it.Arg, quickNewURL[it.Arg]
			if qa.URL == "" {
				qa.URL = "/assignments/new"
			}
		}
		out = append(out, qa)
	}
	return quickTiles{Items: out, Area: area}, nil
}

// quickBaseKey: Kontext-Schlüssel für die Rahmen-Daten der Anfrage (Widget-Endpunkt).
type quickBaseKey struct{}

// quickTiles: Daten des Widgets (Kacheln und der Bereich für „Anpassen“).
type quickTiles struct {
	Items []quickAction
	Area  string
}
