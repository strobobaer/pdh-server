package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Einsatzstellen (/werkzeuge/stellen) und der Reiter „Werkzeuge“ an der Anlage. Eine Einsatzstelle
// gehört zu ihrer Anlage: gezeigt wird sie, wo die Anlage sichtbar ist, gepflegt mit tooling.edit an der Anlage.

// toolingPlaceRow: eine Einsatzstelle mit dem, was gerade darin sitzt.
type toolingPlaceRow struct {
	ID, InfraID, Infra, Name, KindID, Kind string
	RespID, Resp, GroupID, Group, Notes    string
	Active, Used                           bool // Used: hatte schon einen Einsatz
	Sort                                   int
	UseID, ItemID, Item, ItemName          string
	Since                                  *time.Time
	Days                                   int
	CanChange                              bool
	Gone                                   bool       // Anlage stillgelegt: nur noch ausbauen
	Due                                    toolingDue // Laufleistung und Frist des eingebauten Werkzeugs, bei Köpfen auch der Messer
	OwnDue                                 toolingDue // nur des Werkzeugs selbst
	Inside                                 *toolingInside
	PartID                                 string // Kleinteile als Menge: statt ItemID, Item = Stückzahl und Teilenummer
	Qty                                    float64
	Parts                                  bool   // Kleinteile sitzen darin (auch fremde, PartID leer)
	Tracking                               string // Führung der Art
}

func (p toolingPlaceRow) ItemURL() string   { return toolingItemURL(p.ItemID, p.PartID) }
func (p toolingPlaceRow) ItemLabel() string { return joinSub(p.Item, p.ItemName) }

func (p toolingPlaceRow) URL() string       { return toolingPlacesURL + "/" + p.ID }
func (p toolingPlaceRow) SinceText() string { return toolingAt(p.Since) }

// Responsible: Person und Gruppe in einer Zeile.
func (p toolingPlaceRow) Responsible() string { return joinSub(p.Resp, p.Group) }

// toolingVisibleIDs: Kennungen der sichtbaren Werkzeuge.
func toolingVisibleIDs(all []toolingItem) map[string]bool {
	seen := make(map[string]bool, len(all))
	for _, t := range all {
		seen[t.ID] = true
	}
	return seen
}

// toolingPlaceRows: Einsatzstellen sichtbarer Anlagen; cond verwendet Platzhalter ab $1. Ein Werkzeug einer
// fremden Abteilung (nicht in seen) erscheint ohne Nummer und Namen.
func (h *Handler) toolingPlaceRows(ctx context.Context, places toolingPlaces, seen map[string]bool, cond string, args ...any) ([]toolingPlaceRow, error) {
	rows, err := h.db.Query(ctx, `SELECT p.id::text, p.infrastructure_id::text, p.name, p.kind_id::text, k.name, COALESCE(p.responsible_to::text, ''),
			COALESCE(TRIM(ru.first_name || ' ' || ru.last_name), ''), COALESCE(p.responsible_group_id::text, ''), COALESCE(g.name, ''), p.notes,
			p.active, EXISTS (SELECT 1 FROM tooling_uses x WHERE x.place_id = p.id), p.sort,
			COALESCE(u.id::text, ''), COALESCE(i.id::text, ''), COALESCE(i.number, ''), COALESCE(i.name, ''), u.started_at,
			k.tracking, COALESCE(u.part_id::text, ''), COALESCE(u.qty, 0)::float8, COALESCE(sp.unit, ''), COALESCE(sp.part_number, ''), COALESCE(sp.name, '')
		FROM tooling_places p JOIN tooling_kinds k ON k.id = p.kind_id
		LEFT JOIN users ru ON ru.id = p.responsible_to LEFT JOIN user_groups g ON g.id = p.responsible_group_id
		LEFT JOIN tooling_uses u ON u.place_id = p.id AND u.ended_at IS NULL AND u.voided_at IS NULL AND u.parent_use_id IS NULL
		LEFT JOIN tooling_items i ON i.id = u.item_id LEFT JOIN spare_parts sp ON sp.id = u.part_id
		WHERE `+cond+` ORDER BY p.sort, lower(p.name), p.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingPlaceRow
	for rows.Next() {
		var p toolingPlaceRow
		var unit, number, part string
		if err := rows.Scan(&p.ID, &p.InfraID, &p.Name, &p.KindID, &p.Kind, &p.RespID, &p.Resp, &p.GroupID, &p.Group, &p.Notes,
			&p.Active, &p.Used, &p.Sort, &p.UseID, &p.ItemID, &p.Item, &p.ItemName, &p.Since, &p.Tracking, &p.PartID, &p.Qty, &unit, &number, &part); err != nil {
			return nil, err
		}
		if !places.sees(p.InfraID) {
			continue
		}
		p.Infra, p.Gone = places.infraName(p.InfraID), places.gone[p.InfraID]
		if p.Since != nil {
			p.Days = max(0, int(time.Since(*p.Since).Hours()/24))
		}
		if p.ItemID != "" && !seen[p.ItemID] {
			p.ItemID, p.Item, p.ItemName = "", "", tr(places.lang, "Werkzeug einer anderen Abteilung")
		}
		if p.PartID != "" {
			if p.Parts, p.Item, p.ItemName = true, toolingQty(p.Qty, unit)+" "+number, part; !places.parts[p.PartID] {
				p.PartID, p.Item, p.ItemName, p.Qty = "", "", tr(places.lang, toolingPartForeign), 0
			}
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := h.toolingPlaceDues(ctx, places, out); err != nil {
		return nil, err
	}
	order := map[string]int{} // Reihenfolge der Anlagen wie im Baum
	for i, n := range places.infra {
		order[n.ID] = i
	}
	sort.SliceStable(out, func(a, b int) bool { return order[out[a].InfraID] < order[out[b].InfraID] })
	return out, nil
}

// Usable: Wechseln geht an stillgelegten Stellen (und an Anlagen im Papierkorb) nur noch zum Ausbauen.
func (p toolingPlaceRow) Usable() bool { return p.UseID != "" || (p.Active && !p.Gone) }

const toolingPlaceClosed = "Diese Einsatzstelle ist stillgelegt."

// toolingByDue: fällige zuerst, dann die laut Zähler voraussichtlich fälligen, dann nach Ausschöpfung des Intervalls; ohne Intervall am Ende.
func toolingByDue(list []toolingPlaceRow) {
	sort.SliceStable(list, func(a, b int) bool { return toolingDueLess(list[a].Due, list[b].Due) })
}

func toolingDueLess(x, y toolingDue) bool {
	rank := func(d toolingDue) int {
		switch {
		case d.Level == tooling.LevelDue:
			return 0
		case d.Likely != "":
			return 1
		case d.Level == tooling.LevelSoon:
			return 2
		case d.Missing:
			return 3
		case d.Limits:
			return 4
		}
		return 5
	}
	if rx, ry := rank(x), rank(y); rx != ry {
		return rx < ry
	}
	return x.Percent > y.Percent
}

// toolingFreePlaces: leere, aktive Einsatzstellen, an denen die Person einbauen darf.
func (h *Handler) toolingFreePlaces(r *http.Request, places toolingPlaces) []toolingPlaceRow {
	list, err := h.toolingPlaceRows(r.Context(), places, nil, `p.active AND u.id IS NULL`)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("freie einsatzstellen laden")
	}
	can := h.toolingInfraCheck(r, permToolingChange)
	var out []toolingPlaceRow
	for _, p := range list { // für ein Einzelwerkzeug, also ohne Stellen für Mengen
		if !p.Gone && p.Tracking != tooling.TrackQuantity && can(p.InfraID) {
			out = append(out, p)
		}
	}
	return out
}

// toolingInfraCheck: toolingAtInfra mit Merker – viele Einsatzstellen liegen an derselben Anlage.
func (h *Handler) toolingInfraCheck(r *http.Request, perm string) func(string) bool {
	known := map[string]bool{}
	return func(infra string) bool {
		ok, has := known[infra]
		if !has {
			ok = h.toolingAtInfra(r, perm, infra)
			known[infra] = ok
		}
		return ok
	}
}

type toolingPlacesData struct {
	BaseData
	Rows              []toolingPlaceRow
	Kinds             []partnerOption
	Infra, InfraLabel string
	Kind, State, By   string // State: "" aktiv, leer, faellig, alle; By: "" nach Anlage, faellig
	F                 url.Values
	FormInfraLabel    string
	ShowNew, CanEdit  bool
	Users             []UserOption
	Groups            []partnerOption
	CanAddKind        bool
	Tools             listTools
	Msg, Err          string
}

// ToolingPlacesWeb: GET /werkzeuge/stellen.
func (h *Handler) ToolingPlacesWeb(w http.ResponseWriter, r *http.Request) {
	h.toolingPlacesRender(w, r, nil, nil, http.StatusOK)
}

func (h *Handler) toolingPlacesRender(w http.ResponseWriter, r *http.Request, form url.Values, bad error, status int) {
	lang := h.requestLang(r)
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	d := toolingPlacesData{BaseData: h.baseData(r, "tooling-places", "Einsatzstellen", tr(lang, "Werkzeuge")), Infra: q.Get("anlage"), Kind: q.Get("art"),
		State: q.Get("zustand"), By: q.Get("nach"), F: form, ShowNew: form != nil || q.Get("neu") == "1", CanEdit: h.toolingMay(r, permToolingEdit), Msg: q.Get("msg")}
	if bad != nil {
		d.Err, d.ErrField = toolingErr(lang, bad), errField(bad)
	}
	all, places, err := h.toolingAll(r)
	var list []toolingPlaceRow
	if err == nil {
		list, err = h.toolingPlaceRows(ctx, places, toolingVisibleIDs(all), `TRUE`)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("einsatzstellen laden")
		d.Err = tr(lang, "Die Einsatzstellen konnten gerade nicht geladen werden.")
		if q.Get("export") == "csv" {
			http.Error(w, d.Err, http.StatusInternalServerError)
			return
		}
	}
	var under map[string]bool
	if places.sees(d.Infra) {
		under, d.InfraLabel = infraSubtreeIDs(h.infraTreeFor(r), d.Infra), places.infraName(d.Infra)
	} else {
		d.Infra = ""
	}
	can := h.toolingInfraCheck(r, permToolingChange)
	for _, p := range list {
		if (under != nil && !under[p.InfraID]) || (d.Kind != "" && p.KindID != d.Kind) || (!p.Active && d.State != "alle") || (d.State == "leer" && p.UseID != "") ||
			(d.State == "faellig" && !p.Due.Open()) {
			continue
		}
		p.CanChange = p.Usable() && can(p.InfraID)
		d.Rows = append(d.Rows, p)
	}
	if d.By == "faellig" || d.State == "faellig" {
		toolingByDue(d.Rows)
	}
	if q.Get("export") == "csv" {
		l := func(s string) string { return tr(lang, s) }
		rows := make([][]string, 0, len(d.Rows))
		for _, p := range d.Rows {
			rows = append(rows, []string{p.Infra, p.Name, p.Kind, p.Item, p.ItemName, p.SinceText(), p.Due.Text(), p.Due.Summary(lang), p.Responsible()})
		}
		writeListCSV(w, "einsatzstellen_"+listToday().Format("2006-01-02")+".csv",
			[]string{l("Anlage"), l("Einsatzstelle"), l("Art"), l("Nummer"), l("Werkzeug"), l("Eingebaut seit"), l("Laufleistung"), l("Fälligkeit"), l("Zuständig")}, rows)
		return
	}
	d.Kinds = h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds WHERE active ORDER BY sort, lower(name)`)
	if d.CanEdit {
		d.Users, d.Groups, d.CanAddKind = h.userOptions(ctx), h.plannerGroupOptions(ctx), h.toolingKindEverywhere(r)
		if d.F == nil {
			d.F = url.Values{"infrastructure_id": {d.Infra}, "kind_id": {d.Kind}}
		}
		if id := d.F.Get("infrastructure_id"); places.sees(id) {
			d.FormInfraLabel = places.infraName(id)
		}
	}
	export := listURL(toolingPlacesURL, q, map[string]string{"export": "csv", "msg": "", "neu": ""})
	d.Tools = listToolsFor(&d.BaseData, toolingPlacesURL, q, false, false, export, "")
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplListe, areaStd{New: areaNew(&d.BaseData, d.CanEdit, "Neue Einsatzstelle", "", toolingPlacesURL+"?neu=1#neu",
		stdNoRight(&d.BaseData, permToolingEdit))}, band, listBandGroup(&d.BaseData, export))
	h.toolingRenderStatus(w, status, "tooling_places", d)
}

// toolingPlaceInput: Formular einer Einsatzstelle.
type toolingPlaceInput struct {
	Infra, Name, Kind, Resp, Group, Notes string
	Active                                bool
	Sort                                  int
}

func toolingPlaceForm(f url.Values) (toolingPlaceInput, error) {
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	in := toolingPlaceInput{Infra: get("infrastructure_id"), Name: get("name"), Kind: get("kind_id"), Resp: get("responsible_to"),
		Group: get("responsible_group_id"), Notes: get("notes"), Active: get("active") != "0", Sort: 100}
	switch {
	case !bareUUIDRe.MatchString(in.Infra):
		return in, inField("infrastructure_id", errors.New("Bitte eine Anlage wählen."))
	case in.Name == "":
		return in, inField("name", errors.New("Bitte eine Bezeichnung angeben."))
	case !bareUUIDRe.MatchString(in.Kind):
		return in, inField("kind_id", errors.New("Bitte eine Art wählen."))
	case len([]rune(in.Name)) > 120:
		return in, inField("name", errors.New("Ein Text ist zu lang."))
	case len([]rune(in.Notes)) > 4000:
		return in, inField("notes", errors.New("Ein Text ist zu lang."))
	}
	for _, id := range []string{in.Resp, in.Group} {
		if id != "" && !bareUUIDRe.MatchString(id) {
			return in, errors.New("Ungültige Auswahl.")
		}
	}
	if s := get("sort"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > 100000 {
			return in, inField("sort", errors.New("Die Reihenfolge ist keine gültige Zahl."))
		}
		in.Sort = n
	}
	return in, nil
}

// toolingPlaceErr: doppelter Name an derselben Anlage.
func toolingPlaceErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return inField("name", errors.New("An dieser Anlage gibt es schon eine Einsatzstelle mit diesem Namen."))
	}
	return err
}

// ToolingPlaceCreateWeb: POST /werkzeuge/stellen.
func (h *Handler) ToolingPlaceCreateWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	in, err := toolingPlaceForm(r.PostForm)
	if err == nil {
		allowed := func() error {
			if !h.toolingAtInfra(r, permToolingEdit, in.Infra) {
				return errors.New("An dieser Anlage darfst du keine Einsatzstellen pflegen.")
			}
			return nil
		}
		err = h.toolingBook(r.Context(), nil, toolingBasis{infras: []string{in.Infra}}, allowed, func(tx pgx.Tx) error {
			var active bool // die Anlage ist gesperrt (toolingBasis.lock)
			if err := tx.QueryRow(r.Context(), `SELECT active FROM infrastructure WHERE id = $1::uuid`, in.Infra).Scan(&active); err != nil {
				return err
			}
			if !active {
				return errors.New("Diese Anlage ist stillgelegt.")
			}
			_, err := tx.Exec(r.Context(), `INSERT INTO tooling_places (infrastructure_id, name, kind_id, responsible_to, responsible_group_id, notes, sort, created_by, updated_by)
			VALUES ($1::uuid, $2, $3::uuid, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid, $6, $7, $8::uuid, $8::uuid)`,
				in.Infra, in.Name, in.Kind, in.Resp, in.Group, in.Notes, in.Sort, getUser(r).ID)
			return toolingPlaceErr(err)
		})
	}
	if err != nil {
		h.toolingPlacesRender(w, r, r.PostForm, err, http.StatusUnprocessableEntity)
		return
	}
	// Formular bleibt offen, mit derselben Anlage und Art: Eine Maschine hat oft mehrere Einsatzstellen.
	http.Redirect(w, r, toolingPlacesURL+"?"+url.Values{"neu": {"1"}, "anlage": {in.Infra}, "art": {in.Kind}, "msg": {tr(lang, "Einsatzstelle angelegt.")}}.Encode()+"#neu", http.StatusSeeOther)
}

type toolingPlaceData struct {
	BaseData
	P                  toolingPlaceRow
	F                  url.Values
	InfraLabel         string
	Uses               []toolingUseRow
	Planned, Unplanned int
	Knives             string // Zahl der Messertausche an Köpfen hier
	Kinds              []partnerOption
	Users              []UserOption
	Groups             []partnerOption
	Sources            []toolingSource // Zähler der Anlage je Einheit
	CanEdit            bool
	Msg, Err           string
}

// ToolingPlaceWeb: GET /werkzeuge/stellen/{id}.
func (h *Handler) ToolingPlaceWeb(w http.ResponseWriter, r *http.Request) {
	h.toolingPlaceRender(w, r, nil, nil, http.StatusOK)
}

func (h *Handler) toolingPlaceRender(w http.ResponseWriter, r *http.Request, form url.Values, bad error, status int) {
	id, lang, ctx := chi.URLParam(r, "id"), h.requestLang(r), r.Context()
	if !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	all, places, err := h.toolingAll(r)
	seen := toolingVisibleIDs(all)
	var list []toolingPlaceRow
	if err == nil {
		list, err = h.toolingPlaceRows(ctx, places, seen, `p.id = $1::uuid`, id)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("einsatzstelle laden")
		http.Error(w, tr(lang, "Die Einsatzstelle konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	if len(list) == 0 { // fremd oder gelöscht: gleiche Antwort
		http.Error(w, tr(lang, "Diese Einsatzstelle gibt es nicht oder du darfst sie nicht sehen."), http.StatusNotFound)
		return
	}
	p := list[0]
	d := toolingPlaceData{BaseData: h.baseData(r, "tooling-places", p.Name, tr(lang, "Einsatzstellen")), P: p, F: form, InfraLabel: p.Infra,
		CanEdit: h.toolingAtInfra(r, permToolingEdit, p.InfraID), Msg: r.URL.Query().Get("msg")}
	if bad != nil {
		d.Err, d.ErrField = toolingErr(lang, bad), errField(bad)
	}
	mayChange := h.toolingAtInfra(r, permToolingChange, p.InfraID)
	d.P.CanChange = p.Usable() && mayChange
	if d.Uses, err = h.toolingUses(ctx, places, `u.place_id = $1::uuid AND u.parent_use_id IS NULL`, 1000, id); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("einsätze laden")
		d.Err = tr(lang, "Die Einsätze konnten gerade nicht geladen werden.")
	}
	d.Planned, d.Unplanned = h.toolingUsesShown(r, d.Uses, seen, lang)
	if d.Knives, err = h.toolingKnifeCount(ctx, `u.place_id = $1::uuid`, id); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("messertausche zählen")
	}
	if d.F == nil {
		d.F = url.Values{"infrastructure_id": {p.InfraID}, "name": {p.Name}, "kind_id": {p.KindID}, "responsible_to": {p.RespID},
			"responsible_group_id": {p.GroupID}, "notes": {p.Notes}, "sort": {strconv.Itoa(p.Sort)}, "active": {map[bool]string{true: "1", false: "0"}[p.Active]}}
	} else if x := d.F.Get("infrastructure_id"); places.sees(x) {
		d.InfraLabel = places.infraName(x)
	}
	if d.CanEdit {
		d.Kinds = h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds WHERE active OR id = $1::uuid ORDER BY sort, lower(name)`, p.KindID)
		d.Users, d.Groups = h.userOptions(ctx), h.plannerGroupOptions(ctx)
		if d.Sources, err = toolingSources(ctx, h.db, id, p.KindID, p.InfraID, lang); err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("zähler der anlage laden")
		}
		for i, s := range d.Sources { // nach einem Fehler: die Eingabe stehen lassen
			if form != nil && form.Has("src_"+s.UnitID) {
				d.Sources[i].FieldID = form.Get("src_" + s.UnitID)
			}
		}
	}
	b := &d.BaseData
	label := h.workPermLabels(r)
	change := areaGate(b.Lang, ribbonItem{Key: "tl-swap", Label: tr(lang, "Wechseln"), Icon: "ti-replace", Href: toolingChangeURL + "?stelle=" + id, Primary: true},
		areaAct(b.Lang, mayChange, label(permToolingChange)))
	if mayChange && !p.Usable() {
		change.Disabled, change.Tip = true, tr(b.Lang, toolingPlaceClosed)
	}
	band, _ := h.toolingBand(r, b)
	attachAreaBand(b, "tooling", tplDetail, areaStd{New: areaNew(b, h.toolingMay(r, permToolingEdit), "Neue Einsatzstelle", "", toolingPlacesURL+"?neu=1#neu",
		stdNoRight(b, permToolingEdit))}, ribbonGroup{Label: tr(lang, "Einsatzstelle"), Items: []ribbonItem{change}}, band)
	h.toolingRenderStatus(w, status, "tooling_place", d)
}

// toolingUsesShown blendet fremde Werkzeuge und Störungen aus und zählt die beendeten Einsätze.
func (h *Handler) toolingUsesShown(r *http.Request, uses []toolingUseRow, seen map[string]bool, lang string) (planned, unplanned int) {
	for i := range uses {
		u := &uses[i]
		if u.ItemID != "" && !seen[u.ItemID] {
			u.ItemID, u.Item, u.ItemName, u.Note, u.Values = "", "", tr(lang, "Werkzeug einer anderen Abteilung"), "", nil
		}
		if u.FaultID != "" && !h.canViewRec(r, "fault", u.FaultID) {
			u.FaultID, u.Fault = "", ""
		}
		switch {
		case u.Open:
		case u.Unplanned:
			unplanned++
		default:
			planned++
		}
	}
	return planned, unplanned
}

// ToolingPlaceSaveWeb: POST /werkzeuge/stellen/{id}.
func (h *Handler) ToolingPlaceSaveWeb(w http.ResponseWriter, r *http.Request) {
	id, lang, ctx := chi.URLParam(r, "id"), h.requestLang(r), r.Context()
	if !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	infra, err := h.toolingPlaceInfra(ctx, id)
	basis := toolingBasis{places: []string{id}, infras: []string{infra, strings.TrimSpace(r.PostForm.Get("infrastructure_id"))}}
	if err == nil && (infra == "" || !h.toolingAtInfra(r, permToolingEdit, infra)) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	var in toolingPlaceInput
	if err == nil {
		in, err = toolingPlaceForm(r.PostForm)
	}
	if err == nil {
		allowed := func() error {
			if !h.toolingAtInfra(r, permToolingEdit, infra) || (in.Infra != infra && !h.toolingAtInfra(r, permToolingEdit, in.Infra)) {
				return errors.New("An dieser Anlage darfst du keine Einsatzstellen pflegen.")
			}
			return nil
		}
		err = h.toolingBook(ctx, nil, basis, allowed, func(tx pgx.Tx) error {
			var oldInfra, oldKind string
			var used, open bool
			// gleiche Sperre wie der Wechsel (tooling.Change)
			if err := tx.QueryRow(ctx, `SELECT infrastructure_id::text, kind_id::text FROM tooling_places WHERE id = $1::uuid FOR UPDATE`, id).Scan(&oldInfra, &oldKind); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_uses WHERE place_id = $1::uuid),
					EXISTS (SELECT 1 FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL)`, id).Scan(&used, &open); err != nil {
				return err
			}
			switch {
			case oldInfra != infra:
				return errors.New("Die Einsatzstelle wurde inzwischen geändert. Bitte die Seite neu laden.")
			case used && (in.Infra != oldInfra || in.Kind != oldKind):
				return errors.New("Anlage und Art lassen sich nach dem ersten Einsatz nicht mehr ändern. Bitte eine neue Einsatzstelle anlegen.")
			case open && !in.Active:
				return errors.New("Hier ist noch ein Werkzeug eingebaut. Bitte erst ausbauen, dann stilllegen.")
			}
			_, err := tx.Exec(ctx, `UPDATE tooling_places SET infrastructure_id = $2::uuid, name = $3, kind_id = $4::uuid, responsible_to = NULLIF($5, '')::uuid,
					responsible_group_id = NULLIF($6, '')::uuid, notes = $7, sort = $8, active = $9, updated_at = NOW(), updated_by = $10::uuid WHERE id = $1::uuid`,
				id, in.Infra, in.Name, in.Kind, in.Resp, in.Group, in.Notes, in.Sort, in.Active, getUser(r).ID)
			if err != nil {
				return toolingPlaceErr(err)
			}
			if in.Infra != oldInfra || in.Kind != oldKind { // die Zähler gehörten zur bisherigen Anlage und Art
				_, err := tx.Exec(ctx, toolingDropSources, id)
				return err
			}
			return toolingSaveSources(ctx, tx, id, in.Kind, in.Infra, r.PostForm)
		})
	}
	if err != nil {
		h.toolingPlaceRender(w, r, r.PostForm, err, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, toolingPlacesURL+"/"+id+"?msg="+url.QueryEscape(tr(lang, "Gespeichert.")), http.StatusSeeOther)
}

// ── Reiter „Werkzeuge“ an der Anlage ──

type toolingInfraData struct {
	Lang, InfraID      string
	Places             []toolingPlaceRow
	Uses               []toolingUseRow // beendete
	Planned, Unplanned int
	More               bool
	CanEdit, CanChange bool
	Err                string
	MultiInfra         bool
	SharpCost          string // Schärfkosten nach Einsätzen hier (nur mit Recht am Werkzeug)
	Knives             string // Zahl der Messertausche an Köpfen hier
}

const toolingInfraUses = 50

// InfraToolingWeb: GET /infrastructure/{id}/werkzeuge – Bestückung und Einsätze, samt Unteranlagen.
func (h *Handler) InfraToolingWeb(w http.ResponseWriter, r *http.Request) {
	id, lang, ctx := chi.URLParam(r, "id"), h.requestLang(r), r.Context()
	if !bareUUIDRe.MatchString(id) || !h.infraToolingTab(r, id) || !h.canViewRec(r, "infrastructure", id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := toolingInfraData{Lang: lang, InfraID: id, CanEdit: h.toolingAtInfra(r, permToolingEdit, id), CanChange: h.toolingAtInfra(r, permToolingChange, id)}
	all, places, err := h.toolingAll(r)
	var ids []string
	for x := range infraSubtreeIDs(h.infraTreeFor(r), id) {
		if places.sees(x) {
			ids = append(ids, x)
		}
	}
	seen := toolingVisibleIDs(all)
	if err == nil {
		d.Places, err = h.toolingPlaceRows(ctx, places, seen, `p.infrastructure_id = ANY($1::uuid[]) AND (p.active OR u.id IS NOT NULL)`, ids)
	}
	can := h.toolingInfraCheck(r, permToolingChange)
	for i := range d.Places {
		p := &d.Places[i]
		p.CanChange = p.Usable() && can(p.InfraID)
		d.MultiInfra = d.MultiInfra || p.InfraID != id
	}
	if err == nil {
		d.Uses, err = h.toolingUses(ctx, places, `u.infrastructure_id = ANY($1::uuid[]) AND u.ended_at IS NOT NULL AND u.parent_use_id IS NULL`, toolingInfraUses+1, ids)
	}
	if err == nil {
		h.toolingUsesShown(r, d.Uses, seen, lang)
		if len(d.Uses) > toolingInfraUses {
			d.Uses, d.More = d.Uses[:toolingInfraUses], true
		}
		err = h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE NOT unplanned), COUNT(*) FILTER (WHERE unplanned) FROM tooling_uses
			WHERE infrastructure_id = ANY($1::uuid[]) AND ended_at IS NOT NULL AND voided_at IS NULL AND parent_use_id IS NULL`, ids).Scan(&d.Planned, &d.Unplanned)
	}
	if err == nil {
		d.Knives, err = h.toolingKnifeCount(ctx, `u.infrastructure_id = ANY($1::uuid[])`, ids)
	}
	if err == nil {
		d.SharpCost, err = h.toolingInfraCost(r, ids)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeuge der anlage laden")
		d.Err = tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden.")
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "tooling-infra", d)
}

// toolingInfraCost: Kosten der Schärfungen, die auf einen Einsatz an diesen Anlagen folgten.
func (h *Handler) toolingInfraCost(r *http.Request, ids []string) (string, error) {
	cond, args, err := h.toolingCostSQL(r, []any{ids})
	if err != nil || cond == "" {
		return "", err
	}
	var sum *float64
	err = h.db.QueryRow(r.Context(), `SELECT SUM(e.cost)::float8 FROM tooling_events e JOIN tooling_items i ON i.id = e.item_id
		WHERE e.cost IS NOT NULL AND `+tooling.SharpCostSQL("e")+` AND e.undone_at IS NULL AND (SELECT u.infrastructure_id FROM tooling_uses u WHERE u.item_id = e.item_id AND u.voided_at IS NULL
			AND u.started_at <= e.happened_at ORDER BY u.started_at DESC, u.id DESC LIMIT 1) = ANY($1::uuid[]) AND `+cond, args...).Scan(&sum)
	if err != nil || sum == nil {
		return "", err
	}
	return toolingMoney(*sum), nil
}

// Language: für renderFragment.
func (d toolingInfraData) Language() string { return d.Lang }

// infraToolingTab: Reiter „Werkzeuge“ zeigen – mit tooling.view für diese Anlage.
func (h *Handler) infraToolingTab(r *http.Request, infraID string) bool {
	return h.db != nil && h.hasPermRec(r, permToolingView, "infrastructure", infraID)
}
