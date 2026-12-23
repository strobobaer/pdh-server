package messenger

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const photoTestToken = "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"

// SendPhoto lädt das Bild als multipart hoch (Feld photo, Dateiname .jpg, still) und liefert die Nachrichtenkennung.
func TestTelegramSendPhotoUploadsMultipart(t *testing.T) {
	var gotPath, gotChat, gotSilent, gotName string
	var gotBytes []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mt != "multipart/form-data" {
			t.Errorf("Content-Type: %q", r.Header.Get("Content-Type"))
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			switch p.FormName() {
			case "chat_id":
				gotChat = string(b)
			case "disable_notification":
				gotSilent = string(b)
			case "photo":
				gotName, gotBytes = p.FileName(), b
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 77}})
	}))
	defer srv.Close()
	tg := &Telegram{Token: photoTestToken, Base: srv.URL, HTTP: srv.Client()}
	id, err := tg.SendPhoto(context.Background(), "4711", []byte("\xff\xd8JPEG"))
	if err != nil || id != "77" {
		t.Fatalf("SendPhoto: %q %v", id, err)
	}
	if gotPath != "/bot"+photoTestToken+"/sendPhoto" || gotChat != "4711" || gotSilent != "true" ||
		!strings.HasSuffix(gotName, ".jpg") || string(gotBytes) != "\xff\xd8JPEG" {
		t.Errorf("Anfrage: %q chat=%q still=%q datei=%q bytes=%d", gotPath, gotChat, gotSilent, gotName, len(gotBytes))
	}
}

// Fehler von Telegram kommen als SendError, nie mit Token.
func TestTelegramSendPhotoErrorHasNoToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 403, "description": "Forbidden: bot was blocked " + photoTestToken})
	}))
	defer srv.Close()
	tg := &Telegram{Token: photoTestToken, Base: srv.URL, HTTP: srv.Client()}
	_, err := tg.SendPhoto(context.Background(), "1", []byte("x"))
	var se *SendError
	if !errors.As(err, &se) || !se.Permanent || strings.Contains(err.Error(), photoTestToken) {
		t.Fatalf("Fehler: %v", err)
	}
}

// Der Anbieter und die Attrappe sind Bildsender; die Attrappe sammelt und kann scheitern.
func TestPhotoSenderImplementations(t *testing.T) {
	var _ PhotoSender = (*Telegram)(nil)
	var _ PhotoSender = (*Fake)(nil)
	f := &Fake{}
	if _, err := f.SendPhoto(context.Background(), "9", []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if l := f.PhotoList(); len(l) != 1 || l[0].To != "9" || l[0].Size != 3 {
		t.Fatalf("Bilder: %+v", l)
	}
	f.FailPhotoErr = errors.New("kaputt")
	if _, err := f.SendPhoto(context.Background(), "9", []byte("abc")); err == nil || len(f.PhotoList()) != 1 {
		t.Fatal("Fehler muss durchgereicht werden")
	}
}
