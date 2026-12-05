package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// Schritt „Rückmeldung“ (0.82.109): Beenden und Maßnahmen zurückmelden. Mit
// Labor-Datenbank (PDH_TEST_DSN) und Attrappe der Fremddatenbank.

// syncFeedbackColumns ergänzt die Spalten des Fremdsystems aus dem Entwurf – bewusst
// in anderer Schreibweise als die Vorschläge (Groß-/Kleinschreibung egal).
func syncFeedbackColumns(tables []*extsync.TableInfo) {
	for _, tb := range tables {
		switch tb.Name {
		case "Meldungen":
			tb.Columns = append(tb.Columns,
				extsync.Column{Name: "resolved", Type: "bit"},
				extsync.Column{Name: "FaultEnd", Type: "datetime2", Nullable: true},
				extsync.Column{Name: "resolvedBy", Type: "nvarchar", MaxLen: 100, Nullable: true},
				extsync.Column{Name: "needsresolvement", Type: "bit"})
		case "MeldungKommentare":
			tb.Columns = append(tb.Columns, extsync.Column{Name: "isResolvingComment", Type: "bit"})
		}
	}
}

// syncFeedbackHandler: syncTestHandler mit den Spalten der Rückmeldung.
func syncFeedbackHandler(t *testing.T, allowWrite bool) (*Handler, string) {
	t.Helper()
	h, connID := syncTestHandler(t, allowWrite)
	inner := h.syncReaderHook
	h.syncReaderHook = func(ctx context.Context, id string) (syncReader, extsync.Dialect, map[string]string, error) {
		rd, d, cfg, err := inner(ctx, id)
		if fr, ok := rd.(*fakeSyncReader); ok {
			syncFeedbackColumns(fr.tables)
		}
		return rd, d, cfg, err
	}
	return h, connID
}

// syncFeedbackSuggestNote: Hinweis auf die Vorbelegung (das Wort „Vorschlag“ allein steht
// auch im Assistenten jeder Seite).
const syncFeedbackSuggestNote = "Vorschlag aus den Spalten des Fremdsystems"

func syncFeedbackPage(t *testing.T, h *Handler, id, tab string) string {
	t.Helper()
	d := h.syncProfileData(httptest.NewRequest("GET", "/sync/"+id+"?tab="+tab, nil), syncGet(t, h, id), tab)
	return renderPage(t, loadTestTemplates(t), "sync_profile", d)
}

func wantAll(t *testing.T, what, html string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(html, w) {
			t.Errorf("%s ohne %q", what, w)
		}
	}
}

func TestSyncFeedbackStep(t *testing.T) {
	h, connID := syncFeedbackHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx := context.Background()
	post := func(form url.Values) string {
		t.Helper()
		return syncLocation(t, syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, form, false))
	}

	// Nie gespeichert: „Beenden zurückmelden“ aus, „Maßnahmen“ an, Vorschläge nur für
	// vorhandene Spalten (in der Schreibweise der Datenbank) – gespeichert ist nichts.
	html := syncFeedbackPage(t, h, id, "feedback")
	wantAll(t, "Rückmeldung (nie gespeichert)", html,
		`href="/sync/`+id+`?tab=feedback"`, `action="/sync/`+id+`/feedback-web"`,
		`name="fb_sent" value="1"`, `name="fb_close" value="1">`, `name="fb_actions" value="1" checked`,
		`<option value="resolved" selected>`, `<option value="FaultEnd" selected>`, `<option value="resolvedBy" selected>`,
		`name="fb_done_value" class="form-input" value="1"`, `name="fb_open_value" class="form-input" value="0"`,
		`<option value="needsresolvement" selected>`, "Beenden zurückmelden", "Maßnahmen als Kommentar übertragen", "Nur wenn …",
		syncFeedbackSuggestNote)
	if strings.Contains(html, `name="fb_off"`) {
		t.Error("Ausschalten angeboten, obwohl Schreiben erlaubt ist")
	}
	if p := syncGet(t, h, id); p.Feedback != nil || p.FeedbackFrom != nil {
		t.Fatalf("Anzeigen hat gespeichert: %+v %v", p.Feedback, p.FeedbackFrom)
	}

	full := url.Values{"fb_sent": {"1"}, "fb_close": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"},
		"fb_end_col": {"faultend"}, "fb_by_col": {"resolvedBy"}, "r1_g0_c0_col": {"needsresolvement"}, "r1_g0_c0_op": {"true"},
		"fb_actions": {"1"}}
	// Maßnahmen ohne Kommentartabelle: beim Speichern dieses Schritts beanstandet.
	if loc := post(full); !strings.Contains(loc, "Maßnahmen brauchen eine Kommentartabelle") || !strings.Contains(loc, "tab=feedback") {
		t.Fatalf("Maßnahmen ohne Kommentartabelle: %s", loc)
	}
	// Gesperrte Felder (nicht gesendet): nichts gespeichert.
	if loc := post(url.Values{"fb_close": {"1"}}); !strings.Contains(loc, "Nichts gespeichert") {
		t.Errorf("ohne fb_sent gespeichert: %s", loc)
	}
	// Unbekannte Spalte.
	bad := url.Values{"fb_sent": {"1"}, "fb_close": {"1"}, "fb_done_col": {"Gibtsnicht"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}
	if loc := post(bad); !strings.Contains(loc, "Gibtsnicht") || !strings.Contains(loc, "err=") {
		t.Errorf("unbekannte Spalte angenommen: %s", loc)
	}
	if p := syncGet(t, h, id); p.Feedback != nil {
		t.Fatalf("abgelehnt, aber gespeichert: %+v", p.Feedback)
	}

	// Kommentartabelle mit Spalte für „Lösung“ (Vorschlag, solange die Rückmeldung nie
	// gespeichert ist; Groß-/Kleinschreibung der Datenbank).
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, url.Values{"ct_table": {"dbo.MeldungKommentare"},
		"ct_fk": {"MeldungNr"}, "ct_text": {"Text"}}, false)); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Kommentare: %s", loc)
	}
	// Vorschlag nur als Platzhalter und Hinweis, nie als Wert; das Feld ist gesperrt, solange
	// die Rückmeldung nie gespeichert ist (die Spalte gehört zu ihr).
	wantAll(t, "Kommentare (Vorschlag Lösung)", syncFeedbackPage(t, h, id, "comments"),
		`name="ct_resolving" class="form-input" value="" placeholder="isResolvingComment" maxlength="128" list="sy-ct-cols" disabled>`,
		"Spalte für ‚Lösung‘ (freiwillig)", "sobald der Schritt „Rückmeldung“ gespeichert ist",
		`Vorschlag: <span class="sy-mono">isResolvingComment</span>`)
	// Reiter „Kommentare“ unverändert gespeichert (so, wie der Browser ihn sendet): Stand
	// und Kommentar-Befehl bleiben – keine Spalte für „Lösung“ ohne gespeicherte Rückmeldung.
	fpOf := func() string {
		t.Helper()
		q := syncGet(t, h, id)
		lookups, _ := h.syncStore().Lookups(ctx, id)
		maps, _ := h.syncStore().ListMaps(ctx, id)
		return extsync.ProfileFingerprint(q, lookups, maps)
	}
	fp := fpOf()
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, url.Values{"ct_table": {"dbo.MeldungKommentare"},
		"ct_fk": {"MeldungNr"}, "ct_text": {"Text"}, "ct_author": {""}, "ct_time": {""}, "ct_resolving": {""}}, false)); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Kommentare unverändert: %s", loc)
	}
	if q := syncGet(t, h, id); q.CommentTable == nil || q.CommentTable.ResolvingColumn != "" || q.Feedback != nil || fpOf() != fp {
		t.Fatalf("unverändert gespeichert, aber geändert: %+v %+v", q.CommentTable, q.Feedback)
	}
	// Ein trotzdem gesendeter Wert zählt ohne gespeicherte Rückmeldung nicht (B1).
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, url.Values{"ct_table": {"dbo.MeldungKommentare"},
		"ct_fk": {"MeldungNr"}, "ct_text": {"Text"}, "ct_resolving": {"ISRESOLVINGCOMMENT"}}, false)); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Kommentare mit Lösung: %s", loc)
	}
	if q := syncGet(t, h, id); q.CommentTable == nil || q.CommentTable.ResolvingColumn != "" || fpOf() != fp {
		t.Fatalf("Spalte für Lösung ohne Rückmeldung: %+v", q.CommentTable)
	}

	// Speichern: alle Angaben, Spalten in der Schreibweise der Datenbank, Profil wird Entwurf.
	syncMark(t, h, id, true, false)
	if loc := post(full); !strings.Contains(loc, "Rückmeldung gespeichert") || !strings.Contains(loc, "tab=feedback") {
		t.Fatalf("Speichern: %s", loc)
	}
	p := syncGet(t, h, id)
	want := &extsync.Feedback{Close: true, DoneColumn: "resolved", DoneValue: "1", OpenValue: "0", EndColumn: "FaultEnd", ByColumn: "resolvedBy",
		Only: extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{{Column: "needsresolvement", Op: extsync.RuleTrue}}}}}, Actions: true}
	if !reflect.DeepEqual(p.Feedback, want) {
		t.Fatalf("gespeichert %+v, erwartet %+v", p.Feedback, want)
	}
	if p.FeedbackFrom == nil || p.State != extsync.StateDraft {
		t.Fatalf("feedback_from %v, Zustand %s", p.FeedbackFrom, p.State)
	}
	from := *p.FeedbackFrom

	// Wiederanzeigen zeigt das Gespeicherte, ohne Vorschlag.
	html = syncFeedbackPage(t, h, id, "feedback")
	wantAll(t, "Rückmeldung (gespeichert)", html, `name="fb_close" value="1" checked`, `name="fb_actions" value="1" checked`,
		`<option value="resolved" selected>`, `<option value="FaultEnd" selected>`, `<option value="needsresolvement" selected>`)
	if strings.Contains(html, syncFeedbackSuggestNote) {
		t.Error("gespeicherter Schritt zeigt noch den Vorschlag")
	}
	// Mit gespeicherter Rückmeldung gilt die Spalte für „Lösung“ (Schreibweise der Datenbank).
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, url.Values{"ct_table": {"dbo.MeldungKommentare"},
		"ct_fk": {"MeldungNr"}, "ct_text": {"Text"}, "ct_resolving": {"ISRESOLVINGCOMMENT"}}, false)); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Kommentare mit Lösung: %s", loc)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || p.CommentTable.ResolvingColumn != "isResolvingComment" {
		t.Fatalf("Spalte für Lösung: %+v", p.CommentTable)
	}
	// Nach dem Speichern kein Vorschlag mehr für „Lösung“: das Feld zeigt das Gespeicherte.
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, url.Values{"ct_table": {"dbo.MeldungKommentare"},
		"ct_fk": {"MeldungNr"}, "ct_text": {"Text"}, "ct_resolving": {""}}, false)); !strings.Contains(loc, "Kommentare gespeichert") {
		t.Fatalf("Lösung leeren: %s", loc)
	}
	if p := syncGet(t, h, id); p.CommentTable == nil || p.CommentTable.ResolvingColumn != "" {
		t.Fatalf("leer gesendet, aber %+v", p.CommentTable)
	}
	if html := syncFeedbackPage(t, h, id, "comments"); !strings.Contains(html, `name="ct_resolving" class="form-input" value=""`) {
		t.Error("gespeicherte Rückmeldung: Feld „Lösung“ schlägt wieder vor")
	}
	// Kommentartabelle entfernen, solange Maßnahmen an sind: beanstandet.
	if loc := syncLocation(t, syncDo(h.SyncCommentsWeb, "POST", "/sync/"+id+"/comments-web", id, url.Values{"ct_table": {""}}, false)); !strings.Contains(loc, "Maßnahmen brauchen eine Kommentartabelle") {
		t.Errorf("Kommentartabelle trotz Maßnahmen entfernt: %s", loc)
	}

	// Unverändert gespeichert: feedback_from bleibt.
	if loc := post(full); !strings.Contains(loc, "Rückmeldung gespeichert") {
		t.Fatal(loc)
	}
	if p := syncGet(t, h, id); p.FeedbackFrom == nil || !p.FeedbackFrom.Equal(from) {
		t.Errorf("feedback_from geändert: %v, erwartet %v", p.FeedbackFrom, from)
	}
	// Ausschalten: Angaben bleiben, feedback_from leer.
	off := url.Values{"fb_sent": {"1"}}
	for k, v := range full {
		if k != "fb_close" && k != "fb_actions" {
			off[k] = v
		}
	}
	if loc := post(off); !strings.Contains(loc, "Rückmeldung ausgeschaltet") {
		t.Fatalf("Ausschalten: %s", loc)
	}
	p = syncGet(t, h, id)
	if p.FeedbackFrom != nil || p.Feedback == nil || p.Feedback.Close || p.Feedback.Actions || p.Feedback.DoneColumn != "resolved" {
		t.Fatalf("ausgeschaltet: %v %+v", p.FeedbackFrom, p.Feedback)
	}
	// Ausgeschaltet gespeichert: Maßnahmen erscheinen nicht mehr vorbelegt.
	if html := syncFeedbackPage(t, h, id, "feedback"); !strings.Contains(html, `name="fb_actions" value="1">`) {
		t.Error("ausgeschaltete Maßnahmen erscheinen angehakt")
	}
}

// Fremddatenbank nicht lesbar: Ausschalten geht trotzdem – über den Knopf und über
// „alle Haken heraus“ –, Einschalten nicht (Korrekturrunde 1, Befund 4).
func TestSyncFeedbackOffWithoutForeignDB(t *testing.T) {
	h, connID := syncFeedbackHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx := context.Background()
	p := syncGet(t, h, id)
	p.CommentTable = &extsync.CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "Text"}
	p.Feedback = &extsync.Feedback{Close: true, DoneColumn: "resolved", DoneValue: "1", OpenValue: "0", Actions: true}
	if err := h.syncStore().SaveProfile(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	inner := h.syncReaderHook
	down := true
	h.syncReaderHook = func(ctx context.Context, cid string) (syncReader, extsync.Dialect, map[string]string, error) {
		if down {
			return nil, nil, nil, errors.New("Fremddatenbank im Test nicht erreichbar")
		}
		return inner(ctx, cid)
	}
	post := func(form url.Values) string {
		t.Helper()
		return syncLocation(t, syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, form, false))
	}
	html := syncFeedbackPage(t, h, id, "feedback")
	wantAll(t, "Rückmeldung ohne lesbare Fremddatenbank", html, `name="fb_sent" value="1" disabled`, `name="fb_off" value="1"`, "Rückmeldung ausschalten")
	// Einschalten/Ändern braucht die Fremddatenbank.
	if loc := post(url.Values{"fb_sent": {"1"}, "fb_close": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}); !strings.Contains(loc, "err=") {
		t.Fatalf("ohne Fremddatenbank eingeschaltet: %s", loc)
	}
	// Alle Haken heraus: ausgeschaltet, ohne die Fremddatenbank zu fragen.
	if loc := post(url.Values{"fb_sent": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}); !strings.Contains(loc, "Rückmeldung ausgeschaltet") {
		t.Fatalf("Haken heraus ohne Fremddatenbank: %s", loc)
	}
	if q := syncGet(t, h, id); q.Feedback == nil || q.Feedback.Active() || q.Feedback.DoneColumn != "resolved" || q.FeedbackFrom != nil {
		t.Fatalf("ausgeschaltet: %+v %v", q.Feedback, q.FeedbackFrom)
	}
	// Über den Knopf: wieder einschalten (Datenbank da), dann bei nicht lesbarer ausschalten.
	down = false
	if loc := post(url.Values{"fb_sent": {"1"}, "fb_close": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}); !strings.Contains(loc, "Rückmeldung gespeichert") {
		t.Fatalf("Einschalten: %s", loc)
	}
	down = true
	if loc := post(url.Values{"fb_off": {"1"}}); !strings.Contains(loc, "Rückmeldung ausgeschaltet") {
		t.Fatalf("Knopf ohne Fremddatenbank: %s", loc)
	}
	if q := syncGet(t, h, id); q.Feedback.Active() || q.FeedbackFrom != nil {
		t.Errorf("Knopf: %+v %v", q.Feedback, q.FeedbackFrom)
	}
}

// Nur ausschalten lässt ein scharfes Profil scharf (Anwender 05.12.2026) – über den Knopf
// und über „alle Haken heraus“. Wer dabei Angaben ändert, bekommt einen Entwurf.
func TestSyncFeedbackOffKeepsArmed(t *testing.T) {
	h, connID := syncFeedbackHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx := context.Background()
	on := url.Values{"fb_sent": {"1"}, "fb_close": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}
	post := func(form url.Values) string {
		t.Helper()
		return syncLocation(t, syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, form, false))
	}
	arm := func() {
		t.Helper()
		syncMark(t, h, id, true, true)
		if err := h.syncStore().Arm(ctx, id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if loc := post(on); !strings.Contains(loc, "Rückmeldung gespeichert") {
		t.Fatalf("Einschalten: %s", loc)
	}
	arm()
	if loc := post(url.Values{"fb_off": {"1"}}); !strings.Contains(loc, "läuft unverändert weiter") {
		t.Fatalf("Knopf: %s", loc)
	}
	if p := syncGet(t, h, id); p.State != extsync.StateArmed || p.Feedback.Active() {
		t.Fatalf("Knopf: Zustand %s, %+v", p.State, p.Feedback)
	}
	html := syncFeedbackPage(t, h, id, "feedback")
	if strings.Contains(html, "Das Profil ist danach ein Entwurf") {
		t.Error("Hinweis verspricht noch einen Entwurf nach dem Ausschalten")
	}

	// Alle Haken heraus, Angaben gleich: scharf bleibt scharf.
	if loc := post(on); !strings.Contains(loc, "Rückmeldung gespeichert") {
		t.Fatalf("wieder ein: %s", loc)
	}
	if p := syncGet(t, h, id); p.State != extsync.StateDraft {
		t.Fatalf("Einschalten: Zustand %s, erwartet Entwurf", p.State)
	}
	arm()
	same := url.Values{"fb_sent": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}
	if loc := post(same); !strings.Contains(loc, "läuft unverändert weiter") {
		t.Fatalf("Haken heraus: %s", loc)
	}
	if p := syncGet(t, h, id); p.State != extsync.StateArmed {
		t.Fatalf("Haken heraus: Zustand %s", p.State)
	}

	// Ausschalten und Wert ändern: Entwurf, und die Meldung sagt es.
	post(on)
	arm()
	changed := url.Values{"fb_sent": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"2"}, "fb_open_value": {"0"}}
	if loc := post(changed); !strings.Contains(loc, "Angaben geändert") {
		t.Fatalf("Haken heraus und geändert: %s", loc)
	}
	if p := syncGet(t, h, id); p.State != extsync.StateDraft {
		t.Errorf("Haken heraus und geändert: Zustand %s, erwartet Entwurf", p.State)
	}
}

// War das Profil schon ein Entwurf, sagt die Meldung beim Ausschalten mit geänderten Angaben
// nicht „läuft unverändert weiter“ – ein Entwurf läuft nicht. Maßgeblich ist, ob nur der
// Schalter ausgeschaltet wurde, nicht ob sich der Zustand des Profils ändert.
func TestSyncFeedbackOffMessageByChange(t *testing.T) {
	h, connID := syncFeedbackHandler(t, true)
	id := syncWithSource(t, h, connID)
	on := url.Values{"fb_sent": {"1"}, "fb_close": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}
	post := func(form url.Values) string {
		t.Helper()
		return syncLocation(t, syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, form, false))
	}
	if loc := post(on); !strings.Contains(loc, "Rückmeldung gespeichert") {
		t.Fatalf("Einschalten: %s", loc)
	}
	if p := syncGet(t, h, id); p.State != extsync.StateDraft {
		t.Fatalf("Zustand %s, erwartet Entwurf", p.State)
	}
	// Entwurf, Haken heraus und Wert geändert.
	changed := url.Values{"fb_sent": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"2"}, "fb_open_value": {"0"}}
	loc := post(changed)
	if strings.Contains(loc, "läuft unverändert weiter") || !strings.Contains(loc, "Angaben geändert") {
		t.Fatalf("Entwurf, Angaben geändert: %s", loc)
	}
	// Entwurf, Haken heraus, Angaben gleich: nur ausgeschaltet.
	post(on)
	same := url.Values{"fb_sent": {"1"}, "fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}
	if loc := post(same); !strings.Contains(loc, "läuft unverändert weiter") {
		t.Fatalf("Entwurf, nur ausgeschaltet: %s", loc)
	}
}

// Vorlage oder KI-Entwurf ohne feedback lässt die Rückmeldung des Profils stehen – und
// prüft sie trotzdem voll: Maßnahmen ohne Kommentartabelle werden abgelehnt; scharf
// schalten geht in diesem Zustand nie (Korrekturrunde 1, Befund 1).
func TestSyncFeedbackKeptByTemplateChecked(t *testing.T) {
	h, connID := syncFeedbackHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx, req := context.Background(), httptest.NewRequest("POST", "/sync/"+id, nil)
	p := syncGet(t, h, id)
	p.CommentTable = &extsync.CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "Text"}
	p.Feedback = &extsync.Feedback{Actions: true}
	if err := h.syncStore().SaveProfile(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	p = syncGet(t, h, id)
	tpl, err := h.syncTemplateFromProfile(ctx, req, p)
	if err != nil {
		t.Fatal(err)
	}
	old := *tpl
	old.Feedback, old.CommentTable, old.CommentRules = nil, nil, nil
	if _, err := h.syncApplyTemplate(ctx, req, syncGet(t, h, id), &old); err == nil ||
		!strings.Contains(err.Error(), "Maßnahmen brauchen eine Kommentartabelle") || !strings.Contains(err.Error(), "Vorlage passt nicht") {
		t.Fatalf("ältere Vorlage ohne Kommentartabelle: %v", err)
	}
	if g := syncGet(t, h, id); g.CommentTable == nil || !g.Feedback.Active() {
		t.Fatalf("abgelehnt, aber geändert: %+v %+v", g.CommentTable, g.Feedback)
	}
	// Mit der Kommentartabelle in der Vorlage geht es.
	withCT := *tpl
	withCT.Feedback = nil
	if _, err := h.syncApplyTemplate(ctx, req, syncGet(t, h, id), &withCT); err != nil {
		t.Fatalf("Vorlage mit Kommentartabelle: %v", err)
	}

	// Scharf schalten: Maßnahmen ohne Kommentartabelle nie (Zustand von außen erzeugt).
	if _, err := h.db.Exec(ctx, `UPDATE sync_profiles SET comment_table = NULL, state = $2, test_dry_at = now(), test_write_at = now() WHERE id = $1::uuid`,
		id, extsync.StateTested); err != nil {
		t.Fatal(err)
	}
	if err := h.syncStore().Arm(ctx, id, time.Now()); !errors.Is(err, extsync.ErrFeedbackNoComments) {
		t.Fatalf("scharf ohne Kommentartabelle: %v", err)
	}
	if g := syncGet(t, h, id); g.State == extsync.StateArmed {
		t.Fatal("Profil ist scharf")
	}
}

// Dasselbe über den KI-Zugang: sync_profile_draft mit profile_id ohne feedback und ohne
// comment_table am Profil mit Maßnahmen wird abgelehnt.
func TestMCPSyncDraftKeepsFeedbackChecked(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-fbk " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id, _ := m["profile_id"].(string)
	p, err := e.h.syncStore().GetProfile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p.CommentTable = &extsync.CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "Text"}
	p.Feedback = &extsync.Feedback{Actions: true}
	if err := e.h.syncStore().SaveProfile(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	out, isErr := e.call("sync_profile_draft", map[string]any{"profile_id": id, "spec": mcpSyncSpec()})
	if !isErr || !strings.Contains(out, "Maßnahmen brauchen eine Kommentartabelle") {
		t.Fatalf("KI-Entwurf ohne Kommentartabelle: %v %s", isErr, out)
	}
	if g, _ := e.h.syncStore().GetProfile(ctx, id); g.CommentTable == nil || !g.Feedback.Active() {
		t.Fatalf("abgelehnt, aber geändert: %+v %+v", g.CommentTable, g.Feedback)
	}
}

func TestSyncFeedbackPermissions(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	var asked []string
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { asked = append(asked, p); return false }}
	if w := syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, url.Values{"fb_sent": {"1"}}, false); w.Code != http.StatusForbidden {
		t.Errorf("ohne sync.edit: Status %d", w.Code)
	}
	if len(asked) == 0 || asked[len(asked)-1] != permSyncEdit {
		t.Errorf("geprüft %v, erwartet %s", asked, permSyncEdit)
	}
	// Prüfung am Tor mit der Abteilung des Profils (fremdes Profil: 403 am Tor).
	_, perm, ref, gotID, hit := matchGate("POST", "/sync/"+id+"/feedback-web")
	if !hit || perm != permSyncEdit || ref != syncRef || gotID != id {
		t.Errorf("Tor: %v %q %q %q", hit, perm, ref, gotID)
	}
	// Unbekanntes Profil: 404 wie bei den anderen Schritten.
	hh, _ := syncFeedbackHandler(t, true)
	if w := syncDo(hh.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, url.Values{"fb_sent": {"1"}}, false); w.Code != http.StatusNotFound {
		t.Errorf("unbekanntes Profil: Status %d", w.Code)
	}
	if w := syncDo(hh.SyncFeedbackWeb, "POST", "/sync/x/feedback-web", "x", url.Values{}, false); w.Code != http.StatusNotFound {
		t.Errorf("ungültige ID: Status %d", w.Code)
	}
}

// Ohne „Schreiben erlaubt“: Felder gesperrt mit Hinweis; eine eingeschaltete
// Rückmeldung lässt sich ausschalten.
func TestSyncFeedbackWithoutWrite(t *testing.T) {
	h, connID := syncFeedbackHandler(t, false)
	id := syncWithSource(t, h, connID)
	html := syncFeedbackPage(t, h, id, "feedback")
	wantAll(t, "Rückmeldung ohne Schreibrecht", html, "Schreiben ist an der Verbindung nicht erlaubt",
		`name="fb_close" value="1" disabled`, `name="fb_sent" value="1" disabled`)
	if strings.Contains(html, `name="fb_off"`) {
		t.Error("Ausschalten angeboten, obwohl nichts eingeschaltet ist")
	}
	if loc := syncLocation(t, syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, url.Values{"fb_sent": {"1"}, "fb_close": {"1"},
		"fb_done_col": {"resolved"}, "fb_done_value": {"1"}, "fb_open_value": {"0"}}, false)); !strings.Contains(loc, "Schreiben ist an der Verbindung nicht erlaubt") {
		t.Errorf("ohne Schreibrecht eingeschaltet: %s", loc)
	}
	p := syncGet(t, h, id)
	p.Feedback = &extsync.Feedback{Close: true, DoneColumn: "resolved", DoneValue: "1", OpenValue: "0"}
	if err := h.syncStore().SaveProfile(context.Background(), p, ""); err != nil {
		t.Fatal(err)
	}
	if html := syncFeedbackPage(t, h, id, "feedback"); !strings.Contains(html, `name="fb_off" value="1"`) {
		t.Fatal("eingeschaltete Rückmeldung ohne Schreibrecht lässt sich nicht ausschalten")
	}
	if loc := syncLocation(t, syncDo(h.SyncFeedbackWeb, "POST", "/sync/"+id+"/feedback-web", id, url.Values{"fb_off": {"1"}}, false)); !strings.Contains(loc, "Rückmeldung ausgeschaltet") {
		t.Fatalf("Ausschalten: %s", loc)
	}
	if p := syncGet(t, h, id); p.Feedback == nil || p.Feedback.Active() || p.Feedback.DoneColumn != "resolved" || p.FeedbackFrom != nil {
		t.Errorf("ausgeschaltet: %+v %v", p.Feedback, p.FeedbackFrom)
	}
}

// Vorlagen: Rückmeldung und Spalte für „Lösung“ hin und zurück verlustfrei; ältere
// Vorlagen ändern daran nichts; ohne „Schreiben erlaubt“ ohne Rückmeldung mit Hinweis.
func TestSyncTemplateFeedback(t *testing.T) {
	h, connID := syncFeedbackHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx, req := context.Background(), httptest.NewRequest("POST", "/sync/"+id, nil)
	p := syncGet(t, h, id)
	p.CommentTable = &extsync.CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "Text", ResolvingColumn: "isResolvingComment"}
	p.Feedback = &extsync.Feedback{Close: true, DoneColumn: "resolved", DoneValue: "1", OpenValue: "0", EndColumn: "FaultEnd", ByColumn: "resolvedBy",
		Only: extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{{Column: "needsresolvement", Op: extsync.RuleTrue}}}}}, Actions: true}
	if err := h.syncStore().SaveProfile(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	p = syncGet(t, h, id)
	tpl, err := h.syncTemplateFromProfile(ctx, req, p)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tpl)
	for _, w := range []string{`"feedback":{"close":true,"done_column":"resolved"`, `"resolving_column":"isResolvingComment"`, `"actions":true`} {
		if !strings.Contains(string(raw), w) {
			t.Errorf("Vorlage ohne %s: %s", w, raw)
		}
	}
	parsed, err := extsync.ParseTemplate(raw)
	if err != nil {
		t.Fatal(err)
	}
	// In ein neues Profil: alles da.
	n := &extsync.Profile{Name: "zz-fb-neu " + time.Now().Format("150405.000000"), ConnectionID: connID}
	res, err := h.syncApplyTemplate(ctx, req, n, parsed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_profiles WHERE id = $1::uuid`, res.ProfileID)
	})
	got := syncGet(t, h, res.ProfileID)
	if !reflect.DeepEqual(got.Feedback, p.Feedback) || got.CommentTable == nil || got.CommentTable.ResolvingColumn != "isResolvingComment" || got.FeedbackFrom == nil {
		t.Fatalf("hin und zurück: %+v / %+v / %v", got.Feedback, got.CommentTable, got.FeedbackFrom)
	}
	if len(res.Notes) != 0 {
		t.Errorf("Hinweise: %v", res.Notes)
	}

	// Ältere Vorlage (ohne feedback, ohne resolving_column): an einem Profil ohne
	// Rückmeldung entsteht keine, an einem mit bleibt sie.
	old := *parsed
	old.Feedback = nil
	ct := *old.CommentTable
	ct.ResolvingColumn = nil
	old.CommentTable = &ct
	n2 := &extsync.Profile{Name: "zz-fb-alt " + time.Now().Format("150405.000000"), ConnectionID: connID}
	res2, err := h.syncApplyTemplate(ctx, req, n2, &old)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_profiles WHERE id = $1::uuid`, res2.ProfileID)
	})
	if g := syncGet(t, h, res2.ProfileID); g.Feedback != nil || g.FeedbackFrom != nil || g.CommentTable.ResolvingColumn != "" {
		t.Errorf("alte Vorlage hat Neues gesetzt: %+v %v %+v", g.Feedback, g.FeedbackFrom, g.CommentTable)
	}
	before := syncGet(t, h, id)
	if _, err := h.syncApplyTemplate(ctx, req, before, &old); err != nil {
		t.Fatal(err)
	}
	if g := syncGet(t, h, id); !reflect.DeepEqual(g.Feedback, p.Feedback) || g.CommentTable.ResolvingColumn != "isResolvingComment" {
		t.Errorf("alte Vorlage hat die Rückmeldung verändert: %+v %+v", g.Feedback, g.CommentTable)
	}

	// Rückmeldung mit Maßnahmen, aber ohne Kommentartabelle: abgelehnt.
	noCT := *parsed
	noCT.CommentTable, noCT.CommentRules = nil, nil
	n3 := &extsync.Profile{Name: "zz-fb-noct " + time.Now().Format("150405.000000"), ConnectionID: connID}
	if _, err := h.syncApplyTemplate(ctx, req, n3, &noCT); err == nil || !strings.Contains(err.Error(), "Maßnahmen brauchen eine Kommentartabelle") {
		t.Errorf("Maßnahmen ohne Kommentartabelle: %v", err)
	}

	// Verbindung ohne „Schreiben erlaubt“: Profil ohne Rückmeldung, mit Hinweis.
	hw, connW := syncFeedbackHandler(t, false)
	closeOnly := noCT
	fb := *parsed.Feedback
	fb.Actions = false
	closeOnly.Feedback = &fb
	n4 := &extsync.Profile{Name: "zz-fb-ro " + time.Now().Format("150405.000000"), ConnectionID: connW}
	res4, err := hw.syncApplyTemplate(ctx, req, n4, &closeOnly)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = hw.db.Exec(context.Background(), `DELETE FROM sync_profiles WHERE id = $1::uuid`, res4.ProfileID)
	})
	g := syncGet(t, hw, res4.ProfileID)
	if g.Feedback.Active() || g.FeedbackFrom != nil {
		t.Errorf("ohne Schreibrecht mit Rückmeldung angelegt: %+v %v", g.Feedback, g.FeedbackFrom)
	}
	if len(res4.Notes) != 1 || !strings.Contains(res4.Notes[0], "Rückmeldung") || !strings.Contains(syncApplyNotice(res4), "Schreiben") {
		t.Errorf("Hinweis fehlt: %v / %q", res4.Notes, syncApplyNotice(res4))
	}
}

// KI-Zugang: Lesen zeigt die Rückmeldung, der Entwurf setzt sie; scharf schaltet er nie.
func TestMCPSyncFeedback(t *testing.T) {
	e := newMCPSyncEnv(t)
	syncFeedbackColumns(e.ff.tables)
	e.ff.rows[0]["resolved"], e.ff.rows[0]["FaultEnd"], e.ff.rows[0]["resolvedBy"], e.ff.rows[0]["needsresolvement"] = false, nil, nil, true
	ctx := context.Background()
	spec := mcpSyncSpec()
	spec["feedback"] = map[string]any{"close": true, "done_column": "RESOLVED", "done_value": "1", "open_value": "0", "end_column": "faultend",
		"by_column": "resolvedby", "only": map[string]any{"any": []any{map[string]any{"all": []any{map[string]any{"col": "NeedsResolvement", "op": "true"}}}}}}
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-fb2 " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": spec})
	id, _ := m["profile_id"].(string)
	p, err := e.h.syncStore().GetProfile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Feedback == nil || !p.Feedback.Close || p.Feedback.DoneColumn != "resolved" || p.Feedback.EndColumn != "FaultEnd" || p.Feedback.ByColumn != "resolvedBy" ||
		len(p.Feedback.Only.Any) != 1 || p.Feedback.Only.Any[0].All[0].Column != "needsresolvement" {
		t.Fatalf("Entwurf: %+v", p.Feedback)
	}
	if p.State != extsync.StateDraft || p.NotifyFrom != nil {
		t.Errorf("Entwurf scharf? %s %v", p.State, p.NotifyFrom)
	}
	m = e.obj("sync_profile", map[string]any{"id": id})
	fbOut, _ := m["feedback"].(map[string]any)
	if fbOut == nil || fbOut["close"] != true || fbOut["done_column"] != "resolved" || fbOut["active_since"] == nil ||
		!strings.Contains(mcpMust(json.Marshal(fbOut)), "needsresolvement") {
		t.Errorf("sync_profile ohne Rückmeldung: %v", m["feedback"])
	}
	// Vorlage aus dem Profil trägt die Rückmeldung (Schema kennt sie).
	tl, _ := mcpLookup("sync_template_save")
	if s := mcpMust(json.Marshal(tl.Schema)); !strings.Contains(s, `"feedback"`) || !strings.Contains(s, "resolving_column") {
		t.Errorf("Schema der Vorlage ohne Rückmeldung: %s", s)
	}
	// Trockenlauf zeigt, was die Rückmeldung schriebe.
	m = e.obj("sync_test_dry", map[string]any{"profile_id": id})
	if s, _ := m["feedback"].(string); !strings.Contains(s, "Beim Beenden") || m["feedback_sql"] == nil {
		t.Errorf("Trockenlauf ohne Rückmeldung: %v", m)
	}
}

// Test und Betrieb zeigen die Rückmeldung und die neuen Arten der Warteliste.
func TestSyncFeedbackInTestAndOps(t *testing.T) {
	allow := true
	h, connID, _ := syncOpsHandler(t, &allow)
	id := syncOpsProfile(t, h, connID, "beides")
	ctx := context.Background()
	store := h.syncStore()
	l := syncLinked(t, h, id, `["17"]`, "22222222-2222-4222-8222-222222222222")
	for _, e := range []struct {
		kind    string
		payload map[string]any
	}{{extsync.KindClose, map[string]any{}}, {extsync.KindReopen, map[string]any{}}, {extsync.KindComment, map[string]any{"action": true}},
		{extsync.KindComment, map[string]any{}}} {
		if err := store.Enqueue(ctx, l.ID, e.kind, e.payload); err != nil {
			t.Fatal(err)
		}
	}
	p := syncGet(t, h, id)
	maps, _ := store.ListMaps(ctx, id)
	ov := h.syncOpsView(ctx, p, maps, true)
	var kinds []string
	for _, r := range ov.Entries {
		kinds = append(kinds, r.Kind)
	}
	if strings.Join(kinds, ",") != "Beendet,Wieder geöffnet,Maßnahme,Kommentar" {
		t.Errorf("Arten der Warteliste: %v", kinds)
	}

	// Test: Satz, Befehl und Werte der Rückmeldung im Ergebnis.
	dry := syncDryView(p, extsync.DryStageResult{Passed: true, NeedsOutbound: true, Outbound: &extsync.DryOut{
		Feedback: "Beim Beenden: Resolved = 1", FeedbackSQL: "UPDATE [dbo].[Meldungen] SET [Resolved] = @p1", FeedbackParams: []string{"1"}}})
	wr := &SyncWriteView{OK: true, RolledBack: true, FeedbackStatement: "UPDATE [dbo].[Meldungen] SET [Resolved] = @p9", FeedbackParams: []string{"true"}}
	out := renderPage(t, loadTestTemplates(t), "sync_profile", SyncProfileData{P: p, Tab: "test", CanEdit: true, StateLabel: "Entwurf",
		Test: &SyncTestView{NeedsWrite: true, AllowWrite: true, Dry: dry, Write: wr}})
	wantAll(t, "Test", out, "Beim Beenden: Resolved = 1", "UPDATE [dbo].[Meldungen] SET [Resolved] = @p1", "UPDATE [dbo].[Meldungen] SET [Resolved] = @p9",
		`<span class="sy-mono">true</span>`, "Rückmeldung")
}
