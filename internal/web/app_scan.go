package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	recorigin "pdh/internal/core/origin"
	"pdh/internal/core/urgency"
	"pdh/internal/modules/faults"
)

// Scannen und Störung melden in der PDH-App:
//
//	GET  /api/app/v1/scan?code=<Text>   QR-/Barcode-Text auflösen (hinter AppAuth)
//	POST /api/app/v1/faults             Störung an einer Anlage melden (hinter AppAuth und AppWrite)
//
// Die Auflösung folgt /scan (scan.go): …/a/{id}, …/e/{id} und eine nackte UUID
// führen zur Anlage, /inventory/…, /k/… und /werkzeuge/… (Lager, Kanban, Werkzeuge) bleiben dem Web
// („nur mit Verbindung“), alles andere und fremde Server sind unbekannt.

// appScanWebPrefixes: Pfade, die die App nicht selbst kann und im Web öffnet.
var appScanWebPrefixes = []string{"/inventory/", "/k/", toolingURL + "/"}

const (
	appFaultTitleMax = 200
	appFaultTextMax  = appTextMax
)

// appHostKey: Host einer Adresse zum Vergleichen – kleingeschrieben, Standard-Port
// (80 bei http, 443 bei https) weggelassen; leer, wenn kein Host.
func appHostKey(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") { // IPv6
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return host
}

// appScanTarget zerlegt den Code: Pfad (bereinigt) samt Abfrage und – bei einer Adresse –
// die passende Server-Adresse als Herkunft. ok=false: Adresse eines fremden Servers,
// Adresse ohne Schema (//host/…), Pfad mit „..“ oder kein brauchbarer Code. Ein Code
// ohne Host (nackte UUID, Pfad) ist immer in Ordnung.
func (h *Handler) appScanTarget(r *http.Request, code string) (p, rawQuery, origin string, ok bool) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 2048 {
		return "", "", "", false
	}
	var u *url.URL
	if !strings.Contains(code, "://") {
		if bareUUIDRe.MatchString(code) {
			return "/a/" + strings.ToLower(code), "", "", true
		}
		if !strings.HasPrefix(code, "/") {
			return "", "", "", false
		}
		var err error
		if u, err = url.Parse(code); err != nil || u.Host != "" { // „//host/…“ ist kein Pfad
			return "", "", "", false
		}
	} else {
		var err error
		if u, err = url.Parse(code); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", "", false
		}
		key := appHostKey(u)
		for _, a := range h.appAddresses(r) {
			if au, err := url.Parse(strings.TrimSpace(a)); err == nil && key != "" && appHostKey(au) == key {
				origin = strings.TrimRight(strings.TrimSpace(a), "/")
				break
			}
		}
		if origin == "" {
			return "", "", "", false
		}
	}
	// Nach einmaligem Entschlüsseln darf kein „\“ und kein „%“ mehr im Pfad stehen
	// (doppelt kodiertes „..“, Windows-Trenner).
	if strings.ContainsAny(u.Path, `\%`) {
		return "", "", "", false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." {
			return "", "", "", false
		}
	}
	p = path.Clean(u.Path)
	if strings.HasSuffix(u.Path, "/") && p != "/" {
		p += "/" // Pfade wie „/inventory/“ behalten den Schrägstrich
	}
	return p, u.RawQuery, origin, true
}

// appInfraInScope: liegt die Anlage im Abteilungsbereich des Benutzers? (Anlagen ohne
// Abteilung sind für alle da – wie scopeCond für die Vorgänge der Anlage.)
func (h *Handler) appInfraInScope(ctx context.Context, s *deptScope, id string) (bool, error) {
	deps := s.deptList() // die Bau-Sperre prüfen die Aufrufer und das Schreibnetz
	if deps == nil {
		return true, nil
	}
	var ok bool
	err := h.db.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM infrastructure_department WHERE infrastructure_id = $1::uuid)
		OR EXISTS (SELECT 1 FROM infrastructure_department WHERE infrastructure_id = $1::uuid AND department_id::text = ANY($2))`,
		id, deps).Scan(&ok)
	return err == nil && ok, err
}

// appInfraVisible: dieselbe Regel als SQL-Bedingung für die Anlage col; $1 = ohne Grenze, $2 = Abteilungen.
func appInfraVisible(col string) string {
	return `($1::bool OR NOT EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = ` + col + `)
		OR EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = ` + col + ` AND d.department_id::text = ANY($2::text[])))`
}

// appInfraNamed: darf der Name eines Vorfahren col in einem Pfad stehen? Im Bereich und für die Person nicht im Bau
// gesperrt; $4 = alles gesperrt, $5 = gesperrte Anlagen.
func appInfraNamed(col string) string {
	return appInfraVisible(col) + ` AND NOT ($4::bool OR ` + col + `::text = ANY($5::text[]))`
}

func constructionBlockedIDs(cs constructionSight) []string {
	ids := make([]string, 0, len(cs.Blocked))
	for id, blocked := range cs.Blocked {
		if blocked {
			ids = append(ids, id)
		}
	}
	return ids
}

// appInfraPath: der Pfad einer Anlage (Wurzel › … › Name) nur aus Namen, die im Bereich liegen.
func (h *Handler) appInfraPath(ctx context.Context, s *deptScope, cs constructionSight, id string) (string, error) {
	deps := s.deptList()
	var path string
	err := h.db.QueryRow(ctx, `
		WITH RECURSIVE up AS (
			SELECT id, parent_id, name::text AS name, 0 AS n FROM infrastructure WHERE id = $3::uuid
			UNION ALL
			SELECT i.id, i.parent_id, i.name::text, up.n + 1 FROM infrastructure i JOIN up ON i.id = up.parent_id WHERE up.n < 50
		)
		SELECT COALESCE(string_agg(u.name, ' › ' ORDER BY u.n DESC), '') FROM up u WHERE `+appInfraVisible("u.id")+` AND (u.n = 0 OR `+appInfraNamed("u.id")+`)`,
		deps == nil, deps, id, cs.Broken, constructionBlockedIDs(cs)).Scan(&path)
	return path, err
}

// appMayReport: darf dieses Gerät samt Benutzer Störungen melden?
func (h *Handler) appMayReport(r *http.Request) bool {
	dev := appDevice(r)
	return dev != nil && dev.MayCreate && h.appRight(r, permAppUse) && h.appRight(r, permAppCreate)
}

// appAssetItems: offene Vorgänge an der Anlage (samt Unteranlagen) bzw. am IT-Asset,
// in der Form der Liste „Meine Vorgänge“. Arten = allowed_types des Geräts ∩
// Ansichtsrecht des Benutzers; es gilt die Abteilungsbegrenzung.
func (h *Handler) appAssetItems(r *http.Request, kind, id string) ([]map[string]any, error) {
	ctx := r.Context()
	dev := appDevice(r)
	scope := h.requestScope(r)
	cond, arg := `r.infrastructure_id = ANY($1::uuid[])`, any(h.infraSubtreeIDs(ctx, id))
	if kind == "it" {
		cond, arg = `r.it_asset_id = $1::uuid`, id
	}
	var rows []myWorkRow
	for _, key := range []string{"fault", "ticket", "task", "maintenance"} {
		if !appKindAllowed(dev, key) || !h.appSees(r, key) {
			continue
		}
		ck, _ := copilotKindByKey(key)
		prio := "''"
		if ck.PrioCol != "" {
			prio = "COALESCE(r." + ck.PrioCol + "::text, '')"
		}
		scopeCond, scopeArgs := sightSQL(scope, ck.ScopeRef, "r", 1)
		q := `SELECT r.id::text, r.` + ck.TitleCol + `::text, r.status::text, ` + prio + `, COALESCE(i.id::text, ''), COALESCE(i.name, ''), r.due_date::date, r.updated_at
			FROM ` + ck.Table + ` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE ` + cond + ` AND ` + copilotOpenCond + ` AND r.archived_at IS NULL` + scopeCond + `
			ORDER BY ` + urgency.OrderBy(prio, "r.due_date", "r.created_at", "r.id") + ` LIMIT ` + fmt.Sprint(assetOpenLimit)
		rs, err := h.db.Query(ctx, q, append([]any{arg}, scopeArgs...)...)
		if err != nil {
			return nil, err
		}
		for rs.Next() {
			w := myWorkRow{Type: key}
			if err := rs.Scan(&w.ID, &w.Title, &w.Status, &w.Priority, &w.AssetID, &w.AssetName, &w.Due, &w.UpdatedAt); err != nil {
				rs.Close()
				return nil, err
			}
			rows = append(rows, w)
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return nil, err
		}
	}
	urgency.Sort(rows, myWorkRow.urgencyItem)
	if len(rows) > appWorkLimit {
		rows = rows[:appWorkLimit]
	}
	items := appWorkItems(rows)
	h.appAddWait(ctx, items)
	h.appAddAssignees(ctx, items)
	return items, nil
}

// appWorkItems: Zeilen in der JSON-Form der Liste (AppWorkAPI).
func appWorkItems(rows []myWorkRow) []map[string]any {
	items := make([]map[string]any, 0, len(rows))
	for _, x := range rows {
		it := map[string]any{
			"type": x.Type, "id": x.ID, "number": x.Number, "title": x.Title, "status": x.Status, "priority": x.Priority,
			"asset":      map[string]string{"id": x.AssetID, "name": x.AssetName},
			"due":        nil,
			"updated_at": x.UpdatedAt.UTC().Format(time.RFC3339),
		}
		if x.Due != nil {
			it["due"] = x.Due.Format("2006-01-02")
		}
		items = append(items, it)
	}
	return items
}

// AppScanAPI: GET /api/app/v1/scan?code= – was ein gescannter Code bedeutet.
func (h *Handler) AppScanAPI(w http.ResponseWriter, r *http.Request) {
	if appDevice(r) == nil || !h.appRight(r, permAppUse) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	notFound := func() { appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found") }
	spath, rawQuery, origin, ok := h.appScanTarget(r, r.URL.Query().Get("code"))
	if !ok {
		notFound()
		return
	}
	for _, p := range appScanWebPrefixes {
		if strings.HasPrefix(spath, p) {
			if origin == "" {
				origin = h.appAddresses(r)[0]
			}
			u := origin + (&url.URL{Path: spath}).EscapedPath()
			if rawQuery != "" {
				u += "?" + rawQuery
			}
			out := map[string]any{"kind": "web", "url": u}
			if id := strings.ToLower(strings.TrimPrefix(spath, toolingURL+"/")); bareUUIDRe.MatchString(id) && h.toolingCan(r, permToolingView, id) {
				out["tooling"] = id // ältere App-Versionen kennen das Feld nicht und öffnen das Web
			}
			terminalJSON(w, http.StatusOK, out)
			return
		}
	}
	m := assetQRRe.FindStringSubmatch(spath)
	if m == nil {
		notFound()
		return
	}
	id := strings.ToLower(m[1])
	ctx := r.Context()
	if h.db == nil {
		appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", "app_unavailable")
		return
	}
	kind := h.assetKindOf(ctx, id)
	if kind == "" {
		notFound()
		return
	}
	if kind == "it" && !h.canViewITRec(r, id) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	u := getUser(r)
	scope, err := h.deptScopeForErr(ctx, u.ID, string(u.Role))
	if err != nil {
		appUnavailable(w, err, "asset", id, "scan: abteilung ermitteln")
		return
	}
	inScope := true
	switch kind {
	case "infra":
		if inScope, err = h.appInfraInScope(ctx, scope, id); err != nil {
			appUnavailable(w, err, "asset", id, "scan: abteilung der anlage")
			return
		}
	case "it":
		inScope = h.recordInScope(ctx, scope, "it_asset", id)
	}
	if !inScope {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	if kind == "infra" && h.constructionSight(r).Locked(id) { // Anlage im Bau: kein Name, keine Vorgänge
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	a, err := h.loadAssetInfo(ctx, kind, id)
	if err != nil {
		appUnavailable(w, err, "asset", id, "scan: anlage laden")
		return
	}
	if kind == "infra" {
		if a.Path, err = h.appInfraPath(ctx, scope, h.constructionSight(r), id); err != nil {
			appUnavailable(w, err, "asset", id, "scan: pfad laden")
			return
		}
	}
	items, err := h.appAssetItems(r, kind, id)
	if err != nil {
		appUnavailable(w, err, "asset", id, "scan: vorgänge laden")
		return
	}
	rounds := []map[string]any{} // Rundgänge, die hier eine Station haben (app_pause.go)
	if kind == "infra" && h.appSees(r, "maintenance") {
		if rounds, err = h.appStationRounds(r, id, items); err != nil {
			appUnavailable(w, err, "asset", id, "scan: rundgänge laden")
			return
		}
	}
	res := map[string]any{
		"rounds":     rounds,
		"kind":       "asset",
		"asset":      map[string]string{"id": id, "name": a.Name, "path": a.Path},
		"items":      items,
		"may_report": kind == "infra" && h.appMayReport(r), // gemeldet wird an Anlagen (IT-Assets haben hier keine Störung)
	}
	// Auswahl Kommentar / Fertigmelden / Neu wie nach „Scannen“ im Web (?scan=1, scan_widget.go) – nur auf Wunsch
	// (choice=1 oder scan=1 im Code), nur an Anlagen; ältere Apps lesen das zusätzliche Feld „choice“ nicht.
	if kind == "infra" && (r.URL.Query().Get("choice") == "1" || appQueryHas(rawQuery, "scan", "1")) {
		res["choice"] = h.appScanChoice(r, id, items)
	}
	terminalJSON(w, http.StatusOK, res)
}

// appQueryHas: steht key=want in der Abfrage (Text hinter „?“)?
func appQueryHas(rawQuery, key, want string) bool {
	q, err := url.ParseQuery(rawQuery)
	return err == nil && q.Get(key) == want
}

// appScanChoice: die Auswahl nach dem Scan für die App. Je offene Störung und je offenes Ticket der Liste
// „comment“ (Kommentar schreiben) und „finish“ (Fertigmelden über den strengen Scan-Weg: Instandhaltung oder
// Anlagenverantwortliche mit dem Recht zum Abschließen) sowie, ob die Person an dieser Anlage im eigenen Namen
// eine Störung oder ein Ticket neu melden darf. Rechte und Abteilung wie in der Weboberfläche (scanViewFor).
// Die Liste enthält nur Arten, die die App ohnehin zeigt; die Prüfung selbst hängt nie am Gerät, sondern an der Person.
func (h *Handler) appScanChoice(r *http.Request, assetID string, items []map[string]any) map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		typ, _ := it["type"].(string)
		id, _ := it["id"].(string)
		if typ != "fault" && typ != "ticket" || id == "" {
			continue
		}
		cm := commentModules[workKinds[typ].Module]
		out = append(out, map[string]any{
			"type": typ, "id": id,
			"comment": cm.Add != nil && (cm.Write == nil || cm.Write(h, r, id)),
			"finish":  h.scanMayFinish(r, completionKinds[typ], id),
		})
	}
	return map[string]any{
		"items":      out,
		"new_fault":  h.scanMayReport(r, "fault", assetID),
		"new_ticket": h.scanMayReport(r, "ticket", assetID),
	}
}

// appUUIDv7Re: Kennungen vom Telefon sind UUIDv7 (Version 7, Variante 8–b), kleingeschrieben.
var appUUIDv7Re = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// appFaultIn: Eingabe von POST /api/app/v1/faults.
//
//	id      – UUIDv7 vom Telefon; die neue Störung bekommt genau diese Kennung
//	offline – die Meldung entstand ohne Verbindung (zusammengeführt wird nur mit id)
type appFaultIn struct {
	AssetID      string `json:"asset_id"`
	Title        string `json:"title"`
	Text         string `json:"text"`
	PlantStopped bool   `json:"plant_stopped"`
	ID           string `json:"id"`
	Offline      bool   `json:"offline"`
}

// appFaultMergedHint: Hinweis, wenn eine Meldung an eine offene Störung angehängt wurde.
func appFaultMergedHint(title string) string {
	return "An der Anlage ist bereits die Störung „" + title + "“ offen. Deine Meldung wurde dort angehängt."
}

// appFaultReplayByID beantwortet die Wiederholung einer Meldung mit Kennung: das gespeicherte
// Ergebnis des ersten Laufs; fehlt es (Speichern scheiterte), die Störung mit dieser Kennung
// oder der eigene Alias (created_by = Benutzer) auf die Störung, die die Meldung aufgenommen hat. Zeigt das Ergebnis auf eine
// andere Störung als die Kennung, wurde damals zusammengeführt: wieder merged und Hinweis
// (aus dem aktuellen Titel). Nichts gefunden: 409.
func (h *Handler) appFaultReplayByID(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	typ, rid := appStepResult(r)
	if typ != "fault" {
		rid = ""
	}
	if rid == "" {
		err := h.db.QueryRow(ctx, `SELECT COALESCE(
			(SELECT id::text FROM faults WHERE id = $1::uuid),
			(SELECT target_id::text FROM app_id_aliases WHERE id = $1::uuid AND target_type = 'fault' AND created_by = $2::uuid), '')`, id, getUser(r).ID).Scan(&rid)
		if err != nil {
			appUnavailable(w, err, "fault", id, "app: wiederholung auflösen")
			return
		}
	}
	var title string
	if rid != "" {
		switch err := h.db.QueryRow(ctx, `SELECT title FROM faults WHERE id = $1::uuid`, rid).Scan(&title); {
		case errors.Is(err, pgx.ErrNoRows):
			rid = ""
		case err != nil:
			appUnavailable(w, err, "fault", id, "app: wiederholung titel")
			return
		}
	}
	if rid == "" {
		appJSONErr(w, http.StatusConflict, "app_conflict", "Die Meldung ist bereits verarbeitet, die Störung aber nicht mehr auffindbar.")
		return
	}
	if rid == id {
		terminalJSON(w, http.StatusOK, map[string]any{"type": "fault", "id": rid})
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{"type": "fault", "id": rid, "merged": true, "hint": appFaultMergedHint(title)})
}

// appFaultMerge hängt eine offline gemeldete Störung an die zuletzt gemeldete offene Störung
// derselben Anlage (Spec 9.3.5), wenn der Benutzer sie sehen darf. Rückgabe true: die Antwort
// ist geschrieben (angehängt oder Fehler); false: nichts zu tun, normal anlegen.
// Reihenfolge: Alias, dann Maßnahme bzw. Verlauf. Scheitert die Maßnahme, wird der Alias
// zurückgenommen und 503 geantwortet – die Once wird frei, das Telefon versucht es erneut.
func (h *Handler) appFaultMerge(w http.ResponseWriter, r *http.Request, assetID, phoneID, title, text string, stopped bool) bool {
	ctx := r.Context()
	u := getUser(r)
	closed := make([]string, 0, len(closedStatus))
	for st := range closedStatus {
		closed = append(closed, st)
	}
	var cid, ctitle string
	err := h.db.QueryRow(ctx, `SELECT f.id::text, f.title FROM faults f
		WHERE f.infrastructure_id = $1::uuid AND f.archived_at IS NULL AND NOT (f.status::text = ANY($2))
		ORDER BY f.created_at DESC, f.id DESC LIMIT 1`, assetID, closed).Scan(&cid, &ctitle)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		appUnavailable(w, err, "fault", assetID, "app: offene störung suchen")
		return true
	}
	can, err := h.appWorkCan(r, "fault", cid)
	if err != nil {
		appUnavailable(w, err, "fault", cid, "app: offene störung prüfen")
		return true
	}
	if !can.See() || can.Closed {
		return false
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO app_id_aliases (id, target_type, target_id, created_by) VALUES ($1::uuid, 'fault', $2::uuid, $3::uuid)`,
		phoneID, cid, u.ID); err != nil {
		appUnavailable(w, err, "fault", cid, "app: alias speichern")
		return true
	}
	msg := "Meldung aus der App: " + title
	if text != "" {
		msg += " – " + text
	}
	hint := appFaultMergedHint(ctitle)
	undo := func(err error, what string) bool {
		if _, derr := h.db.Exec(context.WithoutCancel(ctx), `DELETE FROM app_id_aliases WHERE id = $1::uuid`, phoneID); derr != nil {
			componentLog("app").Error().Err(derr).Msg("app: alias nicht zurücknehmbar")
		}
		appUnavailable(w, err, "fault", cid, what)
		return true
	}
	if can.Action {
		if rs := []rune(msg); len(rs) > actionMaxLen {
			msg = string(rs[:actionMaxLen])
		}
		if err := actionModules["fault"].Add(h, ctx, cid, msg, u.ID); err != nil {
			return undo(err, "app: meldung anhängen")
		}
		// Der Hinweis ist nur Zusatz – scheitert er, bleibt die Maßnahme (kein 503, sonst
		// stünde sie beim nächsten Versuch doppelt da).
		if err := appMergeHistoryWrite(ctx, h, "fault", cid, u.ID, []string{hint}); err != nil {
			componentLog("app").Error().Err(err).Str("vorgang", cid).Msg("app: hinweis in den verlauf")
		}
	} else if err := appMergeHistoryWrite(ctx, h, "fault", cid, u.ID, []string{msg, hint}); err != nil {
		// Ohne Maßnahmerecht lebt der Text nur im Verlauf: geprüft schreiben, sonst 503
		// ohne appKeepOnce – der Schritt bleibt in der Warteschlange des Telefons.
		return undo(err, "app: meldung in den verlauf")
	}
	if stopped {
		h.markPlantStopped(ctx, "fault", cid, u.ID)
	}
	appSetResult(r, "fault", cid)
	appKeepOnce(r) // alles geschrieben: ein erneuter Versuch ist ab jetzt ein Replay
	terminalJSON(w, http.StatusOK, map[string]any{"type": "fault", "id": cid, "merged": true, "hint": hint})
	return true
}

// appFaultByOnce: die Störung, die der erste Aufruf mit dieser Once angelegt hat.
// request_once hat keine freie Spalte (und es kommt keine Migration): gesucht wird die
// erste Störung desselben Benutzers an derselben Anlage mit demselben Titel, die nach
// dem Eintrag der Once entstand. Leer: nicht gefunden.
// Grenze: Zwei gleichzeitige Onces mit gleichem Benutzer, gleicher Anlage und gleichem
// Titel können beide auf die frühere Störung zeigen – bis Paket 3 (vom Telefon erzeugte
// IDs) hingenommen.
func (h *Handler) appFaultByOnce(ctx context.Context, once, uid, assetID, title string) string {
	var id string
	err := h.db.QueryRow(ctx, `SELECT f.id::text FROM faults f
		WHERE f.created_by = $2::uuid AND f.infrastructure_id = $3::uuid AND f.title = $4
		  AND f.created_at >= COALESCE((SELECT created_at FROM app_steps WHERE id = $1::uuid),
			(SELECT created_at FROM request_once WHERE token = $1::uuid))
		ORDER BY f.created_at, f.id LIMIT 1`, once, uid, assetID, title).Scan(&id)
	if err != nil {
		return ""
	}
	return id
}

// AppFaultCreateAPI: POST /api/app/v1/faults – Störung an einer Anlage melden. Schwere
// „hoch“ bei „Anlage steht“, sonst „mittel“ (wie der Easy-Modus). Antwort 201
// {"type":"fault","id"}; bei bekannter Once (Wiederholung des Telefons) 200 mit der
// Störung des ersten Aufrufs – es entsteht keine zweite.
func (h *Handler) AppFaultCreateAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appMayReport(r) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, appBodyMax+1))
	if err != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	if len(body) > appBodyMax {
		appJSONErr(w, http.StatusRequestEntityTooLarge, "app_too_large", "app_too_large")
		return
	}
	var in appFaultIn
	if err := json.Unmarshal(body, &in); err != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	title := strings.TrimSpace(in.Title)
	text := strings.TrimSpace(in.Text)
	assetID := strings.ToLower(strings.TrimSpace(in.AssetID))
	switch {
	case title == "":
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Bitte einen Titel eingeben.")
		return
	case len([]rune(title)) > appFaultTitleMax:
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Der Titel darf höchstens 200 Zeichen haben.")
		return
	case len([]rune(text)) > appFaultTextMax:
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Der Text darf höchstens 4000 Zeichen haben.")
		return
	case !bareUUIDRe.MatchString(assetID):
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Anlage fehlt oder ist ungültig.")
		return
	}
	phoneID := strings.ToLower(strings.TrimSpace(in.ID))
	if strings.TrimSpace(in.ID) != "" && !appUUIDv7Re.MatchString(phoneID) {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Kennung ist ungültig.")
		return
	}
	ctx := r.Context()
	u := getUser(r)
	if appIsReplay(r) && phoneID != "" { // Wiederholung mit Kennung: Ergebnis des ersten Laufs
		h.appFaultReplayByID(w, r, phoneID)
		return
	}
	if appIsReplay(r) { // schon angelegt: die Störung des ersten Aufrufs melden
		id := h.appFaultByOnce(ctx, appOnce(r), u.ID, assetID, title)
		if id == "" {
			appJSONErr(w, http.StatusConflict, "app_conflict", "Die Meldung ist bereits verarbeitet, die Störung aber nicht mehr auffindbar.")
			return
		}
		terminalJSON(w, http.StatusOK, map[string]any{"type": "fault", "id": id})
		return
	}
	var exists bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid AND hidden_at IS NULL)`, assetID).Scan(&exists); err != nil {
		appUnavailable(w, err, "fault", assetID, "app: anlage prüfen")
		return
	}
	if !exists {
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
		return
	}
	scope, err := h.deptScopeForErr(ctx, u.ID, string(u.Role))
	if err != nil {
		appUnavailable(w, err, "fault", assetID, "app: abteilung ermitteln")
		return
	}
	if ok, err := h.appInfraInScope(ctx, scope, assetID); err != nil {
		appUnavailable(w, err, "fault", assetID, "app: abteilung der anlage")
		return
	} else if !ok {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	if h.faults == nil {
		appUnavailable(w, errNoService, "fault", assetID, "app: störung anlegen")
		return
	}
	create := &faults.CreateFaultInput{Title: title, Description: text, InfrastructureID: &assetID, Origin: recorigin.App}
	if phoneID != "" {
		// Die Kennung darf noch keiner Störung und keinem Alias gehören (sonst eine andere Aktion).
		var taken bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM faults WHERE id = $1::uuid) OR EXISTS (SELECT 1 FROM app_id_aliases WHERE id = $1::uuid)`, phoneID).Scan(&taken); err != nil {
			appUnavailable(w, err, "fault", assetID, "app: kennung prüfen")
			return
		}
		if taken {
			appConflictForeign(w)
			return
		}
		if in.Offline && h.appFaultMerge(w, r, assetID, phoneID, title, text, in.PlantStopped) {
			return
		}
		create.ID = &phoneID
	}
	create.Severity = faults.Severity("medium")
	if in.PlantStopped {
		create.Severity = "high"
	}
	f, err := h.faults.Create(ctx, create, u.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
			return
		}
		appUnavailable(w, err, "fault", assetID, "app: störung anlegen")
		return
	}
	appKeepOnce(r) // geschrieben: ein erneuter Versuch ist ab jetzt ein Replay
	if phoneID != "" {
		appSetResult(r, "fault", f.ID)
	}
	if in.PlantStopped {
		h.markPlantStopped(ctx, "fault", f.ID, u.ID) // Push-Alarm bis zur Annahme (push.go)
	}
	h.addHistory(ctx, "fault", f.ID, "create", "", "", "", "Gemeldet in der App", u.ID)
	h.crewNote(ctx, "fault", f.ID, "gemeldet")
	terminalJSON(w, http.StatusCreated, map[string]any{"type": "fault", "id": f.ID})
}
