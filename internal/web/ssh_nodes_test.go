package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"pdh/internal/core/sshnode"
	"pdh/internal/core/users"
)

// SSH im Verbund, Etappen 1 und 2: Stand je Server, Schlüssel an beiden Servern, Hinweis und Widget.

const (
	testHostA = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"
	testHostB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj9A"
)

func testNodeSSH(t *testing.T, line, addr string, keys ...sshnode.Key) *sshnode.Info {
	t.Helper()
	hk, ok := sshnode.ParseHostKey([]byte(line))
	if !ok {
		t.Fatalf("Host-Schlüssel %q", line)
	}
	return &sshnode.Info{Known: true, Installed: true, Active: true, Ports: []int{22}, KeysOK: true, Account: "michael",
		Keys: keys, HostKeys: []sshnode.HostKey{hk}, Hosts: []string{addr}}
}

type fakeOrders struct {
	reqs []sshOrderReq
	view sshnode.OrderView
	err  error
	list []sshnode.OrderView
}

// sshPair: Verbund mit Partner b; peer ändert dessen Stand.
func sshPair(t *testing.T, peer *haNode) (*Handler, *sshFakeAgent, *sshNote, *fakeOrders) {
	t.Helper()
	h, f, n := sshKeyTestHandler(t)
	h.mlock.cluster = func() bool { return true }
	h.netHAHook = func(context.Context) (haStatus, error) {
		st := haStatus{Configured: true, Mode: "duo"}
		st.Self = haNode{ID: "a", Kind: "node", Term: 5, Role: "aktiv", SSH: testNodeSSH(t, testHostA, "192.0.2.1")}
		st.Peers = []haNode{{ID: "z", Kind: "witness", Seen: true}, *peer}
		return st, nil
	}
	o := &fakeOrders{}
	h.sshOrderHook = func(_ context.Context, r sshOrderReq) (sshnode.OrderView, error) {
		o.reqs = append(o.reqs, r)
		v := o.view
		v.Want = r.Want
		if v.FP == "" {
			v.FP = firstNonEmpty(r.Fingerprint, testFP)
		}
		return v, o.err
	}
	h.sshOrdersHook = func(context.Context) []sshnode.OrderView { return o.list }
	return h, f, n, o
}

func peerB(t *testing.T, keys ...sshnode.Key) *haNode {
	return &haNode{ID: "b", Kind: "node", Seen: true, Role: "passiv", Term: 5, SSH: testNodeSSH(t, testHostB, "192.0.2.2", keys...)}
}

func wantIn(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt: %q", w)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestSSHNodesCard(t *testing.T) {
	h, _, _, _ := sshPair(t, peerB(t))
	h.sshWatchOnce(context.Background())
	out := card(h)
	wantIn(t, out, `data-ssh-server="a"`, `data-ssh-server="b"`, "SSH-Dienst läuft (Port 22)", "Host-Schlüssel ssh-ed25519: SHA256:",
		"192.0.2.1 "+testHostA, "192.0.2.2 "+testHostB, "nicht mit derselben Version")
	if strings.Contains(out, `data-ssh-server="z"`) {
		t.Error("Zeuge in der Liste")
	}
}

// Partner mit älterer Version oder nicht erreichbar: unbekannt, nie „fehlt“.
func TestSSHNodesOldPeer(t *testing.T) {
	old := peerB(t)
	old.SSH = nil
	gone := peerB(t)
	gone.Seen = false
	for _, p := range []*haNode{old, gone} {
		h, _, _, _ := sshPair(t, p)
		_ = h.sshSetAll(context.Background(), sshKPFP, testFP, sshKPPub, testPub)
		out := card(h)
		wantIn(t, out, "SSH-Stand unbekannt", "ob er am anderen Server steht, ist nicht bekannt")
		if strings.Contains(out, "von Hand entfernt") {
			t.Error("behauptet, er sei von Hand entfernt")
		}
	}
}

func TestSSHKeyOnlyAtPeer(t *testing.T) {
	pub, fp, _ := sshnode.PublicFP(testHostA)
	h, f, _, o := sshPair(t, peerB(t, sshnode.Key{FP: fp, Type: "ssh-ed25519", Managed: true}))
	_ = h.sshSetAll(context.Background(), sshKPFP, fp, sshKPPub, pub+" pdh-ssh-key admin", sshKPHow, "generate")
	out := card(h)
	wantIn(t, out, "Am anderen Server (b) eingetragen, hier noch nicht.", `data-ssh-id="key-both"`, `data-ssh-id="key-remove-peer"`, "nur am Server b")
	if strings.Contains(out, "key/generate") {
		t.Error("zweiter Schlüssel angeboten")
	}
	o.view = sshnode.OrderView{PeerDone: true}
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"both": {"1"}, "public": {"ssh-ed25519 FREMD"}}))
	wantIn(t, out, "Auch am anderen Server eingetragen.")
	b := f.bodies[len(f.bodies)-1]
	if b["public"] != pub || b["label"] != "admin" || b["direct"] != true {
		t.Errorf("an den Agenten: %v", b) // Partner ohne Einschränkung → gleiche Fassung hier
	}
	if h.sshGet(context.Background(), sshKPHow) != "generate" {
		t.Error("Herkunft überschrieben")
	}
	// Gemerkte Zeile und gemerkter Fingerabdruck passen nicht zusammen: nichts eintragen
	other, _, _ := sshnode.PublicFP(testHostB)
	_ = h.sshSet(context.Background(), sshKPPub, other+" pdh-ssh-key admin")
	calls, reqs := len(f.bodies), len(o.reqs)
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"both": {"1"}}))
	wantIn(t, out, "passt nicht zum gemerkten Fingerabdruck")
	if len(f.bodies) != calls || len(o.reqs) != reqs {
		t.Error("trotz Abweichung eingetragen")
	}
}

func TestSSHKeyGenerateBoth(t *testing.T) {
	h, _, n, o := sshPair(t, peerB(t))
	o.view = sshnode.OrderView{PeerErr: "Der andere Server ist nicht erreichbar"}
	out := sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(nil))
	wantIn(t, out, "Am anderen Server noch nicht eingetragen", "holt es nach", "GEHEIMERPRIVATERTEIL")
	if len(o.reqs) != 1 || o.reqs[0].Want != sshnode.Present || o.reqs[0].Public != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOFFENTLICH" || o.reqs[0].Label != "admin" {
		t.Fatalf("%+v", o.reqs)
	}
	if strings.Contains(n.all(), "GEHEIMER") || !strings.Contains(n.all(), "noch nicht eingetragen") {
		t.Errorf("Nachricht: %s", n.all())
	}
}

// Entziehen: Partner aus – Warnung samt Befehl, solange der Schlüssel dort gelten kann.
func TestSSHKeyRemovePeerDown(t *testing.T) {
	h, f, _, o := sshPair(t, peerB(t))
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	_ = h.sshSetAll(context.Background(), sshKPFP, testFP, sshKPPub, testPub)
	form := sshKeyForm(url.Values{"fingerprint": {testFP}})
	o.view = sshnode.OrderView{PeerErr: "Der andere Server ist nicht erreichbar"}
	o.list = []sshnode.OrderView{{FP: testFP, Want: sshnode.Absent, SelfDone: true, PeerErr: "Der andere Server ist nicht erreichbar"}}
	out := sshPost(h, h.SSHKeyRemoveWeb, "/admin/server-config/ssh/key/remove", form)
	wantIn(t, out, "Schlüssel hier entfernt.", "dort gilt er vielleicht noch", `data-ssh-order`, "Auf dem Server b als Konto „michael“ ausführen:", "ssh-keygen -lf", `data-ssh-kind="warn"`)
	if len(f.keys) != 0 || h.sshGet(context.Background(), sshKPFP) != "" || len(o.reqs) != 1 || o.reqs[0].Want != sshnode.Absent {
		t.Fatalf("%v %+v", f.keys, o.reqs)
	}
	// auch später, bis der Partner bestätigt hat
	wantIn(t, card(h), "gilt am Server b vielleicht noch")
	o.list[0].PeerDone = true
	if strings.Contains(card(h), "data-ssh-order") {
		t.Error("Warnung bleibt nach der Bestätigung")
	}
	// Auftrag nicht angenommen: die Antwort nennt den Weg von Hand
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	o.err, o.list = errors.New("pdh-ha antwortet mit 404"), nil
	out = sshPost(h, h.SSHKeyRemoveWeb, "/admin/server-config/ssh/key/remove", form)
	wantIn(t, out, "holt das Entfernen nicht nach", "Auf dem Server b als Konto „michael“ ausführen:", "ssh-keygen -lf")
}

func TestSSHKeyClusterUnsureTouchesOnlyHere(t *testing.T) {
	h, _, _, o := sshPair(t, peerB(t))
	sshHAMode(h, "duo", nil) // ohne Rolle und Amtszeit
	out := sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(nil))
	wantIn(t, out, "gilt vorerst nur für diesen Server")
	if len(o.reqs) != 0 {
		t.Fatalf("Auftrag trotz unklarer Rolle: %+v", o.reqs)
	}
}

// Der Befehl zum Entfernen von Hand nimmt genau die eine Zeile heraus.
func TestSSHRemoveCmd(t *testing.T) {
	if sshRemoveCmd("SHA256:x'; rm -rf /") != "" {
		t.Fatal("ungeprüfter Fingerabdruck im Befehl")
	}
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS == "windows" && !strings.Contains(strings.ToLower(bash), "git") {
		t.Skip("kein passendes bash")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("kein ssh-keygen")
	}
	hk, _ := sshnode.ParseHostKey([]byte(testHostB))
	path := os.Getenv("PATH")
	run := func(setup, after string) string {
		t.Helper()
		cmd := exec.Command(bash, "-c", `mkdir .ssh; cd .ssh; `+setup+`; cd ..; `+sshRemoveCmd(hk.FP)+`; cd .ssh; `+after)
		dir := t.TempDir()
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+filepath.ToSlash(dir), "PATH="+path)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	// Der Fingerabdruck im Kommentar einer anderen Zeile zählt nicht; Kommentare, Optionen und die letzte Zeile ohne
	// Zeilenende bleiben.
	other := testHostA + " eins " + hk.FP + " (ED25519)"
	got := run(`printf '%s\n%s\n%s' '# Kommentar `+hk.FP+`' 'from="127.0.0.1" `+testHostB+` zwei' '`+other+`' > authorized_keys; chmod 600 authorized_keys; echo fremd > authorized_keys.vorher`,
		`cat authorized_keys; echo --; cat authorized_keys.vorher; ls | wc -l | tr -d ' '; grep -c zwei authorized_keys.vorher.*`)
	if want := "# Kommentar " + hk.FP + "\n" + other + "\n--\nfremd\n3\n1\n"; !strings.HasSuffix(got, want) || !strings.Contains(got, "Sicherung: ") {
		t.Fatalf("%q\nerwartet %q", got, want)
	}
	// Ein anderer trägt währenddessen etwas ein: nichts überschreiben.
	real, _ := exec.LookPath("ssh-keygen")
	shim := t.TempDir()
	if err := os.WriteFile(filepath.Join(shim, "ssh-keygen"), []byte("#!/bin/sh\necho neu >> \"$HOME/.ssh/authorized_keys\"\nexec '"+filepath.ToSlash(real)+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path = shim + string(os.PathListSeparator) + path
	got = run(`printf '%s\n' '`+testHostB+` zwei' > authorized_keys`, `grep -c zwei authorized_keys; grep -c neu authorized_keys; ls | wc -l | tr -d ' '`)
	if !strings.Contains(got, "inzwischen") || !strings.HasSuffix(got, "1\n1\n2\n") {
		t.Fatalf("Änderung von inzwischen verloren: %q", got)
	}
	path = os.Getenv("PATH")
	if runtime.GOOS != "windows" {
		if m := run(`echo x > authorized_keys; chmod 640 authorized_keys`, `stat -c %a authorized_keys`); !strings.HasSuffix(m, "\n640\n") {
			t.Fatalf("Rechte: %s", m)
		}
	}
	// Verweis: nichts anfassen
	got = run(`printf '%s\n' '`+testHostB+` zwei' > ziel; export MSYS=winsymlinks:nativestrict; ln -s ziel authorized_keys 2>/dev/null || echo ohne > kein`,
		`[ -L authorized_keys ] || touch kein; if [ -e kein ]; then echo kein; else grep -c zwei ziel; [ -L authorized_keys ] && echo verweis; fi`)
	if !strings.Contains(got, "kein") && !strings.HasSuffix(got, "1\nverweis\n") {
		t.Fatalf("Verweis überschrieben: %q", got)
	}
	if strings.Contains(got, "kein") {
		t.Log("Verweise lassen sich hier nicht anlegen – dieser Teil läuft nur unter Linux")
	}
}

func TestServerAccessWidget(t *testing.T) {
	h, _, _, o := sshPair(t, peerB(t))
	o.list = []sshnode.OrderView{{FP: testFP, Want: sshnode.Absent, SelfDone: true}}
	u := &users.User{ID: "a1", Role: users.RoleAdmin, Active: true}
	ctx := context.WithValue(context.Background(), "user", u)
	d, err := loadServerAccessWidget(h, ctx, "a1", WidgetInstance{}, nil)
	if err != nil || len(d.(serverAccessData).Lines) == 0 {
		t.Fatalf("%v %v", d, err)
	}
	def, _ := widgetDef("server_access")
	wantIn(t, renderWidgetBody(t, widgetBody{Def: def, Data: d}), "SSH über Cloudflare ist zu.", "b (passiv): SSH-Dienst läuft", "Kein Terminal im Browser offen.", "gilt am Server b vielleicht noch", sshCardURL)
	if d, _ := loadServerAccessWidget(h, ctx, "fremd", WidgetInstance{}, nil); len(d.(serverAccessData).Lines) != 0 {
		t.Error("fremdes Konto")
	}
	// „geschlossen“ nur, wenn wirklich nichts mehr aussteht oder unklar ist
	for name, c := range map[string]struct {
		kv   []string
		want string
	}{
		"zu":                 {nil, "geschlossen wegen Rollentausch am"},
		"anderer Grund":      {[]string{sshKeyClosedWhy, sshWhyUnknown}, "im PDH nicht als offen vermerkt"},
		"wird geschlossen":   {[]string{sshKeyClosing, "2026-12-16T10:00:00Z"}, ""},
		"Unklares":           {[]string{sshKeyRest, "ssh.firma.de"}, ""},
	} {
		_ = h.sshSetAll(ctx, append([]string{sshKeyClosedAt, "2026-12-16T10:00:00Z", sshKeyClosedWhy, "", sshKeyClosing, "", sshKeyRest, ""}, c.kv...)...)
		d, _ := loadServerAccessWidget(h, ctx, "a1", WidgetInstance{}, nil)
		out := renderWidgetBody(t, widgetBody{Def: def, Data: d})
		if c.want == "" && (strings.Contains(out, "geschlossen wegen") || strings.Contains(out, "vom PDH geschlossen")) || !strings.Contains(out, c.want) {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	h2, _, _ := sshKeyTestHandler(t, permCloudflare)
	if d, _ := loadServerAccessWidget(h2, ctx, "a1", WidgetInstance{}, nil); len(d.(serverAccessData).Lines) != 0 {
		t.Error("ohne Recht sichtbar")
	}
}

func TestSSHSwapNoteShown(t *testing.T) {
	h, _, _, _ := sshPair(t, peerB(t))
	r, _ := http.NewRequest("GET", "/", nil)
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "a1", Role: users.RoleAdmin, Active: true}))
	if s := h.sshSwapNote(r); !strings.Contains(s, "neu freigeschaltet") || strings.Contains(s, "gerade offen") {
		t.Fatal(s)
	}
	_ = h.sshSetAll(context.Background(), sshKeyBy, "a1", sshKeyMadeHost, "ssh.firma.de", sshKeyUntil, "unbegrenzt")
	hostTermMarkActive("test-1", true)
	defer hostTermMarkActive("test-1", false)
	s := h.sshSwapNote(r)
	if h.sshLoad(context.Background()).Open() && !strings.Contains(s, "gerade offen") || !strings.Contains(s, "ein Terminal im Browser offen") {
		t.Fatal(s)
	}
	v := haView{Installed: true, SwapNote: s, Status: haStatus{Configured: true, Mode: "duo", Self: haNode{ID: "a", Kind: "node", Role: "aktiv", Term: 5}, Peers: []haNode{{ID: "b", Kind: "node", Role: "passiv", Seen: true}}}}
	if v.CanSwap() {
		wantIn(t, renderDR(t, drView{HA: v}), s, `data-pdh-confirm="Rollen tauschen? `)
	} else {
		t.Error("Tausch nicht angeboten – Test anpassen")
	}
}
