package timecheck

import (
	"context"

	"pdh/pkg/database"
)

// goneTargets: Ziele, die sich endgültig löschen lassen – die Buchung hat keinen Fremdschlüssel darauf.
var goneTargets = map[string]struct{ exists, msg string }{
	"task": {`SELECT EXISTS (SELECT 1 FROM tasks WHERE id = $1::uuid)`,
		"Die Aufgabe gibt es nicht mehr – nichts gebucht."},
	"maintenance": {`SELECT EXISTS (SELECT 1 FROM maintenance_tasks WHERE id = $1::uuid)`,
		"Den Wartungsauftrag gibt es nicht mehr – nichts gebucht."},
	"ticket": {`SELECT EXISTS (SELECT 1 FROM tickets WHERE id = $1::uuid)`,
		"Das Ticket gibt es nicht mehr – nichts gebucht."},
	"fault": {`SELECT EXISTS (SELECT 1 FROM faults WHERE id = $1::uuid)`,
		"Die Störung gibt es nicht mehr – nichts gebucht."},
	"it_asset": {`SELECT EXISTS (SELECT 1 FROM it_assets WHERE id = $1::uuid)`,
		"Das IT-Gerät gibt es nicht mehr – nichts gebucht."},
	"project": {`SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`,
		"Das Projekt gibt es nicht mehr – nichts gebucht."},
}

// TargetGone NACH dem Schreiben: Ist das Ziel ein Ticket, eine Störung, eine Aufgabe, ein Wartungsauftrag, ein IT-Gerät oder ein Projekt, das es nicht (mehr) gibt →
// *database.Refusal. Nach dem Schreiben, weil das Löschen die Buchungstabellen sperrt (LockForDelete): wer dort
// gewartet hat, sieht es jetzt. Ohne Zeilensperre, damit nichts verklemmt. Wege, die schon begonnene Arbeit
// abschließen, rufen das nicht auf (Opts.AllowMissingTarget).
func TargetGone(ctx context.Context, q Querier, refType, refID string) error {
	target, deletable := goneTargets[refType]
	if !deletable || !isUUID(refID) {
		return nil
	}
	var ok bool
	if err := q.QueryRow(ctx, target.exists, refID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return &database.Refusal{Msg: target.msg}
	}
	return nil
}
