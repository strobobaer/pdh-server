package extsync

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pdh/internal/core/archive"
)

// Zustände eines importierten Vorgangs in der Auswahl.
const (
	PurgeStateOpen     = "offen"
	PurgeStateDone     = "erledigt"
	PurgeStateArchived = "archiviert"
)

// PurgeKinds: die Arten, die der Abgleich anlegt (Reihenfolge der Anzeige).
var PurgeKinds = []string{RefTicket, RefFault, RefSetup, RefClean, RefDowntime}

// PurgeFilter wählt Importe eines Profils aus.
type PurgeFilter struct {
	ProfileID string
	Kinds     []string        // ticket, fault, setup, clean, downtime; leer = alle
	From, To  time.Time       // Übernahme (Zeitpunkt des Herkunftseintrags, sonst Anlagezeit); Nullwert = offen
	States    []string        // offen, erledigt, archiviert; leer = alle
	Missing   map[string]bool // nur diese Fremdschlüssel (Haken „nicht mehr geliefert“); nil = Haken aus
}

// PurgeItem ist ein importierter Vorgang.
type PurgeItem struct {
	Kind, ID, ForeignKey, Title, Asset, State string
	ImportedAt, UpdatedAt                     time.Time
	OtherProfile                              bool // auch mit einem anderen Profil verknüpft
}

// purgeKindSQL liefert Tabelle, Verlaufsart, Titel-, Änderungs- und Zusatzbedingung je Art. Alles Festtexte.
func purgeKindSQL(kind string) (table, hist, title, updated, extra string, err error) {
	switch kind {
	case RefTicket, RefFault:
		k := archive.Kinds[kind]
		return k.Table, k.HistoryRef, `r.title`, `r.updated_at`, ``, nil
	case RefSetup, RefClean:
		k := archive.Kinds["setup"]
		return k.Table, k.HistoryRef, `COALESCE(NULLIF(r.note, ''), NULLIF(r.button_name, ''), '')`, `r.updated_at`,
			` AND r.kind = '` + kind + `'`, nil
	case RefDowntime:
		k := archive.Kinds["downtime"]
		return k.Table, k.HistoryRef, `COALESCE(NULLIF(r.note, ''), r.reason_name, '')`,
			`GREATEST(r.created_at, r.ended_at)`, ``, nil
	}
	return "", "", "", "", "", fmt.Errorf("abgleich: unbekannte art %q", kind)
}

// doneCond: Bedingung „erledigt“ der Art, mit Alias r.
func doneCond(kind string) string {
	key := kind
	if kind == RefClean {
		key = "setup"
	}
	c := archive.Kinds[key].DoneCond
	switch key {
	case "ticket", "fault":
		return strings.Replace(c, "status", "r.status", 1)
	}
	return strings.Replace(c, "ended_at", "r.ended_at", 1)
}

// SelectImports liefert die Vorgänge, die der Abgleich über das Profil angelegt hat: Herkunft „sync“ und
// (Verknüpfung des Profils oder Herkunftseintrag mit dessen Kennung). Damit fällt jeder von Hand angelegte
// Vorgang heraus, auch bei gleicher Anlage, gleichem Titel und gleichem Zeitpunkt, und ebenso jeder
// Vorgang eines anderen Profils.
func SelectImports(ctx context.Context, db dbConn, f PurgeFilter) ([]PurgeItem, error) {
	kinds := f.Kinds
	if len(kinds) == 0 {
		kinds = PurgeKinds
	}
	var out []PurgeItem
	for _, kind := range kinds {
		table, hist, title, updated, extra, err := purgeKindSQL(kind)
		if err != nil {
			return nil, err
		}
		q := `SELECT r.id::text, COALESCE(l.foreign_key, substring(h.message FROM '^[^|]+\|(.*)\|Aus '), ''),
				` + title + `, COALESCE((SELECT i.name FROM infrastructure i WHERE i.id = r.infrastructure_id), ''),
				CASE WHEN r.archived_at IS NOT NULL THEN 'archiviert' WHEN ` + doneCond(kind) + ` THEN 'erledigt' ELSE 'offen' END,
				COALESCE(h.created_at, r.created_at), ` + updated + `,
				EXISTS (SELECT 1 FROM sync_links o WHERE o.ref_id = r.id AND o.profile_id <> $1::uuid)
			FROM ` + table + ` r
			LEFT JOIN LATERAL (SELECT x.message, x.created_at FROM record_history x
				WHERE x.ref_type = $3 AND x.ref_id = r.id AND x.action = 'sync_origin' AND left(x.message, 37) = $1 || '|'
				ORDER BY x.created_at, x.id LIMIT 1) h ON true
			LEFT JOIN LATERAL (SELECT k.foreign_key FROM sync_links k
				WHERE k.profile_id = $1::uuid AND k.ref_type = $2 AND k.ref_id = r.id LIMIT 1) l ON true
			WHERE r.origin = 'sync'` + extra + ` AND (l.foreign_key IS NOT NULL OR h.message IS NOT NULL)
			ORDER BY COALESCE(h.created_at, r.created_at), r.id`
		rows, err := db.Query(ctx, q, f.ProfileID, kind, hist)
		if err != nil {
			return nil, fmt.Errorf("abgleich: importe auswählen: %w", err)
		}
		for rows.Next() {
			it := PurgeItem{Kind: kind}
			var upd *time.Time
			if err := rows.Scan(&it.ID, &it.ForeignKey, &it.Title, &it.Asset, &it.State, &it.ImportedAt, &upd, &it.OtherProfile); err != nil {
				rows.Close()
				return nil, fmt.Errorf("abgleich: importe auswählen: %w", err)
			}
			if upd != nil {
				it.UpdatedAt = *upd
			}
			if purgeKeep(f, it) {
				out = append(out, it)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("abgleich: importe auswählen: %w", err)
		}
	}
	return out, nil
}

// purgeKeep wendet die Filter an, die nicht in der Abfrage stehen.
func purgeKeep(f PurgeFilter, it PurgeItem) bool {
	if !f.From.IsZero() && it.ImportedAt.Before(f.From) {
		return false
	}
	if !f.To.IsZero() && !it.ImportedAt.Before(f.To) {
		return false
	}
	if len(f.States) > 0 {
		ok := false
		for _, s := range f.States {
			if s == it.State {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if f.Missing != nil && !f.Missing[it.ForeignKey] {
		return false
	}
	return true
}

// ImportCount: Zahl der Importe je Profil und Art.
type ImportCount struct {
	ProfileID, ProfileName, Kind string
	Open, Done, Archived         int
	ProfileGone                  bool
}

// ImportCounts zählt die Importe je Profil und Art – auch die von Profilen, die es nicht mehr gibt
// (erkannt am Herkunftseintrag; dort steht der Name nur im Protokoll „Importe löschen“, sonst fehlt er).
func ImportCounts(ctx context.Context, db dbConn) ([]ImportCount, error) {
	byKey := map[string]*ImportCount{}
	var order []string
	for _, kind := range PurgeKinds {
		table, hist, _, _, extra, err := purgeKindSQL(kind)
		if err != nil {
			return nil, err
		}
		// Profil-Kennung = erstes Feld des Herkunftseintrags; Zeilen ohne Eintrag (nur Verknüpfung) über sync_links.
		q := `SELECT pid, COALESCE(p.name, pu.profile_name, ''), p.id IS NULL,
				count(*) FILTER (WHERE st = 'offen'), count(*) FILTER (WHERE st = 'erledigt'), count(*) FILTER (WHERE st = 'archiviert')
			FROM (
				SELECT COALESCE(l.profile_id::text, left(h.message, 36)) AS pid,
					CASE WHEN r.archived_at IS NOT NULL THEN 'archiviert' WHEN ` + doneCond(kind) + ` THEN 'erledigt' ELSE 'offen' END AS st
				FROM ` + table + ` r
				LEFT JOIN LATERAL (SELECT x.message FROM record_history x
					WHERE x.ref_type = $2 AND x.ref_id = r.id AND x.action = 'sync_origin' ORDER BY x.created_at, x.id LIMIT 1) h ON true
				LEFT JOIN LATERAL (SELECT k.profile_id FROM sync_links k
					WHERE k.ref_type = $1 AND k.ref_id = r.id ORDER BY k.created_at LIMIT 1) l ON true
				WHERE r.origin = 'sync'` + extra + ` AND (l.profile_id IS NOT NULL OR h.message IS NOT NULL)) s
			LEFT JOIN sync_profiles p ON p.id::text = s.pid
			LEFT JOIN LATERAL (SELECT z.profile_name FROM sync_purges z WHERE z.profile_id::text = s.pid
				ORDER BY z.started_at DESC LIMIT 1) pu ON true
			WHERE pid ~ '^[0-9a-f-]{36}$'
			GROUP BY pid, p.name, pu.profile_name, p.id`
		rows, err := db.Query(ctx, q, kind, hist)
		if err != nil {
			return nil, fmt.Errorf("abgleich: importe zählen: %w", err)
		}
		for rows.Next() {
			c := ImportCount{Kind: kind}
			if err := rows.Scan(&c.ProfileID, &c.ProfileName, &c.ProfileGone, &c.Open, &c.Done, &c.Archived); err != nil {
				rows.Close()
				return nil, fmt.Errorf("abgleich: importe zählen: %w", err)
			}
			key := c.ProfileID + "|" + kind
			if byKey[key] == nil {
				byKey[key] = &c
				order = append(order, key)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("abgleich: importe zählen: %w", err)
		}
	}
	out := make([]ImportCount, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}
