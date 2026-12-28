package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/readings"
)

// Betriebsmittel › Erfasste Werte (/betriebsmittel/werte, 0.82.468): Tankungen, Zählerstände und Messwerte der
// Geräte, Fahrzeuge und Gebäude nach Zeitraum und Standort. Bildschirm, CSV und Druck zeigen dieselben Zeilen.
// Ungültigsetzen wie im Reiter „Messwerte“ (mayVoidReading, voidReading in readings_capture.go).

const (
	equipmentReadingsURL   = "/betriebsmittel/werte"
	equipmentReadingsLimit = 1000
	equipmentReadingsCSV   = 50000
	equipmentReadingsDays  = 30 // Zeitraum ohne Angabe: heute und die 30 Tage davor
)

// readingSources: Herkunft eines Werts für Listen.
var readingSources = map[string]string{"initial": "Bestand", "maintenance": "Wartung", "manual": "Hand", "import": "Import"}

type equipmentReading struct {
	readings.Reading
	Name, Site, Field, When, Val, SourceLabel string
	CanVoid                                   bool
}

type equipmentReadingsData struct {
	BaseData
	Rows               []equipmentReading
	Von, Bis           string
	Zweig, Standort    string
	Geraet, GeraetName string
	Branches, Sites    []equipmentOption
	Back               string // Abfrage der Seite, damit der Filter nach dem Ungültigsetzen bleibt
	More, Filtered     bool
	Total              int // Werte im Filter, nur gezählt wenn More
	CanCapture         bool
	Tools              listTools
	Message, Error     string
	limit              int
}

// equipmentReadingsOf: die Werte der Geräte ids im Zeitraum [from, to) mit Gerät, Standort und Messgröße.
func (h *Handler) equipmentReadingsOf(ctx context.Context, s equipmentSight, ids []string, from, to time.Time, limit int) ([]equipmentReading, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := readings.Recent(ctx, h.db, ids, from, to, limit)
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if err := h.equipmentPairs(ctx, fields, `SELECT id::text, name FROM field_defs`); err != nil {
		return nil, err
	}
	out := make([]equipmentReading, 0, len(list))
	for _, x := range list {
		_, site := s.site(x.InfraID)
		out = append(out, equipmentReading{Reading: x, Name: s.nodes[x.InfraID].Name, Site: site, Field: fields[x.FieldID],
			When: x.MeasuredAt.In(workLocation).Format("02.01.2006 15:04"), Val: readingValue(x), SourceLabel: readingSources[x.Source]})
	}
	return out, nil
}

// equipmentReadings füllt Filter und Zeilen.
func (h *Handler) equipmentReadings(r *http.Request, d *equipmentReadingsData) error {
	s, err := h.equipmentSightFor(r)
	if err != nil {
		return err
	}
	ids, err := h.equipmentReadable(r, s)
	if err != nil {
		return err
	}
	for _, b := range equipmentBranches {
		d.Branches = append(d.Branches, equipmentOption{b.Key, tr(d.Lang, b.Label)})
	}
	d.Sites = equipmentSiteOptions(s)
	q := r.URL.Query()
	today := listToday()
	day := func(key string, def time.Time) time.Time { // ungültiges Datum: Vorgabe
		if t, err := time.ParseInLocation("2006-01-02", q.Get(key), workLocation); err == nil {
			d.Filtered = true
			return t
		}
		return def
	}
	to := day("bis", today)
	from := day("von", to.AddDate(0, 0, -equipmentReadingsDays))
	d.Von, d.Bis = from.Format("2006-01-02"), to.Format("2006-01-02")
	if v := q.Get("zweig"); equipmentHasOption(d.Branches, v) {
		d.Zweig = v
	}
	// unbekannte oder fremde Standorte und Geräte ergeben eine leere Liste
	d.Standort, d.Geraet = q.Get("standort"), q.Get("geraet")
	d.Filtered = d.Filtered || d.Zweig != "" || d.Standort != "" || d.Geraet != ""
	var site map[string]bool
	if d.Standort != "" {
		if _, ok := s.nodes[d.Standort]; !ok {
			return nil
		}
		site = equipmentSiteSet(s, d.Standort)
	}
	var pick []string
	for _, id := range ids {
		if (d.Zweig == "" || infraTypeGroup(s.nodes[id].Type) == d.Zweig) && (site == nil || site[id]) && (d.Geraet == "" || d.Geraet == id) {
			pick = append(pick, id)
			if d.Geraet != "" {
				d.GeraetName = s.nodes[id].Name
			}
		}
	}
	rows, err := h.equipmentReadingsOf(r.Context(), s, pick, from, to.AddDate(0, 0, 1), d.limit+1)
	if err != nil {
		return err
	}
	if len(rows) > d.limit {
		rows, d.More = rows[:d.limit], true
		if d.Total, err = readings.CountRecent(r.Context(), h.db, pick, from, to.AddDate(0, 0, 1)); err != nil {
			return err
		}
	}
	u := getUser(r)
	enter, err := h.infraScopeAllowed(r.Context(), u, pick, permReadings, "infrastructure.edit")
	if err != nil {
		return err
	}
	edit, err := h.infraScopeAllowed(r.Context(), u, pick, "infrastructure.edit")
	if err != nil {
		return err
	}
	for i := range rows {
		x := &rows[i]
		x.CanVoid = !x.Voided && enter[x.InfraID] && (edit[x.InfraID] || x.By == u.ID)
	}
	d.Rows = rows
	return nil
}

// EquipmentReadingsWeb: GET /betriebsmittel/werte (?export=csv).
func (h *Handler) EquipmentReadingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canUseCapture(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if r.URL.Query().Get("export") == "csv" {
		h.equipmentReadingsExport(w, r)
		return
	}
	msg := ""
	if r.URL.Query().Get("ok") == "ungueltig" {
		msg = "Eintrag ungültig gesetzt."
	}
	h.renderEquipmentReadings(w, r, msg, "", http.StatusOK)
}

func (h *Handler) equipmentReadingsExport(w http.ResponseWriter, r *http.Request) {
	d := equipmentReadingsData{limit: equipmentReadingsCSV}
	d.Lang = h.requestLang(r)
	l := func(s string) string { return tr(d.Lang, s) }
	err := h.equipmentReadings(r, &d)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("erfasste werte ausgeben")
		http.Error(w, l("Die Datei konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
		return
	}
	if d.More { // nie still abschneiden
		http.Error(w, l("Zu viele Werte für eine Datei. Bitte den Zeitraum verkleinern."), http.StatusUnprocessableEntity)
		return
	}
	head := []string{l("Zeit"), l("Gerät"), l("Standort"), l("Messgröße"), l("Wert"), l("Einheit"), l("Person"), l("Quelle"), l("Vermerk"),
		l("Ungültig"), l("Ungültig gesetzt von")}
	rows := make([][]string, 0, len(d.Rows))
	for _, x := range d.Rows {
		val, void := x.Value, ""
		if x.Num != nil {
			val = readings.Format(*x.Num)
		}
		if x.Voided {
			void = strings.TrimSpace(l("ja") + " " + x.VoidReason)
		}
		rows = append(rows, []string{x.When, x.Name, x.Site, x.Field, val, x.Unit, x.ByName, l(x.SourceLabel), x.noteText(d.Lang), void, x.VoidByName})
	}
	writeListCSV(w, "erfasste-werte.csv", head, rows)
}

// noteText: Vermerk, bei einem Zählertausch mit Hinweis davor.
func (x equipmentReading) noteText(lang string) string {
	if x.Reset {
		return strings.TrimSpace(tr(lang, "Zähler getauscht/zurückgesetzt.") + " " + x.Note)
	}
	return x.Note
}

// NoteText für die Vorlage (deutsch gespeicherter Vermerk, Hinweis in der Sprache der Seite).
func (d equipmentReadingsData) NoteText(x equipmentReading) string { return x.noteText(d.Lang) }

func (h *Handler) renderEquipmentReadings(w http.ResponseWriter, r *http.Request, msg, errText string, status int) {
	d := equipmentReadingsData{BaseData: h.baseData(r, "equipment-readings", "Erfasste Werte", ""), limit: equipmentReadingsLimit,
		Message: msg, Error: errText}
	l := func(s string) string { return tr(d.Lang, s) }
	if err := h.equipmentReadings(r, &d); err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("erfasste werte laden")
		d.Error = l("Die Werte konnten gerade nicht geladen werden.")
	}
	q := r.URL.Query()
	q.Del("ok")
	q.Del("export")
	d.Back = q.Encode()
	export := listURL(equipmentReadingsURL, q, map[string]string{"export": "csv"})
	d.Tools = listToolsFor(&d.BaseData, equipmentReadingsURL, q, false, false, export, "")
	d.CanCapture = h.hasPerm(r, permReadings) || h.hasPerm(r, "infrastructure.edit")
	capture := areaGate(d.Lang, ribbonItem{Key: "eq-capture", Label: l("Erfassen"), Icon: "ti-gas-station", Href: equipmentCaptureURL, Primary: true},
		areaAct(d.Lang, d.CanCapture, "Anlagenwerte eintragen und Zähler zurücksetzen"))
	attachAreaBand(&d.BaseData, "equipment-readings", tplListe, areaStd{None: true},
		ribbonGroup{Label: l("Werte"), Items: []ribbonItem{capture}}, listBandGroup(&d.BaseData, export))
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "equipment_readings", d)
}

// EquipmentReadingVoidWeb: POST /betriebsmittel/werte/{rid}/ungueltig (reason, back = Abfrage der Seite).
func (h *Handler) EquipmentReadingVoidWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canUseCapture(r) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	notFound := func() { http.Error(w, tr(lang, "Eintrag nicht gefunden"), http.StatusNotFound) }
	rid := chi.URLParam(r, "rid")
	if !bareUUIDRe.MatchString(rid) {
		notFound()
		return
	}
	x, err := readings.ByID(r.Context(), h.db, rid)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("wert lesen")
		http.Error(w, tr(lang, "Die Werte konnten gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	s, err := h.equipmentSightFor(r)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("sicht laden")
		http.Error(w, tr(lang, "Die Werte konnten gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	if x == nil || !equipmentBranch(infraTypeGroup(s.nodes[x.InfraID].Type)) || !h.maySeeReadings(r, x.InfraID) || !h.mayEnterReadings(r, x.InfraID) {
		notFound()
		return
	}
	if err := h.mayVoidReading(r, *x); err != nil {
		http.Error(w, tr(lang, err.Error()), http.StatusForbidden)
		return
	}
	back, _ := url.ParseQuery(r.FormValue("back"))
	if err := h.voidReading(r.Context(), *x, getUser(r).ID, r.FormValue("reason")); err != nil {
		r2 := r.Clone(r.Context())
		r2.URL.RawQuery = back.Encode()
		h.renderEquipmentReadings(w, r2, "", tr(lang, readingErrText(err)), http.StatusUnprocessableEntity)
		return
	}
	back.Set("ok", "ungueltig")
	http.Redirect(w, r, equipmentReadingsURL+"?"+back.Encode(), http.StatusSeeOther)
}

// ── Widget „Erfassen“ ──

// loadListEquipmentCaptured: Sprung zur Erfassung und die zuletzt gemessenen gültigen Werte, dieselbe Sicht wie die Seite.
func loadListEquipmentCaptured(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permEquipmentView)
	if r == nil || err != nil || !h.canUseCapture(r) {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	var out []listItem
	devices, err := h.captureDevices(r)
	if err != nil {
		return []listItem(nil), err
	}
	if len(devices) > 0 {
		out = append(out, listItem{Icon: "ti-gas-station", Title: tr(lang, "Tanken oder Zählerstand eintragen"),
			Sub: countText(lang, len(devices), "Gerät", "Geräte"), URL: equipmentCaptureURL})
	}
	s, err := h.equipmentSightFor(r)
	if err != nil {
		return []listItem(nil), err
	}
	ids, err := h.equipmentReadable(r, s)
	if err != nil {
		return []listItem(nil), err
	}
	rows, err := h.equipmentReadingsOf(ctx, s, ids, time.Now().AddDate(-1, 0, 0), time.Now().Add(time.Hour), 4*widgetRows)
	if err != nil {
		return []listItem(nil), err
	}
	n := 0
	for _, x := range rows {
		if x.Voided || n == widgetRows {
			continue
		}
		n++
		it := listItem{Icon: "ti-list-numbers", Title: x.Name, Sub: joinSub(x.Field, x.When, x.ByName),
			URL: "/infrastructure/" + url.PathEscape(x.InfraID) + "?tab=readings", Badge: x.Val, BadgeClass: "b-gray"}
		if x.Out() || x.Implausible() {
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}
