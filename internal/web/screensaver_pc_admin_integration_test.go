//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/schoner"
)

// Seite „Bildschirmschoner für Windows“: Recht je Abteilung des Profils (samt Unterabteilungen), Codes nur aus dem
// Firmennetz, fremde PCs weder sperren noch umhängen, ohne Recht 403 ohne Formular.
func TestSaverWindowsRights(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	e.setting("screensaver.on", "true")
	admin := e.user("swrAdm", "admin", false)
	d, fremd := e.dept("SWRDept"), e.dept("SWRFremd")
	mine, err := h.createSaverProfile(e.ctx, "SWR mein "+e.sfx, d, admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "SWR fremd "+e.sfx, fremd, admin)
	e.must(err)
	for _, p := range []saverProfile{mine, other} {
		p := p
		t.Cleanup(func() {
			bg := context.Background()
			_, _ = e.pool.Exec(bg, `DELETE FROM terminal_devices WHERE client_kind = 'schoner-pc' AND user_id = $1::uuid`, p.SystemUserID)
			_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_pc_codes WHERE profile_id = $1::uuid`, p.ID)
			_ = h.deleteSaverProfile(bg, p.ID, admin)
		})
	}
	meister := e.user("swrMeister", "viewer", false)
	e.grant(meister, permSaverWindows, d, true)
	ohneRecht := e.user("swrOhne", "viewer", false)
	e.warm()

	post := func(uid string, fn http.HandlerFunc, path, body, param string, outside bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "10.20.30.5:5000"
		if outside {
			r.RemoteAddr = "192.0.2.1:5000"
		}
		if param != "" {
			r = withChiParam(r, "id", param)
		}
		w := httptest.NewRecorder()
		fn(w, withUser(r, mustUser(e, h, uid)))
		return w
	}
	note := func(w *httptest.ResponseRecorder) string { return w.Header().Get("Location") }

	// ohne Recht: 403, kein Formular
	w := httptest.NewRecorder()
	h.SaverWindowsPage(w, withUser(saverHTTP("GET", saverWinPath, ""), mustUser(e, h, ohneRecht)))
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "<form") {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
	if w := post(ohneRecht, h.SaverWindowsCode, saverWinPath+"/code", "profile_id="+mine.ID+"&max_uses=1&hours=1", "", false); w.Code != http.StatusForbidden {
		t.Fatalf("Code ohne Recht: %d", w.Code)
	}

	// Auswahl: nur Profile der eigenen Abteilung
	var dd SaverWindowsData
	h.fillSaverWindows(withUser(saverHTTP("GET", saverWinPath, ""), mustUser(e, h, meister)), &dd)
	seen := map[string]bool{}
	for _, p := range dd.Profiles {
		seen[p.ID] = true
	}
	if dd.LoadErr || !dd.Inside || !seen[mine.ID] || seen[other.ID] {
		t.Fatalf("Auswahl des Meisters: %+v", seen)
	}

	// Code: eigenes Profil ja (steht nur in der Antwort), fremdes nein, von außen nein
	codes := func(pid string) int {
		return mustInt(e, `SELECT count(*) FROM screensaver_pc_codes WHERE profile_id = $1::uuid`, pid)
	}
	w = post(meister, h.SaverWindowsCode, saverWinPath+"/code", "profile_id="+mine.ID+"&max_uses=2&hours=1", "", false)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "sw-newcode") || codes(mine.ID) != 1 {
		t.Fatalf("Code eigenes Profil: %d, Codes %d: %.300s", w.Code, codes(mine.ID), w.Body.String())
	}
	if w := post(meister, h.SaverWindowsCode, saverWinPath+"/code", "profile_id="+other.ID+"&max_uses=2&hours=1", "", false); !strings.Contains(note(w), "fehler=fremd") || codes(other.ID) != 0 {
		t.Fatalf("Code fremdes Profil: %d %q", w.Code, note(w))
	}
	if w := post(meister, h.SaverWindowsCode, saverWinPath+"/code", "profile_id="+mine.ID+"&max_uses=2&hours=1", "", true); !strings.Contains(note(w), "fehler=nur-innen") || codes(mine.ID) != 1 {
		t.Fatalf("Code von außen: %d %q", w.Code, note(w))
	}

	// je ein PC in beiden Profilen
	pairTo := func(p saverProfile, name string) string {
		code, _, err := h.createPCCode(e.ctx, p.ID, 1, 1, admin)
		e.must(err)
		pw := pcPair(h, schoner.PairRequest{Code: code, Name: name, Version: schoner.ProgramVersion, OS: "Windows 11"}, "10.20.30.7:5000")
		if pw.Code != http.StatusOK {
			t.Fatalf("koppeln %s: %d %s", name, pw.Code, pw.Body.String())
		}
		var id string
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM terminal_devices WHERE client_kind = 'schoner-pc' AND user_id = $1::uuid AND name = $2`,
			p.SystemUserID, name).Scan(&id))
		return id
	}
	pcMine := pairTo(mine, "SWR-PC-1-"+e.sfx)
	pcOther := pairTo(other, "SWR-PC-2-"+e.sfx)
	revoked := func(id string) string {
		var reason string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(revoked_reason,'') FROM terminal_devices WHERE id = $1::uuid`, id).Scan(&reason))
		return reason
	}

	// fremden PC sperren, eigenen auf ein fremdes Profil umhängen: abgelehnt, nichts geändert
	if w := post(meister, h.SaverWindowsPC, saverWinPath+"/pc/"+pcOther, "aktion=sperren", pcOther, false); !strings.Contains(note(w), "fehler=fremd") || revoked(pcOther) != "" {
		t.Fatalf("fremden PC sperren: %q", note(w))
	}
	if w := post(meister, h.SaverWindowsPC, saverWinPath+"/pc/"+pcMine, "aktion=umhaengen&profile_id="+other.ID, pcMine, false); !strings.Contains(note(w), "fehler=fremd") {
		t.Fatalf("auf fremdes Profil umhängen: %q", note(w))
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid AND user_id = $2::uuid`, pcMine, mine.SystemUserID); n != 1 {
		t.Fatal("PC trotz Ablehnung umgehängt")
	}

	// eigenen PC sperren: von Hand gesperrt, Zeile bleibt; danach entfernen gibt ihn frei
	if w := post(meister, h.SaverWindowsPC, saverWinPath+"/pc/"+pcMine, "aktion=sperren", pcMine, false); !strings.Contains(note(w), "ok=gesperrt") || revoked(pcMine) != "hand" {
		t.Fatalf("eigenen PC sperren: %q %q", note(w), revoked(pcMine))
	}
	if w := post(meister, h.SaverWindowsPC, saverWinPath+"/pc/"+pcMine, "aktion=entfernen", pcMine, false); !strings.Contains(note(w), "ok=") {
		t.Fatalf("eigenen PC entfernen: %q", note(w))
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid`, pcMine); n != 0 {
		t.Fatal("PC nach Entfernen noch da")
	}

	// W3: Befehle nur bei verschlüsseltem Aufruf – ohne https kein Download-Code, nur ein Hinweis
	dls := func() int { return mustInt(e, `SELECT count(*) FROM screensaver_pc_downloads`) }
	before := dls()
	if w := post(meister, h.SaverWindowsCommand, saverWinPath+"/befehl", "art=installieren", "", false); !strings.Contains(note(w), "fehler=nur-https") || dls() != before {
		t.Fatalf("Befehl über http: %d %q", w.Code, note(w))
	}
	{
		r := httptest.NewRequest("POST", saverWinPath+"/befehl", strings.NewReader("art=installieren"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.RemoteAddr = "127.0.0.1:5000"
		w := httptest.NewRecorder()
		h.SaverWindowsCommand(w, withUser(r, mustUser(e, h, meister)))
		if strings.Contains(note(w), "nur-https") {
			t.Fatalf("Befehl über https (Proxy auf diesem Rechner) abgewiesen: %q", note(w))
		}
	}
	var page SaverWindowsData
	h.fillSaverWindows(withUser(saverHTTP("GET", saverWinPath, ""), mustUser(e, h, meister)), &page)
	if page.Secure || page.TrustUser != "" || page.TrustMachine != "" {
		t.Fatal("Vertrauensbefehle ohne https erzeugt")
	}

	// Signieren nur mit Recht überall
	if w := post(meister, h.SaverWindowsSign, saverWinPath+"/signieren", "", "", false); w.Code < 400 && !strings.Contains(note(w), "fehler=") {
		t.Fatalf("Signieren mit Recht nur in der Abteilung: %d %q", w.Code, note(w))
	}
}
