package web

import "context"

// Bereichsrechte (0.82.184, Entwurf docs/superpowers/specs/2026-12-15-bereichsrechte-design.md):
// je Bereich der Bereichsleiste (navAreaDefs) ein Recht „bereich.<Schlüssel>“. Ohne das
// Recht fehlen der Bereich und seine Menüeinträge in beiden Rahmen. Das ist NUR eine
// Anzeigeeinstellung: Seiten, Schnittstellen, Suche nach Datensätzen, Terminal und App
// prüfen weiter ihre eigenen Rechte. „Start“ ist immer sichtbar. Ein neuer Bereich in
// navAreaDefs braucht sein Recht per Migration (TestAreaPermKeys); Rollen, die eine
// Migration anlegt, bekommen die Rechte dort mit.

const (
	areaPermPrefix   = "bereich."
	areaPermCategory = "Bereiche (nur Anzeige)"
	areaAlways       = "start"
)

// areaPerm: Recht zum Anzeigen eines Bereichs ("" = keines nötig).
func areaPerm(area string) string {
	if area == areaAlways {
		return ""
	}
	return areaPermPrefix + area
}

// areaPermKeys: alle Bereichsrechte in der Reihenfolge der Bereiche.
func areaPermKeys() []string {
	var out []string
	for _, a := range navAreaDefs {
		if p := areaPerm(a.Key); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// hiddenNavKeys: Menüeinträge, die nur in ausgeblendeten Bereichen stehen. Ein Eintrag,
// der auch in einem sichtbaren Bereich steht (Zeiterfassung), und Einträge ohne Bereich
// bleiben. Maßgeblich ist die Zuordnung der Firma.
func hiddenNavKeys(asg navAssignment, off map[string]bool) map[string]bool {
	out, shown := map[string]bool{}, map[string]bool{}
	for _, a := range asg.Areas {
		for _, k := range a.Items {
			if off[a.Key] {
				out[k] = true
			} else {
				shown[k] = true
			}
		}
	}
	for k := range shown {
		delete(out, k)
	}
	return out
}

// applyHiddenAreas: ausgeblendete Bereiche und ihre Menüeinträge an den Seitendaten merken.
func applyHiddenAreas(b *BaseData, asg navAssignment, off map[string]bool) {
	if len(off) == 0 {
		b.areaOff, b.navOff = nil, nil
		return
	}
	b.areaOff, b.navOff = off, hiddenNavKeys(asg, off)
}

// setAreaVisibility: Bereichsrechte der angemeldeten Person anwenden. Ein Recht in nur
// einer Abteilung zählt als sichtbar (can prüft „irgendwo“). Gäste ruft niemand auf.
func (h *Handler) setAreaVisibility(ctx context.Context, b *BaseData, can func(string) bool) {
	off := map[string]bool{}
	for _, a := range navAreaDefs {
		if p := areaPerm(a.Key); p != "" && !can(p) {
			off[a.Key] = true
		}
	}
	if len(off) == 0 {
		return
	}
	asg := defaultNavAssignment()
	if h.db != nil { // ohne Datenbank (Darstellungstests) gilt die Vorgabe
		asg = h.navAssignment(ctx)
	}
	applyHiddenAreas(b, asg, off)
}

// navShown: darf der Menüeintrag angeboten werden (Recht der Seite und Bereich sichtbar)?
// Nur für Menüs und Seitenziele; die Seiten selbst fragen weiter allein d.show.
func (b *BaseData) navShown(d navDef) bool { return d.show(b) && !b.navOff[d.Key] }
