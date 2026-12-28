package attachments

// Anhänge eines endgültig gelöschten Datensatzes: Die Zeilen fallen in der Transaktion des Löschens,
// die Dateien erst nach dem Festschreiben.

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"
)

// Removed: gelöschte Anhang-Zeilen, deren Dateien nach dem Commit mit RemoveFiles wegzuräumen sind.
type Removed []Attachment

// DeleteRecordRows löscht alle Anhang-Zeilen eines Datensatzes in tx.
func DeleteRecordRows(ctx context.Context, tx pgx.Tx, refType, refID string) (Removed, error) {
	rows, err := tx.Query(ctx, `DELETE FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid
		RETURNING id::text, filename, filepath`, refType, refID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out Removed
	for rows.Next() {
		a := Attachment{RefType: refType, RefID: refID}
		if err := rows.Scan(&a.ID, &a.Filename, &a.Filepath); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type txBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// RemoveFiles räumt nach dem Commit auf: die Datei unter uploads (nur wenn keine andere Zeile sie nennt)
// und, wie beim Löschen eines einzelnen Anhangs, die Kopie in Nextcloud. Fehler werden nur protokolliert –
// der Datensatz ist schon gelöscht. Läuft weiter, auch wenn die Anfrage inzwischen abgebrochen ist.
func RemoveFiles(ctx context.Context, q txBeginner, removed Removed) {
	if len(removed) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	nc := nextcloudClientFromEnv()
	for _, a := range removed {
		RemoveUnusedFile(ctx, q, a.Filepath)
		if nc.Enabled() && Mirrored(a.RefType) {
			// Gleicher Name am selben Datensatz: dieselbe Kopie. Die Zeilen sind alle gelöscht.
			if p, err := nc.DeleteAttachment(ctx, a.RefType, a.RefID, a.Filename); err != nil {
				log.Warn().Err(err).Str("attachment_id", a.ID).Str("nextcloud_path", p).Msg("attachment nextcloud webdav löschen fehlgeschlagen")
			}
		}
	}
}

// RemoveUnusedFile löscht die Datei eines gelöschten Anhangs – nur innerhalb von UploadDir und nur, wenn
// keine andere Anhang-Zeile dieselbe Datei nennt (Kopien teilen sich Dateien). Prüfen und Löschen laufen unter
// der Tabellensperre, damit dazwischen keine Zeile dazukommt. Im Zweifel bleibt die Datei liegen.
func RemoveUnusedFile(ctx context.Context, q txBeginner, f string) {
	if f == "" {
		return
	}
	base, err := filepath.Abs(UploadDir)
	if err != nil {
		return
	}
	full, err := filepath.Abs(filepath.Join(base, f))
	if err != nil {
		return
	}
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		log.Warn().Str("datei", f).Msg("anhang außerhalb des Upload-Ordners nicht entfernt")
		return
	}
	tx, err := q.Begin(ctx)
	if err != nil {
		log.Warn().Err(err).Str("datei", f).Msg("anhang nicht entfernt")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nur gelesen und gesperrt
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE attachments IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		log.Warn().Err(err).Str("datei", f).Msg("anhang nicht entfernt (gerade wird gespeichert)")
		return
	}
	var used bool
	// alte Zeilen haben \, manche den Ordner davor: jede Schreibweise zählt
	slash := strings.TrimLeft(filepath.ToSlash(strings.ReplaceAll(f, `\`, "/")), "/")
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE replace(filepath, E'\\', '/') = ANY($1::text[]))`,
		[]string{slash, "/" + slash, "uploads/" + slash, "/uploads/" + slash}).Scan(&used); err != nil || used {
		return
	}
	if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
		log.Warn().Err(err).Str("datei", f).Msg("anhang nicht entfernt")
	}
}
