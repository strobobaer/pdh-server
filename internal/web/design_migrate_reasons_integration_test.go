//go:build integration

// Die Gründe, aus denen eine Vorlage im alten Weg bleibt, gegen die Datenbank (0.82.376).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DesignMigrateReasons ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Mehrere Master mit einer genutzten Seitenart (wird umgewandelt, der ungenutzte Master bleibt), Firmenvorlage mit gesperrten Teilen (erst
// ohne, dann mit Ableitung), Ableitung, Gleichheitsnachweis negativ mit Vorschau und Bestätigung, Schichtplan ohne Angaben.
func TestDesignMigrateReasonsIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	admin := e.person("dr", "", "design.view", "design.edit", "design.admin", "forms.view", "forms.create")
	plain := e.person("dq", "", "design.view", "forms.view")
	e.warm()
	st := e.h.docStore()
	actor := document.Actor{ID: admin, Name: "T"}
	var ids []string
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents DISABLE TRIGGER USER`)
		for _, id := range ids {
			_, _ = e.pool.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid OR base_document_id = $1::uuid`, id)
		}
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents ENABLE TRIGGER USER`)
		e.h.designMigForget()
	})
	info, _ := document.Info(document.KindFormIssue)
	builtin := func() document.Definition { return document.FromProtocolTemplate(info.Builtin()) }
	release := func(name string, def document.Definition) *document.Document {
		doc := &document.Document{Kind: string(document.KindFormIssue), Name: name + " " + e.sfx, Scope: document.ScopeCompany}
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		e.must(st.CreateReleased(e.ctx, tx, doc, def, "Test", actor, time.Now()))
		e.must(tx.Commit(e.ctx))
		ids = append(ids, doc.ID)
		return doc
	}
	classify := func(doc *document.Document) designMigClass {
		got, err := st.Get(e.ctx, e.pool, doc.ID)
		e.must(err)
		return e.h.designMigClassify(e.ctx, e.pool, got)
	}
	post := func(uid, target string, form url.Values) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		if strings.HasPrefix(target, "/design/migrate/force") {
			e.h.DesignMigrateForce(w, e.req(uid, "POST", target, form))
		} else {
			e.h.DesignMigrate(w, e.req(uid, "POST", target, form))
		}
		return w
	}

	// 1. zwei Master, alle Seiten nutzen einen: wird umgewandelt, der andere bleibt unberührt
	two := builtin()
	two.Masters = append(two.Masters, document.Master{Key: "zweit", Margin: 7, Header: []protocol.Element{{Type: protocol.ElText, Text: "Kopf zwei", W: 50, H: 5}}, Footer: []protocol.Element{}})
	dTwo := release("Zwei Master", two)
	if c := classify(dTwo); c.State != "todo" {
		t.Fatalf("zwei Master, eine Seitenart: %+v", c)
	}
	post(admin, "/design/migrate?art="+string(document.KindFormIssue), url.Values{})
	got, _ := st.Get(e.ctx, e.pool, dTwo.ID)
	if got.OpenRev != 2 {
		t.Fatalf("keine neue Revision: %d", got.OpenRev)
	}
	r2, _ := st.Revision(e.ctx, e.pool, dTwo.ID, 2)
	if len(r2.Def.Masters) != 2 || r2.Def.Masters[1].Header[0].Text != "Kopf zwei" || r2.Def.Masters[1].Header[0].ID != "" || !document.UsesDesignerFields(r2.Def) {
		t.Errorf("der zweite Master wurde verändert oder die Kennungen fehlen: %+v", r2.Def.Masters)
	}
	if c := classify(dTwo); c.State != "done" {
		t.Errorf("danach: %+v", c)
	}

	// 2. Firmenvorlage mit gesperrten Teilen und Ableitung: umwandelbar; gesperrte Objekte bleiben wörtlich. Die Ableitung selbst
	// wird nie angefasst (ihr Aufbau kommt aus der Basis).
	lk := builtin()
	lk.Locked = []string{document.LockFormat}
	lk.Pages[0].Body[0].Lock = true
	dLk := release("Gesperrt", lk)
	dv := &document.Document{Name: "Ableitung " + e.sfx, Scope: document.ScopePersonal, OwnerID: admin}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(st.Derive(e.ctx, tx, dLk.ID, dv, actor))
	e.must(tx.Commit(e.ctx))
	e.h.designMigForget()
	if c := classify(dLk); c.State != "todo" {
		t.Errorf("gesperrte Teile mit Ableitung: %+v", c)
	}
	if c := classify(dv); c.State != "done" {
		t.Errorf("Ableitung: %+v", c)
	}
	post(admin, "/design/migrate?art=all", url.Values{})
	g2, _ := st.Get(e.ctx, e.pool, dLk.ID)
	if g2.OpenRev != 2 {
		t.Fatalf("die gesperrte Firmenvorlage wurde nicht übernommen: %d", g2.OpenRev)
	}
	lr1, _ := st.Revision(e.ctx, e.pool, dLk.ID, 1)
	lr2, _ := st.Revision(e.ctx, e.pool, dLk.ID, 2)
	b1, _ := json.Marshal(lr1.Def.Pages[0].Body[0])
	b2, _ := json.Marshal(lr2.Def.Pages[0].Body[0])
	if string(b1) != string(b2) || len(lr2.Def.Locked) != 1 {
		t.Errorf("gesperrtes Objekt oder Sperre verändert: %s / %s %v", b1, b2, lr2.Def.Locked)
	}
	if g, _ := st.Get(e.ctx, e.pool, dv.ID); g.OpenRev != 1 {
		t.Errorf("die Ableitung wurde angefasst: %d", g.OpenRev)
	}

	// 3. Gleichheitsnachweis negativ: nie stillschweigend; Vorschau, Bestätigung, Recht
	rot := builtin()
	rot.Pages[0].Body[0].Hidden = true
	dRot := release("Ausgeblendet", rot)
	c := classify(dRot)
	if c.State != "blocked" || c.Why != designMigProofFailed || len(c.Diffs) == 0 {
		t.Fatalf("Gleichheitsnachweis negativ: %+v", c)
	}
	post(admin, "/design/migrate?art=all", url.Values{})
	if g, _ := st.Get(e.ctx, e.pool, dRot.ID); g.OpenRev != 0 {
		t.Fatal("Alle übernehmen darf eine Vorlage mit gescheitertem Nachweis nicht umwandeln")
	}
	if w := post(plain, "/design/migrate/force", url.Values{"id": {dRot.ID}, "confirm": {"1"}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne design.edit: %d", w.Code)
	}
	if w := post(admin, "/design/migrate/force", url.Values{"id": {dRot.ID}}); !strings.Contains(w.Header().Get("Location"), "mig_err=confirm") {
		t.Errorf("ohne Bestätigung: %q", w.Header().Get("Location"))
	}
	if g, _ := st.Get(e.ctx, e.pool, dRot.ID); g.OpenRev != 0 {
		t.Fatal("ohne Bestätigung darf nichts geschehen")
	}
	if w := post(admin, "/design/migrate/force", url.Values{"id": {dLk.ID}, "confirm": {"1"}}); !strings.Contains(w.Header().Get("Location"), "mig_skip=1") {
		t.Errorf("eine Vorlage ohne gescheiterten Nachweis wird nicht erzwungen: %q", w.Header().Get("Location"))
	}
	if w := post(admin, "/design/migrate/force", url.Values{"id": {dRot.ID}, "confirm": {"1"}}); !strings.Contains(w.Header().Get("Location"), "mig_ok=1") {
		t.Fatalf("mit Bestätigung: %q", w.Header().Get("Location"))
	}
	g, _ := st.Get(e.ctx, e.pool, dRot.ID)
	if g.OpenRev != 2 || g.OpenState != document.StateDraft || g.CurrentRev != 1 {
		t.Fatalf("erwartet freigegebene Revision 1 und Entwurf 2: %d / %d", g.CurrentRev, g.OpenRev)
	}
	rr1, _ := st.Revision(e.ctx, e.pool, dRot.ID, 1)
	rr2, _ := st.Revision(e.ctx, e.pool, dRot.ID, 2)
	if !rr1.Def.Pages[0].Body[0].Hidden || designFormatDone(rr1.Def) {
		t.Error("die freigegebene Revision wurde verändert")
	}
	if !designFormatDone(rr2.Def) || !strings.Contains(rr2.ChangeNote, "bestätigten Abweichungen") {
		t.Errorf("Entwurf: Kennungen=%v Vermerk=%q", designFormatDone(rr2.Def), rr2.ChangeNote)
	}

	// 4. Schichtplan ohne Angaben: die mitgelieferten werden im Entwurf ergänzt
	plan, _ := document.DefaultDefinition(document.KindScheduleShift)
	plan.Plan = nil
	dPlan := &document.Document{Kind: string(document.KindScheduleShift), Name: "Plan ohne Angaben " + e.sfx, Scope: document.ScopeCompany}
	tx, err = e.pool.Begin(e.ctx)
	e.must(err)
	e.must(st.Create(e.ctx, tx, dPlan, plan, actor))
	e.must(tx.Commit(e.ctx))
	ids = append(ids, dPlan.ID)
	e.h.designMigForget()
	if c := classify(dPlan); c.State != "todo" {
		t.Fatalf("Plan ohne Angaben: %+v", c)
	}
	post(admin, "/design/migrate?art="+string(document.KindScheduleShift), url.Values{})
	g, _ = st.Get(e.ctx, e.pool, dPlan.ID)
	pr, _ := st.Revision(e.ctx, e.pool, dPlan.ID, max(g.OpenRev, 1))
	if pr.Def.Plan == nil || classify(dPlan).State != "done" {
		t.Errorf("Plan nach der Übernahme: %+v", pr.Def.Plan)
	}
}
