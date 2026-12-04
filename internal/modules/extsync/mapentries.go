package extsync

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Zuordnungslisten (Entwurf 3.3–3.5): Die Nummer des Fremdsystems wird EINMAL je
// Profil einer PDH-Kennung zugeordnet. Je Art zeigt die Kennung auf eine andere
// Tabelle:
//
//	asset            -> infrastructure.id   (Anlage)
//	asset_part       -> infrastructure.id   (Anlagenteil = Unteranlage)
//	category         -> categories.id       (Kategorie der Störung bzw. des Tickets)
//	downtime_reason  -> downtime_reasons.id (Stillstandsgrund: Störung und Stillstand)
//	setup_reason     -> setup_reasons.id    (Rüstgrund, Gruppe setup: Rüstzeit)
//
// Eine Nummer ohne Zuordnung ist kein Fehler: die Meldung kommt ohne Anlage,
// Kategorie oder Grund herein und die Nummer erscheint in der Liste „nicht
// zugeordnet“ (seen_at gesetzt, target_id leer).
const (
	KindAsset          = "asset"
	KindAssetPart      = "asset_part"
	KindCategory       = "category"
	KindDowntimeReason = "downtime_reason"
	KindSetupReason    = "setup_reason"
)

// MapKinds sind alle Arten von Zuordnungslisten in der Reihenfolge der Oberfläche.
var MapKinds = []string{KindAsset, KindAssetPart, KindCategory, KindDowntimeReason, KindSetupReason}

// MapKindLabel ist der Name einer Zuordnungsliste für die Anzeige.
func MapKindLabel(kind string) string {
	switch kind {
	case KindAsset:
		return "Anlage"
	case KindAssetPart:
		return "Anlagenteil"
	case KindCategory:
		return "Kategorie"
	case KindDowntimeReason:
		return "Stillstandsgrund"
	case KindSetupReason:
		return "Rüstgrund"
	}
	return kind
}

// MapEntry ordnet eine Nummer des Fremdsystems einer PDH-Kennung zu. TargetID nil
// heißt „gesehen, aber (noch) nicht zugeordnet“.
// GroupID, UserID, ResponsibleID: Zuständigkeit dieses Eintrags (nur Liste
// „Kategorie“, Migration 245) – überschreibt beim Anlegen die Vorgabe der Kategorie.
type MapEntry struct {
	ID, ProfileID, Kind, ForeignKey string
	TargetID                        *string
	SeenAt                          *time.Time
	GroupID, UserID, ResponsibleID  *string
}

// Mapped sagt, ob die Nummer einer PDH-Kennung zugeordnet ist.
func (e MapEntry) Mapped() bool { return e.TargetID != nil && *e.TargetID != "" }

// MapTarget: Ziel einer Nummer – die PDH-Kennung und (nur Liste „Kategorie“)
// die Zuständigkeit des Eintrags; nil = keine Angabe in der Liste.
type MapTarget struct {
	ID                             string
	GroupID, UserID, ResponsibleID *string
}

// HasAssign: der Eintrag trägt mindestens eine Angabe zur Zuständigkeit.
func (m MapTarget) HasAssign() bool {
	return m.GroupID != nil || m.UserID != nil || m.ResponsibleID != nil
}

// MapTargets liefert je Art die Zuordnungen Nummer -> Ziel. Nicht zugeordnete
// Nummern fehlen, ebenso Einträge, deren Ziel es nicht mehr gibt. Ein Lauf lädt die
// Listen EINMAL und schlägt dann im Speicher nach (Entwurf 3.9: keine Abfrage je Zeile).
func (s *Store) MapTargets(ctx context.Context, profileID string) (map[string]map[string]MapTarget, error) {
	rows, err := s.db.Query(ctx, `
		SELECT kind, foreign_key, target_id::text,
			assign_group_id::text, assign_user_id::text, responsible_user_id::text
		FROM sync_map_entries
		WHERE profile_id = $1::uuid AND target_id IS NOT NULL
		  AND CASE kind WHEN 'category' THEN EXISTS (SELECT 1 FROM categories c WHERE c.id = target_id)
		                WHEN 'downtime_reason' THEN EXISTS (SELECT 1 FROM downtime_reasons d WHERE d.id = target_id)
		                WHEN 'setup_reason' THEN EXISTS (SELECT 1 FROM setup_reasons s WHERE s.id = target_id)
		                ELSE EXISTS (SELECT 1 FROM infrastructure i WHERE i.id = target_id) END
		ORDER BY kind, foreign_key`, profileID)
	if err != nil {
		return nil, fmt.Errorf("abgleich: zuordnungslisten lesen: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]MapTarget{}
	for rows.Next() {
		var kind, key string
		var t MapTarget
		if err := rows.Scan(&kind, &key, &t.ID, &t.GroupID, &t.UserID, &t.ResponsibleID); err != nil {
			return nil, err
		}
		if out[kind] == nil {
			out[kind] = map[string]MapTarget{}
		}
		out[kind][key] = t
	}
	return out, rows.Err()
}

// ListMapEntries liefert die Einträge einer Art samt „nicht zugeordnet“: erst die
// zugeordneten (nach Nummer), dann die nur gesehenen. kind leer = alle Arten.
func (s *Store) ListMapEntries(ctx context.Context, profileID, kind string) ([]MapEntry, error) {
	return listMapEntries(ctx, s.db, profileID, kind)
}

func listMapEntries(ctx context.Context, q mapQuerier, profileID, kind string) ([]MapEntry, error) {
	rows, err := q.Query(ctx, `
		SELECT id::text, profile_id::text, kind, foreign_key, target_id::text, seen_at,
			assign_group_id::text, assign_user_id::text, responsible_user_id::text
		FROM sync_map_entries
		WHERE profile_id = $1::uuid AND ($2 = '' OR kind = $2)
		ORDER BY kind, (target_id IS NULL), foreign_key`, profileID, kind)
	if err != nil {
		return nil, fmt.Errorf("abgleich: zuordnungslisten lesen: %w", err)
	}
	defer rows.Close()
	var out []MapEntry
	for rows.Next() {
		var e MapEntry
		if err := rows.Scan(&e.ID, &e.ProfileID, &e.Kind, &e.ForeignKey, &e.TargetID, &e.SeenAt,
			&e.GroupID, &e.UserID, &e.ResponsibleID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetMapEntry ordnet eine Nummer einer PDH-Kennung zu (targetID leer = Zuordnung
// aufheben, der Eintrag bleibt als „nicht zugeordnet“ stehen).
func (s *Store) SetMapEntry(ctx context.Context, profileID, kind, foreignKey, targetID string) error {
	if strings.TrimSpace(foreignKey) == "" {
		return fmt.Errorf("abgleich: nummer fehlt")
	}
	var target any
	if t := strings.TrimSpace(targetID); t != "" {
		target = t
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO sync_map_entries (profile_id, kind, foreign_key, target_id, seen_at)
		VALUES ($1::uuid, $2, $3, $4::uuid, now())
		ON CONFLICT (profile_id, kind, foreign_key)
		DO UPDATE SET target_id = EXCLUDED.target_id, seen_at = now(), updated_at = now()`,
		profileID, kind, strings.TrimSpace(foreignKey), target)
	if err != nil {
		return fmt.Errorf("abgleich: zuordnung speichern: %w", err)
	}
	return nil
}

// DeleteMapEntry entfernt eine Nummer ganz aus der Liste (auch aus „gesehen“).
func (s *Store) DeleteMapEntry(ctx context.Context, profileID, kind, foreignKey string) error {
	_, err := s.db.Exec(ctx, `
		DELETE FROM sync_map_entries
		WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3`, profileID, kind, foreignKey)
	if err != nil {
		return fmt.Errorf("abgleich: zuordnung löschen: %w", err)
	}
	return nil
}

// NoteMapSeen merkt die im Lauf gesehenen Nummern ohne Zuordnung, damit sie in der
// Liste „nicht zugeordnet“ erscheinen. Bereits zugeordnete Nummern bleiben
// unberührt; ein Fehler hält den Lauf nicht an (die Zuordnung selbst steht schon).
func (s *Store) NoteMapSeen(ctx context.Context, profileID, kind string, keys []string) {
	if len(keys) == 0 {
		return
	}
	_, _ = s.db.Exec(ctx, `
		INSERT INTO sync_map_entries (profile_id, kind, foreign_key, seen_at)
		SELECT $1::uuid, $2, k, now() FROM unnest($3::text[]) AS k
		WHERE k <> ''
		ON CONFLICT (profile_id, kind, foreign_key)
		DO UPDATE SET seen_at = now()`, profileID, kind, keys)
}
