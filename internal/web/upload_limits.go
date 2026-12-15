package web

import "pdh/internal/modules/attachments"

// Grenzen und Maße für pdh-image.js (Fotos vor dem Hochladen verkleinern, Datenblock pdh-boot „upload“).
// Je Datei gilt die Grenze des Anhangsdienstes; je Anfrage bleibt Platz unter der Grenze von nginx (64 MB).
const (
	uploadImageEdge     = 2560 // längste Kante in Pixeln
	uploadImageQuality  = 85   // JPEG-Qualität in Prozent
	uploadImageSkipSize = 1 << 20
	uploadMaxTotalMB    = 60
)

func uploadBoot() map[string]any {
	return map[string]any{
		"edge":       uploadImageEdge,
		"quality":    uploadImageQuality,
		"skipBytes":  uploadImageSkipSize,
		"maxFileMB":  attachments.MaxFileBytes >> 20,
		"maxTotalMB": uploadMaxTotalMB,
		"requestMB":  attachments.MaxRequestBytes >> 20, // so viel lässt nginx je Anfrage durch
	}
}
