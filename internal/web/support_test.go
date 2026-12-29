package web

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/pkg/config"
)

func supportValid() supportRequest {
	return supportRequest{Company: "Muster GmbH", Contact: "Erika Muster", Email: "erika@muster.example", Phone: "0123 4567",
		Tier: "klein", Start: "2027-01-01", Onboarding: true, Message: "Hallo\nWelt", ReadTerms: true, VPN: true}
}

func TestSupportTierFor(t *testing.T) {
	for n, want := range map[int]string{0: "klein", 1: "klein", 50: "klein", 51: "mittel", 100: "mittel", 101: "gross", 5000: "gross"} {
		if got := supportTierFor(n); got != want {
			t.Errorf("%d Benutzer: %s statt %s", n, got, want)
		}
	}
	if len(supportTiers) != 3 {
		t.Fatalf("%d Stufen", len(supportTiers))
	}
	for i, want := range [][3]string{{"290 €", "2 Werktage", "4.500 €"}, {"490 €", "1 Werktag", "7.000 €"}, {"ab 890 €", "8 Stunden an Werktagen", "ab 10.000 €"}} {
		s := supportTiers[i]
		if s.Price != want[0] || s.Reaction != want[1] || s.Setup != want[2] {
			t.Errorf("Stufe %s: %+v", s.Key, s)
		}
	}
}

func TestSupportValidate(t *testing.T) {
	ok := supportValid()
	if msg := ok.validate(); msg != "" {
		t.Fatalf("gültig abgelehnt: %s", msg)
	}
	min := supportRequest{Company: "A", Contact: "B", Email: "b@a.example", Tier: "gross", ReadTerms: true, VPN: true}
	if msg := min.validate(); msg != "" {
		t.Errorf("Mindestangaben abgelehnt: %s", msg)
	}
	long := strings.Repeat("x", 2001)
	for name, mod := range map[string]func(*supportRequest){
		"ohne Firma":          func(q *supportRequest) { q.Company = "  " },
		"ohne Ansprechperson": func(q *supportRequest) { q.Contact = "" },
		"ohne E-Mail":         func(q *supportRequest) { q.Email = "" },
		"E-Mail mit Name":     func(q *supportRequest) { q.Email = "Erika <erika@muster.example>" },
		"E-Mail mit Umbruch":  func(q *supportRequest) { q.Email = "a@b.example\r\nBcc: x@y.example" },
		"E-Mail zwei":         func(q *supportRequest) { q.Email = "a@b.example, c@d.example" },
		"Firma mit Umbruch":   func(q *supportRequest) { q.Company = "A\r\nBcc: x@y.example" },
		"Stufe unbekannt":     func(q *supportRequest) { q.Tier = "riesig" },
		"Datum unsinnig":      func(q *supportRequest) { q.Start = "morgen" },
		"Nachricht zu lang":   func(q *supportRequest) { q.Message = long },
		"Firma zu lang":       func(q *supportRequest) { q.Company = long },
		"nicht gelesen":       func(q *supportRequest) { q.ReadTerms = false },
		"VPN nicht bestätigt": func(q *supportRequest) { q.VPN = false },
	} {
		q := supportValid()
		mod(&q)
		if q.validate() == "" {
			t.Errorf("%s: angenommen", name)
		}
	}
}

// Die Mail enthält die Angaben des Formulars, PDH-Version und Benutzerzahl – sonst nichts.
func TestSupportMailContent(t *testing.T) {
	q := supportValid()
	q.Company = `Muster <b>& Co`
	subject, html := supportMail(q, "9.9.9", 42)
	if !strings.Contains(subject, "Muster <b>& Co") || !strings.Contains(subject, "Klein") {
		t.Errorf("Betreff: %s", subject)
	}
	for _, want := range []string{"Muster &lt;b&gt;&amp; Co", "Erika Muster", "erika@muster.example", "0123 4567", "01.01.2027",
		"9.9.9", "42", "Hallo", "Welt", "kein Vertragsschluss", "VPN"} {
		if !strings.Contains(html, want) {
			t.Errorf("Mail ohne %q", want)
		}
	}
	if _, h2 := supportMail(q, "9.9.9", -1); !strings.Contains(h2, "unbekannt") {
		t.Error("unbekannte Benutzerzahl")
	}
}

func TestSupportMailto(t *testing.T) {
	q := supportValid()
	q.Message = "a&b=c?d #e + f"
	u, err := url.Parse(string(supportMailto(q, "9.9.9", 3)))
	if err != nil || u.Scheme != "mailto" || u.Opaque != supportMailTo {
		t.Fatalf("%v %+v", err, u)
	}
	if strings.Contains(u.RawQuery, "+") {
		t.Errorf("Leerzeichen als + kodiert: %s", u.RawQuery)
	}
	v, err := url.ParseQuery(u.RawQuery)
	if err != nil || !strings.Contains(v.Get("body"), "a&b=c?d #e + f") || !strings.Contains(v.Get("subject"), "Muster GmbH") {
		t.Errorf("%v %v", err, v)
	}
	if empty := string(supportMailto(supportRequest{}, "9.9.9", 3)); !strings.HasPrefix(empty, "mailto:"+supportMailTo+"?subject=") {
		t.Errorf("leer: %s", empty)
	}
}

// Antwortadresse im SMTP-Kopf; Absender ohne Firmennamen aus den Stammdaten. Kein echter Versand.
func TestSendMailReplyToSMTP(t *testing.T) {
	var from string
	var to []string
	var raw string
	h := &Handler{}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "smtp.invalid", From: "pdh@muster.example"})
	h.mailRawSMTPFn = func(f string, rcpt []string, b []byte) error {
		from, to, raw = f, rcpt, string(b)
		return nil
	}
	if err := h.sendMailReplyTo([]string{supportMailTo}, "erika@muster.example", "Äöü\r\nBcc: x@y.example", "<p>x</p>"); err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(raw, "\r\n\r\n")
	if from != "pdh@muster.example" || len(to) != 1 || to[0] != "michael@strobl-home.net" {
		t.Errorf("Umschlag: %s %v", from, to)
	}
	if !strings.Contains(head, "Reply-To: erika@muster.example\r\n") || strings.Contains(head, "\r\nBcc:") {
		t.Errorf("Kopf: %s", head)
	}
	dec := new(mime.WordDecoder)
	for _, l := range strings.Split(head, "\r\n") {
		if s, ok := strings.CutPrefix(l, "Subject: "); ok {
			if got, err := dec.DecodeHeader(s); err != nil || !strings.HasPrefix(got, "Äöü") {
				t.Errorf("Betreff %q %v", got, err)
			}
		}
	}
	// ohne Antwortadresse bleibt der Kopf wie bisher
	if err := h.sendMailRaw([]string{"a@b.example"}, "s", "x"); err != nil || strings.Contains(raw, "Reply-To") {
		t.Errorf("sendMailRaw: %v", err)
	}
	if err := h.sendMailReplyTo([]string{"a@b.example"}, "x@y.example\r\nBcc: z@y.example", "s", "x"); err == nil {
		t.Error("Antwortadresse mit Umbruch angenommen")
	}
}

func TestSupportRights(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	r := chi.NewRouter()
	h.supportRoutes(r)
	for _, c := range []struct{ method, path string }{
		{"GET", "/admin/support"}, {"GET", "/admin/support/druck/vertrag"}, {"GET", "/admin/support/pdf/vertrag"}, {"POST", "/admin/support/anfrage"},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader("firma=x"))
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u1", Role: "manager"}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", c.method, c.path, rec.Code)
		}
	}
}

func TestSupportDocRoutes(t *testing.T) {
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == permSupport }, tmpl: loadTestTemplates(t)}
	r := chi.NewRouter()
	h.supportRoutes(r)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	if rec := get("/admin/support/pdf/vertrag"); rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "Supportvertrag-PDH.pdf") {
		t.Errorf("PDF: %d %v", rec.Code, rec.Header())
	}
	if rec := get("/admin/support/druck/haftung"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Kein Sicherheitssystem") ||
		!strings.Contains(rec.Body.String(), "data-pp=\"sheet\"") {
		t.Errorf("Druck: %d", rec.Code)
	}
	for _, p := range []string{"/admin/support/pdf/anderes", "/admin/support/druck/anderes"} {
		if rec := get(p); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}

// Eine fremde Seite darf keine Anfrage auslösen.
func TestSupportRejectsCrossSite(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	req := httptest.NewRequest("POST", "/admin/support/anfrage", strings.NewReader("firma=x"))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.SupportRequestWeb(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("%d", rec.Code)
	}
}

func TestSupportNavAndGate(t *testing.T) {
	d, ok := navDefByKey("support")
	if !ok || d.Href != "/admin/support" || !d.show(&BaseData{navCan: func(p string) bool { return p == permSupport }}) ||
		d.show(&BaseData{navCan: func(string) bool { return false }}) {
		t.Error("Menüeintrag Support hängt nicht am Recht support.manage")
	}
	_, perm, ref, _, hit := matchGate("POST", "/admin/support/anfrage")
	if !hit || perm != permSupport || ref != gateEverywhere {
		t.Errorf("Rechte-Sperre: %v %q %q", hit, perm, ref)
	}
	if leaf, ok := settingsLeafFor("/admin/support", url.Values{}); !ok || leaf != "nav:support" {
		t.Errorf("Einstellbaum: %q %v", leaf, ok)
	}
}

func TestSupportPageRender(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		b := BaseData{Lang: "de", Page: "support", NewFrame: newFrame}
		d := supportPageData(b, companyProfile{Name: "Muster GmbH"}, 60, true)
		d.Form = supportValid()
		d.Requests = []supportRow{
			{When: "15.12.2026 09:00", Company: "Muster GmbH", Tier: "Mittel", Sent: true},
			{When: "15.12.2026 08:00", Company: "Muster GmbH", Tier: "Mittel", Error: "Zeitüberschreitung", Mailto: supportMailto(supportValid(), "1", 1)},
		}
		out := renderFrameForTest(t, "support", d)
		for _, want := range []string{"kostenlos", "freiwillige Spende", "290 €", "490 €", "ab 890 €", "4.500 €", "7.000 €", "ab 10.000 €",
			"Passt zur heutigen Benutzerzahl", "Supportvertrag anfragen", "kein Vertragsschluss", "VPN", `action="/admin/support/anfrage"`,
			"/admin/support/pdf/vertrag", "/admin/support/druck/haftung", "gesendet", "Versand fehlgeschlagen", "mailto:michael@strobl-home.net",
			"Muster GmbH", "Es ist kein Mailversand eingerichtet"} {
			if want == "Es ist kein Mailversand eingerichtet" {
				if strings.Contains(out, want) {
					t.Errorf("neu=%v: Hinweis trotz Mailversand", newFrame)
				}
				continue
			}
			if !strings.Contains(out, want) {
				t.Errorf("neu=%v: Seite ohne %q", newFrame, want)
			}
		}
		if strings.Count(out, "sp-tier is-current") != 1 || !strings.Contains(out, `id="sp-tier-mittel"`) {
			t.Errorf("neu=%v: genau eine Stufe markiert", newFrame)
		}
		if strings.Contains(out, "#ZgotmplZ") {
			t.Errorf("neu=%v: Adresse verworfen", newFrame)
		}
		d.MailReady = false
		if out := renderFrameForTest(t, "support", d); !strings.Contains(out, "Es ist kein Mailversand eingerichtet") {
			t.Errorf("neu=%v: Hinweis ohne Mailversand fehlt", newFrame)
		}
	}
}

// Die Antwortadresse der Anfrage geht auch über Microsoft Graph mit.
func TestSupportReplyToGraph(t *testing.T) {
	h, got := graphTestHandler(t, http.StatusAccepted, "")
	if err := h.sendMailReplyTo([]string{supportMailTo}, "erika@muster.example", "Betreff", "<p>Hallo</p>"); err != nil {
		t.Fatal(err)
	}
	msg, _ := (*got)["message"].(map[string]any)
	reply, _ := msg["replyTo"].([]any)
	if len(reply) != 1 || !strings.Contains(fmt.Sprint(reply[0]), "erika@muster.example") {
		t.Fatalf("replyTo: %v", msg["replyTo"])
	}
}

// Zeilenumbrüche aus abgewiesenen Eingaben kommen nie in den Betreff.
func TestSupportSubjectSingleLine(t *testing.T) {
	q := supportValid()
	q.Company = "Muster\r\nGmbH\nBcc: x"
	if s := supportSubject(q); strings.ContainsAny(s, "\r\n") {
		t.Errorf("%q", s)
	}
}

// Lange Betreffzeilen mit Umlauten bleiben auch Q-kodiert unter dem Zeilenlimit von 998 Zeichen
// (Go faltet kodierte Wörter nicht) und lesen sich zurück.
func TestSupportSubjectLongHeader(t *testing.T) {
	q := supportValid()
	q.Company = strings.Repeat("Ä€", 100)
	subj := supportSubject(q)
	enc := mime.QEncoding.Encode("utf-8", subj)
	if len(enc) > 900 || strings.Contains(enc, "\n") {
		t.Errorf("Kopfzeile mit %d Zeichen", len(enc))
	}
	if dec, err := new(mime.WordDecoder).DecodeHeader(enc); err != nil || dec != subj {
		t.Errorf("%v %q", err, dec)
	}
}
