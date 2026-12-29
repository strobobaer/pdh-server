// Package masterdata führt doppelte Stammdaten zusammen (0.90.0, „Stammdaten nur einmal“,
// Migration 390): zwei Einträge in „Hersteller & Lieferanten“ (business_partners) oder zwei
// Kostenstellen (cost_centers) werden zu einem. Alle Verweise auf die Dublette werden auf den
// behaltenen Eintrag umgehängt – die Fremdschlüssel liest das Paket aus der Datenbank, damit
// auch künftige Tabellen mitgehen. Festgeschriebene Tabellen (Auslöser trg_pdh_frozen…)
// bleiben unverändert beim alten Eintrag; er wird deshalb nie gelöscht, sondern inaktiv mit
// Verweis merged_into_id auf den behaltenen. Leere Felder des behaltenen Eintrags werden aus der
// Dublette ergänzt. Jede Zusammenführung steht im Protokoll master_data_merges.
package masterdata

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Kind ist die Art der Stammdaten.
type Kind string

const (
	Partner    Kind = "partner"
	CostCenter Kind = "cost_center"
)

func (k Kind) table() string {
	if k == CostCenter {
		return "cost_centers"
	}
	return "business_partners"
}

// Valid meldet, ob die Art bekannt ist.
func (k Kind) Valid() bool { return k == Partner || k == CostCenter }

var (
	ErrSame     = errors.New("Bitte zwei verschiedene Einträge wählen.")
	ErrNotFound = errors.New("Einer der Einträge wurde nicht gefunden.")
	ErrMerged   = errors.New("Einer der Einträge wurde schon zusammengeführt.")
	ErrBlocked  = errors.New("Zusammenführen ist so nicht möglich.")
)

// Entry ist ein Stammdateneintrag, wie ihn Auswahl und Vorschau zeigen.
type Entry struct {
	ID     string `json:"id"`
	Label  string `json:"label"`  // „Name (P-00012)“ bzw. „4711 – Fertigung“
	Active bool   `json:"active"` // inaktive lassen sich zusammenführen, behalten wird aber besser ein aktiver
	Uses   int    `json:"uses"`   // Zahl aller Verweise (für die Empfehlung, welcher bleibt)
}

// Ref ist eine Stelle, die auf einen Eintrag verweist.
type Ref struct {
	Table, Column string
	TypeCol       string // bei Tabellen mit Art und Kennung (z. B. attachments.ref_type)
	TypeVal       string
	Label         string
	Frozen        bool       // festgeschrieben: bleibt beim alten Eintrag
	Unique        [][]string // weitere Spalten je eindeutigem Index, der Column enthält
	UpdatedAt     bool       // Tabelle hat updated_at: beim Umhängen anheben („Inzwischen geändert“ greift)
}

func (r Ref) key() string {
	if r.TypeCol != "" {
		return r.Table + "." + r.Column + "[" + r.TypeVal + "]"
	}
	return r.Table + "." + r.Column
}

// Move ist eine Zeile der Vorschau: so viele Verweise gehen mit.
type Move struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Count   int    `json:"count"`
	Kept    bool   `json:"kept"`    // festgeschrieben, bleibt beim alten Eintrag
	Doubled int    `json:"doubled"` // gibt es am behaltenen Eintrag schon (Verknüpfung fällt weg)
	Added   bool   `json:"added"`   // … und sein Wert wird dort addiert
}

// Preview zeigt vor dem Zusammenführen, was passiert.
type Preview struct {
	Kind     Kind      `json:"kind"`
	Source   Entry     `json:"source"`
	Target   Entry     `json:"target"`
	Moves    []Move    `json:"moves"`
	Fill     []string  `json:"fill"`     // Felder des behaltenen Eintrags, die aus der Dublette ergänzt werden
	Blockers []string  `json:"blockers"` // Gründe, warum es nicht geht
	Total    int       `json:"total"`
	Rates    *RatePlan `json:"rates,omitempty"` // nur Kostenstellen mit Stundensätzen an der Dublette
}

// RatePlan sagt, was aus den Stundensätzen der Dublette wird.
type RatePlan struct {
	Taken         []string `json:"taken"` // „01.01.2026: 40,00 €/h“
	Dropped       []string `json:"dropped"`
	InheritedFrom string   `json:"inherited_from"` // ab hier gilt (weiter) der Satz der Hauptkostenstelle
	Children      []string `json:"children"`       // Unterstellen der Dublette, die ihre geerbten Sätze selbst bekommen
	NewlyRated    []string `json:"newly_rated"`    // Unterstellen, bei denen unbewertete Tage einen Satz bekommen
	droppedIDs    []string
	subs          []subRates
	marker        *time.Time // hier endet der übernommene Satz: wieder der der Hauptkostenstelle
	copies        []rateCopy // bisher geerbte Sätze, die der behaltene Eintrag selbst bekommt
}

type rateCopy struct {
	From time.Time
	Rate string
}

// subRates: was sich an einer Unterstelle ändert.
type subRates struct {
	id      string
	removed []string    // Einträge ohne Betrag, die dem bisher geerbten Satz weichen
	added   []rateEntry // bisher geerbte Sätze
}

type rateEntry struct {
	ID   string
	From time.Time
	Rate *string // nil = ohne Betrag
}

// rateAt: der Satz aus den eigenen Einträgen (nach Datum sortiert) am Tag d; nil = keiner.
func rateAt(list []rateEntry, d time.Time) (rate *string) {
	for _, x := range list {
		if x.From.After(d) {
			break
		}
		rate = x.Rate
	}
	return rate
}

// Result ist das Ergebnis einer Zusammenführung.
type Result struct {
	Preview
	LogID string `json:"log_id"`
}

// Tabellen, in denen eine doppelte Verknüpfung wegfallen darf (der behaltene Eintrag hat sie
// schon). Anderswo verhindert eine Doppelung das Zusammenführen (z. B. gleiche Nummer eines
// Rahmenvertrags bei beiden Lieferanten).
var droppable = map[string]bool{
	"spare_part_suppliers": true, "record_categories": true, "record_field_sets": true, "record_field_values": true,
	"project_budget_firms": true, // der Plan wird vorher addiert (MergeTx)
}

// Verweise über Art und Kennung (ohne Fremdschlüssel) – nur bei Partnern.
var partnerTyped = []Ref{
	{Table: "attachments", Column: "ref_id", TypeCol: "ref_type", TypeVal: "business_partner", Label: "Dateien"},
	{Table: "record_categories", Column: "record_id", TypeCol: "module", TypeVal: "business_partner", Label: "Kategorien (#)"},
	{Table: "record_field_sets", Column: "record_id", TypeCol: "module", TypeVal: "business_partner", Label: "Feldsätze"},
	{Table: "record_field_values", Column: "record_id", TypeCol: "module", TypeVal: "business_partner", Label: "Feldsatz-Werte"},
	{Table: "record_history", Column: "ref_id", TypeCol: "ref_type", TypeVal: "business_partner", Label: "Historie"},
	{Table: "chat_message_links", Column: "ref_id", TypeCol: "ref_type", TypeVal: "business_partner", Label: "Verweise im Chat"},
}

// Beschriftungen der Fremdschlüssel; unbekannte erscheinen als Tabelle.Spalte.
var refLabels = map[string]string{
	"infrastructure.manufacturer_id":       "Anlagen: Hersteller",
	"infrastructure.supplier_id":           "Anlagen: Lieferant",
	"infrastructure.service_partner_id":    "Anlagen: Servicepartner",
	"spare_parts.manufacturer_id":          "Ersatzteile: Hersteller",
	"it_assets.manufacturer_id":            "IT-Geräte: Hersteller",
	"it_assets.supplier_id":                "IT-Geräte: Lieferant",
	"record_external_parties.partner_id":   "Externe an Vorgängen",
	"business_partner_contacts.partner_id": "Ansprechpartner",
	"business_partner_links.partner_id":    "Portale und Links",
	"spare_part_suppliers.partner_id":      "Ersatzteile: Bezugsquellen",
	"infra_obligations.partner_id":         "Prüfpflichten: Prüfer",
	"inventory_scans.supplier_id":          "Lieferschein-Scans",
	"framework_contracts.supplier_id":      "Rahmenverträge",
	"kanban_loops.supplier_id":             "Kanban-Kreise",
	"purchase_orders.supplier_id":          "Bestellungen",
	"gauges.manufacturer_id":               "Messmittel: Hersteller",
	"gauges.calib_partner_id":              "Messmittel: Kalibrierstelle",
	"gauge_calibrations.partner_id":        "Kalibrierungen",
	"gauge_moves.partner_id":               "Messmittel-Bewegungen",
	"tooling_items.manufacturer_id":        "Werkzeuge: Hersteller",
	"tooling_items.supplier_id":            "Werkzeuge: Lieferant",
	"tooling_events.partner_id":            "Werkzeuge: Verlauf (Schärfdienst)",
	"tooling_orders.partner_id":            "Werkzeuge: Sendungen",
	"users.cost_center_id":                 "Benutzer",
	"infrastructure.cost_center_id":        "Anlagen",
	"tickets.cost_center_id":               "Tickets",
	"time_entries.cost_center_id":          "Zeitbuchungen",
	"time_entries.gone_cost_center_id":     "Zeitbuchungen gelöschter IT-Assets",
	"faults.cost_center_id":                "Störungen",
	"maintenance_plans.cost_center_id":     "Wartungspläne",
	"maintenance_tasks.cost_center_id":     "Wartungsaufträge",
	"projects.cost_center_id":              "Projekte",
	"kvp_ideas.cost_center_id":             "KVP-Ideen",
	"cost_activities.cost_center_id":       "Tätigkeiten",
	"bm_issues.cost_center_id":             "Betriebsmittel-Ausgaben",
	"cost_centers.parent_id":               "Unterstellte Kostenstellen",
	"business_partners.merged_into_id":     "Früher zusammengeführte Einträge",
	"project_budget_firms.partner_id":      "Projektbudgets: Plan je Firma",
	"project_budget_costs.partner_id":      "Projektbudgets: Kosten",
	"project_resources.partner_id":         "Projekte: Ressourcen",
	"cost_center_rates.cost_center_id":     "Stundensätze",
	"cost_centers.merged_into_id":          "Früher zusammengeführte Einträge",
}

// refs liest alle Stellen, die auf die Tabelle der Art verweisen.
func refs(ctx context.Context, q pgx.Tx, kind Kind) ([]Ref, error) {
	rows, err := q.Query(ctx, `
		SELECT c.conrelid::regclass::text, a.attname,
		       EXISTS (SELECT 1 FROM pg_trigger t WHERE t.tgrelid = c.conrelid AND NOT t.tgisinternal AND t.tgname LIKE 'trg\_pdh\_frozen%')
		  FROM pg_constraint c
		  JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		 WHERE c.contype = 'f' AND c.confrelid = $1::regclass AND array_length(c.conkey, 1) = 1
		 ORDER BY 1, 2`, kind.table())
	if err != nil {
		return nil, err
	}
	var out []Ref
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.Table, &r.Column, &r.Frozen); err != nil {
			rows.Close()
			return nil, err
		}
		r.Table = strings.TrimPrefix(r.Table, "public.")
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if kind == Partner {
		out = append(out, partnerTyped...)
	}
	for i := range out {
		r := &out[i]
		if r.Label == "" {
			if l, ok := refLabels[r.Table+"."+r.Column]; ok {
				r.Label = l
			} else {
				r.Label = r.Table + "." + r.Column
			}
		}
		u, err := uniqueCols(ctx, q, r.Table, r.Column)
		if err != nil {
			return nil, err
		}
		r.Unique = u
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute
				WHERE attrelid = $1::regclass AND attname = 'updated_at' AND attnum > 0 AND NOT attisdropped)`, r.Table).Scan(&r.UpdatedAt); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// uniqueCols: je eindeutigem Index (ohne Bedingung) der Tabelle, der die Spalte enthält, die
// übrigen Spalten des Index.
func uniqueCols(ctx context.Context, q pgx.Tx, table, column string) ([][]string, error) {
	rows, err := q.Query(ctx, `
		SELECT array_agg(a.attname::text ORDER BY k.ord)
		  FROM pg_index ix
		  CROSS JOIN LATERAL unnest(ix.indkey) WITH ORDINALITY AS k(attnum, ord)
		  JOIN pg_attribute a ON a.attrelid = ix.indrelid AND a.attnum = k.attnum
		 WHERE ix.indrelid = $1::regclass AND ix.indisunique AND ix.indpred IS NULL AND ix.indexprs IS NULL
		 GROUP BY ix.indexrelid`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		var cols []string
		if err := rows.Scan(&cols); err != nil {
			return nil, err
		}
		has := false
		var others []string
		for _, c := range cols {
			if c == column {
				has = true
			} else {
				others = append(others, c)
			}
		}
		if has {
			out = append(out, others)
		}
	}
	return out, rows.Err()
}

func ident(s string) string { return pgx.Identifier{s}.Sanitize() }

// where liefert die Bedingung „verweist auf $n“ samt Art.
func (r Ref) where(alias string, n int) string {
	w := alias + "." + ident(r.Column) + " = $" + fmt.Sprint(n) + "::uuid"
	if r.TypeCol != "" {
		w += " AND " + alias + "." + ident(r.TypeCol) + " = '" + strings.ReplaceAll(r.TypeVal, "'", "''") + "'"
	}
	return w
}

// doubledCond: Zeile s (am alten Eintrag) gibt es am behaltenen Eintrag ($2) schon – über irgendeinen
// eindeutigen Index. Leer, wenn die Tabelle keinen hat.
func (r Ref) doubledCond() string {
	var ors []string
	for _, others := range r.Unique {
		conds := []string{r.where("o", 2)}
		for _, c := range others {
			conds = append(conds, "o."+ident(c)+" IS NOT DISTINCT FROM s."+ident(c))
		}
		ors = append(ors, "EXISTS (SELECT 1 FROM "+ident(r.Table)+" o WHERE "+strings.Join(conds, " AND ")+")")
	}
	return strings.Join(ors, " OR ")
}

// load liest einen Eintrag samt Sperre.
func load(ctx context.Context, q pgx.Tx, kind Kind, id string, lock bool) (Entry, *string, error) {
	var e Entry
	var merged *string
	sql := `SELECT id::text, name || CASE WHEN partner_no <> '' THEN ' (' || partner_no || ')' ELSE '' END, active, merged_into_id::text FROM business_partners WHERE id = $1::uuid`
	if kind == CostCenter {
		sql = `SELECT id::text, number || ' – ' || name, active, merged_into_id::text FROM cost_centers WHERE id = $1::uuid`
	}
	if lock {
		sql += " FOR UPDATE"
	}
	err := q.QueryRow(ctx, sql, id).Scan(&e.ID, &e.Label, &e.Active, &merged)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, nil, ErrNotFound
	}
	return e, merged, err
}

// fillColumns: Felder, die am behaltenen Eintrag ergänzt werden, wenn sie dort leer sind.
var partnerFillText = []string{"short_name", "category", "contact_name", "email", "order_email", "phone", "fax",
	"service_phone", "service_email", "emergency_phone", "support_hotline", "support_hours", "support_phone", "support_email",
	"spare_parts_phone", "spare_parts_email", "website", "portal_url", "address", "street", "postal_code", "city", "country",
	"vat_id", "tax_no", "commercial_register", "creditor_no", "customer_no", "iban", "bic", "bank_name",
	"payment_terms", "delivery_terms", "contract_no", "certificates", "rating"}
var partnerFillNull = []string{"min_order_value", "lead_time_days", "contract_valid_until", "last_evaluation_at"}

// fillList: welche Felder ergänzt würden.
func fillList(ctx context.Context, q pgx.Tx, kind Kind, src, dst string) ([]string, error) {
	var conds []string
	if kind == Partner {
		for _, c := range partnerFillText {
			conds = append(conds, fmt.Sprintf("CASE WHEN d.%[1]s = '' AND s.%[1]s <> '' THEN '%[2]s' END", ident(c), c))
		}
		for _, c := range partnerFillNull {
			conds = append(conds, fmt.Sprintf("CASE WHEN d.%[1]s IS NULL AND s.%[1]s IS NOT NULL THEN '%[2]s' END", ident(c), c))
		}
	} else {
		conds = append(conds, "CASE WHEN d.description = '' AND s.description <> '' THEN 'description' END",
			"CASE WHEN d.responsible_id IS NULL AND s.responsible_id IS NOT NULL THEN 'responsible_id' END",
			"CASE WHEN d.parent_id IS NULL AND s.parent_id IS NOT NULL AND s.parent_id <> d.id THEN 'parent_id' END")
	}
	var out []string
	err := q.QueryRow(ctx, `SELECT array_remove(ARRAY[`+strings.Join(conds, ", ")+`]::text[], NULL)
		FROM `+kind.table()+` s, `+kind.table()+` d WHERE s.id = $1::uuid AND d.id = $2::uuid`, src, dst).Scan(&out)
	return out, err
}

// fieldLabels: Anzeige der ergänzten Felder.
var fieldLabels = map[string]string{
	"short_name": "Kurzname", "category": "Kategorie", "contact_name": "Ansprechpartner", "email": "E-Mail",
	"order_email": "Bestell-E-Mail", "phone": "Telefon", "fax": "Fax", "service_phone": "Service-Telefon",
	"service_email": "Service-E-Mail", "emergency_phone": "Notfall-Telefon", "support_hotline": "Hotline",
	"support_hours": "Supportzeiten", "support_phone": "Support-Telefon", "support_email": "Support-E-Mail",
	"spare_parts_phone": "Ersatzteil-Telefon", "spare_parts_email": "Ersatzteil-E-Mail", "website": "Webseite",
	"portal_url": "Portal", "address": "Anschrift", "street": "Straße", "postal_code": "PLZ", "city": "Ort",
	"country": "Land", "vat_id": "USt-IdNr.", "tax_no": "Steuernummer", "commercial_register": "Handelsregister",
	"creditor_no": "Kreditorennummer", "customer_no": "Kundennummer", "iban": "IBAN", "bic": "BIC", "bank_name": "Bank",
	"payment_terms": "Zahlungsbedingungen", "delivery_terms": "Lieferbedingungen", "contract_no": "Vertragsnummer",
	"certificates": "Zertifikate", "rating": "Bewertung", "min_order_value": "Mindestbestellwert",
	"lead_time_days": "Lieferzeit", "contract_valid_until": "Vertrag gültig bis", "last_evaluation_at": "Letzte Bewertung",
	"description": "Beschreibung", "responsible_id": "Verantwortlich", "parent_id": "Übergeordnete Kostenstelle",
}

// FieldLabel: Anzeigename eines ergänzten Felds.
func FieldLabel(c string) string {
	if l, ok := fieldLabels[c]; ok {
		return l
	}
	return c
}

// PreviewTx berechnet die Vorschau in einer Transaktion (ohne zu sperren).
func PreviewTx(ctx context.Context, q pgx.Tx, kind Kind, src, dst string) (*Preview, error) {
	return preview(ctx, q, kind, src, dst, false)
}

func preview(ctx context.Context, q pgx.Tx, kind Kind, src, dst string, lock bool) (*Preview, error) {
	if !kind.Valid() {
		return nil, ErrNotFound
	}
	if src == "" || dst == "" || strings.EqualFold(src, dst) {
		return nil, ErrSame
	}
	p := &Preview{Kind: kind}
	// Sperre in fester Reihenfolge (gleichzeitige Zusammenführungen über Kreuz)
	first, second := src, dst
	if strings.ToLower(dst) < strings.ToLower(src) {
		first, second = dst, src
	}
	loaded := map[string]Entry{}
	mergedAny := false
	for _, id := range []string{first, second} {
		e, merged, err := load(ctx, q, kind, id, lock)
		if err != nil {
			return nil, err
		}
		if merged != nil {
			mergedAny = true
		}
		loaded[strings.ToLower(id)] = e
	}
	p.Source, p.Target = loaded[strings.ToLower(src)], loaded[strings.ToLower(dst)]
	if mergedAny {
		return nil, ErrMerged
	}
	if lock && kind == CostCenter {
		// Sätze bleiben bis zum Ende, wie ratePlan sie liest. Reihenfolge wie beim Speichern einer
		// Kostenstelle: erst die Zeilen (auch die Unterstellen, die umgehängt werden), dann die Sätze.
		if _, err := q.Exec(ctx, `SELECT 1 FROM cost_centers WHERE parent_id IN ($1::uuid, $2::uuid) ORDER BY id FOR NO KEY UPDATE`, src, dst); err != nil {
			return nil, err
		}
		if _, err := q.Exec(ctx, `LOCK TABLE cost_center_rates IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return nil, err
		}
	}
	if kind == Partner {
		// behalten wird nie ein ausgeblendeter (zum Löschen vorgemerkter) oder gesperrter Eintrag
		var hidden, locked bool
		if err := q.QueryRow(ctx, `SELECT hidden_at IS NOT NULL, locked_at IS NOT NULL FROM business_partners WHERE id = $1::uuid`, dst).Scan(&hidden, &locked); err != nil {
			return nil, err
		}
		if hidden {
			p.Blockers = append(p.Blockers, fmt.Sprintf("„%s“ ist ausgeblendet (zum Löschen vorgemerkt). Bitte einen anderen Eintrag behalten oder ihn erst wiederherstellen.", p.Target.Label))
		}
		if locked {
			p.Blockers = append(p.Blockers, fmt.Sprintf("„%s“ ist gesperrt. Bitte einen anderen Eintrag behalten oder die Sperre erst aufheben.", p.Target.Label))
		}
	}
	rs, err := refs(ctx, q, kind)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		if r.Table == kind.table() && (r.Column == "merged_into_id") {
			continue
		}
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM `+ident(r.Table)+` s WHERE `+r.where("s", 1), src).Scan(&n); err != nil {
			return nil, fmt.Errorf("%s: %w", r.key(), err)
		}
		if n == 0 {
			continue
		}
		m := Move{Key: r.key(), Label: r.Label, Count: n, Kept: r.Frozen, Added: r.Table == "project_budget_firms"}
		if !r.Frozen {
			if c := r.doubledCond(); c != "" {
				if err := q.QueryRow(ctx, `SELECT count(*) FROM `+ident(r.Table)+` s WHERE `+r.where("s", 1)+` AND (`+c+`)`, src, dst).Scan(&m.Doubled); err != nil {
					return nil, fmt.Errorf("%s: %w", r.key(), err)
				}
				if m.Doubled > 0 && !droppable[r.Table] {
					p.Blockers = append(p.Blockers, fmt.Sprintf("%s: %d Einträge gibt es bei „%s“ schon mit denselben Angaben (z. B. gleiche Nummer). Bitte erst dort ändern.", r.Label, m.Doubled, p.Target.Label))
				}
			}
		}
		p.Moves = append(p.Moves, m)
		p.Total += n
	}
	sort.SliceStable(p.Moves, func(i, j int) bool { return p.Moves[i].Label < p.Moves[j].Label })
	fill, err := fillList(ctx, q, kind, src, dst)
	if err != nil {
		return nil, err
	}
	p.Fill = fill
	if kind == CostCenter {
		blocker, err := treeBlocker(ctx, q, p, src, dst)
		if err != nil {
			return nil, err
		}
		if blocker != "" {
			p.Blockers = append(p.Blockers, blocker)
		}
		if p.Rates, err = ratePlan(ctx, q, src, dst); err != nil {
			return nil, fmt.Errorf("Stundensätze: %w", err)
		}
	}
	return p, nil
}

// levelsBelow: wie viele Ebenen id unter ancestor liegt (0 = gar nicht).
func levelsBelow(ctx context.Context, q pgx.Tx, id, ancestor string) (n int, err error) {
	err = q.QueryRow(ctx, `WITH RECURSIVE up AS (
			SELECT parent_id, 1 AS depth FROM cost_centers WHERE id = $1::uuid
			UNION ALL SELECT c.parent_id, u.depth + 1 FROM cost_centers c JOIN up u ON c.id = u.parent_id WHERE u.depth < 50)
		SELECT COALESCE(min(depth), 0) FROM up WHERE parent_id = $2::uuid`, id, ancestor).Scan(&n)
	return n, err
}

// treeBlocker: Lagen im Baum, die nicht zusammengeführt werden. Liegt der behaltene Eintrag mehrere Ebenen
// unter der Dublette, rückte er an deren Stelle und verlöre den geerbten Satz. Ergänzt die leere
// Hauptkostenstelle aus der Dublette eine Stelle, die unter dem behaltenen liegt, entstünde ein Kreis.
func treeBlocker(ctx context.Context, q pgx.Tx, p *Preview, src, dst string) (string, error) {
	n, err := levelsBelow(ctx, q, dst, src)
	if err != nil {
		return "", err
	}
	if n > 1 {
		return fmt.Sprintf("„%s“ liegt mehrere Ebenen unter „%s“. Bitte „%s“ erst direkt umhängen (direkt unter die Dublette oder an eine andere Stelle).",
			p.Target.Label, p.Source.Label, p.Target.Label), nil
	}
	if !slices.Contains(p.Fill, "parent_id") {
		return "", nil
	}
	if n, err = levelsBelow(ctx, q, src, dst); err != nil || n == 0 {
		return "", err
	}
	return fmt.Sprintf("„%s“ liegt mehrere Ebenen unter „%s“, das ergäbe einen Kreis. Bitte „%s“ erst direkt umhängen (an eine andere Stelle).",
		p.Source.Label, p.Target.Label, p.Source.Label), nil
}

// ratePlan entscheidet nach Zeitabschnitten, ohne Buchungen des behaltenen Eintrags umzubewerten. Seine
// Zeit ab dem ersten eigenen Eintrag bleibt. Davor gilt für ihn ab dem ersten Satz seiner Hauptkostenstelle
// deren Satz. Von der Dublette werden daher nur die Sätze von vor beidem übernommen; ein Merker ohne Betrag
// am Beginn des geerbten Abschnitts gibt danach wieder an die Hauptkostenstelle ab. Liegt der behaltene
// Eintrag unter der Dublette, rückt er beim Zusammenführen an ihre Stelle; ihr Satz war dann der geerbte.
// Seine Einträge ohne Betrag zeigten auf sie: in diesen Abschnitten gehen ihre Sätze an ihn über, damit
// jeder bisher bewertete Tag seinen Satz behält.
func ratePlan(ctx context.Context, q pgx.Tx, src, dst string) (*RatePlan, error) {
	var own, inherit *time.Time
	if err := q.QueryRow(ctx, `SELECT
			(SELECT min(valid_from) FROM cost_center_rates WHERE cost_center_id = $2::uuid AND removed_at IS NULL),
			(SELECT min(p.valid_from) FROM cost_centers d JOIN cost_center_rates p ON p.cost_center_id = d.parent_id
			  WHERE d.id = $2::uuid AND d.parent_id <> $1::uuid AND p.removed_at IS NULL AND p.rate IS NOT NULL)`,
		src, dst).Scan(&own, &inherit); err != nil {
		return nil, err
	}
	end := own // bis hierher (ausschließlich) werden Sätze der Dublette übernommen; nil = alle
	gap := inherit != nil && (own == nil || inherit.Before(*own))
	if gap {
		end = inherit
	}
	rows, err := q.Query(ctx, `SELECT id::text, valid_from, rate::text FROM cost_center_rates
		WHERE cost_center_id = $1::uuid AND removed_at IS NULL ORDER BY valid_from`, src)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rateEntry])
	if err != nil {
		return nil, err
	}
	// Abschnitte, in denen der behaltene Eintrag bisher den Satz der Dublette erbte: [Von, Bis)
	type segment struct {
		ID    string
		From  time.Time
		Until *time.Time
	}
	rows, err = q.Query(ctx, `SELECT x.id::text, x.valid_from, (SELECT min(n.valid_from) FROM cost_center_rates n
			WHERE n.cost_center_id = x.cost_center_id AND n.removed_at IS NULL AND n.valid_from > x.valid_from)
		FROM cost_center_rates x JOIN cost_centers d ON d.id = x.cost_center_id
		WHERE d.id = $2::uuid AND d.parent_id = $1::uuid AND x.removed_at IS NULL AND x.rate IS NULL
		ORDER BY x.valid_from`, src, dst)
	if err != nil {
		return nil, err
	}
	segments, err := pgx.CollectRows(rows, pgx.RowToStructByPos[segment])
	if err != nil {
		return nil, err
	}
	label := func(from time.Time, v *string) string {
		if v == nil {
			return from.Format("02.01.2006") + ": Satz der Hauptkostenstelle"
		}
		return from.Format("02.01.2006") + ": " + strings.Replace(*v, ".", ",", 1) + " €/h"
	}
	type entry struct {
		from  time.Time
		label string
	}
	var plan RatePlan
	var taken []entry
	follow := map[string]bool{} // Sätze, die in einem geerbten Abschnitt mitgehen
	for _, seg := range segments {
		var at *rateEntry // Satz der Dublette zu Beginn des Abschnitts
		for i := range list {
			if !list[i].From.After(seg.From) {
				at = &list[i]
			}
		}
		replaced := at != nil && at.Rate != nil
		if replaced { // der Eintrag ohne Betrag weicht dem bisher geerbten Satz
			plan.droppedIDs = append(plan.droppedIDs, seg.ID)
			if at.From.Before(seg.From) {
				plan.copies = append(plan.copies, rateCopy{seg.From, *at.Rate})
				taken = append(taken, entry{seg.From, label(seg.From, at.Rate)})
			}
		}
		for _, x := range list {
			if (x.From.After(seg.From) || (replaced && x.From.Equal(seg.From))) && (seg.Until == nil || x.From.Before(*seg.Until)) {
				follow[x.ID] = true
			}
		}
	}
	inherited := false
	for _, x := range list {
		if end == nil || x.From.Before(*end) || follow[x.ID] {
			taken = append(taken, entry{x.From, label(x.From, x.Rate)})
			continue
		}
		plan.Dropped, plan.droppedIDs = append(plan.Dropped, label(x.From, x.Rate)), append(plan.droppedIDs, x.ID)
		inherited = inherited || (gap && (own == nil || x.From.Before(*own)))
	}
	slices.SortStableFunc(taken, func(a, b entry) int { return a.from.Compare(b.from) })
	for _, x := range taken {
		plan.Taken = append(plan.Taken, x.label)
	}
	if gap && len(plan.Taken) > 0 {
		plan.marker, inherited = inherit, true
	}
	if inherited {
		plan.InheritedFrom = inherit.Format("02.01.2006")
	}
	if err := subPlan(ctx, q, src, dst, list, &plan); err != nil {
		return nil, err
	}
	if len(list) == 0 && len(plan.NewlyRated) == 0 {
		return nil, nil
	}
	return &plan, nil
}

// subPlan: Unterstellen ohne eigenen Satz nehmen den ihrer Hauptkostenstelle (nur eine Ebene). Die der
// Dublette hängen danach am behaltenen Eintrag: Ändert sich dadurch ein bisher bewerteter Tag, bekommen sie
// die bisher geerbten Sätze selbst – alle Abschnitte, nur für Zeiten, in denen sie geerbt haben. Tage, die
// erst durch das Zusammenführen einen Satz bekommen (auch bei Unterstellen des behaltenen), nennt NewlyRated.
func subPlan(ctx context.Context, q pgx.Tx, src, dst string, dup []rateEntry, plan *RatePlan) error {
	rows, err := q.Query(ctx, `SELECT id::text, valid_from, rate::text FROM cost_center_rates
		WHERE cost_center_id = $1::uuid AND removed_at IS NULL ORDER BY valid_from`, dst)
	if err != nil {
		return err
	}
	keep, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rateEntry])
	if err != nil {
		return err
	}
	// die Sätze des behaltenen Eintrags nach dem Zusammenführen (wie MergeTx sie schreibt)
	var after []rateEntry
	for _, x := range slices.Concat(keep, dup) {
		if !slices.Contains(plan.droppedIDs, x.ID) {
			after = append(after, x)
		}
	}
	for _, c := range plan.copies {
		after = append(after, rateEntry{From: c.From, Rate: &c.Rate})
	}
	if plan.marker != nil {
		after = append(after, rateEntry{From: *plan.marker})
	}
	byDate := func(a, b rateEntry) int { return a.From.Compare(b.From) }
	slices.SortStableFunc(after, byDate)

	type center struct {
		ID, Label string
		OfDup     bool
	}
	rows, err = q.Query(ctx, `SELECT id::text, number || ' – ' || name, parent_id = $1::uuid FROM cost_centers
		WHERE parent_id IN ($1::uuid, $2::uuid) AND id NOT IN ($1::uuid, $2::uuid) AND merged_into_id IS NULL
		ORDER BY number, name, id`, src, dst)
	if err != nil {
		return err
	}
	centers, err := pgx.CollectRows(rows, pgx.RowToStructByPos[center])
	if err != nil {
		return err
	}
	for _, c := range centers {
		rows, err := q.Query(ctx, `SELECT id::text, valid_from, rate::text FROM cost_center_rates
			WHERE cost_center_id = $1::uuid AND removed_at IS NULL ORDER BY valid_from`, c.ID)
		if err != nil {
			return err
		}
		own, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rateEntry])
		if err != nil {
			return err
		}
		parent := keep
		if c.OfDup {
			parent = dup
		}
		// an diesen Tagen kann sich ein Satz ändern
		var days []time.Time
		for _, x := range slices.Concat(own, parent, after) {
			days = append(days, x.From)
		}
		slices.SortFunc(days, time.Time.Compare)
		days = slices.CompactFunc(days, time.Time.Equal)
		// compare: ändert sich ein bewerteter Tag, bekommt ein unbewerteter einen Satz (childNew = danach)
		compare := func(childNew []rateEntry) (changed, newly bool) {
			for _, d := range days {
				before := cmp.Or(rateAt(own, d), rateAt(parent, d))
				now := cmp.Or(rateAt(childNew, d), rateAt(after, d))
				if before == nil {
					newly = newly || now != nil
				} else if now == nil || *now != *before {
					changed = true
				}
			}
			return changed, newly
		}
		changed, newly := compare(own)
		var childNew []rateEntry
		if c.OfDup && changed {
			var sub subRates
			sub, childNew = inheritedCopies(c.ID, own, dup, days)
			plan.subs, plan.Children = append(plan.subs, sub), append(plan.Children, c.Label)
			_, newly = compare(childNew)
		}
		if newly {
			plan.NewlyRated = append(plan.NewlyRated, c.Label)
		}
		if childNew != nil { // deren Unterstellen erben die Kopien mit
			below, err := newlyBelow(ctx, q, c.ID, dst, own, childNew)
			if err != nil {
				return err
			}
			plan.NewlyRated = append(plan.NewlyRated, below...)
		}
	}
	return nil
}

// newlyBelow: Unterstellen von parent (nur eine Ebene erbt), bei denen durch dessen neue Einträge bisher
// unbewertete Tage einen Satz bekommen. Bewertete Tage ändern sich nicht: Kopien stehen nur, wo parent
// selbst keinen Satz hatte.
func newlyBelow(ctx context.Context, q pgx.Tx, parent, keep string, before, after []rateEntry) (labels []string, err error) {
	rows, err := q.Query(ctx, `SELECT c.id::text, c.number || ' – ' || c.name, r.id::text, r.valid_from, r.rate::text
		FROM cost_centers c LEFT JOIN cost_center_rates r ON r.cost_center_id = c.id AND r.removed_at IS NULL
		WHERE c.parent_id = $1::uuid AND c.id <> $2::uuid AND c.merged_into_id IS NULL
		ORDER BY c.number, c.name, c.id, r.valid_from`, parent, keep)
	if err != nil {
		return nil, err
	}
	var ids []string
	own, name := map[string][]rateEntry{}, map[string]string{}
	var id, label string
	var rid, rate *string
	var from *time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &label, &rid, &from, &rate}, func() error {
		if _, ok := name[id]; !ok {
			ids, name[id] = append(ids, id), label
		}
		if rid != nil {
			var v *string
			if rate != nil {
				s := *rate
				v = &s
			}
			own[id] = append(own[id], rateEntry{ID: *rid, From: *from, Rate: v})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	for _, id := range ids {
		for _, x := range slices.Concat(own[id], after) { // nur an diesen Tagen kann der Satz beginnen
			if rateAt(own[id], x.From) == nil && rateAt(before, x.From) == nil && rateAt(after, x.From) != nil {
				labels = append(labels, name[id])
				break
			}
		}
	}
	return labels, nil
}

// inheritedCopies: die Sätze der Dublette, soweit die Unterstelle sie geerbt hat (kein eigener Eintrag oder
// einer ohne Betrag), als eigene Einträge; childNew = ihre Einträge danach.
func inheritedCopies(id string, own, dup []rateEntry, days []time.Time) (sub subRates, childNew []rateEntry) {
	sub.id = id
	for _, d := range days {
		i := slices.IndexFunc(own, func(x rateEntry) bool { return x.From.Equal(d) })
		j := slices.IndexFunc(dup, func(x rateEntry) bool { return x.From.Equal(d) })
		inherited := rateAt(own, d) == nil
		var add *rateEntry
		switch {
		case i >= 0 && inherited: // hier beginnt ein Abschnitt ohne Betrag
			if r := rateAt(dup, d); r != nil {
				sub.removed = append(sub.removed, own[i].ID)
				add = &rateEntry{From: d, Rate: r}
			} else {
				childNew = append(childNew, own[i])
			}
		case i >= 0:
			childNew = append(childNew, own[i])
		case inherited && j >= 0 && (dup[j].Rate != nil || rateAt(childNew, d) != nil): // Satzwechsel im Abschnitt
			add = &rateEntry{From: d, Rate: dup[j].Rate}
		}
		if add != nil {
			sub.added, childNew = append(sub.added, *add), append(childNew, *add)
		}
	}
	return sub, childNew
}

// Merge führt src in dst zusammen – alles in einer Transaktion. Die Dublette bleibt inaktiv mit
// Verweis auf dst stehen.
func Merge(ctx context.Context, pool *pgxpool.Pool, kind Kind, src, dst, reason, userID, userName string) (*Result, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit ohne Wirkung
	res, err := MergeTx(ctx, tx, kind, src, dst, reason, userID, userName)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

// MergeTx wie Merge in einer offenen Transaktion (READ COMMITTED).
func MergeTx(ctx context.Context, tx pgx.Tx, kind Kind, src, dst, reason, userID, userName string) (*Result, error) {
	// eine Zusammenführung zur Zeit je Art: Vorschlagslisten und Verweise bleiben eindeutig
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pdh_master_merge:' || $1, 0))`, string(kind)); err != nil {
		return nil, err
	}
	// Auslöser, die neue Verweise auf zusammengeführte Einträge umbiegen: auch an Tabellen
	// späterer Migrationen (legt nur an, was fehlt)
	if _, err := tx.Exec(ctx, `SELECT pdh_master_follow_install()`); err != nil {
		return nil, fmt.Errorf("Auslöser für Verweise: %w", err)
	}
	// Umhängen ist keine fachliche Änderung der Vorgänge: keine Änderungsmeldungen
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_silent', '1', true)`); err != nil {
		return nil, err
	}
	p, err := preview(ctx, tx, kind, src, dst, true)
	if err != nil {
		return nil, err
	}
	if len(p.Blockers) > 0 {
		return &Result{Preview: *p}, fmt.Errorf("%w %s", ErrBlocked, strings.Join(p.Blockers, " "))
	}
	rs, err := refs(ctx, tx, kind)
	if err != nil {
		return nil, err
	}
	if p.Rates != nil && p.Rates.marker != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO cost_center_rates (cost_center_id, valid_from, rate, created_by)
			VALUES ($1::uuid, $2::date, NULL, $3)`, dst, *p.Rates.marker, nullID(userID)); err != nil {
			return nil, fmt.Errorf("Stundensätze: %w", err)
		}
	}
	moved, kept := map[string]int{}, map[string]int{}
	dropped := []json.RawMessage{}

	if kind == CostCenter {
		// Baum: liegt der behaltene Eintrag unter der Dublette, rückt er an ihre Stelle – sonst
		// entstünde ein Kreis, wenn die Unterstellten der Dublette unter ihn wandern.
		if _, err := tx.Exec(ctx, `
			WITH RECURSIVE sub AS (
				SELECT id, 1 AS depth FROM cost_centers WHERE parent_id = $1::uuid
				UNION ALL SELECT c.id, s.depth + 1 FROM cost_centers c JOIN sub s ON c.parent_id = s.id WHERE s.depth < 50)
			UPDATE cost_centers SET parent_id = (SELECT parent_id FROM cost_centers WHERE id = $1::uuid), updated_at = NOW()
			 WHERE id = $2::uuid AND id IN (SELECT id FROM sub)`, src, dst); err != nil {
			return nil, err
		}
	}
	// leere Felder ergänzen (vor dem Umhängen, solange die Dublette noch alles hat)
	if len(p.Fill) > 0 {
		sets := make([]string, 0, len(p.Fill))
		for _, c := range p.Fill {
			sets = append(sets, ident(c)+" = s."+ident(c))
		}
		if _, err := tx.Exec(ctx, `UPDATE `+kind.table()+` d SET `+strings.Join(sets, ", ")+`, updated_at = NOW()
			FROM `+kind.table()+` s WHERE s.id = $1::uuid AND d.id = $2::uuid`, src, dst); err != nil {
			return nil, fmt.Errorf("Felder ergänzen: %w", err)
		}
	}
	if kind == Partner {
		// Art, Prüfdienst und Schärfdienst vereinen
		if _, err := tx.Exec(ctx, `UPDATE business_partners d SET
				kind = CASE WHEN d.kind = s.kind THEN d.kind ELSE 'both' END,
				is_test_service = d.is_test_service OR s.is_test_service,
				is_sharpening_service = d.is_sharpening_service OR s.is_sharpening_service, updated_at = NOW()
			FROM business_partners s WHERE s.id = $1::uuid AND d.id = $2::uuid`, src, dst); err != nil {
			return nil, err
		}
	}
	if kind == Partner {
		// Projektbudgets: haben beide in einem Projekt einen Plan, gilt die Summe; die Zeile der Dublette
		// fällt danach als Doppelung weg. Offene Formulare erkennen die Änderung am neuen Stand.
		if _, err := tx.Exec(ctx, `UPDATE project_budgets SET updated_at = clock_timestamp()
			WHERE project_id IN (SELECT project_id FROM project_budget_firms WHERE partner_id = $1::uuid)`, src); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE project_budget_firms d SET plan = d.plan + s.plan FROM project_budget_firms s
			WHERE s.partner_id = $1::uuid AND d.partner_id = $2::uuid AND d.project_id = s.project_id`, src, dst); err != nil {
			return nil, fmt.Errorf("Projektbudgets: %w", err)
		}
	}
	if p.Rates != nil { // Unterstellen der Dublette: bisher geerbte Sätze als eigene Einträge (subPlan)
		for _, s := range p.Rates.subs {
			// erst entfernen: der Tag des ersetzten Eintrags ist dann frei
			if _, err := tx.Exec(ctx, `UPDATE cost_center_rates SET removed_at = now(), removed_by = $2
				WHERE id = ANY($1::uuid[])`, s.removed, nullID(userID)); err != nil {
				return nil, fmt.Errorf("Stundensätze der Unterstellen: %w", err)
			}
			for _, x := range s.added {
				if _, err := tx.Exec(ctx, `INSERT INTO cost_center_rates (cost_center_id, valid_from, rate, created_by)
					VALUES ($1::uuid, $2::date, $3::text::numeric, $4)`, s.id, x.From, x.Rate, nullID(userID)); err != nil {
					return nil, fmt.Errorf("Stundensätze der Unterstellen: %w", err)
				}
			}
		}
	}
	if p.Rates != nil && len(p.Rates.droppedIDs) > 0 {
		// Stundensätze laut Vorschau (ratePlan): verworfene bleiben als entfernter Verlauf, der Rest wandert mit.
		if _, err := tx.Exec(ctx, `UPDATE cost_center_rates SET removed_at = now(), removed_by = $2
			WHERE id = ANY($1::uuid[])`, p.Rates.droppedIDs, nullID(userID)); err != nil {
			return nil, fmt.Errorf("Stundensätze: %w", err)
		}
	}
	if p.Rates != nil {
		// erst nach dem Entfernen: der Tag des ersetzten Eintrags ist dann frei
		for _, c := range p.Rates.copies {
			if _, err := tx.Exec(ctx, `INSERT INTO cost_center_rates (cost_center_id, valid_from, rate, created_by)
				VALUES ($1::uuid, $2::date, $3::text::numeric, $4)`, dst, c.From, c.Rate, nullID(userID)); err != nil {
				return nil, fmt.Errorf("Stundensätze: %w", err)
			}
		}
	}
	for _, r := range rs {
		if r.Table == kind.table() && r.Column == "merged_into_id" {
			// früher in die Dublette zusammengeführte Einträge zeigen jetzt auf den behaltenen
			if _, err := tx.Exec(ctx, `UPDATE `+kind.table()+` SET merged_into_id = $2::uuid WHERE merged_into_id = $1::uuid`, src, dst); err != nil {
				return nil, err
			}
			continue
		}
		if r.Frozen {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+ident(r.Table)+` s WHERE `+r.where("s", 1), src).Scan(&n); err != nil {
				return nil, err
			}
			if n > 0 {
				kept[r.key()] = n
			}
			continue
		}
		if c := r.doubledCond(); c != "" && droppable[r.Table] {
			rows, err := tx.Query(ctx, `DELETE FROM `+ident(r.Table)+` s WHERE `+r.where("s", 1)+` AND (`+c+`) RETURNING to_jsonb(s)`, src, dst)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", r.key(), err)
			}
			for rows.Next() {
				var j json.RawMessage
				if err := rows.Scan(&j); err != nil {
					rows.Close()
					return nil, err
				}
				dropped = append(dropped, json.RawMessage(fmt.Sprintf(`{"table":%q,"row":%s}`, r.Table, j)))
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
		set := ident(r.Column) + ` = $2::uuid`
		if r.UpdatedAt {
			set += `, updated_at = NOW()`
		}
		tag, err := tx.Exec(ctx, `UPDATE `+ident(r.Table)+` s SET `+set+` WHERE `+r.where("s", 1), src, dst)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.key(), err)
		}
		if n := int(tag.RowsAffected()); n > 0 {
			moved[r.key()] = n
		}
	}
	// Dublette: inaktiv, Verweis auf den behaltenen Eintrag
	if _, err := tx.Exec(ctx, `UPDATE `+kind.table()+` SET active = false, merged_into_id = $2::uuid, merged_at = NOW(), updated_at = NOW() WHERE id = $1::uuid`, src, dst); err != nil {
		return nil, err
	}
	if kind == Partner {
		msg := "Zusammengeführt: „" + p.Source.Label + "“ ist jetzt dieser Eintrag."
		if reason != "" {
			msg += " Grund: " + reason
		}
		if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, created_by, message)
			VALUES ('business_partner', $1::uuid, 'merge', $2, $3), ('business_partner', $4::uuid, 'merge', $2, $5)`,
			dst, nullID(userID), msg, src, "Zusammengeführt in „"+p.Target.Label+"“."); err != nil {
			return nil, err
		}
	}
	mj, _ := json.Marshal(moved)
	kj, _ := json.Marshal(kept)
	dj, _ := json.Marshal(dropped)
	fj, _ := json.Marshal(p.Fill)
	var logID string
	if err := tx.QueryRow(ctx, `INSERT INTO master_data_merges
			(kind, source_id, source_label, target_id, target_label, moved, kept, dropped, filled, reason, created_by, created_by_name)
		VALUES ($1, $2::uuid, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id::text`,
		string(kind), src, p.Source.Label, dst, p.Target.Label, mj, kj, dj, fj, reason, nullID(userID), userName).Scan(&logID); err != nil {
		return nil, err
	}
	return &Result{Preview: *p, LogID: logID}, nil
}

func nullID(s string) any {
	if s == "" {
		return nil
	}
	return s
}
