package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Nachbesserungen nach der Prüfung: Haken nur mit festen Tags, externe Datenbank, geteilte Ordner, Skripte nur im Stand der
// Versionsverwaltung, Rückfall erst nach den laufenden Einheiten, Haken-Lauf verwirft statt nachzuholen.

func svcItemOf(t *testing.T, a *updateAgent, key string) svcItemView {
	t.Helper()
	for _, it := range a.svcBuildStatus(context.Background(), false).Items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("%s nicht in der Liste", key)
	return svcItemView{}
}

func TestSvcEnvExtDB(t *testing.T) {
	for e, want := range map[string]bool{
		"DB_TYPE=postgresdb":                   true,
		"DB_TYPE=mysqldb":                      true,
		"DB_TYPE=sqlite":                       false,
		"DB_TYPE=sqlite3":                      false,
		"DB_TYPE=":                             false,
		"DB_POSTGRESDB_HOST=127.0.0.1":         true,
		"DB_POSTGRESDB_HOST_FILE=/run/secrets": true,
		"DB_POSTGRESDB_PASSWORD=geheim":        false,
		"N8N_HOST=x":                           false,
		"PATH=/usr/bin":                        false,
	} {
		if got := svcEnvExtDB(e); got != want {
			t.Errorf("%q: %v, erwartet %v", e, got, want)
		}
	}
	c := svcFromRaw(svcRawInspect{Name: "/n8n"})
	if c.ExtDB {
		t.Error("ohne Umgebung ist die Datenbank nicht extern")
	}
	r := svcRawInspect{Name: "/n8n"}
	r.Config.Env = []string{"DB_TYPE=postgresdb", "DB_POSTGRESDB_HOST=127.0.0.1", "DB_POSTGRESDB_PASSWORD=geheim"}
	if c := svcFromRaw(r); !c.ExtDB {
		t.Error("externe Datenbank nicht erkannt")
	}
}

// B2: Dienste mit externer Datenbank sind nicht „verwaltet“: Befehle statt Knopf und Haken, klarer Text.
func TestSvcExternalDBNotManaged(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].ExtDB = true
	a.svc.statAt = time.Time{}
	it := svcN8N(t, a)
	if it.Managed || it.CanUpdate || !strings.Contains(it.NoUpdate, "Datenbank liegt außerhalb des Dienstes") || !strings.Contains(it.NoUpdate, "erst die Datenbank sichern") {
		t.Fatalf("Ansicht: %+v", it)
	}
	if len(it.Steps) == 0 {
		t.Error("ohne Knopf fehlen die Befehle zum Kopieren")
	}
	runs := len(x.runs)
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err == nil {
		t.Fatal("n8n mit externer Datenbank wurde gestartet")
	}
	// auch der Haken fasst ihn nicht an
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Auto = true })
	a.svcAfterPDHUpdate()
	a.svcAutoRun()
	if len(x.runs) != runs {
		t.Errorf("es lief etwas: %s", x.labels())
	}
}

// B1: Der Haken fasst nur feste, nummerierte Tags an; bewegliche Tags nur per Knopf mit Rückfrage.
func TestSvcAutoNeverTouchesMovingTags(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].Image = "n8nio/n8n:latest"
	f.localDig = "sha256:" + strings.Repeat("b", 64)
	a.svc.checkAt, a.svc.statAt = time.Time{}, time.Time{}
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it := svcN8N(t, a)
	if !strings.HasPrefix(it.Target, "digest:") {
		t.Fatalf("Ansicht: %+v", it)
	}
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Auto = true })
	a.svc.checkAt = time.Time{}
	a.svcAfterPDHUpdate()
	a.svcAutoRun()
	if x.has("up") || x.has("pull") {
		t.Errorf("Haken hat einen beweglichen Tag angefasst: %s", x.labels())
	}
	// planen mit Quelle „Haken“ wird abgewiesen, per Knopf kommt die Rückfrage
	svcs, _ := a.svcDetect(context.Background(), true)
	var s svcService
	for _, c := range svcs {
		if c.Key == "pdh-admin-n8n" {
			s = c
		}
	}
	if _, err := a.svcPlanFor(context.Background(), s, svcUpdateReq{Service: s.Key, Expect: it.Target, Source: svcSrcAuto}); err == nil || !strings.Contains(svcErrText(err), "nur per Knopf") {
		t.Errorf("Haken-Plan: %v", err)
	}
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: s.Key, Expect: it.Target})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "beweglichen Tag") {
		t.Errorf("Knopf ohne Rückfrage: %v", err)
	}
}

func TestSvcAutoOKOnlyFixedNumberedMinor(t *testing.T) {
	e := &svcEntry{}
	fixed := svcService{Ref: svcImageRef{"docker.io", "n8nio/n8n", "1.70.0"}}
	neu := svcItemView{Target: "1.71.0", State: svcStNeu}
	if !svcAutoOK(fixed, neu, e) {
		t.Error("fester Tag mit Nebenversion muss gehen")
	}
	if svcAutoOK(fixed, svcItemView{Target: "2.0.0", State: svcStHaupt, Major: true}, e) {
		t.Error("Hauptversion")
	}
	if svcAutoOK(svcService{Ref: svcImageRef{"docker.io", "n8nio/n8n", "latest"}, Moving: true}, svcItemView{Target: "digest:abc", State: svcStNeu}, e) {
		t.Error("latest")
	}
	if svcAutoOK(svcService{Ref: svcImageRef{"docker.io", "n8nio/n8n", "1"}}, neu, e) {
		t.Error("bloße Zahl")
	}
	if svcAutoOK(fixed, neu, &svcEntry{Failed: map[string]string{"1.71.0": "x"}}) {
		t.Error("früher gescheitert")
	}
}

// Punkt 5: geteilte Ordner sind keine Datenpfade; Dienst gilt als nicht verwaltet.
func TestSvcSharedFoldersNotManaged(t *testing.T) {
	for _, src := range []string{"/home/x/data", "/srv/pdh-nas/daten", "/var/lib/pdh/svc-backup/x", "/var/lib/pdh-dr/y", "/mnt/nas/z"} {
		a, f, x, _ := svcJobEnv(t)
		c := f.cs["pdh-admin-n8n"]
		c.Mounts = append(c.Mounts, svcMount{Type: "bind", Source: src, Dest: "/x", RW: true})
		x.dirs[src] = true
		a.svc.statAt = time.Time{}
		if it := svcN8N(t, a); it.Managed || it.CanUpdate || !strings.Contains(it.NoUpdate, "nicht sichert") {
			t.Errorf("%s: %+v", src, it)
		}
		if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err == nil {
			t.Errorf("%s: gestartet", src)
		}
		if x.has("tar") || x.has("up") {
			t.Errorf("%s: es lief etwas: %s", src, x.labels())
		}
	}
	// ein Volume, das auch ein anderer Container benutzt
	a, f, _, _ := svcJobEnv(t)
	f.addCompose("pdh-admin-other", "other", "busybox:1.36") // hängt am selben Volume n8n_data
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); it.Managed || !strings.Contains(it.NoUpdate, "anderen Container") {
		t.Errorf("geteiltes Volume: %+v", it)
	}
}

// Punkt 4: ein Ordner hinter einem Symlink oder ein fehlender Ordner ist ein Problem, kein stilles Überspringen.
func TestSvcSymlinkAndMissingFolderAreProblems(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	c := f.cs["pdh-admin-n8n"]
	c.Mounts = append(c.Mounts, svcMount{Type: "bind", Source: "/srv/admin/data", Dest: "/d", RW: true})
	x.dirs["/srv/admin/data"] = true
	x.links["/srv/admin/data"] = true
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); it.Managed || !strings.Contains(it.NoUpdate, "Symlink") {
		t.Errorf("Symlink: %+v", it)
	}
	delete(x.links, "/srv/admin/data")
	delete(x.dirs, "/srv/admin/data")
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); it.Managed || !strings.Contains(it.NoUpdate, "fehlt") {
		t.Errorf("fehlender Ordner: %+v", it)
	}
	// eine Datei (Socket) bleibt keine Daten und kein Problem
	c.Mounts[len(c.Mounts)-1].Source = "/srv/admin/sock"
	x.files["/srv/admin/sock"] = ""
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); !it.Managed {
		t.Errorf("Socket: %+v", it)
	}
}

// Zusatz 2 und 3: Ollama in Compose wird nicht verwaltet; ohne Gesundheitsadresse gibt es keinen Knopf.
func TestSvcOllamaAndNoHealthNotManaged(t *testing.T) {
	a, f, _, _ := svcJobEnv(t)
	f.addCompose("pdh-admin-ollama", "ollama", "ollama/ollama:0.5.0")
	f.cs["pdh-admin-ollama"].Ports = map[int]int{11434: 11434}
	f.cs["pdh-admin-ollama"].Mounts = nil
	a.svc.statAt = time.Time{}
	if it := svcItemOf(t, a, "pdh-admin-ollama"); it.Managed || it.CanUpdate {
		t.Errorf("Ollama: %+v", it)
	}
	f.cs["pdh-admin-n8n"].Ports = nil // keine Gesundheitsadresse
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); it.Managed || !strings.Contains(it.NoUpdate, "Gesundheitsadresse") {
		t.Errorf("ohne Gesundheitsadresse: %+v", it)
	}
	f.cs["pdh-admin-n8n"].Health = "healthy" // Docker-Healthcheck genügt
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); !it.Managed {
		t.Errorf("mit Docker-Healthcheck: %+v", it)
	}
}

// Punkt 6: Das Skript läuft als root – es muss dem Stand der Versionsverwaltung entsprechen.
func TestSvcScriptMustMatchHEAD(t *testing.T) {
	a, _, x := svcGrafanaEnv(t)
	x.failOn["skript-pruefen"] = true
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-grafana", Expect: "11.3.0"})
	if err == nil || !strings.Contains(svcErrText(err), "weicht vom Stand der Versionsverwaltung ab") {
		t.Fatalf("Skript verändert: %v", err)
	}
	for _, l := range []string{"mkdir", "stop", "tar", "rename", "skript"} {
		if x.has(l) {
			t.Errorf("trotz verändertem Skript gelaufen: %s", x.labels())
		}
	}
	if r := x.find("skript-pruefen"); len(r.Argv) < 8 || r.Argv[0] != "git" || r.Argv[len(r.Argv)-1] != "scripts/install-grafana.sh" || !strings.Contains(strings.Join(r.Argv, " "), "diff --quiet HEAD --") {
		t.Errorf("Prüfung: %v", r.Argv)
	}
	// code-server: auch das Dockerfile gehört dazu
	a2, _, x2, _ := svcJobEnv(t)
	x2.files["/home/pdh/pdh/scripts/install-code-server.sh"] = "#!/bin/bash"
	if err := a2.svcScriptsClean(context.Background(), "codeserver"); err != nil {
		t.Fatal(err)
	}
	if r := x2.find("skript-pruefen"); !strings.Contains(strings.Join(r.Argv, " "), "scripts/install-code-server.sh Dockerfile") {
		t.Errorf("code-server-Prüfung: %v", r.Argv)
	}
}

// Das Skript wird zwischen Prüfung und Lauf noch einmal geprüft (nach dem Austausch → Rückfall, Skript läuft nie).
func TestSvcScriptChangedBeforeRunRollsBack(t *testing.T) {
	a, f, x := svcGrafanaEnv(t)
	x.failNth["skript-pruefen"] = 3 // 1: Plan, 2: Beginn des Auftrags, 3: unmittelbar vor dem Lauf
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-grafana", Expect: "11.3.0"}); err != nil {
		t.Fatal(err)
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhBack {
		t.Fatalf("Auftrag: %+v", j)
	}
	if x.has("skript") {
		t.Error("das veränderte Skript ist gelaufen")
	}
	if c := f.cs["pdh-grafana"]; c == nil || c.ImageID != svcTID("1") || !c.Running {
		t.Errorf("alter Container nicht zurück: %+v", c)
	}
}

// Punkt 7: Der Rückfall wartet auf alle Einheiten des Auftrags und beginnt erst danach.
func TestSvcRollbackWaitsForUnits(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	delete(f.httpBody, "http://127.0.0.1:5678/healthz")
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	if len(x.idleWaits) != 1 {
		t.Fatalf("Warten auf Einheiten: %v", x.idleWaits)
	}
	before := x.runs[:x.idleWaits[0]]
	for _, r := range before {
		switch r.Label {
		case "neu-anhalten", "daten-leeren", "daten-zurueck", "tag-zurueck", "alt-start", "compose-zurueck":
			t.Errorf("Rückfallschritt %s vor dem Warten", r.Label)
		}
	}
	if !x.has("alt-start") {
		t.Error("kein Rückfall")
	}
}

// Punkt 8: Ein offener Auftrag wird vom Haken-Lauf nie überschrieben.
func TestSvcAutoRunSkipsOpenJob(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	open := svcJob{ID: "offen", Service: "pdh-admin-n8n", Phase: svcPhChanged, Step: "Daten werden gesichert"}
	a.svcJobPut(open)
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Auto = true })
	a.svcAfterPDHUpdate()
	a.svcAutoRun()
	if got := a.svcJobSnapshot(); got.ID != "offen" || got.Phase != svcPhChanged {
		t.Errorf("Auftrag überschrieben: %+v", got)
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
	st := a.svcSnapshot()
	if st.AutoPending || st.Services["pdh-admin-n8n"].Last == nil || !strings.Contains(st.Services["pdh-admin-n8n"].Last.Message, "Nicht aktualisiert") {
		t.Errorf("Vermerk fehlt: %+v pending=%v", st.Services["pdh-admin-n8n"].Last, st.AutoPending)
	}
}

// Punkt 9: Ein ausgelassener Lauf wird verworfen und vermerkt – auch beim Start des Agenten.
func TestSvcAutoPendingDiscarded(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	t.Setenv("PDH_DR_STATE_DIR", t.TempDir())
	a.svcStateUpdate(func(s *svcState) {
		a.svcEntryOf(s, "pdh-admin-n8n").Auto = true
		s.AutoPending = true
	})
	a.svcResume()
	st := a.svcSnapshot()
	if st.AutoPending || st.Services["pdh-admin-n8n"].Last == nil || !strings.Contains(st.Services["pdh-admin-n8n"].Last.Message, "neu gestartet") {
		t.Errorf("Start: %+v pending=%v", st.Services["pdh-admin-n8n"].Last, st.AutoPending)
	}
	// Sperre bleibt belegt: nach den Versuchen verwerfen
	release, _ := a.lockTryExclusive(lockOS)
	defer release()
	a.svcStateUpdate(func(s *svcState) { s.AutoPending = true })
	a.svcAutoRun()
	st = a.svcSnapshot()
	if st.AutoPending || !strings.Contains(st.Services["pdh-admin-n8n"].Last.Message, "Sperre") {
		t.Errorf("Sperre: %+v pending=%v", st.Services["pdh-admin-n8n"].Last, st.AutoPending)
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
}

// Rückfall bei Skript-Diensten setzt die Festlegung ohne das Skript zurück.
func TestSvcRollbackResetsPinWithoutScript(t *testing.T) {
	a, _, x := svcGrafanaEnv(t)
	j := svcJob{ID: "p1", Service: "pdh-grafana", Art: svcArtScript, Script: "grafana", OldImageID: svcTID("1"), OldImage: "grafana/grafana-oss:11.2.0",
		Held: "pdh-grafana-pdhold", Swapped: true, Phase: svcPhChanged, OldPin: "grafana/grafana-oss:11.2.0", BackupDir: "/var/lib/pdh/svc-backup/pdh-grafana/20261220-010101"}
	if err := a.svcRollback(context.Background(), &j); err != nil {
		t.Fatal(err)
	}
	r := x.find("pin-zurueck")
	if len(r.Argv) == 0 || r.Argv[0] != "cp" || r.Argv[len(r.Argv)-1] != "/etc/pdh/grafana.image" {
		t.Errorf("Festlegung: %v", r.Argv)
	}
	for _, rr := range x.runs {
		if rr.Argv[0] == "/bin/bash" {
			t.Errorf("Skript im Rückfall: %v", rr.Argv)
		}
	}
}
