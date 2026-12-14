package web

// Bilder für E-Mail-Signaturen (0.82.166). Exchange hängt nur HTML an die Mail,
// Empfänger laden Bilder deshalb von einer öffentlichen Adresse: Der Upload legt
// die Datei unter einem zufälligen, nicht erratbaren Namen in uploads/signatures ab.

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"pdh/internal/modules/attachments"
)

const (
	sigImageDir = "signatures"
	sigImageMax = 2 << 20 // 2 MB – jede Mail lädt das Bild
)

var sigImageExt = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif"}

// M365SignatureImageWeb: POST /m365/signatures/image (Feld „file“) → {url, width}
func (h *Handler) M365SignatureImageWeb(w http.ResponseWriter, r *http.Request) {
	answer := func(code int, v map[string]any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(code int, msg string) { answer(code, map[string]any{"error": msg}) }
	if !h.canManageM365(r) {
		fail(http.StatusForbidden, "Keine Berechtigung.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, sigImageMax+64<<10)
	f, _, err := r.FormFile("file")
	if err != nil {
		fail(http.StatusBadRequest, "Bild fehlt oder ist größer als 2 MB.")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, sigImageMax+1))
	if err != nil || len(data) > sigImageMax {
		fail(http.StatusBadRequest, "Bild fehlt oder ist größer als 2 MB.")
		return
	}
	// Art aus dem Inhalt, nie aus Name oder Angabe (kein SVG: kann Skripte enthalten)
	ext := sigImageExt[http.DetectContentType(data)]
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if ext == "" || err != nil {
		fail(http.StatusBadRequest, "Nur PNG, JPG oder GIF.")
		return
	}
	dir := filepath.Join(attachments.UploadDir, sigImageDir)
	name := randomHex(16) + ext
	if err = os.MkdirAll(dir, 0o755); err == nil {
		path := filepath.Join(dir, name)
		if err = os.WriteFile(path, data, 0o644); err != nil {
			_ = os.Remove(path) // keine halbe Datei liegen lassen
		}
	}
	if err != nil {
		componentLog("microsoft").Error().Err(err).Msg("signaturbild speichern")
		fail(http.StatusInternalServerError, "Speichern nicht möglich (Server-Protokoll).")
		return
	}
	answer(http.StatusOK, map[string]any{
		"url":   h.publicBaseURL(r) + "/uploads/" + sigImageDir + "/" + name,
		"width": cfg.Width,
	})
}
