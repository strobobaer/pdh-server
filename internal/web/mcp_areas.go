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
	Needs                  string // Fachrecht, ohne das der Bereich nichts nützt ("" = verschieden)

	// Wer den Bereich mit dem Einschalten nutzen kann (nur auf der Seite gefüllt, mcpAreaList)
	People  int
	Names   []string // höchstens mcpAreaNames
	More    int      // weitere Personen ohne Namen
	WithKey int      // davon mit gültigem Zugang „Anlegen und ändern“
	ReadErr bool
}

const mcpAreaNames = 8

var mcpAreas = []mcpArea{
	{Key: mcpAreaMaint, Label: "Wartung", Perm: permMCPMaint,
		Text: "Die KI legt Wartungsaufträge an, füllt die Checkliste aus und schließt ab. Aufträge aus einer Prüfpflicht bereitet sie nur vor."},
	{Key: mcpAreaStock, Label: "Material", Icon: "ti-package", Perm: permMCPStock, Needs: "inventory.book",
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
	if err := h.mcpAreaPeople(ctx, out); err != nil {
		componentLog("mcp").Error().Err(err).Msg("ki-zugang: personen je bereich lesen")
		for i := range out {
			out[i].ReadErr = true
		}
	}
	return out
}

// mcpAreaPeople zählt je Bereich die aktiven Personen, die ihn nutzen dürfen – mit derselben Rechteprüfung wie der
// Aufruf (mcp.use, Recht des Bereichs, Fachrecht), nicht über eine zweite Regel in SQL.
func (h *Handler) mcpAreaPeople(ctx context.Context, areas []mcpArea) error {
	if h.db == nil || h.rbac == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT u.id::text, u.role::text, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username),
			EXISTS (SELECT 1 FROM mcp_tokens k WHERE k.user_id = u.id AND k.revoked_at IS NULL AND k.expires_at > now() AND k.scope = 'write')
		FROM users u WHERE u.active AND NOT u.is_bot AND NOT u.is_system_user ORDER BY u.last_name, u.first_name, u.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, role, name string
		var key bool
		if err := rows.Scan(&id, &role, &name, &key); err != nil {
			return err
		}
		for i := range areas {
			a := &areas[i]
			if !h.rbac.HasPermissionForUser(id, role, permMCPUse) || !h.rbac.HasPermissionForUser(id, role, a.Perm) ||
				a.Needs != "" && !h.rbac.HasPermissionForUser(id, role, a.Needs) {
				continue
			}
			a.People++
			if key {
				a.WithKey++
			}
			if len(a.Names) < mcpAreaNames {
				a.Names = append(a.Names, name)
			} else {
				a.More++
			}
		}
	}
	return rows.Err()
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
