package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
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

// sessionReq: Anfrage mit gültigem Sitzungs-Cookie der Person uid (HS256 mit dem Geheimnis des Handlers).
func scanTestReq(t *testing.T, h *Handler, method, uid string) *http.Request {
	t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(h.jwtSecret))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, "/", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tok})
	return r
}

func scanJumpCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	var set *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == scanJumpCookie && c.MaxAge > 0 {
			set = c
		}
	}
	return set
}

// Rücksprung nach der Anmeldung: nur das Sprungziel markiert die Sitzung, jede andere Anmeldung räumt den Merker weg;
// der Merker ist an die Person gebunden und gegen Fälschung signiert.
func TestScanJumpMarkAndStrict(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	const uid = "33333333-3333-4333-8333-333333333333"
	rec := httptest.NewRecorder()
	h.scanJumpMark(rec, httptest.NewRequest("POST", "/login", nil), uid, "/a/"+ecAsset+"?fertig=ticket:"+ecRec)
	set := scanJumpCookieOf(rec)
	if set == nil || !set.HttpOnly {
		t.Fatalf("Merker nicht gesetzt: %v", rec.Result().Cookies())
	}
	r := scanTestReq(t, h, "GET", uid)
	r.AddCookie(set)
	if !h.scanStrict(r) {
		t.Error("Sprung-Sitzung nicht streng")
	}
	if h.scanStrict(scanTestReq(t, h, "GET", uid)) {
		t.Error("normale Sitzung streng")
	}
	// Merker einer anderen Person und gefälschter Ablauf gelten nicht
	other := scanTestReq(t, h, "GET", "44444444-4444-4444-8444-444444444444")
	other.AddCookie(set)
	if h.scanStrict(other) {
		t.Error("Merker einer anderen Person gilt")
	}
	until, sig, _ := strings.Cut(set.Value, ".")
	n, _ := strconv.ParseInt(until, 10, 64)
	forged := scanTestReq(t, h, "GET", uid)
	forged.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: strconv.FormatInt(n+86400, 10) + "." + sig})
	if h.scanStrict(forged) {
		t.Error("verlängerter Ablauf gilt")
	}
	// Höchstdauer ohne Fertigmelden
	if d := time.Until(time.Unix(n, 0)); d > scanJumpOpenMin*time.Minute || d < (scanJumpOpenMin-1)*time.Minute {
		t.Errorf("Höchstdauer = %v", d)
	}
	rec = httptest.NewRecorder()
	h.scanJumpMark(rec, httptest.NewRequest("POST", "/login", nil), uid, "/")
	if scanJumpCookieOf(rec) != nil {
		t.Error("normale Anmeldung setzt den Merker")
	}
}

// Abmeldung nach X Minuten: nur Sprung-Sitzungen; ohne Fertigmelden spätestens nach der Höchstdauer, danach nach X
// Minuten (Vorgabe 2), der Server entscheidet am signierten Zeitpunkt.
func TestScanJumpAutoLogout(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	const uid = "33333333-3333-4333-8333-333333333333"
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
	// ohne Merker: keine Abmeldezeit, nie fällig
	rec := httptest.NewRecorder()
	if n := h.scanJumpStart(rec, withUserCtx(scanTestReq(t, h, "POST", uid), &users.User{ID: uid})); n != 0 || len(rec.Result().Cookies()) != 0 {
		t.Errorf("normale Sitzung: %d %v", n, rec.Result().Cookies())
	}
	if h.scanJumpDue(scanTestReq(t, h, "GET", uid)) {
		t.Error("normale Sitzung wird abgemeldet")
	}
	// Sprung-Sitzung: sofort nicht fällig, nach dem Fertigmelden nach X Minuten (früher als die Höchstdauer)
	rec = httptest.NewRecorder()
	h.scanJumpMark(rec, httptest.NewRequest("POST", "/login", nil), uid, "/a/"+ecAsset+"?fertig=ticket:"+ecRec)
	req := withUserCtx(scanTestReq(t, h, "POST", uid), &users.User{ID: uid})
	req.AddCookie(scanJumpCookieOf(rec))
	if h.scanJumpDue(req) {
		t.Error("sofort fällig")
	}
	rec = httptest.NewRecorder()
	if n := h.scanJumpStart(rec, req); n != 2 {
		t.Fatalf("Minuten = %d", n)
	}
	c := scanJumpCookieOf(rec)
	if c == nil {
		t.Fatal("Abmeldezeit fehlt")
	}
	us, _, _ := strings.Cut(c.Value, ".")
	until, _ := strconv.ParseInt(us, 10, 64)
	if d := time.Until(time.Unix(until, 0)); d > 2*time.Minute || d < time.Minute+30*time.Second {
		t.Errorf("Abmeldung in %v", d)
	}
	// abgelaufen und signiert: fällig; abgelaufen ohne Signatur: nicht streng, nicht fällig
	past := time.Now().Add(-time.Second).Unix()
	due := scanTestReq(t, h, "GET", uid)
	due.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: strconv.FormatInt(past, 10) + "." + h.scanJumpSign(uid, past)})
	if !h.scanJumpDue(due) {
		t.Error("abgelaufen, aber nicht fällig")
	}
	unsigned := scanTestReq(t, h, "GET", uid)
	unsigned.AddCookie(&http.Cookie{Name: scanJumpCookie, Value: strconv.FormatInt(past, 10) + ".00"})
	if h.scanJumpDue(unsigned) {
		t.Error("ungültiger Merker meldet ab")
	}
	// Abmelden und Aufräumen löschen den Merker
	rec = httptest.NewRecorder()
	clearSessionCookies(rec)
	cleared := 0
	for _, c := range rec.Result().Cookies() {
		if c.Name == scanJumpCookie && c.MaxAge < 0 {
			cleared++
		}
	}
	if cleared != 1 {
		t.Errorf("gelöschte Merker: %d", cleared)
	}
}

// Alle Anmeldewege mit Sprungziel setzen den Merker, Override- und Wartungsanmeldung löschen ihn: Quelltextwächter,
// damit ein neuer Anmeldeweg nicht ohne Entscheidung hinzukommt.
func TestScanJumpEveryLoginPathDecides(t *testing.T) {
	for file, want := range map[string]string{
		"handler.go":         "scanJumpMark(w, r, user.ID",
		"sso_login.go":       "scanJumpMark(w, r, user.ID",
		"password_policy.go": "scanJumpMark(w, r, u.ID",
		"remember_device.go": "scanJumpMark(w, r, user.ID",
		"maint_lock.go":      "scanJumpClear(w)",
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s: %q fehlt", file, want)
		}
	}
	b, _ := os.ReadFile("handler.go")
	if n := strings.Count(string(b), "scanJumpMark(w, r, user.ID"); n != 2 {
		t.Errorf("handler.go: Kennwort und Karte erwartet, gefunden %d", n)
	}
	if n := strings.Count(string(b), "scanJumpClear(w) // Override"); n != 2 {
		t.Errorf("handler.go: beide Override-Anmeldungen löschen den Merker, gefunden %d", n)
	}
}

// Name: eine Zeile mit Buchstaben, Ziffern, Leerzeichen und - . ' (keine Umbrüche).
func TestEasyNameChars(t *testing.T) {
	for _, ok := range []string{"Ayşe Y.", "Jean-Luc", "O'Neil", "O’Neil", "Hans 2"} {
		if !easyNameChars(ok) {
			t.Errorf("%q abgelehnt", ok)
		}
	}
	for _, bad := range []string{"Max\nMustermann", "Max\tM", "<b>Max</b>", "Max;", "Max@x"} {
		if easyNameChars(bad) {
			t.Errorf("%q angenommen", bad)
		}
		in := easyCommentIn{Kind: "fault", ID: ecRec, Text: "abc", Name: bad}
		if err := easyCommentValidate(&in); err == nil {
			t.Errorf("%q: validate nimmt an", bad)
		}
	}
}

// Schreibweise der Adresse und des Vorgangs spielt für Zähler keine Rolle; die Zähler räumen auf und haben eine Obergrenze.
func TestEasyLimiterSweepAndCaps(t *testing.T) {
	in := easyCommentIn{Kind: "fault", ID: strings.ToUpper(ecRec), Text: "abc"}
	if err := easyCommentValidate(&in); err != nil || in.ID != ecRec {
		t.Errorf("Großschreibung: %v %q", err, in.ID)
	}
	l := &easyLimiter{hits: map[string][]time.Time{}}
	t0 := time.Now()
	for i := 0; i < 10; i++ {
		l.allow("k"+strconv.Itoa(i), 5, time.Hour, t0)
	}
	if len(l.hits) != 10 {
		t.Fatalf("Schlüssel = %d", len(l.hits))
	}
	l.allow("neu", 5, time.Hour, t0.Add(2*time.Hour)) // nach Ablauf: alte Schlüssel verschwinden
	if len(l.hits) != 1 {
		t.Errorf("nach Ablauf = %d Schlüssel", len(l.hits))
	}
	l.forget("neu")
	if len(l.hits) != 0 {
		t.Error("forget")
	}
	// Obergrenze: neue Schlüssel verdrängen den ältesten, bekannte laufen weiter
	full := &easyLimiter{hits: map[string][]time.Time{}, maxPer: time.Hour, lastSweep: t0}
	for i := 0; i < easyLimitMaxKeys; i++ {
		full.hits["x"+strconv.Itoa(i)] = []time.Time{t0.Add(time.Duration(i) * time.Millisecond)}
	}
	if !full.allow("fremd", 5, time.Hour, t0.Add(time.Second)) {
		t.Error("neuer Schlüssel über der Obergrenze abgewiesen")
	}
	if len(full.hits) != easyLimitMaxKeys {
		t.Errorf("Schlüssel = %d", len(full.hits))
	}
	if _, ok := full.hits["x0"]; ok {
		t.Error("ältester Schlüssel nicht verdrängt")
	}
	if !full.allow("x1", 5, time.Hour, t0.Add(time.Second)) {
		t.Error("bekannter Schlüssel abgewiesen")
	}
}

// Überlauf über allow(): Verdrängen in Einfügereihenfolge, nie Abweisen, Größe bleibt begrenzt.
func TestEasyLimiterOverflowEvictsOldest(t *testing.T) {
	l := &easyLimiter{hits: map[string][]time.Time{}}
	now := time.Now()
	for i := 0; i < easyLimitMaxKeys+10; i++ {
		if !l.allow("k"+strconv.Itoa(i), 5, time.Hour, now) {
			t.Fatalf("Schlüssel %d abgewiesen", i)
		}
	}
	if len(l.hits) != easyLimitMaxKeys {
		t.Fatalf("Schlüssel = %d", len(l.hits))
	}
	if _, ok := l.hits["k0"]; ok {
		t.Error("k0 nicht verdrängt")
	}
	if _, ok := l.hits["k"+strconv.Itoa(easyLimitMaxKeys+9)]; !ok {
		t.Error("neuester Schlüssel fehlt")
	}
}

// Die Zähler der Terminals sind ein eigener Namensraum: Fremde können sie weder füllen noch verdrängen.
func TestTerminalLimitIndependentOfGuestFlood(t *testing.T) {
	if terminalLimit == easyLimit {
		t.Fatal("Terminal-Zähler teilt sich den Zähler der Gäste")
	}
	key := "asset:" + strings.Repeat("a", 8) + "-flood"
	terminalLimit.forget(key)
	defer terminalLimit.forget(key)
	now := time.Now()
	for i := 0; i < 30; i++ {
		if !terminalLimit.allow(key, 30, time.Hour, now) {
			t.Fatalf("Terminal-Zähler zu früh voll: %d", i)
		}
	}
	for i := 0; i < easyLimitMaxKeys+100; i++ { // Gäste fluten ihren Zähler
		easyLimit.allow("flood"+strconv.Itoa(i), 5, time.Hour, now)
	}
	if terminalLimit.allow(key, 30, time.Hour, now) {
		t.Error("Zähler des Terminals wurde durch Gäste zurückgesetzt")
	}
	for i := 0; i < easyLimitMaxKeys+100; i++ {
		easyLimit.forget("flood" + strconv.Itoa(i))
	}
}

// IPv6 zählt je /64, IPv4 je Adresse; die Bremse der Meldungen und der Gast-Wege nutzen denselben Schlüssel.
func TestGuestAddrKeyIPv6Prefix(t *testing.T) {
	a, b := guestAddrKey("2001:db8:1:2:aaaa::1"), guestAddrKey("2001:db8:1:2:bbbb::9")
	if a != b || a != "2001:db8:1:2::/64" {
		t.Errorf("gleiches /64: %q %q", a, b)
	}
	if c := guestAddrKey("2001:db8:1:3::1"); c == a {
		t.Error("anderes /64 hat denselben Schlüssel")
	}
	if guestAddrKey("203.0.113.7") != "203.0.113.7" || guestAddrKey("::ffff:203.0.113.7") != "203.0.113.7" {
		t.Error("IPv4")
	}
}

// Die Abteilungsgrenze der Administratoren gilt auch für /a/, /work/ und /complete/.
func TestAdminHomeRecordReScanPaths(t *testing.T) {
	for p, ref := range map[string]string{
		"/a/" + ecAsset:                          "infrastructure",
		"/work/fault/" + ecRec + "/feed":         "fault",
		"/work/ticket/" + ecRec + "/feed":        "ticket",
		"/complete/fault/" + ecRec:               "fault",
		"/complete/maintenance/" + ecRec:         "maintenance_task",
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
