package attachments

// Anhänge eines endgültig gelöschten Datensatzes: Die Zeilen fallen in der Transaktion des Löschens,
// die Dateien erst nach dem Festschreiben.

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/integrations/nextcloud"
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
		_ = RemoveUnusedFile(ctx, q, a.Filepath)
		if nc.Enabled() && Mirrored(a.RefType) {
			// Gleicher Name am selben Datensatz: dieselbe Kopie. Die Zeilen sind alle gelöscht.
			_ = removeCopy(ctx, nc, a)
		}
	}
}

func removeCopy(ctx context.Context, nc *nextcloud.Client, a Attachment) error {
	p, err := nc.DeleteAttachment(ctx, a.RefType, a.RefID, a.Filename)
	if err != nil {
		log.Warn().Err(err).Str("attachment_id", a.ID).Str("nextcloud_path", p).Msg("attachment nextcloud webdav löschen fehlgeschlagen")
	}
	return err
}

// SharesCopy: Nennt eine übrige Zeile desselben Datensatzes dieselbe Kopie in Nextcloud? Verglichen werden die Namen, wie
// sie dort heißen: „Plan: A.pdf“ und „Plan- A.pdf“ sind dieselbe Datei. Groß- und Kleinschreibung zählt nicht.
func SharesCopy(ctx context.Context, q Querier, a Attachment) (bool, error) {
	rows, err := q.Query(ctx, `SELECT filename FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND id <> $3::uuid`, a.RefType, a.RefID, a.ID)
	if err != nil {
		return false, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return slices.ContainsFunc(names, func(n string) bool {
		return strings.EqualFold(nextcloud.SafeName(n), nextcloud.SafeName(a.Filename))
	}), err
}

// RemoveUnusedCopy löscht die Kopie eines gelöschten Anhangs in Nextcloud, wenn keine übrige Zeile sie nennt.
// Ein Fehler heißt: Die Kopie kann noch da sein; er steht schon im Protokoll.
func RemoveUnusedCopy(ctx context.Context, q Querier, a Attachment) error {
	nc := nextcloudClientFromEnv()
	if !nc.Enabled() || !Mirrored(a.RefType) {
		return nil
	}
	shared, err := SharesCopy(ctx, q, a)
	if err != nil {
		log.Warn().Err(err).Str("attachment_id", a.ID).Msg("attachment nextcloud: kopie bleibt, prüfung fehlgeschlagen")
		return err
	}
	if shared {
		return nil
	}
	return removeCopy(ctx, nc, a)
}

// RemoveUnusedFile löscht die Datei eines gelöschten Anhangs – nur innerhalb von UploadDir und nur, wenn
// keine andere Anhang-Zeile dieselbe Datei nennt (Kopien teilen sich Dateien), gleich in welcher Schreibweise des Pfads.
// Prüfen und Löschen laufen unter der Tabellensperre, damit dazwischen keine Zeile dazukommt. Im Zweifel bleibt die
// Datei liegen. Ein Fehler heißt: Die Datei ist noch da und niemand nennt sie; er steht schon im Protokoll.
func RemoveUnusedFile(ctx context.Context, q txBeginner, f string) error {
	err := removeUnusedFile(ctx, q, f)
	if err != nil {
		log.Warn().Err(err).Str("datei", f).Msg("anhang nicht entfernt")
	}
	return err
}

func removeUnusedFile(ctx context.Context, q txBeginner, f string) error {
	if f == "" {
		return nil
	}
	rel := NormPath(f)
	if !filepath.IsLocal(filepath.FromSlash(rel)) || rel == "." {
		return errors.New("Pfad außerhalb des Upload-Ordners")
	}
	tx, err := q.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nur gelesen und gesperrt
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE attachments IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	// Die Datenbank siebt nach dem Dateinamen vor, verglichen wird mit NormPath: „./a.pdf“ und „x/../a.pdf“ sind dieselbe Datei
	rows, err := tx.Query(ctx, `SELECT filepath FROM attachments WHERE strpos(lower(filepath), lower($1)) > 0`, path.Base(rel))
	if err != nil {
		return err
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if slices.ContainsFunc(others, func(o string) bool { return strings.EqualFold(NormPath(o), rel) }) {
		return nil
	}
	if err := os.Remove(filepath.Join(UploadDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
