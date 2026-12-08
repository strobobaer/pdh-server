//go:build integration

package web

import (
	"context"
	"sync"
	"testing"
	"time"
)

// B4: Das Laden eines Vorschlagsindex hält die Sperre der Vorschläge nicht fest – das Umschalten einer
// Anlage im Bau (forgetConstruction) wartet nicht auf die Datenbank. Ein Index, der vor dem Umschalten
// zu laden begann, wird nicht mehr gespeichert (er könnte gesperrte Texte enthalten).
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
	suggestions.mu.Lock()
	cached := suggestions.idx["title"] != nil
	suggestions.mu.Unlock()
	if cached {
		t.Error("ein vor dem Umschalten begonnener Vorschlagsindex wurde gespeichert")
	}
}
