package web

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Rechenregeln von pdh-saver.js: Was gilt als nicht gespeichert, wann wird gesperrt statt
// abgemeldet, welches Fenster entscheidet.
func TestSaverDecideAndDirty(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-saver.js"))
	harness := extractJSFuncs(t, src, "saverFieldDirty", "saverDecide", "saverLeader") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
const f = (o) => Object.assign({type:'text', value:'', defaultValue:'', form:{method:'post'}, dataset:{}, closest:()=>null}, o);
eq(saverFieldDirty(f({value:'neu'})), true, 'geändertes Textfeld');
eq(saverFieldDirty(f({value:'x', defaultValue:'x'})), false, 'unverändert');
eq(saverFieldDirty(f({type:'search', value:'neu'})), false, 'Suchfeld');
eq(saverFieldDirty(f({value:'neu', form:{method:'get'}})), false, 'Filterformular (GET)');
eq(saverFieldDirty(f({value:'neu', form:{getAttribute:()=>null}})), false, 'Formular ohne method (GET)');
eq(saverFieldDirty(f({value:'neu', dataset:{saverIgnore:''}})), false, 'data-saver-ignore');
eq(saverFieldDirty(f({value:'neu', closest:(s)=> s.indexOf('data-saver-ignore') >= 0 ? {} : null})), false, 'data-saver-ignore am Vorfahren');
eq(saverFieldDirty(f({type:'checkbox', checked:true, defaultChecked:false})), true, 'Haken');
eq(saverFieldDirty(f({type:'radio', checked:false, defaultChecked:false})), false, 'Auswahlknopf unverändert');
eq(saverFieldDirty(f({type:'hidden', value:'b', dataset:{initial:'a'}})), true, 'Auswahl mit data-initial');
eq(saverFieldDirty(f({type:'hidden', value:'b', defaultValue:'a'})), false, 'verstecktes Feld ohne data-initial');
eq(saverFieldDirty(f({type:'submit', value:'neu'})), false, 'Knopf');
eq(saverFieldDirty(f({type:'file', value:'C:\\x.pdf'})), true, 'gewählte Datei');
eq(saverFieldDirty(f({value:'neu', disabled:true})), false, 'gesperrtes Feld');
eq(saverFieldDirty(f({tagName:'SELECT', type:'select-one', options:[{selected:true, defaultSelected:false},{selected:false, defaultSelected:true}]})), true, 'Auswahlliste geändert');
eq(saverFieldDirty(f({tagName:'SELECT', type:'select-one', options:[{selected:true, defaultSelected:true}]})), false, 'Auswahlliste unverändert');
eq(saverFieldDirty(f({tagName:'SELECT', type:'select-one', options:[{selected:true, defaultSelected:false}]})), false, 'Auswahlliste ohne Vorauswahl, erste gewählt');
eq(saverFieldDirty(f({value:'neu', form:null})), true, 'Feld ohne Formular');
eq(saverDecide([{dirty:false},{dirty:false}], 2000, 2), 'abmelden', 'alle gespeichert');
eq(saverDecide([{dirty:false},{dirty:true}], 500, 2), 'sperren', 'ein Fenster ungespeichert');
eq(saverDecide([{dirty:false}], 2000, 2), 'sperren', 'ein Fenster antwortet nicht binnen 2 s');
eq(saverDecide([{dirty:false}], 500, 2), '', 'noch warten');
eq(saverDecide([{dirty:false}], 0, 1), 'abmelden', 'nur dieses Fenster, gespeichert');
eq(saverDecide([{}], 0, 1), 'sperren', 'Antwort ohne Angabe');
eq(saverLeader(['b','a','c'], 'a'), true, 'kleinste Kennung führt');
eq(saverLeader(['b','a'], 'b'), false, 'andere folgt');
eq(saverLeader([], 'b'), true, 'allein');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

// Merker, die der Wächter findet, die aber keine nicht gespeicherte Arbeit bedeuten – mit Grund.
var dirtyMarkerExempt = map[string]string{
	"pdh-board.js":                     "„unklar“ ist nur Meldungstext beim Ziehen, jede Karte wird sofort gespeichert",
	"pdh-tree-drag.js":                 "returnValue des Nachfrage-Dialogs, kein Formularstand",
	"frame.gohtml":                     "Anzeige „nicht gespeichert“ des Menübands, der Stand kommt aus pdh-edit.js",
	"global_dashboard.gohtml":          "eigener Leitstand-Kopf, dort läuft kein Bildschirmschoner (saverBootFor)",
	"help.gohtml":                      "Handbuchtext",
	"hmi_viewer.gohtml":                "beforeunload trennt nur die Live-Verbindung",
	"mqtt_broker.gohtml":               "beforeunload trennt nur die Live-Verbindung",
	"terminal.gohtml":                  "Terminal, dort läuft kein Bildschirmschoner (saverBootFor)",
	"inventory_stocktake_count.gohtml": "Anzeige „nicht gespeichert“, der Stand kommt aus pdh-stocktake.js",
}

// Wächter: Jedes Skript mit eigenem „nicht gespeichert“-Merker trägt sich in pdhDirtyChecks ein.
func TestDirtyMarkersRegistered(t *testing.T) {
	marker := regexp.MustCompile(`beforeunload|returnValue|dirty\s*[:=]|\bunsaved\b|unklar`)
	files, _ := filepath.Glob("../../web/static/ui/*.js")
	tpls, _ := filepath.Glob("../../web/templates/*.gohtml")
	seen := map[string]bool{}
	for _, f := range append(files, tpls...) {
		b := readStatic(t, f)
		name := filepath.Base(f)
		if strings.HasSuffix(f, "pdh-saver.js") || !marker.MatchString(b) {
			continue
		}
		if _, ok := dirtyMarkerExempt[name]; ok {
			seen[name] = true
			continue
		}
		if !strings.Contains(b, "pdhDirtyChecks") {
			t.Errorf("%s hat einen eigenen Merker, aber keinen Eintrag in pdhDirtyChecks", name)
		}
	}
	for name := range dirtyMarkerExempt {
		if !seen[name] {
			t.Errorf("Ausnahme %s ist überflüssig (kein Merker mehr) – aus dirtyMarkerExempt entfernen", name)
		}
	}
	// Die im Auftrag genannten Stellen tragen sich ausdrücklich ein.
	for _, f := range []string{"../../web/static/ui/pdh-edit.js", "../../web/static/ui/pdh-stocktake.js",
		"../../web/static/ui/pdh-book.js", "../../web/static/ui/pdh-upload.js", "../../web/templates/ms_doc.gohtml"} {
		if !strings.Contains(readStatic(t, f), "pdhDirtyChecks") {
			t.Errorf("%s: kein Eintrag in pdhDirtyChecks", filepath.Base(f))
		}
	}
}

// pdh-saver.js steht in beiden Rahmen vor allen übrigen Skripten des Rahmens, und pdh-boot
// trägt den Eintrag saver.
func TestSaverScriptInBothFrames(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		name := map[bool]string{false: "klassisch", true: "neu"}[newFrame]
		page := renderFrameForTest(t, "server_config", frameTestData(newFrame))
		src := withUIScripts(t, page)
		if !strings.Contains(src, "pdh-saver.js") {
			t.Errorf("%s: pdh-saver.js nicht eingebunden", name)
			continue
		}
		saver, app := strings.Index(page, uiURL("pdh-saver.js")), strings.Index(page, uiURL("pdh-app.js"))
		if saver < 0 || app < 0 || saver > app {
			t.Errorf("%s: pdh-saver.js muss vor pdh-app.js stehen (Hülle um EventSource)", name)
		}
		if es := strings.Index(page, "new EventSource"); es >= 0 && es < saver {
			t.Errorf("%s: ein Strom wird vor pdh-saver.js geöffnet", name)
		}
		// Im Kopf: Seiten öffnen Ströme auch in Skripten mitten im Inhalt (z. B. mqtt_broker.gohtml).
		if body := strings.Index(page, "<body"); body < 0 || saver > body {
			t.Errorf("%s: pdh-saver.js muss im Kopf stehen (vor <body>)", name)
		}
		if n := strings.Count(page, uiURL("pdh-saver.js")); n != 1 {
			t.Errorf("%s: pdh-saver.js %d-mal eingebunden", name, n)
		}
		s, ok := bootOf(t, page)["saver"].(map[string]any)
		if !ok {
			t.Errorf("%s: pdh-boot ohne saver", name)
			continue
		}
		for _, k := range []string{"on", "idle", "wake", "lock"} {
			if _, ok := s[k]; !ok {
				t.Errorf("%s: pdh-boot saver ohne %s", name, k)
			}
		}
	}
}

// K4: Die Rückfrage „Als andere Person anmelden“ wählt „Abbrechen“ vor; Verwerfen ist nie der Akzentknopf.
func TestSaverConfirmSafeDefault(t *testing.T) {
	js := readStatic(t, "../../web/static/ui/pdh-schoner.js")
	if !strings.Contains(js, "confirmBox.hidden = false; $('sv-other-no').focus();") || strings.Contains(js, "$('sv-other-yes').focus()") {
		t.Error("pdh-schoner.js: nach „Als andere Person anmelden“ muss der Fokus auf „Abbrechen“ stehen")
	}
	out := renderSaverPage(t, saverPageData{Style: "fiori", Theme: "dark", Locked: true, LockName: "Max Muster"})
	if !regexp.MustCompile(`class="sv-btn" id="sv-other-yes"`).MatchString(out) || strings.Contains(out, `primary" id="sv-other-yes"`) {
		t.Error("„Zur Anmeldung“ (verwirft die Eingaben) darf nicht der Akzentknopf sein")
	}
}

// Sicherheitsregeln für pdh-saver.js: keine Cookies, kein Kennwort, Nachrichten nur vom eigenen
// Rahmen und nur die drei Werte, Ebene lädt genau /schoner?ebene=1.
func TestSaverScriptRulesParent(t *testing.T) {
	src := readStatic(t, "../../web/static/ui/pdh-saver.js")
	for _, bad := range []string{"document.cookie", "pdh_token", "pdh_saver", "innerHTML", "console.", "eval(",
		"kennwort", "password", "'*'", `"*"`} {
		if strings.Contains(src, bad) {
			t.Errorf("pdh-saver.js enthält %q", bad)
		}
	}
	for _, want := range []string{"ev.origin !== location.origin", "ev.source !== ", "'/schoner?ebene=1'",
		"'entsperrt'", "'andere'", "'verwerfen'", "BroadcastChannel('pdh-saver')", "window.__pdhStreams",
		"'/api/admin-tools/active'", "'/schoner/start'", "inert"} {
		if !strings.Contains(src, want) {
			t.Errorf("pdh-saver.js ohne %s", want)
		}
	}
	app := readStatic(t, "../../web/static/ui/pdh-app.js")
	if !strings.Contains(app, "minutes > 0 && !pdhSaverOn()") || strings.Count(app, "pdhSaverQuiet()") < 3 {
		t.Error("pdh-app.js: Auto-Logout und „Anmeldung abgelaufen“ achten nicht auf den Bildschirmschoner")
	}
	login := readStatic(t, "../../web/templates/login.gohtml")
	if !strings.Contains(login, "pdh-saver") || !strings.Contains(login, `/^\/login(\/rfid|\/change)?$/`) {
		t.Error("login.gohtml meldet die neue Anmeldung (auch nach Kennwortwechsel) nicht an gesperrte Fenster")
	}
}

// Nachbesserungen beim Abschluss von Aufgabe 12: Verwerfen ohne Nachfrage anderer Skripte, Ersatz für den
// Auto-Logout, wenn der Schoner nicht starten darf, Hochladen ändert das Feld nicht.
func TestSaverFallbackAndUnload(t *testing.T) {
	src := readStatic(t, "../../web/static/ui/pdh-saver.js")
	if !regexp.MustCompile(`addEventListener\('beforeunload', function \(ev\) \{\s*if \(leaving\) \{ ev\.stopImmediatePropagation\(\); \}\s*\}, true\)`).MatchString(src) {
		t.Error("beforeunload muss in der Einfangphase laufen (vor den Nachfragen der Seiten)")
	}
	if !regexp.MustCompile(`r\.status === 403 \|\| r\.status === 409\)[\s\S]{0,400}legacyLogout\(\)`).MatchString(src) ||
		!strings.Contains(src, "boot.idleMinutes") || !strings.Contains(src, "'/logout'") {
		t.Error("ohne Schoner (403/409) fehlt der Ersatz für den Auto-Logout")
	}
	if !regexp.MustCompile(`if \(active\) \{\s*ev\.preventDefault\(\);\s*ev\.stopPropagation\(\);`).MatchString(src) {
		t.Error("htmx-Abfragen während des Schoners: abbrechen und nicht weiterreichen")
	}
	up := readStatic(t, "../../web/static/ui/pdh-upload.js")
	if strings.Contains(up, "input.value = ''") || !strings.Contains(up, "input.dataset.saverIgnore = ''") {
		t.Error("pdh-upload.js: das Feld bleibt wie bisher, nur der Schoner übersieht es nach dem Hochladen")
	}
}
