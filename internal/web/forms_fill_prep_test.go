package web

// D9c: Begrenzung der Foto-Aufbereitung. Jede Datei, die bearbeitet wird, zählt – auch eine beschädigte. Ein Formular
// hat höchstens 10 Fotos; darüber hinaus wird nichts mehr dekodiert.

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func TestFormPrepPhotosCountsEveryAttempt(t *testing.T) {
	schema := document.FillSchema{Inputs: []document.InputEntry{
		{Type: protocol.ElInPhoto, Input: protocol.Input{Key: "a", Label: "A", MaxPhotos: 8}},
		{Type: protocol.ElInPhoto, Input: protocol.Input{Key: "b", Label: "B", MaxPhotos: 8}},
	}}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, key := range []string{"p_a", "p_b"} {
		for i := 0; i < 8; i++ {
			fw, _ := mw.CreateFormFile(key, "kaputt.jpg")
			_, _ = fw.Write([]byte("kein bild"))
		}
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if err := req.ParseMultipartForm(32 << 20); err != nil {
		t.Fatal(err)
	}
	h := &Handler{}
	photos, probs := h.formPrepPhotos(context.Background(), req, schema)
	if len(photos) != 0 {
		t.Fatalf("Fotos: %d", len(photos))
	}
	// kaputte Dateien scheitern schon am Inhaltstyp; es zählt, wie viele überhaupt angefasst wurden
	tried, refused := 0, 0
	for _, p := range probs {
		if strings.Contains(p.Text, "Mehr Fotos sind nicht erlaubt") {
			refused++
		} else {
			tried++
		}
	}
	if tried != document.MaxFormPhotos || refused != 16-document.MaxFormPhotos {
		t.Errorf("versucht %d (erwartet %d), ohne Versuch abgewiesen %d (erwartet %d)", tried, document.MaxFormPhotos, refused, 16-document.MaxFormPhotos)
	}
}
