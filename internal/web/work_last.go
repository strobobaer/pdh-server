package web

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// 0.82.174: die Zeile der Vorgangsliste zeigt den neuesten Eintrag aus
// Mitteilung oder Maßnahme. Aus dem Abgleich übernommene Einträge (origin
// „sync“) sind am Verfasser mit „Fremdsystem“ gekennzeichnet.

// workLastMax: längster Text in der Zeile (die Vorlage kürzt auf eine Zeile).
const workLastMax = 200

// workLast: der neueste Eintrag eines Vorgangs.
type workLast struct{ Kind, Who, When, Text string }

// syncWho: Verfasser eines aus dem Fremdsystem übernommenen Eintrags. Ohne
// bekannte Person (Systembenutzer) nur „Fremdsystem“ – der Name aus dem
// Fremdsystem steht dann vorn im Text.
func syncWho(lang, name string, system bool) string {
	if system || name == "" {
		return tr(lang, "Fremdsystem")
	}
	return name + " (" + tr(lang, "Fremdsystem") + ")"
}

// workLastEntries liest für alle Vorgänge ids einer Art mit einer Abfrage den
// neuesten Eintrag. Ohne Anmeldung nichts. Die Kennungen kommen aus der
// Liste, die nur sichtbare Vorgänge enthält.
func (h *Handler) workLastEntries(r *http.Request, k workKind, ids []string) map[string]*workLast {
	if h.db == nil || len(ids) == 0 || getUser(r).ID == "" {
		return nil
	}
	var parts []string
	if cm, ok := commentModules[k.Module]; ok {
		parts = append(parts, `SELECT `+cm.FK+` AS rid, 'Mitteilung' AS kind, text, user_id AS uid, created_at, COALESCE(origin, '') AS origin, id
			FROM `+cm.CommentsTable+` WHERE `+cm.FK+` = ANY($1::uuid[])`)
	}
	if at, ok := workActionTables[k.Key]; ok {
		parts = append(parts, `SELECT `+at[1]+` AS rid, 'Maßnahme' AS kind, description AS text, created_by AS uid, created_at, COALESCE(origin, '') AS origin, id
			FROM `+at[0]+` WHERE `+at[1]+` = ANY($1::uuid[])`)
	}
	if len(parts) == 0 {
		return nil
	}
	out, err := h.queryWorkLast(r.Context(), h.requestLang(r), strings.Join(parts, " UNION ALL "), ids)
	if err != nil { // die Liste bleibt ohne diese Zeile benutzbar
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("neueste einträge laden")
	}
	return out
}

func (h *Handler) queryWorkLast(ctx context.Context, lang, union string, ids []string) (map[string]*workLast, error) {
	rows, err := h.db.Query(ctx, `
		SELECT DISTINCT ON (x.rid) x.rid::text, x.kind, x.text, x.created_at, x.origin,
		       COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), COALESCE(x.uid = $2::uuid, false)
		  FROM (`+union+`) x LEFT JOIN users u ON u.id = x.uid
		 ORDER BY x.rid, x.created_at DESC, x.id DESC`, ids, pdhSystemUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*workLast{}
	for rows.Next() {
		var id, text, origin, name string
		var at time.Time
		var system bool
		l := &workLast{}
		if err := rows.Scan(&id, &l.Kind, &text, &at, &origin, &name, &system); err != nil {
			return out, err
		}
		switch {
		case origin == feedOriginGuest:
			l.Who = tr(lang, "Gast")
		case origin == feedOriginSync:
			l.Who = syncWho(lang, name, system)
		case name == "":
			l.Who = tr(lang, "Unbekannt")
		default:
			l.Who = name
		}
		l.When = at.Local().Format("02.01.2006 15:04")
		if t := []rune(strings.Join(strings.Fields(text), " ")); len(t) > workLastMax {
			l.Text = string(t[:workLastMax]) + " …"
		} else {
			l.Text = string(t)
		}
		out[id] = l
	}
	return out, rows.Err()
}
