package web

import (
	"html/template"
	"net/http"
)

// Bausteinkatalog (0.90.0 Teil 1): zeigt die Gestaltungswerte aus
// web/static/ui/tokens.css und die Grundbausteine der Oberfläche – nur ansehen.
// Dazu seit Paket A (Entwurf 12.3) die Karte „Menü zuordnen“: dort legt die
// Firma fest, in welchem Bereich eine Seite steht, wie der Bereich heißt und in
// welcher Reihenfolge die Einträge stehen (nav_assignment.go).

const permUIDefaults = "system.ui_defaults"

// navAssignItemView: eine Zeile der Karte „Menü zuordnen“.
type navAssignItemView struct {
	Key   string
	Label string
	Area  string
	Pos   int
}

// navAssignAreaView: ein Bereich mit seinen Einträgen.
type navAssignAreaView struct {
	Key, Label, DefaultLabel, Icon string
	Items                          []navAssignItemView
}

// navAssignOption: Auswahl eines Bereichs im Formular.
type navAssignOption struct {
	Value, Label string
}

// UICatalogData: die Seite braucht nur den Rahmen; Werte kommen live aus var(--…).
type UICatalogData struct {
	BaseData
	FirmFrame string // Firmenvorgabe des Rahmens: classic oder new (ui_frame.go)
	// Menü zuordnen (nav_assignment.go): Bereiche mit ihren Einträgen, die
	// Einträge ohne Bereich und die Auswahl aller Bereiche.
	NavAreas       []navAssignAreaView
	NavOutside     []navAssignItemView
	NavAreaOptions []navAssignOption
	NavSaved       bool // gerade gespeichert (?saved=map)
	// Startseite je Rolle (dashboard_roles.go).
	RoleDash    []roleDashRow
	RoleDashMsg string
	// Lesebereich (feed_columns.go): Zeilen je Spalte und Meldungen über den Link ohne Anmeldung
	FeedRows      int
	FeedRowsAll   []int
	FeedGuestLink bool
	FeedCanEdit   bool // Recht überall: die Vorgabe gilt für die ganze Firma
	FeedSaved     bool
	RoleDashErr   bool // Rollen nicht lesbar
	// Farbton für Erledigtes (done_tint.go)
	DoneTints []doneTintView
	Mark      saveMarkView
	MarkSaved bool
	DoneSaved bool
	// Bildschirmschoner (screensaver_settings.go); eigener Name, damit BaseData.Saver (pdh-boot) sichtbar bleibt.
	SaverCard saverCardData
	// Klänge (sounds.go)
	SoundCard soundCardData
}

// navAssignViews: Zuordnung für die Anzeige – je Zeile der Name des Eintrags in
// der Sprache des Benutzers und die Auswahl aller Bereiche.
func (h *Handler) navAssignViews(b *BaseData, asg navAssignment) (areas []navAssignAreaView, outsideItems []navAssignItemView, opts []navAssignOption) {
	label := func(key string) string {
		if d, ok := navDefByKey(key); ok {
			return tr(b.Lang, d.Label)
		}
		return key
	}
	for _, a := range asg.Areas {
		va := navAssignAreaView{Key: a.Key, Label: a.Label, DefaultLabel: navAreaDefaultLabel(a.Key),
			Icon: navAreaIcon(a.Key)}
		for i, k := range a.Items {
			va.Items = append(va.Items, navAssignItemView{Key: k, Label: label(k), Area: a.Key, Pos: i + 1})
		}
		areas = append(areas, va)
	}
	for i, k := range asg.Outside {
		outsideItems = append(outsideItems, navAssignItemView{Key: k, Label: label(k), Area: areaOutside, Pos: i + 1})
	}
	for _, k := range navAreaOrder() {
		opts = append(opts, navAssignOption{Value: k, Label: navAreaDefaultLabel(k)})
	}
	opts = append(opts, navAssignOption{Value: areaOutside,
		Label: "ohne Bereich (nur über Band, Strg+K oder Seitenleiste)"})
	return areas, outsideItems, opts
}

// uiToken: ein Gestaltungswert für die Anzeige. html/template lässt „--“ in
// style-Attributen nicht zu (sieht aus wie ein Kommentarende), deshalb baut der
// Code die Angabe als festen, vertrauenswürdigen Stil – kein Benutzerinhalt.
type uiToken struct {
	Name  string
	Style template.CSS
}

func uiTokenList(prop string, names ...string) []uiToken {
	out := make([]uiToken, len(names))
	for i, n := range names {
		out[i] = uiToken{Name: n, Style: template.CSS(prop + ":var(" + n + ")")}
	}
	return out
}

// Colors, Spaces, Sizes: die Werte aus tokens.css, die die Seite zeigt.
func (UICatalogData) Colors() []uiToken {
	return uiTokenList("background", "--bg", "--bg2", "--bg3", "--layer", "--text", "--muted", "--border", "--stroke",
		"--accent", "--ok", "--ok-soft", "--warn", "--warn-soft", "--err", "--err-soft", "--info", "--info-soft")
}

func (UICatalogData) Spaces() []uiToken {
	return uiTokenList("width", "--sp-1", "--sp-2", "--sp-3", "--sp-4", "--sp-6")
}

func (UICatalogData) Sizes() []uiToken {
	return uiTokenList("font-size", "--fs-xs", "--fs-sm", "--fs-md", "--fs-lg", "--fs-xl")
}

// UICatalogPage: GET /admin/gestaltung.
func (h *Handler) UICatalogPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d := UICatalogData{BaseData: h.baseData(r, "ui-catalog", "Gestaltung", "Gestaltung"),
		FirmFrame: h.firmUIFrame(r.Context()), NavSaved: r.URL.Query().Get("saved") == "map"}
	d.NavAreas, d.NavOutside, d.NavAreaOptions = h.navAssignViews(&d.BaseData, h.navAssignment(r.Context()))
	var ok bool
	d.RoleDash, ok = h.roleDashRows(r.Context())
	d.RoleDashErr = !ok
	d.RoleDashMsg = r.URL.Query().Get("rolle")
	d.FeedRows, d.FeedRowsAll = feedRowsResolve(0, h.feedFirmRows(r.Context())), feedRowsChoices
	d.FeedGuestLink, d.FeedSaved = h.feedGuestLinkOn(r.Context()), r.URL.Query().Get("saved") == "lesebereich"
	d.FeedCanEdit = h.hasPermEverywhere(r, permUIDefaults)
	d.DoneTints, d.DoneSaved = doneTintViews(), r.URL.Query().Get("saved") == "erledigt"
	d.Mark, d.MarkSaved = saveMarkFirmView(), r.URL.Query().Get("saved") == "speichertaste"
	d.SaverCard = h.saverCard(r)
	d.SoundCard = h.soundCard(r)
	h.render(w, "ui_catalog", d)
}
