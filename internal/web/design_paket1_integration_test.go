//go:build integration

// Designer-Umzug Paket 1 (0.82.460).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "DesignRowSlide|OldEditorWhenHidden" ./internal/web/
package web

import (
	"context"
	"os"
	"testing"
	"time"

	"pdh/internal/modules/document"
)

func (e *protoEnv) designSlideStub(owner string) *document.Document {
	e.t.Helper()
	d := &document.Document{Kind: string(document.KindSlide), Name: "Folie " + e.sfx, Scope: document.ScopeCompany}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(e.h.docStore().Create(e.ctx, tx, d, document.DesignSample(), document.Actor{ID: owner, Name: "T"}))
	e.must(tx.Commit(e.ctx))
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents DISABLE TRIGGER USER`)
		_, _ = e.pool.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, d.ID)
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents ENABLE TRIGGER USER`)
	})
	return d
}

// Eigene Folien haben im Arbeitsplatz „Bearbeiten“ – nur mit dem Recht zum Gestalten.
func TestDesignRowSlideHasEdit(t *testing.T) {
	e := newProtoEnv(t)
	viewer := e.person("psv", "", "design.view")
	editor := e.person("pse", "", "design.view", "design.edit")
	e.warm()
	doc := e.designSlideStub(editor)
	if row := e.h.designRow(e.req(editor, "GET", "/design", nil), "de", doc, false); row.Edit != "/design/d/"+doc.ID+"/edit" {
		t.Errorf("mit Recht: Edit = %q", row.Edit)
	}
	if row := e.h.designRow(e.req(viewer, "GET", "/design", nil), "de", doc, false); row.Edit != "" {
		t.Errorf("ohne Recht: Edit = %q", row.Edit)
	}
}

// Sind die alten Editoren ausgeblendet, steht „Alter Editor“ in keinem Baum – auch nicht neben der Zeichenfläche.
func TestDesignTreeNoOldEditorWhenHidden(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	editor := e.person("pso", "", "design.view", "design.edit", "forms.view")
	e.warm()
	id := e.designDoc(document.ScopeCompany, "", editor)
	doc, err := e.h.docStore().Get(e.ctx, e.pool, id)
	e.must(err)
	e.must(e.h.setAppSetting(e.ctx, settingDesignHideOld, "1"))
	t.Cleanup(func() {
		_ = e.h.setAppSetting(context.Background(), settingDesignHideOld, "0")
	})
	r := e.req(editor, "GET", "/design", nil)
	for _, hidden := range []bool{false, true} {
		e.h.designMigMu.Lock()
		e.h.designMig, e.h.designMigAt = &designMigState{Complete: hidden, Active: true}, time.Now()
		e.h.designMigMu.Unlock()
		if e.h.oldEditorsHidden(e.ctx) != hidden {
			t.Fatalf("Ausblenden: erwartet %v", hidden)
		}
		b := &BaseData{Lang: "de", NewFrame: true}
		e.h.attachDesignEditFrame(r, b, "design-doc", doc, designEditKindFor(document.Kind(doc.Kind), ""))
		if b.AreaFrame == nil || b.AreaFrame.Tree == nil {
			t.Fatal("kein Baum")
		}
		if got := treeHasAlt(b.AreaFrame.Tree.Nodes); got == hidden {
			t.Errorf("ausgeblendet=%v: „Alter Editor“ im Baum der Zeichenfläche=%v", hidden, got)
		}
		w := &BaseData{Lang: "de", NewFrame: true}
		e.h.attachDesignFrame(r, w, &designPageData{Kind: doc.Kind}, []*document.Document{doc},
			map[string]designDocRow{doc.ID: e.h.designRow(r, "de", doc, e.h.oldEditorsHidden(e.ctx))}, "")
		if got := treeHasAlt(w.AreaFrame.Tree.Nodes); got == hidden {
			t.Errorf("ausgeblendet=%v: „Alter Editor“ im Baum des Arbeitsplatzes=%v", hidden, got)
		}
	}
}

func treeHasAlt(nodes []treeNode) bool {
	for _, n := range nodes {
		for _, l := range n.Leaves {
			if l.AltTitle == "Alter Editor" {
				return true
			}
		}
		if treeHasAlt(n.Children) {
			return true
		}
	}
	return false
}
