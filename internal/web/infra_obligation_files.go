package web

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/attachments"
)

// Dokumente und Nachweise der Einträge einer Anlage (Reiter „Prüfungen & Nachweise“): ein Anhang
// an einem Eintrag (ref_type „obligation“) oder an einem Nachweis (ref_type „obligation_log“).
// Abrufbar sind sie nur über die Wege an der Anlage (/infrastructure/{id}/obligations/{oid}/files…)
// mit dem Recht des Eintrags – nie über /uploads (uploads.go) und nie über die allgemeine
// Anhang-Schnittstelle (api_guard.go). Der Dateipfad kommt aus dem Datensatz, nie aus der Adresse.

const (
	refObligation    = "obligation"
	refObligationLog = "obligation_log"

	obligationUploadMax = 64 << 20 // Formular insgesamt; je Datei gilt die Grenze des Anhangs-Dienstes
)

var errObligationFileRejected = errors.New("Die Datei wurde nicht gespeichert – erlaubt sind Bilder, PDF, Office-Dateien, Text und CSV bis 20 MB")

var errObligationFormUnreadable = errors.New("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")

var errObligationFileUnreadable = errors.New("Die Datei konnte nicht gelesen werden – sie ist zu groß (höchstens 64 MB je Vorgang) oder die Übertragung wurde unterbrochen")

// attachmentRefPrivate: gehört die Art zu den Anhängen der Einträge einer Anlage?
func attachmentRefPrivate(refType string) bool {
	t := strings.ToLower(strings.TrimSpace(refType))
	return t == refObligation || t == refObligationLog || t == refGaugeCalibration || t == refLabOrder || // Kalibrierscheine: nur /gauges/{id}/files/{aid}
		t == refCompanyLog || // Nachweise betrieblicher Pflichten: nur /rechtsquellen/betrieb/{id}/datei/{aid}
		t == refStocktake || // Inventur: nur /inventory/stocktake/{id}/documents/{att}
		t == refInfraMeasure // Vergleichsbilder eines Messwerts: nur /infrastructure/{id}/measures/{field}/images (measure_images.go)
}

// obligationUUID: Kennung aus der Adresse in der üblichen Schreibweise (klein); sonst nicht gültig.
func obligationUUID(s string) (string, bool) {
	if !bareUUIDRe.MatchString(s) {
		return "", false
	}
	return strings.ToLower(s), true
}

// obligationAttachmentOwned: SQL-Bedingung „der Anhang gehört zum Eintrag $2 (selbst oder an einem seiner
// Nachweise)“ für die Tabelle attachments (Alias a).
const obligationAttachmentOwned = `((a.ref_type = 'obligation' AND a.ref_id = $2::uuid)
	OR (a.ref_type = 'obligation_log' AND a.ref_id IN (SELECT l.id FROM infra_obligation_log l WHERE l.obligation_id = $2::uuid)))`

// obligationFileNotFound: einheitliche Antwort für alles, was es hier für die Person nicht gibt.
func obligationFileNotFound(w http.ResponseWriter) {
	http.Error(w, errObligationNotFound.Error(), http.StatusNotFound)
}

// obligationFileErr beantwortet einen abgelehnten Zugriff: „nicht gefunden“ (fremde Kennung, Cybersecurity
// ohne Recht) als 404, alles andere als Weiterleitung mit Meldung wie bei den übrigen Aktionen.
func obligationFileErr(w http.ResponseWriter, r *http.Request, infraID string, err error) {
	if errors.Is(err, errObligationNotFound) {
		obligationFileNotFound(w)
		return
	}
	http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
}

// obligationFileTarget prüft Adresse und Recht vor jeder Dateioperation: Kennungen in der üblichen
// Schreibweise, der Eintrag gehört zur Anlage, die Person sieht ihn und bringt need mit.
func (h *Handler) obligationFileTarget(w http.ResponseWriter, r *http.Request, need func(obligationRights) bool) (infraID, oid string, acc obligationAccessInfo, ok bool) {
	var ok1, ok2 bool
	if infraID, ok1 = obligationUUID(chi.URLParam(r, "id")); !ok1 {
		obligationFileNotFound(w)
		return
	}
	if oid, ok2 = obligationUUID(chi.URLParam(r, "oid")); !ok2 {
		obligationFileNotFound(w)
		return
	}
	acc, err := h.obligationAccess(r, infraID, oid, need)
	if err != nil {
		obligationFileErr(w, r, infraID, err)
		return
	}
	return infraID, oid, acc, true
}

// InfraObligationFileUploadWeb: POST /infrastructure/{id}/obligations/{oid}/files – Datei(en) an den
// Eintrag hängen (Feld „file“). Am ersetzten, freigegebenen und abgenommenen Pflichtenheft gesperrt
// (obligationLockErr). Alles geschieht in EINER Transaktion über EINE Verbindung: erst der Eintrag unter
// FOR SHARE (Art, Anlage und Status werden dort geprüft), dann die Datei samt Anhangszeile und Verlaufszeile.
// Bis zum Festschreiben ist von der Datei für niemanden etwas sichtbar; eine gleichzeitige Freigabe oder ein
// Wechsel der Art wartet auf das Ende und sieht danach den Anhang (und lehnt sich selbst ab).
func (h *Handler) InfraObligationFileUploadWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid, acc, ok := h.obligationFileTarget(w, r, func(rt obligationRights) bool { return rt.Edit })
	if !ok {
		return
	}
	back := func(msg string, err error) {
		http.Redirect(w, r, obligationBack(infraID, msg, err), http.StatusSeeOther)
	}
	r.Body = http.MaxBytesReader(w, r.Body, obligationUploadMax)
	// Das Formular wird vor der Transaktion gelesen: ein langsamer Upload hält sonst Verbindung
	// und Zeilensperre für die ganze Übertragung. Service.Upload parst danach nicht noch einmal.
	if perr := r.ParseMultipartForm(32 << 20); perr != nil {
		componentLog("pruefpflichten").Warn().Err(perr).Msg("datei am eintrag: formular lesen")
		back("", errObligationFileUnreadable)
		return
	}
	ctx := r.Context()
	// Vorprüfung ohne Sperre: ein offensichtlich gesperrter Eintrag nimmt gar keine Datei an.
	var status string
	if err := h.db.QueryRow(ctx, `SELECT status FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $3`,
		oid, infraID, acc.Kind).Scan(&status); err != nil {
		obligationFileErr(w, r, infraID, obligationReadErr(err, "datei: eintrag lesen"))
		return
	}
	if err := obligationLockErr(acc.Kind, status); err != nil {
		back("", err)
		return
	}
	uid := getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		back("", obligationPlainErr(err))
		return
	}
	defer tx.Rollback(ctx) // nach dem Commit ohne Wirkung
	xid, err := obligationXID(ctx, tx)
	if err != nil {
		back("", obligationPlainErr(err))
		return
	}
	// Maßgebliche Prüfung unter der Sperre, VOR dem Speichern. Unter der offenen Transaktion geht nichts über h.db.
	if err = tx.QueryRow(ctx, `SELECT status FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $3 FOR SHARE`,
		oid, infraID, acc.Kind).Scan(&status); err != nil {
		obligationFileErr(w, r, infraID, obligationReadErr(err, "datei: eintrag sperren"))
		return
	}
	if err = obligationLockErr(acc.Kind, status); err != nil {
		back("", err)
		return
	}
	saved, err := attachments.NewService(attachments.NewRepositoryTx(tx)).Upload(ctx, refObligation, oid, uid, r)
	commitFailed := false
	if err == nil && len(saved) > 0 {
		if err = obligationCommit(ctx, tx); err != nil {
			commitFailed = true
		}
	}
	if err != nil || len(saved) == 0 {
		// Erst zurückrollen, dann die Dateien dieses Aufrufs entfernen: nie eine Zeile ohne Datei. Nach einem
		// Fehler des Commits selbst ist der Ausgang unklar: dann nur entfernen, wenn die Transaktion sicher
		// abgebrochen ist (pg_xact_status = aborted).
		if rerr := tx.Rollback(ctx); rerr != nil && !errors.Is(rerr, pgx.ErrTxClosed) {
			componentLog("pruefpflichten").Error().Err(rerr).Msg("datei am eintrag: zurückrollen")
		}
		if commitFailed {
			h.removeObligationFilesAfterCommitErr(ctx, xid, saved)
			back("", obligationPlainErr(err))
			return
		}
		removeObligationFiles(obligationPaths(saved))
		if err != nil {
			componentLog("pruefpflichten").Warn().Err(err).Msg("datei am eintrag: speichern")
			back("", errors.New("Die Datei konnte nicht gespeichert werden – bitte eine Datei auswählen und es noch einmal versuchen"))
			return
		}
		back("", errObligationFileRejected)
		return
	}
	names := make([]string, len(saved))
	for i, a := range saved {
		names[i] = a.Filename
	}
	// Cybersecurity: den Verlaufseintrag „Anhang hinzugefügt“ mit dem Dateinamen schreibt schon der
	// Anhangs-Dienst unter dem Eintrag; hier nur für die übrigen Arten (Verlauf der Anlage).
	if !obligationIsCyber(acc.Kind) {
		h.obligationHistory(ctx, infraID, oid, false, "Datei", "", strings.Join(names, ", "), "Datei hochgeladen", uid)
	}
	back("Datei gespeichert", nil)
}

// InfraObligationFileDeleteWeb: POST /infrastructure/{id}/obligations/{oid}/files/{aid}/delete – eine Datei
// am Eintrag oder an einem seiner Nachweise entfernen. Gehört der Anhang nicht zu diesem Eintrag: 404.
// Die Sperre der Pflichtenhefte gilt für Dateien am Eintrag und an seinen Nachweisen (ein Nachweis samt Datei
// entsteht nur beim Erledigen, das am freigegebenen und abgenommenen Pflichtenheft möglich bleibt).
func (h *Handler) InfraObligationFileDeleteWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid, acc, ok := h.obligationFileTarget(w, r, func(rt obligationRights) bool { return rt.Edit })
	if !ok {
		return
	}
	aid, ok := obligationUUID(chi.URLParam(r, "aid"))
	if !ok {
		obligationFileNotFound(w)
		return
	}
	back := func(msg string, err error) {
		http.Redirect(w, r, obligationBack(infraID, msg, err), http.StatusSeeOther)
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		back("", obligationPlainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $3 FOR SHARE`,
		oid, infraID, acc.Kind).Scan(&status); err != nil {
		obligationFileErr(w, r, infraID, obligationReadErr(err, "datei löschen: eintrag sperren"))
		return
	}
	var refType, fp, name string
	err = tx.QueryRow(ctx, `DELETE FROM attachments a WHERE a.id = $1::uuid AND `+obligationAttachmentOwned+` RETURNING a.ref_type, a.filepath, a.filename`,
		aid, oid).Scan(&refType, &fp, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		obligationFileNotFound(w)
		return
	}
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("datei löschen")
		back("", obligationPlainErr(err))
		return
	}
	if lock := obligationLockErr(acc.Kind, status); lock != nil {
		back("", lock) // die Zeile bleibt: der Rollback macht das Löschen rückgängig
		return
	}
	if err := tx.Commit(ctx); err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("datei löschen: abschließen")
		back("", obligationPlainErr(err))
		return
	}
	removeObligationFiles([]string{fp})
	h.obligationHistory(ctx, infraID, oid, obligationIsCyber(acc.Kind), "Datei", name, "", "Datei gelöscht", getUser(r).ID)
	back("Datei gelöscht", nil)
}

// InfraObligationFileWeb: GET /infrastructure/{id}/obligations/{oid}/files/{aid} – Datei abrufen (immer als
// Download). Mit dem Ansehen-Recht der Anlage und dem des Eintrags; der Anhang muss zum Eintrag oder zu
// einem seiner Nachweise gehören, der Eintrag zur Anlage – sonst 404.
func (h *Handler) InfraObligationFileWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	infraID, oid, acc, ok := h.obligationFileTarget(w, r, func(rt obligationRights) bool { return rt.View })
	if !ok {
		return
	}
	aid, ok := obligationUUID(chi.URLParam(r, "aid"))
	if !ok {
		obligationFileNotFound(w)
		return
	}
	name, fp, err := h.obligationFileRow(r.Context(), infraID, oid, aid, acc.Kind)
	if errors.Is(err, pgx.ErrNoRows) {
		obligationFileNotFound(w)
		return
	}
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("datei lesen")
		http.Error(w, "Die Datei konnte gerade nicht gelesen werden", http.StatusInternalServerError)
		return
	}
	servePrivateFile(w, r, aid, name, fp)
}

// servePrivateFile liefert eine Datei aus den gesperrten Ordnern als Download; Recht und Zugehörigkeit prüft der Aufrufer.
func servePrivateFile(w http.ResponseWriter, r *http.Request, aid, name, fp string) {
	full, ok := obligationFilePath(fp)
	if !ok {
		componentLog("pruefpflichten").Error().Str("anhang", aid).Msg("dateipfad außerhalb der gesperrten Ordner")
		obligationFileNotFound(w)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		if !os.IsNotExist(err) {
			componentLog("pruefpflichten").Error().Err(err).Msg("datei öffnen")
		}
		obligationFileNotFound(w)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		obligationFileNotFound(w)
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if ct == "" {
		ct = "application/octet-stream"
	}
	hd := w.Header()
	hd.Set("Content-Type", ct)
	hd.Set("Content-Disposition", obligationDisposition(name))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	hd.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// obligationCommit schreibt fest, entkoppelt vom Abbruch der Anfrage (ein Abbruch des Browsers trifft den Commit
// nicht mitten drin).
func obligationCommit(ctx context.Context, tx pgx.Tx) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return tx.Commit(cctx)
}

// obligationPaths: die Dateipfade gespeicherter Anhänge.
func obligationPaths(atts []*attachments.Attachment) []string {
	paths := make([]string, len(atts))
	for i, a := range atts {
		paths[i] = a.Filepath
	}
	return paths
}

// obligationXID liest die Nummer der Transaktion tx (vor dem ersten Schreiben; die Transaktion schreibt ohnehin).
// Nach einem Fehler von Commit entscheidet allein ihr Status über das Schicksal der Dateien, nicht die
// Sichtbarkeit der Zeile für eine andere Verbindung.
func obligationXID(ctx context.Context, tx pgx.Tx) (string, error) {
	var xid string
	err := tx.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&xid)
	return xid, err
}

// removeObligationFilesAfterCommitErr räumt nach einem Fehler von Commit auf, dessen Ausgang unklar ist (die
// Verbindung kann nach dem Festschreiben abgebrochen sein, ein Commit kann noch auf den Spiegel warten). Die
// Dateien werden nur entfernt, wenn pg_xact_status der Transaktion xid „aborted“ meldet. Bei „committed“,
// „in progress“, NULL (zu alt oder unbekannt) und bei einem Fehler der Abfrage bleiben sie liegen (im Zweifel
// Dateien ohne Zeile, nie eine Zeile ohne Datei). Die Transaktion ist zu, die Abfrage läuft über den Pool.
// pg_xact_status gibt es ab PostgreSQL 13.
func (h *Handler) removeObligationFilesAfterCommitErr(ctx context.Context, xid string, atts []*attachments.Attachment) {
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var status *string
	qerr := h.db.QueryRow(qctx, `SELECT pg_xact_status($1::xid8)`, xid).Scan(&status)
	st := "unbekannt"
	if qerr == nil && status != nil {
		st = *status
	}
	remove := qerr == nil && status != nil && *status == "aborted"
	ev := componentLog("pruefpflichten").Warn()
	if qerr != nil {
		ev = ev.Err(qerr)
	}
	ev.Str("transaktion", xid).Str("status", st).Int("dateien", len(atts)).Bool("entfernt", remove).
		Msg("festschreiben: ausgang unklar")
	if remove {
		removeObligationFiles(obligationPaths(atts))
	}
}

// obligationLogUpload speichert den Prüfbericht eines Nachweises in einem Sicherungspunkt der Transaktion tx
// (dieselbe Verbindung, dieselbe Sperre auf dem Eintrag). Gibt true zurück, wenn nichts gespeichert wurde – dann
// ist der Sicherungspunkt zurückgenommen und die Datei entfernt, der Nachweis in tx bleibt. Sonst die Pfade der
// gespeicherten Dateien, die der Aufrufer entfernt, falls die äußere Transaktion scheitert.
func (h *Handler) obligationLogUpload(ctx context.Context, tx pgx.Tx, logID, uid string, r *http.Request) (lost bool, saved []*attachments.Attachment, err error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return false, nil, err // ohne Sicherungspunkt ist die äußere Transaktion nicht verwendbar
	}
	saved, uerr := attachments.NewService(attachments.NewRepositoryTx(sp)).Upload(ctx, refObligationLog, logID, uid, r)
	if uerr == nil && len(saved) > 0 {
		// Nur nach einem Dienst ohne Fehler. Scheitert das Freigeben des Sicherungspunkts, ist die äußere
		// Transaktion unbrauchbar: die Anfrage ist ein Fehler (der Aufrufer rollt zurück und entfernt die Dateien).
		if cerr := sp.Commit(ctx); cerr != nil {
			return false, saved, cerr
		}
		return false, saved, nil
	}
	if uerr != nil {
		componentLog("pruefpflichten").Warn().Err(uerr).Msg("nachweis: datei")
	}
	if rerr := sp.Rollback(ctx); rerr != nil {
		// Der Sicherungspunkt ließ sich nicht zurücknehmen: die äußere Transaktion bleibt abgebrochen.
		componentLog("pruefpflichten").Error().Err(rerr).Msg("nachweis: sicherungspunkt zurücknehmen")
		return true, saved, rerr
	}
	removeObligationFiles(obligationPaths(saved)) // erst nach dem Zurücknehmen: nie eine Zeile ohne Datei
	return true, nil, nil
}

// obligationFileRow liest Name und Pfad eines Anhangs des Eintrags. Die Abfrage verlangt zugleich, dass der Eintrag
// zu dieser Anlage gehört und noch die Art hat, für die das Recht geprüft wurde – wechselt die Art zwischen
// Prüfung und Abfrage, gibt es keine Datei (pgx.ErrNoRows).
func (h *Handler) obligationFileRow(ctx context.Context, infraID, oid, aid, kind string) (name, fp string, err error) {
	err = h.db.QueryRow(ctx, `SELECT a.filename, a.filepath FROM attachments a
		JOIN infra_obligations o ON o.id = $2::uuid AND o.infrastructure_id = $3::uuid AND o.kind = $4
		WHERE a.id = $1::uuid AND `+obligationAttachmentOwned, aid, oid, infraID, kind).Scan(&name, &fp)
	return
}

// obligationFilePath: der Pfad einer Datei auf der Platte aus dem Datensatz des Anhangs – nur unterhalb von
// uploads/obligation, uploads/obligation_log und uploads/legal_duty_log.
func obligationFilePath(fp string) (string, bool) {
	rel := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(fp, `\`, "/")))
	if !filepath.IsLocal(rel) {
		return "", false
	}
	first := strings.Split(filepath.ToSlash(rel), "/")[0]
	if first != refObligation && first != refObligationLog && first != refCompanyLog {
		return "", false
	}
	return filepath.Join(attachments.UploadDir, rel), true
}

// removeObligationFiles löscht Dateien von der Platte (und danach leere Ordner der Einträge). Ein
// Fehler gehört ins Protokoll, nicht in die Anzeige: der Datensatz ist dann schon weg.
func removeObligationFiles(paths []string) {
	for _, fp := range paths {
		full, ok := obligationFilePath(fp)
		if !ok {
			componentLog("pruefpflichten").Error().Str("pfad", fp).Msg("datei entfernen: pfad nicht gültig")
			continue
		}
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			componentLog("pruefpflichten").Error().Err(err).Str("pfad", fp).Msg("datei entfernen")
			continue
		}
		_ = os.Remove(filepath.Dir(full)) // nur wenn leer
	}
}

// obligationDisposition: Kopfzeile für den Download – immer „attachment“, der Name einmal als reines
// ASCII ohne Anführungszeichen und Zeilenumbrüche (alter Rückfall) und einmal nach RFC 5987.
func obligationDisposition(name string) string {
	var ascii strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
			ascii.WriteRune(c)
		default:
			ascii.WriteByte('_')
		}
	}
	if ascii.Len() == 0 {
		return "attachment; filename=datei; filename*=UTF-8''datei"
	}
	var enc strings.Builder
	for _, b := range []byte(name) {
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', strings.IndexByte("!#$&+-.^_`|~", b) >= 0:
			enc.WriteByte(b)
		default:
			fmt.Fprintf(&enc, "%%%02X", b)
		}
	}
	return "attachment; filename=" + ascii.String() + "; filename*=UTF-8''" + enc.String()
}

// obligationHasUpload: schickt die Anfrage mindestens eine Datei im Feld „file“ mit?
func obligationHasUpload(r *http.Request) bool {
	return r.MultipartForm != nil && len(r.MultipartForm.File["file"]) > 0
}

// loadObligationFiles hängt die Dateien an die Einträge und ihre (geladenen) Nachweise. Nur für
// Einträge, die die Person sehen darf – der Aufruf bekommt nur diese.
func (h *Handler) loadObligationFiles(ctx context.Context, list []obligationView, cyberOK bool) {
	for i := range list {
		o := &list[i]
		logs := make([]string, 0, len(o.Log))
		for _, l := range o.Log {
			logs = append(logs, l.ID)
		}
		rows, err := h.db.Query(ctx, `SELECT a.ref_type, a.ref_id::text, a.id::text, a.filename, a.size_bytes FROM attachments a
			JOIN infra_obligations o ON o.id = $1::uuid
			WHERE ((a.ref_type = 'obligation' AND a.ref_id = $1::uuid) OR (a.ref_type = 'obligation_log' AND a.ref_id = ANY($2::uuid[])))
			AND (o.kind <> 'cybersecurity' OR $3::bool)
			ORDER BY a.created_at, a.id`, o.ID, logs, cyberOK)
		if err != nil {
			componentLog("pruefpflichten").Warn().Err(err).Msg("dateien laden")
			continue
		}
		for rows.Next() {
			var refType, refID string
			var f obligationFile
			var size int64
			if rows.Scan(&refType, &refID, &f.ID, &f.Name, &size) != nil {
				continue
			}
			f.Size = humanSize(size)
			if refType == refObligation {
				o.Files = append(o.Files, f)
				continue
			}
			for j := range o.Log {
				if o.Log[j].ID == refID {
					o.Log[j].Files = append(o.Log[j].Files, f)
				}
			}
		}
		rows.Close()
	}
}
