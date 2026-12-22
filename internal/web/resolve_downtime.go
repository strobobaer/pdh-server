package web

// Stillstandszeit an den übrigen Wegen, auf denen eine Störung fertiggemeldet wird (0.82.323). Anwender 22.12.2026:
// „Stillstandszeit an den übrigen Wegen bauen“. Die Regeln sind die des Assistenten (completion_downtime.go,
// faultDowntimeCheck / completionDowntimeCreate): leer oder 0 = kein Stillstand; Dauer > 0 nur mit Recht
// downtime.edit an der Anlage; Dauer < 0 oder > 31 Tage, keine Anlage oder fehlendes Recht = Abbruch VOR dem ersten
// Schreiben (die Störung bleibt offen); vorhandener oder überschneidender Stillstand = kein zweiter, Hinweis in der
// Antwort, die Fertigmeldung bleibt gültig.
//
// Wege mit Eingabe:
//   - Seite/Formular: POST /faults/{id}/resolve, Felder downtime_minutes und downtime_reason (FaultResolve)
//   - Schnittstelle: POST /api/v1/faults/{id}/resolve, JSON downtime_minutes und downtime_reason_id
//     (faults.Handler.Downtime, hier verdrahtet in FaultResolveDowntimeHook)
//   - App: POST /api/app/v1/work/fault/{id}/finish, JSON downtime_minutes und downtime_reason_id (AppWorkFinishAPI);
//     der Hinweis steht im Feld "hint" der Antwort
//
// Wege ohne Eingabe (bleiben bewusst „kein Stillstand“): Tafel-Ziehen auf „Erledigt“ (nutzt den Assistenten),
// Kachel-Aktionen des Dashboards (global_dashboard_actions.go), Terminal (Störungen werden dort über den
// Assistenten beendet), KI-Zugang (nur lesend bzw. Vorschläge).

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/faults"
)

// downtimeFailText: Satz für eine Ablehnung der Prüfung; Datenbankfehler (Code 500) werden nie angezeigt.
func (h *Handler) downtimeFailText(r *http.Request, code int, err error) string {
	if code == http.StatusInternalServerError {
		componentLog("arbeitsbereich").Warn().Err(err).Msg("stillstandszeit prüfen")
		return tr(h.requestLang(r), "Die Stillstandszeit konnte nicht geprüft werden.")
	}
	return tr(h.requestLang(r), err.Error())
}

// FaultResolveDowntimeHook verdrahtet die Stillstandszeit in die Schnittstelle /api/v1/faults/{id}/resolve.
func (h *Handler) FaultResolveDowntimeHook() faults.DowntimeHook {
	return faults.DowntimeHook{
		Check: func(r *http.Request, id string, minutes int, reasonID string) (any, int, string) {
			plan, code, err := h.faultDowntimeCheck(r, id, minutes, reasonID)
			if err != nil {
				return nil, code, h.downtimeFailText(r, code, err)
			}
			if plan == nil {
				return nil, 0, ""
			}
			return plan, 0, ""
		},
		Create: func(ctx context.Context, r *http.Request, plan any, id, userID string) (bool, string) {
			p, _ := plan.(*completionDowntimePlan)
			return h.completionDowntimeCreate(ctx, h.requestLang(r), p, id, userID, time.Now())
		},
	}
}

// parseDowntimeForm liest die Minuten aus einem Formularfeld: leer = 0; keine ganze Zahl = Fehler (400).
func parseDowntimeForm(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, uiError("Die Stillstandszeit muss eine ganze Zahl in Minuten sein.")
	}
	return n, nil
}
