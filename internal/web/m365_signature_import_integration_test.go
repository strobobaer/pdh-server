//go:build integration

// Signaturen aus Microsoft 365 übernehmen: Vorschau, Auswahl, inaktiv, nichts Vorhandenes überschrieben, Schalter sperrt das Übertragen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "SignatureImport" ./internal/web/
package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestSignatureImport(t *testing.T) {
	e := newFrEnv(t)
	e.rt.Get("/m365", e.h.M365Page)
	e.rt.Get("/m365/signatures/script", e.h.M365SignatureScriptWeb)
	e.rt.Get("/m365/signatures/import-script", e.h.M365SignatureImportScriptWeb)
	e.rt.Post("/m365/signatures/push", e.h.M365PushEntraWeb)
	e.rt.Post("/m365/signatures/source", e.h.M365SignatureSourceWeb)
	e.rt.Post("/m365/signatures/import", e.h.M365SignatureImportWeb)
	e.rt.Post("/m365/signatures/import/apply", e.h.M365SignatureImportApplyWeb)
	e.rt.Post("/m365/signatures/{id}", e.h.M365SignatureSaveWeb)
	boss, other := e.person("sia", "", "m365.templates.manage"), e.person("sib", "", "design.view")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{boss, other})
	e.warm()
	clean := func() {
		e.exec(`DELETE FROM app_settings WHERE key = $1`, keySignaturesFromM365)
		e.exec(`DELETE FROM mail_signatures WHERE name LIKE '%' || $1`, e.sfx)
	}
	clean()
	t.Cleanup(clean)

	upload := func(uid, kind, name string, data []byte) *httptest.ResponseRecorder {
		t.Helper()
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		e.must(m.WriteField("kind", kind))
		f, err := m.CreateFormFile("file", name)
		e.must(err)
		_, err = f.Write(data)
		e.must(err)
		e.must(m.Close())
		r := httptest.NewRequest(http.MethodPost, "/m365/signatures/import", &b).WithContext(e.req(uid, http.MethodPost, "/m365/signatures/import", url.Values{}).Context())
		r.Header.Set("Content-Type", m.FormDataContentType())
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: adminGateToken(e.h, uid, string(getUser(r).Role))})
		w := httptest.NewRecorder()
		e.rt.ServeHTTP(w, r)
		return w
	}
	loc := func(w *httptest.ResponseRecorder) string {
		s, _ := url.QueryUnescape(w.Header().Get("Location"))
		return s
	}
	count := func() (n int) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mail_signatures`).Scan(&n))
		return
	}
	var own string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO mail_signatures (name, html, active) VALUES ($1, '<p>eigene {Name}</p>', true) RETURNING id::text`, "Eigene "+e.sfx).Scan(&own))
	ownRow := func() (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT m::text FROM mail_signatures m WHERE id = $1::uuid`, own).Scan(&s))
		return
	}
	stampOf := func(id string) (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT `+sigStampSQL+` FROM mail_signatures m WHERE id = $1::uuid`, id).Scan(&s))
		return
	}
	before, n0 := ownRow(), count()
	rules := func(text string) []byte {
		raw, err := json.Marshal(map[string]any{"format": sigImportFormat, "created": "02.01.2027 10:00", "rules": []any{
			map[string]any{"name": "Vertrieb " + e.sfx, "state": "Enabled", "mode": "Enforce", "html": base64.StdEncoding.EncodeToString([]byte(text)),
				"conditions": map[string]any{"SenderADAttributeMatchesPatterns": "Department:^Vertrieb$"}}}})
		e.must(err)
		return raw
	}

	// ausgeschaltet: Übernahme wird abgelehnt, das Exchange-Skript geht wie bisher
	if w := upload(boss, "exchange", "a.json", rules("<p>%%DisplayName%%</p>")); w.Code != http.StatusSeeOther || !strings.Contains(loc(w), "err=") {
		t.Errorf("Übernahme ohne Schalter: %d %s", w.Code, loc(w))
	}
	if w := e.do(boss, "GET", "/m365/signatures/script", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "New-TransportRule") {
		t.Errorf("Exchange-Skript: %d", w.Code)
	}
	if w := e.do(other, "POST", "/m365/signatures/source", url.Values{"m365": {"1"}}); w.Code != http.StatusForbidden {
		t.Errorf("Schalter ohne Recht: %d", w.Code)
	}
	if w := e.do(boss, "POST", "/m365/signatures/source", url.Values{"m365": {"1"}}); !strings.Contains(loc(w), "msg=") {
		t.Fatalf("Schalter: %s", loc(w))
	}

	// eingeschaltet: keine Signaturen mehr nach Microsoft 365; die Personenwerte bleiben möglich (hier ohne Verbindung)
	if w := e.do(boss, "GET", "/m365/signatures/script", nil); w.Code != http.StatusSeeOther || !strings.Contains(loc(w), "überträgt deshalb keine Signaturen") {
		t.Errorf("Exchange-Skript trotz Schalter: %d %s", w.Code, loc(w))
	}
	if w := e.do(boss, "POST", "/m365/signatures/push", url.Values{}); strings.Contains(loc(w), "gepflegt") {
		t.Errorf("Werte übertragen ist gesperrt: %s", loc(w))
	}
	if w := e.do(boss, "GET", "/m365/signatures/import-script", nil); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "New-TransportRule") {
		t.Errorf("Skript zum Auslesen: %d", w.Code)
	}
	if w := upload(other, "exchange", "a.json", rules("x")); w.Code != http.StatusForbidden {
		t.Errorf("Übernahme ohne Recht: %d", w.Code)
	}
	if w := e.do(other, "POST", "/m365/signatures/import/apply", url.Values{"pick": {"0"}}); w.Code != http.StatusForbidden {
		t.Errorf("Speichern ohne Recht: %d", w.Code)
	}

	// Vorschau speichert nichts
	w := upload(boss, "exchange", "a.json", rules(`<p onclick="x()">%%DisplayName%%</p><script>1</script>`))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `name="pick" value="0"`) || !strings.Contains(body, "&lt;p&gt;{Name}&lt;/p&gt;") || strings.Contains(body, "onclick=&#34;x") || count() != n0 {
		t.Fatalf("Vorschau: %d, Zeilen %d statt %d", w.Code, count(), n0)
	}
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", url.Values{"name_0": {"x"}}); !strings.Contains(loc(w), "err=") || count() != n0 {
		t.Error("ohne Auswahl gespeichert")
	}

	// übernehmen: neu, inaktiv, noch einmal gesäubert; doppeltes Absenden legt nichts doppelt an
	form := url.Values{"pick": {"0"}, "name_0": {"Vertrieb " + e.sfx}, "dept_0": {"Vertrieb"}, "origin_0": {"exchange"}, "source_0": {"Vertrieb " + e.sfx},
		"html_0": {"<p>{Name}</p>\r\n<script>alert(1)</script>"}}
	for range 2 {
		if w := e.do(boss, "POST", "/m365/signatures/import/apply", form); !strings.Contains(loc(w), "msg=") {
			t.Fatalf("übernehmen: %s", loc(w))
		}
	}
	var id, html string
	var active bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text, html, active FROM mail_signatures WHERE name = $1`, "Vertrieb "+e.sfx).Scan(&id, &html, &active))
	if html != "<p>{Name}</p>" || active || count() != n0+1 {
		t.Errorf("übernommen: %q aktiv=%v Zeilen=%d", html, active, count())
	}

	// nur lesbar: Seite, Speichern und KI-Zugang
	if w := e.do(boss, "GET", "/m365?tab=signatures&sig="+id, nil); !strings.Contains(w.Body.String(), "Nur lesbar") || strings.Contains(w.Body.String(), "m3-sig-form") {
		t.Errorf("Ansicht: %d", w.Code)
	}
	save := url.Values{"name": {"Vertrieb " + e.sfx}, "html": {"<p>anders</p>"}, "active": {"1"}}
	if w := e.do(boss, "POST", "/m365/signatures/"+id, save); !strings.Contains(loc(w), "nur lesbar") {
		t.Errorf("Speichern trotz Sperre: %s", loc(w))
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	if _, err := setupSignatures().Save(e.h, e.req(boss, "POST", "/", nil), tx, id, map[string]any{"name": "Vertrieb " + e.sfx, "html": "<p>{Name}</p>"}, map[string]any{"html": "<p>KI</p>"}); err == nil || !strings.Contains(err.Error(), "nur lesbar") {
		t.Errorf("KI-Zugang: %v", err)
	}
	e.must(tx.Rollback(e.ctx))

	target := func(w *httptest.ResponseRecorder) string { // vorbelegtes Ziel samt gesehenem Stand
		if m := regexp.MustCompile(`value="(` + id + `:[0-9a-f]{64})" selected`).FindStringSubmatch(w.Body.String()); m != nil {
			return m[1]
		}
		return ""
	}
	// neuer Stand: wird vorgeschlagen und ersetzt nur nach Auswahl
	w = upload(boss, "exchange", "a.json", rules("<p>neu %%DisplayName%%</p>"))
	if !strings.Contains(w.Body.String(), "geändert seit der Übernahme") || target(w) == "" {
		t.Error("neuer Stand nicht erkannt")
	}
	seen := target(w)
	form.Set("html_0", "<p>neu {Name}</p>")
	// zwei Auswahlen mit demselben Ziel: nichts wird gespeichert
	form.Set("into_0", seen)
	twice := url.Values{"pick": {"0", "1"}}
	for k, v := range form {
		if k != "pick" {
			twice[k], twice[strings.TrimSuffix(k, "0")+"1"] = v, v
		}
	}
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", twice); !strings.Contains(loc(w), "denselben Stand") || count() != n0+1 {
		t.Errorf("doppeltes Ziel: %s", loc(w))
	}
	// ohne Stand oder mit veralteter Vorschau: abgelehnt, auch wenn sich nur der Aktivstatus geändert hat
	form.Set("into_0", id)
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", form); !strings.Contains(loc(w), "err=") {
		t.Errorf("ohne Stand ersetzt: %s", loc(w))
	}
	form.Set("into_0", seen)
	e.exec(`UPDATE mail_signatures SET active = true WHERE id = $1::uuid`, id)
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", form); !strings.Contains(loc(w), "inzwischen geändert") {
		t.Errorf("veraltete Vorschau: %s", loc(w))
	}
	w = upload(boss, "exchange", "a.json", rules("<p>neu %%DisplayName%%</p>"))
	if !strings.Contains(w.Body.String(), "jetzt aktiv, wird inaktiv") {
		t.Error("Hinweis auf inaktiv fehlt")
	}
	form.Set("into_0", target(w))
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", form); !strings.Contains(loc(w), "1 auf neuen Stand") || count() != n0+1 {
		t.Errorf("neuer Stand: %s", loc(w))
	}
	// eine eigene Signatur lässt sich auf diesem Weg nie ersetzen
	form.Set("into_0", own+":"+strings.Repeat("0", 64))
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", form); !strings.Contains(loc(w), "err=") || ownRow() != before {
		t.Errorf("eigene Signatur ersetzt: %s", loc(w))
	}

	// Outlook-Datei
	if w := upload(boss, "html", `C:\x\Standard.htm`, []byte("<p>Gr\xfc\xdfe</p>")); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Grüße") || !strings.Contains(w.Body.String(), "Ohne Platzhalter") {
		t.Errorf("Outlook-Datei: %d %s", w.Code, loc(w))
	}
	// gleicher Dateiname: nur ein Hinweis, vorbelegt bleibt „neue Signatur“
	file := url.Values{"pick": {"0"}, "name_0": {"Datei " + e.sfx}, "origin_0": {"html"}, "source_0": {"Standard.htm"}, "html_0": {"<p>{Name}</p>"}}
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", file); !strings.Contains(loc(w), "msg=") {
		t.Fatalf("Datei übernehmen: %s", loc(w))
	}
	w = upload(boss, "html", "Standard.htm", []byte("<p>{First name} {Phone as link}</p>"))
	if b := w.Body.String(); !strings.Contains(b, "Datei gleichen Namens") || regexp.MustCompile(`:[0-9a-f]{64}" selected`).MatchString(b) ||
		!strings.Contains(b, "{Vorname}") || !strings.Contains(b, "CodeTwo-Angaben") {
		t.Errorf("zweite Datei: %d", w.Code)
	}
	if w := upload(boss, "html", "a.exe", []byte("x")); w.Code != http.StatusSeeOther {
		t.Errorf("falsche Endung: %d", w.Code)
	}

	// wieder aus: bearbeitbar; danach ersetzt eine neue Übernahme sie nicht mehr
	e.do(boss, "POST", "/m365/signatures/source", url.Values{})
	if w := e.do(boss, "POST", "/m365/signatures/"+id, save); !strings.Contains(loc(w), "msg=") {
		t.Errorf("Speichern nach dem Ausschalten: %s", loc(w))
	}
	e.do(boss, "POST", "/m365/signatures/source", url.Values{"m365": {"1"}})
	form.Set("into_0", id+":"+stampOf(id))
	if w := e.do(boss, "POST", "/m365/signatures/import/apply", form); !strings.Contains(loc(w), "inzwischen geändert") {
		t.Errorf("bearbeitete Signatur ersetzt: %s", loc(w))
	}
	if ownRow() != before {
		t.Error("die eigene Signatur hat sich geändert")
	}
}
