package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/modules/calc"
)

// Anlage einer bestehenden Import-Zuordnung ändern („Anlage ändern“ in den
// Zuordnungslisten). Vorher ging das nur über Löschen und neu Anlegen – dabei
// gingen letzter Wert, Export-Felder und Bezüge in Formeln verloren, und ein
// Eingangswert einer Formel ließ sich gar nicht löschen. Hier bleibt die
// Zuordnung dieselbe (Kennung, Quelle, Bezeichnung, Notiz, letzter Wert),
// nur die Anlage wechselt.

const (
	errMappingInfraGone  = "Die Zuordnung gibt es nicht mehr"
	errMappingInfraDup   = "Diese Quelle ist an der gewählten Anlage schon zugeordnet"
	errMappingInfraNone  = "Die gewählte Anlage gibt es nicht mehr"
	errMappingInfraSave  = "Anlage konnte nicht geändert werden"
	errMappingInfraStale = "Inzwischen geändert – bitte neu laden"
	noticeMappingInfraOK = "Anlage der Zuordnung geändert"
)

// errMappingInfraDuplicate: dieselbe Quelle hängt an der Verbindung schon an der neuen Anlage.
var errMappingInfraDuplicate = errors.New("duplicate")

// errMappingInfraNoInfra: die gewählte Anlage gibt es nicht (mehr).
var errMappingInfraNoInfra = errors.New("infrastructure missing")

// errMappingInfraChanged: die Zuordnung hängt nicht mehr an der geprüften Anlage
// (inzwischen von jemand anderem geändert).
var errMappingInfraChanged = errors.New("stale")

// changeImportMappingInfra setzt die Anlage einer Zuordnung der Verbindung von
// oldInfraID auf infraID; alles andere bleibt. oldInfraID ist die Anlage, deren
// Abteilung der Aufrufer geprüft hat: liegt die Zuordnung inzwischen woanders
// (z. B. in einer fremden Abteilung), ändert sich nichts (errMappingInfraChanged).
//
// Ohne eindeutigen Index schützt NOT EXISTS allein nicht vor zwei gleichzeitigen
// Änderungen, die dieselbe Quelle an dieselbe Anlage hängen. Deshalb laufen
// Prüfung und Änderung in einer Transaktion unter der Sperre der Verbindung
// (dieselbe wie beim Anlegen aus dem TIA-Baustein, tia_block.go).
// pgx.ErrNoRows: Zuordnung fehlt.
func (h *Handler) changeImportMappingInfra(ctx context.Context, connID, mappingID, oldInfraID, infraID string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('import_mappings:' || $1::text))`, connID); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM import_mappings WHERE id = $1::uuid AND connection_id = $2::uuid)`,
		mappingID, connID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return pgx.ErrNoRows
	}
	var dup bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM import_mappings m JOIN import_mappings o
		                 ON o.connection_id = m.connection_id AND o.source_ref = m.source_ref AND o.id <> m.id
		                WHERE m.id = $1::uuid AND m.connection_id = $2::uuid AND o.infrastructure_id = $3::uuid)`,
		mappingID, connID, infraID).Scan(&dup); err != nil {
		return err
	}
	if dup {
		return errMappingInfraDuplicate
	}
	tag, err := tx.Exec(ctx, `
		UPDATE import_mappings SET infrastructure_id = $4::uuid, updated_at = NOW()
		WHERE id = $1::uuid AND connection_id = $2::uuid
		  AND infrastructure_id IS NOT DISTINCT FROM NULLIF($3::text, '')::uuid`,
		mappingID, connID, oldInfraID, infraID)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			switch pe.Code {
			case "23505": // eindeutiger Index (falls es ihn einmal gibt)
				return errMappingInfraDuplicate
			case "23503": // Fremdschlüssel: Anlage fehlt
				return errMappingInfraNoInfra
			}
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		// Zuordnung gibt es (unter der Sperre geprüft), aber nicht mehr an der
		// geprüften Anlage
		return errMappingInfraChanged
	}
	return tx.Commit(ctx)
}

// mappingInfraBack: Rücksprung nach dem Speichern ohne Skript – Verbindungsseite
// (back=page), Übersicht aller Zuordnungen (back=overview) oder die Vorschau der
// Verbindung (back=preview und jeder andere Wert).
func (h *Handler) mappingInfraBack(ctx context.Context, back, connID, notice, errMsg string) string {
	switch back {
	case "page":
		return connectionBackPath("import", connID, "mappings", notice, errMsg)
	case "overview":
		p := "/import/mappings"
		if errMsg != "" {
			return p + "?err=" + url.QueryEscape(errMsg)
		}
		return p + "?notice=" + url.QueryEscape(notice)
	}
	var kind string
	_ = h.db.QueryRow(ctx, `SELECT kind FROM import_export_connections WHERE id = $1::uuid`, connID).Scan(&kind)
	p := "/import/connections/" + connID + importConnectionDetailPath(kind)
	sep := "?"
	if strings.Contains(p, "?") {
		sep = "&"
	}
	if errMsg != "" {
		return p + sep + "err=" + url.QueryEscape(errMsg)
	}
	return p + sep + "notice=" + url.QueryEscape(notice)
}

// ImportMappingInfraWeb: POST /import/connections/{id}/mappings/{mappingId}/infrastructure
// (Formular: infrastructure_id, back). Recht import.write, dazu die Abteilung der
// bisherigen und der neuen Anlage (hasPermRec über assetGuardFor). Ohne "back"
// (Speichern im Hintergrund per fetch) antwortet sie 204 bzw. mit Fehlertext,
// mit "back" (Formular ohne Skript) leitet sie mit Meldung zurück.
func (h *Handler) ImportMappingInfraWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canConnectionWrite(r, "import") {
		http.Error(w, "keine Berechtigung", http.StatusForbidden)
		return
	}
	connID := chi.URLParam(r, "id")
	mappingID := chi.URLParam(r, "mappingId")
	if !uuidInPathRe.MatchString(connID) || !uuidInPathRe.MatchString(mappingID) {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	back := r.FormValue("back")
	infraID := strings.TrimSpace(r.FormValue("infrastructure_id"))
	fail := func(code int, msg string) {
		if back == "" {
			http.Error(w, msg, code)
			return
		}
		http.Redirect(w, r, h.mappingInfraBack(r.Context(), back, connID, "", msg), http.StatusSeeOther)
	}
	if h.MaintLocked() {
		fail(http.StatusServiceUnavailable, errMaintApply)
		return
	}
	if !uuidInPathRe.MatchString(infraID) {
		fail(http.StatusBadRequest, "Bitte eine Infrastruktur auswählen")
		return
	}
	// Berechnete Werte ändert man auf ihrer eigenen Seite
	if h.isCalcConnection(r.Context(), connID) {
		fail(http.StatusBadRequest, errCalcOwnPage)
		return
	}
	var current string
	if err := h.db.QueryRow(r.Context(),
		`SELECT infrastructure_id::text FROM import_mappings WHERE id = $1::uuid AND connection_id = $2::uuid`,
		mappingID, connID).Scan(&current); err != nil {
		fail(http.StatusNotFound, errMappingInfraGone)
		return
	}
	// Abteilung zählt an beiden Enden: man darf die Zuordnung nicht aus einer
	// fremden Abteilung holen und nicht in eine fremde schieben.
	guard := h.assetGuardFor(r, "import.write")
	if !guard(current) || !guard(infraID) {
		fail(http.StatusForbidden, errAssetDenied)
		return
	}
	if current != infraID {
		switch err := h.changeImportMappingInfra(r.Context(), connID, mappingID, current, infraID); {
		case errors.Is(err, errMappingInfraDuplicate):
			fail(http.StatusConflict, errMappingInfraDup)
			return
		case errors.Is(err, errMappingInfraChanged):
			fail(http.StatusConflict, errMappingInfraStale)
			return
		case errors.Is(err, pgx.ErrNoRows):
			fail(http.StatusNotFound, errMappingInfraGone)
			return
		case errors.Is(err, errMappingInfraNoInfra):
			fail(http.StatusBadRequest, errMappingInfraNone)
			return
		case err != nil:
			fail(http.StatusInternalServerError, errMappingInfraSave)
			return
		}
		h.calcNudge() // Formeln mit diesem Eingangswert neu rechnen
	}
	if back == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, h.mappingInfraBack(r.Context(), back, connID, noticeMappingInfraOK, ""), http.StatusSeeOther)
}

// CanChangeInfra: „Anlage ändern“ in der Übersicht nur für Zuordnungen, deren
// Anlage sich hier ändern lässt – berechnete Werte ändert man auf ihrer Seite.
func (v ImportMappingOverviewView) CanChangeInfra() bool {
	return v.ConnectionKindLabel != connectionKindLabel("import", calc.Kind)
}
