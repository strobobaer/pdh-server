package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNetworkSegmentForm(t *testing.T) {
	ok := url.Values{"name": {" Maschinen "}, "vlan": {"20"}, "subnet": {"10.10.20.7/24"}, "purpose": {"Sensoren"}}
	seg, errKey := networkSegmentForm(ok)
	if errKey != "" || seg.Name != "Maschinen" || seg.VLAN == nil || *seg.VLAN != 20 || seg.Subnet != "10.10.20.0/24" || seg.Purpose != "Sensoren" {
		t.Fatalf("gültig: %+v %q", seg, errKey)
	}
	if seg, errKey := networkSegmentForm(url.Values{"name": {"Büro"}}); errKey != "" || seg.VLAN != nil || seg.Subnet != "" || len(seg.Extra) != 0 || seg.Inside || seg.Cards {
		t.Errorf("ohne VLAN und Bereich: %+v %q", seg, errKey)
	}
	for want, f := range map[string]url.Values{
		"name":   {"name": {"x"}},
		"vlan":   {"name": {"Netz"}, "vlan": {"4095"}},
		"subnet": {"name": {"Netz"}, "subnet": {"10.10.20.0"}},
		"text":   {"name": {"Netz"}, "purpose": {strings.Repeat("a", 201)}},
	} {
		if _, got := networkSegmentForm(f); got != want {
			t.Errorf("%v: Fehler %q, erwartet %q", f, got, want)
		}
	}
	if _, got := networkSegmentForm(url.Values{"name": {"Netz"}, "vlan": {"0"}}); got != "vlan" {
		t.Errorf("VLAN 0: %q", got)
	}
}

func TestNetworkSegmentFormAuth(t *testing.T) {
	form := func(kv ...string) url.Values {
		f := url.Values{"name": {"Netz"}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	// zwei Bereiche (IPv6 und IPv4), Haken innerhalb, Doppelte und Leerzeilen fallen weg
	seg, errKey := networkSegmentForm(form("extra", "fd00:20::7/64\r\n\r\n10.10.21.0/24\n10.10.21.5/24\n", "inside", "on"))
	if errKey != "" || len(seg.Extra) != 2 || !seg.Inside || seg.Cards {
		t.Fatalf("gültig: %+v %q", seg, errKey)
	}
	if seg.Extra[0] != "fd00:20::/64" || seg.Extra[1] != "10.10.21.0/24" {
		t.Errorf("nicht normalisiert: %v", seg.Extra)
	}
	// ein Bereich, der dem Hauptbereich gleicht, zählt als Doppelter
	if seg, _ := networkSegmentForm(form("subnet", "10.10.20.0/24", "extra", "10.10.20.9/24")); len(seg.Extra) != 0 {
		t.Errorf("Hauptbereich doppelt: %v", seg.Extra)
	}
	if _, got := networkSegmentForm(form("extra", "kaputt")); got != "extra" {
		t.Errorf("unlesbar: %q", got)
	}
	if _, got := networkSegmentForm(form("extra", "::ffff:10.0.0.0/104")); got != "extra" {
		t.Errorf("IPv4 in IPv6: %q", got)
	}
	nine := strings.Repeat("10.10.21.0/24\n", 8) + "10.10.22.0/24"
	if _, got := networkSegmentForm(form("extra", nine)); got != "extra" {
		t.Errorf("9 Zeilen: %q", got)
	}
	eight := "10.10.21.0/24\n10.10.22.0/24\n10.10.23.0/24\n10.10.24.0/24\n10.10.25.0/24\n10.10.26.0/24\n10.10.27.0/24\n10.10.28.0/24"
	if _, got := networkSegmentForm(form("extra", eight)); got != "" {
		t.Errorf("8 Zeilen: %q", got)
	}
	// Haken mit unzulässigem oder fehlendem Bereich
	seg, got := networkSegmentForm(form("inside", "on", "subnet", "203.0.113.0/24"))
	if got != "auth-range" || seg.Why == "" {
		t.Errorf("öffentlicher Bereich: %q %q", got, seg.Why)
	}
	if _, got := networkSegmentForm(form("cards", "on")); got != "auth-range" {
		t.Errorf("Haken ohne Bereich: %q", got)
	}
	if _, got := networkSegmentForm(form("cards", "on", "subnet", "10.0.0.0/7")); got != "auth-range" {
		t.Errorf("zu großer Bereich: %q", got)
	}
	// ohne Haken ist ein öffentlicher Bereich ein normales Netz
	if _, got := networkSegmentForm(form("subnet", "203.0.113.0/24")); got != "" {
		t.Errorf("ohne Haken: %q", got)
	}
}

// Der Grund des Fehlers „auth-range“ kommt nur aus der festen Liste – nie aus der Adresse.
func TestNetworkErrText(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	for i, why := range authRangeWhys {
		key := "auth-range:" + strconv.Itoa(i)
		if got := networkErrText("de", key); got != why {
			t.Errorf("%s: %q", key, got)
		}
		if tr("en", why) == why {
			t.Errorf("Grund %d ohne englische Übersetzung: %q", i, why)
		}
	}
	for _, key := range []string{"auth-range:99", "auth-range:-1", "auth-range:<b>x</b>", "auth-range:", "auth-range:1x"} {
		if got := networkErrText("de", key); strings.Contains(got, "<b>") || strings.Contains(got, "x</b>") {
			t.Errorf("%s: frei gewählter Text: %q", key, got)
		}
	}
	if networkErrText("de", "auth-perm") == "" || networkErrText("de", "extra") == "" || networkErrText("de", "unbekannt") != "" {
		t.Error("feste Texte")
	}
}

// Die Seite zeigt die Haken immer; ohne Recht für die Server-Einstellungen sind sie deaktiviert, mit Grund.
func TestNetworkPageAuthRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	seg := NetSegment{ID: "s1", Name: "Büro", Subnet: "10.10.20.0/24", ExtraSubnets: []string{"fd00:20::/64"}, CountsInside: true, CardsAllowed: false}
	inputRe := func(name string) *regexp.Regexp {
		return regexp.MustCompile(`<input[^>]*name="` + name + `"[^>]*>`)
	}
	out := renderPage(t, tmpl, "network", NetworkPageData{Segments: []NetSegment{seg}})
	for _, n := range []string{"inside", "cards"} {
		tags := inputRe(n).FindAllString(out, -1)
		if len(tags) != 2 { // „Neues Netz“ und Bearbeiten
			t.Fatalf("%s: %d Kästchen", n, len(tags))
		}
		for _, tag := range tags {
			if !strings.Contains(tag, "disabled") {
				t.Errorf("%s ohne Recht nicht deaktiviert: %s", n, tag)
			}
		}
	}
	if !strings.Contains(out, "Server-Einstellungen") {
		t.Error("Grund für die Sperre fehlt")
	}
	if !strings.Contains(out, "fd00:20::/64") || !strings.Contains(out, `name="extra"`) {
		t.Error("weitere Adressbereiche fehlen")
	}
	if inputRe("inside").FindString(out) == "" || !regexp.MustCompile(`<input[^>]*name="inside"[^>]*checked`).MatchString(out) {
		t.Error("Haken „innerhalb“ nicht angehakt dargestellt")
	}
	out = renderPage(t, tmpl, "network", NetworkPageData{CanAuth: true, Segments: []NetSegment{seg}})
	for _, n := range []string{"inside", "cards"} {
		for _, tag := range inputRe(n).FindAllString(out, -1) {
			if strings.Contains(tag, "disabled") {
				t.Errorf("%s mit Recht deaktiviert: %s", n, tag)
			}
		}
	}
	if strings.Contains(out, "Server-Einstellungen bearbeiten darf, kann sie setzen") {
		t.Error("Sperrgrund trotz Recht")
	}
}

func TestNetworkGateRules(t *testing.T) {
	id := "/11111111-1111-4111-8111-111111111111"
	for path, want := range map[string]string{
		"/admin/network/segments":                  permNetwork,
		"/admin/network/segments" + id:             permNetwork,
		"/admin/network/wlans":                     permNetwork,
		"/admin/network/wlans" + id:                permNetwork,
		"/admin/network/segments" + id + "/delete": permNetworkAdmin,
		"/admin/network/wlans" + id + "/delete":    permNetworkAdmin,
		"/admin/network/suggestions/adopt":         permNetwork,
		"/admin/network/suggestions/adopt-all":     permNetwork,
		"/admin/network/suggestions/hide":          permNetwork,
		// Karte „Dieser Server“: Aktionen an der Server-Adresse nur mit system.server_config
		"/admin/network/server/fix":     "system.server_config",
		"/admin/network/server/dns":     "system.server_config",
		"/admin/network/server/confirm": "system.server_config",
		"/admin/network/auto-nets":      "system.server_config",
	} {
		if _, perm, _, _, ok := matchGate("POST", path); !ok || perm != want {
			t.Errorf("%s: Treffer %v Recht %q, erwartet %q", path, ok, perm, want)
		}
	}
	if _, _, _, _, ok := matchGate("GET", "/admin/network/server"); ok {
		t.Error("Ansehen der Karte „Dieser Server“ steht in gateRules")
	}
	if areaAdminPerm["network"] != permNetworkAdmin {
		t.Error("Bereichsadministrator für „network“ fehlt")
	}
	// ohne Recht lehnen alle Handler ab, bevor sie die Datenbank anfassen
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for name, fn := range map[string]http.HandlerFunc{"Seite": h.NetworkPage, "Netz": h.NetworkSegmentSaveWeb, "WLAN": h.NetworkWLANSaveWeb,
		"Netz löschen": h.NetworkSegmentDeleteWeb, "WLAN löschen": h.NetworkWLANDeleteWeb} {
		method := "POST"
		if name == "Seite" {
			method = "GET"
		}
		if w := itNetDo(fn, method, "/admin/network", itNetTestID, "", url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, w.Code)
		}
	}
	// Pflegen allein reicht nicht zum Löschen
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permNetwork }
	if w := itNetDo(h.NetworkWLANDeleteWeb, "POST", "/x", itNetTestID, "", url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Löschen mit system.network: %d", w.Code)
	}
}

// Ablauf mit Datenbank: anlegen, Dopplung, Kennwort verschlüsselt und nie auf der
// Seite, Bearbeiten behält das Kennwort, Löschen des Netzes lässt das WLAN stehen.
func TestNetworkFlow(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	h.jwtSecret = "t"
	h.hasPermHook = func(*http.Request, string) bool { return true }
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	segName, ssid, pw := "Testnetz "+sfx, "pdh-test-"+sfx[len(sfx)-8:], "Sehr-Geheim-"+sfx
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM net_wlans WHERE ssid = $1`, ssid)
		_, _ = pool.Exec(c, `DELETE FROM net_segments WHERE name = $1`, segName)
	})
	loc := func(fn http.HandlerFunc, id string, v url.Values) string {
		t.Helper()
		w := itNetDo(fn, "POST", "/x", id, pdhSystemUserID, v)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("Status %d: %s", w.Code, w.Body.String())
		}
		return w.Header().Get("Location")
	}
	if l := loc(h.NetworkSegmentSaveWeb, "", url.Values{"name": {segName}, "subnet": {"10.99.1.0/24"}}); !strings.Contains(l, "n=seg-new") {
		t.Fatalf("Netz anlegen: %s", l)
	}
	if l := loc(h.NetworkSegmentSaveWeb, "", url.Values{"name": {strings.ToUpper(segName)}}); !strings.Contains(l, "e=seg-dup") {
		t.Errorf("gleicher Name: %s", l)
	}
	var segID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM net_segments WHERE name = $1`, segName).Scan(&segID); err != nil {
		t.Fatal(err)
	}
	for want, v := range map[string]url.Values{
		"e=ssid":     {"ssid": {strings.Repeat("s", 33)}},
		"e=password": {"ssid": {ssid}, "password": {"kurz"}},
		"e=segment":  {"ssid": {ssid}, "segment": {itNetTestID}},
	} {
		if l := loc(h.NetworkWLANSaveWeb, "", v); !strings.Contains(l, want) {
			t.Errorf("%s erwartet: %s", want, l)
		}
	}
	if l := loc(h.NetworkWLANSaveWeb, "", url.Values{"ssid": {ssid}, "password": {pw}, "segment": {segID}, "hidden": {"on"}}); !strings.Contains(l, "n=wlan-new") {
		t.Fatalf("WLAN anlegen: %s", l)
	}
	if l := loc(h.NetworkWLANSaveWeb, "", url.Values{"ssid": {ssid}}); !strings.Contains(l, "e=wlan-dup") {
		t.Errorf("gleiches WLAN: %s", l)
	}
	var wlanID, enc string
	if err := pool.QueryRow(ctx, `SELECT id::text, password_enc FROM net_wlans WHERE ssid = $1`, ssid).Scan(&wlanID, &enc); err != nil {
		t.Fatal(err)
	}
	if enc == "" || strings.Contains(enc, pw) {
		t.Fatalf("Kennwort nicht verschlüsselt: %q", enc)
	}
	body := itNetDo(h.NetworkPage, "GET", "/admin/network", "", pdhSystemUserID, nil).Body.String()
	for _, want := range []string{segName, ssid, "10.99.1.0/24", "hinterlegt", "versteckt", `/admin/network/wlans/` + wlanID + `/delete`} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	if strings.Contains(body, pw) || strings.Contains(body, enc) {
		t.Fatal("Kennwort steht auf der Seite")
	}
	// ohne Bereichsadministrator: kein Löschknopf
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != permNetworkAdmin }
	if b := itNetDo(h.NetworkPage, "GET", "/admin/network", "", pdhSystemUserID, nil).Body.String(); strings.Contains(b, "/admin/network/wlans/"+wlanID+"/delete") || strings.Contains(b, "/admin/network/segments/"+segID+"/delete") {
		t.Error("Löschknopf ohne system.network_admin")
	}
	h.hasPermHook = func(*http.Request, string) bool { return true }
	// Bearbeiten mit leerem Kennwort behält es
	if l := loc(h.NetworkWLANSaveWeb, wlanID, url.Values{"ssid": {ssid}, "note": {"Halle 2"}, "segment": {segID}}); !strings.Contains(l, "n=wlan-saved") {
		t.Fatalf("WLAN ändern: %s", l)
	}
	if s, p, err := h.networkWLANSecret(ctx, wlanID); err != nil || s != ssid || p != pw {
		t.Errorf("Kennwort nach Bearbeiten: %q %v", s, err)
	}
	// Netz löschen: das WLAN bleibt, ohne Netz
	if l := loc(h.NetworkSegmentDeleteWeb, segID, url.Values{}); !strings.Contains(l, "n=seg-deleted") {
		t.Fatalf("Netz löschen: %s", l)
	}
	var seg *string
	if err := pool.QueryRow(ctx, `SELECT segment_id::text FROM net_wlans WHERE id = $1::uuid`, wlanID).Scan(&seg); err != nil || seg != nil {
		t.Errorf("WLAN nach Löschen des Netzes: %v %v", seg, err)
	}
	// Kennwort ausdrücklich entfernen
	loc(h.NetworkWLANSaveWeb, wlanID, url.Values{"ssid": {ssid}, "open": {"1"}})
	if _, p, err := h.networkWLANSecret(ctx, wlanID); err != nil || p != "" {
		t.Errorf("offenes WLAN: %q %v", p, err)
	}
	if l := loc(h.NetworkWLANDeleteWeb, wlanID, url.Values{}); !strings.Contains(l, "n=wlan-deleted") {
		t.Errorf("WLAN löschen: %s", l)
	}
	if l := loc(h.NetworkWLANDeleteWeb, wlanID, url.Values{}); !strings.Contains(l, "e=gone") {
		t.Errorf("zweites Löschen: %s", l)
	}
	if _, _, err := h.networkWLANSecret(ctx, wlanID); err == nil {
		t.Error("gelöschtes WLAN liefert noch Daten")
	}
}

// Haken „Für ESPPDH-Geräte nutzbar“ je WLAN: Vorgabe aus, setzen und wieder entfernen über das
// Formular, Abzeichen in der Liste, Hinweis unter dem Haken. Ohne system.network lässt er sich
// nicht setzen (403, nichts geändert) – auch nicht mit den Rechten von ESPPDH.
func TestNetworkWLANForESPPDH(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	h.jwtSecret = "t"
	h.hasPermHook = func(*http.Request, string) bool { return true }
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	ssid := "pdh-espok-" + sfx[len(sfx)-8:]
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM net_wlans WHERE ssid = $1`, ssid) })
	flag := func() bool {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, `SELECT esppdh_ok FROM net_wlans WHERE ssid = $1`, ssid).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	save := func(id string, v url.Values) *http.Response {
		t.Helper()
		return itNetDo(h.NetworkWLANSaveWeb, "POST", "/x", id, pdhSystemUserID, v).Result()
	}
	if r := save("", url.Values{"ssid": {ssid}, "password": {"Geraete-Geheim-1"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("WLAN anlegen: %d", r.StatusCode)
	}
	if flag() {
		t.Fatal("neues WLAN ohne Haken ist für ESPPDH freigegeben")
	}
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM net_wlans WHERE ssid = $1`, ssid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	body := itNetDo(h.NetworkPage, "GET", "/admin/network", "", pdhSystemUserID, nil).Body.String()
	for _, want := range []string{`name="esppdh_ok"`, "Für ESPPDH-Geräte nutzbar",
		"Wer ESPPDH-Geräte bauen darf, kann das Kennwort dieses WLANs aus der Firmware lesen. Am besten ein eigenes WLAN nur für Geräte verwenden."} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	if strings.Contains(body, `data-esppdh="`+id+`"`) {
		t.Error("Abzeichen ESPPDH ohne Haken")
	}
	// Haken setzen: gespeichert, Abzeichen in der Liste, Haken im Formular gesetzt
	if r := save(id, url.Values{"ssid": {ssid}, "esppdh_ok": {"on"}}); r.StatusCode != http.StatusSeeOther || !flag() {
		t.Fatalf("Haken setzen: %d %v", r.StatusCode, flag())
	}
	body = itNetDo(h.NetworkPage, "GET", "/admin/network", "", pdhSystemUserID, nil).Body.String()
	if !strings.Contains(body, `data-esppdh="`+id+`"`) || !strings.Contains(body, `id="nw-w-esp-`+id+`" name="esppdh_ok" checked`) {
		t.Error("Abzeichen in der Liste oder gesetzter Haken im Formular fehlt")
	}
	// ohne system.network: abgelehnt, auch mit allen Rechten von ESPPDH
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permESPView || p == permESPEdit || p == permESPAdmin }
	if _, err := pool.Exec(ctx, `UPDATE net_wlans SET esppdh_ok = false WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if r := save(id, url.Values{"ssid": {ssid}, "esppdh_ok": {"on"}}); r.StatusCode != http.StatusForbidden || flag() {
		t.Errorf("Haken ohne system.network: %d, gesetzt %v", r.StatusCode, flag())
	}
	if r := save("", url.Values{"ssid": {ssid + "x"}, "esppdh_ok": {"on"}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("WLAN mit Haken anlegen ohne system.network: %d", r.StatusCode)
	}
	// mit system.network: wieder setzen, dann ohne Haken speichern = entfernt
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permNetwork }
	save(id, url.Values{"ssid": {ssid}, "esppdh_ok": {"on"}})
	if !flag() {
		t.Fatal("Haken mit system.network nicht gesetzt")
	}
	save(id, url.Values{"ssid": {ssid}})
	if flag() {
		t.Error("Haken nach dem Speichern ohne Haken noch gesetzt")
	}
}

// Die Migration vergibt die neuen Rechte an die Rollen mit system.unifi.
func TestNetworkMigrationGrants(t *testing.T) {
	_, pool, _ := itNetPageEnv(t)
	ctx := context.Background()
	var perms, missing int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM permissions WHERE key IN ('system.network', 'system.network_admin')`).Scan(&perms)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM role_permissions rp JOIN permissions o ON o.id = rp.permission_id AND o.key = 'system.unifi'
		WHERE NOT EXISTS (SELECT 1 FROM role_permissions x JOIN permissions p ON p.id = x.permission_id AND p.key = 'system.network' WHERE x.role_id = rp.role_id)`).Scan(&missing)
	if perms != 2 || missing != 0 {
		t.Errorf("Rechte %d (2 erwartet), Rollen mit system.unifi ohne system.network: %d", perms, missing)
	}
}
