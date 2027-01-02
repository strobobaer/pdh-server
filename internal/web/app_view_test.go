package web

import (
	"net/http/httptest"
	"testing"
)

func TestAppViewBlocked(t *testing.T) {
	for path, want := range map[string]bool{
		"/projects": true, "/core/settings": true, "/core/settings/cockpit": true, "/admin/server-config": true, "/users": true, "/calendar": true,
		"/statistics": true, "/app/devices": true,
		"/": false, "/cockpit": false, "/cockpit/meine": false, "/faults": false, "/faults/0190": false, "/inventory/book": false,
		"/werkzeuge": false, "/assignments/new": false, "/users/me": false, "/help": false, "/attachments/0190": false, "/a/0190": false, "/logout": false,
	} {
		if got := appViewBlocked(path); got != want {
			t.Errorf("%s: %v statt %v", path, got, want)
		}
	}
}

// Jede Kachel muss in der App-Ansicht erreichbar sein.
func TestAppViewTilesOpen(t *testing.T) {
	for k, u := range startTileURL {
		if hrefBlocked(u) {
			t.Errorf("kachel %s: %s gesperrt", k, u)
		}
	}
}

func TestMobileDevice(t *testing.T) {
	for ua, want := range map[string]bool{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X)": true, "Mozilla/5.0 (Linux; Android 16; SM-X210)": true,
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)": false, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)": false,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("User-Agent", ua)
		if mobileDevice(r) != want {
			t.Errorf("%s: %v", ua, !want)
		}
	}
	r := httptest.NewRequest("GET", "/", nil) // das iPad meldet sich als Mac, pdh-pwa.js setzt das Cookie
	r.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh)")
	r.Header.Set("Cookie", touchCookie+"=1")
	if !mobileDevice(r) {
		t.Error("iPad nicht erkannt")
	}
}
