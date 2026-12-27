package web

// Betrachter der Folienschau: ein Terminal (Rechte des Terminal-Benutzers, Abteilungen des Terminals)
// oder ein Bildschirmschoner (Rechte des Schoner-Benutzers, nur freigegebene Folien, nie mehr als die
// Abteilung des Profils samt Unterabteilungen, von außen nur Folien ohne Daten).

import "context"

type slideViewer struct {
	UserID    string
	Role      string
	Saver     bool     // Bildschirmschoner: nur freigegebene Folien, Grenze DeptLimit
	Person    bool     // angemeldete Person (Vorschau am PC): ihre Sicht auf Anlagen im Bau; sonst niemand
	DeptLimit []string // Abteilung des Profils samt Unterabteilungen (nur aktive); leer = keine Datenfolien
}

// viewerSight: Sicht auf Anlagen im Bau für eine Folie. Terminal und Schoner sind keine Person:
// dort bleibt alles im Bau verborgen, auch wenn der Terminal- oder Profilbenutzer Rechte hat.
func (h *Handler) viewerSight(ctx context.Context, v slideViewer) constructionSight {
	if v.Person {
		return h.constructionSightFor(ctx, v.UserID, v.Role)
	}
	return h.constructionSightFor(ctx, "", "")
}

// terminalViewer: der Betrachter eines Terminals; Rolle aus dem Terminal-Benutzer.
func (h *Handler) terminalViewer(ctx context.Context, uid string) (slideViewer, error) {
	_, role, err := h.terminalInfraLookup(ctx, uid)
	if err != nil {
		return slideViewer{}, err
	}
	return slideViewer{UserID: uid, Role: role}, nil
}

// saverRole: Rolle der Schoner-Benutzer (Migration 261).
const saverRole = "bildschirmschoner"

// saverViewer: der Betrachter eines Schoners. inside = das Gerät kommt aus dem Firmennetz; nur dann gibt es
// eine Abteilungsgrenze, sonst bleiben DeptLimit leer und nur Folien ohne Daten übrig. Die Abteilung kommt aus
// dem Profil, nie aus einer Person. Grenze ist die Profil-Abteilung samt Unterabteilungen. Ist die
// Profil-Abteilung selbst deaktiviert, gibt es keine Abteilung (nur Folien ohne Daten); eine deaktivierte
// Abteilung innerhalb dieses Teilbaums schneidet ihre eigenen Unterabteilungen ab: im Zweifel weniger.
// Abteilungen oberhalb der Profil-Abteilung zählen nicht – auch ein deaktivierter Vorfahr dort nicht.
func (h *Handler) saverViewer(ctx context.Context, p saverProfile, inside bool) (slideViewer, error) {
	v := slideViewer{UserID: p.SystemUserID, Role: saverRole, Saver: true}
	if !inside || p.DepartmentID == "" || p.SystemUserID == "" {
		return v, nil
	}
	ids, err := h.queryStrings(ctx, `
		WITH RECURSIVE t(id, depth) AS (
			SELECT id, 0 FROM departments WHERE id = $1::uuid AND active
			UNION
			SELECT d.id, t.depth + 1 FROM departments d JOIN t ON d.parent_id = t.id WHERE d.active AND t.depth < 50
		) SELECT DISTINCT id::text FROM t ORDER BY 1`, p.DepartmentID)
	if err != nil {
		return slideViewer{}, err
	}
	v.DeptLimit = ids
	return v, nil
}

// deptOK: darf der Betrachter Daten zu einem Datensatz mit diesen Abteilungen zeigen? Terminal: ja (die Rechte
// entscheiden). Schoner: mindestens eine Abteilung in DeptLimit; ohne Abteilung nie.
func (v slideViewer) deptOK(depts []string) bool {
	if !v.Saver {
		return true
	}
	for _, d := range depts {
		for _, l := range v.DeptLimit {
			if d == l {
				return true
			}
		}
	}
	return false
}

// slideIsData: Folien, die Daten des PDH zeigen (beim Schoner nur innerhalb der Abteilungsgrenze).
func slideIsData(kind string) bool {
	return kind == slideKindVorgaenge || slideIsStats(kind) || slideIsPlan(kind) || kind == slideKindTasks ||
		kind == slideKindProjectsYear || kind == slideKindGrafana || kind == slideKindMilestones
}

// dataAllowed: dürfen überhaupt Datenfolien gezeigt werden?
func (v slideViewer) dataAllowed() bool { return !v.Saver || len(v.DeptLimit) > 0 }

// imageBase: Pfad der Bildadressen.
func (v slideViewer) imageBase() string {
	if v.Saver {
		return "/schoner/slides/"
	}
	return "/terminal/slides/"
}
