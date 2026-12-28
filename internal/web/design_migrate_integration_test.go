//go:build integration

// Bestandsmigration des Designers gegen die Datenbank: Rechte, Übernahme einer freigegebenen Vorlage als neue Revision (die freigegebene
// bleibt unverändert), Wiederholung ohne Wirkung, Schalter „Alte Editoren ausblenden“ nur bei vollständiger Migration.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DesignMigrate ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
)

func TestDesignMigrateIntegration(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	admin := e.person("dm", "", "design.view", "design.edit", "design.admin", "forms.view", "forms.create")
	plain := e.person("dp", "", "design.view", "forms.view")
	e.warm()

	info, _ := document.Info(document.KindFormIssue)
	old := document.FromProtocolTemplate(info.Builtin())
	if designFormatDone(old) {
		t.Fatal("die Ausgangsvorlage darf noch nicht im neuen Format sein")
	}
	doc := &document.Document{Kind: string(document.KindFormIssue), Name: "Migration " + e.sfx, Scope: document.ScopeCompany}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(e.h.docStore().CreateReleased(e.ctx, tx, doc, old, "Test", document.Actor{ID: admin, Name: "T"}, time.Now()))
	e.must(tx.Commit(e.ctx))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents DISABLE TRIGGER USER`)
		_, _ = e.pool.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, doc.ID)
		_, _ = e.pool.Exec(bg, `ALTER TABLE documents ENABLE TRIGGER USER`)
		_, _ = e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, settingDesignHideOld)
		e.h.designMigForget()
	})
	post := func(uid, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(target, "/design/migrate/hide"):
			e.h.DesignMigrateHide(w, e.req(uid, "POST", target, url.Values{}))
		default:
			e.h.DesignMigrate(w, e.req(uid, "POST", target, url.Values{}))
		}
		return w
	}

	// Vorschau: das Dokument steht unter „zu übernehmen“
	e.h.designMigForget()
	st := e.h.designMigScan(e.ctx)
	var todo bool
	for _, k := range st.Kinds {
		for _, is := range k.Todo {
			if is.ID == doc.ID {
				todo = true
			}
		}
	}
	if !todo {
		t.Fatalf("das Dokument fehlt in der Vorschau: %s", st)
	}

	// ohne Recht: nichts geschieht
	if w := post(plain, "/design/migrate?art=all"); w.Code != http.StatusForbidden {
		t.Errorf("Übernehmen ohne design.edit: %d, erwartet 403", w.Code)
	}
	if w := post(plain, "/design/migrate/hide?hide=1"); w.Code != http.StatusForbidden {
		t.Errorf("Schalter ohne design.admin: %d, erwartet 403", w.Code)
	}
	if got, _ := e.h.docStore().Get(e.ctx, e.pool, doc.ID); got.OpenRev != 0 {
		t.Fatal("ohne Recht darf keine Revision entstehen")
	}

	// mit Recht: neue Revision im Entwurf, die freigegebene bleibt unverändert
	if w := post(admin, "/design/migrate?art="+string(document.KindFormIssue)); w.Code != http.StatusSeeOther {
		t.Fatalf("Übernehmen: %d %s", w.Code, w.Body.String())
	}
	got, err := e.h.docStore().Get(e.ctx, e.pool, doc.ID)
	e.must(err)
	if got.OpenRev != 2 || got.OpenState != document.StateDraft || got.CurrentRev != 1 {
		t.Fatalf("erwartet freigegebene Revision 1 und Entwurf 2, gefunden %d / %d (%s)", got.CurrentRev, got.OpenRev, got.OpenState)
	}
	r1, _ := e.h.docStore().Revision(e.ctx, e.pool, doc.ID, 1)
	r2, _ := e.h.docStore().Revision(e.ctx, e.pool, doc.ID, 2)
	a, _ := document.Canonical(old)
	b, _ := document.Canonical(r1.Def)
	if !bytes.Equal(a, b) || designFormatDone(r1.Def) {
		t.Error("die freigegebene Revision wurde verändert")
	}
	c, _ := document.Canonical(stripFormIDs(r2.Def))
	if !bytes.Equal(a, c) || !document.UsesDesignerFields(r2.Def) {
		t.Error("der Entwurf muss bis auf die Kennungen gleich sein und Kennungen tragen")
	}
	if !strings.Contains(r2.ChangeNote, "Übernahme ins neue Format") {
		t.Errorf("Änderungsvermerk fehlt: %q", r2.ChangeNote)
	}

	// der Arbeitsplatz zeigt die Karte nur mit design.edit überall
	for uid, want := range map[string]bool{admin: true, plain: false} {
		w := httptest.NewRecorder()
		e.h.DesignWorkplace(w, e.req(uid, "GET", "/design?verwalten=1", nil))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `id="migrate"`) != want {
			t.Errorf("Arbeitsplatz: %d, Karte erwartet=%v", w.Code, want)
		}
	}

	// Wiederholung: nichts mehr zu tun, keine dritte Revision
	post(admin, "/design/migrate?art=all")
	if got, _ := e.h.docStore().Get(e.ctx, e.pool, doc.ID); got.OpenRev != 2 {
		t.Errorf("Wiederholung hat eine Revision angelegt: %d", got.OpenRev)
	}

	// Schalter: nur bei vollständiger Migration und aktiven Editoren; wirkt nur dann
	e.h.designMigForget()
	ready := e.h.designMigScan(e.ctx).Ready()
	w := post(admin, "/design/migrate/hide?hide=1")
	if ready != !strings.Contains(w.Header().Get("Location"), "mig_err=hide") {
		t.Errorf("Schalter: bereit=%v, Antwort %q", ready, w.Header().Get("Location"))
	}
	if !ready && e.h.appSetting(e.ctx, settingDesignHideOld, "0") != "0" {
		t.Error("der Schalter darf ohne vollständige Migration nicht eingeschaltet werden")
	}
	// Rückfall-Schalter an: die Verweise sind sofort wieder da, auch bei eingeschaltetem Schalter
	e.must(e.h.setAppSetting(e.ctx, settingDesignHideOld, "1"))
	e.must(e.h.setAppSetting(e.ctx, settingFormEditorFallback, "1"))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, settingFormEditorFallback)
	})
	e.h.designMigForget()
	if e.h.oldEditorsHidden(e.ctx) {
		t.Error("mit eingeschaltetem Rückfall darf nichts ausgeblendet sein")
	}
}
