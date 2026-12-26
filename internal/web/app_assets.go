package web

import (
	"net/http"
)

// appAssetsMax: so viele Anlagen liefert GET /api/app/v1/assets höchstens (Variable,
// damit der Test die Grenze klein setzen kann).
var appAssetsMax = 5000

// AppAssetsAPI: GET /api/app/v1/assets – Anlagen für den Offline-Speicher der App
// (Auswahl beim Melden einer Störung ohne Verbindung). Es kommen nur sichtbare
// Anlagen (eine ausgeblendete fehlt samt Unterbaum) im Abteilungsbereich des
// Benutzers (Anlagen ohne Abteilung für alle, wie appInfraInScope) und nur, wenn das Gerät samt Benutzer melden darf; sonst bleibt
// die Liste leer. Der Pfad ist derselbe wie bei /scan (assetPathExpr: Wurzel › … › Name).
// Namen von Vorfahren außerhalb des Bereichs oder für die Person im Bau gesperrt stehen nicht im Pfad.
// Eine einzige Abfrage: der Pfad wird von der Wurzel her aufgebaut, der Bereich über die
// wirksame Abteilung (infrastructure_department) einmal für alle Zeilen geprüft.
func (h *Handler) AppAssetsAPI(w http.ResponseWriter, r *http.Request) {
	items := []map[string]any{}
	truncated := false
	if h.appMayReport(r) {
		scopeAll, deps := true, []string{}
		u := getUser(r)
		scope, err := h.deptScopeForErr(r.Context(), u.ID, string(u.Role))
		if err != nil { // nie „keine Grenze“, wenn die Abteilung nicht zu ermitteln ist
			appUnavailable(w, err, "assets", "", "abteilung ermitteln")
			return
		}
		if d := scope.deptList(); d != nil {
			scopeAll, deps = false, d
		}
		cs := h.constructionSight(r)
		rows, err := h.db.Query(r.Context(), `
			WITH RECURSIVE tree AS (
				-- up: Namen, die Nachfahren nennen dürfen; path: der eigene Pfad samt eigenem Namen
				SELECT i.id, i.name::text AS name, CASE WHEN `+appInfraNamed("i.id")+` THEN i.name::text END AS up,
				       CASE WHEN `+appInfraVisible("i.id")+` THEN i.name::text END AS path
				  FROM infrastructure i WHERE i.parent_id IS NULL AND i.hidden_at IS NULL
				UNION ALL
				SELECT c.id, c.name::text, NULLIF(concat_ws(' › ', tree.up, CASE WHEN `+appInfraNamed("c.id")+` THEN c.name::text END), ''),
				       NULLIF(concat_ws(' › ', tree.up, CASE WHEN `+appInfraVisible("c.id")+` THEN c.name::text END), '')
				  FROM infrastructure c JOIN tree ON c.parent_id = tree.id
				 WHERE c.hidden_at IS NULL
			)
			SELECT t.id::text, t.name, t.path FROM tree t
			 WHERE `+appInfraVisible("t.id")+`
			 ORDER BY t.path, t.name, t.id
			 LIMIT $3`, scopeAll, deps, appAssetsMax+1, cs.Broken, constructionBlockedIDs(cs))
		if err != nil {
			appUnavailable(w, err, "assets", "", "anlagenliste laden")
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id, name, path string
			if err := rows.Scan(&id, &name, &path); err != nil {
				appUnavailable(w, err, "assets", "", "anlagenliste lesen")
				return
			}
			// im Bau: Beteiligte sehen alles; sonst nur der oberste Knoten mit Kennzeichen
			item := map[string]any{"id": id, "name": name, "path": path}
			if cs.Locked(id) {
				if cs.Broken || cs.Root[id] != id {
					continue
				}
				item["construction"] = true
			} else if cs.Root[id] != "" {
				item["construction"] = true
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			appUnavailable(w, err, "assets", "", "anlagenliste lesen")
			return
		}
		if len(items) > appAssetsMax {
			items, truncated = items[:appAssetsMax], true
		}
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": truncated})
}
