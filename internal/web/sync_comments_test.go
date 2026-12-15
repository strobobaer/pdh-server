package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Ohne „Schreiben erlaubt“ (0.82.174): speichern geht, die Kommentartabelle gilt
// nur zum Lesen – auch nach einer Vorlage.
func TestSyncCommentsReadOnlyConnection(t *testing.T) {
	h, connID := syncTestHandler(t, false)
	id := syncWithSource(t, h, connID)
	form := url.Values{"ct_table": {"dbo.MeldungKommentare"}, "ct_fk": {"MeldungNr"}, "ct_text": {"Text"}}
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, form, false)); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Speichern ohne Schreiberlaubnis: %s", loc)
	}
	p := syncGet(t, h, id)
	if p.CommentTable == nil || !p.CommentTable.ReadOnly || p.EffectiveCommentTable() != nil {
		t.Fatalf("Kommentartabelle nicht nur zum Lesen: %+v", p.CommentTable)
	}
	ctx, req := context.Background(), httptest.NewRequest("POST", "/sync/"+id, nil)
	tpl, err := h.syncTemplateFromProfile(ctx, req, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.syncApplyTemplateWith(ctx, req, p, tpl, syncApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || !p.CommentTable.ReadOnly {
		t.Fatalf("nach der Vorlage: %+v", p.CommentTable)
	}
}

// Reiter „Kommentare“ (0.82.101): Kommentartabelle, Spalten und Regel-Liste;
// gespeichert wird über comments-web.
func TestSyncCommentsTab(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	// Kommentartabelle mit Spalte „Art“ für die Regeln.
	inner := h.syncReaderHook
	h.syncReaderHook = func(ctx context.Context, id string) (syncReader, extsync.Dialect, map[string]string, error) {
		rd, d, cfg, err := inner(ctx, id)
		if fr, ok := rd.(*fakeSyncReader); ok {
			for _, tb := range fr.tables {
				if tb.Name == "MeldungKommentare" {
					tb.Columns = append(tb.Columns, extsync.Column{Name: "Art", Type: "nvarchar", MaxLen: 1, Nullable: true},
						extsync.Column{Name: "IstLsg", Type: "bit"})
				}
			}
		}
		return rd, d, cfg, err
	}
	id := syncWithSource(t, h, connID)
	post := func(form url.Values) string {
		t.Helper()
		return syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, form, false))
	}
	if loc := post(url.Values{"ct_table": {"dbo.Gibtsnicht"}}); !strings.Contains(loc, "gibt es in der Datenbank nicht") || !strings.Contains(loc, "tab=comments") {
		t.Errorf("unbekannte Kommentartabelle angenommen: %s", loc)
	}
	base := url.Values{"ct_table": {"dbo.MeldungKommentare"}, "ct_fk": {"MeldungNr"}, "ct_text": {"Text"}, "ct_author": {"Verfasser"}}
	with := func(extra url.Values) url.Values {
		f := url.Values{}
		for k, v := range base {
			f[k] = v
		}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	if loc := post(with(url.Values{"r1_kind": {"action"}, "r1_g0_c0_col": {"Typ"}, "r1_g0_c0_op": {"not_empty"}})); !strings.Contains(loc, "Kommentare:") {
		t.Errorf("Regel auf unbekannte Spalte angenommen: %s", loc)
	}
	loc := post(with(url.Values{"r_order": {"2,1"},
		"r1_kind": {"action"}, "r1_g0_c0_col": {"Art"}, "r1_g0_c0_op": {"in"}, "r1_g0_c0_more": {"M"},
		"r2_kind": {"cause"}, "r2_g0_c0_col": {"Art"}, "r2_g0_c0_op": {"in"}, "r2_g0_c0_v": {"U"}}))
	if !strings.Contains(loc, "Kommentare gespeichert") || !strings.Contains(loc, "tab=comments") {
		t.Fatalf("Speichern: %s", loc)
	}
	p := syncGet(t, h, id)
	if p.CommentTable == nil || p.CommentTable.Table != "MeldungKommentare" || p.CommentTable.AuthorColumn != "Verfasser" {
		t.Fatalf("Kommentartabelle: %+v", p.CommentTable)
	}
	if len(p.CommentRules) != 2 || p.CommentRules[0].Target != extsync.CommentToCause || p.CommentRules[1].Target != extsync.CommentToAction {
		t.Fatalf("Regeln (Reihenfolge 2,1): %+v", p.CommentRules)
	}
	if got := extsync.MatchComment(p.CommentRules, map[string]any{"Art": "M"}); got != extsync.CommentToAction {
		t.Errorf("Regel M: %q", got)
	}

	// Zuordnungen speichern lässt die Kommentartabelle stehen.
	if loc := syncLocation(t, syncDo(h.SyncMapsWeb, "POST", "/sync/"+id+"/maps-web", id, url.Values{"col_title": {"Titel"}, "dir_title": {"herein"}}, false)); !strings.Contains(loc, "Zuordnungen gespeichert") {
		t.Fatalf("Zuordnungen: %s", loc)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || len(p.CommentRules) != 2 {
		t.Fatalf("Zuordnungen haben die Kommentare verändert: %+v / %+v", p.CommentTable, p.CommentRules)
	}

	// Die Spalte für „Lösung“ (0.82.109) sendet ein älteres Formular nicht mit: Speichern
	// mit derselben Kommentartabelle lässt sie stehen. Sie gilt nur mit gespeicherter
	// Rückmeldung (auch ausgeschaltet).
	p = syncGet(t, h, id)
	p.Feedback = &extsync.Feedback{}
	p.CommentTable.ResolvingColumn = "IstLsg"
	if err := h.syncStore().SaveProfile(context.Background(), p, ""); err != nil {
		t.Fatal(err)
	}
	if loc := post(with(url.Values{"r_order": {"2,1"},
		"r1_kind": {"action"}, "r1_g0_c0_col": {"Art"}, "r1_g0_c0_op": {"in"}, "r1_g0_c0_more": {"M"},
		"r2_kind": {"cause"}, "r2_g0_c0_col": {"Art"}, "r2_g0_c0_op": {"in"}, "r2_g0_c0_v": {"U"}})); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Speichern mit Spalte für Lösung: %s", loc)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || p.CommentTable.ResolvingColumn != "IstLsg" {
		t.Fatalf("Spalte für Lösung verloren: %+v", p.CommentTable)
	}
	// Ebenso eine Vorlage mit derselben Kommentartabelle; die Rückmeldung bleibt.
	ctx, req := context.Background(), httptest.NewRequest("POST", "/sync/"+id, nil)
	p = syncGet(t, h, id)
	p.Feedback = &extsync.Feedback{DoneColumn: "Erledigt", DoneValue: "1", OpenValue: "0"}
	if err := h.syncStore().SaveProfile(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	p = syncGet(t, h, id)
	tpl, err := h.syncTemplateFromProfile(ctx, req, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.syncApplyTemplateWith(ctx, req, p, tpl, syncApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || p.CommentTable.ResolvingColumn != "IstLsg" || p.Feedback == nil || p.Feedback.DoneColumn != "Erledigt" {
		t.Fatalf("Vorlage hat die Rückmeldung verändert: %+v / %+v", p.CommentTable, p.Feedback)
	}

	d := h.syncProfileData(httptest.NewRequest("GET", "/sync/"+id+"?tab=comments", nil), syncGet(t, h, id), "comments")
	out := renderPage(t, loadTestTemplates(t), "sync_profile", d)
	for _, want := range []string{
		`href="/sync/` + id + `?tab=comments"`,
		`action="/sync/` + id + `/comments-web"`,
		`name="ct_table"`, `<option value="dbo.MeldungKommentare" selected>`,
		`value="MeldungNr"`, `<option value="Art">`,
		"Regeln – wohin kommt welcher Kommentar?",
		`name="r1_kind"`, `<option value="cause" selected>Ursache</option>`, `<option value="action" selected>Maßnahme</option>`,
		`<option value="comment" >Kommentar</option>`,
		"src=comments", "— Aus dem Fremdsystem —",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Reiter ohne %q", want)
		}
	}
	// Der Reiter „Zuordnungen“ verweist nur noch auf den Reiter.
	d = h.syncProfileData(httptest.NewRequest("GET", "/sync/"+id+"?tab=maps", nil), syncGet(t, h, id), "maps")
	out = renderPage(t, loadTestTemplates(t), "sync_profile", d)
	if strings.Contains(out, `name="ct_table"`) || !strings.Contains(out, "?tab=comments") {
		t.Error("Kommentartabelle steht noch im Reiter Zuordnungen")
	}

	// Gesperrte Felder (nicht gesendet): nichts wird gelöscht (Fix-Runde 1).
	if loc := post(url.Values{"r1_kind": {"action"}}); !strings.Contains(loc, "Nichts gespeichert") {
		t.Errorf("ohne Feld ct_table gespeichert: %s", loc)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || len(p.CommentRules) != 2 {
		t.Fatalf("ohne Feld ct_table gelöscht: %+v / %+v", p.CommentTable, p.CommentRules)
	}
	// Ohne Schreiberlaubnis: der Schritt bleibt bedienbar, Kommentare werden nur gelesen.
	cp := syncGet(t, h, id)
	off := SyncProfileData{P: cp, Tab: "comments", CanEdit: true, TargetLabel: "Ticket",
		Comments: syncCommentsView(context.Background(), nil, cp, nil, nil, false)}
	out = renderPage(t, loadTestTemplates(t), "sync_profile", off)
	if !strings.Contains(out, `name="ct_table" class="form-input" >`) || !strings.Contains(out, "nur gelesen") {
		t.Error("ohne Schreiberlaubnis: Kommentartabelle gesperrt oder Hinweis fehlt")
	}

	// Ohne Tabelle entfallen auch die Regeln.
	if loc := post(url.Values{"ct_table": {""}}); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Abwählen: %s", loc)
	}
	if p := syncGet(t, h, id); p.CommentTable != nil || len(p.CommentRules) != 0 {
		t.Errorf("abgewählt, aber %+v / %+v", p.CommentTable, p.CommentRules)
	}
}
