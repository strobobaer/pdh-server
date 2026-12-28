//go:build integration

// Designer-Umzug Paket 3 (0.82.465): Sperren, Ableitungen und mehrere Seitengestaltungen im Designer.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "DesignInherit|DesignMasters" ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

var dfBootRe = regexp.MustCompile(`(?s)<script id="df-boot" type="application/json">(.*?)</script>`)

type d3Env struct {
	*protoEnv
	admin, releaser, editor, reader string
	dep                             string
	rt                              *chi.Mux
}

func newD3Env(t *testing.T) *d3Env {
	e := &d3Env{protoEnv: newProtoEnv(t)}
	e.must(os.Chdir(e.cwd + "/../.."))
	all := []string{"design.view", "design.edit", "forms.view", "forms.create", "forms.release", "forms.admin"}
	e.admin = e.person("u3adm", "", all...)
	e.releaser = e.person("u3rel", "", "design.view", "forms.view", "forms.release")
	e.dep = e.dept("U3 ")
	e.editor = e.person("u3dep", "", "design.view", "design.edit", "forms.view")
	e.grant(e.editor, "forms.create", e.dep, true)
	e.reader = e.person("u3lese", "", "design.view", "forms.view", "forms.create")
	e.warm()
	rt := chi.NewRouter()
	rt.Get("/design", e.h.DesignWorkplace)
	rt.Get("/design/d/{id}/edit", e.h.DesignEdit)
	rt.Post("/design/d/{id}/doc-save", e.h.DesignDocSave)
	rt.Post("/design/d/{id}/form-save", e.h.DesignFormSave)
	rt.Post("/design/d/{id}/draft", e.h.DesignDraftNew)
	rt.Get("/documents/{id}", e.h.DocumentDetail)
	rt.Post("/documents/{id}/derive", e.h.DocumentDerive)
	rt.Post("/documents/{id}/base-check", e.h.DocumentBaseCheck)
	e.rt = rt
	return e
}

func (e *d3Env) do(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, e.req(uid, method, target, form))
	return w
}

// boot liest den Datenblock der Zeichenfläche.
func (e *d3Env) boot(uid, id string) map[string]any {
	e.t.Helper()
	w := e.do(uid, http.MethodGet, "/design/d/"+id+"/edit", nil)
	m := dfBootRe.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil {
		e.t.Fatalf("Zeichenfläche %s: %d %s %.400s", id, w.Code, w.Header().Get("Location"), w.Body.String())
	}
	var out map[string]any
	e.must(json.Unmarshal([]byte(m[1]), &out))
	return out
}

func d3Copy(v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// d3Body: die Anfrage, die die Zeichenfläche ohne jede Änderung schickt.
func d3Body(boot map[string]any) map[string]any {
	b := d3Copy(boot)
	when, _ := b["pageWhen"].([]any)
	pm, _ := b["pageMaster"].([]any)
	var pages []any
	for i, p := range b["pages"].([]any) {
		pg := map[string]any{"body": p}
		if i < len(when) {
			pg["when"] = when[i]
		}
		if i < len(pm) {
			pg["master"] = pm[i]
		}
		pages = append(pages, pg)
	}
	out := map[string]any{"edited": b["edited"], "note": "Test", "pages": pages, "header": b["header"], "footer": b["footer"],
		"margin": b["margin"], "header_h": b["headerH"], "footer_h": b["footerH"]}
	for from, to := range map[string]string{"masters": "masters", "headMode": "head_mode", "footMode": "foot_mode", "docHeader": "doc_header", "baseRev": "base_rev", "formatKey": "format"} {
		if v, ok := b[from]; ok {
			out[to] = v
		}
	}
	if b["pageChoice"] == true {
		out["all_pages"] = b["allPages"]
	}
	return out
}

func (e *d3Env) save(uid, id string, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	raw, err := json.Marshal(body)
	e.must(err)
	doc, err := e.h.docStore().Get(e.ctx, e.h.db, id)
	e.must(err)
	path := "/design/d/" + id + "/doc-save"
	if document.IsFill(document.Kind(doc.Kind)) {
		path = "/design/d/" + id + "/form-save"
	}
	r := e.req(uid, http.MethodPost, path, url.Values{})
	r.Body = http.NoBody
	r2 := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw))).WithContext(r.Context())
	r2.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, r2)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *d3Env) stored(id string, rev int) *document.Revision {
	e.t.Helper()
	r, err := e.h.docStore().Revision(e.ctx, e.h.db, id, rev)
	e.must(err)
	return r
}

func (e *d3Env) create(name string, def document.Definition, kind document.Kind) *document.Document {
	e.t.Helper()
	d := &document.Document{Kind: string(kind), Name: name + " " + e.sfx, Scope: document.ScopeCompany, OwnerID: e.admin}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	e.must(e.h.docStore().Create(e.ctx, tx, d, def, document.Actor{ID: e.admin, Name: "A"}))
	e.must(tx.Commit(e.ctx))
	e.flowCleanup(d.ID)
	return d
}

func (e *d3Env) release(id string, rev int) {
	e.t.Helper()
	r := e.stored(id, rev)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	p, err := e.h.docStore().Submit(e.ctx, tx, r.ID, document.Actor{ID: e.admin, Name: "A"})
	if err != nil || len(p) > 0 {
		e.t.Fatalf("einreichen: %v %v", err, p)
	}
	e.must(e.h.docStore().Release(e.ctx, tx, r.ID, document.Actor{ID: e.releaser, Name: "R"}, false, time.Now()))
	e.must(tx.Commit(e.ctx))
}

func (e *d3Env) derive(baseID string) *document.Document {
	e.t.Helper()
	d := &document.Document{Name: "Abt " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dep, OwnerID: e.editor}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	e.must(e.h.docStore().Derive(e.ctx, tx, baseID, d, document.Actor{ID: e.editor, Name: "E"}))
	e.must(tx.Commit(e.ctx))
	e.flowCleanup(d.ID) // Ableitungen räumt der Test vor der Basis weg (Cleanup läuft rückwärts)
	out, err := e.h.docStore().Get(e.ctx, e.pool, d.ID)
	e.must(err)
	return out
}

// d3BaseDef: Firmenvorlage mit gesperrtem Kopf/Fuß, Dokumentenkopf, Seitenaufbau und gesperrtem ersten Objekt.
func d3BaseDef() document.Definition {
	def := document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	def.HeadMode, def.FootMode = protocol.FrameOwn, protocol.FrameOwn
	def.Header.Style = document.HeaderCompact
	def.Locked = []string{document.LockHeader, document.LockMasters, document.LockPages}
	def.Pages[0].Body[0].Lock = true
	return def
}

func d3Canon(t *testing.T, d document.Definition) string {
	t.Helper()
	b, err := document.Canonical(stripFormIDs(d)) // der Designer vergibt Kennungen an freie Objekte; gedruckt ändert das nichts
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *d3Env) effective(doc *document.Document, rev int) document.Definition {
	e.t.Helper()
	def, err := e.h.docStore().EffectiveDef(e.ctx, e.pool, doc, e.stored(doc.ID, rev))
	e.must(err)
	return def
}

func d3Els(m map[string]any, key string) []any { v, _ := m[key].([]any); return v }
func d3Obj(v any) map[string]any               { m, _ := v.(map[string]any); return m }

func TestDesignInheritDerived(t *testing.T) {
	e := newD3Env(t)
	base := e.create("Firma U3", d3BaseDef(), document.KindProtocolMaintenance)
	e.release(base.ID, 1)
	dv := e.derive(base.ID)
	before := d3Canon(t, e.effective(dv, 1))

	boot := e.boot(e.editor, dv.ID)
	lock := d3Obj(boot["derived"])
	if lock == nil || lock["masters"] != true || lock["pages"] != true || lock["header"] != true {
		t.Fatalf("Sperrangaben fehlen: %+v", boot["derived"])
	}
	lockedID := d3Obj(d3Els(boot, "pages")[0].([]any)[0])["id"].(string)
	fixed := map[string]bool{}
	for _, v := range d3Els(lock, "fixed") {
		fixed[v.(string)] = true
	}
	if !fixed[lockedID] {
		t.Fatalf("das gesperrte Objekt ist nicht fest: %v", fixed)
	}

	// unverändert speichern: nichts weicht ab, die Ausgabe bleibt
	if code, res := e.save(e.editor, dv.ID, d3Body(boot)); code != 200 {
		t.Fatalf("unverändert speichern: %d %v", code, res)
	}
	rev := e.stored(dv.ID, 1)
	if !rev.Overlay.Empty() {
		t.Errorf("unverändert gespeichert, aber Abweichungen: %+v", rev.Overlay)
	}
	if got := d3Canon(t, e.effective(dv, 1)); got != before {
		t.Errorf("Ausgabe geändert:\n%s\n%s", before, got)
	}

	// handgebaute Anfragen gegen jeden gesperrten Teil
	boot = e.boot(e.editor, dv.ID)
	edited := e.stored(dv.ID, 1).EditedAt
	body0 := func(b map[string]any) []any { return d3Obj(d3Els(b, "pages")[0])["body"].([]any) }
	setBody0 := func(b map[string]any, l []any) { d3Obj(d3Els(b, "pages")[0])["body"] = l }
	master := func(b map[string]any) map[string]any { return d3Obj(d3Els(b, "masters")[0]) }
	attacks := map[string]func(map[string]any){
		"gesperrtes Objekt verschoben": func(b map[string]any) { d3Obj(body0(b)[0])["x"] = 33.0 },
		"gesperrtes Objekt entfernt":   func(b map[string]any) { setBody0(b, body0(b)[1:]) },
		"Sperre abgestreift und geändert": func(b map[string]any) {
			o := d3Obj(body0(b)[0])
			delete(o, "lock")
			o["w"] = 11.0
		},
		"Kennung gewechselt": func(b map[string]any) { d3Obj(body0(b)[0])["id"] = "neu1" },
		"eigenes Objekt gesperrt und Original entfernt": func(b map[string]any) {
			o := d3Copy(d3Obj(body0(b)[0]))
			o["id"], o["y"] = "neu2", 90.0
			setBody0(b, append(body0(b)[1:], o))
		},
		"Kopfobjekt geändert": func(b map[string]any) { d3Obj(master(b)["header"].([]any)[0])["x"] = 9.0 },
		"Fuß geleert":         func(b map[string]any) { master(b)["footer"] = []any{} },
		"Rand geändert":       func(b map[string]any) { master(b)["margin"] = 3.0 },
		"Kopf ohne Masterliste": func(b map[string]any) {
			delete(b, "masters")
			b["header"] = []any{}
		},
		"Dokumentenkopf": func(b map[string]any) { b["doc_header"] = "off" },
		"Kopfwahl":       func(b map[string]any) { b["head_mode"] = "none" },
		"Seite angehängt": func(b map[string]any) {
			b["pages"] = append(d3Els(b, "pages"), map[string]any{"body": []any{}, "master": "standard"})
		},
		"Seite auf neue Gestaltung": func(b map[string]any) {
			m := d3Copy(master(b))
			m["key"] = "master-2"
			b["masters"] = append(d3Els(b, "masters"), m)
			d3Obj(d3Els(b, "pages")[0])["master"] = "master-2"
		},
		"alle Seiten": func(b map[string]any) { b["all_pages"] = true },
	}
	for name, attack := range attacks {
		b := d3Body(boot)
		attack(b)
		code, res := e.save(e.editor, dv.ID, b)
		if code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %v (erwartet 422)", name, code, res)
		}
		if got := e.stored(dv.ID, 1).EditedAt; got == nil || !got.Equal(*edited) {
			t.Fatalf("%s: der Entwurf wurde verändert", name)
		}
	}

	// die Sperrliste lässt sich aus der Ableitung nicht aufheben
	b := d3Body(boot)
	b["locks"] = []any{}
	if code, res := e.save(e.editor, dv.ID, b); code != 200 {
		t.Fatalf("Sperrliste: %d %v", code, res)
	}
	if got := e.stored(dv.ID, 1).Def.Locked; len(got) != 3 {
		t.Errorf("Sperrliste verloren: %v", got)
	}

	// freies Objekt ändern geht; das gesperrte bleibt wörtlich
	boot = e.boot(e.editor, dv.ID)
	b = d3Body(boot)
	d3Obj(body0(b)[1])["text"] = "Eigener Text U3"
	if code, res := e.save(e.editor, dv.ID, b); code != 200 {
		t.Fatalf("freie Änderung: %d %v", code, res)
	}
	eff := e.effective(dv, 1)
	if !strings.Contains(d3Canon(t, eff), "Eigener Text U3") || e.stored(dv.ID, 1).Overlay.Empty() {
		t.Error("die freie Änderung fehlt")
	}
	found := false
	for _, el := range eff.Pages[0].Body {
		found = found || el.Lock && el.ID == ""
	}
	if !found {
		t.Errorf("das gesperrte Objekt ist nicht wörtlich geblieben: %+v", eff.Pages[0].Body)
	}

	// Rechte
	if code, _ := e.save(e.reader, dv.ID, d3Body(e.boot(e.editor, dv.ID))); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Errorf("ohne design.edit: %d", code)
	}

	// die Firmenvorlage hat inzwischen eine neue Fassung: die alte Seite speichert nicht
	b = d3Body(e.boot(e.editor, dv.ID))
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = e.h.docStore().NewRevision(e.ctx, tx, base.ID, "Änderung", document.Actor{ID: e.admin, Name: "A"})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	e.release(base.ID, 2)
	if code, res := e.save(e.editor, dv.ID, b); code != http.StatusConflict {
		t.Errorf("veraltete Firmenvorlage: %d %v", code, res)
	}
}

func TestDesignInheritCompany(t *testing.T) {
	e := newD3Env(t)
	def := d3BaseDef()
	def.Locked = []string{document.LockFormat}
	base := e.create("Firma U3c", def, document.KindProtocolMaintenance)
	e.release(base.ID, 1)
	dv := e.derive(base.ID)
	e.release(dv.ID, 1)
	before := d3Canon(t, e.effective(dv, 1))

	// die Firmenvorlage mit Sperren und Ableitung öffnet im Designer
	w := e.do(e.admin, http.MethodPost, "/design/d/"+base.ID+"/draft", url.Values{})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/design/d/"+base.ID+"/edit" {
		t.Fatalf("Entwurf: %d %.300s", w.Code, w.Body.String())
	}
	boot := e.boot(e.admin, base.ID)
	if boot["lockObjects"] != true || len(d3Els(boot, "lockTokens")) != 5 || boot["derived"] != nil {
		t.Fatalf("Sperrangaben der Firmenvorlage: %v %v", boot["lockObjects"], boot["lockTokens"])
	}
	if code, res := e.save(e.admin, base.ID, d3Body(boot)); code != 200 {
		t.Fatalf("unverändert: %d %v", code, res)
	}
	got := e.stored(base.ID, 2).Def
	if len(got.Locked) != 1 || !got.Pages[0].Body[0].Lock || got.Pages[0].Body[0].ID != "" {
		t.Fatalf("Sperre nicht wörtlich erhalten: %v %+v", got.Locked, got.Pages[0].Body[0])
	}
	e.release(base.ID, 2)
	d, err := e.h.docStore().Get(e.ctx, e.pool, dv.ID)
	e.must(err)
	if d.BaseReview || d3Canon(t, e.effective(d, 1)) != before {
		t.Errorf("unverändertes Speichern der Firmenvorlage ändert die Ableitung: %v %s", d.BaseReview, d.BaseReviewNote)
	}

	// Sperren setzen und aufheben (Teile und Objekte)
	e.do(e.admin, http.MethodPost, "/design/d/"+base.ID+"/draft", url.Values{})
	b := d3Body(e.boot(e.admin, base.ID))
	b["locks"] = []any{"masters", "pages"}
	second := d3Obj(d3Obj(d3Els(b, "pages")[0])["body"].([]any)[1])
	second["lock"] = true
	if code, res := e.save(e.admin, base.ID, b); code != 200 {
		t.Fatalf("Sperren setzen: %d %v", code, res)
	}
	got = e.stored(base.ID, 3).Def
	if len(got.Locked) != 2 || !got.Pages[0].Body[1].Lock || !got.Pages[0].Body[0].Lock {
		t.Errorf("Sperren: %v", got.Locked)
	}
	b = d3Body(e.boot(e.admin, base.ID))
	b["locks"] = []any{"gibtsnicht"}
	if code, _ := e.save(e.admin, base.ID, b); code != http.StatusUnprocessableEntity {
		t.Errorf("unbekannte Sperre: %d", code)
	}

	// ein eigenständiges Abteilungsdokument kann nichts sperren
	own := &document.Document{Kind: string(document.KindProtocolMaintenance), Name: "Eigen " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dep, OwnerID: e.editor}
	plain := document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(e.h.docStore().Create(e.ctx, tx, own, plain, document.Actor{ID: e.editor, Name: "E"}))
	e.must(tx.Commit(e.ctx))
	e.flowCleanup(own.ID)
	boot = e.boot(e.editor, own.ID)
	if boot["lockObjects"] == true || len(d3Els(boot, "lockTokens")) != 0 {
		t.Error("eigenständiges Dokument bietet Sperren an")
	}
	b = d3Body(boot)
	b["locks"] = []any{"masters"}
	d3Obj(d3Obj(d3Els(b, "pages")[0])["body"].([]any)[0])["lock"] = true
	if code, res := e.save(e.editor, own.ID, b); code != 200 {
		t.Fatalf("eigenständig: %d %v", code, res)
	}
	got = e.stored(own.ID, 1).Def
	if len(got.Locked) != 0 || got.Pages[0].Body[0].Lock {
		t.Errorf("Sperre aus handgebauter Anfrage übernommen: %v %v", got.Locked, got.Pages[0].Body[0].Lock)
	}
}

func TestDesignMastersSave(t *testing.T) {
	e := newD3Env(t)
	def := document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	def.HeadMode, def.FootMode = protocol.FrameOwn, protocol.FrameOwn
	second := def.Masters[0]
	second.Key, second.Margin = "master-2", 7
	def.Masters = append(def.Masters, second)
	def.Pages = append(def.Pages, document.Page{Master: "master-2", Body: []protocol.Element{{Type: protocol.ElText, Text: "Blatt zwei", W: 60, H: 6}}})
	def.AllPages = true
	doc := e.create("Zwei Gestaltungen", def, document.KindProtocolMaintenance)

	boot := e.boot(e.admin, doc.ID) // verschiedene Master je Seite öffnen jetzt im Designer
	if len(d3Els(boot, "masters")) != 2 || d3Els(boot, "pageMaster")[1] != "master-2" || d3Obj(boot["firmenkopf"])["key"] != "firmenkopf" {
		t.Fatalf("Gestaltungen im Datenblock: %v %v", boot["pageMaster"], boot["firmenkopf"])
	}
	if code, res := e.save(e.admin, doc.ID, d3Body(boot)); code != 200 {
		t.Fatalf("unverändert: %d %v", code, res)
	}
	got := e.stored(doc.ID, 1).Def
	if len(got.Masters) != 2 || got.Masters[1].Margin != 7 || got.Pages[1].Master != "master-2" || got.Pages[0].Master != "standard" {
		t.Fatalf("Gestaltungen verändert: %+v", got.Pages)
	}
	// Gestaltung kopieren, Kopf ändern, Seite zuordnen
	b := d3Body(e.boot(e.admin, doc.ID))
	m3 := d3Copy(d3Obj(d3Els(b, "masters")[1]))
	m3["key"], m3["from"], m3["header"] = "master-3", "master-2", []any{map[string]any{"type": "text", "text": "Kopf drei", "x": 0, "y": 0, "w": 60, "h": 5}}
	b["masters"] = append(d3Els(b, "masters"), m3)
	d3Obj(d3Els(b, "pages")[1])["master"] = "master-3"
	if code, res := e.save(e.admin, doc.ID, b); code != 200 {
		t.Fatalf("kopieren: %d %v", code, res)
	}
	got = e.stored(doc.ID, 1).Def
	if len(got.Masters) != 3 || got.Pages[1].Master != "master-3" || got.Masters[2].Header[0].Text != "Kopf drei" {
		t.Fatalf("Kopie fehlt: %+v", got.Masters)
	}
	// entfernen
	b = d3Body(e.boot(e.admin, doc.ID))
	b["masters"] = d3Els(b, "masters")[:1]
	d3Obj(d3Els(b, "pages")[1])["master"] = "standard"
	if code, res := e.save(e.admin, doc.ID, b); code != 200 {
		t.Fatalf("entfernen: %d %v", code, res)
	}
	if got = e.stored(doc.ID, 1).Def; len(got.Masters) != 1 || got.Pages[1].Master != "standard" {
		t.Fatalf("nicht entfernt: %+v", got.Masters)
	}
	for name, attack := range map[string]func(map[string]any){
		"unbekannte Gestaltung": func(b map[string]any) { d3Obj(d3Els(b, "pages")[0])["master"] = "weg" },
		"doppelter Schlüssel":   func(b map[string]any) { b["masters"] = append(d3Els(b, "masters"), d3Els(b, "masters")[0]) },
		"keine Gestaltung":      func(b map[string]any) { b["masters"] = []any{} },
		"leerer Schlüssel":      func(b map[string]any) { d3Obj(d3Els(b, "masters")[0])["key"] = "" },
	} {
		b := d3Body(e.boot(e.admin, doc.ID))
		attack(b)
		if code, res := e.save(e.admin, doc.ID, b); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %v", name, code, res)
		}
	}
}

func TestDesignInheritWorkplace(t *testing.T) {
	e := newD3Env(t)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{e.admin, e.editor})
	base := e.create("Firma U3w", d3BaseDef(), document.KindProtocolMaintenance)
	page := func(uid, id string) string {
		w := e.do(uid, http.MethodGet, "/design?art="+string(document.KindProtocolMaintenance)+"&doc="+id, nil)
		if w.Code != 200 {
			t.Fatalf("Arbeitsplatz: %d", w.Code)
		}
		return w.Body.String()
	}
	derive := `action="/documents/` + base.ID + `/derive"`
	if strings.Contains(page(e.editor, base.ID), derive) {
		t.Error("„Ableiten“ ohne freigegebene Revision")
	}
	e.release(base.ID, 1)
	if !strings.Contains(page(e.editor, base.ID), derive) {
		t.Fatal("kein „Ableiten“ im Arbeitsplatz")
	}

	w := e.do(e.editor, http.MethodPost, "/documents/"+base.ID+"/derive", url.Values{"back": {"design"}, "name": {"Aus Designer " + e.sfx}, "bereich": {"department"}, "abteilung": {e.dep}})
	u, err := url.Parse(w.Header().Get("Location"))
	e.must(err)
	id := u.Query().Get("doc")
	if w.Code != http.StatusSeeOther || u.Path != "/design" || id == "" || id == base.ID || u.Query().Get("msg") == "" {
		t.Fatalf("ableiten: %d %s", w.Code, w.Header().Get("Location"))
	}
	e.flowCleanup(id)
	other := e.dept("U3x ")
	w = e.do(e.editor, http.MethodPost, "/documents/"+base.ID+"/derive", url.Values{"back": {"design"}, "name": {"Fremd"}, "bereich": {"department"}, "abteilung": {other}})
	if u, _ := url.Parse(w.Header().Get("Location")); w.Code != http.StatusSeeOther || u.Path != "/design" || u.Query().Get("err") == "" || u.Query().Get("doc") != base.ID {
		t.Errorf("fremde Abteilung: %d %s", w.Code, w.Header().Get("Location"))
	}
	html := page(e.editor, id)
	for _, want := range []string{"Ableitung der Firmenvorlage", "Seitenaufbau", `href="/documents/` + id + `"`} {
		if !strings.Contains(html, want) {
			t.Errorf("Übersicht der Ableitung ohne %q", want)
		}
	}
	// „Erneut prüfen“ bei geänderter Firmenvorlage
	e.exec(`UPDATE documents SET base_review = true, base_review_note = 'Bitte prüfen U3' WHERE id = $1::uuid`, id)
	if html := page(e.editor, id); !strings.Contains(html, `action="/documents/`+id+`/base-check"`) || !strings.Contains(html, "Bitte prüfen U3") {
		t.Error("Hinweis oder „Erneut prüfen“ fehlt")
	}
	w = e.do(e.editor, http.MethodPost, "/documents/"+id+"/base-check", url.Values{"back": {"design"}})
	if u, _ := url.Parse(w.Header().Get("Location")); w.Code != http.StatusSeeOther || u.Path != "/design" || u.Query().Get("msg") == "" {
		t.Errorf("prüfen: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// newBaseRev gibt eine neue Revision der Firmenvorlage frei.
func (e *d3Env) newBaseRev(baseID string, rev int, change func(*document.Definition)) {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	r, err := e.h.docStore().NewRevision(e.ctx, tx, baseID, "Änderung", document.Actor{ID: e.admin, Name: "A"})
	e.must(err)
	def := r.Def
	change(&def)
	e.must(e.h.docStore().SaveDraft(e.ctx, tx, r.ID, def, "Änderung", r.EditedAt, document.Actor{ID: e.admin, Name: "A"}))
	e.must(tx.Commit(e.ctx))
	e.release(baseID, rev)
}

// Die Seite lädt nach dem Speichern nicht neu: Das zweite Speichern kommt mit denselben Kennungen.
func TestDesignInheritSaveTwice(t *testing.T) {
	e := newD3Env(t)
	def := d3BaseDef()
	def.Locked = nil
	def.Pages[0].Body[2].Lock = true
	base := e.create("Firma U3z", def, document.KindProtocolMaintenance)
	e.release(base.ID, 1)
	dv := e.derive(base.ID)
	body0 := func(b map[string]any) []any { return d3Obj(d3Els(b, "pages")[0])["body"].([]any) }
	twice := func(uid, id string, rev int) {
		t.Helper()
		b := d3Body(e.boot(uid, id))
		l := body0(b)
		d3Obj(d3Els(b, "pages")[0])["body"] = append([]any{l[0]}, l[2:]...) // das freie Objekt dazwischen löschen
		for i := 1; i <= 3; i++ {
			code, res := e.save(uid, id, b)
			if code != 200 {
				t.Fatalf("%d. Speichern: %d %v", i, code, res)
			}
			b["edited"] = res["edited"]
			got := e.stored(id, rev).Def.Pages[0].Body
			if len(got) != len(l)-1 || keepJSON(got[0]) != keepJSON(def.Pages[0].Body[0]) || keepJSON(got[1]) != keepJSON(def.Pages[0].Body[2]) {
				t.Fatalf("%d. Speichern: gesperrte Objekte nicht wörtlich: %s", i, keepJSON(got[:2]))
			}
		}
	}
	twice(e.editor, dv.ID, 1)
	for _, el := range e.stored(dv.ID, 1).Overlay.Pages[0].Body {
		if el.ID != "" {
			t.Errorf("ungewollte Abweichung in der Ableitung: %s", keepJSON(el))
		}
	}
	e.release(dv.ID, 1)
	e.do(e.admin, http.MethodPost, "/design/d/"+base.ID+"/draft", url.Values{})
	twice(e.admin, base.ID, 2)
	e.release(base.ID, 2)
	d, err := e.h.docStore().Get(e.ctx, e.pool, dv.ID)
	e.must(err)
	if d.BaseReview {
		t.Errorf("Ableitung steht auf „bitte prüfen“: %s", d.BaseReviewNote)
	}
}

// Wird die Firmenvorlage freigegeben, während die Zeichenfläche einer Ableitung geöffnet wird, passen Inhalt und Revision zusammen.
func TestDesignInheritBaseRevMatchesContent(t *testing.T) {
	e := newD3Env(t)
	base := e.create("Firma U3r", d3BaseDef(), document.KindProtocolMaintenance)
	e.release(base.ID, 1)
	dv := e.derive(base.ID)
	boot := map[string]any{}
	e.rt.Get("/zwischen/{id}", func(w http.ResponseWriter, r *http.Request) {
		doc, rev, ok := e.h.designDocDoc(w, r, false)
		if !ok {
			t.Fatal("öffnen")
		}
		e.newBaseRev(base.ID, 2, func(d *document.Definition) { d.Pages[0].Body[1].Text = "Neu von der Firma" })
		e.h.designFrameBoot(r, boot, doc, rev.Def, rev.BaseRev)
	})
	b := d3Body(e.boot(e.editor, dv.ID))
	e.do(e.editor, http.MethodGet, "/zwischen/"+dv.ID, nil)
	if boot["baseRev"] != 1 {
		t.Errorf("alter Inhalt mit Revision %v", boot["baseRev"])
	}
	b["base_rev"] = boot["baseRev"]
	if code, res := e.save(e.editor, dv.ID, b); code != http.StatusConflict {
		t.Errorf("alter Inhalt gespeichert: %d %v", code, res)
	}
	if !e.stored(dv.ID, 1).Overlay.Empty() {
		t.Error("die Änderung der Firma wurde zur Abweichung")
	}
	if !e.h.designBaseMoved(e.ctx, e.pool, dv, 1) || e.h.designBaseMoved(e.ctx, e.pool, dv, 2) {
		t.Error("Prüfung beim Speichern")
	}
	// Solange gespeichert wird, kann die Firmenvorlage nicht freigegeben werden (die Freigabe ändert ihre Zeile).
	save, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer save.Rollback(e.ctx) //nolint:errcheck
	if err := e.h.docStore().LockBase(e.ctx, save, dv.ID); err != nil {
		t.Fatal(err)
	}
	release, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release.Rollback(e.ctx) //nolint:errcheck
	if _, err := release.Exec(e.ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
		t.Fatal(err)
	}
	if _, err := release.Exec(e.ctx, `UPDATE documents SET updated_at = now() WHERE id = $1::uuid`, dv.BaseID); err == nil {
		t.Error("Firmenvorlage ließ sich während des Speicherns ändern")
	}
}
