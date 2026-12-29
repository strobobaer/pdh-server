package web

import (
	"errors"
	"html/template"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// F8 (Korrekturrunde der Schlussprüfung): Scheitert die Vorlage eines htmx-Bereichs mitten im Zeichnen,
// muss X-PDH-Error im Kopf der Antwort stehen – der Kopf geht mit dem ersten geschriebenen Byte hinaus.
// Deshalb zeichnet der Bereich erst in einen Puffer; halb gezeichnetes HTML kommt nie bei der Person an.
func TestPanelRenderErrorHeadBeforeBody(t *testing.T) {
	broken := template.Must(template.New("t").Parse(
		`{{define "snmp-panel"}}<div id="snmp-panel">halb {{.GibtEsNicht}}</div>{{end}}`))
	h := &Handler{tmpl: broken}
	rec := httptest.NewRecorder()
	h.snmpRender(rec, httptest.NewRequest("GET", "/", nil), snmpTab{})
	res := rec.Result() // Kopf so, wie er mit dem ersten Byte hinausging
	if res.Header.Get("X-PDH-Error") == "" {
		t.Errorf("SNMP: X-PDH-Error fehlt im gesendeten Kopf (%v)", res.Header)
	}
	body := rec.Body.String()
	if strings.Contains(body, "halb") || !strings.Contains(body, `id="snmp-panel"`) {
		t.Errorf("SNMP: Antwort %q – erwartet nur der Fehlerbereich, kein halber Bereich", body)
	}

	// Gelingt die Vorlage, kommt sie unverändert und ohne Fehlerkopf
	ok := template.Must(template.New("t").Parse(`{{define "snmp-panel"}}<div id="snmp-panel">gut</div>{{end}}`))
	h = &Handler{tmpl: ok}
	rec = httptest.NewRecorder()
	h.snmpRender(rec, httptest.NewRequest("GET", "/", nil), snmpTab{})
	if rec.Result().Header.Get("X-PDH-Error") != "" || rec.Body.String() != `<div id="snmp-panel">gut</div>` {
		t.Errorf("SNMP ohne Fehler: Kopf %q, Inhalt %q", rec.Result().Header.Get("X-PDH-Error"), rec.Body.String())
	}

	// gemeinsame Hilfsfunktion (auch ESPPDH): erst Teile geschrieben, dann Fehler
	rec = httptest.NewRecorder()
	writePanel(rec, func(b io.Writer) error {
		_, _ = io.WriteString(b, `<div id="esppdh-panel">halb`)
		return errors.New("vorlage kaputt")
	}, func(e error) string { return `<div id="esppdh-panel">ESPPDH: ` + e.Error() + `</div>` })
	if rec.Result().Header.Get("X-PDH-Error") == "" || rec.Body.String() != `<div id="esppdh-panel">ESPPDH: vorlage kaputt</div>` {
		t.Errorf("writePanel: Kopf %q, Inhalt %q", rec.Result().Header.Get("X-PDH-Error"), rec.Body.String())
	}
}
