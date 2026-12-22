package web

// Stillstandszeit im Fertigmelde-Assistenten der Störung (0.82.322). Anwender 22.12.2026: „Ohne dem Wort Stillstand
// bleibt eine Störung eine Störung eben nur ohne Stillstandszeit – diese Stillstandszeit im Fertigmeldungs-Assistenten
// eintragen; wird nichts eingetragen, ist sie 0.“
//
// Der Assistent (widgets/completion_wizard.gohtml) zeigt im letzten Schritt das Feld „Stillstandszeit“ (Minuten, leer
// = 0). Beim Fertigmelden mit Dauer > 0 entsteht in downtimes ein abgeschlossener Stillstand an der Anlage der
// Störung (fault_id gesetzt, Herkunft „manuell“): Ende = Zeitpunkt des Fertigmeldens, Beginn = Ende minus Dauer.
//   - Leer oder 0: nichts wird angelegt.
//   - Recht: downtime.edit (an der Anlage, mit Abteilung) – wer es nicht hat, sieht das Feld nicht.
//   - Gibt es zur Störung schon einen Stillstand (Abgleich, Terminal, früherer Eintrag), wird dessen Dauer angezeigt
//     und kein zweiter angelegt; dasselbe gilt, wenn sich an der Anlage schon ein anderer Stillstand mit dem
//     Zeitraum überschneidet (sonst würde die Zeit doppelt gezählt).
//   - Die Prüfungen laufen vor dem ersten Schreiben (Fehlerfälle brechen vorher ab); das Anlegen selbst folgt erst
//     nach dem Abschluss und lässt die Fertigmeldung nie scheitern: Geht es schief, steht ein Hinweis in der Antwort.
//
// Der Weg ist für Web, Tafel und Terminal derselbe (POST /complete/fault/{id}); die Auswertung (downtime_report.go)
// bleibt unverändert und zählt jeden Eintrag in downtimes.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"pdh/internal/modules/stillstand"
)

// completionDowntimeMaxMin: längste Stillstandszeit, die der Assistent einträgt (31 Tage).
const completionDowntimeMaxMin = 31 * 24 * 60

// completionDowntimeReason: ein Grund zur Wahl.
type completionDowntimeReason struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// completionDowntimeInfo: Angaben für das Feld „Stillstandszeit“ (nur Störungen mit Anlage und Recht).
type completionDowntimeInfo struct {
	InfraName string                     `json:"infra_name,omitempty"`
	Reasons   []completionDowntimeReason `json:"reasons,omitempty"`
	// Zur Störung gibt es schon einen Stillstand: Dauer und Grund; dann wird kein zweiter angelegt
	Existing *completionDowntimeExisting `json:"existing,omitempty"`
	// An der Anlage läuft ein anderer Stillstand (seit …) – eine Überschneidung wird nicht doppelt gezählt
	OtherRunning string `json:"other_running,omitempty"`
	Max          int    `json:"max_min"`
}

type completionDowntimeExisting struct {
	Minutes  int    `json:"minutes"`
	Running  bool   `json:"running,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Archived bool   `json:"archived,omitempty"`
}

// completionFaultInfra: Anlage der Störung ("" = keine).
func (h *Handler) completionFaultInfra(ctx context.Context, id string) string {
	var infra string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM faults WHERE id = $1::uuid`, id).Scan(&infra)
	return infra
}

// completionDowntimeMay: darf die Person an dieser Anlage einen Stillstand erfassen (downtime.edit, Abteilung der Anlage)?
func (h *Handler) completionDowntimeMay(r *http.Request, infra string) bool {
	return infra != "" && h.hasPermRec(r, permDowntimeEdit, "infrastructure", infra)
}

// completionDowntimeFor: Angaben für den Assistenten; nil = Feld ausblenden (keine Störung, keine Anlage, kein Recht).
func (h *Handler) completionDowntimeFor(r *http.Request, k completionKind, id string) *completionDowntimeInfo {
	if k.Type != "fault" || h.db == nil {
		return nil
	}
	ctx := r.Context()
	infra := h.completionFaultInfra(ctx, id)
	if !h.completionDowntimeMay(r, infra) {
		return nil
	}
	st := h.downtimeStore()
	out := &completionDowntimeInfo{Max: completionDowntimeMaxMin}
	_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, infra).Scan(&out.InfraName)
	now := time.Now()
	if ex, err := st.ForFault(ctx, id); err == nil && ex != nil {
		out.Existing = &completionDowntimeExisting{Minutes: ex.Minutes(now), Running: ex.EndedAt == nil, Reason: ex.ReasonName, Archived: ex.Archived}
		return out
	}
	if reasons, err := st.InfraReasons(ctx, infra); err == nil {
		for _, x := range reasons {
			out.Reasons = append(out.Reasons, completionDowntimeReason{ID: x.ID, Name: x.Name})
		}
	}
	if run, err := st.Running(ctx, infra); err == nil && run != nil {
		out.OtherRunning = run.StartedAt.In(time.Local).Format("02.01. 15:04")
	}
	return out
}

// completionDowntimePlan: was beim Abschluss angelegt werden soll. Gesetzt nur mit Dauer > 0.
type completionDowntimePlan struct {
	Infra, Reason string
	Min           int
	Skip          string // Hinweis (deutsch): es wird nichts angelegt
}

// completionDowntimeCheck prüft die Stillstandszeit der Eingabe VOR dem ersten Schreiben. Fehler = Abbruch
// (Eingabe ungültig, kein Recht, keine Anlage); ein vorhandener oder sich überschneidender Stillstand bricht nicht
// ab, sondern setzt Skip. nil = nichts zu tun.
func (h *Handler) completionDowntimeCheck(r *http.Request, k completionKind, id string, in *completionRequest) (*completionDowntimePlan, int, error) {
	if k.Type != "fault" || !in.Finish || in.DowntimeMin == 0 {
		return nil, 0, nil
	}
	return h.faultDowntimeCheck(r, id, in.DowntimeMin, in.DowntimeReason)
}

// faultDowntimeCheck: die Prüfung selbst, gemeinsam für den Assistenten, die Seite „Beheben“, die Schnittstelle
// /api/v1 und die App (0.82.323). minutes == 0 = nichts zu tun (nil).
func (h *Handler) faultDowntimeCheck(r *http.Request, id string, minutes int, reasonID string) (*completionDowntimePlan, int, error) {
	if minutes == 0 {
		return nil, 0, nil
	}
	if minutes < 0 || minutes > completionDowntimeMaxMin {
		return nil, http.StatusBadRequest, uiError("Die Stillstandszeit muss zwischen 0 Minuten und 31 Tagen liegen.")
	}
	ctx := r.Context()
	infra := h.completionFaultInfra(ctx, id)
	if infra == "" {
		return nil, http.StatusBadRequest, uiError("Die Störung hat keine Anlage – eine Stillstandszeit lässt sich nicht eintragen.")
	}
	if !h.completionDowntimeMay(r, infra) {
		return nil, http.StatusForbidden, uiError("Keine Berechtigung, eine Stillstandszeit zu erfassen.")
	}
	st := h.downtimeStore()
	if st == nil {
		return nil, http.StatusInternalServerError, uiError("Die Stillstandszeit konnte nicht geprüft werden.")
	}
	plan := &completionDowntimePlan{Infra: infra, Reason: strings.TrimSpace(reasonID), Min: minutes}
	if plan.Reason != "" {
		if !uuidInPathRe.MatchString(plan.Reason) {
			return nil, http.StatusBadRequest, uiError("Diesen Stillstandsgrund gibt es an der Anlage nicht.")
		}
		reasons, err := st.InfraReasons(ctx, infra)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		found := false
		for _, x := range reasons {
			found = found || x.ID == plan.Reason
		}
		if !found {
			return nil, http.StatusBadRequest, uiError("Diesen Stillstandsgrund gibt es an der Anlage nicht.")
		}
	}
	// Zur Störung gibt es schon einen Stillstand: nicht noch einen anlegen
	if ex, err := st.ForFault(ctx, id); err != nil {
		return nil, http.StatusInternalServerError, err
	} else if ex != nil {
		plan.Skip = "Zu dieser Störung gibt es schon einen Stillstand – es wurde kein zweiter angelegt."
		return plan, 0, nil
	}
	end := time.Now()
	if ov, err := st.Overlapping(ctx, infra, end.Add(-time.Duration(plan.Min)*time.Minute), end); err != nil {
		return nil, http.StatusInternalServerError, err
	} else if ov != nil {
		plan.Skip = "An der Anlage gibt es in diesem Zeitraum schon einen Stillstand – es wurde kein zweiter angelegt."
	}
	return plan, 0, nil
}

// completionDowntimeCreate legt nach dem Abschluss den Stillstand an. text = Satz für die Meldung (bei ok), sonst
// der Hinweis (warn). Ohne Plan oder mit Skip entsteht nichts.
func (h *Handler) completionDowntimeCreate(ctx context.Context, lang string, plan *completionDowntimePlan, faultID, uid string, end time.Time) (ok bool, text string) {
	if plan == nil || plan.Min <= 0 {
		return false, ""
	}
	if plan.Skip != "" {
		return false, tr(lang, plan.Skip)
	}
	st := h.downtimeStore()
	if st == nil {
		return false, tr(lang, "Der Stillstand wurde nicht angelegt.")
	}
	_, err := st.CreateForFault(ctx, stillstand.FaultInput{InfraID: plan.Infra, FaultID: faultID, ReasonID: plan.Reason, ActorID: uid,
		Start: end.Add(-time.Duration(plan.Min) * time.Minute), End: end})
	switch {
	case err == nil:
		return true, tr(lang, "Stillstand von %s eingetragen.", durationText(plan.Min))
	case errors.Is(err, stillstand.ErrFaultHasDowntime):
		return false, tr(lang, "Zu dieser Störung gibt es schon einen Stillstand – es wurde kein zweiter angelegt.")
	case errors.Is(err, stillstand.ErrReasonNotAllowed):
		return false, tr(lang, "Der Stillstand wurde nicht angelegt: Diesen Stillstandsgrund gibt es an der Anlage nicht.")
	}
	componentLog("arbeitsbereich").Warn().Err(err).Str("störung", faultID).Msg("assistent: stillstandszeit anlegen")
	return false, tr(lang, "Der Stillstand wurde nicht angelegt – bitte unter Stillstände nachtragen.")
}
