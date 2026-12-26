package web

// Warnungen der Serverauslastung: einstellbare Grenzen mit Mindestdauer und Abstand zum Entwarnen
// (sysload.StepAlert). Gemeldet wird bei Rot einmal und wieder bei Entwarnung, über PDH-System (Chat und,
// wenn eingerichtet, E-Mail) an alle mit „Serverauslastung ansehen“. Die Meldung wird mit dem Stand
// gespeichert und erst nach dem Versand gelöscht; misslingt er, folgt er im nächsten Lauf.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"pdh/internal/core/sysload"
	"pdh/internal/core/users"
)

const loadRulesSetting = "system.load_thresholds"

// loadRuleInfo: Name, Einheit und Obergrenze der Eingabe je Regel.
var loadRuleInfo = map[string]struct {
	Label, Unit string
	Max         float64
}{
	"cpu":  {"Prozessor", "%", 100},
	"mem":  {"Arbeitsspeicher", "%", 100},
	"disk": {"Laufwerk voll", "%", 100},
	"db":   {"Datenbank-Verbindungen", "%", 100},
	"temp": {"Temperatur", "°C", 150},
}

// loadMergeRules: gespeicherte Werte über die Vorgaben; Unbekanntes und Kaputtes zählt nicht.
func loadMergeRules(stored string) []sysload.Rule {
	rules := sysload.DefaultRules()
	var own []sysload.Rule
	if json.Unmarshal([]byte(stored), &own) != nil {
		return rules
	}
	for i := range rules {
		for _, o := range own {
			if o.Key == rules[i].Key && o.Warn > 0 && o.Crit > o.Warn {
				rules[i] = o
			}
		}
	}
	return rules
}

func (h *Handler) loadRules(ctx context.Context) []sysload.Rule {
	return loadMergeRules(h.appSetting(ctx, loadRulesSetting, ""))
}

func (h *Handler) loadSaveRules(ctx context.Context, rules []sysload.Rule) error {
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return h.setAppSetting(ctx, loadRulesSetting, string(raw))
}

func loadRule(rules []sysload.Rule, key string) (sysload.Rule, bool) {
	kind, _, _ := strings.Cut(key, ":")
	for _, r := range rules {
		if r.Key == kind {
			return r, true
		}
	}
	return sysload.Rule{}, false
}

// loadValue: ein überwachter Wert.
type loadValue struct {
	Key, Label string
	Value      float64
}

func loadValues(s sysload.Sample) []loadValue {
	var out []loadValue
	add := func(key, label string, v *float64) {
		if v != nil {
			out = append(out, loadValue{key, label, *v})
		}
	}
	add("cpu", "Prozessor", s.CPU)
	add("mem", "Arbeitsspeicher", s.MemUsedPct())
	add("temp", "Temperatur", s.Temp)
	for _, d := range s.Disks {
		add("disk:"+d.Mount, "Laufwerk "+d.Mount, d.UsedPct())
	}
	return out
}

// loadRecipients: wer das Recht überall hat (nur dann öffnet sich auch die Seite).
func (h *Handler) loadRecipients(ctx context.Context) []string {
	var out []string
	for _, id := range h.usersWithPerm(ctx, permLoadView, "") {
		var role string
		if h.db.QueryRow(ctx, `SELECT role::text FROM users WHERE id = $1::uuid`, id).Scan(&role) != nil {
			continue
		}
		if all, _ := h.rbac.Scope(id, role, permLoadView); all || role == string(users.RoleAdmin) {
			out = append(out, id)
		}
	}
	return out
}

// So lange wird ein misslungener Versand wiederholt.
const loadPendingMax = 24 * time.Hour

// loadDeliver wie systemNotify, meldet aber, wen die Nachricht nicht erreicht hat (nur diese
// werden wiederholt). E-Mail geht an die, bei denen der Chat geklappt hat.
func (h *Handler) loadDeliver(ctx context.Context, to []string, body string) (failed []string) {
	var ok []string
	for _, uid := range uniqueStrings(to) {
		if uid == "" || uid == pdhSystemUserID {
			continue
		}
		var err error
		if h.srvLoad.send != nil {
			err = h.srvLoad.send(ctx, uid, body)
		} else {
			var conv string
			if conv, err = h.chatEnsureDirect(ctx, pdhSystemUserID, uid); err == nil {
				err = h.chatPost(ctx, conv, pdhSystemUserID, body)
			}
		}
		if err != nil {
			h.loadWarn(err, "warnung nicht zugestellt")
			failed = append(failed, uid)
			continue
		}
		ok = append(ok, uid)
	}
	if h.srvLoad.send == nil {
		h.mailSystemNotify(ctx, ok, body)
	}
	return failed
}

// loadPending: eine noch zu verschickende Meldung. Jede behält ihren eigenen Empfängerkreis: die
// Entwarnung geht an alle, eine nachzuholende Warnung nur an die, die sie noch nicht haben.
type loadPending struct {
	Body string    `json:"b"`
	To   []string  `json:"to,omitempty"` // nur diese; leer = alle Berechtigten
	At   time.Time `json:"at"`
}

// loadFlushAlerts verschickt, was noch zu melden ist, in der Reihenfolge der Ereignisse. Vor jeder
// Zustellung werden aktives Konto und Recht erneut geprüft. Stürzt das PDH zwischen Versand und
// Vermerk ab, kommt die Meldung ein zweites Mal – lieber doppelt als gar nicht.
func (h *Handler) loadFlushAlerts(ctx context.Context, now time.Time) {
	type row struct{ node, key, pending string }
	rows, err := h.db.Query(ctx, `SELECT node, key, pending::text FROM server_load_alert WHERE pending <> '[]'::jsonb ORDER BY node, key`)
	if err != nil {
		h.loadWarn(err, "offene warnungen nicht lesbar")
		return
	}
	var list []row
	for rows.Next() {
		var p row
		if err := rows.Scan(&p.node, &p.key, &p.pending); err != nil {
			h.loadWarn(err, "offene warnung nicht lesbar")
			continue
		}
		list = append(list, p)
	}
	rows.Close()
	for _, p := range list {
		var open []loadPending
		if err := json.Unmarshal([]byte(p.pending), &open); err != nil {
			h.loadWarn(err, "offene warnung nicht lesbar")
			continue
		}
		rest := []loadPending{}
		for _, m := range open {
			if now.Sub(m.At) > loadPendingMax {
				componentLog("auslastung").Error().Str("meldung", m.Body).Msg("warnung nach 24 stunden aufgegeben")
				continue
			}
			to := h.loadRecipients(ctx)
			if len(to) == 0 { // niemand lesbar oder berechtigt: später noch einmal
				rest = append(rest, m)
				continue
			}
			if len(m.To) > 0 {
				to = slices.DeleteFunc(to, func(id string) bool { return !slices.Contains(m.To, id) })
			}
			if failed := h.loadDeliver(ctx, to, m.Body); len(failed) > 0 {
				m.To = failed
				rest = append(rest, m)
			}
		}
		raw, err := json.Marshal(rest)
		if err == nil {
			wctx, cancel := loadShortCtx(ctx)
			_, err = h.db.Exec(wctx, `UPDATE server_load_alert SET pending = $4::jsonb WHERE node = $1 AND key = $2 AND pending = $3::jsonb`,
				p.node, p.key, p.pending, string(raw))
			cancel()
		}
		h.loadWarn(err, "warnung nicht vermerkt")
	}
}

func nilTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// loadCheckAlerts: die Werte eines Servers gegen die Grenzen prüfen und melden.
func (h *Handler) loadCheckAlerts(ctx context.Context, node, host string, values []loadValue, now time.Time) error {
	return h.loadCheckAlertsIn(ctx, h.db, node, host, values, now)
}

func (h *Handler) loadCheckAlertsIn(ctx context.Context, db loadDB, node, host string, values []loadValue, now time.Time) error {
	rules := h.loadRules(ctx)
	states := map[string]sysload.AlertState{}
	rows, err := db.Query(ctx, `SELECT key, red_since, ok_since, last_seen, active FROM server_load_alert WHERE node = $1`, node)
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		var red, quiet *time.Time
		var st sysload.AlertState
		if err := rows.Scan(&key, &red, &quiet, &st.LastSeen, &st.Active); err != nil {
			rows.Close()
			return err
		}
		if red != nil {
			st.RedSince = *red
		}
		if quiet != nil {
			st.OkSince = *quiet
		}
		states[key] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	where := host
	if node == loadDBNode {
		where = "der Datenbank"
	} else if where == "" {
		where = node
	}
	for _, v := range values {
		rule, ok := loadRule(rules, v.Key)
		if !ok {
			continue
		}
		if !rule.On {
			if _, had := states[v.Key]; had {
				if _, err := db.Exec(ctx, `DELETE FROM server_load_alert WHERE node = $1 AND key = $2`, node, v.Key); err != nil {
					return err
				}
			}
			continue
		}
		old := states[v.Key]
		st, event := sysload.StepAlert(old, rule, v.Value, now)
		unit := loadRuleInfo[rule.Key].Unit
		var body *string
		switch event {
		case sysload.AlertRaise:
			dur := ""
			if rule.Minutes > 0 {
				dur = fmt.Sprintf(" seit %d Minuten", rule.Minutes)
			}
			text := fmt.Sprintf("Serverauslastung: %s auf %s ist%s kritisch – %.0f %s (Rot ab %.0f %s). /admin/auslastung",
				v.Label, where, dur, v.Value, unit, rule.Crit, unit)
			body = &text
		case sysload.AlertClear:
			text := fmt.Sprintf("Entwarnung Serverauslastung: %s auf %s liegt wieder bei %.0f %s. /admin/auslastung",
				v.Label, where, v.Value, unit)
			body = &text
		}
		// Nur wer den Stand wirklich umschaltet, meldet (auch bei zwei Instanzen nie doppelt).
		// Die neue Meldung kommt hinten an; noch offene bleiben, wie sie sind (höchstens sechs).
		queued := []loadPending{}
		if body != nil {
			queued = append(queued, loadPending{Body: *body, At: now})
		}
		raw, err := json.Marshal(queued)
		if err != nil {
			return err
		}
		if _, err := db.Exec(ctx, `INSERT INTO server_load_alert AS a (node, key, red_since, ok_since, last_seen, active, pending)
			VALUES ($1, $2, $3, $4, $5, $6, $8::jsonb)
			ON CONFLICT (node, key) DO UPDATE SET red_since = EXCLUDED.red_since, ok_since = EXCLUDED.ok_since,
			       last_seen = EXCLUDED.last_seen, active = EXCLUDED.active,
			       pending = jsonb_path_query_array(a.pending || EXCLUDED.pending, '$[last - 5 to last]')
			 WHERE a.active = $7`, node, v.Key, nilTime(st.RedSince), nilTime(st.OkSince), now, st.Active, old.Active, string(raw)); err != nil {
			return err
		}
	}
	return nil
}
