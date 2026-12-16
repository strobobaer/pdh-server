package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Bei jeder Weiterleitung fällt der Authorization-Header weg (auch beim selben Host).
func TestSvcRedirectDropsBearer(t *testing.T) {
	var first *httptest.Server
	authAfterRedirect := "unset"
	first = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/token"):
			_, _ = w.Write([]byte(`{"token":"GEHEIM"}`))
		case r.URL.Path == "/ziel":
			authAfterRedirect = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"tags":["1.0.0"]}`))
		case r.Header.Get("Authorization") == "":
			w.Header().Set("Www-Authenticate", `Bearer realm="`+first.URL+`/token",service="x"`)
			w.WriteHeader(401)
		default:
			http.Redirect(w, r, "/ziel", http.StatusFound)
		}
	}))
	defer first.Close()
	_, _, _ = svcTestSource(first.URL).ociTags(context.Background(), svcImageRef{"reg.example", "foo/bar", "1.0.0"})
	if authAfterRedirect != "" {
		t.Errorf("nach der Weiterleitung darf kein Authorization-Header ankommen: %q", authAfterRedirect)
	}
}

// Gespeichert wird alles oder nichts: bricht der Lauf beim zweiten Dienst ab, bleibt der Zustand des ersten unverändert.
type svcCancelAtRepoSrc struct {
	*svcFakeSrc
	repo   string
	cancel context.CancelFunc
}

func (s svcCancelAtRepoSrc) Tags(ctx context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	if ref.Repo == s.repo {
		s.cancel()
		return nil, false, context.Canceled
	}
	return s.svcFakeSrc.Tags(ctx, ref)
}

func TestSvcAbortSavesNothing(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	f.addCompose("pgadmin", "pgadmin", "dpage/pgadmin4:8.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
	src.tags["dpage/pgadmin4"] = []svcTag{{Name: "8.0"}, {Name: "8.1"}}
	for _, second := range []string{"dpage/pgadmin4", "n8nio/n8n"} { // egal, welcher zuerst drankommt
		a, f, src, _ = newSvcAgent(t)
		f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
		f.addCompose("pgadmin", "pgadmin", "dpage/pgadmin4:8.0")
		src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
		src.tags["dpage/pgadmin4"] = []svcTag{{Name: "8.0"}, {Name: "8.1"}}
		ctx, cancel := context.WithCancel(context.Background())
		a.svcSrc = svcCancelAtRepoSrc{svcFakeSrc: src, repo: second, cancel: cancel}
		hint, err := a.svcCheck(ctx, true)
		if err != nil || !strings.Contains(hint, "abgebrochen") {
			t.Errorf("%s: Abbruch muss gemeldet werden: %q %v", second, hint, err)
		}
		for _, k := range []string{"n8n", "pgadmin"} {
			if it := svcView1(t, a, k); it.State != svcStUngeprueft || it.Target != "" {
				t.Errorf("%s/%s: nach einem Abbruch bleibt alles wie vorher: %+v", second, k, it)
			}
		}
	}
}

// Der Abbruch während des Wartens auf die Sperre heißt „Prüfung abgebrochen“, nicht „läuft noch“.
func TestSvcAbortWhileWaiting(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	a.svc.checkMu.Lock()
	defer a.svc.checkMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	h, err := a.svcCheck(ctx, true)
	if err != nil || h != "Prüfung abgebrochen" {
		t.Errorf("Abbruch beim Warten: %q %v", h, err)
	}
}

// Compose-Befehl: Hinweis zur Herkunft von Ordner und Dateien.
func TestSvcComposeOriginHint(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	s := svcService{Key: "n8n", Art: svcArtCompose, C: *f.cs["n8n"], Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}, RefOK: true}
	steps, _ := a.svcSteps(s, "1.71.0")
	found := false
	for _, st := range steps {
		if st.Cmd != "" && strings.Contains(st.Text, "stammen aus den Angaben des Containers") {
			found = true
		}
	}
	if !found {
		t.Errorf("Hinweis fehlt: %+v", steps)
	}
}

// code-server: gebaut und genau geprüft VOR dem Start; das Skript steht als eigener, späterer Schritt.
func TestSvcCodeServerChecksBeforeStart(t *testing.T) {
	a, _, _, _ := newSvcAgent(t)
	a.repoDir = "/srv/pdh"
	s := svcService{Key: "pdh-codeserver", Art: svcArtScript, Script: "codeserver", Ref: svcImageRef{"docker.io", "codercom/code-server", "4.96.4"}, RefOK: true,
		C: svcContainer{Name: "pdh-codeserver", Image: "pdh-codeserver:local"}}
	steps, why := a.svcSteps(s, "4.97.0")
	if why != "" || len(steps) < 2 {
		t.Fatalf("%v %q", steps, why)
	}
	c := steps[0].Cmd
	if strings.Contains(c, "install-code-server.sh") || strings.Contains(c, "--version |") || !strings.Contains(c, `f="$(printf '%s\n' "$v" | awk 'NR==1{print $1}')"`) || !strings.Contains(c, `[ "$f" = '4.97.0' ]`) {
		t.Errorf("Prüfschritt: %q", c)
	}
	if !strings.HasSuffix(steps[1].Cmd, "install-code-server.sh") {
		t.Errorf("Startschritt: %q", steps[1].Cmd)
	}
}

// Ein Abbruch genau vor dem Speichern schreibt nichts und setzt keine Wartefrist.
func TestSvcAbortRightBeforeSave(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
	ctx, cancel := context.WithCancel(context.Background())
	svcBeforeSave = cancel
	defer func() { svcBeforeSave = nil }()
	hint, err := a.svcCheck(ctx, true)
	if err != nil || !strings.Contains(hint, "abgebrochen") {
		t.Errorf("Abbruch muss gemeldet werden: %q %v", hint, err)
	}
	if !a.svc.checkAt.IsZero() {
		t.Error("keine Wartefrist nach einem Abbruch")
	}
	svcBeforeSave = nil
	if it := svcView1(t, a, "n8n"); it.State != svcStUngeprueft {
		t.Errorf("es darf nichts gespeichert sein: %+v", it)
	}
}
