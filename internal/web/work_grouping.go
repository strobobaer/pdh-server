package web

import (
	"sort"

	"pdh/internal/core/urgency"
)

// Gruppieren nach Infrastruktur (Entwurf 5.3): Die Liste laesst sich nach
// Anlage gruppieren – in der Reihenfolge des Anlagenbaums, Unteranlagen als
// eigene Gruppe unter ihrer Anlage, Vorgaenge ohne Anlage zuletzt. Alles ohne
// Datenbankzugriff, damit es sich ohne DB pruefen laesst.

// workGroup: eine Gruppe der Vorgangsliste (Baustein Liste, list_block.go).
type workGroup = listGroup[workCard]

// groupByInfra: Vorgaenge nach Anlage gruppieren. Bekannte Anlagen kommen in
// der Reihenfolge des Baums (Eltern vor Kindern), Anlagen, die nicht mehr im
// Baum stehen, danach alphabetisch, „Ohne Anlage“ zuletzt; innerhalb einer
// Anlage nach Prioritaet.
func groupByInfra(items []workCard, nodes []InfraNodeView) []workGroup {
	groups := groupRowsByInfra(items, func(c workCard) (string, string) { return c.InfraID, c.InfraName }, nodes)
	for i := range groups {
		for _, c := range groups[i].Items {
			if c.Recent {
				groups[i].Count-- // gerade Gelöstes steht in der Gruppe, zählt aber nicht
			}
		}
		groups[i].Items = sortByPriority(groups[i].Items)
	}
	return groups
}

// sortByPriority: innerhalb einer Anlage das Dringendste zuerst – die zentrale Regel
// (internal/core/urgency): hoch/kritisch vor allem, dann nach Fälligkeit (Überfälliges
// vorn, ohne Termin zuletzt), dann Anlagedatum. Gerade Gelöstes steht nach den offenen;
// die Reihenfolge der Abfrage bleibt bei Gleichstand erhalten.
func sortByPriority(cards []workCard) []workCard {
	if len(cards) < 2 {
		return cards
	}
	out := make([]workCard, len(cards))
	copy(out, cards)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Recent != out[j].Recent {
			return out[j].Recent // gerade Gelöstes nach den offenen
		}
		return urgency.Less(out[i].urgencyItem(), out[j].urgencyItem())
	})
	return out
}

// infraDepths: Anzahl der Vorfahren je Anlage (Einrueckung der Gruppen).
func infraDepths(flat []InfraNodeView) map[string]int {
	pos := make(map[string]int, len(flat))
	for i := range flat {
		pos[flat[i].ID] = i
	}
	depths := make(map[string]int, len(flat))
	for i := range flat {
		depth, parent := 0, flat[i].ParentID
		for parent != "" && depth < 64 {
			k, ok := pos[parent]
			if !ok {
				break
			}
			depth++
			parent = flat[k].ParentID
		}
		depths[flat[i].ID] = depth
	}
	return depths
}

// groupItems: Gruppen fuer die Anzeige bilden (Adressen behalten den Filter).
func (a *workArea) groupItems(nodes []InfraNodeView) {
	a.Groups = groupByInfra(a.Items, nodes)
	for i := range a.Groups {
		a.Sort.sortCards(a.Groups[i].Items, a.Kind) // Wahl am Spaltenkopf gilt innerhalb der Anlage
		if a.Groups[i].Key != "" {
			a.Groups[i].URL = a.infraURL(a.Groups[i].Key)
		}
	}
}
