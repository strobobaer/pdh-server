package web

import (
	"context"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/core/users"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
)

// Aufgabe eines Schärfauftrags löschen: Dabei warten alle Werkzeuge ohne Ergebnis wieder auf Schärfen (tooling.ReleaseTask). Das darf
// nur, wer an jedem davon schärfen darf. Die Prüfung hängt am Aufgabendienst (tasks.Service.DeleteGuard) und gilt so für jeden
// Löschweg; der Löschantrag der KI prüft sie in mcpDeleteMay. Läufe ohne Person bleiben frei.

var errToolingTaskForeign = &database.Refusal{Msg: "Zu dieser Aufgabe gehört ein Schärfauftrag mit Werkzeugen ohne Ergebnis, an denen du nicht schärfen darfst. Bitte erst das Ergebnis buchen lassen, dann löschen."}

// toolingTaskOpen: Werkzeuge ohne Ergebnis zu dieser Aufgabe und der Prüfwert ihrer Rechte (toolingBasis).
func toolingTaskOpen(ctx context.Context, q tooling.Querier, task string, lock string) (ids []string, stamp string, err error) {
	rows, err := q.Query(ctx, `SELECT i.id::text FROM tooling_items i WHERE i.id IN (SELECT x.item_id FROM tooling_order_items x JOIN tooling_orders o ON o.id = x.order_id
		WHERE o.task_id = $1::uuid AND x.result = 'open') ORDER BY i.id `+lock, task)
	if err != nil {
		return nil, "", err
	}
	if ids, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(ids) == 0 {
		return ids, "", err
	}
	stamp, err = toolingBasis{items: ids}.read(ctx, q)
	return ids, stamp, err
}

// toolingTaskDeletable: Darf die Person die Aufgabe löschen, soweit es ihre Werkzeuge betrifft?
func (h *Handler) toolingTaskDeletable(r *http.Request, task string) error {
	ids, _, err := toolingTaskOpen(r.Context(), h.db, task, "")
	if err == nil && slices.ContainsFunc(ids, func(id string) bool { return !h.toolingCan(r, permToolingSharpen, id) }) {
		return errToolingTaskForeign
	}
	return err
}

// toolingTaskGuard: tasks.Service.DeleteGuard. Die Rechte prüft er vor der Transaktion; unter der Sperre müssen noch dieselben
// Werkzeuge mit derselben Grundlage offen sein.
func (h *Handler) toolingTaskGuard(ctx context.Context, task string) (func(context.Context, pgx.Tx) error, error) {
	if h.db == nil || h.rbac == nil {
		return nil, nil
	}
	var r *http.Request
	if u, ok := ctx.Value("user").(*users.User); ok && u != nil && u.ID != "" {
		var err error
		if r, err = http.NewRequestWithContext(ctx, http.MethodGet, "/", nil); err != nil {
			return nil, err
		}
	} else if uid, _ := ctx.Value(middleware.UserIDKey).(string); uid != "" { // Schnittstelle
		if r, ok = h.toolingAsUser(ctx, uid); !ok {
			return nil, errToolingTaskForeign
		}
	} else {
		return nil, nil
	}
	_, before, err := toolingTaskOpen(ctx, h.db, task, "")
	if err != nil {
		return nil, err
	}
	if err := h.toolingTaskDeletable(r, task); err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		_, now, err := toolingTaskOpen(ctx, tx, task, "FOR UPDATE")
		if err == nil && now != before {
			err = tooling.ErrStale
		}
		return err
	}, nil
}
