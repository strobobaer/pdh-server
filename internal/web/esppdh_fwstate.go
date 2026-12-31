package web

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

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

// esppdhMeasuredOf liest je Gerät die letzten Werte und dazu die gemeldeten Bauten (gleiche Reihenfolge wie devs). Die
// Geräte brauchen ihre Bausteine.
func (h *Handler) esppdhMeasuredOf(ctx context.Context, devs []esppdhDevice) []esppdhMeasured {
	src := h.topics()
	out := make([]esppdhMeasured, len(devs))
	for i, d := range devs {
		m := &out[i]
		if m.Tpl, m.OK = d.template(); !m.OK {
			continue
		}
		m.vals = map[string]mqttbroker.TopicValue{}
		if src != nil {
			var list []mqttbroker.TopicValue
			list, m.Broker = src.TopicValues(d.ConnID, esppdhTopicPrefix(d.Slug))
			for _, v := range list {
				m.vals[v.Topic] = v
			}
		}
		m.fw = m.vals[esppdhTopicPrefix(d.Slug)+"info/firmware"]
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

// esppdhCalcMapping: berechneter Wert einer Vorlage oder Zuordnung eines Gerätethemas, mit der gerechnet wird.
type esppdhCalcMapping struct {
	id, conn, ref, dev string
	calc, block        bool
}

// place: Verbindung und Kennung des Geräts aus dem Thema.
func (m esppdhCalcMapping) place() string {
	slug, _, _ := strings.Cut(strings.TrimPrefix(m.ref, mqttbroker.CachePrefix), "/")
	return m.conn + "/" + slug
}

// esppdhCalcGuard ist der Wächter des Rechenwerks (calc.Engine.Guard). In der Messstelle entstünden sonst Werte, denen später
// niemand ansieht, dass sie nicht stimmen. Er merkt sich nichts, sondern sieht bei jedem Lauf nach:
//   - Messwerte eines Geräts aus einer Vorlage gelten nur mit passender Firmware, in jedem berechneten Wert. Gerechnet wird mit
//     dem Wert, der dabei geprüft wurde.
//   - Der berechnete Wert der Vorlage ruht ohne gültige Vorlage, mit falscher Einheit, ohne gültige Kalibrierung und wenn seine
//     Formel andere Zahlen enthält als das Gerät. Eine ganz eigene Formel bleibt davon unberührt.
//   - Geschrieben wird nur, wenn die Einstellungen dann noch dieselben sind (Still).
//
// Alles andere am Gerät geht ihn nichts an: Andere Themen rechnen weiter, auch mit ungültiger Vorlage.
func (h *Handler) esppdhCalcGuard(ctx context.Context) (g calc.Guard, err error) {
	var list []esppdhCalcMapping
	var owners, places []string
	// block: das Thema gehört zu einem Baustein, für den die Vorlage Zuordnungen angelegt hat
	rows, err := h.db.Query(ctx, `SELECT m.id::text, COALESCE(m.connection_id::text, ''), m.source_ref, COALESCE(m.esppdh_device_id::text, ''), c.mapping_id IS NOT NULL,
			EXISTS (SELECT 1 FROM import_mappings o WHERE o.esppdh_device_id IS NOT NULL AND o.connection_id = m.connection_id AND starts_with(o.source_ref, $1)
				AND split_part(o.source_ref, '/', 2) = split_part(m.source_ref, '/', 2) AND split_part(o.source_ref, '/', 3) = split_part(m.source_ref, '/', 3))
		FROM import_mappings m LEFT JOIN calc_values c ON c.mapping_id = m.id
		WHERE (c.mapping_id IS NOT NULL AND m.esppdh_device_id IS NOT NULL)
			OR (c.mapping_id IS NULL AND starts_with(m.source_ref, $1) AND EXISTS (SELECT 1 FROM calc_inputs i WHERE i.input_mapping_id = m.id))`, mqttbroker.CachePrefix)
	if err != nil {
		return g, err
	}
	defer rows.Close()
	for rows.Next() {
		var m esppdhCalcMapping
		if err := rows.Scan(&m.id, &m.conn, &m.ref, &m.dev, &m.calc, &m.block); err != nil {
			return g, err
		}
		if m.calc {
			owners = append(owners, m.dev)
		} else {
			places = append(places, m.place())
		}
		list = append(list, m)
	}
	if err := rows.Err(); err != nil || len(list) == 0 {
		return g, err
	}

	// erst der Stand, dann die Geräte: Eine Änderung dazwischen fällt beim Schreiben auf
	stand, err := esppdhCalcStand(ctx, h.db, `COALESCE(d.template_key, '') <> '' AND (d.id::text = ANY($1::text[]) OR d.connection_id::text || '/' || d.slug = ANY($2::text[]))`, owners, places)
	if err != nil || len(stand) == 0 {
		return g, err
	}
	devs, err := h.esppdhDevices(ctx, ` WHERE d.id::text = ANY($1::text[])`, slices.Collect(maps.Keys(stand)))
	if err != nil {
		return g, err
	}
	seen := h.esppdhMeasuredOf(ctx, devs)
	byID, byPlace := map[string]int{}, map[string]int{}
	for i, d := range devs {
		byID[d.ID], byPlace[d.ConnID+"/"+d.Slug] = i, i
	}
	g.Inputs, g.Values, g.Keys = map[string]calc.GuardInput{}, map[string]func(string) string{}, map[string]string{}
	for _, m := range list {
		if m.calc {
			if i, ok := byID[m.dev]; ok {
				g.Values[m.id], g.Keys[m.id] = esppdhFormulaGuard(devs[i], seen[i]), devs[i].ID
			}
			continue
		}
		if i, ok := byPlace[m.place()]; ok {
			topic, _ := parseMqttSourceRef(m.ref)
			if in, ok := seen[i].input(devs[i], m.ref, topic, m.block); ok {
				g.Inputs[m.id], g.Keys[m.id] = in, devs[i].ID
			}
		}
	}
	g.Still = func(ctx context.Context, tx pgx.Tx, ids []string) (bool, error) {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM esppdh_devices WHERE id::text = ANY($1::text[]) ORDER BY id FOR SHARE`, ids); err != nil {
			return false, err
		}
		now, err := esppdhCalcStand(ctx, tx, `d.id::text = ANY($1::text[])`, ids)
		for _, id := range ids {
			if now[id] == "" || now[id] != stand[id] {
				return false, err
			}
		}
		return err == nil, err
	}
	return g, nil
}

// esppdhCalcStand: Prüfsumme der Angaben je Gerät, von denen seine berechneten Werte abhängen.
func esppdhCalcStand(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, where string, args ...any) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT d.id::text, md5(concat_ws('|', d.connection_id, d.slug, d.template_key, d.template_version, d.template_params,
			(SELECT k.id FROM esppdh_calibrations k WHERE k.device_id = d.id ORDER BY k.created_at DESC, k.id DESC LIMIT 1),
			(SELECT string_agg(concat_ws(' ', b.kind, b.nr, b.params), '|' ORDER BY b.kind, b.nr) FROM esppdh_blocks b WHERE b.device_id = d.id)))
		FROM esppdh_devices d WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, sum string
		if err := rows.Scan(&id, &sum); err != nil {
			return nil, err
		}
		out[id] = sum
	}
	return out, rows.Err()
}

// input prüft einen Messwert des Geräts; ok falsch, wenn er nicht vom Baustein der Vorlage kommt oder keine Firmware braucht.
// block: die Vorlage hat für diesen Baustein Zuordnungen angelegt – das zählt, wenn sie selbst ihn nicht mehr nennt.
func (m esppdhMeasured) input(d esppdhDevice, ref, topic string, block bool) (in calc.GuardInput, ok bool) {
	own := m.Tpl.Kind != "" && strings.HasPrefix(topic, m.Tpl.ValueTopic(d.Slug, ""))
	if !m.OK {
		return calc.GuardInput{Why: esppdhBrokenText}, own || m.Tpl.Kind == "" && block
	}
	if m.free || !own {
		return in, false
	}
	v, has := m.vals[topic]
	text, whole := v.Content()
	switch why := m.of(v).Why(); {
	case !m.Broker:
		in.Why = "Der Broker läuft an diesem Server nicht."
	case !has:
		in.Why = "Seit dem Start des Brokers ist noch kein Wert angekommen."
	case why != "":
		in.Why = why
	case !whole:
		in.Why = "Die Nachricht des Geräts ist zu lang."
	default:
		if in.Value, ok = mqttMappingValue(ref, topic, []byte(text)); !ok {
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
