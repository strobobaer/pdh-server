package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/inet"
)

// inetHAView: beide Server da, aktiv ist dieser.
func inetHAView(self, peer string) *inet.ClusterView {
	return &inet.ClusterView{Active: true, SelfID: "server-eins", PeerID: "server-zwei", PeerSeen: true, Witness: "zeuge",
		Self: &inet.NodeInfo{Key: self, Certs: 1}, Peer: &inet.NodeInfo{Key: peer, Proxy: "http://proxy.example:3128"}}
}

func clusterEnv(t *testing.T, v *inet.ClusterView) *inetWebFix {
	f := inetWebEnv(t)
	f.st.Cluster, f.st.HA = true, v
	f.pwOK = true
	return f
}

// Beide Server zeigen ihre Ziele in derselben Reihenfolge, gleich wie der Agent antwortet und wie die Quellenlisten sortiert sind.
func TestInternetRowsSameOrder(t *testing.T) {
	apt := func(h string) inet.Target {
		return inet.Target{Key: "apt:https:" + h + ":443", Host: h, Purpose: "Betriebssystem-Updates"}
	}
	base := inet.Targets()
	res := []inet.Result{{Key: "apt:https:b.example:443"}, {Key: "apt:https:a.example:443"}}
	for _, x := range base {
		res = append(res, inet.Result{Key: x.Key, State: inet.StateOK})
	}
	hosts := func(rows []inetRow) (out []string) {
		for _, r := range rows {
			out = append(out, r.Host)
		}
		return out
	}
	own := hosts(inetRows("de", append([]inet.Target{apt("b.example"), apt("a.example")}, base...), res))
	slices.Reverse(res)
	peer := hosts(inetPeerRows("de", append([]inet.Target{apt("a.example"), apt("c.example")}, base...), res))
	if len(own) != len(res) || !slices.Equal(own, peer) || slices.Index(own, "a.example") > slices.Index(own, "b.example") {
		t.Errorf("Reihenfolge:\n%v\n%v", own, peer)
	}
	if p := (inetRow{Host: "registry-1.docker.io"}).HostParts(); !slices.Equal(p, []string{"registry-1.", "docker.", "io"}) {
		t.Errorf("Umbruchstellen: %q", p)
	}
}

func panel(f *inetWebFix) string {
	return f.doAt(f.h.InternetPanelWeb, http.MethodGet, inetURL, users.RoleAdmin, nil).Body.String()
}

func TestInternetClusterCard(t *testing.T) {
	const form, sync = `hx-post="/admin/server-config/internet/check"`, `hx-post="/admin/server-config/internet/sync"`
	job := func(phase string, more ...func(*inet.Job)) *inet.ClusterView {
		v := inetHAView("a", "a")
		v.Job = &inet.Job{ID: "j1", Phase: phase, Changed: time.Now()}
		for _, m := range more {
			m(v.Job)
		}
		return v
	}
	msg := func(s string) func(*inet.Job) { return func(j *inet.Job) { j.Msg = s } }
	for name, c := range map[string]struct {
		v         *inet.ClusterView
		want, not []string
	}{
		"gleich":     {inetHAView("a", "a"), []string{"Beide Server haben denselben Stand", "server-zwei (passiv)", form, "PDH_HA_AUTOUPDATE=0"}, []string{sync, "every 3s"}},
		"abweichend": {inetHAView("a", inet.KeyEmpty), []string{"Partner abweichend", form, sync, "1 Stammzertifikat, kein Proxy", "Proxy: http://proxy.example:3128"}, []string{"every 3s"}},
		"nur hinterlegt": {func() *inet.ClusterView { v := inetHAView("a", "a"); v.Peer.Loose = true; return v }(), []string{"im System nicht vollständig eingetragen", "Partner abweichend", sync}, nil},
		"nach Ausfall": {job(inet.JobDone, msg("Der aktive Server ist während der Änderung ausgefallen."), func(j *inet.Job) { j.Sync, j.Lost = true, true }), []string{"während der Änderung ausgefallen", form}, nil},
		"weg": {func() *inet.ClusterView { v := inetHAView("a", "b"); v.PeerSeen = false; return v }(),
			[]string{"ist nicht erreichbar. Eintragen geht erst"}, []string{form, sync, "Partner abweichend"}},
		"alte Version": {func() *inet.ClusterView { v := inetHAView("a", "b"); v.Peer = nil; return v }(), []string{"ältere Version", "nicht bekannt"}, []string{form, sync}},
		"passiv":       {func() *inet.ClusterView { v := inetHAView("a", "b"); v.Active = false; return v }(), []string{"nicht der aktive im Verbund"}, []string{form, sync}},
		"Schritt 1":    {job(inet.JobPeer), []string{"Schritt 1 von 2", "every 3s", `name="id" value="j1"`, "Abbrechen"}, []string{form}},
		"Schritt 2":    {job(inet.JobSelf), []string{"Schritt 2 von 2", "every 3s", "startet dabei neu"}, []string{form, `value="j1"`}},
		"bestätigt":    {job(inet.JobConfirm), []string{"der andere Server zieht nach", "every 3s"}, []string{"startet dabei neu"}},
		"zurück":       {job(inet.JobBack, msg("An diesem Server nicht angewendet: X.")), []string{"an beiden Servern zurückgenommen", "nicht angewendet: X."}, nil},
		"gescheitert":  {job(inet.JobFailed, msg("Am anderen Server nicht angewendet: X.")), []string{"Am anderen Server nicht angewendet: X.", form}, []string{"every 3s"}},
		"Partner offen": {func() *inet.ClusterView {
			v := inetHAView("a", "b")
			v.Peer.Now = &inet.Change{ID: "x", Phase: "wait"}
			return v
		}(), []string{"noch eine Änderung offen", "every 3s"}, []string{form, sync, "Partner abweichend"}},
	} {
		b := panel(clusterEnv(t, c.v))
		for _, w := range c.want {
			if !strings.Contains(b, w) {
				t.Errorf("%s: ohne %q", name, w)
			}
		}
		for _, w := range c.not {
			if strings.Contains(b, w) {
				t.Errorf("%s: mit %q", name, w)
			}
		}
	}
	// der Ausfallschutz antwortet nicht
	f := clusterEnv(t, nil)
	f.st.HAErr = "Der Ausfallschutz antwortet nicht. Bitte zuerst am Server nachsehen: systemctl status pdh-ha"
	if b := panel(f); !strings.Contains(b, "Ausfallschutz antwortet nicht") || strings.Contains(b, form) {
		t.Error("ohne pdh-ha lässt sich etwas eintragen")
	}
	// Einzelserver: nichts vom Verbund
	f = inetWebEnv(t)
	if b := panel(f); strings.Contains(b, "Verbund") || strings.Contains(b, "Dieser Server</h3>") {
		t.Error("Einzelserver mit Angaben zum Verbund")
	}
}

// Wartet die Änderung hier, entscheidet die Person wie am Einzelserver, auch wenn der andere Server gerade fehlt.
func TestInternetClusterWait(t *testing.T) {
	v := inetHAView("a", "a")
	v.PeerSeen = false
	v.Job = &inet.Job{ID: "j1", Phase: inet.JobWait}
	f := clusterEnv(t, v)
	f.st.State = &inetAgentState{ID: "j1", Phase: "wait", Deadline: time.Now().Add(4 * time.Minute)}
	if b := panel(f); !strings.Contains(b, "Änderung behalten") || !strings.Contains(b, "Zurücknehmen") || strings.Contains(b, "Die Änderung läuft") {
		t.Error("Bestätigung fehlt")
	}
}

func TestInternetSync(t *testing.T) {
	const call = "POST /v1/internet/sync"
	var told []string
	f := clusterEnv(t, inetHAView("a", "b"))
	f.h.inetTellHook = func(s string) { told = append(told, s) }
	f.pwOK = false
	if w := f.post(f.h.InternetSyncWeb, url.Values{}); f.called(call) || w.Header().Get("X-PDH-Field") != "reauth_password" {
		t.Error("ohne Kennwort angeglichen")
	}
	f.pwOK = true
	b := f.post(f.h.InternetSyncWeb, url.Values{"docker": {"1"}}).Body.String()
	if !f.called(call) || f.body["docker"] != true || f.body["by"] == "" || !strings.Contains(b, "Die Änderung läuft") || len(told) != 1 || !strings.Contains(told[0], "server-zwei") {
		t.Errorf("%v %v %q", f.calls, f.body, told)
	}
	for name, v := range map[string]*inet.ClusterView{"gleich": inetHAView("a", "a"), "hier unlesbar": inetHAView("", "b")} {
		f := clusterEnv(t, v)
		if b := f.post(f.h.InternetSyncWeb, nil).Body.String(); f.called(call) || !strings.Contains(b, `data-answer="err"`) {
			t.Errorf("%s: angeglichen", name)
		}
	}
	f.fail["/v1/internet/sync"] = errors.New("Der andere Server ist nicht erreichbar.")
	if b := f.post(f.h.InternetSyncWeb, nil).Body.String(); !strings.Contains(b, "nicht erreichbar") || !strings.Contains(told[len(told)-1], "nicht ausgeführt") {
		t.Errorf("%q", told)
	}
}

// Beide Server prüfen; das Ergebnis gilt nur für den Stand und den Server, für den es entstand.
func TestInternetClusterProbe(t *testing.T) {
	v := inetHAView("a", "b")
	f := clusterEnv(t, v)
	orig := f.h.netAgentHook
	f.h.netAgentHook = func(ctx context.Context, method, path string, body, out any) error {
		if path == "/v1/internet/probe" {
			return json.Unmarshal([]byte(`{"results":[{"key":"github","state":"ok"}],"peer":{"id":"server-zwei","results":[{"key":"github","state":"down"},{"key":"apt:http:dort.example:80","state":"ok"}]}}`), out)
		}
		return orig(ctx, method, path, body, out)
	}
	b := strings.ReplaceAll(f.post(f.h.InternetProbeWeb, nil).Body.String(), "<wbr>", "")
	for _, want := range []string{"Dieser Server</h3>", "Anderer Server „server-zwei“", "dort.example", "Nicht erreichbar"} {
		if !strings.Contains(b, want) {
			t.Errorf("ohne %q", want)
		}
	}
	last := inetLastProbe{At: time.Now(), Server: "server-eins", PeerAt: "b", Rows: []inet.Result{{Key: "github", State: inet.StateOK}},
		Peer: &inet.PeerProbe{Results: []inet.Result{{Key: "github", State: inet.StateDown}}}}
	f.h.inetLastHook = func() string { raw, _ := json.Marshal(last); return string(raw) }
	lines := func() string {
		d, err := loadInternetWidget(f.h, context.WithValue(context.Background(), "user", &users.User{ID: "u", Role: users.RoleAdmin}), "u", WidgetInstance{}, func(string) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range d.(serverAccessData).Lines {
			out = append(out, l.Text)
		}
		return strings.Join(out, "\n")
	}
	if s := lines(); !strings.Contains(s, "Partner abweichend") || !strings.Contains(s, "Anderer Server: 1 von 1 Zielen nicht erreichbar") {
		t.Error(s)
	}
	if b := panel(f); !strings.Contains(b, "Anderer Server „server-zwei“") {
		t.Error("gemerkte Prüfung des anderen Servers fehlt")
	}
	v.Peer.Key = "c"
	if b := panel(f); strings.Contains(b, "Anderer Server „server-zwei“") {
		t.Error("altes Ergebnis des anderen Servers bleibt stehen")
	}
	v.SelfID, v.PeerID = v.PeerID, v.SelfID // Rollentausch
	if b := panel(f); !strings.Contains(b, "noch nicht geprüft") {
		t.Error("Ergebnis des früheren Servers steht als eigenes da")
	}
}

func TestInternetClusterTellsBoth(t *testing.T) {
	f := clusterEnv(t, inetHAView("a", "a"))
	var told []string
	f.h.inetTellHook = func(s string) { told = append(told, s) }
	pemText := inetTestCert(t, "Firma CA", true, time.Now().Add(400*24*time.Hour))
	certs, _ := inet.ParseCerts([]byte(pemText), time.Now())
	f.post(f.h.InternetApplyWeb, url.Values{"pem": {pemText}, "fp": {certs[0].Fingerprint}, "ok": {"1"}})
	if !slices.ContainsFunc(told, func(s string) bool { return strings.Contains(s, "beide Server im Verbund") }) {
		t.Errorf("%q", told)
	}
}
