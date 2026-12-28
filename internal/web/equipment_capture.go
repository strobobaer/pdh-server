package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"pdh/internal/core/readings"
)

// Betriebsmittel › Erfassen (/betriebsmittel/erfassen, 0.82.468): Fahrzeug oder Gerät wählen (Suche oder QR-Code),
// Tankung oder Zählerstand eintragen. Geschrieben wird über readings_capture.go wie im Reiter „Messwerte“.
// Angeboten werden Geräte, Fahrzeuge und Gebäude mit Messgröße, an denen die Person Werte eintragen darf.
// Systembenutzer (Terminal) haben die Seite nicht; für sie gibt es /terminal/erfassen (terminal_erfassen.go).

const (
	equipmentCaptureURL = "/betriebsmittel/erfassen"
	captureOnceKind     = "capture"
	captureListLimit    = 100 // Treffer der Geräteliste auf einmal
)

// canUseCapture: Seiten „Erfassen“ und „Erfasste Werte“ – wie der Bereich, aber nicht für Systembenutzer.
func (h *Handler) canUseCapture(r *http.Request) bool {
	u := getUser(r)
	return u != nil && !u.IsSystemUser && h.canViewEquipment(r)
}

// captureDevice: ein Gerät zur Auswahl.
type captureDevice struct {
	ID, Name, Site, TypeLabel string
}

// captureDevices: Geräte aus dem Bereich, an denen die Person Werte eintragen darf und die Messgrößen haben.
func (h *Handler) captureDevices(r *http.Request) ([]captureDevice, error) {
	s, err := h.equipmentSightFor(r)
	if err != nil {
		return nil, err
	}
	ids, err := h.equipmentReadable(r, s)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	enter, err := h.infraScopeAllowed(r.Context(), getUser(r), ids, permReadings, "infrastructure.edit")
	if err != nil {
		return nil, err
	}
	has, err := readings.WithMeasures(r.Context(), h.db, ids)
	if err != nil {
		return nil, err
	}
	var out []captureDevice
	for _, id := range ids {
		if enter[id] && has[id] {
			_, site := s.site(id)
			out = append(out, captureDevice{ID: id, Name: s.nodes[id].Name, Site: site, TypeLabel: s.nodes[id].TypeLabel})
		}
	}
	sortCaptureDevices(out)
	return out, nil
}

// equipmentReadable: Geräte, Fahrzeuge und Gebäude der Sicht, deren Anlage die Person ansehen darf – Messwerte
// zeigt auch der Reiter nur mit diesem Recht an der Anlage (maySeeReadings).
func (h *Handler) equipmentReadable(r *http.Request, s equipmentSight) ([]string, error) {
	var ids []string
	for _, n := range s.flat {
		if _, ok := s.nodes[n.ID]; ok && equipmentBranch(infraTypeGroup(n.Type)) {
			ids = append(ids, n.ID)
		}
	}
	allowed, err := h.infraScopeAllowed(r.Context(), getUser(r), ids, "infrastructure.view")
	if err != nil {
		return nil, err
	}
	out := ids[:0]
	for _, id := range ids {
		if allowed[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

func sortCaptureDevices(list []captureDevice) {
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
}

// captureFind: das Gerät der Auswahl; ok = false für unbekannte und fremde Geräte.
func captureFind(list []captureDevice, id string) (captureDevice, bool) {
	for _, d := range list {
		if strings.EqualFold(d.ID, id) {
			return d, true
		}
	}
	return captureDevice{}, false
}

// captureSearch: Geräte, deren Name, Standort oder Typ alle Wörter der Suche enthält.
func captureSearch(list []captureDevice, q string) []captureDevice {
	words := strings.Fields(strings.ToLower(q))
	var out []captureDevice
	for _, d := range list {
		text, hit := strings.ToLower(d.Name+" "+d.Site+" "+d.TypeLabel), true
		for _, w := range words {
			hit = hit && strings.Contains(text, w)
		}
		if hit {
			out = append(out, d)
		}
	}
	return out
}

// captureField: eine Messgröße zum Eintragen (ohne die Tankmenge, die gehört zum Formular „Tanken“).
type captureField struct {
	readings.Config
	Last, LastAt string
	Counter      bool
	CanAdd       bool   // Recht „+“ am Auswahlfeld (fieldsets.options)
	At           string // Zeitpunkt: Vorbelegung oder Eingabe
	Draft, Note  string // Eingaben nach einem Fehler
	Reset        bool
}

// Opts: Auswahlwerte für den Baustein „select-add“.
func (f captureField) Opts() []struct{ Value string } {
	var out []struct{ Value string }
	for _, c := range f.Choices() {
		out = append(out, struct{ Value string }{c})
	}
	return out
}

// captureForm: die Formulare eines Geräts – auf der Seite „Erfassen“ und am Terminal.
type captureForm struct {
	Device      captureDevice
	Fuel        *fuelForm
	Fields      []captureField
	FuelConfirm *fuelConfirm
	Confirm     *readingConfirm
	Once, Now   string
	Error       string
}

// captureFormFor: Formulare mit den letzten Werten und einer frischen Einmal-Kennung.
func (h *Handler) captureFormFor(ctx context.Context, d captureDevice) (*captureForm, error) {
	f := &captureForm{Device: d, Once: newBookOnce(), Now: captureNow()}
	cfgs, err := readings.Configs(ctx, h.db, d.ID, false)
	if err != nil {
		return nil, err
	}
	fs := readings.FuelOf(cfgs)
	f.Fuel = fuelFormOf(fs, f.Now)
	for _, c := range cfgs {
		if fs.Tank != nil && c.FieldID == fs.Tank.FieldID {
			continue
		}
		x := captureField{Config: c, Counter: c.Kind == readings.KindCounter, At: f.Now}
		last, err := readings.Last(ctx, h.db, d.ID, c.FieldID, "")
		if err != nil {
			return nil, err
		}
		if last != nil {
			x.Last, x.LastAt = readingValue(*last), last.MeasuredAt.In(workLocation).Format("02.01.2006 15:04")
		}
		f.Fields = append(f.Fields, x)
	}
	return f, nil
}

// Hinweise nach dem Speichern (?ok=).
var captureNotices = map[string]string{
	"tank":    "Tankung gespeichert.",
	"wert":    "Wert gespeichert.",
	"doppelt": "Dieser Eintrag ist schon gespeichert.",
}

const captureStale = "Die Seite ist veraltet. Bitte neu laden."

// captureOnceKey: die Kennung gilt für die ganze Seite mit mehreren Formularen. Erst zusammen mit Gerät, Formular,
// Messgröße, Werten und Zeitpunkt bezeichnet sie einen Eintrag: dasselbe zweimal abgesendet speichert einmal, ein
// anderes Formular derselben Seite speichert immer. Bestätigungen und Vermerke zählen nicht mit, sonst speicherte
// das ursprüngliche Formular nach einer bestätigten Rückfrage noch einmal.
func captureOnceKey(once, device string, values ...string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(device) + "\x00" + strings.Join(values, "\x00")))
	return once + ":" + hex.EncodeToString(sum[:])
}

// captureSave trägt die Eingabe des Formulars ein: Tankung (what=tank) oder Einzelwert. ok ist der Schlüssel des
// Hinweises ("" = nicht gespeichert, f zeigt Rückfrage oder Fehler). onceUser bindet die Einmal-Kennung an Person
// bzw. Terminal; derselbe Absendevorgang speichert nur einmal. Rechte hat der Aufrufer geprüft.
func (h *Handler) captureSave(r *http.Request, f *captureForm, by, onceUser, path string) (ok string) {
	once := r.FormValue("once")
	if once == "" || len(once) > bookOnceMaxLen {
		f.Error = captureStale
		return ""
	}
	f.Once = once // Rückfrage und Fehler behalten die Kennung: gespeichert ist noch nichts
	claim := func(values ...string) captureClaim {
		return pageOnceClaimTx(captureOnceKind, path, onceUser, captureOnceKey(once, f.Device.ID, values...))
	}
	var err error
	if r.FormValue("what") == "tank" {
		in := fuelInputOf(r)
		_, f.FuelConfirm, err = h.saveFuel(r.Context(), f.Device.ID, by, in, claim("tank", in.Liters, in.Km, in.Hours, in.At))
		if err == nil && f.FuelConfirm == nil {
			return "tank"
		}
		f.Fuel.fill(in.fuelDraft)
	} else {
		in := readingInputOf(r)
		f.Confirm, err = h.saveReading(r.Context(), f.Device.ID, by, in, claim("wert", strings.ToLower(in.Field), in.Value, in.At))
		if err == nil && f.Confirm == nil {
			return "wert"
		}
		for i := range f.Fields {
			if strings.EqualFold(f.Fields[i].FieldID, in.Field) {
				f.Fields[i].Draft, f.Fields[i].Note, f.Fields[i].Reset = in.Value, in.Note, in.Reset
				if in.At != "" {
					f.Fields[i].At = in.At
				}
			}
		}
	}
	switch {
	case errors.Is(err, errBookDone):
		return "doppelt"
	case err != nil:
		f.Error = readingErrText(err)
	}
	return ""
}

type equipmentCaptureData struct {
	BaseData
	Query   string
	Devices []captureDevice
	Total   int // Geräte, an denen die Person eintragen darf
	More    bool
	Form    *captureForm
	Message string
	Error   string
}

// EquipmentCaptureWeb: GET /betriebsmittel/erfassen[?q=|?geraet=|?code=].
func (h *Handler) EquipmentCaptureWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canUseCapture(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := equipmentCaptureData{BaseData: h.baseData(r, "equipment-capture", "Erfassen", "")}
	l := func(s string) string { return tr(d.Lang, s) }
	list, err := h.captureDevices(r)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("geräte zum erfassen laden")
		d.Error = l("Die Geräte konnten gerade nicht geladen werden.")
		h.renderEquipmentCapture(w, &d, http.StatusOK)
		return
	}
	q := r.URL.Query()
	if code := strings.TrimSpace(q.Get("code")); code != "" { // QR-Code am Gerät (pdhScanLive)
		id, _ := strings.CutPrefix(scanTarget(code, func(id string) string { return h.assetKindOf(r.Context(), id) }), "/a/")
		if dev, ok := captureFind(list, id); ok {
			http.Redirect(w, r, equipmentCaptureURL+"?geraet="+url.QueryEscape(dev.ID), http.StatusSeeOther)
			return
		}
		d.Error = l("Zu diesem Code gibt es kein Gerät, an dem du Werte eintragen darfst.")
	}
	if id := q.Get("geraet"); id != "" {
		dev, ok := captureFind(list, id)
		if !ok {
			http.Error(w, l("Gerät nicht gefunden."), http.StatusNotFound)
			return
		}
		if d.Form, err = h.captureFormFor(r.Context(), dev); err != nil {
			componentLog("betriebsmittel").Error().Err(err).Msg("messgrößen laden")
			d.Error = l("Die Messwerte konnten nicht geladen werden.")
		}
		d.Message = captureNotices[q.Get("ok")]
	} else {
		d.pick(list, q.Get("q"))
	}
	h.captureCanAdd(r, d.Form)
	h.renderEquipmentCapture(w, &d, http.StatusOK)
}

func (d *equipmentCaptureData) pick(list []captureDevice, q string) {
	d.Query, d.Total = strings.TrimSpace(q), len(list)
	d.Devices = captureSearch(list, d.Query)
	if len(d.Devices) > captureListLimit {
		d.Devices, d.More = d.Devices[:captureListLimit], true
	}
}

func (h *Handler) captureCanAdd(r *http.Request, f *captureForm) {
	if f == nil || !h.hasPerm(r, permFieldsetsOptions) {
		return
	}
	for i := range f.Fields {
		f.Fields[i].CanAdd = f.Fields[i].FieldType == "select"
	}
}

func (h *Handler) renderEquipmentCapture(w http.ResponseWriter, d *equipmentCaptureData, status int) {
	l := func(s string) string { return tr(d.Lang, s) }
	items := []ribbonItem{{Key: "eq-pick", Label: l("Gerät wählen"), Icon: "ti-search", Href: equipmentCaptureURL, Primary: true},
		{Key: "eq-values", Label: l("Erfasste Werte"), Icon: "ti-list-numbers", Href: equipmentReadingsURL},
		areaGate(d.Lang, ribbonItem{Key: "eq-new", Label: l("Neues Gerät"), Icon: "ti-plus", Href: "/infrastructure?new=1"},
			areaAct(d.Lang, d.CanEditInfra, "Anlagen bearbeiten"))}
	attachAreaBand(&d.BaseData, "equipment-capture", tplAktion, areaStd{None: true}, ribbonGroup{Label: l("Erfassen"), Items: items})
	w.Header().Set("Cache-Control", "no-store") // die Zurück-Taste zeigt nie eine Seite mit verbrauchter Kennung
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "equipment_capture", *d)
}

// EquipmentCaptureSaveWeb: POST /betriebsmittel/erfassen – Tankung oder Wert eintragen.
func (h *Handler) EquipmentCaptureSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canUseCapture(r) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	list, err := h.captureDevices(r)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("geräte zum erfassen laden")
		http.Error(w, tr(lang, "Die Geräte konnten gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	dev, ok := captureFind(list, r.FormValue("geraet"))
	// die Liste rechnet für viele Geräte auf einmal; vor dem Schreiben gilt die Prüfung am Datensatz
	if !ok || !h.maySeeReadings(r, dev.ID) || !h.mayEnterReadings(r, dev.ID) {
		http.Error(w, tr(lang, "Gerät nicht gefunden."), http.StatusNotFound)
		return
	}
	f, err := h.captureFormFor(r.Context(), dev)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("messgrößen laden")
		http.Error(w, tr(lang, "Die Messwerte konnten nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	uid := getUser(r).ID
	if done := h.captureSave(r, f, uid, uid, equipmentCaptureURL); done != "" {
		http.Redirect(w, r, equipmentCaptureURL+"?geraet="+url.QueryEscape(dev.ID)+"&ok="+done, http.StatusSeeOther)
		return
	}
	d := equipmentCaptureData{BaseData: h.baseData(r, "equipment-capture", "Erfassen", ""), Form: f}
	h.captureCanAdd(r, f)
	h.renderEquipmentCapture(w, &d, http.StatusUnprocessableEntity)
}
