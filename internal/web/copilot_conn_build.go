package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
)

// Verbindung für die Werkzeuge der Verbindungsseite (copilot_mapping.go,
// calc_copilot.go) – gemeinsam für die Copilot-Seitenleiste (CopilotAskWeb) und den
// KI-Zugang (mcp_io.go). Die Rechte sind genau die der Person: Leserecht der Richtung,
// Bearbeiten nicht beim Efficio-Export, Ausführen wie im Explorer und je Anlage die
// Abteilung (assetGuardFor).

var (
	errCopilotConnBad    = errors.New("Ungültige Verbindung.")
	errCopilotConnDenied = errors.New("Kein Zugriff auf diese Verbindung.")
	errCopilotConnGone   = errors.New("Die Verbindung gibt es nicht mehr.")

	// copilotConnIDRe: genau eine UUID (uuidInPathRe sucht nur darin).
	copilotConnIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// buildCopilotConn: Verbindung direction ("import" | "export") mit der ID id für die
// fragende Person. Fehler: errCopilotConnBad, errCopilotConnDenied, errCopilotConnGone.
// Ist das Kennwort der Verbindung nicht lesbar, enthält Config nur die öffentlichen
// Felder (kein Fehler) – dann gibt es auch nichts zu schwärzen.
func (h *Handler) buildCopilotConn(ctx context.Context, r *http.Request, direction, id string) (*copilotConn, error) {
	if (direction != "import" && direction != "export") || !copilotConnIDRe.MatchString(id) {
		return nil, errCopilotConnBad
	}
	if !h.canConnectionRead(r, direction) {
		return nil, errCopilotConnDenied
	}
	name, kind, enabled, config, err := h.connectionRow(ctx, id, direction)
	if err != nil && !isConnSecretErr(err) {
		return nil, errCopilotConnGone
	}
	if direction == "export" && !h.fleetCfgAllowed(r, "export.read", kind, config) {
		return nil, errCopilotConnDenied
	}
	return &copilotConn{Direction: direction, ID: id, Kind: kind, Name: name, Enabled: enabled, Config: config,
		CanWrite:   h.canConnectionWrite(r, direction) && !(direction == "export" && fileExportKind(kind)),
		CanExecute: h.canConnectionExecute(r, direction),
		Allow:      h.assetGuardFor(r, direction+".write")}, nil
}
