package web

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/extsync"
	"pdh/pkg/database"
)

func logoTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 10, G: 90, B: 200, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSyncLogoPrepare(t *testing.T) {
	out, sum, err := syncLogoPrepare(logoTestPNG(t, 900, 300))
	if err != nil || sum == "" {
		t.Fatalf("gültiges Bild abgelehnt: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != syncLogoEdge || cfg.Height != 85 {
		t.Fatalf("Ergebnis %+v %v, erwartet 256x85-PNG", cfg, err)
	}
	if _, sum2, _ := syncLogoPrepare(logoTestPNG(t, 900, 300)); sum2 != sum {
		t.Error("gleiches Bild muss gleiche Prüfsumme liefern")
	}
	if _, sum3, _ := syncLogoPrepare(logoTestPNG(t, 300, 300)); sum3 == sum {
		t.Error("anderes Bild muss andere Prüfsumme liefern")
	}
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"leer":  {nil, "Keine Datei"},
		"svg":   {[]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><script>alert(1)</script></svg>`), "SVG"},
		"text":  {[]byte("kein Bild"), "PNG"},
		"html":  {[]byte("<html><script>alert(1)</script></html>"), "PNG"},
		"klein": {logoTestPNG(t, 8, 8), "16 Pixel"},
		"groß":  {append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, syncLogoMaxUpload)...), "2 MB"},
	} {
		if _, _, err := syncLogoPrepare(tc.data); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Fehler %v, erwartet mit %q", name, err, tc.want)
		}
	}
}

// Baustein „origin-logo“: ohne Logo bleibt die Anzeige leer (nichts ändert sich), mit Logo steht ein Bild
// mit Alt-Text; Kommentare zeigen das Logo statt des Anfangsbuchstabens.
func TestOriginLogoTemplates(t *testing.T) {
	tmpl, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	run := func(name string, data any) string {
		t.Helper()
		var b bytes.Buffer
		if err := tmpl.ExecuteTemplate(&b, name, data); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return b.String()
	}
	if got := run("origin-logo", (*OriginLogo)(nil)); got != "" {
		t.Errorf("ohne Logo: %q", got)
	}
	lg := &OriginLogo{ID: "11111111-1111-4111-8111-111111111111", Sum: "abc123", Name: "SAP PM"}
	got := run("origin-logo", lg)
	for _, want := range []string{`<img class="org-logo"`, `src="/sync/logo/11111111-1111-4111-8111-111111111111?v=abc123"`, `alt="SAP PM"`} {
		if !strings.Contains(got, want) {
			t.Errorf("mit Logo fehlt %q in %s", want, got)
		}
	}
	plain := run("record-comment-row", commentRow{Text: "Hallo", When: "jetzt", Person: "Anna", Initial: "A"})
	if strings.Contains(plain, "<img") || !strings.Contains(plain, ">A</div>") {
		t.Errorf("Kommentar ohne Logo verändert: %s", plain)
	}
	with := run("record-comment-row", commentRow{Text: "Hallo", When: "jetzt", Person: "SAP PM", Initial: "S", Logo: lg})
	if !strings.Contains(with, `class="org-logo org-logo-av"`) || strings.Contains(with, ">S</div>") {
		t.Errorf("Kommentar mit Logo: %s", with)
	}
	if a := run("record-action-row", actionRow{Text: "x", When: "w", Person: "Anna"}); strings.Contains(a, "<img") {
		t.Errorf("Maßnahme ohne Logo: %s", a)
	}
	if a := run("record-action-row", actionRow{Text: "x", When: "w", Person: "Fremdsystem", Logo: lg}); !strings.Contains(a, "<img") {
		t.Errorf("Maßnahme mit Logo: %s", a)
	}
}

func TestSyncLogoGetNeedsLogin(t *testing.T) {
	h := &Handler{}
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", "11111111-1111-4111-8111-111111111111")
	req := httptest.NewRequest("GET", "/sync/logo/11111111-1111-4111-8111-111111111111", nil)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.SyncLogoGet(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("ohne Anmeldung: %d", w.Code)
	}
}

func logoUpload(t *testing.T, h *Handler, id string, data []byte) string {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("logo", "logo.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/sync/"+id+"/logo-web", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.SyncLogoWeb(w, req)
	return syncLocation(t, w)
}

func logoGet(h *Handler, id, query string, login bool, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/sync/logo/"+id+query, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if login {
		req = withTestUser(req)
	}
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.SyncLogoGet(w, req)
	return w
}

// Ganzer Weg gegen die Testdatenbank: Migration 450 (zweimal), Hochladen, Ausliefern, Anzeige an
// Ticket, Kommentar und Verlauf, Entfernen.
func TestSyncLogoEndToEnd(t *testing.T) {
	ctx := context.Background()
	pool := connTestPool(t)
	for i := 0; i < 2; i++ {
		if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
			t.Fatalf("Migration (Lauf %d): %v", i+1, err)
		}
	}
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)

	if w := logoGet(h, id, "", true, nil); w.Code != http.StatusNotFound {
		t.Fatalf("ohne Logo: %d", w.Code)
	}
	if loc := logoUpload(t, h, id, []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>1</script></svg>`)); !strings.Contains(loc, "SVG") {
		t.Errorf("SVG angenommen: %s", loc)
	}
	var n int
	_ = h.db.QueryRow(ctx, `SELECT count(*) FROM sync_profiles WHERE id = $1::uuid AND logo IS NOT NULL`, id).Scan(&n)
	if n != 0 {
		t.Fatal("abgelehntes Logo wurde gespeichert")
	}
	if loc := logoUpload(t, h, id, logoTestPNG(t, 640, 480)); !strings.Contains(loc, "Logo gespeichert") {
		t.Fatalf("Hochladen: %s", loc)
	}

	var sum string
	_ = h.db.QueryRow(ctx, `SELECT logo_sum FROM sync_profiles WHERE id = $1::uuid`, id).Scan(&sum)
	if sum == "" {
		t.Fatal("Prüfsumme fehlt")
	}
	w := logoGet(h, id, "?v="+sum, true, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("Ausliefern: %d %v", w.Code, w.Header())
	}
	body, _ := io.ReadAll(w.Body)
	if cfg, err := png.DecodeConfig(bytes.NewReader(body)); err != nil || cfg.Width != 256 {
		t.Errorf("ausgeliefertes Bild: %+v %v", cfg, err)
	}
	if c := logoGet(h, id, "?v=falsch", true, nil).Header().Get("Cache-Control"); strings.Contains(c, "immutable") {
		t.Errorf("falsche Version darf nicht ewig zwischengespeichert werden: %s", c)
	}
	if w := logoGet(h, id, "?v="+sum, true, map[string]string{"If-None-Match": `"` + sum + `"`}); w.Code != http.StatusNotModified {
		t.Errorf("ETag: %d", w.Code)
	}
	if w := logoGet(h, id, "", false, nil); w.Code != http.StatusNotFound {
		t.Errorf("ohne Anmeldung: %d", w.Code)
	}
	if w := logoGet(h, "22222222-2222-4222-8222-222222222222", "", true, nil); w.Code != http.StatusNotFound {
		t.Errorf("fremde Kennung: %d", w.Code)
	}
	if w := logoGet(h, "kein-uuid", "", true, nil); w.Code != http.StatusNotFound {
		t.Errorf("keine Kennung: %d", w.Code)
	}

	// Anzeige an einem importierten Ticket (Schild) und an einem übernommenen Kommentar.
	var ticket string
	if err := h.db.QueryRow(ctx, `INSERT INTO tickets (title, description, created_by, origin) VALUES ('zz-logo', '', $1::uuid, 'sync') RETURNING id::text`, pdhSystemUserID).Scan(&ticket); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = h.db.Exec(ctx, `DELETE FROM tickets WHERE id = $1::uuid`, ticket) })
	l, _, err := h.syncStore().ReserveLink(ctx, id, `["77"]`, extsync.RefTicket)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.syncStore().AttachLink(ctx, l.ID, ticket, "", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	texts, logos := h.originInfo(ctx, "ticket", []string{ticket}, func(string) bool { return true })
	if texts[ticket] != "zz-sync-seite" || logos[ticket] == nil || logos[ticket].Name != "zz-sync-seite" || logos[ticket].Sum != sum || logos[ticket].ID != id {
		t.Fatalf("Herkunft mit Recht: %q %+v", texts[ticket], logos[ticket])
	}
	texts, logos = h.originInfo(ctx, "ticket", []string{ticket}, nil)
	if texts[ticket] != "Fremdsystem" || logos[ticket] == nil || logos[ticket].Name != "Fremdsystem" {
		t.Fatalf("Herkunft ohne Recht: %q %+v", texts[ticket], logos[ticket])
	}
	if v := h.syncOrigin(httptest.NewRequest("GET", "/tickets/"+ticket, nil), extsync.RefTicket, ticket); v == nil || v.Logo == nil || v.Logo.ID != id {
		t.Errorf("Karte „Herkunft“ ohne Logo: %+v", v)
	}

	var comment string
	if err := h.db.QueryRow(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'aus SAP', 'sync') RETURNING id::text`, ticket, pdhSystemUserID).Scan(&comment); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO sync_comment_imports (profile_id, link_id, comment_key, comment_id) VALUES ($1::uuid, $2::uuid, 'k1', $3::uuid)`, id, l.ID, comment); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'von Hand')`, ticket, pdhSystemUserID); err != nil {
		t.Fatal(err)
	}
	req := withTestUser(httptest.NewRequest("GET", "/records/comments/ticket/"+ticket, nil))
	rows, ok := h.loadBlockRows(httptest.NewRecorder(), req, "kommentare", "ticket", ticket, "ticket_comments", "ticket_id", "text", "user_id")
	if !ok || len(rows) != 2 {
		t.Fatalf("Kommentare: %v %+v", ok, rows)
	}
	var withLogo, without int
	for _, r := range rows {
		if r.Logo != nil {
			withLogo++
			if r.Logo.ID != id || r.Logo.Name != "Fremdsystem" || r.Text != "aus SAP" {
				t.Errorf("Logo am falschen Eintrag: %+v %+v", r, r.Logo)
			}
		} else {
			without++
		}
	}
	if withLogo != 1 || without != 1 {
		t.Errorf("Logos: %d mit, %d ohne", withLogo, without)
	}

	// Entfernen: Bild weg, Anzeige wieder wie bisher.
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	dreq := httptest.NewRequest("POST", "/sync/"+id+"/logo-delete-web", nil)
	dreq = dreq.WithContext(context.WithValue(dreq.Context(), chi.RouteCtxKey, rc))
	dw := httptest.NewRecorder()
	h.SyncLogoDeleteWeb(dw, dreq)
	if loc := syncLocation(t, dw); !strings.Contains(loc, "Logo entfernt") {
		t.Errorf("Entfernen: %s", loc)
	}
	if w := logoGet(h, id, "", true, nil); w.Code != http.StatusNotFound {
		t.Errorf("nach dem Entfernen: %d", w.Code)
	}
	if _, logos = h.originInfo(ctx, "ticket", []string{ticket}, nil); logos[ticket] != nil {
		t.Errorf("Logo nach dem Entfernen: %+v", logos[ticket])
	}
}

// Hochladen und Entfernen brauchen sync.edit am Profil; ohne Recht bleibt das Logo unberührt.
func TestSyncLogoNeedsEditPermission(t *testing.T) {
	var asked []string
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { asked = append(asked, p); return false }}
	const id = "11111111-1111-4111-8111-111111111111"
	for name, fn := range map[string]http.HandlerFunc{"logo-web": h.SyncLogoWeb, "logo-delete-web": h.SyncLogoDeleteWeb} {
		w := syncDo(fn, "POST", "/sync/"+id+"/"+name, id, nil, false)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, w.Code)
		}
	}
	for _, p := range asked {
		if p != permSyncEdit {
			t.Errorf("geprüftes Recht %q, erwartet %q", p, permSyncEdit)
		}
	}
	if len(asked) != 2 {
		t.Errorf("Rechteprüfungen: %v", asked)
	}
}
