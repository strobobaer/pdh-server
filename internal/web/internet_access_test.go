package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/inet"
)

func inetTestCert(t *testing.T, name string, ca bool, until time.Time) string {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-48 * time.Hour),
		NotAfter: until, IsCA: ca, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

type inetWebFix struct {
	*netSrvFix
	st    inetAgentStatus
	calls []string
	body  map[string]any
	fail  map[string]error
	pwOK  bool
}

func inetWebEnv(t *testing.T) *inetWebFix {
	f := &inetWebFix{netSrvFix: netSrvEnv(t), fail: map[string]error{}}
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return f.pwOK }
	f.h.netAgentHook = func(_ context.Context, method, path string, body, out any) error {
		f.calls = append(f.calls, method+" "+path)
		if err := f.fail[path]; err != nil {
			return err
		}
		if body != nil {
			b, _ := json.Marshal(body)
			f.body = map[string]any{}
			_ = json.Unmarshal(b, &f.body)
		}
		switch path {
		case "/v1/internet/status":
			*out.(*inetAgentStatus) = f.st
		case "/v1/internet/probe":
			return json.Unmarshal([]byte(`{"results":[{"key":"github","state":"ok"},{"key":"go-proxy","state":"broken","issuer":"Firma Firewall CA"},{"key":"go-sum","state":"broken_ok","issuer":"Firma Firewall CA"}]}`), out)
		}
		return nil
	}
	return f
}

func (f *inetWebFix) post(fn http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	return f.doAt(fn, http.MethodPost, inetURL, users.RoleAdmin, form)
}

func (f *inetWebFix) called(p string) bool { return slices.Contains(f.calls, p) }

func TestInternetOnlyServerAdmins(t *testing.T) {
	f := inetWebEnv(t)
	f.pwOK = true
	all := map[string]http.HandlerFunc{"panel": f.h.InternetPanelWeb, "check": f.h.InternetCheckWeb, "apply": f.h.InternetApplyWeb, "remove": f.h.InternetRemoveWeb,
		"confirm": f.h.InternetConfirmWeb, "revert": f.h.InternetRevertWeb, "sync": f.h.InternetSyncWeb, "probe": f.h.InternetProbeWeb, "blatt": f.h.InternetSheetPage}
	for name, fn := range all {
		if w := f.do(fn, http.MethodPost, users.RoleTechnician, url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Verwaltungsrolle: %d", name, w.Code)
		}
	}
	f.perms[permServerConfig] = false
	for name, fn := range all {
		if w := f.do(fn, http.MethodPost, users.RoleAdmin, url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, w.Code)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("Agent trotz fehlendem Recht gefragt: %v", f.calls)
	}
	for _, p := range []string{"check", "apply", "remove", "confirm", "revert", "probe", "sync"} {
		if !slices.ContainsFunc(gateRules, func(g gateRule) bool { return g.perm == permServerConfig && g.re.MatchString(inetURL+"/"+p) }) {
			t.Errorf("keine Torregel für %s", p)
		}
	}
}

func TestInternetProbeAndSheet(t *testing.T) {
	f := inetWebEnv(t)
	f.st = inetAgentStatus{HasDocker: true, Apt: []inetAptHost{{"apt:http:de.archive.ubuntu.com:80", "de.archive.ubuntu.com", "80 TCP"}}}
	b := strings.ReplaceAll(f.post(f.h.InternetProbeWeb, nil).Body.String(), "<wbr>", "")
	for _, want := range []string{"github.com", "In Ordnung", "Firma Firewall CA", "Aussteller unbekannt", "bricht die Verbindung auf", "Letzte Prüfung"} {
		if !strings.Contains(b, want) {
			t.Errorf("Prüfung ohne %q", want)
		}
	}
	keys, _ := json.Marshal(f.body["keys"])
	if !strings.Contains(string(keys), `"docker-hub"`) || !strings.Contains(string(keys), "de.archive.ubuntu.com") || strings.Contains(string(keys), "telegram") || strings.Contains(string(keys), "ntp") {
		t.Errorf("geprüfte Ziele: %s", keys)
	}
	s := f.doAt(f.h.InternetSheetPage, http.MethodGet, inetURL+"/freigabe", users.RoleAdmin, nil).Body.String()
	for _, want := range []string{"nicht aufbrechen", "proxy.golang.org", "de.archive.ubuntu.com", "registry-1.docker.io", "Fragen an den Betreuer", "123 UDP", `data-pp-print`, `zurueck_zu=`} {
		if !strings.Contains(s, want) {
			t.Errorf("Blatt ohne %q", want)
		}
	}
	if strings.Contains(s, "Die Server vertreten einander") || strings.Contains(s, "gehört zu einem Verbund") {
		t.Error("Einzelserver mit Verbundhinweis")
	}
	// Im Verbund stehen beide Server darauf; ist der andere nicht bekannt, sagt es das Blatt
	sheet := func() string {
		f.h.peerServersC = mirrorCache[[]haNode]{}
		return f.doAt(f.h.InternetSheetPage, http.MethodGet, inetURL+"/freigabe", users.RoleAdmin, nil).Body.String()
	}
	f.st.Cluster = true
	f.h.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, errors.New("weg") }
	if s := sheet(); !strings.Contains(s, "gehört zu einem Verbund") {
		t.Error("Hinweis auf den unbekannten zweiten Server fehlt")
	}
	f.h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		return haStatus{Peers: []haNode{{ID: "server-zwei", Kind: "server", Paths: []haPath{{Addr: "10.77.0.6:8095"}}}, {ID: "zeuge", Kind: "witness", Paths: []haPath{{Addr: "10.77.0.7:8095"}}}}}, nil
	}
	if s := sheet(); !strings.Contains(s, "server-zwei") || !strings.Contains(s, "10.77.0.6") || strings.Contains(s, "10.77.0.7") || !strings.Contains(s, "Die Server vertreten einander") {
		t.Error("zweiter Server fehlt auf dem Blatt oder der Zeuge steht darauf")
	}
	// der andere Server steht darauf, aber ohne Adresse: Auch das sagt das Blatt
	f.h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		return haStatus{Peers: []haNode{{ID: "server-zwei", Kind: "server"}}}, nil
	}
	if s := sheet(); !strings.Contains(s, "server-zwei") || !strings.Contains(s, "gehört zu einem Verbund") {
		t.Error("Hinweis fehlt, dass die Adresse des zweiten Servers nicht bekannt ist")
	}
	f.h.mirrorPeerFetch = nil
	f.st.Cluster = false
	if strings.Contains(s, "api.telegram.org") {
		t.Error("Blatt nennt ausgeschaltete Funktionen")
	}
	if s = f.doAt(f.h.InternetSheetPage, http.MethodGet, inetURL+"/freigabe?alle=1", users.RoleAdmin, nil).Body.String(); !strings.Contains(s, "api.telegram.org") {
		t.Error("„Alle möglichen Ziele“ fehlen")
	}
	f.fail["/v1/internet/status"] = errors.New("weg")
	if s = f.doAt(f.h.InternetSheetPage, http.MethodGet, inetURL+"/freigabe", users.RoleAdmin, nil).Body.String(); !strings.Contains(s, "Paketserver des Betriebssystems fehlen") {
		t.Error("Hinweis auf fehlende Paketserver fehlt")
	}
}

func TestInternetApplyNeedsEverything(t *testing.T) {
	f := inetWebEnv(t)
	pemText := inetTestCert(t, "Firma Firewall CA", true, time.Now().Add(400*24*time.Hour))
	certs, err := inet.ParseCerts([]byte(pemText), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w := f.post(f.h.InternetCheckWeb, url.Values{"pem": {pemText}})
	b := w.Body.String()
	for _, want := range []string{"Firma Firewall CA", certs[0].Pretty(), "noch nichts geändert", `name="ok"`, `name="reauth_password"`, "So kämen die Ziele"} {
		if !strings.Contains(b, want) {
			t.Errorf("Vorschau ohne %q", want)
		}
	}
	if strings.Contains(b, `name="docker"`) {
		t.Error("Häkchen für Docker, obwohl keins läuft")
	}
	f.st.HasDocker = true
	form := func(kv ...string) url.Values {
		v := url.Values{"pem": {pemText}, "fp": {certs[0].Fingerprint}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	const apply = "POST /v1/internet/apply"
	for name, c := range map[string]struct {
		form  url.Values
		pw    bool
		field string
	}{"ohne Vergleich": {form(), true, "ok"}, "falsches Kennwort": {form("ok", "1", "reauth_password", "x"), false, "reauth_password"}} {
		f.pwOK = c.pw
		w := f.post(f.h.InternetApplyWeb, c.form)
		if f.called(apply) || w.Header().Get("X-PDH-Field") != c.field || !strings.Contains(w.Body.String(), `data-answer="err"`) || !strings.Contains(w.Body.String(), certs[0].Pretty()) {
			t.Errorf("%s: angewendet=%v Feld=%q", name, f.called(apply), w.Header().Get("X-PDH-Field"))
		}
	}
	f.pwOK = true
	for name, st := range map[string]inetAgentStatus{"Verbund": {Cluster: true, HA: &inet.ClusterView{Active: true, PeerID: "b"}}, "Docker-Testsystem": {Docker: true}} {
		f.st = st
		for _, fn := range []http.HandlerFunc{f.h.InternetApplyWeb, f.h.InternetRemoveWeb, f.h.InternetCheckWeb} {
			if b := f.post(fn, form("ok", "1")).Body.String(); f.called(apply) || !strings.Contains(b, `data-answer="err"`) || !strings.Contains(b, "Freigabeliste") {
				t.Errorf("%s: nicht abgelehnt", name)
			}
		}
	}
	f.st = inetAgentStatus{HasDocker: true}
	b = f.post(f.h.InternetApplyWeb, form("ok", "1", "docker", "1")).Body.String()
	if !f.called(apply) || !strings.Contains(b, "Die Änderung läuft") || !strings.Contains(b, `hx-trigger="every 3s"`) {
		t.Fatalf("nicht angewendet: %v", f.calls)
	}
	if f.body["docker"] != true || f.body["action"] != "add" || f.body["by"] == "" {
		t.Errorf("Auftrag: %v", f.body)
	}
}

// Von jeder Änderung erfahren alle Administratoren, mit Name und Fingerabdruck.
func TestInternetChangeToldToAdmins(t *testing.T) {
	f := inetWebEnv(t)
	f.pwOK = true
	var told []string
	f.h.inetTellHook = func(s string) { told = append(told, s) }
	pemText := inetTestCert(t, "Firma Firewall CA", true, time.Now().Add(400*24*time.Hour))
	certs, _ := inet.ParseCerts([]byte(pemText), time.Now())
	f.post(f.h.InternetApplyWeb, url.Values{"pem": {pemText}, "fp": {certs[0].Fingerprint}, "ok": {"1"}})
	f.st.Certs = certs
	f.post(f.h.InternetRemoveWeb, url.Values{"fp": {certs[0].Fingerprint}})
	f.fail["/v1/internet/apply"] = errors.New("nein")
	f.post(f.h.InternetRemoveWeb, url.Values{"fp": {certs[0].Fingerprint}})
	if len(told) != 4 || !strings.Contains(told[0], "trägt am Server") || !strings.Contains(told[1], "entfernt") || !strings.Contains(told[3], "nicht ausgeführt") {
		t.Fatalf("%q", told)
	}
	for _, s := range told[:3] {
		if !strings.Contains(s, "Firma Firewall CA") || !strings.Contains(s, certs[0].Pretty()) {
			t.Errorf("ohne Name oder Fingerabdruck: %s", s)
		}
	}
}

func TestInternetUploadRefusals(t *testing.T) {
	f := inetWebEnv(t)
	leaf := inetTestCert(t, "www.example.org", false, time.Now().Add(time.Hour))
	old := inetTestCert(t, "Alt CA", true, time.Now().Add(-time.Hour))
	for name, c := range map[string][3]string{
		"leer":       {"", "file", "Bitte eine Zertifikatsdatei wählen"},
		"kaputt":     {"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "pem", "kein lesbares Zertifikat"},
		"kein CA":    {leaf, "pem", "Das ist kein Stammzertifikat"},
		"abgelaufen": {old, "pem", "abgelaufen"},
		"Schlüssel":  {"-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n", "pem", "privaten Schlüssel"},
	} {
		w := f.post(f.h.InternetCheckWeb, url.Values{"pem": {c[0]}})
		if !strings.Contains(w.Body.String(), c[2]) || w.Header().Get("X-PDH-Field") != c[1] || !strings.Contains(w.Body.String(), `data-answer="err"`) {
			t.Errorf("%s: Feld %q, Antwort ohne %q", name, w.Header().Get("X-PDH-Field"), c[2])
		}
	}
	if f.called("POST /v1/internet/probe") {
		t.Error("unbrauchbare Datei wurde am Server ausprobiert")
	}
	// als Datei
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "ca.crt")
	_, _ = fw.Write([]byte(inetTestCert(t, "Datei CA", true, time.Now().Add(100*24*time.Hour))))
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, inetURL+"/check", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u", FirstName: "A", LastName: "B", Role: users.RoleAdmin}))
	w := httptest.NewRecorder()
	f.h.InternetCheckWeb(w, r)
	if !strings.Contains(w.Body.String(), "Datei CA") || strings.Contains(w.Body.String(), `data-answer="err"`) {
		t.Errorf("Datei nicht angenommen: %d", w.Code)
	}
}

func TestInternetWaitAndResult(t *testing.T) {
	f := inetWebEnv(t)
	now := time.Now()
	f.st.State = &inetAgentState{ID: "abc", Phase: "wait", Deadline: now.Add(3*time.Minute + 10*time.Second), Changed: now}
	b := f.post(f.h.InternetPanelWeb, nil).Body.String()
	for _, want := range []string{"Änderung behalten", "Zurücknehmen", "etwa 4 Min.", `value="abc"`, `hx-trigger="every 3s"`} {
		if !strings.Contains(b, want) {
			t.Errorf("Warten ohne %q", want)
		}
	}
	if strings.Contains(b, `name="file"`) {
		t.Error("während des Wartens lässt sich noch etwas eintragen")
	}
	f.post(f.h.InternetRevertWeb, url.Values{"id": {"abc"}})
	if f.body["id"] != "abc" {
		t.Errorf("Rücknahme ohne Kennung: %v", f.body)
	}
	f.post(f.h.InternetConfirmWeb, url.Values{"id": {"abc"}})
	if !f.called("POST /v1/internet/confirm") {
		t.Error("nicht bestätigt")
	}
	f.st.State = &inetAgentState{Phase: "restored", Changed: now, Msg: "Nach der Änderung war weniger erreichbar als vorher: github.com.", Warn: "Docker ist nicht neu gestartet."}
	if b = f.post(f.h.InternetPanelWeb, nil).Body.String(); !strings.Contains(b, "weniger erreichbar als vorher: github.com.") || strings.Contains(b, "every 3s") {
		t.Error("Ergebnis der Rücknahme fehlt oder Karte fragt weiter")
	}
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	if got := inetAgentText("en", f.st.State.Msg+" "+f.st.State.Warn); got != "After the change less was reachable than before: github.com. Docker did not restart." {
		t.Errorf("übersetzt: %q", got)
	}
}

// Der klassische Rahmen bleibt unverändert, im neuen ist der Reiter erreichbar.
func TestInternetOnlyNewFrame(t *testing.T) {
	if out := serverConfigContent(t, serverConfigFrameData("internet", false)); strings.Contains(out, "nternetzugang") || strings.Contains(out, `data-pane="internet"`) {
		t.Error("klassischer Rahmen zeigt den Internetzugang")
	}
	d := serverConfigFrameData("internet", true)
	d.Internet = &inetPanel{Lang: "de"}
	out := serverConfigContent(t, d)
	if got := activePaneRe.FindAllStringSubmatch(out, -1); len(got) != 1 || got[0][1] != "internet" || !strings.Contains(out, "Verbindung prüfen") {
		t.Errorf("neuer Rahmen: aktive Reiter %v", got)
	}
}

func TestInternetExpiryOncePerStage(t *testing.T) {
	now := time.Now()
	c := func(fp string, days int) inet.Cert {
		return inet.Cert{Fingerprint: fp, NotAfter: now.Add(time.Duration(days)*24*time.Hour + time.Hour)}
	}
	var sent []string
	send := func(c inet.Cert, s string) { sent = append(sent, c.Fingerprint+":"+s) }
	told := inetExpiryRun([]inet.Cert{c("a", 90), c("b", 59), c("c", 5), c("d", -2)}, map[string]string{"weg": "7"}, now, send)
	if strings.Join(sent, " ") != "b:60 c:7 d:ab" || len(told) != 3 {
		t.Fatalf("gemeldet %v, Merker %v", sent, told)
	}
	sent = nil
	told = inetExpiryRun([]inet.Cert{c("b", 58), c("c", 5), c("d", -3)}, told, now, send)
	if len(sent) != 0 {
		t.Errorf("doppelt gemeldet: %v", sent)
	}
	if inetExpiryRun([]inet.Cert{c("b", 29)}, told, now, send); strings.Join(sent, " ") != "b:30" {
		t.Errorf("nächste Stufe: %v", sent)
	}
}

func TestInternetWidget(t *testing.T) {
	f := inetWebEnv(t)
	f.st.Certs = []inet.Cert{{Name: "Firma CA", NotAfter: time.Now().Add(20*24*time.Hour - time.Hour)}}
	f.st.State = &inetAgentState{Phase: "wait"}
	ctx := func(role users.Role) context.Context {
		return context.WithValue(context.Background(), "user", &users.User{ID: "u", Role: role})
	}
	load := func(role users.Role) serverAccessData {
		d, err := loadInternetWidget(f.h, ctx(role), "u", WidgetInstance{}, func(string) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		return d.(serverAccessData)
	}
	if d := load(users.RoleTechnician); len(d.Lines) != 0 || len(f.calls) != 0 {
		t.Errorf("Widget ohne Verwaltungsrolle: %+v", d)
	}
	if d := load(users.RoleAdmin); len(d.Lines) != 3 || !strings.Contains(d.Lines[1].Text, "Firma CA: läuft in 19 Tagen ab") {
		t.Errorf("Widget: %+v", d.Lines)
	}
}

// Jeder Satz, den Agent und Skript melden, steht in inetAgentTexts – sonst bliebe er in anderen Sprachen deutsch.
func TestInetAgentTextsKnown(t *testing.T) {
	dir := filepath.Join("..", "..", "cmd", "update-agent")
	sh, err := os.ReadFile(filepath.Join(dir, "internet_script.sh"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "internet.go"))
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := os.ReadFile(filepath.Join(dir, "internet_proxy.go"))
	if err != nil {
		t.Fatal(err)
	}
	node, err := os.ReadFile(filepath.Join(dir, "internet_node.go"))
	if err != nil {
		t.Fatal(err)
	}
	src = append(append(src, proxy...), node...)
	job, err := os.ReadFile(filepath.Join("..", "..", "cmd", "pdh-ha", "inet_job.go"))
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, m := range regexp.MustCompile(`(?:\b(?:reject|restore|msg)|(?:(?:NC_)?WARN|MSG)\+?=|fail_restore "\$1") ?"(?:\$1)? ?([^"$]*)`).FindAllStringSubmatch(string(sh), -1) {
		texts = append(texts, m[1])
	}
	bestaetigen := string(sh)[strings.Index(string(sh), "cmd_bestaetigen()"):strings.Index(string(sh), "cmd_wecker()")]
	for _, m := range regexp.MustCompile(`die "([^"$]*)"`).FindAllStringSubmatch(bestaetigen, -1) {
		texts = append(texts, m[1])
	}
	for _, m := range regexp.MustCompile(`(?:errors\.New\(|inetFail\([^"]*, |Msg +(?:string )?= |ncWarn \+= |return )"([^"/]*[ ][^"]*)"`).FindAllStringSubmatch(string(src), -1) {
		texts = append(texts, m[1])
	}
	jobs := regexp.MustCompile(`(?m)^\tinetMsg\w+ += "([^"]+)"`).FindAllStringSubmatch(string(job), -1)
	for _, m := range jobs {
		texts = append(texts, m[1])
	}
	if len(jobs) < 15 {
		t.Errorf("nur %d Meldungen des Verbunds gefunden", len(jobs))
	}
	n := 0
	for _, s := range texts {
		rest := s
		rest = strings.NewReplacer("sudo pdh-internet aus", "", "sudo pdh-internet zurueck", "").Replace(rest)
		for _, k := range inetTextsLongFirst {
			rest = strings.ReplaceAll(rest, k, "")
		}
		if rest = strings.TrimSpace(rest); rest == "" {
			n++
		} else if !slices.Contains([]string{"ungültige Anfrage", "ungültiges Nextcloud-Verzeichnis", "unbekannte Aktion", "unbekannter Aufruf", "unbekanntes Ziel", "zu viele Ziele",
			"Datei fehlt", "weniger erreichbar als vorher", "Angaben zum Proxy unbrauchbar", "internet-vermittler: Die Zugangsdatei „conf“ ist nicht lesbar.",
			// Meldungen des Updates (updateTarget), die dort alle nur deutsch sind; „Der Proxy“ ist ihr Anfang
			"Update-Zweig nicht erreichbar.", "Der Proxy", "Das Zertifikat des Proxys",
			// nur im Dienstprotokoll
			"internet-vermittler: Die Zugangsdateien von systemd fehlen. Das ist so, wenn er nicht als Dienst pdh-internet startet oder der Server sie nicht bereitstellen kann (z. B. in einem LXC-Container).",
			"internet-vermittler: Angaben unvollständig", "internet-vermittler: Das eigene Zertifikat fehlt oder ist unbrauchbar", "internet-vermittler: Kennwort fehlt", "internet-vermittler: Adresse unbrauchbar"}, rest) {
			t.Errorf("fehlt in inetAgentTexts: %q", rest)
		}
	}
	if n < 35 {
		t.Errorf("nur %d Sätze gefunden – Muster passt nicht mehr", n)
	}
	if inet.MaxCerts != 10 {
		t.Error("Satz „Mehr als 10 Stammzertifikate“ anpassen")
	}
}

// Nach dem Eintragen eines Zertifikats darf das alte Prüfergebnis nicht stehen bleiben.
func TestInetLastProbeStale(t *testing.T) {
	a, b := inet.Cert{Fingerprint: "aa"}, inet.Cert{Fingerprint: "bb"}
	st := func(c ...inet.Cert) inetAgentStatus { return inetAgentStatus{Certs: c} }
	for name, c := range map[string]struct {
		p    inetLastProbe
		st   inetAgentStatus
		want bool
	}{
		"nie geprüft":       {inetLastProbe{}, st(a), false},
		"unverändert":       {inetLastProbe{At: time.Now(), Certs: inetCertKey(st(a, b))}, st(b, a), false},
		"dazugekommen":      {inetLastProbe{At: time.Now()}, st(a), true},
		"entfernt":          {inetLastProbe{At: time.Now(), Certs: "aa"}, st(), true},
		"ohne Zertifikate":  {inetLastProbe{At: time.Now()}, st(), false},
		"gegen ein anderes": {inetLastProbe{At: time.Now(), Certs: "aa"}, st(b), true},
	} {
		if got := c.p.stale(c.st); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
