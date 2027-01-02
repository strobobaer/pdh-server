package web

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Lagerverantwortliche Person (storage_nodes.keeper_id, Migration 791): eingetragen am Lagerort unter „Bearbeiten“, gilt
// auch für die Unterorte ohne eigenen Eintrag. Sie vervollständigt, was in der PDH-App grob angelegt wurde.

const storageKeeperActive = `u.active AND NOT u.is_system_user AND NOT u.is_bot`

// storageKeeper: die eingetragene Person des Orts; geerbt = sie steht an einem Ort darüber. Nicht mehr aktive zählen nicht.
func (h *Handler) storageKeeper(ctx context.Context, node string) (id, name string, inherited bool, err error) {
	if h.db == nil || !bareUUIDRe.MatchString(node) {
		return "", "", false, nil
	}
	var depth int
	err = h.db.QueryRow(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, keeper_id, 0 AS n FROM storage_nodes WHERE id = $1::uuid
			UNION ALL SELECT s.id, s.parent_id, s.keeper_id, up.n + 1 FROM storage_nodes s JOIN up ON s.id = up.parent_id WHERE up.n < 30)
		SELECT u.id::text, TRIM(u.first_name || ' ' || u.last_name), up.n FROM up JOIN users u ON u.id = up.keeper_id
		WHERE `+storageKeeperActive+` ORDER BY up.n LIMIT 1`, node).Scan(&id, &name, &depth)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	return id, name, depth > 0, err
}

// storageKeeperOptions: wählbar ist, wer das Lager bearbeiten darf (den Ort prüft das Speichern); keep, die gespeicherte
// Person, bleibt in der Auswahl.
func (h *Handler) storageKeeperOptions(ctx context.Context, keep string) []partnerOption {
	return h.simpleOptions(ctx, `SELECT u.id::text, TRIM(u.first_name || ' ' || u.last_name) FROM users u
		WHERE (u.id::text = ANY(string_to_array($1, ',')) AND `+storageKeeperActive+`) OR u.id::text = $2 ORDER BY lower(u.last_name), lower(u.first_name), u.id`,
		strings.Join(h.usersWithPerm(ctx, "inventory.edit", ""), ","), keep)
}

// fillStorageKeepers: die eingetragenen Personen in den Baum und die Auswahl für „Bearbeiten“ im Lagerbaum. Ohne die
// gespeicherten Werte fehlt das Feld ganz (Keepers leer), damit Speichern niemanden austrägt.
func (h *Handler) fillStorageKeepers(ctx context.Context, data *StoragePageData) {
	if h.db == nil || !data.CanEdit {
		return
	}
	own := map[string]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, keeper_id::text FROM storage_nodes WHERE keeper_id IS NOT NULL`)
	if err == nil {
		var id, person string
		_, err = pgx.ForEachRow(rows, []any{&id, &person}, func() error { own[id] = person; return nil })
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("lagerverantwortliche personen laden")
		return
	}
	var set func(ns []StorageNodeView)
	set = func(ns []StorageNodeView) {
		for i := range ns {
			ns[i].KeeperOwn = own[ns[i].ID]
			set(ns[i].Children)
		}
	}
	set(data.Tree)
	data.Keepers = h.storageKeeperOptions(ctx, "")
}

// usersWithPermAt: wer von ids das Recht an diesem Lagerort hat (ohne Ort: irgendwo).
func (h *Handler) usersWithPermAt(ctx context.Context, ids []string, perm, node string) ([]string, error) {
	if node == "" {
		return ids, nil
	}
	var out []string
	for _, id := range ids {
		var active bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND active)`, id).Scan(&active); err != nil {
			return nil, err
		} else if !active {
			continue
		}
		role, err := h.roleOf(ctx, id)
		if err != nil {
			return nil, err
		}
		check, _, err := h.recordPermCheck(ctx, id, role, "storage", node)
		if err != nil {
			return nil, err
		}
		if check(perm) {
			out = append(out, id)
		}
	}
	return out, nil
}

// storageKeeperCheck: darf person für den Ort eingetragen werden? Wer schon eingetragen ist, darf es bleiben. why = Ablehnung.
func (h *Handler) storageKeeperCheck(ctx context.Context, node, person string) (why string, err error) {
	if !bareUUIDRe.MatchString(person) {
		return "Ungültige Auswahl.", nil
	}
	var same bool
	if err := h.db.QueryRow(ctx, `SELECT keeper_id IS NOT DISTINCT FROM $2::uuid FROM storage_nodes WHERE id = $1::uuid`, node, person).Scan(&same); err != nil || same {
		return "", err
	}
	ok, err := h.usersWithPermAt(ctx, []string{person}, "inventory.edit", node)
	if err == nil && len(ok) == 0 {
		why = "Diese Person darf das Lager hier nicht bearbeiten. Bitte zuerst das Recht „Lager bearbeiten“ geben."
	}
	return why, err
}

// storageKeeperSet: die Person aus dem Formular eintragen ("" = keine eigene). changed = es gab eine Änderung.
func (h *Handler) storageKeeperSet(ctx context.Context, node, person string) (changed bool, err error) {
	tag, err := h.db.Exec(ctx, `UPDATE storage_nodes SET keeper_id = NULLIF($2, '')::uuid, updated_at = now()
		WHERE id = $1::uuid AND keeper_id IS DISTINCT FROM NULLIF($2, '')::uuid`, node, person)
	return err == nil && tag.RowsAffected() > 0, err
}

// intakeRecipients: wer Neues aus der App vervollständigt – die Person am Lagerort, sonst die Bereichsadministratoren
// (adminPerm), sonst die Administratoren.
func (h *Handler) intakeRecipients(ctx context.Context, node, adminPerm string) ([]string, error) {
	id, _, _, err := h.storageKeeper(ctx, node)
	if err != nil || id != "" {
		return []string{id}, err
	}
	ids, err := h.usersWithPermAt(ctx, h.usersWithPerm(ctx, adminPerm, ""), adminPerm, node)
	if err != nil || len(ids) > 0 {
		return ids, err
	}
	return h.adminIDs(ctx), nil
}

// intakeNotify meldet ein in der App angelegtes Teil oder Werkzeug. Wer es selbst angelegt hat und zuständig ist, bekommt
// keine Nachricht. Ein Fehler steht im Protokoll; angelegt ist angelegt.
func (h *Handler) intakeNotify(ctx context.Context, what, title, place, node, url, adminPerm, by, byName string) {
	to, err := h.intakeRecipients(ctx, node, adminPerm)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("lagerverantwortliche person ermitteln")
		return
	}
	if len(to) == 1 && to[0] == by {
		return
	}
	body := "📱 " + what + " in der App neu angelegt, bitte vervollständigen: " + title
	if place != "" {
		body += "\nLagerort: " + place
	}
	h.systemNotify(ctx, to, body+"\nAngelegt von "+byName+"\n"+url)
}
