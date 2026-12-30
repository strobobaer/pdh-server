package web

// Vorlage und Größe eines Druckauftrags: Die Auswahl gilt für Browser-Druck, Netzwerk-,
// Zebra- und Dymo-Drucker gleich. Ohne passende Vorlage bleibt die mitgelieferte Gestaltung.

import (
	"context"
	"net/url"
)

const labelStdSize = "62x29"

// labelKindChoice: Auswahlfeld „Vorlage“ einer Art in der Druckansicht.
type labelKindChoice struct {
	Kind, Label, Param, Selected string // Selected: "" = automatisch, "std" = mitgeliefert, sonst ID
	Options                      []labelTemplate
}

// labelLayouts: gestaltetes Layout je Art (fehlt = mitgelieferte Gestaltung).
type labelLayouts map[string]*labelLayout

func (m labelLayouts) of(it labelItem) *labelLayout { return m[it.labelKind()] }

type labelJob struct {
	Size     labelSize
	SizeSel  string // Wert des Größenfelds: "" = „wie Vorlage“
	Layouts  labelLayouts
	Choices  []labelKindChoice
	Template string // ID der ersten benutzten Vorlage (Verweis in den Designer)
	// Used: je Art die benutzte Vorlage (für den Verwendungsvermerk beim Drucken)
	Used map[string]*labelTemplate
}

// labelKind: Art der Vorlage, die für dieses Etikett gilt.
func (it labelItem) labelKind() string {
	switch {
	case it.Kind != "":
		return it.Kind
	case it.Asset:
		return "asset"
	}
	return "part"
}

// labelTplParam: Name des Parameters je Art (Anlagen und IT können gemeinsam gedruckt werden).
func labelTplParam(kind string) string {
	if kind == "part" || kind == "kanban" {
		return "tpl"
	}
	return "tpl_" + kind
}

func labelKindsOf(items []labelItem) []string {
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.labelKind()] = true
	}
	var out []string
	for _, k := range labelKinds {
		if seen[k.Key] {
			out = append(out, k.Key)
		}
	}
	return out
}

// buildLabelJob: templates je Art (in der Reihenfolge von kinds) und die Angaben der Anfrage
// (size, tpl bzw. tpl_asset/tpl_it/tpl_tool) ergeben Größe und Layouts. Eine gewählte Größe geht vor;
// sonst bestimmt die erste benutzte Vorlage die Größe, weitere werden umgerechnet.
func buildLabelJob(kinds []string, templates map[string][]labelTemplate, q url.Values) labelJob {
	explicit := q.Get("size")
	if explicit != "" {
		explicit = labelSizeByKey(explicit).Key
	}
	want := explicit
	if want == "" {
		want = labelStdSize
	}
	job := labelJob{Size: labelSizeByKey(want), SizeSel: explicit, Layouts: labelLayouts{}}
	var used []struct {
		kind string
		t    *labelTemplate
	}
	for _, k := range kinds {
		list := templates[k]
		if len(list) == 0 {
			continue
		}
		sel := q.Get(labelTplParam(k))
		t := resolveLabelChoice(list, k, sel, want)
		job.Choices = append(job.Choices, labelKindChoice{Kind: k, Label: labelKindLabel(k), Param: labelTplParam(k), Selected: sel, Options: list})
		if t != nil {
			used = append(used, struct {
				kind string
				t    *labelTemplate
			}{k, t})
		}
	}
	if len(used) > 0 {
		job.Template = used[0].t.ID
		if explicit == "" {
			job.Size = used[0].t.Size()
		}
		job.Used = map[string]*labelTemplate{}
		for _, u := range used {
			l := u.t.LayoutFor(job.Size)
			job.Layouts[u.kind] = &l
			job.Used[u.kind] = u.t
		}
	}
	if job.Size.upright() { // die mitgelieferte Gestaltung ist quer aufgebaut; hochkant gilt das Ausgangslayout der Art
		for _, k := range kinds {
			if job.Layouts[k] == nil {
				l := defaultKindLayout(k, job.Size)
				job.Layouts[k] = &l
			}
		}
	}
	for k, l := range job.Layouts {
		if t, ok := labelPrintText(q, k); ok && labelImages(k) && l != nil {
			l.setText(t)
		}
	}
	if len(used) == 0 && job.SizeSel == "" {
		job.SizeSel = job.Size.Key
	}
	return job
}

// labelJobFor lädt die Vorlagen der vorkommenden Arten und baut den Auftrag.
func (h *Handler) labelJobFor(ctx context.Context, items []labelItem, q url.Values) labelJob {
	kinds := labelKindsOf(items)
	templates := map[string][]labelTemplate{}
	for _, k := range kinds {
		list, err := h.listLabelTemplates(ctx, k)
		if err != nil {
			componentLog("etiketten").Error().Err(err).Str("art", k).Msg("vorlagen für den druck")
			continue
		}
		templates[k] = list
	}
	job := buildLabelJob(kinds, templates, q)
	h.dropForeignImages(ctx, &job)
	return job
}

// applyLayouts: Felder nach der Vorlage je Etikett (Browser-Druck).
func (m labelLayouts) apply(items []labelItem, logo string) {
	for i := range items {
		items[i].Parts = nil
		if l := m.of(items[i]); l != nil {
			items[i].Parts = l.parts(items[i], logo)
		}
	}
}

// allDesigned: jedes Etikett kommt aus einer Vorlage.
func (m labelLayouts) allDesigned(items []labelItem) bool {
	for _, it := range items {
		if m.of(it) == nil {
			return false
		}
	}
	return len(items) > 0
}
