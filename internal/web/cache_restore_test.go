package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/cache"
)

// Nach dem Zurückspielen einer Sicherung gilt jede Abschrift als ungültig (Festlegung des Anwenders 19.12.2026).
func TestCacheAfterRestoreInvalidatesEverything(t *testing.T) {
	useFakeCache(t)
	ctx := context.Background()
	c := cache.Default()
	if err := c.Set(ctx, cacheAreaGeneral, "k", []byte("alt"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := c.Get(ctx, cacheAreaGeneral, "k"); !ok || err != nil {
		t.Fatalf("vorher muss der Eintrag lesbar sein: ok=%v err=%v", ok, err)
	}
	cacheApplied.Lock()
	cacheApplied.key = "vorher"
	cacheApplied.Unlock()
	if err := cacheFlushAll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.Get(ctx, cacheAreaGeneral, "k"); ok {
		t.Fatal("nach dem Leeren darf nichts mehr gelten")
	}
	// Ohne Datenbank liest cacheReload "aus"; wichtig ist, dass die Einrichtung neu erzwungen wird
	(&Handler{}).cacheAfterRestore(ctx)
	cacheApplied.Lock()
	k := cacheApplied.key
	cacheApplied.Unlock()
	if k == "" || k == "vorher" {
		t.Fatalf("die Einrichtung muss nach der Wiederherstellung neu gelesen worden sein, Schlüssel %q", k)
	}
}

// Eine Testkopie übernimmt die Einstellungen des Zwischenspeichers (Adresse, Installationskennung, Kennwort) nie.
func TestTestCopyDropsCacheConfig(t *testing.T) {
	found := false
	for _, q := range testCopyStatements {
		if strings.Contains(q, "DELETE FROM app_settings") && strings.Contains(q, "'cache.config'") {
			found = true
		}
	}
	if !found {
		t.Fatal("testCopyStatements muss cache.config entfernen")
	}
}
