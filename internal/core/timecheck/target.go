package timecheck

import (
	"context"

	"pdh/pkg/database"
)

// msgTargetGone: die Aufgabe ist gelöscht (vorher schon oder während die Buchung wartete).
const msgTargetGone = "Die Aufgabe gibt es nicht mehr – nichts gebucht."

// TargetGone NACH dem Schreiben: Ist das Ziel eine Aufgabe, die es nicht (mehr) gibt → *database.Refusal
// (Aufgaben lassen sich endgültig löschen, die Buchung hat keinen Fremdschlüssel darauf). Nach dem Schreiben,
// weil das Löschen die Buchungstabellen sperrt (tasks.LockForDelete): wer dort gewartet hat, sieht es jetzt.
// Ohne Zeilensperre, damit nichts verklemmt. Wege, die schon begonnene Arbeit abschließen, rufen das nicht auf
// (Opts.AllowMissingTarget).
func TargetGone(ctx context.Context, q Querier, refType, refID string) error {
	if refType != "task" || !isUUID(refID) {
		return nil
	}
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE id = $1::uuid)`, refID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return &database.Refusal{Msg: msgTargetGone}
	}
	return nil
}
