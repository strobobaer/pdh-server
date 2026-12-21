//go:build integration

// Abteilungsgrenze, Prüfbefunde zu 0.82.303: Schalter nur ohne Stammabteilung, alter Wert aus derselben Anweisung,
// Probelauf der Sicht nur bei tatsächlicher Einschränkung.
package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Ein Administrator MIT Stammabteilung darf den Schalter nie umlegen: 403, auch mit richtigem Kennwort und trotz Rolle admin.
func TestAdminHomeSwitchForbiddenForHomeAdmin(t *testing.T) {
	e := newATEnv(t)
	s := e.switchEnv(t)
	for _, pw := range []string{adminHomePw, "falsch", ""} {
		for _, mode := range []string{"on", "off"} {
			w := s.post(s.u, mode, pw)
			if w.Code != http.StatusForbidden {
				t.Fatalf("Stammabteilungs-Administrator, Modus %s, Kennwort %q: erwartet 403, war %d", mode, pw, w.Code)
			}
		}
	}
	if got := s.h.adminHomeMode(context.Background()); got != "report" {
		t.Fatalf("der Schalter darf sich nicht bewegt haben: %q", got)
	}
	if len(s.notice) != 0 {
		t.Fatalf("keine Benachrichtigung ohne Umschalten: %v", s.notice)
	}
}

// Der alte Wert kommt aus derselben Anweisung: fehlt die Zeile, gilt „aus“ als vorheriger Stand.
func TestAdminHomeSwitchOldValueFromStatement(t *testing.T) {
	e := newATEnv(t)
	s := e.switchEnv(t)
	e.exec(`DELETE FROM app_settings WHERE key = $1`, adminHomeSetting)
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = ""
	adminHomeModeCache.Unlock()
	if w := s.post(s.free, "on", adminHomePw); !strings.Contains(w.Header().Get("Location"), "msg=admin_home_on") {
		t.Fatalf("von „aus“ auf „an“: %s", w.Header().Get("Location"))
	}
	if !strings.Contains(s.notice[s.free.ID], "„Aus“") {
		t.Fatalf("der Vorzustand muss „Aus“ sein: %v", s.notice)
	}
}

// Probelauf: „Sicht würde eingeschränkt“ nur, wenn die Sicht tatsächlich Abteilungen wegnähme.
func TestAdminHomeProbeViewOnlyWhenNarrowing(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, _, _ := e.adminHome(t)
	e.adminMode("report")
	ctx := withAdminActorWay(context.Background(), u.ID, "fp", adminWayCookie, "/faults")
	key := u.ID + "|Sicht /faults|" + adminWayCookie
	reset := func() {
		adminHomeReported.Lock()
		adminHomeReported.m = map[string]bool{}
		adminHomeReported.Unlock()
		adminHomeViewChecked.Lock()
		adminHomeViewChecked.m = map[string]time.Time{}
		adminHomeViewChecked.Unlock()
	}
	reported := func() bool {
		adminHomeReported.Lock()
		defer adminHomeReported.Unlock()
		return adminHomeReported.m[key]
	}
	var all []string
	rows, err := e.pool.Query(e.ctx, `SELECT id::text FROM departments WHERE active`)
	e.must(err)
	for rows.Next() {
		var id string
		e.must(rows.Scan(&id))
		all = append(all, id)
	}
	rows.Close()
	// alle aktiven Abteilungen erlaubt: nichts würde eingeschränkt
	reset()
	h.adminHomeLogView(ctx, u.ID, all)
	if reported() {
		t.Fatal("ohne fremde Abteilung darf nichts gemeldet werden")
	}
	// nur eine Abteilung erlaubt, andere existieren: gemeldet
	reset()
	h.adminHomeLogView(ctx, u.ID, all[:1])
	if !reported() {
		t.Fatal("mit fremder Abteilung muss die engere Sicht gemeldet werden")
	}
}
