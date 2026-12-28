package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Wege der Schnittstelle, die in einer Sprung-Sitzung die strenge Fertigmelde-Regel brauchen.
func TestScanFinishAPIRoute(t *testing.T) {
	for path, want := range map[string]string{
		"/api/v1/faults/" + ecRec + "/resolve":                  "fault",
		"/api/v1/tickets/" + ecRec + "/resolve":                 "ticket",
		"/api/v1/tickets/" + ecRec + "/status":                  "ticket",
		"/api/v1/tickets/" + ecRec + "/status/":                 "ticket",
		"/api/v1/FAULTS/" + strings.ToUpper(ecRec) + "/resolve": "fault",
	} {
		kind, id, ok := scanFinishAPIRoute(path)
		if !ok || kind != want || id != ecRec {
			t.Errorf("%s: %q %q %v", path, kind, id, ok)
		}
	}
	for _, path := range []string{
		"/api/v1/tasks/" + ecRec + "/resolve", "/api/v1/tickets/" + ecRec + "/comments", "/api/v1/tickets/" + ecRec + "/due-date",
		"/faults/" + ecRec + "/resolve", "/api/v1/faults/x/resolve", "/api/v1/tickets/" + ecRec + "/status/x", "/x/api/v1/tickets/" + ecRec + "/status",
	} {
		if _, _, ok := scanFinishAPIRoute(path); ok {
			t.Errorf("%s darf nicht gelten", path)
		}
	}
}

// Widget „Scannen“: Anlagen-Codes führen mit ?scan=1 auf die Infoseite, alles andere bleibt wie es war.
func TestScanWebAddsScanFlag(t *testing.T) {
	h := &Handler{}
	for code, want := range map[string]string{
		"https://pdh.example/a/" + ecAsset: "/a/" + ecAsset + "?scan=1",
		"https://pdh.example/e/" + ecAsset: "/a/" + ecAsset + "?scan=1",
		"4006381333931":                    "/inventory/lookup?code=4006381333931",
	} {
		rec := httptest.NewRecorder()
		h.ScanWeb(rec, httptest.NewRequest("GET", "/scan?code="+code, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, erwartet %q", code, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}

// Automatische Abmeldung der Sprung-Sitzung: ein gemerktes Gerät bleibt gemerkt (Cookie bleibt), „Abmelden“ vergisst es.
func TestLogoutAutoKeepsRememberedDevice(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	const uid = "33333333-3333-4333-8333-333333333333"
	run := func(url string, jump bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", url, nil)
		for _, c := range scanTestReq(t, h, "GET", uid).Cookies() {
			r.AddCookie(c)
		}
		r.AddCookie(&http.Cookie{Name: rememberCookie, Value: uid + ".abc"})
		if jump {
			rec := httptest.NewRecorder()
			h.scanJumpMark(rec, httptest.NewRequest("POST", "/login", nil), uid, "/a/"+ecAsset+"?fertig=ticket:"+ecRec)
			r.AddCookie(scanJumpCookieOf(rec))
		}
		rec := httptest.NewRecorder()
		h.Logout(rec, r)
		return rec
	}
	cleared := func(rec *httptest.ResponseRecorder, name string) bool {
		for _, c := range rec.Result().Cookies() {
			if c.Name == name && c.MaxAge < 0 {
				return true
			}
		}
		return false
	}
	// Zeitgeber der Sprung-Sitzung: Sitzung weg, gemerktes Gerät bleibt
	rec := run("/logout?auto=1", true)
	if !cleared(rec, sessionCookieName) {
		t.Error("Sitzung nicht beendet")
	}
	if cleared(rec, rememberCookie) {
		t.Error("automatische Abmeldung vergisst das gemerkte Gerät")
	}
	// Knopf „Abmelden“ und jeder andere Aufruf: wie bisher, das Gerät wird vergessen
	if rec := run("/logout", true); !cleared(rec, rememberCookie) {
		t.Error("Abmelden vergisst das Gerät nicht mehr")
	}
	// ?auto=1 ohne Sprung-Sitzung ist keine automatische Abmeldung
	if rec := run("/logout?auto=1", false); !cleared(rec, rememberCookie) {
		t.Error("auto=1 ohne Sprung-Merker schont das Gerät")
	}
}

// Die Infoseite zeigt die Auswahl nur nach ?scan=1 und bietet nur an, was die Person darf.
func TestScanWidgetPageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := AssetInfoData{
		Asset: assetInfoView{Kind: "infra", ID: ecAsset, Name: "Presse 3", TypeLabel: "Anlage", TypeIcon: "ti-settings", DetailURL: "/infrastructure/" + ecAsset},
		URL:   "https://pdh/a/" + ecAsset,
	}
	if out := renderPage(t, tmpl, "asset_info", base); strings.Contains(out, `id="scan-pick"`) || strings.Contains(out, "pdh-scan.js") {
		t.Error("Auswahl ohne ?scan=1")
	}
	d := base
	d.Scan = scanView{On: true, AssetID: ecAsset, NewFaultURL: "/assignments/new?type=fault&infra=" + ecAsset, ReportFault: true, ReportTicket: true,
		Items: []scanOpenItem{
			{Kind: "ticket", ID: ecRec, Title: "Band läuft schief", TypeLabel: "Ticket", StatusLabel: "Offen", StatusClass: "b-blue", CanComment: true, CanFinish: true},
			{Kind: "fault", ID: "33333333-3333-4333-8333-333333333333", Title: "Sicherung raus", TypeLabel: "Störung melden", StatusLabel: "Offen", CanComment: true},
		}}
	out := renderPage(t, tmpl, "asset_info", d)
	for _, want := range []string{`id="scan-pick"`, `data-scan-mode="comment"`, `data-scan-mode="new"`, `data-scan-item="ticket:` + ecRec + `"`,
		`data-finish="1"`, `data-finish=""`, `data-scan-add`, `data-scan-finish`, `data-scan-short`, "Band läuft schief", "Sicherung raus", "pdh-scan.js",
		`href="/assignments/new?type=fault`} {
		if !strings.Contains(out, want) {
			t.Errorf("Auswahl enthält %q nicht", want)
		}
	}
	// ohne offene Meldungen: nur „Neue Meldung“
	e := d
	e.Scan.Items = nil
	out = renderPage(t, tmpl, "asset_info", e)
	if strings.Contains(out, `data-scan-mode="comment"`) || !strings.Contains(out, `data-scan-mode="new"`) {
		t.Error("ohne offene Meldungen darf es keinen Kommentar geben")
	}
	checkScripts(t, "asset-info-scan", out)
}

// Quelltextwächter: die Sperren und die Seite hängen zusammen.
func TestScanWidgetWiring(t *testing.T) {
	read := func(rel string) string {
		b, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for file, wants := range map[string][]string{
		"work_move.go":                          {"h.scanStrict(r) && !h.scanMayFinish(r, completionKinds[k.Key], id)"},
		"perm_gate.go":                          {"scanFinishAPIRoute(r.URL.Path)"},
		"handler.go":                            {"h.logoutSession(w, r, true)", `r.Post("/a/{id}/report", h.AssetReportWeb)`},
		"asset_info.go":                         {"h.scanViewFor(r, id, d.Groups)"},
		"scan.go":                               {`target += "?scan=1"`},
		"../../web/templates/asset_info.gohtml": {`{{uiURL "pdh-scan.js"}}`, "/logout?auto=1", "data-scan-mode"},
		"../../web/templates/help.gohtml":       {`id="hb-scan-login"`},
	} {
		src := read(file)
		for _, w := range wants {
			if !strings.Contains(src, w) {
				t.Errorf("%s: %q fehlt", file, w)
			}
		}
	}
	if js := read("../../web/static/ui/pdh-scan.js"); strings.Contains(js, "{{") || !strings.Contains(js, "/work/' + kind + '/' + id + '/feed") {
		t.Error("pdh-scan.js: Vorlagen-Syntax oder Kommentar-Route")
	}
}

// „Scannen“ im Menüband: für angemeldete Personen, nicht am Terminal; ohne BarcodeDetector (iPhone, iPad) liest jsQR.
func TestRibbonScan(t *testing.T) {
	d := frameData(t, nil)
	if !hasAction(group(tab(d.Ribbon, "start"), "Scannen"), "scan") {
		t.Error("Scannen fehlt im Band Start")
	}
	d = frameData(t, func(b *BaseData) { b.IsSystemUser = true })
	if hasAction(group(tab(d.Ribbon, "start"), "Scannen"), "scan") {
		t.Error("Scannen steht am Terminal")
	}
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "'scan': function") {
		t.Error("Aktion „scan“ fehlt in pdh-frame.js")
	}
	if !strings.Contains(uiFile(t, "pdh-viewer.js"), "PDH_BOOT.jsqrURL") {
		t.Error("jsQR wird nicht geladen")
	}
	if out := renderFrameForTest(t, "server_config", frameData(t, nil)); !strings.Contains(strings.ReplaceAll(out, `\/`, "/"), vendorURL("jsqr/jsQR.js")) {
		t.Error("Adresse von jsQR fehlt im Datenblock")
	}
}
