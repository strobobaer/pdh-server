package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/sshnode"
	"pdh/internal/integrations/cloudflare"
)

// SSH im Verbund, Etappe 3: je Zeile der Tabelle in Abschnitt 4 des Entwurfs ein Test, Cloudflare ist eine Attrappe.

type haAt struct {
	node string
	term uint64
	role string
	err  error
}

// sshDuo: Handler im Verbund; *haAt lässt sich während des Tests ändern.
func sshDuo(t *testing.T) (*Handler, *sshFakeCF, *sshNote, *time.Time, *haAt) {
	t.Helper()
	h, f, n, now := sshTestHandler(t)
	at := &haAt{node: "a", term: 5, role: "aktiv"}
	sshDuoOn(h, at)
	h.sshWatchOnce(context.Background()) // erste Übernahme: nachsehen
	return h, f, n, now, at
}

func sshDuoOn(h *Handler, at *haAt) {
	h.updateAgentToken = "agent-geheimnis"
	h.mlock.cluster = func() bool { return true }
	h.tunnelTokenFn = func(context.Context) (string, bool) { return "tok-1", true }
	h.sshConnectorHook = func(context.Context) (string, error) { return "c0", nil }
	h.netHAHook = func(context.Context) (haStatus, error) {
		st := haStatus{Configured: true, Mode: "duo"}
		st.Self = haNode{ID: at.node, Kind: "node", Term: at.term, Role: at.role, Version: "1.0.0", Commit: "c1", KeyFP: "k1"}
		other := "b"
		if at.node == "b" {
			other = "a"
		}
		st.Peers = []haNode{{ID: "z", Kind: "witness", Seen: true}, {ID: other, Kind: "node", Seen: true, Term: at.term, Role: "passiv", Version: "1.0.0", Commit: "c1", KeyFP: "k1", TunnelSum: tokenSum("tok-1")}}
		st.Access.Tunnel.Sum, st.Access.Tunnel.Installed, st.Access.Tunnel.Running = tokenSum("tok-1"), true, true
		return st, at.err
	}
}

func sshHook(h *Handler, why string, mod func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", sshnode.ClosePath+"?why="+why, nil)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set(sshnode.CloseHeader, sshnode.CloseSign("agent-geheimnis", why, time.Now()))
	if mod != nil {
		mod(r)
	}
	w := httptest.NewRecorder()
	h.SSHCloseHA(w, r)
	return w
}

// Zeile 1: geplanter Tausch – der Aktive schließt vor dem Abgeben, der Nachfolger findet nichts mehr.
func TestSSHSwapPlanned(t *testing.T) {
	h, f, n, _, at := sshDuo(t)
	sshOn(t, h, nil)
	if sv := h.sshLoad(context.Background()); sv.Binding() != "a:5" {
		t.Fatalf("Bindung %q", sv.Binding())
	}
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	sshWantGone(t, f, "vor dem Abgeben")
	if !strings.Contains(n.all(), "Rollentausch") {
		t.Fatalf("Nachricht: %s", n.all())
	}
	// gerade abgegeben: kein neues Freischalten
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshEnableIn{Host: "ssh.firma.de", Emails: "admin@firma.de"}); err == nil {
		t.Fatal("während der Abgabe freigeschaltet")
	}
	before := n.all()
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(context.Background())
	if n.all() != before {
		t.Fatalf("zweite Nachricht: %s", n.all())
	}
	out := sshCard(h)
	if !strings.Contains(out, "geschlossen wegen Rollentausch") || strings.Contains(out, "OFFEN") {
		t.Fatalf("Karte:\n%s", out)
	}
}

// Zeile 1: Cloudflare antwortet beim Abgeben nicht – Fehler ohne Aufhalten, der Neue schließt.
func TestSSHSwapPlannedCloudflareDown(t *testing.T) {
	h, f, _, _, at := sshDuo(t)
	sshOn(t, h, nil)
	f.fail["PUT tunnel"] = true
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 502 {
		t.Fatal(w.Code)
	}
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	delete(f.fail, "PUT tunnel")
	if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	sshWantGone(t, f, "nach der Übernahme")
	if sv := h.sshLoad(context.Background()); sv.Active() || sv.Closing != "" {
		t.Fatalf("%+v", sv)
	}
}

// Zeile 2: harter Ausfall – der Neue schließt bei der Übernahme (Aufruf vor dem Tunnelstart bzw. erster Lauf).
func TestSSHSwapHardFailure(t *testing.T) {
	for _, way := range []string{"Aufruf", "Lauf"} {
		h, f, n, _, at := sshDuo(t)
		sshOn(t, h, nil)
		*at = haAt{node: "b", term: 6, role: "aktiv"}
		if way == "Aufruf" {
			if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 204 {
				t.Fatal(w.Code, w.Body)
			}
		} else {
			h.sshWatchOnce(context.Background())
		}
		sshWantGone(t, f, way)
		if h.sshLoad(context.Background()).Active() || !strings.Contains(n.all(), "Rollentausch") {
			t.Fatalf("%s: %s", way, n.all())
		}
	}
	// Im Verbund läuft der erste Lauf sofort, nicht erst nach 30 s.
	h, f, _, _, at := sshDuo(t)
	sshOn(t, h, nil)
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	ctx, cancel := context.WithCancel(context.Background())
	h.StartSSHWatch(ctx)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && h.sshLoad(ctx).Active(); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	sshMu.Lock()
	sshMu.Unlock() //nolint:staticcheck // auf das Ende des Laufs warten
	sshWantGone(t, f, "sofortiger Lauf")
}

// Zeile 3: Die Datenbank kannte die Freischaltung nicht mehr – bei Cloudflare gefunden, Fremdes bleibt.
func TestSSHSwapDatabaseLagged(t *testing.T) {
	h, f, n, _, at := sshDuo(t)
	sshOn(t, h, nil)
	h.memSettings.mu.Lock()
	h.memSettings.m = map[string]string{}
	h.memSettings.mu.Unlock()
	f.mu.Lock()
	catch := f.ingress[len(f.ingress)-1]
	f.ingress = append(f.ingress[:len(f.ingress)-1:len(f.ingress)-1],
		cloudflare.Ingress{Hostname: "pdh.firma.de", Service: "http://localhost:8090"},
		cloudflare.Ingress{Hostname: "eigen.firma.de", Service: "ssh://10.0.0.5:22"}, catch)
	f.records = append(f.records,
		cloudflare.Record{ID: "r1", Type: "CNAME", Name: "pdh.firma.de", Content: "tun1.cfargotunnel.com"},
		cloudflare.Record{ID: "r2", Type: "CNAME", Name: "eigen.firma.de", Content: "tun1.cfargotunnel.com", Comment: "von Hand"},
		// zweites PDH derselben Domain mit eigenem Tunnel
		cloudflare.Record{ID: "r3", Type: "CNAME", Name: "ssh2.firma.de", Content: "tun9.cfargotunnel.com", Comment: sshDNSComment})
	f.apps = append(f.apps,
		cloudflare.AccessApp{ID: "x1", Name: "Meine", Domain: "eigen.firma.de", Type: "self_hosted"},
		cloudflare.AccessApp{ID: "x2", Name: sshAppName("ssh2.firma.de"), Domain: "ssh2.firma.de", Type: "self_hosted"})
	f.mu.Unlock()
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(context.Background())
	f.mu.Lock()
	var left []string
	for _, x := range f.ingress {
		left = append(left, x.Hostname)
	}
	for _, x := range f.records {
		left = append(left, x.ID)
	}
	for _, x := range f.apps {
		left = append(left, x.ID)
	}
	f.mu.Unlock()
	if got := strings.Join(left, ","); got != "pdh.firma.de,eigen.firma.de,,r1,r2,r3,x1,x2" {
		t.Fatalf("übrig: %s", got)
	}
	if !strings.Contains(n.all(), "bei Cloudflare gefunden") {
		t.Fatalf("Nachricht: %s", n.all())
	}
}

// Zeile 4: Cloudflare antwortet nicht – „wird noch geschlossen“, nie „offen“, jede Minute wieder, kein Freischalten.
func TestSSHSwapCloudflareUnreachable(t *testing.T) {
	h, f, n, now, at := sshDuo(t)
	sshOn(t, h, nil)
	real := h.sshCFHook
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	h.sshCFHook = func(context.Context) (*cfAccess, error) {
		c := cloudflare.New("geheim-token")
		c.Base = dead.URL
		return &cfAccess{client: c, zone: "firma.de", account: "acc1", tunnel: "tun1"}, nil
	}
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	for range 3 {
		h.sshWatchOnce(context.Background())
		*now = now.Add(time.Minute)
	}
	if h.sshWatchWait() != time.Minute {
		t.Fatalf("Wiederholung nach %v", h.sshWatchWait())
	}
	if w := h.sshWarnGet(); !strings.Contains(w, "noch geschlossen") || strings.Contains(w, "offen") {
		t.Fatalf("Warnung %q", w)
	}
	if out := sshCard(h); !strings.Contains(out, "wird noch geschlossen") || strings.Contains(out, "OFFEN") || strings.Contains(out, "geheim-token") {
		t.Fatalf("Karte:\n%s", out)
	}
	if c := strings.Count(n.all(), "wird noch geschlossen"); c != 1 {
		t.Fatalf("%d Meldungen (stündlich gedrosselt):\n%s", c, n.all())
	}
	h.sshCFHook = real
	posts := f.count("POST")
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshEnableIn{Host: "ssh2.firma.de", Emails: "admin@firma.de"}); err == nil || f.count("POST") != posts {
		t.Fatalf("vor dem Schließen freigeschaltet: %v", err)
	}
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "sobald Cloudflare antwortet")
	if h.sshWatchWait() != sshWatchEvery || h.sshWarnGet() != "" {
		t.Fatalf("%v %q", h.sshWatchWait(), h.sshWarnGet())
	}
	h.sshGiveUntil.Store(0)
	sshOn(t, h, nil) // jetzt wieder möglich
}

// Zeilen 5 und 6: aktiver Server hart aus, später wieder an und zurückgetauscht – der Zugang bleibt zu.
func TestSSHSwapOldServerReturns(t *testing.T) {
	old, f, _, _, atOld := sshDuo(t)
	sshOn(t, old, nil)
	// der Nachfolger mit eigener (nachgezogener) Datenbank und demselben Cloudflare-Konto
	neu, _, _, _ := sshTestHandler(t)
	neu.sshCFHook = old.sshCFHook
	atNeu := &haAt{node: "b", term: 6, role: "aktiv"}
	sshDuoOn(neu, atNeu)
	old.memSettings.mu.Lock()
	cp := map[string]string{}
	for k, v := range old.memSettings.m {
		cp[k] = v
	}
	old.memSettings.mu.Unlock()
	neu.memSettings.m = cp
	neu.sshWatchOnce(context.Background())
	sshWantGone(t, f, "Übernahme")
	posts := f.count("POST") + f.count("PUT")
	// Der Alte kommt mit altem Stand zurück: noch für aktiv gehalten, unsicher oder passiv – er legt nichts an.
	for _, st := range []haAt{{"a", 5, "aktiv", nil}, {"a", 5, "", nil}, {"a", 5, "", errors.New("startet")}, {"a", 6, "passiv", nil}} {
		*atOld = st
		old.sshWatchOnce(context.Background())
	}
	if f.count("POST")+f.count("PUT") != posts {
		t.Fatal("Hintergrundlauf hat etwas angelegt")
	}
	// zurückgetauscht mit seinem alten gespeicherten Stand
	*atOld = haAt{node: "a", term: 7, role: "aktiv"}
	old.memSettings.m = cpMap(cp)
	if w := sshHook(old, sshnode.CloseTake, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	sshWantGone(t, f, "Rücktausch")
	if sv := old.sshLoad(context.Background()); sv.Active() || f.count("POST")+f.count("PUT") != posts {
		t.Fatalf("%+v", sv)
	}
}

func cpMap(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Neustart ohne Rollentausch ändert nichts.
func TestSSHRestartKeepsOpen(t *testing.T) {
	h, f, _, _, _ := sshDuo(t)
	sshOn(t, h, nil)
	h.sshHAUnread, h.sshUnread = 0, 0
	h.sshWatchOnce(context.Background())
	if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if f.count("DELETE") != 0 || !h.sshLoad(context.Background()).Open() {
		t.Fatal("Zugang ohne Rollentausch geschlossen")
	}
}

func TestSSHClusterEnableRules(t *testing.T) {
	in := sshEnableIn{Host: "ssh.firma.de", Emails: "admin@firma.de", Duration: "1h", ConfirmCluster: true, Verify: func() error { return nil }}
	try := func(h *Handler, in sshEnableIn) error {
		_, err := h.sshEnable(context.Background(), "a1", "x", in)
		return err
	}
	h, f, _, _, at := sshDuo(t)
	inf := in
	inf.Duration, inf.ConfirmUnlimited = sshUnlimited, true
	if try(h, inf) == nil {
		t.Fatal("ohne Frist im Verbund")
	}
	for _, st := range []haAt{{"", 5, "aktiv", nil}, {"a", 0, "aktiv", nil}, {"a", 5, "passiv", nil}, {"a", 5, "abgeschaltet", nil}, {"a", 5, "aktiv", errors.New("weg")}, {"a", 6, "aktiv", nil}} {
		*at = st
		if try(h, in) == nil {
			t.Fatalf("freigeschaltet bei %+v", st)
		}
	}
	if f.count("POST") != 0 {
		t.Fatal("bei Cloudflare angelegt")
	}
	// Rolle wechselt während des Freischaltens: zurücknehmen
	*at = haAt{node: "a", term: 5, role: "aktiv"}
	f.hook = func(k string) {
		if k == "POST dns" {
			at.role = "passiv"
		}
	}
	if err := try(h, in); err == nil {
		t.Fatal("trotz Rollenverlust offen")
	}
	f.hook = nil
	sshWantGone(t, f, "Rollenverlust")
}

func TestSSHCloseHookGuard(t *testing.T) {
	h, f, _, _, _ := sshDuo(t)
	sshOn(t, h, nil)
	for name, mod := range map[string]func(*http.Request){
		"fremde Adresse":  func(r *http.Request) { r.RemoteAddr = "192.0.2.7:1" },
		"über Cloudflare": func(r *http.Request) { r.Header.Set("CF-Connecting-IP", "192.0.2.7") },
		"weitergeleitet":  func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.7") },
		"ohne Nachweis":   func(r *http.Request) { r.Header.Del(sshnode.CloseHeader) },
		"falscher Zweck": func(r *http.Request) {
			r.Header.Set(sshnode.CloseHeader, sshnode.CloseSign("agent-geheimnis", sshnode.CloseTake, time.Now()))
		},
		"falsches Geheimnis": func(r *http.Request) {
			r.Header.Set(sshnode.CloseHeader, sshnode.CloseSign("x", sshnode.CloseGive, time.Now()))
		},
	} {
		if w := sshHook(h, sshnode.CloseGive, mod); w.Code != 404 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if f.count("DELETE") != 0 {
		t.Fatal("geschlossen ohne Nachweis")
	}
	// am Spiegel: noch nicht bereit
	h.SetMirror(MirrorInfo{On: true})
	if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 503 {
		t.Fatal(w.Code)
	}
	h.SetMirror(MirrorInfo{})
	// ein anderer Lauf hält die Sperre: endet mit der Frist
	sshMu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	w := sshHook(h, sshnode.CloseGive, func(r *http.Request) { *r = *r.WithContext(ctx) })
	sshMu.Unlock()
	if w.Code != 503 || time.Since(start) > 3*time.Second {
		t.Fatal(w.Code, time.Since(start))
	}
}

// Ohne eingerichtetes Cloudflare kein Alarm nach einer Übernahme; ohne Access-Rechte auch nicht.
func TestSSHSwapWithoutCloudflare(t *testing.T) {
	h, _, n, _ := sshTestHandler(t)
	at := &haAt{node: "a", term: 5, role: "aktiv"}
	sshDuoOn(h, at)
	h.sshCFHook = func(context.Context) (*cfAccess, error) { return nil, cfNotSetUp("kein Token") }
	h.sshWatchOnce(context.Background())
	if h.sshWarnGet() != "" || n.all() != "" || h.sshWatchWait() != sshWatchEvery || h.sshGet(context.Background(), sshKeySwept) != "a:5" {
		t.Fatalf("%q %q", h.sshWarnGet(), n.all())
	}
	h, f, n, _ := sshTestHandler(t)
	f.authApps = true
	sshDuoOn(h, at)
	h.sshWatchOnce(context.Background())
	if h.sshWarnGet() != "" || n.all() != "" || h.sshGet(context.Background(), sshKeySwept) != "a:5" {
		t.Fatalf("%q %q", h.sshWarnGet(), n.all())
	}
}

// „Ausschalten“ wiederholt das ausstehende Schließen sofort.
func TestSSHSwapButtonRetries(t *testing.T) {
	h, f, _, _, at := sshDuo(t)
	sshOn(t, h, nil)
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	f.fail["DELETE dns"] = true
	h.sshWatchOnce(context.Background())
	if out := sshCard(h); !strings.Contains(out, `data-ssh-id="disable"`) {
		t.Fatalf("kein Knopf:\n%s", out)
	}
	delete(f.fail, "DELETE dns")
	sshOff(h)
	sshWantGone(t, f, "Knopf")
	if sv := h.sshLoad(context.Background()); sv.Closing != "" || sv.Active() {
		t.Fatalf("%+v", sv)
	}
}

// Beide Aufrufe von pdh-ha scheitern, der Tunnel läuft trotzdem: Die Karte sagt es, der minütliche Lauf schließt.
func TestSSHSwapBothClosesFail(t *testing.T) {
	h, f, _, now, at := sshDuo(t)
	sshOn(t, h, nil)
	f.fail["PUT tunnel"], f.fail["DELETE dns"] = true, true
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 502 {
		t.Fatal(w.Code)
	}
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 502 {
		t.Fatal(w.Code)
	}
	select {
	case <-h.sshKickChan():
	default:
		t.Fatal("Lauf nicht angestoßen")
	}
	for range 3 {
		if h.sshWatchWait() != time.Minute {
			t.Fatalf("Wiederholung nach %v", h.sshWatchWait())
		}
		if out := sshCard(h); !strings.Contains(out, "wird noch geschlossen") || strings.Contains(out, "OFFEN") {
			t.Fatalf("Karte:\n%s", out)
		}
		*now = now.Add(time.Minute)
		h.sshWatchOnce(context.Background())
	}
	delete(f.fail, "PUT tunnel")
	delete(f.fail, "DELETE dns")
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "minütlicher Lauf")
	if h.sshWatchWait() != sshWatchEvery || strings.Contains(sshCard(h), "wird noch geschlossen") {
		t.Fatal("nach dem Schließen noch gemeldet")
	}
}

// Ein Fehler beim Zugang zu Cloudflare (nicht: „nicht eingerichtet“) heißt nicht „nachgesehen“.
func TestSSHSweepAccessError(t *testing.T) {
	h, f, _, _, at := sshDuo(t)
	sshOn(t, h, nil)
	h.memSettings.mu.Lock()
	h.memSettings.m = map[string]string{} // die Datenbank kannte den Zugang nicht mehr
	h.memSettings.mu.Unlock()
	real := h.sshCFHook
	h.sshCFHook = func(context.Context) (*cfAccess, error) { return nil, errors.New("Einstellungen nicht lesbar") }
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(context.Background())
	if h.sshGet(context.Background(), sshKeySwept) == "b:6" || h.sshWatchWait() != time.Minute {
		t.Fatal("Amtszeit gilt trotz Fehler als nachgesehen")
	}
	if out := sshCard(h); !strings.Contains(out, "noch nicht nachgesehen") {
		t.Fatalf("Karte:\n%s", out)
	}
	h.sshCFHook = real
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "sobald lesbar")
	if h.sshGet(context.Background(), sshKeySwept) != "b:6" {
		t.Fatal("nicht nachgesehen")
	}
}

// Nur eindeutig vom PDH Angelegtes wird entfernt; Unklares bleibt ganz stehen und wird rot gemeldet.
func TestSSHSweepOnlyOwn(t *testing.T) {
	const host = "ssh.firma.de"
	mark := cloudflare.Record{ID: "r1", Type: "CNAME", Name: host, Content: "tun1.cfargotunnel.com", Comment: sshDNSComment}
	bare := mark
	bare.Comment = ""
	away := cloudflare.Record{ID: "r2", Type: "A", Name: host, Content: "192.0.2.1"}
	own := cloudflare.AccessApp{ID: "x1", Name: sshAppName(host), Domain: host, Type: "self_hosted", AUD: "aud-x1"}
	twin := own
	twin.ID, twin.AUD = "x2", "aud-x2"
	rule := cloudflare.Ingress{Hostname: host, Service: "ssh://127.0.0.1:22", OriginRequest: cloudflare.AccessOrigin("firma", "aud-x1")}
	hand := cloudflare.Ingress{Hostname: host, Service: "ssh://127.0.0.1:22"}
	other := cloudflare.AccessApp{ID: "x9", Name: sshAppName("ssh.andere.de"), Domain: "ssh.andere.de", Type: "self_hosted"}
	far := cloudflare.Ingress{Hostname: host, Service: "ssh://10.0.0.5:22"}
	for name, c := range map[string]struct {
		recs []cloudflare.Record
		apps []cloudflare.AccessApp
		in   []cloudflare.Ingress
		gone bool
		rest bool
		left string // übrig, wenn nur ein Teil belegt ist
	}{
		"alles vom PDH":                {[]cloudflare.Record{mark}, []cloudflare.AccessApp{own}, []cloudflare.Ingress{rule}, true, false, ""},
		"nur noch der DNS-Name":        {[]cloudflare.Record{mark}, nil, nil, true, false, ""},
		"Anwendung anderer Domain":     {nil, []cloudflare.AccessApp{other}, nil, false, false, ""},
		"nur die Anwendung":            {nil, []cloudflare.AccessApp{own}, nil, false, true, ""},
		"Anwendung und Ziel ohne DNS":  {nil, []cloudflare.AccessApp{own}, []cloudflare.Ingress{rule}, false, true, ""},
		"DNS ohne Vermerk":             {[]cloudflare.Record{bare}, []cloudflare.AccessApp{own}, []cloudflare.Ingress{rule}, false, true, ""},
		"mit und ohne Vermerk":         {[]cloudflare.Record{mark, bare}, []cloudflare.AccessApp{own}, []cloudflare.Ingress{rule}, false, true, ""},
		"zusätzlich fremder Eintrag":   {[]cloudflare.Record{mark, away}, []cloudflare.AccessApp{own}, []cloudflare.Ingress{rule}, false, true, ""},
		"Ziel auf einem anderen Gerät": {[]cloudflare.Record{mark}, []cloudflare.AccessApp{own}, []cloudflare.Ingress{far}, false, true, ""},
		"nur das Ziel":                 {nil, nil, []cloudflare.Ingress{hand}, false, true, ""},
		"DNS ohne Vermerk, nur Ziel":   {[]cloudflare.Record{bare}, nil, []cloudflare.Ingress{hand}, false, true, ""},
		// Eigentum je Ressource: Belegt ist nur der DNS-Name.
		"Ziel nicht belegt":             {[]cloudflare.Record{mark}, []cloudflare.AccessApp{own}, []cloudflare.Ingress{hand}, false, true, "x1 ssh"},
		"Anwendung nur gleichen Namens": {[]cloudflare.Record{mark}, []cloudflare.AccessApp{own}, nil, false, true, "x1"},
		"zweite Anwendung":              {[]cloudflare.Record{mark}, []cloudflare.AccessApp{own, twin}, []cloudflare.Ingress{rule}, false, true, "x2"},
	} {
		t.Run(name, func(t *testing.T) {
			h, f, n, _, at := sshDuo(t)
			f.mu.Lock()
			f.records, f.apps, f.ingress = slices.Clone(c.recs), slices.Clone(c.apps), slices.Clone(c.in)
			f.mu.Unlock()
			before := len(c.recs) + len(c.apps) + len(c.in)
			*at = haAt{node: "b", term: 6, role: "aktiv"}
			h.sshWatchOnce(context.Background())
			a, r, i := f.state()
			if c.left != "" {
				var left []string
				for _, x := range f.apps {
					left = append(left, x.ID)
				}
				if i > 0 {
					left = append(left, "ssh")
				}
				if got := strings.Join(left, " "); got != c.left || r != 0 {
					t.Fatalf("übrig: %q, DNS %d", got, r)
				}
			} else if c.gone && a+r+i != 0 || !c.gone && a+r+i != before {
				t.Fatalf("übrig: Access %d, DNS %d, Tunnel %d (%v)", a, r, i, f.calls)
			}
			out := sshCard(h)
			if got := strings.Contains(out, "nicht eindeutig dem PDH zuordnen") && strings.Contains(out, "ssh-l-err"); got != c.rest {
				t.Fatalf("rote Meldung %v:\n%s", got, out)
			}
			if strings.Contains(out, "geschlossen wegen Rollentausch") == c.rest && (c.gone || c.rest) {
				t.Fatalf("„geschlossen“ trotz Rest %v:\n%s", c.rest, out)
			}
			if !c.rest {
				return
			}
			if !strings.Contains(h.sshWarnGet(), host) || !strings.Contains(n.all(), host) {
				t.Fatalf("Statusleiste %q, Nachricht %q", h.sshWarnGet(), n.all())
			}
			// von Hand aufgeräumt: der nächste Lauf nimmt die Meldung weg
			f.mu.Lock()
			f.records, f.apps, f.ingress = nil, nil, nil
			f.mu.Unlock()
			h.sshWatchOnce(context.Background())
			if strings.Contains(sshCard(h), "nicht eindeutig dem PDH zuordnen") || h.sshWarnGet() != "" {
				t.Fatal("Meldung bleibt stehen")
			}
		})
	}
}

// Bleibt nach dem Entfernen von Ziel und Name nur die Anwendung übrig, räumt der nächste Lauf auch sie weg.
func TestSSHSweepResumesAfterFailure(t *testing.T) {
	h, f, _, _, at := sshDuo(t)
	sshOn(t, h, nil)
	h.memSettings.mu.Lock()
	h.memSettings.m = map[string]string{}
	h.memSettings.mu.Unlock()
	f.fail["DELETE app"] = true
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(context.Background())
	if a, r, i := f.state(); a != 1 || r+i != 0 {
		t.Fatal(a, r, i)
	}
	delete(f.fail, "DELETE app")
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "zweiter Lauf")
	if sv := h.sshLoad(context.Background()); sv.Active() || sv.Closing != "" || h.sshWarnGet() != "" {
		t.Fatalf("%+v", sv)
	}
}

// Die Abgabe beginnt, während eine Freischaltung läuft: Sie bricht ab und räumt selbst auf, auch wenn der Aufruf von
// pdh-ha die Sperre nicht rechtzeitig bekommt.
func TestSSHGiveDuringEnable(t *testing.T) {
	for _, step := range []string{"POST app", "PUT tunnel", "POST dns", "GET apps"} {
		h, f, _, _, _ := sshDuo(t)
		fired := false
		code := 0
		f.hook = func(k string) {
			if k != step || fired {
				return
			}
			fired = true
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			code = sshHook(h, sshnode.CloseGive, func(r *http.Request) { *r = *r.WithContext(ctx) }).Code
		}
		_, err := h.sshEnable(context.Background(), "a1", "x", sshEnableIn{Host: "ssh.firma.de", Emails: "admin@firma.de", Duration: "1h", ConfirmCluster: true, Verify: func() error { return nil }})
		f.mu.Lock()
		f.hook = nil
		f.mu.Unlock()
		if err == nil || !fired || code != 503 {
			t.Fatalf("%s: %v, Aufruf %d", step, err, code)
		}
		sshWantGone(t, f, step)
		if sv := h.sshLoad(context.Background()); sv.Active() {
			t.Fatalf("%s: %+v", step, sv)
		}
	}
}

type slowTrip struct{ wait time.Duration }

func (s slowTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	time.Sleep(s.wait)
	return http.DefaultTransport.RoundTrip(r)
}

// Langsames Cloudflare (zusammen länger als die Frist zum Speichern): „geschlossen“ wird trotzdem gespeichert.
func TestSSHSwapSlowCloudflare(t *testing.T) {
	for _, known := range []bool{true, false} {
		h, f, n, _, at := sshDuo(t)
		sshOn(t, h, nil)
		if !known { // die Datenbank kannte den Zugang nicht mehr
			h.memSettings.mu.Lock()
			h.memSettings.m = map[string]string{}
			h.memSettings.mu.Unlock()
		}
		old := sshSaveWait
		sshSaveWait = 150 * time.Millisecond // statt 10 s; je Aufruf 40 ms statt 2,6 s
		real := h.sshCFHook
		h.sshCFHook = func(ctx context.Context) (*cfAccess, error) {
			a, err := real(ctx)
			if err == nil {
				a.client.HTTP = &http.Client{Transport: slowTrip{40 * time.Millisecond}}
			}
			return a, err
		}
		*at = haAt{node: "b", term: 6, role: "aktiv"}
		h.sshWatchOnce(context.Background())
		sshSaveWait = old
		sshWantGone(t, f, "langsam")
		ctx := context.Background()
		if sv := h.sshLoad(ctx); sv.Active() || sv.Closing != "" || h.sshGet(ctx, sshKeySwept) != "b:6" || h.sshGet(ctx, sshKeyClosedAt) == "" {
			t.Fatalf("bekannt=%v: nicht gespeichert: %+v", known, sv)
		}
		if h.sshWarnGet() != "" || h.sshWatchWait() != sshWatchEvery || strings.Contains(n.all(), "wird noch geschlossen") {
			t.Fatalf("bekannt=%v: Anzeige hängt: %q %s", known, h.sshWarnGet(), n.all())
		}
	}
}

// sshPlant legt bei der Attrappe einen vollständigen Zugang des PDH unter diesem Namen an.
func sshPlant(f *sshFakeCF, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, cloudflare.Record{ID: "r-" + name, Type: "CNAME", Name: name, Content: "tun1.cfargotunnel.com", Comment: sshDNSComment})
	f.apps = append(f.apps, cloudflare.AccessApp{ID: "x-" + name, AUD: "aud-" + name, Name: sshAppName(name), Domain: name, Type: "self_hosted"})
	f.ingress = append([]cloudflare.Ingress{{Hostname: name, Service: "ssh://127.0.0.1:22", OriginRequest: cloudflare.AccessOrigin("firma", "aud-"+name)}}, f.ingress...)
}

// Zwei gefundene Zugänge, beim ersten bleibt etwas stehen: Der Merker dafür darf nicht vom zweiten überschrieben werden.
func TestSSHSweepTwoHosts(t *testing.T) {
	h, f, _, _, at := sshDuo(t)
	sshPlant(f, "a.firma.de")
	sshPlant(f, "b.firma.de")
	f.fail["DELETE app"] = true
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(context.Background())
	if sv := h.sshLoad(context.Background()); sv.MadeHost != "a.firma.de" || !sv.AppMade || sv.Closing == "" {
		t.Fatalf("Merker für den ersten Namen verloren: %+v", sv)
	}
	if h.sshGet(context.Background(), sshKeySwept) == "b:6" {
		t.Fatal("trotz Fehler nachgesehen")
	}
	delete(f.fail, "DELETE app")
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "zweiter Lauf")
	if sv := h.sshLoad(context.Background()); sv.Active() || sv.Closing != "" || h.sshWarnGet() != "" {
		t.Fatalf("%+v", sv)
	}
}

// Abgabe: Ein Lesefehler heißt nicht „nichts offen“.
func TestSSHGiveReadError(t *testing.T) {
	h, f, _, _, _ := sshDuo(t)
	sshOn(t, h, nil)
	h.memSettings.mu.Lock()
	keep := h.memSettings.m
	h.memSettings.m = map[string]string{} // so liest sshLoad, wenn die Datenbank nicht antwortet
	h.memSettings.mu.Unlock()
	h.sshGetHook = func(string) error { return errors.New("Datenbank antwortet nicht") }
	for _, why := range []string{sshnode.CloseGive, sshnode.CloseTake} {
		if w := sshHook(h, why, nil); w.Code != 503 || strings.Contains(w.Body.String(), "Datenbank antwortet nicht") {
			t.Fatalf("%s: %d %s", why, w.Code, w.Body)
		}
	}
	h.sshGetHook = nil
	h.memSettings.mu.Lock()
	h.memSettings.m = keep
	h.memSettings.mu.Unlock()
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 204 || w.Header().Get(sshnode.CloseReply) == "" {
		t.Fatal(w.Code)
	}
	sshWantGone(t, f, "sobald lesbar")
	if w := sshHook(h, sshnode.CloseGive, func(r *http.Request) { r.Header.Del(sshnode.CloseHeader) }); w.Header().Get(sshnode.CloseReply) != "" {
		t.Fatal("Kennzeichen ohne Nachweis")
	}
}

// Ein gemeldeter Rest wird eindeutig (z. B. der fremde Eintrag ist weg): Er wird geschlossen, nicht still vergessen.
func TestSSHRestBecomesOwn(t *testing.T) {
	rest := func(t *testing.T) (*Handler, *sshFakeCF, *sshNote, *haAt) {
		h, f, n, _, at := sshDuo(t)
		sshPlant(f, "alt.firma.de")
		f.records = append(f.records, cloudflare.Record{ID: "r9", Type: "A", Name: "alt.firma.de", Content: "192.0.2.1"})
		*at = haAt{node: "b", term: 6, role: "aktiv"}
		h.sshWatchOnce(context.Background())
		if h.sshLoad(context.Background()).Rest != "alt.firma.de" {
			t.Fatal("kein Rest gemeldet")
		}
		return h, f, n, at
	}
	clean := func(f *sshFakeCF) {
		f.mu.Lock()
		f.records = slices.DeleteFunc(f.records, func(r cloudflare.Record) bool { return r.ID == "r9" })
		f.mu.Unlock()
	}
	h, f, n, _ := rest(t)
	clean(f)
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "eindeutig geworden")
	if h.sshWarnGet() != "" || !strings.Contains(n.all(), "gefunden und entfernt") {
		t.Fatalf("%q %s", h.sshWarnGet(), n.all())
	}
	// Bereinigung scheitert: weiter gemeldet und wiederholt
	h, f, _, _ = rest(t)
	clean(f)
	f.fail["PUT tunnel"] = true
	h.sshWatchOnce(context.Background())
	if h.sshWarnGet() == "" || h.sshWatchWait() != time.Minute {
		t.Fatal("Fehler beim Bereinigen nicht gemeldet")
	}
	delete(f.fail, "PUT tunnel")
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "Wiederholung")
	// Ein anderer Zugang ist gerade offen: Er bleibt offen, der Rest bleibt gemeldet, bis Platz ist.
	// (Mit dem unklaren Ziel ließe er sich nicht mehr öffnen, deshalb entsteht der Rest hier danach.)
	h, f, _, _, _ = sshDuo(t)
	sshOn(t, h, nil)
	sshPlant(f, "alt.firma.de")
	_ = h.sshSet(context.Background(), sshKeyRest, "alt.firma.de")
	h.sshWatchOnce(context.Background())
	if sv := h.sshLoad(context.Background()); !sv.Open() || sv.MadeHost != "ssh.firma.de" || sv.Rest != "alt.firma.de" {
		t.Fatalf("%+v", sv)
	}
	sshOff(h)
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "nach dem Ausschalten")
	// Rolle unsicher: nur melden
	h, f, _, at := rest(t)
	clean(f)
	at.role = "passiv"
	h.sshWatchOnce(context.Background())
	if f.count("DELETE") != 0 || h.sshLoad(context.Background()).Rest == "" {
		t.Fatal("ohne sichere Rolle gelöscht oder vergessen")
	}
}
