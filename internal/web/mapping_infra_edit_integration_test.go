//go:build integration

// „Anlage ändern“ an einer Import-Zuordnung gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'MappingInfraEdit' ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestMappingInfraEditIntegration(t *testing.T) {
	e := newMappingEnv(t)
	ctx := context.Background()
	m, _, err := e.h.insertImportMapping(ctx, e.imp, e.uid, importMappingCreateInput{SourceRef: "Temp", InfrastructureID: e.assetA, Name: "Temp Halle", Note: "°C"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE import_mappings SET last_value = '21.5', last_received_at = NOW() WHERE id = $1::uuid`, m); err != nil {
		t.Fatal(err)
	}
	infraOf := func(id string) string {
		var s string
		if err := e.pool.QueryRow(ctx, `SELECT infrastructure_id::text FROM import_mappings WHERE id = $1::uuid`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	h := &Handler{db: e.pool, hasPermHook: func(*http.Request, string) bool { return true }}

	// fremde Abteilung an der neuen Anlage: bleibt bei A
	h.assetGuardHook = func(_ *http.Request, _ string, infra string) bool { return infra == e.assetA }
	if w := mappingInfraCall(h, e.imp, m, "infrastructure_id="+e.assetB); w.Code != http.StatusForbidden {
		t.Errorf("neue Anlage fremd: %d", w.Code)
	}
	// fremde Abteilung an der bisherigen Anlage: auch nicht
	h.assetGuardHook = func(_ *http.Request, _ string, infra string) bool { return infra == e.assetB }
	if w := mappingInfraCall(h, e.imp, m, "infrastructure_id="+e.assetB); w.Code != http.StatusForbidden {
		t.Errorf("bisherige Anlage fremd: %d", w.Code)
	}
	if infraOf(m) != e.assetA {
		t.Fatal("ohne Berechtigung darf sich nichts ändern")
	}

	// beide erlaubt: Anlage wechselt, alles andere bleibt (gleiche Kennung)
	h.assetGuardHook = func(*http.Request, string, string) bool { return true }
	w := mappingInfraCall(h, e.imp, m, "back=page&infrastructure_id="+e.assetB)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "notice=") {
		t.Fatalf("ändern: %d %q", w.Code, w.Header().Get("Location"))
	}
	var src, name, note, val string
	if err := e.pool.QueryRow(ctx, `SELECT source_ref, name, note, COALESCE(last_value, '') FROM import_mappings WHERE id = $1::uuid`, m).Scan(&src, &name, &note, &val); err != nil {
		t.Fatal(err)
	}
	if infraOf(m) != e.assetB || src != "Temp" || name != "Temp Halle" || note != "°C" || val != "21.5" {
		t.Errorf("nach dem Ändern: infra=%s src=%s name=%s note=%s val=%s", infraOf(m), src, name, note, val)
	}

	// dieselbe Quelle gibt es an A schon → Konflikt, nichts ändert sich
	m2, _, err := e.h.insertImportMapping(ctx, e.imp, e.uid, importMappingCreateInput{SourceRef: "Temp", InfrastructureID: e.assetA, Name: "Temp A"})
	if err != nil || m2 == "" {
		t.Fatal(err)
	}
	if w := mappingInfraCall(h, e.imp, m, "infrastructure_id="+e.assetA); w.Code != http.StatusConflict {
		t.Errorf("doppelt: %d %s", w.Code, w.Body.String())
	}
	if infraOf(m) != e.assetB {
		t.Error("Konflikt darf nichts ändern")
	}

	// Zuordnung einer anderen Verbindung: nicht gefunden
	if w := mappingInfraCall(h, e.exp, m, "infrastructure_id="+e.assetA); w.Code != http.StatusNotFound {
		t.Errorf("fremde Verbindung: %d", w.Code)
	}
	// ohne Rücksprung: 204
	if w := mappingInfraCall(h, e.imp, m2, "infrastructure_id="+e.assetB); w.Code != http.StatusConflict {
		t.Errorf("m2 nach B (m liegt dort): %d", w.Code)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM import_mappings WHERE id = $1::uuid`, m2); err != nil {
		t.Fatal(err)
	}
	if w := mappingInfraCall(h, e.imp, m, "infrastructure_id="+e.assetA); w.Code != http.StatusNoContent {
		t.Errorf("ohne Rücksprung: %d %s", w.Code, w.Body.String())
	}
	// Vorschau ohne Skript: Rücksprung zur Vorschau der Verbindung mit Meldung
	w = mappingInfraCall(h, e.imp, m, "back=preview&infrastructure_id="+e.assetB)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/import/connections/"+e.imp) || !strings.Contains(loc, "notice=") {
		t.Errorf("Vorschau-Rücksprung: %d %q", w.Code, loc)
	}
	// Anlage gibt es nicht: eigene Meldung, nichts ändert sich
	if w := mappingInfraCall(h, e.imp, m, "infrastructure_id=0198c0de-0000-7000-8000-00000000dead"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), errMappingInfraNone) {
		t.Errorf("fehlende Anlage: %d %s", w.Code, w.Body.String())
	}
	if infraOf(m) != e.assetB {
		t.Error("fehlende Anlage darf nichts ändern")
	}
}

// Wird die Zuordnung zwischen Prüfung der Abteilung und Speichern woanders
// hingehängt, überschreibt „Anlage ändern“ sie nicht mit der alten Prüfung.
func TestMappingInfraEditStaleIntegration(t *testing.T) {
	e := newMappingEnv(t)
	ctx := context.Background()
	assetC := e.id(t, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Presse C "+e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid`, assetC)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, assetC)
	})
	m, _, err := e.h.insertImportMapping(ctx, e.imp, e.uid, importMappingCreateInput{SourceRef: "Druck", InfrastructureID: e.assetA, Name: "Druck A"})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: e.pool, hasPermHook: func(*http.Request, string) bool { return true }}
	moved := false
	h.assetGuardHook = func(_ *http.Request, _ string, infra string) bool {
		if !moved && infra == e.assetA {
			// jemand anderes hängt die Zuordnung gerade nach C (fremde Abteilung)
			moved = true
			if _, err := e.pool.Exec(ctx, `UPDATE import_mappings SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, m, assetC); err != nil {
				t.Fatal(err)
			}
		}
		return infra != assetC
	}
	w := mappingInfraCall(h, e.imp, m, "infrastructure_id="+e.assetB)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), errMappingInfraStale) {
		t.Errorf("inzwischen geändert: %d %s", w.Code, w.Body.String())
	}
	var now string
	if err := e.pool.QueryRow(ctx, `SELECT infrastructure_id::text FROM import_mappings WHERE id = $1::uuid`, m).Scan(&now); err != nil {
		t.Fatal(err)
	}
	if now != assetC {
		t.Errorf("Zuordnung muss an C bleiben, liegt an %s", now)
	}
}

// Zwei gleichzeitige Änderungen derselben Quelle an dieselbe Anlage: nur eine
// kommt durch, es entsteht keine doppelte Zuordnung (ohne eindeutigen Index).
func TestMappingInfraEditConcurrentIntegration(t *testing.T) {
	e := newMappingEnv(t)
	ctx := context.Background()
	assetC := e.id(t, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "Presse C "+e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_mappings WHERE infrastructure_id = $1::uuid`, assetC)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, assetC)
	})
	for i := 0; i < 20; i++ {
		src := "Lauf" + strconv.Itoa(i)
		m1, _, err := e.h.insertImportMapping(ctx, e.imp, e.uid, importMappingCreateInput{SourceRef: src, InfrastructureID: e.assetA, Name: "Lauf A"})
		if err != nil {
			t.Fatal(err)
		}
		m2, _, err := e.h.insertImportMapping(ctx, e.imp, e.uid, importMappingCreateInput{SourceRef: src, InfrastructureID: e.assetB, Name: "Lauf B"})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for j, p := range [][2]string{{m1, e.assetA}, {m2, e.assetB}} {
			wg.Add(1)
			go func(j int, id, old string) {
				defer wg.Done()
				<-start
				errs[j] = e.h.changeImportMappingInfra(ctx, e.imp, id, old, assetC)
			}(j, p[0], p[1])
		}
		close(start)
		wg.Wait()
		ok, dup := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, errMappingInfraDuplicate):
				dup++
			default:
				t.Fatalf("Lauf %d: %v", i, err)
			}
		}
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM import_mappings WHERE connection_id = $1::uuid AND source_ref = $2 AND infrastructure_id = $3::uuid`, e.imp, src, assetC).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if ok != 1 || dup != 1 || n != 1 {
			t.Fatalf("Lauf %d: ok=%d doppelt=%d an C=%d", i, ok, dup, n)
		}
	}
}
