package web

import "net/http"

// Rechte der Standardtasten je Knoten der Seite „Infrastruktur“ (Nachbesserung 0.82.145): Ausschneiden,
// Vormerken und Einfügen werden in pdh-std.js nach dem markierten Knoten freigegeben – der Server
// legt dafür je Knoten fest, was die Person dort darf (data-std-can). Dieselben Rechte wie die
// Routen: infrastructure.edit am Knoten (Verschieben, Vormerken über RecordStateWeb) und am Ziel
// (infraMove, InfraCopyWeb); beides je Datensatz mit Abteilung und Bau-Sperre (hasPermRec). Der
// Server prüft beim Ausführen trotzdem neu.

// infraStdCan: Rechte am Knoten – „cut mark into“ (alle drei hängen am selben Recht), „-“ = keine.
func infraStdCan(edit bool) string {
	if !edit {
		return "-"
	}
	return "cut mark into"
}

// infraStdRights setzt StdCan an allen Knoten (in der Liste selbst). Eine Abfrage je Lauf
// (recordPermBatch); gesperrte Anlagen im Bau bekommen nie ein Recht.
func (h *Handler) infraStdRights(r *http.Request, tree []InfraNodeView) {
	const perm = "infrastructure.edit"
	u := getUser(r)
	if u == nil || h.rbac == nil || !h.hasPerm(r, perm) {
		return
	}
	var ids []string
	var collect func(ns []InfraNodeView)
	collect = func(ns []InfraNodeView) {
		for _, n := range ns {
			if !n.Locked {
				ids = append(ids, n.ID)
			}
			collect(n.Children)
		}
	}
	collect(tree)
	var check func(id, perm string) bool
	if c, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), "infrastructure", ids); ok {
		check = c
	} else { // ohne Sammelabfrage: je Knoten wie die Route
		check = func(id, p string) bool { return h.hasPermRec(r, p, "infrastructure", id) }
	}
	var set func(ns []InfraNodeView)
	set = func(ns []InfraNodeView) {
		for i := range ns {
			if !ns[i].Locked {
				ns[i].StdCan = infraStdCan(check(ns[i].ID, perm))
			}
			set(ns[i].Children)
		}
	}
	set(tree)
}

// infraStdInto: wohin „Einfügen“ ohne markierten Knoten (ganz oben) darf – wie infraMove und
// InfraCopyWeb: nur mit dem Recht überall.
func (h *Handler) infraStdInto(r *http.Request) string {
	u := getUser(r)
	if u == nil || h.rbac == nil {
		return "-"
	}
	if all, _ := h.rbac.Scope(u.ID, string(u.Role), "infrastructure.edit"); all {
		return "cut copy"
	}
	return "-"
}
