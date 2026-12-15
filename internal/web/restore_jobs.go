package web

import "context"

// Zeitpläne, Intervalle und MQTT-Verbindungen laufen aus dem Speicher und kennen den Stand von
// vor einer Wiederherstellung (samt Ziel und Kennwort). Deshalb werden sie vor dem Zurückspielen
// der Datenbank angehalten und danach aus dem dann gültigen Stand neu aufgebaut – auch wenn die
// Wiederherstellung scheitert. Zeitpläne der Datensicherung bleiben unberührt.

// stopConnectionJobs hält alle Läufe der Import- und Export-Verbindungen an.
func (h *Handler) stopConnectionJobs(ctx context.Context) {
	if h.exportCron != nil {
		for _, c := range h.connectionIDs(ctx) {
			h.exportCron.Unschedule(c.id)
		}
	}
	if h.importPoll != nil {
		h.importPoll.StopAll() // Abruf- und Abfrage-Intervalle
	}
	if h.mqttImport != nil {
		h.mqttImport.StopAll()
	}
	if h.mqttBrokers != nil {
		h.mqttBrokers.StopAll()
	}
}

// startConnectionJobs baut die Läufe wie beim Programmstart wieder auf.
func (h *Handler) startConnectionJobs(ctx context.Context) {
	if h.mqttBrokers != nil && h.mqttImport != nil {
		for _, c := range h.connectionIDs(ctx) {
			if c.direction != "import" || c.kind != "mqtt" || !c.enabled {
				continue
			}
			_, _, enabled, config, err := h.connectionRow(ctx, c.id, "import")
			if err != nil {
				componentLog("backup").Warn().Err(err).Str("connection_id", c.id).Msg("mqtt-verbindung nach wiederherstellung nicht gestartet")
				continue
			}
			h.reconcileMqttBroker(c.id, "import", "mqtt", enabled, config)
		}
	}
	if h.exportCron != nil {
		h.StartEnabledExportSchedules(ctx)
	}
	if h.importPoll != nil {
		h.StartEnabledImportPolls(ctx)
		h.StartEnabledQueryPolls(ctx)
	}
}

type connectionRef struct {
	id, direction, kind string
	enabled             bool
}

func (h *Handler) connectionIDs(ctx context.Context) []connectionRef {
	rows, err := h.db.Query(ctx, `SELECT id::text, direction, kind, enabled FROM import_export_connections`)
	if err != nil {
		componentLog("backup").Error().Err(err).Msg("verbindungen für die wiederherstellung nicht lesbar")
		return nil
	}
	defer rows.Close()
	var out []connectionRef
	for rows.Next() {
		var c connectionRef
		if rows.Scan(&c.id, &c.direction, &c.kind, &c.enabled) == nil {
			out = append(out, c)
		}
	}
	return out
}
