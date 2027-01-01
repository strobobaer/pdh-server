package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Terminal-Assistent, Muster (Aufgabe 2): Seite, CSS-Wächter, Haken in terminal.js, Skript mit node.

const (
	wizRoot = "00000000-0000-4000-8000-000000000001"
)

func wizID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n+100) }

// wizTestNodes: Wurzel mit 14 Unteranlagen K01…K14, K03 mit L1 und L2.
func wizTestNodes() (nodes []terminalWizNode, ids map[string]string) {
	ids = map[string]string{"Wurzel": wizRoot}
	nodes = []terminalWizNode{{ID: wizRoot, Name: "Wurzel"}}
	for i := 1; i <= 14; i++ {
		name := fmt.Sprintf("K%02d", i)
		ids[name] = wizID(i)
		nodes = append(nodes, terminalWizNode{ID: wizID(i), Name: name, Parent: wizRoot})
		if i == 3 {
			for j, l := range []string{"L1", "L2"} {
				ids[l] = wizID(50 + j)
				nodes = append(nodes, terminalWizNode{ID: wizID(50 + j), Name: l, Parent: wizID(i)})
			}
		}
	}
	return nodes, ids
}

func wizTestPage(nodes []terminalWizNode, pick string) terminalPage {
	return terminalPage{Mode: "assistent", Idle: 120, CardEvents: true, ManualLogin: "card_pin", PasswordButton: true, CardNotify: "[]",
		InfraID: wizRoot, Name: "Wurzel",
		Wiz: terminalWizPage{Fn: "probe", Title: "Probe", Can: true, Data: terminalWizData{
			Fn: "probe", Title: "Probe", Root: wizRoot, RootName: "Wurzel", Nodes: nodes, Pick: pick,
			Card: false, Person: "", Device: true, Home: "/terminal/info", Back: "/terminal/neu"}}}
}

func wizRender(t *testing.T, d terminalPage) string {
	t.Helper()
	h, _ := terminalTestHandler(t)
	rec := httptest.NewRecorder()
	h.renderTerminal(rec, d)
	if rec.Code != 200 {
		t.Fatalf("Status %d", rec.Code)
	}
	return rec.Body.String()
}

func wizNode(t *testing.T, args ...string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	if out, err := exec.Command(node, args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func wizScriptPath() string { return filepath.Join("..", "..", "web", "static", "terminal-wizard.js") }

// Reine Hilfsfunktionen: Seitengröße, Blättern, Ebenen, Antworten, Leerlauf, Einmal-Kennung (und die Schritte des Meldens).
func TestTerminalWizardPureFunctions(t *testing.T) {
	wizNode(t, filepath.Join("testdata", "terminal_wizard_pure.js"), wizScriptPath())
}

// Schritte des Meldens (TW.reportSteps): Meldetexte, Art aus dem Meldetext, einzelne Anlage, Kamera.
func TestTerminalWizardReportSteps(t *testing.T) {
	wizNode(t, filepath.Join("testdata", "terminal_wizard_pure.js"), wizScriptPath(), "reportSteps")
}

// terminalReportFail: jeder Fehlerfall des Meldens hat Status und Schritt nach der Tabelle (Aufgabe 3).
func TestTerminalReportFail(t *testing.T) {
	for _, c := range []struct {
		what, code string
		verr       error
		status     int
		step, text string
		reload     bool
	}{
		{"Fotos zu groß", "form", nil, 413, "foto", terminalPhotosTooBig, false},
		{"Formular unlesbar", "badform", nil, 400, "pruefen", terminalReportNotices["err"], false},
		{"weder Karte noch Gerätesitzung", "device", nil, 403, "pruefen", "Diese Seite ist nur für das Terminal selbst bestimmt.", false},
		{"keine Anlage", "plant", nil, 422, "wo", terminalReportNotices["plant"], false},
		{"Anlage nicht im Baum", "tree", nil, 422, "wo", "Diese Anlage gibt es an diesem Terminal nicht.", false},
		{"Recht fehlt", "perm", nil, 403, "pruefen", terminalReportNotices["perm"], false},
		{"Text", "input", errors.New("text"), 422, "text", terminalReportNotices["input"], false},
		{"Art", "input", errors.New("kind"), 422, "art", terminalReportNotices["input"], false},
		{"Zustand", "input", errors.New("state"), 422, "zustand", terminalReportNotices["input"], false},
		{"Name", "input", errors.New("name"), 422, "pruefen", terminalReportNotices["input"], false},
		{"Typ", "input", errors.New("type"), 422, "pruefen", terminalReportNotices["input"], false},
		{"Meldetext gilt hier nicht", "preset", nil, 422, "was", "Diesen Meldetext gibt es an dieser Anlage nicht (mehr).", true},
		{"Bremse", "rate", nil, 429, "pruefen", terminalReportNotices["rate"], false},
		{"Anlegen scheitert", "err", nil, 500, "pruefen", terminalReportNotices["err"], false},
	} {
		status, step := terminalReportFail(c.code, c.verr)
		if status != c.status || step != c.step {
			t.Errorf("%s: %d %q, erwartet %d %q", c.what, status, step, c.status, c.step)
		}
		st, rep := terminalReportWizFail(c.code, c.verr)
		if st != c.status || rep.Step != c.step || rep.Error != c.text || rep.OK || rep.Reload != c.reload {
			t.Errorf("%s: Antwort %d %+v", c.what, st, rep)
		}
		// die echten Texte des Easy-Modus stehen nie leer da
		if rep.Error == "" {
			t.Errorf("%s: ohne Text", c.what)
		}
	}
	// mit Validierungsfehler, aber unbekanntem Schlüssel: am Schritt „Prüfen“
	if st, step := terminalReportFail("input", errors.New("anders")); st != 422 || step != "pruefen" {
		t.Errorf("unbekannter Prüffehler: %d %q", st, step)
	}
}

// F7: Nur ein zu großer Körper heißt „Fotos zu groß“ (413, Schritt foto); ein sonst unlesbares Formular ist 400 mit dem
// allgemeinen Text am Schritt Prüfen.
func TestTerminalReportSubmitJSONBadForm(t *testing.T) {
	body := "--xyz\r\nContent-Disposition: form-data; name=\"text\"\r\n\r\nabgebrochen" // ohne Schlussgrenze
	r := httptest.NewRequest(http.MethodPost, "/terminal/stoerung", strings.NewReader(body))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=xyz")
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	(&Handler{}).terminalReportSubmitJSON(w, r, "fault", terminalPage{InfraID: wizRoot}, "u")
	var rep terminalWizReply
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || w.Code != http.StatusBadRequest || rep.Step != "pruefen" || rep.Error != terminalReportNotices["err"] || rep.OK {
		t.Fatalf("unlesbar: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	// zu groß bleibt „Fotos zu groß“
	big := &strings.Builder{}
	big.WriteString("--xyz\r\nContent-Disposition: form-data; name=\"files\"; filename=\"a.jpg\"\r\nContent-Type: image/jpeg\r\n\r\n")
	big.WriteString(strings.Repeat("x", int(terminalFormMax)+1024))
	big.WriteString("\r\n--xyz--\r\n")
	r = httptest.NewRequest(http.MethodPost, "/terminal/stoerung", strings.NewReader(big.String()))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=xyz")
	w = httptest.NewRecorder()
	(&Handler{}).terminalReportSubmitJSON(w, r, "fault", terminalPage{InfraID: wizRoot}, "u")
	rep = terminalWizReply{}
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil || w.Code != http.StatusRequestEntityTooLarge || rep.Step != "foto" || rep.Error != terminalPhotosTooBig {
		t.Fatalf("zu groß: %d %s (%v)", w.Code, w.Body.String(), err)
	}
}

// Der Text „Fotos zu groß“ ist am Server (beide Wege) und im Skript derselbe.
func TestTerminalPhotosTooBigText(t *testing.T) {
	js, err := os.ReadFile(wizScriptPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), terminalPhotosTooBig) {
		t.Errorf("terminal-wizard.js enthält den Text %q nicht", terminalPhotosTooBig)
	}
	if terminalReportWizTexts["form"] != terminalPhotosTooBig {
		t.Errorf("Meldeweg: %q", terminalReportWizTexts["form"])
	}
}

// Die Seite aus der echten Vorlage: Anfangsdaten, Kopf mit Kartenleiste, Anmeldefenster, Fuß, Skript.
func TestTerminalWizardTemplate(t *testing.T) {
	nodes, _ := wizTestNodes()
	b := wizRender(t, wizTestPage(nodes, ""))
	m := regexp.MustCompile(`(?s)<script type="application/json" id="tw-data">(.*?)</script>`).FindStringSubmatch(b)
	if m == nil {
		t.Fatalf("tw-data fehlt:\n%.2000s", b)
	}
	var data terminalWizData
	if err := json.Unmarshal([]byte(m[1]), &data); err != nil {
		t.Fatalf("tw-data ist kein JSON: %v\n%s", err, m[1])
	}
	if data.Fn != "probe" || data.Root != wizRoot || len(data.Nodes) != len(nodes) || data.Home != "/terminal/info" || data.Back != "/terminal/neu" {
		t.Errorf("tw-data: %+v", data)
	}
	head := b[strings.Index(b, `<header class="tw-head">`):]
	head = head[:strings.Index(head, `</header>`)]
	for _, want := range []string{"data-card-bar", "data-card-name", "data-card-logout", "data-card-msg", "data-tw-person", "data-clock", "data-tw-dots"} {
		if !strings.Contains(head, want) {
			t.Errorf("Kopf ohne %s", want)
		}
	}
	if strings.Contains(head, "data-pdh-open") || strings.Contains(b, "data-pdh-open") {
		t.Error("„PDH öffnen“ darf im Assistenten nicht stehen")
	}
	if n := strings.Count(b, "data-card-bar"); n != 1 {
		t.Errorf("data-card-bar %d-mal", n)
	}
	// Anmeldeteil im Fenster data-tw-login
	i, j, k := strings.Index(b, "data-tw-login hidden"), strings.Index(b, `id="login-panel"`), strings.Index(b, "data-tw-login-close")
	if i < 0 || j < i || k < j {
		t.Errorf("login-panel nicht im Fenster data-tw-login (%d %d %d)", i, j, k)
	}
	if !strings.Contains(b, `<script src="/terminal/terminal-wizard.js?v=`) {
		t.Error("Skript terminal-wizard.js fehlt")
	}
	foot := b[strings.Index(b, `<footer class="tw-foot">`):]
	foot = foot[:strings.Index(foot, `</footer>`)]
	for _, want := range []string{"Abbrechen", "Zurück", "Weiter", "data-tw-pager"} {
		if !strings.Contains(foot, want) {
			t.Errorf("Fuß ohne %s", want)
		}
	}
	for _, want := range []string{"data-tw-idle", "Noch da?", "Weitermachen", "data-tw-done", "Danke", `role="alert"`, `data-mode="assistent"`, `data-idle="120"`} {
		if !strings.Contains(b, want) {
			t.Errorf("Seite ohne %s", want)
		}
	}
	// ohne Kartenleser (kein Geräte-Token): keine Leiste, kein Anmeldeteil, das Skript läuft trotzdem
	d := wizTestPage(nodes, "")
	d.CardEvents = false
	nb := wizRender(t, d)
	if strings.Contains(nb, "data-card-bar") || strings.Contains(nb, "login-panel") || !strings.Contains(nb, "terminal-wizard.js") {
		t.Error("ohne Kartenleser: Leiste oder Anmeldeteil da, oder Skript fehlt")
	}
	// ohne Recht: Hinweis mit Zurück, kein Assistent
	d = wizTestPage(nodes, "")
	d.Wiz.Can = false
	nb = wizRender(t, d)
	if !strings.Contains(nb, "Keine Berechtigung") || strings.Contains(nb, `<header class="tw-head">`) || strings.Contains(nb, "terminal-wizard.js") || !strings.Contains(nb, `href="/terminal/neu"`) {
		t.Error("ohne Recht: falsche Seite")
	}
	// die übrigen Seiten tragen die Kartenleiste genau einmal und nicht im Assistenten-Kopf
	for _, mode := range []string{"info", "neu", "melden"} {
		p := terminalPage{Mode: mode, Idle: 45, CardEvents: true, CanFaults: true, CanTickets: true, InfraID: wizRoot, Name: "Presse", ManualLogin: "card_pin", PasswordButton: true, CardNotify: "[]",
			Report: terminalReport{Type: "fault", Title: "Störung melden", Can: true}}
		pb := wizRender(t, p)
		if n := strings.Count(pb, "data-card-bar"); n != 1 {
			t.Errorf("Modus %s: data-card-bar %d-mal", mode, n)
		}
		if strings.Contains(pb, `<header class="tw-head">`) || !strings.Contains(pb, "data-pdh-open") || !strings.Contains(pb, `id="login-panel"`) || strings.Contains(pb, "terminal-wizard.js") {
			t.Errorf("Modus %s: Kartenleiste oder Anmeldeteil verändert", mode)
		}
	}
}

// terminalWizPersonOK: die vom Skript angezeigte Person (tw_person) gegen die tatsächlich handelnde.
func TestTerminalWizPersonOK(t *testing.T) {
	h := &Handler{}
	req := func(person string, set bool) *http.Request {
		form := url.Values{"once": {"0123456789abcdef0123456789abcdef"}}
		if set {
			form.Set("tw_person", person)
		}
		r := httptest.NewRequest("POST", "/terminal/assistent/probe", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		return r
	}
	card := func(name string) setupActor { return setupActor{ID: "p1", Name: name, Card: true} }
	none := setupActor{ID: "terminal"}
	for _, c := range []struct {
		what   string
		r      *http.Request
		actor  setupActor
		wantOK bool
	}{
		{"Karte passt", req("B. Beispiel", true), card("B. Beispiel"), true},
		{"Karte passt, Leerzeichen am Rand", req(" B. Beispiel ", true), card("B. Beispiel"), true},
		{"abgelaufen: Person angezeigt, Server sieht den Systembenutzer", req("B. Beispiel", true), none, false},
		{"andere Person", req("A. Anders", true), card("B. Beispiel"), false},
		{"ohne Karte, nichts angezeigt", req("", true), none, true},
		{"ohne Karte, Feld fehlt (alter Aufrufer)", req("", false), none, true},
		{"nichts angezeigt, aber der Server sieht eine Kartensitzung", req("", true), card("B. Beispiel"), false},
		{"Feld fehlt, Server sieht eine Kartensitzung", req("", false), card("B. Beispiel"), false},
	} {
		if got := h.terminalWizPersonOK(c.r, c.actor); got != c.wantOK {
			t.Errorf("%s: %v, erwartet %v", c.what, got, c.wantOK)
		}
	}
	// nicht gelesener Körper: nie „ok“ raten
	if h.terminalWizPersonOK(httptest.NewRequest("POST", "/x", nil), card("B. Beispiel")) {
		t.Error("ohne gelesenes Formular muss der Helfer ablehnen")
	}
	status, rep := terminalWizPersonRefusal(none)
	if status != http.StatusConflict || rep.OK || rep.Step != "pruefen" || !rep.Relogin || rep.Reload || rep.Person != "" ||
		rep.Error != "Anmeldung abgelaufen – Karte vorhalten oder Kürzel eintragen" {
		t.Errorf("Ablehnung: %d %+v", status, rep)
	}
	// angemeldete Person, die der Bildschirm nicht zeigte: nennt sie, kein relogin
	status, rep = terminalWizPersonRefusal(card(" B. Beispiel "))
	if status != http.StatusConflict || rep.OK || rep.Step != "pruefen" || rep.Relogin || rep.Person != "B. Beispiel" ||
		rep.Error != "Am Terminal ist noch jemand angemeldet – bitte prüfen und noch einmal senden" {
		t.Errorf("Ablehnung mit Karte: %d %+v", status, rep)
	}
	_, gone := terminalWizPersonRefusal(none)
	b, _ := json.Marshal(gone)
	if !strings.Contains(string(b), `"relogin":true`) || !strings.Contains(string(b), `"step":"pruefen"`) {
		t.Errorf("JSON der Ablehnung: %s", b)
	}
}

// Wächter: jede Eingabe, die den Schritt wechselt oder sendet, geht durch die eine Schranke busy() – Kachel, ui.send,
// Weiter (onNext) und die Anlagenwahl (choose). Ein neuer Weg ohne die Schranke fällt hier auf (das Verhalten prüft
// TestTerminalWizardScriptBehaviour je Eingabeart).
func TestTerminalWizardBusyGuard(t *testing.T) {
	b, err := os.ReadFile(wizScriptPath())
	if err != nil {
		t.Fatal(err)
	}
	js := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, c := range []struct{ what, anchor string }{
		{"Kachel", "b.addEventListener('click', function () {"},
		{"ui.send", "send: function () {"},
		{"onNext", "function onNext() {"},
		{"choose", "var choose = function (id) {"},
	} {
		i := strings.Index(js, c.anchor)
		if i < 0 {
			t.Errorf("%s: Anker %q fehlt", c.what, c.anchor)
			continue
		}
		line := js[i:]
		if n := strings.Index(line, "\n"); n >= 0 && c.what != "onNext" && c.what != "choose" {
			line = line[:n]
		} else if n >= 0 {
			rest := line[n+1:]
			if m := strings.Index(rest, "\n"); m >= 0 {
				rest = rest[:m]
			}
			line = rest
		}
		if !strings.Contains(line, "busy(") {
			t.Errorf("%s: ohne busy()-Schranke: %q", c.what, line)
		}
	}
	// jedes Absenden außerhalb der Schranken: send() wird nur in onNext (nach busy) und in ui.send (mit busy) gerufen
	if n := len(regexp.MustCompile(`[^.\w]send\(\)`).FindAllString(js, -1)); n != 3 {
		t.Errorf("send() kommt %d-mal vor, erwartet 3 (Deklaration, onNext, ui.send) – neue Aufrufer brauchen busy()", n)
	}
}

// Wächter: im CSS des Assistenten kein Scrollen und keine festen Farbwerte.
func TestTerminalWizardNoScrollCSS(t *testing.T) {
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	b, err := os.ReadFile(terminalTemplatePath)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i, j := strings.Index(s, "/* tw: Assistent */"), strings.Index(s, "/* tw: Ende */")
	if i < 0 || j < i {
		t.Fatal("CSS-Block /* tw: Assistent */ … /* tw: Ende */ fehlt")
	}
	css := s[i:j]
	if re := regexp.MustCompile(`overflow(-y|-x)?:\s*(auto|scroll)`); re.MatchString(css) {
		t.Errorf("Scrollen im Assistenten: %q", re.FindString(css))
	}
	if re := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(`); re.MatchString(css) {
		t.Errorf("fester Farbwert im Assistenten: %q", re.FindString(css))
	}
	// Vorschau der Fotos: die Taste „×“ steht neben dem Bild, nicht darüber (bei 800 × 480 deckte sie fast das ganze Bild ab)
	if m := regexp.MustCompile(`\.tw-photo button\{([^}]*)\}`).FindStringSubmatch(css); m == nil {
		t.Error("Regel für .tw-photo button fehlt")
	} else if strings.Contains(m[1], "position:absolute") {
		t.Errorf("Foto-Taste liegt über dem Bild: %s", m[1])
	} else if !strings.Contains(m[1], "min-width:64px") || !strings.Contains(m[1], "min-height:64px") {
		t.Errorf("Foto-Taste ohne Berührfläche 64 px: %s", m[1])
	}
	// Hochformat und schmale Fenster: drei Spalten gleicher Breite (minmax(0,1fr)), Taste unter dem Bild – sonst läuft die
	// Vorschau über und .tw-body schneidet das zweite und dritte Foto samt „×“ ab; eine Zeile ohne Umbruch (display:flex) gibt es nicht
	if i := strings.Index(css, "@media (orientation:portrait),(max-width:640px){"); i < 0 {
		t.Error("Regel für Hochformat/schmale Fenster der Fotovorschau fehlt")
	} else {
		rule := css[i:]
		if j := strings.Index(rule, "\n"); j > 0 {
			rule = rule[:j]
		}
		for _, want := range []string{".tw-photos{grid-template-columns:repeat(3,minmax(0,1fr))", ".tw-photo{flex-direction:column", ".tw-photo img{width:100%;min-width:0}"} {
			if !strings.Contains(rule, want) {
				t.Errorf("Fotovorschau im Hochformat ohne %q", want)
			}
		}
	}
	if m := regexp.MustCompile(`\.tw-photos\{([^}]*)\}`).FindStringSubmatch(css); m == nil || strings.Contains(m[1], "display:flex") {
		t.Errorf("Fotovorschau ohne Raster oder als nicht umbrechende Zeile: %v", m)
	}
	// Trefferflächen mindestens 64 px: keine kleinere Mindesthöhe an den Tasten
	for _, m := range regexp.MustCompile(`min-height:([0-9]+)px`).FindAllStringSubmatch(css, -1) {
		var n int
		fmt.Sscan(m[1], &n)
		if n < 64 && !strings.Contains(m[0], "min-height:0") {
			t.Errorf("Mindesthöhe %s unter 64 px", m[0])
		}
	}
}

// Wächter (Aufgabe 7, N1 und N3): Der Platzhalter ist bei Einzeiler und Mehrzeiler durchsichtig – die Beschriftung steht sonst doppelt –
// und erst am kleinen Bildschirm sichtbar, wo er die Beschriftung ersetzt. Dort (dieselbe Grenze) entfällt auch die Frage über dem
// Kasten der laufenden Rüstzeit, wenn das Kürzelfeld dabei ist – an großen Terminals bleibt die Frage.
func TestTerminalWizardSmallScreenRules(t *testing.T) {
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	b, err := os.ReadFile(terminalTemplatePath)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i, j := strings.Index(s, "/* tw: Assistent */"), strings.Index(s, "/* tw: Ende */")
	if i < 0 || j < i {
		t.Fatal("CSS-Block fehlt")
	}
	css := s[i:j]
	for _, want := range []string{".tw-field input::placeholder,.tw-field textarea::placeholder{color:transparent}"} {
		if !strings.Contains(css, want) {
			t.Errorf("Platzhalter nicht für beide Felder durchsichtig: %q fehlt", want)
		}
	}
	m := regexp.MustCompile(`@media \(max-width:480px\) and \(max-height:640px\)\{([^\r\n]*)\}\r?\n`).FindStringSubmatch(css)
	if m == nil {
		t.Fatal("Regelblock für den kleinen Bildschirm fehlt")
	}
	for _, want := range []string{
		".tw-field:has(input) label,.tw-field:has(textarea) label{display:none}",
		".tw-field input::placeholder,.tw-field textarea::placeholder{color:var(--muted)}",
		".tw-mid:has(.tw-run):has(.tw-field) .tw-q{display:none}",
	} {
		if !strings.Contains(m[1], want) {
			t.Errorf("am kleinen Bildschirm fehlt %q", want)
		}
	}
	// außerhalb dieser Grenze wird die Frage nirgends ausgeblendet
	if rest := strings.Replace(css, m[0], "", 1); strings.Contains(rest, ".tw-q{display:none") || strings.Contains(rest, ".tw-q{visibility:hidden") {
		t.Error("die Frage wird auch an großen Terminals ausgeblendet")
	}
	// das Skript setzt die Frage über dem Kasten immer (auch ohne Karte)
	js, err := os.ReadFile(wizScriptPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "u.q(s.person ? 'Es wird gerüstet' : '')") {
		t.Error("die Frage der laufenden Rüstzeit hängt wieder an der Karte")
	}
}

// terminal.js: Haken für den Assistenten – Kartenwechsel lädt dort nicht neu, Anmeldeteil meldet sich, Rückkehrzeit aus data-idle.
func TestTerminalScriptWizardHooks(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "terminal.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := strings.ReplaceAll(string(b), "\r\n", "\n")
	// Modi mit Neuladen bei Kartenwechsel
	k := strings.Index(js, "document.addEventListener('pdh-card-login', function (e) {\n      if (window.pdhCardBusy && window.pdhCardBusy()) return;")
	if k < 0 {
		t.Fatal("Neuladen bei Kartenwechsel nicht gefunden")
	}
	ifLine := js[strings.LastIndex(js[:k], "\n  if (")+1 : k]
	if strings.Contains(ifLine, "assistent") {
		t.Errorf("Kartenwechsel lädt im Assistenten neu: %s", ifLine)
	}
	if !strings.Contains(js, "new CustomEvent('pdh-login-panel'") {
		t.Error("render() sendet pdh-login-panel nicht")
	}
	// Rückkehrzeit bei jeder Rücksetzung aus data-idle
	i := strings.Index(js, "var reset = function () {")
	j := strings.Index(js, "document.addEventListener('pointerdown', reset, true);")
	if i < 0 || j < i || !strings.Contains(js[i:j], "body.dataset.idle") {
		t.Error("reset() liest die Rückkehrzeit nicht aus body.dataset.idle")
	}
	if !strings.Contains(js, "body.dataset.idle = String(d.idle)") {
		t.Error("neue Rückkehrzeit steht nicht in body.dataset.idle")
	}
}

// G6: Ein Foto, das das Skript nicht verkleinern kann, geht nur unverändert, wenn der Server es annimmt – die Grenze je Foto
// (PHOTO_MAX) ist recordPhotoMaxSize, die Formate (PHOTO_TYPES) sind die Bildformate von attachments.Upload.
func TestTerminalWizardPhotoLimits(t *testing.T) {
	b, err := os.ReadFile(wizScriptPath())
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	m := regexp.MustCompile(`var PHOTO_MAX = (\d+) \* 1024 \* 1024;`).FindStringSubmatch(js)
	if m == nil {
		t.Fatal("PHOTO_MAX fehlt")
	}
	if mb, _ := strconv.Atoi(m[1]); mb<<20 != recordPhotoMaxSize {
		t.Errorf("PHOTO_MAX = %s MiB, recordPhotoMaxSize = %d", m[1], recordPhotoMaxSize)
	}
	want := `var PHOTO_TYPES = { 'image/jpeg': 1, 'image/png': 1, 'image/gif': 1, 'image/webp': 1 };`
	if !strings.Contains(js, want) {
		t.Errorf("PHOTO_TYPES weicht ab, erwartet %s (Bildformate in attachments.Upload: .jpg .png .gif .webp)", want)
	}
}

// terminal.js, Leerlauf: Solange der Assistent sendet oder der Ausgang ungeklärt ist (body data-idle-hold="1"), kehrt das
// Terminal nicht zurück; „pdh-idle-reset“ startet den Zähler neu. Ohne das Merkmal wie bisher (testdata/terminal_idle_dom.js).
func TestTerminalScriptIdleHold(t *testing.T) {
	wizNode(t, filepath.Join("testdata", "terminal_idle_dom.js"), filepath.Join("..", "..", "web", "static", "terminal.js"))
}

// Verhalten des Skripts (testdata/terminal_wizard_dom.js) mit der Seite aus der echten Vorlage.
func TestTerminalWizardScriptBehaviour(t *testing.T) {
	nodes, ids := wizTestNodes()
	report := func(fn, title string) func([]terminalWizNode, string) string { // Seite der Funktion „Störung“ (Aufgabe 3) bzw. „Ticket“ (Aufgabe 4)
		return func(nodes []terminalWizNode, pick string) string {
			d := wizTestPage(nodes, pick)
			d.Wiz.Fn, d.Wiz.Title, d.Wiz.Data.Fn, d.Wiz.Data.Title = fn, title, fn, title
			if fn == "rusten" { // die Auswahlwerte des Nachtragens wie in terminalSetupWizard.Extra
				d.Wiz.Data.Ago, d.Wiz.Data.Dur = terminalSetupAgo, terminalSetupDur
			}
			return wizRender(t, d)
		}
	}
	fault, ticket, downtime, setup := report("stoerung", "Störung melden"), report("ticket", "Ticket erstellen"), report("stillstand", "Stillstand"), report("rusten", "Rüsten")
	fx := map[string]any{
		"page":               wizRender(t, wizTestPage(nodes, "")),
		"pagePick":           wizRender(t, wizTestPage(nodes[:1], wizRoot)),
		"pageFault":          fault(nodes, ""),
		"pageFaultPick":      fault(nodes[:1], wizRoot),
		"pageTicket":         ticket(nodes, ""),
		"pageTicketPick":     ticket(nodes[:1], wizRoot),
		"pageStillstand":     downtime(nodes, ""),
		"pageStillstandPick": downtime(nodes[:1], wizRoot),
		"pageRusten":         setup(nodes, ""),
		"pageRustenPick":     setup(nodes[:1], wizRoot),
		"ids":                ids,
	}
	b, err := json.Marshal(fx)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "fixtures.json")
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	wizNode(t, filepath.Join("testdata", "terminal_wizard_dom.js"), wizScriptPath(), f, filepath.Join("..", "..", "web", "static", "terminal.js"),
		filepath.Join("..", "..", "web", "static", "ui", "pdh-siteplan.js"))
}

// Vorschau für deploy/lab/terminal-assistent/pruefung.js: PDH_TW_PREVIEW=<Ordner> schreibt je Funktion die Seiten
// (Karte/ohne Karte, dunkel/hell) und die Antwort der Leseroute. Ohne die Umgebungsvariable übersprungen.
func TestTerminalWizardPreview(t *testing.T) {
	dir := os.Getenv("PDH_TW_PREVIEW")
	if dir == "" {
		t.Skip("PDH_TW_PREVIEW nicht gesetzt")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	nodes, ids := wizTestNodes()
	for _, fn := range []string{"probe", "stoerung", "ticket", "stillstand", "rusten"} { // die Funktionen der Aufgabe 7 kommen mit ihren Einträgen dazu
		for _, c := range []struct {
			name           string
			card, dark, wo bool
		}{{"karte-dunkel", true, true, true}, {"ohne-hell", false, false, true}, {"karte-hell", true, false, true}, {"ohne-dunkel", false, true, true}} {
			d := wizTestPage(nodes, "")
			d.Wiz.Fn, d.Wiz.Data.Fn, d.Wiz.Title, d.Wiz.Data.Title = fn, fn, wizPreviewTitle(fn), wizPreviewTitle(fn)
			if fn == "rusten" {
				d.Wiz.Data.Ago, d.Wiz.Data.Dur = terminalSetupAgo, terminalSetupDur
			}
			d.Scheme = "light"
			if c.dark {
				d.Scheme = "dark"
			}
			if c.card {
				d.Wiz.Data.Card, d.Wiz.Data.Person = true, "B. Beispiel"
			} else {
				d.CardEvents = false
			}
			if err := os.WriteFile(filepath.Join(dir, fn+"-"+c.name+".html"), []byte(wizRender(t, d)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		// Terminal-Anlage ohne Unteranlagen: kein Schritt „Wo?“
		d := wizTestPage(nodes[:1], wizRoot)
		d.Wiz.Fn, d.Wiz.Data.Fn, d.Wiz.Title, d.Wiz.Data.Title = fn, fn, wizPreviewTitle(fn), wizPreviewTitle(fn)
		if fn == "rusten" {
			d.Wiz.Data.Ago, d.Wiz.Data.Dur = terminalSetupAgo, terminalSetupDur
		}
		if err := os.WriteFile(filepath.Join(dir, fn+"-einzeln-dunkel.html"), []byte(wizRender(t, d)), 0o644); err != nil {
			t.Fatal(err)
		}
		// Antwort der Leseroute: eine Anlage mit Meldetexten, Gründen und Tasten in Testmenge
		plant := map[string]any{"can": true, "texts": wizSamples("Meldetext", 12), "reasons": wizSamples("Grund", 14), "buttons": wizSamples("Taste", 16)}
		if fn == "stoerung" || fn == "ticket" { // Meldetexte wie die Leseroute (terminalWizText), der erste mit Art
			var texts []terminalWizText
			for i, c := range wizSamples("Meldetext", 12) {
				texts = append(texts, terminalWizText{ID: c.Value, Label: c.Label, Kind: map[bool]string{true: "mechanical"}[i == 0]})
			}
			plant["texts"] = texts
		}
		if fn == "stillstand" { // Gründe wie die Leseroute, ohne und mit laufendem Stillstand (Datei -anlage-lauf.json, pruefung.js: TW_ANLAGE=lauf)
			var reasons []map[string]string
			for _, c := range wizSamples("Grund", 14) {
				reasons = append(reasons, map[string]string{"id": c.Value, "name": c.Label})
			}
			plant = map[string]any{"can": true, "reasons": reasons, "running": nil}
			run := map[string]any{"can": true, "reasons": reasons, "running": map[string]string{"reason": "Grund 3", "since": "seit 14:02 Uhr"}}
			b, _ := json.Marshal(run)
			if err := os.WriteFile(filepath.Join(dir, fn+"-anlage-lauf.json"), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if fn == "rusten" { // Rüsttasten wie die Leseroute, ohne und mit laufender Rüstzeit (Datei -anlage-lauf.json), die laufende Taste gesperrt
			var buttons, buttonsRun []map[string]any
			for i, c := range wizSamples("Rüsttaste", 14) {
				buttons = append(buttons, map[string]any{"id": c.Value, "name": c.Label, "current": false})
				buttonsRun = append(buttonsRun, map[string]any{"id": c.Value, "name": c.Label, "current": i == 2})
			}
			plant = map[string]any{"can": true, "buttons": buttons, "running": nil, "fault": "", "nachtragen": true}
			run := map[string]any{"can": true, "buttons": buttonsRun, "running": map[string]any{"text": "Rüsten: Rüsttaste 3 seit 14:02", "overrun": true}, "fault": "", "nachtragen": true}
			b, _ := json.Marshal(run)
			if err := os.WriteFile(filepath.Join(dir, fn+"-anlage-lauf.json"), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		b, _ := json.Marshal(plant)
		if err := os.WriteFile(filepath.Join(dir, fn+"-anlage.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = ids
	}
}

func wizPreviewTitle(fn string) string {
	for _, d := range terminalWizardDefs {
		if d.Fn == fn {
			return d.Title
		}
	}
	return "Probe"
}

func wizSamples(prefix string, n int) []terminalChoice {
	var out []terminalChoice
	for i := 1; i <= n; i++ {
		out = append(out, terminalChoice{Value: fmt.Sprint(i), Label: fmt.Sprintf("%s %d", prefix, i)})
	}
	return out
}

// Vorgangs-Assistent: Reiter, Aktionen, Schritte, Senden, Abschluss-Token (testdata/terminal_wizard_vorg.js).
func TestTerminalWizardVorgScript(t *testing.T) {
	wizNode(t, filepath.Join("testdata", "terminal_wizard_vorg.js"), wizScriptPath())
}

// Zeiterfassung, HMI und Schichtplan im Assistenten: Schritte, Senden, Prüfungen (testdata/terminal_wizard_zeit.js).
func TestTerminalWizardZeitScript(t *testing.T) {
	wizNode(t, filepath.Join("testdata", "terminal_wizard_zeit.js"), wizScriptPath())
}

// Vorschau des Vorgangs-Assistenten für deploy/lab/terminal-assistent/vorgaenge.js: PDH_TW_PREVIEW=<Ordner> schreibt
// vorgaenge-/wartung-<variante>.html mit Beispieldaten und die Antworten von liste und detail.
func TestTerminalWizardVorgPreview(t *testing.T) {
	dir := os.Getenv("PDH_TW_PREVIEW")
	if dir == "" {
		t.Skip("PDH_TW_PREVIEW nicht gesetzt")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	nodes, _ := wizTestNodes()
	mk := func(typ string, n int, mine bool) []terminalVorgItemJSON {
		var out []terminalVorgItemJSON
		for i := 1; i <= n; i++ {
			g := []string{"open", "work", "wait"}[i%3]
			out = append(out, terminalVorgItemJSON{Sel: fmt.Sprintf("%s:%s-%d", typ, typ, i), Type: typ, ID: fmt.Sprintf("%s-%d", typ, i), Title: fmt.Sprintf("%s Nummer %d mit einem längeren Titel", typ, i),
				Path: "Halle 1 › Linie 2 › Presse 3", Group: g, Status: "Offen", Due: "30.12.", Overdue: i%4 == 0, People: []terminalVorgPersonJSON{{ID: "p1", Name: "Anna"}}, Mine: mine && i < 3, CanAct: true, CanDone: true})
		}
		return out
	}
	people := []terminalVorgPersonJSON{{ID: "p1", Name: "Anna Beispiel"}, {ID: "p2", Name: "Ben Muster"}, {ID: "p3", Name: "Cem Test"}}
	for _, fn := range []string{"vorgaenge", "wartung"} {
		v := &terminalVorgWizData{People: people}
		if fn == "vorgaenge" {
			v.Kinds = []terminalVorgKindJSON{{Type: "fault", Label: "Störung", Plural: "Störungen"}, {Type: "ticket", Label: "Ticket", Plural: "Tickets"}, {Type: "task", Label: "Aufgabe", Plural: "Aufgaben"}}
			v.Items = append(append(mk("fault", 9, true), mk("ticket", 5, false)...), mk("task", 3, false)...)
		} else {
			v.Kinds = []terminalVorgKindJSON{{Type: "maintenance", Label: "Wartung", Plural: "Wartungen"}}
			v.Items = mk("maintenance", 6, false)
			v.PDH = true
		}
		b, _ := json.Marshal(v)
		for _, c := range []struct {
			name string
			dark bool
		}{{"dunkel", true}, {"hell", false}} {
			d := wizTestPage(nodes[:1], "")
			d.Wiz.Fn, d.Wiz.Data.Fn, d.Wiz.Title, d.Wiz.Data.Title, d.Wiz.Vorg = fn, fn, wizPreviewTitle(fn), wizPreviewTitle(fn), true
			d.Wiz.Data.Vorg = v
			d.Scheme = "light"
			if c.dark {
				d.Scheme = "dark"
			}
			d.Wiz.Data.Card, d.Wiz.Data.Person = true, "Anna Beispiel"
			if err := os.WriteFile(filepath.Join(dir, fn+"-"+c.name+".html"), []byte(wizRender(t, d)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, fn+"-liste.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Prüfschritt des Meldens (Befund Paket 1: Querformat 844 x 390)
	d := wizTestPage(nodes, "")
	d.Wiz.Fn, d.Wiz.Data.Fn, d.Wiz.Title, d.Wiz.Data.Title = "stoerung", "stoerung", "Störung melden", "Störung melden"
	d.CardEvents = false
	if err := os.WriteFile(filepath.Join(dir, "stoerung-ohne-dunkel.html"), []byte(wizRender(t, d)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Vorschau für deploy/lab/terminal-assistent/anzeige.js: Schichtplan, HMI und Zeiterfassung mit Beispieldaten.
func TestTerminalWizardAnzeigePreview(t *testing.T) {
	dir := os.Getenv("PDH_TW_PREVIEW")
	if dir == "" {
		t.Skip("PDH_TW_PREVIEW nicht gesetzt")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	nodes, _ := wizTestNodes()
	var days, rows []map[string]any
	for i, n := range []string{"Mo", "Di", "Mi", "Do", "Fr", "Sa", "So"} {
		days = append(days, map[string]any{"label": fmt.Sprintf("%02d.12.", i+14), "short": n, "today": i == 1, "weekend": i > 4})
	}
	for i := 1; i <= 14; i++ {
		var cells []map[string]any
		for j := 0; j < 7; j++ {
			cells = append(cells, map[string]any{"absent": (i+j)%9 == 0, "shift": []string{"Früh", "Spät", "Nacht"}[(i+j)%3], "time": "06:00–14:00", "duties": []string{"Bereitschaft"}})
		}
		rows = append(rows, map[string]any{"name": fmt.Sprintf("Person Nummer %d", i), "cells": cells})
	}
	plan := map[string]any{"depts": []map[string]any{{"id": "a", "name": "Instandhaltung", "sel": true}, {"id": "b", "name": "Produktion"}}, "dept": "a", "deptName": "Instandhaltung",
		"plans": []map[string]any{{"id": "p1", "name": "Plan 1"}, {"id": "p2", "name": "Plan 2"}}, "week": "KW 51", "days": days, "rows": rows, "showToday": true,
		"today": []map[string]any{{"title": "Früh", "names": []string{"Anna", "Ben"}}}}
	hmi := map[string]any{"items": []map[string]any{{"id": "h1", "name": "HMI Presse 1", "control": true}, {"id": "h2", "name": "HMI Linie 2", "control": false}}}
	zeit := map[string]any{"canAct": true, "card": true, "people": []map[string]any{{"id": "p1", "name": "Anna Beispiel"}}, "personId": "p1", "person": "Anna Beispiel",
		"state": "away", "stateLabel": "Nicht anwesend", "can": map[string]any{"kommen": true}, "items": []map[string]any{}, "activities": []map[string]any{}}
	for _, c := range []struct {
		fn   string
		ext  any
		view bool
	}{{"schichtplan", plan, true}, {"hmi", hmi, false}, {"zeit", zeit, false}} {
		for _, dark := range []bool{true, false} {
			d := wizTestPage(nodes[:1], "")
			d.Wiz.Fn, d.Wiz.Data.Fn, d.Wiz.Title, d.Wiz.Data.Title = c.fn, c.fn, wizPreviewTitle(c.fn), wizPreviewTitle(c.fn)
			d.Wiz.Data.Ext, d.Wiz.Data.View = c.ext, c.view
			d.Scheme = "light"
			name := c.fn + "-hell.html"
			if dark {
				d.Scheme, name = "dark", c.fn+"-dunkel.html"
			}
			d.Wiz.Data.Card, d.Wiz.Data.Person = true, "Anna Beispiel"
			if err := os.WriteFile(filepath.Join(dir, name), []byte(wizRender(t, d)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
