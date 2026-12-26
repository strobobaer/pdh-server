package web

// Warnungen der Serverauslastung: einstellbare Grenzen mit Mindestdauer und Abstand zum Entwarnen
// (sysload.StepAlert). Gemeldet wird bei Rot einmal und wieder bei Entwarnung, über PDH-System (Chat und,
// wenn eingerichtet, E-Mail) an alle mit „Serverauslastung ansehen“. Die Meldung wird mit dem Stand
// gespeichert und erst nach dem Versand gelöscht; misslingt er, folgt er im nächsten Lauf.

import (
	"context"
	"encoding/json"
	"fmt"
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
		conv, err := h.chatEnsureDirect(ctx, pdhSystemUserID, uid)
		if err == nil {
			err = h.chatPost(ctx, conv, pdhSystemUserID, body)
		}
		if err != nil {
			h.loadWarn(err, "warnung nicht zugestellt")
			failed = append(failed, uid)
			continue
		}
		ok = append(ok, uid)
	}
	h.mailSystemNotify(ctx, ok, body)
	return failed
}

// loadFlushAlerts verschickt, was noch zu melden ist.
func (h *Handler) loadFlushAlerts(ctx context.Context, now time.Time) {
	type pending struct {
		node, key, body string
		to              []string
		at              time.Time
	}
	rows, err := h.db.Query(ctx, `SELECT node, key, pending_body, pending_to, pending_at FROM server_load_alert WHERE pending_body IS NOT NULL ORDER BY pending_at`)
	if err != nil {
		h.loadWarn(err, "offene warnungen nicht lesbar")
		return
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.node, &p.key, &p.body, &p.to, &p.at); err != nil {
			h.loadWarn(err, "offene warnung nicht lesbar")
			continue
		}
		list = append(list, p)
	}
	rows.Close()
	for _, p := range list {
		var failed []string
		done := true
		switch {
		case now.Sub(p.at) > loadPendingMax:
			componentLog("auslastung").Error().Str("meldung", p.body).Msg("warnung nach 24 stunden aufgegeben")
		case h.srvLoad.notify != nil:
			done = h.srvLoad.notify(ctx, p.body) == nil
			failed = p.to
		default:
			to := p.to
			if len(to) == 0 {
				to = h.loadRecipients(ctx)
			}
			if len(to) == 0 { // niemand lesbar oder berechtigt: später noch einmal
				continue
			}
			failed = h.loadDeliver(ctx, to, p.body)
			done = len(failed) == 0
		}
		// auch wenn die Zeit des Laufs gerade abläuft, muss der Vermerk gespeichert werden
		wctx := context.WithoutCancel(ctx)
		if done {
			_, err = h.db.Exec(wctx, `UPDATE server_load_alert SET pending_body = NULL, pending_to = NULL, pending_at = NULL
				WHERE node = $1 AND key = $2 AND pending_body = $3`, p.node, p.key, p.body)
		} else {
			_, err = h.db.Exec(wctx, `UPDATE server_load_alert SET pending_to = $4 WHERE node = $1 AND key = $2 AND pending_body = $3`, p.node, p.key, p.body, failed)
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
	rules := h.loadRules(ctx)
	states := map[string]sysload.AlertState{}
	rows, err := h.db.Query(ctx, `SELECT key, red_since, ok_since, last_seen, active FROM server_load_alert WHERE node = $1`, node)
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
				if _, err := h.db.Exec(ctx, `DELETE FROM server_load_alert WHERE node = $1 AND key = $2`, node, v.Key); err != nil {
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
		// Eine noch offene Meldung bleibt erhalten und geht zusammen mit der neuen an alle.
		var queued *time.Time
		if body != nil {
			queued = &now
		}
		if _, err := h.db.Exec(ctx, `INSERT INTO server_load_alert AS a (node, key, red_since, ok_since, last_seen, active, pending_body, pending_at)
			VALUES ($1, $2, $3, $4, $5, $6, $8, $9)
			ON CONFLICT (node, key) DO UPDATE SET red_since = EXCLUDED.red_since, ok_since = EXCLUDED.ok_since,
			       last_seen = EXCLUDED.last_seen, active = EXCLUDED.active,
			       pending_body = CASE WHEN EXCLUDED.pending_body IS NULL THEN a.pending_body
			                           ELSE right(concat_ws(E'\n', a.pending_body, EXCLUDED.pending_body), 1000) END,
			       pending_to = CASE WHEN EXCLUDED.pending_body IS NULL THEN a.pending_to END,
			       pending_at = COALESCE(EXCLUDED.pending_at, a.pending_at)
			 WHERE a.active = $7`, node, v.Key, nilTime(st.RedSince), nilTime(st.OkSince), now, st.Active, old.Active, body, queued); err != nil {
			return err
		}
	}
	return nil
}
