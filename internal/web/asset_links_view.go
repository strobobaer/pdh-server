package web

// Verknüpfungen zwischen Geräten, Anzeige (Betriebsmittel Teil 1, Aufgabe 7):
// Reiter „Verknüpfungen“ in beide Richtungen und Historie ohne fremde Namen.

import (
	"fmt"
	"net/http"
	"strings"
)

const assetLinkDeleted = "gelöschte Anlage"

// assetLinkRoleLabel: Rolle, wie sie vom Gerät aus gesehen wird.
func assetLinkRoleLabel(role string, tr func(string) string) string {
	switch role {
	case roleLocatedAt:
		return tr("Standort")
	case rolePartOf:
		return tr("Gehört zu")
	case roleSupplies:
		return tr("Versorgt")
	}
	return role
}

// assetLinkItem: eine Zeile des Reiters. Ohne Sicht nur Rolle und der Text „Anlage einer
// anderen Abteilung“ – nie Name, Pfad oder Kennung.
func assetLinkItem(l assetLink, tr func(string) string) linkItem {
	o := l.Other
	role := assetLinkRoleLabel(l.Role, tr)
	if !o.Visible {
		return linkItem{Label: tr(assetLinkForeign), Sub: role, Icon: "ti-lock"}
	}
	parts := []string{role, o.TypeLabel}
	if o.Group != "" {
		parts = append(parts, o.Group)
	}
	if l.Position != "" {
		parts = append(parts, l.Position)
	}
	if o.Inactive {
		parts = append(parts, tr("Anlage nicht mehr aktiv"))
	} else if o.NextDue != "" {
		parts = append(parts, tr("nächste Prüfung")+" "+o.NextDue)
	}
	return linkItem{Label: o.Name, Sub: strings.Join(parts, " · "), URL: "/infrastructure/" + o.ID, Frame: true, Icon: o.TypeIcon}
}

// assetLinkGroupsFrom: zwei Gruppen – ausgehend (Standort, Gehört zu, Versorgt) und
// eingehend („Zugeordnete Betriebsmittel“); leere Gruppen fehlen.
func assetLinkGroupsFrom(set assetLinkSet, tr func(string) string) []linkGroup {
	var out []linkGroup
	g := linkGroup{Title: tr("Standort und Zugehörigkeit"), Icon: "ti-map-pin"}
	if set.LocatedAt != nil {
		g.Items = append(g.Items, assetLinkItem(*set.LocatedAt, tr))
	}
	for _, l := range set.PartOf {
		g.Items = append(g.Items, assetLinkItem(l, tr))
	}
	for _, l := range set.Supplies {
		g.Items = append(g.Items, assetLinkItem(l, tr))
	}
	if len(g.Items) > 0 {
		out = append(out, g)
	}
	in := linkGroup{Title: tr("Zugeordnete Betriebsmittel"), Icon: "ti-link"}
	for _, l := range set.Incoming {
		in.Items = append(in.Items, assetLinkItem(l, tr))
	}
	if len(in.Items) > 0 {
		out = append(out, in)
	}
	return out
}

// linkAssetGroups lädt die Verknüpfungen der Anlage mit Sicht je Ende.
func (h *Handler) linkAssetGroups(r *http.Request, infraID string) []linkGroup {
	set, err := h.loadAssetLinks(r, infraID)
	if err != nil {
		return nil
	}
	lang := h.requestLang(r)
	return assetLinkGroupsFrom(set, func(s string) string { return tr(lang, s) })
}

// assetLinkHistoryText: Satz zu einer Verknüpfungs-Zeile der Historie. label liefert den
// Namen, „Anlage einer anderen Abteilung“ oder „gelöschte Anlage“ (schon übersetzt) – nie
// eine Kennung. Unbekannte Felder ergeben "".
func assetLinkHistoryText(field, oldV, newV string, label func(id string) string, tr func(string) string) string {
	dash := func(id string) string {
		if id == "" {
			return "–"
		}
		return label(id)
	}
	pair := func(f string) string {
		if newV != "" {
			return fmt.Sprintf(tr("%s: %s hinzugefügt"), tr(f), label(newV))
		}
		return fmt.Sprintf(tr("%s: %s entfernt"), tr(f), label(oldV))
	}
	other := func(now, gone string) string {
		if newV != "" {
			return fmt.Sprintf(tr(now), label(newV))
		}
		return fmt.Sprintf(tr(gone), label(oldV))
	}
	switch field {
	case "link_located_at":
		return fmt.Sprintf("%s: %s → %s", tr("Standort"), dash(oldV), dash(newV))
	case "link_part_of":
		return pair("Gehört zu")
	case "link_supplies":
		return pair("Versorgt")
	case "link_position":
		d := func(s string) string {
			if s == "" {
				return "–"
			}
			return s
		}
		return fmt.Sprintf("%s: %s → %s", tr("Position"), d(oldV), d(newV))
	case "linked_located_at":
		return other("%s steht jetzt hier", "%s steht nicht mehr hier")
	case "linked_part_of":
		return other("%s gehört jetzt hierzu", "%s gehört nicht mehr hierzu")
	case "linked_supplies":
		return other("Wird jetzt von %s versorgt", "Wird nicht mehr von %s versorgt")
	}
	return ""
}

// maskAssetLinkHistory ersetzt bei den Verknüpfungs-Zeilen Meldung und Werte durch Texte je
// Betrachter: Namen nur für Anlagen, die die Person sehen darf, sonst „Anlage einer anderen
// Abteilung“; eine gelöschte Anlage heißt „gelöschte Anlage“. Kennungen bleiben nie stehen.
func (h *Handler) maskAssetLinkHistory(r *http.Request, rows []HistoryView) {
	isLink := func(f string) bool {
		return f != "link_position" && (strings.HasPrefix(f, "link_") || strings.HasPrefix(f, "linked_"))
	}
	var ids []string
	seen := map[string]bool{}
	for _, hv := range rows {
		if !isLink(hv.FieldName) || hv.FieldName == "link_uses_part" {
			continue
		}
		for _, id := range []string{hv.OldValue, hv.NewValue} {
			if id != "" && uuidInPathRe.MatchString(id) && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	names := map[string]string{}
	if len(ids) > 0 && h.db != nil {
		if rs, err := h.db.Query(r.Context(), `SELECT id::text, name FROM infrastructure WHERE id = ANY($1::uuid[])`, ids); err == nil {
			for rs.Next() {
				var id, name string
				if rs.Scan(&id, &name) == nil {
					names[id] = name
				}
			}
			rs.Close()
		}
	}
	lang := h.requestLang(r)
	t := func(s string) string { return tr(lang, s) }
	label := func(id string) string {
		name, ok := names[id]
		switch {
		case !ok:
			return t(assetLinkDeleted)
		case !h.syncMayViewAsset(r, id):
			return t(assetLinkForeign)
		}
		return name
	}
	for i := range rows {
		f := rows[i].FieldName
		if !isLink(f) && f != "link_position" {
			continue
		}
		if f == "link_uses_part" { // Ersatzteil gelöscht: keine Kennung zeigen
			rows[i].Message, rows[i].OldValue, rows[i].NewValue = t("Ersatzteil gelöscht – Verknüpfung entfernt"), "", ""
			continue
		}
		if txt := assetLinkHistoryText(f, rows[i].OldValue, rows[i].NewValue, label, t); txt != "" {
			rows[i].Message = txt
			rows[i].OldValue, rows[i].NewValue = "", ""
		}
	}
}
