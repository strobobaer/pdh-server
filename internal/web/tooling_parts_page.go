package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/inventory"
)

// Werkzeugarchiv: Seiten „Kleinteile“ (/werkzeuge/kleinteile) und „Kleinteil“ (/werkzeuge/kleinteile/{id}). Die vier Zahlen sind
// Lagerbestände, keine eigene Zählung. Rechte: tooling_parts.go.

// toolingPartRow: ein Teil mit seinem Bestand je Zustand.
type toolingPartRow struct {
	ID, Number, Name, Unit, KindID, Kind string
	Sharpenable, Active                  bool
	Sharp, InUse, Blunt, Away            float64
	ReadyWarn                            bool     // Warnung „zu wenig einsatzbereit“ der Art (tooling_ready.go)
	ReadyKind, ReadyOwn                  *float64 // Mindestzahl der Art und des Teils
}

func (p toolingPartRow) URL() string           { return toolingPartsURL + "/" + p.ID }
func (p toolingPartRow) Q(v float64) string    { return toolingNum(&v) }
func (p toolingPartRow) QtyU(v float64) string { return toolingQty(v, p.Unit) }

const toolingPartSelect = `SELECT s.id::text, s.part_number, s.name, s.unit, k.id::text, k.name, k.sharpenable, s.active,
		COALESCE(q.sharp, 0)::float8, COALESCE(q.in_use, 0)::float8, COALESCE(q.blunt, 0)::float8, COALESCE(q.away, 0)::float8, k.ready_warn, k.ready_min::float8, t.ready_min::float8
	FROM tooling_parts t JOIN spare_parts s ON s.id = t.part_id JOIN tooling_kinds k ON k.id = t.kind_id
	LEFT JOIN (SELECT b.part_id, SUM(b.qty) FILTER (WHERE r.role IS NULL) AS sharp, SUM(b.qty) FILTER (WHERE r.role = 'in_use') AS in_use,
			SUM(b.qty) FILTER (WHERE r.role = 'blunt') AS blunt, SUM(b.qty) FILTER (WHERE r.role = 'away') AS away
		FROM spare_part_stock b JOIN tooling_parts tp ON tp.part_id = b.part_id LEFT JOIN tooling_node_roles r ON r.storage_node_id = b.storage_node_id
		GROUP BY b.part_id) q ON q.part_id = s.id`

// toolingPartRows: Kleinteile unter seen; cond verwendet Platzhalter ab $2.
func (h *Handler) toolingPartRows(ctx context.Context, seen map[string]bool, cond string, args ...any) ([]toolingPartRow, error) {
	if len(seen) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	if cond != "" {
		cond = " AND (" + cond + ")"
	}
	return toolingPartRowsIn(ctx, h.db, ids, cond, args...)
}

func toolingPartRowsIn(ctx context.Context, q tooling.Querier, ids []string, cond string, args ...any) ([]toolingPartRow, error) {
	rows, err := q.Query(ctx, toolingPartSelect+` WHERE s.id = ANY($1::uuid[])`+cond+` ORDER BY k.sort, lower(k.name), lower(s.name), s.part_number`, append([]any{ids}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p toolingPartRow, err error) {
		return p, row.Scan(&p.ID, &p.Number, &p.Name, &p.Unit, &p.KindID, &p.Kind, &p.Sharpenable, &p.Active, &p.Sharp, &p.InUse, &p.Blunt, &p.Away, &p.ReadyWarn, &p.ReadyKind, &p.ReadyOwn)
	})
}

// toolingPartCan: Recht am Teil, zusammen mit dem Lese- und einem Lagerrecht.
func (h *Handler) toolingPartCan(r *http.Request, perm, id string) bool {
	return h.toolingMay(r, perm) && h.hasPermRec(r, perm, "part", id) && h.canSeePart(r, id)
}

type toolingPartsData struct {
	BaseData
	Rows              []toolingPartRow
	Kinds, AddKinds   []partnerOption // AddKinds: Arten, die als Menge geführt werden
	Q, Kind, State    string
	CanEdit, ShowNew  bool
	F                 url.Values
	PickLabel         string
	Tools             listTools
	NoRoles           bool // noch kein Lagerort „im Einsatz“
	Msg, Err          string
	SumSharp, SumMore string
}

// ToolingPartsPage: GET /werkzeuge/kleinteile.
func (h *Handler) ToolingPartsPage(w http.ResponseWriter, r *http.Request) {
	h.toolingPartsRender(w, r, nil, nil, http.StatusOK)
}

func (h *Handler) toolingPartsRender(w http.ResponseWriter, r *http.Request, form url.Values, bad error, status int) {
	lang, ctx, q := h.requestLang(r), r.Context(), r.URL.Query()
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := toolingPartsData{BaseData: h.baseData(r, "tooling-parts", "Kleinteile", tr(lang, "Werkzeuge")), Q: strings.TrimSpace(q.Get("q")), Kind: q.Get("art"), State: q.Get("zustand"),
		CanEdit: h.toolingMay(r, permToolingEdit), ShowNew: q.Get("neu") == "1" || form != nil, F: form, Msg: q.Get("msg"), Err: q.Get("fehler")}
	if bad != nil {
		d.Err, d.ErrField = toolingErr(lang, bad), errField(bad)
	}
	seen, err := h.toolingPartsSeen(r)
	var all []toolingPartRow
	if err == nil {
		all, err = h.toolingPartRows(ctx, seen, "")
	}
	if err == nil {
		err = h.db.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM tooling_stock_roles WHERE role = 'in_use')`).Scan(&d.NoRoles)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("kleinteile laden")
		d.Err = tr(lang, "Die Kleinteile konnten gerade nicht geladen werden.")
		if q.Get("export") == "csv" {
			http.Error(w, d.Err, http.StatusInternalServerError)
			return
		}
	}
	for _, p := range all {
		has := map[string]float64{"scharf": p.Sharp, "einsatz": p.InUse, "stumpf": p.Blunt, "ausser": p.Away}
		v, filter := has[d.State]
		if (d.Kind != "" && p.KindID != d.Kind) || (filter && v == 0) || (d.State == "knapp" && !p.ReadyShort()) || (d.Q != "" && !strings.Contains(strings.ToLower(p.Number+" "+p.Name), strings.ToLower(d.Q))) {
			continue
		}
		d.Rows = append(d.Rows, p)
	}
	if q.Get("export") == "csv" {
		toolingPartsCSV(w, d.Rows, lang)
		return
	}
	d.Kinds = h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds k WHERE EXISTS (SELECT 1 FROM tooling_parts t WHERE t.kind_id = k.id) ORDER BY sort, lower(name)`)
	if d.CanEdit {
		d.AddKinds = h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds WHERE active AND tracking <> 'single' ORDER BY sort, lower(name)`)
		if d.F == nil {
			d.F = url.Values{"kind_id": {d.Kind}, "part_id": {q.Get("teil")}}
		}
		if id := d.F.Get("part_id"); h.canSeePart(r, id) {
			_ = h.db.QueryRow(ctx, `SELECT part_number || ' · ' || name FROM spare_parts WHERE id = $1::uuid`, id).Scan(&d.PickLabel) // nur die Anzeige der Auswahl
		} else {
			d.F.Set("part_id", "")
		}
	}
	export := listURL(toolingPartsURL, q, map[string]string{"export": "csv", "msg": "", "neu": "", "fehler": ""})
	d.Tools = listToolsFor(&d.BaseData, toolingPartsURL, q, false, false, export, "")
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplListe, areaStd{New: areaNew(&d.BaseData, d.CanEdit, "Kleinteil aufnehmen", "", toolingPartsURL+"?neu=1#neu",
		stdNoRight(&d.BaseData, permToolingEdit))}, band, listBandGroup(&d.BaseData, export))
	h.toolingRenderStatus(w, status, "tooling_parts_list", d)
}

func toolingPartsCSV(w http.ResponseWriter, list []toolingPartRow, lang string) {
	l := func(s string) string { return tr(lang, s) }
	rows := make([][]string, 0, len(list))
	for _, p := range list {
		rows = append(rows, []string{p.Number, p.Name, p.Kind, p.Q(p.Sharp), p.Q(p.InUse), p.Q(p.Blunt), p.Q(p.Away), p.Unit, p.ReadyMinQ()})
	}
	writeListCSV(w, "kleinteile_"+listToday().Format("2006-01-02")+".csv",
		[]string{l("Teilenummer"), l("Bezeichnung"), l("Art"), l("scharf"), l("im Einsatz"), l("stumpf"), l("außer Haus"), l("Einheit"), l("Mindestens einsatzbereit")}, rows)
}

// ToolingPartSearchWeb: GET /werkzeuge/kleinteile/suche?q= – Ersatzteile zum Aufnehmen und zum Übernehmen aus dem Lager.
func (h *Handler) ToolingPartSearchWeb(w http.ResponseWriter, r *http.Request) {
	if !h.toolingMay(r, permToolingEdit) {
		completionJSON(w, http.StatusForbidden, map[string]any{"error": tr(h.requestLang(r), "Keine Berechtigung.")})
		return
	}
	h.partsSearchJSON(w, r)
}

// toolingPartKind: Teil einer Werkzeugart zuordnen (kind leer = herausnehmen).
func (h *Handler) toolingPartKind(r *http.Request, part, kind string) error {
	return h.toolingPartEdit(r, part, kind, func(tx pgx.Tx) error { return tooling.SetPartKind(r.Context(), tx, part, kind, getUser(r).ID) })
}

// toolingPartEdit prüft Teil und Recht und führt do in einer Buchung aus.
func (h *Handler) toolingPartEdit(r *http.Request, part, kind string, do func(pgx.Tx) error) error {
	if !bareUUIDRe.MatchString(part) {
		return inField("part_id", errors.New("Bitte ein Ersatzteil wählen."))
	}
	if kind != "" && !bareUUIDRe.MatchString(kind) {
		return inField("kind_id", errors.New("Bitte eine Art wählen."))
	}
	allowed := func() error {
		if !h.toolingPartCan(r, permToolingEdit, part) {
			return inField("part_id", errors.New("Dieses Ersatzteil darfst du nicht im Werkzeugarchiv führen."))
		}
		return nil
	}
	return h.toolingBook(r.Context(), nil, toolingBasis{parts: []string{part}}, allowed, do)
}

// ToolingPartAddWeb: POST /werkzeuge/kleinteile.
func (h *Handler) ToolingPartAddWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	part, kind := strings.TrimSpace(r.PostForm.Get("part_id")), strings.TrimSpace(r.PostForm.Get("kind_id"))
	err := inField("kind_id", errors.New("Bitte eine Art wählen."))
	if kind != "" {
		err = h.toolingPartKind(r, part, kind)
	}
	if err != nil {
		h.toolingPartsRender(w, r, r.PostForm, err, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, toolingPartsURL+"/"+part+"?msg="+url.QueryEscape(tr(lang, "Das Teil gehört jetzt zum Werkzeugarchiv.")), http.StatusSeeOther)
}

// ToolingPartKindWeb: POST /werkzeuge/kleinteile/{id}/art – Art ändern oder das Teil wieder herausnehmen.
func (h *Handler) ToolingPartKindWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	if !bareUUIDRe.MatchString(id) || !h.toolingPartCan(r, permToolingEdit, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	kind := strings.TrimSpace(r.FormValue("kind_id"))
	if err := h.toolingPartKind(r, id, kind); err != nil {
		http.Redirect(w, r, toolingPartsURL+"/"+id+"?"+toolingFail(lang, err, "").Encode(), http.StatusSeeOther)
		return
	}
	if kind == "" {
		http.Redirect(w, r, toolingPartsURL+"?msg="+url.QueryEscape(tr(lang, "Das Teil gehört nicht mehr zum Werkzeugarchiv. Im Lager ist es unverändert.")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, toolingPartsURL+"/"+id+"?msg="+url.QueryEscape(tr(lang, "Gespeichert.")), http.StatusSeeOther)
}

// toolingFail: Adresse mit Fehlermeldung, beanstandetem Feld und offenem Formular.
func toolingFail(lang string, err error, action string) url.Values {
	q := url.Values{"fehler": {toolingErr(lang, err)}}
	if action != "" {
		q.Set("aktion", action)
	}
	if f := errField(err); f != "" {
		q.Set("feld", f)
	}
	return q
}

// ── Seite eines Teils ──

// toolingPartPlace: Bestand an einem Lagerort.
type toolingPartPlace struct {
	Node, Path, Role string
	Part, Name       string // nur am Lagerort
	Qty              float64
	Text             string // Menge mit Einheit
}

var toolingRoleLabels = map[string]string{tooling.RoleSharp: "scharf", tooling.RoleInUse: "im Einsatz", tooling.RoleBlunt: "stumpf", tooling.RoleAway: "außer Haus"}

func (p toolingPartPlace) URL() string       { return toolingPartsURL + "/" + p.Part }
func (p toolingPartPlace) RoleLabel() string { return toolingRoleLabels[p.Role] }
func (p toolingPartPlace) RoleClass() string {
	return map[string]string{tooling.RoleSharp: "b-green", tooling.RoleInUse: "b-blue"}[p.Role] + map[bool]string{true: "b-amber"}[p.Role == tooling.RoleBlunt || p.Role == tooling.RoleAway]
}

// toolingPartEvent: ein Schritt im Verlauf.
type toolingPartEvent struct {
	ID, Action, Label, At, By, Recorded, Qty, Split, From, To string
	Infra, Reason, Partner, Cost, Note                        string
	Undone, UndoneBy, UndoNote                                string
	Hidden, CanUndo                                           bool
	Head, HeadURL                                             string // Kopf, zu dessen Messertausch der Schritt gehört
	infraID                                                   string
	gone                                                      bool
	cost                                                      *float64
}

type toolingPartDetail struct {
	BaseData
	P                       toolingPartRow
	Tab, Action             string
	Can                     toolingRights
	Places, From            []toolingPartPlace
	Uses                    []toolingUseRow
	Events                  []toolingPartEvent
	Undo                    *toolingPartEvent
	Note                    *toolingUseRow
	NoteUnits               []toolingUnitView
	NoteStamp               string
	Planned, Unplanned      int
	Mounted                 string // eingebaute Stückzahl (Einsatzstellen und Köpfe), wenn sie vom Bestand „im Einsatz“ abweicht
	Kinds                   []partnerOption
	Storages, RetireReasons []partnerOption
	CanAddReason, SeeCost   bool
	Costs                   string
	LastInfra, LastInfraID  string
	Items                   []toolingItem // Einzelwerkzeuge, die aus diesem Teil entstanden
	CanTake                 bool
	Now, Once               string
	Msg, Err                string
}

// toolingPartSteps: Schritte der Seite, ihr Recht und die Zustände, von denen sie ausgehen.
var toolingPartSteps = map[string]struct {
	action, perm string
	from         []string
}{
	"versenden":  {tooling.PartSend, permToolingSharpen, []string{tooling.RoleBlunt}},
	"geschaerft": {tooling.PartSharpened, permToolingSharpen, []string{tooling.RoleAway, tooling.RoleBlunt}},
	"stumpf":     {tooling.PartBlunt, permToolingSharpen, []string{tooling.RoleAway}},
	"ausmustern": {tooling.PartRetire, permToolingRetire, []string{tooling.RoleBlunt, tooling.RoleSharp, tooling.RoleAway}},
}

// ToolingPartPage: GET /werkzeuge/kleinteile/{id}.
func (h *Handler) ToolingPartPage(w http.ResponseWriter, r *http.Request) {
	id, lang, ctx, q := chi.URLParam(r, "id"), h.requestLang(r), r.Context(), r.URL.Query()
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	if !h.hasPerm(r, permToolingView) || !h.canSeePart(r, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	list, err := h.toolingPartRows(ctx, map[string]bool{id: true}, "")
	if err == nil && len(list) == 0 {
		http.Error(w, tr(lang, "Dieses Teil gehört nicht zum Werkzeugarchiv."), http.StatusNotFound)
		return
	}
	d := toolingPartDetail{Tab: q.Get("tab"), Action: q.Get("aktion"), Msg: q.Get("msg"), Err: q.Get("fehler"), Now: toolingNow(), Once: newBookOnce()}
	if err == nil {
		d.P = list[0]
		d.BaseData = h.baseData(r, "tooling-parts", d.P.Number+" · "+d.P.Name, tr(lang, "Kleinteile"))
		if d.Err != "" && toolingFieldRe.MatchString(q.Get("feld")) {
			d.ErrField = q.Get("feld")
		}
		err = h.toolingPartLoad(r, &d)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("kleinteil laden")
		http.Error(w, tr(lang, "Die Kleinteile konnten gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	h.attachToolingPart(r, &d)
	h.toolingRenderStatus(w, http.StatusOK, "tooling_part", d)
}

func (h *Handler) toolingPartLoad(r *http.Request, d *toolingPartDetail) error {
	ctx, id, q := r.Context(), d.P.ID, r.URL.Query()
	d.Can = toolingRights{Edit: h.toolingPartCan(r, permToolingEdit, id), Change: h.toolingPartCan(r, permToolingChange, id), Sharpen: h.toolingPartCan(r, permToolingSharpen, id),
		Retire: h.toolingPartCan(r, permToolingRetire, id), Admin: h.toolingPartCan(r, permToolingAdmin, id)}
	d.SeeCost = d.Can.Sharpen || d.Can.Edit
	if d.Tab != "uses" && d.Tab != "history" {
		d.Tab = "overview"
	}
	sight, err := h.toolingSight(r)
	if err != nil {
		return err
	}
	places := h.toolingPlacesFor(r, sight)
	stock, err := h.stockScopeFor(r) // Lagerorte wie im Lager
	if err != nil {
		return err
	}
	_, places.storagePath, places.storageHidden = h.stockVisiblePaths(ctx, stock)
	if d.Places, err = h.toolingPartPlaces(r, places, d.P); err != nil {
		return err
	}
	if d.Uses, err = h.toolingUses(ctx, places, `u.part_id = $1::uuid`, 500, id); err != nil {
		return err
	}
	open := 0.0
	if err := h.db.QueryRow(ctx, `SELECT COALESCE((SELECT SUM(qty) FROM tooling_parts_in_use WHERE part_id = $1::uuid), 0)::float8, COUNT(*) FILTER (WHERE ended_at IS NOT NULL AND NOT unplanned),
		COUNT(*) FILTER (WHERE ended_at IS NOT NULL AND unplanned) FROM tooling_uses WHERE part_id = $1::uuid AND voided_at IS NULL AND parent_use_id IS NULL`, id).Scan(&open, &d.Planned, &d.Unplanned); err != nil {
		return err
	}
	if diff := open - d.P.InUse; diff > 0.0005 || diff < -0.0005 {
		d.Mounted = d.P.QtyU(open)
	}
	for i := range d.Uses {
		u := &d.Uses[i]
		if u.FaultID != "" && !h.canViewRec(r, "fault", u.FaultID) {
			u.FaultID, u.Fault = "", ""
		}
		if d.LastInfraID == "" && !u.Hidden && !places.gone[u.InfraID] {
			d.LastInfraID, d.LastInfra = u.InfraID, u.Infra
		}
		u.NoNote = u.Child && !h.toolingInsideMay(r, "", id)
		if d.Tab == "uses" && !u.Hidden && !u.NoNote && u.ID == q.Get("einsatz") && h.toolingAtInfra(r, permToolingChange, u.InfraID) {
			if d.NoteStamp, err = tooling.UseStamp(ctx, h.db, u.ID); err != nil {
				return err
			}
			if d.NoteUnits, err = h.toolingNoteUnits(ctx, d.Lang, u.ID, u.Open); err != nil {
				return err
			}
			d.Note = u
		}
	}
	if err := h.toolingPartEvents(r, places, d); err != nil {
		return err
	}
	if d.Items, err = h.toolingItems(ctx, sight, `i.part_id = $2::uuid`, id); err != nil {
		return err
	}
	for i := range d.Items {
		places.fill(&d.Items[i])
	}
	d.Kinds = h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds WHERE (active AND tracking <> 'single') OR id::text = $1 ORDER BY sort, lower(name)`, d.P.KindID)
	d.RetireReasons, d.CanAddReason = toolingReasonOptions(h, ctx, "retire"), h.toolingKindEverywhere(r)
	d.CanTake = h.toolingMay(r, permToolingEdit)
	return h.toolingPartForm(r, places, d)
}

// toolingPartForm: Auswahl für den geöffneten Schritt; ohne Recht oder Bestand bleibt er zu.
func (h *Handler) toolingPartForm(r *http.Request, places toolingPlaces, d *toolingPartDetail) error {
	if d.Action == "zurueck" {
		for i, e := range d.Events {
			if e.ID == r.URL.Query().Get("schritt") && e.CanUndo {
				d.Undo, d.Tab = &d.Events[i], "history"
			}
		}
		if d.Undo == nil {
			d.Action = ""
		}
		return nil
	}
	s, known := toolingPartSteps[d.Action]
	if !known || !h.toolingPartCan(r, s.perm, d.P.ID) {
		d.Action = ""
		return nil
	}
	d.Tab = "overview"
	for _, role := range s.from {
		for _, p := range d.Places {
			if p.Role == role && p.Qty > 0 && h.bookAllowedAt(r, permStockBook, d.P.ID, p.Node) && h.bookAllowedAt(r, s.perm, d.P.ID, p.Node) {
				d.From = append(d.From, p)
			}
		}
	}
	if d.Action != "geschaerft" {
		return nil
	}
	var err error
	d.Storages, err = h.toolingSharpStorages(r.Context(), places.storages)
	return err
}

// toolingSharpStorages: nur Lagerorte für scharfe Teile.
func (h *Handler) toolingSharpStorages(ctx context.Context, all []partnerOption) ([]partnerOption, error) {
	roles, err := h.toolingNodeRoles(ctx)
	if err != nil {
		return nil, err
	}
	var out []partnerOption
	for _, o := range all {
		if roles[o.Value] == "" {
			out = append(out, o)
		}
	}
	return out, nil
}

// toolingHomeStorages: Lagerorte für ein Einzelwerkzeug in diesem Zustand (tooling.CheckHome); keep, der gespeicherte, bleibt in der Auswahl.
func (h *Handler) toolingHomeStorages(ctx context.Context, all []partnerOption, status, keep string) []partnerOption {
	roles, err := h.toolingNodeRoles(ctx)
	if err != nil { // die Buchung prüft es noch einmal
		componentLog("werkzeuge").Error().Err(err).Msg("aufgaben der lagerorte laden")
		return all
	}
	return slices.DeleteFunc(slices.Clone(all), func(o partnerOption) bool {
		role := roles[o.Value]
		return o.Value != keep && (role == tooling.RoleInUse || (status == tooling.Stock && role != tooling.RoleSharp))
	})
}

func (h *Handler) toolingNodeRoles(ctx context.Context) (map[string]string, error) {
	rows, err := h.db.Query(ctx, `SELECT storage_node_id::text, role FROM tooling_node_roles`)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var node, role string
	_, err = pgx.ForEachRow(rows, []any{&node, &role}, func() error { out[node] = role; return nil })
	return out, err
}

func (h *Handler) toolingPartPlaces(r *http.Request, places toolingPlaces, p toolingPartRow) ([]toolingPartPlace, error) {
	rows, err := h.db.Query(r.Context(), `SELECT b.storage_node_id::text, COALESCE(x.role, ''), b.qty::float8 FROM spare_part_stock b LEFT JOIN tooling_node_roles x ON x.storage_node_id = b.storage_node_id
		WHERE b.part_id = $1::uuid AND b.qty <> 0`, p.ID)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (x toolingPartPlace, err error) {
		return x, row.Scan(&x.Node, &x.Role, &x.Qty)
	})
	for i := range out {
		if out[i].Path = stockNodePath(places.lang, out[i].Node, places.storagePath, places.storageHidden); out[i].Path == "" {
			out[i].Path = tr(places.lang, "Lagerort nicht mehr vorhanden")
		}
		out[i].Text = p.QtyU(out[i].Qty)
	}
	order := map[string]int{tooling.RoleSharp: 0, tooling.RoleInUse: 1, tooling.RoleBlunt: 2, tooling.RoleAway: 3}
	slices.SortStableFunc(out, func(a, b toolingPartPlace) int {
		if n := order[a.Role] - order[b.Role]; n != 0 {
			return n
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out, err
}

const toolingPartEventLimit = 300

func (h *Handler) toolingPartEvents(r *http.Request, places toolingPlaces, d *toolingPartDetail) error {
	rows, err := h.db.Query(r.Context(), `SELECT e.id::text, e.action, e.happened_at, e.recorded_at, COALESCE(TRIM(b.first_name || ' ' || b.last_name), ''), e.qty::float8,
			e.qty_blunt::float8, e.qty_back::float8, e.qty_gone::float8, COALESCE(e.from_node_id::text, ''), COALESCE(e.to_node_id::text, ''),
			COALESCE(e.infrastructure_id::text, ''), COALESCE(p.name, ''), COALESCE(rs.name, ''), COALESCE(bp.name, ''), e.cost::float8, e.note, e.undone_at,
			COALESCE(TRIM(ub.first_name || ' ' || ub.last_name), ''), e.undo_note, e.reason_id IS NOT NULL,
			e.action NOT IN ('load', 'unload') AND (e.action <> 'mount' OR u.ended_at IS NULL), COALESCE(hd.id::text, ''), COALESCE(hd.number, ''), COALESCE(`+toolingVisibleSQL("hd", 3)+`, false)
		FROM tooling_part_events e LEFT JOIN users b ON b.id = e.recorded_by LEFT JOIN users ub ON ub.id = e.undone_by LEFT JOIN tooling_reasons rs ON rs.id = e.reason_id
		LEFT JOIN business_partners bp ON bp.id = e.partner_id LEFT JOIN tooling_uses u ON u.id = e.use_id LEFT JOIN tooling_places p ON p.id = u.place_id
		LEFT JOIN tooling_items hd ON hd.id = e.head_id
		WHERE e.part_id = $1::uuid ORDER BY e.seq DESC LIMIT $2`, d.P.ID, toolingPartEventLimit, places.sight.Arg())
	if err != nil {
		return err
	}
	var last []bool // Einbau erst zurücknehmen, wenn kein Ausbau darauf folgte
	d.Events, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (e toolingPartEvent, err error) {
		var at, rec time.Time
		var undone *time.Time
		var qty, blunt, back, gone float64
		var from, to, place, head, headNo string
		var open, headSeen bool
		if err = row.Scan(&e.ID, &e.Action, &at, &rec, &e.By, &qty, &blunt, &back, &gone, &from, &to, &e.infraID, &place, &e.Reason, &e.Partner, &e.cost, &e.Note, &undone,
			&e.UndoneBy, &e.UndoNote, &e.gone, &open, &head, &headNo, &headSeen); err != nil {
			return e, err
		}
		if head != "" && headSeen {
			e.Head, e.HeadURL = headNo, toolingURL+"/"+head
		}
		last = append(last, open)
		e.Label, e.At, e.Qty, e.Undone = toolingActionLabels[e.Action], toolingAt(&at), d.P.QtyU(qty), toolingAt(undone)
		if rec.Sub(at) > time.Hour {
			e.Recorded = toolingAt(&rec)
		}
		if e.Action == "unmount" || e.Action == "unload" {
			e.Split = toolingSplitText(places.lang, blunt, back, gone, e.gone)
		}
		e.From, e.To = stockNodePath(places.lang, from, places.storagePath, places.storageHidden), stockNodePath(places.lang, to, places.storagePath, places.storageHidden)
		if e.infraID != "" {
			e.Infra = joinSub(places.infraName(e.infraID), place)
			if !places.sees(e.infraID) { // wann, wer und warum bleibt bei der anderen Abteilung
				e.Infra, e.Hidden = places.infraName(e.infraID), true
				e.At, e.By, e.Recorded, e.Reason, e.Note, e.UndoneBy, e.UndoNote = "", "", "", "", "", "", ""
				if e.Undone != "" {
					e.Undone = "–"
				}
			}
		}
		return e, nil
	})
	if err != nil {
		return err
	}
	if d.SeeCost {
		var sum *float64
		if err := h.db.QueryRow(r.Context(), `SELECT SUM(e.cost)::float8 FROM tooling_part_events e WHERE e.part_id = $1::uuid AND e.undone_at IS NULL AND `+tooling.SharpCostPartSQL("e"), d.P.ID).Scan(&sum); err != nil {
			return err
		}
		if sum != nil {
			d.Costs = toolingMoney(*sum)
		}
	}
	change := h.toolingInfraCheck(r, permToolingChange)
	for i := range d.Events {
		e := &d.Events[i]
		if d.SeeCost && e.cost != nil {
			e.Cost = toolingMoney(*e.cost)
		}
		if e.Undone != "" || e.Hidden || !last[i] || !h.hasPerm(r, permStockBook) {
			continue
		}
		switch e.Action {
		case "mount", "unmount":
			e.CanUndo = change(e.infraID) && (!e.gone || d.Can.Admin)
		case tooling.PartRetire:
			e.CanUndo = d.Can.Admin
		default:
			e.CanUndo = d.Can.Sharpen
		}
	}
	return nil
}

func (h *Handler) attachToolingPart(r *http.Request, d *toolingPartDetail) {
	b := &d.BaseData
	if !b.NewFrame {
		return
	}
	l, label, u := func(s string) string { return tr(b.Lang, s) }, h.workPermLabels(r), d.P.URL()
	act := func(key, text, icon, href, perm string, may, state bool, why string) ribbonItem {
		a := areaAct(b.Lang, may, label(perm))
		if may && !state {
			a = workAct{Why: l(why)}
		}
		return areaGate(b.Lang, ribbonItem{Key: key, Label: l(text), Icon: icon, Href: href}, a)
	}
	form := func(s string) string { return u + "?aktion=" + s + "#aktion" }
	items := []ribbonItem{act("tl-swap", "Wechseln", "ti-replace", toolingChangeURL, permToolingChange, d.Can.Change, true, "")}
	if d.P.Sharpenable {
		items = append(items, act("tl-send", "Versenden", "ti-truck-delivery", form("versenden"), permToolingSharpen, d.Can.Sharpen, d.P.Blunt > 0, "Es liegen keine stumpfen Teile da."),
			act("tl-back", "Geschärft zurück", "ti-diamond", form("geschaerft"), permToolingSharpen, d.Can.Sharpen, d.P.Blunt+d.P.Away > 0, "Es sind keine Teile stumpf oder außer Haus."),
			act("tl-blunt", "Ungeschärft zurück", "ti-truck-return", form("stumpf"), permToolingSharpen, d.Can.Sharpen, d.P.Away > 0, "Es sind keine Teile außer Haus."))
	}
	items = append(items, act("tl-retire", "Ausmustern", "ti-archive", form("ausmustern"), permToolingRetire, d.Can.Retire, d.P.Sharp+d.P.Blunt+d.P.Away > 0, "Eingebaute Teile werden beim Werkzeugwechsel ausgemustert."),
		act("tl-take", "Als Einzelwerkzeug", "ti-blade", toolingURL+"/neu?teil="+d.P.ID, permToolingEdit, d.CanTake, d.P.Sharp >= 1, "Es liegt kein scharfes Stück im Lager."),
		ribbonItem{Key: "tl-part", Label: l("Zum Ersatzteil"), Icon: "ti-package", Href: "/inventory/" + d.P.ID})
	band, _ := h.toolingBand(r, b)
	f := &areaFrame{Key: "tooling"}
	f.Acts.Std = defaultStd(b, tplDetail)
	f.Acts.Std.Item[stdNew] = stdItem{Absent: true}
	f.Acts.Std.Item[stdSave] = stdItem{Absent: true}
	f.Acts.Std.Item[stdCancel] = stdItem{Absent: true}
	f.Acts.Band = []ribbonGroup{{Label: l("Kleinteil"), Items: items}, band}
	f.Acts.Start = items[:1]
	attachAreaFrame(b, f)
}

// ── Schritte ──

// ToolingPartStepWeb: POST /werkzeuge/kleinteile/{id}/{schritt} (toolingPartSteps und „zurueck“).
func (h *Handler) ToolingPartStepWeb(w http.ResponseWriter, r *http.Request) {
	id, step, lang := chi.URLParam(r, "id"), chi.URLParam(r, "schritt"), h.requestLang(r)
	s, known := toolingPartSteps[step]
	if (!known && step != "zurueck") || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if !h.hasPerm(r, permToolingView) || !h.canSeePart(r, id) || (known && !h.toolingPartCan(r, s.perm, id)) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	once := toolingOnce("tooling-part", toolingPartsURL+"/"+id, getUser(r).ID, r.PostForm.Get("once"))
	var err error
	msg := "Schritt zurückgenommen."
	if known {
		msg = "Gespeichert."
		err = h.toolingPartStep(r, once, id, s.action, s.perm)
	} else {
		err = h.toolingPartUndo(r, once, id)
	}
	q := url.Values{"msg": {tr(lang, msg)}}
	if step == "zurueck" {
		q.Set("tab", "history")
	}
	if err != nil && !errors.Is(err, errBookDone) {
		q = toolingFail(lang, err, step)
		if step == "zurueck" {
			q.Set("schritt", r.PostForm.Get("event"))
			q.Set("tab", "history")
		}
	}
	http.Redirect(w, r, toolingPartsURL+"/"+id+"?"+q.Encode(), http.StatusSeeOther)
}

func (h *Handler) toolingPartStep(r *http.Request, once func(context.Context, pgx.Tx) error, id, action, perm string) error {
	ctx, get := r.Context(), func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	in := tooling.PartStepInput{PartID: id, Action: action, FromNode: get("von"), Note: get("note"), By: getUser(r).ID}
	switch action {
	case tooling.PartSend, tooling.PartSharpened:
		in.PartnerID = get("partner_id")
	case tooling.PartRetire:
		in.ReasonID, in.InfraID = get("reason_id"), get("infrastructure_id")
	}
	if action == tooling.PartSharpened {
		in.ToNode = get("storage_node_id")
	}
	if in.FromNode == "" {
		return inField("von", errors.New("Bitte wählen, woher die Teile kommen."))
	}
	for _, v := range []string{in.FromNode, in.ToNode, in.PartnerID, in.ReasonID, in.InfraID} {
		if v != "" && !bareUUIDRe.MatchString(v) {
			return errors.New("Ungültige Auswahl.")
		}
	}
	if len([]rune(in.Note)) > 2000 {
		return inField("note", errors.New("Ein Text ist zu lang."))
	}
	if action == tooling.PartRetire && in.ReasonID == "" {
		return inField("reason_id", errors.New("Bitte einen Grund wählen."))
	}
	qty, err := toolingStockQty(get("qty"), "Stückzahl")
	if err == nil && qty == nil {
		err = errors.New("Bitte eine Menge größer als 0 angeben.")
	}
	if err != nil {
		return inField("qty", err)
	}
	in.Qty = *qty
	if action == tooling.PartSharpened {
		if in.Cost, err = toolingEuro(get("cost"), "Kosten"); err != nil {
			return inField("cost", err)
		}
	}
	if in.At, err = toolingWhen(get("at"), get("at0")); err != nil {
		return err
	}
	if err := tooling.ResolveStep(ctx, h.db, &in); err != nil {
		return err
	}
	basis := toolingBasis{parts: []string{id}, nodes: []string{in.FromNode, in.ToNode}, infras: []string{in.InfraID}}
	nodes := []tooling.PartNode{{Part: id, Node: in.FromNode}}
	if in.ToNode != "" {
		nodes = append(nodes, tooling.PartNode{Part: id, Node: in.ToNode})
	}
	allowed := func() error {
		if !h.toolingPartCan(r, perm, id) {
			return errors.New("Keine Berechtigung.")
		}
		for _, n := range nodes {
			if !h.bookAllowedAt(r, perm, id, n.Node) {
				return errors.New("Für diesen Lagerort fehlt dir das Recht.")
			}
		}
		if in.InfraID != "" && !h.toolingAtInfra(r, permToolingView, in.InfraID) {
			return inField("infrastructure_id", errors.New("Diese Anlage darfst du nicht wählen."))
		}
		return h.toolingPartNodesAllowed(r, nodes)
	}
	var moves []*inventory.StockMovement
	err = h.toolingBook(ctx, once, basis, allowed, func(tx pgx.Tx) (err error) {
		moves, err = tooling.PartStep(ctx, tx, in)
		return err
	})
	if err == nil {
		inventory.PublishBooked(moves...)
	}
	return err
}

func (h *Handler) toolingPartUndo(r *http.Request, once func(context.Context, pgx.Tx) error, id string) error {
	ctx, event := r.Context(), strings.TrimSpace(r.PostForm.Get("event"))
	in := tooling.PartUndoInput{EventID: event, By: getUser(r).ID, Note: strings.TrimSpace(r.PostForm.Get("note"))}
	if !bareUUIDRe.MatchString(event) {
		return errors.New("Ungültige Auswahl.")
	}
	if len([]rune(in.Note)) > 2000 {
		return inField("note", errors.New("Ein Text ist zu lang."))
	}
	u, err := tooling.PartUndoOf(ctx, h.db, event)
	if err != nil {
		return err
	}
	if u.Part != id {
		return tooling.ErrStale
	}
	basis := toolingBasis{parts: []string{id}, infras: []string{u.Infra}}
	if u.Place != "" {
		basis.places = []string{u.Place}
	}
	for _, n := range u.Nodes {
		basis.nodes = append(basis.nodes, n.Node)
	}
	allowed := func() error {
		switch {
		case u.Gone && !h.toolingPartCan(r, permToolingAdmin, id):
			return errors.New("Eine Ausmusterung nimmt nur der Bereichsadministrator zurück.")
		case u.Use != "" && !h.toolingAtInfra(r, permToolingChange, u.Infra):
			return errors.New("An dieser Einsatzstelle darfst du nicht wechseln.")
		case u.Use == "" && !u.Gone && !h.toolingPartCan(r, permToolingSharpen, id):
			return errors.New("Keine Berechtigung.")
		}
		perm := permToolingSharpen // wie beim Buchen: das Werkzeugrecht an jedem Lagerort
		if u.Gone {
			perm = permToolingRetire
		}
		for _, n := range u.Nodes {
			if u.Use == "" && !h.bookAllowedAt(r, perm, id, n.Node) {
				return errors.New("Für diesen Lagerort fehlt dir das Recht.")
			}
		}
		return h.toolingPartNodesAllowed(r, u.Nodes)
	}
	in.Admin = u.Gone // allowed hat das Recht geprüft
	var moves []*inventory.StockMovement
	err = h.toolingBook(ctx, once, basis, allowed, func(tx pgx.Tx) (err error) {
		moves, err = tooling.UndoPart(ctx, tx, in)
		return err
	})
	if err == nil {
		inventory.PublishBooked(moves...)
	}
	return err
}
