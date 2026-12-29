package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"pdh/internal/core/sshnode"
	"pdh/internal/ha"
)

// fakeSSHAgent spielt den Update-Agenten eines Servers.
type fakeSSHAgent struct {
	mu    sync.Mutex
	keys  map[string]agentSSHKey
	down  bool
	calls []string
}

func (f *fakeSSHAgent) call(_ context.Context, method, path string, in, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+path)
	if f.down {
		return errors.New("Update-Agent nicht erreichbar")
	}
	put := func(v any) error {
		if out == nil {
			return nil
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
	raw, _ := json.Marshal(in)
	var req struct {
		Public, Label, Fingerprint string
		Direct                     bool
	}
	_ = json.Unmarshal(raw, &req)
	switch path {
	case "/v1/ssh/status":
		return put(map[string]any{"available": true, "installed": true, "active": true, "ports": []int{22}})
	case "/v1/ssh/key":
		ks := []agentSSHKey{}
		for _, k := range f.keys {
			ks = append(ks, k)
		}
		return put(map[string]any{"available": true, "account": "michael", "keys": ks})
	case "/v1/ssh/key/adopt":
		_, fp, _ := sshnode.PublicFP(req.Public)
		if k, ok := f.keys[fp]; ok {
			return put(map[string]any{"already": true, "managed": k.Managed, "restricted": k.Restricted, "fingerprint": fp})
		}
		f.keys[fp] = agentSSHKey{Fingerprint: fp, Type: "ssh-ed25519", Managed: true, Restricted: !req.Direct}
		return put(map[string]any{"added": true, "restricted": !req.Direct, "fingerprint": fp})
	case "/v1/ssh/key/remove":
		if f.keys[req.Fingerprint].Managed {
			delete(f.keys, req.Fingerprint)
		}
		return put(map[string]any{})
	}
	return errors.New("unbekannt: " + path)
}

func (f *fakeSSHAgent) has(fp string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.keys[fp]
	return ok
}

func (f *fakeSSHAgent) count(s string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, s) {
			n++
		}
	}
	return n
}

func (f *fakeSSHAgent) setDown(v bool) { f.mu.Lock(); f.down = v; f.mu.Unlock() }

func sshTestKey(t *testing.T) (line, fp string) {
	t.Helper()
	p, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), ssh.FingerprintSHA256(k)
}

// sshPair: zwei Server mit eigenem Agenten, verbunden über eine Attrappe des verschlüsselten Wegs.
type sshPair struct {
	t      *testing.T
	d      map[string]*daemon
	ag     map[string]*fakeSSHAgent
	off    bool // Partner aus
	oldVer bool // Partner kennt den Weg nicht
}

func newSSHPair(t *testing.T) *sshPair {
	p := &sshPair{t: t, d: map[string]*daemon{}, ag: map[string]*fakeSSHAgent{}}
	for _, id := range []string{"a", "b"} {
		d := fakeDaemon(t, nodeConfig{ID: id, Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Passive, Term: 1}, newFakeNet())
		ag := &fakeSSHAgent{keys: map[string]agentSSHKey{}}
		d.sshAgent, d.sshDir = ag.call, t.TempDir()
		p.d[id], p.ag[id] = d, ag
		self := id
		d.peerPostFn = func(ctx context.Context, peer clusterNode, path string, in, out any) error {
			if p.off {
				return errors.New(peer.ID + " nicht erreichbar: aus")
			}
			if p.oldVer {
				return errors.New(peer.ID + ": HTTP 404")
			}
			if path != sshSyncPath {
				return errors.New("Weg " + path)
			}
			b, _ := json.Marshal(in)
			var req sshSyncReq
			if err := json.Unmarshal(b, &req); err != nil {
				return err
			}
			resp, err := p.d[peer.ID].sshSyncTake(ctx, self, req)
			if err != nil {
				return err
			}
			b, _ = json.Marshal(resp)
			return json.Unmarshal(b, out)
		}
	}
	p.roles("a", 1)
	return p
}

// roles: active ist aktiv mit Amtszeit term, der andere passiv; beide sehen sich (außer off).
func (p *sshPair) roles(active string, term uint64) {
	for id, d := range p.d {
		other := map[string]string{"a": "b", "b": "a"}[id]
		role := func(n string) ha.Role {
			if n == active {
				return ha.Active
			}
			return ha.Passive
		}
		d.mu.Lock()
		d.booting, d.unsaved = false, false
		d.p.Role, d.p.Term = role(id), term
		v := seenView(message{Role: string(role(other)), Term: term, Ver: "test"})
		if p.off {
			v.Paths[0].Alive = false
		}
		d.views = map[string]peerView{other: v}
		d.mu.Unlock()
	}
}

func (p *sshPair) order(id string, r sshOrderReq) {
	p.t.Helper()
	if _, err := p.d[id].sshOrderAdd(context.Background(), r); err != nil {
		p.t.Fatal(err)
	}
}

func (p *sshPair) view(id, fp string) sshnode.OrderView {
	p.t.Helper()
	b, err := p.d[id].sshSnapshot()
	if err != nil {
		p.t.Fatal(err)
	}
	o := b.find(fp)
	if o == nil {
		p.t.Fatalf("%s kennt keinen Auftrag für %s", id, fp)
	}
	return o.view(p.d[id].p.Term)
}

func TestSSHOrderBothServers(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	ctx := context.Background()
	p.order("a", sshOrderReq{Want: "present", Public: line, Label: "Michael Laptop\n", By: "Michael"})
	if err := p.d["a"].sshSync(ctx); err != nil {
		t.Fatal(err)
	}
	if v := p.view("a", fp); !v.PeerDone || v.PeerErr != "" || !p.ag["b"].has(fp) {
		t.Fatalf("%+v", v)
	}
	if k := p.ag["b"].keys[fp]; !k.Restricted {
		t.Fatal("Einschränkung auf den Tunnel fehlt am Partner")
	}
	// Wiederholen führt nichts doppelt aus
	n := p.ag["b"].count("adopt")
	p.d["a"].ssh.mu.Lock()
	p.d["a"].ssh.book.find(fp).PeerDone = false
	p.d["a"].ssh.mu.Unlock()
	if err := p.d["a"].sshSync(ctx); err != nil || p.ag["b"].count("adopt") != n || !p.view("a", fp).PeerDone {
		t.Fatalf("%v, %d", err, p.ag["b"].count("adopt"))
	}
	// Entfernen: an beiden
	p.ag["a"].keys[fp] = agentSSHKey{Fingerprint: fp, Managed: true}
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp})
	if err := p.d["a"].sshSync(ctx); err != nil {
		t.Fatal(err)
	}
	if v := p.view("a", fp); !v.PeerDone || !v.SelfDone || p.ag["a"].has(fp) || p.ag["b"].has(fp) {
		t.Fatalf("%+v", v)
	}
}

// Schlüssel entfernen, während der Partner aus ist: Merker bleibt, wird nachgeholt; das frühere Eintragen kommt nicht zurück.
func TestSSHOrderPartnerOff(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	ctx := context.Background()
	p.ag["b"].keys[fp] = agentSSHKey{Fingerprint: fp, Managed: true}
	p.off = true
	p.roles("a", 1)
	p.order("a", sshOrderReq{Want: "present", Public: line})
	_ = p.d["a"].sshSync(ctx)
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp})
	if err := p.d["a"].sshSync(ctx); err == nil {
		t.Fatal("Fehler erwartet")
	}
	v := p.view("a", fp)
	if v.PeerDone || !v.SelfDone || !strings.Contains(v.PeerErr, "nicht erreichbar") {
		t.Fatalf("%+v", v)
	}
	b, _ := p.d["a"].sshSnapshot()
	if !sshOpen(b, 1) {
		t.Fatal("muss bald wiederholt werden")
	}
	p.off = false
	p.roles("a", 1)
	if err := p.d["a"].sshSync(ctx); err != nil {
		t.Fatal(err)
	}
	if v := p.view("a", fp); !v.PeerDone || p.ag["b"].has(fp) || p.ag["b"].count("adopt") != 0 {
		t.Fatalf("%+v", v)
	}
}

// A entfernt, während B aus ist; A fällt aus, B übernimmt (hat den Schlüssel noch); A kommt zurück: B entfernt nach.
func TestSSHOrderRemovalSurvivesSwap(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	ctx := context.Background()
	p.order("a", sshOrderReq{Want: "present", Public: line})
	if err := p.d["a"].sshSync(ctx); err != nil || !p.ag["b"].has(fp) {
		t.Fatal(err)
	}
	p.off = true
	p.roles("a", 1)
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp})
	_ = p.d["a"].sshSync(ctx)
	p.roles("b", 2)
	_ = p.d["b"].sshSync(ctx)
	if !p.ag["b"].has(fp) {
		t.Fatal("B kann noch nichts vom Entfernen wissen")
	}
	p.off = false
	p.roles("b", 2)
	if err := p.d["b"].sshSync(ctx); err != nil {
		t.Fatal(err)
	}
	if p.ag["b"].has(fp) || !p.view("b", fp).SelfDone || !p.view("b", fp).PeerDone {
		t.Fatalf("Entfernen nicht nachgeholt: %+v", p.view("b", fp))
	}
	// Neu eingetragen in der neuen Amtszeit: das alte Merkzeichen von A entfernt ihn nicht wieder
	p.order("b", sshOrderReq{Want: "present", Public: line})
	p.ag["b"].keys[fp] = agentSSHKey{Fingerprint: fp, Managed: true}
	for range 2 {
		if err := p.d["b"].sshSync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !p.ag["b"].has(fp) || !p.ag["a"].has(fp) {
		t.Fatal("neues Eintragen verloren")
	}
}

// Ein Eintragen aus einer früheren Amtszeit wird nicht nachgeholt.
func TestSSHOrderPresentExpires(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	p.off = true
	p.roles("a", 1)
	p.order("a", sshOrderReq{Want: "present", Public: line})
	_ = p.d["a"].sshSync(context.Background())
	p.off = false
	p.roles("a", 3)
	if err := p.d["a"].sshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := p.view("a", fp); !v.Expired || v.PeerDone || p.ag["b"].has(fp) {
		t.Fatalf("%+v", v)
	}
}

func TestSSHOrderOldPartner(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	p.oldVer = true
	p.order("a", sshOrderReq{Want: "present", Public: line})
	if err := p.d["a"].sshSync(context.Background()); err == nil {
		t.Fatal("Fehler erwartet")
	}
	if v := p.view("a", fp); v.PeerDone || !strings.Contains(v.PeerErr, "ältere Version") {
		t.Fatalf("%+v", v)
	}
	if st := p.d["a"].statusNow(); st.Peers[0].SSH != nil {
		t.Fatal("ältere Version meldet keinen SSH-Stand")
	}
	p.oldVer = false
	if err := p.d["a"].sshSync(context.Background()); err != nil || !p.ag["b"].has(fp) {
		t.Fatal(err)
	}
}

func TestSSHSyncRefusals(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	_, fp2 := sshTestKey(t)
	ctx := context.Background()
	good := sshOrder{FP: fp, Want: "present", Public: line, Term: 1, N: 1}
	take := func(from string, term uint64, o sshOrder) string {
		resp, err := p.d["b"].sshSyncTake(ctx, from, sshSyncReq{Term: term, Orders: []sshOrder{o}})
		if err != nil {
			return err.Error()
		}
		return resp.Results[0].Err
	}
	mod := func(f func(*sshOrder)) sshOrder { o := good; f(&o); return o }
	for name, got := range map[string]string{
		"unbekannter Absender":        take("x", 1, good),
		"falsche Amtszeit":            take("a", 2, good),
		"anderer Fingerabdruck":       take("a", 1, mod(func(o *sshOrder) { o.FP = fp2 })),
		"Option in der Zeile":         take("a", 1, mod(func(o *sshOrder) { o.Public = `command="id" ` + line })),
		"zweite Zeile":                take("a", 1, mod(func(o *sshOrder) { o.Public = line + "\n" + line })),
		"Auftrag aus der Zukunft":     take("a", 1, mod(func(o *sshOrder) { o.Term = 9 })),
		"unbekannter Auftrag":         take("a", 1, mod(func(o *sshOrder) { o.Want = "x" })),
		"ungültiger Fingerabdruck":    take("a", 1, mod(func(o *sshOrder) { o.FP = "../x" })),
		"Eintragen früherer Amtszeit": take("a", 1, mod(func(o *sshOrder) { o.Term = 0 })),
	} {
		if got == "" {
			t.Errorf("%s angenommen", name)
		}
	}
	if len(p.ag["b"].keys) != 0 || p.ag["b"].count("adopt") != 0 {
		t.Fatal("Agent wurde gerufen")
	}
	// am aktiven Server nimmt niemand Aufträge an
	if _, err := p.d["a"].sshSyncTake(ctx, "b", sshSyncReq{Term: 1}); err == nil {
		t.Fatal("aktiver Server nimmt an")
	}
	// am passiven legt niemand Aufträge an
	if _, err := p.d["b"].sshOrderAdd(ctx, sshOrderReq{Want: "absent", Fingerprint: fp}); err == nil {
		t.Fatal("passiver Server legt an")
	}
	// ohne Knotenzertifikat 403
	w := httptest.NewRecorder()
	p.d["b"].sshSyncHTTP(w, httptest.NewRequest("POST", sshSyncPath, strings.NewReader("{}")))
	if w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
}

// Fremde Zeilen: nie als erledigt melden.
func TestSSHOrderForeignLine(t *testing.T) {
	p := newSSHPair(t)
	line, fp := sshTestKey(t)
	p.ag["b"].keys[fp] = agentSSHKey{Fingerprint: fp}
	p.order("a", sshOrderReq{Want: "present", Public: line})
	_ = p.d["a"].sshSync(context.Background())
	if v := p.view("a", fp); v.PeerDone || !strings.Contains(v.PeerErr, "nicht vom PDH") {
		t.Fatalf("%+v", v)
	}
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp})
	_ = p.d["a"].sshSync(context.Background())
	if v := p.view("a", fp); v.PeerDone || !strings.Contains(v.PeerErr, "von Hand") || !p.ag["b"].has(fp) {
		t.Fatalf("%+v", v)
	}
}

func TestSSHBookFloorAndBroken(t *testing.T) {
	b := &sshBook{}
	for n := range uint64(sshOrdersMax + 5) {
		b.put(sshOrder{FP: string(rune(1000 + n)), Want: "absent", Term: 1, N: n + 1, SelfDone: true, PeerDone: true})
	}
	if len(b.Orders) != sshOrdersMax || b.FloorTerm != 1 || b.FloorN != 5 {
		t.Fatalf("%d %d", len(b.Orders), b.FloorN)
	}
	// unlesbare Liste: kein Auftrag, keine leere Liste
	p := newSSHPair(t)
	line, _ := sshTestKey(t)
	if err := os.WriteFile(p.d["a"].st.statePath(sshOrdersFile), []byte("{kaputt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.d["a"].sshOrderAdd(context.Background(), sshOrderReq{Want: "present", Public: line}); err == nil {
		t.Fatal("mit unlesbarer Liste angelegt")
	}
	if raw, _ := os.ReadFile(p.d["a"].st.statePath(sshOrdersFile)); string(raw) != "{kaputt" {
		t.Fatal("Datei überschrieben")
	}
}

// Volle Liste: Offenes (vor allem ein Entfernen) wird nie verdrängt, Neues dann abgelehnt; Bekanntes darf sich ändern.
func TestSSHBookKeepsOpen(t *testing.T) {
	p := newSSHPair(t)
	p.off = true
	p.roles("a", 1)
	a := p.d["a"]
	fill := func(n uint64, done bool) sshOrder {
		return sshOrder{FP: "SHA256:" + strings.Repeat("A", 40) + string(rune('a'+n%26)) + string(rune('a'+n/26)) + "x", Want: "absent", Term: 1, N: n + 1, SelfDone: true, PeerDone: done}
	}
	if err := a.sshEdit(func(b *sshBook) error {
		for n := range uint64(sshOrdersMax) {
			if !b.put(fill(n, n == 7)) {
				t.Fatal(n)
			}
		}
		b.N = sshOrdersMax
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	line, fp := sshTestKey(t)
	line2, _ := sshTestKey(t)
	p.order("a", sshOrderReq{Want: "present", Public: line}) // verdrängt nur das eine Erledigte
	if _, err := a.sshOrderAdd(context.Background(), sshOrderReq{Want: "present", Public: line2}); err == nil || !strings.Contains(err.Error(), "voll") {
		t.Fatalf("neuer Auftrag trotz voller Liste: %v", err)
	}
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp}) // schon in der Liste
	b, _ := a.sshSnapshot()
	open := 0
	for _, o := range b.Orders {
		if !o.PeerDone {
			open++
		}
	}
	if len(b.Orders) != sshOrdersMax || open != sshOrdersMax || b.find(fill(0, false).FP) == nil || b.find(fill(7, true).FP) != nil || b.FloorN != 8 {
		t.Fatalf("%d Einträge, %d offen, Grenze %d", len(b.Orders), open, b.FloorN)
	}
}

// Unter der Grenze übernimmt der aktive Server trotzdem ein Entfernen, das er selbst nie ausgeführt hat.
func TestSSHAbsentBelowFloor(t *testing.T) {
	p := newSSHPair(t)
	_, fp := sshTestKey(t)
	p.ag["b"].keys[fp] = agentSSHKey{Fingerprint: fp, Managed: true}
	_ = p.d["a"].sshEdit(func(b *sshBook) error {
		b.put(sshOrder{FP: fp, Want: "absent", Term: 1, N: 3, SelfDone: true})
		return nil
	})
	_ = p.d["b"].sshEdit(func(b *sshBook) error { b.FloorTerm, b.FloorN = 2, 9; return nil })
	p.roles("b", 2)
	if err := p.d["b"].sshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.ag["b"].has(fp) {
		t.Fatal("Entfernen verloren")
	}
}

// Ein Entfernen von vorhin löscht keinen Schlüssel, der inzwischen neu eingetragen wurde.
func TestSSHStaleRemovalKeepsNewKey(t *testing.T) {
	p := newSSHPair(t)
	a := p.d["a"]
	line, fp := sshTestKey(t)
	_, fp2 := sshTestKey(t)
	ctx := context.Background()
	p.off = true
	p.roles("a", 1)
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp2})
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp})
	stale, _ := a.sshSnapshot() // Lauf beginnt mit diesem Stand
	p.ag["a"].keys[fp] = agentSSHKey{Fingerprint: fp, Managed: true, Restricted: true}
	p.order("a", sshOrderReq{Want: "present", Public: line})
	a.sshRunAbsent(ctx, stale)
	if !p.ag["a"].has(fp) || !p.view("a", fp2).SelfDone {
		t.Fatal("neu eingetragener Schlüssel gelöscht")
	}
	// Der Lauf löscht gerade, während die Person neu einträgt: Der Auftrag wartet und stellt den Schlüssel wieder her.
	p.order("a", sshOrderReq{Want: "absent", Fingerprint: fp})
	if err := a.ssh.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := a.sshOrderAdd(ctx, sshOrderReq{Want: "present", Public: line}); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("nicht gewartet: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	delete(p.ag["a"].keys, fp)
	a.ssh.release()
	if err := <-done; err != nil || !p.ag["a"].has(fp) {
		t.Fatalf("Schlüssel fehlt nach dem Eintragen: %v", err)
	}
}

// Ein Absturz im Lauf beendet weder den Dienst noch die Sperre: Der nächste Lauf arbeitet weiter.
func TestSSHSyncSurvivesPanic(t *testing.T) {
	p := newSSHPair(t)
	a := p.d["a"]
	line, fp := sshTestKey(t)
	p.order("a", sshOrderReq{Want: "present", Public: line})
	real := a.peerPostFn
	a.peerPostFn = func(context.Context, clusterNode, string, any, any) error { panic("kaputt") }
	a.sshSyncSafe(context.Background())
	a.peerPostFn = real
	a.sshSyncSafe(context.Background())
	if !p.ag["b"].has(fp) {
		t.Fatal("nach dem Absturz nicht weitergearbeitet")
	}
}

func TestSSHSocketAndStatus(t *testing.T) {
	p := newSSHPair(t)
	a := p.d["a"]
	line, fp := sshTestKey(t)
	host, _ := sshTestKey(t)
	os.WriteFile(filepath.Join(a.sshDir, "ssh_host_ed25519_key.pub"), []byte(host+" root@a\n"), 0o644)
	os.WriteFile(filepath.Join(a.sshDir, "ssh_host_ed25519_key"), []byte("GEHEIM"), 0o600)
	body, _ := json.Marshal(sshOrderReq{Want: "present", Public: line, By: "Michael"})
	w := httptest.NewRecorder()
	apiHandler(a).ServeHTTP(w, httptest.NewRequest("POST", "/v1/ssh/keys", bytes.NewReader(body)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"peer_done":true`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	apiHandler(a).ServeHTTP(w, httptest.NewRequest("GET", "/v1/ssh/keys", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), fp) || strings.Contains(w.Body.String(), "AAAA") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	a.sshRefresh(context.Background())
	st := a.statusNow()
	if s := st.Self.SSH; s == nil || !s.Active || !s.KeysOK || len(s.HostKeys) != 1 || s.HostKeys[0].Line != host || s.Hosts[0] != "127.0.0.1" {
		t.Fatalf("%+v", st.Self.SSH)
	}
	a.lock()
	m := a.heartbeatLocked(false, nil, a.wall())
	a.unlock()
	raw, _ := json.Marshal(m)
	if m.SSH == nil || strings.Contains(string(raw), "GEHEIM") {
		t.Fatalf("%s", raw)
	}
	p.ag["a"].setDown(true)
	a.sshRefresh(context.Background())
	if s := a.freshSSH(); s == nil || s.Known || s.KeysOK {
		t.Fatalf("%+v", s)
	}
}

// Ein verdrängtes Eintragen darf ein älteres, beim Partner noch offenes Entfernen desselben Schlüssels nicht wieder gelten lassen.
func TestSSHEvictedPresentKeepsKey(t *testing.T) {
	p := newSSHPair(t)
	a, b := p.d["a"], p.d["b"]
	ctx := context.Background()
	line, fp := sshTestKey(t)
	// b (damals aktiv, Amtszeit 1) ließ den Schlüssel entfernen, erreichte a aber nie; a trug ihn in Amtszeit 2 neu ein, auch das kam nie an.
	_ = b.sshEdit(func(k *sshBook) error {
		k.put(sshOrder{FP: fp, Want: "absent", Term: 1, N: 3, SelfDone: true})
		return nil
	})
	p.ag["a"].keys[fp] = agentSSHKey{Fingerprint: fp, Managed: true, Restricted: true}
	fill := func(n uint64) sshOrder {
		return sshOrder{FP: "SHA256:" + strings.Repeat("B", 40) + string(rune('a'+n%26)) + string(rune('a'+n/26)) + "x", Want: "absent", Term: 3, N: n + 10, SelfDone: true, PeerDone: true}
	}
	if err := a.sshEdit(func(k *sshBook) error {
		k.put(sshOrder{FP: fp, Want: "present", Public: line, Term: 2, N: 4, SelfDone: true})
		for n := range uint64(sshOrdersMax - 1) {
			k.put(fill(n))
		}
		k.N = 1000
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p.roles("a", 3)
	line2, _ := sshTestKey(t)
	p.order("a", sshOrderReq{Want: "present", Public: line2}) // Liste voll: etwas muss weichen
	for range 2 {
		if err := a.sshSync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !p.ag["a"].has(fp) {
		t.Fatal("neuerer Schlüssel durch ein altes Entfernen gelöscht")
	}
}

// Meldet der Partner kein Entfernen zum Schlüssel mehr, darf ein verfallenes Eintragen weichen (sonst liefe die Liste voll).
func TestSSHExpiredPresentMayGo(t *testing.T) {
	p := newSSHPair(t)
	a := p.d["a"]
	line, fp := sshTestKey(t)
	o := sshOrder{FP: fp, Want: "present", Public: line, Term: 1, N: 1, SelfDone: true}
	_ = a.sshEdit(func(k *sshBook) error { k.put(o); k.N = 1; return nil })
	p.roles("a", 2)
	free := func() bool {
		k, _ := a.sshSnapshot()
		return k.find(fp).settled(2)
	}
	if free() {
		t.Fatal("verdrängbar, ohne den Partner gefragt zu haben")
	}
	if err := a.sshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !free() {
		t.Fatal("verfallenes Eintragen weicht nie")
	}
}

// Die Rolle kann wechseln, während ein Eintragen auf den laufenden Auftrag wartet.
func TestSSHOrderAddRechecksRole(t *testing.T) {
	for name, change := range map[string]func(*sshPair){
		"abgegeben":     func(p *sshPair) { p.roles("b", 2) },
		"neue Amtszeit": func(p *sshPair) { p.roles("a", 3) },
	} {
		p := newSSHPair(t)
		a := p.d["a"]
		line, fp := sshTestKey(t)
		ctx := context.Background()
		if err := a.ssh.acquire(ctx); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := a.sshOrderAdd(ctx, sshOrderReq{Want: "present", Public: line}); done <- err }()
		time.Sleep(200 * time.Millisecond)
		change(p)
		a.ssh.release()
		err := <-done
		if b, _ := a.sshSnapshot(); err == nil || b.find(fp) != nil {
			t.Errorf("%s: Auftrag angelegt (%v)", name, err)
		}
	}
}
