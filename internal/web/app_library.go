package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/listsort"
	"pdh/internal/modules/attachments"
)

// Nachschlagen in der PDH-App (nur lesend, docs/app-nachschlagen-api.md):
//
//	GET /api/app/v1/infra                  Anlagen und Betriebsmittel als Liste mit Elternkennung
//	GET /api/app/v1/infra/{id}             Stammdaten, Feldsätze, Einträge „Prüfungen & Nachweise“ mit Dateien
//	GET /api/app/v1/infra/{id}/documents   Dokumente der Anlage (?kind=&q=&after= wie am PC)
//	GET /api/app/v1/knowledge              freigegebene Dokumente der Managementsysteme
//	GET /api/app/v1/knowledge/{id}         gültige Fassung als Text samt Dateien
//	GET /api/app/v1/parts                  Ersatzteile (?q=&status=&cat=)
//	GET /api/app/v1/parts/{id}             Ersatzteil mit Bestand je Lagerort, Lieferanten und Dateien
//	GET /api/app/v1/files/{id}             eine Datei
//
// Es gelten dieselben Rechte wie am PC; geladen wird mit denselben Funktionen wie dort. Was die Person nicht sehen
// darf, gibt es nicht (404). Dateien von Vorgängen kommen nur, wenn das Gerät für die Vorgangsart freigegeben ist.

const (
	appPartsMax      = 200             // Ersatzteile je Abfrage (mehr: Suche enger stellen)
	appFileWriteTime = 5 * time.Minute // 20 MB über Mobilfunk brauchen länger als die Vorgabe des Servers
)

// appInfraMax: so viele Anlagen liefert die Liste höchstens (Variable für den Test).
var appInfraMax = 10000

// appLibraryAreas: welche Bereiche die App unter „Nachschlagen“ zeigt.
func (h *Handler) appLibraryAreas(r *http.Request) map[string]bool {
	return map[string]bool{
		"infra":     h.canViewInfra(r),
		"equipment": h.canViewEquipment(r),
		"knowledge": h.canMSView(r),
		"parts":     h.canSeeInventory(r),
		"tooling":   h.toolingMay(r, permToolingView), // app_create.go
	}
}

// appLibraryGate: Gerät, app.use und das Ansichtsrecht des Bereichs. false = Antwort ist geschrieben.
func (h *Handler) appLibraryGate(w http.ResponseWriter, r *http.Request, may func(*http.Request) bool) bool {
	if appDevice(r) == nil || !h.appRight(r, permAppUse) || !may(r) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return false
	}
	if h.db == nil {
		appJSONErr(w, http.StatusServiceUnavailable, "app_unavailable", "app_unavailable")
		return false
	}
	return true
}

func appLibraryNotFound(w http.ResponseWriter) {
	appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
}

// appLibraryID: Kennung aus der Adresse; false = Antwort ist geschrieben.
func appLibraryID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) {
		appLibraryNotFound(w)
		return "", false
	}
	return strings.ToLower(id), true
}

// ── Anlagen und Betriebsmittel ──────────────────────────────────────────────

// appInfraAllowed: welche dieser Anlagen die Person an ihrer Abteilung ansehen darf (ohne Abteilung: Recht irgendwo).
func (h *Handler) appInfraAllowed(r *http.Request, ids []string) (map[string]bool, error) {
	return h.infraScopeAllowed(r.Context(), getUser(r), ids, "infrastructure.view", "infrastructure.edit")
}

// AppInfraListAPI: GET /api/app/v1/infra – der Anlagenbaum als flache Liste in Baumreihenfolge. Anlagen ohne Sicht und
// gesperrte Anlagen im Bau fehlen; „parent“ ist die nächste sichtbare Anlage darüber.
func (h *Handler) AppInfraListAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canViewInfra) {
		return
	}
	tree, err := h.infraTreeForErr(r)
	if err != nil {
		appUnavailable(w, err, "infra", "", "nachschlagen: anlagenbaum")
		return
	}
	flat := infraFlat(tree)
	ids := make([]string, 0, len(flat))
	parent := make(map[string]string, len(flat))
	for _, n := range flat {
		parent[n.ID] = n.ParentID
		if !n.Locked {
			ids = append(ids, n.ID)
		}
	}
	allowed, err := h.appInfraAllowed(r, ids)
	if err != nil {
		appUnavailable(w, err, "infra", "", "nachschlagen: sicht auf anlagen")
		return
	}
	equipment := map[string]bool{}
	if h.canViewEquipment(r) {
		if equipment, err = h.infraScopeAllowed(r.Context(), getUser(r), ids, permEquipmentView); err != nil {
			appUnavailable(w, err, "infra", "", "nachschlagen: sicht auf betriebsmittel")
			return
		}
	}
	below := map[string]bool{}
	if h.appMayCreate(r, appAreaEquipment) {
		if below, err = h.infraScopeAllowed(r.Context(), getUser(r), ids, permInfraEdit); err != nil {
			appUnavailable(w, err, "infra", "", "nachschlagen: recht zum anlegen")
			return
		}
	}
	items := []map[string]any{}
	truncated := false
	for _, n := range flat {
		if !allowed[n.ID] {
			continue
		}
		if len(items) >= appInfraMax {
			truncated = true
			break
		}
		up := parent[n.ID]
		for i := 0; up != "" && !allowed[up] && i < 64; i++ {
			up = parent[up]
		}
		it := map[string]any{"id": n.ID, "parent": up, "name": n.Name, "type": n.Type, "type_label": n.TypeLabel}
		if equipment[n.ID] && equipmentBranch(infraTypeGroup(n.Type)) {
			it["equipment"] = true
		}
		if infraTypeGroup(n.Type) == "fleet" {
			it["fleet"] = true
		}
		if n.Construction {
			it["construction"] = true
		}
		if below[n.ID] {
			it["add"] = true // darunter darf die Person ein Betriebsmittel anlegen
		}
		items = append(items, it)
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": truncated})
}

// appInfraVisibleTo: gibt es die Anlage und darf die Person sie ansehen? false = Antwort ist geschrieben.
func (h *Handler) appInfraVisibleTo(w http.ResponseWriter, r *http.Request, id string) bool {
	var exists bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid AND active)`, id).Scan(&exists); err != nil {
		appUnavailable(w, err, "infra", id, "nachschlagen: anlage suchen")
		return false
	}
	if !exists || h.constructionSight(r).Locked(id) {
		appLibraryNotFound(w)
		return false
	}
	allowed, err := h.appInfraAllowed(r, []string{id})
	if err != nil {
		appUnavailable(w, err, "infra", id, "nachschlagen: sicht auf die anlage")
		return false
	}
	if !allowed[id] {
		appLibraryNotFound(w)
		return false
	}
	return true
}

type appField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// appFieldSets: die geltenden Feldsätze mit ausgefüllten Werten.
func (h *Handler) appFieldSets(ctx context.Context, module, id string) ([]map[string]any, error) {
	out := []map[string]any{}
	m, ok := fieldModuleByKey(module)
	if !ok {
		return out, nil
	}
	match, _ := h.recordMatchValue(ctx, m, id)
	sets, err := h.loadFieldSets(ctx, module, id, match, false, false)
	if err != nil {
		return nil, err
	}
	for _, s := range sets {
		var fields []appField
		for _, f := range s.Fields {
			if f.Display != "" {
				fields = append(fields, appField{f.Name, f.Display})
			}
		}
		if len(fields) > 0 {
			out = append(out, map[string]any{"name": s.Name, "fields": fields})
		}
	}
	return out, nil
}

// AppInfraDetailAPI: GET /api/app/v1/infra/{id}.
func (h *Handler) AppInfraDetailAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canViewInfra) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok || !h.appInfraVisibleTo(w, r, id) {
		return
	}
	ctx := r.Context()
	fail := func(err error, what string) { appUnavailable(w, err, "infra", id, "nachschlagen: "+what) }
	master, err := h.infraHistoryFields(ctx, id)
	if err != nil {
		fail(err, "stammdaten")
		return
	}
	u := getUser(r)
	scope, err := h.deptScopeForErr(ctx, u.ID, string(u.Role))
	if err != nil {
		fail(err, "abteilung ermitteln")
		return
	}
	path, err := h.appInfraPath(ctx, scope, h.constructionSight(r), id)
	if err != nil {
		fail(err, "pfad")
		return
	}
	fields := []appField{}
	for _, f := range master {
		switch f.Label {
		case "Name", "Übergeordnet", "Kiosk-Terminal", "Abteilung", "Verantwortlich": // Name und Pfad stehen oben; der Rest folgt samt Erbe
			continue
		}
		if v := strings.TrimSpace(f.Value); v != "" {
			fields = append(fields, appField{f.Label, v})
		}
	}
	if _, dept, _ := h.infraEffectiveDept(ctx, id); dept != "" {
		fields = append(fields, appField{"Abteilung", dept})
	}
	if resp := h.infraEffectiveResp(ctx, id); resp.Name != "" {
		fields = append(fields, appField{"Verantwortlich", resp.Name})
	}
	sets, err := h.appFieldSets(ctx, "infrastructure", id)
	if err != nil {
		fail(err, "feldsätze")
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{
		"id": id, "name": master.value("Name"), "path": path, "type_label": master.value("Typ"),
		"fields": fields, "field_sets": sets, "records": h.appInfraRecords(r, id),
	})
}

// appInfraRecords: Einträge aus „Prüfungen & Nachweise“ (Prüfpflicht, Gefährdungsbeurteilung, Pflichtenheft …), die die
// Person sehen darf, mit den Dateien am Eintrag und an seinen Nachweisen.
func (h *Handler) appInfraRecords(r *http.Request, id string) []map[string]any {
	out := []map[string]any{}
	for _, k := range h.obligationKindsOf(r.Context(), r, id, listsort.Newest) {
		for _, o := range k.Items {
			if o.Status == "superseded" {
				continue
			}
			files := []map[string]any{}
			add := func(list []obligationFile, date string) {
				for _, f := range list {
					files = append(files, map[string]any{"id": f.ID, "name": f.Name, "size": f.Size, "date": date})
				}
			}
			add(o.Files, "")
			for _, l := range o.Log {
				add(l.Files, l.DoneOn)
			}
			out = append(out, map[string]any{"kind": k.Def.Key, "kind_label": k.Def.Label, "title": o.Title,
				"next_due": o.NextDue, "last_done": o.LastDone, "state": o.State, "files": files})
		}
	}
	return out
}

// appDocKinds: Vorgangsarten der Anhänge → Art in der Freigabe des Geräts.
var appDocKinds = map[string]string{"fault": "fault", "ticket": "ticket", "task": "task", "maintenance_task": "maintenance"}

// AppInfraDocsAPI: GET /api/app/v1/infra/{id}/documents – wie der Reiter „Dokumente“ am PC (je Art die neuesten 200;
// „more“ ist der Wert für ?kind=…&after=…).
func (h *Handler) AppInfraDocsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canViewInfra) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok || !h.appInfraVisibleTo(w, r, id) {
		return
	}
	dev := appDevice(r)
	res, err := h.loadInfraDocsOf(r.Context(), r, id, func(kind string) bool { return appKindAllowed(dev, appDocKinds[kind]) })
	if err != nil {
		appUnavailable(w, err, "infra", id, "nachschlagen: dokumente")
		return
	}
	kinds := []map[string]any{}
	for _, k := range res.Kinds {
		var rows []InfraDocRow
		paths := map[string]string{}
		for _, g := range k.Groups {
			paths[g.InfraID] = g.Path
			rows = append(rows, g.Rows...)
		}
		oldest := r.URL.Query().Get("order") == "old"
		sort.SliceStable(rows, func(i, j int) bool { // die App zeigt nach Datum, nicht nach Anlage
			if oldest {
				return rows[i].at.Before(rows[j].at)
			}
			return rows[j].at.Before(rows[i].at)
		})
		files := []map[string]any{}
		for _, d := range rows {
			f := map[string]any{"id": d.ID, "name": d.Name, "caption": d.Caption, "size": d.Size, "date": d.Date, "origin": d.OriginTitle}
			if d.InfraID != id {
				f["asset"] = paths[d.InfraID]
			}
			files = append(files, f)
		}
		kinds = append(kinds, map[string]any{"key": k.Key, "label": k.Label, "total": k.Total, "files": files, "more": k.MoreURL})
	}
	terminalJSON(w, http.StatusOK, map[string]any{"kinds": kinds})
}

// ── Wissen (Managementsysteme) ──────────────────────────────────────────────

func appKnowledgeItem(d msDocRow) map[string]any {
	return map[string]any{"id": d.ID, "no": d.No, "title": d.Title, "type": d.Type, "type_label": d.TypeLabel,
		"system": d.SystemName, "version": d.Version, "released": d.Released, "read_pending": d.ReadPending}
}

// appKnowledgeShown: die App zeigt auch Redakteuren nur, was gilt (freigegeben, nicht zurückgezogen).
func appKnowledgeShown(d msDocRow) bool { return d.Version > 0 && !d.Withdrawn }

// AppKnowledgeListAPI: GET /api/app/v1/knowledge.
func (h *Handler) AppKnowledgeListAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canMSView) {
		return
	}
	items := []map[string]any{}
	rows, err := h.db.Query(r.Context(), msDocSelect+` ORDER BY s.sort_order, d.doc_no`, nullID(getUser(r).ID))
	if err != nil {
		appUnavailable(w, err, "knowledge", "", "nachschlagen: dokumente laden")
		return
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanMSDoc(rows)
		if err != nil {
			appUnavailable(w, err, "knowledge", "", "nachschlagen: dokument lesen")
			return
		}
		if appKnowledgeShown(d) {
			items = append(items, appKnowledgeItem(d))
		}
	}
	if err := rows.Err(); err != nil {
		appUnavailable(w, err, "knowledge", "", "nachschlagen: dokumente lesen")
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items})
}

// appKnowledgeDoc: das Dokument, wenn es gilt; pgx.ErrNoRows sonst.
func (h *Handler) appKnowledgeDoc(r *http.Request, id string) (msDocRow, error) {
	d, err := scanMSDoc(h.db.QueryRow(r.Context(), msDocSelect+` WHERE d.id = $2::uuid`, nullID(getUser(r).ID), id))
	if err == nil && !appKnowledgeShown(d) {
		err = pgx.ErrNoRows
	}
	return d, err
}

// AppKnowledgeDetailAPI: GET /api/app/v1/knowledge/{id} – „content“ ist der Text der gültigen Fassung in der kleinen
// Auszeichnung des PDH (msMarkdown).
func (h *Handler) AppKnowledgeDetailAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canMSView) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok {
		return
	}
	d, err := h.appKnowledgeDoc(r, id)
	if errors.Is(err, pgx.ErrNoRows) {
		appLibraryNotFound(w)
		return
	}
	var content, refs string
	if err == nil {
		err = h.db.QueryRow(r.Context(), `SELECT v.content, v.norm_refs FROM ms_documents d JOIN ms_document_versions v ON v.id = d.released_version_id
			WHERE d.id = $1::uuid`, id).Scan(&content, &refs)
	}
	var files []map[string]any
	if err == nil {
		files, err = h.appRecordFiles(r.Context(), "ms_document", id)
	}
	if err != nil {
		appUnavailable(w, err, "knowledge", id, "nachschlagen: dokument laden")
		return
	}
	related := []map[string]any{}
	rows, err := h.db.Query(r.Context(), msDocSelect+` WHERE d.id IN (SELECT related_id FROM ms_document_relations WHERE document_id = $2::uuid
		UNION SELECT document_id FROM ms_document_relations WHERE related_id = $2::uuid) ORDER BY d.doc_no`, nullID(getUser(r).ID), id)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var x msDocRow
			if x, err = scanMSDoc(rows); err != nil {
				break
			}
			if appKnowledgeShown(x) {
				related = append(related, appKnowledgeItem(x))
			}
		}
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		appUnavailable(w, err, "knowledge", id, "nachschlagen: mitgeltende dokumente")
		return
	}
	res := appKnowledgeItem(d)
	res["content"], res["norm_refs"], res["owner"], res["files"], res["related"] = content, refs, d.Owner, files, related
	terminalJSON(w, http.StatusOK, res)
}

// appRecordFiles: die Anhänge eines Datensatzes, neueste zuerst.
func (h *Handler) appRecordFiles(ctx context.Context, refType, id string) ([]map[string]any, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, filename, COALESCE(caption, ''), COALESCE(size_bytes, 0), created_at
		FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid ORDER BY created_at DESC, id DESC LIMIT 200`, refType, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var fid, name, caption string
		var size int64
		var at time.Time
		if err := rows.Scan(&fid, &name, &caption, &size, &at); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": fid, "name": name, "caption": strings.TrimSpace(caption), "size": infraDocSize(size),
			"date": at.Local().Format("02.01.2006")})
	}
	return out, rows.Err()
}

// ── Material ────────────────────────────────────────────────────────────────

// AppPartsAPI: GET /api/app/v1/parts?q=&status=low|critical|empty&cat= – Ersatzteile nach Name.
func (h *Handler) AppPartsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canSeeInventory) {
		return
	}
	sc, err := h.stockScopeFor(r)
	if err != nil {
		appUnavailable(w, err, "parts", "", "nachschlagen: abteilungen im lager")
		return
	}
	q := r.URL.Query()
	f := partFilterFrom(url.Values{"q": {q.Get("q")}, "status": {q.Get("status")}, "cat": {q.Get("cat")}})
	rows, err := h.inventoryRows(r.Context(), f, sc, nil, appPartsMax+1)
	if err != nil {
		appUnavailable(w, err, "parts", "", "nachschlagen: ersatzteile laden")
		return
	}
	truncated := len(rows) > appPartsMax
	if truncated {
		rows = rows[:appPartsMax]
	}
	items := make([]map[string]any, 0, len(rows))
	for _, p := range rows {
		items = append(items, map[string]any{"id": p.ID, "number": p.PartNumber, "name": p.Name, "category": p.Category,
			"manufacturer": p.ManufacturerName, "stock": p.Stock, "unit": p.Unit, "state": p.StatusKey, "state_label": p.StatusLabel})
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": truncated})
}

// AppPartDetailAPI: GET /api/app/v1/parts/{id}. Orte fremder Abteilungen stehen wie am PC mit Menge, aber ohne Namen.
func (h *Handler) AppPartDetailAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.canSeeInventory) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok {
		return
	}
	if !h.canSeePart(r, id) {
		appLibraryNotFound(w)
		return
	}
	ctx := r.Context()
	fail := func(err error, what string) { appUnavailable(w, err, "parts", id, "nachschlagen: "+what) }
	p, err := h.loadPartMaster(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		appLibraryNotFound(w)
		return
	}
	if err != nil {
		fail(err, "ersatzteil laden")
		return
	}
	h.partMaskInfra(r, &p)
	sc, err := h.stockScopeFor(r)
	if err != nil {
		fail(err, "abteilungen im lager")
		return
	}
	_, visible, foreign, err := h.loadStockPaths(ctx, sc)
	if err != nil {
		fail(err, "lagerorte")
		return
	}
	paths := map[string]string{}
	for nid := range foreign {
		paths[nid] = stockNodePath(h.requestLang(r), nid, visible, foreign)
	}
	for nid, path := range visible {
		paths[nid] = path
	}
	stock := []map[string]any{}
	for _, s := range h.partStockRows(ctx, sc, id, paths) {
		stock = append(stock, map[string]any{"path": s.Path, "qty": s.Qty, "reserved": s.Reserved})
	}
	suppliers := []map[string]any{}
	for _, s := range h.partSuppliers(ctx, id) {
		suppliers = append(suppliers, map[string]any{"name": s.Name, "number": s.SupplierPartNo, "phone": s.Phone, "preferred": s.Preferred})
	}
	maker := p.ManufacturerName
	if maker == "" {
		maker = p.ManufacturerLegacy
	}
	fields := []appField{}
	for _, f := range []appField{{"Kategorie", p.Category}, {"Hersteller", maker}, {"Herstellernummer", p.ManufacturerPart}, {"EAN", p.EAN},
		{"Anlage", p.InfraName}, {"Mindestbestand", formatQty(p.MinQty) + " " + p.Unit}, {"Beschreibung", strings.TrimSpace(p.Description)}} {
		if strings.TrimSpace(f.Value) != "" {
			fields = append(fields, f)
		}
	}
	sets, err := h.appFieldSets(ctx, "part", id)
	if err != nil {
		fail(err, "feldsätze")
		return
	}
	files, err := h.appRecordFiles(ctx, "inventory", id)
	if err != nil {
		fail(err, "dateien")
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{
		"id": id, "number": p.PartNumber, "name": p.Name, "unit": p.Unit, "stock": formatQty(p.StockQty), "reserved": formatQty(p.ReservedQty),
		"state": p.StatusKey, "state_label": p.StatusLabel,
		"fields": fields, "field_sets": sets, "places": stock, "suppliers": suppliers, "files": files,
	})
}

// ── Dateien ─────────────────────────────────────────────────────────────────

// AppFileAPI: GET /api/app/v1/files/{id} – eine Datei, unabhängig vom Schalter für /uploads immer geprüft. Alles, was die
// Person nicht sehen darf oder was die App nicht zeigt, ist „nicht gefunden“.
func (h *Handler) AppFileAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, func(*http.Request) bool { return true }) {
		return
	}
	id, ok := appLibraryID(w, r)
	if !ok {
		return
	}
	var refType, refID, name, stored, docKind string
	err := h.db.QueryRow(r.Context(), `SELECT ref_type, COALESCE(ref_id::text, ''), filename, filepath, COALESCE(doc_kind, '') FROM attachments WHERE id = $1::uuid`, id).
		Scan(&refType, &refID, &name, &stored, &docKind)
	if errors.Is(err, pgx.ErrNoRows) {
		appLibraryNotFound(w)
		return
	}
	if err != nil {
		appUnavailable(w, err, "files", id, "nachschlagen: datei suchen")
		return
	}
	var full string
	if refType == refObligation || refType == refObligationLog {
		full, err = h.appObligationFile(r, id, refType, refID)
	} else {
		full, err = h.appUploadFile(r, refType, refID, docKind, stored)
	}
	if err != nil {
		appUnavailable(w, err, "files", id, "nachschlagen: sicht auf die datei")
		return
	}
	if full == "" {
		appLibraryNotFound(w)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		if !os.IsNotExist(err) {
			appUnavailable(w, err, "files", id, "nachschlagen: datei öffnen")
			return
		}
		appLibraryNotFound(w)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		appLibraryNotFound(w)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(appFileWriteTime))
	hd := w.Header()
	uploadsHeaders(w, "/"+name)
	hd.Set("Content-Disposition", obligationDisposition(name))
	hd.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// appObligationFile: Pfad einer Datei an einem Eintrag oder Nachweis der Anlage; "" = nicht sichtbar.
func (h *Handler) appObligationFile(r *http.Request, id, refType, refID string) (string, error) {
	var infraID, oid string
	q := `SELECT infrastructure_id::text, id::text FROM infra_obligations WHERE id = $1::uuid`
	if refType == refObligationLog {
		q = `SELECT o.infrastructure_id::text, o.id::text FROM infra_obligation_log l JOIN infra_obligations o ON o.id = l.obligation_id WHERE l.id = $1::uuid`
	}
	err := h.db.QueryRow(r.Context(), q, refID).Scan(&infraID, &oid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if h.constructionSight(r).Locked(infraID) {
		return "", nil
	}
	acc, err := h.obligationAccess(r, infraID, oid, func(rt obligationRights) bool { return rt.View })
	if errors.Is(err, errObligationNotFound) || errors.Is(err, errObligationDenied) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, fp, err := h.obligationFileRow(r.Context(), infraID, oid, id, acc.Kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	full, _ := obligationFilePath(fp)
	return full, nil
}

// appUploadFile: Pfad einer Datei unter uploads; "" = nicht sichtbar oder keine Art, die die App zeigt.
func (h *Handler) appUploadFile(r *http.Request, refType, refID, docKind, stored string) (string, error) {
	switch refType {
	case "infrastructure":
		if h.constructionSight(r).Locked(refID) {
			return "", nil
		}
	case "inventory":
	case toolingRef:
		if !bareUUIDRe.MatchString(refID) || !h.toolingCan(r, permToolingView, refID) {
			return "", nil
		}
	case "ms_document":
		if !bareUUIDRe.MatchString(refID) || !h.canMSView(r) {
			return "", nil
		}
		if _, err := h.appKnowledgeDoc(r, refID); errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		} else if err != nil {
			return "", err
		}
	default:
		if kind, ok := appDocKinds[refType]; !ok || !appKindAllowed(appDevice(r), kind) {
			return "", nil
		}
	}
	rel := uploadsRelStored(stored)
	if rel == "" || uploadsPathTricky("/"+rel) || uploadsHidden("/uploads/"+rel) || uploadsInPrivate(attachments.UploadDir, "/uploads/"+rel) {
		return "", nil
	}
	visible, _, err := h.AttachmentRefVisible(r, refType, refID, docKind, rel)
	if err != nil || !visible {
		return "", err
	}
	return filepath.Join(attachments.UploadDir, filepath.FromSlash(rel)), nil
}
