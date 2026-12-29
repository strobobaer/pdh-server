package web

import (
	"bytes"
	"compress/zlib"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

func stTestConf(t *testing.T) *model.Configuration {
	t.Helper()
	conf, err := api.LoadConfiguration(api.ConfigurationOptions{Mode: api.ConfigurationModeStateless})
	if err != nil {
		t.Fatal(err)
	}
	return conf
}

// stCopyPages: Seitenzahl und wie viele Seiten den Vermerk „Kopie“ tragen. Jede Seite wird einzeln
// herausgelöst; gesucht wird der Stempel (Helvetica) bzw. der Text in der Go-Schrift (UTF-16).
func stCopyPages(t *testing.T, data []byte) (pages, marked int) {
	t.Helper()
	return stMarkPages(t, data, stCopyMark)
}

// stMarkPages: Seiten und wie viele davon den Aufdruck mark tragen.
func stMarkPages(t *testing.T, data []byte, mark string) (pages, marked int) {
	t.Helper()
	ctx := context.Background()
	doc, err := api.ReadAndValidate(ctx, bytes.NewReader(data), stTestConf(t))
	if err != nil {
		t.Fatalf("pdf nicht lesbar: %v", err)
	}
	for i := 1; i <= doc.PageCount; i++ {
		var one bytes.Buffer
		if err := api.Trim(ctx, bytes.NewReader(data), &one, []string{strconv.Itoa(i)}, stTestConf(t)); err != nil {
			t.Fatal(err)
		}
		if stHasMark(one.Bytes(), mark) {
			marked++
		}
	}
	return doc.PageCount, marked
}

func stHasMark(data []byte, mark string) bool {
	var utf []byte
	for _, c := range []byte(mark) {
		utf = append(utf, 0, c)
	}
	for rest := data; ; {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			return false
		}
		rest = bytes.TrimLeft(rest[i+len("stream"):], "\r\n")
		body := rest
		if j := bytes.Index(body, []byte("endstream")); j >= 0 {
			body, rest = body[:j], body[j+len("endstream"):]
		}
		if z, err := zlib.NewReader(bytes.NewReader(body)); err == nil {
			if plain, _ := io.ReadAll(z); len(plain) > 0 {
				body = plain
			}
		}
		if bytes.Contains(body, []byte("("+mark+")")) || bytes.Contains(body, utf) {
			return true
		}
	}
}

func stTestImage(t *testing.T, w, h int, asPNG bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{255, 255, 255, 255}
			if y%60 < 6 && x > w/10 && x < w*9/10 {
				c = color.RGBA{30, 30, 30, 255}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	var err error
	if asPNG {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// stTestPDF: ein „Scan“ als PDF mit n Seiten (seitenfüllende Fläche).
func stTestPDF(t *testing.T, n int) []byte {
	t.Helper()
	p := newSTPDF("P", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 0)
	for i := range n {
		p.AddPage()
		p.SetFillColor(230, 230, 230)
		p.Rect(0, 0, 210, 297, "F")
		p.font("", 14)
		p.Text(20, 30, "Unterschriebenes Blatt "+strconv.Itoa(i+1))
	}
	data, err := p.bytes()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// stTestEncrypted: PDF mit Rechteschutz, mit userPW auch mit Kennwort zum Öffnen.
func stTestEncrypted(t *testing.T, data []byte, userPW string) []byte {
	t.Helper()
	conf := stTestConf(t)
	conf.UserPW, conf.OwnerPW = userPW, "geheim"
	var buf bytes.Buffer
	if err := api.Encrypt(context.Background(), bytes.NewReader(data), &buf, conf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStocktakeCopyStamp(t *testing.T) {
	ctx, at := context.Background(), time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	original := stTestPDF(t, 3)
	if _, marked := stCopyPages(t, original); marked != 0 {
		t.Fatalf("Ausgangsdatei gilt schon als Kopie: %d", marked)
	}
	for name, in := range map[string]struct {
		data     []byte
		mimetype string
		pages    int
	}{
		"pdf": {original, "application/pdf", 3},
		"jpg": {stTestImage(t, 900, 600, false), "image/jpeg", 1},
		"png": {stTestImage(t, 600, 900, true), "image/png", 1},
	} {
		before := bytes.Clone(in.data)
		out, err := stampStocktakeCopy(ctx, in.data, in.mimetype, at)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if pages, marked := stCopyPages(t, out); pages != in.pages || marked != in.pages {
			t.Errorf("%s: %d von %d Seiten mit Vermerk, erwartet %d", name, marked, pages, in.pages)
		}
		if !bytes.Equal(before, in.data) {
			t.Errorf("%s: Eingabe verändert", name)
		}
	}

	// verschlüsselt oder beschädigt: ablehnen, nie ungekennzeichnet liefern
	encrypted := func(userPW string) []byte { return stTestEncrypted(t, original, userPW) }
	for name, data := range map[string][]byte{
		"mit Kennwort":     encrypted("offen"),
		"nur Rechteschutz": encrypted(""),
		"abgeschnitten":    original[:len(original)/3],
		"nur Kopfzeile":    []byte("%PDF-1.7\nkein Inhalt"),
		"kein Bild":        []byte("\x89PNG\r\n\x1a\n\x00\x00\x00"),
	} {
		mimetype := "application/pdf"
		if name == "kein Bild" {
			mimetype = "image/png"
		}
		if out, err := stampStocktakeCopy(ctx, data, mimetype, at); err == nil || out != nil {
			t.Errorf("%s: nicht abgelehnt (%d Bytes)", name, len(out))
		}
	}
}

// Ein Protokoll über mehrere Seiten trägt nach dem Stempeln auf jeder Seite „Kopie“.
func TestStocktakeCopyProtocolPages(t *testing.T) {
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	d := &stDocument{Number: "INV-1", Status: "booked", CreatedAt: at, ClosedAt: &at}
	for i := range 90 {
		d.Rows = append(d.Rows, stDocRow{Path: "Halle › Fach " + strconv.Itoa(i/10), Name: "Teil " + strconv.Itoa(i), Unit: "Stk", HasPart: true, Expected: 2})
	}
	data, err := renderStocktakeProtocol(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, marked := stCopyPages(t, data); marked != 0 {
		t.Fatalf("Original trägt „Kopie“: %d", marked)
	}
	out, err := stampStocktakeCopy(context.Background(), data, "application/pdf", at)
	if err != nil {
		t.Fatal(err)
	}
	if pages, marked := stCopyPages(t, out); pages < 3 || marked != pages {
		t.Errorf("%d von %d Seiten mit Vermerk", marked, pages)
	}
}

func TestStocktakeCopyRouteRules(t *testing.T) {
	for _, c := range []struct {
		method, header, value string
		want                  bool
	}{
		{"GET", "", "", true}, {"HEAD", "", "", false}, {"GET", "Sec-Purpose", "prefetch;prerender", false},
		{"GET", "Purpose", "prefetch", false}, {"GET", "Range", "bytes=0-", false},
	} {
		r := httptest.NewRequest(c.method, "/", nil)
		if c.header != "" {
			r.Header.Set(c.header, c.value)
		}
		if got := stDelivers(r); got != c.want {
			t.Errorf("%s %s: %v", c.method, c.header, got)
		}
	}
	// die allgemeinen Wege für Anhänge geben nichts von der Inventur heraus
	h := &Handler{}
	if code, _ := h.apiAttachmentList(httptest.NewRequest("GET", "/", nil), refStocktake, "x"); code != http.StatusNotFound {
		t.Errorf("Anhangsliste: %d", code)
	}
	w := httptest.NewRecorder()
	UploadsHandler(t.TempDir()).ServeHTTP(w, httptest.NewRequest("GET", "/uploads/stocktake/x/scan.pdf", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("/uploads: %d", w.Code)
	}
	// Protokoll erstellen geht auch nur mit inventory.audit, alles andere an der Inventur nicht
	for path, audit := range map[string]bool{"/protocol": true, "/scan": false, "/counts": false, "/book": false} {
		_, perm, _, _, hit := matchGate("POST", "/inventory/stocktake/0192f000-0000-7000-8000-000000000001"+path)
		ok := gatePermOK(perm, func(p string) bool { return p == "inventory.audit" })
		if !hit || ok != audit || !gatePermOK(perm, func(p string) bool { return p == "inventory.book" }) {
			t.Errorf("%s: Recht %q", path, perm)
		}
	}
}
