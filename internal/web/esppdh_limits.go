package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/mqttbroker"
	"pdh/internal/modules/calc"
	"pdh/internal/modules/esppdh"
)

// Ampel, Grenzen und Meldung der Geräte aus einer Vorlage. Die Ampel rechnet bei jeder Anzeige neu
// (esppdhLightOf) aus dem letzten Wert am Broker, bei der Stückzahl aus der Menge der letzten Stunde
// der berechneten Messstelle – der Rohstand springt nach einem Neustart auf 0.
//
// Die Meldung („Meldung bei Grenzwert“, ab Werk aus) geht als Nachricht im PDH an die verantwortliche
// Person der Anlage und an die Person, die sie eingeschaltet hat – nie als Ticket, nur wenn die Person
// die Werte an der Anlage sehen darf, höchstens einmal je Stunde und Gerät.

const (
	esppdhLimitEvery  = time.Minute
	esppdhLimitRepeat = time.Hour
	esppdhHourMinutes = 55              // so viele der 61 Minutenwerte braucht eine auswertbare Stunde
	esppdhHourLag     = 5 * time.Minute // so alt darf ihr letzter Wert sein
)

// esppdhLight: Ampel eines Geräts. Symbol und Text sagen dasselbe wie die Farbe.
type esppdhLight struct {
	Key          string // ok | out | unchecked | silent | none | unknown | locked
	Label        string
	Badge, Icon  string
	Name, Value  string // Hauptwert mit Einheit ("" = keiner)
	Hint         string
	Fresh        bool      // aktueller Wert liegt vor
	Raw          float64   // Hauptwert, wie das Gerät ihn sendet (nur bei Fresh)
	Checked, Out bool      // gegen Grenzen geprüft; außerhalb
	At           time.Time // Zeit des geprüften Werts
	Build        string    // Bau, den das Gerät meldet ("" = keiner)
	NoCal        string    // warum sich nicht kalibrieren lässt, solange die Firmware nicht passt ("" = geht)
}

// esppdhFW: ob die Firmware auf dem Gerät zu den gespeicherten Angaben des Bausteins passt.
type esppdhFW int

const (
	esppdhFWUnknown esppdhFW = iota // meldet keinen Bau oder einen, den das PDH nicht mehr kennt
	esppdhFWFits
	esppdhFWOld // mit anderen Angaben gebaut
)

const (
	esppdhFWOldText     = "Das Gerät misst noch mit den alten Einstellungen. Erst Firmware bauen und aufspielen."
	esppdhFWUnknownText = "Das PDH kennt die Firmware auf dem Gerät nicht. Erst Firmware bauen und aufspielen, dann kalibrieren."
)

// esppdhReading: der letzte Hauptwert eines Geräts.
type esppdhReading struct {
	Broker bool // Broker läuft an diesem Server
	Has    bool
	Text   string
	At     time.Time
	Stale  time.Duration // so alt darf er sein
	FW     esppdhFW
	Build  string // gemeldeter Bau

	// Menge der letzten Stunde (nur Vorlagen mit Hourly); HourNote: warum es keine gibt
	Hour     *float64
	HourAt   time.Time // ihr letzter Minutenwert
	HourNote string
}

// esppdhLightHidden: Ampel für Personen ohne Recht auf die Messwerte – sie verrät nichts, was aus dem Wert folgt.
func esppdhLightHidden() esppdhLight {
	return esppdhLight{Key: "hidden", Label: "nicht sichtbar", Badge: "b-gray", Icon: "ti-eye-off", Hint: esppdhNoValuesRight}
}

const esppdhNoValuesRight = "Dir fehlt das Recht auf die Messwerte an dieser Anlage."

func esppdhLightOf(d esppdhDevice, t esppdh.Template, r esppdhReading, now time.Time) esppdhLight {
	l := esppdhLight{Key: "none", Label: "kein Wert", Badge: "b-gray", Icon: "ti-circle-dashed"}
	unit := ""
	for _, v := range t.Values {
		if v.Key == t.Main {
			l.Name, unit = v.Label, v.Unit
		}
	}
	if t.Derived != nil {
		l.Name, unit = t.Derived.Label, t.Derived.Unit
	}
	switch {
	case d.Locked:
		l.Key, l.Label, l.Icon = "locked", "gesperrt", "ti-lock"
		return l
	case !r.Broker:
		l.Key, l.Label, l.Icon, l.Hint = "unknown", "unbekannt", "ti-help-circle", "Der Broker läuft an diesem Server nicht."
		return l
	case !r.Has:
		l.Key, l.Label, l.Badge, l.Icon, l.Hint = "silent", "meldet sich nicht", "b-amber", "ti-plug-x", "Noch kein Wert angekommen."
		return l
	case now.Sub(r.At) > r.Stale:
		l.Key, l.Label, l.Badge, l.Icon, l.Hint = "silent", "meldet sich nicht", "b-amber", "ti-plug-x", "Letzter Wert "+terminalAge(now, r.At)+"."
		return l
	}
	base, hasBase := esppdhBase(d, t)
	val, err := strconv.ParseFloat(strings.TrimSpace(r.Text), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		l.Hint = "Das Gerät meldet keinen gültigen Wert – Anschluss prüfen."
		return l
	}
	if t.Derived != nil && !hasBase {
		l.Hint = "Am Gerät fehlt die Angabe, mit der das PDH rechnet."
		return l
	}
	raw := val
	l.Build = r.Build
	unchecked := func(label, icon, hint string) esppdhLight {
		l.Key, l.Label, l.Badge, l.Icon, l.Hint = "unchecked", label, "b-amber", icon, hint
		return l
	}
	if r.FW == esppdhFWOld { // der Wert stimmt nicht: Messbereich, Einheit oder Messwiderstand sind andere
		l.NoCal = esppdhFWOldText
		return unchecked("Firmware veraltet", "ti-alert-triangle", esppdhFWOldText)
	}
	if why := esppdhUnitWhy(d, t); why != "" {
		return unchecked("Einheit geändert", "ti-alert-triangle", why)
	}
	if t.Derived != nil {
		if val = t.Derived.Value(base, d.corr(t), raw); math.IsNaN(val) || math.IsInf(val, 0) {
			l.Hint = "Aus dem Messwert " + esppdh.GermanNumber(raw) + " lässt sich mit der Rechnung der Vorlage kein Wert bilden."
			return l
		}
	}
	l.Fresh, l.Raw = true, raw
	l.Key, l.Label, l.Badge, l.Icon = "ok", "in Ordnung", "b-green", "ti-circle-check"
	l.Value = strings.TrimSpace(esppdh.GermanNumber(val) + " " + unit)
	if t.Threshold != "" {
		if thr, err := esppdh.ParseLimit(d.Tpl.Params[t.Threshold]); err == nil && thr != nil {
			if val >= *thr {
				l.Label, l.Icon = t.StateOn, "ti-player-play"
			} else {
				l.Label, l.Badge, l.Icon = t.StateOff, "b-gray", "ti-player-stop"
			}
		}
	}
	if t.Calibrates() && r.FW != esppdhFWFits {
		l.NoCal = esppdhFWUnknownText
		return unchecked("Firmware unbekannt", "ti-alert-triangle", esppdhFWUnknownText)
	}
	if why := esppdhCalWhy(d, t); why != "" { // ohne gültige Kalibrierung nie „in Toleranz“ und nie eine Meldung
		return unchecked("nicht kalibriert", "ti-ruler-measure", why)
	}
	if d.Tpl.Min == nil && d.Tpl.Max == nil {
		return l
	}
	check, at := val, r.At
	if t.Hourly {
		if r.Hour == nil { // nie „in Ordnung“: gegen die Grenze wurde nichts geprüft
			l.Key, l.Label, l.Badge, l.Icon, l.Hint = "unchecked", "nicht prüfbar", "b-gray", "ti-help-circle", r.HourNote
			return l
		}
		check, at = *r.Hour, r.HourAt
		l.Hint = esppdh.GermanNumber(check) + " " + t.LimitUnit + " in der letzten Stunde"
	}
	l.Checked, l.At = true, at.Truncate(time.Microsecond) // so genau speichert die Datenbank
	if (d.Tpl.Min != nil && check < *d.Tpl.Min) || (d.Tpl.Max != nil && check > *d.Tpl.Max) {
		l.Out = true
		l.Key, l.Label, l.Badge, l.Icon = "out", "außerhalb", "b-red", "ti-alert-triangle"
		return l
	}
	if t.Threshold == "" {
		l.Label = "in Toleranz"
	}
	return l
}

// esppdhLimitText: die Grenzen in Worten ("" = keine).
func esppdhLimitText(d esppdhDevice, t esppdh.Template) string {
	var out []string
	if d.Tpl.Min != nil {
		out = append(out, "mindestens "+esppdh.ExactNumber(*d.Tpl.Min))
	}
	if d.Tpl.Max != nil {
		out = append(out, "höchstens "+esppdh.ExactNumber(*d.Tpl.Max))
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, ", ") + " " + t.LimitUnit
}

// esppdhMainTopic: Thema des Hauptwerts und wie alt der Wert sein darf.
func esppdhMainTopic(d esppdhDevice, t esppdh.Template) (topic string, stale time.Duration) {
	topic, stale = t.ValueTopic(d.Slug, t.Main), 5*time.Minute
	infos, err := esppdh.Topics(esppdh.Device{Slug: d.Slug, BoardKey: d.BoardKey, CustomBoard: d.CustomBoard, Wired: d.Wired, Blocks: esppdhBlocksOf(d.Blocks)})
	if err != nil {
		return topic, stale
	}
	for _, i := range infos {
		if i.Topic == topic && i.Interval > 0 {
			stale = 3 * i.Interval
		}
	}
	return topic, stale
}

// esppdhLightBroken: Ampel eines Geräts, dessen Vorlage es nicht mehr gibt oder die nicht mehr zu ihrer Grundlage passt
// (nach einem Update). Ohne sie verschwänden Ampel und Meldung wortlos.
func esppdhLightBroken() esppdhLight {
	return esppdhLight{Key: "broken", Label: "Vorlage ungültig", Badge: "b-red", Icon: "ti-template-off", Hint: esppdhBrokenText}
}

const esppdhBrokenText = "Die Vorlage dieses Geräts passt nicht mehr zu dieser Version des PDH. Ampel, Grenzen und Meldung ruhen. Bitte die Vorlage prüfen und das Gerät aus einer gültigen Vorlage neu anlegen."

// esppdhFirmwareOf: Angaben der Bausteine je gemeldetem Bau (Schlüssel: Bau), nur die eigenen des Geräts. builds: Gerät → Bau.
func (h *Handler) esppdhFirmwareOf(ctx context.Context, builds map[string]string) map[string][]esppdh.Block {
	out := map[string][]esppdh.Block{}
	var ids []string
	for _, b := range builds {
		if meterUUIDRe.MatchString(b) {
			ids = append(ids, b)
		}
	}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, device_id::text, blocks FROM esppdh_builds WHERE id = ANY($1::uuid[]) AND blocks IS NOT NULL`, ids)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, dev string
			var blocks []esppdh.Block
			if err = rows.Scan(&id, &dev, &blocks); err != nil {
				break
			}
			if strings.EqualFold(builds[dev], id) {
				out[strings.ToLower(id)] = blocks
			}
		}
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("stand der firmware lesen")
	}
	return out
}

// esppdhFWState vergleicht die Angaben des Bausteins im gemeldeten Bau (built, nil = unbekannt) mit den gespeicherten.
func esppdhFWState(d esppdhDevice, t esppdh.Template, build string, built []esppdh.Block) esppdhFW {
	if built != nil {
		for _, b := range built {
			if b.Kind == t.Kind && b.Nr == 1 && maps.Equal(t.Settings(b.Params, nil), t.Settings(d.tplParams(t), nil)) {
				return esppdhFWFits
			}
		}
		return esppdhFWOld
	}
	// der Bau ist schon aufgeräumt, aber mit ihm wurde bei genau diesen Einstellungen kalibriert
	if c := d.Tpl.Cal; build != "" && c != nil && strings.EqualFold(c.Build, build) && esppdhCalWhy(d, t) == "" {
		return esppdhFWFits
	}
	return esppdhFWUnknown
}

// esppdhLights: Ampel je Gerät aus einer Vorlage (Schlüssel: ID; Geräte ohne Vorlage fehlen). Die Geräte
// brauchen ihre Bausteine. Je Broker ein Abruf.
func (h *Handler) esppdhLights(ctx context.Context, devs []esppdhDevice, now time.Time) map[string]esppdhLight {
	out := map[string]esppdhLight{}
	src := h.topics()
	type broker struct {
		ok   bool
		vals map[string]mqttbroker.TopicValue
	}
	cache := map[string]broker{}
	tpls, builds := make([]esppdh.Template, len(devs)), map[string]string{}
	for i, d := range devs {
		t, ok := d.template()
		if !ok {
			if d.Tpl.Key != "" {
				out[d.ID] = esppdhLightBroken()
			}
			continue
		}
		tpls[i] = t
		b, seen := cache[d.ConnID]
		if !seen && src != nil {
			var list []mqttbroker.TopicValue
			list, b.ok = src.TopicValues(d.ConnID, mqttbroker.CachePrefix)
			b.vals = make(map[string]mqttbroker.TopicValue, len(list))
			for _, v := range list {
				b.vals[v.Topic] = v
			}
			cache[d.ConnID] = b
		}
		if v, ok := b.vals[esppdhTopicPrefix(d.Slug)+"info/firmware"]; ok {
			builds[d.ID] = strings.TrimSpace(v.Payload)
		}
	}
	built := h.esppdhFirmwareOf(ctx, builds)
	for i, d := range devs {
		t, b := tpls[i], cache[d.ConnID]
		if t.Key == "" {
			continue
		}
		topic, stale := esppdhMainTopic(d, t)
		v, has := b.vals[topic]
		id := builds[d.ID]
		r := esppdhReading{Broker: b.ok, Has: has, Text: v.Payload, At: v.At, Stale: stale, Build: id, FW: esppdhFWState(d, t, id, built[strings.ToLower(id)])}
		if t.Hourly && (d.Tpl.Min != nil || d.Tpl.Max != nil) {
			r.Hour, r.HourAt, r.HourNote = h.esppdhHour(ctx, d, topic, now)
		}
		out[d.ID] = esppdhLightOf(d, t, r, now)
	}
	return out
}

// esppdhHour: Zuwachs der letzten 60 Minuten der berechneten Zähler-Messstelle über dem Rohstand des Themas – nur,
// wenn Zuordnung und Messstellen zu diesem Gerät gehören und an seiner Anlage liegen: Nach einem Umzug zählen sie
// für die alte Anlage. nil samt Grund, wenn sie fehlen, woanders liegen oder in der Stunde Werte fehlen.
func (h *Handler) esppdhHour(ctx context.Context, d esppdhDevice, topic string, now time.Time) (*float64, time.Time, string) {
	if h.db == nil {
		return nil, time.Time{}, ""
	}
	var id string
	var own, here bool
	err := h.db.QueryRow(ctx, `SELECT v.id::text, m.esppdh_device_id IS NOT NULL AS own,
			(m.infrastructure_id = $4::uuid AND r.infrastructure_id = $4::uuid AND v.infrastructure_id = $4::uuid) IS TRUE AS here
		FROM import_mappings m
		JOIN energy_meters r ON r.import_mapping_id = m.id AND r.kind = 'counter' AND r.formula = '' AND r.active
		JOIN energy_meters v ON v.formula = '[' || r.meter_key || ']' AND v.kind = 'counter' AND v.active
		WHERE m.connection_id = $1::uuid AND m.source_ref = $2
		  AND (m.esppdh_device_id = $3::uuid OR (m.esppdh_device_id IS NULL AND m.infrastructure_id = $4::uuid))
		ORDER BY own DESC, here DESC, v.created_at, v.id LIMIT 1`, d.ConnID, topic, d.ID, d.InfraID).Scan(&id, &own, &here)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, "Für die Grenze fehlt die Messstelle – unten „Fehlendes ergänzen“."
	}
	if err == nil && !own {
		return nil, time.Time{}, "Die Zuordnung ist noch nicht mit diesem Gerät verbunden – unten „Fehlendes ergänzen“."
	}
	if err == nil && !here {
		return nil, time.Time{}, "Die Messstelle liegt an einer anderen Anlage als das Gerät – ihre Menge zählt hier nicht."
	}
	var n int
	var sum *float64
	var to *time.Time
	if err == nil {
		// genau 60 Minuten bis zum letzten Wert; Zuwachs = letzter minus Anfangswert, nie hochgerechnet und nicht
		// gerundet (numeric: ohne Rechenreste der Gleitkommazahlen); gerundet wird erst die Anzeige
		err = h.db.QueryRow(ctx, `WITH e AS (SELECT max(ts) AS ts FROM energy_values WHERE meter_id = $1::uuid AND ts > $2 AND ts <= $3)
			SELECT e.ts, count(v.ts), (max(v.value::numeric) FILTER (WHERE v.ts = e.ts) - max(v.value::numeric) FILTER (WHERE v.ts = e.ts - interval '60 minutes'))::float8
			FROM e LEFT JOIN energy_values v ON v.meter_id = $1::uuid AND v.ts BETWEEN e.ts - interval '60 minutes' AND e.ts GROUP BY e.ts`,
			id, now.Add(-esppdhHourLag), now).Scan(&to, &n, &sum)
	}
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("menge der letzten stunde lesen")
		return nil, time.Time{}, "Die Menge der letzten Stunde ließ sich nicht lesen."
	}
	if to == nil || sum == nil || n < esppdhHourMinutes {
		return nil, time.Time{}, "Für die letzte Stunde fehlen Werte – geprüft wird wieder nach einer vollen Stunde."
	}
	return sum, *to, ""
}

// ── Grenzen speichern ────────────────────────────────────────

// esppdhLimitForm: Eingaben „Ampel und Meldung“.
type esppdhLimitForm struct {
	Min, Max, Threshold string
	Notify              bool
}

func esppdhLimitFormOf(d esppdhDevice, t esppdh.Template) esppdhLimitForm {
	f := esppdhLimitForm{Notify: d.Tpl.Notify, Threshold: d.Tpl.Params[t.Threshold]}
	if d.Tpl.Min != nil {
		f.Min = esppdh.ExactNumber(*d.Tpl.Min)
	}
	if d.Tpl.Max != nil {
		f.Max = esppdh.ExactNumber(*d.Tpl.Max)
	}
	return f
}

func esppdhLimitFormFrom(r *http.Request, prefix string) esppdhLimitForm {
	g := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	return esppdhLimitForm{Min: g("limit_min"), Max: g("limit_max"), Threshold: g(prefix), Notify: r.PostFormValue("notify") == "on"}
}

// limits liest die Grenzen; Meldungen in Worten.
func (f esppdhLimitForm) limits() (lo, hi *float64, msgs []string) {
	var err error
	if lo, err = esppdh.ParseLimit(f.Min); err != nil {
		msgs = append(msgs, "Untere Grenze: "+err.Error())
	}
	if hi, err = esppdh.ParseLimit(f.Max); err != nil {
		msgs = append(msgs, "Obere Grenze: "+err.Error())
	}
	if lo != nil && hi != nil && *lo >= *hi {
		msgs = append(msgs, "Die untere Grenze muss kleiner sein als die obere.")
	}
	if f.Notify && len(msgs) == 0 && lo == nil && hi == nil {
		msgs = append(msgs, "Für eine Meldung bitte mindestens eine Grenze eintragen.")
	}
	return lo, hi, msgs
}

// esppdhTplAction: gemeinsamer Anfang der Aktionen an einem Gerät aus einer Vorlage.
func (h *Handler) esppdhTplAction(w http.ResponseWriter, r *http.Request) (esppdhDevice, esppdh.Template, bool) {
	id, ok := h.esppdhRecordAction(w, r, permESPEdit)
	if !ok {
		return esppdhDevice{}, esppdh.Template{}, false
	}
	d, err := h.esppdhLoad(r.Context(), id)
	if err != nil {
		h.esppdhLoadFailed(w, r, err)
		return esppdhDevice{}, esppdh.Template{}, false
	}
	t, ok := d.template()
	if !ok {
		http.Error(w, "Dieses Gerät stammt nicht aus einer Vorlage.", http.StatusConflict)
		return esppdhDevice{}, esppdh.Template{}, false
	}
	return d, t, true
}

var errEsppdhThresholdRight = errors.New("schwelle ohne recht")

// EsppdhLimitsWeb: POST /import/esppdh/{id}/grenzen – Grenzen, Meldung und Schwelle (esppdh.edit). Die Schwelle
// steckt auch im berechneten Wert „läuft“; ihn zu ändern braucht dasselbe Recht wie eine Zuordnung.
func (h *Handler) EsppdhLimitsWeb(w http.ResponseWriter, r *http.Request) {
	d, t, ok := h.esppdhTplAction(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	_ = r.ParseForm()
	f := esppdhLimitFormFrom(r, "a_"+t.Threshold)
	lo, hi, msgs := f.limits()
	params := map[string]string{} // nur, was sich ändert
	var thr float64
	changed := false
	for _, q := range t.Questions {
		if t.Threshold == "" || q.Name() != t.Threshold || !r.PostForm.Has("a_"+t.Threshold) {
			continue
		}
		v, err := q.Number(f.Threshold)
		if err != nil {
			msgs = append(msgs, err.Error())
			continue
		}
		thr = v
		old, _ := esppdh.ParseLimit(d.Tpl.Params[t.Threshold])
		changed = old == nil || *old != v
		params[t.Threshold] = esppdh.ExactNumber(v)
	}
	if len(msgs) == 0 {
		var g esppdhGrants
		if changed {
			g = h.esppdhGrantsFor(r, d.InfraID)
		}
		err := h.esppdhSaveLimits(ctx, d, lo, hi, f.Notify, params, changed, thr, g, getUser(r).ID)
		switch {
		case err == nil:
			if changed {
				h.calcNudge()
			}
			componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("gerät", d.Slug).Bool("meldung", f.Notify).Msg("grenzen gespeichert")
			http.Redirect(w, r, "/import/esppdh/"+d.ID+"?n=limits#esp-ampel", http.StatusSeeOther)
			return
		case errors.Is(err, errEsppdhThresholdRight):
			msgs = append(msgs, "Die Schwelle steckt auch in einem berechneten Wert. Zum Ändern fehlt das Recht „"+g.MappingLabel+"“ an dieser Anlage.")
		case errors.Is(err, errEsppdhFormulaHand), errors.Is(err, errEsppdhFormulaInput), calc.UserError(err):
			msgs = append(msgs, err.Error())
		default:
			componentLog("esppdh").Error().Err(err).Str("gerät", d.Slug).Msg("grenzen speichern")
			msgs = append(msgs, "Die Grenzen konnten nicht gespeichert werden. Näheres steht im Server-Protokoll.")
		}
	}
	h.esppdhRenderDeviceWith(w, r, d, esppdhFormOf(d), d.Blocks, msgs, 0, &f)
}

// esppdhSaveLimits: Grenzen und – bei geänderter Schwelle – die neue Fassung des berechneten Werts, zusammen
// oder gar nicht. Der Merker der Meldung beginnt neu.
func (h *Handler) esppdhSaveLimits(ctx context.Context, d esppdhDevice, lo, hi *float64, notify bool, params map[string]string, changed bool, thr float64, g esppdhGrants, uid string) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE esppdh_devices SET limit_min = $2, limit_max = $3, template_params = template_params || $4::jsonb,
			limit_notify_by = CASE WHEN NOT $5 THEN NULL WHEN limit_notify AND limit_notify_by IS NOT NULL THEN limit_notify_by ELSE NULLIF($6, '')::uuid END,
			limit_notify = $5, limit_state = '', limit_out_at = NULL, updated_at = now()
		WHERE id = $1::uuid`, d.ID, lo, hi, raw, notify, uid); err != nil {
		return err
	}
	if changed {
		id, _, err := esppdhStateValue(ctx, tx, d.ID)
		if err != nil {
			return err
		}
		if id != "" {
			if !g.Mapping {
				return errEsppdhThresholdRight
			}
			t, _ := d.template()
			old, perr := esppdh.ParseLimit(d.Tpl.Params[t.Threshold])
			if perr != nil || old == nil {
				return errEsppdhFormulaHand
			}
			if err := h.esppdhSaveFormula(ctx, tx, d, t, id, "STROM", esppdhThresholdFormula(*old), esppdhThresholdFormula(thr), uid); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

var errEsppdhFormulaHand = errors.New("Der berechnete Wert dieses Geräts wurde von Hand geändert oder verschoben. Bitte ihn dort anpassen – das PDH überschreibt ihn nicht.")

var errEsppdhFormulaInput = errors.New("Der berechnete Wert dieses Geräts liest nicht den Messwert dieses Geräts: Der Eingangswert wurde von Hand geändert oder das Gerät nutzt inzwischen einen anderen Broker. Bitte dort den Messwert dieses Geräts als Eingangswert wählen und noch einmal versuchen.")

// esppdhReadsMain: Die Zuordnung src ist der Hauptwert dieses Geräts an seinem Broker.
func esppdhReadsMain(ctx context.Context, q esppdhQuerier, d esppdhDevice, t esppdh.Template, src string) (ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM import_mappings WHERE id = NULLIF($1, '')::uuid AND connection_id = $2::uuid AND source_ref = $3)`,
		src, d.ConnID, t.ValueTopic(d.Slug, t.Main)).Scan(&ok)
	return ok, err
}

// esppdhSaveFormula: neue Fassung des berechneten Werts mit der Formel to; Name, Einheit und Eingangswert (short)
// bleiben. Steht dort nicht mehr from, wurde sie von Hand geändert – dann überschreibt das PDH sie nie.
func (h *Handler) esppdhSaveFormula(ctx context.Context, tx pgx.Tx, d esppdhDevice, t esppdh.Template, id, short, from, to, uid string) error {
	formula, src, err := esppdhFormulaNow(ctx, tx, id, short)
	if err != nil {
		return err
	}
	in := calc.SaveInput{ID: id, Formula: to, Inputs: []calc.InputRef{{Short: short, MappingID: src}}}
	if err := tx.QueryRow(ctx, `SELECT m.name, m.infrastructure_id::text, c.unit, c.decimals, c.max_age_minutes
		FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id WHERE m.id = $1::uuid`, id).
		Scan(&in.Name, &in.InfraID, &in.Unit, &in.Decimals, &in.MaxAgeMinutes); err != nil {
		return err
	}
	if formula != from || in.InfraID != d.InfraID {
		return errEsppdhFormulaHand
	}
	if ok, err := esppdhReadsMain(ctx, tx, d, t, src); err != nil {
		return err
	} else if !ok {
		return errEsppdhFormulaInput
	}
	_, err = h.calcStore().WithTx(tx).Save(ctx, in, uid)
	return err
}

// EsppdhCheckedWeb: POST /import/esppdh/{id}/geprueft – „Der Wert ist plausibel“ (Inbetriebnahme). Nur, wenn
// gerade ein aktueller Wert da ist.
func (h *Handler) EsppdhCheckedWeb(w http.ResponseWriter, r *http.Request) {
	d, _, ok := h.esppdhTplAction(w, r)
	if !ok {
		return
	}
	if !h.esppdhCanSeeValues(r, d.InfraID) {
		h.esppdhRenderDevice(w, r, d, esppdhFormOf(d), d.Blocks, []string{esppdhNoValuesRight + " Bestätigen kann nur, wer den Wert sieht."}, 0)
		return
	}
	if l := h.esppdhLights(r.Context(), []esppdhDevice{d}, time.Now())[d.ID]; !l.Fresh {
		h.esppdhRenderDevice(w, r, d, esppdhFormOf(d), d.Blocks, []string{"Es liegt gerade kein aktueller Wert vor – erst bestätigen, wenn das Gerät misst."}, 0)
		return
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE esppdh_devices SET checked_by = NULLIF($2, '')::uuid, checked_at = now() WHERE id = $1::uuid`, d.ID, getUser(r).ID); err != nil {
		h.esppdhLoadFailed(w, r, err)
		return
	}
	http.Redirect(w, r, "/import/esppdh/"+d.ID+"?n=checked#esp-start", http.StatusSeeOther)
}

// EsppdhCompleteWeb: POST /import/esppdh/{id}/ergaenzen – fehlende Zuordnungen und Messstellen nachtragen.
func (h *Handler) EsppdhCompleteWeb(w http.ResponseWriter, r *http.Request) {
	d, _, ok := h.esppdhTplAction(w, r)
	if !ok {
		return
	}
	made, err := h.esppdhComplete(r.Context(), d.ID, h.esppdhGrantsFor(r, d.InfraID), getUser(r).ID)
	if err != nil {
		h.esppdhRenderDevice(w, r, d, esppdhFormOf(d), d.Blocks, []string{h.esppdhProvisionErr(err, d.Slug)}, 0)
		return
	}
	n := "complete-none"
	if made.any() {
		n = "complete"
		componentLog("esppdh").Info().Str("benutzer", getUser(r).ID).Str("gerät", d.Slug).Msg("zuordnungen und messstellen ergänzt")
	}
	http.Redirect(w, r, "/import/esppdh/"+d.ID+"?n="+n+"#esp-start", http.StatusSeeOther)
}

// esppdhProvisionErr: Meldung zu einem Fehler beim Anlegen von Zuordnungen und Messstellen; nie Datenbanktexte.
func (h *Handler) esppdhProvisionErr(err error, slug string) string {
	if calc.UserError(err) {
		return "Nichts angelegt: " + err.Error()
	}
	componentLog("esppdh").Error().Err(err).Str("gerät", slug).Msg("zuordnungen und messstellen anlegen")
	return "Nichts angelegt – beim Anlegen ist ein Fehler aufgetreten. Näheres steht im Server-Protokoll."
}

// ── Meldung ──────────────────────────────────────────────────

// StartESPPDHLimits: jede Minute die Grenzen der Geräte mit eingeschalteter Meldung prüfen.
func (h *Handler) StartESPPDHLimits(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		t := time.NewTicker(esppdhLimitEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				runCtx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
				if !h.Mirror().On && !h.maintSkip("esppdh-grenzen") {
					h.esppdhLimitTick(runCtx, time.Now())
				}
				cancel()
			}
		}
	}()
}

var esppdhBrokenLogged sync.Map

// esppdhLimitTick: Gemeldet wird, wenn auch ein neuerer Wert außerhalb liegt – ein einzelner Ausreißer meldet nichts,
// derselbe Wert zählt nie zweimal. Kein
// Wert (Gerät schweigt, Broker aus) lässt den Merker stehen.
func (h *Handler) esppdhLimitTick(ctx context.Context, now time.Time) {
	lg := componentLog("esppdh")
	devs, err := h.esppdhDevices(ctx, ` WHERE d.limit_notify AND NOT d.locked AND (d.limit_min IS NOT NULL OR d.limit_max IS NOT NULL)`)
	if err != nil {
		lg.Error().Err(err).Msg("geräte mit meldung lesen")
		return
	}
	lights := h.esppdhLights(ctx, devs, now)
	for _, d := range devs {
		l := lights[d.ID]
		if l.Key == "broken" { // einmal je Start ins Protokoll; sichtbar an Gerät und Startseite
			if _, known := esppdhBrokenLogged.LoadOrStore(d.ID, true); !known {
				lg.Warn().Str("gerät", d.Slug).Str("vorlage", d.Tpl.Key).Msg("vorlage ungültig – grenzen werden nicht geprüft")
			}
		}
		if !l.Checked {
			continue
		}
		next, outAt := d.Tpl.State, d.Tpl.OutAt
		switch {
		case !l.Out:
			next, outAt = "", nil
		case d.Tpl.State == "" || (d.Tpl.State == "out" && outAt == nil):
			next, outAt = "out", &l.At
		case d.Tpl.State == "out" && l.At.After(*outAt) && (d.Tpl.SentAt == nil || now.Sub(*d.Tpl.SentAt) >= esppdhLimitRepeat):
			if err := h.esppdhLimitSend(ctx, d, l, now); err != nil {
				lg.Error().Err(err).Str("gerät", d.Slug).Msg("grenze verletzt, meldung nicht gesendet – neuer versuch im nächsten lauf")
			}
			continue
		}
		if next == d.Tpl.State && outAt == d.Tpl.OutAt {
			continue
		}
		if _, err := h.db.Exec(ctx, `UPDATE esppdh_devices SET limit_state = $9, limit_out_at = $10
			WHERE `+esppdhSameLimits, append(esppdhLimitsRead(d), next, outAt)...); err != nil {
			lg.Error().Err(err).Str("gerät", d.Slug).Msg("merker der meldung schreiben")
		}
	}
}

// esppdhSameLimits: Die Zeile steht noch so da, wie der Lauf sie gelesen hat ($1–$8 aus esppdhLimitsRead). Neue Grenzen
// oder eine neue Schwelle setzen den Merker zurück, ein Umzug oder eine Meldung dazwischen ändert sie ebenfalls – dann
// schreibt und meldet dieser Lauf nichts, der nächste rechnet neu.
const esppdhSameLimits = `id = $1::uuid AND limit_state = $2 AND limit_notify AND NOT locked
			AND limit_min IS NOT DISTINCT FROM $3::float8 AND limit_max IS NOT DISTINCT FROM $4::float8
			AND limit_out_at IS NOT DISTINCT FROM $5::timestamptz AND limit_sent_at IS NOT DISTINCT FROM $6::timestamptz
			AND infrastructure_id = $7::uuid AND limit_notify_by IS NOT DISTINCT FROM NULLIF($8, '')::uuid`

func esppdhLimitsRead(d esppdhDevice) []any {
	return []any{d.ID, d.Tpl.State, d.Tpl.Min, d.Tpl.Max, d.Tpl.OutAt, d.Tpl.SentAt, d.InfraID, d.Tpl.NotifyBy}
}

var errEsppdhNotSent = errors.New("keine Nachricht zugestellt")

// esppdhLimitSend: Der Merker „gesendet“ gilt erst, wenn mindestens eine Nachricht zugestellt ist; bis dahin hält
// er die Zeile fest, damit ein zweiter Lauf nicht dasselbe meldet. Ohne Empfänger bleibt es bei „außerhalb“ –
// die Geräteseite sagt, dass niemand die Meldung bekommt. Merker und Nachrichten stehen in einer Transaktion: Solange
// die Zeile gesperrt ist, braucht der Lauf keine zweite Verbindung, und nach einem Abbruch kommt nichts doppelt.
func (h *Handler) esppdhLimitSend(ctx context.Context, d esppdhDevice, l esppdhLight, now time.Time) error {
	to := h.esppdhLimitRecipients(ctx, d)
	if len(to) == 0 {
		return nil
	}
	d.InfraPath = h.infraPaths(ctx, []string{d.InfraID})[d.InfraID]
	body := h.esppdhLimitMessage(d, l)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE esppdh_devices SET limit_state = 'sent', limit_sent_at = $9
		WHERE `+esppdhSameLimits, append(esppdhLimitsRead(d), now)...)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	type chatMsg struct{ conv, id string }
	var sent []chatMsg
	for _, uid := range to {
		var m chatMsg
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) (err error) { // Sicherungspunkt: ein Fehler trifft nur diese Person
			if m.conv, err = chatDirectIn(ctx, sp, pdhSystemUserID, uid); err == nil {
				m.id, err = chatInsertIn(ctx, sp, m.conv, pdhSystemUserID, body)
			}
			return err
		})
		if err != nil {
			componentLog("esppdh").Error().Err(err).Str("user", uid).Str("gerät", d.Slug).Msg("meldung nicht zugestellt")
			continue
		}
		sent = append(sent, m)
	}
	if len(sent) == 0 {
		return errEsppdhNotSent
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	for _, m := range sent { // gespeichert ist die Nachricht schon; hier nur noch Echtzeit und E-Mail
		h.chatDeliver(ctx, m.conv, m.id, pdhSystemUserID, body)
	}
	h.mailSystemNotify(ctx, to, body)
	return nil
}

func (h *Handler) esppdhLimitMessage(d esppdhDevice, l esppdhLight) string {
	t, _ := d.template()
	val := l.Name + " " + l.Value
	if t.Hourly {
		val = l.Hint
	}
	return fmt.Sprintf("Messgerät „%s“ (%s) ist außerhalb der Grenzen: %s. Erlaubt: %s.\n/infrastructure/%s?tab=esppdh",
		d.Name, d.InfraPath, val, esppdhLimitText(d, t), url.PathEscape(d.InfraID))
}

// esppdhLimitRecipients: verantwortliche Person der Anlage und wer die Meldung eingeschaltet hat – nur aktive
// Personen, die die Werte an der Anlage (noch) sehen dürfen.
func (h *Handler) esppdhLimitRecipients(ctx context.Context, d esppdhDevice) []string {
	rows, err := h.db.Query(ctx, `SELECT DISTINCT u.id::text FROM users u
		WHERE u.active AND NOT u.is_bot AND NOT u.is_system_user
		  AND (u.id = NULLIF($2, '')::uuid OR u.id IN (SELECT responsible_to FROM infrastructure_responsible WHERE infrastructure_id = $1::uuid)) ORDER BY 1`, d.InfraID, d.Tpl.NotifyBy)
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("empfänger der meldung lesen")
		return nil
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("empfänger der meldung lesen")
		return nil
	}
	var out []string
	for _, id := range ids {
		u, err := h.loadPerson(ctx, id)
		if err != nil || u == nil {
			continue
		}
		if h.esppdhCanSeeValues(h.asUser(withAdminActor(ctx, id, ""), u), d.InfraID) {
			out = append(out, id)
		}
	}
	return out
}

// esppdhNames: Namen der Personen, nach dem Alphabet.
func (h *Handler) esppdhNames(ctx context.Context, ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	var out string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(string_agg(n, ', ' ORDER BY n), '') FROM (SELECT `+esppdhNameSQL("u.id")+` AS n FROM users u WHERE u.id::text = ANY($1)) q`, ids).Scan(&out); err != nil {
		componentLog("esppdh").Error().Err(err).Msg("namen der empfänger lesen")
	}
	return out
}

// ── Widget ───────────────────────────────────────────────────

const permESPWidget = permESPView + "|" + permESPEdit + "|" + permESPValues

// loadListESPPDH: Widget „Messgeräte“ – auffällige zuerst, nie mehr als die Seiten: nur Geräte, die auch die Liste
// zeigte (Abteilung der Rolle, Bau-Sperre), und ohne Recht auf die Geräteseite nur mit dem Reiter der Anlage. Wert,
// Ampel und die Reihenfolge danach sieht nur, wer die Werte an der Anlage sehen darf; wer nur Geräte bearbeitet, sieht,
// ob sie verbunden sind.
func loadListESPPDH(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permESPWidget)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	devs, err := h.esppdhDevices(ctx, ` WHERE true`)
	if err != nil {
		return []listItem(nil), err
	}
	type sight struct{ view, page, values bool }
	seen := map[string]sight{}
	allowed, tab := h.scopeAllowedIDs(r, esppdhRef), h.canViewInfra(r)
	var visible []esppdhDevice
	for _, d := range devs {
		if !allowed.OK(d.ID) {
			continue
		}
		s, known := seen[d.InfraID]
		if !known {
			s.view = h.esppdhCanInfra(r, permESPView, d.InfraID)
			s.page = s.view || h.esppdhCanInfra(r, permESPEdit, d.InfraID)
			s.values = s.view || h.esppdhCanInfra(r, permESPValues, d.InfraID)
			seen[d.InfraID] = s
		}
		if s.page || (s.values && tab) {
			visible = append(visible, d)
		}
	}
	infras := make([]string, 0, len(seen))
	for id := range seen {
		infras = append(infras, id)
	}
	paths := h.infraPaths(ctx, infras)
	now := time.Now()
	lights, live := h.esppdhLights(ctx, visible, now), h.esppdhLiveStates(ctx, visible)
	lang := ctxLang(ctx)
	var ranked [3][]listItem
	for _, d := range visible {
		s := seen[d.InfraID]
		it := listItem{Icon: "ti-cpu", Title: d.Name}
		rank := 2
		value := ""
		if l, ok := lights[d.ID]; ok && s.values {
			it.Badge, it.BadgeClass, value = tr(lang, l.Label), l.Badge, l.Value
			switch l.Key {
			case "out", "broken":
				rank = 0
			case "silent", "none", "unchecked":
				rank = 1
			}
		} else {
			l := live[d.ID]
			it.Badge, it.BadgeClass = tr(lang, l.Label), l.Badge
			if l.Key == "silent" {
				rank = 1
			}
		}
		it.Sub = joinSub(value, paths[d.InfraID])
		if s.page {
			it.URL = "/import/esppdh/" + d.ID
		} else {
			it.URL = "/infrastructure/" + d.InfraID + "?tab=esppdh"
		}
		ranked[rank] = append(ranked[rank], it)
	}
	out := append(append(ranked[0], ranked[1]...), ranked[2]...)
	return out[:min(len(out), widgetRows)], nil
}
