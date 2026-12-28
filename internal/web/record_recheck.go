package web

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
)

// Erneute Prüfung unter der Schreibsperre: Zwischen Prüfung und Schreiben kann ein Vorgang abgeschlossen oder
// umgehängt, ein Recht entzogen oder die Anlage in Bau genommen werden. Die Rechteprüfung liest über viele Wege
// aus dem Verbindungsvorrat; innerhalb der Transaktion wäre das eine zweite Verbindung (Stillstand bei vollem
// Vorrat). Deshalb: Stand merken, prüfen, sperren, Stand unter der Sperre mit derselben Verbindung vergleichen.
// Ist er ein anderer, beginnt alles von vorn.

// appConflictErr: der Vorgang ist inzwischen ein anderer (→ 409 app_conflict).
type appConflictErr struct{ msg string }

func (e appConflictErr) Error() string { return e.msg }

var errRecordChanged = appConflictErr{"Der Vorgang wurde inzwischen geändert – bitte neu laden."}

const recordRecheckTries = 3

// recordAfterCheck: Haltepunkt für Tests (zwischen Prüfung und Sperre).
var recordAfterCheck = func() {}

// recordStamp: Prüfsummen über alles in der Datenbank, wovon Zustand, Sicht und Recht einer Person an einem
// Vorgang abhängen. person getrennt: Rolle und Abteilung stehen in der Anfrage fest und lassen sich nicht neu prüfen.
type recordStamp struct{ record, person string }

func readRecordStamp(ctx context.Context, q assignees.Q, refType, table, id, user string) (s recordStamp, err error) {
	err = q.QueryRow(ctx, `SELECT md5(concat_ws('|', r.xmin::text,
			(SELECT string_agg(a.user_id::text, ',' ORDER BY a.position, a.user_id) FROM record_assignees a WHERE a.ref_type = $3 AND a.ref_id = r.id),
			(SELECT g.department_id::text FROM user_groups g WHERE g.id = r.assigned_group_id),
			(SELECT string_agg(d.department_id::text, ',' ORDER BY d.department_id) FROM infrastructure_department d WHERE d.infrastructure_id = r.infrastructure_id),
			(WITH RECURSIVE up AS (
				SELECT i.id, i.parent_id, i.construction_project_id, 0 AS depth FROM infrastructure i WHERE i.id = r.infrastructure_id
				UNION ALL SELECT p.id, p.parent_id, p.construction_project_id, up.depth + 1 FROM up JOIN infrastructure p ON p.id = up.parent_id WHERE up.depth < 50)
			 SELECT string_agg(concat(up.id, ':', up.construction_project_id), ',' ORDER BY up.depth) FROM up),
			(SELECT string_agg(pp.project_id::text, ',' ORDER BY pp.project_id) FROM project_people pp WHERE pp.user_id = u.id),
			(SELECT string_agg(gm.group_id::text, ',' ORDER BY gm.group_id) FROM user_group_members gm WHERE gm.user_id = u.id),
			(SELECT string_agg(concat(up.permission_id, up.granted, up.department_id), ',' ORDER BY up.permission_id) FROM user_permissions up WHERE up.user_id = u.id),
			(SELECT string_agg(concat(rp.permission_id, rp.department_id), ',' ORDER BY rp.permission_id, rp.department_id)
			   FROM role_permissions rp JOIN roles ro ON ro.id = rp.role_id WHERE ro.key IN (u.role::text, u.extra_role)),
			(SELECT string_agg(concat(ro.key, ':', ro.department_id), ',' ORDER BY ro.key) FROM roles ro WHERE ro.key IN (u.role::text, u.extra_role)),
			(SELECT string_agg(concat(d.id, d.parent_id, d.active, d.is_global), ',' ORDER BY d.id) FROM departments d),
			(SELECT string_agg(concat(s.key, '=', s.value), ',' ORDER BY s.key) FROM app_settings s WHERE s.key LIKE 'rights.%'))),
		md5(concat_ws('|', u.role::text, u.active, COALESCE(u.department_id::text, '-'), COALESCE(u.extra_role, '-'),
			COALESCE(u.extra_role_dept_id::text, '-'), COALESCE(u.extra_role_areas::text, '-')))
		FROM `+table+` r, users u WHERE r.id = $1::uuid AND u.id = $2::uuid`, id, user, assignees.Ref(refType)).Scan(&s.record, &s.person)
	if errors.Is(err, pgx.ErrNoRows) {
		err = appNotFoundErr{}
	}
	return s, err
}

// recheckedTx schreibt an einem Vorgang nur auf dem Stand, den check geprüft hat. check läuft vor der Transaktion
// (darf den Vorrat nutzen) und wird bei verändertem Stand wiederholt; write läuft unter der Zeilensperre und nutzt
// nur tx. first (darf fehlen) sperrt vor dem Vorgang, was in der Reihenfolge davor steht (Projektmitglieder).
func (h *Handler) recheckedTx(ctx context.Context, refType, table, id, user string, check func(context.Context) error,
	first, write func(tx pgx.Tx) error) error {
	for try := 0; try < recordRecheckTries; try++ {
		if try > 0 { // Rechte und Anlagen im Bau stehen im Zwischenspeicher
			if h.rbac != nil {
				if err := h.rbac.RefreshCache(ctx); err != nil {
					return err
				}
			}
			h.forgetConstruction()
		}
		before, err := readRecordStamp(ctx, h.db, refType, table, id, user)
		if err != nil {
			return err
		}
		if err := check(ctx); err != nil {
			return err
		}
		recordAfterCheck()
		same := false
		err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			if first != nil {
				if err := first(tx); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `SELECT 1 FROM `+table+` WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
				return err
			}
			now, err := readRecordStamp(ctx, tx, refType, table, id, user)
			if err != nil {
				return err
			}
			if now.person != before.person {
				return errRecordChanged
			}
			if same = now == before; !same {
				return nil
			}
			return write(tx)
		})
		if err != nil || same {
			return err
		}
	}
	return errRecordChanged
}

// appMayWork: die Prüfung der App für recheckedTx – sichtbar, nicht abgeschlossen und erlaubt.
func (h *Handler) appMayWork(may func() (appWorkPerms, error)) func(context.Context) error {
	return func(context.Context) error {
		p, err := may()
		switch {
		case err != nil:
			return err
		case p.Access == appWorkNotFound:
			return appNotFoundErr{}
		case p.Access != appWorkOK:
			return appForbiddenErr{"app_no_permission"}
		case p.Closed:
			return appConflictErr{"Der Vorgang ist bereits abgeschlossen."}
		case !p.Start:
			return appForbiddenErr{"app_no_permission"}
		}
		return nil
	}
}
