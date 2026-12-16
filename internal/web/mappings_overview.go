package web

import (
	"context"
	"net/http"
	"strings"
)

// Zentrale Uebersichtsseiten: statt jede Zuordnung nur auf der jeweiligen
// Konnektor-Detailseite zu sehen, listet diese Seite alle Zuordnungen
// (verbindungsuebergreifend) an einem Ort auf - mit Bezug zur jeweiligen
// Verbindung, damit man von dort direkt weiter zur Detailseite kann.

type ImportMappingOverviewView struct {
	ID                  string
	ConnectionID        string
	ConnectionName      string
	ConnectionKindLabel string
	ConnectionPath      string
	SourceRef           string
	InfrastructureName  string
	InfrastructureID    string // für „Anlage ändern“ (Baum klappt bis zur heutigen Anlage auf)
	Name                string
	Note                string
	LastValue           string
	LastReceivedAt      string
	CreatedAt           string
	Silent              bool   // Heartbeat bleibt aus
	SilentSince         string // „seit …“ bzw. „noch kein Heartbeat“
}

// importConnectionDetailPath liefert das Ziel hinter der Verbindungsadresse
// ("/connections/{id}" + Ergebnis) je Konnektor-Art: ein Seitenpfad mit "/" oder
// "?tab=explorer" für Verbindungen mit Explorer.
func importConnectionDetailPath(kind string) string {
	switch {
	case explorerKindSupported("import", kind):
		return "?tab=explorer"
	case kind == "excel", kind == "csv":
		return "/preview"
	case sqlBrowsableKind(kind):
		return "/browse"
	case webBrowsableKind(kind):
		return "/response"
	default:
		return "?tab=mappings"
	}
}

type ExportMappingOverviewView struct {
	ID                  string
	ConnectionID        string
	ConnectionName      string
	ConnectionKindLabel string
	InfrastructureName  string
	SourceName          string
	SourceValue         string
	FieldName           string
	Note                string
	LastExportedAt      string
	CreatedAt           string
}

type MappingsOverviewPageData struct {
	BaseData
	CanWrite       bool
	ImportMappings []ImportMappingOverviewView
	ExportMappings []ExportMappingOverviewView
}

// Zuordnungen an Anlagen im Bau, die die Person nicht sehen darf (sc), fehlen samt Pfad und Namen
// (Projektmodus B1); sc = nil: keine Sperre (Hintergrund und Tests).
func (h *Handler) allImportMappings(ctx context.Context, sc *deptScope) ([]ImportMappingOverviewView, error) {
	lock, lockArgs := sightLockExpr(sc, "m.infrastructure_id", 0)
	if lock != "" {
		lock = " WHERE " + lock
	}
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, name::text AS path FROM infrastructure WHERE parent_id IS NULL
			UNION ALL
			SELECT i.id, tree.path || ' › ' || i.name FROM infrastructure i JOIN tree ON i.parent_id = tree.id
		)
		SELECT m.id::text, m.connection_id::text, c.name, c.kind, m.source_ref, COALESCE(t.path, ''), COALESCE(m.infrastructure_id::text, ''), m.name, m.note,
		       COALESCE(m.last_value, ''), COALESCE(to_char(m.last_received_at, 'DD.MM.YYYY HH24:MI:SS'), ''),
		       to_char(m.created_at, 'DD.MM.YYYY HH24:MI'),
		       COALESCE(`+heartbeatSilentSQL+`, false)
		FROM import_mappings m
		JOIN import_export_connections c ON c.id = m.connection_id
		LEFT JOIN tree t ON t.id = m.infrastructure_id`+lock+` ORDER BY c.name, m.created_at DESC`, lockArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]ImportMappingOverviewView, 0)
	for rows.Next() {
		var v ImportMappingOverviewView
		var kind string
		if err := rows.Scan(&v.ID, &v.ConnectionID, &v.ConnectionName, &kind, &v.SourceRef, &v.InfrastructureName, &v.InfrastructureID, &v.Name, &v.Note,
			&v.LastValue, &v.LastReceivedAt, &v.CreatedAt, &v.Silent); err != nil {
			return nil, err
		}
		if v.Silent {
			v.SilentSince = silentSinceText(v.LastReceivedAt)
		}
		v.ConnectionKindLabel = connectionKindLabel("import", kind)
		v.ConnectionPath = importConnectionDetailPath(kind)
		list = append(list, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var labels map[string]string // berechnete Werte: „berechnet: Formel“ statt der internen Quelle
	for i := range list {
		if strings.HasPrefix(list[i].SourceRef, "calc:") {
			if labels == nil {
				labels = h.calcSourceLabels(ctx)
				if labels == nil {
					labels = map[string]string{}
				}
			}
			list[i].SourceRef = calcSourceLabel(labels, list[i].ID, list[i].SourceRef)
		}
	}
	return list, nil
}

func (h *Handler) allExportMappings(ctx context.Context, sc *deptScope) ([]ExportMappingOverviewView, error) {
	lock, lockArgs := sightLockExpr(sc, "im.infrastructure_id", 0)
	if lock != "" {
		lock = " WHERE " + lock
	}
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, name::text AS path FROM infrastructure WHERE parent_id IS NULL
			UNION ALL
			SELECT i.id, tree.path || ' › ' || i.name FROM infrastructure i JOIN tree ON i.parent_id = tree.id
		)
		SELECT e.id::text, e.connection_id::text, c.name, c.kind, COALESCE(t.path, ''), im.name,
		       COALESCE(im.last_value, ''), e.field_name, e.note,
		       COALESCE(to_char(e.last_exported_at, 'DD.MM.YYYY HH24:MI:SS'), ''),
		       to_char(e.created_at, 'DD.MM.YYYY HH24:MI')
		FROM export_mappings e
		JOIN import_export_connections c ON c.id = e.connection_id
		JOIN import_mappings im ON im.id = e.import_mapping_id
		LEFT JOIN tree t ON t.id = im.infrastructure_id`+lock+` ORDER BY c.name, e.created_at DESC`, lockArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]ExportMappingOverviewView, 0)
	for rows.Next() {
		var v ExportMappingOverviewView
		var kind string
		if err := rows.Scan(&v.ID, &v.ConnectionID, &v.ConnectionName, &kind, &v.InfrastructureName, &v.SourceName,
			&v.SourceValue, &v.FieldName, &v.Note, &v.LastExportedAt, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.ConnectionKindLabel = connectionKindLabel("export", kind)
		list = append(list, v)
	}
	return list, rows.Err()
}

func (h *Handler) ImportMappingsOverviewPage(w http.ResponseWriter, r *http.Request) {
	if !h.canConnectionRead(r, "import") {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	mappings, err := h.allImportMappings(r.Context(), h.requestScope(r))
	if err != nil {
		http.Error(w, "Zuordnungen konnten nicht geladen werden", http.StatusInternalServerError)
		return
	}
	data := MappingsOverviewPageData{
		BaseData:       h.baseData(r, "import", "Zuordnungen", "Import-Zuordnungen"),
		CanWrite:       h.canConnectionWrite(r, "import"),
		ImportMappings: mappings,
	}
	h.render(w, "import_mappings_overview", data)
}

func (h *Handler) ExportMappingsOverviewPage(w http.ResponseWriter, r *http.Request) {
	if !h.canConnectionRead(r, "export") {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	mappings, err := h.allExportMappings(r.Context(), h.requestScope(r))
	if err != nil {
		http.Error(w, "Zuordnungen konnten nicht geladen werden", http.StatusInternalServerError)
		return
	}
	data := MappingsOverviewPageData{
		BaseData:       h.baseData(r, "export", "Zuordnungen", "Export-Zuordnungen"),
		CanWrite:       h.canConnectionWrite(r, "export"),
		ExportMappings: mappings,
	}
	h.render(w, "export_mappings_overview", data)
}
