//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Poster ./internal/web/
package web

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/pkg/testdb"
)

// Aushang von der mitgelieferten Vorlage bis zur PDF: kopieren, Bild einsetzen, drucken in A5, A4 und A3 mit eigenem Freitext.
// Mit PDH_POSTER_OUT=<Ordner> (und PDH_POSTER_IMG=<Datei>) bleiben die PDFs als Probeausdruck liegen.
func TestPosterIntegration(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("aushang", "admin", false)
	e.warm()
	top := e.id(`INSERT INTO infrastructure (name, type) VALUES ('Halle '||$1::text, 'building') RETURNING id::text`, e.sfx)
	line := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Linie 2 '||$1::text, 'line', $2::uuid) RETURNING id::text`, e.sfx, top)
	plant := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Kappsäge Rückschnitt '||$1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, line)
	dev := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Hydraulikpumpe P1 '||$1::text, 'device', $2::uuid) RETURNING id::text`, e.sfx, plant)
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	store := h.docStore()
	wipe := func() {
		e.must(testdb.Replica(e.ctx, e.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM doc_assets WHERE document_id IN (SELECT id FROM documents WHERE kind LIKE 'label.%')`,
				`DELETE FROM document_revisions WHERE document_id IN (SELECT id FROM documents WHERE kind LIKE 'label.%')`,
				`DELETE FROM documents WHERE kind LIKE 'label.%'`,
				`DELETE FROM app_settings WHERE key LIKE 'forms.shipped.label.%'`,
			} {
				if _, err := tx.Exec(e.ctx, q); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	wipe()
	t.Cleanup(func() {
		wipe()
		for _, id := range []string{dev, plant, line, top} {
			_, _ = e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, id)
		}
	})

	// Der Aushang entsteht auch dann, wenn es schon Anlagen-Etiketten im Hochformat gibt, und umgekehrt.
	list := labelShippedList()
	poster := list[len(list)-1]
	if poster.Variant != "aushang" {
		t.Fatalf("letzte Vorlage: %s", poster.Name)
	}
	n := func() int { return e.labelCount(`SELECT count(*) FROM documents WHERE kind = 'label.asset'`) }
	e.must(document.EnsureShipped(e.ctx, store, []document.Shipped{poster}, time.Now()))
	if n() != 1 {
		t.Fatalf("%d Vorlagen statt 1", n())
	}
	e.must(document.EnsureShipped(e.ctx, store, list, time.Now()))
	if n() != 3 {
		t.Fatalf("%d Vorlagen statt 3", n())
	}
	shippedID := func() string {
		return e.id(`SELECT id::text FROM documents WHERE kind = 'label.asset' AND name LIKE 'Aushang A4%'`)
	}
	e.must(h.deleteLabelTemplate(e.ctx, shippedID()))
	missing, err := document.MissingShipped(e.ctx, store, list)
	e.must(err)
	if len(missing) != 1 || missing[0].Variant != "aushang" {
		t.Fatalf("fehlend: %+v", missing)
	}
	_, err = document.RestoreShipped(e.ctx, store, missing, time.Now())
	e.must(err)
	src := shippedID()

	// Kopie mit eigenem Bild; die Kopie der Kopie bekommt ihr eigenes Bild
	own, err := h.copyLabelDoc(e.ctx, "asset", src, "Mein Aushang "+e.sfx, nil, admin)
	e.must(err)
	data := posterTestImage(t)
	if f := os.Getenv("PDH_POSTER_IMG"); f != "" {
		data, err = os.ReadFile(f)
		e.must(err)
	}
	ownDoc, err := store.Get(e.ctx, e.pool, own)
	e.must(err)
	asset, err := h.saveDesignImage(e.ctx, ownDoc, "bild", data, admin)
	e.must(err)
	if stored, err := store.GetAsset(e.ctx, e.pool, asset.ID); err != nil || stored.Mime != "image/jpeg" {
		t.Errorf("nicht druckfertig abgelegt: %v", err)
	}
	if _, err := h.saveDesignImage(e.ctx, ownDoc, "bewegt", []byte("RIFF\x1a\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x07\x00\x00\x07\x00\x00ANIM"), admin); !errors.Is(err, errImagePrint) {
		t.Errorf("bewegtes WebP: %v", err)
	}
	e.must(err)
	tpl, err := h.getLabelTemplate(e.ctx, own)
	e.must(err)
	withImage := func(id string) []labelElement {
		els := append([]labelElement(nil), tpl.Elements...)
		for i := range els {
			if els[i].Key == labelKeyImage {
				els[i].Asset = id
			}
		}
		return els
	}
	save := func(id string, els []labelElement) error {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer func() { _ = tx.Rollback(e.ctx) }()
		if _, err := h.saveLabelDocTx(e.ctx, tx, id, "Mein Aushang "+e.sfx, tpl.Size(), els, admin, ""); err != nil {
			return err
		}
		return tx.Commit(e.ctx)
	}
	e.must(save(own, withImage(asset.ID)))
	if err := save(own, withImage(src)); err == nil {
		t.Error("fremdes Bild angenommen")
	}
	copyID, err := h.copyLabelDoc(e.ctx, "asset", own, "Zweiter Aushang "+e.sfx, nil, admin)
	e.must(err)
	second, err := h.getLabelTemplate(e.ctx, copyID)
	e.must(err)
	for _, el := range second.Elements {
		if el.Key == labelKeyImage && (el.Asset == "" || el.Asset == asset.ID) {
			t.Errorf("Kopie ohne eigenes Bild: %q", el.Asset)
		}
	}

	// Ein Bild einer anderen Vorlage fällt heraus, das eigene bleibt
	for id, keep := range map[string]bool{own: true, copyID: false} {
		l := labelLayout{Elements: []labelElement{{Key: labelKeyImage, Asset: asset.ID, Visible: true}}}
		job := labelJob{Layouts: labelLayouts{"asset": &l}, Used: map[string]*labelTemplate{"asset": {ID: id}}}
		h.dropForeignImages(e.ctx, &job)
		if (l.Elements[0].Asset != "") != keep {
			t.Errorf("Bild bleibt=%v statt %v", !keep, keep)
		}
	}
	// Zwei Flächen mit demselben Bild teilen es sich
	twice := labelLayout{Elements: []labelElement{{Key: labelKeyImage, Asset: asset.ID, Visible: true}, {Key: labelKeyImage, Asset: asset.ID, Visible: true}}}
	e.must(h.loadLabelImages(e.ctx, labelLayouts{"asset": &twice}))
	if twice.Elements[0].img == nil || twice.Elements[0].img != twice.Elements[1].img {
		t.Error("Bild zweimal aufbereitet")
	}

	do := func(handle http.HandlerFunc, method, path string, form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path+"?"+form.Encode(), nil)
		if method == "POST" {
			req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		handle(w, withUser(req, &users.User{ID: admin, Role: users.Role("admin")}))
		return w
	}
	out := os.Getenv("PDH_POSTER_OUT")
	note := "Störung? Code scannen,\nmelden & weiterarbeiten"
	for _, x := range []struct{ name, tpl string }{{"ohne-bild", src}, {"mit-bild", own}} {
		for _, size := range []string{"a5", "a4", "a3"} {
			q := url.Values{"infra": {dev}, labelTplParam("asset"): {x.tpl}, "size": {size}, "printer": {""}, "text_asset": {note}}
			page := do(h.AssetLabelsPage, "GET", "/a/labels", q).Body.String()
			for _, want := range []string{"Kappsäge", "Linie 2", "Hydraulikpumpe", "melden &amp; weiterarbeiten</textarea>"} {
				if !strings.Contains(page, want) {
					t.Errorf("%s %s: %q fehlt in der Vorschau", x.name, size, want)
				}
			}
			if strings.Contains(page, labelImageURL+asset.ID) != (x.tpl == own) {
				t.Errorf("%s %s: Bild in der Vorschau falsch", x.name, size)
			}
			m := standRe.FindStringSubmatch(page)
			if m == nil {
				t.Fatalf("%s %s: kein Stand", x.name, size)
			}
			form := url.Values{"job": {newPrintJob()}, "stand": {m[1]}, "printer": {printTargetFile}}
			for _, k := range []string{"infra", labelTplParam("asset"), "size", "text_asset"} {
				form[k] = q[k]
			}
			pdf := do(h.AssetLabelsPrintWeb, "POST", "/a/labels/print", form)
			if pdf.Code != http.StatusOK || !bytes.HasPrefix(pdf.Body.Bytes(), []byte("%PDF")) {
				t.Fatalf("%s %s: %d %.300s", x.name, size, pdf.Code, pdf.Body)
			}
			if out != "" {
				e.must(os.WriteFile(filepath.Join(out, "aushang-"+size+"-"+x.name+".pdf"), pdf.Body.Bytes(), 0o600))
			}
			// anderer Freitext als in der Vorschau: abgelehnt
			form.Set("job", newPrintJob())
			form.Set("text_asset", "etwas anderes")
			if c := do(h.AssetLabelsPrintWeb, "POST", "/a/labels/print", form).Code; c == http.StatusOK {
				t.Errorf("%s %s: geänderter Freitext gedruckt ohne neue Vorschau", x.name, size)
			}
		}
	}
	long := url.Values{"infra": {dev}, labelTplParam("asset"): {own}, "text_asset": {strings.Repeat("x", labelPrintTextMax+1)}}
	if page := do(h.AssetLabelsPage, "GET", "/a/labels", long).Body.String(); !strings.Contains(page, "höchstens 200 Zeichen") {
		t.Error("zu langer Freitext ohne Meldung")
	}

	// Das Bild gibt es nur für Etikettenvorlagen von Anlage und IT
	img := func(id string) int {
		r := chi.NewRouter()
		r.Get(labelImageURL+"{id}", h.AssetLabelImageWeb)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, withUser(httptest.NewRequest("GET", labelImageURL+id, nil), &users.User{ID: admin, Role: users.Role("admin")}))
		return w.Code
	}
	if c := img(asset.ID); c != http.StatusOK {
		t.Errorf("Bild: %d", c)
	}
	if c := img(src); c != http.StatusNotFound {
		t.Errorf("unbekanntes Bild: %d", c)
	}
	part, err := h.createLabelDoc(e.ctx, "part", "Lager "+e.sfx, labelSizeByKey("a4"), nil, admin)
	e.must(err)
	foreign, err := store.SaveAsset(e.ctx, e.pool, part, "bild", posterTestImage(t), admin)
	e.must(err)
	if c := img(foreign.ID); c != http.StatusNotFound {
		t.Errorf("Bild eines anderen Dokuments: %d", c)
	}
}

// posterTestImage: ein schlichtes Bild im Seitenverhältnis einer A-Seite.
func posterTestImage(t *testing.T) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, 88, 124))
	for y := range 124 {
		for x := range 88 {
			m.Set(x, y, color.RGBA{220, 230, 240, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
