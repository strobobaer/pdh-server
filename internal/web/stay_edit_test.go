package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Nach ?edit=new bleibt das gerade Angelegte im Bearbeiten.
func TestStayCreated(t *testing.T) {
	ref, _ := url.Parse("/plant-watch?edit=new")
	if got := stayLocation(ref, "/plant-watch", "/plant-watch?b=7", "7"); got != "/plant-watch?b=7&edit=7" {
		t.Errorf("angelegt: %s", got)
	}
}

// Nach dem Speichern bleiben Bearbeiten-Zustand und Stelle in der Adresse (stay_edit.go).
func TestStayLocation(t *testing.T) {
	ref := func(s string) *url.URL { u, _ := url.Parse("https://pdh.example" + s); return u }
	for _, c := range []struct{ ref, action, to, want string }{
		// zurück auf dieselbe Seite: Bearbeiten und Reiter bleiben
		{"/it/1?edit=1&tab=net", "/it/1/edit-web", "/it/1", "/it/1?edit=1&tab=net"},
		{"/sync/1?tab=source&edit=1", "/sync/1/source-web", "/sync/1?notice=ok&tab=source", "/sync/1?notice=ok&tab=source&edit=1"},
		{"/dashboards/1?bearbeiten=1", "/dashboards/1/x", "/dashboards/1#a", "/dashboards/1?bearbeiten=1#a"},
		// was der Handler selbst nennt, gilt
		{"/lab/plans/1?edit=1", "/lab/plans/1/save", "/lab/plans/1?edit=0", "/lab/plans/1?edit=0"},
		// andere Seite, fremdes Ziel: unverändert
		{"/it/1?edit=1", "/it/1/edit-web", "/it", "/it"},
		{"/it/1?edit=1", "/it/1/edit-web", "//evil.example/it/1", "//evil.example/it/1"},
		{"/it/1?edit=1", "/it/1/edit-web", "https://x.example/it/1", "https://x.example/it/1"},
		// Neuanlage und Löschen öffnen kein Formular erneut
		{"/legal?edit=new", "/legal/save-web", "/legal?msg=ok", "/legal?msg=ok"},
		{"/legal?edit=7", "/legal/7/delete-web", "/legal", "/legal"},
		{"/legal?edit=7", "/legal/save-web", "/legal", "/legal?edit=7"},
	} {
		if got := stayLocation(ref(c.ref), c.action, c.to, ""); got != c.want {
			t.Errorf("%s %s → %s: %s, erwartet %s", c.ref, c.action, c.to, got, c.want)
		}
	}
}

func TestStayWriterAndRef(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/it/1/edit-web", nil)
	r.Header.Set("Referer", "http://example.com/it/1?edit=1")
	ref := stayRef(r)
	if ref == nil {
		t.Fatal("Referer mit edit=1 nicht erkannt")
	}
	get := httptest.NewRequest(http.MethodGet, "/it/1", nil)
	get.Header.Set("Referer", "http://example.com/it/1?edit=1")
	plain := httptest.NewRequest(http.MethodPost, "/it/1/edit-web", nil)
	plain.Header.Set("Referer", "http://example.com/it/1")
	if stayRef(get) != nil || stayRef(plain) != nil {
		t.Error("GET und Seiten ohne Zustand bleiben unberührt")
	}
	fix := func(to, created string) string { return stayLocation(ref, r.URL.Path, to, created) }
	w := httptest.NewRecorder()
	http.Redirect(&stayWriter{ResponseWriter: w, fix: fix}, r, "/it/1?msg=ok", http.StatusSeeOther)
	if got := w.Header().Get("Location"); got != "/it/1?msg=ok&edit=1" {
		t.Errorf("303: %s", got)
	}
	w = httptest.NewRecorder()
	sw := &stayWriter{ResponseWriter: w, fix: fix}
	sw.Header().Set("HX-Redirect", "/it/1")
	_, _ = sw.Write([]byte("x"))
	if got := w.Header().Get("HX-Redirect"); got != "/it/1?edit=1" {
		t.Errorf("HX-Redirect: %s", got)
	}
	// nur der neue Rahmen lädt das Skript
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "pdhStay.drop") || !strings.Contains(uiFile(t, "pdh-stay.js"), "pagehide") {
		t.Error("pdh-stay.js nicht verdrahtet")
	}
}
