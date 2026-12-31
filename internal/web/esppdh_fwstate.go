package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/mqttbroker"
	"pdh/internal/modules/calc"
	"pdh/internal/modules/esppdh"
)

// Passt ein Messwert zur gespeicherten Einstellung? Messbereich, Einheit, Messwiderstand oder Impulse je kWh rechnet die Firmware
// ein; am Wert selbst sieht man nicht, mit welchen. Deshalb gilt er nur, wenn das Gerät in derselben Verbindung einen Bau meldet,
// dessen Angaben die gespeicherten sind. Danach richten sich Ampel, Kalibrierung und das Rechenwerk der berechneten Werte.

// esppdhMeasured: was ein Gerät aus einer Vorlage zuletzt gemeldet hat.
type esppdhMeasured struct {
	Tpl    esppdh.Template
	OK     bool // die Vorlage gilt
	Broker bool // der Broker läuft an diesem Server
	Build  string
	fw     mqttbroker.TopicValue
	state  esppdhFW // Bau gegen gespeicherte Angaben
	free   bool     // die Firmware rechnet nichts ein, was sich einstellen lässt
	vals   map[string]mqttbroker.TopicValue
}

// of: ob der Wert v von einer passenden Firmware kommt.
func (m esppdhMeasured) of(v mqttbroker.TopicValue) esppdhFW {
	if m.free {
		return esppdhFWFits
	}
	if m.Build != "" && (v.Session == 0 || v.Session != m.fw.Session) {
		return esppdhFWWait
	}
	return m.state
}

// esppdhMeasuredOf liest je Broker einmal die letzten Werte und dazu die gemeldeten Bauten (gleiche Reihenfolge wie devs). Die
// Geräte brauchen ihre Bausteine.
func (h *Handler) esppdhMeasuredOf(ctx context.Context, devs []esppdhDevice) []esppdhMeasured {
	type broker struct {
		ok   bool
		vals map[string]mqttbroker.TopicValue
	}
	src, cache := h.topics(), map[string]broker{}
	out := make([]esppdhMeasured, len(devs))
	for i, d := range devs {
		m := &out[i]
		if m.Tpl, m.OK = d.template(); !m.OK {
			continue
		}
		b, seen := cache[d.ConnID]
		if !seen {
			if src != nil {
				var list []mqttbroker.TopicValue
				list, b.ok = src.TopicValues(d.ConnID, mqttbroker.CachePrefix)
				b.vals = make(map[string]mqttbroker.TopicValue, len(list))
				for _, v := range list {
					b.vals[v.Topic] = v
				}
			}
			cache[d.ConnID] = b
		}
		m.Broker, m.vals = b.ok, b.vals
		m.fw = b.vals[esppdhTopicPrefix(d.Slug)+"info/firmware"]
		m.Build = strings.TrimSpace(m.fw.Payload)
		m.free = true
		for k := range m.Tpl.Settings(d.tplParams(m.Tpl), nil) {
			m.free = m.free && strings.HasPrefix(k, "_") // Angaben, mit denen nur das PDH rechnet
		}
	}
	built := h.esppdhFirmwareOf(ctx, devs, out)
	for i, d := range devs {
		if m := &out[i]; m.OK {
			m.state = esppdhFWState(d, m.Tpl, m.Build, built[strings.ToLower(m.Build)+d.ID])
		}
	}
	return out
}

// esppdhFirmwareOf: Angaben der Bausteine je Bau und Gerät, das ihn meldet – nur Bauten für genau dieses Gerät.
func (h *Handler) esppdhFirmwareOf(ctx context.Context, devs []esppdhDevice, seen []esppdhMeasured) map[string][]esppdh.Block {
	out := map[string][]esppdh.Block{}
	var ids []string
	owner := map[string]int{} // Bau und Gerät
	for i, m := range seen {
		if m.OK && meterUUIDRe.MatchString(m.Build) {
			ids = append(ids, m.Build)
			owner[strings.ToLower(m.Build)+devs[i].ID] = i
		}
	}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	type old struct {
		id, host, hash string
		dev            int
	}
	var older []old
	rows, err := h.db.Query(ctx, `SELECT id::text, device_id::text, blocks, status, broker_host, config_hash FROM esppdh_builds WHERE id = ANY($1::uuid[])`, ids)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, dev, status string
			var host, hash *string
			var blocks []esppdh.Block
			if err = rows.Scan(&id, &dev, &blocks, &status, &host, &hash); err != nil {
				break
			}
			i, own := owner[id+dev]
			switch {
			case !own:
			case blocks != nil:
				out[id+dev] = blocks
			case status == "ok" && host != nil && hash != nil:
				older = append(older, old{id: id, host: *host, hash: *hash, dev: i})
			}
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
	}
	if err != nil {
		componentLog("esppdh").Error().Err(err).Msg("stand der firmware lesen")
	}
	for _, o := range older {
		if h.esppdhProve(ctx, devs[o.dev], o.id, o.host, o.hash) {
			out[o.id+devs[o.dev].ID] = esppdhBlocksOf(devs[o.dev].Blocks)
		}
	}
	return out
}

// esppdhUnproven: Bau und Stand des Geräts → wann der Nachweis zuletzt scheiterte. Er rechnet die ganze Konfiguration nach.
var esppdhUnproven sync.Map

const esppdhProveEvery = time.Minute

// esppdhProve: Bauten von früher haben ihre Bausteine nicht gemerkt. Ergibt das Gerät von heute dieselbe Prüfsumme, sind es die
// jetzigen; dann werden sie nachgetragen.
func (h *Handler) esppdhProve(ctx context.Context, d esppdhDevice, build, host, hash string) bool {
	if at, ok := esppdhUnproven.Load(build); ok && time.Since(at.(time.Time)) < esppdhProveEvery {
		return false
	}
	if ok, err := h.esppdhFirmwareCurrent(ctx, d, host, hash); !ok || err != nil {
		esppdhUnproven.Store(build, time.Now())
		return false
	}
	esppdhUnproven.Delete(build)
	js, err := json.Marshal(esppdhBlocksOf(d.Blocks))
	if err == nil {
		_, err = h.db.Exec(ctx, `UPDATE esppdh_builds SET blocks = $2 WHERE id = $1::uuid AND blocks IS NULL`, build, js)
	}
	if err != nil {
		componentLog("esppdh").Warn().Err(err).Str("gerät", d.Slug).Msg("bausteine am bau nachtragen")
	}
	return true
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
// brauchen ihre Bausteine.
func (h *Handler) esppdhLights(ctx context.Context, devs []esppdhDevice, now time.Time) map[string]esppdhLight {
	out := map[string]esppdhLight{}
	for i, m := range h.esppdhMeasuredOf(ctx, devs) {
		d := devs[i]
		if !m.OK {
			if d.Tpl.Key != "" {
				out[d.ID] = esppdhLightBroken()
			}
			continue
		}
		topic, stale := esppdhMainTopic(d, m.Tpl)
		v, has := m.vals[topic]
		r := esppdhReading{Broker: m.Broker, Has: has, Text: v.Payload, At: v.At, Stale: stale, Build: m.Build, FW: m.of(v)}
		if m.Tpl.Hourly && (d.Tpl.Min != nil || d.Tpl.Max != nil) {
			r.Hour, r.HourAt, r.HourNote = h.esppdhHour(ctx, d, topic, now)
		}
		out[d.ID] = esppdhLightOf(d, m.Tpl, r, now)
	}
	return out
}

// ── Berechnete Werte ─────────────────────────────────────────

const esppdhFormulaWhy = "Grundmaß oder Korrektur in der Formel passen nicht zum Gerät. Bitte die Formel zurückstellen und neu kalibrieren."

// esppdhCalcGuard ist der Wächter des Rechenwerks (calc.Engine.Guard). In der Messstelle entstünden sonst Werte, denen später
// niemand ansieht, dass sie nicht stimmen. Er merkt sich nichts, sondern sieht bei jedem Lauf nach:
//   - Messwerte eines Geräts aus einer Vorlage gelten nur mit passender Firmware, in jedem berechneten Wert. Gerechnet wird mit
//     dem Wert, der dabei geprüft wurde.
//   - Der berechnete Wert der Vorlage ruht ohne gültige Vorlage, mit falscher Einheit, ohne gültige Kalibrierung und wenn seine
//     Formel andere Zahlen enthält als das Gerät. Eine ganz eigene Formel bleibt davon unberührt.
func (h *Handler) esppdhCalcGuard(ctx context.Context) (g calc.Guard, err error) {
	devs, err := h.esppdhDevices(ctx, ` WHERE COALESCE(d.template_key, '') <> ''`)
	if err != nil || len(devs) == 0 {
		return g, err
	}
	g.Inputs, g.Values = map[string]calc.GuardInput{}, map[string]func(string) string{}
	seen := h.esppdhMeasuredOf(ctx, devs)
	byID, byTopic := map[string]int{}, map[string]int{}
	for i, d := range devs {
		byID[d.ID], byTopic[d.ConnID+"/"+esppdhTopicPrefix(d.Slug)] = i, i
	}

	rows, err := h.db.Query(ctx, `SELECT m.id::text, m.esppdh_device_id::text FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id
		WHERE m.esppdh_device_id IS NOT NULL`)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, dev string
		if err := rows.Scan(&id, &dev); err != nil {
			return g, err
		}
		if i, ok := byID[dev]; ok {
			g.Values[id] = esppdhFormulaGuard(devs[i], seen[i])
		}
	}
	if err := rows.Err(); err != nil {
		return g, err
	}

	rows, err = h.db.Query(ctx, `SELECT m.id::text, m.connection_id::text, m.source_ref FROM import_mappings m
		WHERE starts_with(m.source_ref, $1) AND EXISTS (SELECT 1 FROM calc_inputs i WHERE i.input_mapping_id = m.id)`, mqttbroker.CachePrefix)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, conn, ref string
		if err := rows.Scan(&id, &conn, &ref); err != nil {
			return g, err
		}
		topic, _ := parseMqttSourceRef(ref)
		slug, _, _ := strings.Cut(strings.TrimPrefix(topic, mqttbroker.CachePrefix), "/")
		if i, ok := byTopic[conn+"/"+esppdhTopicPrefix(slug)]; ok {
			if in, ok := seen[i].input(devs[i], ref, topic); ok {
				g.Inputs[id] = in
			}
		}
	}
	return g, rows.Err()
}

// input prüft einen Messwert des Geräts; ok falsch, wenn er nicht vom Baustein der Vorlage kommt oder keine Firmware braucht.
func (m esppdhMeasured) input(d esppdhDevice, ref, topic string) (in calc.GuardInput, ok bool) {
	if !m.OK {
		return calc.GuardInput{Why: esppdhBrokenText}, true
	}
	if m.free || !strings.HasPrefix(topic, m.Tpl.ValueTopic(d.Slug, "")) {
		return in, false
	}
	v, has := m.vals[topic]
	switch why := m.of(v).Why(); {
	case !m.Broker:
		in.Why = "Der Broker läuft an diesem Server nicht."
	case !has:
		in.Why = "Seit dem Start des Brokers ist noch kein Wert angekommen."
	case why != "":
		in.Why = why
	default:
		if in.Value, ok = mqttMappingValue(ref, topic, []byte(v.Payload)); !ok {
			in.Why = "Die Nachricht des Geräts enthält den Wert nicht."
		}
		in.At = v.At
	}
	return in, true
}

// esppdhFormulaGuard: warum der berechnete Wert der Vorlage mit dieser Formel nichts liefern darf.
func esppdhFormulaGuard(d esppdhDevice, m esppdhMeasured) func(string) string {
	return func(formula string) string {
		if !m.OK {
			return esppdhBrokenText
		}
		if m.Tpl.Derived == nil {
			return ""
		}
		spec, err := esppdhCalcOf(d, m.Tpl)
		if err != nil || spec == nil {
			return fmt.Sprintf("Am Gerät fehlt eine Angabe: %v.", err)
		}
		if own, err := regexp.MatchString(spec.Own, formula); err == nil && !own {
			return "" // von Hand
		}
		if why := esppdhHoldWhy(d, m.Tpl); why != "" {
			return why
		}
		if formula != spec.Formula {
			return esppdhFormulaWhy
		}
		return ""
	}
}
