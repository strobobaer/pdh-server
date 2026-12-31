package web

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/calc"
	"pdh/internal/modules/esppdh"
)

// Kalibrieren eines Messgeräts, dessen Hauptgröße das PDH rechnet (Vorlage „Plattenstärke“): Platte mit bekannter Stärke
// auflegen, Sollmaß eintragen, das PDH verschiebt die Anzeige um die Abweichung. Jede Kalibrierung ist eine neue Zeile in
// esppdh_calibrations, es gilt die letzte. Der berechnete Wert bekommt in derselben Transaktion eine neue Fassung; neue
// Firmware braucht es nicht.

// esppdhCalBig: ab dieser Abweichung (mm) fragt der Server nach – meist ein Tippfehler im Sollmaß.
const esppdhCalBig = 5.0

// esppdhCalMax: so viele Kalibrierungen zeigt die Geräteseite.
const esppdhCalMax = 10

// esppdhCal ist eine Kalibrierung.
type esppdhCal struct {
	Nominal    float64           `json:"nominal"`
	Shown      float64           `json:"shown"`
	Correction float64           `json:"correction"`
	Settings   map[string]string `json:"settings"`
	At         time.Time         `json:"at"`
	By         string            `json:"by"`
}

func (c *esppdhCal) corr() float64 {
	if c == nil {
		return 0
	}
	return c.Correction
}

// Diff: Abweichung vor dem Kalibrieren.
func (c esppdhCal) Diff() string {
	s := esppdh.GermanNumber(math.Round((c.Nominal-c.Shown)*1000) / 1000)
	if c.Nominal > c.Shown && s != "0" {
		s = "+" + s
	}
	return s
}
func (c esppdhCal) NominalText() string { return esppdh.GermanNumber(c.Nominal) }
func (c esppdhCal) ShownText() string   { return esppdh.GermanNumber(c.Shown) }

var esppdhCalJSON = `jsonb_build_object('nominal', k.nominal, 'shown', k.shown, 'correction', k.correction, 'settings', k.settings,
		'at', k.created_at, 'by', ` + esppdhNameSQL("k.created_by") + `)`

// esppdhCalSQL: letzte Kalibrierung des Geräts d.
var esppdhCalSQL = `(SELECT ` + esppdhCalJSON + ` FROM esppdh_calibrations k WHERE k.device_id = d.id ORDER BY k.created_at DESC, k.id DESC LIMIT 1)`

// esppdhBase: Grundmaß aus den Angaben; ok falsch, wenn die Vorlage keins hat oder es fehlt.
func esppdhBase(d esppdhDevice, t esppdh.Template) (float64, bool) {
	if t.Derived == nil {
		return 0, false
	}
	if t.Derived.Calc != "" { // eigene Rechnung: braucht keine Angabe
		return 0, true
	}
	f, err := esppdh.ParseLimit(d.Tpl.Params[t.Derived.Base])
	if err != nil || f == nil {
		return 0, false
	}
	return *f, true
}

// esppdhCalWhy: warum die Anzeige (noch) nicht als kalibriert gilt ("" = kalibriert oder Vorlage ohne Kalibrierung).
func esppdhCalWhy(d esppdhDevice, t esppdh.Template) string {
	switch {
	case !t.Calibrates():
		return ""
	case d.Tpl.Cal == nil:
		return "Bitte zuerst mit einem bekannten Maß kalibrieren."
	case !maps.Equal(d.Tpl.Cal.Settings, t.Settings(d.tplParams(t), d.Tpl.Params)):
		return "Nach der letzten Kalibrierung wurden die Einstellungen geändert. Bitte neu kalibrieren."
	}
	return ""
}

// esppdhCalList: Kalibrierungen des Geräts, neueste zuerst.
func (h *Handler) esppdhCalList(ctx context.Context, id string) ([]esppdhCal, error) {
	rows, err := h.db.Query(ctx, `SELECT `+esppdhCalJSON+` FROM esppdh_calibrations k WHERE k.device_id = $1::uuid ORDER BY k.created_at DESC, k.id DESC LIMIT $2`, id, esppdhCalMax)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[esppdhCal])
}

var (
	errEsppdhCalRight = errors.New("kalibrieren ohne recht auf den berechneten wert")
	errEsppdhCalMoved = errors.New("Das Gerät wurde gerade geändert. Bitte noch einmal kalibrieren.")
)

// EsppdhCalibrateWeb: POST /import/esppdh/{id}/kalibrieren (esppdh.edit). Die Korrektur steckt auch im berechneten Wert; ihn
// zu ändern braucht dasselbe Recht wie eine Zuordnung.
func (h *Handler) EsppdhCalibrateWeb(w http.ResponseWriter, r *http.Request) {
	d, t, ok := h.esppdhTplAction(w, r)
	if !ok {
		return
	}
	if !t.Calibrates() {
		http.Error(w, "Dieses Gerät lässt sich nicht kalibrieren.", http.StatusConflict)
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	fail := func(msg string) {
		h.esppdhRenderDevice(w, r, d, esppdhFormOf(d), d.Blocks, []string{msg}, 0)
	}
	if !h.esppdhCanSeeValues(r, d.InfraID) {
		fail(esppdhNoValuesRight + " Kalibrieren kann nur, wer den Wert sieht.")
		return
	}
	nominal, err := esppdh.ParseLimit(r.PostFormValue("nominal"))
	if err != nil || nominal == nil || *nominal <= 0 || *nominal > 10000 {
		fail("Sollmaß: bitte die bekannte Stärke in " + t.Derived.Unit + " eintragen, größer als 0.")
		return
	}
	l := h.esppdhLights(ctx, []esppdhDevice{d}, time.Now())[d.ID]
	if !l.Fresh {
		fail("Es liegt gerade kein aktueller Wert vor – erst kalibrieren, wenn die Platte aufliegt und das Gerät misst.")
		return
	}
	base, _ := esppdhBase(d, t)
	shown := t.Derived.Value(base, d.Tpl.Cal.corr(), l.Raw)
	if diff := math.Abs(*nominal - shown); diff > esppdhCalBig && r.PostFormValue("big") != "on" {
		fail("Die Anzeige (" + esppdh.GermanNumber(shown) + " " + t.Derived.Unit + ") weicht um mehr als " + esppdh.GermanNumber(esppdhCalBig) + " " + t.Derived.Unit +
			" vom Sollmaß ab. Bitte Sollmaß, Grundmaß und Messbereich prüfen. Stimmt alles, beim Kalibrieren „Abweichung ist richtig“ anhaken.")
		return
	}
	g := h.esppdhGrantsFor(r, d.InfraID)
	err = h.esppdhCalibrate(ctx, d, t, *nominal, l.Raw, g, getUser(r).ID)
	switch {
	case err == nil:
		h.calcNudge()
		componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("gerät", d.Slug).Float64("soll", *nominal).Float64("anzeige", shown).Msg("gerät kalibriert")
		http.Redirect(w, r, "/import/esppdh/"+d.ID+"?n=calibrated#esp-kal", http.StatusSeeOther)
	case errors.Is(err, errEsppdhCalRight):
		fail("Die Korrektur steckt auch in einem berechneten Wert. Zum Kalibrieren fehlt das Recht „" + g.MappingLabel + "“ an dieser Anlage.")
	case errors.Is(err, errEsppdhFormulaHand), errors.Is(err, errEsppdhCalMoved), calc.UserError(err):
		fail(err.Error())
	default:
		componentLog("esppdh").Error().Err(err).Str("gerät", d.Slug).Msg("kalibrierung speichern")
		fail("Die Kalibrierung konnte nicht gespeichert werden. Näheres steht im Server-Protokoll.")
	}
}

// esppdhCalibrate speichert die Kalibrierung und die neue Fassung des berechneten Werts, zusammen oder gar nicht. raw ist der
// Hauptwert, den das Gerät mit der aufliegenden Platte sendet. Gerechnet wird mit dem Stand unter der Zeilensperre.
func (h *Handler) esppdhCalibrate(ctx context.Context, seen esppdhDevice, t esppdh.Template, nominal, raw float64, g esppdhGrants, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM esppdh_devices WHERE id = $1::uuid FOR UPDATE`, seen.ID); err != nil {
		return err
	}
	d, err := esppdhScan(tx.QueryRow(ctx, esppdhSelect+` WHERE d.id = $1::uuid`, seen.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return errEsppdhCalMoved
	}
	if err != nil {
		return err
	}
	if d.Blocks, err = esppdhBlocksIn(ctx, tx, d.ID); err != nil {
		return err
	}
	settings := t.Settings(d.tplParams(t), d.Tpl.Params)
	base, ok := esppdhBase(d, t)
	if !ok || d.InfraID != seen.InfraID || d.Tpl.Key != t.Key || !maps.Equal(settings, t.Settings(seen.tplParams(t), seen.Tpl.Params)) {
		return errEsppdhCalMoved
	}
	old := d.Tpl.Cal.corr()
	corr := math.Round((nominal-base+raw)*1000) / 1000 // danach gilt: Grundmaß + Korrektur − Rohwert = Sollmaß
	js, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO esppdh_calibrations (device_id, block_kind, block_nr, nominal, shown, correction, settings, created_by)
		VALUES ($1::uuid, $2, 1, $3, $4, $5, $6, NULLIF($7, '')::uuid)`, d.ID, t.Kind, nominal, t.Derived.Value(base, old, raw), corr, js, uid); err != nil {
		return err
	}
	// der Merker der Meldung beginnt neu: Werte davor waren anders gerechnet
	if _, err := tx.Exec(ctx, `UPDATE esppdh_devices SET limit_state = '', limit_out_at = NULL WHERE id = $1::uuid`, d.ID); err != nil {
		return err
	}
	id, _, err := esppdhStateValue(ctx, tx, d.ID)
	if err != nil {
		return err
	}
	if from, to := t.Derived.Formula(base, old), t.Derived.Formula(base, corr); id != "" {
		if !g.Mapping {
			return errEsppdhCalRight
		}
		if err := h.esppdhSaveFormula(ctx, tx, d, id, t.Derived.Input, from, to, uid); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// esppdhCalView: Karte „Kalibrieren“ der Geräteseite.
type esppdhCalView struct {
	Why      string // warum die Anzeige noch nicht als kalibriert gilt
	List     []esppdhCal
	ListErr  bool
	Accuracy string
	Value    string // Entwurf des Felds nach einem Fehler
	Big      bool   // Bestätigung einer großen Abweichung anbieten
}

func (h *Handler) esppdhCalCard(r *http.Request, d esppdhDevice, t esppdh.Template, sees bool) *esppdhCalView {
	if !t.Calibrates() {
		return nil
	}
	v := &esppdhCalView{Why: esppdhCalWhy(d, t), Accuracy: t.Derived.Accuracy}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/kalibrieren") {
		v.Value, v.Big = strings.TrimSpace(r.PostFormValue("nominal")), true
	}
	if !sees {
		return v
	}
	list, err := h.esppdhCalList(r.Context(), d.ID)
	if err != nil {
		componentLog("esppdh").Error().Err(err).Str("gerät", d.Slug).Msg("kalibrierungen lesen")
		v.ListErr = true
	}
	v.List = list
	return v
}
