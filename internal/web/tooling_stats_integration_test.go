//go:build integration

// Werkzeugauswertung: Zahlen über Seite, CSV und Druckblatt, Sicht je Abteilung, Kosten nur mit Recht, Kopf und Messer getrennt.
package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// statUse legt einen Einsatz an, der vor days Tagen endete.
func (e *tlEnv) statUse(item, place, unit, value string, days int, reason string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO tooling_uses (item_id, place_id, infrastructure_id, started_at, ended_at, unplanned, reason_id)
		SELECT $1::uuid, id, infrastructure_id, now() - make_interval(days => $3::int + 1), now() - make_interval(days => $3::int), $4::text <> '', NULLIF($4::text, '')::uuid FROM tooling_places WHERE id = $2::uuid RETURNING id::text`,
		item, place, days, reason)
	if value != "" {
		e.exec(`INSERT INTO tooling_use_values (use_id, unit_id, value, noted_at) SELECT id, $2::uuid, $3::text::numeric, ended_at FROM tooling_uses WHERE id = $1::uuid`, id, unit, value)
	}
	return id
}

func (e *tlEnv) statEvent(item, action string, days int, external bool, cost, reason string) string {
	e.t.Helper()
	return e.id(`INSERT INTO tooling_events (item_id, action, happened_at, external, cost, reason_id) VALUES ($1::uuid, $2, now() - make_interval(days => $3::int), $4, NULLIF($5::text, '')::numeric, NULLIF($6::text, '')::uuid) RETURNING id::text`,
		item, action, days, external, cost, reason)
}

// statCSV liest die CSV-Datei: „Gruppe|Ausführung|Kennzahl“ → „Wert Einheit (Anzahl/ohne Wert)“.
func (e *tlEnv) statCSV(uid, query string) map[string]string {
	e.t.Helper()
	w := e.do("GET", toolingStatsURL+"?export=csv&"+query, uid, nil)
	wantCode(e.t, "CSV", w, 200)
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\ufeff")))
	r.Comma = ';'
	rows, err := r.ReadAll()
	e.must(err)
	out := map[string]string{}
	for _, x := range rows[1:] {
		key := x[2] + "|" + x[4] + "|" + x[5]
		if out[key] != "" {
			e.t.Errorf("doppelt: %s", key)
		}
		out[key] = strings.TrimSpace(x[6]+" "+x[7]) + " (" + x[8] + "/" + x[9] + ")"
	}
	return out
}

// statOffice: der Inhalt einer Word- oder Excel-Datei als Text.
func statOffice(t *testing.T, b []byte) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(&out, r); err != nil {
			t.Fatal(err)
		}
		_ = r.Close()
	}
	return out.String()
}

func wantStats(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	bad := false
	for k, v := range want {
		if got[k] != v {
			bad = true
			t.Errorf("%s: %s = %q, erwartet %q", what, k, got[k], v)
		}
	}
	if bad {
		t.Logf("%s: %v", what, got)
	}
}

func TestToolingStatsNumbersAndSight(t *testing.T) {
	e := newTLEnv(t)
	unit := e.hours(100)
	pA, pB := e.site("TS-A", e.dA), e.site("TS-B", e.dB)
	sA, sB := e.place(pA, "Band A "), e.place(pB, "Band B ")
	maker := e.service("Hersteller TS ")
	reason := e.id(`INSERT INTO tooling_reasons (use, name) VALUES ('change', 'Bruch ' || $1) RETURNING id::text`, e.sfx)
	gone := e.retireReason()
	boss := e.srEnv.person("tsboss")
	cc := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('TS' || $1::text, 'TS', $2::uuid) RETURNING id::text`, e.sfx, boss)
	e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, '2020-01-01', 60)`, cc)
	task := e.id(`INSERT INTO tasks (title, created_by) VALUES ('Schärfen TS', $1::uuid) RETURNING id::text`, boss)
	t.Cleanup(func() {
		e.clean()
		for _, q := range []string{`DELETE FROM time_entries WHERE ref_id = $1::uuid`, `DELETE FROM tasks WHERE id = $1::uuid`} {
			_, _ = e.pool.Exec(context.Background(), q, task)
		}
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tooling_reasons WHERE id = $1::uuid`, reason)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE id = $1::uuid`, cc)
	})
	t1, t2, tB := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, ""), e.tool("Geheim ", e.dB, "")
	e.exec(`UPDATE tooling_items SET manufacturer_id = $2::uuid, model_text = 'X-200', price = 100 WHERE id = ANY($1::uuid[])`, []string{t1, tB}, maker)

	// t1: Schärfen – 100 h, 20 h – Schärfen – 60 h (ungeplant) – ausgemustert
	order := e.id(`INSERT INTO tooling_orders (task_id, sent_at, created_at) VALUES ($1::uuid, now() - interval '52 days', now() - interval '52 days') RETURNING id::text`, task)
	first := e.statEvent(t1, "sharpened", 50, false, "", "")
	e.exec(`INSERT INTO tooling_order_items (order_id, item_id, start_event_id, end_event_id, result) VALUES ($1::uuid, $2::uuid, $3::uuid, $3::uuid, 'sharpened')`, order, t1, first)
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min, cost_center_id) VALUES ($1::uuid, 'task', $2::uuid, now() - interval '51 days', now() - interval '51 days' + interval '30 minutes', 30, $3::uuid)`, boss, task, cc)
	e.statUse(t1, sA, unit, "100", 40, "")
	e.statUse(t1, sA, unit, "20", 30, "")
	e.statEvent(t1, "sharpened", 25, true, "15.50", "")
	e.statUse(t1, sA, unit, "60", 20, reason)
	e.statEvent(t1, "retire", 10, false, "", gone)
	e.statUse(t2, sA, unit, "", 15, "") // ohne Wert
	e.statUse(tB, sB, unit, "999", 15, reason)
	voided := e.statUse(t1, sA, unit, "7", 5, "")
	e.exec(`UPDATE tooling_uses SET voided_at = now() WHERE id = $1::uuid`, voided)

	full := e.newFrameUser("tsfull", "tooling.view@"+e.dA, "tooling.sharpen@"+e.dA, "tooling.cost_view@"+e.dA, "infrastructure.view@"+e.dA, "forms.print")
	view := e.newFrameUser("tsview", "tooling.view@"+e.dA, "infrastructure.view@"+e.dA)
	all := e.newFrameUser("tsall", "tooling.view", "infrastructure.view", "tooling.edit")
	none := e.newFrameUser("tsnone", "infrastructure.view@"+e.dA)
	for _, p := range []string{toolingStatsURL, toolingStatsURL + "?export=csv", toolingStatsPrintURL} {
		wantCode(t, "ohne Recht "+p, e.do("GET", p, none, nil), 403)
	}
	wantCode(t, "Druck ohne Druckrecht", e.do("GET", toolingStatsPrintURL, view, nil), 403)

	m := "Hersteller TS " + e.sfx + "||"
	q := "art=" + e.kind
	got := e.statCSV(full, q)
	wantStats(t, "volle Sicht", got, map[string]string{
		m + "Laufzeit": "180 h (3/0)", m + "Wechsel planmäßig": "2 (2/0)", m + "Wechsel außerplanmäßig": "1 (1/0)", m + "Anteil außerplanmäßig": "33,3 % (3/0)",
		m + "Standzeit je Schärfung, Durchschnitt": "120 h (1/0)", m + "Schärfungen im Haus": "1 (1/0)", m + "Schärfungen außer Haus": "1 (1/0)",
		m + "Schärfzeit": "30 min (1/0)", m + "Durchlaufzeit im Haus, Durchschnitt": "2 Tage (1/0)", m + "Schärfkosten": "45,50 € (2/0)", m + "davon Arbeitszeit im Haus": "30,00 € (0/0)",
		m + "Lebensdauer, Durchschnitt": "180 h (1/0)", m + "Kosten je Einheit": "0,8083 €/h (1/0)", m + "Ausmusterungen im Haus": "1 (1/0)",
		m + "Grund außerplanmäßig: Bruch " + e.sfx: "1 (1/0)", m + "Ausgemustert im Haus: Riss " + e.sfx: "1 (1/0)",
		"Hersteller unbekannt||Laufzeit": "h (0/1)",
	})
	wantBody(t, "Seite", e.get(full, toolingStatsURL+"?"+q), []string{"<b>180 h</b>", "33,3 %", "0,8083 €/h", "45,50 €", "wenige Daten", "1 ohne Wert", "Hersteller unbekannt", "Bruch " + e.sfx,
		toolingStatsPrintURL, "export=csv"}, []string{"Geheim", "999 h", "TS-B"})

	// Nur Ansehen: gleiche Mengen, keine Kosten
	got = e.statCSV(view, q)
	wantStats(t, "nur Ansehen", got, map[string]string{m + "Laufzeit": "180 h (3/0)", m + "Schärfungen im Haus": "1 (1/0)", m + "Schärfzeit": "30 min (1/0)"})
	for k, v := range got {
		if strings.Contains(k, "osten") && strings.ContainsAny(strings.Split(v, "(")[0], "0123456789") {
			t.Errorf("Kosten ohne Recht: %s %s", k, v)
		}
	}
	wantBody(t, "nur Ansehen", e.get(view, toolingStatsURL+"?"+q), []string{"Kosten stehen nur bei Werkzeugen"}, []string{"45,50", "0,8083", "15,50"})

	// Schärfen dürfen, aber nicht die Arbeitszeit in Euro: Minuten und eingetragene Beträge, keine Summe, keine Kosten je Einheit. Der
	// Bereichsadministrator hat das Recht nicht von selbst, und in einer anderen Abteilung zählt es hier nicht.
	for name, perms := range map[string][]string{"scharf": {"tooling.view@" + e.dA, "tooling.sharpen@" + e.dA}, "admin": {"tooling.admin"}, "andere": {"tooling.view", "tooling.edit", "tooling.cost_view@" + e.dB}} {
		uid := e.newFrameUser("tslohn"+name, append(perms, "infrastructure.view", "forms.print")...)
		own := q + "&abteilung=" + e.dA
		wantStats(t, name, e.statCSV(uid, own), map[string]string{m + "Schärfzeit": "30 min (1/0)", m + "Eingetragene Beträge": "15,50 € (1/0)", m + "Schärfkosten": "", m + "Kosten je Einheit": " (0/1)",
			m + "davon Arbeitszeit im Haus": ""})
		secret := []string{"45,50", "30,00", "0,8083", "Satz fehlt"}
		wantBody(t, name, e.get(uid, toolingStatsURL+"?"+own), []string{"15,50 €", "Arbeitszeit nicht bewertet"}, secret)
		for _, kind := range []string{"word", "excel"} {
			w := e.do("GET", toolingStatsPrintURL+"?datei="+kind+"&"+own, uid, nil)
			wantCode(t, kind+" "+name, w, 200)
			text := statOffice(t, w.Body.Bytes())
			if !strings.Contains(text, "Arbeitszeit nicht bewertet") {
				t.Errorf("%s %s: der Hinweis fehlt", kind, name)
			}
			for _, s := range secret {
				if strings.Contains(text, s) {
					t.Errorf("%s %s zeigt %q", kind, name, s)
				}
			}
		}
	}

	// alle Abteilungen; Filter und Gruppen
	wantStats(t, "alle", e.statCSV(all, q), map[string]string{m + "Laufzeit": "1179 h (4/0)"})
	wantStats(t, "Abteilung", e.statCSV(all, q+"&abteilung="+e.dB), map[string]string{m + "Laufzeit": "999 h (1/0)"})
	wantStats(t, "Anlage", e.statCSV(all, q+"&anlage="+pB), map[string]string{m + "Laufzeit": "999 h (1/0)"})
	wantStats(t, "Einsatzstelle", e.statCSV(all, q+"&anlage="+pA+"&stelle="+sA), map[string]string{m + "Laufzeit": "180 h (3/0)"})
	wantStats(t, "Typ", e.statCSV(all, q+"&gruppe=typ&typ=x-2"), map[string]string{"Hersteller TS " + e.sfx + " · X-200||Laufzeit": "1179 h (4/0)", "Hersteller unbekannt||Laufzeit": ""})
	plants := 0
	byPlant := e.statCSV(all, q+"&gruppe=anlage")
	for k := range byPlant {
		if strings.HasSuffix(k, "|Laufzeit") {
			plants++
		}
	}
	if plants != 2 {
		t.Errorf("nach Anlage: %v", byPlant)
	}
	day := func(d int) string { return time.Now().AddDate(0, 0, -d).Format("2006-01-02") }
	wantStats(t, "Zeitraum", e.statCSV(full, q+"&von="+day(35)+"&bis="+day(22)), map[string]string{m + "Laufzeit": "20 h (1/0)", m + "Schärfungen im Haus": "", m + "Schärfungen außer Haus": "1 (1/0)",
		m + "Standzeit je Schärfung, Durchschnitt": "120 h (1/0)"})
	// eine fremde Anlage in der Adresse zählt nicht als Filter und wird nicht genannt
	wantBody(t, "fremde Anlage", e.get(full, toolingStatsURL+"?"+q+"&anlage="+pB), []string{"<b>180 h</b>", "Nicht gefiltert nach Anlage"}, []string{"TS-B", "anlage=" + pB})
	for _, x := range []string{"anlage=" + pB, "abteilung=" + e.dB, "hersteller=" + pB, "anlage=" + pA + "&stelle=" + sB} { // eine Datei ohne den Filter zeigte falsche Zahlen
		wantCode(t, "CSV "+x, e.do("GET", toolingStatsURL+"?export=csv&"+x, full, nil), 400)
		wantCode(t, "Druckblatt "+x, e.do("GET", toolingStatsPrintURL+"?"+x, full, nil), 400)
	}
	// eine fremde Unteranlage: ihre Einsatzstelle steht nicht zur Wahl
	sub := e.infra("TS-Unter", e.dB, pA)
	sSub := e.place(sub, "Fremdband ")
	wantBody(t, "fremde Unteranlage", e.get(full, toolingStatsURL+"?anlage="+pA+"&stelle="+sSub), []string{"Band A ", "Nicht gefiltert nach Einsatzstelle"}, []string{"Fremdband", "TS-Unter"})
	wantBody(t, "alle Unteranlagen", e.get(all, toolingStatsURL+"?anlage="+pA), []string{"Fremdband"}, nil)
	for _, x := range []string{"typ=%00", "typ=%ff%fe", "typ=a%00b"} {
		wantCode(t, x, e.do("GET", toolingStatsURL+"?"+x, full, nil), 200)
	}

	// ein unbrauchbarer Wert in der Adresse wird genannt, nie still ersetzt; eine Datei gibt es daraus nicht
	for x, want := range map[string]string{"von=quatsch": "Ungültige Angabe in der Adresse: Von.", "bis=2026-13-40": "Ungültige Angabe in der Adresse: Bis.", "gruppe=xx&monate=99": "Ungültige Angabe in der Adresse: Monate, Gruppieren nach.",
		"typ=" + strings.Repeat("x", 201): "Ungültige Angabe in der Adresse: Typ.", "typ=%00": "Ungültige Angabe in der Adresse: Typ.", "typ=%ff%fe": "Ungültige Angabe in der Adresse: Typ.", "typ=a%00b": "Ungültige Angabe in der Adresse: Typ.", "von=" + day(5) + "&bis=" + day(30): "„Von“ lag nach „Bis“", "von=2001-01-01": "höchstens fünf Jahre"} {
		body := e.get(full, toolingStatsURL+"?"+x)
		wantBody(t, x, body, []string{want}, nil)
		wantCode(t, "CSV "+x, e.do("GET", toolingStatsURL+"?export=csv&"+x, full, nil), 400)
		wantCode(t, "Druckblatt "+x, e.do("GET", toolingStatsPrintURL+"?"+x, full, nil), 400)
		links := regexp.MustCompile(`href="(`+toolingStatsURL+`\?[^"]*export=csv[^"]*)"`).FindAllStringSubmatch(body, -1)
		for _, l := range links { // der Verweis der Seite meint die gezeigten Zahlen
			wantCode(t, "Verweis "+x, e.do("GET", html.UnescapeString(l[1]), full, nil), 200)
		}
		if len(links) == 0 {
			t.Errorf("%s: Seite ohne CSV-Verweis", x)
		}
	}
	wantBody(t, "leere Felder", e.get(full, toolingStatsURL+"?von=&bis=&gruppe=&typ="), nil, []string{"Ungültige Angabe"})

	// das eigene Werkzeug an einer fremden Anlage: zählt im Zeitraum nicht, der Hinweis sagt es, der Name steht nie da
	e.statUse(t2, sB, unit, "5", 3, "")
	wantBody(t, "fremder Einsatz", e.get(full, toolingStatsURL+"?"+q+"&gruppe=anlage"), []string{"an Anlagen, die du nicht siehst"}, []string{"TS-B"})
	// was danach mit ihm geschah, gehört zu der fremden Anlage
	e.statEvent(t2, "retire", 2, false, "", gone)
	wantStats(t, "fremde Ausmusterung", e.statCSV(full, q), map[string]string{"Hersteller unbekannt||Ausmusterungen im Haus": ""})
	wantStats(t, "mit Sicht", e.statCSV(all, q), map[string]string{"Hersteller unbekannt||Ausmusterungen im Haus": "1 (1/0)"})

	for kind, magic := range map[string]string{"": "%PDF", "&datei=word": "PK", "&datei=excel": "PK"} {
		w := e.do("GET", toolingStatsPrintURL+"?"+q+kind, full, nil)
		wantCode(t, "Druckblatt"+kind, w, 200)
		if !bytes.HasPrefix(w.Body.Bytes(), []byte(magic)) {
			t.Errorf("Druckblatt%s: %.20q", kind, w.Body.String())
		}
	}

	// Zwei kurze Buchungen: gerechnet wird genau (50 min × 58 €/h = 48,33 €), nicht je Buchung gerundet (2 × 24,17 € = 48,34 €)
	cc58 := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ('T8' || $1::text, 'TS 58', $2::uuid) RETURNING id::text`, e.sfx, boss)
	e.exec(`INSERT INTO cost_center_rates (cost_center_id, valid_from, rate) VALUES ($1::uuid, '2020-01-01', 58)`, cc58)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE id = $1::uuid`, cc58) })
	e.exec(`DELETE FROM time_entries WHERE ref_id = $1::uuid`, task)
	for _, d := range []int{50, 51} {
		e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min, cost_center_id) VALUES ($1::uuid, 'task', $2::uuid, now() - make_interval(days => $4), now() - make_interval(days => $4) + interval '25 minutes', 25, $3::uuid)`, boss, task, cc58, d)
	}
	wantStats(t, "ungerundet", e.statCSV(full, q), map[string]string{m + "davon Arbeitszeit im Haus": "48,33 € (0/0)", m + "Schärfkosten": "63,83 € (2/0)"})
	// 1 min × 60,90 €/h = 1,015 €: genau auf dem halben Cent wird aufgerundet
	e.exec(`UPDATE cost_center_rates SET rate = 60.90 WHERE cost_center_id = $1::uuid`, cc58)
	e.exec(`DELETE FROM time_entries WHERE ref_id = $1::uuid`, task)
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min, cost_center_id) VALUES ($1::uuid, 'task', $2::uuid, now() - interval '50 days', now() - interval '50 days' + interval '1 minute', 1, $3::uuid)`, boss, task, cc58)
	wantStats(t, "halber Cent", e.statCSV(full, q), map[string]string{m + "davon Arbeitszeit im Haus": "1,02 € (0/0)"})
	// Der Titel der Druckvorschau ist der Dateiname: Datum deutsch
	pw := e.do("GET", toolingStatsPrintURL+"?"+q+"&von="+day(35)+"&bis="+day(22), full, nil)
	if name := pw.Header().Get("Content-Disposition"); !strings.Contains(name, time.Now().AddDate(0, 0, -35).Format("02.01.2006")) || strings.Contains(name, day(35)) {
		t.Errorf("Dateiname: %s", name)
	}

	data, err := loadStatToolingStats(e.h, e.req("GET", "/", full, nil).Context(), full, WidgetInstance{}, nil)
	e.must(err)
	ctx, cancel := context.WithCancel(e.req("GET", "/", full, nil).Context())
	cancel()
	if p := e.h.toolingPlacesFor(e.req("GET", "/", full, nil).WithContext(ctx), stockScope{Depts: []string{e.dA}}); p.err == nil {
		t.Error("Ladefehler der Anlagen und Kleinteile bleibt still")
	}
	if s := data.(statData); !strings.HasPrefix(s.Value, "4 ") || !strings.Contains(s.Sub, "25 % außerplanmäßig") || !strings.Contains(s.Sub, "2 Schärfungen") || s.URL != toolingStatsURL {
		t.Errorf("Widget: %+v", s)
	}
}

// Kopf und Messersatz: je eine Zeile, der Satz im Kopf hat Laufzeit, aber keinen eigenen Wechsel; ein Messertausch zählt am Kopf.
func TestToolingStatsHeadAndSet(t *testing.T) {
	e := newTLHeads(t)
	unit := e.hours(100)
	e.exec(`INSERT INTO tooling_kind_units (kind_id, unit_id, main) VALUES ($1::uuid, $2::uuid, true)`, e.headKind, unit)
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.set}}), true)
	answer(t, "melden", e.report(e.full), true)
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	second := e.create("Zweitsatz ", url.Values{"build": {"set"}, "pieces": {"4"}})
	answer(t, "tauschen", e.knives(e.full, url.Values{"rein": {second}, "ziel": {"waiting"}, "warum": {"plan"}, "w_m_" + unit: {"80"}}), true)
	wantCode(t, "Ausbau", e.swap("", url.Values{"ziel": {"stock"}, "w_" + unit: {"110"}, "w_m_" + unit: {"30"}}), 303)

	head, set := "Zerspaner "+e.sfx+"|Kopf für Messer|", "Sägeband "+e.sfx+"|Messersatz|"
	wantStats(t, "Kopf", e.statCSV(e.full, "gruppe=art"), map[string]string{head + "Laufzeit": "110 h (1/0)", head + "Wechsel planmäßig": "1 (1/0)", head + "Messer getauscht": "1 (1/0)",
		set + "Laufzeit": "110 h (2/0)", set + "Wechsel planmäßig": "", set + "Messer getauscht": ""})
	wantBody(t, "Seite nach Art", e.get(e.full, toolingStatsURL+"?gruppe=art"), []string{"Kopf für Messer", "Messersatz"}, nil)
}

// Lose Messer: Was beim Messertausch am Kopf ausgemustert wird, zählt bei den Kleinteilen an der Anlage des Kopfs.
func TestToolingStatsLooseKnivesRetired(t *testing.T) {
	e := newTLHeads(t)
	answer(t, "einsetzen", e.knives(e.full, url.Values{"rein": {e.pick(e.partA, e.sharp)}, "in_qty": {"4"}}), true)
	answer(t, "melden", e.report(e.full), true)
	wantCode(t, "Einbau", e.swap(e.head, nil), 303)
	answer(t, "tauschen", e.knives(e.full, url.Values{"warum": {"ausserplan"}, "reason_id": {e.reason("change")}, "rein": {e.set}, "qty_blunt": {"2"}, "qty_back": {"1"}, "qty_gone": {"1"}, "retire_reason_id": {e.reason("retire")}}), true)
	key, head := "Sägeband "+e.sfx+"|Kleinteile|", "Zerspaner "+e.sfx+"|Kopf für Messer|"
	for _, q := range []string{"gruppe=art", "gruppe=art&anlage=" + e.infra} {
		wantStats(t, q, e.statCSV(e.full, q), map[string]string{key + "Ausmusterungen im Haus": "1 (1/0)", head + "Messer getauscht": "1 (1/0)", head + "Wechsel außerplanmäßig": ""})
	}
}

// Kleinteile zählen als Menge in einer eigenen Zeile.
// Schärfkosten heißen in Akte, Anlage und Auswertung dasselbe: Ein Betrag beim Ausmustern zählt nur als Ergebnis eines Schärfauftrags.
func TestToolingSharpCostSameEverywhere(t *testing.T) {
	e := newTLEnv(t)
	unit := e.hours(100)
	infra := e.site("SK-A", e.dA)
	place := e.place(infra, "Band SK ")
	scrap, inOrder := e.tool("Entsorgt ", e.dA, ""), e.tool("Beim Dienst ", e.dA, "")
	gone := e.retireReason()
	order := e.id(`INSERT INTO tooling_orders (external, partner_id, sent_at) VALUES (true, $1::uuid, now() - interval '9 days') RETURNING id::text`, e.service("Dienst SK "))
	for _, it := range []string{scrap, inOrder} {
		e.statUse(it, place, unit, "10", 30, "")
		e.statEvent(it, "sharpened", 20, true, "10", "")
		e.statEvent(it, "back_blunt", 15, true, "5", "")
	}
	e.statEvent(scrap, "retire", 8, true, "80", gone)
	end := e.statEvent(inOrder, "retire", 8, true, "7", gone)
	e.exec(`INSERT INTO tooling_order_items (order_id, item_id, start_event_id, end_event_id, result) VALUES ($1::uuid, $2::uuid, $3::uuid, $3::uuid, 'retired')`, order, inOrder, end)
	uid := e.newFrameUser("skvoll", "tooling.view", "tooling.sharpen", "tooling.cost_view", "infrastructure.view")

	wantBody(t, "Akte entsorgt", e.get(uid, toolingURL+"/"+scrap+"?tab=sharpen"), []string{"Kosten gesamt: <b>15,00 €</b>"}, nil)
	wantBody(t, "Akte Schärfauftrag", e.get(uid, toolingURL+"/"+inOrder+"?tab=sharpen"), []string{"Kosten gesamt: <b>22,00 €</b>"}, nil)
	got, err := e.h.toolingInfraCost(e.req("GET", "/", uid, nil), []string{infra})
	e.must(err)
	if got != "37,00" {
		t.Errorf("Anlage: %q, erwartet 37,00", got)
	}
	wantStats(t, "Auswertung", e.statCSV(uid, "gruppe=art"), map[string]string{"Sägeband " + e.sfx + "||Schärfkosten": "37,00 € (5/0)"})
}

func TestToolingStatsParts(t *testing.T) {
	e := newTLParts(t)
	unit := e.hours(100)
	wantCode(t, "Einbau", e.mount(e.full, newBookOnce(), "4"), 303)
	e.exec(`UPDATE tooling_uses SET ended_at = now() WHERE part_id = $1::uuid`, e.partA)
	e.exec(`INSERT INTO tooling_use_values (use_id, unit_id, value, noted_at) SELECT id, $2::uuid, 12.5, ended_at FROM tooling_uses WHERE part_id = $1::uuid`, e.partA, unit)
	e.exec(`INSERT INTO tooling_part_events (part_id, action, qty, cost, happened_at, before) VALUES ($1::uuid, 'sharpened', 4, 8, now(), '{"from_role":"away"}')`, e.partA)
	key := "Sägeband " + e.sfx + "|Kleinteile|"
	wantStats(t, "Kleinteile", e.statCSV(e.full, "gruppe=art"), map[string]string{key + "Laufzeit": "12,5 h (1/0)", key + "Wechsel planmäßig": "1 (1/0)", key + "Schärfungen außer Haus": "1 (1/0)", key + "Eingetragene Beträge": "8,00 € (1/0)"})
	// Abteilung: die des Lagerorts. Eine Schärfung gehört zu keiner Anlage: beim Filter danach steht ein Hinweis
	both := e.newFrameUser("ktbeide", "tooling.view", "infrastructure.view", "inventory.view")
	wantStats(t, "Abteilung A", e.statCSV(both, "gruppe=art&abteilung="+e.dA), map[string]string{key + "Laufzeit": "12,5 h (1/0)", key + "Schärfungen außer Haus": "1 (1/0)"})
	wantStats(t, "Abteilung B", e.statCSV(both, "gruppe=art&abteilung="+e.dB), map[string]string{key + "Laufzeit": "", key + "Schärfungen außer Haus": ""}) // nur Kleinteile: trotzdem wählbar
	wantBody(t, "Filter Anlage", e.get(e.full, toolingStatsURL+"?anlage="+e.infra), []string{"gehört zu keiner Anlage"}, nil)
	wantStats(t, "nach Anlage", e.statCSV(e.full, "gruppe=anlage"), map[string]string{"ohne Anlage|Kleinteile|Schärfungen außer Haus": "1 (1/0)"})
	// gesammelt geprüft wie einzeln
	for _, uid := range []string{e.full, e.noStock, e.foreignUser, both} {
		r := e.req("GET", "/", uid, nil)
		seen, err := e.h.toolingPartsSeen(r)
		e.must(err)
		costs := e.h.toolingPartCosts(r, mapKeys(seen))
		for _, id := range mapKeys(seen) {
			if want := e.h.toolingPartCan(r, permToolingSharpen, id) || e.h.toolingPartCan(r, permToolingEdit, id); costs[id] != want {
				t.Errorf("Kostensicht %s an %s: %v, einzeln %v", uid, id, costs[id], want)
			}
		}
	}
	for k := range e.statCSV(e.foreignUser, "gruppe=art") {
		if strings.HasPrefix(k, key) {
			t.Errorf("fremde Abteilung sieht %s", k)
		}
	}
	// Ein Betrag beim Ausmustern ist auch hier keine Schärfung
	e.exec(`INSERT INTO tooling_part_events (part_id, action, qty, cost, happened_at, before) VALUES ($1::uuid, 'retire', 1, 30, now(), '{"from_role":"away"}')`, e.partA)
	wantBody(t, "Kleinteil", e.get(e.full, "/werkzeuge/kleinteile/"+e.partA), []string{"Schärfkosten: <b>8,00 €</b>"}, nil)
}
