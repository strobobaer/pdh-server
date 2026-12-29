//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"

	"pdh/internal/core/ttf"
	"pdh/internal/modules/designpack"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// diPost: Formular mit Dateien als Person.
func (e *protoEnv) diPost(fn http.HandlerFunc, uid, path string, files map[string][]byte, vals ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	for k, v := range files {
		f, err := m.CreateFormFile(k, k+".bin")
		e.must(err)
		_, _ = f.Write(v)
	}
	for _, v := range vals {
		e.must(m.WriteField(v, "1"))
	}
	e.must(m.Close())
	base := e.req(uid, "POST", path, nil)
	r := httptest.NewRequest("POST", path, &b).WithContext(base.Context())
	r.Header.Set("Content-Type", m.FormDataContentType())
	w := httptest.NewRecorder()
	fn(w, r)
	return w
}

// Rundlauf: Folie mit Bild herunterladen, einlesen, Baustein einsetzen; dazu Rechte und „alles oder nichts“.
func TestDesignImportPackIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	h := e.h
	admin := e.person("diAdmin", "", "design.view", "design.edit", "design.admin", "forms.slides")
	editor := e.person("diEdit", "", "design.view", "design.edit", "forms.slides")
	deptA := e.dept("DIA")
	dept := e.person("diDept", deptA)
	for _, p := range []string{"design.view", "design.edit", "design.admin", "forms.slides"} {
		e.grant(dept, p, deptA, true)
	}
	noSlides := e.person("diNoSlides", "", "design.view", "design.edit")
	e.warm()

	title := "DI Folie " + e.sfx
	s := terminalSlide{Kind: slideKindDokument, Title: title, DurationSeconds: 10, Active: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() {
		bg := context.Background()
		rows, err := e.pool.Query(bg, `SELECT id::text FROM terminal_slides WHERE title = $1`, title)
		e.must(err)
		var ids []string
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			_ = h.deleteTerminalSlide(bg, id)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM design_library WHERE name LIKE '%' || $1 || '%'`, e.sfx)
	})
	var img bytes.Buffer
	e.must(png.Encode(&img, image.NewGray(image.Rect(0, 0, 5, 5))))
	asset, err := h.docStore().SaveAsset(e.ctx, e.pool, s.DocumentID, "bild.png", img.Bytes(), admin)
	e.must(err)
	def := document.SlideTemplateDefinition("title", title)
	def.Pages[0].Body = append(def.Pages[0].Body,
		protocol.Element{Type: protocol.ElImage, ID: "bild", X: 10, Y: 60, W: 50, H: 50, Asset: asset.ID, Fit: "contain"},
		protocol.Element{Type: protocol.ElText, ID: "st", Name: "Stil " + e.sfx, X: 10, Y: 120, W: 50, H: 20, Text: "x", Style: protocol.Style{Font: "roboto", Size: 9, Bold: true}})
	e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "DI"))

	// herunterladen
	w := httptest.NewRecorder()
	h.DesignSlideExport(w, withURLID(e.req(admin, "GET", "/design/d/"+s.DocumentID+"/export", nil), s.DocumentID))
	pack := w.Body.Bytes()
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), ".pdhdesign.json") {
		t.Fatalf("Export: %d %v", w.Code, w.Header())
	}
	if _, err := designpack.Read(pack); err != nil {
		t.Fatalf("eigenes Paket nicht lesbar: %v", err)
	}
	slides := func() int { return e.count(`SELECT count(*) FROM terminal_slides WHERE title = $1`, title) }
	lib := func() int {
		return e.count(`SELECT count(*) FROM design_library WHERE name LIKE '%' || $1 || '%'`, e.sfx)
	}
	file := map[string][]byte{"file": pack}

	// Rechte: nur in einer Abteilung, ohne Folienrecht, Bibliothek ohne Design-Administrator
	for name, c := range map[string]struct {
		uid  string
		vals []string
	}{"Abteilung": {dept, []string{"slide"}}, "ohne Folienrecht": {noSlides, []string{"slide"}}, "Bibliothek": {editor, []string{"slide", "block"}}} {
		if w := e.diPost(h.DesignImportPack, c.uid, "/design/import/pack", file, c.vals...); w.Code != http.StatusForbidden || slides() != 1 || lib() != 0 {
			t.Errorf("%s: %d, %d Folien, %d Einträge", name, w.Code, slides(), lib())
		}
	}
	// verändert, nichts gewählt, kein Paket
	for name, c := range map[string]struct {
		in   []byte
		vals []string
	}{"verändert": {bytes.Replace(pack, []byte(title), []byte("X"+title), 1), []string{"slide"}}, "nichts gewählt": {pack, nil}, "HTML": {[]byte("<html>"), []string{"slide"}}} {
		if w := e.diPost(h.DesignImportPack, admin, "/design/import/pack", map[string][]byte{"file": c.in}, c.vals...); w.Code != http.StatusUnprocessableEntity || slides() != 1 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}

	// übernehmen
	w = e.diPost(h.DesignImportPack, admin, "/design/import/pack", file, "slide", "block", "styles")
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.Contains(loc, "note=import") || slides() != 2 || lib() < 2 {
		t.Fatalf("Import: %d %q, %d Folien, %d Einträge", w.Code, loc, slides(), lib())
	}
	newDoc := strings.Split(strings.TrimPrefix(loc, "/design/d/"), "/")[0]
	if e.count(`SELECT count(*) FROM terminal_slides WHERE document_id = $1::uuid AND active`, newDoc) != 0 {
		t.Error("übernommene Folie ist eingeschaltet")
	}
	nd, _, err := h.docStore().ReadDefinition(e.ctx, e.pool, newDoc)
	e.must(err)
	if ids := nd.AssetIDs(); len(ids) != 1 || ids[0] == asset.ID || e.count(`SELECT count(*) FROM doc_assets WHERE id = $1::uuid AND document_id = $2::uuid`, ids[0], newDoc) != 1 {
		t.Errorf("Bild nicht an die neue Folie kopiert: %v", ids)
	}
	// noch einmal: nichts wird überschrieben
	before := lib()
	if w = e.diPost(h.DesignImportPack, admin, "/design/import/pack", file, "block"); w.Code != http.StatusSeeOther || lib() != before+1 {
		t.Errorf("zweiter Import: %d, %d Einträge", w.Code, lib())
	}

	// Baustein in eine Folie holen: die Bilder liegen danach an dieser Folie
	block := e.id(`SELECT id::text FROM design_library WHERE kind = 'block' AND name = $1`, title)
	w = httptest.NewRecorder()
	h.DesignSlideBlock(w, withURLID(e.req(editor, "POST", "/design/d/"+newDoc+"/block", url.Values{"id": {block}}), newDoc))
	var out struct{ Elements []protocol.Element }
	e.must(json.Unmarshal(w.Body.Bytes(), &out))
	found := false
	for _, el := range out.Elements {
		if el.Asset != "" {
			found = e.count(`SELECT count(*) FROM doc_assets WHERE id = $1::uuid AND document_id = $2::uuid`, el.Asset, newDoc) == 1
		}
	}
	if w.Code != 200 || !found {
		t.Errorf("Baustein: %d %s", w.Code, w.Body.String())
	}
	// Seite: mit Rechten überall ja, nur mit Abteilungsrecht nein
	w = httptest.NewRecorder()
	h.DesignImportPage(w, e.req(editor, "GET", "/design/import", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), `/design/import/font"`) {
		t.Errorf("Seite: %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.DesignImportPage(w, e.req(dept, "GET", "/design/import", nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("Seite nur mit Abteilungsrecht: %d", w.Code)
	}
}

// Schrift: gesperrt bis zur Bestätigung der Lizenz, dann wählbar, druckbar und nur für Folien ausgeliefert, die sie nutzen.
func TestDesignImportFontIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	h := e.h
	admin := e.person("diFont", "", "design.view", "design.edit", "design.admin", "forms.slides")
	editor := e.person("diFontEd", "", "design.view", "design.edit", "forms.slides")
	noView := e.person("diFontNo", "")
	e.warm()
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM design_fonts WHERE name LIKE 'Go%'`)
		designFontCache.Clear()
	}
	clean()
	t.Cleanup(clean)

	files := map[string][]byte{"regular": goregular.TTF, "bold": gobold.TTF}
	if w := e.diPost(h.DesignImportFont, editor, "/design/import/font", files); w.Code != http.StatusForbidden {
		t.Fatalf("ohne Design-Administrator: %d", w.Code)
	}
	if w := e.diPost(h.DesignImportFont, admin, "/design/import/font", map[string][]byte{"regular": []byte("wOF2....")}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("WOFF2: %d", w.Code)
	}
	if w := e.diPost(h.DesignImportFont, admin, "/design/import/font", files); w.Code != http.StatusSeeOther {
		t.Fatalf("Import: %d", w.Code)
	}
	if w := e.diPost(h.DesignImportFont, admin, "/design/import/font", files); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("doppelt: %d", w.Code)
	}
	var id, key string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text, key FROM design_fonts WHERE name LIKE 'Go%'`).Scan(&id, &key))
	has := func() bool {
		for _, f := range h.designFonts(e.ctx, "de", nil) {
			if f["key"] == key {
				return true
			}
		}
		return false
	}
	r := e.req(admin, "GET", "/", nil)
	if _, _, ok := designFontSource(e.pool)(key); ok || has() || h.designFontProblem(r, nil, []string{key}) == "" {
		t.Fatal("nicht bestätigte Schrift ist nutzbar")
	}
	change := func(fn http.HandlerFunc, uid string, form url.Values) int {
		w := httptest.NewRecorder()
		fn(w, withURLID(e.req(uid, "POST", "/design/import/fonts/"+id, form), id))
		return w.Code
	}
	if c := change(h.DesignImportFontActive, editor, url.Values{"on": {"1"}}); c != http.StatusForbidden {
		t.Errorf("Freischalten ohne Recht: %d", c)
	}
	if c := change(h.DesignImportFontActive, admin, url.Values{"on": {"1"}}); c != http.StatusSeeOther || !has() || h.designFontProblem(r, nil, []string{key}) != "" {
		t.Fatalf("Freischalten: %d", c)
	}
	if reg, bold, ok := designFontSource(e.pool)(key); !ok || len(reg) == 0 || bytes.Equal(reg, bold) {
		t.Error("Schrift fehlt im Ausdruck")
	}
	// Auslieferung im Designer: nur mit „Design: ansehen“
	get := func(uid string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.DesignAssetFile(w, withURLID(e.req(uid, "GET", "/design/assets/"+key+"-b", nil), key+"-b"))
		return w
	}
	if w := get(admin); w.Code != 200 || w.Header().Get("Content-Type") != "font/ttf" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("Datei: %d %v", w.Code, w.Header())
	}
	if w := get(noView); w.Code != http.StatusNotFound {
		t.Errorf("Datei ohne Recht: %d", w.Code)
	}

	// Am Infobildschirm nur zu einer Folie, die sie nutzt
	s := terminalSlide{Kind: slideKindDokument, Title: "DI Schrift " + e.sfx, DurationSeconds: 10, Active: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { _ = h.deleteTerminalSlide(context.Background(), s.ID) }) // zweites Löschen findet nichts mehr
	def := document.SlideTemplateDefinition("title", "x")
	e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "DI"))
	if a, err := h.slideViewerAsset(e.ctx, s.ID, key, false); err == nil || a != nil {
		t.Error("Schrift ohne Bezug zur Folie ausgeliefert")
	}
	def.Pages[0].Body[0].Style.Font = key
	e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "DI"))
	if a, err := h.slideViewerAsset(e.ctx, s.ID, key, false); err != nil || a == nil || a.Mime != "font/ttf" {
		t.Errorf("Schrift der Folie fehlt: %v", err)
	}

	// benutzt: ausschalten ja, löschen nein
	if c := change(h.DesignImportFontDelete, admin, url.Values{}); c != http.StatusUnprocessableEntity {
		t.Errorf("benutzte Schrift gelöscht: %d", c)
	}
	if c := change(h.DesignImportFontActive, admin, url.Values{}); c != http.StatusSeeOther || has() || h.designFontProblem(r, []string{key}, []string{key}) != "" || h.designFontProblem(r, nil, []string{key}) == "" {
		t.Errorf("Ausschalten: %d", c)
	}
	e.must(h.deleteTerminalSlide(e.ctx, s.ID))
	if c := change(h.DesignImportFontDelete, admin, url.Values{}); c != http.StatusSeeOther || e.count(`SELECT count(*) FROM design_fonts WHERE id = $1::uuid`, id) != 0 {
		t.Errorf("Löschen: %d", c)
	}
}

// Datenbezüge: Was die Person nicht sieht, nimmt sie weder beim Herunterladen mit noch über ein Paket oder das Speichern auf.
func TestDesignSlideDataSightIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	h := e.h
	admin := e.person("diSight", "", "design.view", "design.edit", "forms.slides", "infrastructure.view", "projects.view")
	blind := e.person("diBlind", "", "design.view", "design.edit", "forms.slides")
	e.warm()
	_, infra := e.task(admin)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "DI Projekt "+e.sfx, admin)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), "DELETE FROM projects WHERE id = $1::uuid", project) })

	live := func(id string, l protocol.Live) protocol.Element {
		return protocol.Element{Type: protocol.ElLive, ID: id, X: 10, Y: 60, W: 100, H: 60, Live: &l}
	}
	list := protocol.Live{Kind: "vorgaenge", ShowFaults: true, InfraIDs: []string{infra}}
	stats := protocol.Live{Kind: "stats_faults", StatsDays: 7, InfraIDs: []string{infra}}
	open := protocol.Live{Kind: "stats_tickets", StatsDays: 7}
	def := document.SlideTemplateDefinition("title", "DI Sicht "+e.sfx)
	hidden := live("weg", list)
	hidden.Hidden = true
	def.Pages[0].Body = append(def.Pages[0].Body, live("liste", list), live("stat", stats), live("offen", open), hidden)

	ra, rb := e.req(admin, "GET", "/", nil), e.req(blind, "GET", "/", nil)
	check := func(r *http.Request, prev, def document.Definition) string {
		t.Helper()
		msg, err := h.designSlideCheckData(r, prev, def)
		e.must(err)
		return msg
	}
	if msg := check(ra, document.Definition{}, def); msg != "" {
		t.Errorf("mit Recht: %s", msg)
	}
	for name, l := range map[string]protocol.Live{"Liste": list, "Statistik": stats,
		"fremde Anlage": {Kind: "stats_faults", StatsDays: 7, InfraIDs: []string{testSlideDocID}},
		"Projekt":       {Kind: "stats_faults", StatsDays: 7, ProjectID: project}} {
		d := document.SlideTemplateDefinition("title", "x")
		d.Pages[0].Body = append(d.Pages[0].Body, live("a", l))
		if check(rb, document.Definition{}, d) == "" {
			t.Errorf("%s ohne Recht angenommen", name)
		}
		if name == "fremde Anlage" && check(ra, document.Definition{}, d) == "" {
			t.Error("Anlage, die es nicht gibt, angenommen")
		}
		// schon vorhandene Bezüge blockieren niemanden, der etwas anderes ändert
		c := document.SlideTemplateDefinition("title", "x")
		l.Title = "neu"
		c.Pages[0].Body = append(c.Pages[0].Body, live("a", l))
		if msg := check(rb, d, c); msg != "" {
			t.Errorf("%s unverändert: %s", name, msg)
		}
		// … aber nur an demselben Objekt: kopieren oder in ein anderes Objekt übernehmen geht nicht
		for what, body := range map[string][]protocol.Element{
			"Kopie": {live("a", l), live("b", l)}, "Übernahme": {live("a", open), live("b", l)}} {
			c.Pages[0].Body = append(document.SlideTemplateDefinition("title", "x").Pages[0].Body, body...)
			if msg := check(rb, d, c); !strings.Contains(msg, "nicht kopieren") {
				t.Errorf("%s, %s: %q", name, what, msg)
			}
		}
		// auch nicht in ein vorhandenes anderes Objekt
		two := document.SlideTemplateDefinition("title", "x")
		two.Pages[0].Body = append(two.Pages[0].Body, live("a", l), live("b", open))
		c.Pages[0].Body = append(document.SlideTemplateDefinition("title", "x").Pages[0].Body, live("a", l), live("b", l))
		if check(rb, two, c) == "" {
			t.Errorf("%s: Bezug in ein vorhandenes Objekt übernommen", name)
		}
	}

	s := terminalSlide{Kind: slideKindDokument, Title: "DI Sicht " + e.sfx, DurationSeconds: 10}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { _ = h.deleteTerminalSlide(context.Background(), s.ID) })
	e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "DI"))
	for uid, want := range map[string]string{admin: "liste,stat,offen", blind: "offen"} {
		w := httptest.NewRecorder()
		h.DesignSlideExport(w, withURLID(e.req(uid, "GET", "/design/d/"+s.DocumentID+"/export", nil), s.DocumentID))
		p, err := designpack.Read(w.Body.Bytes())
		if err != nil {
			t.Fatalf("%d %v", w.Code, err)
		}
		var got []string
		for _, o := range p.Definition().AllDataObjects() {
			got = append(got, o.OID)
		}
		if strings.Join(got, ",") != want {
			t.Errorf("Export: %v statt %s", got, want)
		}
		// vorher nennt das PDH die Zahl der Objekte, die fehlen
		w = httptest.NewRecorder()
		h.DesignSlideExport(w, withURLID(e.req(uid, "GET", "/design/d/"+s.DocumentID+"/export?check=1", nil), s.DocumentID))
		if n := fmt.Sprintf(`"dropped":%d`, 4-len(got)); w.Code != http.StatusOK || !strings.Contains(strings.ReplaceAll(w.Body.String(), " ", ""), n) {
			t.Errorf("Zahl der fehlenden Objekte: %d %s, erwartet %s", w.Code, w.Body.String(), n)
		}
	}

	// Datenbank antwortet nicht: ein Fehler, kein „darfst du nicht sehen“ und kein Paket ohne die Objekte
	dead, cancel := context.WithCancel(ra.Context())
	cancel()
	for _, o := range def.AllDataObjects() {
		msg, err := h.slideDataProblem(ra.WithContext(dead), o, nil)
		if len(o.Live.InfraIDs) > 0 && (err == nil || msg != "") {
			t.Errorf("%s ohne Datenbank: %q %v", o.OID, msg, err)
		}
	}
	if _, err := h.designSlideCheckData(ra.WithContext(dead), document.Definition{}, def); err == nil {
		t.Error("Speichern ohne Prüfung")
	}
	if err := h.slideSightErr(ra.WithContext(dead), "infrastructure", infra); err == nil {
		t.Error("Rechte nicht lesbar: kein Fehler")
	}
}

// Löschen und Speichern zugleich: Entweder zählt die neue Verwendung mit, oder das Speichern merkt, dass die Schrift weg ist.
func TestDesignFontLocksIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	h := e.h
	admin := e.person("diLock", "", "design.view", "design.edit", "design.admin", "forms.slides")
	e.warm()
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), "DELETE FROM design_fonts WHERE name LIKE 'ZZ%'")
		designFontCache.Clear()
	}
	clean()
	t.Cleanup(clean)
	font := func(key string) string {
		return e.id(`INSERT INTO design_fonts (key, name, regular, active, accepted_at, reserved, missing)
			VALUES ($1, 'ZZ', $2, true, now(), true, '{Türkisch}') RETURNING id::text`, key, goregular.TTF)
	}
	const key = "f0000000000a1"
	id := font(key)
	if rows, err := h.designFontRows(e.ctx, "de"); err != nil || !slicesContainsFont(rows, "Eigene Schrift auf Basis von ZZ", "Türkisch") {
		t.Errorf("Liste: %v %+v", err, rows)
	}
	del := func() int {
		w := httptest.NewRecorder()
		h.DesignImportFontDelete(w, withURLID(e.req(admin, "POST", "/design/import/fonts/"+id+"/delete", url.Values{}), id))
		return w.Code
	}
	s := terminalSlide{Kind: slideKindDokument, Title: "DI Sperre " + e.sfx, DurationSeconds: 10}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { _ = h.deleteTerminalSlide(context.Background(), s.ID) })
	def := document.SlideTemplateDefinition("title", "x")
	def.Pages[0].Body[0].Style.Font = key

	// Speichern läuft noch, während gelöscht wird
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = h.docStore().PublishSlide(e.ctx, tx, s.DocumentID, "", def, "DI")
	e.must(err)
	done := make(chan int, 1)
	go func() { done <- del() }()
	select {
	case c := <-done:
		t.Errorf("Löschen wartet nicht: %d", c)
	case <-time.After(700 * time.Millisecond):
	}
	e.must(tx.Commit(e.ctx))
	if c := <-done; c != http.StatusUnprocessableEntity || e.count("SELECT count(*) FROM design_fonts WHERE key = $1", key) != 1 {
		t.Errorf("benutzte Schrift gelöscht: %d", c)
	}

	// Schrift ist weg: Speichern meldet es, der Zwischenspeicher gibt sie nicht mehr her
	if _, ok := loadDesignFont(e.ctx, e.pool, key); !ok {
		t.Fatal("Schrift nicht lesbar")
	}
	_, err = e.pool.Exec(e.ctx, "UPDATE design_fonts SET accepted_at = NULL WHERE key = $1", key)
	e.must(err)
	if _, ok := loadDesignFont(e.ctx, e.pool, key); ok {
		t.Error("ohne Lizenzbestätigung aus dem Zwischenspeicher geliefert")
	}
	def.Pages[0].Body[0].Style.Font = "f0000000000a2"
	if err := h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "DI"); !errors.Is(err, document.ErrFontGone) {
		t.Errorf("gelöschte Schrift gespeichert: %v", err)
	}

	// Höchstzahl gilt auch bei gleichzeitigem Einlesen
	for n := e.count("SELECT count(*) FROM design_fonts"); n < designFontsMax-1; n++ {
		font(fmt.Sprintf("f%012x", 0xb000+n))
	}
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			f := &ttf.Font{Family: "ZZ", Data: append(append([]byte(nil), goregular.TTF...), byte(i))}
			errs <- h.designFontStore(context.Background(), f, nil, "ZZ", false, admin)
		}()
	}
	for i := 0; i < 4; i++ {
		<-errs
	}
	if n := e.count("SELECT count(*) FROM design_fonts"); n != designFontsMax {
		t.Errorf("%d Schriften statt %d", n, designFontsMax)
	}
}

func slicesContainsFont(rows []designFontRow, name, missing string) bool {
	for _, f := range rows {
		if f.Name == name && strings.Join(f.Missing, ",") == missing {
			return true
		}
	}
	return false
}

// Duplizieren: Zeigt die Folie etwas, das die Person nicht sehen darf, entsteht keine Kopie. Die Meldung nennt keinen Namen.
func TestDesignSlideDuplicateSightIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	h := e.h
	admin := e.person("ddSight", "", "design.view", "design.edit", "forms.slides", "infrastructure.view", "projects.view")
	blind := e.person("ddBlind", "", "design.view", "design.edit", "forms.slides")
	e.warm()
	_, infra := e.task(admin)
	title := "DD Sicht " + e.sfx
	name := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, infra)
	t.Cleanup(func() {
		rows, _ := e.pool.Query(context.Background(), `SELECT id::text FROM terminal_slides WHERE title LIKE $1`, title+"%")
		ids, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, id := range ids {
			_ = h.deleteTerminalSlide(context.Background(), id)
		}
	})
	count := func() string {
		return e.id(`SELECT count(*)::text FROM terminal_slides WHERE title LIKE $1`, title+"%")
	}
	slide := func(hidden bool, l protocol.Live) string {
		s := terminalSlide{Kind: slideKindDokument, Title: title, DurationSeconds: 10}
		e.must(h.saveTerminalSlide(e.ctx, &s))
		def := document.SlideTemplateDefinition("title", title)
		def.Pages[0].Body = append(def.Pages[0].Body, protocol.Element{Type: protocol.ElLive, ID: "a", X: 10, Y: 60, W: 100, H: 60, Hidden: hidden, Live: &l})
		e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "DD"))
		return s.DocumentID
	}
	dup := func(r *http.Request, id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.DesignSlideDuplicate(w, withURLID(r, id))
		return w
	}
	post := func(uid, id string) *http.Request { return e.req(uid, "POST", "/design/d/"+id+"/duplicate", nil) }
	secret := protocol.Live{Kind: "stats_faults", StatsDays: 7, InfraIDs: []string{infra}}
	open := slide(false, protocol.Live{Kind: "stats_tickets", StatsDays: 7})

	for _, hidden := range []bool{false, true} { // verdeckt zählt mit: eingeblendet wäre es sonst nie geprüft
		id := slide(hidden, secret)
		n := count()
		w := dup(post(blind, id), id)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "nicht duplizieren") || strings.Contains(w.Body.String(), name) {
			t.Errorf("verdeckt=%v ohne Recht: %d %s", hidden, w.Code, w.Body.String())
		}
		if count() != n {
			t.Errorf("verdeckt=%v: Kopie trotzdem angelegt", hidden)
		}
		if w = dup(post(admin, id), id); w.Code != http.StatusSeeOther {
			t.Errorf("verdeckt=%v mit Recht: %d %s", hidden, w.Code, w.Body.String())
		}
	}
	if w := dup(post(blind, open), open); w.Code != http.StatusSeeOther {
		t.Errorf("ohne Bezüge: %d %s", w.Code, w.Body.String())
	}
	gone := slide(false, protocol.Live{Kind: "stats_faults", StatsDays: 7, InfraIDs: []string{testSlideDocID}})
	if w := dup(post(admin, gone), gone); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("Anlage gibt es nicht: %d", w.Code)
	}
}
