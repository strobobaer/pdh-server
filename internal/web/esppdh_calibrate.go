package web

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"strconv"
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

// esppdhCalDrift: So weit (mm) darf sich die Anzeige zwischen Hinsehen und Kalibrieren ändern.
const esppdhCalDrift = 0.1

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
	Build      string            `json:"build"` // Firmware, die das Gerät dabei meldete
}

// corr: Korrektur, mit der angezeigt wird – nur solange die Kalibrierung gilt. Zu anderen Einstellungen gehört sie nicht.
func (d esppdhDevice) corr(t esppdh.Template) float64 {
	if d.Tpl.Cal == nil || !t.Calibrates() || esppdhCalWhy(d, t) != "" {
		return 0
	}
	return d.Tpl.Cal.Correction
}

// storedCorr: Korrektur, die in der Formel des berechneten Werts steht. Sie gilt für das Grundmaß, mit dem kalibriert wurde;
// solange andere Einstellungen nicht passen, hält das PDH den Wert an (esppdhCalcHold), die Formel bleibt.
func (d esppdhDevice) storedCorr(t esppdh.Template) float64 {
	if d.Tpl.Cal == nil || !t.Calibrates() {
		return 0
	}
	key := "_" + t.Derived.Base
	if d.Tpl.Cal.Settings[key] != t.Settings(nil, d.Tpl.Params)[key] {
		return 0
	}
	return d.Tpl.Cal.Correction
}

// esppdhUnitWhy: Die eigene Rechnung passt nicht zur Einheit am Baustein ("" = passt).
func esppdhUnitWhy(d esppdhDevice, t esppdh.Template) string {
	if t.Derived == nil || !t.Derived.UnitMoved(d.tplParams(t)) {
		return ""
	}
	return "Die Rechnung der Vorlage gilt nur für die Einheit „" + t.Derived.CalcUnit + "“, am Baustein steht eine andere. Bitte dort wieder „" + t.Derived.CalcUnit + "“ wählen."
}

// esppdhHoldWhy: warum der berechnete Wert zurzeit nichts liefern darf ("" = darf).
func esppdhHoldWhy(d esppdhDevice, t esppdh.Template) string {
	if why := esppdhUnitWhy(d, t); why != "" {
		return why
	}
	return esppdhCalWhy(d, t)
}

// esppdhCalcHold hält den berechneten Wert an oder gibt ihn frei: Ohne gültige Kalibrierung und mit falscher Einheit entstünden
// in der Messstelle Werte, denen später niemand ansieht, dass sie nicht stimmen. Eine Formel von Hand bleibt unberührt.
func (h *Handler) esppdhCalcHold(ctx context.Context, q esppdhQuerier, d esppdhDevice, t esppdh.Template) error {
	if t.Derived == nil {
		return nil
	}
	id, _, err := esppdhStateValue(ctx, q, d.ID)
	if err != nil || id == "" {
		return err
	}
	base, _ := esppdhBase(d, t)
	_, err = h.calcStore().SetHold(ctx, q, id, t.Derived.Formula(base, d.storedCorr(t)), esppdhHoldWhy(d, t))
	return err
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
		'at', k.created_at, 'build', COALESCE(k.build_id::text, ''), 'by', ` + esppdhNameSQL("k.created_by") + `)`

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
	if l.NoCal != "" {
		fail(l.NoCal)
		return
	}
	if !l.Fresh {
		fail("Es liegt gerade kein aktueller Wert vor – erst kalibrieren, wenn die Platte aufliegt und das Gerät misst.")
		return
	}
	base, _ := esppdhBase(d, t)
	shown := t.Derived.Value(base, d.corr(t), l.Raw)
	// gerechnet wird mit dem frischen Wert, aber nur, wenn es der ist, den die Person gesehen hat
	if seen, err := strconv.ParseFloat(r.PostFormValue("seen"), 64); err != nil || !(math.Abs(seen-l.Raw) <= esppdhCalDrift+1e-9) {
		fail("Die Anzeige hat sich geändert, seit die Seite sie gezeigt hat. Jetzt: " + esppdh.GermanNumber(shown) + " " + t.Derived.Unit + ". Liegt die Platte ruhig, noch einmal „Kalibrieren“ drücken.")
		return
	}
	if diff := math.Abs(*nominal - shown); diff > esppdhCalBig && r.PostFormValue("big") != "on" {
		fail("Die Anzeige (" + esppdh.GermanNumber(shown) + " " + t.Derived.Unit + ") weicht um mehr als " + esppdh.GermanNumber(esppdhCalBig) + " " + t.Derived.Unit +
			" vom Sollmaß ab. Bitte Sollmaß, Grundmaß und Messbereich prüfen. Stimmt alles, beim Kalibrieren „Abweichung ist richtig“ anhaken.")
		return
	}
	g := h.esppdhGrantsFor(r, d.InfraID)
	err = h.esppdhCalibrate(ctx, d, t, *nominal, l.Raw, l.Build, g, getUser(r).ID)
	switch {
	case err == nil:
		h.calcNudge()
		componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("gerät", d.Slug).Float64("soll", *nominal).Float64("anzeige", shown).Msg("gerät kalibriert")
		http.Redirect(w, r, "/import/esppdh/"+d.ID+"?n=calibrated#esp-kal", http.StatusSeeOther)
	case errors.Is(err, errEsppdhCalRight):
		fail("Die Korrektur steckt auch in einem berechneten Wert. Zum Kalibrieren fehlt das Recht „" + g.MappingLabel + "“ an dieser Anlage.")
	case errors.Is(err, errEsppdhFormulaHand), errors.Is(err, errEsppdhFormulaInput), errors.Is(err, errEsppdhCalMoved), calc.UserError(err):
		fail(err.Error())
	default:
		componentLog("esppdh").Error().Err(err).Str("gerät", d.Slug).Msg("kalibrierung speichern")
		fail("Die Kalibrierung konnte nicht gespeichert werden. Näheres steht im Server-Protokoll.")
	}
}

// esppdhCalibrate speichert die Kalibrierung und die neue Fassung des berechneten Werts, zusammen oder gar nicht. raw ist der
// Hauptwert, den das Gerät mit der aufliegenden Platte sendet, build seine Firmware. Gerechnet wird mit dem Stand unter der
// Zeilensperre; er muss der sein, mit dem Firmware und Rückfrage geprüft wurden – auch die bisherige Kalibrierung.
func (h *Handler) esppdhCalibrate(ctx context.Context, seen esppdhDevice, t esppdh.Template, nominal, raw float64, build string, g esppdhGrants, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := esppdhLockSame(ctx, tx, seen, t)
	if err != nil {
		return err
	}
	settings := t.Settings(d.tplParams(t), d.Tpl.Params)
	base, _ := esppdhBase(d, t)
	corr := math.Round((nominal-base+raw)*1000) / 1000 // danach gilt: Grundmaß + Korrektur − Rohwert = Sollmaß
	js, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO esppdh_calibrations (device_id, block_kind, block_nr, nominal, shown, correction, settings, created_by, build_id)
		VALUES ($1::uuid, $2, 1, $3, $4, $5, $6, NULLIF($7, '')::uuid, NULLIF($8, '')::uuid)`, d.ID, t.Kind, nominal, t.Derived.Value(base, d.corr(t), raw), corr, js, uid, build); err != nil {
		return err
	}
	// der Merker der Meldung beginnt neu: Werte davor waren anders gerechnet
	if _, err := tx.Exec(ctx, `UPDATE esppdh_devices SET limit_state = '', limit_out_at = NULL WHERE id = $1::uuid`, d.ID); err != nil {
		return err
	}
	next := d
	next.Tpl.Cal = &esppdhCal{Correction: corr, Settings: settings}
	if err := h.esppdhNewFormula(ctx, tx, d, next, t, g, uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// esppdhLockSame sperrt das Gerät und liest es neu; errEsppdhCalMoved, wenn Einstellungen, Anlage oder Kalibrierung nicht mehr
// die sind, mit denen geprüft wurde.
func esppdhLockSame(ctx context.Context, tx pgx.Tx, seen esppdhDevice, t esppdh.Template) (esppdhDevice, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM esppdh_devices WHERE id = $1::uuid FOR UPDATE`, seen.ID); err != nil {
		return seen, err
	}
	d, err := esppdhReload(ctx, tx, seen.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errEsppdhCalMoved
	}
	if err != nil {
		return d, err
	}
	a, b := d.Tpl.Cal, seen.Tpl.Cal
	sameCal := (a == nil && b == nil) || (a != nil && b != nil && a.At.Equal(b.At))
	if _, ok := esppdhBase(d, t); !ok || !sameCal || d.InfraID != seen.InfraID || d.ConnID != seen.ConnID || d.Tpl.Key != t.Key ||
		!maps.Equal(t.Settings(d.tplParams(t), d.Tpl.Params), t.Settings(seen.tplParams(t), seen.Tpl.Params)) {
		return d, errEsppdhCalMoved
	}
	return d, nil
}

// esppdhReload liest ein Gerät samt Bausteinen in der Transaktion.
func esppdhReload(ctx context.Context, q esppdhQuerier, id string) (d esppdhDevice, err error) {
	if d, err = esppdhScan(q.QueryRow(ctx, esppdhSelect+` WHERE d.id = $1::uuid`, id)); err == nil {
		d.Blocks, err = esppdhBlocksIn(ctx, q, id)
	}
	return d, err
}

// esppdhNewFormula: Der berechnete Wert (falls es einen gibt) bekommt die Formel zu next statt zu d und wird freigegeben oder
// angehalten. Ohne Recht am berechneten Wert errEsppdhCalRight.
func (h *Handler) esppdhNewFormula(ctx context.Context, tx pgx.Tx, d, next esppdhDevice, t esppdh.Template, g esppdhGrants, uid string) error {
	id, _, err := esppdhStateValue(ctx, tx, d.ID)
	if err != nil || id == "" {
		return err
	}
	if !g.Mapping {
		return errEsppdhCalRight
	}
	old, _ := esppdhBase(d, t)
	base, _ := esppdhBase(next, t)
	if err := h.esppdhSaveFormula(ctx, tx, d, t, id, t.Derived.Input, t.Derived.Formula(old, d.storedCorr(t)), t.Derived.Formula(base, next.storedCorr(t)), uid); err != nil {
		return err
	}
	return h.esppdhCalcHold(ctx, tx, next, t)
}

// ── Grundmaß ─────────────────────────────────────────────────

// EsppdhBaseWeb: POST /import/esppdh/{id}/grundmass (esppdh.edit, wie Kalibrieren) – nach einem Umbau des Halters oder einem
// Tippfehler. Neue Firmware braucht es nicht, die Kalibrierung gilt danach nicht mehr.
func (h *Handler) EsppdhBaseWeb(w http.ResponseWriter, r *http.Request) {
	d, t, ok := h.esppdhTplAction(w, r)
	if !ok {
		return
	}
	if !t.Calibrates() {
		http.Error(w, "Dieses Gerät hat kein Grundmaß.", http.StatusConflict)
		return
	}
	_ = r.ParseForm()
	fail := func(msgs ...string) {
		h.esppdhRenderDevice(w, r, d, esppdhFormOf(d), d.Blocks, msgs, 0)
	}
	key := t.Derived.Base
	var val float64
	for _, q := range t.Questions {
		if q.Name() == key {
			v, err := q.Number(r.PostFormValue("base"))
			if err != nil {
				fail(err.Error())
				return
			}
			val = v
		}
	}
	if old, ok := esppdhBase(d, t); ok && old == val {
		fail("Dieses Grundmaß ist schon eingetragen.")
		return
	}
	answers := maps.Clone(d.tplParams(t))
	answers[key] = esppdh.ExactNumber(val)
	if _, msgs := t.Block(d.BoardKey, answers); len(msgs) > 0 {
		fail(msgs...)
		return
	}
	g := h.esppdhGrantsFor(r, d.InfraID)
	err := h.esppdhSetBase(r.Context(), d, t, answers[key], g, getUser(r).ID)
	switch {
	case err == nil:
		h.calcNudge()
		componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("gerät", d.Slug).Float64("grundmaß", val).Msg("grundmaß geändert")
		http.Redirect(w, r, "/import/esppdh/"+d.ID+"?n=base#esp-kal", http.StatusSeeOther)
	case errors.Is(err, errEsppdhCalRight):
		fail("Das Grundmaß steckt auch in einem berechneten Wert. Zum Ändern fehlt das Recht „" + g.MappingLabel + "“ an dieser Anlage.")
	case errors.Is(err, errEsppdhCalMoved):
		fail("Das Gerät wurde gerade geändert. Bitte noch einmal versuchen.")
	case errors.Is(err, errEsppdhFormulaHand), errors.Is(err, errEsppdhFormulaInput), calc.UserError(err):
		fail(err.Error())
	default:
		componentLog("esppdh").Error().Err(err).Str("gerät", d.Slug).Msg("grundmaß speichern")
		fail("Das Grundmaß konnte nicht gespeichert werden. Näheres steht im Server-Protokoll.")
	}
}

// esppdhSetBase speichert das neue Grundmaß und die Formel dazu, zusammen oder gar nicht.
func (h *Handler) esppdhSetBase(ctx context.Context, seen esppdhDevice, t esppdh.Template, base string, g esppdhGrants, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := esppdhLockSame(ctx, tx, seen, t)
	if err != nil {
		return err
	}
	patch, err := json.Marshal(map[string]string{t.Derived.Base: base})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE esppdh_devices SET template_params = template_params || $2::jsonb, limit_state = '', limit_out_at = NULL, updated_at = now()
		WHERE id = $1::uuid`, d.ID, patch); err != nil {
		return err
	}
	next := d
	next.Tpl.Params = maps.Clone(d.Tpl.Params)
	next.Tpl.Params[t.Derived.Base] = base
	if err := h.esppdhNewFormula(ctx, tx, d, next, t, g, uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// esppdhCalView: Karte „Kalibrieren“ der Geräteseite.
type esppdhCalView struct {
	Why      string // warum die Anzeige noch nicht als kalibriert gilt
	NoCal    string // warum gerade nicht kalibriert werden kann (Firmware)
	Now      esppdhCalNow
	Base     string // geltendes Grundmaß bzw. Entwurf nach einem Fehler
	BaseText string // Beschriftung der Angabe
	BaseHelp string
	List     []esppdhCal
	ListErr  bool
	Accuracy string
	Value    string // Entwurf des Felds nach einem Fehler
	Big      bool   // Bestätigung einer großen Abweichung anbieten
}

// esppdhCalNow: die Anzeige im Formular „Kalibrieren“, alle 10 Sekunden frisch. Seen geht beim Kalibrieren mit zurück.
type esppdhCalNow struct{ Text, Seen string }

func esppdhCalNowOf(l esppdhLight) (n esppdhCalNow) {
	if l.Fresh {
		n = esppdhCalNow{l.Value, strconv.FormatFloat(l.Raw, 'f', -1, 64)}
	}
	return n
}

func (h *Handler) esppdhCalCard(r *http.Request, d esppdhDevice, t esppdh.Template, l esppdhLight, sees bool) *esppdhCalView {
	if !t.Calibrates() {
		return nil
	}
	v := &esppdhCalView{Why: esppdhCalWhy(d, t), NoCal: l.NoCal, Now: esppdhCalNowOf(l), Accuracy: t.Derived.Accuracy, Base: d.Tpl.Params[t.Derived.Base]}
	for _, q := range t.Questions {
		if q.Name() == t.Derived.Base {
			v.BaseText, v.BaseHelp = q.Label, q.Help
		}
	}
	if v.NoCal != "" {
		v.Why = v.NoCal
	}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/grundmass") {
		v.Base = strings.TrimSpace(r.PostFormValue("base"))
	}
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
