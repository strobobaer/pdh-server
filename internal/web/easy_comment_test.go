package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const ecAsset = "11111111-1111-4111-8111-111111111111"
const ecRec = "22222222-2222-4222-8222-222222222222"

// Kürzel oder Name: freiwillig, bei Eingabe mindestens 3 Buchstaben (Zahlen und Leerzeichen zählen nicht).
func TestEasyCommentValidate(t *testing.T) {
	ok := easyCommentIn{Kind: "fault", ID: ecRec, Text: " Band läuft wieder ", Name: " Ayşe "}
	if err := easyCommentValidate(&ok); err != nil || ok.Name != "Ayşe" || ok.Text != "Band läuft wieder" {
		t.Fatalf("gültig abgelehnt: %v %+v", err, ok)
	}
	if err := easyCommentValidate(&easyCommentIn{Kind: "ticket", ID: ecRec, Text: "abc"}); err != nil {
		t.Errorf("ohne Namen abgelehnt: %v", err)
	}
	for field, bad := range map[string]easyCommentIn{
		"kind": {Kind: "task", ID: ecRec, Text: "abc"},
		"id":   {Kind: "fault", ID: "x", Text: "abc"},
		"text": {Kind: "fault", ID: ecRec, Text: "ab"},
		"name": {Kind: "fault", ID: ecRec, Text: "abc", Name: "MK"},
	} {
		if err := easyCommentValidate(&bad); err == nil || err.Error() != field {
			t.Errorf("%s: Fehler erwartet, erhalten %v", field, err)
		}
	}
	for _, name := range []string{"12 3", "A. B.", "--"} { // weniger als 3 Buchstaben
		if err := easyCommentValidate(&easyCommentIn{Kind: "fault", ID: ecRec, Text: "abc", Name: name}); err == nil || err.Error() != "name" {
			t.Errorf("Name %q: erwartet name, erhalten %v", name, err)
		}
	}
	if err := easyCommentValidate(&easyCommentIn{Kind: "fault", ID: ecRec, Text: "abc", Name: "A. Bey"}); err != nil {
		t.Errorf("A. Bey: %v", err)
	}
	long := strings.Repeat("ä", easyCommentMaxLen+1)
	if err := easyCommentValidate(&easyCommentIn{Kind: "fault", ID: ecRec, Text: long}); err == nil || err.Error() != "text" {
		t.Errorf("zu langer Text: %v", err)
	}
	if err := easyCommentValidate(&easyCommentIn{Kind: "fault", ID: ecRec, Text: "abc", Name: strings.Repeat("a", easyNameMaxLen+1)}); err == nil || err.Error() != "name" {
		t.Errorf("zu langer Name: %v", err)
	}
}

func TestEasyCommentCompose(t *testing.T) {
	in := easyCommentIn{Name: "Ayşe", Text: "Bant tekrar çalışıyor"}
	got := easyCommentCompose(in, "Band läuft wieder", "Türkçe", true)
	if !strings.HasPrefix(got, "Ayşe: Band läuft wieder") || !strings.Contains(got, "Original (Türkçe)") || strings.Contains(got, "\n\n") {
		t.Errorf("Übersetzung:\n%q", got)
	}
	if got := easyCommentCompose(easyCommentIn{Text: "Kette gerissen"}, "Kette gerissen", "Deutsch", true); got != "Kette gerissen" {
		t.Errorf("deutsch ohne Namen: %q", got)
	}
	if got := easyCommentCompose(in, "", "Türkçe", false); !strings.Contains(got, "Übersetzung nicht verfügbar") {
		t.Errorf("ohne Übersetzung: %q", got)
	}
}

func TestScanJumpNext(t *testing.T) {
	good := "/a/" + ecAsset + "?fertig=fault:" + ecRec
	if a, k, id, ok := scanJumpNext(good); !ok || a != ecAsset || k != "fault" || id != ecRec {
		t.Errorf("gültig: %v %v %v %v", a, k, id, ok)
	}
	for _, bad := range []string{"/a/" + ecAsset, "/a/" + ecAsset + "?fertig=task:" + ecRec, "/a/" + ecAsset + "?fertig=fault:x",
		"/a/" + ecAsset + "?fertig=fault:" + ecRec + "&x=1", "//evil/a/" + ecAsset + "?fertig=fault:" + ecRec, "/faults/" + ecRec} {
		if _, _, _, ok := scanJumpNext(bad); ok {
			t.Errorf("%q darf kein Sprung sein", bad)
		}
	}
	// das Ziel übersteht loginNext unverändert
	if loginNext(good) != good {
		t.Error("loginNext verändert das Sprungziel")
	}
}

// Rücksprung nach der Anmeldung: nur das Sprungziel markiert die Sitzung, jede andere Anmeldung räumt den Merker weg.
func TestScanJumpMarkAndStrict(t *testing.T) {
	h := &Handler{}
	rec := httptest.NewRecorder()
	h.scanJumpMark(rec, httptest.NewRequest("POST", "/login", nil), "/a/"+ecAsset+"?fertig=ticket:"+ecRec)
	var set *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == scanJumpCookie && c.MaxAge > 0 {
			set = c
		}
	}
	if set == nil || !set.HttpOnly {
		t.Fatalf("Merker nicht gesetzt: %v", rec.Result().Cookies())
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(set)
	if !scanStrict(r) {
		t.Error("Sprung-Sitzung nicht streng")
	}
	if scanStrict(httptest.NewRequest("GET", "/", nil)) {
		t.Error("normale Sitzung streng")
	}
	rec = httptest.NewRecorder()
	h.scanJumpMark(rec, httptest.NewRequest("POST", "/login", nil), "/")
	for _, c := range rec.Result().Cookies() {
		if c.Name == scanJumpCookie && c.MaxAge > 0 {
			t.Error("normale Anmeldung setzt den Merker")
		}
	}
}

// Abmeldung nach X Minuten: nur Sprung-Sitzungen, erst nach dem Fertigmelden, Vorgabe 2 Minuten.
func TestScanJumpAutoLogout(t *testing.T) {
	h := &Handler{}
	if got := h.scanJumpMinutes(t.Context()); got != 2 {
		t.Fatalf("Vorgabe = %d", got)
	}
	_ = h.setUpdateSetting(t.Context(), KeyScanJumpLogoutMin, "5")
	if got := h.scanJumpMinutes(t.Context()); got != 5 {
		t.Errorf("eingestellt = %d", got)
	}
	_ = h.setUpdateSetting(t.Context(), KeyScanJumpLogoutMin, "999")
	if got := h.scanJumpMinutes(t.Context()); got != 2 {
		t.Errorf("außerhalb = %d", got)
	}
	// ohne Merker: keine Abmeldezeit
	rec := httptest.NewRecorder()
	if n := h.scanJumpStart(rec, httptest.NewRequest("POST", "/complete/fault/x", nil)); n != 0 || len(rec.Result().Cookies()) != 0 {
		t.Errorf("normale Sitzung: %d %v", n, rec.Result().Cookies())
	}
	// mit Merker: Cookie mit Ablaufzeit in der Zukunft, danach fällig
	req := httptest.NewRequest("POST", "/complete/fault/x", nil)
	req.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: "1"})
	rec = httptest.NewRecorder()
	if n := h.scanJumpStart(rec, req); n != 2 {
		t.Fatalf("Minuten = %d", n)
	}
	var until *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == scanJumpUntilCookie {
			until = c
		}
	}
	if until == nil {
		t.Fatal("Abmeldezeit fehlt")
	}
	next := httptest.NewRequest("GET", "/", nil)
	next.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: "1"})
	next.AddCookie(until)
	if scanJumpDue(next) {
		t.Error("sofort fällig")
	}
	past := httptest.NewRequest("GET", "/", nil)
	past.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: "1"})
	past.AddCookie(&http.Cookie{Name: scanJumpUntilCookie, Value: strconv.FormatInt(time.Now().Add(-time.Second).Unix(), 10)})
	if !scanJumpDue(past) {
		t.Error("abgelaufen, aber nicht fällig")
	}
	// ohne Merker nie (eine andere, normale Sitzung läuft weiter)
	plain := httptest.NewRequest("GET", "/", nil)
	plain.AddCookie(&http.Cookie{Name: scanJumpUntilCookie, Value: "1"})
	if scanJumpDue(plain) {
		t.Error("normale Sitzung wird abgemeldet")
	}
	// Abmelden und Aufräumen löschen beide Merker
	rec = httptest.NewRecorder()
	clearSessionCookies(rec)
	cleared := 0
	for _, c := range rec.Result().Cookies() {
		if (c.Name == scanJumpCookie || c.Name == scanJumpUntilCookie) && c.MaxAge < 0 {
			cleared++
		}
	}
	if cleared != 2 {
		t.Errorf("gelöschte Merker: %d", cleared)
	}
}

// Die Abteilungsgrenze der Administratoren gilt auch für /a/, /work/ und /complete/.
func TestAdminHomeRecordReScanPaths(t *testing.T) {
	for p, ref := range map[string]string{
		"/a/" + ecAsset:                       "infrastructure",
		"/work/fault/" + ecRec + "/feed":      "fault",
		"/work/ticket/" + ecRec + "/feed":     "ticket",
		"/complete/fault/" + ecRec:            "fault",
		"/complete/maintenance/" + ecRec:      "maintenance_task",
		"/complete/ticket/" + ecRec + "/steps/1": "ticket",
	} {
		m := adminHomeRecordRe.FindStringSubmatch(p)
		if m == nil || adminHomeRefType[strings.ToLower(m[1])] != ref || m[2] != ecRec && m[2] != ecAsset {
			t.Errorf("%s: %v, erwartet %s", p, m, ref)
		}
	}
	for _, p := range []string{"/a/labels", "/work/fault", "/complete/fault", "/e/" + ecAsset} {
		if adminHomeRecordRe.MatchString(p) {
			t.Errorf("%s darf nicht passen", p)
		}
	}
}

// Die Easy-Seite zeigt mit offenen Meldungen die Auswahl, ohne sie bleibt sie wie bisher; alles übersetzt.
func TestEasyPageCommentChoice(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	render := func(lang string, d EasyPageData) string {
		c, _ := tmpl.Clone()
		c = bindLang(c, lang)
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "easy.gohtml")); err != nil {
			t.Fatal(err)
		}
		d.Lang = lang
		var buf bytes.Buffer
		if err := c.ExecuteTemplate(&buf, "easy.gohtml", d); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		checkScripts(t, "easy", buf.String())
		return buf.String()
	}
	base := EasyPageData{AssetID: ecAsset, AssetName: "Bandsäge 2", LoginURL: "/login?next=/a/" + ecAsset}
	plain := render("de", base)
	if strings.Contains(plain, `id="ez-comment"`) || strings.Contains(plain, `id="ez-choose"`) || strings.Contains(plain, `id="ez-new" hidden`) {
		t.Error("ohne offene Meldungen darf es keine Kommentar-Auswahl geben")
	}
	withOpen := base
	withOpen.CanComment = true
	withOpen.Open = []easyOpenItem{{Kind: "fault", ID: ecRec, Title: "Kette gerissen", Type: "Störung", Status: "Offen", Since: "21.12. 08:00", Where: "Linie 1"}}
	for _, lang := range []string{"de", "en", "tr", "ro", "mk"} {
		out := render(lang, withOpen)
		for _, want := range []string{`id="ez-choose"`, `id="ez-new" hidden`, `id="ez-comment"`, `data-kind="fault" data-id="` + ecRec + `"`, "Kette gerissen",
			`id="ezc-name"`, `id="ezc-website"`, "/comment", "pdh_scan_draft", `?fertig=`, `\p{L}`, `maxlength="2000"`} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: Seite ohne %q", lang, want)
			}
		}
		if lang == "en" && !strings.Contains(out, "Comment on a report") {
			t.Error("englische Oberfläche nicht übersetzt")
		}
		if lang == "de" && strings.Contains(out, "Comment on") {
			t.Error("deutsche Seite mit englischem Text")
		}
	}
}
