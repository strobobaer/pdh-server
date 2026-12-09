package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Operanden dürfen nie als Option gelesen werden; unsichtbare und täuschende Zeichen machen den Befehl unbrauchbar.
func TestSvcQuoterOperandsAndInvisible(t *testing.T) {
	q := &svcQuoter{}
	q.arg("-rf")
	if !q.bad {
		t.Error("ein Name mit „-“ am Anfang muss abgelehnt werden")
	}
	for _, s := range []string{"a\u200bb", "a\u202eb", "a\u2066b", "a\ufeffb", "a\u0085b", "a\u009fb", "a\u200eb", "a\u2028b", "a\x7fb"} {
		q2 := &svcQuoter{}
		q2.q(s)
		if !q2.bad {
			t.Errorf("%U muss abgelehnt werden", []rune(s)[1])
		}
	}
	q3 := &svcQuoter{}
	if got := q3.q("n-ico/de"); q3.bad || got != "'n-ico/de'" {
		t.Errorf("normale Zeichen: %q", got)
	}
	// nur druckbares ASCII: auch Umlaute und andere Nicht-ASCII-Zeichen gehen nicht in einen Befehl
	for _, s := range []string{"Ünï", "café", "a b", "日本"} {
		q4 := &svcQuoter{}
		q4.q(s)
		if !q4.bad {
			t.Errorf("%q muss abgelehnt werden", s)
		}
	}
}

func TestSvcStepsRejectOptionLikeValues(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	for name, set := range map[string]func(*svcContainer){
		"Projekt": func(c *svcContainer) { c.Project = "-x" },
		"Dienst":  func(c *svcContainer) { c.Service = "--rm" },
	} {
		c := *f.cs["n8n"]
		set(&c)
		_, why := a.svcSteps(svcService{Art: svcArtCompose, C: c, Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}, RefOK: true}, "1.71.0")
		if why != svcCmdUnsafe {
			t.Errorf("%s mit „-“ am Anfang: %q", name, why)
		}
	}
}

func TestSvcDigestForRepo(t *testing.T) {
	ds := []string{"ghcr.io/foo/bar@sha256:" + strings.Repeat("a", 64), "n8nio/n8n@sha256:" + strings.Repeat("b", 64), "nginx@sha256:" + strings.Repeat("c", 64)}
	if got := svcDigestFor(ds, svcImageRef{"docker.io", "n8nio/n8n", "1"}); got != "sha256:"+strings.Repeat("b", 64) {
		t.Errorf("Docker Hub: %q", got)
	}
	if got := svcDigestFor(ds, svcImageRef{"ghcr.io", "foo/bar", "1"}); got != "sha256:"+strings.Repeat("a", 64) {
		t.Errorf("ghcr: %q", got)
	}
	if got := svcDigestFor(ds, svcImageRef{"docker.io", "library/nginx", "1"}); got != "sha256:"+strings.Repeat("c", 64) {
		t.Errorf("offizielles Image: %q", got)
	}
	if got := svcDigestFor(ds, svcImageRef{"docker.io", "andere/sache", "1"}); got != "" {
		t.Errorf("anderes Repository darf keinen Digest liefern: %q", got)
	}
}

// Eine gekürzte Liste oder nicht vergleichbare Tags sind „nicht sicher prüfbar“ – nie „aktuell“; eine neuere Version
// wird trotzdem gemeldet.
func TestSvcUnsureSourcesNeverCurrent(t *testing.T) {
	a, _, src, now := svcSetup(t)
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}}
	src.partial = true
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "pdh-admin-n8n"); it.State != svcStFehler || !strings.Contains(it.CheckErr, "unvollständig") {
		t.Errorf("gekürzte Liste: %+v", it)
	}
	// mit einer neueren Version in der gekürzten Liste ist sie belegt
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
	*now = now.Add(2 * time.Minute)
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "pdh-admin-n8n"); it.State != svcStNeu || it.Target != "1.71.0" {
		t.Errorf("neuere Version trotz gekürzter Liste: %+v", it)
	}
	// nicht vergleichbarer Tag
	a2, f, src2, _ := newSvcAgent(t)
	f.addCompose("pdh-admin-x", "x", "foo/bar:1.2.3-alpine3.20")
	src2.tags["foo/bar"] = []svcTag{{Name: "1.2.3"}, {Name: "1.3.0-alpine"}}
	_, _ = a2.svcCheck(context.Background(), true)
	if it := svcView1(t, a2, "pdh-admin-x"); it.State != svcStFehler || !strings.Contains(it.CheckErr, "vergleichen") {
		t.Errorf("nicht vergleichbarer Tag: %+v", it)
	}
}

// Das Ergebnis gilt nur für das Image, mit dem verglichen wurde (Registry, Repository und Tag).
func TestSvcResultBoundToFullRef(t *testing.T) {
	a, f, src, _ := svcSetup(t)
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "pdh-admin-n8n"); it.State == svcStUngeprueft {
		t.Fatalf("erst geprüft: %+v", it)
	}
	// dieselbe Tag-Nummer, anderes Repository
	f.cs["pdh-admin-n8n"].Image = "andere/n8n:1.70.0"
	a.svc.statAt = time.Time{}
	src.tags["andere/n8n"] = []svcTag{{Name: "1.70.0"}}
	if it := svcView1(t, a, "pdh-admin-n8n"); it.State != svcStUngeprueft || it.Target != "" {
		t.Errorf("anderes Repository: das alte Ergebnis darf nicht gelten: %+v", it)
	}
}

// Der Knopf wird nicht durch einen Lauf im Hintergrund gesperrt; die Anzeige nennt, vor wie langer Zeit geprüft wurde.
func TestSvcCheckMinGapOnlyForButton(t *testing.T) {
	a, _, _, now := svcSetup(t)
	if note, err := a.svcCheck(context.Background(), false); err != nil || note != "" {
		t.Fatalf("%q %v", note, err)
	}
	if note, _ := a.svcCheck(context.Background(), true); note != "" {
		t.Errorf("Hintergrundlauf darf den Knopf nicht sperren: %q", note)
	}
	*now = now.Add(20 * time.Second)
	if note, _ := a.svcCheck(context.Background(), true); !strings.Contains(note, "vor 20 s") {
		t.Errorf("Hinweis mit Zeit: %q", note)
	}
}

// Eine abgebrochene Prüfung wird gemeldet, nicht verschwiegen.
func TestSvcCheckAbortedIsReported(t *testing.T) {
	a, _, _, _ := svcSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	note, err := a.svcCheck(ctx, true)
	if err != nil {
		t.Fatalf("ein Abbruch ist kein Fehler: %v", err)
	}
	if !strings.Contains(note, "abgebrochen") {
		t.Errorf("Hinweis fehlt: %q", note)
	}
}

func TestSvcStatusCountsUnsure(t *testing.T) {
	a, f, _, _ := svcSetup(t)
	f.cs["whoami"] = &svcContainer{Name: "whoami", Image: "traefik/whoami@sha256:abc", Running: true, RestartPolicy: "always"}
	r := a.svcBuildStatus(context.Background(), true)
	if r.Total != 2 || r.Unsure != 2 || r.Newer != 0 {
		t.Errorf("ungeprüft zählt nie als aktuell: %+v", r)
	}
	_, _ = a.svcCheck(context.Background(), true)
	a.svc.statAt = time.Time{}
	r = a.svcBuildStatus(context.Background(), true)
	if r.Total != 2 || r.Unsure != 1 || r.Newer != 1 {
		t.Errorf("%+v", r)
	}
}

// code-server: die Version kommt aus den Labels des Images – kein Container wird gestartet oder befragt; ein
// Fehlschlag wird nur kurz gemerkt.
func TestSvcCodeServerVersionFromLabelsOnly(t *testing.T) {
	a, f, _, now := newSvcAgent(t)
	id := svcTID("5")
	f.cs["pdh-codeserver"] = &svcContainer{Name: "pdh-codeserver", Image: "pdh-codeserver:local", ImageID: id, Running: true, RestartPolicy: "always"}
	count := func() int {
		n := 0
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, c := range f.calls {
			if c == "ImageVersion "+id {
				n++
			}
		}
		return n
	}
	for i := 0; i < 3; i++ { // unbekannt: nur einmal gefragt
		a.svc.statAt = time.Time{}
		_ = a.svcBuildStatus(context.Background(), false)
	}
	if count() != 1 {
		t.Errorf("Fehlschlag muss gemerkt werden: %d Abfragen", count())
	}
	*now = now.Add(svcVerRetry + time.Second)
	a.svc.statAt = time.Time{}
	f.labels[id] = "4.96.4"
	r := a.svcBuildStatus(context.Background(), false)
	if count() != 2 || r.Items[0].Installed != "4.96.4" {
		t.Errorf("nach der Frist erneut fragen: %d %+v", count(), r.Items)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Exec") {
			t.Errorf("kein docker exec: %s", c)
		}
	}
}

// Die Erkennung hält statMu nicht während einer langsamen Abfrage: ein zweiter Aufruf mit frischem Zwischenspeicher
// wartet nicht auf den ersten.
type svcSlowOps struct {
	*svcFakeOps
	release chan struct{}
	started chan struct{}
}

func (s *svcSlowOps) Containers(ctx context.Context) ([]svcContainer, error) {
	select {
	case s.started <- struct{}{}:
	default:
	}
	<-s.release
	return s.svcFakeOps.Containers(ctx)
}

func TestSvcDetectDoesNotHoldCacheLock(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	slow := &svcSlowOps{svcFakeOps: f, release: make(chan struct{}), started: make(chan struct{}, 1)}
	a.svcOps = slow
	done := make(chan struct{})
	go func() { _, _ = a.svcDetect(context.Background(), true); close(done) }()
	<-slow.started
	got := make(chan struct{})
	go func() {
		a.svc.statMu.Lock() // würde blockieren, wenn die Erkennung ihn hielte
		a.svc.statMu.Unlock()
		close(got)
	}()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Error("statMu wird während der Abfrage gehalten")
	}
	close(slow.release)
	<-done
}

// ── Abrufe: Ausnahme nur für die freigegebene Registry, Weiterleitungen und Realms eng ──────────────────

// Es gibt keine Ausnahme für interne Registries: auch mit der alten Einstellung bleibt jede private Adresse gesperrt, und
// der Dienst gilt als „nicht prüfbar (interne Registry)“.
func TestSvcInternalRegistryHasNoException(t *testing.T) {
	t.Setenv("PDH_SVC_REGISTRY_ALLOW", "localhost,127.0.0.1")
	if _, err := svcGuardDial(context.Background(), "tcp", "localhost:1"); err == nil || !strings.Contains(err.Error(), "interne Registry") {
		t.Errorf("localhost muss abgelehnt werden: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"tags":["1.0.0"]}`)) }))
	defer srv.Close()
	var v map[string]any
	_, err := svcGetJSON(context.Background(), svcGuardedClient(2*time.Second), srv.URL+"/v2/x/tags/list", nil, &v)
	if got := svcErrText(err); !strings.Contains(got, "nicht prüfbar (interne Registry)") {
		t.Errorf("Text: %q", got)
	}
}

func TestSvcRealmHostOK(t *testing.T) {
	for _, c := range []struct {
		reg, realm string
		ok         bool
	}{
		{"registry-1.docker.io", "auth.docker.io", true},
		{"ghcr.io", "ghcr.io", true},
		{"reg.intern", "auth.reg.intern", true},
		{"registry-1.docker.io", "evil.example", false},
		{"ghcr.io", "169.254.169.254", false},
		{"reg.intern", "reg.intern.evil.example", false},
	} {
		if got := svcRealmHostOK(c.reg, c.realm); got != c.ok {
			t.Errorf("%s → %s: %v", c.reg, c.realm, got)
		}
	}
}

func svcTestSource(srvURL string) *svcHTTPSource {
	return &svcHTTPSource{client: &http.Client{Timeout: 5 * time.Second}, test: true,
		regBase: func(string) string { return srvURL }, hubBase: srvURL, ghBase: srvURL}
}

func TestSvcOCITagsFollowLink(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("last") {
		case "":
			w.Header().Set("Link", `</v2/foo/bar/tags/list?last=b&n=1000>; rel="next"`)
			_, _ = w.Write([]byte(`{"tags":["1.0.0","1.1.0"]}`))
		case "b":
			_, _ = w.Write([]byte(`{"tags":["2.0.0"]}`))
		}
	}))
	defer srv.Close()
	tags, complete, err := svcTestSource(srv.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"})
	if err != nil || !complete || len(tags) != 3 {
		t.Errorf("zwei Seiten: %v %v %v", tags, complete, err)
	}
	// Link auf einen anderen Host wird nicht verfolgt
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<http://evil.example/x>; rel="next"`)
		_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
	}))
	defer srv2.Close()
	tags, complete, err = svcTestSource(srv2.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"})
	if err != nil || len(tags) != 1 || complete {
		t.Errorf("fremder Link: %v %v %v", tags, complete, err)
	}
	// Link mit Schemawechsel (http -> https) bei gleicher Authority: nicht verfolgt, nie „vollständig“
	var hits int
	srv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Link", `<https://`+r.Host+`/v2/foo/bar/tags/list?last=x>; rel="next"`)
		_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
	}))
	defer srv4.Close()
	tags, complete, err = svcTestSource(srv4.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"})
	if err != nil || complete || len(tags) != 1 || hits != 1 {
		t.Errorf("Schemawechsel: %v %v %v anfragen=%d", tags, complete, err, hits)
	}
	// Mit Bearer-Token: der Folgelink auf eine andere Adresse (Schema und Port) bekommt weder den Header noch eine Anfrage
	hits2 := 0
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits2++ }))
	defer second.Close()
	var first *httptest.Server
	first = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/token"):
			_, _ = w.Write([]byte(`{"token":"GEHEIM"}`))
		case r.Header.Get("Authorization") == "":
			w.Header().Set("Www-Authenticate", `Bearer realm="`+first.URL+`/token",service="x"`)
			w.WriteHeader(401)
		default:
			w.Header().Set("Link", `<`+second.URL+`/v2/foo/bar/tags/list?last=x>; rel="next"`)
			_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
		}
	}))
	defer first.Close()
	tags, complete, err = svcTestSource(first.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"})
	if err != nil || complete || len(tags) != 1 || hits2 != 0 {
		t.Errorf("Bearer und fremder Folgelink: %v %v %v zweite-anfragen=%d", tags, complete, err, hits2)
	}
	// Link auf anderen Port desselben Hosts: ebenfalls nicht verfolgt
	srv5 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<http://127.0.0.1:1/v2/foo/bar/tags/list?last=x>; rel="next"`)
		_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
	}))
	defer srv5.Close()
	if _, complete, _ = svcTestSource(srv5.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"}); complete {
		t.Error("anderer Port: darf nicht vollständig sein")
	}
	// Link auf einen anderen Repository-Pfad derselben Registry: nicht verfolgt
	srv6 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `</v2/anderes/repo/tags/list?last=x>; rel="next"`)
		_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
	}))
	defer srv6.Close()
	if _, complete, _ = svcTestSource(srv6.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"}); complete {
		t.Error("anderer Repository-Pfad: darf nicht vollständig sein")
	}
	// endlose Seiten: nach der Grenze „gekürzt“
	n := 0
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.Header().Set("Link", `</v2/foo/bar/tags/list?last=`+strconv.Itoa(n)+`>; rel="next"`)
		_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
	}))
	defer srv3.Close()
	_, complete, err = svcTestSource(srv3.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"})
	if err != nil || complete || n != svcOCIPages {
		t.Errorf("Seitengrenze: complete=%v n=%d err=%v", complete, n, err)
	}
}

func TestSvcHubTagsCompleteness(t *testing.T) {
	page := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page++
		next := `"` + srv.URL + `/next` + strconv.Itoa(page) + `"`
		body := `{"next":` + next + `,"results":[{"name":"9.9.` + strconv.Itoa(page) + `"}]}`
		if page == 2 {
			body = `{"next":` + next + `,"results":[{"name":"1.70.0"}]}`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	src := svcTestSource(srv.URL)
	src.test = true
	// Kein Frühabbruch: auch wenn der laufende Tag gefunden ist, wird bis zur Grenze gelesen – und ist sie erreicht,
	// gilt die Liste als unvollständig.
	tags, complete, err := src.hubTags(context.Background(), svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"})
	if err != nil || complete || len(tags) != svcHubPages || page != svcHubPages {
		t.Errorf("laufender Tag gefunden: %v %v %v seiten=%d", tags, complete, err, page)
	}
	// Ende der Liste vor der Grenze: vollständig
	n := 0
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		next := `""`
		if n < 3 {
			next = `"http://` + r.Host + `/n` + strconv.Itoa(n) + `"`
		}
		_, _ = w.Write([]byte(`{"next":` + next + `,"results":[{"name":"2.0.` + strconv.Itoa(n) + `"}]}`))
	}))
	defer srv2.Close()
	src2 := svcTestSource(srv2.URL)
	src2.test = true
	tags, complete, err = src2.hubTags(context.Background(), svcImageRef{"docker.io", "n8nio/n8n", "1.0.0"})
	if err != nil || !complete || len(tags) != 3 {
		t.Errorf("letzte Seite: %v %v %v", tags, complete, err)
	}
	// verworfener Folgelink (anderer Host): unvollständig, nie vollständig
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"next":"https://evil.example/x","results":[{"name":"2.0.0"}]}`))
	}))
	defer srv3.Close()
	src3 := svcTestSource(srv3.URL)
	src3.test = true
	if _, complete, err = src3.hubTags(context.Background(), svcImageRef{"docker.io", "n8nio/n8n", "1.0.0"}); err != nil || complete {
		t.Errorf("verworfener Link: complete=%v err=%v", complete, err)
	}
}

func TestSvcRedirectsStayOnHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"tags":["9.9.9"]}`)) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1)+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	if _, _, err := svcTestSource(srv.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"}); err == nil {
		t.Error("eine Weiterleitung auf einen anderen Host muss abgelehnt werden")
	}
}

func TestSvcGitHubRedirectOnlyToGitHubHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:1/x", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := svcTestSource(srv.URL).OllamaReleases(context.Background(), "amd64"); err == nil {
		t.Error("Weiterleitung der GitHub-Abfrage auf einen fremden Host muss abgelehnt werden")
	}
}

// GitHub: nur /releases/latest, eine Abfrage. Vorab- oder Entwurfsstand und ein fehlender Anhang sind „nicht sicher
// prüfbar“, nie „aktuell“.
func TestSvcReleasesLatestOnly(t *testing.T) {
	var paths []string
	body := `{"tag_name":"v0.6.0","assets":[{"name":"ollama-linux-amd64.tgz"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	rels, err := svcTestSource(srv.URL).OllamaReleases(context.Background(), "amd64")
	if err != nil || len(rels) != 1 || rels[0].Version != "0.6.0" || len(paths) != 1 || paths[0] != "/releases/latest" {
		t.Errorf("%v %v %v", rels, err, paths)
	}
	for name, b := range map[string]string{
		"Vorabstand":   `{"tag_name":"v0.6.0","prerelease":true,"assets":[{"name":"ollama-linux-amd64.tgz"}]}`,
		"Entwurf":      `{"tag_name":"v0.6.0","draft":true,"assets":[{"name":"ollama-linux-amd64.tgz"}]}`,
		"anderer Tag":  `{"tag_name":"nightly","assets":[{"name":"ollama-linux-amd64.tgz"}]}`,
		"fehlt Anhang": `{"tag_name":"v0.6.0","assets":[{"name":"ollama-linux-arm64.tgz"}]}`,
	} {
		body = b
		if rels, err := svcTestSource(srv.URL).OllamaReleases(context.Background(), "amd64"); err == nil || !strings.Contains(err.Error(), "nicht sicher prüfbar") {
			t.Errorf("%s: %v %v", name, rels, err)
		}
	}
}
