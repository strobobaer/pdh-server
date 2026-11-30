package web

// Anlagenpfad in der Listenzeile (Entwurf 5.3: „Anlage mit Pfad, am Handy vorn
// gekuerzt“). Der Pfad kommt aus dem Anlagenbaum, der fuer die Liste ohnehin
// geladen wird – kein zweiter Datenbankzugriff.

// infraPathByID: Pfad je Anlage („Halle A › Linie 1 › Presse“); fehlt der Pfad
// im Baum, gilt der Name.
func infraPathByID(nodes []InfraNodeView) map[string]string {
	flat := infraFlat(nodes)
	out := make(map[string]string, len(flat))
	for _, n := range flat {
		if n.Path != "" {
			out[n.ID] = n.Path
		} else {
			out[n.ID] = n.Name
		}
	}
	return out
}

// applyInfraPaths: schreibt jeder Karte den Anlagenpfad fuers Anzeigen.
func applyInfraPaths(items []workCard, nodes []InfraNodeView) {
	if len(items) == 0 || len(nodes) == 0 {
		return
	}
	paths := infraPathByID(nodes)
	for i := range items {
		items[i].InfraPath = paths[items[i].InfraID]
		if items[i].InfraPath == "" {
			items[i].InfraPath = items[i].InfraName
		}
	}
}
