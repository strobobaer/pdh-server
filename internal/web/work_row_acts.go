package web

import "net/http"

// Fertigstellen und Zuweisen in der obersten Zeile eines Listeneintrags (0.82.332, Anwender 22.12.2026:
// „Fertigstellung-Button bleibt in der obersten Zeile, bei nicht Zugewiesenen erscheint der Button Zuweisung, wenn
// das Recht besteht“). Beide Knöpfe stehen auch zugeklappt in der Zeile (Vorlage wa-row, nur Baum-Modus im neuen
// Rahmen). Ohne Recht bleibt der Knopf sichtbar, ist aber ausgegraut (Tooltip „Dafür fehlt dir das Recht“) – wie
// die Reiter der aufgeklappten Zeile. Rechte je Zeile aus einer Sammelabfrage (recordPermBatch), nicht je Zeile
// einzeln; der Server prüft beim Ausführen neu (Abschluss-Assistent, Detailseite).

// Zustand eines Zeilenknopfes (workCard.RowDone, workCard.RowAssign).
const (
	rowBtnNone = 0 // kein Knopf (erledigt, archiviert, nicht zutreffend)
	rowBtnOn   = 1 // Knopf
	rowBtnOff  = 2 // ausgegraut: es fehlt das Recht
)

// workRowActs setzt RowDone und RowAssign der Zeilen. Fertigstellen: Bearbeiten-Recht der Art am Vorgang (Abteilung,
// Bau-Sperre) oder beteiligt (zugewiesen, Gruppe, oder noch niemandem zugewiesen – wie completionInvolved, ohne
// Betrachter). Zuweisen nur bei Vorgängen ohne Person und Gruppe und mit demselben Recht wie die Menüband-Taste
// „Diesen Vorgang zuweisen“ (Bearbeiten-Recht am Vorgang); Rüstzeiten kennen kein „ohne Zuweisung“.
func (h *Handler) workRowActs(r *http.Request, k workKind, items []workCard) {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || len(items) == 0 {
		return
	}
	ck, hasCK := completionKinds[k.Key]
	if !hasCK && k.DoPath == "" {
		return // diese Art wird nicht fertiggestellt (und hat kein Zuweisen in der Liste)
	}
	editPerm := workEditPerm(k)
	donePerm := editPerm
	if hasCK {
		donePerm = ck.EditPerm
	}
	var ids []string
	for i := range items {
		if !items[i].Done {
			ids = append(ids, items[i].ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	// Recht je Zeile: ohne das Recht irgendwo gar nicht erst nachsehen, sonst eine Sammelabfrage
	can := func(string, string) bool { return false }
	switch {
	case h.hasPermHook != nil:
		can = func(_, p string) bool { return h.hasPermHook(r, p) }
	case h.rbac != nil && (h.hasPerm(r, donePerm) || h.hasPerm(r, editPerm)):
		if check, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), k.Module, ids); ok {
			can = func(id, p string) bool { return h.hasPerm(r, p) && check(id, p) }
		} else { // Art ohne Sammelabfrage: je Zeile (selten)
			can = func(id, p string) bool { return h.hasPermRec(r, p, k.Module, id) }
		}
	}
	viewer := u.Role.Base() == "viewer"
	for i := range items {
		c := &items[i]
		if c.Done {
			continue
		}
		free := c.Unassigned && c.Who == "" // weder Person noch Gruppe
		involved := !viewer && (c.Mine || free)
		switch {
		case hasCK:
			c.RowDone = rowBtnOff
			if can(c.ID, donePerm) || involved {
				c.RowDone = rowBtnOn
			}
		default: // Rüstzeit: „Beenden“ wie die Taste im Menüband (Bearbeiten-Recht)
			c.RowDone = rowBtnOff
			if can(c.ID, editPerm) {
				c.RowDone = rowBtnOn
			}
		}
		if free && k.Key != setupRef {
			c.RowAssign = rowBtnOff
			if can(c.ID, editPerm) {
				c.RowAssign = rowBtnOn
			}
		}
	}
}
