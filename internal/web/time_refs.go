package web

// Zeit auf Vorgänge buchen (0.82.142): Sichtprüfung des Vorgangs beim Buchen (timeTargetInput) und die
// Vorgangssuche des Fensters „Zeit manuell erfassen“ (GET /time/refs). Gebucht werden darf, wer den Vorgang
// sehen darf oder an ihm beteiligt ist – dieselbe Regel wie Strg+K (paletteRecords) und die App.

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/timetracking"
)

// timeRefKinds: Vorgangsarten, die das Fenster und die Prüfung kennen (Schlüssel = ref_type).
var timeRefKinds = []string{"fault", "ticket", "task", "maintenance"}

// timeRefTable: Tabelle je Vorgangsart (Alias r in den Abfragen).
var timeRefTable = map[string]string{"fault": "faults", "ticket": "tickets", "task": "tasks", "maintenance": "maintenance_tasks"}

// timeRefKnown: gehört ref_type zu den geprüften Vorgangsarten?
func timeRefKnown(kind string) bool {
	_, ok := timeRefTable[kind]
	return ok
}

// timeRefChecked: Bezüge, die beim Buchen auf Sicht geprüft werden – die Vorgangsarten und Projekte.
func timeRefChecked(kind string) bool {
	return timeRefKnown(kind) || kind == string(timetracking.RefProject)
}

var msgTimeRefGone = uiError("Vorgang nicht gefunden.")

// apiTimeRef: Vorgang einer Buchung über die Schnittstelle (/api/v1/time) – dieselbe Prüfung und Antwort wie die Seite.
func (h *Handler) apiTimeRef(r *http.Request, in *timetracking.CreateEntryInput) (int, string) {
	if in.RefID == "" || !timeRefChecked(string(in.RefType)) {
		return 0, ""
	}
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, msg
	}
	if _, ok := h.timeRefVisible(req, string(in.RefType), in.RefID); !ok {
		return http.StatusNotFound, tr(h.requestLang(req), msgTimeRefGone.Error())
	}
	return 0, ""
}

// timeRefCanSee: darf die Person den Vorgang sehen? Dieselbe Regel wie auf seiner Seite (canViewRec).
func (h *Handler) timeRefCanSee(r *http.Request, kind, id string) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && h.canViewRec(r, myWorkKind[kind].scopeRef, id)
}

// timeRefVisible: Titel des Vorgangs, wenn er besteht und die Person ihn sehen darf (Abteilung und Bau-Sperre in
// der Abfrage, danach Recht am Datensatz oder beteiligt). Archivierte zählen hier mit – die Ablehnung 423 kommt
// vom Wächter der Zeiterfassung. ok=false → 404.
func (h *Handler) timeRefVisible(r *http.Request, kind, id string) (title string, ok bool) {
	if kind == string(timetracking.RefProject) { // wie die Projektseite
		if h.db == nil || !bareUUIDRe.MatchString(id) || !h.msSees(r, id) {
			return "", false
		}
		err := h.db.QueryRow(r.Context(), `SELECT name FROM projects WHERE id = $1::uuid`, id).Scan(&title)
		return title, err == nil
	}
	table, known := timeRefTable[kind]
	if !known || h.db == nil || !isUUIDString(id) {
		return "", false
	}
	u := getUser(r)
	var scope *deptScope
	if u != nil {
		scope = h.scopeForUserID(r.Context(), u.ID)
	}
	cond, args := sightSQL(scope, myWorkKind[kind].scopeRef, "r", 1)
	args = append([]any{id}, args...)
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(r.title, '') FROM `+table+` r WHERE r.id = $1::uuid`+cond, args...).Scan(&title); err != nil {
		return "", false
	}
	if !h.timeRefCanSee(r, kind, id) {
		return "", false
	}
	return title, true
}

// timeRefInput: Vorgang einer Buchung ohne Zielart prüfen und – mit ref_title=1 – die Beschreibung aus dem
// geprüften Titel setzen. production bleibt wie bisher. Bei Ablehnung ist die Antwort schon geschrieben (false).
func (h *Handler) timeRefInput(w http.ResponseWriter, r *http.Request, in *timetracking.CreateEntryInput) bool {
	kind := string(in.RefType)
	if !timeRefChecked(kind) {
		return true
	}
	lang := h.requestLang(r)
	title, ok := h.timeRefVisible(r, kind, in.RefID)
	if !ok {
		http.Error(w, tr(lang, msgTimeRefGone.Error()), http.StatusNotFound)
		return false
	}
	if r.FormValue("ref_title") == "1" {
		note, fine := zeitText(in.Description)
		desc := timeRefLabel(in.RefType) + ": " + strings.Join(strings.Fields(title), " ")
		if note != "" {
			desc += " – " + note
		}
		if !fine || utf8.RuneCountInString(desc) > zeitTextMax {
			http.Error(w, tr(lang, uiError("Der Text ist zu lang (höchstens 200 Zeichen).").Error()), http.StatusBadRequest)
			return false
		}
		in.Description = desc
	}
	return true
}

// timeRefOption: ein Treffer der Vorgangssuche.
type timeRefOption struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Infra  string `json:"infra,omitempty"`
}

const (
	timeRefsMine    = 20 // ohne Suchtext: so viele eigene offene Vorgänge
	timeRefsPerKind = 10 // mit Suchtext: so viele je Art
	timeRefsQueryMx = 80 // längster Suchtext
)

// timeRefsQuery prüft den Suchtext: ok=false bei mehr als 80 Zeichen.
func timeRefsQuery(q string) (string, bool) {
	q = strings.TrimSpace(q)
	return q, utf8.RuneCountInString(q) <= timeRefsQueryMx
}

// TimeRefsWeb: GET /time/refs?q= – Vorgänge zum Buchen im Fenster „Zeit manuell erfassen“: ohne Suchtext die
// eigenen offenen, mit Suchtext (2–80 Zeichen) Titel oder Kennung; nur nicht archivierte, nur sichtbare.
func (h *Handler) TimeRefsWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	lang := h.requestLang(r)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if u == nil || u.IsSystemUser {
		timeJSONErr(w, http.StatusForbidden, tr(lang, uiError("Nicht für das Terminal.").Error()))
		return
	}
	q, ok := timeRefsQuery(r.URL.Query().Get("q"))
	if !ok {
		timeJSONErr(w, http.StatusBadRequest, tr(lang, uiError("Der Suchtext ist zu lang (höchstens 80 Zeichen).").Error()))
		return
	}
	out := []timeRefOption{}
	if h.db == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": out})
		return
	}
	ctx := r.Context()
	label := h.constructionLabeler(r)
	type cand struct {
		timeRefOption
		infraID string
	}
	var cands []cand
	if q == "" {
		// alle Arten: eigene offene Vorgänge sind beteiligt, die Sicht prüft timeRefCanSee unten
		rows, err := h.myOpenWork(ctx, u.ID, timeRefKinds, timeRefsMine)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("eigene vorgänge lesen")
			timeJSONErr(w, http.StatusInternalServerError, tr(lang, uiError("Daten nicht verfügbar").Error()))
			return
		}
		for _, x := range rows {
			cands = append(cands, cand{timeRefOption{Kind: x.Type, ID: x.ID, Title: joinSub(vorgNrOf(x.Type, x.Number), x.Title), Status: x.Status}, x.AssetID})
		}
	} else if utf8.RuneCountInString(q) >= 2 {
		pat := "%" + escapeLike(q) + "%"
		scope := h.scopeForUserID(ctx, u.ID)
		for _, k := range timeRefKinds {
			cond, extra := sightSQL(scope, myWorkKind[k].scopeRef, "r", 2)
			args := append([]any{pat, q}, extra...)
			// Titel mit Vorgangsnummer („ST-0012 · …“); Suche auch nach der Nummer
			titleSQL, numSQL := `COALESCE(r.title, '')`, `''`
			if art, ok := vorgnr.ArtOf(k); ok {
				numSQL = vorgnr.SQL(art, "r")
				titleSQL = numSQL + ` || ' · ' || ` + titleSQL
			}
			rows, err := h.db.Query(ctx, `SELECT r.id::text, `+titleSQL+`, r.status::text, COALESCE(r.infrastructure_id::text, '')
				FROM `+timeRefTable[k]+` r
				WHERE (r.title ILIKE $1 OR `+numSQL+` ILIKE $1 OR r.id::text = lower($2)) AND r.archived_at IS NULL`+cond+`
				ORDER BY r.updated_at DESC LIMIT 100`, args...)
			if err != nil {
				componentLog("zeit").Error().Err(err).Str("art", k).Msg("vorgänge suchen")
				continue
			}
			n := 0
			var found []cand
			for rows.Next() {
				var c cand
				if rows.Scan(&c.ID, &c.Title, &c.Status, &c.infraID) == nil {
					c.Kind = k
					found = append(found, c)
				}
			}
			rows.Close()
			for _, c := range found {
				if n >= timeRefsPerKind {
					break
				}
				if h.timeRefCanSee(r, k, c.ID) {
					cands = append(cands, c)
					n++
				}
			}
		}
	}
	for _, c := range cands {
		if q == "" && !h.timeRefCanSee(r, c.Kind, c.ID) {
			continue
		}
		o := c.timeRefOption
		o.Status = tr(lang, statusWordFor(o.Status))
		if c.infraID != "" {
			o.Infra, _ = label(c.infraID, h.infraPath(ctx, c.infraID))
		}
		out = append(out, o)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": out})
}

// timeJSONErr: Fehler der Zeit-Endpunkte als JSON {"error": "<Satz>"} (nie Datenbanktext).
func timeJSONErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
