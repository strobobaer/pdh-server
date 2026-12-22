package web

import (
	"context"
	"fmt"
	"strconv"
)

// messengerChangeHooks leitet aus der Änderungs-Warteschlange die Telegram-Hinweise
// „neu zugewiesen“ und „Antwort/Kommentar“ ab. Der Auslöser selbst bekommt nichts;
// ob und was gesendet wird, entscheidet messengerNotify je Person (Einstellung,
// Sperre, Kopplung).
func (h *Handler) messengerChangeHooks(ctx context.Context, module, rec, actor string, changes []queuedChange) {
	if h.db == nil || module == "" || rec == "" {
		return
	}
	var assigned, replyKey string
	newAssignee := map[string]bool{}
	for _, c := range changes {
		switch c.kind {
		case "comment":
			replyKey = strconv.FormatInt(c.id, 10)
		case "assignees":
			assigned = strconv.FormatInt(c.id, 10)
		default:
			for _, f := range c.fields {
				if f == "assigned_to" || f == "responsible_to" {
					if v := c.newV[f]; v != nil {
						if id := fmt.Sprint(v); id != "" {
							newAssignee[id] = true
							assigned = strconv.FormatInt(c.id, 10)
						}
					}
				}
			}
		}
	}
	strip := func(ids []string) []string {
		var out []string
		for _, u := range ids {
			if u != "" && u != actor {
				out = append(out, u)
			}
		}
		return out
	}
	if assigned != "" {
		var to []string
		for id := range newAssignee {
			to = append(to, id)
		}
		if mi, ok := recordModules[module]; ok && mi.Table != "" {
			for _, p := range h.assigneesOf(ctx, module, rec) {
				to = append(to, p.ID)
			}
		}
		to = h.constructionRecipients(ctx, module, rec, strip(to))
		h.messengerNotify(ctx, msgEvAssigned, module, rec, assigned, to)
	}
	if replyKey != "" && module != "project" {
		if mi, ok := recordModules[module]; ok && mi.Table != "" {
			var creator *string
			if err := h.db.QueryRow(ctx, fmt.Sprintf(`SELECT created_by::text FROM %s WHERE id = $1::uuid`, mi.Table), rec).Scan(&creator); err == nil && creator != nil {
				to := h.constructionRecipients(ctx, module, rec, strip([]string{*creator}))
				h.messengerNotify(ctx, msgEvReply, module, rec, replyKey, to)
			}
		}
	}
}
