//go:build integration

// Messstellen und Schnellübersicht im neuen Rahmen (0.82.177): Anlagenbaum ohne Namen fremder
// Abteilungen, Filter ?meter= und ?anlage=, klassischer Rahmen unverändert.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PlantTree ./internal/web/
package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// plantTreeOf: nur der Anlagenbaum links (die Assistenten liefern den ganzen Baum).
func plantTreeOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `class="wt-tree"`)
	if i < 0 {
		t.Fatal("kein Baum")
	}
	body = body[i:]
	j := strings.Index(body, "</aside>")
	if j < 0 {
		t.Fatal("Baum ohne Ende")
	}
	return body[:j]
}

func TestPlantTreeMetersAndWatch(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	node := func(name, dept, parent string) string {
		return e.id(`INSERT INTO infrastructure (name, type, department_id, parent_id) VALUES ($1 || $2::text, 'plant', $3::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
			name, e.sfx, dept, parent)
	}
	top := node("Geheim", e.dB, "")
	sub := node("Unten", e.dA, top)
	own := node("Eigen", e.dA, "")
	meter := func(key, infra string) string {
		id := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id) VALUES ($1 || $2::text, $1 || ' Zähler' || $2::text, $3::uuid) RETURNING id::text`,
			key, e.sfx, infra)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM energy_meters WHERE id = $1::uuid`, id) })
		return id
	}
	m1 := meter("PT1", own)
	meter("PT2", sub)
	meter("PT3", top)
	board := e.id(`INSERT INTO plant_watch_boards (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "PT "+e.sfx,
		e.person("ptowner", "infrastructure.view@"+e.dA))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM plant_watch_boards WHERE id = $1::uuid`, board)
	})
	for _, id := range []string{own, sub} {
		e.exec(`INSERT INTO plant_watch_items (board_id, infrastructure_id) VALUES ($1::uuid, $2::uuid)`, board, id)
	}
	uid := e.person("ptree", permEnergyView+"@"+e.dA, "infrastructure.view@"+e.dA)
	e.exec(`INSERT INTO plant_watch_access (board_id, user_id) VALUES ($1::uuid, $2::uuid)`, board, uid)

	get := func(pattern string, fn http.HandlerFunc, path, current string) string {
		r := e.req("GET", path, uid, nil)
		if current != "" {
			r.Header.Set("HX-Current-URL", "http://pdh.example"+current)
		}
		w := e.serve(pattern, fn, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	meters := func(path string) string { return get("/energy/meters", e.h.EnergyMetersPage, path, "") }
	watch := func(path string) string { return get("/plant-watch", e.h.PlantWatchWeb, path, "") }
	cards := func(current string) string {
		return get("/plant-watch/{id}/cards", e.h.PlantWatchCardsWeb, "/plant-watch/"+board+"/cards", current)
	}
	filtered := "/plant-watch?b=" + board + "&anlage=" + own

	// Spalte „Anlage“ der Liste (samt Vorbelegung des Bearbeitens): wie der Baum, in beiden Rahmen
	tableOf := func(body string) string {
		t.Helper()
		body = body[strings.Index(body, `<tbody id="em-body">`):]
		return body[:strings.Index(body, "</tbody>")]
	}
	column := func(frame string) {
		t.Helper()
		rows := tableOf(meters("/energy/meters"))
		if strings.Contains(rows, "Geheim"+e.sfx) {
			t.Errorf("%s: Spalte Anlage nennt eine fremde Abteilung", frame)
		}
		for _, want := range []string{"Anlage ohne Zugang", `data-label="Anlage">Unten` + e.sfx + "<", `data-label="Anlage">Eigen` + e.sfx + "<", "PT3" + e.sfx} {
			if !strings.Contains(rows, want) {
				t.Errorf("%s: Spalte Anlage, fehlt: %s", frame, want)
			}
		}
		// die Suche nach dem fremden Namen verrät die Zuordnung nicht
		if body := meters("/energy/meters?q=Geheim" + e.sfx); strings.Contains(body, "PT2"+e.sfx) || strings.Contains(body, "PT3"+e.sfx) {
			t.Errorf("%s: Suche trifft über den verborgenen Pfad", frame)
		}
		// der Anlagenfilter nennt die fremde Anlage nicht beim Namen
		if body := meters("/energy/meters?infra=" + top); strings.Contains(body, "<b>Geheim"+e.sfx) {
			t.Errorf("%s: Filter nennt die fremde Anlage", frame)
		}
	}
	column("klassisch")

	// klassisch: kein Baum, ?anlage= ohne Wirkung
	for _, body := range []string{meters("/energy/meters"), watch("/plant-watch?b=" + board)} {
		if strings.Contains(body, "wt-tree") {
			t.Fatal("klassischer Rahmen mit Baum")
		}
	}
	if body := cards(filtered); !strings.Contains(body, "Unten"+e.sfx) {
		t.Error("klassischer Rahmen: Karten gefiltert")
	}

	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)

	column("neu")

	body := meters("/energy/meters")
	tree := plantTreeOf(t, body)
	for _, want := range []string{"Eigen" + e.sfx, "Anlage ohne Zugang"} {
		if !strings.Contains(tree, want) {
			t.Errorf("Messstellen-Baum, fehlt: %s", want)
		}
	}
	if !strings.Contains(tree, "Unten"+e.sfx) || strings.Contains(tree, "Geheim"+e.sfx) {
		t.Error("Messstellen-Baum: eigene Unteranlage fehlt oder fremde Abteilung genannt")
	}
	if strings.Contains(body, "<h1>Messstellen</h1>") {
		t.Error("doppelte Überschrift")
	}
	one := meters("/energy/meters?meter=" + m1)
	rows := one[strings.Index(one, `<tbody id="em-body">`):]
	rows = rows[:strings.Index(rows, "</tbody>")]
	if !strings.Contains(rows, "PT1"+e.sfx) || strings.Contains(rows, "PT2"+e.sfx) {
		t.Error("?meter= zeigt nicht genau die gewählte Messstelle")
	}

	body = watch("/plant-watch?b=" + board)
	tree = plantTreeOf(t, body)
	for _, want := range []string{"Eigen" + e.sfx, "Unten" + e.sfx} {
		if !strings.Contains(tree, want) {
			t.Errorf("Übersichts-Baum, fehlt: %s", want)
		}
	}
	if strings.Contains(tree, "Geheim"+e.sfx) {
		t.Error("Übersichts-Baum nennt eine fremde Abteilung")
	}
	if strings.Contains(body, `class="pw-head"`) || strings.Contains(body, `class="pw-tabs"`) {
		t.Error("Kopf oder Reiter der klassischen Seite im neuen Rahmen")
	}
	if body := watch(filtered); !strings.Contains(body, "Alle Anlagen der Übersicht anzeigen") {
		t.Error("Hinweis zum Filter fehlt")
	}
	only := cards(filtered)
	if !strings.Contains(only, "Eigen"+e.sfx) || strings.Contains(only, "Unten"+e.sfx) {
		t.Error("Nachladen zeigt nicht nur die Karten der gewählten Anlage")
	}
	hs := get("/plant-watch/{id}/handshakes", e.h.PlantWatchHandshakesWeb, "/plant-watch/"+board+"/handshakes", filtered)
	if strings.Contains(hs, "pw-hs-"+sub) || !strings.Contains(hs, "pw-hs-"+own) {
		t.Error("Handshake-Zeilen passen nicht zum Filter")
	}
}
