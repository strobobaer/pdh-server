package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv (0.82.489, Entwurf docs/superpowers/specs/2026-12-28-werkzeugarchiv-design.md): Sägen, Fräser,
// Bohrer und Zerspaner mit Akte. Gebucht wird nur über internal/core/tooling. Diese Datei: Rechte, Sicht, Laden,
// Liste und Baum. Weitere Teile:
//
//	tooling_detail.go    Akte, Anlegen, Ändern, Löschen, Schritte (Ausmustern, Zurücknehmen …)
//	tooling_guard.go     Rechte und Buchung: Grundlage vor und unter der Sperre vergleichen
//	tooling_row.go       schnelle Reihenerfassung
//	tooling_places.go    Einsatzstellen, Reiter an der Anlage
//	tooling_change.go    Assistent „Werkzeugwechsel“
//	tooling_sharpen.go   Schärfen: wartende Werkzeuge, „geschärft zurück“, Vorschläge
//	tooling_orders.go    Schärfaufträge und Sendungen: anlegen, Ergebnis, Kosten, Buchungen (Paket 3)
//	tooling_costs.go     Schärfkosten nachtragen (Paket 4)
//	tooling_labels.go    Etikett „Werkzeug“ (Paket 4)
//	tooling_scan.go      Scannen: QR-Code, Nummer, Gravur (Paket 4)
//	terminal_tooling.go  Werkzeugwechsel am Terminal (Paket 4)
//	tooling_parts.go     Kleinteile als Menge: Rechte, Auswahl im Assistenten, „Aus dem Lager übernehmen“ (Paket 5)
//	tooling_heads.go     Kopf, Messersatz und lose Messer: Inhalt, Messertausch, einzelne Messer ersetzen (Paket 5)
//	tooling_parts_page.go  Seiten „Kleinteile“ und „Kleinteil“ mit ihren Schritten
//	tooling_settings.go  Arten, Einheiten, Gründe und Lagerorte für Kleinteile
//	tooling_usage.go     Laufleistung, Intervalle, Zähler der Anlage (Paket 2)
//	tooling_stats*.go    Auswertung: Laden und Sicht, Seite, CSV, Druckblatt (Paket 6)
//	tooling_job.go       Meldungen und Aufgaben zu fälligen Wechseln
//	tooling_widgets.go   Startseite des Bereichs, Widgets, Strg+K
//
// Die Abteilung eines Werkzeugs liefert die Sicht tooling_department (Migration 548). Eine Einsatzstelle gehört zu
// ihrer Anlage: Sichtbar ist sie, wo die Anlage sichtbar ist. Namen fremder Anlagen und Lagerorte erscheinen nie.

const (
	toolingRef = "tooling"

	permToolingView    = "tooling.view"
	permToolingChange  = "tooling.change"
	permToolingSharpen = "tooling.sharpen"
	permToolingRetire  = "tooling.retire"
	permToolingEdit    = "tooling.edit"
	permToolingAdmin   = "tooling.admin"
	permToolingLabor   = "tooling.cost_view" // Arbeitszeit in Euro; der Bereichsadministrator hat es nicht von selbst (rbac/scope.go)

	toolingURL         = "/werkzeuge"
	toolingChangeURL   = "/werkzeuge/wechsel"
	toolingPlacesURL   = "/werkzeuge/stellen"
	toolingSharpenURL  = "/werkzeuge/schaerfen"
	toolingPartsURL    = "/werkzeuge/kleinteile"
	toolingSettingsURL = "/werkzeuge/einstellungen"
	overviewToolingURL = "/uebersicht/werkzeuge"

	toolingShowLimit = 500
	toolingTime      = "02.01.2006 15:04"
	toolingInput     = "2006-01-02T15:04" // datetime-local
)

// toolingLoadLimit: So viele Werkzeuge laden Seiten mit Baum höchstens (toolingSome). Die Liste sagt es, wenn mehr da
// sind; alles, was vollständig sein muss, lädt toolingAll.
var toolingLoadLimit = 20000

// toolingStates: Zustände in der Reihenfolge der Filter.
var toolingStates = []struct{ Key, Label, Class, Tone string }{
	{tooling.InUse, "Im Einsatz", "b-blue", ""},
	{tooling.Stock, "Im Lager (scharf)", "b-green", ""},
	{tooling.Waiting, "Wartet auf Schärfen", "b-amber", "warn"},
	{tooling.SharpInt, "Beim Schärfen", "b-amber", "warn"},
	{tooling.SharpExt, "Außer Haus", "b-amber", "warn"},
	{tooling.Proposed, "Ausmustern vorgeschlagen", "b-red", "err"},
	{tooling.Retired, "Ausgemustert", "b-gray", ""},
}

func toolingState(key string) (label, class, tone string) {
	for _, s := range toolingStates {
		if s.Key == key {
			return s.Label, s.Class, s.Tone
		}
	}
	return key, "b-gray", ""
}

// toolingItem: ein Werkzeug, wie Liste und Akte es zeigen.
type toolingItem struct {
	ID, Number, Engraved, Name, KindID, Kind, Build string
	Sharpenable                                     bool
	SizeLabel                                       string // Maß der Schärfgrenze, z. B. „Bandbreite in mm“
	ManufacturerID, Manufacturer, Model             string
	SupplierID, Supplier, Serial, Dims, Notes       string
	StorageID, DepartmentID, Department             string
	LastInfraID, Status                             string
	StartSharpenings, SharpenCount                  int
	DaysOwn, DaysEff                                *int // Wechsel nach Tagen: eigenes und geltendes Intervall
	MaxOwn, MaxEff                                  *int
	MinOwn, MinEff, LastSize, Price                 *float64
	PurchasedOn, SharpSince                         *time.Time
	PropReason, PropNote, PropBy                    string
	PropAt                                          *time.Time
	UseID, PlaceID, PlaceName, InfraID              string
	Since                                           *time.Time
	UpdatedAt                                       time.Time
	Pieces                                          *int   // Messer im Satz bzw. Plätze im Kopf
	Parent, ParentNo                                string // Kopf, in dem der Satz steckt
	KnifeKind                                       string // Kopf: Art seiner Messer
	KnivesOpen                                      bool   // Kopf: Messer noch nicht als scharf gemeldet – so lässt er sich nicht einbauen

	// für die Anzeige (toolingPlaces.fill)
	StoragePath, InfraPath, LastInfraPath string
	Inside                                *toolingInside // Messer im Kopf (toolingInsides)
}

func (t toolingItem) StateLabel() string { l, _, _ := t.state(); return l }
func (t toolingItem) StateClass() string { _, c, _ := t.state(); return c }

// state: wie toolingState. Ein Satz in einem ausgebauten Kopf liegt nicht scharf im Lager: Wie weit er gelaufen ist, sagt seine Laufleistung.
func (t toolingItem) state() (label, class, tone string) {
	if label, class, tone = toolingState(t.Status); t.Status == tooling.Stock && t.Parent != "" {
		label, class = "Im Kopf", "b-gray"
	}
	return label, class, tone
}

// ToSharpen: wartet auf Schärfen.
func (t toolingItem) ToSharpen() bool { return t.Status == tooling.Waiting && t.Sharpenable }
func (t toolingItem) URL() string     { return toolingURL + "/" + t.ID }

// Sharpenings: bisherige Schärfungen samt Anfangsstand.
func (t toolingItem) Sharpenings() int { return t.StartSharpenings + t.SharpenCount }

// AtLimit: Schärfgrenze erreicht (Zahl der Schärfungen oder kleinstes Maß).
func (t toolingItem) AtLimit() bool {
	return (t.MaxEff != nil && t.Sharpenings() >= *t.MaxEff) || (t.MinEff != nil && t.LastSize != nil && *t.LastSize <= *t.MinEff)
}

func (t toolingItem) SinceText() string { return toolingAt(t.Since) }

// Where: wo das Werkzeug gerade ist.
func (t toolingItem) Where() string {
	where := t.StoragePath
	if t.UseID != "" {
		where = joinSub(t.InfraPath, t.PlaceName)
	} else if t.Parent != "" { // sein Lagerort ist nur der Stammplatz
		where = ""
	}
	return joinSub(t.ParentNo, where)
}

func toolingAt(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(workLocation).Format(toolingTime)
}

// toolingNum: Zahl mit Komma ("" = leer).
func toolingNum(v *float64) string {
	if v == nil {
		return ""
	}
	return strings.ReplaceAll(strconv.FormatFloat(*v, 'f', -1, 64), ".", ",")
}

const toolingSelect = `SELECT i.id::text, i.number, i.engraved_no, i.name, i.kind_id::text, k.name, i.build, k.sharpenable, k.min_size_label,
		COALESCE(i.manufacturer_id::text, ''), COALESCE(m.name, ''), i.model_text, COALESCE(i.supplier_id::text, ''), COALESCE(s.name, ''),
		i.serial_no, i.dims_text, i.notes, COALESCE(i.storage_node_id::text, ''), COALESCE(i.department_id::text, ''), COALESCE(d.name, ''),
		COALESCE(i.last_infrastructure_id::text, ''), i.status, i.start_sharpenings, i.sharpen_count, i.max_sharpenings,
		COALESCE(i.max_sharpenings, k.max_sharpenings), i.min_size::float8, COALESCE(i.min_size, k.min_size)::float8, i.last_size::float8,
		i.price::float8, i.purchased_on, i.sharp_since, COALESCE(r.name, ''), i.proposed_note,
		COALESCE(TRIM(pu.first_name || ' ' || pu.last_name), ''), i.proposed_at,
		COALESCE(u.id::text, ''), COALESCE(p.id::text, ''), COALESCE(p.name, ''), COALESCE(u.infrastructure_id::text, ''), u.started_at, i.updated_at,
		i.every_days, COALESCE(i.every_days, k.every_days), i.pieces, COALESCE(i.parent_id::text, ''), COALESCE(k.insert_kind_id::text, ''), i.knives_open
	FROM tooling_items i
	JOIN tooling_kinds k ON k.id = i.kind_id
	LEFT JOIN business_partners m ON m.id = i.manufacturer_id
	LEFT JOIN business_partners s ON s.id = i.supplier_id
	LEFT JOIN departments d ON d.id = i.department_id
	LEFT JOIN tooling_reasons r ON r.id = i.proposed_reason_id
	LEFT JOIN users pu ON pu.id = i.proposed_by
	LEFT JOIN tooling_uses u ON u.item_id = i.id AND u.ended_at IS NULL AND u.voided_at IS NULL
	LEFT JOIN tooling_places p ON p.id = u.place_id`

func scanTooling(row pgx.Row) (toolingItem, error) {
	var t toolingItem
	err := row.Scan(&t.ID, &t.Number, &t.Engraved, &t.Name, &t.KindID, &t.Kind, &t.Build, &t.Sharpenable, &t.SizeLabel,
		&t.ManufacturerID, &t.Manufacturer, &t.Model, &t.SupplierID, &t.Supplier,
		&t.Serial, &t.Dims, &t.Notes, &t.StorageID, &t.DepartmentID, &t.Department,
		&t.LastInfraID, &t.Status, &t.StartSharpenings, &t.SharpenCount, &t.MaxOwn,
		&t.MaxEff, &t.MinOwn, &t.MinEff, &t.LastSize,
		&t.Price, &t.PurchasedOn, &t.SharpSince, &t.PropReason, &t.PropNote,
		&t.PropBy, &t.PropAt,
		&t.UseID, &t.PlaceID, &t.PlaceName, &t.InfraID, &t.Since, &t.UpdatedAt, &t.DaysOwn, &t.DaysEff, &t.Pieces, &t.Parent, &t.KnifeKind, &t.KnivesOpen)
	return t, err
}

// toolingVisibleSQL: Werkzeuge in der Reichweite der Person (wie gaugeVisibleSQL; ohne Abteilung: Recht irgendwo).
func toolingVisibleSQL(alias string, p int) string {
	col, ph := alias+".id", "$"+strconv.Itoa(p)+"::uuid[]"
	return `(` + ph + ` IS NULL OR (cardinality(` + ph + `) > 0 AND (` +
		col + ` NOT IN (SELECT item_id FROM tooling_department) OR ` +
		col + ` IN (SELECT item_id FROM tooling_department WHERE department_id = ANY(` + ph + `)))))`
}

// toolingItems: sichtbare Werkzeuge; cond verwendet Platzhalter ab $2.
func (h *Handler) toolingItems(ctx context.Context, sight stockScope, cond string, args ...any) ([]toolingItem, error) {
	return h.toolingItemsMax(ctx, sight, 0, cond, args...)
}

// toolingItemsMax: höchstens limit Werkzeuge (0 = alle).
func (h *Handler) toolingItemsMax(ctx context.Context, sight stockScope, limit int, cond string, args ...any) ([]toolingItem, error) {
	if h.db == nil || sight.None() {
		return nil, nil
	}
	if cond != "" {
		cond = " AND (" + cond + ")"
	}
	order := ` ORDER BY k.sort, lower(k.name), lower(i.name), i.number`
	if limit > 0 {
		order += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := h.db.Query(ctx, toolingSelect+` WHERE `+toolingVisibleSQL("i", 1)+cond+order, append([]any{sight.Arg()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingItem
	for rows.Next() {
		t, err := scanTooling(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (h *Handler) loadTooling(ctx context.Context, id string) (toolingItem, error) {
	return scanTooling(h.db.QueryRow(ctx, toolingSelect+` WHERE i.id = $1::uuid`, id))
}

// toolingMay: Recht irgendwo. Wer im Werkzeugarchiv bucht oder pflegt, muss es auch lesen dürfen.
func (h *Handler) toolingMay(r *http.Request, perm string) bool {
	return h.hasPerm(r, perm) && (perm == permToolingView || h.hasPerm(r, permToolingView))
}

// toolingCan: Recht an genau diesem Werkzeug, zusammen mit dem Leserecht. Liegt sein Einsatzort in einer gesperrten Anlage im Bau, bleibt nur
// das Ansehen.
func (h *Handler) toolingCan(r *http.Request, perm, id string) bool {
	if !h.hasPermRec(r, perm, toolingRef, id) || (perm != permToolingView && !h.hasPermRec(r, permToolingView, toolingRef, id)) {
		return false
	}
	cs := h.constructionSight(r)
	if perm == permToolingView || !cs.Active() {
		return true
	}
	var infra string
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE((SELECT u.infrastructure_id FROM tooling_uses u WHERE u.item_id = i.id
			AND u.ended_at IS NULL AND u.voided_at IS NULL)::text, i.last_infrastructure_id::text, '') FROM tooling_items i WHERE i.id = $1::uuid`, id).Scan(&infra); err != nil {
		return false
	}
	return !cs.Locked(infra)
}

// toolingStorageOK: gilt das Recht am Lagerort? hasDept: Der Ort gehört zu einer Abteilung.
func (h *Handler) toolingStorageOK(r *http.Request, perm, node string) (ok, hasDept bool, err error) {
	if !h.hasPerm(r, perm) {
		return false, false, nil
	}
	if node == "" {
		return true, false, nil
	}
	ds, err := h.recordDepartmentsErr(r.Context(), "storage", node)
	if err != nil {
		return false, false, err
	}
	return len(ds) == 0 || h.hasPermIn(r, perm, ds), len(ds) > 0, nil
}

// toolingNodeAllowed: wie toolingStorageOK, als Meldung für die Person.
func (h *Handler) toolingNodeAllowed(r *http.Request, perm, node string) error {
	if node == "" {
		return nil
	}
	ok, _, err := h.toolingStorageOK(r, perm, node)
	if err == nil && !ok {
		err = inField("storage_node_id", errors.New("Für diesen Lagerort fehlt dir das Recht."))
	}
	return err
}

// toolingTargetOK: Beim Anlegen und Ändern muss das Recht in der Abteilung, an der Anlage und am Lagerort gelten –
// jedes für sich, nie über die Vereinigung (wie gaugeTargetOK). Ohne jede Abteilung gilt nur das Recht überall.
func (h *Handler) toolingTargetOK(r *http.Request, perm, dept, infra, node string) (bool, error) {
	ok, hasDept, err := h.toolingStorageOK(r, perm, node)
	if err != nil || !ok {
		return false, err
	}
	if dept != "" && !h.hasPermIn(r, perm, []string{dept}) {
		return false, nil
	}
	if infra != "" && !h.hasPermRec(r, perm, "infrastructure", infra) {
		return false, nil
	}
	if dept == "" && infra == "" && !hasDept {
		all, _ := h.scopeHome(r, perm)
		return all, nil
	}
	return true, nil
}

// toolingPlaces: Anlagen und Lagerorte, wie die Person sie lesen darf.
type toolingPlaces struct {
	infra         []InfraNodeView
	infraPath     map[string]string
	infraHidden   map[string]bool
	storages      []partnerOption
	storagePath   map[string]string
	storageHidden map[string]bool
	gone          map[string]bool // stillgelegte Anlagen mit Einsatzstellen
	lang          string
	sight         stockScope
	cut           bool            // toolingSome: es gibt mehr Werkzeuge als geladen
	parts         map[string]bool // Kleinteile, die die Person sieht (tooling.view und ein Lagerrecht am Teil)
	err           error           // Anlagen oder Kleinteile nicht ganz geladen: Wer daraus rechnet, bricht ab
}

func (h *Handler) toolingPlacesFor(r *http.Request, sight stockScope) toolingPlaces {
	p := toolingPlaces{lang: h.requestLang(r), sight: sight}
	nodes, treeErr := h.infraTreeForErr(r)
	var infraErr error
	p.infra, p.infraPath, p.infraHidden, infraErr = h.infraPlacesErr(r.Context(), "werkzeuge", sight, nodes, nil)
	p.storages, p.storagePath, p.storageHidden = h.stockVisiblePaths(r.Context(), sight)
	goneErr := h.toolingGonePlaces(r, sight, &p)
	if goneErr != nil {
		componentLog("werkzeuge").Error().Err(goneErr).Msg("stillgelegte anlagen laden")
	}
	var err error
	if p.parts, err = h.toolingPartsSeen(r); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("sichtbare kleinteile laden")
	}
	p.err = errors.Join(treeErr, infraErr, goneErr, err)
	return p
}

// toolingGonePlaces ergänzt stillgelegte Anlagen mit Einsatzstellen: Im Baum fehlen sie, das Werkzeug darin muss aber
// lesbar bleiben und herauskommen. Sicht wie bei den anderen Anlagen (visibleGaugeInfra).
func (h *Handler) toolingGonePlaces(r *http.Request, sight stockScope, p *toolingPlaces) error {
	p.gone = map[string]bool{}
	if h.db == nil || sight.None() {
		return nil
	}
	cs := h.constructionSight(r) // vor der Abfrage: braucht selbst eine Datenbankverbindung
	rows, err := h.db.Query(r.Context(), `SELECT f.id::text, f.name FROM infrastructure f WHERE NOT f.active
		AND EXISTS (SELECT 1 FROM tooling_places t WHERE t.infrastructure_id = f.id)
		AND ($1::uuid[] IS NULL OR NOT EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = f.id AND d.department_id IS NOT NULL)
			OR EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = f.id AND d.department_id = ANY($1::uuid[])))
		ORDER BY lower(f.name), f.id`, sight.Arg())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n InfraNodeView
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return err
		}
		if cs.Locked(n.ID) || p.infraPath[n.ID] != "" {
			continue
		}
		n.Name += " (" + tr(p.lang, "stillgelegt") + ")"
		n.Path, n.TypeIcon = n.Name, "ti-archive"
		p.gone[n.ID], p.infraPath[n.ID] = true, n.Path
		p.infra = append(p.infra, n)
	}
	return rows.Err()
}

// infraName: Pfad einer Anlage; eine fremde ohne Namen.
func (p toolingPlaces) infraName(id string) string {
	if id == "" {
		return ""
	}
	if s := p.infraPath[id]; s != "" {
		return s
	}
	return tr(p.lang, movesForeign)
}

func (p toolingPlaces) sees(infraID string) bool { return p.infraPath[infraID] != "" }

func (p toolingPlaces) fill(t *toolingItem) {
	t.StoragePath = stockNodePath(p.lang, t.StorageID, p.storagePath, p.storageHidden)
	t.InfraPath, t.LastInfraPath = p.infraName(t.InfraID), p.infraName(t.LastInfraID)
	if t.InfraID != "" && !p.sees(t.InfraID) {
		t.PlaceName, t.PlaceID, t.Since = "", "", nil
	}
}

func (h *Handler) toolingSight(r *http.Request) (stockScope, error) {
	return h.stockScopeFor(r, permToolingView)
}

// ── Liste ──

type toolingListData struct {
	BaseData
	Rows                  []toolingItem
	Total                 int
	Cut                   string // Hinweis: es sind nicht alle Werkzeuge geladen
	State, Q, Kind, Maker string
	By                    string // "" = nach Art und Hersteller, "ort" = nach Einsatzort
	Infra, InfraLabel     string
	Kinds                 []partnerOption
	States                []partnerOption
	Tools                 listTools
	Msg, Err              string
}

// toolingMatch: Zustand und Suche. Ohne Filter fehlen die ausgemusterten; die Suche findet auch sie.
func toolingMatch(t toolingItem, state, q string) bool {
	switch state {
	case "":
		if t.Status == tooling.Retired && q == "" {
			return false
		}
	case "alle":
	default:
		if t.Status != state {
			return false
		}
	}
	if q == "" {
		return true
	}
	for _, s := range []string{t.Number, t.Engraved, t.Name, t.Model, t.Serial, t.Dims, t.Manufacturer, t.Kind} {
		if strings.Contains(strings.ToLower(s), strings.ToLower(q)) {
			return true
		}
	}
	return false
}

const toolingNoMaker = "unbekannt"

func toolingMakerKey(t toolingItem) string {
	if t.ManufacturerID == "" {
		return toolingNoMaker
	}
	return t.ManufacturerID
}

// toolingListIn: Filter der Liste aus der Adresse.
func toolingListIn(q url.Values) toolingListData {
	return toolingListData{State: q.Get("zustand"), Q: strings.TrimSpace(q.Get("q")), Kind: q.Get("art"), Maker: q.Get("hersteller"), By: q.Get("nach"), Infra: q.Get("anlage")}
}

// toolingPick: die Zeilen der gefilterten Liste (Liste, CSV, Etiketten).
func (h *Handler) toolingPick(r *http.Request, d *toolingListData, all []toolingItem, places toolingPlaces) {
	var under map[string]bool
	if d.Infra != "" && d.Infra != toolingNoPlace {
		if !bareUUIDRe.MatchString(d.Infra) || !places.sees(d.Infra) {
			d.Infra = ""
		} else {
			under, d.InfraLabel = infraSubtreeIDs(h.infraTreeFor(r), d.Infra), places.infraName(d.Infra)
		}
	}
	for _, t := range all {
		if !toolingMatch(t, d.State, d.Q) || (d.Kind != "" && t.KindID != d.Kind) || (d.Maker != "" && toolingMakerKey(t) != d.Maker) ||
			(under != nil && !under[t.InfraID]) || (d.Infra == toolingNoPlace && t.InfraID != "") {
			continue
		}
		d.Rows = append(d.Rows, t)
	}
}

// ToolingWeb: GET /werkzeuge.
func (h *Handler) ToolingWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := toolingListIn(q)
	d.BaseData, d.Msg, d.Err = h.baseData(r, "tooling", "Werkzeuge", ""), q.Get("msg"), q.Get("fehler")
	if d.By != "ort" {
		d.By = ""
	}
	load := h.toolingSome
	if q.Get("export") == "csv" || d.State != "" || d.Q != "" || d.Kind != "" || d.Maker != "" || d.Infra != "" {
		load = h.toolingAll // erst filtern, dann begrenzen
	}
	all, places, err := load(r)
	if places.cut {
		d.Cut = fmt.Sprintf(tr(d.Lang, "Es gibt mehr als %d Werkzeuge. Hier und im Baum stehen nur die ersten – bitte suchen oder filtern. Die CSV-Datei enthält alle."), toolingLoadLimit)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeuge laden")
		d.Err = tr(d.Lang, "Die Werkzeuge konnten gerade nicht geladen werden.")
		if q.Get("export") == "csv" { // nie eine leere Datei statt des Fehlers
			http.Error(w, d.Err, http.StatusInternalServerError)
			return
		}
	}
	h.toolingPick(r, &d, all, places)
	if q.Get("export") == "csv" {
		toolingCSV(w, d.Rows, d.Lang)
		return
	}
	d.Total = len(d.Rows)
	d.Rows = d.Rows[:min(len(d.Rows), toolingShowLimit)]
	d.Kinds = h.simpleOptions(r.Context(), `SELECT id::text, name FROM tooling_kinds WHERE active ORDER BY sort, lower(name)`)
	for _, s := range toolingStates {
		d.States = append(d.States, partnerOption{s.Key, tr(d.Lang, s.Label)})
	}
	export := listURL(toolingURL, q, map[string]string{"export": "csv", "msg": "", "fehler": ""})
	d.Tools = listToolsFor(&d.BaseData, toolingURL, q, false, false, export, "")
	h.attachToolingFrame(r, &d.BaseData, toolingFrameIn{all: all, places: places, by: d.By, state: d.State, q: q, export: export,
		node: toolingNodeOf(d)})
	h.render(w, "tooling", d)
}

// toolingAll: alle sichtbaren Werkzeuge samt Orten.
func (h *Handler) toolingAll(r *http.Request) ([]toolingItem, toolingPlaces, error) {
	return h.toolingLoad(r, 0)
}

// toolingSome: wie toolingAll, höchstens toolingLoadLimit – für den Baum. places.cut: Es gibt mehr.
func (h *Handler) toolingSome(r *http.Request) ([]toolingItem, toolingPlaces, error) {
	list, places, err := h.toolingLoad(r, toolingLoadLimit+1)
	if len(list) > toolingLoadLimit {
		list, places.cut = list[:toolingLoadLimit], true
	}
	return list, places, err
}

func (h *Handler) toolingLoad(r *http.Request, limit int) ([]toolingItem, toolingPlaces, error) {
	sight, err := h.toolingSight(r)
	if err != nil {
		return nil, toolingPlaces{lang: h.requestLang(r)}, err
	}
	places := h.toolingPlacesFor(r, sight)
	list, err := h.toolingItemsMax(r.Context(), sight, limit, "")
	for i := range list {
		places.fill(&list[i])
	}
	if err == nil {
		err = h.toolingContents(r.Context(), places, list)
	}
	return list, places, err
}

// toolingTabData: Reiter „Werkzeuge“ am Hersteller, Lieferanten und Lagerort. Show = tooling.view (nur neuer Rahmen).
type toolingTabData struct {
	Show   bool
	Rows   []toolingItem
	Orders []toolingOrderRow  // Sendungen (nur am Partner)
	Parts  []toolingPartPlace // Kleinteile (nur am Lagerort)
	Hint   string             // was mitzählt
	Err    string
}

// Count: Zahl am Reiter – alles, was darin steht.
func (d toolingTabData) Count() int { return len(d.Rows) + len(d.Orders) + len(d.Parts) }

const (
	toolingByPartner = `i.manufacturer_id = $2::uuid OR i.supplier_id = $2::uuid`
	toolingByStorage = `i.storage_node_id IN (WITH RECURSIVE t AS (SELECT $2::uuid AS id UNION SELECT n.id FROM storage_nodes n JOIN t ON n.parent_id = t.id) SELECT id FROM t)`
)

func (h *Handler) toolingTab(r *http.Request, newFrame bool, cond, id string) (d toolingTabData) {
	if !newFrame || h.db == nil || !h.hasPerm(r, permToolingView) {
		return d
	}
	d.Show = true
	sight, err := h.toolingSight(r)
	if err == nil {
		d.Rows, err = h.toolingItems(r.Context(), sight, cond, id)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeuge zum stammsatz laden")
		d.Err = tr(h.requestLang(r), "Die Werkzeuge konnten gerade nicht geladen werden.")
		return d
	}
	if len(d.Rows) > 0 || cond == toolingByStorage {
		places := h.toolingPlacesFor(r, sight)
		if cond == toolingByStorage {
			if d.Parts, err = h.toolingPartsAt(r, places, id); err != nil {
				componentLog("werkzeuge").Error().Err(err).Msg("kleinteile am lagerort laden")
				d.Err = tr(h.requestLang(r), "Die Kleinteile konnten gerade nicht geladen werden.")
			}
		}
		for i := range d.Rows {
			places.fill(&d.Rows[i])
		}
		if err := h.toolingContents(r.Context(), places, d.Rows); err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("messer in köpfen laden")
		}
	}
	return d
}

func toolingCSV(w http.ResponseWriter, list []toolingItem, lang string) {
	l := func(s string) string { return tr(lang, s) }
	head := []string{l("Nummer"), l("Eingravierte Nummer"), l("Bezeichnung"), l("Art"), l("Hersteller"), l("Typ / Artikelnummer"), l("Maße"),
		l("Zustand"), l("Ort"), l("Eingebaut seit"), l("Schärfungen"), l("Seriennummer"), l("Abteilung")}
	rows := make([][]string, 0, len(list))
	for _, t := range list {
		rows = append(rows, []string{t.Number, t.Engraved, t.Name, t.Kind, t.Manufacturer, t.Model, t.Dims, l(t.StateLabel()), t.Where(),
			t.SinceText(), strconv.Itoa(t.Sharpenings()), t.Serial, t.Department})
	}
	writeListCSV(w, "werkzeuge_"+listToday().Format("2006-01-02")+".csv", head, rows)
}

// ── Baum und Menüband ──

const toolingNoPlace = "ohne" // Knoten „Nicht eingebaut“

func toolingNodeOf(d toolingListData) string {
	switch {
	case d.By == "ort":
		return d.Infra
	case d.Kind != "" && d.Maker != "":
		return d.Kind + ":" + d.Maker
	}
	return d.Kind
}

type toolingFrameIn struct {
	all             []toolingItem
	places          toolingPlaces
	by, state, node string
	sel             string // gewähltes Werkzeug
	q               url.Values
	export          string
}

func toolingLeaf(t toolingItem, lang string) treeLeaf {
	l := treeLeaf{ID: t.ID, Title: t.Name, URL: t.URL(), Note: t.Number}
	if t.Engraved != "" {
		l.Note += " · " + t.Engraved
	}
	if t.Status != tooling.Stock && t.Status != tooling.InUse {
		label, _, tone := t.state()
		l.StatusLabel, l.StatusTone = tr(lang, label), tone
	}
	return l
}

// buildToolingTree: nach Art und Hersteller oder nach Einsatzort.
func buildToolingTree(in toolingFrameIn, lang string) treeView {
	var groups []areaGroup
	at := map[string]int{}
	add := func(g areaGroup) int {
		if i, ok := at[g.ID]; ok {
			return i
		}
		at[g.ID] = len(groups)
		groups = append(groups, g)
		return at[g.ID]
	}
	if in.by == "ort" {
		used := map[string]bool{}
		parent := map[string]string{}
		for _, n := range in.places.infra {
			parent[n.ID] = n.ParentID
		}
		for _, t := range in.all {
			for id, n := t.InfraID, 0; id != "" && in.places.sees(id) && n < 64; id, n = parent[id], n+1 {
				used[id] = true
			}
		}
		if in.node != "" && in.node != toolingNoPlace {
			used[in.node] = true
		}
		for _, n := range in.places.infra {
			if used[n.ID] {
				p := n.ParentID
				if !used[p] {
					p = ""
				}
				add(areaGroup{ID: n.ID, ParentID: p, Name: n.Name, Icon: n.TypeIcon, URL: toolingURL + "?nach=ort&anlage=" + n.ID})
			}
		}
		rest := areaGroup{ID: toolingNoPlace, Name: tr(lang, "Nicht eingebaut"), Icon: "ti-building-warehouse", URL: toolingURL + "?nach=ort&anlage=" + toolingNoPlace}
		for _, t := range in.all {
			if t.ID != in.sel && !toolingMatch(t, in.state, "") {
				continue
			}
			g, ok := at[t.InfraID]
			if !ok || t.InfraID == "" {
				g = add(rest)
			}
			groups[g].Leaves = append(groups[g].Leaves, toolingLeaf(t, lang))
		}
	} else {
		for _, t := range in.all {
			if t.ID != in.sel && !toolingMatch(t, in.state, "") {
				continue
			}
			add(areaGroup{ID: t.KindID, Name: t.Kind, Icon: "ti-blade", URL: toolingURL + "?art=" + t.KindID})
			maker := t.Manufacturer
			if maker == "" {
				maker = tr(lang, "Hersteller unbekannt")
			}
			key := toolingMakerKey(t)
			g := add(areaGroup{ID: t.KindID + ":" + key, ParentID: t.KindID, Name: maker, Icon: "ti-building-factory-2",
				URL: toolingURL + "?art=" + t.KindID + "&hersteller=" + url.QueryEscape(key)})
			groups[g].Leaves = append(groups[g].Leaves, toolingLeaf(t, lang))
		}
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelNode: in.node, SelLeaf: in.sel})
}

func toolingTreeView(in toolingFrameIn, lang, view string) *treeView {
	v := buildToolingTree(in, lang)
	areaTreeHead(&v, "tooling", toolingURL, tr(lang, "Werkzeuge"), tr(lang, "Alle Werkzeuge"), "ti-blade", toolingURL+"?liste=1", view)
	v.BackURL = toolingURL
	return &v
}

// toolingBand: die Tasten des Bereichs, auf jeder Seite gleich.
func (h *Handler) toolingBand(r *http.Request, b *BaseData) (group ribbonGroup, start []ribbonItem) {
	l := func(s string) string { return tr(b.Lang, s) }
	label := h.workPermLabels(r)
	gate := func(perm string, it ribbonItem) ribbonItem {
		return areaGate(b.Lang, it, areaAct(b.Lang, h.toolingMay(r, perm), label(perm)))
	}
	change := gate(permToolingChange, ribbonItem{Key: "tl-change", Label: l("Werkzeugwechsel"), Icon: "ti-replace", Href: toolingChangeURL, Primary: true})
	return ribbonGroup{Label: l("Werkzeuge"), Items: []ribbonItem{change,
		gate(permToolingEdit, ribbonItem{Key: "tl-new", Label: l("Neues Werkzeug"), Icon: "ti-plus", Href: toolingURL + "/neu"}),
		gate(permToolingEdit, ribbonItem{Key: "tl-row", Label: l("Mehrere anlegen"), Icon: "ti-stack-push", Href: toolingURL + "/reihe"}),
		gate(permToolingSharpen, ribbonItem{Key: "tl-sharp", Label: l("Geschärft zurück"), Icon: "ti-diamond", Href: toolingSharpenURL + "?aktion=zurueck"}),
		gate(permToolingSharpen, ribbonItem{Key: "tl-order-new", Label: l("Schärfauftrag"), Icon: "ti-clipboard-plus", Href: toolingSharpenURL + "?aktion=auftrag"}),
		gate(permToolingSharpen, ribbonItem{Key: "tl-send-new", Label: l("Versenden"), Icon: "ti-truck-delivery", Href: toolingSharpenURL + "?aktion=versand"}),
		gate(permToolingSharpen, ribbonItem{Key: "tl-return", Label: l("Rückkehr buchen"), Icon: "ti-truck-return", Href: toolingSharpenURL + "?tab=extern"}),
	}}, []ribbonItem{change}
}

func (h *Handler) attachToolingFrame(r *http.Request, b *BaseData, in toolingFrameIn) {
	if b == nil || !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	band, start := h.toolingBand(r, b)
	views := []ribbonItem{
		{Key: "tl-by-kind", Label: l("Nach Art"), Icon: "ti-category", Href: listURL(toolingURL, in.q, map[string]string{"nach": "", "anlage": ""}), Primary: in.by == ""},
		{Key: "tl-by-place", Label: l("Nach Einsatzort"), Icon: "ti-hierarchy-2", Href: listURL(toolingURL, in.q, map[string]string{"nach": "ort", "art": "", "hersteller": ""}), Primary: in.by == "ort"},
	}
	list := listBandGroup(b, in.export)
	list.Items = append(list.Items, ribbonItem{Key: "tl-labels", Label: l("Etiketten"), Icon: "ti-qrcode", Blank: true, Tip: l("Etiketten für die gefilterte Liste"),
		Href: listURL(toolingLabelsURL, in.q, map[string]string{"liste": "1", "msg": "", "fehler": "", "export": ""})})
	f := &areaFrame{Key: "tooling", Acts: pageActs{Start: start, Band: []ribbonGroup{band, {Label: l("Ansichten"), Items: views}, list}}}
	if areaTreeWanted(r, b) {
		view := "tree"
		for _, k := range []string{"art", "liste", "zustand", "anlage", "q"} {
			if in.q.Has(k) {
				view = "list"
			}
		}
		f.Tree = toolingTreeView(in, b.Lang, view)
	}
	attachAreaFrame(b, f)
}

// attachToolingOverviewFrame: Startseite des Bereichs – Werkzeugbaum links, Band der Übersicht.
func (h *Handler) attachToolingOverviewFrame(r *http.Request, b *BaseData) {
	if !h.hasPerm(r, permToolingView) || !areaTreeWanted(r, b) {
		return
	}
	all, places, err := h.toolingSome(r)
	if err != nil { // ohne Baum; die Kacheln melden den Fehler selbst
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeugbaum laden")
		return
	}
	attachAreaFrame(b, &areaFrame{Key: "tooling", Acts: overviewPageActs(b), Tree: toolingTreeView(toolingFrameIn{all: all, places: places}, b.Lang, "detail")})
}

// ── gemeinsame Helfer ──

// toolingTx führt fn in einer Transaktion aus; once ≠ nil trägt vorher die Einmal-Kennung ein.
func (h *Handler) toolingTx(ctx context.Context, once func(context.Context, pgx.Tx) error, fn func(pgx.Tx) error) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach dem Commit ohne Wirkung
	if once != nil {
		if err := once(ctx, tx); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// toolingErr: Fehlertext für Anwender in ihrer Sprache; Unerwartetes ins Protokoll.
func toolingErr(lang string, err error) string {
	if errors.Is(err, errBookDone) {
		return tr(lang, errBookDone.Error())
	}
	var e *trError
	if errors.As(err, &e) {
		return trErr(lang, err)
	}
	return tr(lang, plainErr(err))
}

// toolingNow: jetzt als Vorgabe für datetime-local.
func toolingNow() string { return time.Now().In(workLocation).Format(toolingInput) }

// toolingWhen: Zeitpunkt aus dem Formular; leer oder unverändert vorbelegt = jetzt.
func toolingWhen(v, preset string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == preset {
		return time.Now(), nil
	}
	for _, f := range []string{toolingInput, "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(f, v, workLocation); err == nil {
			return t, nil
		}
	}
	return time.Time{}, inField("at", errors.New("Der Zeitpunkt ist ungültig."))
}

var toolingThousands = regexp.MustCompile(`^[1-9][0-9]{0,2}(\.[0-9]{3})+$`)

// toolingPosNum: leer = nil; sonst eine Zahl ≥ 0.
func toolingPosNum(v, label string) (*float64, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	// „0.500“ ist eindeutig 0,5; „1.500“ kann 1500 oder 1,5 heißen: nachfragen statt still tausendfach falsch buchen; mit Komma ist der Punkt eindeutig
	switch v = strings.TrimSpace(v); {
	case toolingThousands.MatchString(v):
		return nil, fmt.Errorf("„%s“: Bitte ohne Tausenderpunkt schreiben, also %s.", label, strings.ReplaceAll(v, ".", ""))
	case strings.Contains(v, ",") && toolingThousands.MatchString(v[:strings.Index(v, ",")]):
		v = strings.ReplaceAll(v, ".", "")
	}
	n, err := parseDecimal(v)
	if err != nil || n < 0 || n > 1e8 || n != n {
		return nil, fmt.Errorf("„%s“ ist keine gültige Zahl.", label)
	}
	return &n, nil
}

// toolingStockQty: Menge wie toolingPosNum; das Lager führt höchstens drei Nachkommastellen.
func toolingStockQty(v, label string) (*float64, error) {
	n, err := toolingPosNum(v, label)
	if err == nil && n != nil && math.Abs(*n*1000-math.Round(*n*1000)) > 1e-4 {
		return nil, fmt.Errorf("„%s“: Bitte höchstens drei Nachkommastellen angeben.", label)
	}
	return n, err
}

// toolingEuro: Betrag wie toolingPosNum, aber centgenau: „0,004“ würde als 0,00 gespeichert und hieße „kostenlos“.
func toolingEuro(v, label string) (*float64, error) {
	n, err := toolingPosNum(v, label)
	if err != nil || n == nil {
		return nil, err
	}
	if strings.Trim(strings.TrimSpace(v), "0123456789.,") != "" { // „1e5“, „0x10“
		return nil, fmt.Errorf("„%s“ ist keine gültige Zahl.", label)
	}
	// Stellen zählen statt rechnen: Eine Rundung ließe 0,0000001 als 0 durch
	if i := strings.LastIndexAny(v, ",."); i >= 0 && len(strings.TrimRight(strings.TrimSpace(v[i+1:]), "0")) > 2 {
		return nil, fmt.Errorf("„%s“: Bitte höchstens zwei Stellen nach dem Komma.", label)
	}
	c := float64(toolingCents(*n)) / 100
	return &c, nil
}

func toolingCount(v, label string) (*int, error) {
	if v = strings.TrimSpace(v); v == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 10000 {
		return nil, fmt.Errorf("„%s“ ist keine gültige Zahl.", label)
	}
	return &n, nil
}

func toolingReasonOptions(h *Handler, ctx context.Context, use string) []partnerOption {
	return h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_reasons WHERE active AND use = $1 ORDER BY sort, lower(name)`, use)
}

// toolingStorageHas: steht der Lagerort in der Auswahl der Person?
func toolingStorageHas(list []partnerOption, id string) bool {
	return slices.ContainsFunc(list, func(o partnerOption) bool { return o.Value == id })
}

// toolingOnce: Einmal-Kennung einer Seite des Werkzeugarchivs; nil ohne brauchbare Kennung.
func toolingOnce(kind, path, uid, once string) func(context.Context, pgx.Tx) error {
	if once == "" || len(once) > bookOnceMaxLen {
		return nil
	}
	return pageOnceClaimTx(kind, path, uid, once)
}

// toolingAtInfra: Recht an einer Anlage, zusammen mit dem Leserecht. In einer gesperrten Anlage im Bau bleibt nur das Ansehen.
func (h *Handler) toolingAtInfra(r *http.Request, perm, infra string) bool {
	if !bareUUIDRe.MatchString(infra) || !h.hasPermRec(r, perm, "infrastructure", infra) {
		return false
	}
	return perm == permToolingView || (h.hasPermRec(r, permToolingView, "infrastructure", infra) && !h.constructionSight(r).Locked(infra))
}

// toolingRenderStatus zeigt eine Seite mit eigenem Status und ohne Zwischenspeicher.
func (h *Handler) toolingRenderStatus(w http.ResponseWriter, status int, tpl string, data any) {
	w.Header().Set("Cache-Control", "no-store")
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, tpl, data)
}

// toolingRoutes: feste Wege vor /werkzeuge/{id}. Rechte je Weg in perm_gate.go und im Handler.
func (h *Handler) toolingRoutes(r chi.Router) {
	r.Get("/werkzeuge", h.ToolingWeb)
	r.Post("/werkzeuge", h.ToolingCreateWeb)
	r.Get("/werkzeuge/neu", h.ToolingNewPage)
	r.Get("/werkzeuge/reihe", h.ToolingRowPage)
	r.Post("/werkzeuge/reihe", h.ToolingRowWeb)
	r.Get("/werkzeuge/wechsel", h.ToolingChangePage)
	r.Post("/werkzeuge/wechsel", h.ToolingChangeWeb)
	r.Get("/werkzeuge/wechsel/vorschlag", h.ToolingSuggestWeb)
	r.Get("/werkzeuge/etiketten", h.ToolingLabelsPage)
	r.Post("/werkzeuge/etiketten/print", h.ToolingLabelsPrintWeb)
	r.Get("/werkzeuge/stellen", h.ToolingPlacesWeb)
	r.Post("/werkzeuge/stellen", h.ToolingPlaceCreateWeb)
	r.Get("/werkzeuge/stellen/{id}", h.ToolingPlaceWeb)
	r.Post("/werkzeuge/stellen/{id}", h.ToolingPlaceSaveWeb)
	r.Get("/werkzeuge/auswertung", h.ToolingStatsPage)
	h.printRoute(r, "/werkzeuge/auswertung/druck", h.ToolingStatsPrint)
	r.Get("/werkzeuge/schaerfen", h.ToolingSharpenPage)
	r.Post("/werkzeuge/schaerfen", h.ToolingSharpenWeb)
	r.Get("/werkzeuge/auftraege/{id}", h.ToolingOrderPage)
	h.printRoute(r, "/werkzeuge/auftraege/{id}/lieferschein", h.ToolingDeliveryNote)
	r.Post("/werkzeuge/auftraege/{id}/ergebnis", h.ToolingResultWeb)
	r.Post("/werkzeuge/auftraege/{id}/edit", h.ToolingOrderEditWeb)
	r.Post("/werkzeuge/auftraege/{id}/kosten", h.ToolingOrderCostWeb)
	r.Get("/werkzeuge/kleinteile", h.ToolingPartsPage)
	r.Post("/werkzeuge/kleinteile", h.ToolingPartAddWeb)
	r.Get("/werkzeuge/kleinteile/suche", h.ToolingPartSearchWeb)
	r.Get("/werkzeuge/kleinteile/{id}", h.ToolingPartPage)
	r.Post("/werkzeuge/kleinteile/{id}/art", h.ToolingPartKindWeb)
	r.Post("/werkzeuge/kleinteile/{id}/bereit", h.ToolingPartReadyWeb)
	r.Post("/werkzeuge/kleinteile/{id}/{schritt}", h.ToolingPartStepWeb)
	r.Post("/werkzeuge/lagerorte", h.ToolingRoleWeb)
	r.Post("/werkzeuge/lagerorte/{id}", h.ToolingRoleWeb)
	r.Post("/werkzeuge/lagerorte/{id}/delete", h.ToolingRoleDropWeb)
	r.Get("/werkzeuge/einstellungen", h.ToolingSettingsPage)
	r.Post("/werkzeuge/arten", h.ToolingKindWeb)
	r.Post("/werkzeuge/arten/{id}", h.ToolingKindWeb)
	r.Post("/werkzeuge/gruende", h.ToolingReasonWeb)
	r.Post("/werkzeuge/gruende/{id}", h.ToolingReasonWeb)
	r.Post("/werkzeuge/einheiten", h.ToolingUnitWeb)
	r.Post("/werkzeuge/einheiten/{id}", h.ToolingUnitWeb)
	r.Post("/werkzeuge/einsaetze/{id}/werte", h.ToolingValuesWeb)
	r.Get("/werkzeuge/{id}", h.ToolingPage)
	r.Post("/werkzeuge/{id}/edit", h.ToolingEditWeb)
	r.Post("/werkzeuge/{id}/delete", h.ToolingDeleteWeb)
	r.Post("/werkzeuge/{id}/kosten", h.ToolingCostWeb)
	r.Post("/werkzeuge/{id}/{schritt}", h.ToolingStepWeb)
	r.Get("/infrastructure/{id}/werkzeuge", h.InfraToolingWeb)
}
