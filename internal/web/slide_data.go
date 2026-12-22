package web

// Datenobjekte frei gestalteter Folien (Designer Paket 2, 0.82.350): Live-Objekte (Vorgangsliste, Statistik, Plan,
// Aufgaben, Projektband) und Messwerte. Die Zeichenfläche liefert nur Ort, Größe und Einstellungen; die Daten kommen
// hier – mit denselben Rechten und derselben Abteilungsgrenze wie bei ganzen Datenfolien (terminalPermittedInfra).
// Der Browser entscheidet nichts: was der Betrachter nicht sehen darf, fehlt in slides.json ganz.

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// slideValueJSON: ein Messwert einer Folie, fertig für die Anzeige.
type slideValueJSON struct {
	Label string `json:"label"`           // Beschriftung (eigene oder Name der Quelle)
	Text  string `json:"text"`            // formatierter Wert, deutsches Komma
	Unit  string `json:"unit,omitempty"`  // Einheit
	State string `json:"state"`           // ok | warn | crit | stale
	Age   string `json:"age,omitempty"`   // Alter der Messung („vor 5 Min.“)
	Where string `json:"where,omitempty"` // Anlage, falls bekannt
}

// slideNumText: Zahl mit deutschem Komma und fester Stellenzahl.
func slideNumText(f float64, decimals int) string {
	if decimals < 0 {
		decimals = 0
	}
	if decimals > 6 {
		decimals = 6
	}
	return strings.Replace(strconv.FormatFloat(f, 'f', decimals, 64), ".", ",", 1)
}

// slideValueState: Zustand eines Wertes gegen die Schwellen. dir „above“ (Vorgabe): ab Schwelle ist es schlecht;
// „below“: bis zur Schwelle. Eine zu alte Messung (stale_min) geht vor.
func slideValueState(f float64, spec protocol.ValueSpec, at, now time.Time) string {
	if spec.StaleMin > 0 && !at.IsZero() && now.Sub(at) > time.Duration(spec.StaleMin)*time.Minute {
		return "stale"
	}
	below := spec.Dir == "below"
	hit := func(limit *float64) bool {
		if limit == nil {
			return false
		}
		if below {
			return f <= *limit
		}
		return f >= *limit
	}
	switch {
	case hit(spec.Crit):
		return "crit"
	case hit(spec.Warn):
		return "warn"
	}
	return "ok"
}

// slideValueRaw: Rohdaten einer Quelle ohne Rechteprüfung.
type slideValueRaw struct {
	Infra, Name, Unit, Text string
	Num                     float64
	HasNum                  bool
	At                      time.Time
}

// slideValueSource liest die Quelle eines Messwerts. found=false: gibt es nicht (oder ohne Wert).
func (h *Handler) slideValueSource(ctx context.Context, spec protocol.ValueSpec) (raw slideValueRaw, found bool, perm string, err error) {
	switch spec.Src {
	case protocol.ValueSrcMeter:
		perm = "energy.view"
		var infra *string
		var last *float64
		var at *time.Time
		err = h.db.QueryRow(ctx, `SELECT infrastructure_id::text, name, COALESCE(unit, ''), last_value::float8, last_at
			FROM energy_meters WHERE id = $1::uuid AND active`, spec.Ref).Scan(&infra, &raw.Name, &raw.Unit, &last, &at)
		if err == pgx.ErrNoRows {
			return raw, false, perm, nil
		}
		if err != nil {
			return raw, false, perm, err
		}
		if infra != nil {
			raw.Infra = *infra
		}
		if last == nil {
			return raw, false, perm, nil
		}
		raw.Num, raw.HasNum = *last, true
		if at != nil {
			raw.At = *at
		}
		return raw, true, perm, nil
	case protocol.ValueSrcMeasure:
		perm = "infrastructure.view"
		raw.Infra = spec.Ref
		var num *float64
		err = h.db.QueryRow(ctx, `SELECT f.name, COALESCE(NULLIF(r.unit, ''), f.unit, ''), r.value_num::float8, r.measured_at
			FROM asset_readings r JOIN field_defs f ON f.id = r.field_id
			WHERE r.infrastructure_id = $1::uuid AND r.field_id = $2::uuid AND r.voided_at IS NULL AND r.value_num IS NOT NULL
			ORDER BY r.measured_at DESC, r.entered_at DESC LIMIT 1`, spec.Ref, spec.Field).Scan(&raw.Name, &raw.Unit, &num, &raw.At)
		if err == pgx.ErrNoRows {
			return raw, false, perm, nil
		}
		if err != nil {
			return raw, false, perm, err
		}
		if num == nil {
			return raw, false, perm, nil
		}
		raw.Num, raw.HasNum = *num, true
		return raw, true, perm, nil
	case protocol.ValueSrcMapping:
		perm = "import.read"
		var infra *string
		var last *string
		var at *time.Time
		err = h.db.QueryRow(ctx, `SELECT m.infrastructure_id::text, m.name, m.last_value, m.last_received_at
			FROM import_mappings m WHERE m.id = $1::uuid`, spec.Ref).Scan(&infra, &raw.Name, &last, &at)
		if err == pgx.ErrNoRows {
			return raw, false, perm, nil
		}
		if err != nil {
			return raw, false, perm, err
		}
		if infra != nil {
			raw.Infra = *infra
		}
		if last == nil || strings.TrimSpace(*last) == "" {
			return raw, false, perm, nil
		}
		raw.Text = strings.TrimSpace(*last)
		if f, perr := strconv.ParseFloat(strings.Replace(raw.Text, ",", ".", 1), 64); perr == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			raw.Num, raw.HasNum = f, true
		}
		if at != nil {
			raw.At = *at
		}
		return raw, true, perm, nil
	}
	return raw, false, "", nil
}

// slideValue: der Messwert einer Folie für den Betrachter, oder ok=false, wenn es ihn nicht gibt oder der Betrachter die
// Quelle nicht sehen darf (Recht an der Abteilung der Anlage; beim Schoner zusätzlich nur innerhalb der Profilgrenze).
// Eine Quelle ohne Anlage wird nie gezeigt – ohne Anlage gibt es keine Abteilung, die das Recht prüft.
func (h *Handler) slideValue(ctx context.Context, v slideViewer, giPtr **globalInfra, spec protocol.ValueSpec, now time.Time) (slideValueJSON, bool, error) {
	raw, found, perm, err := h.slideValueSource(ctx, spec)
	if err != nil || !found || raw.Infra == "" {
		return slideValueJSON{}, false, err
	}
	if *giPtr == nil {
		if *giPtr, err = h.loadGlobalInfra(ctx); err != nil {
			return slideValueJSON{}, false, err
		}
	}
	gi := *giPtr
	node, ok := gi.nodes[raw.Infra]
	if !ok || !node.Visible {
		return slideValueJSON{}, false, nil
	}
	if len(h.terminalPermittedInfra(gi, v, perm, map[string]bool{raw.Infra: true})) == 0 {
		return slideValueJSON{}, false, nil
	}
	out := slideValueJSON{Label: strings.TrimSpace(spec.Label), Unit: strings.TrimSpace(spec.Unit), State: "ok", Where: gi.path(raw.Infra)}
	if out.Label == "" {
		out.Label = raw.Name
	}
	if out.Unit == "" {
		out.Unit = raw.Unit
	}
	if raw.HasNum {
		out.Text = slideNumText(raw.Num, spec.Decimals)
		out.State = slideValueState(raw.Num, spec, raw.At, now)
	} else {
		out.Text = raw.Text
		if spec.StaleMin > 0 && !raw.At.IsZero() && now.Sub(raw.At) > time.Duration(spec.StaleMin)*time.Minute {
			out.State = "stale"
		}
	}
	if !raw.At.IsZero() {
		out.Age = terminalAge(now, raw.At)
	}
	return out, true, nil
}

// slideDataObjects trägt die Daten der Objekte einer frei gestalteten Folie ein. Für jedes Live-Objekt läuft derselbe Weg
// wie für eine ganze Datenfolie (slideFill). Nicht Sichtbares fehlt in den Ergebnissen; hash bekommt nur, was gezeigt wird.
func (h *Handler) slideDataObjects(ctx context.Context, v slideViewer, giPtr **globalInfra, s terminalSlide, objs []document.DataObject, hash *bytes.Buffer) (map[string]terminalSlideJSON, map[string]slideValueJSON, error) {
	var lives map[string]terminalSlideJSON
	var vals map[string]slideValueJSON
	now := time.Now()
	for _, o := range objs {
		switch {
		case o.Live != nil:
			if !slices.Contains(document.EmbedLiveKinds, o.Live.Kind) {
				continue
			}
			ps := terminalSlide{ID: s.ID, Active: true, SaverRelease: s.SaverRelease, UpdatedAt: s.UpdatedAt}
			applyLive(&ps, *o.Live)
			if validateTerminalSlide(&ps) != nil {
				continue // Einstellungen unzulässig: das Objekt bleibt leer
			}
			js := terminalSlideJSON{ID: o.OID, Kind: ps.Kind, Title: ps.Title, Body: ps.Body, Faults: []terminalItem{}, Tickets: []terminalItem{}}
			var sub bytes.Buffer
			keep, err := h.slideFill(ctx, v, giPtr, ps, &js, &sub)
			if err != nil {
				return nil, nil, err
			}
			if !keep {
				continue
			}
			js.Duration = 0 // die Dauer gehört der Folie, nicht dem Objekt
			fmt.Fprintf(hash, "L|%s|%s\n", o.OID, ps.Kind)
			hash.Write(sub.Bytes())
			if lives == nil {
				lives = map[string]terminalSlideJSON{}
			}
			lives[o.OID] = js
		case o.Value != nil:
			val, ok, err := h.slideValue(ctx, v, giPtr, *o.Value, now)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
			fmt.Fprintf(hash, "V|%s|%s|%s|%s\n", o.OID, val.Text, val.State, val.Label)
			if vals == nil {
				vals = map[string]slideValueJSON{}
			}
			vals[o.OID] = val
		}
	}
	return lives, vals, nil
}
