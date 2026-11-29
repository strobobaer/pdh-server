package web

import "sort"

// Gruppieren nach Infrastruktur (Entwurf 5.3): Die Liste laesst sich nach
// Anlage gruppieren – in der Reihenfolge des Anlagenbaums, Unteranlagen als
// eigene Gruppe unter ihrer Anlage, Vorgaenge ohne Anlage zuletzt. Alles ohne
// Datenbankzugriff, damit es sich ohne DB pruefen laesst.

// workGroup: eine Gruppe der Vorgangsliste.
type workGroup struct {
	Key   string // Anlagen-ID ("" = ohne Anlage)
	Label string // Name der Anlage
	Path  string // „Halle A › Linie 1 › Presse“
	Icon  string
	Depth int // Einrueckung: 0 = oberste Ebene
	Count int
	Items []workCard
	URL   string // Liste, gefiltert auf diese Anlage
}

// Pad: Einrueckung des Gruppenkopfs in Pixeln.
func (g workGroup) Pad() int { return 14 * g.Depth }

// groupByInfra: Vorgaenge nach Anlage gruppieren. Bekannte Anlagen kommen in
// der Reihenfolge des Baums (Eltern vor Kindern), Anlagen, die nicht mehr im
// Baum stehen, danach alphabetisch, „Ohne Anlage“ zuletzt.
func groupByInfra(items []workCard, nodes []InfraNodeView) []workGroup {
	if len(items) == 0 {
		return nil
	}
	flat := infraFlat(nodes)
	depths := infraDepths(flat)
	byInfra := make(map[string][]workCard, len(flat))
	var without []workCard
	for _, c := range items {
		if c.InfraID == "" {
			without = append(without, c)
			continue
		}
		byInfra[c.InfraID] = append(byInfra[c.InfraID], c)
	}
	groups := make([]workGroup, 0, len(byInfra)+1)
	for _, n := range flat {
		cards, ok := byInfra[n.ID]
		if !ok {
			continue
		}
		delete(byInfra, n.ID)
		groups = append(groups, workGroup{
			Key: n.ID, Label: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Depth: depths[n.ID], Count: len(cards), Items: cards,
		})
	}
	// Anlagen ausserhalb des Baums (geloescht oder Baum nicht geladen)
	rest := make([]string, 0, len(byInfra))
	for id := range byInfra {
		rest = append(rest, id)
	}
	sort.Strings(rest)
	for _, id := range rest {
		cards := byInfra[id]
		groups = append(groups, workGroup{
			Key: id, Label: cards[0].InfraName, Path: cards[0].InfraName,
			Icon: "ti-building-factory-2", Count: len(cards), Items: cards,
		})
	}
	if len(without) > 0 {
		groups = append(groups, workGroup{Label: "Ohne Anlage", Path: "Ohne Anlage", Icon: "ti-building-off", Count: len(without), Items: without})
	}
	return groups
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
		if a.Groups[i].Key != "" {
			a.Groups[i].URL = a.infraURL(a.Groups[i].Key)
		}
	}
}
