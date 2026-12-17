package web

// Managementsysteme im neuen Rahmen (0.90.0 Paket 5b, Bereich Wissen): links der Baum
// System → Dokumentart → Dokument, Mitte Liste bzw. Dokument, Funktionen im Menüband (Neues
// Dokument, Systeme, Zurückgezogen). Sicht wie die Liste: Lesende sehen nur Freigegebenes.

import (
	"context"
	"net/http"
	"net/url"
)

// msTreeInput: Eingaben des Baums. Docs = Dokumente der gewählten Ansicht (Art und Sicht schon
// gefiltert, System und Suche nicht); Type: gewählte Art ("" = alle, dann mit Art-Ebene).
type msTreeInput struct {
	Systems                 []msSystem
	Docs                    []msDocRow
	Type, View, System, Sel string
	Lang                    string
}

// msViewKeeps: gehört das Dokument zur Ansicht der Liste (?view=)?
func msViewKeeps(view string, doc msDocRow) bool {
	switch view {
	case "read":
		return doc.ReadPending
	case "review":
		return doc.Open == "review"
	case "draft":
		return doc.Open == "draft"
	case "due":
		return doc.ReviewDue
	case "withdrawn":
		return doc.Withdrawn
	default:
		return !doc.Withdrawn
	}
}

// msListLink: Adresse der Liste mit Art, Ansicht und System.
func msListLink(typ, view, system string) string {
	q := url.Values{}
	if typ != "" {
		q.Set("type", typ)
	}
	if view != "" {
		q.Set("view", view)
	}
	if system != "" {
		q.Set("system", system)
	}
	if s := q.Encode(); s != "" {
		return "/ms?" + s
	}
	return "/ms"
}

// buildMSTree: je System (Reihenfolge der Systeme) die Arten (Reihenfolge msTypes) mit ihren
// Dokumenten; ist eine Art gewählt, hängen die Dokumente direkt am System.
func buildMSTree(in msTreeInput) treeView {
	lang := in.Lang
	bySys := map[string][]msDocRow{}
	for _, d := range in.Docs {
		bySys[d.SystemCode] = append(bySys[d.SystemCode], d)
	}
	leaf := func(d msDocRow) treeLeaf {
		l := treeLeaf{ID: d.ID, Title: d.No + " " + d.Title, URL: "/ms/" + url.PathEscape(d.ID), Icon: d.Icon, IconTone: "muted",
			Active: d.ID == in.Sel}
		if d.Version > 0 {
			l.Note = "v" + itoa(d.Version)
		}
		switch {
		case d.Withdrawn:
			l.StatusLabel, l.StatusTone = tr(lang, "zurückgezogen"), "muted"
		case d.ReviewDue:
			l.StatusLabel, l.StatusTone = tr(lang, "Überprüfung fällig"), "err"
			l.Overdue = true
		case d.ReadPending:
			l.StatusLabel, l.StatusTone = tr(lang, "zu lesen"), "warn"
		case d.OpenLabel != "":
			l.StatusLabel, l.StatusTone = tr(lang, d.OpenLabel), "accent"
		}
		return l
	}
	var groups []areaGroup
	add := func(code, name string) {
		docs := bySys[code]
		delete(bySys, code)
		if len(docs) == 0 {
			return
		}
		sid := "s:" + code
		g := areaGroup{ID: sid, Name: name, Icon: "ti-certificate-2", URL: msListLink(in.Type, in.View, code)}
		if in.Type != "" {
			for _, d := range docs {
				g.Leaves = append(g.Leaves, leaf(d))
			}
			groups = append(groups, g)
			return
		}
		groups = append(groups, g)
		for _, t := range msTypes {
			tg := areaGroup{ID: sid + ":" + t.Key, ParentID: sid, Name: tr(lang, t.Plural), Icon: t.Icon, URL: msListLink(t.Key, in.View, code)}
			for _, d := range docs {
				if d.Type == t.Key {
					tg.Leaves = append(tg.Leaves, leaf(d))
				}
			}
			if len(tg.Leaves) > 0 {
				groups = append(groups, tg)
			}
		}
	}
	for _, s := range in.Systems {
		add(s.Code, s.Code+" – "+s.Name)
	}
	for _, d := range in.Docs { // Systeme, die nicht (mehr) aktiv sind, in Reihenfolge der Dokumente
		if _, ok := bySys[d.SystemCode]; ok {
			add(d.SystemCode, d.SystemCode+" – "+d.SystemName)
		}
	}
	sel := ""
	if in.System != "" {
		sel = "s:" + in.System
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelNode: sel, SelLeaf: in.Sel})
}

// msViewChips: Ansichten im Baumkopf (wie die Kennzahlen der Liste).
func msViewChips(lang string, d *MSListData) []workChip {
	c := func(key, label string, n int) workChip {
		return workChip{Key: key, Label: tr(lang, label), URL: msListLink(d.Type, key, ""), Count: n, Active: d.View == key}
	}
	out := []workChip{c("", "Gültig", d.CountReleased), c("read", "Von mir zu lesen", d.CountRead)}
	if d.CanEdit || d.CanApprove {
		out = append(out, c("review", "In Prüfung", d.CountReview), c("draft", "Entwürfe", d.CountDraft),
			c("due", "Überprüfung fällig", d.CountDue), c("withdrawn", "Zurückgezogen", -1))
	}
	return out
}

// attachMSFrame: Baum und Menüband der Managementsystem-Seiten (nur neuer Rahmen). docs: Dokumente
// der Ansicht (siehe msTreeInput); sel: Dokument der Detailseite.
func (h *Handler) attachMSFrame(r *http.Request, b *BaseData, d *MSListData, docs []msDocRow, sel string) {
	if b == nil || !b.NewFrame {
		return
	}
	f := &areaFrame{Key: "ms", Acts: msPageActs(r, b, d, sel != "")}
	if areaTreeWanted(r, b) {
		view := "tree"
		if sel != "" {
			view = "detail"
		} else if d.System != "" || d.Query != "" || d.View != "" {
			view = "list"
		}
		v := buildMSTree(msTreeInput{Systems: d.Systems, Docs: docs, Type: d.Type, View: d.View, System: d.System, Sel: sel, Lang: b.Lang})
		root := tr(b.Lang, "Alle Dokumente")
		if d.TypeInfo != nil {
			root = tr(b.Lang, d.TypeInfo.Plural)
		}
		areaTreeHead(&v, "ms", "/ms", tr(b.Lang, "Dokumente"), root, "ti-certificate-2", msListLink(d.Type, d.View, ""), view)
		v.BackURL = msListLink(d.Type, d.View, "")
		if sel == "" {
			v.Chips = msViewChips(b.Lang, d)
		}
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// msPageActs: Neues Dokument (ms.edit), Systeme (ms.manage), Zurückgezogen (Bearbeitende).
func msPageActs(r *http.Request, b *BaseData, d *MSListData, detail bool) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	tpl := tplListe
	if detail {
		tpl = tplDetail
	}
	acts := pageActs{Std: defaultStd(b, tpl)}
	neu := stdItem{Label: l("Neues Dokument"), Arg: "show:ms-new"}
	if detail {
		neu = stdItem{Label: l("Neues Dokument"), Href: msListLink(d.Type, "", "") + msNewSuffix(d.Type)}
	}
	if !d.CanEdit {
		neu = stdItem{Label: l("Neues Dokument"), Why: permWhy(b.Lang, l("Managementsysteme: Dokumente anlegen und Entwürfe bearbeiten"), false, nil) + " (ms.edit)"}
	}
	acts.Std.Item[stdNew] = neu
	if detail {
		acts.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		acts.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	sys := ribbonItem{Key: "ms-systems", Label: l("Systeme"), Icon: "ti-settings", Href: "/ms?view=systems", Tip: l("Managementsysteme pflegen")}
	if !d.CanManage {
		sys = areaGate(b.Lang, ribbonItem{Key: "ms-systems", Label: l("Systeme"), Icon: "ti-settings"},
			workAct{Why: permWhy(b.Lang, l("Managementsysteme: Systeme verwalten"), false, nil) + " (ms.manage)"})
	}
	wd := ribbonItem{Key: "ms-withdrawn", Label: l("Zurückgezogen"), Icon: "ti-archive", Href: msListLink(d.Type, "withdrawn", "")}
	if !d.CanEdit && !d.CanApprove {
		wd = areaGate(b.Lang, ribbonItem{Key: "ms-withdrawn", Label: l("Zurückgezogen"), Icon: "ti-archive"},
			workAct{Why: l("Zurückgezogene Dokumente sehen nur Bearbeitende und Freigebende.")})
	}
	acts.Band = []ribbonGroup{{Label: l("Dokumente"), Items: []ribbonItem{sys, wd}}}
	return acts
}

// msNewSuffix: „Neues Dokument“ von der Detailseite öffnet die Liste mit offenem Dialog.
func msNewSuffix(typ string) string {
	if typ == "" {
		return "?neu=1"
	}
	return "&neu=1"
}

// msTreeDocs: Dokumente für den Baum der Detailseite – dieselbe Sicht wie die Liste ohne Filter.
func (h *Handler) msTreeDocs(ctx context.Context, uid string, editor bool) []msDocRow {
	rows, err := h.db.Query(ctx, msDocSelect+` ORDER BY s.sort_order, d.doc_no`, nullID(uid))
	if err != nil {
		componentLog("ms").Error().Err(err).Msg("dokumentbaum laden")
		return nil
	}
	defer rows.Close()
	var out []msDocRow
	for rows.Next() {
		doc, err := scanMSDoc(rows)
		if err != nil {
			continue
		}
		if doc.Withdrawn || (!editor && doc.Version == 0) {
			continue
		}
		out = append(out, doc)
	}
	return out
}
