//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Eine aufgehobene Vormerkung steht in Auftrag und Protokoll als aufgehoben; ein Verweis auf ein fehlendes Gerät sagt das.
func TestITDeletionStateToday(t *testing.T) {
	f := newITDWeb(t)
	page := f.preview(nil, f.asset)
	if w := f.confirm(page, "mark", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("Vormerken: %d", w.Code)
	}
	body := func(path string) string { return f.call(f.boss, "GET", path, nil).Body.String() }
	if b := body(page); strings.Contains(b, "Vormerkung gilt nicht mehr") {
		t.Error("gültige Vormerkung als beendet gezeigt")
	}
	if w := f.call(f.boss, "POST", "/it/"+f.asset+"/unmark-web", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("Aufheben: %d", w.Code)
	}
	if b := body(page); !strings.Contains(b, "Vormerkung gilt nicht mehr") || !strings.Contains(b, "Durch diesen Auftrag wurde nichts gelöscht.") {
		t.Error("Auftrag: aufgehobene Vormerkung nicht genannt")
	}
	if b := body("/it/loeschungen"); !strings.Contains(b, ">aufgehoben<") {
		t.Error("Protokoll: aufgehoben fehlt")
	}
	// neu vorgemerkt: der erste Auftrag verweist auf den neueren
	next := f.preview(nil, f.asset)
	if w := f.confirm(next, "mark", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("neu vormerken: %d", w.Code)
	}
	if b := body(page); !strings.Contains(b, "Es gilt der neuere Auftrag.") {
		t.Error("erster Auftrag nennt den neueren nicht")
	}
	if b := body(next); strings.Contains(b, "Vormerkung gilt nicht mehr") {
		t.Error("neuer Auftrag gilt als beendet")
	}
	w := f.call(f.boss, "GET", "/it/019b1f6e-7a10-7c3e-9d55-0f2f6a1c8b77", nil)
	if to := w.Header().Get("Location"); to != "/it?fehlt=1" || !strings.Contains(body(to), "Dieses IT-Asset gibt es nicht mehr.") {
		t.Errorf("fehlendes Gerät: %d %q", w.Code, to)
	}
}
