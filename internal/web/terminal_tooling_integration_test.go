//go:build integration

// Terminal › Werkzeugwechsel und Scannen (Werkzeugarchiv Paket 4).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TerminalTooling|ToolingScan' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/tooling"
)

func TestTerminalTooling(t *testing.T) {
	v := newVgEnv(t, false)
	e := v.e
	v.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	kind := e.id(`INSERT INTO tooling_kinds (name) VALUES ('Sägeband ' || $1) RETURNING id::text`, e.sfx)
	place := func(infra, name string) string {
		return e.id(`INSERT INTO tooling_places (infrastructure_id, name, kind_id) VALUES ($1::uuid, $2 || $3::text, $4::uuid) RETURNING id::text`, infra, name, e.sfx, kind)
	}
	tool := func(name, dept, engraved string) string {
		return e.id(`INSERT INTO tooling_items (name, kind_id, department_id, engraved_no) VALUES ($1 || $2::text, $3::uuid, $4::uuid, $5) RETURNING id::text`, name, e.sfx, kind, dept, engraved)
	}
	str := func(q string, args ...any) (s string) {
		e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&s))
		return s
	}
	here, second, foreign := place(v.plant, "Oben "), place(v.sub, "Unten "), place(v.foreign, "Fremd ")
	one, two, other := tool("Band eins ", v.dept, "G1"+e.sfx), tool("Band zwei ", v.dept, ""), tool("Band fremd ", v.otherDept, "")
	e.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, v.foreign, v.dept) // Recht ja, Terminal nein
	reason := e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('change', 'Riss ' || $1) RETURNING id::text`, e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{
			`DELETE FROM tooling_events WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id = $1::uuid)`,
			`DELETE FROM tooling_uses WHERE place_id IN (SELECT id FROM tooling_places WHERE kind_id = $1::uuid)`,
			`DELETE FROM tooling_items WHERE kind_id = $1::uuid`, `DELETE FROM tooling_places WHERE kind_id = $1::uuid`, `DELETE FROM tooling_kinds WHERE id = $1::uuid`,
		} {
			if _, err := e.pool.Exec(bg, q, kind); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM tooling_reasons WHERE id = $1::uuid`, reason)
		_, _ = e.pool.Exec(bg, `DELETE FROM request_once WHERE path = $1`, terminalToolURL)
	})
	card := v.vgCard()
	e.warm()

	get := func(q string) *httptest.ResponseRecorder { return v.do("GET", terminalToolURL+q, nil, v.devCookie) }
	post := func(kv ...string) *httptest.ResponseRecorder {
		return v.do("POST", terminalToolURL, captureKV(kv...), v.devCookie)
	}
	uses := func(place string) string {
		return str(`SELECT COUNT(*)::text FROM tooling_uses WHERE place_id = $1::uuid`, place)
	}

	// Schalter aus (Vorgabe)
	if strings.Contains(v.do("GET", "/terminal/neu", nil, v.devCookie).Body.String(), `href="/terminal/werkzeug"`) {
		t.Error("Kachel ohne Schalter")
	}
	if a, b, c := get("").Code, post("stelle", here).Code, get("/vorschlag?stelle="+here).Code; a != 404 || b != 404 || c != 404 {
		t.Errorf("Schalter aus: %d %d %d", a, b, c)
	}
	_, err := v.h.setTerminalFunctionsDetail(e.ctx, v.term, map[string]bool{"werkzeug": true})
	e.must(err)
	if !strings.Contains(v.do("GET", "/terminal/neu", nil, v.devCookie).Body.String(), `href="/terminal/werkzeug"`) {
		t.Error("Kachel fehlt")
	}

	// nur mit Karte – auch wenn das Terminal sonst ohne Karte bucht
	e.must(v.h.saveTerminalVorgaengeModus(e.ctx, v.term, vorgModusOhneKarte, v.term))
	captureText(t, "ohne Karte", get("").Body.String(), []string{"Bitte mit der Karte anmelden", `data-erf-card=""`}, []string{"Oben "})
	if w := post("stelle", here, "rein", one, "once", newBookOnce()); w.Code != http.StatusForbidden || uses(here) != "0" {
		t.Errorf("ohne Karte gebucht: %d", w.Code)
	}
	// mit Karte, ohne Recht
	v.pdhEnv.card(card)
	captureText(t, "ohne Recht", get("").Body.String(), []string{"Du darfst keine Werkzeuge wechseln"}, []string{"Oben "})
	if w := post("person", card, "stelle", here, "rein", one, "once", newBookOnce()); w.Code != http.StatusForbidden || uses(here) != "0" {
		t.Errorf("ohne Recht gebucht: %d", w.Code)
	}
	for _, p := range []string{"tooling.view", "tooling.change", "infrastructure.view"} {
		e.grant(card, p, v.dept, true)
	}
	e.warm()

	captureText(t, "Auswahl", get("").Body.String(), []string{"Oben ", "Unten ", `data-card-in="1"`}, []string{"Fremd " + e.sfx})
	captureText(t, "Formular", get("?stelle="+here).Body.String(), []string{"Band eins ", "Band zwei ", `name="person" value="` + card + `"`, "data-tl-wizard", "</html>"}, []string{"Band fremd "})
	captureText(t, "fremde Stelle", get("?stelle="+foreign).Body.String(), []string{"gehört nicht zu diesem Terminal", "Oben "}, []string{"data-tl-wizard"})
	captureText(t, "Scan im Lager", get("?code="+url.QueryEscape("g1"+e.sfx)).Body.String(), []string{"Einbauen:", "Band eins ", "&amp;rein=" + one}, nil)

	// Rechte hat die Person auch an der fremden Anlage – das Terminal bucht dort trotzdem nicht
	if w := post("person", card, "stelle", foreign, "rein", one, "once", newBookOnce()); w.Code != http.StatusForbidden || uses(foreign) != "0" {
		t.Errorf("Buchung außerhalb des Terminals: %d", w.Code)
	}
	if w := post("person", v.anna, "stelle", here, "rein", one, "once", newBookOnce()); w.Code != http.StatusConflict || uses(here) != "0" || !strings.Contains(w.Body.String(), "Anmeldung am Terminal hat gewechselt") {
		t.Errorf("Personenwechsel: %d", w.Code)
	}
	if w := post("person", card, "stelle", here, "rein", other, "once", newBookOnce()); w.Code != http.StatusUnprocessableEntity || uses(here) != "0" {
		t.Errorf("Werkzeug einer anderen Abteilung: %d", w.Code)
	}
	form := []string{"person", card, "stelle", here, "rein", one, "once", newBookOnce()}
	w := post(form...)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), terminalToolURL+"?fertig=1") {
		t.Fatalf("Einbau: %d %s", w.Code, w.Body)
	}
	captureText(t, "Ergebnis", v.do("GET", w.Header().Get("Location"), nil, v.devCookie).Body.String(), []string{"Wechsel gespeichert", "Band eins ", "Nächster Wechsel"}, nil)
	if w := post(form...); w.Code != http.StatusSeeOther || uses(here) != "1" {
		t.Errorf("doppelt getippt: %d, %s Einsätze", w.Code, uses(here))
	}
	if by := str(`SELECT started_by::text FROM tooling_uses WHERE place_id = $1::uuid`, here); by != card {
		t.Errorf("Person am Einsatz: %s", by)
	}
	captureText(t, "Scan eingebaut", get("?code="+url.QueryEscape("https://pdh.example/werkzeuge/"+one)).Body.String(), []string{"Im Einsatz:", `name="stelle" value="` + here + `"`}, nil)

	// veralteter Stand und Grund wie am PC
	if w := post("person", card, "stelle", here, "rein", two, "once", newBookOnce(), "note", "alte Eingabe"); w.Code != http.StatusConflict || uses(here) != "1" {
		t.Errorf("veralteter Stand: %d", w.Code)
	} else {
		captureText(t, "veraltet", w.Body.String(), []string{"Inzwischen hat jemand anderes gebucht", "data-tl-wizard"}, []string{"alte Eingabe"})
	}
	use := str(`SELECT id::text FROM tooling_uses WHERE place_id = $1::uuid AND ended_at IS NULL`, here)
	stamp, err := tooling.UseStamp(e.ctx, e.pool, use)
	e.must(err)
	out := []string{"person", card, "stelle", here, "einsatz", use, "stand", stamp, "rein", two, "once", newBookOnce(), "ziel", "waiting", "warum", "ausserplan"}
	if w := post(out...); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `data-tl-start="raus"`) {
		t.Errorf("ohne Grund: %d", w.Code)
	}
	if w := post(append(out, "reason_id", reason)...); w.Code != http.StatusSeeOther {
		t.Fatalf("Wechsel: %d %s", w.Code, w.Body)
	}
	if s := str(`SELECT string_agg(status, ',' ORDER BY name) FROM tooling_items WHERE id = ANY($1::uuid[])`, []string{one, two}); s != "waiting,in_use" {
		t.Errorf("Zustände: %s", s)
	}
	if c := get("/vorschlag?stelle=" + here).Code; c != http.StatusOK {
		t.Errorf("Vorschlag: %d", c)
	}
	if c := get("/vorschlag?stelle=" + foreign).Code; c != http.StatusForbidden {
		t.Errorf("Vorschlag fremd: %d", c)
	}

	// Kopf mit Messern: Inhalt sichtbar, der Ausbau sperrt nichts; nach einem Messertausch lässt er sich erst nach der Meldung einbauen
	e.exec(`UPDATE tooling_items SET status = 'retired', storage_node_id = NULL WHERE id = $1::uuid`, one)
	shelf := e.id(`INSERT INTO storage_nodes (name, type, department_id, created_by) VALUES ('Regal T ' || $1::text, 'regal', $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, v.dept, card)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM storage_nodes WHERE id = $1::uuid`, shelf)
	})
	head := e.id(`INSERT INTO tooling_items (name, kind_id, department_id, build, storage_node_id) VALUES ('Kopf T ' || $1::text, $2::uuid, $3::uuid, 'head', $4::uuid) RETURNING id::text`, e.sfx, kind, v.dept, shelf)
	set := e.id(`INSERT INTO tooling_items (name, kind_id, department_id, build, parent_id, storage_node_id) VALUES ('Satz T ' || $1::text, $2::uuid, $3::uuid, 'set', $4::uuid, $5::uuid) RETURNING id::text`, e.sfx, kind, v.dept, head, shelf)
	captureText(t, "Satz gescannt", get("?code="+url.QueryEscape("https://pdh.example/werkzeuge/"+set)).Body.String(), []string{"stecken in einem Kopf"}, nil)
	page := get("?stelle=" + second).Body.String()
	captureText(t, "Kopf zur Auswahl", page, []string{"Messer: WZ-", "Satz T ", `value="` + head + `"`}, []string{`value="` + set + `"`, "data-tl-blocked"})
	if w := post("person", card, "stelle", second, "rein", head, "once", newBookOnce()); w.Code != http.StatusSeeOther {
		t.Fatalf("Kopf einbauen: %d %s", w.Code, w.Body)
	}
	useOf := func(item string) (use, stamp string) {
		use = str(`SELECT id::text FROM tooling_uses WHERE item_id = $1::uuid AND ended_at IS NULL`, item)
		stamp, err := tooling.UseStamp(e.ctx, e.pool, use)
		e.must(err)
		return use, stamp
	}
	hu, hs := useOf(head)
	ku, ks := useOf(set)
	captureText(t, "Kopf ausbauen", get("?stelle="+second).Body.String(), []string{`name="messer_einsatz" value="` + ku + `"`, "laufen nach dem nächsten Einbau weiter", "Satz T "}, []string{"messer_scharf", `value="propose"`, `value="retire"`})
	off := []string{"person", card, "stelle", second, "einsatz", hu, "stand", hs, "nichts", "1", "ziel", "stock", "warum", "plan"}
	if w := post(append(off, "once", newBookOnce())...); w.Code != http.StatusConflict {
		t.Errorf("ohne Stand der Messer: %d", w.Code)
	}
	// Satz einer anderen Abteilung: Die Person am Terminal sagt nichts über ihn aus, der Wechsel des Kopfs geht weiter
	e.exec(`UPDATE tooling_items SET department_id = $2::uuid, storage_node_id = NULL WHERE id = $1::uuid`, set, v.otherDept)
	captureText(t, "Kopf mit fremdem Satz", get("?stelle="+second).Body.String(), []string{`name="messer_einsatz" value="` + ku + `"`, "Du darfst die Messer im Kopf nicht ändern."}, nil)
	w = post(append(off, "once", newBookOnce(), "messer_einsatz", ku, "messer_stand", ks)...)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Kopf ausbauen: %d %s", w.Code, w.Body)
	}
	captureText(t, "Ergebnis mit Messern", v.do("GET", w.Header().Get("Location"), nil, v.devCookie).Body.String(), []string{"Messer im ausgebauten Kopf", toolingForeignItem}, nil)
	captureText(t, "ausgebaut, nicht gesperrt", get("?stelle="+second).Body.String(), []string{`value="` + head + `"`}, []string{"data-tl-blocked"})
	e.exec(`UPDATE tooling_items SET knives_open = true WHERE id = $1::uuid`, head)
	captureText(t, "nicht gemeldet", get("?stelle="+second).Body.String(), []string{"data-tl-blocked", "nicht als scharf gemeldet, bitte am PC melden"}, nil)
	if w := post("person", card, "stelle", second, "rein", head, "once", newBookOnce()); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("gesperrten Kopf einbauen: %d", w.Code)
	}
	e.exec(`DELETE FROM tooling_events WHERE item_id = ANY($1::uuid[])`, []string{head, set})
	e.exec(`DELETE FROM tooling_uses WHERE item_id = $1::uuid`, set)
	e.exec(`DELETE FROM tooling_uses WHERE item_id = $1::uuid`, head)
	e.exec(`DELETE FROM tooling_items WHERE id = $1::uuid`, set)
	e.exec(`DELETE FROM tooling_items WHERE id = $1::uuid`, head)

	// Die Anlage wird während der Buchung aus dem Terminal gehängt: unter der Sperre zählt der neue Baum
	t1 := &tlEnv{srEnv: &srEnv{stockEnv: &stockEnv{atEnv: e}}}
	three := tool("Band drei ", v.dept, "")
	for what, hold := range map[string][2]string{
		"Anlage umgehängt":       {`UPDATE infrastructure SET parent_id = '` + v.foreign + `' WHERE id = '` + v.sub + `'`, `UPDATE infrastructure SET parent_id = '` + v.plant + `' WHERE id = '` + v.sub + `'`},
		"Terminal andere Anlage": {`UPDATE users SET terminal_infrastructure_id = '` + v.foreign + `' WHERE id = '` + v.term + `'`, `UPDATE users SET terminal_infrastructure_id = '` + v.plant + `' WHERE id = '` + v.term + `'`},
	} {
		var w *httptest.ResponseRecorder
		t1.whileHeld(func() {
			w = post("person", card, "stelle", second, "rein", three, "once", newBookOnce())
		}, hold[0])
		if w.Code != http.StatusForbidden || uses(second) != "0" || !strings.Contains(w.Body.String(), "gehört nicht zu diesem Terminal") {
			t.Errorf("%s: %d, %s Einsätze", what, w.Code, uses(second))
		}
		e.exec(hold[1])
	}
	if w := post("person", card, "stelle", second, "rein", three, "once", newBookOnce()); w.Code != http.StatusSeeOther {
		t.Errorf("Unteranlage: %d", w.Code)
	}
}

func TestToolingScan(t *testing.T) {
	e := newTLEnv(t)
	s := e.place(e.site("TL-A", e.dA), "Band ")
	in, stock, twinA, twinB, foreign := e.tool("Ein ", e.dA, ""), e.tool("Lager ", e.dA, ""), e.tool("Zwilling a ", e.dA, ""), e.tool("Zwilling b ", e.dA, ""), e.tool("Fremd ", e.dB, "")
	num := func(id string) string { return e.str(`SELECT number FROM tooling_items WHERE id = $1::uuid`, id) }
	grav := "77" + e.sfx
	e.exec(`UPDATE tooling_items SET engraved_no = $2 WHERE id = $1::uuid`, stock, grav)
	e.exec(`UPDATE tooling_items SET engraved_no = $2, status = 'retired' WHERE id = $1::uuid`, twinA, grav) // ausgemustert: zählt nicht mit
	e.exec(`UPDATE tooling_items SET engraved_no = $2 WHERE id = $1::uuid`, foreign, "88"+e.sfx)
	uid := e.newFrameUser("tlscan", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "infrastructure.view@"+e.dA)
	none := e.newFrameUser("tlscannone", "infrastructure.view@"+e.dA)
	wantCode(t, "Einbau", e.change(uid, s, "", in, "s1"+e.sfx, nil), 303)

	scan := func(uid, code string) string {
		w := httptest.NewRecorder()
		e.h.ScanWeb(w, e.req("GET", "/scan?code="+url.QueryEscape(code), uid, nil))
		return w.Header().Get("Location")
	}
	for _, c := range []struct{ what, uid, code, want string }{
		{"QR", uid, "https://pdh.example/werkzeuge/" + stock, "/werkzeuge/" + stock},
		{"Nummer", uid, strings.ToLower(num(stock)), "/werkzeuge/" + stock},
		{"Gravur", uid, " " + grav + " ", "/werkzeuge/" + stock},
	} {
		if got := scan(c.uid, c.code); got != c.want {
			t.Errorf("%s: %q statt %q", c.what, got, c.want)
		}
	}
	for what, got := range map[string]string{"fremde Abteilung": scan(uid, "88"+e.sfx), "ohne Recht": scan(none, num(stock)), "unbekannt": scan(uid, "gibtesnicht"+e.sfx)} {
		if strings.Contains(got, "/werkzeuge") {
			t.Errorf("%s führt zu %q", what, got)
		}
	}
	wantBody(t, "eingebaut", e.get(uid, "/werkzeuge/wechsel?code="+num(in)), []string{`name="stelle" value="` + s + `"`}, nil)
	wantBody(t, "im Lager", e.get(uid, "/werkzeuge/wechsel?code="+num(stock)), []string{"rein=" + stock}, nil)
	wantBody(t, "ausgemustert", e.get(uid, "/werkzeuge/wechsel?code="+num(twinA)), []string{"liegt nicht scharf im Lager"}, nil)
	wantBody(t, "unbekannt", e.get(uid, "/werkzeuge/wechsel?code="+num(foreign)), []string{"Zu diesem Code gibt es kein Werkzeug"}, []string{"Fremd " + e.sfx})
	_ = twinB
}
