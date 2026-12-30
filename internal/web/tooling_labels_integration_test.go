//go:build integration

package web

import (
	"net/url"
	"strings"
	"testing"
)

// Etiketten für Werkzeuge: Vorschau und PDF aus derselben Auswahl, nur sichtbare Werkzeuge, Tasten an Akte und Liste.
func TestToolingLabels(t *testing.T) {
	e := newTLEnv(t)
	mine, second, foreign := e.tool("Eigenes ", e.dA, ""), e.tool("Zweites ", e.dA, ""), e.tool("Fremdes ", e.dB, "")
	e.exec(`UPDATE tooling_items SET engraved_no = 'A 12' WHERE id = $1::uuid`, mine)
	uid := e.newFrameUser("tllabel", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	none := e.newFrameUser("tllabelnone", "infrastructure.view@"+e.dA)
	num := func(id string) string { return e.str(`SELECT number FROM tooling_items WHERE id = $1::uuid`, id) }

	page := e.get(uid, "/werkzeuge/etiketten?werkzeug="+mine+"&werkzeug="+foreign)
	wantBody(t, "Vorschau", page, []string{num(mine), "Gravur", "A 12", `data-post="/werkzeuge/etiketten/print"`, `name="werkzeug" value="` + mine + `"`}, []string{num(foreign), num(second)})
	list := e.get(uid, "/werkzeuge/etiketten?liste=1&q="+url.QueryEscape("Zweites "+e.sfx))
	wantBody(t, "Liste", list, []string{num(second)}, []string{num(mine)})
	wantBody(t, "ohne Auswahl", e.get(uid, "/werkzeuge/etiketten"), []string{"Keine Etiketten für diese Auswahl"}, []string{num(mine)})
	wantCode(t, "ohne Recht", e.do("GET", "/werkzeuge/etiketten?werkzeug="+mine, none, nil), 403)
	wantCode(t, "Druck ohne Recht", e.do("POST", "/werkzeuge/etiketten/print", none, url.Values{"werkzeug": {mine}, "printer": {"datei"}}), 403)

	stand := strings.SplitN(strings.SplitN(page, `data-stand="`, 2)[1], `"`, 2)[0]
	w := e.do("POST", "/werkzeuge/etiketten/print", uid, url.Values{"werkzeug": {mine, foreign}, "printer": {printTargetFile}, "job": {newPrintJob()}, "stand": {stand}})
	wantCode(t, "PDF", w, 200)
	if !strings.HasPrefix(w.Body.String(), "%PDF") {
		t.Errorf("keine PDF-Datei: %.80s", w.Body)
	}
	e.exec(`UPDATE tooling_items SET engraved_no = 'B 1' WHERE id = $1::uuid`, mine)
	wantCode(t, "veraltete Vorschau", e.do("POST", "/werkzeuge/etiketten/print", uid, url.Values{"werkzeug": {mine}, "printer": {printTargetFile}, "job": {newPrintJob()}, "stand": {stand}}), 409)

	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+mine), []string{"/werkzeuge/etiketten?werkzeug=" + mine}, nil)
	wantBody(t, "Taste der Liste", e.get(uid, "/werkzeuge?liste=1&q=Zweites"), []string{"/werkzeuge/etiketten?liste=1"}, nil)
}
