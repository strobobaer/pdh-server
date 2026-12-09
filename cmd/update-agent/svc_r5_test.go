package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// OLLAMA_HOST wird nicht mehr ausgewertet: die laufende Version kommt nur von http://127.0.0.1:11434/api/version.
func TestSvcOllamaVersionOnlyFixedAddress(t *testing.T) {
	o := svcParseOllama("loaded|/usr/local/bin/ollama|active\nHOME=/x\nOLLAMA_HOST=10.0.0.5:11500\n")
	if !o.Present || !o.Active {
		t.Errorf("%+v", o)
	}
	a, f, _, _ := newSvcAgent(t)
	f.httpBody["http://[::1]:11500/api/version"] = `{"version":"0.5.7"}`
	f.httpBody["http://192.168.1.5:11500/api/version"] = `{"version":"0.5.7"}`
	if v := a.svcOllamaVersion(context.Background(), f, svcOllama{Active: true}); v != "" {
		t.Errorf("andere Adresse darf nicht gefragt werden: %q", v)
	}
	f.httpBody["http://127.0.0.1:11434/api/version"] = `{"version":"0.5.7"}`
	if v := a.svcOllamaVersion(context.Background(), f, svcOllama{Active: true}); v != "0.5.7" {
		t.Errorf("feste Adresse: %q", v)
	}
	if v := a.svcOllamaVersion(context.Background(), f, svcOllama{Active: false}); v != "" {
		t.Errorf("gestoppt: %q", v)
	}
	// eine Antwort, die nicht wie Ollama aussieht
	f.httpBody["http://127.0.0.1:11434/api/version"] = `{"version":"0.5.7","secret":"x"}`
	if v := a.svcOllamaVersion(context.Background(), f, svcOllama{Active: true}); v != "" {
		t.Errorf("fremde Antwort: %q", v)
	}
	f.httpBody["http://127.0.0.1:11434/api/version"] = `<html>0.5.7</html>`
	if v := a.svcOllamaVersion(context.Background(), f, svcOllama{Active: true}); v != "" {
		t.Errorf("kein JSON: %q", v)
	}
}
func TestSvcDigestForAmbiguous(t *testing.T) {
	want := svcImageRef{"docker.io", "n8nio/n8n", "latest"}
	d1, d2 := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	if got := svcDigestFor([]string{"n8nio/n8n@" + d1}, want); got != d1 {
		t.Errorf("ein Digest: %q", got)
	}
	if got := svcDigestFor([]string{"n8nio/n8n@" + d1, "n8nio/n8n@" + d1}, want); got != d1 {
		t.Errorf("derselbe zweimal: %q", got)
	}
	if got := svcDigestFor([]string{"n8nio/n8n@" + d1, "n8nio/n8n@" + d2}, want); got != "" {
		t.Errorf("mehrere verschiedene Digests müssen „nicht eindeutig“ sein: %q", got)
	}
}

// Ohne Image-ID gibt es keinen Rückfall auf den lokalen Namen: „nicht sicher prüfbar“.
func TestSvcMovingWithoutImageIDIsUnsure(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:latest")
	f.cs["n8n"].ImageID = ""
	f.localDig = "sha256:" + strings.Repeat("b", 64)
	_, _ = a.svcCheck(context.Background(), true)
	if len(f.dlist) != 0 {
		t.Errorf("LocalDigest darf ohne Image-ID nicht mit dem Namen gefragt werden: %v", f.dlist)
	}
	it := svcView1(t, a, "n8n")
	if it.State != svcStFehler || !strings.Contains(it.CheckErr, "nicht sicher prüfbar") {
		t.Errorf("%+v", it)
	}
}

// Der Hinweis „Image wird erst bei der Ausführung geladen“ gilt für jede Art mit beweglichem Tag.
func TestSvcMovingHintAllArts(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	g := svcService{Key: "pdh-grafana", Art: svcArtScript, Script: "grafana", Ref: svcImageRef{"docker.io", "grafana/grafana-oss", "latest"}, RefOK: true,
		C: svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:latest"}}
	steps, why := a.svcSteps(g, "digest:bbbbbbbbbbbb")
	if why != "" || !strings.Contains(steps[len(steps)-1].Text, "bei der Ausführung geladen") {
		t.Errorf("Grafana: %v %q", steps, why)
	}
	r := svcService{Key: "whoami", Art: svcArtReportOn, Ref: svcImageRef{"docker.io", "traefik/whoami", "latest"}, RefOK: true,
		C: svcContainer{Name: "whoami", Image: "traefik/whoami:latest"}}
	steps, _ = a.svcSteps(r, "digest:bbbbbbbbbbbb")
	if !strings.Contains(steps[0].Text, "bei der Ausführung geladen") {
		t.Errorf("docker run: %v", steps)
	}
	_ = f
}

// Die Befehle sind einzeln kopierbar und tragen den Erfolg weiter: keine Pipe in eine Shell, Neustart mit &&.
func TestSvcStepsChainedOnSuccess(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	s := svcService{Key: "n8n", Art: svcArtCompose, C: *f.cs["n8n"], Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}, RefOK: true}
	steps, _ := a.svcSteps(s, "1.71.0")
	// kein Schritt hält einen Dienst an oder startet einen Container (die Sicherung steht nur im Handbuch)
	for _, st := range steps {
		if strings.Contains(st.Cmd, " stop -- ") || strings.Contains(st.Cmd, " start -- ") || strings.Contains(st.Cmd, "docker start") || strings.Contains(st.Cmd, "tar ") {
			t.Errorf("Schritt hält an oder startet: %q", st.Cmd)
		}
	}
	for _, st := range steps {
		if strings.Contains(st.Cmd, "| sh") || strings.Contains(st.Cmd, "|sh") {
			t.Errorf("keine Pipe in eine Shell: %q", st.Cmd)
		}
	}
	// Nicht-ASCII-Namen gehen in keinen Befehl
	c := *f.cs["n8n"]
	c.Service = "n8n-ü"
	if _, why := a.svcSteps(svcService{Art: svcArtCompose, C: c, Ref: s.Ref, RefOK: true}, "1.71.0"); why != svcCmdUnsafe {
		t.Errorf("Umlaut im Namen: %q", why)
	}
}

// slowSrc bricht den Kontext während der letzten Abfrage ab.
type svcCancelSrc struct {
	*svcFakeSrc
	cancel context.CancelFunc
}

func (s svcCancelSrc) Tags(ctx context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	t, c, err := s.svcFakeSrc.Tags(ctx, ref)
	s.cancel()
	return t, c, err
}

func TestSvcCheckAbortOnLastQueryDoesNotLock(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}}
	ctx, cancel := context.WithCancel(context.Background())
	a.svcSrc = svcCancelSrc{svcFakeSrc: src, cancel: cancel}
	hint, err := a.svcCheck(ctx, true)
	if err != nil || !strings.Contains(hint, "abgebrochen") {
		t.Errorf("Abbruch bei der letzten Abfrage muss gemeldet werden: %q %v", hint, err)
	}
	if !a.svc.checkAt.IsZero() {
		t.Error("eine abgebrochene Prüfung darf den Mindestabstand nicht setzen")
	}
	// gleich danach ist eine neue Prüfung möglich (kein „Gerade erst geprüft“)
	*now = now.Add(2 * time.Second)
	a.svcSrc = src
	if hint, _ := a.svcCheck(context.Background(), true); strings.Contains(hint, "Gerade erst") {
		t.Errorf("nach Abbruch gesperrt: %q", hint)
	}
}

// Läuft schon eine Prüfung, wartet der Knopf auf deren Ende und prüft dann selbst; der Hintergrundlauf wartet nicht.
func TestSvcCheckManualWaitsForRunning(t *testing.T) {
	a, f, src, _ := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}}
	a.svc.checkMu.Lock()
	// Hintergrundlauf: kehrt sofort zurück
	if h, _ := a.svcCheck(context.Background(), false); !strings.Contains(h, "läuft noch") {
		t.Errorf("Hintergrund: %q", h)
	}
	done := make(chan string, 1)
	go func() { h, _ := a.svcCheck(context.Background(), true); done <- h }()
	select {
	case h := <-done:
		t.Fatalf("der Knopf darf nicht vor dem Ende der laufenden Prüfung zurückkehren: %q", h)
	case <-time.After(200 * time.Millisecond):
	}
	a.svc.checkMu.Unlock()
	select {
	case h := <-done:
		if h != "" {
			t.Errorf("nach dem Warten wird selbst geprüft: %q", h)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("die Prüfung läuft nicht weiter")
	}
	if a.svc.checkAt.IsZero() {
		t.Error("die Prüfung hätte laufen müssen")
	}
}

// Ein Fehlschlag ersetzt das frühere Ergebnis ganz: kein altes Ziel, keine Befehle.
func TestSvcFailureDropsEarlierFinding(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
	_, _ = a.svcCheck(context.Background(), true)
	if it := svcView1(t, a, "n8n"); it.State != svcStNeu || len(it.Steps) == 0 {
		t.Fatalf("erster Fund: %+v", it)
	}
	*now = now.Add(2 * time.Minute)
	src.err = errors.New("boom")
	_, _ = a.svcCheck(context.Background(), true)
	it := svcView1(t, a, "n8n")
	if it.State != svcStFehler || it.Target != "" || len(it.Steps) != 0 || it.Latest != "" {
		t.Errorf("nach dem Fehlschlag darf kein altes Ziel stehen: %+v", it)
	}
}

// Ein Abbruch durch den Kontext ändert den gespeicherten Zustand nicht.
func TestSvcCancelKeepsState(t *testing.T) {
	a, f, src, now := newSvcAgent(t)
	f.addCompose("n8n", "n8n", "n8nio/n8n:1.70.0")
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
	_, _ = a.svcCheck(context.Background(), true)
	*now = now.Add(2 * time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	a.svcSrc = svcCancelErrSrc{svcFakeSrc: src, cancel: cancel}
	_, _ = a.svcCheck(ctx, true)
	if it := svcView1(t, a, "n8n"); it.State != svcStNeu || it.Target != "1.71.0" {
		t.Errorf("ein Abbruch darf den Zustand nicht ändern: %+v", it)
	}
}

type svcCancelErrSrc struct {
	*svcFakeSrc
	cancel context.CancelFunc
}

func (s svcCancelErrSrc) Tags(ctx context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	s.cancel()
	return nil, false, context.Canceled
}
// Journal und Karte: bei unerwarteten Fehlern nur feste Texte nach Fehlerart, nie der Wortlaut.
func TestSvcErrTextFixedKinds(t *testing.T) {
	for _, e := range []error{errors.New("Get https://user:pw@host/x?token=abc: boom"), context.DeadlineExceeded} {
		got := svcErrText(e)
		if strings.Contains(got, "pw") || strings.Contains(got, "token") || strings.Contains(got, "host") {
			t.Errorf("Wortlaut im Text: %q", got)
		}
	}
	if !strings.Contains(svcErrText(context.DeadlineExceeded), "Zeitüberschreitung") {
		t.Error("Zeitüberschreitung als Art")
	}
}
