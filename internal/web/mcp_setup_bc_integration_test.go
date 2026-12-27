//go:build integration

package web

// KI-Zugang „Einrichten“, Teil b und c, gegen die echte Datenbank: jeder Bereich liest, ändert
// bzw. schlägt vor, nimmt zurück bzw. wird übernommen – ohne Kennwörter und ohne Wirkung nach außen.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/scheduler"
)

func TestMCPSetupTeilBCIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.exportCron = scheduler.NewCronManager()
	admin := e.user("mcp-bc", "admin", false)
	nobody := e.user("mcp-bcn", "viewer", false)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted)
		SELECT $1::uuid, id, true FROM permissions WHERE key IN ('mcp.use', 'mcp.setup', 'categories.manage')`, nobody)
	e.warm()
	t.Chdir("../..")
	infra := e.infra("Einrichtpresse ", "", "")
	sfx := infra[len(infra)-6:]

	key := func(uid string) string {
		k := e.mcpTestKey(uid)
		e.exec(`UPDATE mcp_tokens SET setup = true WHERE token_hash = $1`, mcpHash(k))
		return k
	}
	ak, nk := key(admin), key(nobody)
	call := func(k, tool string, args map[string]any) (string, bool) { return mcpToolCall(t, h, k, tool, args) }

	type res struct {
		ID, Stand, URL string
		Values         map[string]any
	}
	ok := func(tool, area string, args map[string]any) res {
		t.Helper()
		if args == nil {
			args = map[string]any{}
		}
		args["area"] = area
		out, isErr := call(ak, tool, args)
		var r res
		if isErr || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("%s %s: %s", tool, area, out)
		}
		return r
	}
	refused := func(k, tool string, args map[string]any, want string) {
		t.Helper()
		if out, isErr := call(k, tool, args); !isErr || !strings.Contains(out, want) {
			t.Errorf("%s %v: erwartet Ablehnung mit %q, war %s", tool, args, want, out)
		}
	}
	web := func(handler func(http.ResponseWriter, *http.Request), id string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		u, err := h.userByID(e.ctx, admin)
		e.must(err)
		req := httptest.NewRequest("POST", "/x", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}
	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&s))
		return s
	}
	undo := func(area, record string) {
		t.Helper()
		id := str(`SELECT id::text FROM mcp_setup_changes WHERE area = $1 AND record_id = $2 AND undone_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, area, record)
		if rec := web(h.MCPSetupUndoWeb, id, nil); rec.Code != http.StatusSeeOther {
			t.Errorf("%s zurücknehmen: %d %s", area, rec.Code, rec.Body.String())
		}
	}
	// apply übernimmt einen Vorschlag mit allen genannten Feldern.
	apply := func(r res, fields ...string) {
		t.Helper()
		pid := strings.TrimPrefix(r.URL, "/ki-vorschlag/")
		if i := strings.LastIndex(pid, "/"); i >= 0 {
			pid = pid[i+1:]
		}
		page := httptest.NewRecorder()
		u, err := h.userByID(e.ctx, admin)
		e.must(err)
		req := httptest.NewRequest("GET", "/x", nil)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", pid)
		req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
		p, found := h.mcpProposalFromRequest(page, req)
		if !found {
			t.Fatalf("Vorschlag %s fehlt", pid)
		}
		h.renderSetupProposal(page, req, p, http.StatusOK, "")
		if !strings.Contains(page.Body.String(), "/ki-vorschlag/"+pid+"/einrichten") {
			t.Errorf("Vorschlagsseite ohne Übernehmen: %d", page.Code)
		}
		if rec := web(h.MCPSetupApplyWeb, pid, url.Values{"field": fields}); rec.Code != http.StatusSeeOther {
			t.Fatalf("übernehmen %v: %d %s", fields, rec.Code, rec.Body.String())
		}
	}

	settings := []string{keyDefaultWidgets, keyDefaultQuickstart, keyNavAssignment, keyPurchaseDefaultBuyer, keyBrandName, keyBrandTheme,
		keyBrandThemeColor, keyPushEnabled, keyPushEnabledAt, keyPushGroupsFault, keyPushGroupsTick, keyPushRepeat, keyPushMaxMinutes,
		defaultsInfoKey("dashboard")}
	saved := map[string]string{}
	for _, k := range settings {
		var v string
		if e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, k).Scan(&v) == nil {
			saved[k] = v
		}
	}
	company := str(`SELECT name FROM company_profile WHERE id`)
	t.Cleanup(func() {
		bg := context.Background()
		x := func(q string, args ...any) { _, _ = e.pool.Exec(bg, q, args...) }
		for _, k := range settings {
			if v, had := saved[k]; had {
				x(`UPDATE app_settings SET value = $2 WHERE key = $1`, k, v)
			} else {
				x(`DELETE FROM app_settings WHERE key = $1`, k)
			}
		}
		x(`UPDATE company_profile SET name = $1 WHERE id`, company)
		for _, q := range []string{`DELETE FROM mcp_setup_changes WHERE user_id = ANY($1::uuid[])`, `DELETE FROM mcp_proposals WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM mcp_calls WHERE user_id = ANY($1::uuid[])`, `DELETE FROM mcp_tokens WHERE user_id = ANY($1::uuid[])`} {
			x(q, []string{admin, nobody})
		}
		x(`DELETE FROM import_export_connections WHERE name LIKE '%' || $1`, sfx)
		x(`DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid`, infra)
		x(`DELETE FROM export_templates WHERE name LIKE '%' || $1`, sfx)
		x(`DELETE FROM terminal_slides WHERE title LIKE '%' || $1`, sfx)
		x(`DELETE FROM leitstaende WHERE slug LIKE '%' || $1`, sfx)
		x(`DELETE FROM mail_signatures WHERE name LIKE '%' || $1`, sfx)
		resetDefaultsCache()
		resetBrandingCache()
	})

	// Ohne Recht der Seite gibt es keinen Bereich.
	for _, a := range setupAreas()[9:] {
		refused(nk, "setup_get", map[string]any{"area": a.Key}, "Bereich")
	}
	// Jeder Bereich liefert seine Liste bzw. seinen Stand.
	for _, a := range setupAreas()[9:] {
		if out, isErr := call(ak, "setup_get", map[string]any{"area": a.Key}); isErr {
			t.Errorf("setup_get %s: %s", a.Key, out)
		}
	}

	// Etiketten.
	l := ok("setup_change", "etiketten", map[string]any{"values": map[string]any{"kind": "part", "name": "KI Etikett " + sfx}})
	l2 := ok("setup_change", "etiketten", map[string]any{"id": l.ID, "stand": l.Stand, "values": map[string]any{"size": "62x50"}})
	if l2.Values["size"] != "62x50" {
		t.Errorf("Etikett: %v", l2.Values["size"])
	}
	undo("etiketten", l.ID)
	if back := ok("setup_get", "etiketten", map[string]any{"id": l.ID}); back.Values["size"] != l.Values["size"] {
		t.Errorf("Etikett zurückgenommen: %v statt %v", back.Values["size"], l.Values["size"])
	}
	undo("etiketten", l.ID) // das Anlegen
	if n := str(`SELECT count(*)::text FROM documents WHERE id = $1::uuid AND archived_at IS NULL`, l.ID); n != "0" {
		t.Error("Etikettenvorlage nicht entfernt")
	}

	// Export-Vorlage.
	v := ok("setup_change", "exportvorlagen", map[string]any{"values": map[string]any{"kind": "excel", "name": "KI Vorlage " + sfx}})
	ok("setup_change", "exportvorlagen", map[string]any{"id": v.ID, "stand": v.Stand, "values": map[string]any{"title": "Bericht"}})
	undo("exportvorlagen", v.ID)
	undo("exportvorlagen", v.ID)
	if n := str(`SELECT count(*)::text FROM export_templates WHERE id = $1::uuid`, v.ID); n != "0" {
		t.Error("Export-Vorlage nicht entfernt")
	}

	// Neue Export-Verbindung: nur Vorschlag, ohne Kennwort, ausgeschaltet.
	conn := map[string]any{"name": "KI Export " + sfx, "kind": "csv", "settings": map[string]any{"delimiter": ";", "destination_path": "exports/ki.csv"}, "schedule_cron": "0 6 * * *"}
	refused(ak, "setup_change", map[string]any{"area": "exportverbindungen", "values": conn}, "Vorschlag")
	refused(ak, "setup_propose", map[string]any{"area": "exportverbindungen",
		"values": map[string]any{"name": "KI Pw " + sfx, "kind": "mysql", "settings": map[string]any{"password": "x"}}}, "Kennwort")
	pc := ok("setup_propose", "exportverbindungen", map[string]any{"values": conn})
	if n := str(`SELECT count(*)::text FROM import_export_connections WHERE name = $1`, "KI Export "+sfx); n != "0" {
		t.Fatal("Vorschlag hat angelegt")
	}
	apply(pc)
	cid := str(`SELECT id::text FROM import_export_connections WHERE name = $1 AND NOT enabled AND direction = 'export'`, "KI Export "+sfx)

	// Während die Vorlage geschrieben wird, kommt auch keine neue Verbindung dazu.
	lv := ok("setup_change", "exportvorlagen", map[string]any{"values": map[string]any{"kind": "excel", "name": "KI Sperre " + sfx}})
	area, _ := setupAreaByKey("exportvorlagen")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background()) //nolint:errcheck
	e.must(area.Lock(h, e.ctx, tx, lv.ID))
	other, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer other.Rollback(context.Background()) //nolint:errcheck
	_, err = other.Exec(e.ctx, `SET LOCAL lock_timeout = '300ms'`)
	e.must(err)
	if _, err := other.Exec(e.ctx, `INSERT INTO import_export_connections (direction, kind, name, config, enabled)
		VALUES ('export', 'excel', $1, jsonb_build_object('template_id', $2::text), true)`, "KI Parallel "+sfx, lv.ID); err == nil {
		t.Error("parallel neue Verbindung trotz Sperre angelegt")
	}
	e.must(other.Rollback(e.ctx))
	e.must(tx.Rollback(e.ctx))

	// Vorlage eines eingeschalteten Exports: nur Vorschlag, auch kein Zurücknehmen daran vorbei.
	tv := ok("setup_change", "exportvorlagen", map[string]any{"values": map[string]any{"kind": "excel", "name": "KI Aktiv " + sfx}})
	tv = ok("setup_change", "exportvorlagen", map[string]any{"id": tv.ID, "stand": tv.Stand, "values": map[string]any{"title": "Alt"}})
	e.exec(`UPDATE import_export_connections SET enabled = true, config = config || jsonb_build_object('template_id', $2::text) WHERE id = $1::uuid`, cid, tv.ID)
	entry := str(`SELECT id::text FROM mcp_setup_changes WHERE area = 'exportvorlagen' AND record_id = $1 AND NOT created AND undone_at IS NULL`, tv.ID)
	if rec := web(h.MCPSetupUndoWeb, entry, nil); rec.Code == http.StatusSeeOther {
		t.Error("Vorlage eines eingeschalteten Exports zurückgenommen")
	}
	tv = ok("setup_get", "exportvorlagen", map[string]any{"id": tv.ID})
	refused(ak, "setup_change", map[string]any{"area": "exportvorlagen", "id": tv.ID, "stand": tv.Stand, "values": map[string]any{"title": "Neu"}}, "vorschlagen")
	if got := str(`SELECT title FROM export_templates WHERE id = $1::uuid`, tv.ID); got != "Alt" {
		t.Errorf("Vorlage direkt geändert: %s", got)
	}
	apply(ok("setup_propose", "exportvorlagen", map[string]any{"id": tv.ID, "stand": tv.Stand, "values": map[string]any{"title": "Neu"}}), "title")
	if got := str(`SELECT title FROM export_templates WHERE id = $1::uuid`, tv.ID); got != "Neu" {
		t.Errorf("Vorschlag nicht übernommen: %s", got)
	}
	e.exec(`UPDATE import_export_connections SET enabled = false, config = config - 'template_id' WHERE id = $1::uuid`, cid)

	// Zuordnungen: ausgeschaltet direkt, eingeschaltet nur Vorschlag.
	imp := str(`INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('import', 'csv', $1, '{}') RETURNING id::text`, "KI Import "+sfx)
	source := func(name string) string {
		return str(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note) VALUES ($1::uuid, $2, $3::uuid, $4, '') RETURNING id::text`,
			imp, name+sfx, infra, name)
	}
	m1, m2, m3 := source("Druck"), source("Menge"), source("Takt")
	z := ok("setup_get", "exportzuordnungen", map[string]any{"id": cid})
	z = ok("setup_change", "exportzuordnungen", map[string]any{"id": cid, "stand": z.Stand,
		"values": map[string]any{"fields": []any{map[string]any{"import_mapping_id": m1, "field_name": "druck"}}}})
	undo("exportzuordnungen", cid)
	if n := str(`SELECT count(*)::text FROM export_mappings WHERE connection_id = $1::uuid`, cid); n != "0" {
		t.Error("Zuordnung nicht zurückgenommen")
	}
	out, isErr := call(ak, "io_mappings_create", map[string]any{"connection_id": cid, "rows": []any{map[string]any{"import_mapping_id": m1, "field_name": "druck"}}})
	if isErr || !strings.Contains(out, `"angelegt": 1`) && !strings.Contains(out, `"angelegt":1`) {
		t.Errorf("io_mappings_create ausgeschaltet: %s", out)
	}
	e.exec(`UPDATE import_export_connections SET enabled = true WHERE id = $1::uuid`, cid)
	out, isErr = call(ak, "io_mappings_create", map[string]any{"connection_id": cid, "rows": []any{map[string]any{"import_mapping_id": m2, "field_name": "menge"}}})
	if isErr || !strings.Contains(out, "ki-vorschlag") {
		t.Fatalf("io_mappings_create eingeschaltet: %s", out)
	}
	if n := str(`SELECT count(*)::text FROM export_mappings WHERE connection_id = $1::uuid`, cid); n != "1" {
		t.Fatalf("an eingeschalteter Verbindung geschrieben: %s", n)
	}
	var io struct{ Vorschlag string }
	if err := json.Unmarshal([]byte(out[strings.Index(out, "{"):strings.LastIndex(out, "}")+1]), &io); err != nil {
		t.Fatalf("Ergebnis: %v %s", err, out)
	}
	apply(res{URL: io.Vorschlag}, "fields")
	if n := str(`SELECT count(*)::text FROM export_mappings WHERE connection_id = $1::uuid`, cid); n != "2" {
		t.Errorf("Vorschlag übernommen, Zuordnungen: %s", n)
	}
	z = ok("setup_get", "exportzuordnungen", map[string]any{"id": cid})
	refused(ak, "setup_change", map[string]any{"area": "exportzuordnungen", "id": cid, "stand": z.Stand,
		"values": map[string]any{"fields": []any{map[string]any{"import_mapping_id": m3, "field_name": "takt"}}}}, "vorschlagen")
	// Zeitplan einer vorhandenen Verbindung: Vorschlag, die übrige Einstellung bleibt.
	cs := ok("setup_get", "exportverbindungen", map[string]any{"id": cid})
	apply(ok("setup_propose", "exportverbindungen", map[string]any{"id": cid, "stand": cs.Stand, "values": map[string]any{"schedule_cron": "0 7 * * *"}}), "schedule_cron")
	if got := str(`SELECT config->>'schedule_cron' || '|' || (config->>'destination_path') FROM import_export_connections WHERE id = $1::uuid`, cid); got != "0 7 * * *|exports/ki.csv" {
		t.Errorf("Zeitplan: %s", got)
	}
	h.exportCron.Unschedule(cid)

	// Folien.
	s := ok("setup_change", "folien", map[string]any{"values": map[string]any{"kind": "text", "title": "KI Folie " + sfx, "body": "Hallo"}})
	refused(ak, "setup_change", map[string]any{"area": "folien", "values": map[string]any{"kind": "website", "title": "KI Web " + sfx, "url": "https://example.org"}}, "vorschlagen")
	refused(ak, "setup_change", map[string]any{"area": "folien", "values": map[string]any{"kind": "image", "title": "KI Bild " + sfx}}, "Seite")
	apply(ok("setup_propose", "folien", map[string]any{"values": map[string]any{"kind": "website", "title": "KI Web " + sfx, "url": "https://example.org"}}))
	undo("folien", s.ID)
	if got := str(`SELECT active::text FROM terminal_slides WHERE id = $1::uuid`, s.ID); got != "false" {
		t.Error("Folie nicht ausgeschaltet")
	}

	// Leitstände.
	b := ok("setup_change", "leitstaende", map[string]any{"values": map[string]any{"name": "KI Stand " + sfx, "slug": "ki-" + sfx}})
	ok("setup_change", "leitstaende", map[string]any{"id": b.ID, "stand": b.Stand, "values": map[string]any{"subtitle": "Halle 2"}})
	undo("leitstaende", b.ID)
	undo("leitstaende", b.ID)
	if got := str(`SELECT active::text || subtitle FROM leitstaende WHERE id = $1::uuid`, b.ID); got != "false" {
		t.Errorf("Leitstand: %s", got)
	}

	// Firmenvorgaben.
	for area, values := range map[string]map[string]any{
		"startseite":   {"widgets": []any{map[string]any{"id": "a", "type": "stat_faults"}}},
		"schnellstart": {"areas": []any{map[string]any{"area": "start", "items": []any{"new:ticket"}}}},
		"menue":        {"areas": []any{map[string]any{"key": "start", "label": "Anfang", "items": []any{"dashboard"}}}, "outside": []any{}},
	} {
		g := ok("setup_get", area, nil)
		n := ok("setup_change", area, map[string]any{"stand": g.Stand, "values": values})
		if n.Stand == g.Stand {
			t.Errorf("%s: nicht geändert", area)
		}
		undo(area, "")
		if back := ok("setup_get", area, nil); back.Stand != g.Stand {
			t.Errorf("%s zurückgenommen: %+v statt %+v", area, back.Values, g.Values)
		}
	}

	// Nur als Vorschlag, beim Übernehmen nur gespeichert.
	eb := ok("setup_get", "einkaufsbericht", nil)
	apply(ok("setup_propose", "einkaufsbericht", map[string]any{"stand": eb.Stand, "values": map[string]any{"default_buyer": admin}}), "default_buyer")
	sig := map[string]any{"name": "KI Signatur " + sfx, "html": "<p>{Name}</p>"}
	refused(ak, "setup_change", map[string]any{"area": "signaturen", "values": sig}, "Vorschlag")
	refused(ak, "setup_propose", map[string]any{"area": "signaturen", "values": map[string]any{"name": "x", "html": "{Unbekannt}"}}, "Platzhalter")
	apply(ok("setup_propose", "signaturen", map[string]any{"values": sig}))
	// Lange Werte: die Freigabe zeigt sie ganz (aufklappbar), samt Adressen am Ende.
	long := ok("setup_propose", "signaturen", map[string]any{"values": map[string]any{"name": "KI Lang " + sfx,
		"html": "<p>" + strings.Repeat("x", 5000) + `<a href="https://example.org/ende-der-signatur">{Name}</a></p>`}})
	lp := httptest.NewRecorder()
	lu, err := h.userByID(e.ctx, admin)
	e.must(err)
	lrc := chi.NewRouteContext()
	lrc.URLParams.Add("id", strings.TrimPrefix(long.URL, "/ki-vorschlag/"))
	lreq := httptest.NewRequest("GET", "/x", nil)
	lreq = withUser(lreq.WithContext(context.WithValue(lreq.Context(), chi.RouteCtxKey, lrc)), lu)
	prop, found := h.mcpProposalFromRequest(lp, lreq)
	if !found {
		t.Fatal("Vorschlag mit langem Wert fehlt")
	}
	h.renderSetupProposal(lp, lreq, prop, http.StatusOK, "")
	if body := lp.Body.String(); !strings.Contains(body, "example.org/ende-der-signatur") || !strings.Contains(body, "<details") {
		t.Error("Freigabeseite zeigt den langen Wert nicht ganz")
	}
	str(`SELECT id::text FROM mail_signatures WHERE name = $1`, "KI Signatur "+sfx)
	f := ok("setup_get", "firma", nil)
	refused(ak, "setup_propose", map[string]any{"area": "firma", "stand": f.Stand, "values": map[string]any{"iban": "DE00"}}, "IBAN")
	apply(ok("setup_propose", "firma", map[string]any{"stand": f.Stand, "values": map[string]any{"name": "KI Werk " + sfx}}), "name")
	if got := str(`SELECT name FROM company_profile WHERE id`); got != "KI Werk "+sfx {
		t.Errorf("Firma: %s", got)
	}
	d := ok("setup_get", "erscheinungsbild", nil)
	apply(ok("setup_propose", "erscheinungsbild", map[string]any{"stand": d.Stand, "values": map[string]any{"app_name": "KI PDH"}}), "app_name")
	if got := ok("setup_get", "erscheinungsbild", nil); got.Values["app_name"] != "KI PDH" {
		t.Errorf("Name: %v", got.Values)
	}
	push := ok("setup_get", "benachrichtigungen", nil)
	apply(ok("setup_propose", "benachrichtigungen", map[string]any{"stand": push.Stand, "values": map[string]any{"repeat_seconds": 90}}), "repeat_seconds")
	if got := ok("setup_get", "benachrichtigungen", nil); got.Values["repeat_seconds"] != 90.0 {
		t.Errorf("Regeln: %v", got.Values)
	}

	// Kein Aufruf und kein gemerkter Stand enthält ein Geheimfeld.
	if n := str(`SELECT count(*)::text FROM mcp_setup_changes WHERE user_id = $1::uuid AND (before::text || after::text) ~* '"(password|secret|token)'`, admin); n != "0" {
		t.Errorf("Geheimfeld gemerkt: %s", n)
	}
}
