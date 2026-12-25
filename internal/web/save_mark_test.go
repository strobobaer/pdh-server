package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestSaveMarkParse(t *testing.T) {
	m, err := parseSaveMark(`{"on":true,"line":false,"blink":true,"line_color":"accent","bg_color":"#12ab9f","trans":40}`)
	if err != nil || m.Line || !m.Blink || m.LineColor != "accent" || m.BgColor != "#12ab9f" || m.Trans != 40 {
		t.Fatalf("%+v %v", m, err)
	}
	for _, bad := range []string{``, `[]`, `{"line_color":"red;}"}`, `{"bg_color":"#12"}`, `{"trans":101}`, `{"trans":-1}`, `{"x":1}`} {
		if _, err := parseSaveMark(bad); err == nil {
			t.Errorf("%q angenommen", bad)
		}
	}
	if d := saveMarkBase; !d.On || !d.Line || d.Blink || d.LineColor != "" || d.BgColor != "" {
		t.Errorf("Vorgabe: an, Rahmen, ohne Blinken, Warnfarbe – ist %+v", d)
	}
}

func TestSaveMarkFirmSave(t *testing.T) {
	t.Cleanup(func() { setFirmSaveMark("") })
	setFirmSaveMark("")
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	const path = "/admin/gestaltung/speichertaste"
	if rec := uiFramePost(t, h, h.SaveMarkFirmWeb, path, "on=1&trans=50", "", true); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", rec.Code)
	}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permUIDefaults }
	if _, perm, _, _, ok := matchGate("POST", path); !ok || perm != permUIDefaults {
		t.Errorf("Gate-Regel fehlt: %v %q", ok, perm)
	}
	if rec := uiFramePost(t, h, h.SaveMarkFirmWeb, path, "on=1&trans=500", "", true); rec.Code != http.StatusBadRequest {
		t.Errorf("Transparenz 500: HTTP %d", rec.Code)
	}
	body := "on=1&blink=1&line_color=own&line_own=%23112233&bg_color=ok&trans=50"
	if rec := uiFramePost(t, h, h.SaveMarkFirmWeb, path, body, "", true); rec.Code != http.StatusSeeOther {
		t.Fatalf("speichern: HTTP %d %s", rec.Code, rec.Body)
	}
	want := SaveMark{On: true, Blink: true, LineColor: "#112233", BgColor: "ok", Trans: 50}
	if got := firmSaveMark(); got != want {
		t.Errorf("Firma: %+v", got)
	}
	if v := h.getUpdateSetting(context.Background(), keySaveMark, ""); !strings.Contains(v, "#112233") {
		t.Errorf("gespeichert: %q", v)
	}
	if rec := uiFramePost(t, h, h.SaveMarkFirmWeb, path, "reset=1", "", true); rec.Code != http.StatusSeeOther || firmSaveMark() != saveMarkBase {
		t.Errorf("Vorgabe des PDH: HTTP %d, %+v", rec.Code, firmSaveMark())
	}
}

// Nur der neue Rahmen hat das Band: der klassische bleibt unverändert.
func TestSaveMarkWired(t *testing.T) {
	out := renderFrameForTest(t, "server_config", frameTestData(true))
	for _, want := range []string{"PDH_MARK_DEFAULT = {", "window.PDH_MARK_SAVED = ", `class="look-mark"`, "lookMarkFirm()"} {
		if !strings.Contains(out, want) {
			t.Errorf("neuer Rahmen ohne %q", want)
		}
	}
	if !regexp.MustCompile(`PDH_MARK_SAVED =\s*null`).MatchString(out) {
		t.Error("ohne eigene Wahl muss null ankommen")
	}
	old := renderFrameForTest(t, "server_config", frameTestData(false))
	for _, not := range []string{"PDH_MARK_DEFAULT", "look-mark"} {
		if strings.Contains(old, not) {
			t.Errorf("klassischer Rahmen mit %q", not)
		}
	}
}

func TestSaveMarkScript(t *testing.T) {
	src := uiFile(t, "pdh-save.js")
	runNode(t, `
const classes = new Set(), props = {}, listeners = {};
let dirtyRec = false, dirtySet = false;
const root = { dataset: {}, classList: { toggle(c, on) { if (on) classes.add(c); else classes.delete(c); } },
  style: { setProperty(k, v) { props[k] = v; } } };
global.window = { PDH_MARK_DEFAULT: { on: true }, addEventListener() {}, pdhSettings: { dirty: () => dirtySet } };
global.document = { documentElement: root, addEventListener(n, f) { (listeners[n] = listeners[n] || []).push(f); },
  querySelector: (s) => (s === 'form[data-rec-dirty="1"]' && dirtyRec ? {} : null), querySelectorAll: () => [] };
global.setInterval = () => 0;
`+src+`
const out = (t) => console.log(t);
const m = window.pdhSave;
m.mark({ on: true, line: true, blink: false, line_color: '', bg_color: '#112233', trans: 84 });
if (root.dataset.savemark !== 'on' || root.dataset.savemarkLine !== 'on' || root.dataset.savemarkBlink !== 'off') out('Schalter ' + JSON.stringify(root.dataset));
if (props['--savemark-line'] !== 'var(--warn)' || props['--savemark-bg'] !== '#112233' || props['--savemark-alpha'] !== '16%') out('Farben ' + JSON.stringify(props));
m.markCheck(); if (classes.has('pdh-unsaved')) out('markiert ohne Änderung');
dirtyRec = true; m.markCheck(); if (!classes.has('pdh-unsaved')) out('Formular geändert: nicht markiert');
dirtyRec = false; dirtySet = true; m.markCheck(); if (!classes.has('pdh-unsaved')) out('Einstellung geändert: nicht markiert');
dirtySet = false; m.markCheck(); if (classes.has('pdh-unsaved')) out('nach dem Speichern noch markiert');
m.mark({ on: false }); if (root.dataset.savemark !== 'off') out('aus');
`)
	css := uiFile(t, "pdh.css")
	i := strings.Index(css, "prefers-reduced-motion:reduce){html.pdh-unsaved")
	if i < 0 || !strings.Contains(css[i:], "animation:none") {
		t.Error("bei reduzierter Bewegung darf nichts blinken")
	}
}

// Eigene Wahl: über den Weg der Darstellung speichern, mit „firm“ zurück zur Firmenvorgabe.
func TestSaveMarkUserIntegration(t *testing.T) {
	e := newKVPEnv(t)
	u := e.person("mark", e.roleNone)
	save := func(mark string) int {
		return e.do(e.h.AppearanceSaveWeb, "POST", "/account/appearance", u, nil, url.Values{"mark": {mark}}).Code
	}
	if c := save(`{"on":true,"line":false,"blink":true,"line_color":"#010203","bg_color":"","trans":10}`); c != http.StatusOK {
		t.Fatalf("speichern: HTTP %d", c)
	}
	m := e.h.userSaveMark(t.Context(), u.ID)
	if m == nil || m.Line || !m.Blink || m.LineColor != "#010203" || m.Trans != 10 {
		t.Fatalf("gelesen: %+v", m)
	}
	if c := save(`{"line_color":"x"}`); c != http.StatusBadRequest {
		t.Errorf("ungültig: HTTP %d", c)
	}
	if c := save(""); c != http.StatusOK || e.h.userSaveMark(t.Context(), u.ID) == nil {
		t.Errorf("ohne Angabe bleibt die Wahl: HTTP %d", c)
	}
	if c := save("firm"); c != http.StatusOK || e.h.userSaveMark(t.Context(), u.ID) != nil {
		t.Errorf("wie Firmenvorgabe: HTTP %d", c)
	}
}
