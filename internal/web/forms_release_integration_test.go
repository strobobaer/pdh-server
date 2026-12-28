//go:build integration

// Formulare im Designer freigeben (0.82.476): der ganze Weg hinter der Rechteschranke, die Einstellung zum
// Vier-Augen-Prinzip und „Freigeben“ direkt aus dem Entwurf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "FormsRelease" ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

type frEnv struct {
	*protoEnv
	rt *chi.Mux
}

func newFrEnv(t *testing.T) *frEnv {
	e := &frEnv{protoEnv: newProtoEnv(t)}
	e.must(os.Chdir(e.cwd + "/../.."))
	rt := chi.NewRouter()
	rt.Use(e.h.PermissionGateMiddleware)
	rt.Get("/design", e.h.DesignWorkplace)
	rt.Get("/design/d/{id}/edit", e.h.DesignEdit)
	rt.Post("/design/d/{id}/doc-save", e.h.DesignDocSave)
	rt.Get("/documents/settings", e.h.DocumentSettings)
	rt.Post("/documents/settings", e.h.DocumentSettings)
	rt.Get("/documents/{id}", e.h.DocumentDetail)
	rt.Post("/documents/{id}/publish", e.h.DocumentPublish)
	rt.Post("/documents/{id}/revisions/{rev}/submit", e.h.DocumentSubmit)
	rt.Post("/documents/{id}/revisions/{rev}/return", e.h.DocumentReturn)
	rt.Post("/documents/{id}/revisions/{rev}/release", e.h.DocumentRelease)
	rt.Post("/documents/{id}/revisions/{rev}/submit-release", e.h.DocumentSubmitRelease)
	e.rt = rt
	return e
}

func (e *frEnv) do(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
	r := e.req(uid, method, target, form)
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: adminGateToken(e.h, uid, string(getUser(r).Role))})
	w := httptest.NewRecorder()
	e.rt.ServeHTTP(w, r)
	return w
}

// only: nur diese Personen sind aktiv, damit niemand sonst als zweite Person zählt.
func (e *frEnv) only(uids ...string) {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT id::text FROM users WHERE active AND id <> ALL($1::uuid[])`, uids)
	e.must(err)
	var others []string
	for rows.Next() {
		var id string
		e.must(rows.Scan(&id))
		others = append(others, id)
	}
	rows.Close()
	e.exec(`UPDATE users SET active = false WHERE id = ANY($1::uuid[])`, others)
	e.t.Cleanup(func() { e.exec(`UPDATE users SET active = true WHERE id = ANY($1::uuid[])`, others) })
}

func (e *frEnv) newDoc(kind document.Kind, scope, dept, owner string) *document.Document {
	e.t.Helper()
	def, ok := document.StartDefinition(kind)
	if !ok {
		e.t.Fatalf("%s: keine mitgelieferte Fassung", kind)
	}
	d := &document.Document{Kind: string(kind), Name: "Freigabe " + e.sfx, Scope: scope, DepartmentID: dept, OwnerID: owner}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	e.must(e.h.docStore().Create(e.ctx, tx, d, def, document.Actor{ID: owner, Name: "T"}))
	e.must(tx.Commit(e.ctx))
	e.flowCleanup(d.ID)
	return d
}

func frOK(t *testing.T, step string, w *httptest.ResponseRecorder) {
	t.Helper()
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || strings.Contains(loc, "err=") {
		i := strings.Index(w.Body.String(), `role="alert"`)
		t.Fatalf("%s: %d %s %.300s", step, w.Code, loc, w.Body.String()[max(i, 0):])
	}
}

// Einreichen → Freigeben hinter der echten Rechteschranke, je Geltungsbereich.
func TestFormsReleasePathThroughGate(t *testing.T) {
	e := newFrEnv(t)
	dept := e.dept("Weg ")
	author, second := e.person("fga", "", flowPerms()...), e.person("fgb", "", flowPerms()...)
	local := e.person("fgl", dept)
	for _, p := range flowPerms() {
		e.grant(local, p, dept, true)
	}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{author, second, local})
	e.warm()
	for _, c := range []struct {
		name, scope, dept, by, releaser string
		kind                            document.Kind
	}{
		{"Firma", document.ScopeCompany, "", author, second, document.KindFormWork},
		{"Abteilung, eigene Fassung", document.ScopeDepartment, dept, local, local, document.KindFormWork},
		{"persönlich, eigene Fassung", document.ScopePersonal, "", author, author, document.KindFormWork},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := e.newDoc(c.kind, c.scope, c.dept, c.by)
			base := "/documents/" + d.ID + "/revisions/1/"
			frOK(t, "einreichen", e.do(c.by, "POST", base+"submit", url.Values{}))
			page := e.do(c.releaser, "GET", "/documents/"+d.ID, nil).Body.String()
			if !strings.Contains(page, base+"release") {
				t.Error("Dokumentseite: „Freigeben“ fehlt")
			}
			wp := e.do(c.releaser, "GET", designLink(d.Kind, d.ID), nil).Body.String()
			if !strings.Contains(wp, `id="dw-release"`) || !strings.Contains(wp, `data-ribbon-action="form-submit" data-ribbon-arg="dw-release"`) {
				t.Error("Arbeitsplatz oder Menüband: „Freigeben“ fehlt")
			}
			frOK(t, "freigeben", e.do(c.releaser, "POST", base+"release", url.Values{"back": {"design"}, "fp": {e.revFP(d.ID, 1)}}))
			if got := e.revState(d.ID, 1); got != document.StateReleased {
				t.Errorf("Zustand %q", got)
			}
		})
	}
}

var frStampRe = regexp.MustCompile(`name="stand" value="([0-9a-f]*)"`)

// stamp: der Stand, den die Übersicht im Arbeitsplatz mitschickt ("" = keine Taste „Freigeben“).
func (e *frEnv) stamp(uid string, d *document.Document) string {
	e.t.Helper()
	w := e.do(uid, "GET", designLink(d.Kind, d.ID), nil)
	if w.Code != http.StatusOK {
		e.t.Fatalf("Arbeitsplatz: %d", w.Code)
	}
	if m := frStampRe.FindStringSubmatch(w.Body.String()); m != nil {
		return m[1]
	}
	return ""
}

func (e *frEnv) direct(uid string, d *document.Document, stamp string) *httptest.ResponseRecorder {
	return e.do(uid, "POST", "/documents/"+d.ID+"/revisions/1/submit-release", url.Values{"back": {"design"}, "stand": {stamp}})
}

// refused: abgelehnt mit einem Grund, und der Entwurf ist noch genau derselbe.
func (e *frEnv) refused(step, uid string, d *document.Document, stamp, want string) {
	e.t.Helper()
	row := func() string {
		return e.id(`SELECT md5(r::text) FROM document_revisions r WHERE document_id = $1::uuid AND rev = 1`, d.ID)
	}
	before := row()
	w := e.direct(uid, d, stamp)
	msg := w.Body.String()
	if u, err := url.Parse(w.Header().Get("Location")); err == nil && u.Query().Get("err") != "" {
		msg = u.Query().Get("err")
	}
	if !strings.Contains(msg, want) {
		e.t.Errorf("%s: %d %q, erwartet %q", step, w.Code, msg, want)
	}
	if row() != before {
		e.t.Errorf("%s: der Entwurf wurde verändert", step)
	}
}

func (e *frEnv) selfReleased(d *document.Document) bool {
	return e.id(`SELECT self_released::text FROM document_revisions WHERE document_id = $1::uuid AND rev = 1`, d.ID) == "true"
}

func (e *frEnv) selfNotes(d *document.Document) int {
	return e.count(`SELECT count(*) FROM chat_messages WHERE body LIKE 'Selbstfreigabe:%' || $1 || '%'`, d.Number)
}

// frPeople: zwei mit allen Rechten, eine Formular-Administratorin; alle im neuen Rahmen, sonst ist niemand aktiv.
func (e *frEnv) frPeople() (author, second, admin string) {
	author, second = e.person("fxa", "", flowPerms()...), e.person("fxb", "", flowPerms()...)
	admin = e.person("fxc", "", "forms.view", "forms.create", "forms.admin")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{author, second, admin})
	e.only(author, second, admin, pdhSystemUserID)
	e.warm()
	return
}

func TestFormsReleaseFourEyesSwitch(t *testing.T) {
	e := newFrEnv(t)
	author, second, _ := e.frPeople()
	d := e.newDoc(document.KindFormWork, document.ScopeCompany, "", author)
	base := "/documents/" + d.ID + "/revisions/1/"
	frOK(t, "einreichen", e.do(author, "POST", base+"submit", url.Values{}))
	get := func(uid string) (string, bool) {
		doc, err := e.h.docStore().Get(e.ctx, e.pool, d.ID)
		e.must(err)
		rev, err := e.h.docStore().Revision(e.ctx, e.pool, d.ID, 1)
		e.must(err)
		return e.h.releaseDenied(e.req(uid, "GET", "/", nil), doc, rev)
	}
	// Vorgabe (kein Wert): an, mit Grund und Ausweg
	if why, _ := get(author); why != msgFourEyes {
		t.Errorf("Vorgabe: %q", why)
	}
	if why, self := get(second); why != "" || self {
		t.Errorf("zweite Person: %q %v", why, self)
	}
	page := e.do(author, "GET", "/documents/"+d.ID, nil).Body.String()
	for _, want := range []string{"Revision 1 wartet noch auf Freigabe.", "Du kannst sie nicht freigeben:", "Vier-Augen-Prinzip"} {
		if !strings.Contains(page, want) {
			t.Errorf("Dokumentseite: %q fehlt", want)
		}
	}
	// Lesefehler: an
	broken, cancel := context.WithCancel(e.ctx)
	cancel()
	e.setting(settingFourEyes, "0")
	if !e.h.formsFourEyes(broken) {
		t.Error("Lesefehler muss als eingeschaltet gelten")
	}
	// aus: die eigene Revision geht und wird vermerkt und gemeldet
	if why, self := get(author); why != "" || !self {
		t.Errorf("aus: %q %v", why, self)
	}
	frOK(t, "selbst freigeben", e.do(author, "POST", base+"release", url.Values{"fp": {e.revFP(d.ID, 1)}}))
	if !e.selfReleased(d) || e.selfNotes(d) != 1 {
		t.Errorf("Selbstfreigabe: vermerkt %v, Meldungen %d", e.selfReleased(d), e.selfNotes(d))
	}
	if n := e.count(`SELECT count(*) FROM chat_messages WHERE body LIKE '%' || $1 || ' Revision 1 freigegeben. Das Vier-Augen-Prinzip ist ausgeschaltet.'`, d.Number); n != 1 {
		t.Errorf("Meldung nennt den Grund nicht (%d)", n)
	}
}

func TestFormsReleaseSettingSave(t *testing.T) {
	e := newFrEnv(t)
	author, _, admin := e.frPeople()
	e.setting(settingFourEyes, "1") // räumt am Ende auf
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingFourEyes)
	keep := map[string]string{}
	rows, err := e.pool.Query(e.ctx, `SELECT key, value FROM app_settings WHERE key LIKE 'forms.%'`)
	e.must(err)
	for rows.Next() {
		var k, v string
		e.must(rows.Scan(&k, &v))
		keep[k] = v
	}
	rows.Close()
	t.Cleanup(func() {
		e.exec(`DELETE FROM app_settings WHERE key LIKE 'forms.fallback%' OR key = 'forms.fill.enabled'`)
		for k, v := range keep {
			e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, k, v)
		}
		e.exec(`DELETE FROM record_history WHERE ref_type = $1 AND created_by = ANY($2::uuid[])`, formsSettingsRef, []string{author, admin})
	})
	log := func() int {
		return e.count(`SELECT count(*) FROM record_history WHERE ref_type = $1 AND created_by = $2::uuid`, formsSettingsRef, admin)
	}
	post := func(uid string, f url.Values) int {
		f.Set("muster", document.NumberPattern(e.ctx, e.pool))
		return e.do(uid, "POST", "/documents/settings", f).Code
	}
	if body := e.do(admin, "GET", "/documents/settings", nil).Body.String(); !strings.Contains(body, `name="four_eyes" value="1" checked`) {
		t.Error("Vorgabe: der Schalter muss an sein")
	}
	// altes Formular ohne das Kennfeld ändert nichts
	if post(admin, url.Values{}) != http.StatusOK || !e.h.formsFourEyes(e.ctx) || log() != 0 {
		t.Error("ein Formular ohne den Schalter hat ihn geändert")
	}
	if c := post(author, url.Values{"four_eyes_form": {"an"}}); c != http.StatusForbidden || !e.h.formsFourEyes(e.ctx) {
		t.Errorf("ohne Formular-Administrator: %d", c)
	}
	if post(admin, url.Values{"four_eyes_form": {"an"}}) != http.StatusOK || e.h.formsFourEyes(e.ctx) || log() != 1 {
		t.Errorf("ausschalten: an %v, Verlauf %d", e.h.formsFourEyes(e.ctx), log())
	}
	if post(admin, url.Values{"four_eyes_form": {"an"}}) != http.StatusOK || log() != 1 {
		t.Error("unverändert gespeichert, aber vermerkt")
	}
	if post(admin, url.Values{}) != http.StatusOK || e.h.formsFourEyes(e.ctx) {
		t.Error("ein altes Formular hat den Schalter eingeschaltet")
	}
	body := e.do(admin, "GET", "/documents/settings", nil).Body.String()
	if strings.Contains(body, `name="four_eyes" value="1" checked`) || !strings.Contains(body, "Zuletzt geändert:") {
		t.Error("Seite zeigt den Stand oder die letzte Änderung nicht")
	}
	if post(admin, url.Values{"four_eyes_form": {"aus"}, "four_eyes": {"1"}}) != http.StatusOK || !e.h.formsFourEyes(e.ctx) || log() != 2 {
		t.Error("einschalten")
	}
	// Seite noch mit „aus“ geladen, nur etwas anderes gespeichert: das Einschalten bleibt
	if post(admin, url.Values{"four_eyes_form": {"aus"}}) != http.StatusOK || !e.h.formsFourEyes(e.ctx) || log() != 2 {
		t.Error("eine veraltete Seite hat das Vier-Augen-Prinzip ausgeschaltet")
	}
}

func TestFormsReleaseDirect(t *testing.T) {
	e := newFrEnv(t)
	author, second, _ := e.frPeople()
	noRelease := e.person("fxn", "", "design.view", "design.edit", "forms.view", "forms.create")
	noSubmit := e.person("fxs", "", "design.view", "forms.view", "forms.release")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{noRelease, noSubmit})
	e.warm()
	e.setting(settingFourEyes, "0")
	d := e.newDoc(document.KindFormWork, document.ScopeCompany, "", author)
	stand := e.stamp(author, d)
	if len(stand) != 64 {
		t.Fatalf("Taste oder Stand fehlt: %q", stand)
	}
	e.refused("ohne Stand", author, d, "", "Der Entwurf hat sich seit dem Öffnen")
	e.refused("falscher Stand", author, d, strings.Repeat("0", 64), "Der Entwurf hat sich seit dem Öffnen")
	for name, uid := range map[string]string{"ohne Freigaberecht": noRelease, "ohne Recht zum Einreichen": noSubmit} {
		if e.stamp(uid, d) != "" {
			t.Errorf("%s: Taste darf nicht da sein", name)
		}
	}
	e.refused("ohne Freigaberecht", noRelease, d, stand, "Berechtigung")
	e.refused("ohne Recht zum Einreichen", noSubmit, d, stand, "Formulare erstellen")
	// Vier-Augen an: gesperrt mit Ausweg, auch bei einer fremden Fassung (wer einreicht, ist beteiligt)
	e.setting(settingFourEyes, "1")
	e.refused("Vier-Augen, eigene Fassung", author, d, stand, "Vier-Augen-Prinzip")
	e.refused("Vier-Augen, fremde Fassung", second, d, stand, "Vier-Augen-Prinzip")
	if e.stamp(author, d) != "" {
		t.Error("Vier-Augen: Taste muss grau sein")
	}
	e.setting(settingFourEyes, "0")
	// zwischendurch speichert jemand anderes
	rev, err := e.h.docStore().Revision(e.ctx, e.pool, d.ID, 1)
	e.must(err)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(e.h.docStore().SaveDraft(e.ctx, tx, rev.ID, rev.Def, "", nil, document.Actor{ID: second, Name: "Z"}))
	e.must(tx.Commit(e.ctx))
	e.refused("veralteter Stand", author, d, stand, "Der Entwurf hat sich seit dem Öffnen")

	stand = e.stamp(author, d)
	// doppelt abgesendet: genau eine Freigabe, eine Meldung
	res := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { res <- e.direct(author, d, stand) }()
	}
	okN := 0
	for range 2 {
		if w := <-res; strings.Contains(w.Header().Get("Location"), "msg=") {
			okN++
		}
	}
	if okN != 1 || e.revState(d.ID, 1) != document.StateReleased || !e.selfReleased(d) || e.selfNotes(d) != 1 {
		t.Errorf("doppelt: %d Erfolge, Zustand %s, selbst %v, Meldungen %d", okN, e.revState(d.ID, 1), e.selfReleased(d), e.selfNotes(d))
	}
	if n := e.count(`SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND submitted_by = $2::uuid AND released_by = $2::uuid
		AND fingerprint IS NOT NULL`, d.ID, author); n != 1 {
		t.Error("Einreichen und Freigeben sind nicht vermerkt")
	}
}

// Ungültige Vorlage: nichts wird eingereicht.
func TestFormsReleaseDirectInvalidRollsBack(t *testing.T) {
	e := newFrEnv(t)
	author, _, _ := e.frPeople()
	e.setting(settingFourEyes, "0")
	d := e.newDoc(document.KindFormWork, document.ScopeCompany, "", author)
	e.exec(`UPDATE document_revisions SET definition = jsonb_set(definition, '{pages}', '[]') WHERE document_id = $1::uuid`, d.ID)
	e.refused("ungültig", author, d, e.stamp(author, d), "Die Revision hat Fehler")
}

// Nur eine Person mit dem Recht: bei eingeschaltetem Prinzip geht die Selbstfreigabe wie bisher, auch in einem Schritt.
// Ein persönliches Dokument und ein Abteilungsdokument ohne Archivpflicht brauchen keine zweite Person.
func TestFormsReleaseDirectScopes(t *testing.T) {
	e := newFrEnv(t)
	author, second, admin := e.frPeople()
	e.grant(author, "forms.admin", "", true)
	e.warm()
	dept := e.dept("Direkt ")
	for _, c := range []struct {
		name, scope, dept string
		kind              document.Kind
		locked, self      bool // gesperrt, solange es eine zweite Person gibt; danach Selbstfreigabe
	}{
		{"Abteilung", document.ScopeDepartment, dept, document.KindFormWork, false, false},
		{"persönlich", document.ScopePersonal, "", document.KindFormWork, false, false},
		{"Prüfprotokoll der Abteilung", document.ScopeDepartment, dept, document.KindFormInspection, true, true},
		{"Firma", document.ScopeCompany, "", document.KindFormWork, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := e.newDoc(c.kind, c.scope, c.dept, author)
			if got := e.stamp(author, d) == ""; got != c.locked {
				t.Fatalf("gesperrt %v, erwartet %v", got, c.locked)
			}
			if c.locked {
				// allein: niemand sonst darf freigeben; die Meldung geht dann an die eigene Person als Formular-Administrator
				others := []string{second, admin}
				e.exec(`UPDATE users SET active = false WHERE id = ANY($1::uuid[])`, others)
				defer e.exec(`UPDATE users SET active = true WHERE id = ANY($1::uuid[])`, others)
			}
			frOK(t, "freigeben", e.direct(author, d, e.stamp(author, d)))
			if e.revState(d.ID, 1) != document.StateReleased || e.selfReleased(d) != c.self {
				t.Errorf("Zustand %s, selbst %v", e.revState(d.ID, 1), e.selfReleased(d))
			}
			if n := e.selfNotes(d); (n == 1) != c.self {
				t.Errorf("Meldungen %d", n)
			}
		})
	}
}

// Firmenkopf: „Firmenkopf gestalten“ zum Einreichen und „Formulare freigeben“ zum Freigeben – beides ist nötig.
func TestFormsReleaseDirectLetterhead(t *testing.T) {
	e := newFrEnv(t)
	e.must(document.EnsureLetterheadDocuments(e.ctx, e.h.docStore(), time.Now().AddDate(0, 0, -2)))
	both := e.person("flh", "", "design.view", "forms.view", "forms.release", "forms.letterhead")
	only := e.person("flo", "", flowPerms()...)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{both, only})
	e.warm()
	e.setting(settingFourEyes, "0")
	doc, _, err := e.h.docStore().Effective(e.ctx, e.pool, document.KindLetterheadPortrait)
	e.must(err)
	if doc.OpenRev > 0 {
		t.Skip("Firmenkopf hat schon einen Entwurf")
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	rev, err := e.h.docStore().NewRevision(e.ctx, tx, doc.ID, "Test", document.Actor{ID: both, Name: "K"})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	path := "/documents/" + doc.ID + "/revisions/" + strconv.Itoa(rev.Rev) + "/submit-release"
	if e.stamp(only, doc) != "" {
		t.Error("ohne „Firmenkopf gestalten“ keine Taste")
	}
	stand := e.stamp(both, doc)
	w := e.do(only, "POST", path, url.Values{"back": {"design"}, "stand": {stand}})
	if !strings.Contains(w.Header().Get("Location"), "err=") || e.revState(doc.ID, rev.Rev) != document.StateDraft {
		t.Errorf("ohne „Firmenkopf gestalten“: %d %s", w.Code, w.Header().Get("Location"))
	}
	frOK(t, "freigeben", e.do(both, "POST", path, url.Values{"back": {"design"}, "stand": {stand}}))
	if e.revState(doc.ID, rev.Rev) != document.StateReleased {
		t.Error("nicht freigegeben")
	}
}

// Ableitung: Ändert die Firmenvorlage nach dem Öffnen die wirksame Fassung, wird nichts freigegeben – obwohl niemand den
// Entwurf bearbeitet hat. Danach gilt die neu zusammengesetzte Fassung.
func TestFormsReleaseDirectDerived(t *testing.T) {
	d3 := newD3Env(t)
	e := &frEnv{protoEnv: d3.protoEnv}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, d3.editor)
	e.grant(d3.editor, "forms.release", d3.dep, true)
	e.warm()
	e.setting(settingFourEyes, "0")
	d3.rt.Post("/documents/{id}/revisions/{rev}/submit-release", e.h.DocumentSubmitRelease)
	e.rt = d3.rt
	base := d3.create("Basis", d3BaseDef(), document.KindProtocolMaintenance)
	d3.release(base.ID, 1)
	d := d3.derive(base.ID)
	stand := e.stamp(d3.editor, d)
	boot := d3.boot(d3.editor, d.ID)
	if stand == "" || boot["stamp"] != stand {
		t.Fatalf("Stand Übersicht %q, Zeichenfläche %v", stand, boot["stamp"])
	}
	margin := 0.0
	d3.newBaseRev(base.ID, 2, func(def *document.Definition) {
		def.Masters[0].Margin--
		margin = def.Masters[0].Margin
	})
	e.refused("Basis geändert", d3.editor, d, stand, "Der Entwurf hat sich seit dem Öffnen")
	frOK(t, "freigeben", e.direct(d3.editor, d, e.stamp(d3.editor, d)))
	got := d3.stored(d.ID, 1)
	if got.State != document.StateReleased || got.Def.Masters[0].Margin != margin {
		t.Errorf("Zustand %s, Rand %v statt %v", got.State, got.Def.Masters[0].Margin, margin)
	}
}

// Die Zeichenfläche bekommt den Stand beim Öffnen und nach jedem Speichern neu.
func TestFormsReleaseCanvasStamp(t *testing.T) {
	d3 := newD3Env(t)
	e := &frEnv{protoEnv: d3.protoEnv}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, d3.admin)
	e.warm()
	e.setting(settingFourEyes, "0")
	d3.rt.Post("/documents/{id}/revisions/{rev}/submit-release", e.h.DocumentSubmitRelease)
	e.rt = d3.rt
	d := d3.create("Fläche", d3BaseDef(), document.KindProtocolMaintenance)
	page := e.do(d3.admin, "GET", "/design/d/"+d.ID+"/edit", nil).Body.String()
	if !strings.Contains(page, `data-ribbon-action="design-cmd" data-ribbon-arg="release"`) {
		t.Error("Menüband der Zeichenfläche: „Freigeben“ fehlt")
	}
	b := d3.boot(d3.admin, d.ID)
	first, _ := b["stamp"].(string)
	body := d3Body(b)
	body["note"] = "x"
	code, res := d3.save(d3.admin, d.ID, body)
	next, _ := res["stamp"].(string)
	if code != http.StatusOK || len(next) != 64 || next == first {
		t.Fatalf("Speichern: %d %v (vorher %s)", code, res, first)
	}
	e.refused("Stand vor dem Speichern", d3.admin, d, first, "Der Entwurf hat sich seit dem Öffnen")
	frOK(t, "freigeben", e.direct(d3.admin, d, next))
}

// „Veröffentlichen“ gibt keine Revision frei und sagt das – vorher und in der Meldung danach.
func TestFormsReleasePublishSaysNo(t *testing.T) {
	e := newFrEnv(t)
	author, second, admin := e.frPeople()
	d := e.newDoc(document.KindFormWork, document.ScopeCompany, "", author)
	base := "/documents/" + d.ID
	publish := func() string {
		t.Helper()
		w := e.do(admin, "POST", base+"/publish", url.Values{"abweichen": {"1"}})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("veröffentlichen: %d", w.Code)
		}
		return e.do(admin, "GET", w.Header().Get("Location"), nil).Body.String()
	}
	want := func(step, page string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if !strings.Contains(page, s) {
				t.Errorf("%s: %q fehlt", step, s)
			}
		}
	}
	want("Entwurf", publish(), "Eine Revision gibst du damit nicht frei", "Es ist noch keine Revision freigegeben. Revision 1 ist noch ein Entwurf und nicht freigegeben.")
	frOK(t, "einreichen", e.do(author, "POST", base+"/revisions/1/submit", url.Values{}))
	frOK(t, "freigeben", e.do(second, "POST", base+"/revisions/1/release", url.Values{"fp": {e.revFP(d.ID, 1)}}))
	if p := publish(); strings.Contains(p, "wartet noch auf Freigabe") {
		t.Error("ohne offene Revision kein Hinweis")
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = e.h.docStore().NewRevision(e.ctx, tx, d.ID, "Neu", document.Actor{ID: author, Name: "T"})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	frOK(t, "einreichen 2", e.do(author, "POST", base+"/revisions/2/submit", url.Values{}))
	want("in Prüfung", publish(), "Gespeichert. Es gilt Revision 1. Revision 2 wartet noch auf Freigabe.", "Bis dahin gilt Revision 1.")
	if got := e.revState(d.ID, 2); got != document.StateReview {
		t.Errorf("Revision 2: %s", got)
	}
}
