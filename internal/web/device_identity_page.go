package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// Pipinet: Seite Verwaltung → Geräteidentitäten (Entwurf 2026-12-18-pdh-netz-geraeteidentitaet-design.md).
// Recht devices.admin überall (die Liste zeigt firmenweite Geräte). Am Spiegel nur lesen.

// identityRow: eine Zeile der Liste.
type identityRow struct {
	ID, Name, Label, Art, Dept string
	FP, FPPrev                 string // gekürzte Fingerabdrücke
	Expires                    time.Time
	LastSeen                   *time.Time
	RevokedAt                  *time.Time
	RevokedReason              string
	Status                     string // aktiv | laeuft-ab | abgelaufen | gesperrt
}

// DeviceIdentitiesData: Daten der Seite.
type DeviceIdentitiesData struct {
	BaseData
	Rows     []identityRow
	Note     string // festes Kennzeichen aus ?note=
	NoteText string
	Mirror   bool
}

var identityNotes = map[string]string{
	"gesperrt":  "Die Identität ist gesperrt. Das Gerät wird sofort abgewiesen.",
	"unbekannt": "Diese Identität gibt es nicht oder sie war schon gesperrt.",
	"fehler":    "Das hat nicht geklappt. Bitte später noch einmal versuchen.",
	"spiegel":   "Dieser Server ist gerade der Spiegel und nur zum Lesen da.",
}

func identityArtLabel(art string) string {
	switch art {
	case "schoner-pc":
		return "Bildschirmschoner-PC"
	case "terminal":
		return "Terminal"
	case "app":
		return "App"
	case "lieferant":
		return "Datenlieferant"
	case "server":
		return "Server"
	}
	return art
}

func shortFP(fp string) string {
	if len(fp) > 16 {
		return fp[:8] + "…" + fp[len(fp)-8:]
	}
	return fp
}

// DeviceIdentitiesPage: GET /admin/geraeteidentitaeten – Recht devices.admin überall.
func (h *Handler) DeviceIdentitiesPage(w http.ResponseWriter, r *http.Request) {
	if h.rbac == nil || !h.hasPermEverywhere(r, permDevicesAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "device_identities", h.deviceIdentitiesData(r))
}

// deviceIdentitiesData liest die Liste (das Recht hat der Aufrufer schon geprüft).
func (h *Handler) deviceIdentitiesData(r *http.Request) DeviceIdentitiesData {
	d := DeviceIdentitiesData{BaseData: h.baseData(r, "device-identities", "Geräteidentitäten (Pipinet)", "Geräteidentitäten"), Mirror: h.Mirror().On}
	if k := r.URL.Query().Get("note"); identityNotes[k] != "" {
		d.Note, d.NoteText = k, identityNotes[k]
	}
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text, i.name, i.label, i.art, COALESCE(dp.name, ''),
			i.fp_cur, COALESCE(i.fp_prev, ''), i.expires_at, i.last_seen_at, i.revoked_at, COALESCE(i.revoked_reason, '')
		FROM device_identities i LEFT JOIN departments dp ON dp.id = i.department_id
		ORDER BY (i.revoked_at IS NOT NULL), i.name LIMIT 2000`)
	if err != nil {
		componentLog("pipinet").Error().Err(err).Msg("liste")
		d.Note, d.NoteText = "fehler", identityNotes["fehler"]
		return d
	}
	defer rows.Close()
	now := time.Now()
	for rows.Next() {
		var x identityRow
		var fp, fpPrev string
		if err := rows.Scan(&x.ID, &x.Name, &x.Label, &x.Art, &x.Dept, &fp, &fpPrev, &x.Expires, &x.LastSeen, &x.RevokedAt, &x.RevokedReason); err != nil {
			continue
		}
		x.FP, x.FPPrev = shortFP(fp), shortFP(fpPrev)
		x.Art = identityArtLabel(x.Art)
		switch {
		case x.RevokedAt != nil:
			x.Status = "gesperrt"
		case x.Expires.Before(now):
			x.Status = "abgelaufen"
		case x.Expires.Sub(now) < identityWarnAt:
			x.Status = "laeuft-ab"
		default:
			x.Status = "aktiv"
		}
		d.Rows = append(d.Rows, x)
	}
	return d
}

// DeviceIdentityRevoke: POST /admin/geraeteidentitaeten/{id}/sperren – sofort wirksam (Recht devices.admin überall,
// Regel in perm_gate.go). Am Spiegel abgewiesen.
func (h *Handler) DeviceIdentityRevoke(w http.ResponseWriter, r *http.Request) {
	back := func(note string) { http.Redirect(w, r, "/admin/geraeteidentitaeten?note="+note, http.StatusSeeOther) }
	if h.rbac == nil || !h.hasPermEverywhere(r, permDevicesAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		back("spiegel")
		return
	}
	id, ok := saverNormID(chi.URLParam(r, "id"))
	if !ok {
		back("unbekannt")
		return
	}
	done, err := h.revokeIdentity(r.Context(), id, "hand", getUser(r).ID)
	switch {
	case err != nil:
		componentLog("pipinet").Error().Err(err).Msg("sperren")
		back("fehler")
	case !done:
		back("unbekannt")
	default:
		back("gesperrt")
	}
}
