// Projektmodus, Schlussprüfung vor dem Freischalten: Wege, auf denen Inhalte einer Anlage im Bau an der
// Sichtregel vorbei hätten erscheinen können (Protokoll eines Rundgangs, ausgefüllte Formulare, gespeicherte
// Störungsanalysen, Werks-Kennzahlen). Es gilt überall die vorhandene Regel (construction_sight.go);
// bei jedem Fehler gesperrt.
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"pdh/pkg/response"
)

// maintStationsLocked: hat der Wartungsauftrag (Rundgang) eine Station, die für die Person gesperrt ist?
// Der Auftrag selbst kann an einer Anlage hängen, die nicht im Bau ist.
func (h *Handler) maintStationsLocked(ctx context.Context, cs constructionSight, taskID string) bool {
	if !cs.Active() {
		return false
	}
	var locked bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_steps WHERE task_id = $1::uuid
		AND station_infra_id IS NOT NULL AND ($2 OR station_infra_id = ANY($3::uuid[])))`, taskID, cs.Broken, cs.blockedIDs()).Scan(&locked); err != nil {
		componentLog("rechte").Error().Err(err).Msg("stationen des auftrags prüfen")
		return true
	}
	return locked
}

// lockedRounds: Aufträge mit mindestens einer für die Person gesperrten Station.
func (h *Handler) lockedRounds(ctx context.Context, cs constructionSight) ([]string, error) {
	var ids []string
	err := h.db.QueryRow(ctx, `SELECT COALESCE(array_agg(DISTINCT task_id::text), '{}') FROM maintenance_task_steps
		WHERE station_infra_id IS NOT NULL AND ($1 OR station_infra_id = ANY($2::uuid[]))`, cs.Broken, cs.blockedIDs()).Scan(&ids)
	return ids, err
}

// constructionBelow: liegt unter der Anlage (oder an ihr selbst) eine für die Person gesperrte Anlage?
func (h *Handler) constructionBelow(ctx context.Context, cs constructionSight, infraID string) bool {
	if !cs.Active() {
		return false
	}
	if cs.Broken || cs.Locked(infraID) {
		return true
	}
	var locked bool
	if err := h.db.QueryRow(ctx, `WITH RECURSIVE sub AS (SELECT $1::uuid AS id UNION SELECT c.id FROM infrastructure c JOIN sub ON c.parent_id = sub.id)
		SELECT EXISTS (SELECT 1 FROM sub WHERE id = ANY($2::uuid[]))`, infraID, cs.blockedIDs()).Scan(&locked); err != nil {
		componentLog("rechte").Error().Err(err).Msg("unteranlagen prüfen")
		return true
	}
	return locked
}

// hiddenProtocolFiles: Protokoll-Dateien, die Werte einer gesperrten Station nennen – Schlüssel sind die
// Kennung und der Ablagepfad. Die Kopie an der Anlage, deren Auftrag gelöscht ist, lässt sich keiner
// Station mehr zuordnen: sie fehlt, sobald unter der Anlage etwas gesperrt ist.
func (h *Handler) hiddenProtocolFiles(ctx context.Context, cs constructionSight) (map[string]bool, error) {
	if !cs.Active() {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT a.id::text, replace(a.filepath, E'\\', '/') FROM attachments a
		WHERE a.doc_kind = 'protocol' AND (
		  EXISTS (SELECT 1 FROM maintenance_task_steps s
		           WHERE s.task_id = COALESCE(a.protocol_task_id, CASE WHEN a.ref_type = 'maintenance_task' THEN a.ref_id END)
		             AND s.station_infra_id IS NOT NULL AND ($1 OR s.station_infra_id = ANY($2::uuid[])))
		  OR (a.ref_type = 'infrastructure' AND a.protocol_task_id IS NULL AND lower(a.filename) LIKE 'wartungsprotokoll%'
		      AND EXISTS (WITH RECURSIVE sub AS (SELECT a.ref_id AS id UNION SELECT c.id FROM infrastructure c JOIN sub ON c.parent_id = sub.id)
		                  SELECT 1 FROM sub WHERE $1 OR sub.id = ANY($2::uuid[]))))`, cs.Broken, cs.blockedIDs())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		out[id], out[path] = true, true
	}
	return out, rows.Err()
}

// maintDoneSend: Rückmeldung nach dem Abschluss. Prüfpunkte einer Station im Bau stehen nur in der
// Nachricht an Personen, die die Station sehen dürfen.
func (h *Handler) maintDoneSend(ctx context.Context, p *maintProtocol, to []string, send func([]string, *maintProtocol)) {
	hidden := map[string]map[string]bool{} // Person -> gesperrte Stationen
	done := map[string]bool{}
	for _, it := range p.Checklist {
		st := it.StationInfraID
		if st == "" || done[st] {
			continue
		}
		done[st] = true
		sees := map[string]bool{}
		for _, id := range h.constructionSeers(ctx, "infrastructure", st, to) {
			sees[id] = true
		}
		for _, id := range to {
			if !sees[id] {
				if hidden[id] == nil {
					hidden[id] = map[string]bool{}
				}
				hidden[id][st] = true
			}
		}
	}
	var full []string
	for _, id := range to {
		if hidden[id] == nil {
			full = append(full, id)
			continue
		}
		c := *p
		c.Checklist = nil
		for _, it := range p.Checklist {
			if !hidden[id][it.StationInfraID] {
				c.Checklist = append(c.Checklist, it)
			}
		}
		send([]string{id}, &c)
	}
	if len(full) > 0 {
		send(full, p)
	}
}

// formInstLockCond: Bau-Sperre für Listen ausgefüllter Formulare („i“), Platzhalter $arg. Ein Formular
// mit Bezug auf eine gesperrte Anlage oder auf einen Vorgang an ihr erscheint nicht.
func formInstLockCond(cs constructionSight, arg int) (string, []any) {
	if !cs.Active() {
		return "", nil
	}
	if cs.Broken {
		return ` AND i.ref_kind NOT IN ('asset', 'record')`, nil
	}
	p := "$" + strconv.Itoa(arg) + "::uuid[]"
	var recs []string
	for _, t := range []string{"tickets", "faults", "tasks", "maintenance_tasks"} {
		recs = append(recs, "SELECT id FROM "+t+" WHERE infrastructure_id = ANY("+p+")")
	}
	return ` AND NOT COALESCE((i.ref_kind = 'asset' AND i.ref_id = ANY(` + p + `)) OR (i.ref_kind = 'record' AND i.ref_id IN (` +
		strings.Join(recs, " UNION ALL ") + `)), false)`, []any{cs.blockedIDs()}
}

// analysisHidden: nennt die gespeicherte Analyse ähnliche Störungen an gesperrten Anlagen? Sie ist ein
// Stand von früher – die Anlage kann seither in den Bau gegangen sein. Dann fehlt die ganze Analyse,
// denn auch ihr Text stützt sich auf diese Fälle.
func (h *Handler) analysisHidden(ctx context.Context, cs constructionSight, similar []string) bool {
	if !cs.Active() || len(similar) == 0 {
		return false
	}
	var hidden bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM faults WHERE id::text = ANY($1) AND infrastructure_id IS NOT NULL
		AND ($2 OR infrastructure_id = ANY($3::uuid[])))`, similar, cs.Broken, cs.blockedIDs()).Scan(&hidden); err != nil {
		componentLog("rechte").Error().Err(err).Msg("analyse prüfen")
		return true
	}
	return hidden
}

// apiConstructionContent filtert lesende Antworten der Schnittstelle, deren Inhalt der Datensatz selbst
// nicht sperrt: Protokoll-Dateien eines Rundgangs und gespeicherte Störungsanalysen.
func (h *Handler) apiConstructionContent(next http.Handler, path string) http.Handler {
	att := apiAttachmentRe.FindStringSubmatch(path)
	files := att != nil && (att[1] == "maintenance_task" || att[1] == "infrastructure")
	analysis := apiAnalysisRe.MatchString(path)
	if !files && !analysis {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, valid := h.apiTokenUser(r)
		if r.Method != http.MethodGet || !valid || h.users == nil { // ohne gültiges Token antwortet die Anmeldung mit 401
			next.ServeHTTP(w, r)
			return
		}
		u, err := h.users.GetByID(r.Context(), uid)
		if uid == "" || err != nil || u == nil {
			apiDenyJSON(w, "Kein Zugriff")
			return
		}
		cs := h.constructionSightFor(r.Context(), u.ID, string(u.Role))
		if !cs.Active() {
			next.ServeHTTP(w, r)
			return
		}
		rec := apiBuffered(next, r)
		body := rec.buf.Bytes()
		if rec.status == http.StatusOK && files {
			hidden, err := h.hiddenProtocolFiles(r.Context(), cs)
			if err != nil {
				componentLog("rechte").Error().Err(err).Msg("protokoll-dateien prüfen")
				apiDenyJSON(w, "Kein Zugriff")
				return
			}
			if len(hidden) > 0 { // sonst unverändert durchreichen
				body = filterJSONKey(body, "id", func(id string) bool { return !hidden[id] })
			}
		}
		if rec.status == http.StatusOK && analysis {
			var a struct {
				Data struct {
					Similar []struct {
						ID string `json:"id"`
					} `json:"similar_faults"`
				} `json:"data"`
			}
			err := json.Unmarshal(body, &a)
			var ids []string
			for _, s := range a.Data.Similar {
				ids = append(ids, s.ID)
			}
			if err != nil || h.analysisHidden(r.Context(), cs, ids) {
				response.Error(w, http.StatusNotFound, "keine analyse vorhanden")
				return
			}
		}
		apiSendBuffered(w, rec, body)
	})
}

// constructionPlants: alle Anlagen im Bau (unabhängig von der Person).
func (h *Handler) constructionPlants(ctx context.Context) (map[string]bool, error) {
	snap, err := h.constructionSnap(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(snap.Infra))
	for id := range snap.Infra {
		out[id] = true
	}
	return out, nil
}

// kennzahlPlants: Anlagen einer Auswertung. Anlagen im Bau zählen für niemanden in Werks-Kennzahlen
// (Entwurf Projektmodus 4.3) – außer die Auswertung einer solchen Anlage selbst (selected).
func (h *Handler) kennzahlPlants(ctx context.Context, ids []string, selected string) ([]string, error) {
	bau, err := h.constructionPlants(ctx)
	if err != nil {
		return nil, err
	}
	if len(bau) == 0 || bau[selected] {
		return ids, nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !bau[id] {
			out = append(out, id)
		}
	}
	return out, nil
}
