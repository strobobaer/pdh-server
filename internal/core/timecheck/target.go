package timecheck

import (
	"context"

	"pdh/pkg/database"
)

// msgTargetGone: die Aufgabe wurde gelöscht, während die Buchung wartete.
const msgTargetGone = "Die Aufgabe gibt es nicht mehr – nichts gebucht."

// TargetSeen: Gibt es das Ziel jetzt? Geprüft werden Aufgaben (sie lassen sich endgültig löschen, die
// Buchung hat keinen Fremdschlüssel darauf); für alles andere false. Vor dem ersten Warten aufrufen.
func TargetSeen(ctx context.Context, q Querier, refType, refID string) (bool, error) {
	if refType != "task" || !isUUID(refID) {
		return false, nil
	}
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE id = $1::uuid)`, refID).Scan(&ok)
	return ok, err
}

// TargetGone NACH dem Schreiben: Das Löschen sperrt die Buchungstabellen (tasks.LockForDelete), ein
// Schreiber wartet dort und sieht danach, dass die Aufgabe weg ist → *database.Refusal. Ohne Zeilensperre,
// damit nichts verklemmt. War das Ziel schon vorher weg (seen false: verwaiste Arbeit am Terminal,
// nachgereichte Buchung), bleibt alles erlaubt.
func TargetGone(ctx context.Context, q Querier, seen bool, refType, refID string) error {
	if !seen {
		return nil
	}
	ok, err := TargetSeen(ctx, q, refType, refID)
	if err != nil {
		return err
	}
	if !ok {
		return &database.Refusal{Msg: msgTargetGone}
	}
	return nil
}
