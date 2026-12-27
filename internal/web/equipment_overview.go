package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// Startseite des Bereichs Betriebsmittel (/uebersicht/betriebsmittel, 0.82.461): Kacheln, auffälligste
// Geräte und nächste Prüffristen – zugleich Dashboard-Widgets.
//
// Gezählt werden die Geräte, Fahrzeuge und Gebäude der Liste „Geräte & Fahrzeuge“ (equipmentAssets,
// ohne Maschinen), jedes für sich. Prüfungen wie die Seite „Prüffristen“ (obligationSight), offene
// Vorgänge wie die Ampel der Anlagen (plantSources: offene Störungen, Tickets und Aufgaben, überfällige
// Wartungen; Recht je Datensatz). Ausgaben und Leihen gibt es nur für Lagerartikel, nicht für Geräte.

const (
	overviewEquipmentURL = "/uebersicht/betriebsmittel"
	equipmentSoonDays    = 30
	// Filter der verlinkten Listen
	equipmentAllDevices = "geraete" // Prüffristen: alle Zweige ohne Maschinen
	equipmentDueSoon    = "bald"    // Prüffristen: ab heute bis equipmentSoonDays
	equipmentStateOpen  = "offen"   // Geräteliste: mit offenen Vorgängen
)

// equipmentState: ein Gerät mit dem, was daran ansteht.
type equipmentState struct {
	equipmentRow
	Late, Soon                          int // Prüfungen überfällig / bald fällig
	Faults, Tickets, Tasks, Maintenance int
}

func (s equipmentState) open() int { return s.Faults + s.Tickets + s.Tasks + s.Maintenance }

type equipmentDue struct {
	ID, Name, Kind, Title string
	Due                   time.Time
}

type equipmentOverview struct {
	Total, Overdue, Soon int // Geräte; Prüfungen überfällig / bald fällig
	Busy, Open           int // Geräte mit offenen Vorgängen; Zahl der Vorgänge
	Devices              []equipmentState
	Due                  []equipmentDue // alle Fristen mit Datum, früheste zuerst
}

// equipmentOverviewFor: die Startseite für die angemeldete Person.
func (h *Handler) equipmentOverviewFor(r *http.Request) (equipmentOverview, error) {
	var o equipmentOverview
	if h.db == nil || !h.canViewEquipment(r) {
		return o, nil
	}
	rows, err := h.equipmentAssets(r)
	if err != nil {
		return o, err
	}
	o.Total = len(rows)
	at := map[string]int{}
	ids := make([]string, 0, len(rows))
	for i, x := range rows {
		o.Devices = append(o.Devices, equipmentState{equipmentRow: x})
		at[x.ID] = i
		ids = append(ids, x.ID)
	}
	if len(ids) == 0 {
		return o, nil
	}
	if err := h.equipmentOverviewDue(r, &o, ids, at); err != nil {
		return o, err
	}
	if err := h.equipmentOverviewOpen(r, &o, ids, at); err != nil {
		return o, err
	}
	for _, d := range o.Devices {
		if d.open() > 0 {
			o.Busy++
			o.Open += d.open()
		}
	}
	return o, nil
}

// equipmentOverviewDue: die Fristen der Geräte. Eigene Abfrage statt scanObligations: ein Ladefehler
// darf nicht wie „nichts fällig“ aussehen.
func (h *Handler) equipmentOverviewDue(r *http.Request, o *equipmentOverview, ids []string, at map[string]int) error {
	cond, args, ok := h.obligationSight(r, "o", 1)
	if !ok {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT o.infrastructure_id::text, o.kind, o.title, o.next_due FROM infra_obligations o
		WHERE o.infrastructure_id = ANY($1::uuid[]) AND o.next_due IS NOT NULL AND `+obligationNotSuperseded("o")+` AND `+cond+`
		ORDER BY o.next_due, o.title`, append([]any{ids}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := listToday()
	today, soon := now.Format("2006-01-02"), now.AddDate(0, 0, equipmentSoonDays).Format("2006-01-02")
	for rows.Next() {
		var d equipmentDue
		if err := rows.Scan(&d.ID, &d.Kind, &d.Title, &d.Due); err != nil {
			return err
		}
		i, ok := at[d.ID]
		if !ok {
			continue
		}
		d.Name = o.Devices[i].Name
		o.Due = append(o.Due, d)
		switch day := d.Due.Format("2006-01-02"); {
		case day < today:
			o.Devices[i].Late++
			o.Overdue++
		case day <= soon:
			o.Devices[i].Soon++
			o.Soon++
		}
	}
	return rows.Err()
}

// equipmentOverviewOpen: offene Vorgänge je Gerät, nur die, die die Person auf deren Seiten sieht.
func (h *Handler) equipmentOverviewOpen(r *http.Request, o *equipmentOverview, ids []string, at map[string]int) error {
	for _, key := range []string{"fault", "maintenance", "ticket", "task"} {
		src := plantSources[key]
		allowed, err := h.plantAllowed(r, src, ids)
		if err != nil {
			return err
		}
		if len(allowed) == 0 {
			continue
		}
		rows, err := h.db.Query(r.Context(), `SELECT infrastructure_id::text, COUNT(*) FROM `+src.table+`
			WHERE id = ANY($1::uuid[]) AND infrastructure_id = ANY($2::uuid[]) GROUP BY infrastructure_id`, allowed, ids)
		if err != nil {
			return err
		}
		var id string
		var n int
		for rows.Next() {
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				return err
			}
			d := &o.Devices[at[id]]
			switch key {
			case "fault":
				d.Faults = n
			case "maintenance":
				d.Maintenance = n
			case "ticket":
				d.Tickets = n
			case "task":
				d.Tasks = n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// hot: Geräte mit überfälliger Prüfung oder offenem Vorgang, die dringendsten zuerst (überfällige
// Prüfungen vor Vorgängen).
func (o equipmentOverview) hot() []equipmentState {
	out := slices.DeleteFunc(slices.Clone(o.Devices), func(d equipmentState) bool { return d.Late == 0 && d.open() == 0 })
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Late != out[j].Late {
			return out[i].Late > out[j].Late
		}
		return out[i].open() > out[j].open()
	})
	return out
}

// equipmentWhy: was am Gerät ansteht, in Worten.
func equipmentWhy(d equipmentState, lang string) string {
	var out []string
	add := func(n int, one, many string) {
		if n > 0 {
			out = append(out, countText(lang, n, one, many))
		}
	}
	add(d.Late, "Prüfung überfällig", "Prüfungen überfällig")
	add(d.Faults, "Störung", "Störungen")
	add(d.Tickets, "Ticket", "Tickets")
	add(d.Tasks, "Aufgabe", "Aufgaben")
	add(d.Maintenance, "Wartung überfällig", "Wartungen überfällig")
	return strings.Join(out, " · ")
}

// ── Widgets ──

type equipmentStateData struct {
	Total, Overdue, Soon, Busy, Open int
	Days                             int
	DevicesURL, OverdueURL, SoonURL  string
	OpenURL                          string
}

// equipmentWidgetOverview: ok = false ohne Anmeldung oder Recht.
func (h *Handler) equipmentWidgetOverview(ctx context.Context, uid string) (equipmentOverview, bool, error) {
	r, err := h.areaRequest(ctx, uid, permEquipmentView)
	if r == nil || err != nil || !h.canViewEquipment(r) {
		return equipmentOverview{}, false, err
	}
	o, err := h.equipmentOverviewFor(r)
	return o, err == nil, err
}

func loadStatEquipmentState(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	o, ok, err := h.equipmentWidgetOverview(ctx, uid)
	if !ok || err != nil {
		return (*equipmentStateData)(nil), err
	}
	due := equipmentDeadlinesURL + "?" + url.Values{"zweig": {equipmentAllDevices}}.Encode() + "&faellig="
	return &equipmentStateData{Total: o.Total, Overdue: o.Overdue, Soon: o.Soon, Busy: o.Busy, Open: o.Open,
		Days: equipmentSoonDays, DevicesURL: equipmentURL + "?liste=1", OverdueURL: due + "ueberfaellig",
		SoonURL: due + equipmentDueSoon, OpenURL: equipmentURL + "?stand=" + equipmentStateOpen}, nil
}

func loadListEquipmentHot(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	o, ok, err := h.equipmentWidgetOverview(ctx, uid)
	if !ok || err != nil {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	hot := o.hot()
	var out []listItem
	for _, d := range hot[:min(len(hot), widgetRows)] {
		it := listItem{Icon: "ti-forklift", Title: d.Name, Sub: joinSub(equipmentWhy(d, lang), d.SiteName), URL: d.URL,
			Badge: tr(lang, "offen"), BadgeClass: "b-amber"}
		if d.Late > 0 {
			it.Badge, it.BadgeClass = tr(lang, "überfällig"), "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}

func loadListEquipmentDue(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	o, ok, err := h.equipmentWidgetOverview(ctx, uid)
	if !ok || err != nil {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	today := listToday().Format("2006-01-02")
	var out []listItem
	for _, d := range o.Due[:min(len(o.Due), widgetRows)] {
		it := listItem{Icon: "ti-clipboard-check", Title: d.Title, Sub: joinSub(tr(lang, obligationKinds[d.Kind]), d.Name),
			URL: "/infrastructure/" + url.PathEscape(d.ID) + "?tab=checks", Badge: d.Due.Format("02.01.2006"), BadgeClass: "b-amber"}
		if d.Due.Format("2006-01-02") < today {
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}
