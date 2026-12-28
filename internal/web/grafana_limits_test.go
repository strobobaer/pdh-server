package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Eine Prüfung endet nach der Gesamtfrist, auch wenn jede einzelne Rückfrage noch nicht zu lange dauert.
func TestGrafanaCheckDeadline(t *testing.T) {
	gf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write([]byte(`{"result":{}}`))
	}))
	t.Cleanup(gf.Close)
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", gf.URL)
	old := grafanaCheckTime
	grafanaCheckTime = 200 * time.Millisecond
	t.Cleanup(func() { grafanaCheckTime = old })

	ctx, cancel := grafanaCheckCtx(context.Background())
	defer cancel()
	start := time.Now()
	libs := []string{}
	for i := range 50 {
		libs = append(libs, "l"+itoa(i))
	}
	if _, _, err := grafanaLibSeal(ctx, libs); err == nil {
		t.Error("ohne Ende geprüft")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Prüfung dauert %v", d)
	}
	if _, _, err := grafanaAsk(context.Background(), "/x"); err == nil {
		t.Error("Rückfrage ohne Begrenzung")
	}

	// große Inhalte: begrenzt viele gleichzeitig, kleine gehen immer
	var free []func()
	for range cap(grafanaBigSlots) {
		release, ok := grafanaBigSlot(context.Background(), -1)
		if !ok {
			t.Fatal("Platz fehlt")
		}
		free = append(free, release)
	}
	if _, ok := grafanaBigSlot(context.Background(), 5<<20); ok {
		t.Error("mehr große Prüfungen als Plätze")
	}
	if _, ok := grafanaBigSlot(context.Background(), 1000); !ok {
		t.Error("kleiner Inhalt wartet")
	}
	for _, f := range free {
		f()
	}
	release, ok := grafanaBigSlot(context.Background(), 5<<20)
	if !ok {
		t.Error("Platz nicht freigegeben")
	}
	release()
}
