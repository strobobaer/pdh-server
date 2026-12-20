package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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

// ── Nachbesserungen nach der unabhängigen Prüfung: Rückfall und Austausch ─────────────────────────────────────────

// svcSwappedN8N: ein Auftrag für n8n im Zustand „Austausch begonnen“ mit einer vorhandenen Sicherung.
func svcSwappedN8N(a *updateAgent, x *svcFakeX) svcJob {
	dir := "/var/lib/pdh/svc-backup/pdh-admin-n8n/20261220-010101"
	j := svcJob{ID: "r1", Service: "pdh-admin-n8n", Held: "pdh-admin-n8n-pdhold", Art: svcArtCompose, OldImageID: svcTID("1"), OldImage: "n8nio/n8n:1.70.0",
		Project: "admin", ComposeSvc: "n8n", WorkDir: "/srv/admin", Files: []string{"/srv/admin/docker-compose.yml"}, Phase: svcPhChanged, Swapped: true,
		Target: "1.71.0", BackupDir: dir, StartedAt: a.now(),
		Backups: []svcBackupItem{{Src: "/var/lib/docker/volumes/n8n_data/_data", Tar: dir + "/0.tar"}}}
	x.files[dir+"/0.tar"] = "tar"
	return j
}

func svcNoDataTouched(t *testing.T, x *svcFakeX) {
	t.Helper()
	for _, l := range []string{"daten-leeren", "daten-zurueck", "alt-start", "alt-umbenennen"} {
		if x.has(l) {
			t.Errorf("trotz Prüffehler gelaufen: %s (%s)", l, x.labels())
		}
	}
}

// Befund 3: Ein Symlink im Datenpfad (auch in einer übergeordneten Komponente) verhindert das Leeren; sonst wird nie über
// eine Einhängegrenze hinweg gelöscht (find -xdev).
func TestSvcRollbackRefusesSymlinkedDataPath(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	j := svcSwappedN8N(a, x)
	x.links[j.Backups[0].Src] = true
	if err := a.svcRollback(context.Background(), &j); err == nil {
		t.Fatal("Rückfall meldet trotz Symlink keinen Fehler")
	}
	svcNoDataTouched(t, x)
}

func TestSvcRollbackFindStaysOnOneFilesystem(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	j := svcSwappedN8N(a, x)
	if err := a.svcRollback(context.Background(), &j); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(x.find("daten-leeren").Argv, " "); got != "find /var/lib/docker/volumes/n8n_data/_data -xdev -mindepth 1 -delete" {
		t.Errorf("daten-leeren: %s", got)
	}
}

// Befund 6: Scheitert das Anhalten bzw. Entfernen des laufenden Containers, wird nichts geleert und nichts gestartet.
func TestSvcRollbackComposeStopFailsKeepsData(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].Running = true // das Anhalten gelingt nicht: der Container läuft weiter
	x.failOn["neu-anhalten"] = true
	j := svcSwappedN8N(a, x)
	err := a.svcRollback(context.Background(), &j)
	if err == nil || !strings.Contains(err.Error(), "docker stop") {
		t.Fatalf("Fehler mit Anleitung erwartet: %v", err)
	}
	svcNoDataTouched(t, x)
	if x.has("tag-zurueck") {
		t.Errorf("Image zurückgetaggt: %s", x.labels())
	}
}

func TestSvcRollbackScriptRemoveFailsKeepsData(t *testing.T) {
	a, f, x := svcGrafanaEnv(t)
	old := f.cs["pdh-grafana"]
	delete(f.cs, "pdh-grafana")
	old.Name, old.Running = "pdh-grafana-pdhold", false
	f.cs["pdh-grafana-pdhold"] = old
	f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.3.0", ImageID: svcTID("2"), Running: true, StartedAt: "t1", HostNet: true, EnvPort: 3000}
	dir := "/var/lib/pdh/svc-backup/pdh-grafana/20261220-010101"
	x.files[dir+"/0.tar"] = "tar"
	x.failOn["neu-entfernen"] = true
	j := svcJob{ID: "g1", Service: "pdh-grafana", Art: svcArtScript, Script: "grafana", OldImageID: svcTID("1"), OldImage: "grafana/grafana-oss:11.2.0",
		Held: "pdh-grafana-pdhold", Swapped: true, Phase: svcPhChanged, BackupDir: dir,
		Backups: []svcBackupItem{{Src: "/var/lib/docker/volumes/pdh_grafana/_data", Tar: dir + "/0.tar"}}}
	err := a.svcRollback(context.Background(), &j)
	if err == nil || !strings.Contains(err.Error(), "docker rm -f") {
		t.Fatalf("Fehler mit Anleitung erwartet: %v", err)
	}
	svcNoDataTouched(t, x)
}

// Befund 9: Ein beschädigtes oder zu kleines Archiv wird vor dem Leeren erkannt – die Daten bleiben unberührt.
func TestSvcRollbackChecksArchiveBeforeClearing(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	j := svcSwappedN8N(a, x)
	x.failOn["tar-pruefen-rueck"] = true
	if err := a.svcRollback(context.Background(), &j); err == nil {
		t.Fatal("beschädigtes Archiv ohne Fehler")
	}
	svcNoDataTouched(t, x)

	a2, _, x2, _ := svcJobEnv(t)
	j2 := svcSwappedN8N(a2, x2)
	x2.sizes[j2.Backups[0].Tar] = 10
	if err := a2.svcRollback(context.Background(), &j2); err == nil {
		t.Fatal("zu kleines Archiv ohne Fehler")
	}
	svcNoDataTouched(t, x2)
}

// Befund 4: Lässt sich „Austausch begonnen“ nicht speichern, wird nicht ausgetauscht; der alte Dienst läuft wieder.
func TestSvcSwappedNotSavedAbortsBeforeSwap(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	a.stateWrite = func(path string, v any) error {
		if j, ok := v.(svcJob); ok && j.Swapped {
			return errors.New("Platte voll")
		}
		return writeStateJSON(path, v)
	}
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	if x.has("up") {
		t.Errorf("trotz fehlendem Speichern ausgetauscht: %s", x.labels())
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhBack || j.Swapped {
		t.Errorf("Auftrag: %+v", j)
	}
	if x.has("daten-leeren") || !x.has("alt-start") || !f.cs["pdh-admin-n8n"].Running {
		t.Errorf("Rückfall: %s", x.labels())
	}
}

// Befund 8: Wird ein Datenordner nach dem Anhalten zum Symlink, wird nichts gesichert oder ausgetauscht; der alte Dienst startet wieder.
func TestSvcMountProblemAfterStopAbortsSwap(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	c := f.cs["pdh-admin-n8n"]
	c.Mounts = append(c.Mounts, svcMount{Type: "bind", Source: "/srv/admin/data", Dest: "/d", RW: true})
	x.dirs["/srv/admin/data"] = true
	a.svc.statAt = time.Time{}
	hook := x.onRun
	x.onRun = func(label string, env, argv []string) {
		if label == "stop" {
			x.mu.Lock()
			x.links["/srv/admin/data"] = true
			x.mu.Unlock()
		}
		hook(label, env, argv)
	}
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	if x.has("tar") || x.has("up") || x.has("daten-leeren") {
		t.Errorf("trotz Problem weitergemacht: %s", x.labels())
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhBack || !x.has("alt-start") || !f.cs["pdh-admin-n8n"].Running {
		t.Errorf("Rückfall: %+v %s", j, x.labels())
	}
}

// ── n8n mit lokaler Postgres-Datenbank (0.82.300): Datenbank mitsichern und im Fehlerfall zurückspielen ──────────────

// svcRawN8N: n8n im Bridge-Netz; svcRawN8NNet mit Netz und extra_hosts.
func svcRawN8N(env ...string) svcContainer { return svcRawN8NNet("bridge", nil, "n8nio/n8n:1.70.0", env...) }

func svcRawN8NNet(mode string, extra []string, image string, env ...string) svcContainer {
	r := svcRawInspect{ID: strings.Repeat("ab", 32), Name: "/n8n"}
	r.Config.Image = image
	r.Config.Env = env
	r.HostConfig.NetworkMode = mode
	r.HostConfig.ExtraHosts = extra
	return svcFromRaw(r)
}

func TestSvcPgLocalDetection(t *testing.T) {
	base := func(host, db string, more ...string) []string {
		return append([]string{"DB_TYPE=postgresdb", "DB_POSTGRESDB_HOST=" + host, "DB_POSTGRESDB_DATABASE=" + db, "DB_POSTGRESDB_USER=n8n", "DB_POSTGRESDB_PASSWORD=geheim123"}, more...)
	}
	check := func(name string, c svcContainer) {
		if c.ExtDB || c.PgDB != "n8n" || c.PgUser != "n8n" || c.PgPort != 5432 {
			t.Errorf("%s: %+v", name, c)
		}
		if strings.Contains(fmt.Sprintf("%+v", c), "geheim123") {
			t.Errorf("%s: das Kennwort steht im Dienst", name)
		}
	}
	// Aus Sicht des Containers: Bridge-Adresse, host.docker.internal mit host-gateway und Host-Netz zählen als lokal.
	check("Bridge-Adresse", svcRawN8N(base("172.17.0.1", "n8n")...))
	check("host.docker.internal mit host-gateway", svcRawN8NNet("bridge", []string{"host.docker.internal:host-gateway"}, "n8nio/n8n:1.70.0", base("host.docker.internal", "n8n")...))
	for _, h := range []string{"127.0.0.1", "localhost", "::1", "host.docker.internal"} {
		check("Host-Netz "+h, svcRawN8NNet("host", nil, "n8nio/n8n:1.70.0", base(h, "n8n")...))
	}
	if c := svcRawN8NNet("host", nil, "n8nio/n8n:1.70.0", base("127.0.0.1", "n8n_prod", "DB_POSTGRESDB_PORT=5433")...); c.ExtDB || c.PgDB != "n8n_prod" || c.PgPort != 5433 {
		t.Errorf("Port: %+v", c)
	}
	// Befund 1: Im Bridge-Netz ist 127.0.0.1/localhost/::1 der Container selbst, nicht der Server; host.docker.internal
	// ohne Eintrag „host-gateway“ ebenso nicht belegt.
	for _, h := range []string{"127.0.0.1", "localhost", "::1", "host.docker.internal"} {
		if c := svcRawN8N(base(h, "n8n")...); !c.ExtDB || c.PgDB != "" {
			t.Errorf("Bridge-Netz %s gilt als lokal: %+v", h, c)
		}
	}
	// Systemdatenbanken und fehlende oder ungültige Rolle
	for _, db := range []string{"postgres", "template0", "template1"} {
		if c := svcRawN8NNet("host", nil, "n8nio/n8n:1.70.0", base("127.0.0.1", db)...); !c.ExtDB || c.PgDB != "" {
			t.Errorf("Systemdatenbank %s: %+v", db, c)
		}
	}
	for name, user := range map[string]string{"ohne Rolle": "", "Rolle mit Großbuchstaben": "N8N", "Rolle mit Semikolon": "n8n;x"} {
		env := []string{"DB_TYPE=postgresdb", "DB_POSTGRESDB_HOST=172.17.0.1", "DB_POSTGRESDB_DATABASE=n8n"}
		if name != "ohne Rolle" {
			env = append(env, "DB_POSTGRESDB_USER="+user)
		}
		if c := svcRawN8N(env...); !c.ExtDB || c.PgDB != "" {
			t.Errorf("%s: %+v", name, c)
		}
	}
	// Befund 5: Nur n8n; jeder andere Compose-Dienst mit denselben DB_*-Angaben bleibt extern.
	for _, img := range []string{"postgres-admin/other:1", "dpage/pgadmin4:8.12", "grafana/grafana-oss:11.2.0", "n8nio/n8n-runners:1.0"} {
		if c := svcRawN8NNet("bridge", nil, img, base("172.17.0.1", "n8n")...); !c.ExtDB || c.PgDB != "" {
			t.Errorf("Image %s: %+v", img, c)
		}
	}
	for name, env := range map[string][]string{
		"Fremd-Host":            base("10.0.0.5", "n8n"),
		"Name als Host":         base("db.example.com", "n8n"),
		"Host mit Anhang":       base("127.0.0.1.evil.example", "n8n"),
		"Name mit Grossbuchst.": base("172.17.0.1", "N8N"),
		"Name mit Semikolon":    base("172.17.0.1", "n8n;drop"),
		"Name mit Bindestrich":  base("172.17.0.1", "n8n-db"),
		"Name beginnt mit Zahl": base("172.17.0.1", "1n8n"),
		"Name leer":             base("172.17.0.1", ""),
		"Name zu lang":          base("172.17.0.1", "a"+strings.Repeat("b", 63)),
		"Host aus Datei":        {"DB_TYPE=postgresdb", "DB_POSTGRESDB_HOST_FILE=/run/s", "DB_POSTGRESDB_DATABASE=n8n", "DB_POSTGRESDB_USER=n8n"},
		"Kennwort aus Datei":    base("172.17.0.1", "n8n", "DB_POSTGRESDB_PASSWORD_FILE=/run/p"),
		"Port ungueltig":        base("172.17.0.1", "n8n", "DB_POSTGRESDB_PORT=abc"),
		"Port zu gross":         base("172.17.0.1", "n8n", "DB_POSTGRESDB_PORT=70000"),
		"MySQL":                 {"DB_TYPE=mysqldb", "DB_MYSQLDB_HOST=127.0.0.1", "DB_MYSQLDB_DATABASE=n8n"},
	} {
		if c := svcRawN8N(env...); !c.ExtDB || c.PgDB != "" {
			t.Errorf("%s bleibt nicht extern: %+v", name, c)
		}
	}
}

const svcTestCID = "abababababababababababab" // Container-ID des alten n8n in den Tests

// svcPgEnv: n8n mit lokaler Datenbank; „neu-anhalten“ hält den Container wirklich an (wie Docker).
func svcPgEnv(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeX) {
	t.Helper()
	a, f, x, _ := svcJobEnv(t)
	c := f.cs["pdh-admin-n8n"]
	c.PgDB, c.PgUser, c.PgPort, c.ID = "n8n", "n8n", 5432, svcTestCID
	hook := x.onRun
	x.onRun = func(label string, env, argv []string) {
		if label == "neu-anhalten" {
			f.mu.Lock()
			f.cs["pdh-admin-n8n"].Running = false
			f.mu.Unlock()
		}
		hook(label, env, argv)
	}
	a.svc.statAt = time.Time{}
	return a, f, x
}

func svcRunIdx(x *svcFakeX, label string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	for i, r := range x.runs {
		if r.Label == label {
			return i
		}
	}
	return -1
}

func svcNoPassword(t *testing.T, x *svcFakeX) {
	t.Helper()
	for _, r := range x.runs {
		all := strings.ToLower(strings.Join(append(append([]string{}, r.Env...), r.Argv...), " "))
		if strings.Contains(all, "geheim") || strings.Contains(all, "password") || strings.Contains(all, "pgpass") {
			t.Errorf("Kennwort oder Kennwortbezug im Befehl %s: %v %v", r.Label, r.Env, r.Argv)
		}
	}
}

func TestSvcPgUpdateOK(t *testing.T) {
	a, f, x := svcPgEnv(t)
	if it := svcN8N(t, a); !it.Managed || !it.CanUpdate {
		t.Fatalf("n8n mit lokaler Datenbank ist nicht verwaltet: %+v", it)
	}
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	j := a.svcJobSnapshot()
	if j.Phase != svcPhDone || !j.OK {
		t.Fatalf("Auftrag: %+v", j)
	}
	want := "mkdir,cp-orig,cp-neu,zwischen-weg,tag-alt,pull,stop,tar,tar-pruefen,db-besitzer,db-sichern,db-pruefen,up"
	if got := x.labels(); got != want {
		t.Errorf("Schritte:\n got %s\nwant %s", got, want)
	}
	dump := j.BackupDir + "/db.dump"
	if got := strings.Join(x.find("db-besitzer").Argv, "|"); got != "/bin/sh|-c|"+svcPgOwnerScript+"|sh|5432|n8n|n8n" {
		t.Errorf("db-besitzer: %s", got)
	}
	if j.DBSHA == "" || j.PgUser != "n8n" || j.ContainerID != svcTestCID {
		t.Errorf("Auftrag ohne Prüfsumme, Rolle oder Container-ID: %+v", j)
	}
	if got := strings.Join(x.find("db-sichern").Argv, "|"); got != "/bin/sh|-c|"+svcPgDumpScript+"|sh|5432|n8n|"+dump || j.DBDump != dump {
		t.Errorf("db-sichern: %s (DBDump %s)", got, j.DBDump)
	}
	if got := strings.Join(x.find("db-pruefen").Argv, "|"); got != "/bin/sh|-c|"+svcPgListScript+"|sh|"+dump {
		t.Errorf("db-pruefen: %s", got)
	}
	if !f.cs["pdh-admin-n8n"].Running {
		t.Error("n8n läuft nicht")
	}
	svcNoPassword(t, x)
}

// Dump scheitert, ist leer oder von pg_restore nicht lesbar: kein Austausch, der alte Dienst läuft weiter.
func TestSvcPgDumpProblemsAbortBeforeSwap(t *testing.T) {
	for name, prep := range map[string]func(x *svcFakeX){
		"Dump scheitert":      func(x *svcFakeX) { x.failOn["db-sichern"] = true },
		"pg_restore -l fehlt": func(x *svcFakeX) { x.failOn["db-pruefen"] = true },
		"Dump leer": func(x *svcFakeX) {
			hook := x.onRun
			x.onRun = func(label string, env, argv []string) {
				if label == "db-sichern" {
					x.mu.Lock()
					x.sizes[argv[len(argv)-1]] = 0
					x.mu.Unlock()
				}
				hook(label, env, argv)
			}
		},
	} {
		a, f, x := svcPgEnv(t)
		prep(x)
		if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, l := range []string{"up", "db-zurueck", "daten-leeren", "daten-zurueck"} {
			if x.has(l) {
				t.Errorf("%s: trotz Fehler gelaufen: %s (%s)", name, l, x.labels())
			}
		}
		if j := a.svcJobSnapshot(); j.Phase != svcPhBack || j.Swapped || j.OK {
			t.Errorf("%s: Auftrag %+v", name, j)
		}
		if !x.has("alt-start") || !f.cs["pdh-admin-n8n"].Running || f.cs["pdh-admin-n8n"].ImageID != svcTID("1") {
			t.Errorf("%s: alter Dienst läuft nicht weiter: %s", name, x.labels())
		}
		svcNoPassword(t, x)
	}
}

// Rückfall nach gescheiterter Prüfung: erst alles prüfen, dann die Datenbank zurückspielen, dann die Ordner.
func TestSvcPgRollbackRestoresDatabaseFirst(t *testing.T) {
	a, f, x := svcPgEnv(t)
	delete(f.httpBody, "http://127.0.0.1:5678/healthz")
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhBack {
		t.Fatalf("Auftrag: %+v", j)
	}
	chk, db, leer := svcRunIdx(x, "db-pruefen-rueck"), svcRunIdx(x, "db-zurueck"), svcRunIdx(x, "daten-leeren")
	if chk < 0 || db < 0 || leer < 0 || !(chk < db && db < leer) {
		t.Fatalf("Reihenfolge: prüfen %d, Datenbank %d, Ordner %d (%s)", chk, db, leer, x.labels())
	}
	j := a.svcJobSnapshot()
	if got := strings.Join(x.find("db-zurueck").Argv, "|"); got != "/bin/sh|-c|"+svcPgRestoreScript+"|sh|5432|n8n|"+j.BackupDir+"/db.dump" {
		t.Errorf("db-zurueck: %s", got)
	}
	if !strings.Contains(svcPgRestoreScript, `pg_restore -p "$1" --clean --if-exists --single-transaction -d "$2"`) || !strings.Contains(svcPgRestoreScript, "runuser -u postgres --") {
		t.Errorf("Wiederherstellung: %s", svcPgRestoreScript)
	}
	svcNoPassword(t, x)
}

func svcSwappedPG(a *updateAgent, x *svcFakeX) svcJob {
	j := svcSwappedN8N(a, x)
	j.PgDB, j.PgUser, j.PgPort, j.DBDump, j.ContainerID = "n8n", "n8n", 5432, j.BackupDir+"/db.dump", svcTestCID
	x.files[j.DBDump] = "dump"
	j.DBSHA = fmt.Sprintf("%x", sha256.Sum256([]byte("dump")))
	return j
}

func svcNoDBRestore(t *testing.T, x *svcFakeX) {
	t.Helper()
	svcNoDataTouched(t, x)
	if x.has("db-zurueck") {
		t.Errorf("pg_restore trotz Prüffehler: %s", x.labels())
	}
}

// Rollback: gescheiterter Stopp (läuft noch) → kein pg_restore, kein Start.
func TestSvcPgRollbackStopFailsNoRestore(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].Running = true
	x.failOn["neu-anhalten"] = true
	j := svcSwappedPG(a, x)
	if err := a.svcRollback(context.Background(), &j); err == nil || !strings.Contains(err.Error(), "docker stop") {
		t.Fatalf("Fehler mit Anleitung erwartet: %v", err)
	}
	svcNoDBRestore(t, x)
	// Das Anhalten „gelingt“, der Container läuft aber nachweislich noch: ebenfalls nichts.
	a2, f2, x2, _ := svcJobEnv(t)
	f2.cs["pdh-admin-n8n"].Running = true
	j2 := svcSwappedPG(a2, x2)
	if err := a2.svcRollback(context.Background(), &j2); err == nil || !strings.Contains(err.Error(), "läuft noch") {
		t.Fatalf("Fehler erwartet: %v", err)
	}
	svcNoDBRestore(t, x2)
}

// Rollback: fehlende oder defekte Sicherung der Datenbank → kein pg_restore, nichts geleert, der Dienst bleibt gestoppt.
func TestSvcPgRollbackBadDumpKeepsServiceStopped(t *testing.T) {
	cases := map[string]func(x *svcFakeX, j *svcJob){
		"fehlt":           func(x *svcFakeX, j *svcJob) { delete(x.files, j.DBDump) },
		"leer":            func(x *svcFakeX, j *svcJob) { x.sizes[j.DBDump] = 0 },
		"nicht lesbar":    func(x *svcFakeX, j *svcJob) { x.failOn["db-pruefen-rueck"] = true },
		"nie gespeichert": func(x *svcFakeX, j *svcJob) { j.DBDump = "" },
		"Pfad fremd":      func(x *svcFakeX, j *svcJob) { j.DBDump = "/tmp/db.dump"; x.files[j.DBDump] = "dump" },
		// Befund 2: ein gültiger, aber fremder Dump besteht die Prüfung nicht
		"Prüfsumme weicht ab":   func(x *svcFakeX, j *svcJob) { x.files[j.DBDump] = "Dump eines anderen Auftrags" },
		"ohne Prüfsumme":        func(x *svcFakeX, j *svcJob) { j.DBSHA = "" },
		"andere Datenbank":      func(x *svcFakeX, j *svcJob) { x.dbNames[j.DBDump] = "nextcloud" },
		// Befund 1: Datenbank fehlt, ist eine Systemdatenbank oder gehört einer anderen Rolle
		"Besitzer stimmt nicht": func(x *svcFakeX, j *svcJob) { x.failOn["db-besitzer-rueck"] = true },
		"Systemdatenbank":       func(x *svcFakeX, j *svcJob) { j.PgDB = "postgres" },
		"Rolle ungültig":        func(x *svcFakeX, j *svcJob) { j.PgUser = "n8n;x" },
		"Container-ID fehlt":    func(x *svcFakeX, j *svcJob) { j.ContainerID = "" },
	}
	for name, mod := range cases {
		a, f, x, _ := svcJobEnv(t)
		f.cs["pdh-admin-n8n"].Running = false
		j := svcSwappedPG(a, x)
		mod(x, &j)
		err := a.svcRollback(context.Background(), &j)
		// Ein Pfad außerhalb des Sicherungsordners macht schon den Auftrag ungültig („ungültiger Auftrag“, nichts läuft).
		if err == nil || (name != "Pfad fremd" && name != "Systemdatenbank" && name != "Rolle ungültig" && name != "Container-ID fehlt" && !strings.Contains(err.Error(), "von Hand prüfen")) {
			t.Errorf("%s: Fehler mit Hinweis erwartet: %v", name, err)
		}
		svcNoDBRestore(t, x)
		if f.cs["pdh-admin-n8n"].Running {
			t.Errorf("%s: der Dienst wurde gestartet", name)
		}
	}
}

// Rollback: scheitert pg_restore, werden die Ordner nicht angefasst und der Dienst nicht gestartet.
func TestSvcPgRollbackRestoreFailsStaysStopped(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].Running = false
	x.failOn["db-zurueck"] = true
	j := svcSwappedPG(a, x)
	err := a.svcRollback(context.Background(), &j)
	if err == nil || !strings.Contains(err.Error(), "von Hand prüfen (Sicherung: "+j.BackupDir+")") {
		t.Fatalf("Fehler erwartet: %v", err)
	}
	svcNoDataTouched(t, x)
	if f.cs["pdh-admin-n8n"].Running || x.has("tag-zurueck") {
		t.Errorf("Dienst gestartet oder Image zurückgetaggt: %s", x.labels())
	}
}

// Befund 1: Besitzerprüfung vor dem Sichern – Datenbank fehlt oder gehört einer anderen Rolle: kein Dump, kein Austausch.
func TestSvcPgOwnerMismatchAbortsBeforeDump(t *testing.T) {
	a, f, x := svcPgEnv(t)
	x.failOn["db-besitzer"] = true
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"db-sichern", "up", "db-zurueck", "daten-leeren"} {
		if x.has(l) {
			t.Errorf("trotz falschem Besitzer gelaufen: %s (%s)", l, x.labels())
		}
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhBack || !x.has("alt-start") || !f.cs["pdh-admin-n8n"].Running {
		t.Errorf("Rückfall: %+v %s", j, x.labels())
	}
}

// Befund 1: Das Skript fragt Datenbank, Systemdatenbanken und Besitzer ab; Name, Rolle und Port nur als Argumente.
func TestSvcPgOwnerScriptShape(t *testing.T) {
	for _, w := range []string{"pg_database", "NOT IN ('postgres','template0','template1')", "pg_get_userbyid(datdba)", "ON_ERROR_STOP=1", "runuser -u postgres --", `-v db="$2"`, `-v owner="$3"`} {
		if !strings.Contains(svcPgOwnerScript, w) {
			t.Errorf("Skript ohne %q", w)
		}
	}
}

// Befund 5: Nur n8n – jeder andere Auftrag mit Datenbankangaben ist ungültig, auch im Rückfall.
func TestSvcPgOnlyForN8N(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	j := svcSwappedPG(a, x)
	j.OldImage = "dpage/pgadmin4:8.12"
	if err := a.svcRollback(context.Background(), &j); err == nil {
		t.Fatal("Auftrag für einen anderen Dienst ohne Fehler")
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
	// und die Planung: ein anderer Dienst mit Datenbankangaben gilt nicht als verwaltet
	a2, f2, _, _ := svcJobEnv(t)
	c := f2.cs["pdh-admin-n8n"]
	c.PgDB, c.PgUser, c.PgPort, c.ID = "n8n", "n8n", 5432, svcTestCID
	c.Image = "n8nio/n8n-runners:1.70.0"
	a2.svc.statAt = time.Time{}
	if it := svcN8N(t, a2); it.Managed && it.CanUpdate {
		t.Errorf("anderer Dienst mit Datenbankangaben ist verwaltet: %+v", it)
	}
}

// Befund 3: Der Stopp gilt nur, wenn weder die gespeicherte ID noch der Name noch das Compose-Label einen laufenden Container nennen.
func TestSvcPgRollbackStopCheckByIDAndLabel(t *testing.T) {
	// ein umbenannter Container mit der gespeicherten ID läuft noch (der Dienst unter dem Namen fehlt)
	a, f, x, _ := svcJobEnv(t)
	delete(f.cs, "pdh-admin-n8n")
	f.cs["n8n-umbenannt"] = &svcContainer{Name: "n8n-umbenannt", ID: svcTestCID, Running: true}
	j := svcSwappedPG(a, x)
	if err := a.svcRollback(context.Background(), &j); err == nil {
		t.Fatal("Rollback trotz laufendem Container mit der ID")
	}
	svcNoDBRestore(t, x)
	// ein anderer Container mit demselben Compose-Projekt und -Dienst läuft
	a2, f2, x2, _ := svcJobEnv(t)
	f2.cs["pdh-admin-n8n"].Running = false
	f2.cs["n8n-neu"] = &svcContainer{Name: "n8n-neu", ID: "cdcdcdcdcdcdcdcdcdcdcdcd", Project: "admin", Service: "n8n", Running: true}
	j2 := svcSwappedPG(a2, x2)
	if err := a2.svcRollback(context.Background(), &j2); err == nil {
		t.Fatal("Rollback trotz laufendem Container mit demselben Compose-Dienst")
	}
	svcNoDBRestore(t, x2)
	// ein neu startender Container zählt als laufend
	a3, f3, x3, _ := svcJobEnv(t)
	f3.cs["pdh-admin-n8n"].Running, f3.cs["pdh-admin-n8n"].Restarting = false, true
	j3 := svcSwappedPG(a3, x3)
	if err := a3.svcRollback(context.Background(), &j3); err == nil {
		t.Fatal("Rollback trotz neu startendem Container")
	}
	svcNoDBRestore(t, x3)
	// ohne gespeicherte ID lässt sich der Stopp nicht belegen
	a4, f4, _, _ := svcJobEnv(t)
	f4.cs["pdh-admin-n8n"].Running = false
	if a4.svcPgStopped(context.Background(), &svcJob{Service: "pdh-admin-n8n"}) {
		t.Error("Stopp ohne Container-ID gilt als belegt")
	}
	// Ist der Container verschwunden (auch die ID existiert nicht mehr), darf zurückgespielt werden.
	a5, f5, x5, _ := svcJobEnv(t)
	delete(f5.cs, "pdh-admin-n8n")
	x5.onRun = nil // die Attrappe von Docker kennt den gelöschten Container nicht
	j5 :=svcSwappedPG(a5, x5)
	_ = a5.svcRollback(context.Background(), &j5)
	if !x5.has("db-zurueck") {
		t.Errorf("trotz belegtem Stopp nicht zurückgespielt: %s", x5.labels())
	}
}

// Ein Auftrag mit ungültigem Datenbanknamen führt nichts aus.
func TestSvcPgInvalidJobRunsNothing(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	j := svcSwappedPG(a, x)
	j.PgDB = "n8n;drop"
	if err := a.svcRollback(context.Background(), &j); err == nil {
		t.Fatal("ungültiger Auftrag ohne Fehler")
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
}
