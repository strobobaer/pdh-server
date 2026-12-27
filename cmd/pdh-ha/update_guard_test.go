package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
)

// upFollower: b passiv, Partner a aktiv und führt den Auftrag j1.
func upFollower(t *testing.T) (*daemon, *fakeNet) {
	t.Helper()
	fn := newFakeNet()
	fn.setView("a", seenView(message{Role: "aktiv", Term: 1, Ver: "test", Sees: []string{"b"}, UpJob: true, UpLead: "j1"}))
	d := fakeDaemon(t, nodeConfig{ID: "b", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Passive, Term: 1, PartnerVersion: "test"}, fn)
	return d, fn
}

// Der Fall vom 26.12.: Während b baut, kommt es zur Übernahme. Der laufende
// Lauf darf danach weder einsetzen noch neu starten.
func TestGuardRefusesAfterTakeoverDuringBuild(t *testing.T) {
	d, fn := upFollower(t)
	block := make(chan struct{})
	agentOf(d).block = block
	defer close(block)
	job := rollingJob(ha.UpPrepare, 3)
	job.WaitOp, job.WaitNode, job.WaitSeq = ha.OpInstall, "b", 3
	d.handle(context.Background(), inbound{From: "a", Msg: message{T: "update_node", Op: ha.OpInstall, Commit: "x1", JobID: "j1", Job: &job, Seq: 1}})
	waitFor(t, 2*time.Second, "Bau läuft", func() bool { return len(agentOf(d).list()) == 1 })
	agentOf(d).mu.Lock()
	g := agentOf(d).guard
	agentOf(d).mu.Unlock()
	if g != (opGuard{Job: "j1", Term: 1, Op: ha.OpInstall}) {
		t.Fatalf("Lauf ohne Einspielschutz: %+v", g)
	}
	if ok, _, reason := d.installGuard(g.Job, g.Term, g.Op); !ok {
		t.Fatalf("vor der Übernahme abgelehnt: %s", reason)
	}
	// Verbindung zum Steuernden weg: im Zweifel nicht einspielen
	fn.setView("a", peerView{})
	if ok, retry, _ := d.installGuard(g.Job, g.Term, g.Op); ok || !retry {
		t.Fatalf("Steuernder weg: ok=%v retry=%v", ok, retry)
	}
	// Übernahme
	d.mu.Lock()
	d.p.Role, d.p.Term = ha.Active, 2
	d.mu.Unlock()
	if ok, retry, reason := d.installGuard(g.Job, g.Term, g.Op); ok || retry || !strings.Contains(reason, "Amtszeit") {
		t.Fatalf("nach der Übernahme: ok=%v retry=%v %q", ok, retry, reason)
	}
}

// „pdh-ha update guard“: 0 = darf, 3 = nicht – auch wenn der Dienst schweigt.
func TestCmdGuardExitCodes(t *testing.T) {
	oldWait, oldRetry := guardWait, guardRetry
	guardWait, guardRetry = 300*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { guardWait, guardRetry = oldWait, oldRetry })
	d, _, sock := updAPI(t)
	var out, errOut bytes.Buffer
	args := []string{"guard", "--job", "gibt-es-nicht", "--term", "1", "--op", "install"}
	if rc := cmdUpdate(args, sock, &out, &errOut); rc != guardExitRefused || !strings.Contains(out.String(), "nicht (mehr) bekannt") {
		t.Fatalf("rc=%d %q %q", rc, out.String(), errOut.String())
	}
	d.mu.Lock()
	d.up.job = ha.UpdateJob{ID: "j1", Kind: ha.UpdateSequential, First: "a", Second: "b", Phase: ha.UpLocked}
	term := d.p.Term
	d.mu.Unlock()
	if term != 1 {
		t.Fatalf("Amtszeit %d", term)
	}
	out.Reset()
	args[2] = "j1"
	if rc := cmdUpdate(args, sock, &out, &errOut); rc != 0 {
		t.Fatalf("erlaubter Lauf: rc=%d %q", rc, out.String())
	}
	out.Reset()
	if rc := cmdUpdate(args, sock+".weg", &out, &errOut); rc != guardExitRefused || !strings.Contains(out.String(), "antwortet nicht") {
		t.Fatalf("ohne Dienst: rc=%d %q", rc, out.String())
	}
}

// Der Agent bekommt Auftrag und Amtszeit mit.
func TestHTTPAgentSendsGuard(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &got)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = w.Write([]byte(`{"running":false,"success":false,"output":"Abbruch, nichts geaendert: Auftrag nicht mehr gueltig: die Amtszeit hat gewechselt."}`))
	}))
	defer srv.Close()
	t.Setenv("PDH_UPDATE_AGENT_URL", srv.URL)
	t.Setenv("PDH_UPDATE_AGENT_TOKEN", "t")
	h := &httpAgent{poll: time.Millisecond, wait: 5 * time.Second}
	err := installRefusal(h.Install(withGuard(context.Background(), opGuard{Job: "j1", Term: 4, Op: "install"}), "x1", false))
	if got["guard_job"] != "j1" || got["guard_term"] != float64(4) || got["guard_op"] != "install" {
		t.Fatalf("Anfrage: %v", got)
	}
	// (d) vom Schutz gestoppt: die Version ist nicht schuld
	var nf noFaultError
	if !errors.As(err, &nf) {
		t.Fatalf("Ablehnung zählt gegen die Version: %v", err)
	}
}

// (b) Nur der passive Server ist zurück: „update start <Commit des aktiven>“
// zieht allein ihn nach.
func TestAPIUpdateStartCatchUp(t *testing.T) {
	d, fn, sock := updAPI(t)
	fn.setView("b", upPeerView("alt", ""))
	d.tick(context.Background())
	waitFor(t, 5*time.Second, "Aktionen", d.actionsIdle)

	st := d.statusNow()
	if st.CatchUp != "x0" || !slices.ContainsFunc(st.Warnings, func(w string) bool {
		return strings.Contains(w, "unterschiedlichem Stand") && strings.Contains(w, "Nächster Schritt")
	}) {
		t.Fatalf("Status ohne nächsten Schritt: %q %v", st.CatchUp, st.Warnings)
	}

	// das Wartungsfenster zieht nicht nach
	code, _ := updCall(t, sock, http.MethodPost, "/v1/update/start", map[string]any{"commit": "x0", "source": "zeitplan"})
	if code == http.StatusOK {
		t.Fatal("Zeitplan hat nachgezogen")
	}
	// nie herabstufen: Partner ist nachweislich nicht älter
	old := gitIsAncestor
	gitIsAncestor = func(string, string, string) (bool, bool) { return false, true }
	t.Cleanup(func() { gitIsAncestor = old })
	code, m := updCall(t, sock, http.MethodPost, "/v1/update/start", map[string]any{"commit": "x0", "source": "knopf"})
	if code == http.StatusOK || !strings.Contains(m["error"].(string), "nicht älter") || d.up.job.ID != "" {
		t.Fatalf("Herabstufung: %d %v", code, m)
	}
	gitIsAncestor = func(string, string, string) (bool, bool) { return true, true }

	term := d.p.Term
	code, m = updCall(t, sock, http.MethodPost, "/v1/update/start", map[string]any{"commit": "x0", "source": "knopf"})
	if code != http.StatusOK {
		t.Fatalf("Nachziehen: %d %v", code, m)
	}
	waitFor(t, 5*time.Second, "Auftrag an b", func() bool {
		d.tick(context.Background())
		return len(fn.messages("update_node")) > 0
	})
	n := fn.messages("update_node")[0]
	if n.to != "b" || n.m.Op != ha.OpInstall || n.m.Commit != "x0" || n.m.Job.Kind != ha.UpdateCatchUp {
		t.Fatalf("Auftrag: %+v", n)
	}
	d.mu.Lock()
	job, role, t2, open := d.up.job, d.p.Role, d.p.Term, d.updateOpenLocked()
	d.mu.Unlock()
	if role != ha.Active || t2 != term || job.Locked() || !open || len(agentOf(d).list()) != 0 {
		t.Fatalf("aktiver Server angefasst: %s %d locked=%v %v", role, t2, job.Locked(), agentOf(d).list())
	}
}

// (e) Automatisch eingeschaltete Wartung: gemeldet mit Grund, nicht von selbst
// beendet.
func TestAutoMaintReported(t *testing.T) {
	d, fn, _ := updAPI(t)
	fn.setView("b", upPeerView("x0", ""))
	d.tick(context.Background())
	waitFor(t, 5*time.Second, "Aktionen", d.actionsIdle)
	d.actionFailed(ha.Action{Kind: ha.ActPromote}, errors.New("Hochstufen gescheitert"))
	d.tick(context.Background())
	st := d.statusNow()
	if !st.Maint || !slices.ContainsFunc(st.Warnings, func(w string) bool {
		return strings.Contains(w, "automatisch eingeschaltet") && strings.Contains(w, "Hochstufen gescheitert")
	}) {
		t.Fatalf("Maint=%v %v", st.Maint, st.Warnings)
	}
	if err := d.setMaintenance(false); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(d.statusNow().Warnings, func(w string) bool { return strings.Contains(w, "automatisch eingeschaltet") }) {
		t.Fatal("Meldung bleibt nach dem Beenden")
	}
}
