package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminHomeNextSafe(t *testing.T) {
	for in, want := range map[string]string{
		"/faults/abc?x=1":  "/faults/abc?x=1",
		"//evil.example":   "/",
		"https://evil":     "/",
		"/a\\b":            "/",
		"":                 "/",
		"/x\r\ny":          "/",
		"/\t/x":            "/",
		"/%09/x":           "/",
		"/%0d%0a/x":        "/",
		"/%5Cx":            "/",
		"/%2F/x":           "/",
		"/ x":              "/",
		"/a?next=http://x": "/",
	} {
		if got := adminHomeNextSafe(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

func TestAdminHomeGrants(t *testing.T) {
	adminHomeGrant("u1", "fp1", "d1")
	if g := adminHomeGranted("u1", "fp1"); len(g) != 1 || g[0] != "d1" {
		t.Fatalf("Freigabe fehlt: %v", g)
	}
	if g := adminHomeGranted("u1", "fp2"); len(g) != 0 {
		t.Errorf("andere Sitzung darf nichts sehen: %v", g)
	}
	if g := adminHomeGranted("u2", "fp1"); len(g) != 0 {
		t.Errorf("andere Person darf nichts sehen: %v", g)
	}
}

func TestAdminHomeRecordRe(t *testing.T) {
	id := "01a1f566-b4d2-783f-b0f7-e6e42ee3deae"
	for p, ok := range map[string]bool{
		"/faults/" + id:                 true,
		"/maintenance/tasks/" + id:      true,
		"/tickets/" + id + "/print":     true,
		"/faults":                       false,
		"/core/settings":                false,
		"/users/" + id:                  false,
		"/abteilung/freigeben":          false,
		"/faults/new":                   false,
		"/infrastructure/" + id + "/x/": true,
	} {
		if adminHomeRecordRe.MatchString(p) != ok {
			t.Errorf("%s: erwartet %v", p, ok)
		}
	}
}

func TestSessionFingerprintOnlyWithCookie(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if sessionFingerprint(withSessionFingerprint(r).Context()) != "" {
		t.Error("ohne Cookie kein Fingerabdruck")
	}
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "a.b.c"})
	if sessionFingerprint(withSessionFingerprint(r).Context()) == "" {
		t.Error("mit Cookie ein Fingerabdruck")
	}
}
