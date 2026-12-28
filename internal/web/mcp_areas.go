package web

import (
	"context"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
)

// Bereiche des KI-Zugangs mit eigenem Schalter: Wartung, Material und Zeiten. Ab Werk aus – vorhandene
// Schreib-Zugänge dürfen durch ein Update nicht mehr als vorher. Aus heißt: Die Werkzeuge stehen nicht
// in der Liste, ein Aufruf nennt den Schalter, wartende Vorschläge des Bereichs gelten nicht.

const (
	mcpAreaMaint = "maintenance"
	mcpAreaStock = "stock"
	mcpAreaTime  = "time"

	permMCPMaint = "mcp.maintenance"
	permMCPStock = "mcp.stock"
	permMCPTime  = "mcp.time"

	mcpAreaKeyPrefix = "mcp.area." // app_settings, "1" = eingeschaltet
)

// mcpArea: ein Bereich auf der Seite „KI-Zugang (MCP)“.
type mcpArea struct {
	Key, Label, Icon, Text string
	Perm                   string
	Note                   string // Hinweis vor dem Einschalten
	On                     bool
}

var mcpAreas = []mcpArea{
	{Key: mcpAreaMaint, Label: "Wartung", Perm: permMCPMaint,
		Text: "Die KI legt Wartungsaufträge an, füllt die Checkliste aus und schließt ab. Aufträge aus einer Prüfpflicht bereitet sie nur vor."},
	{Key: mcpAreaStock, Label: "Material", Icon: "ti-package", Perm: permMCPStock,
		Text: "Die KI sucht Teile und reserviert sie. Entnahme, Zugang, Rückgabe und Umbuchung schlägt sie nur vor; gebucht wird erst, wenn die Person es im PDH bestätigt."},
	{Key: mcpAreaTime, Label: "Zeiten", Icon: "ti-clock", Perm: permMCPTime,
		Text: "Die KI liest die eigenen Zeiten der angemeldeten Person und schlägt Buchungen vor. Gebucht wird erst, wenn die Person es im PDH bestätigt.",
		Note: "Vor dem Einschalten mit Datenschutz und Betriebsrat klären. Das gilt auch dafür, dass die KI Kolleginnen und Kollegen als „war dabei“ eintragen darf (unbestätigt, jede Person bestätigt selbst). Was die KI liest, geht an ihren Anbieter."},
}

func mcpAreaByKey(key string) (mcpArea, bool) {
	i := slices.IndexFunc(mcpAreas, func(a mcpArea) bool { return a.Key == key })
	if i < 0 {
		return mcpArea{}, false
	}
	return mcpAreas[i], true
}

// mcpAreaOn: Ist der Bereich eingeschaltet? Nicht lesbar = aus.
func (h *Handler) mcpAreaOn(ctx context.Context, key string) bool {
	return h.db != nil && h.appSetting(ctx, mcpAreaKeyPrefix+key, "") == "1"
}

// mcpAreaOff: Antwort auf einen Aufruf, wenn der Schalter aus ist.
func mcpAreaOff(key string) string {
	a, _ := mcpAreaByKey(key)
	return "Der Bereich „" + a.Label + "“ ist für den KI-Zugang ausgeschaltet. Einschalten kann ihn die Verwaltung im PDH unter KI-Zugang (MCP) → Bereiche. Nichts geändert."
}

func (h *Handler) mcpAreaList(ctx context.Context) []mcpArea {
	out := slices.Clone(mcpAreas)
	for i := range out {
		out[i].On = h.mcpAreaOn(ctx, out[i].Key)
		if out[i].Key == mcpAreaMaint { // Symbol der Vorgangsart, auch wenn die Firma es geändert hat
			out[i].Icon = recordIcon("maintenance")
		}
	}
	return out
}

// MCPAreaSwitchWeb: POST /mcp-zugang/bereich – Schalter je Bereich, nur mcp.admin überall.
func (h *Handler) MCPAreaSwitchWeb(w http.ResponseWriter, r *http.Request) {
	a, ok := mcpAreaByKey(r.FormValue("area"))
	if !h.mcpAdminAll(r) || foreignSite(r) || !ok {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	on, msg := "0", "saved"
	if r.FormValue("on") == "1" {
		on = "1"
	}
	// Ausschalten verwirft die wartenden Vorschläge des Bereichs endgültig, in derselben Transaktion:
	// Wiedereinschalten macht sie nicht wieder buchbar.
	ctx, dropped := r.Context(), int64(0)
	if err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, mcpAreaKeyPrefix+a.Key, on); err != nil || on == "1" {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE mcp_proposals SET expires_at = clock_timestamp() WHERE applied_at IS NULL AND expires_at > clock_timestamp()
			AND kind = ANY($2) AND $1::text IN (payload->>'area', payload->>'also')`, a.Key, []string{mcpProposalTime, mcpProposalStock})
		dropped = tag.RowsAffected()
		return err
	}); err != nil {
		componentLog("mcp").Error().Err(err).Str("bereich", a.Key).Msg("ki-zugang: bereich umschalten")
		msg = "error"
	} else {
		componentLog("mcp").Info().Str("user", getUser(r).ID).Str("bereich", a.Key).Str("an", on).Int64("verworfen", dropped).Msg("ki-zugang: bereich umgeschaltet")
	}
	http.Redirect(w, r, "/mcp-zugang?bereich=bereiche&msg="+msg, http.StatusSeeOther)
}
