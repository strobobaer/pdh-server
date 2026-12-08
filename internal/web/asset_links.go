package web

// Verknüpfungen zwischen Geräten (Betriebsmittel Teil 1, Entwurf 5.2):
// Standort, „Gehört zu“ und „Versorgt“ zwischen Anlagen (Tabelle asset_links).
// Dieses Paket lädt die Verknüpfungen (mit Sicht je Ende) und speichert sie
// mit allen Regeln: Recht am Gerät, Sicht auf das Ziel, Abteilung, Kreisprüfung,
// gleichzeitige Bearbeitung und Historie an beiden Enden.

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	assetKindInfra       = "infrastructure"
	roleLocatedAt        = "located_at"
	rolePartOf           = "part_of"
	roleSupplies         = "supplies"
	assetLinkForeign     = movesForeign        // „Anlage einer anderen Abteilung“
	assetLinkForeignKept = syncMapForeignLabel // „… – bleibt erhalten“

	assetLinkPositionMax = 200
	assetLinkDepthMax    = 50
)

// assetLinkEnd: das andere Ende einer Verknüpfung. Ohne Sicht bleibt nur die Kennung.
type assetLinkEnd struct {
	ID, Name, Path, Type, TypeLabel, TypeIcon, Group string
	Visible                                          bool
	Inactive                                         bool   // nur beim Standort: Ziel nicht mehr aktiv oder ausgeblendet
	NextDue                                          string // nächste Fälligkeit (TT.MM.JJJJ) Prüfung/Gefährdungsbeurteilung
}

type assetLink struct {
	ID, Role, Position, Note string
	Other                    assetLinkEnd // das jeweils andere Ende
}

type assetLinkSet struct {
	LocatedAt *assetLink
	PartOf    []assetLink
	Supplies  []assetLink
	Incoming  []assetLink // Gegenrichtung: Verknüpfungen mit to_id = diese Anlage (Other = das Gerät)
}

// Count: Zahl aller Verknüpfungen (für die Zahl am Reiter).
func (s assetLinkSet) Count() int {
	n := len(s.PartOf) + len(s.Supplies) + len(s.Incoming)
	if s.LocatedAt != nil {
		n++
	}
	return n
}

// assetLinkError: Fehler mit HTTP-Status; Msg ist der deutsche Text (zugleich Übersetzungsschlüssel).
type assetLinkError struct {
	Status int
	Msg    string
}

func (e *assetLinkError) Error() string { return e.Msg }

func newAssetLinkError(status int, err error) error {
	return &assetLinkError{Status: status, Msg: err.Error()}
}

// assetLinkInput: die Felder des Formulars „Standort und Zugehörigkeit“.
type assetLinkInput struct {
	LocatedAt, LocatedAtFrom    string
	PartOfShown, PartOfKeep     []string          // Link-Kennungen
	PartOfPos                   map[string]string // Link-Kennung → Position
	PartOfAdd, PartOfAddPos     string
	SuppliesShown, SuppliesKeep []string
	SuppliesAdd                 string
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func formList(r *http.Request, key string) []string {
	var out []string
	for _, v := range r.PostForm[key] {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parseAssetLinkForm liest das Formular (Felder wie in Task 6 beschrieben).
func parseAssetLinkForm(r *http.Request) assetLinkInput {
	_ = r.ParseForm()
	in := assetLinkInput{
		LocatedAt:     strings.TrimSpace(r.PostFormValue("located_at")),
		LocatedAtFrom: strings.TrimSpace(r.PostFormValue("located_at_from")),
		PartOfShown:   formList(r, "part_of_shown"),
		PartOfKeep:    formList(r, "part_of_keep"),
		PartOfPos:     map[string]string{},
		PartOfAdd:     strings.TrimSpace(r.PostFormValue("part_of_add")),
		PartOfAddPos:  clipRunes(strings.TrimSpace(r.PostFormValue("part_of_add_pos")), assetLinkPositionMax),
		SuppliesShown: formList(r, "supplies_shown"),
		SuppliesKeep:  formList(r, "supplies_keep"),
		SuppliesAdd:   strings.TrimSpace(r.PostFormValue("supplies_add")),
	}
	for _, id := range in.PartOfShown {
		if v, ok := r.PostForm["part_of_pos_"+id]; ok && len(v) > 0 {
			in.PartOfPos[id] = clipRunes(strings.TrimSpace(v[0]), assetLinkPositionMax)
		}
	}
	return in
}

// ── Laden ──

// loadAssetLinks lädt die Verknüpfungen einer Anlage in beide Richtungen.
// part_of, supplies und Incoming zeigen nur aktive, nicht ausgeblendete andere
// Enden; der Standort wird immer geladen (sonst sperrte „Inzwischen geändert“
// das Gerät dauerhaft). Je anderem Ende wird die Sicht einmal geprüft.
func (h *Handler) loadAssetLinks(r *http.Request, infraID string) (assetLinkSet, error) {
	var set assetLinkSet
	ctx := r.Context()
	type rowT struct {
		link   assetLink
		active bool
		name   string
		typ    string
		path   string
	}
	read := func(q string) ([]rowT, error) {
		rs, err := h.db.Query(ctx, q, infraID)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		var out []rowT
		for rs.Next() {
			var x rowT
			if err := rs.Scan(&x.link.ID, &x.link.Role, &x.link.Position, &x.link.Note, &x.link.Other.ID, &x.name, &x.typ, &x.active, &x.path); err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, rs.Err()
	}
	const sel = `SELECT l.id::text, l.role, l.position, l.note, `
	outgoing, err := read(sel + `l.to_id::text, i.name, i.type::text, (i.active AND i.hidden_at IS NULL), ` + assetPathExpr("i.id") + `
		FROM asset_links l JOIN infrastructure i ON i.id = l.to_id
		WHERE l.from_kind = 'infrastructure' AND l.from_id = $1::uuid AND l.to_kind = 'infrastructure'
		  AND l.role IN ('located_at', 'part_of', 'supplies')
		  AND (l.role = 'located_at' OR (i.active AND i.hidden_at IS NULL))
		ORDER BY l.role, lower(i.name), l.id`)
	if err != nil {
		return set, err
	}
	incoming, err := read(sel + `l.from_id::text, i.name, i.type::text, (i.active AND i.hidden_at IS NULL), ` + assetPathExpr("i.id") + `
		FROM asset_links l JOIN infrastructure i ON i.id = l.from_id
		WHERE l.to_kind = 'infrastructure' AND l.to_id = $1::uuid AND l.from_kind = 'infrastructure'
		  AND l.role IN ('located_at', 'part_of', 'supplies')
		  AND i.active AND i.hidden_at IS NULL
		ORDER BY l.role, lower(i.name), l.id`)
	if err != nil {
		return set, err
	}

	seen := map[string]bool{}
	visible := func(id string) bool {
		v, ok := seen[id]
		if !ok {
			v = h.syncMayViewAsset(r, id)
			seen[id] = v
		}
		return v
	}
	var dueIDs []string
	fill := func(x rowT) assetLink {
		l := x.link
		if !visible(l.Other.ID) {
			l.Other = assetLinkEnd{ID: l.Other.ID}
			return l
		}
		l.Other.Visible = true
		l.Other.Name = x.name
		l.Other.Path = x.path
		l.Other.Type = x.typ
		l.Other.TypeLabel = infraTypeLabel(x.typ)
		l.Other.TypeIcon = infraTypeIcon(x.typ)
		l.Other.Group = infraTypeGroupLabel(infraTypeGroup(x.typ))
		if !x.active {
			l.Other.Inactive = true // nur beim Standort möglich
		} else {
			dueIDs = append(dueIDs, l.Other.ID)
		}
		return l
	}
	for _, x := range outgoing {
		l := fill(x)
		switch x.link.Role {
		case roleLocatedAt:
			c := l
			set.LocatedAt = &c
		case rolePartOf:
			set.PartOf = append(set.PartOf, l)
		case roleSupplies:
			set.Supplies = append(set.Supplies, l)
		}
	}
	for _, x := range incoming {
		set.Incoming = append(set.Incoming, fill(x))
	}

	// nächste Fälligkeit: eine Abfrage für alle sichtbaren, aktiven Enden
	if len(dueIDs) > 0 {
		due := map[string]string{}
		rs, err := h.db.Query(ctx, `SELECT infrastructure_id::text, to_char(min(next_due), 'DD.MM.YYYY')
			FROM infra_obligations
			WHERE infrastructure_id = ANY($1::uuid[]) AND kind IN ('inspection', 'risk_assessment')
			  AND `+obligationNotSuperseded("infra_obligations")+` AND next_due IS NOT NULL
			GROUP BY infrastructure_id`, dueIDs)
		if err == nil {
			for rs.Next() {
				var id, d string
				if rs.Scan(&id, &d) == nil {
					due[id] = d
				}
			}
			rs.Close()
		}
		apply := func(l *assetLink) {
			if l.Other.Visible && !l.Other.Inactive {
				l.Other.NextDue = due[l.Other.ID]
			}
		}
		if set.LocatedAt != nil {
			apply(set.LocatedAt)
		}
		for i := range set.PartOf {
			apply(&set.PartOf[i])
		}
		for i := range set.Supplies {
			apply(&set.Supplies[i])
		}
		for i := range set.Incoming {
			apply(&set.Incoming[i])
		}
	}
	return set, nil
}

// ── Historie ──

// assetLinkHistoryTx schreibt eine Historienzeile an der Anlage refID (nur Kennungen bzw. Texte, nie Namen).
func assetLinkHistoryTx(ctx context.Context, tx pgx.Tx, field, refID, oldID, newID, userID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('infrastructure', $1::uuid, 'update', $2, $3, $4, '', NULLIF($5, '')::uuid)`,
		refID, field, oldID, newID, userID)
	return err
}

// ── Speichern ──

func inList(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func diffList(shown, keep []string) []string {
	var out []string
	for _, id := range shown {
		if !inList(keep, id) {
			out = append(out, id)
		}
	}
	return out
}

// saveAssetLinks speichert das Formular „Standort und Zugehörigkeit“ nach den Regeln 1–12 des Plans.
func (h *Handler) saveAssetLinks(r *http.Request, infraID string, in assetLinkInput) (string, error) {
	ctx := r.Context()
	if !isUUIDString(infraID) {
		return "", newAssetLinkError(http.StatusNotFound, uiError("Anlage nicht gefunden"))
	}
	if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID) {
		return "", newAssetLinkError(http.StatusForbidden, uiError("Keine Berechtigung, diese Anlage zu bearbeiten"))
	}
	userID := ""
	if u := getUser(r); u != nil {
		userID = u.ID
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	var devType string
	if err := tx.QueryRow(ctx, `SELECT type::text FROM infrastructure WHERE id = $1::uuid FOR UPDATE`, infraID).Scan(&devType); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", newAssetLinkError(http.StatusNotFound, uiError("Anlage nicht gefunden"))
		}
		return "", err
	}
	// Kreisprüfung: alle Zugänge über „Gehört zu“ serialisieren (vor jeder Kreisprüfung)
	if in.PartOfAdd != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh_asset_links_part_of'))`); err != nil {
			return "", err
		}
	}

	// aktueller Standort – ungefiltert gelesen
	var curLinkID, curTo string
	err = tx.QueryRow(ctx, `SELECT id::text, to_id::text FROM asset_links
		WHERE from_kind = 'infrastructure' AND from_id = $1::uuid AND role = 'located_at' FOR UPDATE`, infraID).Scan(&curLinkID, &curTo)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if curTo != in.LocatedAtFrom {
		return "", newAssetLinkError(http.StatusConflict, uiError("Inzwischen geändert – jemand hat die Verknüpfungen schon geändert. Bitte die Seite neu laden."))
	}

	changed := false
	var notes []string

	// neues Ziel prüfen (Regel 5)
	checkTarget := func(id string) error {
		if !isUUIDString(id) {
			return newAssetLinkError(http.StatusBadRequest, uiError("Ziel nicht gefunden oder nicht aktiv"))
		}
		if id == infraID {
			return newAssetLinkError(http.StatusBadRequest, uiError("Eine Anlage kann nicht mit sich selbst verknüpft werden."))
		}
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid AND active AND hidden_at IS NULL)`, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return newAssetLinkError(http.StatusBadRequest, uiError("Ziel nicht gefunden oder nicht aktiv"))
		}
		if !h.syncMayViewAsset(r, id) {
			return newAssetLinkError(http.StatusForbidden, uiError("Keine Berechtigung für das Ziel"))
		}
		return nil
	}

	// Standort (Regeln 4, 4a)
	if in.LocatedAt != in.LocatedAtFrom {
		if curTo != "" && !h.syncMayViewAsset(r, curTo) {
			return "", newAssetLinkError(http.StatusForbidden, uiError("Der Standort liegt in einer anderen Abteilung und bleibt erhalten."))
		}
		if in.LocatedAt != "" {
			if err := checkTarget(in.LocatedAt); err != nil {
				return "", err
			}
		}
		if curLinkID != "" {
			if _, err := tx.Exec(ctx, `DELETE FROM asset_links WHERE id = $1::uuid`, curLinkID); err != nil {
				return "", err
			}
		}
		if in.LocatedAt != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, created_by, updated_by)
				VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'located_at', NULLIF($3, '')::uuid, NULLIF($3, '')::uuid)`,
				infraID, in.LocatedAt, userID); err != nil {
				if assetLinkIsUnique(err) {
					return "", newAssetLinkError(http.StatusConflict, uiError("Inzwischen geändert – jemand hat die Verknüpfungen schon geändert. Bitte die Seite neu laden."))
				}
				return "", err
			}
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_located_at", infraID, curTo, in.LocatedAt, userID); err != nil {
			return "", err
		}
		if curTo != "" {
			if err := assetLinkHistoryTx(ctx, tx, "linked_located_at", curTo, infraID, "", userID); err != nil {
				return "", err
			}
		}
		if in.LocatedAt != "" {
			if err := assetLinkHistoryTx(ctx, tx, "linked_located_at", in.LocatedAt, "", infraID, userID); err != nil {
				return "", err
			}
		}
		changed = true
	}

	// Neu: „Gehört zu“ und „Versorgt“ (Regeln 5–7, 10)
	add := func(role, target, pos string) error {
		if err := checkTarget(target); err != nil {
			return err
		}
		if role == roleSupplies && !assetLinkSuppliesAllowed(devType) {
			return newAssetLinkError(http.StatusBadRequest, uiError("„Versorgt“ gibt es nur bei Druckgeräten und Hydraulikaggregaten."))
		}
		if role == rolePartOf {
			var cycle bool
			if err := tx.QueryRow(ctx, `WITH RECURSIVE up(id, depth) AS (
					SELECT $2::uuid, 0
					UNION
					SELECT l.to_id, up.depth + 1 FROM asset_links l JOIN up ON l.from_id = up.id
					WHERE l.from_kind = 'infrastructure' AND l.to_kind = 'infrastructure' AND l.role = 'part_of' AND up.depth < $3
				) SELECT EXISTS (SELECT 1 FROM up WHERE id = $1::uuid)`, infraID, target, assetLinkDepthMax).Scan(&cycle); err != nil {
				return err
			}
			if cycle {
				return newAssetLinkError(http.StatusBadRequest, uiError("„Gehört zu“ würde einen Kreis bilden."))
			}
		}
		var newID string
		err := tx.QueryRow(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, position, created_by, updated_by)
			VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, $3, $4, NULLIF($5, '')::uuid, NULLIF($5, '')::uuid)
			ON CONFLICT (from_kind, from_id, role, to_kind, to_id) DO NOTHING RETURNING id::text`,
			infraID, target, role, pos, userID).Scan(&newID)
		if errors.Is(err, pgx.ErrNoRows) {
			notes = append(notes, uiError("Die Anlage ist schon verknüpft").Error())
			return nil
		}
		if err != nil {
			return err
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_"+role, infraID, "", target, userID); err != nil {
			return err
		}
		if err := assetLinkHistoryTx(ctx, tx, "linked_"+role, target, "", infraID, userID); err != nil {
			return err
		}
		changed = true
		return nil
	}
	if in.PartOfAdd != "" {
		if err := add(rolePartOf, in.PartOfAdd, clipRunes(in.PartOfAddPos, assetLinkPositionMax)); err != nil {
			return "", err
		}
	}
	if in.SuppliesAdd != "" {
		if err := add(roleSupplies, in.SuppliesAdd, ""); err != nil {
			return "", err
		}
	}

	// Entfernen (Regel 8): nur angezeigte, nicht behaltene, sichtbare Zeilen dieses Geräts
	remove := func(role string, ids []string) error {
		for _, id := range ids {
			if !isUUIDString(id) {
				continue
			}
			var to string
			err := tx.QueryRow(ctx, `SELECT to_id::text FROM asset_links
				WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $2::uuid AND role = $3 FOR UPDATE`,
				id, infraID, role).Scan(&to)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if !h.syncMayViewAsset(r, to) {
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM asset_links WHERE id = $1::uuid`, id); err != nil {
				return err
			}
			if err := assetLinkHistoryTx(ctx, tx, "link_"+role, infraID, to, "", userID); err != nil {
				return err
			}
			if err := assetLinkHistoryTx(ctx, tx, "linked_"+role, to, infraID, "", userID); err != nil {
				return err
			}
			changed = true
		}
		return nil
	}
	removedPart := diffList(in.PartOfShown, in.PartOfKeep)
	if err := remove(rolePartOf, removedPart); err != nil {
		return "", err
	}
	if err := remove(roleSupplies, diffList(in.SuppliesShown, in.SuppliesKeep)); err != nil {
		return "", err
	}

	// Positionen (Regel 9): nur angezeigte und behaltene Zeilen mit sichtbarem Ziel
	keepIDs := make([]string, 0, len(in.PartOfShown))
	for _, id := range in.PartOfShown {
		if inList(in.PartOfKeep, id) && isUUIDString(id) {
			keepIDs = append(keepIDs, id)
		}
	}
	sort.Strings(keepIDs)
	for _, id := range keepIDs {
		pos, ok := in.PartOfPos[id]
		if !ok {
			continue
		}
		pos = clipRunes(pos, assetLinkPositionMax)
		var to, old string
		err := tx.QueryRow(ctx, `SELECT to_id::text, position FROM asset_links
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $2::uuid AND role = 'part_of' FOR UPDATE`,
			id, infraID).Scan(&to, &old)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		if old == pos || !h.syncMayViewAsset(r, to) {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE asset_links SET position = $2, updated_by = NULLIF($3, '')::uuid, updated_at = NOW()
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $4::uuid AND role = 'part_of'`,
			id, pos, userID, infraID); err != nil {
			return "", err
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_position", infraID, old, pos, userID); err != nil {
			return "", err
		}
		changed = true
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	if !changed {
		if len(notes) > 0 {
			return strings.Join(notes, " "), nil
		}
		return uiError("Keine Änderung").Error(), nil
	}
	return uiError("Standort und Zugehörigkeit gespeichert").Error(), nil
}

// assetLinkIsUnique: Verletzung einer Eindeutigkeit (gleichzeitiger zweiter Standort).
func assetLinkIsUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}
