package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/modules/calc"
	"pdh/internal/modules/energie"
	"pdh/internal/modules/esppdh"
)

// ESPPDH-Vorlagen: ein Gerät samt Zuordnungen, berechnetem Wert und Messstellen in einem Schritt
// anlegen (esppdhCreateTpl) und später Fehlendes ergänzen (esppdhProvision). Den Assistenten
// zeichnet esppdh_wizard.go, Ampel und Grenzen stehen in esppdh_limits.go.
//
// Zähler und Stückzahl beginnen nach einem Neustart des Geräts bei 0. Je Zählwert entstehen
// deshalb zwei Messstellen: der Rohstand (Quelle) und darüber eine berechnete Zähler-Messstelle
// [ROHSTAND], die nur Zuwächse zählt (energie.evalMinute). Ausgewertet wird nur die zweite.
//
// Neue Messstellen legt energie.Store.Create an; vorhandene ändert die Vorlage nie.

// esppdhQuerier: Pool oder Transaktion.
type esppdhQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// esppdhTpl: was ein Gerät von seiner Vorlage weiß, dazu Grenzen und Meldung (Migration 565).
type esppdhTpl struct {
	Key                     string
	Version                 int
	Params                  map[string]string
	Min, Max                *float64 // Grenzen des Hauptwerts, nil = keine
	Notify                  bool
	NotifyBy, NotifyName    string
	State                   string     // '' | out | sent (Merker der Meldung)
	SentAt, OutAt           *time.Time // zuletzt gemeldet; Zeit des ersten Werts außerhalb (Migration 566)
	SafetyName, CheckedName string     // wer den Hinweis bzw. den plausiblen Wert bestätigt hat
	SafetyAt, CheckedAt     *time.Time
	Cal                     *esppdhCal // letzte Kalibrierung, nil = keine (esppdh_calibrate.go)

	Own        *esppdh.Own // eigene Vorlage in der Fassung des Geräts, nil = mitgeliefert (esppdh_own.go)
	OwnVersion int         // ihre neueste freigegebene Fassung
}

func esppdhNameSQL(col string) string {
	return `COALESCE((SELECT COALESCE(NULLIF(TRIM(COALESCE(x.first_name, '') || ' ' || COALESCE(x.last_name, '')), ''), x.username)
			FROM users x WHERE x.id = ` + col + `), '')`
}

// esppdhTplCols: Spalten zu esppdhTpl, in der Reihenfolge von esppdhScan.
var esppdhTplCols = `d.template_key, d.template_version, d.template_params, d.limit_min, d.limit_max, d.limit_notify,
		COALESCE(d.limit_notify_by::text, ''), ` + esppdhNameSQL("d.limit_notify_by") + `, d.limit_state, d.limit_sent_at, d.limit_out_at,
		` + esppdhNameSQL("d.safety_by") + `, d.safety_at, ` + esppdhNameSQL("d.checked_by") + `, d.checked_at, ` + esppdhCalSQL + `,
		(SELECT v.body FROM esppdh_templates o JOIN esppdh_template_versions v ON v.template_id = o.id AND v.version = d.template_version WHERE o.key = d.template_key),
		COALESCE((SELECT o.version FROM esppdh_templates o WHERE o.key = d.template_key), 0)`

// template: Vorlage des Geräts; ok falsch = ohne Vorlage angelegt oder die Vorlage gibt es nicht mehr.
func (d esppdhDevice) template() (esppdh.Template, bool) {
	if d.Tpl.Key == "" {
		return esppdh.Template{}, false
	}
	if d.Tpl.Own != nil {
		t, msgs := d.Tpl.Own.Compose(d.Tpl.Key, d.Tpl.Version)
		return t.For(d.tplParams(t)), len(msgs) == 0
	}
	t, ok := esppdh.TemplateByKey(d.Tpl.Key)
	return t.For(d.tplParams(t)), ok
}

// tplParams: die Felder des Bausteins der Vorlage, wie sie am Gerät stehen – auch nach einer Änderung von Hand.
// Fehlt der Baustein, gelten die Angaben aus dem Assistenten.
func (d esppdhDevice) tplParams(t esppdh.Template) map[string]string {
	for _, b := range d.Blocks {
		if b.Kind == t.Kind && b.Nr == 1 {
			return b.Params
		}
	}
	return d.Tpl.Params
}

// ── Zuordnungen und Messstellen ──────────────────────────────

// esppdhGrants: was die Person an der Anlage anlegen darf, dazu die Namen der Rechte.
type esppdhGrants struct {
	InfraID                  string // Anlage, für die sie gelten
	Mapping, Meter           bool
	MappingLabel, MeterLabel string
}

func (h *Handler) esppdhGrantsFor(r *http.Request, infraID string) esppdhGrants {
	g := esppdhGrants{
		InfraID:      infraID,
		Mapping:      h.canConnectionWrite(r, "import") && h.assetGuardFor(r, "import.write")(infraID),
		Meter:        h.energyCanInfra(r, permEnergyEdit, infraID),
		MappingLabel: "import.write", MeterLabel: permEnergyEdit,
	}
	if h.db == nil {
		return g
	}
	for key, dst := range map[string]*string{"import.write": &g.MappingLabel, permEnergyEdit: &g.MeterLabel} {
		_ = h.db.QueryRow(r.Context(), `SELECT label FROM permissions WHERE key = $1`, key).Scan(dst)
	}
	return g
}

// esppdhPart: ein Teil, den die Vorlage zum Gerät anlegt.
type esppdhPart struct {
	Kind  string // Zuordnung | Berechneter Wert | Messstelle
	Name  string
	Sub   string // Thema, Formel oder Messstellen-ID
	State string // new (wird angelegt) | have (vorhanden) | missing (Recht fehlt)
	Why   string
	Link  bool // vorhanden, aber noch nicht mit dem Gerät verbunden; „Fehlendes ergänzen“ holt es nach
}

// esppdhMade: was esppdhProvision geändert hat (Anstöße erst nach dem Commit).
type esppdhMade struct{ Mapping, Calc, Meter, Link int }

func (m esppdhMade) any() bool { return m.Mapping+m.Calc+m.Meter+m.Link > 0 }

// esppdhMapping: Zuordnung des Themas – an der Anlage des Geräts oder von der Vorlage für dieses
// Gerät angelegt (nach einem Umzug des Geräts). own: schon mit dem Gerät verbunden.
func esppdhMapping(ctx context.Context, q esppdhQuerier, d esppdhDevice, topic string) (id, infra string, own bool, err error) {
	err = q.QueryRow(ctx, `SELECT id::text, infrastructure_id::text, esppdh_device_id IS NOT NULL FROM import_mappings
		WHERE connection_id = $1::uuid AND source_ref = $2
		  AND (infrastructure_id = $3::uuid OR esppdh_device_id = NULLIF($4, '')::uuid)
		ORDER BY COALESCE(esppdh_device_id = NULLIF($4, '')::uuid, FALSE) DESC, esppdh_device_id IS NULL DESC, created_at, id LIMIT 1`, d.ConnID, topic, d.InfraID, d.ID).Scan(&id, &infra, &own)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	return id, infra, own, err
}

// esppdhMovedWhy: Das Gerät ist umgezogen, sein Teil an der bisherigen Anlage geblieben ("" = gleiche Anlage).
func esppdhMovedWhy(d esppdhDevice, infra string) string {
	if infra == d.InfraID {
		return ""
	}
	return "Liegt noch an der bisherigen Anlage des Geräts. Alte und neue Werte stehen dort – das PDH verschiebt sie nicht von selbst."
}

// esppdhMeterOf: vorhandene Messstelle über der Zuordnung bzw. mit der Formel (eingeschaltete zuerst).
// unit: ihre Einheit, solange sie nicht umrechnet (Faktor 1), sonst leer.
func esppdhMeterOf(ctx context.Context, q esppdhQuerier, mapID, formula, kind string) (id, key, infra, unit string, active bool, err error) {
	err = q.QueryRow(ctx, `SELECT id::text, meter_key, COALESCE(infrastructure_id::text, ''), CASE WHEN factor = 1 THEN unit ELSE '' END, active FROM energy_meters
		WHERE kind = $3 AND formula = $2 AND ($1 = '' OR import_mapping_id = NULLIF($1, '')::uuid)
		ORDER BY active DESC, created_at, id LIMIT 1`, mapID, formula, kind).Scan(&id, &key, &infra, &unit, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", "", false, nil
	}
	return id, key, infra, unit, active, err
}

// esppdhMeterKey: Vorschlag für die Messstellen-ID.
func esppdhMeterKey(slug, value string, raw bool) string {
	k := "ESP-" + strings.ToUpper(slug+"-"+value)
	if raw {
		k += "-ROH"
	}
	return k
}

// esppdhThresholdFormula: „läuft“ ab der Schwelle.
func esppdhThresholdFormula(threshold float64) string {
	return "WENN(STROM >= " + esppdh.ExactNumber(threshold) + "; 1; 0)"
}

// esppdhCalc: der berechnete Wert, den eine Vorlage über dem Hauptwert anlegt.
type esppdhCalc struct {
	Name, Short, Formula, Unit string
	Decimals                   int
	Own                        string // so sehen unveränderte Formeln der Vorlage aus (regulärer Ausdruck)
	Changed                    string // Hinweis, wenn eine übernommene Formel angepasst wird
}

// esppdhCalcOf: berechneter Wert zu Vorlage und Angaben des Geräts (nil = keiner).
func esppdhCalcOf(d esppdhDevice, t esppdh.Template) (*esppdhCalc, error) {
	switch {
	case t.Derived != nil:
		base, ok := esppdhBase(d, t)
		if !ok {
			return nil, errors.New("das Grundmaß fehlt")
		}
		if t.Derived.Calc != "" { // eigene Vorlage: die Formel gilt wörtlich
			return &esppdhCalc{Name: d.Name + " – " + t.Derived.Label, Short: t.Derived.Input, Formula: t.Derived.Calc, Unit: t.Derived.Unit, Decimals: t.Derived.Decimals,
				Own: "^" + regexp.QuoteMeta(t.Derived.Calc) + "$", Changed: "Der vorhandene Wert bekommt die Rechnung der Vorlage."}, nil
		}
		return &esppdhCalc{Name: d.Name + " – " + t.Derived.Label, Short: t.Derived.Input, Formula: t.Derived.Formula(base, d.storedCorr(t)),
			Unit: t.Derived.Unit, Decimals: t.Derived.Decimals, Own: `^-?[0-9,]+ - ` + t.Derived.Input + `$`,
			Changed: "Der vorhandene Wert bekommt das neue Grundmaß. Bitte neu kalibrieren."}, nil
	case t.Threshold != "":
		thr, err := esppdh.ParseLimit(d.Tpl.Params[t.Threshold])
		if err != nil || thr == nil {
			return nil, errors.New("die Schwelle fehlt")
		}
		return &esppdhCalc{Name: d.Name + " – " + t.StateOn, Short: "STROM", Formula: esppdhThresholdFormula(*thr),
			Own: `^WENN\(STROM >= [0-9,]+; 1; 0\)$`, Changed: "Der vorhandene Wert bekommt die neue Schwelle."}, nil
	}
	return nil, nil
}

// esppdhProvision stellt fest, welche Zuordnungen und Messstellen der Vorlage es zum Gerät gibt, und
// legt mit tx die fehlenden an, soweit das Recht reicht. Ohne tx (nil) schreibt es nichts –
// die Übersicht im Assistenten und auf der Geräteseite. Vorhandenes wird genutzt, nie geändert.
func (h *Handler) esppdhProvision(ctx context.Context, tx pgx.Tx, d esppdhDevice, t esppdh.Template, g esppdhGrants, uid string) ([]esppdhPart, esppdhMade, error) {
	var parts []esppdhPart
	var made esppdhMade
	var q esppdhQuerier = h.db
	if tx != nil {
		q = tx
	}
	t = t.For(d.tplParams(t))
	missing := func(label string) string {
		return "Dafür fehlt das Recht „" + label + "“ an dieser Anlage. Wer es hat, kann es später ergänzen."
	}
	meter := func(m energie.Meter, mapID, base string) (key string, err error) {
		p := esppdhPart{Kind: "Messstelle", Name: m.Name}
		id, infra, unit, active := "", "", "", true
		if mapID != "" || m.Formula != "" { // ohne Quelle gibt es auch noch keine Messstelle dazu
			if id, key, infra, unit, active, err = esppdhMeterOf(ctx, q, mapID, m.Formula, m.Kind); err != nil {
				return "", err
			}
		}
		switch {
		case id != "":
			p.State, p.Sub, p.Why = "have", key, esppdhMovedWhy(d, infra)
			if unit != "" && unit != m.Unit { // am Baustein eine andere Einheit gewählt
				p.Why = "Die Messstelle steht auf „" + unit + "“, das Gerät sendet „" + m.Unit + "“. Bitte die Einheit der Messstelle anpassen und die Grenzen prüfen."
			}
			if !active {
				p.Why = "Die Messstelle ist ausgeschaltet."
			}
		case !g.Meter:
			p.State, p.Why = "missing", missing(g.MeterLabel)
		case tx == nil:
			p.State, p.Sub, key = "new", base, base
		case mapID == "" && m.Formula == "":
			p.State, p.Why = "missing", "Es fehlt die Zuordnung, aus der die Messstelle liest."
		default:
			m.InfraID, m.SourceID, m.Factor, m.Active = d.InfraID, mapID, 1, true
			st := h.energyStore().WithTx(tx)
			for i := 1; ; i++ {
				m.Key = base
				if i > 1 {
					m.Key = fmt.Sprintf("%s-%d", base, i)
				}
				if err = st.Create(ctx, &m, uid); !errors.Is(err, energie.ErrKeyTaken) || i == 20 {
					break
				}
			}
			if err != nil {
				return "", err
			}
			if _, err := tx.Exec(ctx, `UPDATE energy_meters SET esppdh_device_id = $2::uuid WHERE id = $1::uuid`, m.ID, d.ID); err != nil {
				return "", err
			}
			made.Meter++
			p.State, p.Sub, key = "new", m.Key, m.Key
		}
		parts = append(parts, p)
		return key, nil
	}

	mainMap := ""
	for _, v := range t.Values {
		topic := t.ValueTopic(d.Slug, v.Key)
		p := esppdhPart{Kind: "Zuordnung", Name: d.Name + " – " + v.Label, Sub: topic}
		mapID, mapInfra, own, err := esppdhMapping(ctx, q, d, topic)
		if err != nil {
			return nil, made, err
		}
		switch {
		case mapID != "":
			p.State, p.Why = "have", esppdhMovedWhy(d, mapInfra)
			switch { // verbunden gehört sie zum Gerät: nach einem Umzug findet es sie wieder
			case own:
			case !g.Mapping:
				p.Why = "Noch nicht mit dem Gerät verbunden. " + missing(g.MappingLabel)
			case tx == nil:
				p.Link, p.Why = true, "Wird mit dem Gerät verbunden."
			default:
				if _, err := tx.Exec(ctx, `UPDATE import_mappings SET esppdh_device_id = $2::uuid WHERE id = $1::uuid AND esppdh_device_id IS NULL`, mapID, d.ID); err != nil {
					return nil, made, err
				}
				made.Link++
			}
		case !g.Mapping:
			p.State, p.Why = "missing", missing(g.MappingLabel)
		case tx == nil:
			p.State = "new"
			var twice bool
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM import_mappings WHERE connection_id = $1::uuid AND source_ref = $2)`, d.ConnID, topic).Scan(&twice); err != nil {
				return nil, made, err
			}
			if twice {
				p.Why = "Dieses Thema ist schon an einer anderen Anlage zugeordnet, z. B. von einem gelöschten Gerät mit derselben Kennung. Beide bekommen dann dieselben Werte – besser eine andere Kennung nehmen."
			}
		default:
			if err := tx.QueryRow(ctx, `INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, created_by, esppdh_device_id)
				VALUES ($1::uuid, $2, $3::uuid, $4, $5, NULLIF($6, '')::uuid, $7::uuid) RETURNING id::text`,
				d.ConnID, topic, d.InfraID, p.Name, "Aus der ESPPDH-Vorlage „"+t.Name+"“", uid, d.ID).Scan(&mapID); err != nil {
				return nil, made, err
			}
			made.Mapping++
			p.State = "new"
		}
		parts = append(parts, p)
		if v.Key == t.Main {
			mainMap = mapID
		}
		noSource := p.State == "missing" // ohne Zuordnung auch keine Messstelle
		switch {
		case v.Meter == esppdh.MeterNone:
		case noSource:
			parts = append(parts, esppdhPart{Kind: "Messstelle", Name: p.Name, State: "missing", Why: "Es fehlt die Zuordnung, aus der die Messstelle liest."})
		case v.Meter == esppdh.MeterInstant:
			if _, err := meter(energie.Meter{Name: p.Name, Kind: energie.KindInstant, Unit: v.Unit}, mapID, esppdhMeterKey(d.Slug, v.Key, false)); err != nil {
				return nil, made, err
			}
		case v.Meter == esppdh.MeterCounter:
			raw, err := meter(energie.Meter{Name: p.Name + " (Rohstand des Geräts)", Kind: energie.KindCounter, Unit: v.Unit}, mapID, esppdhMeterKey(d.Slug, v.Key, true))
			if err != nil {
				return nil, made, err
			}
			if raw == "" {
				parts = append(parts, esppdhPart{Kind: "Messstelle", Name: p.Name, State: "missing", Why: missing(g.MeterLabel)})
				break
			}
			if _, err := meter(energie.Meter{Name: p.Name, Kind: energie.KindCounter, Unit: v.Unit, Formula: "[" + raw + "]"}, "", esppdhMeterKey(d.Slug, v.Key, false)); err != nil {
				return nil, made, err
			}
		}
	}

	spec, err := esppdhCalcOf(d, t)
	if err != nil {
		return nil, made, err
	}
	if spec != nil {
		p := esppdhPart{Kind: "Berechneter Wert", Name: spec.Name}
		formula := spec.Formula
		id, infra, err := esppdhStateValue(ctx, q, d.ID)
		if err != nil {
			return nil, made, err
		}
		old, orphan := formula, false
		if id == "" && mainMap != "" { // Rest eines gelöschten Geräts mit derselben Kennung
			if id, old, err = esppdhOrphanState(ctx, q, d.InfraID, mainMap, *spec); err != nil {
				return nil, made, err
			}
			infra, orphan = d.InfraID, id != ""
			if orphan && tx != nil && g.Mapping {
				if _, err := tx.Exec(ctx, `UPDATE import_mappings SET esppdh_device_id = $2::uuid WHERE id = $1::uuid`, id, d.ID); err != nil {
					return nil, made, err
				}
				made.Link++
				if old != formula {
					if err := h.esppdhSaveFormula(ctx, tx, d, t, id, spec.Short, old, formula, uid); err != nil {
						return nil, made, err
					}
					made.Calc++
				}
			}
		}
		p.Sub, p.Link = formula, orphan && tx == nil && g.Mapping
		switch {
		case orphan && !g.Mapping:
			p.State, p.Why = "missing", missing(g.MappingLabel)
		case id != "" && old != formula:
			p.State, p.Why = "have", spec.Changed
		case id != "":
			p.State, p.Why = "have", esppdhMovedWhy(d, infra)
			if t.Derived != nil && !orphan {
				now, src, err := esppdhFormulaNow(ctx, q, id, spec.Short)
				if err != nil {
					return nil, made, err
				}
				reads, err := esppdhReadsMain(ctx, q, d, t, src)
				if err != nil {
					return nil, made, err
				}
				switch hold := esppdhHoldWhy(d, t); {
				case now == formula && !reads:
					p.Why = errEsppdhFormulaInput.Error()
				case now == formula && hold != "":
					p.Why = strings.TrimSpace(p.Why + " Angehalten, liefert keinen Wert: " + hold)
				case now != formula:
					p.Sub, p.Why = now, "Die Formel wurde von Hand geändert. Die Ampel rechnet weiter mit Grundmaß und Korrektur des Geräts, kalibrieren geht so nicht."
					if !t.Calibrates() {
						p.Why = "Die Formel wurde von Hand geändert. Die Ampel rechnet weiter mit der Rechnung der Vorlage."
					}
				}
			}
		case !g.Mapping:
			p.State, p.Why = "missing", missing(g.MappingLabel)
		case tx == nil:
			p.State = "new"
			if t.Calibrates() {
				p.Why = "Liefert erst nach dem Kalibrieren einen Wert, die Messstelle dazu auch."
			}
		case mainMap == "":
			p.State, p.Why = "missing", "Es fehlt die Zuordnung, aus der gerechnet wird."
		default:
			age := 5
			res, err := h.calcStore().WithTx(tx).Save(ctx, calc.SaveInput{Name: p.Name, InfraID: d.InfraID, Unit: spec.Unit, Decimals: spec.Decimals, MaxAgeMinutes: &age, Formula: formula,
				Inputs: []calc.InputRef{{Short: spec.Short, MappingID: mainMap}}}, uid)
			if err != nil {
				return nil, made, err
			}
			if _, err := tx.Exec(ctx, `UPDATE import_mappings SET esppdh_device_id = $2::uuid WHERE id = $1::uuid`, res.ID, d.ID); err != nil {
				return nil, made, err
			}
			made.Calc++
			p.State, id = "new", res.ID
		}
		parts = append(parts, p)
		if t.Derived != nil { // die Messstelle liest den berechneten Wert, nie den Rohwert
			if p.State == "missing" {
				parts = append(parts, esppdhPart{Kind: "Messstelle", Name: p.Name, State: "missing", Why: "Es fehlt der berechnete Wert, aus dem die Messstelle liest."})
			} else if _, err := meter(energie.Meter{Name: p.Name, Kind: energie.KindInstant, Unit: spec.Unit}, id, esppdhMeterKey(d.Slug, t.Derived.Key, false)); err != nil {
				return nil, made, err
			}
		}
	}
	if tx != nil {
		if err := h.esppdhCalcHold(ctx, tx, d, t); err != nil {
			return nil, made, err
		}
	}
	return parts, made, nil
}

// esppdhStateValue: der berechnete Wert („läuft“, „Plattenstärke“), den die Vorlage zum Gerät angelegt hat ("" = keiner).
func esppdhStateValue(ctx context.Context, q esppdhQuerier, devID string) (id, infra string, err error) {
	if devID == "" {
		return "", "", nil
	}
	err = q.QueryRow(ctx, `SELECT m.id::text, m.infrastructure_id::text FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id
		WHERE m.esppdh_device_id = $1::uuid ORDER BY m.created_at, m.id LIMIT 1`, devID).Scan(&id, &infra)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return id, infra, err
}

// esppdhFormulaNow: geltende Formel eines berechneten Werts und die Zuordnung hinter ihrem Eingangswert short.
func esppdhFormulaNow(ctx context.Context, q esppdhQuerier, id, short string) (formula, src string, err error) {
	err = q.QueryRow(ctx, `SELECT v.formula, COALESCE(i.input_mapping_id::text, '') FROM calc_versions v
		LEFT JOIN calc_inputs i ON i.version_id = v.id AND i.short_name = $2
		WHERE v.mapping_id = $1::uuid ORDER BY v.valid_from DESC, v.created_at DESC LIMIT 1`, id, short).Scan(&formula, &src)
	return formula, src, err
}

// esppdhOrphanState: berechneter Wert über derselben Zuordnung, der zu keinem Gerät mehr gehört, samt seiner
// geltenden Formel ("" = keiner). Nur unveränderte Formeln der Vorlage; die gleiche zuerst.
func esppdhOrphanState(ctx context.Context, q esppdhQuerier, infraID, mapID string, spec esppdhCalc) (id, old string, err error) {
	err = q.QueryRow(ctx, `SELECT m.id::text, v.formula FROM import_mappings m JOIN calc_values c ON c.mapping_id = m.id
		CROSS JOIN LATERAL (SELECT id, formula FROM calc_versions WHERE mapping_id = m.id ORDER BY valid_from DESC, created_at DESC LIMIT 1) v
		JOIN calc_inputs i ON i.version_id = v.id AND i.short_name = $4 AND i.input_mapping_id = $2::uuid
		WHERE m.infrastructure_id = $1::uuid AND m.esppdh_device_id IS NULL AND v.formula ~ $5
		ORDER BY v.formula = $3 DESC, m.created_at, m.id LIMIT 1`, infraID, mapID, spec.Formula, spec.Short, spec.Own).Scan(&id, &old)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return id, old, err
}

// ── Anlegen ──────────────────────────────────────────────────

var errEsppdhTokenUsed = errors.New("Dieses Gerät ist schon angelegt.")

// esppdhByToken: das Gerät, das ein Durchlauf des Assistenten schon angelegt hat – nur für dieselbe Person.
func (h *Handler) esppdhByToken(ctx context.Context, token, uid string) (id string, err error) {
	var by string
	err = h.db.QueryRow(ctx, `SELECT id::text, COALESCE(created_by::text, '') FROM esppdh_devices WHERE create_token = $1::uuid`, token).Scan(&id, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err == nil && by != uid {
		return "", errEsppdhTokenUsed
	}
	return id, err
}

// esppdhCreateTpl legt ein Gerät aus der Vorlage an: Gerät, Baustein, Zuordnungen, berechneter Wert und
// Messstellen – alles oder nichts, in einer Transaktion. token macht den Aufruf einmalig: Hat ihn ein
// früherer oder gleichzeitiger Aufruf schon ausgeführt, kommt dessen Gerät zurück (again).
func (h *Handler) esppdhCreateTpl(ctx context.Context, d esppdhDevice, t esppdh.Template, g esppdhGrants, mqttPW, apPW, uid, token string) (id string, again bool, err error) {
	if id, err := h.esppdhByToken(ctx, token, uid); err != nil || id != "" {
		return id, id != "", err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	made, id, err := h.esppdhCreateTplTx(ctx, tx, d, t, g, mqttPW, apPW, uid, token)
	if err == nil && h.esppdhTplHook != nil {
		err = h.esppdhTplHook()
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		if networkDup(err) { // gleichzeitiges zweites Absenden: der andere Aufruf hat gewonnen
			if other, terr := h.esppdhByToken(ctx, token, uid); terr == nil && other != "" {
				return other, true, nil
			}
		}
		return "", false, err
	}
	h.esppdhAfterProvision(d.ConnID, made)
	return id, false, nil
}

func (h *Handler) esppdhCreateTplTx(ctx context.Context, tx pgx.Tx, d esppdhDevice, t esppdh.Template, g esppdhGrants, mqttPW, apPW, uid, token string) (esppdhMade, string, error) {
	id, err := h.esppdhInsertIn(ctx, tx, d, mqttPW, apPW, uid)
	if err != nil {
		return esppdhMade{}, "", err
	}
	d.ID = id
	params, err := json.Marshal(d.Tpl.Params)
	if err != nil {
		return esppdhMade{}, "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE esppdh_devices SET template_key = $2, template_version = $3, template_params = $4, limit_min = $5, limit_max = $6,
			limit_notify = $7, limit_notify_by = CASE WHEN $7 THEN NULLIF($8, '')::uuid END, safety_by = NULLIF($8, '')::uuid, safety_at = now(), create_token = $9::uuid
		WHERE id = $1::uuid`, id, t.Key, t.Version, params, d.Tpl.Min, d.Tpl.Max, d.Tpl.Notify, uid, token); err != nil {
		return esppdhMade{}, "", err
	}
	for pos, b := range d.Blocks {
		raw, err := json.Marshal(b.Params)
		if err != nil {
			return esppdhMade{}, "", err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO esppdh_blocks (device_id, position, kind, nr, params) VALUES ($1::uuid, $2, $3, $4, $5)`, id, pos, b.Kind, b.Nr, raw); err != nil {
			return esppdhMade{}, "", err
		}
	}
	_, made, err := h.esppdhProvision(ctx, tx, d, t, g, uid)
	return made, id, err
}

// esppdhAfterProvision: Anstöße nach dem Commit – die Verbindung nimmt neue Themen auf, das Rechenwerk
// den neuen Wert.
func (h *Handler) esppdhAfterProvision(connID string, made esppdhMade) {
	if made.Mapping > 0 && h.mqttBrokers != nil {
		h.reconcileMqttConsumer(connID)
	}
	if made.Calc > 0 {
		h.calcNudge()
	}
}

// esppdhComplete ergänzt fehlende Zuordnungen und Messstellen eines Geräts aus einer Vorlage. Die Sperre
// der Gerätezeile hält gleichzeitige Aufrufe auseinander.
func (h *Handler) esppdhComplete(ctx context.Context, id string, g esppdhGrants, uid string) (esppdhMade, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return esppdhMade{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM esppdh_devices WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return esppdhMade{}, err
	}
	d, err := esppdhScan(tx.QueryRow(ctx, esppdhSelect+` WHERE d.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return esppdhMade{}, errEsppdhNotFound
	}
	if err != nil {
		return esppdhMade{}, err
	}
	if d.Blocks, err = esppdhBlocksIn(ctx, tx, id); err != nil {
		return esppdhMade{}, err
	}
	t, ok := d.template()
	if !ok || (g.InfraID != "" && g.InfraID != d.InfraID) { // inzwischen umgezogen: die Rechte gelten dort nicht
		return esppdhMade{}, errEsppdhNotFound
	}
	_, made, err := h.esppdhProvision(ctx, tx, d, t, g, uid)
	if err != nil {
		return esppdhMade{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return esppdhMade{}, err
	}
	h.esppdhAfterProvision(d.ConnID, made)
	return made, nil
}
