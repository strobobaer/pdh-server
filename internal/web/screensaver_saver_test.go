package web

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Rechenregeln von pdh-saver.js: Was gilt als nicht gespeichert, wann wird gesperrt statt
// abgemeldet, welches Fenster entscheidet.
func TestSaverDecideAndDirty(t *testing.T) {
	src := []byte(readStatic(t, "../../web/static/ui/pdh-saver.js"))
	harness := extractJSFuncs(t, src, "saverFieldDirty", "saverValueChanged", "saverDecide", "saverLeader") + `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
// Formular wie im Browser: form.method meldet ohne Attribut „get“, getAttribute dagegen null.
const form = (a, els) => ({method: String((a || {}).method || 'get').toLowerCase(), getAttribute: (n) => (a && n in a ? a[n] : null), elements: els || []});
const btn = (tag, a) => ({tagName: tag, type: String((a || {}).type || (tag === 'BUTTON' ? 'submit' : 'text')), getAttribute: (n) => (a && n in a ? a[n] : null)});
const f = (o) => Object.assign({type:'text', value:'', defaultValue:'', form:form({method:'post'}), dataset:{}, closest:()=>null}, o);
eq(saverFieldDirty(f({value:'neu'})), true, 'geändertes Textfeld');
eq(saverFieldDirty(f({value:'x', defaultValue:'x'})), false, 'unverändert');
eq(saverFieldDirty(f({type:'search', value:'neu'})), false, 'Suchfeld');
eq(saverFieldDirty(f({value:'neu', form:form({method:'get'})})), false, 'Filterformular (method="get")');
eq(saverFieldDirty(f({value:'neu', form:form({method:'GET'})})), false, 'Filterformular (method="GET")');
eq(saverFieldDirty(f({value:'neu', form:form({})})), true, 'Formular ohne method zählt als Arbeit');
eq(saverFieldDirty(f({value:'neu', form:form({'hx-get':'/x'})})), false, 'Filterformular (hx-get)');
eq(saverFieldDirty(f({value:'neu', form:form({method:'get', 'hx-post':'/x'})})), true, 'method="get" mit hx-post schreibt');
// N3: Der Absendeknopf (im Formular oder per form=-Attribut, beides in form.elements) zählt mit.
eq(saverFieldDirty(f({value:'neu', form:form({method:'get'}, [btn('BUTTON', {'hx-post':'/x'})])})), true, 'Absendeknopf mit hx-post schreibt');
eq(saverFieldDirty(f({value:'neu', form:form({'hx-get':'/x'}, [btn('BUTTON', {'hx-delete':'/x'})])})), true, 'Knopf mit hx-delete schreibt');
eq(saverFieldDirty(f({value:'neu', form:form({method:'get'}, [btn('INPUT', {type:'submit', formmethod:'POST'})])})), true, 'formmethod="post" schreibt');
eq(saverFieldDirty(f({value:'neu', form:form({method:'get'}, [btn('BUTTON', {}), btn('INPUT', {type:'text', 'hx-post':'/x'})])})), false, 'gewöhnlicher Knopf: weiter Filter');
eq(saverFieldDirty(f({value:'neu', form:form({role:'search'})})), false, 'Formular role="search"');
eq(saverFieldDirty(f({value:'neu', form:null, closest:(s)=> s.indexOf('role="search"') >= 0 ? {} : null})), false, 'Bereich role="search"');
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
eq(saverDecide([{id:'a',dirty:false},{id:'b',dirty:false}], 2000, ['a','b'], []), 'abmelden', 'alle gespeichert, nach 2 s');
eq(saverDecide([{id:'a',dirty:false},{id:'b',dirty:false}], 1900, ['a','b'], []), '', 'alle gespeichert: abmelden wartet die 2 s');
eq(saverDecide([{id:'a',dirty:false},{id:'b',dirty:true}], 500, ['a','b'], []), 'sperren', 'ein Fenster ungespeichert: sofort');
eq(saverDecide([{id:'a',dirty:false}], 2000, ['a','b'], []), 'sperren', 'ein Fenster antwortet nicht binnen 2 s');
eq(saverDecide([{id:'a',dirty:false}], 500, ['a','b'], []), '', 'noch warten');
eq(saverDecide([{id:'a',dirty:false}], 0, ['a'], []), '', 'nur dieses Fenster: auch abmelden wartet');
eq(saverDecide([{id:'a',dirty:false}], 2000, ['a'], []), 'abmelden', 'nur dieses Fenster, gespeichert, nach 2 s');
eq(saverDecide([{id:'a',dirty:false}], 2000, ['a'], ['s']), 'sperren', 'schlafendes Fenster mit Eingabe');
eq(saverDecide([{id:'a',dirty:false}], 60000, ['a'], ['tot']), 'sperren', 'Eintrag ohne lebendes Fenster');
eq(saverDecide([{id:'a',dirty:false},{id:'s',dirty:false}], 2000, ['a'], ['s']), 'abmelden', 'Fenster mit Eintrag meldet gespeichert');
eq(saverDecide([{dirty:false}], 2000, ['a'], []), 'sperren', 'Antwort ohne Kennung zählt für kein Fenster');
eq(saverDecide([{}], 0, ['a'], []), 'sperren', 'Antwort ohne Angabe');
eq(saverLeader(['b','a','c'], 'a'), true, 'kleinste Kennung führt');
eq(saverLeader(['b','a'], 'b'), false, 'andere folgt');
eq(saverLeader([], 'b'), true, 'allein');
if (out.length) console.log(out.join('\n'));`
	runNode(t, harness)
}

// Verhalten von pdh-saver.js (testdata/saver_dom.js): Kanal zwischen Fenstern (schlafendes Fenster mit Eingabe,
// Eintrag ohne lebendes Fenster), Antworten von /schoner/start (200/401/403/409/503), Ersatz-Abmelden mit
// Administrator-Werkzeugen, Bildlauf und Ereignisse aus Skripten, Formular ohne method, Entsperren und Anmeldung.
func TestSaverScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := filepath.Join("..", "..", "web", "static", "ui", "pdh-saver.js")
	if out, err := exec.Command(node, filepath.Join("testdata", "saver_dom.js"), js).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Merker, die der Wächter findet, die aber keine nicht gespeicherte Arbeit bedeuten – mit Grund.
var dirtyMarkerExempt = map[string]string{
	"pdh-board.js":                     "„unklar“ ist nur Meldungstext beim Ziehen, jede Karte wird sofort gespeichert",
	"pdh-tree-drag.js":                 "returnValue des Nachfrage-Dialogs, kein Formularstand",
	"pdh-std.js":                       "returnValue des Dialogs „Grund der Löschvormerkung“; den Stand der Seite liefert pdh-edit.js",
	"pdh-select-add.js":                "returnValue des Dialogs „Neuen Eintrag anlegen“, kein Formularstand (der Wert wird sofort gespeichert)",
	"support.gohtml":                   "„unklar“ ist nur der Versandstand einer gestellten Anfrage, kein Formularstand",
	"frame.gohtml":                     "Anzeige „nicht gespeichert“ des Menübands, der Stand kommt aus pdh-edit.js",
	"global_dashboard.gohtml":          "eigener Leitstand-Kopf, dort läuft kein Bildschirmschoner (saverBootFor)",
	"help.gohtml":                      "Handbuchtext",
	"hmi_viewer.gohtml":                "beforeunload trennt nur die Live-Verbindung",
	"mqtt_broker.gohtml":               "beforeunload trennt nur die Live-Verbindung",
	"pdh-save.js":                      "nur die Hervorhebung der Taste „Speichern“; der Stand kommt aus pdh-std.js und pdh-settings.js",
	"pdh-hostterm.js":                  "beforeunload trennt nur die Shell; springt der Bildschirmschoner an, soll das Abmelden die Shell beenden (nie eine unbeaufsichtigte Shell hinter einer Sperre)",
	"pdh-print.js":                     "Druckvorschau ohne Bildschirmschoner; gewarnt wird nur, solange ein Druckauftrag unterwegs ist, kein Formularstand",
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
	if !strings.Contains(login, "pdh-saver") || !strings.Contains(login, `/^\/login(\/rfid|\/change|\/2fa)?$/`) {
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

// K5 aus Aufgabe 10: Zusammengesetzte Texte des Players gehen über pdhT (Platzhalter %d), und die Folienschau
// trägt die Schlüssel in pdh-boot.
func TestSlidesComposedTextsTranslated(t *testing.T) {
	src := readStatic(t, "../../web/static/ui/pdh-slides.js")
	if regexp.MustCompile(`' weitere'|'Seite '|' von '`).MatchString(src) {
		t.Error("pdh-slides.js setzt „weitere“ bzw. „Seite x von y“ ohne T zusammen")
	}
	page := readStatic(t, "../../web/templates/screensaver.gohtml")
	for _, k := range []string{"+%d weitere", "… und %d weitere", "Seite %d von %d"} {
		if !strings.Contains(src, "T('"+k+"')") || !strings.Contains(page, `"`+k+`" (t "`+k+`")`) {
			t.Errorf("Text %q: nicht über T bzw. nicht in pdh-boot der Folienschau", k)
		}
	}
}

// Ansichts-Einstellungen, die eine Seite beim Laden per Skript setzt und sofort im Browser merkt, sind keine
// offene Arbeit (Browserprüfung Aufgabe 13: /planner und /admin/roles galten sonst nach dem Laden als „nicht gespeichert“).
func TestSaverViewSettingsIgnored(t *testing.T) {
	for _, c := range []struct{ file, id string }{
		{"../../web/templates/planner.gohtml", `id="pl-height"`},
		// Die Haken der Rechte-Matrix speichern sofort; die Gruppenhaken setzt das Skript beim Laden. Rang und
		// Abteilung der Rollen zählen bis zum Speichern als Arbeit (TestRolesPageRankCountsAsWork).
		{"../../web/templates/roles.gohtml", `class="pm-gcb"`},
		{"../../web/templates/roles.gohtml", `class="pm-cb"`},
	} {
		src := readStatic(t, c.file)
		if !regexp.MustCompile(regexp.QuoteMeta(c.id) + `[^>]*data-saver-ignore`).MatchString(src) {
			t.Errorf("%s: %s ohne data-saver-ignore", filepath.Base(c.file), c.id)
		}
	}
}
