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
	case roleUsesPart:
		return tr("Braucht Teil")
	}
	return role
}

// assetLinkItem: eine Zeile des Reiters. Ohne Sicht nur Rolle und der Text „Anlage einer
// anderen Abteilung“ – nie Name, Pfad oder Kennung.
func assetLinkItem(l assetLink, tr func(string) string) linkItem {
	o := l.Other
	role := assetLinkRoleLabel(l.Role, tr)
	if l.Role == roleUsesPart {
		if !o.Visible {
			return linkItem{Label: tr(assetLinkForeignPart), Sub: role, Icon: "ti-lock"}
		}
		parts := []string{role, l.Qty + " " + o.Unit}
		if l.Position != "" {
			parts = append(parts, l.Position)
		}
		if o.Low {
			parts = append(parts, tr("unter Mindestbestand"))
		}
		return linkItem{Label: o.Name, Sub: strings.Join(parts, " · "), URL: "/inventory/" + o.ID, Frame: true, Icon: "ti-package"}
	}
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
	ug := linkGroup{Title: tr("Ersatzteile / Material"), Icon: "ti-package"}
	for _, l := range set.Uses {
		ug.Items = append(ug.Items, assetLinkItem(l, tr))
	}
	if len(ug.Items) > 0 {
		out = append(out, ug)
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
	case "link_uses_part":
		return pair("Ersatzteil")
	case "link_position", "link_uses_position":
		d := func(s string) string {
			if s == "" {
				return "–"
			}
			return s
		}
		name := "Position"
		if field == "link_uses_position" {
			name = "Einbauort"
		}
		return fmt.Sprintf("%s: %s → %s", tr(name), d(oldV), d(newV))
	case "link_uses_qty":
		q := func(s string) string { // keine Menge ist erlaubt (freiwillig)
			if s == "" {
				return tr("ohne Menge")
			}
			return fmtLinkQty(s, "")
		}
		return fmt.Sprintf("%s: %s → %s", tr("Menge"), q(oldV), q(newV))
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
		return f != "link_position" && f != "link_uses_position" && f != "link_uses_qty" && (strings.HasPrefix(f, "link_") || strings.HasPrefix(f, "linked_"))
	}
	var ids, partIDs []string
	seen := map[string]bool{}
	for _, hv := range rows {
		if !isLink(hv.FieldName) {
			continue
		}
		for _, id := range []string{hv.OldValue, hv.NewValue} {
			if id == "" || !uuidInPathRe.MatchString(id) || seen[id] {
				continue
			}
			seen[id] = true
			if hv.FieldName == "link_uses_part" {
				partIDs = append(partIDs, id)
			} else {
				ids = append(ids, id)
			}
		}
	}
	partNames := map[string]string{}
	if len(partIDs) > 0 && h.db != nil {
		if rs, err := h.db.Query(r.Context(), `SELECT id::text, name FROM spare_parts WHERE id = ANY($1::uuid[])`, partIDs); err == nil {
			for rs.Next() {
				var id, name string
				if rs.Scan(&id, &name) == nil {
					partNames[id] = name
				}
			}
			rs.Close()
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
		if !isLink(f) && f != "link_position" && f != "link_uses_position" && f != "link_uses_qty" {
			continue
		}
		if f == "link_uses_part" { // Name nur mit Lagersicht, nie die Kennung; ein gelöschtes Teil: eigener Satz
			id := rows[i].OldValue
			if rows[i].NewValue != "" {
				id = rows[i].NewValue
			}
			name, exists := partNames[id]
			switch {
			case !exists && rows[i].NewValue == "":
				rows[i].Message = t("Ersatzteil gelöscht – Verknüpfung entfernt")
			case !exists:
				rows[i].Message = t(assetLinkForeignPart)
			default:
				pl := func(string) string {
					if !h.canSeePart(r, id) {
						return t(assetLinkForeignPart)
					}
					return name
				}
				rows[i].Message = assetLinkHistoryText(f, rows[i].OldValue, rows[i].NewValue, pl, t)
			}
			rows[i].OldValue, rows[i].NewValue = "", ""
			continue
		}
		if txt := assetLinkHistoryText(f, rows[i].OldValue, rows[i].NewValue, label, t); txt != "" {
			rows[i].Message = txt
			rows[i].OldValue, rows[i].NewValue = "", ""
		}
	}
}

// PartUsedInRow: ein Gerät, das ein Ersatzteil braucht („Verwendet in“ auf der Teileseite).
type PartUsedInRow struct {
	ID, Name, Path, Qty, Position string
	LinkID                        string // Kennung der Verknüpfung (Formular „Verwendet in“ der Teileseite)
	CanEdit                       bool   // die Person darf das Gerät bearbeiten (infrastructure.edit am Gerät): Zeile bearbeitbar
}

// partUsedIn: Geräte, die das Teil brauchen („braucht Teil“, Gegenrichtung). Nur Geräte, die die
// Person sehen darf (Abteilung, Anlage im Bau); alle anderen zählt foreign, ohne Namen.
func (h *Handler) partUsedIn(r *http.Request, partID string) (rows []PartUsedInRow, foreign int) {
	rs, err := h.db.Query(r.Context(), `SELECT i.id::text, i.name, `+assetPathExpr("i.id")+`, COALESCE(l.qty::text, ''), l.position, l.id::text
		FROM asset_links l JOIN infrastructure i ON i.id = l.from_id
		WHERE l.to_kind = 'spare_part' AND l.to_id = $1::uuid AND l.role = 'uses_part' AND l.from_kind = 'infrastructure'
		  AND i.active AND i.hidden_at IS NULL
		ORDER BY lower(i.name), i.id`, partID)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("verwendet in: geräte laden")
		return nil, 0
	}
	defer rs.Close()
	lang := h.requestLang(r)
	locked := h.assetLinkLockCheck(r)
	for rs.Next() {
		var x PartUsedInRow
		var qty string
		if rs.Scan(&x.ID, &x.Name, &x.Path, &qty, &x.Position, &x.LinkID) != nil {
			continue
		}
		if !h.syncMayViewAsset(r, x.ID) || locked(x.ID) != nil {
			foreign++
			continue
		}
		x.CanEdit = h.hasPermRec(r, "infrastructure.edit", "infrastructure", x.ID)
		x.Qty = fmtLinkQty(qty, lang)
		rows = append(rows, x)
	}
	return rows, foreign
}