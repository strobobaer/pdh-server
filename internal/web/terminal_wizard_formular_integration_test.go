//go:build integration

// Ausfüllformulare im Terminal-Assistenten (D9d, Teil 1) gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run WizardFormular ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

type tfEnv struct {
	*vgEnv
	doc, person, personName, stranger string
}

type tfReply struct {
	OK       bool     `json:"ok"`
	Again    bool     `json:"again"`
	Relogin  bool     `json:"relogin"`
	Error    string   `json:"error"`
	ID       string   `json:"id"`
	Version  int      `json:"version"`
	Problems []string `json:"problems"`
	Fields   []struct {
		Key    string `json:"key"`
		Type   string `json:"type"`
		Value  string `json:"value"`
		Hidden bool   `json:"hidden"`
		Signed bool   `json:"signed"`
		Photos []struct {
			ID string `json:"id"`
		} `json:"photos"`
	} `json:"fields"`
	Forms []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Asset bool   `json:"asset"`
	} `json:"forms"`
	Drafts []struct {
		ID string `json:"id"`
	} `json:"drafts"`
}

func (r tfReply) field(key string) (value string, hidden, signed bool, photos int) {
	for _, f := range r.Fields {
		if f.Key == key {
			return f.Value, f.Hidden, f.Signed, len(f.Photos)
		}
	}
	return "?", false, false, -1
}

func (r tfReply) has(doc string) bool {
	for _, f := range r.Forms {
		if f.ID == doc {
			return true
		}
	}
	return false
}

func newTFEnv(t *testing.T) *tfEnv {
	t.Helper()
	v := newVgEnv(t, true)
	e := v.e
	f := &tfEnv{vgEnv: v}
	f.person = e.user("tfp", "viewer", false)
	f.stranger = e.user("tfs", "viewer", false)
	f.personName = "Frieda TFTest"
	e.exec(`UPDATE users SET first_name = 'Frieda', last_name = 'TFTest', department_id = $2::uuid WHERE id = $1::uuid`, f.person, v.dept)
	e.exec(`UPDATE users SET first_name = 'Fremd', last_name = 'TFTest', department_id = $2::uuid WHERE id = $1::uuid`, f.stranger, v.otherDept)
	// das Terminal selbst bekommt kein Formularrecht: es zählt allein die angemeldete Person
	e.grant(f.person, "forms.view", v.dept, true)
	e.grant(f.person, "infrastructure.view", v.dept, true)
	e.warm()

	def := document.DefaultFillDefinition()
	def.Fill = &document.FillSpec{Refs: map[string]string{document.RefAsset: document.RefAllowed}}
	def.Pages[0].Body = []protocol.Element{
		{Type: protocol.ElText, Text: "{doc_name}", X: 0, Y: 0, W: 180, H: 8},
		ffInput(protocol.ElInText, 10, protocol.Input{Key: "name", Label: "Name", Required: true}),
		ffInput(protocol.ElInChoice, 20, protocol.Input{Key: "ok", Label: "In Ordnung", Required: true, Options: []string{"Ja", "Nein"}}),
		ffInput(protocol.ElInText, 30, protocol.Input{Key: "grund", Label: "Grund", Required: true, ShowIf: &protocol.ShowIf{Key: "ok", Op: "eq", Value: "Nein"}}),
		ffInput(protocol.ElInPhoto, 40, protocol.Input{Key: "foto", Label: "Foto", MaxPhotos: 2}),
		ffInput(protocol.ElInSign, 50, protocol.Input{Key: "unterschrift", Label: "Unterschrift", Required: true}),
	}
	doc := &document.Document{Kind: string(document.KindFormFill), Name: "TF-Test " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: v.dept}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(v.h.docStore().CreateReleased(e.ctx, tx, doc, def, "Test", document.Actor{ID: f.person, Name: "Test"}, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
	f.doc = doc.ID
	t.Cleanup(func() {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		for _, q := range []string{
			`DELETE FROM report_deliveries WHERE report_kind = 'form' AND report_id IN (SELECT id FROM form_instances WHERE document_id = $1::uuid)`,
			`DELETE FROM doc_events WHERE form_instance_id IN (SELECT id FROM form_instances WHERE document_id = $1::uuid)`,
			`DELETE FROM form_instances WHERE document_id = $1::uuid`,
			`UPDATE documents SET current_revision_id = NULL WHERE id = $1::uuid`,
			`DELETE FROM document_uses WHERE document_id = $1::uuid`,
			`DELETE FROM document_revisions WHERE document_id = $1::uuid`,
			`DELETE FROM documents WHERE id = $1::uuid`,
		} {
			_, _ = tx.Exec(bg, q, doc.ID)
		}
		_, _ = tx.Exec(bg, `DELETE FROM attachments WHERE ref_id = $1::uuid`, v.plant)
		_ = tx.Commit(bg)
	})
	return f
}

func (f *tfEnv) enable(on bool) {
	_, err := f.h.setTerminalFunctionsDetail(f.e.ctx, f.term, map[string]bool{"formular": on})
	f.e.must(err)
}

func (f *tfEnv) get(path string) (int, tfReply, string) {
	rec := f.req("GET", path, nil, f.devCookie, nil)
	var rep tfReply
	_ = json.Unmarshal(rec.Body.Bytes(), &rep)
	return rec.Code, rep, rec.Body.String()
}

// post: multipart, wie das Skript des Assistenten sendet.
func (f *tfEnv) post(path string, v url.Values, files map[string][]byte, c *http.Cookie) (int, tfReply, string) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, vals := range v {
		for _, x := range vals {
			_ = mw.WriteField(k, x)
		}
	}
	for k, data := range files {
		fw, _ := mw.CreateFormFile(k, "foto.jpg")
		_, _ = fw.Write(data)
	}
	_ = mw.Close()
	req := httptest.NewRequest("POST", path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-PDH-Wizard", "1")
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	f.mux2.ServeHTTP(rec, req)
	var rep tfReply
	_ = json.Unmarshal(rec.Body.Bytes(), &rep)
	return rec.Code, rep, rec.Body.String()
}

func (f *tfEnv) drafts() string {
	return f.e.id(`SELECT count(*)::text FROM form_instances WHERE document_id = $1::uuid`, f.doc)
}

func TestWizardFormularSchalterStandardAus(t *testing.T) {
	f := newTFEnv(t)
	for _, p := range []string{"/terminal/assistent/formular", "/terminal/assistent/formular/liste"} {
		if code, _, _ := f.get(p); code != 404 {
			t.Errorf("ausgeschaltet %s: %d", p, code)
		}
	}
	f.pdhEnv.card(f.person)
	if code, _, _ := f.post("/terminal/formular/start", url.Values{"doc": {f.doc}, "tw_person": {f.personName}}, nil, f.devCookie); code != 404 {
		t.Errorf("start ausgeschaltet: %d", code)
	}
	if b := f.req("GET", "/terminal/neu", nil, f.devCookie, nil).Body.String(); strings.Contains(b, "/terminal/assistent/formular") {
		t.Error("Kachel bei ausgeschalteter Funktion")
	}
	f.enable(true)
	if b := f.req("GET", "/terminal/neu", nil, f.devCookie, nil).Body.String(); !strings.Contains(b, `href="/terminal/assistent/formular"`) {
		t.Error("Kachel fehlt")
	}
	if code, _, body := f.get("/terminal/assistent/formular"); code != 200 || !strings.Contains(body, `"fn":"formular"`) {
		t.Errorf("Seite: %d", code)
	}
}

func TestWizardFormularNurMitPerson(t *testing.T) {
	f := newTFEnv(t)
	f.enable(true)
	code, rep, body := f.get("/terminal/assistent/formular/liste")
	if code != 200 || len(rep.Forms) != 0 || !strings.Contains(body, `"needCard":true`) {
		t.Errorf("ohne Karte: %d %s", code, body)
	}
	code, rep, body = f.post("/terminal/formular/start", url.Values{"doc": {f.doc}}, nil, f.devCookie)
	if code != http.StatusConflict || !rep.Relogin || f.drafts() != "0" {
		t.Errorf("start ohne Karte: %d %s", code, body)
	}
	// Person ohne Recht in dieser Abteilung: kein Formular, kein Entwurf
	f.pdhEnv.card(f.stranger)
	if _, rep, body := f.get("/terminal/assistent/formular/liste"); rep.has(f.doc) {
		t.Errorf("fremde Abteilung sieht das Formular: %s", body)
	}
	if code, rep, body := f.post("/terminal/formular/start", url.Values{"doc": {f.doc}, "tw_person": {"Fremd TFTest"}}, nil, f.devCookie); code < 400 || rep.ID != "" || f.drafts() != "0" {
		t.Errorf("fremde Abteilung legt an: %d %s", code, body)
	}
}

func TestWizardFormularAblauf(t *testing.T) {
	f := newTFEnv(t)
	f.enable(true)
	f.pdhEnv.card(f.person)

	code, rep, body := f.get("/terminal/assistent/formular/liste")
	if code != 200 || !rep.has(f.doc) {
		t.Fatalf("liste: %d %s", code, body)
	}
	code, _, body = f.get("/terminal/assistent/formular/vorlage?id=" + f.doc)
	if code != 200 || !strings.Contains(body, `"kind":"asset"`) || !strings.Contains(body, f.plant) {
		t.Fatalf("Bezug: %d %s", code, body)
	}
	// angezeigte Person passt nicht zur Kartensitzung
	if code, _, body := f.post("/terminal/formular/start", url.Values{"doc": {f.doc}, "tw_person": {"Jemand Anderes"}}, nil, f.devCookie); code != http.StatusConflict || f.drafts() != "0" {
		t.Fatalf("falsche Person: %d %s", code, body)
	}
	// ohne Gerätesitzung wird nichts angelegt
	if code, _, _ := f.post("/terminal/formular/start", url.Values{"doc": {f.doc}, "tw_person": {f.personName}}, nil, f.plainCookie); code != http.StatusForbidden || f.drafts() != "0" {
		t.Fatalf("ohne Gerät: %d", code)
	}
	code, rep, body = f.post("/terminal/formular/start", url.Values{"doc": {f.doc}, "ref_asset": {f.plant}, "tw_person": {f.personName}}, nil, f.devCookie)
	if code != 200 || !rep.OK || rep.ID == "" {
		t.Fatalf("start: %d %s", code, body)
	}
	iid := rep.ID
	if got := f.e.id(`SELECT created_by::text FROM form_instances WHERE id = $1::uuid`, iid); got != f.person {
		t.Fatalf("Ersteller = %s, erwartet die angemeldete Person", got)
	}
	if _, hidden, _, _ := rep.field("grund"); !hidden {
		t.Error("„Grund“ ist vor der Auswahl sichtbar")
	}
	version := func() []string {
		return []string{f.e.id(`SELECT version::text FROM form_instances WHERE id = $1::uuid`, iid)}
	}
	vals := func() url.Values {
		return url.Values{"id": {iid}, "version": version(), "tw_person": {f.personName}, "f_name": {"Anna"}, "f_ok": {"Nein"}, "f_grund": {"defekt"}}
	}

	// Schritt speichern, mit Foto
	code, rep, body = f.post("/terminal/formular/speichern", vals(), map[string][]byte{"p_foto": ffJPEG(t)}, f.devCookie)
	if code != 200 || !rep.OK {
		t.Fatalf("speichern: %d %s", code, body)
	}
	if _, hidden, _, _ := rep.field("grund"); hidden {
		t.Error("„Grund“ bleibt trotz „Nein“ versteckt")
	}
	if _, _, _, n := rep.field("foto"); n != 1 {
		t.Errorf("Fotos = %d", n)
	}
	// veralteter Stand
	stale := vals()
	stale.Set("version", "1")
	if code, _, _ := f.post("/terminal/formular/speichern", stale, nil, f.devCookie); code != http.StatusConflict {
		t.Errorf("veraltet: %d", code)
	}
	// Unterschrift
	code, _, body = f.post("/terminal/formular/unterschrift", url.Values{"id": {iid}, "version": version(), "key": {"unterschrift"}, "png": {ffPNG(t)}, "tw_person": {f.personName}}, nil, f.devCookie)
	if code != 200 {
		t.Fatalf("Unterschrift: %d %s", code, body)
	}
	_, rep, _ = f.get("/terminal/assistent/formular/entwurf?id=" + iid)
	if _, _, signed, _ := rep.field("unterschrift"); !signed {
		t.Error("Unterschrift fehlt im Entwurf")
	}
	if _, rep, _ := f.get("/terminal/assistent/formular/liste"); len(rep.Drafts) != 1 || rep.Drafts[0].ID != iid {
		t.Errorf("Meine Entwürfe: %+v", rep.Drafts)
	}

	// Abgeben, doppelt gesendet zählt einmal
	send := vals()
	send.Set("once", "0000000000000000000000000000f001")
	code, rep, body = f.post("/terminal/formular/abgeben", send, nil, f.devCookie)
	if code != 200 || !rep.OK {
		t.Fatalf("abgeben: %d %s", code, body)
	}
	if st := f.e.id(`SELECT state FROM form_instances WHERE id = $1::uuid`, iid); st != "submitted" {
		t.Fatalf("Zustand = %s", st)
	}
	if code, rep, body = f.post("/terminal/formular/abgeben", send, nil, f.devCookie); code != 200 || !rep.Again {
		t.Errorf("zweites Senden: %d %s", code, body)
	}
}

func TestWizardFormularEntwurfNurEigener(t *testing.T) {
	f := newTFEnv(t)
	f.enable(true)
	f.pdhEnv.card(f.person)
	_, rep, body := f.post("/terminal/formular/start", url.Values{"doc": {f.doc}, "tw_person": {f.personName}}, nil, f.devCookie)
	if rep.ID == "" {
		t.Fatal(body)
	}
	iid := rep.ID
	// eine zweite Person mit demselben Recht sieht und ändert den Entwurf nicht
	other := f.e.user("tfo", "viewer", false)
	f.e.exec(`UPDATE users SET first_name = 'Otto', last_name = 'TFTest', department_id = $2::uuid WHERE id = $1::uuid`, other, f.dept)
	f.e.grant(other, "forms.view", f.dept, true)
	f.e.warm()
	f.pdhEnv.card(other)
	if _, rep, body := f.get("/terminal/assistent/formular/entwurf?id=" + iid); len(rep.Fields) != 0 {
		t.Errorf("fremder Entwurf sichtbar: %s", body)
	}
	if code, _, body := f.post("/terminal/formular/speichern", url.Values{"id": {iid}, "version": {"1"}, "tw_person": {"Otto TFTest"}, "f_name": {"X"}}, nil, f.devCookie); code < 400 {
		t.Errorf("fremder Entwurf änderbar: %d %s", code, body)
	}
}
