package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/inventory"
)

// Werkzeugarchiv: Warnung „zu wenig einsatzbereit“ für Kleinteile. Eingeschaltet je Art (tooling_kinds.ready_warn, ready_min), je Teil
// änderbar (tooling_parts.ready_min: leer = Zahl der Art, 0 = keine Warnung). Einsatzbereit ist der scharfe Bestand, also alles an
// Lagerorten ohne Aufgabe im Werkzeugarchiv; Reserviertes ist dort schon abgebucht. Der Mindestbestand des Ersatzteils ist davon
// unabhängig und zählt jedes Stück. Gemeldet wird einmal je Unterschreiten, im selben Lauf wie die fälligen Wechsel.

// ReadyMin: geltende Mindestzahl; nil = keine Warnung.
func (p toolingPartRow) ReadyMin() *float64 {
	min := p.ReadyKind
	if p.ReadyOwn != nil {
		min = p.ReadyOwn
	}
	if !p.ReadyWarn || min == nil || *min <= 0 {
		return nil
	}
	return min
}

// ReadyShort: zu wenig einsatzbereit.
func (p toolingPartRow) ReadyShort() bool {
	min := p.ReadyMin()
	return p.Active && min != nil && p.Sharp < *min-0.0005
}

func (p toolingPartRow) ReadyMinQ() string  { return toolingNum(p.ReadyMin()) }
func (p toolingPartRow) ReadyOwnQ() string  { return toolingNum(p.ReadyOwn) }
func (p toolingPartRow) ReadyKindQ() string { return toolingNum(p.ReadyKind) }

// ToolingPartReadyWeb: POST /werkzeuge/kleinteile/{id}/bereit – abweichende Mindestzahl eines Teils.
func (h *Handler) ToolingPartReadyWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	if !bareUUIDRe.MatchString(id) || !h.toolingPartCan(r, permToolingEdit, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	min, err := toolingStockQty(r.FormValue("ready_min"), "Mindestens einsatzbereit")
	if err != nil {
		err = inField("ready_min", err)
	} else {
		err = h.toolingPartEdit(r, id, "", func(tx pgx.Tx) error { return tooling.SetPartReadyMin(r.Context(), tx, id, min) })
	}
	q := url.Values{"msg": {tr(lang, "Gespeichert.")}}
	if err != nil {
		q = toolingFail(lang, err, "")
	}
	http.Redirect(w, r, toolingPartsURL+"/"+id+"?"+q.Encode(), http.StatusSeeOther)
}

// runToolingReady meldet neue Unterschreitungen und gibt den Merker frei, sobald wieder genug da oder die Warnung aus ist.
func (h *Handler) runToolingReady(ctx context.Context) error {
	rows, err := h.db.Query(ctx, `SELECT t.part_id::text, t.ready_alerted_at IS NOT NULL FROM tooling_parts t JOIN tooling_kinds k ON k.id = t.kind_id WHERE k.ready_warn OR t.ready_alerted_at IS NOT NULL`)
	if err != nil {
		return err
	}
	ids, told := map[string]bool{}, map[string]bool{}
	var id string
	var done bool
	if _, err := pgx.ForEachRow(rows, []any{&id, &done}, func() error { ids[id], told[id] = true, done; return nil }); err != nil {
		return err
	}
	list, err := h.toolingPartRows(ctx, ids, "")
	if err != nil {
		return err
	}
	for _, p := range list {
		if p.ReadyShort() == told[p.ID] {
			continue // nichts Neues
		}
		if err := h.toolingReady(ctx, p); err != nil {
			componentLog("werkzeuge").Error().Err(err).Str("teil", p.ID).Msg("einsatzbereite kleinteile prüfen")
		}
	}
	return nil
}

// toolingReadyLocked liest ein Teil unter Sperre neu: Bis zum Commit ändern sich weder Bestand noch Merker. Reihenfolge wie beim Buchen
// (Inventursperre, Kleinteil, Ersatzteil). ok = false: Das Teil gehört nicht mehr zum Werkzeugarchiv.
func toolingReadyLocked(ctx context.Context, tx pgx.Tx, id string) (p toolingPartRow, ok bool, err error) {
	if err = tooling.LockStockFirst(ctx, tx); err != nil {
		return p, false, err
	}
	if _, err = tx.Exec(ctx, `SELECT 1 FROM tooling_parts WHERE part_id = $1::uuid FOR UPDATE`, id); err != nil {
		return p, false, err
	}
	if err = inventory.LockStock(ctx, tx, []string{id}); err != nil {
		return p, false, err
	}
	list, err := toolingPartRowsIn(ctx, tx, []string{id}, "")
	if err != nil || len(list) == 0 {
		return p, false, err
	}
	return list[0], true, nil
}

// toolingReady meldet an die Zuständigen der Art, sonst an den Einkäufer des Teils – und nur an Personen, die das Kleinteil sehen.
// p ist der Stand vom Beginn des Laufs und nur ein Anlass: Entschieden wird mit dem Stand unter der Sperre.
func (h *Handler) toolingReady(ctx context.Context, p toolingPartRow) error {
	if !p.ReadyShort() {
		return h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
			now, ok, err := toolingReadyLocked(ctx, tx, p.ID)
			if err != nil || !ok || now.ReadyShort() {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE tooling_parts SET ready_alerted_at = NULL WHERE part_id = $1::uuid AND ready_alerted_at IS NOT NULL`, p.ID)
			return err
		})
	}
	var resp, group, buyer string
	err := h.db.QueryRow(ctx, `SELECT COALESCE(k.responsible_to::text, ''), COALESCE(k.responsible_group_id::text, ''), COALESCE(s.buyer_id::text, '')
		FROM tooling_parts t JOIN tooling_kinds k ON k.id = t.kind_id JOIN spare_parts s ON s.id = t.part_id
		WHERE t.part_id = $1::uuid AND t.ready_alerted_at IS NULL`, p.ID).Scan(&resp, &group, &buyer)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // schon gemeldet
	}
	if err != nil {
		return err
	}
	people, err := h.toolingReadySeen(ctx, p.ID, tooling.UseState{Resp: resp, Group: group})
	if err == nil && len(people) == 0 {
		people, err = h.toolingReadySeen(ctx, p.ID, tooling.UseState{Resp: buyer})
	}
	if err != nil || len(people) == 0 {
		return err // niemand da: Der Merker bleibt frei, bis es Zuständige gibt
	}
	var body string
	type mail struct{ conv, msg, uid string }
	var sent []mail
	err = h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
		p, ok, err := toolingReadyLocked(ctx, tx, p.ID)
		if err != nil || !ok || !p.ReadyShort() {
			return err
		}
		body = "Zu wenig einsatzbereit: " + p.Number + " " + p.Name + " – scharf " + p.QtyU(p.Sharp) + ", mindestens " + p.QtyU(*p.ReadyMin()) + "\n" + p.URL()
		tag, err := tx.Exec(ctx, `UPDATE tooling_parts SET ready_alerted_at = now() WHERE part_id = $1::uuid AND ready_alerted_at IS NULL`, p.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		for _, uid := range people {
			m := mail{uid: uid}
			if m.conv, err = chatDirectIn(ctx, tx, pdhSystemUserID, uid); err != nil {
				return err
			}
			if m.msg, err = chatInsertIn(ctx, tx, m.conv, pdhSystemUserID, body); err != nil {
				return err
			}
			sent = append(sent, m)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, m := range sent { // gespeichert ist die Nachricht schon; hier nur noch Echtzeit und E-Mail
		h.chatDeliver(ctx, m.conv, m.msg, pdhSystemUserID, body)
		h.mailSystemNotify(ctx, []string{m.uid}, body)
	}
	return nil
}

// toolingReadySeen: die Zuständigen, die das Kleinteil im Werkzeugarchiv sehen.
func (h *Handler) toolingReadySeen(ctx context.Context, part string, s tooling.UseState) ([]string, error) {
	ids, err := toolingPeople(ctx, h.db, s)
	var out []string
	for _, uid := range ids {
		if r, ok := h.toolingAsUser(ctx, uid); ok && h.hasPerm(r, permToolingView) && h.canSeePart(r, part) {
			out = append(out, uid)
		}
	}
	return out, err
}
