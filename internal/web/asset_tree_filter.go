package web

import "strings"

// Anlagenbaum als Filter der Vorgangslisten (Entwurf 5.3): Eine Auswahl filtert
// immer mit Unteranlagen – eine Halle zeigt also auch die Vorgaenge ihrer
// Maschinen. Der Baum kommt aus infraTreeFor (construction_tree.go) und wird hier
// einmal je Anfrage in eine flache Liste mit Pfad gebracht; alles ohne
// Datenbankzugriff, damit es sich ohne DB pruefen laesst.

// infraTreeRow: eine Zeile im Baum links neben der Liste.
type infraTreeRow struct {
	ID      string
	Name    string
	Path    string // „Halle A › Linie 1 › Presse“
	Icon    string
	Depth   int    // Einrueckung, 0 = oberste Ebene
	Count   int    // Vorgaenge an dieser Anlage (ohne Unteranlagen)
	Subtree int    // Vorgaenge einschliesslich Unteranlagen
	Active  bool   // gewaehlte Anlage
	URL     string // Adresse der Liste mit dieser Anlage
}

// Pad: Einrueckung der Zeile in Pixeln (8 px Grund, 14 px je Ebene).
func (r infraTreeRow) Pad() int { return 8 + r.Depth*14 }

// infraFlat: alle Knoten eines Baums als Liste in Baum-Reihenfolge (Eltern vor
// Kindern). Verschachtelte Baeume (Children) und flache Listen (nur ParentID)
// ergeben dasselbe; Zyklen und doppelte IDs werden übersprungen.
func infraFlat(nodes []InfraNodeView) []InfraNodeView {
	out := make([]InfraNodeView, 0, len(nodes))
	seen := make(map[string]bool, len(nodes))
	var walk func(ns []InfraNodeView, parent string)
	walk = func(ns []InfraNodeView, parent string) {
		for _, n := range ns {
			if n.ID == "" || seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			parentID := n.ParentID
			if parentID == "" {
				parentID = parent
			}
			child := n
			child.ParentID, child.Children = parentID, nil
			child.Name = strings.TrimSpace(child.Name)
			if child.Name == "" {
				child.Name = child.ID
			}
			out = append(out, child)
			walk(n.Children, n.ID)
		}
	}
	walk(nodes, "")
	byID := make(map[string]int, len(out))
	for i := range out {
		byID[out[i].ID] = i
	}
	for i := range out {
		out[i].Path = infraPath(out, byID, out[i].ID)
	}
	return out
}

// infraPath: Pfad eines Knotens aus seiner Eltern-Kette. Der Zaehler haelt bei
// einem Zyklus an (hoechstens 64 Stufen).
func infraPath(flat []InfraNodeView, byID map[string]int, id string) string {
	names := make([]string, 0, 4)
	for cur := id; cur != "" && len(names) < 64; {
		i, ok := byID[cur]
		if !ok {
			break
		}
		names = append(names, flat[i].Name)
		cur = flat[i].ParentID
	}
	for a, b := 0, len(names)-1; a < b; a, b = a+1, b-1 {
		names[a], names[b] = names[b], names[a]
	}
	return strings.Join(names, " › ")
}

// infraChildren: Kinder je Eltern-ID in der Reihenfolge der Liste.
func infraChildren(flat []InfraNodeView) map[string][]string {
	kids := make(map[string][]string, len(flat))
	for _, n := range flat {
		if n.ParentID == "" {
			continue
		}
		kids[n.ParentID] = append(kids[n.ParentID], n.ID)
	}
	return kids
}

// infraSubtreeIDs: die gewaehlte Anlage und alle ihre Unteranlagen. Leere
// Auswahl ergibt nil (kein Filter); eine unbekannte ID ergibt nur sie selbst.
func infraSubtreeIDs(nodes []InfraNodeView, root string) map[string]bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	flat := infraFlat(nodes)
	kids := infraChildren(flat)
	out := make(map[string]bool, 8)
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		if id == "" || out[id] || depth > 64 {
			return
		}
		out[id] = true
		for _, c := range kids[id] {
			walk(c, depth+1)
		}
	}
	walk(root, 0)
	return out
}

// infraCounts: Vorgaenge je Anlage (ohne Unteranlagen).
func infraCounts(items []workCard) map[string]int {
	counts := make(map[string]int, len(items))
	for _, c := range items {
		if c.InfraID != "" {
			counts[c.InfraID]++
		}
	}
	return counts
}

// infraTreeRows: der Baum fuer die Anzeige. Gezeigt werden nur Anlagen mit
// Vorgaengen und deren Vorfahren (sonst waere der Baum laenger als die Liste);
// die gewaehlte Anlage bleibt immer sichtbar.
func infraTreeRows(nodes []InfraNodeView, counts map[string]int, selected string) []infraTreeRow {
	flat := infraFlat(nodes)
	if len(flat) == 0 {
		return nil
	}
	kids := infraChildren(flat)
	pos := make(map[string]int, len(flat))
	for i := range flat {
		pos[flat[i].ID] = i
	}
	// Summen von hinten: in Baum-Reihenfolge stehen Kinder hinter ihren Eltern.
	sum := make(map[string]int, len(flat))
	for i := len(flat) - 1; i >= 0; i-- {
		id := flat[i].ID
		s := counts[id]
		for _, c := range kids[id] {
			s += sum[c]
		}
		sum[id] = s
	}
	keep := make(map[string]bool, len(flat))
	for _, n := range flat {
		if sum[n.ID] == 0 && n.ID != selected {
			continue
		}
		keep[n.ID] = true
		for p, guard := n.ParentID, 0; p != "" && guard < 64; guard++ {
			keep[p] = true
			i, ok := pos[p]
			if !ok {
				break
			}
			p = flat[i].ParentID
		}
	}
	rows := make([]infraTreeRow, 0, len(flat))
	for _, n := range flat {
		if !keep[n.ID] {
			continue
		}
		depth, parent := 0, n.ParentID
		for parent != "" && depth < 64 {
			i, ok := pos[parent]
			if !ok {
				break
			}
			depth++
			parent = flat[i].ParentID
		}
		rows = append(rows, infraTreeRow{
			ID: n.ID, Name: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Depth: depth, Count: counts[n.ID], Subtree: sum[n.ID], Active: n.ID == selected,
		})
	}
	return rows
}
