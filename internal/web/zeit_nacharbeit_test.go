package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

// Die laufende Zeit rechnet aus einem maschinenlesbaren Beginn, nicht aus dem Anzeigetext
// („15:04 02.01.“ ergab „NaNmin NaNs“).
func TestRunningTimerUsesMachineStart(t *testing.T) {
	tpls := loadTestTemplates(t)
	start := time.Now().Add(-90 * time.Second)
	v := timeEntryView(&timetracking.TimeEntry{ID: "e1", StartedAt: start})
	if v.StartedMs != start.UnixMilli() {
		t.Fatalf("StartedMs = %d, erwartet %d", v.StartedMs, start.UnixMilli())
	}
	td := TimePageData{BaseData: BaseData{Lang: "de", Page: "time"}, Running: &v}
	out := renderPage(t, tpls, "timetracking", td)
	if !strings.Contains(out, `data-started="`+strconv.FormatInt(start.UnixMilli(), 10)+`"`) {
		t.Fatal("Beginn der laufenden Zeit nicht maschinenlesbar in der Seite")
	}
	i := strings.Index(out, "const el = document.getElementById('live-timer')")
	j := strings.Index(out, "tick(); setInterval(tick, 1000);")
	if i < 0 || j < i {
		t.Fatal("Live-Timer-Abschnitt nicht gefunden")
	}
	if strings.Contains(out[i:j], "split(':')") {
		t.Error("Timer zerlegt noch den Anzeigetext")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	f := filepath.Join(t.TempDir(), "timer.js")
	js := `const els={}; const mk=id=>els[id]||(els[id]={id,textContent:'',attrs:{},dataset:{},setAttribute(k,v){this.attrs[k]=v}});
els['live-timer']=mk('live-timer'); els['live-timer'].dataset.started='` + strconv.FormatInt(start.UnixMilli(), 10) + `';
['clock-hour','clock-minute','clock-second'].forEach(mk);
const document={getElementById:mk};
setInterval=()=>1;
(function(){` + out[i:j] + `tick();})();
const t=els['live-timer'].textContent; if(/NaN/.test(t)||!/^1min \d\ds$/.test(t)){console.log('FALSCH: '+t);process.exit(1)}
for(const k of ['clock-hour','clock-minute','clock-second']) if(/NaN/.test(els[k].attrs.transform||'')){console.log('NaN in '+k);process.exit(1)}
`
	if err := os.WriteFile(f, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("Timer: %v\n%s", err, b)
	}
}

// Die Fenster der Seite Zeitbuchungen (Starten, Manuell, Bearbeiten) sind nie höher als der
// sichtbare Bereich: Inhalt rollt, die Knopfzeile bleibt unten sichtbar (390 px, Handy).
func TestTimeModalsFitScreen(t *testing.T) {
	tpl, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "timetracking.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"start-modal", "manual-modal", "edit-modal"} {
		i := strings.Index(string(tpl), `<div id="`+id+`"`)
		if i < 0 {
			t.Fatalf("%s fehlt", id)
		}
		head := string(tpl)[i : i+400]
		if !strings.Contains(head, `class="te-modal"`) || !strings.Contains(head, `class="te-modal-box"`) {
			t.Errorf("%s ohne Bausteinklassen te-modal/te-modal-box", id)
		}
	}
	css, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh.css"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	for _, want := range []string{".te-modal-box{", "100dvh", "overflow-y:auto", ".te-modal-bar{", "position:sticky"} {
		if !strings.Contains(s, want) {
			t.Errorf("pdh.css ohne %q", want)
		}
	}
}

// „Ende vor Beginn“ in der Oberfläche: derselbe Satz und derselbe Status wie in der Schnittstelle.
// „Endzeit ist ungültig“ bleibt nur für eine nicht lesbare Eingabe.
func TestTimeManualEndBeforeStartSameAsAPI(t *testing.T) {
	h := &Handler{}
	post := func(start, end string) *httptest.ResponseRecorder {
		form := url.Values{"started_at": {start}, "ended_at": {end}}
		req := httptest.NewRequest(http.MethodPost, "/time/manual-web", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u1", Role: "worker"}))
		w := httptest.NewRecorder()
		h.TimeManualWeb(w, req)
		return w
	}
	w := post("2026-12-06T10:00", "2026-12-06T09:00")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Das Ende liegt vor dem Beginn.") {
		t.Errorf("Ende vor Beginn: %d %q", w.Code, w.Body.String())
	}
	w = post("2026-12-06T10:00", "kaputt")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Endzeit ist ungültig") {
		t.Errorf("unlesbares Ende: %d %q", w.Code, w.Body.String())
	}
}

// Einzahl bei einer Minute, auch in den Übersetzungen.
func TestBookedOnlySingular(t *testing.T) {
	want := map[string]string{
		"de": "Gebucht wurde nur 1 Minute – der Rest war schon gebucht.",
		"en": "Only 1 minute was booked – the rest was already booked.",
		"ro": "S-a înregistrat doar 1 minut – restul era deja înregistrat.",
		"tr": "Yalnızca 1 dakika kaydedildi – geri kalanı zaten kaydedilmişti.",
		"mk": "Книжена е само 1 минута – остатокот веќе беше книжен.",
	}
	for lang, w := range want {
		if got := bookedOnlyText(lang, 1); got != w {
			t.Errorf("%s: %q, erwartet %q", lang, got, w)
		}
		if lang != "de" && bookedOnlyText(lang, 2) == "Gebucht wurden nur 2 Minuten – der Rest war schon gebucht." {
			t.Errorf("%s: Mehrzahl nicht übersetzt", lang)
		}
	}
	if got := bookedOnlyText("de", 12); got != "Gebucht wurden nur 12 Minuten – der Rest war schon gebucht." {
		t.Errorf("Mehrzahl: %q", got)
	}
	if got := timeNote("de", timecheck.Result{Shortened: true, Minutes: 1}); !strings.Contains(got, "nur 1 Minute –") {
		t.Errorf("timeNote: %q", got)
	}
}

// Die Hintergrundabfragen beim Laden der Seite (Monatsdiagramme) laufen leise: sonst setzt ihr „Fertig“
// nach dem Neuladen den Hinweis des Servers (pdh_frame_note) in der Statusleiste zurück.
func TestTimePageLoadFetchesQuiet(t *testing.T) {
	tpl, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "timetracking.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/time/monthly/days", "/api/v1/time/monthly/categories"} {
		i := strings.Index(string(tpl), "fetch(`"+p)
		if i < 0 {
			t.Fatalf("%s: Abfrage fehlt", p)
		}
		line := string(tpl)[i:]
		line = line[:strings.Index(line, "\n")]
		if !strings.Contains(line, "pdhQuiet:true") {
			t.Errorf("%s ohne pdhQuiet: %s", p, line)
		}
	}
}

// Ein Beginn in der Zukunft (Uhren weichen ab) zeigt 0, nie negative Werte.
func TestRunningTimerNeverNegative(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	tpls := loadTestTemplates(t)
	start := time.Now().Add(2 * time.Minute)
	v := timeEntryView(&timetracking.TimeEntry{ID: "e1", StartedAt: start})
	out := renderPage(t, tpls, "timetracking", TimePageData{BaseData: BaseData{Lang: "de", Page: "time"}, Running: &v})
	i := strings.Index(out, "const el = document.getElementById('live-timer')")
	j := strings.Index(out, "tick(); setInterval(tick, 1000);")
	if i < 0 || j < i {
		t.Fatal("Live-Timer-Abschnitt nicht gefunden")
	}
	js := `const els={}; const mk=id=>els[id]||(els[id]={id,textContent:'',attrs:{},dataset:{},setAttribute(k,v){this.attrs[k]=v}});
mk('live-timer').dataset.started='` + strconv.FormatInt(start.UnixMilli(), 10) + `';
['clock-hour','clock-minute','clock-second'].forEach(mk);
const document={getElementById:mk}; setInterval=()=>1;
(function(){` + out[i:j] + `tick();})();
const t=els['live-timer'].textContent; if(t!=='0min 00s'){console.log('FALSCH: '+t);process.exit(1)}
for(const k of ['clock-hour','clock-minute','clock-second']) if(/-\d/.test(els[k].attrs.transform||'')){console.log('negativ in '+k+': '+els[k].attrs.transform);process.exit(1)}
`
	f := filepath.Join(t.TempDir(), "timer0.js")
	if err := os.WriteFile(f, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("Timer: %v\n%s", err, b)
	}
}

// Die leise geladenen Monatsdiagramme melden einen echten Fehler (HTTP-Fehler oder Netzfehler) in der
// Statusleiste, und das Diagramm zeigt „nicht geladen“ statt eines leeren Monats.
func TestMonthlyChartsReportFailure(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	tpl, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "timetracking.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(tpl), "\r\n", "\n")
	i := strings.Index(src, "async function loadMonthlyCharts() {")
	j := strings.Index(src, "\n}\n\n(function initMonthlyCharts")
	if i < 0 || j < i {
		t.Fatal("loadMonthlyCharts nicht gefunden")
	}
	js := `let chartYear=2026, chartMonth=12, monthBarChart=null, monthPieChart=null, charts=0, errors=[];
const MONTH_NAMES=Array(12).fill('Monat'); const els={};
const document={getElementById:id=>els[id]||(els[id]={textContent:'',href:''})};
const tok=()=>'t'; function showGlobalError(a,b){errors.push(a+'|'+b)}
function Chart(){charts++; this.destroy=()=>{}}
const cases={http:()=>Promise.resolve({ok:false,status:500,json:async()=>({})}), net:()=>Promise.reject(new Error('offline'))};
` + src[i:j] + `
}
(async()=>{
  for (const [name, f] of Object.entries(cases)) {
    errors=[]; charts=0; fetch=f; await loadMonthlyCharts();
    if (errors.length!==1 || charts!==0 || !/nicht geladen/.test(els['month-label'].textContent)) { console.log(name+': '+JSON.stringify({errors,charts,label:els['month-label'].textContent})); process.exit(1) }
    els['month-label'].textContent='';
  }
  errors=[]; fetch=()=>Promise.resolve({ok:true,status:200,json:async()=>({data:[]})}); await loadMonthlyCharts();
  if (errors.length||charts!==2) { console.log('Erfolg: '+JSON.stringify({errors,charts})); process.exit(1) }
})();
`
	f := filepath.Join(t.TempDir(), "charts.js")
	if err := os.WriteFile(f, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("Diagramme: %v\n%s", err, b)
	}
}
