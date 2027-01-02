package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Lagerplatz-Detailseite (/storage/{id}) mit Reitern: Uebersicht mit Bestand,
// Bewegungen, Feldsaetze, Dokumente, Verknuepfungen, Historie.

var storageNodeLabels = map[string]string{"lagerort": "Lagerort", "regal": "Regal", "fach": "Fach", "platz": "Platz"}
var storageNodeIcons = map[string]string{"lagerort": "ti-building-warehouse", "regal": "ti-layout-rows", "fach": "ti-box", "platz": "ti-map-pin"}

type storageCrumb struct{ ID, Name string }

type storageChild struct {
	ID, Name, TypeLabel, Icon string
	Parts                     int
}

// storagePartAt: ein Teil mit Bestand an einem Ort (Zeile der Bestandstabelle).
type storagePartAt struct{ Part, Node string }

// storageChildPartCounts: verschiedene Teile mit Bestand je Unterort (samt dessen Unterorten) –
// aus denselben sichtbaren Bestandszeilen wie die Tabelle, damit Zähler und Tabelle nicht
// auseinanderlaufen (fremde Teile oder Orte zählen nicht mit). topOf: Ort → Unterort darüber.
func storageChildPartCounts(topOf map[string]string, held []storagePartAt) map[string]int {
	seen := map[storagePartAt]bool{}
	out := map[string]int{}
	for _, h := range held {
		top, ok := topOf[h.Node]
		if !ok {
			continue // am Ort selbst, nicht in einem Unterort
		}
		if k := (storagePartAt{Part: h.Part, Node: top}); !seen[k] {
			seen[k] = true
			out[top]++
		}
	}
	return out
}

type storageStockRow struct {
	PartID, PartNumber, Name, Unit, Qty, MinQty, Path, NodeID string
	StatusLabel, StatusClass                                  string
}

type StorageDetailData struct {
	BaseData
	ID, Name, Type, TypeLabel, Icon, Description, Location, Capacity string
	Crumbs                                                           []storageCrumb
	ParentID                                                         string
	Children                                                         []storageChild
	Stock                                                            []storageStockRow
	Movements                                                        []PartMovementRow
	MovementParts                                                    map[string]string
	MovesBar                                                         SortBar
	PartCount                                                        int
	StockValue                                                       string
	Error                                                            string
	// Baum und Detail (Paket 2 Material): Reiter „Bearbeiten“ im Baum-Modus –
	// Rechte am Ort, eigene und wirksame Abteilung, Auswahl Abteilung und „Liegt in“
	LastCounted                string // „zuletzt gezählt“ (stock_counted.go)
	CanEdit, CanCreate         bool
	DeptOwn, DeptEff, DeptName string
	DeptOptions                []deptOption
	ParentOptions              []storageTarget
	KeeperOwn, KeeperName      string // verantwortliche Person (storage_keeper.go); KeeperOwn = am Ort selbst eingetragen
	KeeperInherited            bool
	Keepers                    []partnerOption
	Tooling                    toolingTabData // Reiter „Werkzeuge“ samt Unterplätzen (tooling.go)
}

func (h *Handler) StorageDetailPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, "inventory.view") && !h.hasPerm(r, "inventory.edit") {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	// Abteilung (0.82.100): ein Ort einer fremden Abteilung gilt als nicht vorhanden
	if !h.canSeeStorage(r, id) {
		http.Error(w, tr(h.requestLang(r), "Lagerort nicht gefunden."), http.StatusNotFound)
		return
	}
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für den lagerort laden")
		http.Error(w, tr(h.requestLang(r), "Die Daten konnten nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	deps := sc.Arg()
	d := StorageDetailData{ID: id, MovementParts: map[string]string{}}
	var desc, loc, cap *string
	if err := h.db.QueryRow(ctx, `SELECT name, type::text, description, location, capacity FROM storage_nodes WHERE id = $1::uuid`, id).
		Scan(&d.Name, &d.Type, &desc, &loc, &cap); err != nil {
		http.Redirect(w, r, "/storage?err="+url.QueryEscape("Lagerplatz nicht gefunden"), http.StatusFound)
		return
	}
	d.Description, d.Location, d.Capacity = derefOr(desc, ""), derefOr(loc, ""), derefOr(cap, "")
	d.TypeLabel, d.Icon = storageNodeLabels[d.Type], storageNodeIcons[d.Type]
	d.BaseData = h.baseData(r, "storage", d.Name, "Unterplätze")
	d.Tooling = h.toolingTab(r, d.NewFrame, toolingByStorage, id)
	d.Tooling.Hint = tr(d.Lang, "Hier zählt der Stammplatz: Auch eingebaute Werkzeuge stehen in dieser Liste, solange sie hierher gehören. Wo sie gerade sind, steht unter „Ort“.")

	// Pfad (Brotkrumen) von der Wurzel bis zum Platz – nur sichtbare Orte
	if rows, err := h.db.Query(ctx, `
		WITH RECURSIVE up AS (
			SELECT id, parent_id, name, 0 AS depth FROM storage_nodes WHERE id = $1::uuid
			UNION ALL SELECT n.id, n.parent_id, n.name, up.depth + 1 FROM storage_nodes n JOIN up ON n.id = up.parent_id
		) SELECT id::text, name FROM up WHERE depth > 0 AND `+stockNodeColVisibleSQL("up.id", 2)+` ORDER BY depth DESC`, id, deps); err == nil {
		for rows.Next() {
			var c storageCrumb
			if rows.Scan(&c.ID, &c.Name) == nil {
				d.Crumbs = append(d.Crumbs, c)
				d.ParentID = c.ID
			}
		}
		rows.Close()
	}
	if rows, err := h.db.Query(ctx, `
		SELECT n.id::text, n.name, n.type::text
		FROM storage_nodes n
		WHERE n.parent_id = $1::uuid AND n.active AND `+stockNodeVisibleSQL("n", 2)+` ORDER BY n.name`, id, deps); err == nil {
		for rows.Next() {
			var c storageChild
			var typ string
			if rows.Scan(&c.ID, &c.Name, &typ) == nil {
				c.TypeLabel, c.Icon = storageNodeLabels[typ], storageNodeIcons[typ]
				d.Children = append(d.Children, c)
			}
		}
		rows.Close()
	}
	// Unterort je Ort darunter (für die Zähler aus denselben Bestandszeilen wie die Tabelle)
	topOf := map[string]string{}
	if rows, err := h.db.Query(ctx, `
		WITH RECURSIVE t AS (
			SELECT id, id AS top FROM storage_nodes WHERE parent_id = $1::uuid AND active
			UNION ALL SELECT n.id, t.top FROM storage_nodes n JOIN t ON n.parent_id = t.id
		) SELECT id::text, top::text FROM t`, id); err == nil {
		for rows.Next() {
			var n, top string
			if rows.Scan(&n, &top) == nil {
				topOf[n] = top
			}
		}
		rows.Close()
	}
	var held []storagePartAt // Bestandszeilen ≠ 0 der Tabelle

	_, paths, _ := h.stockVisiblePaths(ctx, sc)
	var value float64
	movMode := h.sortMode(r, "moves")
	d.MovesBar = h.sortBar(r, "moves", movMode, r.URL.Path+"?tab=moves", "")
	// Bestand: sichtbarer Ort und sichtbares Teil (wie Liste und canSeePart) – ein Teil einer
	// fremden Abteilung an einem Ort ohne Abteilung fehlt; Wert und Anzahl aus denselben Zeilen
	if rows, err := h.db.Query(ctx, `
		WITH RECURSIVE sub AS (SELECT id FROM storage_nodes WHERE id = $1::uuid
		                       UNION ALL SELECT n.id FROM storage_nodes n JOIN sub ON n.parent_id = sub.id),
		`+stockPartDeptCTE+`
		SELECT sp.id::text, sp.part_number, sp.name, sp.unit, st.qty::float8, sp.min_qty::float8, sp.critical_qty::float8,
		       sp.stock_qty::float8, sp.price::float8, st.storage_node_id::text
		FROM spare_part_stock st JOIN spare_parts sp ON sp.id = st.part_id AND sp.active
		WHERE st.storage_node_id IN (SELECT id FROM sub) AND `+stockNodeColVisibleSQL("st.storage_node_id", 2)+`
		  AND `+stockPartVisibleSQL("sp", 2)+`
		ORDER BY sp.name`, id, deps); err == nil {
		seen := map[string]bool{}
		for rows.Next() {
			var s storageStockRow
			var qty, min, crit, total, price float64
			if rows.Scan(&s.PartID, &s.PartNumber, &s.Name, &s.Unit, &qty, &min, &crit, &total, &price, &s.NodeID) != nil {
				continue
			}
			s.Qty, s.MinQty = formatQty(qty), formatQty(min)
			s.Path = strings.TrimPrefix(paths[s.NodeID], paths[id])
			s.Path = strings.TrimPrefix(s.Path, " › ")
			_, s.StatusLabel, s.StatusClass = partStatus(total, min, crit)
			value += qty * price
			d.Stock = append(d.Stock, s)
			if qty != 0 {
				held = append(held, storagePartAt{Part: s.PartID, Node: s.NodeID})
			}
			if !seen[s.PartID] {
				seen[s.PartID] = true
				d.PartCount++
			}
		}
		rows.Close()
	}
	d.StockValue = formatEuro(value)
	counts := storageChildPartCounts(topOf, held)
	for i := range d.Children {
		d.Children[i].Parts = counts[d.Children[i].ID]
	}

	// Bewegungen: dieselbe Sicht wie die Seite Lagerbewegungen (movesSightSQL) – Anlage oder
	// Ort in den eigenen Abteilungen, eigene Buchungen; ohne Anlage an Orten ohne Abteilung nur
	// mit Recht überall
	movArgs := []any{id, deps}
	sight := ""
	if !sc.All {
		movArgs = append(movArgs, getUser(r).ID, append([]string{}, sc.Depts...))
		sight = " AND " + movesSightSQL("sm.created_by", movesEffSQL, "sm.storage_node_id", 3, 4)
	}
	refP := len(movArgs) + 1 // Vorgänge im Text nur mit Sicht (movement_ref.go)
	refSight := h.movesRefSightOrNone(r)
	movArgs = append(movArgs, refSight.args()...)
	if rows, err := h.db.Query(ctx, `
		WITH RECURSIVE sub AS (SELECT id FROM storage_nodes WHERE id = $1::uuid
		                       UNION ALL SELECT n.id FROM storage_nodes n JOIN sub ON n.parent_id = sub.id),
		`+movesDeptCTE+`
		SELECT sm.created_at, sm.type::text, sm.transfer_id IS NOT NULL, sm.qty::float8, sm.qty_before::float8, sm.qty_after::float8,
		       COALESCE(sm.storage_node_id::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
		       COALESCE(sm.reference, ''), sp.id::text, sp.part_number || ' · ' || sp.name, `+refSight.colsSQL(refP)+`
		FROM stock_movements sm JOIN spare_parts sp ON sp.id = sm.part_id
		LEFT JOIN users u ON u.id = sm.created_by`+movesRefJoins+`
		WHERE sm.storage_node_id IN (SELECT id FROM sub) AND `+stockNodeColVisibleSQL("sm.storage_node_id", 2)+sight+`
		ORDER BY `+movesOrder(movMode)+` LIMIT 200`, movArgs...); err == nil {
		for rows.Next() {
			var mv PartMovementRow
			var at time.Time
			var qty, before, after float64
			var node, partID, partLabel string
			var transfer bool
			var ref movementRef
			if err := rows.Scan(append([]any{&at, &mv.TypeKey, &transfer, &qty, &before, &after, &node, &mv.User, &mv.Reference, &partID, &partLabel}, ref.dest()...)...); err != nil {
				componentLog("lager").Error().Err(err).Msg("bewegung des lagerorts lesen")
				continue
			}
			mv.Reference, _ = ref.texts(mv.Reference, "")
			mv.Date = at.Local().Format("02.01.2006 15:04")
			mv.TypeLabel = movementLabel(mv.TypeKey, transfer)
			mv.Qty, mv.Before, mv.After, mv.Path = formatQty(qty), formatQty(before), formatQty(after), paths[node]
			mv.RecordURL, mv.RecordLabel = "/inventory/"+partID, partLabel
			d.Movements = append(d.Movements, mv)
		}
		if err := rows.Err(); err != nil {
			componentLog("lager").Error().Err(err).Msg("bewegungen des lagerorts unvollständig")
		}
		rows.Close()
	}
	// Abteilung, Rechte am Ort und Auswahlen des Reiters „Bearbeiten“ (beide Rahmen; die
	// Übersicht zeigt die Abteilung auch klassisch)
	if own, eff, err := h.storageDeptOf(ctx, id); err == nil {
		d.DeptOwn, d.DeptEff = own, eff
		if eff != "" {
			d.DeptName = h.deptNameOf(ctx, eff)
		}
	} else {
		componentLog("lager").Warn().Err(err).Msg("abteilung des lagerorts laden")
	}
	d.LastCounted = h.nodeLastCounted(ctx, d.Lang, id)
	d.CanEdit = h.hasPermRec(r, "inventory.edit", "storage", id)
	if kid, name, inherited, err := h.storageKeeper(ctx, id); err != nil {
		componentLog("lager").Warn().Err(err).Msg("lagerverantwortliche person laden")
	} else if d.KeeperName, d.KeeperInherited = name, inherited; !inherited {
		d.KeeperOwn = kid
	}
	d.CanCreate = h.hasPermRec(r, "inventory.create", "storage", id)
	if d.CanEdit {
		d.DeptOptions = h.storageDeptOptions(r)
		d.Keepers = h.storageKeeperOptions(ctx, d.KeeperOwn)
		if tree, err := h.visibleStorageViews(ctx, sc); err == nil {
			d.ParentOptions = storageTargets(withoutStorageSubtree(tree, id))
		}
	}
	h.attachStockTree(r, &d.BaseData, "storage-node", stockSel{NodeID: id}, &stockListCtx{Scope: &sc})
	h.render(w, "storage_detail", d)
}

// visibleStorageViews: der Lagerbaum (storage.GetTree) nur mit den Orten, die sc sieht – die
// sichtbaren Unterorte eines fremden Orts hängen am nächsten sichtbaren Vorfahren –, samt
// eigener und wirksamer Abteilung je Ort. Fehler: kein Baum (fail-closed beim Aufrufer).
func (h *Handler) visibleStorageViews(ctx context.Context, sc stockScope) ([]StorageNodeView, error) {
	if h.storage == nil {
		return nil, errRecordDeptNoDB
	}
	own, eff, err := h.stockNodeDepts(ctx)
	if err != nil {
		return nil, err
	}
	tree, err := h.storage.GetTree(ctx)
	if err != nil {
		return nil, err
	}
	var full []StorageNodeView
	for _, n := range tree {
		full = append(full, storageNodeView(n))
	}
	if !sc.All {
		full = pruneStorageTreeByDept(full, func(id string) bool { return sc.Sees(deptOne(eff[id]), deptListHas) })
	}
	setStorageNodeDepts(full, own, eff)
	return full, nil
}

// findStorageNodeView: Ort id im Baum (nil = nicht darin, also nicht sichtbar).
func findStorageNodeView(ns []StorageNodeView, id string) *StorageNodeView {
	for i := range ns {
		if ns[i].ID == id {
			n := ns[i]
			return &n
		}
		if f := findStorageNodeView(ns[i].Children, id); f != nil {
			return f
		}
	}
	return nil
}

// withoutStorageSubtree: der Baum ohne den Ort id samt allem darunter (Auswahl „Liegt in“ –
// ein Ort kann nicht in sich selbst liegen).
func withoutStorageSubtree(ns []StorageNodeView, id string) []StorageNodeView {
	var out []StorageNodeView
	for _, n := range ns {
		if n.ID == id {
			continue
		}
		n.Children = withoutStorageSubtree(n.Children, id)
		out = append(out, n)
	}
	return out
}

// storageDeptOptions: Abteilungen, die die Person einem Lagerort geben darf (eigenes
// inventory.edit in ihr, mayAssignStorageDept). Ohne Rechtedienst oder Datenbank: keine.
func (h *Handler) storageDeptOptions(r *http.Request) []deptOption {
	if h.db == nil || h.rbac == nil {
		return nil
	}
	var out []deptOption
	for _, o := range h.simpleOptions(r.Context(), `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`) {
		if h.mayAssignStorageDept(r, o.Value) {
			out = append(out, deptOption{ID: o.Value, Name: o.Label})
		}
	}
	return out
}

// storageRootDeptOptions: Abteilungen für einen neuen obersten Lagerort – die, in denen die
// Person inventory.create hat (mayCreateRootIn). Ohne Rechtedienst oder Datenbank: keine.
func (h *Handler) storageRootDeptOptions(r *http.Request) []deptOption {
	if h.db == nil || h.rbac == nil {
		return nil
	}
	var out []deptOption
	for _, o := range h.simpleOptions(r.Context(), `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`) {
		if h.mayCreateRootIn(r, o.Value) {
			out = append(out, deptOption{ID: o.Value, Name: o.Label})
		}
	}
	return out
}

// mayCreateRootIn: darf die Person einen neuen obersten Lagerort in Abteilung d anlegen?
// inventory.create in d genügt (Ruling B7) – die eigene Abteilung zuzuordnen gibt niemandem
// mehr Rechte. Ohne Rechtedienst: nein.
func (h *Handler) mayCreateRootIn(r *http.Request, d string) bool {
	return h.rbac != nil && d != "" && h.mayGrantIn(r, "inventory.create", d)
}

// fillStorageRootDept: Feld Abteilung im Formular „Neuer Lagerort“ – ohne inventory.create
// überall fehlt „keine Abteilung“ (RootNeedsDept, der Server weist ohne Abteilung ab), wählbar
// sind die Abteilungen mit inventory.create (RootDeptOptions), die eigene ist vorgewählt.
// DeptOptions (inventory.edit) gilt für das Bearbeiten bestehender Orte im Baum.
func (h *Handler) fillStorageRootDept(r *http.Request, data *StoragePageData) {
	data.DeptOptions = h.storageDeptOptions(r)
	data.RootDeptOptions = h.storageRootDeptOptions(r)
	data.RootNeedsDept = !h.stockPermAll(r, "inventory.create")
	if h.db == nil {
		return
	}
	var own string
	_ = h.db.QueryRow(r.Context(), `SELECT COALESCE(department_id::text, '') FROM users WHERE id::text = $1`, getUser(r).ID).Scan(&own)
	for _, o := range data.RootDeptOptions {
		if o.ID == own {
			data.RootDept = own
		}
	}
}
