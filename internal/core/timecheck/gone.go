package timecheck

import (
	"context"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// IT-Assets samt Vorgängen löschen: Gebuchte Zeit bleibt. Die Buchung hält fest, was Auswertungen bisher live aus dem Vorgang
// lasen (Anlage, Kostenstelle), und den Namen des Geräts. Person, Zeiten, Tätigkeit und Text bleiben unberührt; die eigene
// Anlage und Kostenstelle der Buchung auch, sonst verschöbe sich ihre Rangfolge (timeCostCenterSQL in internal/web).
//
// Der Aufrufer hält die Sperren der Personen (Lock) und danach die der Buchungstabellen (LockForDelete).

// MarkGone vermerkt den Vorgang refType/refID als samt IT-Asset asset gelöscht – vor dem Löschen, solange es ihn gibt.
// Ergebnis: Zahl der Buchungen.
func MarkGone(ctx context.Context, tx pgx.Tx, refType, refID, asset string) (int, error) {
	cc := "x.cost_center_id"
	table := map[string]string{"ticket": "tickets", "fault": "faults", "task": "tasks", "maintenance": "maintenance_tasks"}[refType]
	if refType == "task" { // Aufgaben haben keine eigene Kostenstelle
		cc = "NULL::uuid"
	}
	if table == "" {
		return 0, &database.Refusal{Msg: "Unbekannte Vorgangsart – nichts gelöscht."}
	}
	tag, err := tx.Exec(ctx, `UPDATE time_entries te SET gone_label = $3, gone_infrastructure_id = x.infrastructure_id, gone_cost_center_id = `+cc+`
		FROM `+table+` x WHERE x.id = $2::uuid AND te.ref_type::text = $1 AND te.ref_id = x.id`, refType, refID, asset)
	return int(tag.RowsAffected()), err
}

// MarkGoneAsset vermerkt die direkt auf das Gerät gebuchte Zeit. Anlage und Kostenstelle stehen dort schon in der Buchung.
func MarkGoneAsset(ctx context.Context, tx pgx.Tx, assetID, asset string) (int, error) {
	tag, err := tx.Exec(ctx, `UPDATE time_entries SET gone_label = $2 WHERE it_asset_id = $1::uuid OR ref_id = $1::uuid`, assetID, asset)
	return int(tag.RowsAffected()), err
}
