package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/internal/core/readings"
)

// Labor: Messwerte aus Verbindungen übernehmen (Waage, Messgerät …). Am Merkmal des Prüfplans steht eine Zuordnung der
// Anlage; übernommen wird nur auf Knopfdruck, je Stück, nur in leere Felder und nur ein Wert, der nach der Probe ankam.

// labTakePiece: das Stück, für das „Übernehmen“ gedrückt wurde (0 = keines).
func labTakePiece(r *http.Request, pieces int) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("take")))
	if err != nil || n < 1 || n > pieces {
		return 0
	}
	return n
}

// labConnRaw: der Rohwert der Verbindung als Eingabe (auch 1.2e-3); ok = false: keine Zahl.
func labConnRaw(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return v, false
		}
		return strconv.FormatFloat(f, 'f', -1, 64), true
	}
	_, err := lab.ParseNumber(v)
	return v, err == nil
}

// labTake liest für das Stück die Werte aller Merkmale mit Quelle, deren Feld leer ist. got: übernommene Werte samt Stand
// (Anzeige), why: Gründe, warum ein Feld leer blieb. Der Aufrufer hält den Auftrag gesperrt.
func (h *Handler) labTake(r *http.Request, tx pgx.Tx, id string, piece int, feats []lab.Feature, old labValueSet, form url.Values) (items []labItem, got, why []string, err error) {
	ctx := r.Context()
	var since time.Time
	var infra string
	if err = tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, ''), GREATEST(created_at, delivered_at) FROM lab_orders WHERE id = $1::uuid`, id).Scan(&infra, &since); err != nil {
		return
	}
	for _, f := range feats {
		if f.Kind != lab.KindMeasure || f.Source == "" {
			continue
		}
		if strings.TrimSpace(form.Get("v_"+strconv.Itoa(piece)+"_"+f.ID)) != "" {
			continue // schon ausgefüllt
		}
		refuse := func(text string) { why = append(why, fmt.Sprintf("Stück %d, %s: %s", piece, f.Name, text)) }
		var value, mInfra string
		var at *time.Time
		var within, resting bool
		qerr := tx.QueryRow(ctx, `SELECT COALESCE(m.last_value, ''), m.last_received_at, m.infrastructure_id::text,
				COALESCE(`+readings.SourceWithinSQL("m.infrastructure_id", "NULLIF($2,'')::uuid")+` OR `+readings.SourceWithinSQL("NULLIF($2,'')::uuid", "m.infrastructure_id")+`, false), `+readings.SourceRestingSQL("m.infrastructure_id")+`
			FROM import_mappings m WHERE m.id = $1::uuid`, f.Source, infra).Scan(&value, &at, &mInfra, &within, &resting)
		if qerr != nil {
			if qerr == pgx.ErrNoRows {
				refuse("die Quelle gibt es nicht mehr")
				continue
			}
			return nil, nil, nil, qerr
		}
		switch { // Quelle unter oder über der Anlage des Auftrags: ein Ereignis an einer Unteranlage nutzt die Waage der Linie
		case !within:
			refuse("die Quelle gehört nicht zur Anlage dieses Auftrags")
			continue
		case !h.maySeeReadings(r, mInfra) || !h.hasPermRec(r, permImportRead, "infrastructure", mInfra):
			refuse("dir fehlt das Recht, Werte dieser Verbindung zu lesen")
			continue
		case resting:
			refuse("die Anlage der Quelle ruht")
			continue
		case at == nil || strings.TrimSpace(value) == "":
			refuse("die Verbindung hat noch keinen Wert geliefert")
			continue
		case at.Before(since):
			refuse("kein neuer Wert seit der Probe (letzter vom " + fmtStamp(at) + ")")
			continue
		}
		raw, ok := labConnRaw(value)
		if !ok {
			refuse("der Wert der Verbindung ist keine Zahl")
			continue
		}
		var used int
		if err = tx.QueryRow(ctx, `SELECT COALESCE(MIN(piece), 0) FROM lab_values WHERE order_id = $1::uuid AND feature_id = $2::uuid AND source = 'conn' AND source_at = $3 AND piece <> $4`,
			id, f.ID, *at, piece).Scan(&used); err != nil {
			return nil, nil, nil, err
		}
		if used > 0 {
			refuse(fmt.Sprintf("dieser Messwert steht schon bei Stück %d – bitte neu messen", used))
			continue
		}
		it := labItem{Piece: piece, Key: f.Key, Raw: raw, Source: "conn", SourceAt: at}
		if prev := old.Gauge[f.Key][piece-1]; prev != "" {
			it.Gauge, it.Keep = prev, true
		} else {
			it.Gauge = strings.TrimSpace(form.Get("g_" + f.ID))
		}
		items = append(items, it)
		shown := raw
		if n, perr := lab.ParseNumber(raw); perr == nil {
			shown = labFmtNum(n, f.Decimals, false)
		}
		got = append(got, fmt.Sprintf("%s %s (Stand %s)", f.Name, strings.TrimSpace(shown+" "+f.Unit), at.In(workLocation).Format("02.01. 15:04:05")))
	}
	return
}

// labMergeTake: übernommene Werte ersetzen ein gleichzeitig geleertes Feld.
func labMergeTake(items, take []labItem) []labItem {
	out := make([]labItem, 0, len(items)+len(take))
	for _, it := range items {
		drop := false
		for _, t := range take {
			drop = drop || (t.Key == it.Key && t.Piece == it.Piece)
		}
		if !drop {
			out = append(out, it)
		}
	}
	return append(out, take...)
}

// labSourceCheck: dürfen diese Zuordnungen am Plan stehen? kept = schon gespeicherte Quellen (die bleiben auch ohne
// Recht an der Verbindung). Meldung leer = ja.
func (h *Handler) labSourceCheck(r *http.Request, infra string, feats []lab.Feature, kept map[string]bool) string {
	var allowed map[string]bool
	for _, f := range feats {
		if f.Source == "" || kept[f.Source] {
			continue
		}
		if f.Kind != lab.KindMeasure {
			return "„" + f.Name + "“: Nur ein Messwert kann aus einer Verbindung kommen"
		}
		if infra == "" {
			return "„" + f.Name + "“: Werte aus einer Verbindung brauchen eine Anlage am Prüfplan"
		}
		if allowed == nil {
			allowed = map[string]bool{}
			list, err := h.sourceMappings(r, infra)
			if err != nil {
				componentLog("labor").Error().Err(err).Msg("quellen laden")
				return "Die Verbindungswerte konnten gerade nicht geprüft werden"
			}
			for _, o := range list {
				allowed[o.ID] = true
			}
		}
		if !allowed[f.Source] {
			return "„" + f.Name + "“: Die gewählte Quelle gehört nicht zur Anlage des Prüfplans oder dir fehlt das Recht dafür"
		}
	}
	return ""
}

// labSourceUsers: Prüfpläne, deren Merkmale ihren Wert aus diesen Zuordnungen holen (by wie measureSourceUsers).
func (h *Handler) labSourceUsers(ctx context.Context, by string, args ...string) ([]string, error) {
	if h.db == nil || len(args) == 0 || !bareUUIDRe.MatchString(args[0]) {
		return nil, nil
	}
	cond, params := "", []any(nil)
	switch { // Text und Werte immer zusammen
	case by == "mapping":
		cond, params = `m.id = $1::uuid`, []any{args[0]}
	case by == "connection":
		cond, params = `m.connection_id = $1::uuid`, []any{args[0]}
	case by == "source-prefix" && len(args) > 1:
		cond, params = `m.connection_id = $1::uuid AND left(m.source_ref, length($2::text)) = $2::text`, []any{args[0], args[1]}
	default:
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT DISTINCT p.name FROM lab_plan_features f JOIN lab_plans p ON p.id = f.plan_id
		JOIN import_mappings m ON m.id = f.source_mapping_id WHERE `+cond+` ORDER BY 1`, params...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
