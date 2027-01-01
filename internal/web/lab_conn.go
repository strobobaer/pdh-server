package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
//
// Derselbe Gerätewert zählt nie still zweimal: Ein Wert, der von dieser Quelle schon einmal übernommen wurde – auch in einem
// anderen Auftrag oder mit neuem Zeitstempel –, kommt nur mit ausdrücklicher Bestätigung („Gleichen Wert nochmal
// übernehmen“). Gemerkt wird das je Verbindung und Quelle (lab_source_takes), nicht je Zuordnung.

// labTakePiece liest „Stück“ oder „Stück:Kennung“ (Bestätigung genau der gezeigten gleichen Werte).
func labTakePiece(v string, pieces int) (piece int, again string, ok bool) {
	s, again, _ := strings.Cut(strings.TrimSpace(v), ":")
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > pieces || len(again) > 64 {
		return 0, "", false
	}
	return n, again, true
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
	n, err := lab.ParseNumber(v) // mit Dezimalkomma
	if err != nil {
		return v, false
	}
	return strconv.FormatFloat(n, 'f', -1, 64), true
}

// labTakeRow: ein übernommener Gerätewert für lab_source_takes.
type labTakeRow struct {
	Conn, Ref, Value, Feature string
	At                        time.Time
	Piece                     int
}

// labTaken: das Ergebnis von „Übernehmen“. Got: übernommene Werte samt Stand (Anzeige), Why: Gründe, warum ein Feld leer
// blieb. Handled: Felder, die das Speichern von Hand nicht mehr anfasst (übernommen oder Konflikt). Again: Wert des Knopfs
// „Gleichen Wert nochmal übernehmen“.
type labTaken struct {
	Items    []labItem
	Takes    []labTakeRow
	Got, Why []string
	Handled  map[string]bool
	Again    string
}

func labCellKey(key string, piece int) string { return strconv.Itoa(piece) + "/" + key }

// labTakeLock sperrt die Gerätewerte der Merkmale (immer in derselben Reihenfolge): Zwei Aufträge übernehmen nicht
// gleichzeitig denselben Wert.
func labTakeLock(ctx context.Context, tx pgx.Tx, feats []lab.Feature) error {
	ids := []string{}
	for _, f := range feats {
		if f.Kind == lab.KindMeasure && f.Source != "" {
			ids = append(ids, f.Source)
		}
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT 'lab_take:' || connection_id::text || ':' || source_ref FROM import_mappings WHERE id = ANY($1::uuid[]) ORDER BY 1`, ids)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, k := range keys {
		if err == nil {
			_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, k)
		}
	}
	return err
}

// labTake liest für das Stück die Werte aller Merkmale mit Quelle, deren Feld leer ist. again bestätigt gleiche Werte.
// Der Aufrufer hält den Auftrag gesperrt.
func (h *Handler) labTake(r *http.Request, tx pgx.Tx, id string, piece int, again string, feats []lab.Feature, old labValueSet, form url.Values) (labTaken, error) {
	ctx := r.Context()
	out := labTaken{Handled: map[string]bool{}}
	var since time.Time
	var infra string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, ''), GREATEST(created_at, delivered_at) FROM lab_orders WHERE id = $1::uuid`, id).Scan(&infra, &since); err != nil {
		return out, err
	}
	if err := labTakeLock(ctx, tx, feats); err != nil {
		return out, err
	}
	type found struct {
		f    lab.Feature
		item labItem
		row  labTakeRow
		got  string
	}
	accept := func(x found) {
		out.Items, out.Takes, out.Got = append(out.Items, x.item), append(out.Takes, x.row), append(out.Got, x.got)
		out.Handled[labCellKey(x.f.Key, piece)] = true
	}
	var twice []found
	seen := map[string]bool{}
	for _, f := range feats {
		if f.Kind != lab.KindMeasure || f.Source == "" {
			continue
		}
		cell := strconv.Itoa(piece) + "_" + f.ID
		if strings.TrimSpace(form.Get("v_"+cell)) != "" {
			continue // schon ausgefüllt
		}
		refuse := func(text string) { out.Why = append(out.Why, labTakeWhy(piece, f, text)) }
		// Nur leere Felder, oder solche, deren gespeicherten Wert die Person gesehen und selbst geleert hat
		if cur := strings.TrimSpace(labCellDisplay(f, old.Cells[f.Key][piece-1])); cur != "" && cur != strings.TrimSpace(form.Get("o_"+cell)) {
			refuse("inzwischen steht dort ein Wert von jemand anderem (jetzt „" + cur + "“), er bleibt stehen")
			out.Handled[labCellKey(f.Key, piece)] = true
			continue
		}
		var value, mInfra, conn, ref string
		var at *time.Time
		var within, resting bool
		qerr := tx.QueryRow(ctx, `SELECT COALESCE(m.last_value, ''), m.last_received_at, m.infrastructure_id::text, m.connection_id::text, m.source_ref,
				COALESCE(`+readings.SourceWithinSQL("m.infrastructure_id", "NULLIF($2,'')::uuid")+` OR `+readings.SourceWithinSQL("NULLIF($2,'')::uuid", "m.infrastructure_id")+`, false), `+readings.SourceRestingSQL("m.infrastructure_id")+`
			FROM import_mappings m WHERE m.id = $1::uuid`, f.Source, infra).Scan(&value, &at, &mInfra, &conn, &ref, &within, &resting)
		if qerr != nil {
			if qerr == pgx.ErrNoRows {
				refuse("die Quelle gibt es nicht mehr")
				continue
			}
			return out, qerr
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
		it := labItem{Piece: piece, Key: f.Key, Raw: raw, Source: "conn", SourceAt: at}
		if prev := old.Gauge[f.Key][piece-1]; prev != "" {
			it.Gauge, it.Keep = prev, true
		} else {
			it.Gauge = strings.TrimSpace(form.Get("g_" + f.ID))
		}
		shown := raw
		if n, perr := lab.ParseNumber(raw); perr == nil {
			shown = labFmtNum(n, f.Decimals, false)
		}
		x := found{f: f, item: it, row: labTakeRow{Conn: conn, Ref: ref, Value: raw, Feature: f.ID, At: *at, Piece: piece},
			got: fmt.Sprintf("%s %s (Stand %s)", f.Name, strings.TrimSpace(shown+" "+f.Unit), at.In(workLocation).Format("02.01. 15:04:05"))}
		var used bool // dasselbe Feld darf seinen Wert noch einmal holen
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM lab_source_takes WHERE connection_id = $1::uuid AND md5(source_ref) = md5($2::text) AND source_ref = $2::text AND value = $3
			AND (order_id, feature_id, piece) IS DISTINCT FROM ($4::uuid, $5::uuid, $6::int))`, conn, ref, raw, id, f.ID, piece).Scan(&used); err != nil {
			return out, err
		}
		same := conn + "|" + ref + "|" + raw
		if used || seen[same] {
			twice = append(twice, x)
			continue
		}
		seen[same] = true
		accept(x)
	}
	if len(twice) == 0 {
		return out, nil
	}
	var list []string
	for _, x := range twice { // die Bestätigung gilt nur für genau diese Werte
		list = append(list, x.f.ID+"="+x.row.Value)
	}
	sum := sha256.Sum256([]byte(strings.Join(list, "|")))
	key := hex.EncodeToString(sum[:8])
	for _, x := range twice {
		if again == key {
			accept(x)
			continue
		}
		out.Why = append(out.Why, labTakeWhy(piece, x.f, "derselbe Wert wurde von dieser Quelle schon einmal übernommen – "+x.got))
	}
	if again != key {
		out.Again = strconv.Itoa(piece) + ":" + key
	}
	return out, nil
}

func labTakeWhy(piece int, f lab.Feature, text string) string {
	return fmt.Sprintf("Stück %d, %s: %s", piece, f.Name, text)
}

// labTakesRemember hält die übernommenen Gerätewerte fest (in der Transaktion, die sie speichert).
func labTakesRemember(ctx context.Context, tx pgx.Tx, order string, takes []labTakeRow) error {
	for _, t := range takes {
		if _, err := tx.Exec(ctx, `INSERT INTO lab_source_takes (connection_id, source_ref, value, source_at, order_id, feature_id, piece)
			VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6::uuid, $7)`, t.Conn, t.Ref, t.Value, t.At, order, t.Feature, t.Piece); err != nil {
			return err
		}
	}
	return nil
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
