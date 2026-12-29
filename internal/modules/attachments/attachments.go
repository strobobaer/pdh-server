package attachments

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
	"pdh/internal/integrations/nextcloud"
	"pdh/pkg/database"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

const UploadDir = "uploads"

// safePathPart: ein Pfadbestandteil aus Bezugsart oder Kennung (Buchstaben, Ziffern, _ und -).
var safePathPart = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// Mirrored: wird ein Anhang dieser Art auch nach Nextcloud gespiegelt? Nicht die Dokumente und
// Nachweise der Einträge einer Anlage (Cybersecurity, Pflichtenhefte): Sie gibt nur der geprüfte
// Weg an der Anlage heraus, in Nextcloud gälten andere Rechte. Ebenso die Unterlagen der Inventur.
func Mirrored(refType string) bool {
	return refType != "obligation" && refType != "obligation_log" && refType != "gauge_calibration" && refType != "lab_order" && refType != "stocktake" && refType != "legal_duty_log" &&
		refType != "infra_measure" // Vergleichsbilder eines Messwerts: nur über die Wege an der Anlage
}

type Attachment struct {
	ID            string    `json:"id"`
	RefType       string    `json:"ref_type"`
	RefID         string    `json:"ref_id"`
	Filename      string    `json:"filename"`
	Filepath      string    `json:"filepath"`
	Mimetype      string    `json:"mimetype"`
	SizeBytes     int       `json:"size_bytes"`
	Caption       string    `json:"caption,omitempty"`
	CreatedBy     string    `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
	URL           string    `json:"url"`
	NextcloudPath string    `json:"nextcloud_path,omitempty"`
	IsImage       bool      `json:"is_image"`
	RecordImage   bool      `json:"record_image"`
	// aus dem Internet uebernommene Dokumente (Ersatzteile: Datenblatt/Handbuch)
	DocKind         string     `json:"doc_kind,omitempty"`
	SourceURL       string     `json:"source_url,omitempty"`
	SourceCheckedAt *time.Time `json:"source_checked_at,omitempty"`
}

// DB: der Pool oder eine laufende Transaktion – mehr braucht der Anhangs-Dienst nicht.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type Repository struct {
	db   DB
	inTx bool // läuft in einer Transaktion des Aufrufers: Fehler beim Schreiben müssen ihn erreichen
}

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

// NewRepositoryTx schreibt über eine laufende Transaktion (dieselbe Verbindung, dieselbe Sperre): Zeile und
// Verlaufszeile eines Anhangs werden erst mit dem Festschreiben sichtbar und verschwinden mit einem Rollback.
func NewRepositoryTx(tx pgx.Tx) *Repository { return &Repository{db: tx, inTx: true} }

// CheckTarget: Gibt es die Aufgabe, das Projekt bzw. das IT-Gerät noch, an dem der Anhang hängt? Nach dem Schreiben in derselben Transaktion
// aufrufen: Das Löschen sperrt die Tabelle attachments (tasks.LockForDelete, projects.Delete, itDeleteTx), ein wartender
// Eintrag kommt erst danach durch und sieht den Datensatz dann nicht mehr. Andere Bezüge werden nicht geprüft.
func CheckTarget(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, refType, refID string) error {
	query, noun := "", ""
	switch refType {
	case "task":
		query, noun = `SELECT EXISTS (SELECT 1 FROM tasks WHERE id = $1::uuid)`, "Die Aufgabe"
	case "ticket":
		query, noun = `SELECT EXISTS (SELECT 1 FROM tickets WHERE id = $1::uuid)`, "Das Ticket"
	case "fault":
		query, noun = `SELECT EXISTS (SELECT 1 FROM faults WHERE id = $1::uuid)`, "Die Störung"
	case "maintenance_task":
		query, noun = `SELECT EXISTS (SELECT 1 FROM maintenance_tasks WHERE id = $1::uuid)`, "Den Wartungsauftrag"
	case "project":
		query, noun = `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`, "Das Projekt"
	case "it_asset", "it":
		query, noun = `SELECT EXISTS (SELECT 1 FROM it_assets WHERE id = $1::uuid)`, "Das IT-Gerät"
	default:
		return nil
	}
	var found bool
	if err := q.QueryRow(ctx, query, refID).Scan(&found); err != nil {
		return err
	}
	if !found {
		return &database.Refusal{Msg: noun + " gibt es nicht mehr – nichts gespeichert."}
	}
	return nil
}

// checkedTarget: Arten, die CheckTarget prüft.
var checkedTarget = map[string]bool{"ticket": true, "fault": true, "maintenance_task": true, "task": true, "project": true, "it_asset": true, "it": true}

// Save legt die Zeile des Anhangs an; an löschbaren Zielen (checkedTarget) zusammen mit CheckTarget in einer Transaktion
// (in der des Aufrufers als Sicherungspunkt).
func (r *Repository) Save(ctx context.Context, a *Attachment) error {
	b, ok := r.db.(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	})
	if !checkedTarget[a.RefType] || !ok {
		return r.insert(ctx, r.db, a)
	}
	tx, err := b.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit ohne Wirkung
	if err := r.insert(ctx, tx, a); err != nil {
		return err
	}
	if err := CheckTarget(ctx, tx, a.RefType, a.RefID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) insert(ctx context.Context, q DB, a *Attachment) error {
	return q.QueryRow(ctx, `
		INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, created_by)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at`,
		a.RefType, a.RefID, a.Filename, a.Filepath,
		a.Mimetype, a.SizeBytes, a.Caption, a.CreatedBy,
	).Scan(&a.ID, &a.CreatedAt)
}

func (r *Repository) List(ctx context.Context, refType, refID string) ([]*Attachment, error) {
	recordImageID, _ := r.RecordImageID(ctx, refType, refID)
	rows, err := r.db.Query(ctx, `
		SELECT id, ref_type, ref_id, filename, filepath, mimetype,
		       size_bytes, COALESCE(caption,''), created_by, created_at,
		       COALESCE(doc_kind,''), COALESCE(source_url,''), source_checked_at
		FROM attachments WHERE ref_type=$1 AND ref_id=$2
		ORDER BY created_at DESC`, refType, refID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*Attachment
	for rows.Next() {
		a := &Attachment{}
		rows.Scan(&a.ID, &a.RefType, &a.RefID, &a.Filename,
			&a.Filepath, &a.Mimetype, &a.SizeBytes,
			&a.Caption, &a.CreatedBy, &a.CreatedAt,
			&a.DocKind, &a.SourceURL, &a.SourceCheckedAt)
		a.URL = "/uploads/" + a.Filepath
		a.NextcloudPath = nextcloudRemotePath(a.RefType, a.RefID, a.Filename)
		a.IsImage = strings.HasPrefix(strings.ToLower(a.Mimetype), "image/")
		a.RecordImage = recordImageID != "" && a.ID == recordImageID
		list = append(list, a)
	}
	return list, nil
}

func (r *Repository) RecordImageID(ctx context.Context, refType, refID string) (string, error) {
	var table string
	switch refType {
	case "ticket":
		table = "tickets"
	case "fault":
		table = "faults"
	case "maintenance_task":
		table = "maintenance_tasks"
	default:
		return "", nil
	}
	var id *string
	err := r.db.QueryRow(ctx, fmt.Sprintf(`SELECT record_image_attachment_id::text FROM %s WHERE id=$1`, table), refID).Scan(&id)
	if err != nil || id == nil {
		return "", err
	}
	return *id, nil
}

func (r *Repository) SetRecordImage(ctx context.Context, refType, refID, id string) error {
	var table string
	switch refType {
	case "ticket":
		table = "tickets"
	case "fault":
		table = "faults"
	case "maintenance_task":
		table = "maintenance_tasks"
	default:
		return fmt.Errorf("ref_type %q unterstützt kein datensatzbild", refType)
	}
	var ok bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM attachments
			WHERE id=$1 AND ref_type=$2 AND ref_id=$3 AND lower(mimetype) LIKE 'image/%'
		)`, id, refType, refID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("bild nicht gefunden")
	}
	_, err := r.db.Exec(ctx, fmt.Sprintf(`UPDATE %s SET record_image_attachment_id=$1 WHERE id=$2`, table), id, refID)
	return err
}

func (r *Repository) Delete(ctx context.Context, id, userID string) (*Attachment, error) {
	a := &Attachment{}
	err := r.db.QueryRow(ctx, `
		DELETE FROM attachments
		WHERE id=$1 AND created_by=$2 AND COALESCE(doc_kind, '') NOT LIKE 'stocktake\_%'
		RETURNING id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, COALESCE(caption,''), created_by, created_at`, id, userID).
		Scan(&a.ID, &a.RefType, &a.RefID, &a.Filename, &a.Filepath, &a.Mimetype, &a.SizeBytes, &a.Caption, &a.CreatedBy, &a.CreatedAt)
	if err == nil {
		_, _ = r.db.Exec(ctx, `UPDATE tickets SET record_image_attachment_id=NULL WHERE record_image_attachment_id=$1`, id)
		_, _ = r.db.Exec(ctx, `UPDATE faults SET record_image_attachment_id=NULL WHERE record_image_attachment_id=$1`, id)
		_, _ = r.db.Exec(ctx, `UPDATE maintenance_tasks SET record_image_attachment_id=NULL WHERE record_image_attachment_id=$1`, id)
	}
	return a, err
}

// AfterSave wird nach jedem gespeicherten Anhang aufgerufen (z. B. fuer die
// Dokumentenablage auf einem Netzlaufwerk, internal/web/drives.go).
var AfterSave func(a *Attachment, absPath string)

// Service

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

// Grenzen beim Hochladen: je Datei und je Anfrage (nginx erlaubt 64 MB). Die Oberfläche
// (pdh-image.js, Datenblock pdh-boot „upload“) zeigt dieselben Zahlen.
const (
	MaxFileBytes    = 20 << 20
	MaxRequestBytes = 64 << 20 // Grenze für den Rumpf der Anfrage (Dateien plus Formularfelder)
	MaxTotalBytes   = 60 << 20 // alle Dateien einer Anfrage zusammen
)

// ErrTooLarge: nichts gespeichert, weil Dateien oder die ganze Anfrage zu groß waren.
type ErrTooLarge struct{ Msg string }

func (e *ErrTooLarge) Error() string { return e.Msg }

// multipartOverhead: Zuschlag auf die Dateisumme für das, was im Rumpf einer Multipart-Anfrage neben den
// Dateien steht – je Teil Trennzeile, Content-Disposition und Content-Type (rund 250–400 Byte) plus die
// kleinen Formularfelder (Beschriftung o. Ä.). 1 MiB reicht für gut 2500 Teile, weit mehr, als irgendein
// Formular sendet, und hält den Rumpf (60 + 1 MiB) unter den 64 MiB von nginx. Ohne Zuschlag würde eine
// Anfrage mit genau 60 MiB Dateien am Rumpfwächter scheitern.
const multipartOverhead = 1 << 20

// checkSize wacht über die Größe einer Upload-Anfrage und gilt für beide Einstiege (Upload, UploadStrict):
// Der Rumpf wird vor dem ersten Lesen auf Dateisumme plus Zuschlag begrenzt; danach zählt die Summe der
// Dateien aller Felder gegen 60 MiB; eine Einzeldatei über 20 MiB lehnt die ganze Anfrage ab.
func checkSize(r *http.Request) error {
	if r.MultipartForm == nil {
		r.Body = http.MaxBytesReader(nil, r.Body, MaxTotalBytes+multipartOverhead)
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return &ErrTooLarge{Msg: fmt.Sprintf("Die Anfrage ist zu groß – höchstens %d MB je Datei, zusammen höchstens %d MB.", MaxFileBytes>>20, MaxTotalBytes>>20)}
		}
		return nil // anderer Fehler: meldet s.upload
	}
	// alle Dateiteile aller Felder zählen; eine Einzeldatei über der Grenze lehnt die ganze Anfrage ab
	var total int64
	var tooBig, names []string
	for _, fhs := range r.MultipartForm.File {
		for _, fh := range fhs {
			total += fh.Size
			if len(names) < 10 {
				names = append(names, fh.Filename)
			}
			if fh.Size > MaxFileBytes {
				tooBig = append(tooBig, fmt.Sprintf("%s (%.1f MB)", fh.Filename, float64(fh.Size)/(1<<20)))
			}
		}
	}
	if len(tooBig) > 0 {
		return &ErrTooLarge{Msg: fmt.Sprintf("Datei zu groß: %s – höchstens %d MB je Datei.", strings.Join(tooBig, ", "), MaxFileBytes>>20)}
	}
	if total > MaxTotalBytes {
		return &ErrTooLarge{Msg: fmt.Sprintf("Die Dateien sind zusammen zu groß (%.1f MB: %s) – höchstens %d MB auf einmal.", float64(total)/(1<<20), strings.Join(names, ", "), MaxTotalBytes>>20)}
	}
	return nil
}

// Upload speichert die Dateien der Anfrage; zu große Einzeldateien werden (wie bisher) übersprungen, die
// Gesamtgrenze meldet *ErrTooLarge.
func (s *Service) Upload(ctx context.Context, refType, refID, userID string, r *http.Request) ([]*Attachment, error) {
	if err := checkSize(r); err != nil {
		return nil, err
	}
	saved, _, err := s.upload(ctx, refType, refID, userID, r)
	return saved, err
}

// UploadStrict wie Upload, meldet aber *ErrTooLarge, wenn nichts gespeichert wurde, weil die Dateien oder
// die Anfrage zu groß waren (der Browser zeigt dann den Grund, statt still nichts zu tun).
func (s *Service) UploadStrict(ctx context.Context, refType, refID, userID string, r *http.Request) (saved []*Attachment, skipped []string, err error) {
	if cerr := checkSize(r); cerr != nil {
		return nil, nil, cerr
	}
	tooMany := &ErrTooLarge{Msg: fmt.Sprintf("Die Dateien sind zusammen zu groß – höchstens %d MB auf einmal.", MaxTotalBytes>>20)}
	var big *http.MaxBytesError
	saved, tooBig, err := s.upload(ctx, refType, refID, userID, r)
	switch {
	case err != nil && errors.As(err, &big):
		return saved, nil, tooMany
	case err == nil && len(saved) == 0 && len(tooBig) > 0:
		return nil, nil, &ErrTooLarge{Msg: fmt.Sprintf("Datei zu groß: %s – höchstens %d MB je Datei.", strings.Join(tooBig, ", "), MaxFileBytes>>20)}
	}
	return saved, tooBig, err
}

func (s *Service) upload(ctx context.Context, refType, refID, userID string, r *http.Request) ([]*Attachment, []string, error) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return nil, nil, fmt.Errorf("formular parsen: %w", err)
	}
	var tooBig []string

	// refType und refID werden Teil des Dateipfads: keine Pfadtrenner, kein "..".
	if !safePathPart.MatchString(refType) || !safePathPart.MatchString(refID) {
		return nil, nil, errors.New("ungültiger Bezug für den Anhang")
	}
	subDir := filepath.Join(UploadDir, refType, refID)
	os.MkdirAll(subDir, 0755)

	var saved []*Attachment
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}

	ncClient := nextcloudClientFromEnv()

	for _, fh := range files {
		if fh.Size > MaxFileBytes {
			tooBig = append(tooBig, fmt.Sprintf("%s (%.1f MB)", fh.Filename, float64(fh.Size)/(1<<20)))
			log.Warn().Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Int64("size", fh.Size).Msg("attachment übersprungen: datei zu groß")
			continue
		}

		src, err := fh.Open()
		if err != nil {
			log.Warn().Err(err).Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Msg("attachment öffnen fehlgeschlagen")
			continue
		}
		defer src.Close()

		ext := strings.ToLower(filepath.Ext(fh.Filename))
		if ext == "" {
			ext = ".jpg"
		}
		allowed := map[string]bool{
			".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
			".pdf": true, ".doc": true, ".docx": true,
			".xls": true, ".xlsx": true, ".txt": true, ".csv": true,
			".url": true, ".webloc": true,
		}
		if !allowed[ext] {
			log.Warn().Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Str("ext", ext).Msg("attachment übersprungen: dateityp nicht erlaubt")
			continue
		}
		fname := fmt.Sprintf("%d%s", time.Now().UnixNano(), ext)
		relPath := filepath.Join(refType, refID, fname)
		absPath := filepath.Join(UploadDir, relPath)

		dst, err := os.Create(absPath)
		if err != nil {
			log.Error().Err(err).Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Str("path", absPath).Msg("attachment lokal speichern fehlgeschlagen")
			continue
		}
		var buf bytes.Buffer
		written, copyErr := io.Copy(io.MultiWriter(dst, &buf), src)
		closeErr := dst.Close()
		if copyErr != nil {
			log.Error().Err(copyErr).Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Msg("attachment lokal kopieren fehlgeschlagen")
			continue
		}
		if closeErr != nil {
			log.Error().Err(closeErr).Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Msg("attachment datei schließen fehlgeschlagen")
			continue
		}

		mime := fh.Header.Get("Content-Type")
		if mime == "" || mime == "application/octet-stream" {
			// manche Apps/Kameras schicken keinen Typ – dann nach Dateiendung
			if byExt := mimeByExt(ext); byExt != "" {
				mime = byExt
			} else {
				mime = "application/octet-stream"
			}
		}

		caption := r.FormValue("caption")
		a := &Attachment{
			RefType: refType, RefID: refID,
			Filename: fh.Filename, Filepath: relPath,
			Mimetype: mime, SizeBytes: int(written),
			Caption: caption, CreatedBy: userID,
		}
		if err := s.repo.Save(ctx, a); err == nil {
			a.URL = "/uploads/" + relPath
			a.IsImage = strings.HasPrefix(strings.ToLower(a.Mimetype), "image/")
			if ncClient.Enabled() && Mirrored(refType) {
				if p, err := ncClient.UploadAttachment(ctx, refType, refID, fh.Filename, bytes.NewReader(buf.Bytes())); err == nil {
					a.NextcloudPath = p
					log.Info().Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Str("nextcloud_path", p).Msg("attachment nach nextcloud gespiegelt")
				} else {
					log.Error().Err(err).Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Msg("attachment nextcloud webdav spiegelung fehlgeschlagen")
				}
			} else {
				log.Debug().Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Msg("nextcloud spiegelung deaktiviert")
			}
			_, herr := s.repo.db.Exec(ctx, `
				INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
				VALUES ($1, $2, 'attachment', 'attachments', $3, $4, 'Anhang hinzugefügt')`,
				refType, refID, a.Filename, userID)
			if herr != nil {
				if s.repo.inTx {
					// In der Transaktion des Aufrufers ist sie jetzt abgebrochen: der Fehler muss ihn erreichen, samt
					// den schon gespeicherten Anhängen (auch diesem), damit er die Dateien entfernen kann.
					saved = append(saved, a)
					return saved, tooBig, fmt.Errorf("verlauf schreiben: %w", herr)
				}
				log.Warn().Err(herr).Str("ref_type", refType).Str("ref_id", refID).Msg("attachment verlauf schreiben fehlgeschlagen")
			}
			if AfterSave != nil {
				go AfterSave(a, absPath)
			}
			saved = append(saved, a)
		} else {
			log.Error().Err(err).Str("ref_type", refType).Str("ref_id", refID).Str("filename", fh.Filename).Msg("attachment metadaten speichern fehlgeschlagen")
			// ohne Zeile keine Datei: sie wäre sonst verwaist
			if rerr := os.Remove(absPath); rerr != nil && !os.IsNotExist(rerr) {
				log.Error().Err(rerr).Str("path", absPath).Msg("attachment verwaiste datei entfernen fehlgeschlagen")
			}
			var gone *database.Refusal
			if errors.As(err, &gone) {
				return saved, tooBig, err // Ziel gelöscht: melden statt still nichts zu speichern
			}
			if s.repo.inTx {
				// die Transaktion des Aufrufers ist abgebrochen; weitere Dateien hätten keine Zeile
				return saved, tooBig, fmt.Errorf("anhang speichern: %w", err)
			}
		}
	}
	return saved, tooBig, nil
}

func (s *Service) List(ctx context.Context, refType, refID string) ([]*Attachment, error) {
	return s.repo.List(ctx, refType, refID)
}

// ErrStocktakeProof: Nachweise einer Inventur (Foto, Protokoll, doc_kind stocktake_…) bleiben
// erhalten – sie gehören zum Nachweis der Inventur und werden nicht gelöscht (FE-11).
var ErrStocktakeProof = errors.New("Dieser Anhang gehört zum Nachweis einer Inventur und kann nicht gelöscht werden.")

func (s *Service) Delete(ctx context.Context, id, userID string) error {
	var proof bool
	if err := s.repo.db.QueryRow(ctx, `SELECT COALESCE(doc_kind, '') LIKE 'stocktake\_%' FROM attachments WHERE id = $1`, id).Scan(&proof); err == nil && proof {
		return ErrStocktakeProof
	}
	a, err := s.repo.Delete(ctx, id, userID)
	if err != nil {
		log.Warn().Err(err).Str("attachment_id", id).Str("user_id", userID).Msg("attachment löschen: datensatz nicht gefunden oder nicht erlaubt")
		return nil
	}
	if a.Filepath != "" {
		if err := os.Remove(filepath.Join(UploadDir, a.Filepath)); err != nil && !os.IsNotExist(err) {
			log.Error().Err(err).Str("attachment_id", a.ID).Str("ref_type", a.RefType).Str("ref_id", a.RefID).Str("filename", a.Filename).Str("path", a.Filepath).Msg("attachment lokale datei löschen fehlgeschlagen")
		} else {
			log.Info().Str("attachment_id", a.ID).Str("ref_type", a.RefType).Str("ref_id", a.RefID).Str("filename", a.Filename).Msg("attachment lokale datei gelöscht")
		}
	}
	ncClient := nextcloudClientFromEnv()
	if ncClient.Enabled() && Mirrored(a.RefType) {
		if p, err := ncClient.DeleteAttachment(ctx, a.RefType, a.RefID, a.Filename); err != nil {
			log.Error().Err(err).Str("attachment_id", a.ID).Str("ref_type", a.RefType).Str("ref_id", a.RefID).Str("filename", a.Filename).Str("nextcloud_path", p).Msg("attachment nextcloud webdav löschen fehlgeschlagen")
		} else {
			log.Info().Str("attachment_id", a.ID).Str("ref_type", a.RefType).Str("ref_id", a.RefID).Str("filename", a.Filename).Str("nextcloud_path", p).Msg("attachment aus nextcloud gelöscht")
		}
	}
	return nil
}

func (s *Service) SetRecordImage(ctx context.Context, refType, refID, id string) error {
	if err := s.repo.SetRecordImage(ctx, refType, refID, id); err != nil {
		return err
	}
	_, _ = s.repo.db.Exec(ctx, `
		INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message)
		VALUES ($1, $2, 'record_image', 'record_image_attachment_id', $3, 'Datensatzbild gesetzt')`,
		refType, refID, id)
	return nil
}

// Handler

type Handler struct {
	svc *Service
	// WriteAllowed: darf die Person Dateien an diesen Datensatz hängen und sein Bild wählen? status 0 = ja.
	// Gesetzt von internal/web; ohne Prüfer wird abgelehnt. refType und refID werden Teil des
	// Dateipfads – der Prüfer lässt nur bekannte Arten und UUIDs zu.
	WriteAllowed func(r *http.Request, refType, refID string) (status int, msg string)
	// ListAllowed: darf die Liste der Anhänge dieses Datensatzes abgerufen werden? status 0 = ja.
	// Ohne Prüfer wie bisher (frei für Angemeldete); gesetzt von internal/web.
	ListAllowed func(r *http.Request, refType, refID string) (status int, msg string)
	// DeleteAllowed: darf dieser Anhang über die Schnittstelle gelöscht werden? status 0 = ja.
	// Ohne Prüfer wie bisher (nur selbst hochgeladene Dateien, das prüft die Abfrage).
	DeleteAllowed func(r *http.Request, id string) (status int, msg string)
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))
	r.Post("/{refType}/{refID}", h.Upload)
	r.Get("/{refType}/{refID}", h.List)
	r.Post("/{refType}/{refID}/{id}/record-image", h.SetRecordImage)
	r.Delete("/{id}", h.Delete)
	return r
}

// writable beantwortet die Anfrage selbst, wenn die Person an diesem Datensatz nichts ändern darf.
func (h *Handler) writable(w http.ResponseWriter, r *http.Request, refType, refID string) bool {
	code, msg := http.StatusForbidden, "keine berechtigung"
	if h.WriteAllowed != nil {
		code, msg = h.WriteAllowed(r, refType, refID)
	}
	if code != 0 {
		response.Error(w, code, msg)
		return false
	}
	return true
}

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	refType := chi.URLParam(r, "refType")
	refID := chi.URLParam(r, "refID")
	if !h.writable(w, r, refType, refID) {
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	files, skipped, err := h.svc.UploadStrict(r.Context(), refType, refID, userID, r)
	if err != nil {
		var big *ErrTooLarge
		if errors.As(err, &big) {
			w.Header().Set("X-PDH-Max-File-MB", strconv.Itoa(MaxFileBytes>>20)) // die geltenden Grenzen: so erkennt der Browser eine 413 des PDH (nginx schickt sie nicht mit)
			w.Header().Set("X-PDH-Max-Total-MB", strconv.Itoa(MaxTotalBytes>>20))
			response.Error(w, http.StatusRequestEntityTooLarge, big.Msg)
			return
		}
		var gone *database.Refusal
		if errors.As(err, &gone) {
			response.Error(w, http.StatusConflict, gone.Msg)
			return
		}
		response.Error(w, 500, err.Error())
		return
	}
	if len(skipped) > 0 { // einige Dateien waren zu groß, andere sind gespeichert
		w.Header().Set("X-PDH-Skipped", url.QueryEscape(strings.Join(skipped, ", ")))
	}
	response.JSON(w, 201, files)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	refType, refID := chi.URLParam(r, "refType"), chi.URLParam(r, "refID")
	if h.ListAllowed != nil {
		if code, msg := h.ListAllowed(r, refType, refID); code != 0 {
			response.Error(w, code, msg)
			return
		}
	}
	files, err := h.svc.List(r.Context(), refType, refID)
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, files)
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	if h.DeleteAllowed != nil {
		if code, msg := h.DeleteAllowed(r, chi.URLParam(r, "id")); code != 0 {
			response.Error(w, code, msg)
			return
		}
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	if err := h.svc.Delete(r.Context(), chi.URLParam(r, "id"), userID); errors.Is(err, ErrStocktakeProof) {
		response.Error(w, http.StatusConflict, err.Error())
		return
	}
	response.JSON(w, 200, map[string]string{"status": "gelöscht"})
}

func (h *Handler) SetRecordImage(w http.ResponseWriter, r *http.Request) {
	refType, refID := chi.URLParam(r, "refType"), chi.URLParam(r, "refID")
	if !h.writable(w, r, refType, refID) {
		return
	}
	if err := h.svc.SetRecordImage(r.Context(), refType, refID, chi.URLParam(r, "id")); err != nil {
		response.Error(w, 400, err.Error())
		return
	}
	response.JSON(w, 200, map[string]string{"status": "ok"})
}

func nextcloudClientFromEnv() *nextcloud.Client {
	return nextcloud.NewClient(nextcloud.Config{
		Enabled:  strings.EqualFold(os.Getenv("PDH_NEXTCLOUD_ENABLED"), "true") || os.Getenv("PDH_NEXTCLOUD_ENABLED") == "1",
		BaseURL:  os.Getenv("PDH_NEXTCLOUD_BASEURL"),
		Username: os.Getenv("PDH_NEXTCLOUD_USERNAME"),
		Password: os.Getenv("PDH_NEXTCLOUD_PASSWORD"),
		RootPath: os.Getenv("PDH_NEXTCLOUD_ROOTPATH"),
	})
}

func nextcloudRemotePath(refType, refID, filename string) string {
	root := os.Getenv("PDH_NEXTCLOUD_ROOTPATH")
	if root == "" {
		root = "PDH"
	}
	module := map[string]string{"ticket": "Tickets", "fault": "Stoerungen", "maintenance_task": "Wartung"}[refType]
	if module == "" {
		module = refType
	}
	return strings.Trim(root, "/") + "/" + module + "/" + refID + "/" + filename
}

// mimeByExt: Dateityp nach Endung fuer Uploads ohne Content-Type.
func mimeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".heic":
		return "image/heic"
	case ".pdf":
		return "application/pdf"
	}
	return ""
}
