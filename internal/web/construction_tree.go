package web

import (
	"context"
	"errors"
	"net/http"

	"pdh/internal/core/infrastructure"
)

// Projektmodus B1, Aufgabe 6: Anlagen im Bau in den Bäumen, in der Anlagen-Auswahl und in
// Strg+K. Eine Regel für alle (markConstruction bzw. markAPIConstruction mit derselben
// Entscheidung constructionNodeState): Nicht-Mitglieder sehen vom gesperrten Teilbaum nur den
// obersten Knoten – ausgegraut, mit Schild „Im Bau“, ohne Verweis, ohne Unteranlagen und ohne
// weitere Angaben; Mitglieder (und das Sonderrecht) sehen alles mit Schild.

// constructionNodeState: gesperrt (nur der Knoten selbst bleibt sichtbar) bzw. im Bau.
func constructionNodeState(cs constructionSight, id string) (locked, construction bool) {
	if cs.Locked(id) {
		return true, true
	}
	return false, cs.Root[id] != ""
}

// markConstruction kennzeichnet einen Anlagenbaum für eine Person (rein, verändert die Eingabe
// nicht). Gesperrte Knoten bleiben als oberster Knoten mit Locked, ohne Kinder und ohne Angaben
// außer Name und Typ; alles darunter fällt weg. project liefert Projektname und Mitgliederzahl für
// Knoten im Bau, die die Person sehen darf (nil = keine Angaben).
func markConstruction(nodes []InfraNodeView, cs constructionSight, project func(infraID string) (name string, members int)) []InfraNodeView {
	if nodes == nil || (!cs.Active() && len(cs.Root) == 0) {
		return nodes
	}
	out := make([]InfraNodeView, 0, len(nodes))
	for _, n := range nodes {
		locked, construction := constructionNodeState(cs, n.ID)
		if locked {
			out = append(out, InfraNodeView{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: n.Path,
				Type: n.Type, TypeLabel: n.TypeLabel, TypeIcon: n.TypeIcon, TypeBg: n.TypeBg,
				Construction: true, Locked: true})
			continue
		}
		if construction {
			n.Construction = true
			if project != nil {
				n.ConstructionProject, n.ConstructionMembers = project(n.ID)
			}
		}
		n.Children = markConstruction(n.Children, cs, project)
		out = append(out, n)
	}
	return out
}

// constructionTreeSight: Sicht der angemeldeten Person und Projektangaben aus EINEM Stand
// (ein Schnappschuss je Anfrage). Den Projektnamen gibt es nur mit Sicht auf das Projekt
// (Entwurf 4.3), die Mitgliederzahl immer; geprüft wird je Projekt einmal.
func (h *Handler) constructionTreeSight(r *http.Request) (constructionSight, func(string) (string, int)) {
	uid, role := "", ""
	if u := getUser(r); u != nil {
		uid, role = u.ID, string(u.Role)
	}
	snap, err := h.constructionSnap(r.Context())
	cs := h.constructionSightOf(snap, err, uid, role)
	if err != nil || snap == nil || len(snap.Infra) == 0 {
		return cs, nil
	}
	names := map[string]string{}
	checked := map[string]bool{}
	return cs, func(id string) (string, int) {
		in, ok := snap.Infra[id]
		if !ok {
			return "", 0
		}
		pid := in.ProjectID
		if !checked[pid] {
			checked[pid] = true
			if h.canViewRec(r, "project", pid) {
				names[pid] = snap.Name[pid]
			}
		}
		return names[pid], len(snap.People[pid])
	}
}

// infraTreeFor: Anlagenbaum für die Seiten und Bäume der angemeldeten Person (mit Bau-Sperre).
// Roh (infraTreeRaw) nur für Hintergrundläufe und die Ausnahmeliste (TestInfraTreeRawCallers).
func (h *Handler) infraTreeFor(r *http.Request) []InfraNodeView {
	nodes := h.infraTreeRaw(r.Context())
	cs, project := h.constructionTreeSight(r)
	return markConstruction(nodes, cs, project)
}

// InfraAPITree: GET /api/v1/infrastructure/tree (Anlagen-Auswahl) mit derselben Regel wie
// markConstruction; die Person kommt aus middleware.UserIDKey (apiReq). Ist sie nicht lesbar,
// gilt die Sicht ohne Person: alles im Bau gesperrt.
func (h *Handler) InfraAPITree(r *http.Request, tree []*infrastructure.Infrastructure) []*infrastructure.Infrastructure {
	req, code, _ := h.apiReq(r, apiNoPerm)
	if code != 0 {
		req = r // ohne Person: getUser liefert den Gast ohne Kennung
	}
	cs, _ := h.constructionTreeSight(req)
	return markAPIConstruction(tree, cs)
}

// ── Kopieren und Verschieben ──

// infraCopyConstructionAllowed: Kopieren nimmt nichts aus dem Bau mit, das die Person nicht sehen
// darf – weder die Quelle noch (mit Unteranlagen) eine Anlage darunter, auch inaktive nicht. Jeder
// Fehler und ein nicht ladbarer Stand sperren.
func (h *Handler) infraCopyConstructionAllowed(r *http.Request, srcID string, withChildren bool) error {
	cs := h.constructionSight(r)
	if !cs.Active() {
		return nil
	}
	if cs.Locked(srcID) {
		return errConstructionLocked
	}
	if !withChildren {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `WITH RECURSIVE sub AS (
			SELECT id, 0 AS depth FROM infrastructure WHERE id::text = $1
			UNION ALL SELECT i.id, s.depth + 1 FROM infrastructure i JOIN sub s ON i.parent_id = s.id WHERE s.depth < 50)
		SELECT id::text FROM sub`, srcID)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: teilbaum der kopie laden")
		return errConstructionLocked
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			componentLog("rechte").Error().Err(err).Msg("anlage im bau: teilbaum der kopie lesen")
			return errConstructionLocked
		}
		if cs.Locked(id) {
			return errConstructionLocked
		}
	}
	if err := rows.Err(); err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: teilbaum der kopie lesen")
		return errConstructionLocked
	}
	return nil
}

// errConstructionMove: Ablehnung, wenn eine Anlage ohne Sonderrecht aus dem Bau heraus, in den Bau
// hinein oder in einen anderen Bau wandern soll.
var errConstructionMove = errors.New("Kein Zugriff: Aus einer Anlage im Bau heraus oder in sie hinein verschiebt nur, wer das Sonderrecht „Anlagen im Bau“ hat.")

// constructionRootOf: oberster Knoten im Bau an oder über einer Anlage ("" = nicht im Bau) – wie
// die Sicht infrastructure_construction, aber nur für diese eine Anlage.
func constructionRootOf(ctx context.Context, q rowQuerier, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	var root string
	err := q.QueryRow(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, construction_project_id, 0 AS depth FROM infrastructure WHERE id::text = $1
			UNION ALL SELECT p.id, p.parent_id, p.construction_project_id, u.depth + 1
			  FROM up u JOIN infrastructure p ON p.id = u.parent_id WHERE u.construction_project_id IS NULL AND u.depth < 50)
		SELECT COALESCE((SELECT id::text FROM up WHERE construction_project_id IS NOT NULL ORDER BY depth LIMIT 1), '')`, id).Scan(&root)
	return root, err
}

// infraConstructionMoveAllowed (Plan Aufgabe 10, als Abnahmebedingung schon mit Aufgabe 6): Wandert
// eine Anlage unter parentID ("" = oberste Ebene) und ändert sich dadurch ihr oberster Knoten im Bau
// (aus dem Bau heraus, in den Bau hinein, in einen anderen Bau), braucht es zusätzlich das
// Sonderrecht an der Anlage (in ihrer Abteilung). Eine Anlage mit eigenem Kennzeichen bleibt ihr
// eigener oberster Knoten (Verschachteln lehnt der Auslöser ab). Gelesen wird mit q (in infraMove
// die Transaktion); jeder Fehler sperrt.
func (h *Handler) infraConstructionMoveAllowed(r *http.Request, q rowQuerier, id, parentID string) error {
	ctx := r.Context()
	oldRoot, err := constructionRootOf(ctx, q, id)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: oberster knoten laden")
		return errConstructionMove
	}
	newRoot := oldRoot
	if oldRoot != id { // ein eigenes Kennzeichen wandert mit
		if newRoot, err = constructionRootOf(ctx, q, parentID); err != nil {
			componentLog("rechte").Error().Err(err).Msg("anlage im bau: oberster knoten des ziels laden")
			return errConstructionMove
		}
	}
	if newRoot == oldRoot {
		return nil
	}
	// Sonderrecht in den Abteilungen der Anlage – über hasPermRec (Bau-Sperre, ein Lesefehler heißt nein)
	if h.rbac == nil || !h.hasPermRec(r, permConstruction, "infrastructure", id) {
		return errConstructionMove
	}
	return nil
}

// markAPIConstruction: markConstruction für den Baum der Schnittstelle (verändert die Eingabe nicht).
func markAPIConstruction(nodes []*infrastructure.Infrastructure, cs constructionSight) []*infrastructure.Infrastructure {
	if nodes == nil || (!cs.Active() && len(cs.Root) == 0) {
		return nodes
	}
	out := make([]*infrastructure.Infrastructure, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		locked, construction := constructionNodeState(cs, n.ID)
		if locked {
			out = append(out, &infrastructure.Infrastructure{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Type: n.Type,
				Active: n.Active, UnderConstruction: true, Locked: true})
			continue
		}
		c := *n
		c.UnderConstruction = construction
		c.Children = markAPIConstruction(n.Children, cs)
		out = append(out, &c)
	}
	return out
}
