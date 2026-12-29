package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/mirror"
)

func TestSchemaBehind(t *testing.T) {
	cases := []struct {
		name        string
		pending     []string
		initialized bool
		want        bool
	}{
		{"nicht initialisiert", []string{"001.sql"}, false, false},
		{"keine offenen", nil, true, false},
		{"offene", []string{"042_x.sql"}, true, true},
	}
	for _, c := range cases {
		if got := schemaBehind(c.pending, c.initialized); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHAConfigured(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PDH_HA_ETC", dir)
	if haConfigured() {
		t.Fatal("leerer Ordner: nicht eingerichtet")
	}
	if err := os.WriteFile(filepath.Join(dir, "node.json"), []byte(`{"id":"a"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !haConfigured() {
		t.Fatal("node.json vorhanden: eingerichtet")
	}
	t.Setenv("PDH_HA_ETC", filepath.Join(dir, "fehlt"))
	if haConfigured() {
		t.Fatal("Ordner fehlt: nicht eingerichtet")
	}
	// Ordner 0700 root, Dienstbenutzer pdh: keine Berechtigung = pdh-ha installiert
	old := haStat
	t.Cleanup(func() { haStat = old })
	haStat = func(string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "stat", Path: "node.json", Err: fs.ErrPermission}
	}
	if !haConfigured() {
		t.Fatal("keine Berechtigung: als eingerichtet werten")
	}
}

func TestDetectWithRetry(t *testing.T) {
	errDB := errors.New("weg")
	calls := 0
	m, err := detectWithRetry(3, time.Millisecond, func() (mirror.Mode, error) {
		calls++
		if calls < 3 {
			return mirror.Normal, errDB
		}
		return mirror.ReadOnly, nil
	})
	if err != nil || m != mirror.ReadOnly || calls != 3 {
		t.Fatalf("m=%v err=%v calls=%d", m, err, calls)
	}
	calls = 0
	_, err = detectWithRetry(3, time.Millisecond, func() (mirror.Mode, error) { calls++; return mirror.Normal, errDB })
	if !errors.Is(err, errDB) || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	calls = 0
	if m, err := detectWithRetry(3, time.Hour, func() (mirror.Mode, error) { calls++; return mirror.Normal, nil }); err != nil || m != mirror.Normal || calls != 1 {
		t.Fatalf("sofort: m=%v err=%v calls=%d", m, err, calls)
	}
}

func TestWatchSchemaCatchUp(t *testing.T) {
	seq := []schemaState{{Behind: true}, {Behind: true}, {}}
	i, done := 0, 0
	watchSchemaCatchUp(context.Background(), time.Millisecond, func(context.Context) (schemaState, error) {
		s := seq[i]
		i++
		return s, nil
	}, func() { done++ })
	if done != 1 || i != 3 {
		t.Fatalf("done=%d Prüfungen=%d", done, i)
	}
}

func TestWatchSchemaCatchUpErrorsKeepWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checks, done := 0, 0
	watchSchemaCatchUp(ctx, time.Millisecond, func(context.Context) (schemaState, error) {
		checks++
		if checks == 5 {
			cancel()
		}
		return schemaState{}, errors.New("datenbank weg")
	}, func() { done++ })
	if done != 0 || checks != 5 {
		t.Fatalf("done=%d Prüfungen=%d", done, checks)
	}
}

func TestWatchSchemaCatchUpPendingStays(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checks, done := 0, 0
	watchSchemaCatchUp(ctx, time.Millisecond, func(context.Context) (schemaState, error) {
		checks++
		if checks == 5 {
			cancel()
		}
		return schemaState{Behind: true}, nil
	}, func() { done++ })
	if done != 0 {
		t.Fatalf("done=%d", done)
	}
}

// Passiver Server mit altem Programm: Der aktive ist aktualisiert, die Datenbank ist weiter. Offen ist nichts,
// trotzdem darf der Wächter nicht neu starten – das wiederholte sich sonst alle 30 s. Erst wenn beides passt.
func TestWatchSchemaDatabaseAheadNoRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checks, done := 0, 0
	watchSchemaCatchUp(ctx, time.Millisecond, func(context.Context) (schemaState, error) {
		checks++
		if checks == 5 {
			cancel()
		}
		return schemaState{Ahead: true}, nil
	}, func() { done++ })
	if done != 0 {
		t.Fatalf("Datenbank voraus: Neustart nach %d Prüfungen", checks)
	}
	seq := []schemaState{{Ahead: true}, {Ahead: true, Behind: true}, {}}
	i := 0
	watchSchemaCatchUp(context.Background(), time.Millisecond, func(context.Context) (schemaState, error) {
		i++
		return seq[i-1], nil
	}, func() { done++ })
	if done != 1 || i != 3 {
		t.Fatalf("Datenbank passt wieder: done=%d nach %d Prüfungen", done, i)
	}
}

// Ist der Stand nicht lesbar, bleibt der Spiegel eingeschränkt.
func TestMirrorRestriction(t *testing.T) {
	for _, c := range []struct {
		name   string
		state  schemaState
		err    error
		want   bool
		reason string
	}{
		{"passt", schemaState{}, nil, false, ""},
		{"hinkt hinterher", schemaState{Behind: true}, nil, true, ""},
		{"voraus", schemaState{Ahead: true}, nil, true, "Programm zu alt für diese Datenbank"},
		{"nicht lesbar", schemaState{}, errors.New("weg"), true, ""},
	} {
		if got, reason := mirrorRestriction(c.state, c.err); got != c.want || reason != c.reason {
			t.Errorf("%s: %v %q", c.name, got, reason)
		}
	}
}

func TestSchemaAhead(t *testing.T) {
	cases := []struct {
		name           string
		applied, known []int
		want           bool
	}{
		{"gleich", []int{1, 2, 3}, []int{1, 2, 3}, false},
		{"Datenbank hinkt hinterher", []int{1, 2}, []int{1, 2, 3}, false},
		{"Datenbank ist neuer", []int{1, 2, 3, 4}, []int{1, 2, 3}, true},
		{"unbekannte Lücke", []int{1, 5}, []int{1, 2, 3}, true},
		{"leer", nil, []int{1}, false},
	}
	for _, c := range cases {
		if got := schemaAhead(c.applied, c.known); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSkipUpdateBackup(t *testing.T) {
	get := func(v string) func(string) string {
		return func(k string) string {
			if k == "update.backup_skip_commit" {
				return v
			}
			return ""
		}
	}
	if !skipUpdateBackup(get("abc123"), "abc123") {
		t.Error("gleicher Stand: Sicherung muss entfallen")
	}
	if skipUpdateBackup(get("abc123"), "def456") {
		t.Error("anderer Stand: Sicherung muss laufen")
	}
	if skipUpdateBackup(get(""), "") || skipUpdateBackup(get("unknown"), "unknown") {
		t.Error("leerer/unbekannter Stand darf nie auslassen")
	}
}

// Reservieren und Entfernen von Material prüft nur das Modul über seine Prüffunktion (nicht die
// Rechte-Sperre): alle vier Vorgangsarten müssen mit ihrer eigenen verdrahtet sein.
func TestPendingPartAllowedWired(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for handler, typ := range map[string]string{"faultHandler": "fault", "ticketHandler": "ticket", "taskHandler": "task", "maintHandler": "maintenance"} {
		if want := "\n\t" + handler + `.PendingPartAllowed = webHandler.MaterialAllowed("` + typ + `")`; !strings.Contains(strings.ReplaceAll(string(src), "\r\n", "\n"), want) {
			t.Errorf("main.go ohne %s", strings.TrimSpace(want))
		}
	}
}

// Die Prüfung der Pfad-Kennungen läuft vor Rechte-Sperre, Abteilungsfilter und Schnittstelle
// (cmd/server/main.go) – sonst käme eine andere Schreibweise an ihnen vorbei.
func TestUUIDPathMiddlewareMountedFirst(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i := strings.Index(s, "r.Use(web.NonCanonicalUUIDPathMiddleware)")
	if i < 0 {
		t.Fatal("NonCanonicalUUIDPathMiddleware ist nicht eingehängt")
	}
	var code []string // nur Zeilen ohne Kommentar zählen
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "//") {
			code = append(code, l)
		}
	}
	s = strings.Join(code, "\n")
	i = strings.Index(s, "r.Use(web.NonCanonicalUUIDPathMiddleware)")
	if i < 0 {
		t.Fatal("NonCanonicalUUIDPathMiddleware ist nur auskommentiert")
	}
	for _, later := range []string{"r.Use(webHandler.PermissionGateMiddleware)", "r.Use(webHandler.APIDepartmentScope)", `r.Route("/api/v1"`, `r.Mount("/", webHandler.Routes())`} {
		if j := strings.Index(s, later); j < 0 || j < i {
			t.Errorf("%s steht nicht hinter der UUID-Prüfung", later)
		}
	}
}
