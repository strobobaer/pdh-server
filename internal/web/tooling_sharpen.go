package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Schärfen (/werkzeuge/schaerfen) – was wartet, was beim Schärfen oder außer Haus ist, und die offenen Vorschläge
// zum Ausmustern. Angekreuzte Werkzeuge gehen in einen Schärfauftrag, zum Schärfdienst oder gleich „geschärft zurück“
// (Feld „aktion“). Aufträge und Sendungen selbst: tooling_orders.go.

// toolingSharpenTabs: die Reiter der Seite.
var toolingSharpenTabs = []workTab{{"", "Wartet", "ti-hourglass"}, {"intern", "Beim Schärfen", "ti-diamond"}, {"extern", "Außer Haus", "ti-truck-delivery"},
	{"fehlt", "Ergebnis fehlt", "ti-alert-triangle"}, {"fertig", "Erledigt", "ti-checks"}}

const toolingOrdersDone = 100 // Reiter „Erledigt“

type toolingSharpenData struct {
	BaseData
	Waiting, Proposed []toolingItem
	Heads             []toolingItem    // Köpfe, deren Messer noch nicht als scharf gemeldet sind
	HeadMay           map[string]bool  // davon: darf die Person das melden?
	Parts             []toolingPartRow // Kleinteile, die stumpf oder außer Haus sind
	Picked            map[string]bool
	Tab, Action       string // Reiter; auftrag, versand oder zurueck
	Orders            []toolingOrderRow
	Count             map[string]int // offene Aufträge je Reiter
	Users, Selected   []UserOption   // Auswahl der Zuständigen; nach einem Fehler die gewählten
	Groups            []partnerOption
	Services          []partnerOption
	Last              map[string]string // letzter Schritt je wartendem Werkzeug
	F                 url.Values
	Storages          []partnerOption
	CanSharpen        bool
	CanRetire         bool
	Now, Once         string
	Msg, Err          string
}

// ToolingSharpenPage: GET /werkzeuge/schaerfen.
func (h *Handler) ToolingSharpenPage(w http.ResponseWriter, r *http.Request) {
	h.toolingSharpenRender(w, r, nil, nil, http.StatusOK)
}

func (h *Handler) toolingSharpenRender(w http.ResponseWriter, r *http.Request, form url.Values, bad error, status int) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := toolingSharpenData{BaseData: h.baseData(r, "tooling-sharpen", "Schärfen", tr(lang, "Werkzeuge")), F: form, Msg: r.URL.Query().Get("msg"),
		Picked: map[string]bool{}, HeadMay: map[string]bool{}, Count: map[string]int{}, CanSharpen: h.toolingMay(r, permToolingSharpen), CanRetire: h.toolingMay(r, permToolingRetire), Now: toolingNow(), Once: newBookOnce()}
	if bad != nil {
		d.Err, d.ErrField = toolingErr(lang, bad), errField(bad)
	}
	all, places, err := h.toolingAll(r)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("schärfen laden")
		d.Err = tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden.")
	}
	q := r.URL.Query()
	if d.F == nil {
		d.F = url.Values{"aktion": {q.Get("aktion")}, "ids": q["ids"]}
	}
	for _, id := range d.F["ids"] {
		d.Picked[id] = true
	}
	switch d.Action = d.F.Get("aktion"); d.Action {
	case "auftrag", "versand", "zurueck":
	default:
		if d.Action = "auftrag"; form != nil {
			d.Action = "zurueck"
		}
	}
	for _, t := range all {
		if x := t.Inside; x != nil && t.KnivesOpen {
			d.Heads = append(d.Heads, t)
			d.HeadMay[t.ID] = h.toolingSharpMay(r, t.ID, x.setID, x.partID)
		}
		switch t.Status {
		case tooling.Waiting:
			if t.ToSharpen() {
				d.Waiting = append(d.Waiting, t)
			}
		case tooling.Stock: // aus der Akte heraus angekreuzt
			if d.Picked[t.ID] && t.Sharpenable {
				d.Waiting = append(d.Waiting, t)
			}
		case tooling.Proposed:
			d.Proposed = append(d.Proposed, t)
		}
	}
	if d.Last, err = h.toolingLastSteps(r.Context(), d.Waiting); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("schärfen laden")
		d.Err = tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden.")
	}
	if d.Parts, err = h.toolingPartRows(r.Context(), places.parts, `COALESCE(q.blunt, 0) + COALESCE(q.away, 0) > 0`); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("stumpfe kleinteile laden")
		d.Err = tr(lang, "Die Kleinteile konnten gerade nicht geladen werden.")
	}
	d.Storages = h.toolingSharpenStorages(r, places.storages)
	if form == nil && slices.ContainsFunc(toolingSharpenTabs, func(t workTab) bool { return t.Key == q.Get("tab") }) {
		d.Tab = q.Get("tab")
	}
	if err := h.toolingSharpenOrders(r, &d, places); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("schärfaufträge laden")
		d.Err = tr(lang, "Die Aufträge konnten gerade nicht geladen werden.")
	}
	if d.CanSharpen && d.Tab == "" {
		d.Users, d.Groups, d.Services = h.userOptions(r.Context()), h.plannerGroupOptions(r.Context()), h.toolingServices(r.Context())
	}
	for _, id := range d.F["assignees"] {
		if i := slices.IndexFunc(d.Users, func(u UserOption) bool { return u.ID == id }); i >= 0 {
			d.Selected = append(d.Selected, d.Users[i])
		}
	}
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplListe, areaStd{None: true}, band)
	h.toolingRenderStatus(w, status, "tooling_sharpen", d)
}

func (toolingSharpenData) Tabs() []workTab { return toolingSharpenTabs }

// InHead: Wartet ein Messersatz, der noch in einem Kopf steckt?
func (d toolingSharpenData) InHead() bool {
	return slices.ContainsFunc(d.Waiting, func(t toolingItem) bool { return t.Parent != "" })
}

// toolingSharpenOrders lädt die offenen Aufträge, zählt sie je Reiter und behält die des gewählten.
func (h *Handler) toolingSharpenOrders(r *http.Request, d *toolingSharpenData, places toolingPlaces) error {
	sight, err := h.toolingSight(r)
	if err != nil {
		return err
	}
	open := toolingOrderOpenSQL
	list, err := h.toolingOrders(r, sight, places, 0, open)
	if err != nil {
		return err
	}
	for _, o := range list {
		tab := "intern"
		if o.External {
			tab = "extern"
		}
		d.Count[tab]++
		if o.Missing() {
			d.Count["fehlt"]++
		}
		if d.Tab == tab || (d.Tab == "fehlt" && o.Missing()) {
			d.Orders = append(d.Orders, o)
		}
	}
	if d.Tab == "fertig" {
		if d.Orders, err = h.toolingOrders(r, sight, places, toolingOrdersDone, `NOT `+open); err != nil {
			return err
		}
	}
	return h.toolingOrderTasks(r, d.Orders)
}

func (h *Handler) toolingSharpenFail(w http.ResponseWriter, r *http.Request, err error) {
	toolingFieldHead(w, h.requestLang(r), err) // das Formular wird per fetch gesendet (Rückfrage zum freien Tag)
	h.toolingSharpenRender(w, r, r.PostForm, err, http.StatusUnprocessableEntity)
}

// toolingFieldHead: Satz und beanstandetes Feld für Formulare, die ohne Seitenwechsel senden.
func toolingFieldHead(w http.ResponseWriter, lang string, err error) {
	setErrHead(w, toolingErr(lang, err))
	if f := errField(err); f != "" {
		w.Header().Set("X-PDH-Field", f)
	}
}

// toolingSharpenStorages: von den sichtbaren Lagerorten die, an denen die Person schärfen darf – nur dort nimmt die Buchung sie an.
func (h *Handler) toolingSharpenStorages(r *http.Request, list []partnerOption) []partnerOption {
	sight, err := h.stockScopeFor(r, permToolingSharpen)
	if err != nil {
		componentLog("werkzeuge").Warn().Err(err).Msg("lagerorte zum schärfen")
		return nil
	}
	if sight.None() {
		return nil
	}
	_, ok, _ := h.stockVisiblePaths(r.Context(), sight)
	list = h.toolingHomeStorages(r.Context(), list, tooling.Stock, "") // geschärft heißt scharf
	return slices.DeleteFunc(slices.Clone(list), func(o partnerOption) bool { _, in := ok[o.Value]; return !in })
}

// toolingSharpenAllowed: Schärfen an jedem dieser Werkzeuge?
func (h *Handler) toolingSharpenAllowed(r *http.Request, ids []string) error {
	for _, id := range ids {
		if !h.toolingCan(r, permToolingSharpen, id) {
			return errors.New("Mindestens ein Werkzeug gehört zu einer Abteilung, in der du nicht schärfen darfst.")
		}
	}
	return nil
}

// toolingLastSteps: letzter Schritt je Werkzeug. Das Formular schickt ihn mit, damit nichts zweimal gebucht wird.
func (h *Handler) toolingLastSteps(ctx context.Context, list []toolingItem) (map[string]string, error) {
	out := map[string]string{}
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT DISTINCT ON (item_id) item_id::text, id::text FROM tooling_events
		WHERE item_id = ANY($1::uuid[]) AND undone_at IS NULL AND action NOT IN ('create', 'cost') ORDER BY item_id, seq DESC`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item, step string
		if err := rows.Scan(&item, &step); err != nil {
			return out, err
		}
		out[item] = step
	}
	return out, rows.Err()
}

// ToolingSharpenWeb: POST /werkzeuge/schaerfen – Schärfauftrag, Versand oder „geschärft zurück“ für die markierten Werkzeuge, alle oder keines.
func (h *Handler) ToolingSharpenWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, uid := h.requestLang(r), r.Context(), getUser(r).ID
	if !h.toolingMay(r, permToolingSharpen) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	ids := slices.Clone(f["ids"])
	sort.Strings(ids) // feste Sperrreihenfolge
	ids = slices.Compact(ids)
	node := strings.TrimSpace(f.Get("storage_node_id"))
	at, err := toolingWhen(f.Get("at"), f.Get("at0"))
	switch {
	case err != nil:
	case len(ids) == 0:
		err = inField("ids", errors.New("Bitte mindestens ein Werkzeug ankreuzen."))
	case len(ids) > 500 || slices.ContainsFunc(ids, func(id string) bool { return !bareUUIDRe.MatchString(id) }) || (node != "" && !bareUUIDRe.MatchString(node)):
		err = errors.New("Ungültige Auswahl.")
	case len([]rune(f.Get("note"))) > 2000:
		err = inField("note", errors.New("Ein Text ist zu lang."))
	}
	if a := f.Get("aktion"); err == nil && (a == "auftrag" || a == "versand") {
		items := make([]tooling.OrderItem, len(ids))
		for i, id := range ids {
			items[i] = tooling.OrderItem{ID: id, Expect: strings.TrimSpace(f.Get("letzter_" + id))}
		}
		h.toolingOrderWeb(w, r, items, at, strings.TrimSpace(f.Get("note")))
		return
	}
	var base tooling.SharpenedInput
	if err == nil {
		base, err = toolingSharpenedInput(r, at, node, strings.TrimSpace(f.Get("note")), uid)
	}
	var list []tooling.SharpenedInput
	for _, id := range ids {
		if err != nil {
			break
		}
		in := base
		in.ItemID, in.Expect = id, strings.TrimSpace(f.Get("letzter_"+id))
		if in.Size, err = toolingPosNum(f.Get("size_"+id), "Maß nach dem Schärfen"); err != nil {
			err = inField("size_"+id, err)
		} else if in.Cost, err = toolingEuro(f.Get("cost_"+id), "Kosten"); err != nil {
			err = inField("cost_"+id, err)
		}
		list = append(list, in)
	}
	if err == nil {
		allowed := func() error {
			if err := h.toolingSharpenAllowed(r, ids); err != nil {
				return err
			}
			return h.toolingNodeAllowed(r, permToolingSharpen, node)
		}
		err = h.toolingBook(ctx, toolingOnce("tooling-sharpen", toolingSharpenURL, uid, f.Get("once")), toolingBasis{items: ids, nodes: []string{node}}, allowed, func(tx pgx.Tx) error {
			for _, in := range list {
				if err := tooling.Sharpened(ctx, tx, in); err != nil {
					return atToolItem(in.ItemID, err, "size", "cost")
				}
			}
			return nil
		})
	}
	if err != nil && !errors.Is(err, errBookDone) {
		h.toolingSharpenFail(w, r, err)
		return
	}
	http.Redirect(w, r, toolingSharpenURL+"?msg="+url.QueryEscape(fmt.Sprintf(tr(lang, "%d Schärfungen gebucht."), len(ids))), http.StatusSeeOther)
}
