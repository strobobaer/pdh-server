package web

// Vergleichsbilder zu einem Messwert an der Anlage (Sollzustand, Zeigerstellung, Foto der Messstelle).
// Die Bilder sind Anhänge (attachments) der Art „infra_measure“; ref_id ist infra_measures.id. Sicht: wer die
// Messwerte der Anlage sehen darf (maySeeReadings) – für die Datei unter /uploads (uploads_sight.go) und für die
// Karte im Reiter „Messwerte“. Hochladen, Beschriften und Entfernen: Recht „Anlage bearbeiten“ an der Anlage
// (wie das Anlegen und Ändern der Messwerte). Die allgemeine Anhang-Schnittstelle kennt die Art nicht
// (attachmentRefPrivate); Nextcloud bekommt sie nicht (attachments.Mirrored).

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
	"pdh/internal/modules/attachments"
)

const (
	refInfraMeasure     = "infra_measure"
	maxMeasureImages    = 12
	maxMeasureCaption   = 200
	measureImageMaxForm = 64 << 20
)

var measureImageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true}

// measureImage: ein Vergleichsbild in der Karte eines Messwerts.
type measureImage struct {
	ID, URL, Name, Caption string
}

// measureImageView: darf die Person die Vergleichsbilder dieses Messwerts (infra_measures.id) sehen?
func (h *Handler) measureImageView(r *http.Request, measureID string) bool {
	if !bareUUIDRe.MatchString(measureID) || h.db == nil {
		return false
	}
	var infra string
	if err := h.db.QueryRow(r.Context(), `SELECT infrastructure_id::text FROM infra_measures WHERE id = $1::uuid`, measureID).Scan(&infra); err != nil {
		return false
	}
	return h.maySeeReadings(r, infra)
}

// loadMeasureImages: die Bilder aller Messwerte der Anlage, je Feld in der Reihenfolge des Hochladens.
func (h *Handler) loadMeasureImages(r *http.Request, infraID string) map[string][]measureImage {
	out := map[string][]measureImage{}
	rows, err := h.db.Query(r.Context(), `SELECT m.field_id::text, a.id::text, a.filepath, a.filename, COALESCE(a.caption, '')
		FROM attachments a JOIN infra_measures m ON m.id = a.ref_id
		WHERE a.ref_type = $2 AND m.infrastructure_id = $1::uuid AND lower(a.mimetype) LIKE 'image/%'
		ORDER BY a.created_at, a.id`, infraID, refInfraMeasure)
	if err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("vergleichsbilder laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var field, fp string
		var im measureImage
		if rows.Scan(&field, &im.ID, &fp, &im.Name, &im.Caption) == nil {
			im.URL = "/uploads/" + filepath.ToSlash(fp)
			out[field] = append(out[field], im)
		}
	}
	return out
}

// measureImageTarget: gemeinsame Prüfung der drei Wege – Sicht, Recht, Messwert vorhanden. ok=false: schon beantwortet.
func (h *Handler) measureImageTarget(w http.ResponseWriter, r *http.Request) (infraID, fieldID string, ok bool) {
	infraID, fieldID = strings.ToLower(chi.URLParam(r, "id")), strings.ToLower(chi.URLParam(r, "field"))
	if !h.maySeeReadings(r, infraID) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return "", "", false
	}
	if !bareUUIDRe.MatchString(fieldID) {
		http.Error(w, "Messgröße nicht gefunden", http.StatusNotFound)
		return "", "", false
	}
	if _, err := readings.Get(r.Context(), h.db, infraID, fieldID); err != nil {
		http.Error(w, "Messgröße nicht gefunden", http.StatusNotFound)
		return "", "", false
	}
	return infraID, fieldID, true
}

// measureRowID: die Kennung des Messwerts an der Anlage; fehlt die Zeile (Vorgabe des Feldsatzes ohne eigene
// Angaben an der Anlage), wird sie ohne Abweichungen angelegt.
func (h *Handler) measureRowID(r *http.Request, infraID, fieldID string) (string, error) {
	ctx := r.Context()
	if _, err := h.db.Exec(ctx, `INSERT INTO infra_measures (infrastructure_id, field_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, infraID, fieldID); err != nil {
		return "", err
	}
	var id string
	err := h.db.QueryRow(ctx, `SELECT id::text FROM infra_measures WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, infraID, fieldID).Scan(&id)
	return id, err
}

// InfraMeasureImageUploadWeb: POST /infrastructure/{id}/measures/{field}/images – Bilder (Feld „files“, optional „caption“).
func (h *Handler) InfraMeasureImageUploadWeb(w http.ResponseWriter, r *http.Request) {
	infraID, fieldID, ok := h.measureImageTarget(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, measureImageMaxForm)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		h.renderInfraReadings(w, r, infraID, "", "Die Bilder konnten nicht gelesen werden – sie sind zu groß oder die Übertragung wurde unterbrochen.", nil)
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		files = r.MultipartForm.File["file"]
	}
	if len(files) == 0 {
		h.renderInfraReadings(w, r, infraID, "", "Bitte ein Bild auswählen.", nil)
		return
	}
	for _, fh := range files {
		if !measureImageExts[strings.ToLower(filepath.Ext(fh.Filename))] {
			h.renderInfraReadings(w, r, infraID, "", "Als Vergleichsbild sind nur Bilder erlaubt (JPG, PNG, GIF, WebP): "+fh.Filename, nil)
			return
		}
	}
	if c := []rune(strings.TrimSpace(r.FormValue("caption"))); len(c) > maxMeasureCaption {
		h.renderInfraReadings(w, r, infraID, "", "Die Bildunterschrift darf höchstens 200 Zeichen lang sein.", nil)
		return
	}
	mid, err := h.measureRowID(r, infraID, fieldID)
	if err != nil {
		h.renderInfraReadings(w, r, infraID, "", readingErrText(err), nil)
		return
	}
	var have int
	if err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, refInfraMeasure, mid).Scan(&have); err != nil {
		h.renderInfraReadings(w, r, infraID, "", readingErrText(err), nil)
		return
	}
	if have+len(files) > maxMeasureImages {
		h.renderInfraReadings(w, r, infraID, "", "Zu einem Messwert passen höchstens 12 Vergleichsbilder – bitte erst eines entfernen.", nil)
		return
	}
	r.Form.Set("caption", strings.TrimSpace(r.FormValue("caption")))
	saved, err := attachments.NewService(attachments.NewRepository(h.db)).Upload(r.Context(), refInfraMeasure, mid, getUser(r).ID, r)
	var big *attachments.ErrTooLarge
	switch {
	case errors.As(err, &big):
		h.renderInfraReadings(w, r, infraID, "", big.Msg, nil)
		return
	case err != nil:
		componentLog("anlagenwerte").Warn().Err(err).Msg("vergleichsbild speichern")
		h.renderInfraReadings(w, r, infraID, "", "Die Bilder konnten nicht gespeichert werden – bitte noch einmal versuchen.", nil)
		return
	case len(saved) == 0:
		h.renderInfraReadings(w, r, infraID, "", "Die Bilder wurden nicht gespeichert – erlaubt sind Bilder bis 20 MB.", nil)
		return
	}
	h.addHistory(r.Context(), "infrastructure", infraID, "update", "Messgröße", "", saved[0].Filename, "Vergleichsbild hinzugefügt", getUser(r).ID)
	h.renderInfraReadings(w, r, infraID, "Vergleichsbild gespeichert.", "", nil)
}

// measureImageOwned: gehört der Anhang als Bild zu diesem Messwert an dieser Anlage? Liefert die Kennung des Messwerts.
func (h *Handler) measureImageOwned(r *http.Request, infraID, fieldID, aid string) (string, bool) {
	var mid string
	err := h.db.QueryRow(r.Context(), `SELECT m.id::text FROM attachments a JOIN infra_measures m ON m.id = a.ref_id
		WHERE a.id = $1::uuid AND a.ref_type = $2 AND m.infrastructure_id = $3::uuid AND m.field_id = $4::uuid`,
		aid, refInfraMeasure, infraID, fieldID).Scan(&mid)
	return mid, err == nil
}

// InfraMeasureImageCaptionWeb: POST /infrastructure/{id}/measures/{field}/images/{aid} – Bildunterschrift ändern.
func (h *Handler) InfraMeasureImageCaptionWeb(w http.ResponseWriter, r *http.Request) {
	infraID, fieldID, ok := h.measureImageTarget(w, r)
	if !ok {
		return
	}
	aid := strings.ToLower(chi.URLParam(r, "aid"))
	if _, owned := h.measureImageOwned(r, infraID, fieldID, aid); !bareUUIDRe.MatchString(aid) || !owned {
		http.Error(w, "Bild nicht gefunden", http.StatusNotFound)
		return
	}
	c := strings.TrimSpace(r.FormValue("caption"))
	if len([]rune(c)) > maxMeasureCaption {
		h.renderInfraReadings(w, r, infraID, "", "Die Bildunterschrift darf höchstens 200 Zeichen lang sein.", nil)
		return
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE attachments SET caption = $2 WHERE id = $1::uuid AND ref_type = $3`, aid, c, refInfraMeasure); err != nil {
		h.renderInfraReadings(w, r, infraID, "", readingErrText(err), nil)
		return
	}
	h.renderInfraReadings(w, r, infraID, "Bildunterschrift gespeichert.", "", nil)
}

// InfraMeasureImageDeleteWeb: POST /infrastructure/{id}/measures/{field}/images/{aid}/delete – Bild entfernen.
func (h *Handler) InfraMeasureImageDeleteWeb(w http.ResponseWriter, r *http.Request) {
	infraID, fieldID, ok := h.measureImageTarget(w, r)
	if !ok {
		return
	}
	aid := strings.ToLower(chi.URLParam(r, "aid"))
	mid, owned := h.measureImageOwned(r, infraID, fieldID, aid)
	if !bareUUIDRe.MatchString(aid) || !owned {
		http.Error(w, "Bild nicht gefunden", http.StatusNotFound)
		return
	}
	var fp, name string
	err := h.db.QueryRow(r.Context(), `DELETE FROM attachments WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid RETURNING filepath, filename`,
		aid, refInfraMeasure, mid).Scan(&fp, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Bild nicht gefunden", http.StatusNotFound)
		return
	}
	if err != nil {
		h.renderInfraReadings(w, r, infraID, "", readingErrText(err), nil)
		return
	}
	// nur Dateien unter uploads/infra_measure/ – der Pfad kommt aus dem Datensatz, wird aber trotzdem geprüft
	if rel := filepath.FromSlash(fp); filepath.IsLocal(rel) && strings.HasPrefix(filepath.ToSlash(rel), refInfraMeasure+"/") {
		if rerr := os.Remove(filepath.Join(attachments.UploadDir, rel)); rerr != nil && !os.IsNotExist(rerr) {
			componentLog("anlagenwerte").Error().Err(rerr).Msg("vergleichsbild-datei entfernen")
		}
	}
	h.addHistory(r.Context(), "infrastructure", infraID, "update", "Messgröße", name, "", "Vergleichsbild entfernt", getUser(r).ID)
	h.renderInfraReadings(w, r, infraID, "Vergleichsbild entfernt.", "", nil)
}
