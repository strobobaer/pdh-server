//go:build integration

package web

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// B4: Das Laden eines Vorschlagsindex hält die Sperre der Vorschläge nicht fest – das Umschalten einer
// Anlage im Bau (forgetConstruction) wartet nicht auf die Datenbank. Ein Index, der vor dem Umschalten
// zu laden begann, wird nicht mehr gespeichert; die Anfrage baut ihn neu (G1, eigener Test unten).
func TestConstructionFinal4SuggestNoBlock(t *testing.T) {
	_, h, _ := newFinalEnv(t)
	suggestions.mu.Lock()
	delete(suggestions.idx, "title")
	delete(suggestions.built, "title")
	suggestions.mu.Unlock()
	in, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	suggestLoadHook = func() {
		once.Do(func() { close(in) })
		<-release
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		suggestLoadHook = nil
		select {
		case <-release:
		default:
			close(release)
		}
		wg.Wait()
		suggestions.mu.Lock()
		delete(suggestions.idx, "title")
		delete(suggestions.built, "title")
		suggestions.mu.Unlock()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		h.suggester(context.Background(), "title")
	}()
	select {
	case <-in:
	case <-time.After(10 * time.Second):
		t.Fatal("das Laden des Vorschlagsindex begann nicht")
	}
	done := make(chan struct{})
	go func() {
		h.forgetConstruction()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Error("forgetConstruction wartet auf das Laden des Vorschlagsindex (Sperre gehalten)")
	}
	close(release)
	wg.Wait()
}

// G1: Wechselt die Sperre während des Aufbaus (nach der Abfrage), gibt suggester den überholten Index
// nicht an die laufende Anfrage zurück, sondern baut ihn neu auf – die Antwort enthält nichts aus der
// inzwischen gesperrten Anlage.
func TestConstructionFinal4SuggestStaleNotReturned(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	mark := "FinalG1" + strings.ReplaceAll(e.sfx, "-", "")
	// Linie zunächst frei: der erste Aufbau sieht die Aufgabe an der Presse.
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.linie)
	h.forgetConstruction()
	ta := e.id(`INSERT INTO tasks (title, status, infrastructure_id, project_id, created_by, due_date) VALUES ($1, 'open', $2::uuid, $3::uuid, $4::uuid, now() + interval '2 days') RETURNING id::text`,
		mark+" Aufgabe", e.presse, e.project, e.creator)
	// Kontrolle (L3): eine Aufgabe an der sichtbaren Halle bleibt nach dem Neuaufbau im Index
	ctrlMark := "FinalL3" + strings.ReplaceAll(e.sfx, "-", "")
	tc := e.id(`INSERT INTO tasks (title, status, infrastructure_id, project_id, created_by, due_date) VALUES ($1, 'open', $2::uuid, $3::uuid, $4::uuid, now() + interval '2 days') RETURNING id::text`,
		ctrlMark+" Aufgabe", e.halle, e.project, e.creator)
	t.Cleanup(func() {
		suggestLoadHook = nil
		for _, id := range []string{ta, tc} {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_id = $1`, id)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1::uuid`, id)
		}
		suggestions.mu.Lock()
		delete(suggestions.idx, "title")
		delete(suggestions.built, "title")
		suggestions.mu.Unlock()
	})
	suggestions.mu.Lock()
	delete(suggestions.idx, "title")
	delete(suggestions.built, "title")
	suggestions.mu.Unlock()
	var calls int
	suggestLoadHook = func() {
		calls++
		if calls == 1 { // nach der Abfrage: die Linie geht in den Bau, die Sicht wird verworfen
			e.build()
			h.forgetConstruction()
		}
	}
	s := h.suggester(context.Background(), "title")
	if s == nil {
		t.Fatal("kein Vorschlagsindex: der Neuaufbau lieferte nichts")
	}
	suggestions.mu.Lock()
	res := s.Suggest(mark, 6)
	ctrl := s.Suggest(ctrlMark, 6)
	suggestions.mu.Unlock()
	if len(res.Items) > 0 {
		t.Errorf("die Antwort enthält Texte aus der inzwischen gesperrten Anlage: %v", res.Items)
	}
	if len(ctrl.Items) == 0 {
		t.Error("der sichtbare Kontrollvorschlag fehlt: der Index wurde nicht neu aufgebaut, sondern ist nur leer")
	}
}
