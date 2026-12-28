package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"pdh/internal/core/assignees"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/storage"
	"pdh/internal/core/vorgnr"
	"pdh/pkg/middleware"
)

// PDH-System: technischer Benutzer (Migration 072), der automatische
// Hinweise im Chat verschickt - Aenderungen an Vorgaengen, Bereinigungslaeufe,
// Datensicherungen. Er ist inaktiv, hat kein gueltiges Passwort und kann
// sich daher nie anmelden.
const pdhSystemUserID = "00000000-0000-4000-8000-00000000d0d1"

// pdhGuestUserID: Benutzer "Gast" (Migration 272) - Autor der Meldungen, die jemand ueber den Link des
// Leitstands ohne Anmeldung eintraegt.
const pdhGuestUserID = "00000000-0000-4000-8000-00000000d0d2"

// recordModuleInfo: Anzeigename, Detail-URL und Titel-Ausdruck je Modul.
type recordModuleInfo struct {
	Label, Path, Table, TitleExpr, Icon string // Icon leer bei Vorgangsarten: ihr Symbol steht im Register (recordModuleIcon)
}

var recordModules = map[string]recordModuleInfo{
	"ticket":           {"Ticket", "/tickets/", "tickets", vorgnr.SQLTitle(vorgnr.Ticket, "", "title"), ""},
	"fault":            {"Störung", "/faults/", "faults", vorgnr.SQLTitle(vorgnr.Stoerung, "", "title"), ""},
	"task":             {"Aufgabe", "/tasks/", "tasks", vorgnr.SQLTitle(vorgnr.Aufgabe, "", "title"), ""},
	"project":          {"Projekt", "/projects/", "projects", vorgnr.SQLTitle(vorgnr.Projekt, "", "name"), ""},
	"maintenance_task": {"Wartung", "/maintenance/tasks/", "maintenance_tasks", vorgnr.SQLTitle(vorgnr.Wartung, "", "title"), ""},
	"infrastructure":   {"Anlage", "/infrastructure/", "infrastructure", "name", "ti-building-factory-2"},
	"part":             {"Ersatzteil", "/inventory/", "spare_parts", "part_number || ' · ' || name", "ti-package"},
	"storage":          {"Lagerplatz", "/storage/", "storage_nodes", "name", "ti-building-warehouse"},
	"business_partner": {"Hersteller/Lieferant", "/directory/", "business_partners", "name", "ti-building-store"},
	"kvp":              {"KVP-Vorschlag", "/kvp/", "kvp_ideas", "'KVP-' || lpad(number::text, greatest(4, length(number::text)), '0') || ' · ' || title", ""},
	"setup": {"Rüstzeit", "/setup/", "setup_times", `CASE WHEN kind = 'clean' THEN 'Ordnung & Sauberkeit RZ-' || lpad(number::text, greatest(4, length(number::text)), '0')
		ELSE 'RZ-' || lpad(number::text, greatest(4, length(number::text)), '0') || ' · ' ||
		COALESCE(NULLIF(button_name, ''), (SELECT sr.name FROM setup_reasons sr WHERE sr.id = reason_id), '') END`, ""},
}

// recordModuleOrder: feste Reihenfolge fuer Uebersichten.
var recordModuleOrder = []string{"ticket", "fault", "task", "project", "maintenance_task", "infrastructure", "part", "storage", "business_partner", "kvp", "setup"}

func (h *Handler) recordTitle(ctx context.Context, module, id string) string {
	mi, ok := recordModules[module]
	if !ok || h.db == nil {
		return ""
	}
	var t string
	_ = h.db.QueryRow(ctx, fmt.Sprintf(`SELECT COALESCE(%s, '') FROM %s WHERE id = $1::uuid`, mi.TitleExpr, mi.Table), id).Scan(&t)
	return t
}

// systemNotify schickt eine Direktnachricht von PDH-System an die Benutzer.
func (h *Handler) systemNotify(ctx context.Context, userIDs []string, body string) {
	if h.db == nil {
		return
	}
	h.systemChat(ctx, userIDs, body)
	h.mailSystemNotify(ctx, userIDs, body)
}

// systemChat: nur die Direktnachricht; Zahl der zugestellten.
func (h *Handler) systemChat(ctx context.Context, userIDs []string, body string) int {
	sent := 0
	for _, uid := range uniqueStrings(userIDs) {
		if uid == "" || uid == pdhSystemUserID {
			continue
		}
		conv, err := h.chatEnsureDirect(ctx, pdhSystemUserID, uid)
		if err == nil {
			err = h.chatPost(ctx, conv, pdhSystemUserID, body)
		}
		if err != nil {
			componentLog("benachrichtigung").Error().Err(err).Str("user", uid).Msg("pdh-system: hinweis nicht zugestellt")
			continue
		}
		sent++
	}
	return sent
}

// adminIDs: alle aktiven Administratoren.
func (h *Handler) adminIDs(ctx context.Context) []string {
	rows, err := h.db.Query(ctx, `SELECT id::text FROM users WHERE active AND NOT is_bot AND role = 'admin'`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (h *Handler) notifyAdmins(ctx context.Context, body string) {
	if h.db == nil {
		return
	}
	h.systemNotify(ctx, h.adminIDs(ctx), body)
}

// ── Wer hat geaendert? ───────────────────────────────────────
//
// Die Aenderungen selbst erfasst die Datenbank per Trigger (record_change_queue).
// Wer sie ausgeloest hat, merkt sich diese Middleware: jede erfolgreiche,
// schreibende Anfrage notiert den angemeldeten Benutzer zu allen IDs im Pfad.

var uuidInPathRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

type actorNote struct {
	user string
	at   time.Time
}

type actorTracker struct {
	mu sync.Mutex
	m  map[string]actorNote
}

var changeActors = &actorTracker{m: map[string]actorNote{}}

func (t *actorTracker) note(path, user string) {
	ids := uuidInPathRe.FindAllString(path, -1)
	if len(ids) == 0 || user == "" {
		return
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range ids {
		t.m[strings.ToLower(id)] = actorNote{user, now}
	}
	if len(t.m) > 5000 { // aufraeumen
		for k, v := range t.m {
			if now.Sub(v.at) > 10*time.Minute {
				delete(t.m, k)
			}
		}
	}
}

// actor liefert den letzten Bearbeiter eines Datensatzes (max. 10 Minuten alt).
func (t *actorTracker) actor(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v, ok := t.m[strings.ToLower(id)]; ok && time.Since(v.at) < 10*time.Minute {
		return v.user
	}
	return ""
}

// requestActor ermittelt den Benutzer genau so, wie ihn die Anmeldung der Route liest, ohne
// die Anfrage zu veraendern (die eigentliche Pruefung macht die Route): unter /api/ wie
// middleware.Auth, sonst wie die Anmeldung der Web-Oberflaeche (authMiddleware). "" = keiner.
func (h *Handler) requestActor(r *http.Request) string {
	uid, _ := h.requestCredentials(r)
	return uid
}

// requestCredentials: wie requestActor; present sagt, ob die Anfrage Anmeldedaten traegt, die
// die Anmeldung der Route ansieht. Die Rechte-Sperre laesst eine Anfrage mit Anmeldedaten, aus
// denen sich kein Benutzer bestimmen laesst, nie durch (perm_gate.go).
func (h *Handler) requestCredentials(r *http.Request) (uid string, present bool) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return h.apiActor(r)
	}
	return h.webActor(r)
}

// apiActor: Benutzer einer Schnittstellen-Anfrage wie middleware.Auth – Token aus
// „Authorization: Bearer“, sonst aus dem Cookie pdh_token (beides ohne umgebende Leerzeichen),
// jede HMAC-Signatur. Geraete-Token und zweckgebundene Token ausserhalb ihres Zwecks weist
// middleware.Auth ab; dann gibt es auch hier keinen Benutzer.
func (h *Handler) apiActor(r *http.Request) (string, bool) {
	claims, present, ok := h.apiTokenClaims(r)
	if !ok || h.jwtSecret == "" {
		return "", present
	}
	if dev, _ := claims["device"].(string); dev != "" {
		return "", true
	}
	if ts, _ := claims["tsess"].(string); ts != "" { // PDH-Sitzung am Terminal: widerrufen oder fremdes Gerät → kein Benutzer
		sub, _ := claims["sub"].(string)
		tdev, _ := claims["tdev"].(string)
		if !h.pdhHandoffCheck(r, ts, sub, tdev) {
			return "", true
		}
	}
	if scope, _ := claims["scope"].(string); scope != "" {
		ref, _ := claims["ref"].(string)
		if !middleware.ScopedTokenAllows(scope, ref, r.Method, r.URL.Path) {
			return "", true
		}
	}
	sub, _ := claims["sub"].(string)
	// Ein Token, das vor der letzten Änderung von Kennwort, Rolle oder Sperre des Kontos ausgestellt wurde, gilt nicht
	// (Migration 404): auch die Rechte-Sperre und die Änderungsverfolgung (Löschvormerkungen) laufen vor middleware.Auth
	// und dürfen so ein Token nicht als Person durchlassen.
	iat, _ := claims["iat"].(float64)
	if sub != "" {
		if _, status := h.apiAccount(r, sub, int64(iat)); status != 0 {
			return "", true
		}
	}
	return sub, true
}

// webActor: Benutzer einer Anfrage an die Web-Oberflaeche wie authMiddleware – zuerst das Token
// der Fertigmeldung im Leitstand (nur fuer seinen Vorgang), sonst allein das Sitzungs-Cookie,
// unveraendert gelesen wie in sessionToken. Den Kopf „Authorization“ liest die Web-Anmeldung
// sonst nicht. Gesperrte oder entkoppelte Terminals haben keinen Benutzer.
func (h *Handler) webActor(r *http.Request) (string, bool) {
	if sub := h.boardCompleteSub(r); sub != "" {
		if h.tokenStaleFor(r.Context(), sub, h.boardCompleteIAT(r)) {
			return "", true
		}
		return sub, true
	}
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return "", false
	}
	if h.jwtSecret == "" {
		return "", true
	}
	s := h.parseSessionToken(c.Value)
	if s.sub == "" {
		return "", true
	}
	if h.sessionTokenRevoked(r.Context(), c.Value) { // beim Abmelden zurückgezogen (session_revoke.go)
		return "", true
	}
	if s.tsess != "" && !h.pdhHandoffCheck(r, s.tsess, s.sub, s.tdev) {
		return "", true
	}
	if s.device != "" && !terminalDevices.active(r.Context(), s.device, s.sub, h.deviceByID) {
		return "", true // Geraete-Token eines Terminals: nach Sperre/Entkopplung kein Bearbeiter mehr
	}
	if s.device == "" && h.tokenStaleFor(r.Context(), s.sub, s.iat) {
		return "", true // Kennwort, Rolle oder Sperre des Kontos nach der Anmeldung geändert (Migration 404)
	}
	return s.sub, true
}

// tokenStaleFor: Gilt ein Token des Kontos sub mit der Ausstellungszeit iat nicht mehr, weil Kennwort, Rolle oder Sperre
// danach geändert wurden – oder das Konto sich nicht prüfen lässt? Im Zweifel ja (die Sperre lässt dann nichts durch).
// Ohne Benutzerverwaltung (nur Tests) gibt es nichts zu prüfen.
func (h *Handler) tokenStaleFor(ctx context.Context, sub string, iat int64) bool {
	if h.userByIDFn == nil && (h.users == nil || h.db == nil) {
		return false
	}
	u, err := h.userByID(ctx, sub)
	if err != nil || u == nil || !u.Active {
		return true
	}
	return u.TokenStale(iat)
}

// masterPathRe erkennt Stammdaten-Pfade (Web und API) fuer Sperre und
// Loeschvormerkung.
var masterPathRe = regexp.MustCompile(`^(/api/v1)?/(inventory|directory|infrastructure|storage)/([0-9a-fA-F-]{36})(/[A-Za-z0-9/_-]*)?$`)

var masterPathModules = map[string]string{
	"inventory": "part", "directory": "business_partner", "infrastructure": "infrastructure", "storage": "storage",
}

// ChangeTrackingMiddleware wird im Wurzel-Router eingehaengt (main.go):
//   - merkt sich den Bearbeiter fuer die Aenderungshinweise,
//   - verhindert Aenderungen an gesperrten Stammdaten,
//   - wandelt API-DELETE auf Stammdaten in eine Loeschvormerkung um.
func (h *Handler) ChangeTrackingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		uid := h.requestActor(r)
		if h.db != nil {
			if m := masterPathRe.FindStringSubmatch(r.URL.Path); m != nil {
				module, id, sub := masterPathModules[m[2]], m[3], strings.Trim(m[4], "/")
				if r.Method == http.MethodDelete && sub == "" {
					if uid == "" {
						http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
						return
					}
					if err := h.markForDeletion(r.Context(), module, id, "Löschanforderung (Schnittstelle)", uid); err != nil {
						code := http.StatusBadRequest
						var open *storage.StocktakeOpenError
						if errors.As(err, &open) { // am Lagerort läuft eine Inventur
							code, err = http.StatusConflict, h.stocktakeOpenFor(r, uid, open)
						}
						http.Error(w, err.Error(), code)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					fmt.Fprint(w, `{"data":{"status":"marked_for_deletion","message":"Stammdaten werden nicht direkt gelöscht – der Datensatz wurde zum Löschen vorgemerkt."}}`)
					return
				}
				if !strings.HasPrefix(sub, "comments") && h.recordMasterLocked(r.Context(), module, id) {
					msg := "Dieser Datensatz ist gesperrt und kann nicht geändert werden. Bitte zuerst entsperren."
					if r.Header.Get("HX-Request") == "true" || strings.HasPrefix(r.URL.Path, "/api/") {
						http.Error(w, msg, http.StatusLocked)
						return
					}
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusLocked)
					fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>Gesperrt</title><body style="font-family:sans-serif;padding:40px"><h2>🔒 Gesperrt</h2><p>%s</p><p><a href="javascript:history.back()">Zurück</a></p>`, esc(msg))
					return
				}
			}
		}
		if uid != "" {
			changeActors.note(r.URL.Path, uid)
		}
		next.ServeHTTP(w, r)
	})
}

// ── Aenderungshinweise per Chat ──────────────────────────────

// Feldnamen -> Anzeige. Nicht aufgefuehrte Felder erscheinen als "weitere Angaben".
var changeFieldLabels = map[string]string{
	"title": "Titel", "name": "Bezeichnung", "description": "Beschreibung", "status": "Status",
	"priority": "Priorität", "severity": "Schweregrad", "assigned_to": "Zugewiesen", "responsible_to": "Verantwortlich",
	"due_date": "Fällig", "start_date": "Start", "end_date": "Ende", "resolution": "Lösung", "root_cause": "Ursache",
	"infrastructure_id": "Anlage", "project_id": "Projekt", "symptoms": "Symptome", "notes": "Notizen",
	"archived_at": "Archiv", "resolved_at": "Erledigt", "completed_at": "Abgeschlossen", "started_at": "Begonnen",
	"type": "Art", "duration_min": "Dauer", "cost_center_id": "Kostenstelle", "no_parts_needed": "Keine Ersatzteile nötig",
	"linked_fault_id": "Verknüpfte Störung", "linked_ticket_id": "Verknüpftes Ticket", "linked_task_id": "Verknüpfte Aufgabe",
	"color":      "Farbe",
	"wait_until": "Wiedervorlage", "wait_reason": "Wartegrund", "wait_notified": "",
	// Begleitangaben zu archived_at (wer, wann zurückgeholt): keine eigene Zeile
	"archived_by": "", "unarchived_at": "",
}

// Werte, die im Hinweis als "alt → neu" erscheinen (kurze Auswahlwerte).
var changeShowValues = map[string]bool{"status": true, "priority": true, "severity": true}

var changeValueLabels = map[string]string{
	"open": "offen", "in_progress": "in Arbeit", "resolved": "erledigt", "closed": "geschlossen", "done": "erledigt",
	"waiting": "wartend", "pending": "wartet", "cancelled": "abgebrochen", "planned": "geplant", "active": "aktiv",
	"completed": "abgeschlossen", "on_hold": "pausiert", "overdue": "überfällig", "todo": "zu erledigen",
	"low": "niedrig", "medium": "mittel", "high": "hoch", "critical": "kritisch",
}

type queuedChange struct {
	id          int64
	module, rec string
	kind        string
	fields      []string
	oldV, newV  map[string]interface{}
	note        string
}

// StartChangeNotifier verarbeitet die Aenderungs-Warteschlange regelmaessig.
func (h *Handler) StartChangeNotifier(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h.maintSkip("aenderungshinweise") {
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
				if err := h.processChangeQueue(runCtx); err != nil {
					componentLog("benachrichtigung").Error().Err(err).Msg("aenderungshinweise fehlgeschlagen")
				}
				cancel()
			}
		}
	}()
}

// processChangeQueue fasst Aenderungen je Datensatz zusammen (mind. 10 s alt,
// damit mehrere Schritte einer Bearbeitung eine Nachricht ergeben).
func (h *Handler) processChangeQueue(ctx context.Context) error {
	rows, err := h.db.Query(ctx, `
		DELETE FROM record_change_queue
		 WHERE id IN (SELECT id FROM record_change_queue WHERE created_at < NOW() - INTERVAL '10 seconds' ORDER BY id LIMIT 2000)
		RETURNING id, module, record_id::text, kind, COALESCE(fields, '{}'), COALESCE(old_values, '{}'::jsonb), COALESCE(new_values, '{}'::jsonb), COALESCE(note, '')`)
	if err != nil {
		return err
	}
	byRec := map[string][]queuedChange{}
	var order []string
	for rows.Next() {
		var c queuedChange
		if err := rows.Scan(&c.id, &c.module, &c.rec, &c.kind, &c.fields, &c.oldV, &c.newV, &c.note); err != nil {
			rows.Close()
			return err
		}
		key := c.module + ":" + c.rec
		if _, ok := byRec[key]; !ok {
			order = append(order, key)
		}
		byRec[key] = append(byRec[key], c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Massenaenderungen ohne Bearbeiter (Migration, Wiederherstellung, Importe)
	// wuerden alle Beteiligten mit Hinweisen fluten - diese werden uebersprungen.
	if len(order) > 200 {
		unknown := 0
		for _, k := range order {
			if changeActors.actor(byRec[k][0].rec) == "" {
				unknown++
			}
		}
		if unknown > 200 {
			componentLog("benachrichtigung").Info().Int("records", len(order)).Msg("aenderungshinweise: massenaenderung ohne bearbeiter - keine chat-hinweise")
			return nil
		}
	}
	for _, k := range order {
		h.notifyRecordChange(ctx, byRec[k])
	}
	return nil
}

func (h *Handler) notifyRecordChange(ctx context.Context, changes []queuedChange) {
	if len(changes) == 0 {
		return
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].id < changes[j].id }) // RETURNING ist ungeordnet
	module, rec := changes[0].module, changes[0].rec
	mi, ok := recordModules[module]
	if !ok {
		return
	}
	// Neu angelegt: Bestaetigung, Zugewiesene und Broker statt „geändert“
	// (Nacharbeiten beim Anlegen wie Gruppe oder Zuständige gehören dazu).
	for _, c := range changes {
		if c.kind == "created" {
			h.notifyRecordCreated(ctx, module, rec)
			return
		}
	}
	actor := changeActors.actor(rec)
	h.messengerChangeHooks(ctx, module, rec, actor, changes)
	recipients := h.changeRecipients(ctx, module, rec)
	var to []string
	for _, u := range recipients {
		if u != actor {
			to = append(to, u)
		}
	}
	if len(to) == 0 {
		return
	}
	title := h.recordTitle(ctx, module, rec)
	if title == "" {
		return // inzwischen geloescht
	}
	body := h.changeMessage(ctx, mi, rec, title, actor, changes)
	if body == "" {
		return
	}
	h.systemNotify(ctx, to, body)
}

// changeRecipients: Erfasser, Verantwortlicher und Zugewiesene (inkl.
// mehrerer Aufgaben-Zustaendiger) - nur aktive Benutzer mit eingeschalteten Hinweisen.
func (h *Handler) changeRecipients(ctx context.Context, module, rec string) []string {
	var q string
	switch module {
	case "ticket", "fault", "maintenance_task":
		q = fmt.Sprintf(`SELECT unnest(ARRAY[created_by, responsible_to, assigned_to]) FROM %s WHERE id = $1::uuid`, recordModules[module].Table)
		if assignees.Supported(module) {
			q += ` UNION SELECT user_id FROM record_assignees WHERE ref_type = '` + module + `' AND ref_id = $1::uuid`
		}
	case "task":
		q = `SELECT unnest(ARRAY[created_by, responsible_to]) FROM tasks WHERE id = $1::uuid
		     UNION SELECT user_id FROM task_assignees WHERE task_id = $1::uuid`
	case "project":
		q = `SELECT unnest(ARRAY[created_by, responsible_to, assigned_to]) FROM projects WHERE id = $1::uuid
		     UNION SELECT user_id FROM record_assignees WHERE ref_type = 'project' AND ref_id = $1::uuid`
	default:
		return nil
	}
	// Mitglieder der zugewiesenen Gruppe
	if table, ok := groupTable(module); ok {
		q += ` UNION SELECT gm.user_id FROM user_group_members gm WHERE gm.group_id = (SELECT assigned_group_id FROM ` + table + ` WHERE id = $1::uuid)`
	}
	rows, err := h.db.Query(ctx, `
		SELECT u.id::text FROM users u
		 WHERE u.id IN (`+q+`) AND u.active AND NOT u.is_bot AND u.change_notifications`, rec)
	if err != nil {
		componentLog("benachrichtigung").Error().Err(err).Str("module", module).Msg("empfaenger fuer aenderungshinweis")
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return h.constructionRecipients(ctx, module, rec, ids)
}

func changeValue(v interface{}) string {
	s := strings.TrimSpace(fmt.Sprint(v))
	if v == nil || s == "" || s == "<nil>" {
		return "–"
	}
	if l, ok := changeValueLabels[s]; ok {
		return l
	}
	return s
}

func (h *Handler) changeMessage(ctx context.Context, mi recordModuleInfo, rec, title, actor string, changes []queuedChange) string {
	var b strings.Builder
	who := "Jemand"
	if actor != "" {
		if n := h.chatUserName(ctx, actor); n != "" {
			who = n
		}
	}
	fmt.Fprintf(&b, "ℹ️ Hinweis: %s **%s** wurde von %s geändert.\n", mi.Label, title, who)
	seen := map[string]bool{}
	var lines []string
	var other []string
	firstOld := map[string]interface{}{}
	lastNew := map[string]interface{}{}
	comments := 0
	var lastComment string
	assignees := false
	for _, c := range changes {
		switch c.kind {
		case "comment":
			comments++
			lastComment = c.note
		case "assignees":
			assignees = true
		default:
			for _, f := range c.fields {
				if _, ok := firstOld[f]; !ok {
					firstOld[f] = c.oldV[f]
				}
				lastNew[f] = c.newV[f]
			}
		}
	}
	fields := make([]string, 0, len(lastNew))
	for f := range lastNew {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	for _, f := range fields {
		if seen[f] {
			continue
		}
		seen[f] = true
		label, ok := changeFieldLabels[f]
		if !ok {
			other = append(other, f)
			continue
		}
		if label == "" {
			continue
		}
		switch {
		case changeShowValues[f]:
			lines = append(lines, fmt.Sprintf("• %s: %s → %s", label, changeValue(firstOld[f]), changeValue(lastNew[f])))
		case f == "assigned_to" || f == "responsible_to":
			name := "–"
			if id := fmt.Sprint(lastNew[f]); lastNew[f] != nil && id != "" {
				if n := h.chatUserName(ctx, id); n != "" {
					name = n
				}
			}
			lines = append(lines, fmt.Sprintf("• %s: %s", label, name))
		case f == "archived_at":
			if lastNew[f] != nil {
				lines = append(lines, "• archiviert")
			} else {
				lines = append(lines, "• aus dem Archiv geholt")
			}
		default:
			lines = append(lines, "• "+label+" geändert")
		}
	}
	if len(other) > 0 {
		lines = append(lines, "• weitere Angaben geändert")
	}
	if assignees {
		lines = append(lines, "• Zuständige geändert")
	}
	if comments == 1 {
		lines = append(lines, "• neuer Kommentar: „"+truncateRunes(lastComment, 120)+"“")
	} else if comments > 1 {
		lines = append(lines, fmt.Sprintf("• %d neue Kommentare", comments))
	}
	if len(lines) == 0 && len(fields) > 0 {
		return "" // nur Begleitangaben
	}
	b.WriteString(strings.Join(lines, "\n"))
	fmt.Fprintf(&b, "\n%s%s", mi.Path, rec)
	return b.String()
}

func truncateRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// recordModuleIcon: Symbol eines Datensatz-Moduls für Listen wie „Bereinigung“. Vorgangsarten
// haben hier keinen festen Wert, ihr Symbol steht im Register (recordIcon, /admin/icons).
func recordModuleIcon(module string) string {
	if mi, ok := recordModules[module]; ok && mi.Icon != "" {
		return mi.Icon
	}
	return recordIcon(module)
}
