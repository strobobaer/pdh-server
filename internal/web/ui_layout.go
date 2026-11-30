package web

import (
	"net/http"
	"sort"
	"strings"
)

// Seitenaufbau (0.82.95, Entwurf Vorlagen und Buchen 4.1): Liste der Seitenvorlagen,
// daneben Zweck, Tasten und alle Seiten, die sie nutzen – mit dem Bereich, in dem sie
// nach der Zuordnung der Firma stehen. Nur lesen; Recht system.ui_defaults.

type uiLayoutUse struct {
	Label, Area, Href, Kind string
	Link                    bool // Adresse ohne Platzhalter – direkt aufrufbar
}

type uiLayoutTpl struct {
	Key, Label, Purpose, Icon string
	Buttons                   []string
	Uses                      []uiLayoutUse
	Selected                  bool
}

type UILayoutData struct {
	BaseData
	Templates []uiLayoutTpl
	Sel       *uiLayoutTpl
	ListOnly  bool
	Total     int
}

// uiLayoutAreas: Name des Bereichs je Menüschlüssel nach der Zuordnung der Firma.
func uiLayoutAreas(b *BaseData, a navAssignment) map[string]string {
	out := map[string]string{}
	for _, ar := range a.Areas {
		label := ar.Label
		if label == "" {
			label = tr(b.Lang, navAreaDefaultLabel(ar.Key))
		}
		for _, k := range ar.Items {
			if prev, ok := out[k]; ok && prev != label { // geteilter Eintrag (z. B. Zeiterfassung)
				out[k] = prev + ", " + label
			} else {
				out[k] = label
			}
		}
	}
	for _, k := range a.Outside {
		out[k] = tr(b.Lang, "ohne Bereich")
	}
	return out
}

// uiLayoutTemplates: alle Vorlagen mit ihren Seiten, sortiert nach Bereich und Name.
func uiLayoutTemplates(b *BaseData, a navAssignment) []uiLayoutTpl {
	areas := uiLayoutAreas(b, a)
	areaOf := func(k string) string {
		if s, ok := areas[k]; ok {
			return s
		}
		return tr(b.Lang, "ohne Bereich")
	}
	// Verlinkt wird nur, was die Person im Menü auch sähe (Rechte wie navDef.show).
	visible := func(key string) bool {
		d, ok := navDefByKey(key)
		return ok && (b.navCan == nil || d.show(b))
	}
	uses := map[pageTemplate][]uiLayoutUse{}
	for _, d := range navDefs {
		t, ok := pageTemplateOf[d.Key]
		if !ok {
			continue
		}
		uses[t] = append(uses[t], uiLayoutUse{Label: tr(b.Lang, d.Label), Area: areaOf(d.Key), Href: d.Href,
			Kind: tr(b.Lang, "Menüeintrag"), Link: d.Href != "" && !strings.Contains(d.Href, "{") && visible(d.Key)})
	}
	for _, u := range pageExtraUses {
		area := tr(b.Lang, "Benutzermenü")
		if u.Parent != "" {
			area = areaOf(u.Parent)
		}
		uses[u.Tpl] = append(uses[u.Tpl], uiLayoutUse{Label: tr(b.Lang, u.Label), Area: area, Href: u.Href,
			// Weitere Seiten haben eigene Rechte – verlinkt nur, was allen offensteht (Benutzermenü).
			Kind: tr(b.Lang, "Weitere Seite"), Link: !strings.Contains(u.Href, "{") && u.Parent == ""})
	}
	out := make([]uiLayoutTpl, 0, len(pageTemplateDefs))
	for _, d := range pageTemplateDefs {
		us := uses[d.Key]
		sort.SliceStable(us, func(i, j int) bool {
			if us[i].Area != us[j].Area {
				return us[i].Area < us[j].Area
			}
			return us[i].Label < us[j].Label
		})
		btn := make([]string, len(d.Buttons))
		for i, s := range d.Buttons {
			btn[i] = tr(b.Lang, s)
		}
		out = append(out, uiLayoutTpl{Key: string(d.Key), Label: tr(b.Lang, d.Label), Purpose: tr(b.Lang, d.Purpose),
			Icon: d.Icon, Buttons: btn, Uses: us})
	}
	return out
}

// UILayoutPage: GET /admin/gestaltung/seitenaufbau – ?v=<Vorlage>, ?ansicht=liste.
func (h *Handler) UILayoutPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permUIDefaults) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := UILayoutData{BaseData: h.baseData(r, "ui-layout", "Seitenaufbau", "Seitenaufbau"), ListOnly: q.Get("ansicht") == "liste"}
	d.Templates = uiLayoutTemplates(&d.BaseData, h.navAssignment(r.Context()))
	sel := q.Get("v")
	for i := range d.Templates {
		d.Total += len(d.Templates[i].Uses)
		if d.Templates[i].Key == sel {
			d.Templates[i].Selected = true
			d.Sel = &d.Templates[i]
		}
	}
	if d.Sel == nil && !d.ListOnly && len(d.Templates) > 0 {
		d.Templates[0].Selected = true
		d.Sel = &d.Templates[0]
	}
	h.render(w, "ui_layout", d)
}
