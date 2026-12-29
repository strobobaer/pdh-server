package web

// Mehrere Zuständige (0.82.204, 0.82.480) in der Oberfläche: Formular „Personen und Gruppe“ an
// Ticket, Störung, Wartungsauftrag, Projekt und Rüstzeit. Geschrieben wird nur über internal/core/assignees.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/pkg/database"
)

// notifyUnassigned: Hinweis an Personen, die nicht mehr zuständig sind (auch über die
// Schnittstelle, assignees.SetRemovedHook). Neue Personen meldet die Änderungswarteschlange.
// Den Titel bekommt nur, wer den Vorgang (noch) sehen darf.
func (h *Handler) notifyUnassigned(ctx context.Context, refType, id string, removed []string, _ string) {
	for _, uid := range removed {
		h.systemNotify(ctx, []string{uid}, fmt.Sprintf("Du bist nicht mehr zuständig: %s.", h.recordNameFor(ctx, uid, refType, id)))
	}
}

// notifyAssigned: Hinweis an neu Zuständige der Arten ohne Änderungshinweis (Rüstzeit, IT-Gerät);
// alle anderen meldet die Änderungswarteschlange.
func (h *Handler) notifyAssigned(ctx context.Context, refType, id string, added []string, _ string) {
	if refType == assignees.LegalDuty { // wer zuständig ist, sieht die Pflicht auch ohne Recht am Kataster (legal_company.go)
		h.systemNotify(ctx, added, h.companyAssignedText(ctx, id))
		return
	}
	if refType != assignees.Setup && refType != assignees.ITAsset {
		return
	}
	if refType == assignees.Setup { // Anlage im Bau: nur wer den Vorgang sehen darf
		added = h.constructionRecipients(ctx, refType, id, added)
	}
	for _, uid := range added {
		h.systemNotify(ctx, []string{uid}, fmt.Sprintf("Du bist jetzt zuständig: %s.", h.recordNameFor(ctx, uid, refType, id)))
	}
}

// notifyDemoted: „Annehmen“ und Start am Terminal – die bisherige Hauptperson bleibt zuständig
// und erfährt, wer jetzt hauptzuständig ist.
func (h *Handler) notifyDemoted(ctx context.Context, refType, id string, change assignees.Change, actor string) {
	if len(change.Before) == 0 || len(change.After) < 2 {
		return
	}
	old := change.Before[0]
	if old == change.After[0] || old == actor || !slices.Contains(change.After, old) {
		return
	}
	// die Person aus dieser Änderung, nicht die inzwischen gültige; das Lesen kann fehlschlagen: dann ohne Namen
	main := h.chatUserName(ctx, change.After[0])
	if main == "" {
		main = "eine andere Person"
	}
	h.systemNotify(ctx, []string{old}, fmt.Sprintf("%s wurde angenommen: hauptzuständig ist jetzt %s, du bleibst zuständig.",
		h.recordNameFor(ctx, old, refType, id), main))
}

// recordNameFor: „Art „Titel““ für eine Benachrichtigung; ohne Sicht auf den Vorgang (Abteilung,
// Anlage im Bau, oder bei einem Lesefehler) nur die Art.
func (h *Handler) recordNameFor(ctx context.Context, uid, refType, id string) string {
	refType = assignees.Ref(refType)
	label := recordModules[refType].Label
	if refType == assignees.LegalDuty { // danach oft ohne Sicht: kein Titel
		return "Betriebliche Pflicht"
	}
	if refType == assignees.ITAsset { // kein Vorgang, steht nicht in recordModules
		label = "IT-Gerät"
	}
	if h.db == nil {
		return label
	}
	role, err := h.roleOf(ctx, uid)
	if err != nil {
		return label
	}
	scope, err := h.deptScopeForErr(ctx, uid, role)
	if err != nil || !h.recordInScope(ctx, scope, refType, id) {
		return label
	}
	title := h.recordTitle(ctx, refType, id)
	if refType == assignees.ITAsset {
		_ = h.db.QueryRow(ctx, `SELECT name FROM it_assets WHERE id = $1::uuid`, id).Scan(&title)
	}
	if title == "" {
		return label
	}
	return label + " „" + title + "“"
}

// acceptRecord („Annehmen“ im Leitstand und aus der Push-Benachrichtigung): in Arbeit setzen
// und die annehmende Person hauptzuständig machen; die bisherige Hauptperson bleibt
// zuständig und wird benachrichtigt. false = nicht mehr offen.
func (h *Handler) acceptRecord(ctx context.Context, refType, id, table, open, user, actor string) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	t, err := tx.Exec(ctx, `UPDATE `+table+` SET status = 'in_progress', updated_at = NOW() WHERE id = $1::uuid AND status IN `+open, id)
	if err != nil || t.RowsAffected() != 1 {
		return false, err
	}
	change, err := assignees.Promote(ctx, tx, refType, id, user, actor)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	assignees.Notify(ctx, refType, id, change, actor)
	h.notifyDemoted(ctx, refType, id, change, actor)
	return true, nil
}

// assigneesOf: Zuständige eines Vorgangs in Reihenfolge (erste = hauptzuständig).
func (h *Handler) assigneesOf(ctx context.Context, refType, id string) []assignees.Person {
	if h.db == nil {
		return nil
	}
	all, err := assignees.Load(ctx, h.db, refType, []string{id})
	if err != nil {
		componentLog("zustaendige").Warn().Err(err).Str(refType, id).Msg("zuständige lesen")
	}
	return all[id]
}

func assigneeNames(list []assignees.Person) string {
	names := make([]string, 0, len(list))
	for _, p := range list {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

// assigneeShort: kurze Anzeige „Anna +2“ (wie assigneeMoreSQL in Listen).
func assigneeShort(list []assignees.Person) string {
	switch len(list) {
	case 0:
		return ""
	case 1:
		return list[0].Name
	}
	return fmt.Sprintf("%s +%d", list[0].Name, len(list)-1)
}

// savePeopleWithAssignees speichert Zuständige (Liste) und Verantwortlichen in einer
// Transaktion. assigned_to führt die Datenbank selbst nach (Position 1). Wer nicht mehr
// zuständig ist, bekommt einen Hinweis; neue Personen meldet die Änderungswarteschlange.
// false = schon beantwortet.
func (h *Handler) savePeopleWithAssignees(w http.ResponseWriter, r *http.Request, refType, id, table string) bool {
	ctx := r.Context()
	u := getUser(r)
	old := h.recordPeople(ctx, refType, id)
	fail := func(err error) bool {
		switch {
		case errors.Is(err, assignees.ErrTooMany), errors.Is(err, assignees.ErrUnknownUser):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, assignees.ErrNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		default:
			http.Error(w, database.UserError(err).Error(), refusedCode(err, http.StatusInternalServerError))
		}
		return false
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx)
	change, err := assignees.Set(ctx, tx, refType, id, r.Form["assignees"], u.ID)
	if err != nil {
		return fail(err)
	}
	if refType == assignees.Maintenance && change.Changed() {
		// von Hand besetzt: spätere Änderungen am Wartungsplan überschreiben die Zuständigen nicht mehr
		if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET staff_manual = true, updated_at = NOW() WHERE id = $1::uuid`, id); err != nil {
			return fail(err)
		}
	}
	_, hasResponsible := r.Form["responsible_to"]
	responsible := r.FormValue("responsible_to")
	if hasResponsible && responsible != old.ResponsibleID {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET responsible_to=$1, updated_at=NOW() WHERE id=$2`, table), nullID(responsible), id); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	if hasResponsible && responsible != old.ResponsibleID {
		h.addHistory(ctx, refType, id, "people", "responsible_to", old.ResponsibleID, responsible, "Verantwortlicher Mitarbeiter geändert", u.ID)
	}
	assignees.Notify(ctx, refType, id, change, u.ID)
	return true
}

// assignFree weist einen freien Vorgang (keine Person, keine Gruppe) einer Person zu – die Zuweisung durch den
// Broker. false = inzwischen vergeben (greifen zwei gleichzeitig zu, gewinnt der erste). hand: gilt als von
// Hand besetzt (Wartungsauftrag).
func (h *Handler) assignFree(ctx context.Context, refType, table, id, user, actor string, hand bool) (bool, error) {
	var change assignees.Change
	free := false
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) (err error) {
		change, free, err = assignFreeTx(ctx, tx, refType, table, id, user, actor, hand)
		return err
	})
	if err != nil || !free {
		return false, err
	}
	assignees.Notify(ctx, refType, id, change, actor)
	return true, nil
}

// assignFreeTx: wie assignFree in der Transaktion des Aufrufers (assignees.Notify nach dem Commit).
func assignFreeTx(ctx context.Context, tx pgx.Tx, refType, table, id, user, actor string, hand bool) (change assignees.Change, free bool, err error) {
	var got string
	err = tx.QueryRow(ctx, `SELECT id::text FROM `+table+` WHERE id = $1::uuid AND `+unassignedSQL(refType == assignees.Task)+` FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return change, false, nil
	}
	if err != nil {
		return change, false, err
	}
	// noch einmal unter der Sperre: bei Aufgaben kann seit der Prüfung jemand dazugekommen sein
	if now, err := assignees.List(ctx, tx, refType, id); err != nil || len(now) > 0 {
		return change, false, err
	}
	if change, err = assignees.Set(ctx, tx, refType, id, []string{user}, actor); err != nil {
		return change, false, err
	}
	manual := ""
	if hand {
		manual = staffManualSQL(refType)
	}
	_, err = tx.Exec(ctx, `UPDATE `+table+` SET updated_at = NOW()`+manual+` WHERE id = $1::uuid`, id)
	return change, err == nil, err
}

// joinRecord nimmt eine Person zusätzlich als zuständig auf (join) oder heraus; alle übrigen bleiben. may prüft
// Zustand, Sicht und Recht am Vorgang; geschrieben wird nur auf dem geprüften Stand (recheckedTx). Ist die
// Anlage im Bau, muss die Person dort mitlesen dürfen.
func (h *Handler) joinRecord(ctx context.Context, refType, table, id, user, actor string, join bool, may func(context.Context) error) error {
	var need constructionNeed
	check := func(ctx context.Context) error {
		if err := may(ctx); err != nil || !join {
			return err
		}
		var infra string
		err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM `+table+` WHERE id = $1::uuid`, id).Scan(&infra)
		if err != nil {
			return err
		}
		need, err = h.constructionNeedFor(ctx, infra, []string{user})
		return err
	}
	var change assignees.Change
	err := h.recheckedTx(ctx, refType, table, id, user, check,
		func(tx pgx.Tx) error { return need.denied(ctx, tx) }, // beim Herausnehmen leer
		func(tx pgx.Tx) (err error) {
			if join {
				change, err = assignees.Add(ctx, tx, refType, id, []string{user}, actor)
			} else {
				change, err = assignees.Remove(ctx, tx, refType, id, user, actor)
			}
			if err != nil || !change.Changed() {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE `+table+` SET updated_at = NOW()`+staffManualSQL(refType)+` WHERE id = $1::uuid`, id)
			return err
		})
	if err != nil {
		return err
	}
	assignees.Notify(ctx, refType, id, change, actor)
	return nil
}
