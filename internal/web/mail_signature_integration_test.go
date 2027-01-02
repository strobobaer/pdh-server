//go:build integration

// E-Mail-Signatur im Designer: gestalten, freigeben, Wirkung auf die Mails; Microsoft-365-Signaturen bleiben unberührt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "MailSignature" ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

func TestMailSignatureDesign(t *testing.T) {
	e := newFrEnv(t)
	e.rt.Post("/design/d/{id}/signature-preview", e.h.DesignSignaturePreview)
	e.rt.Get("/m365/signatures/design", e.h.M365SignatureDesignWeb)
	author, second := e.person("msa", "", append(flowPerms(), "m365.templates.manage")...), e.person("msb", "", flowPerms()...)
	reader := e.person("msr", "", "design.view", "forms.view")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{author, second, reader})
	e.warm()
	e.h.StartDocuments(e.ctx)

	post := func(uid, path string, body map[string]any) (int, map[string]any) {
		t.Helper()
		raw, err := json.Marshal(body)
		e.must(err)
		r := e.req(uid, http.MethodPost, path, url.Values{})
		r2 := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw))).WithContext(r.Context())
		r2.Header.Set("Content-Type", "application/json")
		r2.AddCookie(&http.Cookie{Name: "pdh_token", Value: adminGateToken(e.h, uid, string(getUser(r).Role))})
		w := httptest.NewRecorder()
		e.rt.ServeHTTP(w, r2)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	m365 := func() string {
		var s string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(m::text, '|' ORDER BY id), '') FROM mail_signatures m`).Scan(&s))
		return s
	}
	var sigID string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO mail_signatures (name, department, html, active) VALUES ($1, $1, '<p>alt {Name}</p>', true) RETURNING id::text`, "zz-sig "+e.sfx).Scan(&sigID))
	t.Cleanup(func() { e.exec(`DELETE FROM mail_signatures WHERE id = $1::uuid`, sigID) })
	before := m365()

	// vorher: automatische Fußzeile; im Designer ist nichts freigegeben
	if s := e.h.mailSpecFor(e.ctx, document.KindMailGeneral); s.Signature != nil {
		t.Fatal("mitgeliefertes Dokument trägt schon eine Signatur")
	}
	if w := e.do(author, "GET", "/m365/signatures/design", nil); w.Code != http.StatusNotFound {
		t.Errorf("ohne eigene Signatur: %d %s", w.Code, w.Body.String())
	}

	d := e.newDoc(document.KindMailGeneral, document.ScopeCompany, "", author)
	page := e.do(author, "GET", "/design/d/"+d.ID+"/edit", nil)
	m := regexp.MustCompile(`"edited":("[^"]*")`).FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || m == nil || !strings.Contains(page.Body.String(), "/signature-preview") || !strings.Contains(page.Body.String(), `"sigDefault"`) {
		t.Fatalf("Designer: %d", page.Code)
	}
	var edited string
	e.must(json.Unmarshal([]byte(m[1]), &edited))

	marker := "Besuch nach Anmeldung " + e.sfx
	sig := map[string]any{"blocks": []any{map[string]any{"type": "contact", "fields": []string{"email"}}, map[string]any{"type": "text", "text": marker + " <b>"}}}
	path := "/design/d/" + d.ID
	if code, _ := post(reader, path+"/signature-preview", map[string]any{"signature": sig}); code != http.StatusForbidden {
		t.Errorf("Vorschau ohne Recht: %d", code)
	}
	code, out := post(author, path+"/signature-preview", map[string]any{"signature": sig, "person": true})
	if html, _ := out["html"].(string); code != http.StatusOK || !strings.Contains(html, marker+" &lt;b&gt;") {
		t.Errorf("Vorschau: %d %v", code, out)
	}
	code, out = post(author, path+"/doc-save", map[string]any{"edited": edited, "mail": map[string]any{"footer": true, "sender": true, "signature": sig}, "signature_mode": "own"})
	if code != http.StatusOK {
		t.Fatalf("speichern: %d %v", code, out)
	}

	base := "/documents/" + d.ID + "/revisions/1/"
	frOK(t, "einreichen", e.do(author, "POST", base+"submit", url.Values{}))
	frOK(t, "freigeben", e.do(second, "POST", base+"release", url.Values{"fp": {e.revFP(d.ID, 1)}}))
	var std string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE((SELECT id::text FROM documents WHERE kind = $1 AND scope = 'company' AND is_default), '')`, d.Kind).Scan(&std))
	if s := e.h.mailSpecFor(e.ctx, document.KindMailGeneral); s.Signature != nil {
		t.Error("eine Vorlage, die nicht Standard ist, wirkt schon")
	}
	swap := func(off, on string) {
		e.exec(`UPDATE documents SET is_default = false WHERE id::text = $1`, off)
		e.exec(`UPDATE documents SET is_default = true WHERE id::text = $1`, on)
	}
	swap(std, d.ID)
	defer swap(d.ID, std)

	spec := e.h.mailSpecFor(e.ctx, document.KindMailGeneral)
	footer, imgs := e.h.mailFooterOf(e.ctx, spec, author)
	if spec.Signature == nil || !strings.Contains(string(footer), marker) || len(imgs) != 0 {
		t.Fatalf("freigegebene Signatur wirkt nicht: %+v %s", spec, footer)
	}
	// automatische Mail: kein Ansprechpartner
	u, err := e.h.userByID(e.ctx, author)
	e.must(err)
	auto, _ := e.h.mailFooterOf(e.ctx, spec, "")
	if !strings.Contains(string(footer), u.Email) || strings.Contains(string(auto), u.Email) {
		t.Errorf("Ansprechpartner: mit %s / ohne %s", footer, auto)
	}

	w := e.do(author, "GET", "/m365/signatures/design", nil)
	var ex struct {
		HTML string
		Logo bool
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ex)
	if w.Code != http.StatusOK || !strings.Contains(ex.HTML, "{Name}") || !strings.Contains(ex.HTML, marker) || ex.Logo {
		t.Errorf("für Microsoft 365: %d %s", w.Code, w.Body.String())
	}
	if w := e.do(reader, "GET", "/m365/signatures/design", nil); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht für Vorlagen: %d", w.Code)
	}
	if m365() != before {
		t.Error("die Microsoft-365-Signaturen haben sich geändert")
	}

	def, _ := widgetDef("list_mail_signatures")
	for uid, more := range map[string]bool{author: true, reader: false} { // wer Signaturen nicht verwaltet, sieht nur die der PDH-Mails
		v, err := def.load(e.h, e.req(uid, "GET", "/", nil).Context(), uid, WidgetInstance{Type: def.Type}, func(string) bool { return true })
		e.must(err)
		items, _ := v.([]listItem)
		if len(items) < 1 || (len(items) > 1) != more || !strings.Contains(items[0].Sub, "eigene Signatur") {
			t.Errorf("Widget (verwaltet: %v): %+v", more, items)
		}
	}
}
