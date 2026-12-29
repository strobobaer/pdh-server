package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
)

// Schreibschutz archivierter Vorgänge (0.82.102): Ein archivierter Eintrag (archived_at
// gesetzt) lässt sich auf keinem Weg ändern, bis er aus dem Archiv zurückgeholt ist. Lesen
// bleibt erlaubt; „erledigt“ (abgeschlossen, noch nicht archiviert) bleibt bearbeitbar.
//
// Zentral an zwei Stellen:
//   - ArchivedWriteGuard (Middleware im Wurzel-Router nach der Rechte-Sperre) für alle
//     Schreibwege, deren Pfad den Vorgang nennt (Web und /api/v1);
//   - recordWritable für Wege, deren Vorgang nicht im Pfad steht (Zeit starten,
//     Kalender, Zuweisung, Abschluss-Assistent …).

// archiveGuardPaths: Schreibwege mit Vorgang im Pfad, die scopeTarget nicht kennt
// (Pfad ohne /api/v1). refType "" = aus dem Pfad (Gruppe 1).
var archiveGuardPaths = []struct {
	re      *regexp.Regexp
	refType string
}{
	{regexp.MustCompile(`^/assignments/([a-z_]+)/` + uuidRe + `$`), ""},
	{regexp.MustCompile(`^/work/([a-z_]+)/` + uuidRe + `/move$`), ""},
	{regexp.MustCompile(`^/planner/maintenance/` + uuidRe + `$`), "maintenance_task"},
	{regexp.MustCompile(`^/checklists/task/` + uuidRe + `(?s:/.*)?$`), "maintenance_task"},
}

// archiveReopenRe: Zurückholen aus dem Archiv – der einzige Schreibweg, der an einem
// archivierten Vorgang gehen muss.
var archiveReopenRe = regexp.MustCompile(`^/records/[a-z_]+/` + uuidRe + `/reopen$`)

// Anhang bzw. Zeitbuchung über ihre eigene Kennung (Schnittstelle): der Vorgang steht
// in der Zeile.
var (
	archiveAttachmentRe = regexp.MustCompile(`^/attachments/` + uuidRe + `$`)
	archiveTimeEntryRe  = regexp.MustCompile(`^/time/` + uuidRe + `$`)
)

func isWriteMethod(m string) bool {
	return m == http.MethodPost || m == http.MethodPut || m == http.MethodPatch || m == http.MethodDelete
}

// archiveGuardTarget: Art im Archiv und Kennung des Vorgangs, den ein Schreibweg ändert
// (Pfad ohne /api/v1); ok = false, wenn der Weg keinen archivierbaren Vorgang nennt.
// lookup: Kennung eines Anhangs bzw. einer Zeitbuchung, deren Vorgang erst zu lesen ist.
func archiveGuardTarget(method, path string, api bool) (kind, id, lookup string, ok bool) {
	if method == http.MethodPost && archiveReopenRe.MatchString(path) {
		return "", "", "", false
	}
	if api && method == http.MethodDelete {
		if m := archiveAttachmentRe.FindStringSubmatch(path); m != nil {
			return "attachment", "", m[1], true
		}
		if m := archiveTimeEntryRe.FindStringSubmatch(path); m != nil {
			return "time_entry", "", m[1], true
		}
	}
	if rt, rid, hit := scopeTarget(path); hit {
		if k, known := archive.KindOf(rt); known {
			return k, rid, "", true
		}
		return "", "", "", false
	}
	for _, p := range archiveGuardPaths {
		m := p.re.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		rt, rid := p.refType, m[len(m)-1]
		if rt == "" {
			rt = refAlias(m[1])
		}
		if k, known := archive.KindOf(rt); known {
			return k, rid, "", true
		}
		return "", "", "", false
	}
	return "", "", "", false
}

// archiveRefOf: Vorgang eines Anhangs bzw. einer Zeitbuchung (ok = false: keiner oder
// keiner, der archiviert wird).
func (h *Handler) archiveRefOf(ctx context.Context, what, id string) (kind, refID string, ok bool, err error) {
	var sql string
	switch what {
	case "attachment":
		sql = `SELECT ref_type::text, ref_id::text FROM attachments WHERE id = $1::uuid`
	case "time_entry":
		sql = `SELECT COALESCE(ref_type::text, ''), COALESCE(ref_id::text, '') FROM time_entries WHERE id = $1::uuid`
	default:
		return "", "", false, nil
	}
	var rt string
	if err := h.db.QueryRow(ctx, sql, id).Scan(&rt, &refID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", false, nil
		}
		return "", "", false, err
	}
	k, known := archive.KindOf(rt)
	if !known || refID == "" {
		return "", "", false, nil
	}
	return k, refID, true, nil
}

// ArchivedWriteGuard sperrt Schreibwege (POST, PUT, PATCH, DELETE) an archivierten
// Vorgängen mit 423 und dem Sperrtext – im Web als Meldung (htmx, fetch) bzw. Text, an
// der Schnittstelle als JSON. Ausnahme: POST /records/{art}/{id}/reopen.
//
// Die Sperre verrät nichts, was der Anfragende nicht sehen darf: Ohne gültige Anmeldung
// (kein bestimmbarer Benutzer – wie die Rechte-Sperre bei uid == "") geht die Anfrage an
// die Route, die selbst ablehnt. 423 gibt es nur, wenn der Benutzer den archivierten Vorgang
// sehen darf (Abteilungssicht wie recordInScope). Sieht er ihn nicht, bleibt er trotzdem
// gesperrt: Pfade, die die Abteilungsprüfung kennt (scopeTarget), gehen an sie weiter (403);
// Anhänge und Zeitbuchungen über ihre eigene Kennung bekommen 404 „nicht gefunden“. Die
// übrigen Wege (archiveGuardPaths) prüfen die Abteilung nicht selbst: dort prüft die Sperre
// die Sicht vor dem Archivstatus und antwortet bei fremden Vorgängen immer 403 mit dem
// Abteilungstext, archiviert oder nicht. Ein Fehler bei der Sichtprüfung sperrt (503).
func (h *Handler) ArchivedWriteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isWriteMethod(r.Method) || h.db == nil || isPrintConfirm(r.Method, r.URL.Path) { // Archiviertes bleibt druckbar
			next.ServeHTTP(w, r)
			return
		}
		path, api := r.URL.Path, false
		if p, cut := strings.CutPrefix(path, "/api/v1/"); cut {
			path, api = "/"+p, true
		}
		kind, id, lookup, ok := archiveGuardTarget(r.Method, path, api)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		uid, _ := h.requestCredentials(r)
		if uid == "" {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		// Wege aus archiveGuardPaths (Zuweisen, Board, Planer, Checklisten): ihre Handler prüfen
		// die Abteilung nicht selbst. Deshalb hier zuerst die Sicht – nicht sichtbar → 403, ob
		// archiviert oder nicht (sonst verriete der Unterschied den Archivstatus).
		own := lookup == "" && !scopeHit(path)
		if own {
			visible, err := h.recordInScopeErr(ctx, h.scopeForUserID(ctx, uid), kind, id)
			if err != nil {
				componentLog("archiv").Error().Err(err).Str("art", kind).Str("id", id).Msg("archiv-prüfung: sicht")
				archiveDeny(w, r, http.StatusServiceUnavailable, tr(h.requestLang(r), "Archiv-Prüfung nicht möglich – bitte später erneut versuchen."))
				return
			}
			if !visible {
				archiveDeny(w, r, http.StatusForbidden, tr(h.requestLang(r), "Kein Zugriff: Dieser Vorgang gehört zu einer anderen Abteilung."))
				return
			}
		}
		if lookup != "" {
			k, refID, found, err := h.archiveRefOf(ctx, kind, lookup)
			if err != nil {
				archiveDeny(w, r, http.StatusServiceUnavailable, tr(h.requestLang(r), "Archiv-Prüfung nicht möglich – bitte später erneut versuchen."))
				return
			}
			if !found {
				next.ServeHTTP(w, r)
				return
			}
			kind, id = k, refID
		}
		archived, err := archive.Archived(ctx, h.db, kind, id)
		if err != nil {
			componentLog("archiv").Error().Err(err).Str("art", kind).Str("id", id).Msg("archiv-prüfung")
			archiveDeny(w, r, http.StatusServiceUnavailable, tr(h.requestLang(r), "Archiv-Prüfung nicht möglich – bitte später erneut versuchen."))
			return
		}
		if !archived {
			next.ServeHTTP(w, r)
			return
		}
		if own { // Sicht oben schon geprüft
			archiveDeny(w, r, http.StatusLocked, tr(h.requestLang(r), "Archiviert – zuerst aus dem Archiv zurückholen."))
			return
		}
		visible, err := h.recordInScopeErr(ctx, h.scopeForUserID(ctx, uid), kind, id)
		switch {
		case err != nil:
			componentLog("archiv").Error().Err(err).Str("art", kind).Str("id", id).Msg("archiv-prüfung: sicht")
			archiveDeny(w, r, http.StatusServiceUnavailable, tr(h.requestLang(r), "Archiv-Prüfung nicht möglich – bitte später erneut versuchen."))
		case visible:
			archiveDeny(w, r, http.StatusLocked, tr(h.requestLang(r), "Archiviert – zuerst aus dem Archiv zurückholen."))
		case lookup == "" && scopeHit(path):
			next.ServeHTTP(w, r) // die Abteilungsprüfung danach antwortet 403
		case lookup != "":
			archiveDeny(w, r, http.StatusNotFound, tr(h.requestLang(r), "nicht gefunden"))
		default:
			archiveDeny(w, r, http.StatusForbidden, tr(h.requestLang(r), "Kein Zugriff: Dieser Vorgang gehört zu einer anderen Abteilung."))
		}
	})
}

// scopeHit: prüft die Abteilungs-Middleware (DepartmentScopeMiddleware bzw.
// APIDepartmentScope, Pfad ohne /api/v1) diesen Pfad selbst?
func scopeHit(path string) bool {
	_, _, ok := scopeTarget(path)
	return ok
}

// archiveDeny: Antwort der Archiv-Sperre – JSON für Schnittstelle, htmx und fetch, sonst Text.
func archiveDeny(w http.ResponseWriter, r *http.Request, code int, msg string) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("HX-Request") == "true" || strings.Contains(r.Header.Get("Accept"), "json") {
		b, _ := json.Marshal(struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}{false, msg})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(b)
		return
	}
	http.Error(w, msg, code)
}

// recordWritable: nil, wenn der Vorgang geändert werden darf; archive.ErrArchived, wenn er
// archiviert ist. Arten, die nicht archiviert werden, und Vorgänge, die es nicht gibt,
// gelten als änderbar (der Schreibweg meldet dann selbst „nicht gefunden“).
func (h *Handler) recordWritable(ctx context.Context, refType, id string) error {
	if h == nil || h.db == nil || id == "" {
		return nil
	}
	kind, ok := archive.KindOf(refAlias(refType))
	if !ok {
		return nil
	}
	archived, err := archive.Archived(ctx, h.db, kind, id)
	if err != nil {
		return err
	}
	if archived {
		return archive.ErrArchived
	}
	return nil
}

// recordArchived: ist der Vorgang archiviert? Fehler zählen als „archiviert“ (lieber
// nur lesen als ungeprüft schreiben).
func (h *Handler) recordArchived(ctx context.Context, refType, id string) bool {
	return h.recordWritable(ctx, refType, id) != nil
}

// archiveBlockMsg: Sperrtext in der Sprache der Anfrage.
func (h *Handler) archiveBlockMsg(r *http.Request) string {
	return tr(h.requestLang(r), "Archiviert – zuerst aus dem Archiv zurückholen.")
}
