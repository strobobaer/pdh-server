package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// „Auf alle bisherigen Importe anwenden“ (sync_retro.go): Rechte, Spiegel,
// Vorschau vor dem Ausführen, Fortschritt und Ergebnis der Karte.

func TestSyncRetroNeedsRunPermission(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	var asked []string
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { asked = append(asked, p); return false }}
	cases := []struct {
		name string
		fn   http.HandlerFunc
		meth string
		path string
		want string
	}{
		{"Vorschau", h.SyncRetroPreviewWeb, "POST", "/sync/" + id + "/retro-preview-web", permSyncRun},
		{"Ausführen", h.SyncRetroWeb, "POST", "/sync/" + id + "/retro-web", permSyncRun},
		{"Fortschritt", h.SyncRetroStatusFragment, "GET", "/sync/" + id + "/retro-status", permSyncView},
	}
	for _, c := range cases {
		asked = nil
		w := syncDo(c.fn, c.meth, c.path, id, url.Values{}, true)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: Status %d", c.name, w.Code)
		}
		if len(asked) == 0 || asked[len(asked)-1] != c.want {
			t.Errorf("%s: geprüft %v, erwartet %s", c.name, asked, c.want)
		}
	}
	// Ansehen genügt nicht zum Starten.
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permSyncView }
	for _, fn := range []http.HandlerFunc{h.SyncRetroPreviewWeb, h.SyncRetroWeb} {
		if w := syncDo(fn, "POST", "/sync/"+id+"/retro-web", id, url.Values{}, false); w.Code != http.StatusForbidden {
			t.Errorf("mit sync.view, ohne sync.run: Status %d", w.Code)
		}
	}
	if _, ok := h.syncRetro.get(id); ok {
		t.Error("Auftrag ohne Recht angelegt")
	}
}

func TestSyncRetroRefusedOnMirror(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)
	for _, fn := range []http.HandlerFunc{h.SyncRetroPreviewWeb, h.SyncRetroWeb} {
		w := syncDo(fn, "POST", "/sync/"+id+"/retro-preview-web", id, url.Values{"tab": {"maps"}}, false)
		loc := syncLocation(t, w)
		if !strings.Contains(loc, "Auf diesem Server läuft der Abgleich nicht (Spiegel)") || !strings.Contains(loc, "tab=maps") {
			t.Fatalf("am Spiegel: %s", loc)
		}
	}
	if _, ok := h.syncRetro.get(id); ok {
		t.Fatal("Auftrag am Spiegel angelegt")
	}
}

func TestSyncRetroApplyNeedsPreview(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)
	ctx := context.Background()
	h.syncRunner = extsync.NewRunner(extsync.RunnerConfig{Store: h.syncStore()}) // nicht gestartet
	h.syncForeignHook = func(context.Context, string) (extsync.Foreign, extsync.Dialect, map[string]string, error) {
		return nil, nil, nil, errors.New("Fremddatenbank im Test nicht erreichbar")
	}
	apply := func() string {
		return syncLocation(t, syncDo(h.SyncRetroWeb, "POST", "/sync/"+id+"/retro-web", id, url.Values{}, false))
	}
	// Entwurf: erst testen.
	if loc := apply(); !strings.Contains(loc, "ungetestete Änderungen") {
		t.Fatalf("Entwurf: %s", loc)
	}
	if err := h.syncStore().SetState(ctx, id, extsync.StateTested, ""); err != nil {
		t.Fatal(err)
	}
	if loc := apply(); !strings.Contains(loc, "Bitte zuerst die Vorschau erstellen") {
		t.Fatalf("ohne Vorschau: %s", loc)
	}
	// Vorschau mit anderer Einrichtung: veraltet.
	h.syncRetro.start(id, &syncRetroJob{Dry: true, Finished: true, Fingerprint: "alt", Result: &extsync.Run{Retro: &extsync.RetroSummary{}}})
	if loc := apply(); !strings.Contains(loc, "seit der Vorschau geändert") {
		t.Fatalf("veraltete Vorschau: %s", loc)
	}
	// Ändert sich nach der Vorschau die Zuordnungsliste, gilt sie nicht mehr.
	fresh := func() {
		t.Helper()
		fp, err := h.syncRetroFingerprint(ctx, syncGet(t, h, id))
		if err != nil {
			t.Fatal(err)
		}
		h.syncRetro.update(id, func(j *syncRetroJob) { j.Fingerprint = fp })
	}
	stale := func() bool { v := h.syncRetroView(ctx, syncGet(t, h, id), ""); return v.Stale && !v.CanApply }
	fresh()
	if stale() {
		t.Fatal("frische Vorschau gilt als veraltet")
	}
	var cat string
	if err := h.db.QueryRow(ctx, `INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, "K "+id).Scan(&cat); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = h.db.Exec(context.Background(), `DELETE FROM categories WHERE id = $1::uuid`, cat) })
	if err := h.syncStore().SetMapEntry(ctx, id, extsync.KindCategory, "12", cat); err != nil {
		t.Fatal(err)
	}
	if loc := apply(); !stale() || !strings.Contains(loc, "seit der Vorschau geändert") {
		t.Fatalf("geänderte Zuordnungsliste: veraltet %v, %s", stale(), loc)
	}
	fresh()
	h.syncStore().NoteMapSeen(ctx, id, extsync.KindCategory, []string{"99"}) // nur gesehen: ändert nichts
	if stale() {
		t.Error("eine nur gesehene Nummer macht die Vorschau ungültig")
	}
	// Vorschau starten: der Auftrag läuft im Hintergrund und hält den Fehler fest.
	loc := syncLocation(t, syncDo(h.SyncRetroPreviewWeb, "POST", "/sync/"+id+"/retro-preview-web", id, url.Values{"tab": {"target"}}, false))
	if !strings.Contains(loc, "Vorschau wird erstellt") || !strings.Contains(loc, "tab=target") {
		t.Fatalf("Vorschau starten: %s", loc)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, _ := h.syncRetro.get(id)
		if job.Finished {
			if !job.Dry || !strings.Contains(job.Err, "nicht erreichbar") {
				t.Fatalf("Auftrag: %+v", job)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Vorschau endet nicht")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Eine fehlgeschlagene Vorschau gibt das Ausführen nicht frei.
	if loc := apply(); !strings.Contains(loc, "Bitte zuerst die Vorschau erstellen") {
		t.Fatalf("nach fehlgeschlagener Vorschau: %s", loc)
	}
	// Wartungssperre: nichts startet.
	h.mlock.mu.Lock()
	h.mlock.locked = true
	h.mlock.mu.Unlock()
	defer func() { h.mlock.mu.Lock(); h.mlock.locked = false; h.mlock.mu.Unlock() }()
	if loc := syncLocation(t, syncDo(h.SyncRetroPreviewWeb, "POST", "/sync/"+id+"/retro-preview-web", id, url.Values{}, false)); !strings.Contains(loc, extsync.ErrMaintenance.Error()) {
		t.Fatalf("Wartung: %s", loc)
	}
}

func TestSyncRetroStatusFragment(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)
	status := func() string {
		w := syncDo(h.SyncRetroStatusFragment, "GET", "/sync/"+id+"/retro-status?tab=maps", id, nil, true)
		if w.Code != http.StatusOK {
			t.Fatalf("Status %d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	h.syncRetro.start(id, &syncRetroJob{Dry: false, Done: 5, Total: 20, Started: time.Now()})
	body := status()
	for _, want := range []string{`hx-trigger="every 2s"`, `data-retro-state="running"`, `data-retro-progress="25"`, "5 von 20 Zeilen", "25 %",
		`role="progressbar"`, "/sync/" + id + "/retro-status?tab=maps"} {
		if !strings.Contains(body, want) {
			t.Errorf("laufend: %q fehlt in %s", want, body)
		}
	}
	if strings.Contains(body, "Jetzt anwenden") {
		t.Error("laufend: Taste „Jetzt anwenden“")
	}

	// Fertige Vorschau mit passender Einrichtung (getestet, nicht im Entwurf):
	// Ergebnis, Liste der gesperrten, „Jetzt anwenden“.
	h.syncRunner = extsync.NewRunner(extsync.RunnerConfig{Store: h.syncStore()}) // nicht gestartet
	if err := h.syncStore().SetState(context.Background(), id, extsync.StateTested, ""); err != nil {
		t.Fatal(err)
	}
	fp, err := h.syncRetroFingerprint(context.Background(), syncGet(t, h, id))
	if err != nil {
		t.Fatal(err)
	}
	h.syncRetro.update(id, func(j *syncRetroJob) {
		j.Dry, j.Finished, j.Done, j.Total, j.Fingerprint = true, true, 20, 20, fp
		j.Result = &extsync.Run{Retro: &extsync.RetroSummary{To: map[string]int{extsync.RefFault: 2}, Kept: 3, Closed: 1,
			Blocked: []extsync.RetroBlocked{{ForeignKey: `["7"]`, Kind: extsync.RefSetup, Reason: "Rüstgrund fehlt – nicht in Rüstzeit umgestellt"}}}}
	})
	// Automatisch Archiviertes zählt mit (0.82.104); wo nur der Zustand bleibt, steht keine Art.
	h.syncRetro.update(id, func(j *syncRetroJob) {
		s := j.Result.Retro
		s.Reopened, s.FromArchive, s.Unarchived = 9, 12, 8
		s.Blocked = append(s.Blocked, extsync.RetroBlocked{ForeignKey: `["8"]`, Kind: extsync.RefTicket, Reason: "Von Hand archiviert", Same: true})
	})
	for _, want := range []string{"9 werden wieder geöffnet", "Davon aus dem Archiv: 12 ändern sich, 8 sind danach wieder offen",
		"Meldung 8: Von Hand archiviert", "Meldung 7 → Rüstzeit:", "auch für automatisch archivierte Vorgänge"} {
		if body := status(); !strings.Contains(body, want) {
			t.Errorf("Archiv: %q fehlt in %s", want, body)
		}
	}
	h.syncRetro.update(id, func(j *syncRetroJob) { j.Result.Retro.Blocked = j.Result.Retro.Blocked[:1] })
	body = status()
	for _, want := range []string{`data-retro-state="done"`, "2 werden zu Störmeldungen", "3 bleiben", "1 bekommen ein Beendigungsdatum",
		"0 bekommen eine neue Zuständigkeit", "1 lassen sich nicht umstellen", "Meldung 7", "Rüstgrund fehlt", "Jetzt anwenden",
		"/sync/" + id + "/retro-web", "Vorschau neu erstellen"} {
		if !strings.Contains(body, want) {
			t.Errorf("fertig: %q fehlt in %s", want, body)
		}
	}
	if strings.Contains(body, "hx-trigger") {
		t.Error("fertig: Karte fragt weiter ab")
	}
	// Ohne sync.run: Ergebnis ja, Tasten nein.
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permSyncView }
	body = status()
	if !strings.Contains(body, "2 werden zu Störmeldungen") || strings.Contains(body, "Jetzt anwenden") || strings.Contains(body, "retro-preview-web") {
		t.Errorf("nur ansehen: %s", body)
	}
}

func TestSyncRetroRunProtocolRow(t *testing.T) {
	now := time.Now()
	rows := syncRunRows(extsync.RefTicket, []extsync.Run{{Direction: extsync.DirRetro, StartedAt: now, FinishedAt: &now, Changed: 2,
		Errors: []extsync.RunError{{ForeignKey: `["7"]`, Field: extsync.RetroBlockedField, Message: "nicht in Rüstzeit umgestellt: Rüstgrund fehlt"},
			{Field: extsync.RetroSummaryField, Message: "umgestellt: 2 zu Störmeldungen; 3 bleiben"}}}})
	if len(rows) != 1 || rows[0].Direction != "rückwirkend angewendet" || rows[0].Summary != "umgestellt: 2 zu Störmeldungen; 3 bleiben" ||
		len(rows[0].Errors) != 1 || !strings.Contains(rows[0].Errors[0], "Meldung 7") {
		t.Fatalf("Zeile im Protokoll: %+v", rows)
	}
}

// Schlusskorrektur A6/A7: der Auftrag lädt die Einrichtung erst, wenn die
// Verbindung belegt ist (Runner.Exclusive, auch für die Vorschau), merkt sich
// bei der Vorschau genau diesen Stand und führt nur aus, wenn er noch der
// Vorschau entspricht; die Wartungssperre gilt beim tatsächlichen Start.
func TestSyncRetroRunUsesLoadedSetup(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(h.syncStore().SetState(ctx, id, extsync.StateTested, ""))
	h.syncRunner = extsync.NewRunner(extsync.RunnerConfig{Store: h.syncStore()}) // nicht gestartet
	h.syncForeignHook = func(context.Context, string) (extsync.Foreign, extsync.Dialect, map[string]string, error) {
		return nil, nil, nil, errors.New("Fremddatenbank im Test nicht erreichbar")
	}
	fp, err := h.syncRetroFingerprint(ctx, syncGet(t, h, id))
	must(err)
	// Vorschau: der Fingerabdruck ist der der geladenen Einrichtung.
	h.syncRetro.start(id, &syncRetroJob{Dry: true, Started: time.Now(), Fingerprint: "alt"})
	h.syncRetroRun(id, true, "u")
	if job, _ := h.syncRetro.get(id); !job.Finished || job.Fingerprint != fp {
		t.Fatalf("Vorschau: Fingerabdruck %q, erwartet %q (%+v)", job.Fingerprint, fp, job)
	}
	// Ausführen mit inzwischen geänderter Einrichtung: Abbruch vor dem Schreiben.
	h.syncRetro.start(id, &syncRetroJob{Dry: false, Started: time.Now(), Fingerprint: "alt"})
	h.syncRetroRun(id, false, "u")
	if job, _ := h.syncRetro.get(id); !strings.Contains(job.Err, "Einrichtung geändert – bitte Vorschau neu starten") {
		t.Fatalf("geänderte Einrichtung: %+v", job)
	}
	// Mit passendem Stand läuft er (und scheitert hier an der Fremddatenbank).
	h.syncRetro.start(id, &syncRetroJob{Dry: false, Started: time.Now(), Fingerprint: fp})
	h.syncRetroRun(id, false, "u")
	if job, _ := h.syncRetro.get(id); !strings.Contains(job.Err, "nicht erreichbar") {
		t.Fatalf("passende Einrichtung: %+v", job)
	}
	// Wartungssperre beim Start: auch die Vorschau läuft nicht.
	h.syncRunner = extsync.NewRunner(extsync.RunnerConfig{Store: h.syncStore(), Skip: func() bool { return true }})
	h.syncRetro.start(id, &syncRetroJob{Dry: true, Started: time.Now()})
	h.syncRetroRun(id, true, "u")
	if job, _ := h.syncRetro.get(id); job.Err != extsync.ErrMaintenance.Error() {
		t.Fatalf("Vorschau in der Wartung: %+v", job)
	}
}

// Schlusskorrektur E1–E3: ein fehlgeschlagener Auftrag meldet sich als Fehler
// (Statusleiste), lange Listen gesperrter Zeilen sind gekürzt, und im Entwurf
// gibt es kein „Jetzt anwenden“, sondern einen Hinweis.
func TestSyncRetroCardFailedCappedDraft(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncNewProfile(t, h, connID)
	h.syncRunner = extsync.NewRunner(extsync.RunnerConfig{Store: h.syncStore()}) // nicht gestartet
	status := func() string {
		w := syncDo(h.SyncRetroStatusFragment, "GET", "/sync/"+id+"/retro-status", id, nil, true)
		return w.Body.String()
	}
	h.syncRetro.start(id, &syncRetroJob{Dry: false, Finished: true, Err: "Fremddatenbank nicht erreichbar"})
	if body := status(); !strings.Contains(body, `data-retro-state="failed"`) {
		t.Errorf("fehlgeschlagen: %s", body)
	}
	fp, err := h.syncRetroFingerprint(context.Background(), syncGet(t, h, id))
	if err != nil {
		t.Fatal(err)
	}
	sum := &extsync.RetroSummary{BlockedMore: 7}
	for i := 0; i < extsync.MaxRetroBlocked; i++ {
		sum.Blocked = append(sum.Blocked, extsync.RetroBlocked{ForeignKey: fmt.Sprintf(`["%d"]`, i), Kind: extsync.RefSetup, Reason: "Rüstgrund fehlt"})
	}
	h.syncRetro.start(id, &syncRetroJob{Dry: true, Finished: true, Fingerprint: fp, Result: &extsync.Run{Retro: sum}})
	body := status() // neues Profil: Entwurf
	for _, want := range []string{fmt.Sprintf("%d lassen sich nicht umstellen", extsync.MaxRetroBlocked+7), "… und 7 weitere", "ungetestete Änderungen"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q fehlt", want)
		}
	}
	if strings.Contains(body, "Jetzt anwenden") {
		t.Error("„Jetzt anwenden“ im Entwurf")
	}
	if err := h.syncStore().SetState(context.Background(), id, extsync.StateTested, ""); err != nil {
		t.Fatal(err)
	}
	if body := status(); !strings.Contains(body, "Jetzt anwenden") || strings.Contains(body, "ungetestete Änderungen") {
		t.Error("getestet: „Jetzt anwenden“ fehlt oder Hinweis bleibt")
	}
}
